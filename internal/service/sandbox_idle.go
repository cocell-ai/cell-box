package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"
)

// Restarting the server gives running sandboxes a fresh grace period. Only the
// reason for a completed checkpoint must survive a restart.
type idleClock struct {
	generation uint64
	since      time.Time
}

func (s *Service) remoteSandbox(b boxRecord) bool {
	return !b.Staged && b.Box.HTTPService == nil && b.Profile.Provider == "resumable-k8s-pod" && slices.Contains(s.config.RemoteSandboxProfiles, b.Profile.ID)
}

func (s *Service) touchSandboxLocked(b boxRecord, now time.Time) {
	if !s.remoteSandbox(b) {
		return
	}
	if b.Box.Phase != "running" {
		delete(s.idle, b.Box.ID)
		return
	}
	if s.idle == nil {
		s.idle = make(map[string]idleClock)
	}
	s.idle[b.Box.ID] = idleClock{b.Box.Generation, now}
}

func (s *Service) idleDue(b boxRecord, now time.Time) bool {
	if !s.remoteSandbox(b) || b.Box.Phase != "running" || b.Box.OperationID != "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clock, ok := s.idle[b.Box.ID]
	if !ok || clock.generation != b.Box.Generation {
		s.touchSandboxLocked(b, now)
		return false
	}
	timeout := time.Hour
	if seconds := s.config.RemoteSandboxIdleSeconds[b.Box.ID]; seconds > 0 {
		timeout = time.Duration(seconds) * time.Second
	}
	return now.Sub(clock.since) >= timeout && s.streamBusy(b.Box.ID) == nil
}

func (s *Service) startSandboxIdle() {
	if len(s.config.RemoteSandboxProfiles) == 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		interval := time.Minute
		if len(s.config.RemoteSandboxIdleSeconds) > 0 {
			interval = 10 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-ticker.C:
				if err := s.suspendIdleSandboxes(now); err != nil {
					slog.Warn("sandbox idle scan failed", "error", err)
				}
			}
		}
	}()
}

func (s *Service) suspendIdleSandboxes(now time.Time) error {
	boxes, err := s.store.RuntimeBoxRecords()
	if err != nil {
		return err
	}
	for _, b := range boxes {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if !s.idleDue(b, now) {
			continue
		}
		// Recheck after acquiring the same admission lock as stream creation.
		op, err := s.actionWithCheck(s.ctx, b.ClientID, b.Box.ID, "suspend", &b.Box.Generation, func(_ *storeTx, current *boxRecord) error {
			if !s.idleDue(*current, now) {
				return apiError("BUSY", "Sandbox became active")
			}
			current.IdleSuspended = true
			return nil
		})
		if err != nil {
			var api *APIError
			if !errors.As(err, &api) || api.Code != "BUSY" {
				slog.Warn("idle checkpoint rejected", "box", b.Box.ID, "error", err)
			}
			continue
		}
		slog.Info("idle checkpoint requested", "box", b.Box.ID, "operation", op.ID)
	}
	return nil
}

// Only unpinned requests may follow a new generation. Generation-bound exec
// uses a fresh handle acquired by the connector before submitting the command.
func (s *Service) beginOnDemand(ctx context.Context, client, id string, service bool, cancellations ...context.CancelFunc) (boxRecord, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for range 5 {
		b, release, err := s.beginIOWithPolicy(client, id, service, cancellations...)
		if err == nil || !b.IdleSuspended || !s.remoteSandbox(b) {
			return b, release, err
		}
		opID := b.Box.OperationID
		if opID == "" {
			if b.Box.Phase != "suspended" {
				return b, nil, err
			}
			op, err := s.actionWithCheck(ctx, client, id, "resume", &b.Box.Generation, func(_ *storeTx, current *boxRecord) error {
				if !current.IdleSuspended {
					return apiError("CONFLICT", "Sandbox is no longer idle-suspended")
				}
				return nil
			})
			if err != nil {
				var api *APIError
				if errors.As(err, &api) && (api.Code == "BUSY" || api.Code == "CONFLICT" || api.Code == "STALE_GENERATION") {
					continue
				}
				return b, nil, err
			}
			opID = op.ID
		}
		op, err := s.waitOperation(ctx, client, opID, 90*time.Second)
		if err != nil {
			return b, nil, err
		}
		if op.Status != "succeeded" {
			return b, nil, apiError("RUNTIME_ERROR", "Sandbox transition did not complete")
		}
	}
	return boxRecord{}, nil, apiError("BUSY", "Sandbox is changing state")
}

package service

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

// openSandboxState is stored with the Box so expiration and metadata survive
// a Cellbox Server restart. Boxes created through the REST API have no state.
type openSandboxState struct {
	Image      string            `json:"image,omitempty"`
	ExpiresAt  time.Time         `json:"expiresAt"`
	Expiring   bool              `json:"expiring,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	Extensions map[string]string `json:"extensions,omitempty"`
	Entrypoint []string          `json:"entrypoint,omitempty"`
}

type openSandboxCreateInput struct {
	ID         string
	ProfileID  string
	Image      string
	TTL        time.Duration
	Env        map[string]string
	Metadata   map[string]string
	Extensions map[string]string
	Resource   map[string]string
	Entrypoint []string
}

var openSandboxEnvironmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func (in *openSandboxCreateInput) apply(profile *Profile) error {
	for key, value := range in.Env {
		if !openSandboxEnvironmentName.MatchString(key) || len(value) > 8192 || strings.ContainsRune(value, 0) ||
			strings.HasPrefix(key, "CELLBOX_") || key == "EXECD_ACCESS_TOKEN" {
			return apiError("INVALID_REQUEST", "Invalid or reserved sandbox environment variable")
		}
	}
	if len(in.Entrypoint) > 128 {
		return apiError("INVALID_REQUEST", "Entrypoint has too many arguments")
	}
	for _, arg := range in.Entrypoint {
		if len(arg) > 8192 || strings.ContainsRune(arg, 0) {
			return apiError("INVALID_REQUEST", "Invalid sandbox entrypoint")
		}
	}
	if len(in.Entrypoint) > 0 && in.Entrypoint[0] == "" {
		return apiError("INVALID_REQUEST", "Sandbox entrypoint executable is required")
	}
	for key, value := range in.Resource {
		quantity, err := resource.ParseQuantity(value)
		if err != nil || quantity.Sign() <= 0 {
			return apiError("INVALID_REQUEST", "Invalid sandbox resource limit")
		}
		switch key {
		case "cpu":
			cpu := quantity.AsApproximateFloat64()
			if math.IsInf(cpu, 0) || math.IsNaN(cpu) || cpu <= 0 || cpu > float64(math.MaxInt64)/100000 ||
				(profile.Provider == "local-runsc" && cpu < 0.01) {
				return apiError("INVALID_REQUEST", "Invalid sandbox CPU limit")
			}
			if profile.CPU > 0 && cpu > profile.CPU {
				return apiError("INVALID_REQUEST", "Requested CPU exceeds the profile limit")
			}
			profile.CPU = cpu
		case "memory":
			bytes, ok := quantity.AsInt64()
			if !ok || bytes <= 0 || bytes%(1<<20) != 0 {
				return apiError("INVALID_REQUEST", "Invalid sandbox memory limit")
			}
			memoryMiB := bytes / (1 << 20)
			if profile.MemoryMiB > 0 && memoryMiB > profile.MemoryMiB {
				return apiError("INVALID_REQUEST", "Requested memory exceeds the profile limit")
			}
			profile.MemoryMiB = memoryMiB
		default:
			return apiError("UNSUPPORTED_CAPABILITY", "Sandbox resource limit is not supported")
		}
	}
	profile.Guest.Env = maps.Clone(profile.Guest.Env)
	if profile.Guest.Env == nil {
		profile.Guest.Env = make(map[string]string)
	}
	maps.Copy(profile.Guest.Env, in.Env)
	if in.Entrypoint != nil {
		profile.Guest.Command = slices.Clone(in.Entrypoint)
	}
	return nil
}

func (in *openSandboxCreateInput) state(entrypoint []string) *openSandboxState {
	return &openSandboxState{
		Image:      in.Image,
		Extensions: maps.Clone(in.Extensions),
		ExpiresAt:  time.Now().UTC().Add(in.TTL),
		Metadata:   maps.Clone(in.Metadata),
		Entrypoint: slices.Clone(entrypoint),
	}
}

func (s *Service) createOpenSandbox(ctx context.Context, client string, in openSandboxCreateInput) (Operation, error) {
	if in.TTL <= 0 {
		return Operation{}, apiError("INVALID_REQUEST", "Sandbox lifetime must be positive")
	}
	id := in.ID
	if id == "" {
		id = randomID("box-")
	}
	return s.create(ctx, client, createRequest{
		ID:          id,
		ProfileID:   in.ProfileID,
		Image:       in.Image,
		OwnerKey:    "opensandbox-" + id,
		openSandbox: &in,
	}, "", false)
}

// renewOpenSandbox performs the expiration check and update in a single
// transaction. An expiration already admitted cannot be undone by renewal.
func (s *Service) renewOpenSandbox(ctx context.Context, client, id string, ttl time.Duration) (time.Time, error) {
	if ttl <= 0 {
		return time.Time{}, apiError("INVALID_REQUEST", "Sandbox lifetime must be positive")
	}
	return s.renewOpenSandboxUntil(ctx, client, id, time.Now().UTC().Add(ttl))
}

func (s *Service) renewOpenSandboxUntil(ctx context.Context, client, id string, expires time.Time) (time.Time, error) {
	var updated time.Time
	err := s.store.Write(ctx, func(tx *storeTx) error {
		box, err := tx.Box(client, id)
		if err != nil {
			return err
		}
		now := time.Now()
		if !expires.After(now) {
			return apiError("INVALID_REQUEST", "Sandbox expiration must be in the future")
		}
		if box.OpenSandbox == nil {
			return apiError("UNSUPPORTED_CAPABILITY", "Persistent Box has no expiration to renew")
		}
		if !box.activeOpenSandbox(now) {
			return apiError("NOT_FOUND", "Sandbox not found")
		}
		updated = expires.UTC()
		box.OpenSandbox.ExpiresAt = updated
		box.Box.Version++
		return tx.PutBox(box)
	})
	return updated, err
}

func (s *Service) startOpenSandboxExpiry() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			if err := s.expireOpenSandboxes(time.Now().UTC()); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("OpenSandbox expiration scan failed", "error", err)
			}
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) expireOpenSandboxes(now time.Time) error {
	boxes, err := listRecords[boxRecord](s.ctx, s.store.db, "boxes",
		`AND json_type(record,'$.openSandbox')='object' AND (
			(json_extract(record,'$.box.phase')!='deleted' AND (
				coalesce(json_extract(record,'$.openSandbox.expiring'),0)=1 OR
				julianday(json_extract(record,'$.openSandbox.expiresAt')) <= julianday(?)
			))
			OR (json_extract(record,'$.box.phase')='deleted' AND EXISTS (
				SELECT 1 FROM runtime_records AS volume
				WHERE volume.kind='volumes' AND volume.id=json_extract(runtime_records.record,'$.box.homeVolumeId')
				AND json_extract(volume.record,'$.volume.phase') IN ('available', 'failed')
			))
		)`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	for _, box := range boxes {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if box.Box.Phase == "deleted" {
			volume, err := s.store.VolumeRecord(box.ClientID, box.Box.HomeVolumeID)
			if err == nil && volume.Volume.OwnerKey == box.Box.OwnerKey && volume.Volume.OperationID == "" {
				// Compatibility creates this HOME for the lifetime of the sandbox.
				// Normal Cellbox Boxes retain their own independent HOME volumes.
				if _, err := s.deleteVolume(box.ClientID, box.Box.HomeVolumeID); err != nil {
					slog.Warn("OpenSandbox volume cleanup failed", "box", box.Box.ID, "volume", box.Box.HomeVolumeID, "error", err)
				}
			}
			continue
		}
		if box.OpenSandbox == nil || (!box.OpenSandbox.Expiring && box.OpenSandbox.ExpiresAt.After(now)) {
			continue
		}
		marked, err := s.markOpenSandboxDeleting(s.ctx, box.ClientID, box.Box.ID, now, false)
		if err != nil {
			slog.Warn("OpenSandbox expiration admission failed", "box", box.Box.ID, "error", err)
			continue
		}
		if !marked {
			continue
		}
		s.mu.Lock()
		for _, stream := range s.streams {
			if stream.boxID == box.Box.ID {
				stream.cancel()
			}
		}
		s.mu.Unlock()
		_, err = s.actionWithCheck(s.ctx, box.ClientID, box.Box.ID, "destroy", nil, func(_ *storeTx, current *boxRecord) error {
			if current.OpenSandbox == nil || !current.OpenSandbox.Expiring {
				return apiError("CONFLICT", "Sandbox expiration changed")
			}
			return nil
		})
		if err != nil {
			var api *APIError
			if !errors.As(err, &api) || (api.Code != "BUSY" && api.Code != "CONFLICT") {
				slog.Warn("OpenSandbox expiration destroy failed", "box", box.Box.ID, "error", err)
			}
		}
	}
	return nil
}

func (s *Service) markOpenSandboxDeleting(ctx context.Context, client, id string, now time.Time, requested bool) (bool, error) {
	unlock := s.admissions.lock(id)
	defer unlock()
	var marked bool
	err := s.store.Write(ctx, func(tx *storeTx) error {
		box, err := tx.Box(client, id)
		if err != nil {
			return err
		}
		if requested && !box.activeOpenSandbox(now) {
			return apiError("NOT_FOUND", "Sandbox not found")
		}
		if box.OpenSandbox == nil || box.Box.Phase == "deleted" {
			return nil
		}
		if !requested && !box.OpenSandbox.Expiring && box.OpenSandbox.ExpiresAt.After(now) {
			return nil
		}
		marked = true
		if box.OpenSandbox.Expiring {
			return nil
		}
		box.OpenSandbox.Expiring = true
		box.Box.Version++
		return tx.PutBox(box)
	})
	return marked, err
}

func (s *Service) openSandboxRecord(client, id string) (boxRecord, error) {
	box, err := s.box(client, id)
	if err != nil {
		return boxRecord{}, err
	}
	if box.Box.Phase == "deleted" || box.Box.Phase == "deleting" ||
		box.OpenSandbox != nil && !box.activeOpenSandbox(time.Now()) {
		return boxRecord{}, apiError("NOT_FOUND", "Sandbox not found")
	}
	return box, nil
}

func (b boxRecord) activeOpenSandbox(now time.Time) bool {
	return b.OpenSandbox != nil && !b.OpenSandbox.Expiring && b.OpenSandbox.ExpiresAt.After(now) &&
		b.Box.Phase != "deleted" && b.Box.Phase != "deleting"
}

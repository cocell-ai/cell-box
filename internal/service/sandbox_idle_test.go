package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cocell-ai/cell-box/internal/boxprovider"
)

func TestSandboxIdleBoundaryAndStream(t *testing.T) {
	f := newCoreFixture(t)
	defer f.service.Close()
	s := f.service
	p := &resumeTestProvider{fakeCoreProvider: f.provider}
	b := newResumeTestBox(t, f, "idle-stream", p)
	b.Box.Phase = "running"
	s.config.RemoteSandboxProfiles = []string{b.Profile.ID}
	if err := s.store.ChangeBox(t.Context(), b.Box.ID, func(current *boxRecord) error { *current = b; return nil }); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-2 * time.Hour)
	if s.idleDue(b, now) || s.idleDue(b, now.Add(time.Hour-time.Nanosecond)) || !s.idleDue(b, now.Add(time.Hour)) {
		t.Fatal("wrong idle boundary")
	}
	s.config.RemoteSandboxIdleSeconds = map[string]int{b.Box.ID: 60}
	if s.idleDue(b, now.Add(59*time.Second)) || !s.idleDue(b, now.Add(time.Minute)) {
		t.Fatal("wrong per-Box idle boundary")
	}
	s.config.RemoteSandboxIdleSeconds = nil
	_, release, err := s.beginIOWithPolicy(b.ClientID, b.Box.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.idleDue(b, now.Add(2*time.Hour)) {
		t.Fatal("active stream counted as idle")
	}
	release()
	if s.idleDue(b, time.Now().Add(time.Hour-time.Second)) {
		t.Fatal("release did not reset timer")
	}
	b.Box.Generation++
	if s.idleDue(b, time.Now().Add(2*time.Hour)) {
		t.Fatal("new generation inherited timer")
	}
}

func TestSandboxConcurrentWakeAndManualPause(t *testing.T) {
	f := newCoreFixture(t)
	defer f.service.Close()
	p := &resumeTestProvider{fakeCoreProvider: f.provider, stream: make(chan boxprovider.Observation, 8), initial: boxprovider.Observation{Phase: "suspended", Generation: 1}, requestIn: make(chan struct{}, 1), holdRequest: true, release: make(chan struct{})}
	defer p.unblock()
	b := newResumeTestBox(t, f, "auto-wake", p)
	s := f.service
	s.config.RemoteSandboxProfiles = []string{b.Profile.ID}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := s.beginOnDemand(ctx, b.ClientID, b.Box.ID, false); err == nil || p.requests.Load() != 0 {
		t.Fatal("manual pause was overridden")
	}
	if err := s.store.ChangeBox(ctx, b.Box.ID, func(current *boxRecord) error { current.IdleSuspended = true; return nil }); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 8)
	for i := range 8 {
		go func() {
			_, release, err := s.beginOnDemand(ctx, b.ClientID, b.Box.ID, i%2 == 0)
			if err == nil {
				release()
			}
			done <- err
		}()
	}
	select {
	case <-p.requestIn:
		p.unblock()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if p.requests.Load() != 1 {
		t.Fatalf("resume requests %d", p.requests.Load())
	}
}

func TestIdleScanAdmitsOnlyConfiguredSandboxes(t *testing.T) {
	f := newCoreFixture(t)
	defer f.service.Close()
	s := f.service
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/quiesce" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer guest.Close()
	p := &idleHTTPTestProvider{fakeCoreProvider: &fakeCoreProvider{guestURL: guest.URL, created: true}, suspended: make(chan struct{}, 4)}
	s.providers["resumable-k8s-pod"] = p
	s.config.RemoteSandboxProfiles = []string{"sandbox"}
	start := time.Now()
	for _, id := range []string{"sandbox", "http", "other"} {
		b := boxRecord{ClientID: "client-a", Box: Box{ID: id, Phase: "running", Generation: 1}, Profile: Profile{ID: "sandbox", Provider: "resumable-k8s-pod"}, Handle: boxprovider.Handle{ID: id}}
		if id == "http" {
			b.Box.HTTPService = &HTTPService{Port: 8080}
		}
		if id == "other" {
			b.Profile.ID = "other"
		}
		if err := s.store.Write(t.Context(), func(tx *storeTx) error { return tx.PutBox(b) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, now := range []time.Time{start, start.Add(time.Hour)} {
		if err := s.suspendIdleSandboxes(now); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-p.suspended:
	case <-time.After(3 * time.Second):
		t.Fatal("checkpoint not requested")
	}
	for _, id := range []string{"sandbox", "http", "other"} {
		b, err := s.box("client-a", id)
		if err != nil || b.IdleSuspended != (id == "sandbox") {
			t.Fatalf("%s idle flag %v, error %v", id, b.IdleSuspended, err)
		}
	}
}

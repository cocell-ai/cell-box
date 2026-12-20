package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenSandboxCreationAndRenewalPersist(t *testing.T) {
	f := newCoreFixture(t)
	input := openSandboxCreateInput{
		Image: fixtureImage, TTL: time.Hour,
		Env:        map[string]string{"EXAMPLE": "from-mcp"},
		Metadata:   map[string]string{"purpose": "compatibility"},
		Resource:   map[string]string{"cpu": "750m", "memory": "192Mi"},
		Entrypoint: []string{"/bin/sh", "-c", "sleep 60"},
	}
	op, err := f.service.createOpenSandbox(context.Background(), "client-a", input)
	if err != nil {
		t.Fatal(err)
	}
	f.waitOperation(t, op.ID, "succeeded")
	record, err := f.service.store.BoxRecord(op.TargetID)
	if err != nil {
		t.Fatal(err)
	}
	if record.OpenSandbox == nil || record.OpenSandbox.Metadata["purpose"] != "compatibility" ||
		record.Profile.Guest.Env["EXAMPLE"] != "from-mcp" || record.Profile.CPU != 0.75 || record.Profile.MemoryMiB != 192 ||
		strings.Join(record.Profile.Guest.Command, " ") != "/bin/sh -c sleep 60" {
		t.Fatalf("creation options were not persisted: %+v", record)
	}
	previousExpiry := record.OpenSandbox.ExpiresAt
	expiry, err := f.service.renewOpenSandbox(context.Background(), "client-a", op.TargetID, 2*time.Hour)
	if err != nil || !expiry.After(previousExpiry) {
		t.Fatalf("renew returned %v, %v", expiry, err)
	}
	if _, err := f.service.renewOpenSandbox(context.Background(), "client-b", op.TargetID, time.Hour); err == nil {
		t.Fatal("another client renewed the sandbox")
	}
	f.reopen(t)
	record, err = f.service.store.BoxRecord(op.TargetID)
	if err != nil || record.OpenSandbox == nil || !record.OpenSandbox.ExpiresAt.Equal(expiry) {
		t.Fatalf("renewal did not survive restart: %+v, %v", record.OpenSandbox, err)
	}
}

func TestOpenSandboxExpiryFencesRenewalAndCancelsActiveRequest(t *testing.T) {
	f := newCoreFixture(t)
	op, err := f.service.createOpenSandbox(context.Background(), "client-a", openSandboxCreateInput{Image: fixtureImage, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	f.waitOperation(t, op.ID, "succeeded")
	requestCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, release, err := f.service.beginOnDemand(requestCtx, "client-a", op.TargetID, false, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := f.service.expireOpenSandboxes(time.Now().Add(2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requestCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("expiration did not cancel active OpenSandbox request")
	}
	if _, err := f.service.renewOpenSandbox(context.Background(), "client-a", op.TargetID, time.Hour); err == nil {
		t.Fatal("renewed a sandbox after expiration admission")
	}
	if _, _, err := f.service.beginIO("client-a", op.TargetID); err == nil {
		t.Fatal("accepted new I/O after expiration admission")
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := f.service.expireOpenSandboxes(time.Now().Add(2 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		box, err := f.service.store.BoxRecord(op.TargetID)
		if err != nil {
			t.Fatal(err)
		}
		if box.Box.Phase == "deleted" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expired Box remains in phase %s", box.Box.Phase)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOpenSandboxCreationRejectsUnsupportedOrReservedOptions(t *testing.T) {
	for _, tc := range []openSandboxCreateInput{
		{Env: map[string]string{"CELLBOX_INSTANCE_ID": "override"}},
		{Env: map[string]string{"EXECD_ACCESS_TOKEN": "override"}},
		{Resource: map[string]string{"cpu": "-1"}},
		{Resource: map[string]string{"memory": "not-a-quantity"}},
		{Resource: map[string]string{"gpu": "1"}},
		{Entrypoint: []string{""}},
	} {
		profile := Profile{Provider: "docker"}
		if err := tc.apply(&profile); err == nil {
			t.Fatalf("accepted unsupported options %+v", tc)
		}
	}
	for _, resources := range []map[string]string{
		{"cpu": "1500m"},
		{"memory": "512Mi"},
	} {
		profile := Profile{Provider: "docker", CPU: 1, MemoryMiB: 256}
		if err := (&openSandboxCreateInput{Resource: resources}).apply(&profile); err == nil {
			t.Fatalf("accepted resource limits beyond profile: %v", resources)
		}
	}
	var apiErr *APIError
	profile := Profile{Provider: "docker"}
	if err := (&openSandboxCreateInput{Resource: map[string]string{"gpu": "1"}}).apply(&profile); !errors.As(err, &apiErr) || apiErr.Code != "UNSUPPORTED_CAPABILITY" {
		t.Fatalf("unexpected error for unsupported resource: %v", err)
	}
}

func TestOpenSandboxMCPManagedLifecycle(t *testing.T) {
	f := newCoreFixture(t)
	handler := f.service.Handler()
	call := func(name string, input any) map[string]any {
		t.Helper()
		request, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": input},
		})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(request))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned HTTP %d: %s", name, w.Code, w.Body.String())
		}
		var response struct {
			Result struct {
				IsError           bool           `json:"isError"`
				StructuredContent map[string]any `json:"structuredContent"`
			} `json:"result"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil || response.Result.IsError || response.Result.StructuredContent == nil {
			t.Fatalf("%s failed: %s", name, w.Body.String())
		}
		return response.Result.StructuredContent
	}
	created := call("sandbox_create", map[string]any{"image": fixtureImage, "metadata": map[string]string{"test": "lifecycle"}})
	id, ok := created["sandbox_id"].(string)
	if !ok || id == "" {
		t.Fatalf("missing created sandbox ID: %v", created)
	}
	info := created["info"].(map[string]any)
	if info["extensions"] != nil || info["metadata"].(map[string]any)["test"] != "lifecycle" {
		t.Fatalf("unexpected sandbox metadata: %v", info)
	}
	connected := call("sandbox_connect", map[string]any{"sandbox_id": id})
	if connected["sandbox_id"] != id {
		t.Fatalf("connect returned %v", connected)
	}
	got := call("sandbox_get_info", map[string]any{"sandbox_id": id})
	if got["id"] != id || got["status"].(map[string]any)["state"] != "Running" {
		t.Fatalf("get returned %v", got)
	}
	listed := call("sandbox_list", map[string]any{"filter": map[string]any{"metadata": map[string]string{"test": "lifecycle"}, "states": []string{"Running"}}})
	if len(listed["sandbox_infos"].([]any)) != 1 {
		t.Fatalf("list returned %v", listed)
	}
	renewed := call("sandbox_renew", map[string]any{"sandbox_id": id, "timeout_seconds": 120})
	if renewed["expires_at"] == "" {
		t.Fatalf("renew returned %v", renewed)
	}
	killed := call("sandbox_kill", map[string]any{"sandbox_id": id})
	if killed["status"] != "killed" {
		t.Fatalf("kill returned %v", killed)
	}
}

// A destroy can fail after recording the deleting phase or be interrupted by a
// server restart. The next expiry scan must admit another destroy.
func TestOpenSandboxExpiryRetriesDeletingBox(t *testing.T) {
	f := newCoreFixture(t)
	op, err := f.service.createOpenSandbox(context.Background(), "client-a", openSandboxCreateInput{Image: fixtureImage, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	f.waitOperation(t, op.ID, "succeeded")
	if err := f.service.store.ChangeBox(context.Background(), op.TargetID, func(b *boxRecord) error {
		b.OpenSandbox.Expiring = true
		b.Box.Phase = "deleting"
		b.Box.OperationID = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.expireOpenSandboxes(time.Now()); err != nil {
		t.Fatal(err)
	}
	record, err := f.service.store.BoxRecord(op.TargetID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Box.OperationID == "" {
		t.Fatalf("retry did not admit an operation: %+v", record.Box)
	}
	f.waitOperation(t, record.Box.OperationID, "succeeded")
	record, err = f.service.store.BoxRecord(op.TargetID)
	if err != nil || record.Box.Phase != "deleted" {
		t.Fatalf("retry did not destroy sandbox: %+v, %v", record.Box, err)
	}
}

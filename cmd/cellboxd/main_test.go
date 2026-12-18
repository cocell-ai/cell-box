// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// The checkpoint finishes during attachment. Another caller wins the resume
// race, so the CLI must use the new generation without resubmitting a command.
func TestAttachDuringIdleCheckpoint(t *testing.T) {
	var step atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/boxes/test":
			state := []string{`"phase":"suspending","operationId":"pause","generation":1`, `"phase":"suspended","generation":1`, `"phase":"resuming","operationId":"wake","generation":1`, `"phase":"running","generation":2`}[step.Load()]
			fmt.Fprintf(w, `{"id":"test","workspace":"/work","mounts":[{"volumeId":"data","mountPath":"/work"}],%s}`, state)
		case "GET /v1/operations/pause":
			step.Store(1)
			fmt.Fprint(w, `{"id":"pause","targetId":"test","kind":"suspend","status":"succeeded"}`)
		case "POST /v1/boxes/test:resume":
			if !step.CompareAndSwap(1, 2) {
				t.Error("duplicate resume")
			}
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":{"code":"BUSY","message":"resuming"}}`)
		case "GET /v1/operations/wake":
			step.Store(3)
			fmt.Fprint(w, `{"id":"wake","targetId":"test","kind":"resume","status":"succeeded"}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("CELLBOX_API_URL", server.URL)
	t.Setenv("CELLBOX_CLIENT_ID", "client")
	t.Setenv("CELLBOX_CLIENT_TOKEN", "")
	var p project
	p.Sandbox.Box, p.Sandbox.VolumeID, p.Sandbox.Remote = "test", "data", true
	handle, err := attach(t.Context(), p)
	if err != nil || handle.Generation != 2 {
		t.Fatalf("attach: %v, %v", handle, err)
	}
}

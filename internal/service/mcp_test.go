package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cocell-ai/cell-box/internal/guestapi"
)

type boxMCPResponse struct {
	Result struct {
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func callBoxMCP(t *testing.T, handler http.Handler, client, tool string, args map[string]any) boxMCPResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("X-Cellbox-Client-ID", client)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	wantStatus(t, w.Code, http.StatusOK, w.Body.Bytes())
	response := decodeResponse[boxMCPResponse](t, w.Body.Bytes())
	if response.Error != nil {
		t.Fatalf("%s returned JSON-RPC error: %s", tool, response.Error.Message)
	}
	return response
}

func TestMCPPersistentBoxesAndNamespace(t *testing.T) {
	f := newCoreFixture(t)
	_, existing := f.createBox(t, "")
	fileConnections := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/v1/opensandbox/files":
			fileConnections <- r.RemoteAddr
			writeJSON(w, http.StatusOK, guestapi.OpenSandboxFileResponse{Path: "file.txt", Content: "existing"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	f.provider.mu.Lock()
	f.provider.guestURL = upstream.URL
	f.provider.mu.Unlock()

	handler := f.service.Handler()
	info := callBoxMCP(t, handler, "client-a", "sandbox_get_info", map[string]any{"sandbox_id": existing.ID})
	if info.Result.IsError || decodeResponse[sandboxInfoResult](t, info.Result.StructuredContent).ExpiresAt != nil {
		t.Fatalf("existing Box lookup failed: %+v", info)
	}
	file := callBoxMCP(t, handler, "client-a", "file_read", map[string]any{"sandbox_id": existing.ID, "path": "file.txt"})
	if file.Result.IsError || !bytes.Contains(file.Result.StructuredContent, []byte(`"content":"existing"`)) {
		t.Fatalf("existing Box file read failed: %+v", file)
	}
	if response := callBoxMCP(t, handler, "client-b", "file_read", map[string]any{"sandbox_id": existing.ID, "path": "file.txt"}); !response.Result.IsError {
		t.Fatalf("cross-client read succeeded: %+v", response)
	}

	args := map[string]any{"image": fixtureImage, "owner_key": "owner-project", "id": "project-box"}
	created := callBoxMCP(t, handler, "client-a", "sandbox_create", args)
	if created.Result.IsError {
		t.Fatalf("persistent create failed: %+v", created)
	}
	project := decodeResponse[sandboxInfoResponse](t, created.Result.StructuredContent)
	if project.SandboxID != "project-box" || project.Info.ExpiresAt != nil || project.Info.OwnerKey != "owner-project" {
		t.Fatalf("unexpected persistent Box: %+v", project)
	}
	file = callBoxMCP(t, handler, "client-a", "file_read", map[string]any{"sandbox_id": project.SandboxID, "path": "file.txt"})
	if file.Result.IsError {
		t.Fatalf("project Box file read failed: %+v", file)
	}
	if first, second := <-fileConnections, <-fileConnections; first == second {
		t.Fatalf("different Boxes at the same Guest address reused the TCP connection %s", first)
	}
	for _, tc := range []struct {
		client string
		total  int
	}{{"client-a", 1}, {"client-b", 0}} {
		list := callBoxMCP(t, handler, tc.client, "sandbox_list", map[string]any{"filter": map[string]any{"owner_key": "owner-project"}})
		if list.Result.IsError || len(decodeResponse[sandboxListResponse](t, list.Result.StructuredContent).SandboxInfos) != tc.total {
			t.Fatalf("owner filter returned wrong match for %s: %+v", tc.client, list)
		}
	}
	if renew := callBoxMCP(t, handler, "client-a", "sandbox_renew", map[string]any{"sandbox_id": project.SandboxID, "timeout_seconds": 600}); !renew.Result.IsError {
		t.Fatalf("persistent Box renewal succeeded: %+v", renew)
	}
	if kill := callBoxMCP(t, handler, "client-a", "sandbox_kill", map[string]any{"sandbox_id": project.SandboxID}); kill.Result.IsError {
		t.Fatalf("persistent Box kill failed: %+v", kill)
	}
}

func TestMCPRouteAndCrossOrigin(t *testing.T) {
	handler := newCoreFixture(t).service.Handler()
	const listTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(listTools))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	wantStatus(t, w.Code, http.StatusOK, w.Body.Bytes())
	list := decodeResponse[struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}](t, w.Body.Bytes())
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{
		"command_get_logs", "command_get_status", "command_interrupt", "command_run",
		"file_create_directories", "file_delete", "file_delete_directories", "file_move",
		"file_read", "file_replace_contents", "file_search", "file_write",
		"sandbox_connect", "sandbox_create", "sandbox_get_info", "sandbox_kill", "sandbox_list", "sandbox_renew",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("unexpected registered tools: %v", names)
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost/mcp", strings.NewReader(listTools))
	req.Header.Set("Origin", "https://elsewhere.example")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	wantStatus(t, w.Code, http.StatusForbidden, w.Body.Bytes())
}

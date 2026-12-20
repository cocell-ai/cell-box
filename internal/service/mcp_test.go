package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
)

func TestMCPRequestScopeAndResponseLimit(t *testing.T) {
	s := &Service{config: Config{ClientID: "default"}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/boxes", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, clientID(r))
	})
	mux.HandleFunc("GET /v1/boxes/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", mcpBodyLimit+1))
	})
	server := httptest.NewServer(s.scopeClient(s.newMCPHandler(mux)))
	defer server.Close()

	call := func(client, name string, arguments map[string]any) map[string]any {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": arguments},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, server.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-Cellbox-Client-ID", client)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var value map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&value); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %#v", resp.StatusCode, value)
		}
		return value
	}
	for _, client := range []string{"client-a", "client-b"} {
		value := call(client, "list_boxes", map[string]any{})
		result := value["result"].(map[string]any)
		content := result["structuredContent"].(map[string]any)
		if content["body"] != client {
			t.Fatalf("request for %s saw %#v", client, content)
		}
	}
	value := call("client-a", "read_file", map[string]any{"boxId": "box-a", "path": "large"})
	result := value["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("large response accepted: %#v", result)
	}
}

func TestMCPRouteAndCrossOrigin(t *testing.T) {
	f := newCoreFixture(t)
	handler := f.service.Handler()
	const listTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(listTools))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"list_boxes"`) {
		t.Fatalf("list MCP tools returned %d: %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost/mcp", strings.NewReader(listTools))
	req.Header.Set("Origin", "https://elsewhere.example")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin MCP returned %d", w.Code)
	}
}

func TestMCPServiceProxyLimitsStreamAndPreservesPath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = io.WriteString(w, strings.Repeat("x", mcpBodyLimit+1))
			return
		}
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	defer upstream.Close()
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/boxes/{id}/services/{port}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/" + r.PathValue("path")
		proxy.ServeHTTP(w, r)
	})
	s := &Service{config: Config{ClientID: "default"}}
	server := httptest.NewServer(s.scopeClient(s.newMCPHandler(mux)))
	defer server.Close()
	for _, tc := range []struct {
		path, expected string
		isError        bool
	}{
		{"", "/", false}, {"/", "/", false}, {"dir/", "/dir/", false},
		{"../bad", "", true}, {"large", "", true},
	} {
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "get_service", "arguments": map[string]any{"boxId": "box-a", "port": 8000, "path": tc.path}},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, server.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("path %q: %v", tc.path, err)
		}
		var decoded struct {
			Result struct {
				IsError    bool `json:"isError"`
				Structured struct {
					Body string `json:"body"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		err = json.NewDecoder(resp.Body).Decode(&decoded)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("path %q: %v", tc.path, err)
		}
		if decoded.Result.IsError != tc.isError || (!tc.isError && decoded.Result.Structured.Body != tc.expected) {
			t.Errorf("path %q: %#v", tc.path, decoded)
		}
	}
}

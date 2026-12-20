package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpBodyLimit = 1 << 20

type mcpResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Encoding    string `json:"encoding"`
	Body        string `json:"body"`
}

type mcpWriter struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	tooLarge bool
}

func (w *mcpWriter) Header() http.Header { return w.header }
func (w *mcpWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *mcpWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if len(p) > mcpBodyLimit-w.body.Len() {
		w.tooLarge = true
		return 0, errors.New("MCP response exceeds 1 MiB")
	}
	return w.body.Write(p)
}
func (w *mcpWriter) Flush() {}

type mcpList struct {
	OwnerKey string `json:"ownerKey,omitempty" jsonschema:"Exact owner key filter"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum number of boxes, up to 500"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Number of matching boxes to skip"`
}

type mcpBoxID struct {
	BoxID string `json:"boxId" jsonschema:"Cellbox Box ID"`
}
type mcpCreate struct {
	Image     string `json:"image" jsonschema:"Container image reference"`
	OwnerKey  string `json:"ownerKey" jsonschema:"Owner of the Box and its HOME volume"`
	ID        string `json:"id,omitempty" jsonschema:"Optional unique Box ID"`
	ProfileID string `json:"profileId,omitempty" jsonschema:"Optional configured runtime profile ID"`
}
type mcpOperation struct {
	OperationID string `json:"operationId"`
	WaitMS      int    `json:"waitMs,omitempty" jsonschema:"Long poll in milliseconds, maximum 10000"`
}
type mcpExec struct {
	BoxID              string            `json:"boxId"`
	Argv               []string          `json:"argv" jsonschema:"Command and arguments; first argument must be absolute"`
	ExpectedGeneration uint64            `json:"expectedGeneration" jsonschema:"Current Box generation from get_box"`
	Cwd                string            `json:"cwd,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	TimeoutMS          int64             `json:"timeoutMs,omitempty"`
}
type mcpExecution struct {
	ExecutionID string `json:"executionId"`
}
type mcpFile struct {
	BoxID string `json:"boxId"`
	Path  string `json:"path" jsonschema:"Workspace-relative file path"`
}
type mcpWriteFile struct {
	mcpFile
	Content string `json:"content" jsonschema:"UTF-8 text to write"`
}
type mcpService struct {
	BoxID string `json:"boxId"`
	Port  int    `json:"port"`
	Path  string `json:"path" jsonschema:"Relative HTTP path"`
}
type mcpDestroy struct {
	BoxID              string `json:"boxId"`
	ExpectedGeneration uint64 `json:"expectedGeneration,omitempty"`
}

// mcpBridge invokes the same in-process HTTP handlers as REST requests. Every
// call inherits the client partition from its own MCP HTTP request.
type mcpBridge struct {
	api http.Handler
}

func (b mcpBridge) call(ctx context.Context, req *mcp.CallToolRequest, method, target string, body any) (*mcp.CallToolResult, mcpResponse, error) {
	client := ""
	if req.Extra != nil {
		client = req.Extra.Header.Get("X-Cellbox-Client-ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var payload []byte
	var err error
	contentType := "application/json"
	if raw, ok := body.([]byte); ok {
		payload = raw
		contentType = "application/octet-stream"
	} else if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, mcpResponse{}, err
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(payload))
	if err != nil {
		return nil, mcpResponse{}, err
	}
	if body != nil {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("X-Cellbox-Client-ID", client)
	w := &mcpWriter{header: make(http.Header)}
	serveMCPRequest(b.api, w, r)
	if w.tooLarge {
		return nil, mcpResponse{}, errors.New("response exceeds the 1 MiB MCP limit")
	}
	content, encoding := w.body.String(), "utf-8"
	if !utf8.Valid(w.body.Bytes()) {
		content, encoding = base64.StdEncoding.EncodeToString(w.body.Bytes()), "base64"
	}
	result := mcpResponse{Status: w.status, ContentType: w.header.Get("Content-Type"), Encoding: encoding, Body: content}
	toolResult := &mcp.CallToolResult{IsError: w.status < 200 || w.status >= 300}
	if toolResult.IsError {
		toolResult.Content = []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("HTTP %d: %s", w.status, content)}}
	}
	return toolResult, result, nil
}

// A reverse proxy aborts the HTTP handler after a streaming write fails. Catch
// its sentinel only for our bounded writer; other panics retain normal behavior.
func serveMCPRequest(handler http.Handler, w *mcpWriter, r *http.Request) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if recovered != http.ErrAbortHandler || !w.tooLarge {
				panic(recovered)
			}
		}
	}()
	handler.ServeHTTP(w, r)
}

func boxTarget(id string) (string, error) {
	if !validName.MatchString(id) {
		return "", errors.New("invalid Box ID")
	}
	return "/v1/boxes/" + url.PathEscape(id), nil
}
func idTarget(prefix, id string) (string, error) {
	if !validName.MatchString(id) {
		return "", errors.New("invalid identifier")
	}
	return prefix + url.PathEscape(id), nil
}

func (s *Service) newMCPHandler(mux http.Handler) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "cellbox", Version: "1"}, nil)
	bridge := mcpBridge{api: s.scopeClient(mux)}
	mcp.AddTool(server, &mcp.Tool{Name: "list_boxes", Description: "List boxes in the current client partition."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpList) (*mcp.CallToolResult, mcpResponse, error) {
		query := url.Values{}
		if in.OwnerKey != "" {
			query.Set("ownerKey", in.OwnerKey)
		}
		if in.Limit != 0 {
			query.Set("limit", strconv.Itoa(in.Limit))
		}
		if in.Offset != 0 {
			query.Set("offset", strconv.Itoa(in.Offset))
		}
		return bridge.call(ctx, req, http.MethodGet, "/v1/boxes?"+query.Encode(), nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "get_box", Description: "Get Box state and its current generation."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpBoxID) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		return bridge.call(ctx, req, http.MethodGet, target, nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "create_box", Description: "Create a Box from a container image. Returns an asynchronous operation."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpCreate) (*mcp.CallToolResult, mcpResponse, error) {
		return bridge.call(ctx, req, http.MethodPost, "/v1/boxes", in)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "get_operation", Description: "Get or long-poll the status of an asynchronous operation."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpOperation) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := idTarget("/v1/operations/", in.OperationID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		return bridge.call(ctx, req, http.MethodGet, target+"?waitMs="+strconv.Itoa(in.WaitMS), nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "execute", Description: "Execute a command in a running Box. Returns an asynchronous operation."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpExec) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		payload := map[string]any{"argv": in.Argv, "expectedGeneration": in.ExpectedGeneration}
		if in.Cwd != "" {
			payload["cwd"] = in.Cwd
		}
		if in.Env != nil {
			payload["env"] = in.Env
		}
		if in.TimeoutMS != 0 {
			payload["timeoutMs"] = in.TimeoutMS
		}
		return bridge.call(ctx, req, http.MethodPost, target+"/execs", payload)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "get_execution", Description: "Read execution output and exit status."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpExecution) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := idTarget("/v1/execs/", in.ExecutionID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		return bridge.call(ctx, req, http.MethodGet, target, nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "read_file", Description: "Read a workspace file, with a 1 MiB response limit."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpFile) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		return bridge.call(ctx, req, http.MethodGet, target+"/files?"+url.Values{"path": {in.Path}}.Encode(), nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "write_file", Description: "Write UTF-8 text to a workspace file."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpWriteFile) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		return bridge.call(ctx, req, http.MethodPut, target+"/files?"+url.Values{"path": {in.Path}}.Encode(), []byte(in.Content))
	})
	mcp.AddTool(server, &mcp.Tool{Name: "get_service", Description: "Issue an HTTP GET to a Box service port, with a 1 MiB response limit."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpService) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		if in.Port < 1 || in.Port > 65535 || strings.ContainsAny(in.Path, "?#\\") {
			return nil, mcpResponse{}, fmt.Errorf("invalid service port or path")
		}
		parts := strings.Split(strings.TrimPrefix(in.Path, "/"), "/")
		for i, part := range parts {
			if part == "." || part == ".." {
				return nil, mcpResponse{}, fmt.Errorf("invalid service path")
			}
			parts[i] = url.PathEscape(part)
		}
		return bridge.call(ctx, req, http.MethodGet, target+"/services/"+strconv.Itoa(in.Port)+"/"+strings.Join(parts, "/"), nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "destroy_box", Description: "Destroy a Box. Its retained HOME volume must be deleted separately."}, func(ctx context.Context, req *mcp.CallToolRequest, in mcpDestroy) (*mcp.CallToolResult, mcpResponse, error) {
		target, err := boxTarget(in.BoxID)
		if err != nil {
			return nil, mcpResponse{}, err
		}
		payload := map[string]any{}
		if in.ExpectedGeneration != 0 {
			payload["expectedGeneration"] = in.ExpectedGeneration
		}
		return bridge.call(ctx, req, http.MethodPost, target+":destroy", payload)
	})
	s.registerOpenSandboxLifecycleTools(server)
	s.registerOpenSandboxCommandTools(server)
	s.registerOpenSandboxFileTools(server)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	protected := http.NewCrossOriginProtection().Handler(handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, mcpBodyLimit)
		protected.ServeHTTP(w, r)
	})
}

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (s *Service) openSandboxMCPClient(req *mcp.CallToolRequest) (string, error) {
	client := ""
	if req.Extra != nil {
		client = req.Extra.Header.Get("X-Cellbox-Client-ID")
	}
	return s.clientNamespace(client)
}

// Compatibility tools share the normal Guest admission and instance identity.
// Every request is fenced again after checking that the Box is a compatibility Box.
func (s *Service) callOpenSandboxGuest(ctx context.Context, req *mcp.CallToolRequest, id string, connectIfMissing bool, method, path string, input, output any) error {
	client, err := s.openSandboxMCPClient(req)
	if err != nil {
		return err
	}
	if _, err := s.openSandboxRecord(client, id); err != nil {
		var api *APIError
		if !connectIfMissing && errors.As(err, &api) && api.Code == "NOT_FOUND" {
			return apiError("NOT_FOUND", "Sandbox not found in local registry. Call sandbox_connect or set connect_if_missing=True with connection parameters.")
		}
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute+10*time.Second)
	defer cancel()
	unsubscribe := context.AfterFunc(s.ctx, cancel)
	defer unsubscribe()
	box, release, err := s.beginOnDemand(ctx, client, id, false, cancel)
	if err != nil {
		return err
	}
	defer release()

	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	response, err := s.guestRequestWith(s.toolHTTP, ctx, box, method, path, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := guestSuccess(response); err != nil {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		if detail := strings.TrimSpace(string(message)); detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		return err
	}
	if output == nil {
		return nil
	}
	// JSON escaping can expand command output by up to six bytes per byte.
	const responseLimit = 8 * mcpBodyLimit
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return err
	}
	if len(data) > responseLimit {
		return apiError("RESULT_TOO_LARGE", "Guest response exceeds 8 MiB")
	}
	return json.Unmarshal(data, output)
}

package service

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cocell-ai/cell-box/internal/guestapi"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type openSandboxCommandRunInput struct {
	SandboxID        string  `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Command          string  `json:"command" jsonschema:"Shell command to execute"`
	Background       bool    `json:"background,omitempty" jsonschema:"Return immediately and run in the background"`
	WorkingDirectory *string `json:"working_directory,omitempty" jsonschema:"Working directory inside the sandbox"`
	ConnectIfMissing bool    `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxCommandInput struct {
	SandboxID        string `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	ExecutionID      string `json:"execution_id" jsonschema:"Command execution identifier"`
	ConnectIfMissing bool   `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxCommandLogsInput struct {
	SandboxID        string `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	ExecutionID      string `json:"execution_id" jsonschema:"Command execution identifier"`
	Cursor           *int64 `json:"cursor,omitempty" jsonschema:"Opaque cursor from the previous logs response"`
	ConnectIfMissing bool   `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxCommandInterruptResponse struct {
	Status string `json:"status"`
}

func (s *Service) registerOpenSandboxCommandTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: "command_run", Description: "Run a shell command inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxCommandRunInput) (*mcp.CallToolResult, guestapi.OpenSandboxExecution, error) {
			var output guestapi.OpenSandboxExecution
			err := s.callOpenSandboxGuest(ctx, req, input.SandboxID, input.ConnectIfMissing, http.MethodPost,
				"/v1/opensandbox/commands", guestapi.OpenSandboxCommandRequest{
					Command: input.Command, Background: input.Background, WorkingDirectory: input.WorkingDirectory,
				}, &output)
			return nil, output, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "command_interrupt", Description: "Interrupt a running command."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxCommandInput) (*mcp.CallToolResult, openSandboxCommandInterruptResponse, error) {
			var output openSandboxCommandInterruptResponse
			if _, err := uuid.Parse(input.ExecutionID); err != nil {
				return nil, output, apiError("NOT_FOUND", "Command not found")
			}
			err := s.callOpenSandboxGuest(ctx, req, input.SandboxID, input.ConnectIfMissing, http.MethodPost,
				"/v1/opensandbox/commands/"+url.PathEscape(input.ExecutionID)+"/interrupt", nil, &output)
			return nil, output, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "command_get_status", Description: "Get a command's current status."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxCommandInput) (*mcp.CallToolResult, guestapi.OpenSandboxCommandStatus, error) {
			var output guestapi.OpenSandboxCommandStatus
			if _, err := uuid.Parse(input.ExecutionID); err != nil {
				return nil, output, apiError("NOT_FOUND", "Command not found")
			}
			err := s.callOpenSandboxGuest(ctx, req, input.SandboxID, input.ConnectIfMissing, http.MethodGet,
				"/v1/opensandbox/commands/"+url.PathEscape(input.ExecutionID), nil, &output)
			return nil, output, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "command_get_logs", Description: "Read command output from an optional cursor."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxCommandLogsInput) (*mcp.CallToolResult, guestapi.OpenSandboxCommandLogs, error) {
			var output guestapi.OpenSandboxCommandLogs
			if _, err := uuid.Parse(input.ExecutionID); err != nil {
				return nil, output, apiError("NOT_FOUND", "Command not found")
			}
			target := "/v1/opensandbox/commands/" + url.PathEscape(input.ExecutionID) + "/logs"
			if input.Cursor != nil {
				target += "?cursor=" + strconv.FormatInt(*input.Cursor, 10)
			}
			err := s.callOpenSandboxGuest(ctx, req, input.SandboxID, input.ConnectIfMissing, http.MethodGet, target, nil, &output)
			return nil, output, err
		})
}

package service

import (
	"context"
	"net/http"

	"github.com/cocell-ai/cell-box/internal/guestapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type openSandboxFileReadInput struct {
	SandboxID        string  `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Path             string  `json:"path" jsonschema:"File path in the sandbox"`
	Encoding         string  `json:"encoding,omitempty" jsonschema:"Text encoding, defaults to UTF-8"`
	RangeHeader      *string `json:"range_header,omitempty" jsonschema:"Optional HTTP byte range"`
	ConnectIfMissing bool    `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileWriteInput struct {
	SandboxID        string  `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Path             string  `json:"path" jsonschema:"File path in the sandbox"`
	Content          string  `json:"content" jsonschema:"Text content"`
	Encoding         string  `json:"encoding,omitempty" jsonschema:"Text encoding, defaults to UTF-8"`
	Mode             *int    `json:"mode,omitempty" jsonschema:"Unix permission digits, defaults to 755"`
	Owner            *string `json:"owner,omitempty" jsonschema:"Owner name or UID"`
	Group            *string `json:"group,omitempty" jsonschema:"Group name or GID"`
	ConnectIfMissing bool    `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFilePathsInput struct {
	SandboxID        string   `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Paths            []string `json:"paths" jsonschema:"Paths in the sandbox"`
	ConnectIfMissing bool     `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileSearchInput struct {
	SandboxID        string `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Path             string `json:"path" jsonschema:"Directory to search recursively"`
	Pattern          string `json:"pattern" jsonschema:"Filename glob pattern"`
	ConnectIfMissing bool   `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileDirectoriesInput struct {
	SandboxID        string                          `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Entries          []guestapi.OpenSandboxDirectory `json:"entries" jsonschema:"Directories to create"`
	ConnectIfMissing bool                            `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileMoveInput struct {
	SandboxID        string                     `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Entries          []guestapi.OpenSandboxMove `json:"entries" jsonschema:"Source and destination paths"`
	ConnectIfMissing bool                       `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileReplaceInput struct {
	SandboxID        string                            `json:"sandbox_id" jsonschema:"Sandbox identifier"`
	Entries          []guestapi.OpenSandboxReplacement `json:"entries" jsonschema:"Text replacements"`
	ConnectIfMissing bool                              `json:"connect_if_missing,omitempty" jsonschema:"Connect to an existing sandbox"`
}

type openSandboxFileStatus struct {
	Status string `json:"status"`
}
type openSandboxFileReadOutput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type openSandboxFileSearchOutput struct {
	Result []guestapi.OpenSandboxFileInfo `json:"result"`
}
type openSandboxFileReplaceOutput struct {
	Result []guestapi.OpenSandboxReplaceResult `json:"result"`
}

func (s *Service) openSandboxFileCall(ctx context.Context, req *mcp.CallToolRequest, id string, connect bool, input guestapi.OpenSandboxFileRequest) (guestapi.OpenSandboxFileResponse, error) {
	var output guestapi.OpenSandboxFileResponse
	err := s.callOpenSandboxGuest(ctx, req, id, connect, http.MethodPost, "/v1/opensandbox/files", input, &output)
	return output, err
}

func (s *Service) registerOpenSandboxFileTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: "file_read", Description: "Read text from a file inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileReadInput) (*mcp.CallToolResult, openSandboxFileReadOutput, error) {
			request := guestapi.OpenSandboxFileRequest{Operation: "read", Path: input.Path, Encoding: input.Encoding}
			if input.RangeHeader != nil {
				request.RangeHeader = *input.RangeHeader
			}
			result, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, request)
			return nil, openSandboxFileReadOutput{Path: result.Path, Content: result.Content}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_write", Description: "Write text to a file inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileWriteInput) (*mcp.CallToolResult, openSandboxFileStatus, error) {
			_, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{
				Operation: "write", Path: input.Path, Content: input.Content, Encoding: input.Encoding, Mode: input.Mode, Owner: input.Owner, Group: input.Group,
			})
			return nil, openSandboxFileStatus{Status: "written"}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_delete", Description: "Delete files inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFilePathsInput) (*mcp.CallToolResult, openSandboxFileStatus, error) {
			_, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "delete", Paths: input.Paths})
			return nil, openSandboxFileStatus{Status: "deleted"}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_search", Description: "Recursively search for filesystem entries by filename glob."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileSearchInput) (*mcp.CallToolResult, openSandboxFileSearchOutput, error) {
			response, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "search", Path: input.Path, Pattern: input.Pattern})
			if response.Entries == nil {
				response.Entries = []guestapi.OpenSandboxFileInfo{}
			}
			return nil, openSandboxFileSearchOutput{Result: response.Entries}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_create_directories", Description: "Create directories in a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileDirectoriesInput) (*mcp.CallToolResult, openSandboxFileStatus, error) {
			_, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "create_directories", Directories: input.Entries})
			return nil, openSandboxFileStatus{Status: "created"}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_delete_directories", Description: "Delete directories and their contents in a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFilePathsInput) (*mcp.CallToolResult, openSandboxFileStatus, error) {
			_, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "delete_directories", Paths: input.Paths})
			return nil, openSandboxFileStatus{Status: "deleted"}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_move", Description: "Move or rename filesystem entries inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileMoveInput) (*mcp.CallToolResult, openSandboxFileStatus, error) {
			_, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "move", Moves: input.Entries})
			return nil, openSandboxFileStatus{Status: "moved"}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "file_replace_contents", Description: "Replace matching text in files inside a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, input openSandboxFileReplaceInput) (*mcp.CallToolResult, openSandboxFileReplaceOutput, error) {
			response, err := s.openSandboxFileCall(ctx, req, input.SandboxID, input.ConnectIfMissing, guestapi.OpenSandboxFileRequest{Operation: "replace", Replacements: input.Entries})
			if response.Replacements == nil {
				response.Replacements = []guestapi.OpenSandboxReplaceResult{}
			}
			return nil, openSandboxFileReplaceOutput{Result: response.Replacements}, err
		})
}

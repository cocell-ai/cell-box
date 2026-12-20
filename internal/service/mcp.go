package service

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpBodyLimit = 1 << 20

func (s *Service) newMCPHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "cellbox", Version: "1"}, nil)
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

package main

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type httpRequestKey struct{}
type mcpOriginKey struct{}

// The SDK detaches RPC contexts from HTTP cancellation. Each stateless
// session belongs to one HTTP request. Preserve its lifetime across detach.
func newMCPHandler(m *mcp.Server) http.Handler {
	return newMCPHandlerForOrigin(m, "")
}

func newMCPHandlerForOrigin(m *mcp.Server, origin string) http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), httpRequestKey{}, r.Context())
		ctx = context.WithValue(ctx, mcpOriginKey{}, origin)
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Respect both RPC cancellation and a dropped HTTP connection. Async task
// workers start with a background context and intentionally outlive submit.
func dispatchContext(ctx context.Context) (context.Context, context.CancelFunc) {
	request, ok := ctx.Value(httpRequestKey{}).(context.Context)
	if !ok {
		return ctx, func() {}
	}
	child, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(request, cancel)
	if request.Err() != nil {
		cancel()
	}
	return child, func() {
		stop()
		cancel()
	}
}

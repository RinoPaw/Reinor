package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RinoPaw/Reinor/internal/oauthlocal"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestParseAlternateEntries(t *testing.T) {
	const primary = "127.0.0.1:18889"
	const origin = "https://gateway.example.org"
	valid := `[{"origin":"https://backup.example.com","listen":"127.0.0.1:18890"},{"origin":"https://other.example.com","listen":"127.0.0.1:18891"}]`
	if entries, err := parseAlternateEntries(valid, primary, origin); err != nil || len(entries) != 2 {
		t.Fatalf("valid config failed: %v", err)
	}
	for _, invalid := range []string{
		`null`,
		`[{"origin":"https://gateway.example.org","listen":"127.0.0.1:18890"}]`,
		`[{"origin":"https://backup.example.com","listen":"0.0.0.0:18890"}]`,
		`[{"origin":"https://backup.example.com","listen":"127.0.0.1:18889"}]`,
		`[{"origin":"https://backup.example.com","listen":"127.0.0.1:0"}]`,
		`[{"origin":"https://backup.example.com","listen":"127.0.0.1:18890","extra":true}]`,
		`[{"origin":"https://backup.example.com","listen":"127.0.0.1:18890"},{"origin":"https://backup.example.com","listen":"127.0.0.1:18891"}]`,
		`[{"origin":"https://backup.example.com","listen":"127.0.0.1:18890"},{"origin":"https://other.example.com","listen":"127.0.0.1:18890"}]`,
	} {
		if _, err := parseAlternateEntries(invalid, primary, origin); err == nil {
			t.Fatalf("accepted invalid config %s", invalid)
		}
	}
}

func TestAlternateMuxScope(t *testing.T) {
	login, err := oauthlocal.NewForOrigin(strings.Repeat("s", 48), filepath.Join(t.TempDir(), "clients.json"), "https://backup.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mux := alternateMCPMux(login, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("unauthenticated MCP request dispatched") }), nil)
	for path, want := range map[string]int{"/healthz": 200, "/mcp": 401, "/.well-known/oauth-authorization-server": 200, "/agent/ws": 404, "/agent/join": 404, "/transfer/v2/test": 404, "/": 404} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Fatalf("%s: got %d want %d", path, rec.Code, want)
		}
	}
}

func TestTransferEntryURL(t *testing.T) {
	const canonical = "https://main.example.com"
	const alias = "https://backup.example.com"
	row := v2Record{URL: canonical + v2Prefix + "stage/id/fake-capability"}
	ctx := context.WithValue(context.Background(), mcpOriginKey{}, alias)
	if got := transferEntryURL(ctx, canonical, row).URL; got != alias+v2Prefix+"stage/id/fake-capability" {
		t.Fatal("configured alternate URL not used")
	}
	if got := transferEntryURL(context.Background(), canonical, row).URL; got != row.URL {
		t.Fatal("primary URL changed")
	}
}

func TestMCPEntryOriginPropagatesToTool(t *testing.T) {
	const alias = "https://backup.example.com"
	m := mcp.NewServer(&mcp.Implementation{Name: "entry-fixture", Version: "1"}, nil)
	mcp.AddTool(m, &mcp.Tool{Name: "check_origin", Description: "Fixture checking listener-bound context"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		origin, _ := ctx.Value(mcpOriginKey{}).(string)
		return result(map[string]string{"origin": origin}, false), nil, nil
	})
	server := httptest.NewServer(newMCPHandlerForOrigin(m, alias))
	defer server.Close()
	got := testJoinMCP(t, server.URL, "check_origin", map[string]any{})
	if got["origin"] != alias {
		t.Fatal("MCP SDK did not preserve configured entry origin")
	}
}

func TestAlternateBindFailureKeepsPrimary(t *testing.T) {
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	temp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := temp.Addr().String()
	temp.Close()
	primary := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	other := &http.Server{Addr: held.Addr().String(), Handler: http.NotFoundHandler()}
	defer primary.Close()
	done := make(chan error, 1)
	go func() { done <- serveMCPListeners([]*http.Server{primary, other}) }()
	// Wait only for a bounded interval and use an actual HTTP response.
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		res, err := client.Get("http://" + addr)
		if err == nil {
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Fatal("primary response incorrect")
			}
			return
		}
		select {
		case err := <-done:
			t.Fatalf("primary stopped: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("primary did not start")
}

func TestAlternateHTTPS(t *testing.T) {
	h := alternateHTTPS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		proto []string
		want  int
	}{{nil, 403}, {[]string{"http"}, 403}, {[]string{"https", "http"}, 403}, {[]string{"https"}, 204}} {
		req := httptest.NewRequest("GET", "/authorize", nil)
		req.Header["X-Forwarded-Proto"] = tc.proto
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(tc, w.Code)
		}
	}
}

func TestConfiguredPrimary(t *testing.T) {
	const origin = "https://tenant.example.net"
	for _, tc := range []struct{ public, mcp, want string }{
		{origin, "", origin}, {"", origin, origin}, {"https://files.example.net", origin, origin},
		{"", "", ""}, {"", "http://wrong.example.net", ""}, {origin, "https://user@wrong.example.net", ""},
	} {
		got, err := primaryOrigin(tc.public, tc.mcp)
		if (err != nil) != (tc.want == "") || got != tc.want {
			t.Fatalf("%+v: %q, %v", tc, got, err)
		}
	}
	login, err := oauthlocal.NewPrimary(strings.Repeat("o", 48), filepath.Join(t.TempDir(), "primary.json"), origin)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/.well-known/oauth-authorization-server", nil)
	req.Host = "unrelated.example.net"
	req.Header.Set("X-Forwarded-Host", req.Host)
	rec := httptest.NewRecorder()
	login.ServerMetadata(rec, req)
	if !strings.Contains(rec.Body.String(), origin+"/authorize") || strings.Contains(rec.Body.String(), req.Host) {
		t.Fatal("unexpected primary issuer")
	}
}

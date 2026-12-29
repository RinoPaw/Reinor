package oauthlocal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAlternateOriginIsolation(t *testing.T) {
	const alias = "https://backup.example.com"
	owner := strings.Repeat("t", 48)
	dir := t.TempDir()
	main, err := newTestPrimary(owner, filepath.Join(dir, "primary.json"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewForOrigin(owner, filepath.Join(dir, "backup.json"), alias)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately identical client ID, to test origin and signing separation.
	main.clients["same"] = Client{ID: "same"}
	other.clients["same"] = Client{ID: "same"}
	a, err := main.issue("same", "access", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, err := other.issue("same", "access", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !main.ValidAccess(a) || !other.ValidAccess(b) || main.ValidAccess(b) || other.ValidAccess(a) {
		t.Fatal("tokens must only be accepted by the originating issuer")
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{"", 401}, {a, 401}, {owner, 401}, {b, 204}} {
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Host = "untrusted.example.net"
		req.Header.Set("X-Forwarded-Host", "untrusted.example.net")
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		other.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("expected %d got %d", tc.want, rec.Code)
		}
		if tc.want == 401 && !strings.Contains(rec.Header().Get("WWW-Authenticate"), alias+"/.well-known/oauth-protected-resource/mcp") {
			t.Fatal("challenge was not bound to configured origin")
		}
	}
	req := httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/mcp", nil)
	req.Header.Set("X-Forwarded-Host", "untrusted.example.net")
	rec := httptest.NewRecorder()
	other.ResourceMetadata(rec, req)
	var metadata struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metadata); err != nil || metadata.Resource != alias+"/mcp" || len(metadata.Servers) != 1 || metadata.Servers[0] != alias {
		t.Fatal("incorrect origin metadata")
	}
}

func TestValidateOrigin(t *testing.T) {
	for _, good := range []string{Origin, "https://backup.example.com", "https://mcp-1.example.com"} {
		if err := ValidateOrigin(good); err != nil {
			t.Fatalf("valid origin: %v", err)
		}
	}
	for _, bad := range []string{"", "http://backup.example.com", "https://backup.example.com/", "https://backup.example.com/path", "https://u@backup.example.com", "https://backup.example.com?", "https://backup.example.com#", "https://backup.example.com:443", "https://*.example.com", "https://127.0.0.1", "https://foo..example.com", "https://BACKUP.example.com"} {
		if err := ValidateOrigin(bad); err == nil {
			t.Fatalf("accepted invalid input %q", bad)
		}
	}
}

func TestEntryParameters(t *testing.T) {
	for k, want := range map[string]string{"resource": Resource, "scope": Scope} {
		if !matchesEntry(url.Values{}, k, want) || !matchesEntry(url.Values{k: {want}}, k, want) {
			t.Fatalf("valid %s rejected", k)
		}
		for _, v := range [][]string{{""}, {"other"}, {want, "other"}, {want, want}} {
			if matchesEntry(url.Values{k: v}, k, want) {
				t.Fatalf("invalid %s accepted", k)
			}
		}
	}
}

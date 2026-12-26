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

func TestMCPChallengeAndRefresh(t *testing.T) {
	owner := strings.Repeat("o", 48)
	s, err := newTestPrimary(owner, filepath.Join(t.TempDir(), "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.clients["client"] = Client{ID: "client"}
	issue := func(id, kind string, ttl time.Duration) string {
		t.Helper()
		token, err := s.issue(id, kind, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	expired := issue("client", "access", -time.Minute)
	current := issue("client", "access", time.Hour)
	refresh := issue("client", "refresh", time.Hour)
	unknown := issue("removed", "access", time.Hour)
	calls := 0
	handler := s.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal := Principal(r.Context())
		issuers := Authorities{s.origin: s}
		if !issuers.Active(principal) || strings.Contains(principal, owner) {
			t.Fatal("missing or invalid principal")
		}
		if strings.HasSuffix(principal, "#client") {
			delete(s.clients, "client")
			if issuers.Active(principal) {
				t.Fatal("removed OAuth client still authorized")
			}
			s.clients["client"] = Client{ID: "client"}
		}
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	check := func(reason string, values ...string) {
		t.Helper()
		before := calls
		req := httptest.NewRequest("POST", "/mcp", nil)
		for _, v := range values {
			req.Header.Add("Authorization", v)
		}
		if _, got := s.authenticate(req.Header); got != reason {
			t.Fatalf("incorrect classification for %q", reason)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		challenge := rec.Header().Get("WWW-Authenticate")
		if reason == "" {
			if rec.Code != 200 || calls != before+1 || challenge != "" {
				t.Fatal("valid request must dispatch exactly once")
			}
			return
		}
		if calls != before || rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(challenge, Metadata) || !strings.Contains(challenge, Scope) {
			t.Fatal("invalid challenge or dispatch")
		}
		wantError := reason != "missing" && reason != "scheme"
		if strings.Contains(challenge, `error="invalid_token"`) != wantError {
			t.Fatal("wrong OAuth challenge")
		}
	}
	check("missing")
	check("scheme", "Basic rejected")
	check("duplicate", "Bearer "+current, "Bearer "+owner)
	check("empty", "Bearer ")
	check("malformed", "Bearer bad")
	check("expired", "Bearer "+expired)
	check("claims", "Bearer "+refresh)
	check("unknown_client", "Bearer "+unknown)
	check("signature", "Bearer x.y.z")
	check("", "Bearer "+owner)
	check("", "bearer   "+current)

	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {"client"}, "refresh_token": {refresh}}
	req := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Token(rec, req)
	var result struct {
		Access string `json:"access_token"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Access == "" {
		t.Fatal("refresh failed")
	}
	check("", "Bearer "+result.Access)
	check("expired", "Bearer "+expired)
	check("", "Bearer "+current)
}

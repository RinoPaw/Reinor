package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/oauthlocal"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Use a new local registry and synthetic owner for the entire DCR + PKCE
// flow. No OpenAI account, production data or network service is involved.
func TestTunnelOAuthWithEvents(t *testing.T) {
	dir := t.TempDir()
	owner := strings.Repeat("t", 48)
	const issuer = "https://tunnel.example.org"
	const callback = "https://client.example.org/complete"
	primary, err := oauthlocal.NewPrimary(owner, filepath.Join(dir, "main.json"), "https://primary.example.org")
	if err != nil {
		t.Fatal(err)
	}
	authorities := oauthlocal.Authorities{"https://primary.example.org": primary}
	store, err := events.Open(filepath.Join(dir, "events.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := events.NewDispatcher(store, events.WithHTTPClient(http.DefaultClient))
	d.Authorized = authorities.Active
	d.AllowPrivateCallbacks = true
	receiver := startCallback(t)
	m := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	registerEventMethods(m, d)
	tunnel, err := tunnelMCPServer(alternateEntry{Origin: issuer, Listen: "127.0.0.1:18891"}, owner, dir, m, nil, false, authorities)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(tunnel.Handler)
	defer local.Close()
	main := httptest.NewServer(primary.Protect(newMCPHandler(m)))
	defer main.Close()
	call := func(base, path, contentType, body, bearer string, status int) []byte {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		req.Header.Set("Accept", "application/json,text/event-stream")
		req.Header.Set("Content-Type", contentType)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s %s: want %d got %d", method, req.URL.Path, status, res.StatusCode)
		}
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	rpc := func(base, method string, params any, bearer string, status int) []byte {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		body := call(base, "/mcp", "application/json", string(raw), bearer, status)
		if status == 200 && !bytes.Contains(body, []byte(`"result"`)) {
			t.Fatalf("RPC %s failed", method)
		}
		return body
	}
	rpc(local.URL, "events/list", map[string]any{}, owner, 401)
	rpc(local.URL, "events/list", map[string]any{}, "", 401)
	meta := call(local.URL, "/.well-known/oauth-protected-resource/mcp", "", "", "", 200)
	if !bytes.Contains(meta, []byte(issuer+"/mcp")) {
		t.Fatal("incorrect resource metadata")
	}
	registration, _ := json.Marshal(map[string]any{"redirect_uris": []string{callback}, "token_endpoint_auth_method": "none"})
	var cl struct {
		ID string `json:"client_id"`
	}
	if err = json.Unmarshal(call(local.URL, "/register", "application/json", string(registration), "", 201), &cl); err != nil || cl.ID == "" {
		t.Fatal("DCR failed")
	}
	verifier := strings.Repeat("a", 64)
	digest := sha256.Sum256([]byte(verifier))
	params := url.Values{"response_type": {"code"}, "redirect_uri": {callback}, "client_id": {cl.ID}, "scope": {oauthlocal.Scope}, "resource": {issuer + "/mcp"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}}
	page := call(local.URL, "/authorize?"+params.Encode(), "", "", "", 200)
	id := regexp.MustCompile(`name="request_id" value="([^"]+)"`).FindSubmatch(page)
	if len(id) != 2 {
		t.Fatal("missing consent page")
	}
	form := "application/x-www-form-urlencoded"
	consent := call(local.URL, "/authorize", form, url.Values{"request_id": {string(id[1])}, "owner_token": {owner}}.Encode(), "", 200)
	code := regexp.MustCompile(`[?&]code=([A-Za-z0-9_-]+)`).FindStringSubmatch(html.UnescapeString(string(consent)))
	if len(code) != 2 {
		t.Fatal("missing code")
	}
	grant := url.Values{"grant_type": {"authorization_code"}, "redirect_uri": {callback}, "client_id": {cl.ID}, "code_verifier": {verifier}, "code": {code[1]}, "resource": {issuer + "/mcp"}}
	var token struct {
		Value string `json:"access_token"`
	}
	if err = json.Unmarshal(call(local.URL, "/token", form, grant.Encode(), "", 200), &token); err != nil || token.Value == "" {
		t.Fatal("token exchange failed")
	}
	rpc(main.URL, "events/list", map[string]any{}, token.Value, 401)
	rpc(local.URL, "events/list", map[string]any{}, token.Value, 200)
	delivery := map[string]any{"mode": "webhook", "url": receiver.server.URL, "secret": testSecretValue()}
	sub := map[string]any{"name": events.AgentMessage, "delivery": delivery}
	rpc(local.URL, "events/subscribe", sub, token.Value, 200)
	delete(delivery, "secret")
	rpc(main.URL, "events/unsubscribe", sub, owner, 200)
	if records := d.Subscriptions(); len(records) != 1 || records[0].Owner != issuer+"#"+cl.ID {
		t.Fatal("subscription is not bound to registering client and issuer")
	}
	rpc(local.URL, "events/unsubscribe", sub, token.Value, 200)
	if len(d.Subscriptions()) != 0 {
		t.Fatal("unsubscribe failed")
	}
}

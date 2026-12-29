package oauthlocal

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	authBasic = "client_secret_basic"
	authPost  = "client_secret_post"
	authNone  = "none"
)

// Only confidential clients have an Auth record. Secrets are 32 random bytes
// encoded as base64url. The plaintext is returned only at registration.
type ClientAuth struct {
	Method string `json:"method"`
	Digest []byte `json:"sha256"`
}

func (s *Server) Register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		oauthError(w, 405, "invalid_request")
		return
	}
	var req struct {
		Redirects []string        `json:"redirect_uris"`
		Name      string          `json:"client_name"`
		Method    json.RawMessage `json:"token_endpoint_auth_method"`
	}
	// Accept extension metadata, but reject trailing input and oversized requests.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil || json.Unmarshal(body, &req) != nil {
		oauthError(w, 400, "invalid_client_metadata")
		return
	}
	if len(req.Redirects) == 0 || len(req.Redirects) > 8 {
		oauthError(w, 400, "invalid_redirect_uri")
		return
	}
	for _, uri := range req.Redirects {
		if !validCallback(uri) {
			oauthError(w, 400, "invalid_redirect_uri")
			return
		}
	}
	method := authBasic // RFC 7591 section 2
	if req.Method != nil {
		method = ""
		if json.Unmarshal(req.Method, &method) != nil || (method != authBasic && method != authPost && method != authNone) {
			oauthError(w, 400, "invalid_client_metadata")
			return
		}
	}
	if len(req.Name) > 160 {
		req.Name = req.Name[:160]
	}
	id, err := random("mcp_")
	if err != nil {
		oauthError(w, 500, "server_error")
		return
	}
	client := Client{ID: id, Redirects: req.Redirects, Name: req.Name}
	response := map[string]any{
		"client_id": id, "client_id_issued_at": time.Now().Unix(),
		"redirect_uris": client.Redirects, "client_name": client.Name,
		"token_endpoint_auth_method": method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"}, "scope": Scope,
	}
	if method != authNone {
		secret, err := random("")
		if err != nil {
			oauthError(w, 500, "server_error")
			return
		}
		digest := sha256.Sum256([]byte(secret))
		client.Auth = &ClientAuth{Method: method, Digest: digest[:]}
		response["client_secret"] = secret
		response["client_secret_expires_at"] = 0
	}
	s.mu.Lock()
	next := make(map[string]Client, len(s.clients)+1)
	for k, v := range s.clients {
		next[k] = v
	}
	next[id] = client
	err = s.saveClients(next)
	s.mu.Unlock()
	if err != nil {
		oauthError(w, 500, "server_error")
		return
	}
	jsonReply(w, 201, response)
}

// Authenticate before reading or consuming a grant. Never infer the allowed
// method from a request alone or accept credentials from URL parameters.
func (s *Server) authenticateClient(r *http.Request) (string, bool) {
	form := r.PostForm
	headers := r.Header.Values("Authorization")
	if len(headers) > 1 || len(form["client_id"]) > 1 || len(form["client_secret"]) > 1 {
		return "", false
	}
	id := form.Get("client_id")
	method, secret := authNone, ""
	if len(headers) == 1 {
		user, pass, ok := r.BasicAuth()
		if !ok || form.Has("client_secret") {
			return "", false
		}
		user, e1 := url.QueryUnescape(user)
		pass, e2 := url.QueryUnescape(pass)
		if e1 != nil || e2 != nil || (form.Has("client_id") && user != id) {
			return "", false
		}
		id, secret, method = user, pass, authBasic
	} else if form.Has("client_secret") {
		method, secret = authPost, form.Get("client_secret")
	}
	if id == "" {
		return "", false
	}
	s.mu.Lock()
	client, ok := s.clients[id]
	s.mu.Unlock()
	if !ok {
		return "", false
	}
	if client.Auth == nil {
		return id, method == authNone
	}
	if method == authNone || method != client.Auth.Method || secret == "" {
		return "", false
	}
	digest := sha256.Sum256([]byte(secret))
	return id, subtle.ConstantTimeCompare(client.Auth.Digest, digest[:]) == 1
}

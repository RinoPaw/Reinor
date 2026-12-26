package oauthlocal

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"
)

var (
	errInvalid   = errors.New("malformed")
	errSignature = errors.New("signature")
	errClaims    = errors.New("claims")
	errExpired   = errors.New("expired")
	errClient    = errors.New("unknown_client")
)

type principalKey struct{}

// Principal is the configured issuer and OAuth client, never the access
// token itself. It remains stable when a client refreshes its credentials.
func Principal(ctx context.Context) string {
	value, _ := ctx.Value(principalKey{}).(string)
	return value
}

// Authorities contains only the issuers mounted at gateway startup.
type Authorities map[string]*Server

func (a Authorities) Active(principal string) bool {
	issuer, id, ok := strings.Cut(principal, "#")
	s := a[issuer]
	if !ok || s == nil {
		return false
	}
	if id == "" {
		return s.primary
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok = s.clients[id]
	return ok
}

// Return only fixed labels. Never log credentials, request bodies or parser errors.
func (s *Server) authenticate(h http.Header) (principal, reason string) {
	values := h.Values("Authorization")
	if len(values) == 0 {
		return "", "missing"
	}
	if len(values) != 1 {
		return "", "duplicate"
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", "scheme"
	}
	value = strings.TrimLeft(value, " ")
	if value == "" {
		return "", "empty"
	}
	if s.primary && subtle.ConstantTimeCompare([]byte(value), s.owner) == 1 {
		return s.origin + "#", ""
	}
	clientID, err := s.verify(value, "access")
	switch err {
	case nil:
		return s.origin + "#" + clientID, ""
	case errExpired, errClaims, errClient, errSignature:
		return "", err.Error()
	default:
		return "", errInvalid.Error()
	}
}

// Protect validates every HTTP request before dispatch. A discovery request
// without credentials needs a bare challenge. A failed bearer attempt needs
// RFC 6750 invalid_token so clients can refresh without re-enrolling a device.
func (s *Server) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, reason := s.authenticate(r.Header)
		if reason == "" {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
			return
		}
		client := "other"
		switch ua := r.UserAgent(); ua {
		case "Google", "openai-mcp/1.0.0", "Kimi-MCP-OAuth/1.0", "Python-urllib/3.12":
			client = ua
		}
		log.Printf("mcp status=401 client=%s reason=%s", client, reason)
		challenge := `Bearer resource_metadata="` + s.metadata + `", scope="` + Scope + `"`
		message := "OAuth authorization required"
		if reason != "missing" && reason != "scheme" {
			challenge += `, error="invalid_token"`
			message = "Invalid access token. Refresh the token before retrying. Request was not dispatched."
		}
		w.Header().Set("WWW-Authenticate", challenge)
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, message, http.StatusUnauthorized)
	})
}

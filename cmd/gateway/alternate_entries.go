package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/RinoPaw/Reinor/internal/oauthlocal"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// An alternate entry has its own explicitly configured public origin and a
// dedicated loopback listener. No request header can select the OAuth issuer.
type alternateEntry struct {
	Origin string `json:"origin"`
	Listen string `json:"listen"`
}

func parseAlternateEntries(raw, primaryListen, primaryOrigin string) ([]alternateEntry, error) {
	if raw == "" {
		return nil, nil
	}
	var entries []alternateEntry
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil || !json.Valid([]byte(raw)) || entries == nil {
		return nil, errors.New("REINOR_MCP_ALT_ENTRIES must be a JSON array of origin/listen objects")
	}
	origins := map[string]bool{primaryOrigin: true}
	listens := map[string]bool{primaryListen: true}
	for _, entry := range entries {
		if err := oauthlocal.ValidateOrigin(entry.Origin); err != nil {
			return nil, err
		}
		host, port, err := net.SplitHostPort(entry.Listen)
		if err != nil || host != "127.0.0.1" || port == "" {
			return nil, errors.New("alternate MCP entry must use an explicit IPv4 loopback listener")
		}
		addr, err := net.ResolveTCPAddr("tcp4", entry.Listen)
		if err != nil || addr.Port == 0 || entry.Listen != addr.String() {
			return nil, errors.New("alternate MCP listener must have a canonical numeric port")
		}
		if origins[entry.Origin] || listens[entry.Listen] {
			return nil, errors.New("duplicate MCP origin or listener")
		}
		origins[entry.Origin], listens[entry.Listen] = true, true
	}
	return entries, nil
}

func alternateMCPMux(login *oauthlocal.Server, handler http.Handler, transfers http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	login.InstallRoutes(mux)
	mux.Handle("/mcp", login.Protect(handler))
	if transfers != nil {
		mux.Handle(v2Prefix, transfers)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

// Only the trusted ingress may proxy to this loopback listener. Never
// derive the issuer from forwarded headers or serve consent over HTTP.
func alternateHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if values := r.Header.Values("X-Forwarded-Proto"); len(values) != 1 || values[0] != "https" {
			http.Error(w, "HTTPS required", http.StatusForbidden)
			return
		}
		w.Header().Set("Strict-Transport-Security", "max-age=86400")
		next.ServeHTTP(w, r)
	})
}

func alternateMCPServers(entries []alternateEntry, owner, registryDir string, m *mcp.Server, primaryMux *http.ServeMux, transfersEnabled bool, issuers oauthlocal.Authorities) ([]*http.Server, error) {
	servers := make([]*http.Server, 0, len(entries))
	for _, entry := range entries {
		// Avoid deriving a filesystem path from a host name. Each issuer keeps
		// distinct client registrations; the primary registry is untouched.
		id := sha256.Sum256([]byte(entry.Origin))
		login, err := oauthlocal.NewForOrigin(owner, filepath.Join(registryDir, fmt.Sprintf("oauth-clients-%x.json", id)), entry.Origin)
		if err != nil {
			return nil, err
		}
		issuers[entry.Origin] = login
		var transfers http.Handler
		if transfersEnabled {
			transfers = primaryMux
		}
		mux := alternateMCPMux(login, newMCPHandlerForOrigin(m, entry.Origin), transfers)
		servers = append(servers, &http.Server{Addr: entry.Listen, Handler: alternateHTTPS(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second})
	}
	return servers, nil
}

// parseTunnelEntry reads the optional OpenAI Secure MCP Tunnel entry:
// one JSON object {"origin": ..., "listen": "127.0.0.1:<port>"}. Unset
// means no tunnel listener and zero behaviour change. The entry reuses
// the alternate-entry validation (explicit HTTPS origin, loopback-only
// listener, no duplicates) but gets its own listener without the
// alternateHTTPS X-Forwarded-Proto requirement: tunnel-client connects
// over plain HTTP loopback as a local process, and the tunnel itself is
// the authenticated ingress. The /mcp route on it is still OAuth
// protected, exactly like every other entry.
func parseTunnelEntry(raw, primaryListen string, alternates []alternateEntry, primaryOrigin string) (*alternateEntry, error) {
	if raw == "" {
		return nil, nil
	}
	var entry alternateEntry
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entry); err != nil || !json.Valid([]byte(raw)) {
		return nil, errors.New("REINOR_OPENAI_TUNNEL must be a JSON object with origin/listen")
	}
	if err := oauthlocal.ValidateOrigin(entry.Origin); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(entry.Listen)
	if err != nil || host != "127.0.0.1" || port == "" {
		return nil, errors.New("OpenAI tunnel entry must use an explicit IPv4 loopback listener")
	}
	addr, err := net.ResolveTCPAddr("tcp4", entry.Listen)
	if err != nil || addr.Port == 0 || entry.Listen != addr.String() {
		return nil, errors.New("OpenAI tunnel listener must have a canonical numeric port")
	}
	if entry.Origin == primaryOrigin || entry.Listen == primaryListen {
		return nil, errors.New("duplicate MCP origin or listener")
	}
	for _, other := range alternates {
		if entry.Origin == other.Origin || entry.Listen == other.Listen {
			return nil, errors.New("duplicate MCP origin or listener")
		}
	}
	return &entry, nil
}

// tunnelMCPServer builds the loopback listener for tunnel-client. Unlike
// alternate entries it does not require X-Forwarded-Proto: https, because
// the peer is the local tunnel-client process, not a TLS-terminating proxy.
func tunnelMCPServer(entry alternateEntry, owner, registryDir string, m *mcp.Server, primaryMux *http.ServeMux, transfersEnabled bool, issuers oauthlocal.Authorities) (*http.Server, error) {
	id := sha256.Sum256([]byte(entry.Origin))
	login, err := oauthlocal.NewForOrigin(owner, filepath.Join(registryDir, fmt.Sprintf("oauth-clients-%x.json", id)), entry.Origin)
	if err != nil {
		return nil, err
	}
	issuers[entry.Origin] = login
	var transfers http.Handler
	if transfersEnabled {
		transfers = primaryMux
	}
	mux := alternateMCPMux(login, newMCPHandlerForOrigin(m, entry.Origin), transfers)
	return &http.Server{Addr: entry.Listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}, nil
}

// The primary listener is authoritative. A failed alternate bind or
// listener must never take down working primary access.
func serveMCPListeners(servers []*http.Server) error {
	if len(servers) == 0 {
		return errors.New("missing primary MCP listener")
	}
	primary, err := net.Listen("tcp", servers[0].Addr)
	if err != nil {
		return err
	}
	defer primary.Close()
	for _, server := range servers[1:] {
		listener, err := net.Listen("tcp", server.Addr)
		if err != nil {
			log.Printf("alternate MCP listener unavailable: %s: %v", server.Addr, err)
			continue
		}
		defer listener.Close()
		defer server.Close()
		go func(server *http.Server, listener net.Listener) {
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("alternate MCP listener stopped: %s: %v", server.Addr, err)
			}
		}(server, listener)
	}
	return servers[0].Serve(primary)
}

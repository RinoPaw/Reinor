package upgrade

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSignedHTTPSStage(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	bin := []byte("candidate")
	hash := sha256.Sum256(bin)
	dir := t.TempDir()
	m := Manifest{Release: "v2", Role: "agent", OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(bin)), SHA: hex.EncodeToString(hash[:]), Sequence: 2}
	b, _ := json.Marshal(m)
	sig := hex.EncodeToString(ed25519.Sign(key, b))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-test" {
			w.WriteHeader(401)
			return
		}
		switch filepath.Ext(r.URL.Path) {
		case ".json":
			w.Write(b)
		case ".sig":
			w.Write([]byte(sig))
		case ".bin":
			w.Write(bin)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	t.Setenv("REINOR_RELEASE_TOKEN", "local-test")
	c := Config{Role: "agent", PublicKey: hex.EncodeToString(pub), Source: server.URL}
	ctx := context.Background()
	target, e := plan(ctx, c, "v2", 1)
	if e != nil || target != m {
		t.Fatal(e)
	}
	if e = stage(ctx, dir, c, m); e != nil || !intact(dir, m) {
		t.Fatal(e)
	}
	m.SHA = hex.EncodeToString(make([]byte, 32))
	if e = stage(ctx, t.TempDir(), c, m); e == nil {
		t.Fatal("corrupt artifact accepted")
	}
}

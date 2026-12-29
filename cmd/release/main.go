// Command release packages one platform binary for the offline publisher.
// The seed file never goes in a release directory or command argument.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	var m upgrade.Manifest
	flag.StringVar(&m.Release, "release", "", "unique release ID")
	flag.StringVar(&m.Role, "role", "", "agent or gateway")
	flag.StringVar(&m.OS, "os", "", "linux or windows")
	flag.StringVar(&m.Arch, "arch", "", "target GOARCH")
	flag.Uint64Var(&m.Sequence, "sequence", 0, "monotonic release number")
	src := flag.String("binary", "", "compiled binary")
	out := flag.String("out", "", "release root")
	key := flag.String("seed-file", "", "protected file containing a hex Ed25519 seed")
	flag.Parse()
	if !upgrade.ValidRelease(m.Release) || m.Sequence == 0 || (*out) == "" || (m.Role != "agent" && m.Role != "gateway") || (m.OS != "windows" && m.OS != "linux") || (m.Arch != "amd64" && m.Arch != "386" && m.Arch != "arm64" && m.Arch != "arm") {
		log.Fatal("invalid release metadata")
	}
	raw, e := os.ReadFile(*key)
	if e != nil {
		log.Fatal("cannot read publisher seed")
	}
	seed, e := hex.DecodeString(strings.TrimSpace(string(raw)))
	if e != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("invalid publisher seed")
	}
	pk := ed25519.NewKeyFromSeed(seed)
	b, e := os.ReadFile(*src)
	if e != nil || len(b) == 0 || len(b) > 128<<20 {
		log.Fatal("invalid binary")
	}
	sum := sha256.Sum256(b)
	m.SHA = hex.EncodeToString(sum[:])
	m.Size = int64(len(b))
	data, e := json.Marshal(m)
	if e != nil {
		log.Fatal(e)
	}
	dir := filepath.Join(*out, m.Release)
	if e = os.MkdirAll(dir, 0755); e != nil {
		log.Fatal(e)
	}
	base := filepath.Join(dir, m.Role+"-"+m.OS+"-"+m.Arch)
	for _, part := range []struct {
		ext  string
		data []byte
	}{{".bin", b}, {".sig", []byte(hex.EncodeToString(ed25519.Sign(pk, data)))}, {".json", data}} {
		f, e := os.OpenFile(base+part.ext, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			log.Fatal(e)
		}
		if _, e = f.Write(part.data); e != nil {
			log.Fatal(e)
		}
		if e = f.Close(); e != nil {
			log.Fatal(e)
		}
	}
	log.Printf("published %s; publisher public key %x", base, pk.Public().(ed25519.PublicKey))
}

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestUpdateSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("release"))
	key := []byte(hex.EncodeToString(pub))
	signature := []byte(hex.EncodeToString(ed25519.Sign(priv, updateSignaturePayload(digest, "android", "arm64"))))
	if err := verifyUpdateSignature(key, signature, digest, "android", "arm64"); err != nil {
		t.Fatal(err)
	}
	for _, target := range [][2]string{{"linux", "arm64"}, {"android", "amd64"}} {
		if err := verifyUpdateSignature(key, signature, digest, target[0], target[1]); err == nil {
			t.Fatal("incorrect target accepted")
		}
	}
	digest[0] ^= 1
	if err := verifyUpdateSignature(key, signature, digest, "android", "arm64"); err == nil {
		t.Fatal("modified digest accepted")
	}
	if err := verifyUpdateSignature([]byte("bad"), signature, digest, "android", "arm64"); err == nil {
		t.Fatal("invalid key accepted")
	}
}

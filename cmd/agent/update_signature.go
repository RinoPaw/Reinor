package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// The publisher signs a platform-bound digest, never an arbitrary URL.
// The public key must be provisioned locally through a trusted channel,
// independently of the artifact and its detached signature.
func updateSignaturePayload(digest [sha256.Size]byte, goos, goarch string) []byte {
	return []byte("reinor-update-v1\n" + goos + "\n" + goarch + "\n" + hex.EncodeToString(digest[:]) + "\n")
}

func verifyUpdateSignature(keyText, signatureText []byte, digest [sha256.Size]byte, goos, goarch string) error {
	key, err := hex.DecodeString(strings.TrimSpace(string(keyText)))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("invalid trusted Ed25519 public key")
	}
	signature, err := hex.DecodeString(strings.TrimSpace(string(signatureText)))
	if err != nil || len(signature) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 release signature")
	}
	if !ed25519.Verify(ed25519.PublicKey(key), updateSignaturePayload(digest, goos, goarch), signature) {
		return errors.New("release signature verification failed")
	}
	return nil
}

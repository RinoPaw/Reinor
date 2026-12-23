package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RinoPaw/Reinor/internal/fileops"
	"github.com/RinoPaw/Reinor/internal/wire"
)

func TestDeliverBatch(t *testing.T) {
	dir := t.TempDir()
	var files []fileops.File
	payloads := [][]byte{[]byte("# 你好\r\n"), []byte("new"), {0, 1, 255}, []byte("corrupt"), {}}
	for i, name := range []string{"notes.md", "keep", "image.bin", "bad", "empty"} {
		files = append(files, fileops.File{Path: filepath.Join(dir, name), Data: payloads[i], SHA256: digest(payloads[i])})
	}
	files[3].SHA256 = digest(nil)
	if err := os.WriteFile(files[1].Path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	f := wire.Envelope{Type: fileops.Batch, TaskID: "batch", Data: raw}
	if got := deliverFiles(context.Background(), f, false); got.Error == "" {
		t.Fatal("temporary session accepted")
	}
	got := deliverFiles(context.Background(), f, true)
	requireOK(t, got)
	var results []fileops.Result
	if json.Unmarshal(got.Data, &results) != nil || len(results) != len(files) {
		t.Fatalf("missing receipts: %s", got.Data)
	}
	for i, r := range results {
		data, err := os.ReadFile(files[i].Path)
		switch i {
		case 1:
			if r.Error == "" || err != nil || string(data) != "old" {
				t.Fatal("overwrote existing file")
			}
		case 3:
			if r.Error == "" || !os.IsNotExist(err) {
				t.Fatal("published corrupt file")
			}
		default:
			if err != nil || !bytes.Equal(data, files[i].Data) || r.Error != "" || r.SHA256 != digest(data) || r.Size != int64(len(data)) {
				t.Fatalf("item %d: %+v, %v", i, r, err)
			}
		}
	}
	checkNoStaging(t, dir)
}

func checkNoStaging(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".reinor-transfer-") {
			t.Fatal("leaked temporary file")
		}
	}
}

type fetchTransport func(*http.Request) (*http.Response, error)

func (f fetchTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFetchHTTPS(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "archive")
	data := []byte{0, 255, 4, 55}
	client := fetchClient()
	client.Transport = fetchTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			t.Fatal("unexpected request")
		}
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: -1, Header: make(http.Header), Request: r}
		switch r.URL.Path {
		case "/redirect":
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://cdn.example.com/data")
		case "/unsafe":
			resp.StatusCode = 302
			resp.Header.Set("Location", "http://example.com/data")
		case "/large":
			resp.ContentLength = fileops.MaxFetchBytes + 1
		case "/missing":
			resp.StatusCode = 404
		}
		return resp, nil
	})
	ctx := context.Background()
	for _, route := range []string{"unsafe", "large", "missing", "wrong-hash"} {
		want := ""
		if route == "wrong-hash" {
			want = digest(nil)
		}
		_, _, err := fetchHTTPS(ctx, client, "https://example.com/"+route+"?key=private-value", path, want)
		if err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("%s: %v", route, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("unexpected publication")
		}
	}
	n, sum, err := fetchHTTPS(ctx, client, "https://example.com/redirect?key=private-value", path, "")
	got, readErr := os.ReadFile(path)
	if err != nil || readErr != nil || n != int64(len(data)) || sum != digest(data) || !bytes.Equal(got, data) {
		t.Fatalf("download: %v read: %v n=%d sha=%s", err, readErr, n, sum)
	}
	if _, _, err = fetchHTTPS(ctx, client, "https://example.com/data", path, digest(data)); err == nil {
		t.Fatal("overwrote target")
	}
	checkNoStaging(t, dir)
}

func TestFetchLimitsAndPolicy(t *testing.T) {
	for _, input := range []string{"http://example.com", "https://user@example.com", "https://example.com:8443", "file:///data", "https://example.org/#x"} {
		if fileops.ValidateFetch(input, "") == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	for _, address := range []string{"0.0.0.0", "127.0.0.1", "10.0.0.5", "169.254.169.254", "192.168.2.2", "100.64.0.1", "192.0.2.2", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "2001:db8::1", "64:ff9b::1"} {
		if publicFetchIP(netip.MustParseAddr(address)) {
			t.Fatalf("accepted %s", address)
		}
	}
	for _, address := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !publicFetchIP(netip.MustParseAddr(address)) {
			t.Fatalf("blocked public address %s", address)
		}
	}
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "large")
	if _, _, err := saveIncoming(ctx, path, strings.NewReader("12345"), 4, -1, ""); err == nil {
		t.Fatal("ignored streaming size limit")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := saveIncoming(cancelled, path, strings.NewReader("x"), 4, 1, ""); err == nil {
		t.Fatal("ignored cancellation")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("published incomplete file")
	}
	checkNoStaging(t, dir)
}

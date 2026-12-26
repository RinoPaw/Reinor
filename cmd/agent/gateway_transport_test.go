package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestGatewayDialOrder(t *testing.T) {
	primary := "gateway.example.org:443"
	backup := "192.0.2.1:443"
	for _, tc := range []struct {
		name                        string
		failFirst, failBoth, cancel bool
		want                        []string
	}{
		{"normal", false, false, false, []string{primary}},
		{"recovered", true, false, false, []string{primary, backup}},
		{"both failed", true, true, false, []string{primary, backup}},
		{"stop", true, false, true, []string{primary}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var got []string
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			firstErr := errors.New("first")
			secondErr := errors.New("second")
			conn, err := dialGatewayTLS(ctx, "tcp", primary, backup, func(c context.Context, n, addr string) (net.Conn, error) {
				if _, ok := c.Deadline(); !ok || n != "tcp" {
					t.Fatal("missing deadline or wrong network")
				}
				got = append(got, addr)
				if tc.cancel {
					cancel()
				}
				if addr == primary && tc.failFirst {
					return nil, firstErr
				}
				if tc.failBoth {
					return nil, secondErr
				}
				return a, nil
			})
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatal(got)
			}
			switch {
			case tc.cancel:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case tc.failBoth:
				if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
					t.Fatal(err)
				}
			default:
				if err != nil || conn != a {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestGatewayAddressScope(t *testing.T) {
	for _, bad := range []string{"", "localhost", "192.0.2.1:8080", "127.0.0.1", "::", "fe80::1%lo", "https://other.example"} {
		t.Setenv("REINOR_GATEWAY_FALLBACK_IP", bad)
		if configuredFallbackIP() != "" {
			t.Fatal(bad)
		}
	}
	t.Setenv("REINOR_GATEWAY_FALLBACK_IP", "192.0.2.1")
	if configuredFallbackIP() != "192.0.2.1" {
		t.Fatal("expected IP")
	}
	client := newGatewayClient("wss://gateway.example.org/agent/ws", configuredFallbackIP())
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer server.Close()
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if calls != 1 || resp.StatusCode != http.StatusFound {
		t.Fatal("redirect followed")
	}
	transport := client.Transport.(gatewayTransport).direct
	for _, addr := range []string{"gateway.example.org:80", "gateway.example.org:8443", "localhost:443", "unrelated.example:443"} {
		if _, err := transport.DialTLSContext(context.Background(), "tcp", addr); err == nil || err.Error() != "unexpected gateway dial address" {
			t.Fatal(addr, err)
		}
	}
}

func TestFallbackFollowsConfiguredEndpoint(t *testing.T) {
	const ip = "192.0.2.1"
	for _, ws := range []string{"", "ws://localhost/agent/ws", "wss://127.0.0.1/agent/ws", "wss://gateway.example.org:8443/agent/ws"} {
		if newGatewayClient(ws, ip).Transport != nil {
			t.Fatal("unexpected fallback for", ws)
		}
	}
	tr := newGatewayClient("wss://other.example.net:443/agent/ws", ip).Transport.(gatewayTransport)
	if tr.host != "other.example.net" {
		t.Fatal("wrong fallback scope")
	}
	if _, err := tr.direct.DialTLSContext(context.Background(), "tcp", "gateway.example.org:443"); err == nil || err.Error() != "unexpected gateway dial address" {
		t.Fatal("cross-origin fallback")
	}
}

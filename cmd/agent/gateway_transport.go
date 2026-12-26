package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

// An operator may set this at build time without publishing an origin IP
// in source. A process environment override (including empty) takes priority.
var gatewayFallbackIP string

func configuredFallbackIP() string {
	raw, ok := os.LookupEnv("REINOR_GATEWAY_FALLBACK_IP")
	if !ok {
		raw = gatewayFallbackIP
	}
	if raw == "" {
		return ""
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() {
		log.Print("ignoring invalid REINOR_GATEWAY_FALLBACK_IP")
		return ""
	}
	return ip.String()
}

var gatewayHTTPClient = newGatewayClient(configuredFallbackIP())

// Keep the URL, TLS identity, HTTP Host and enrollment scope fixed. Only
// retry the TCP/TLS handshake, before sending any headers or body bytes.
// The standard transport retains proxy selection: an explicit HTTPS proxy
// still handles CONNECT and never gets replaced by a direct IP route.
func newGatewayClient(ip string) *http.Client {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if ip == "" {
		return client
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "xuhuaai.top:443" {
			return nil, errors.New("unexpected gateway dial address")
		}
		cfg := &tls.Config{ServerName: "xuhuaai.top"}
		dialer := &tls.Dialer{Config: cfg}
		return dialGatewayTLS(ctx, network, addr, net.JoinHostPort(ip, "443"), dialer.DialContext)
	}
	client.Transport = gatewayTransport{transport}
	return client
}

type gatewayTransport struct{ direct *http.Transport }

func (t gatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if u.Scheme == "https" && (u.Host == "xuhuaai.top" || u.Host == "xuhuaai.top:443") {
		return t.direct.RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func dialGatewayTLS(ctx context.Context, network, addr, fallback string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	first, cancel := context.WithTimeout(ctx, 5*time.Second)
	conn, err := dial(first, network, addr)
	cancel()
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	second, stop := context.WithTimeout(ctx, 9*time.Second)
	defer stop()
	conn, secondErr := dial(second, network, fallback)
	if secondErr != nil {
		return nil, errors.Join(err, secondErr)
	}
	log.Print("Gateway connected via configured fallback IP with verified TLS")
	return conn, nil
}

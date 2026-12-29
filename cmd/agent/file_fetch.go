package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/RinoPaw/Reinor/internal/fileops"
)

// IsGlobalUnicast includes non-public special-use ranges. Only permit
// ordinary public IPv4 and currently allocated IPv6 global unicast space.
var excludedFetchNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicFetchIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, prefix := range excludedFetchNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Dial the checked numeric address directly. The original URL hostname
// remains the TLS server name. No environment proxy, cookies or Agent token.
func dialFetch(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("invalid fetch destination")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("cannot resolve source")
	}
	for _, ip := range ips {
		if !publicFetchIP(ip) {
			return nil, errors.New("non-public fetch address")
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("cannot reach source")
}

func fetchClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            dialFetch,
			DisableKeepAlives:      true,
			DisableCompression:     true,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  30 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			req.Header.Del("Referer")
			return fileops.ValidateFetch(req.URL.String(), "")
		},
	}
}

func fetchHTTPS(ctx context.Context, client *http.Client, source, path, digest string) (int64, string, error) {
	if err := fileops.ValidateFetch(source, digest); err != nil {
		return 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, fileops.FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return 0, "", errors.New("invalid source URL")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		// net/http errors can embed the complete URL including a signed query.
		return 0, "", errors.New("HTTPS download failed or destination blocked")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	return saveIncoming(ctx, path, resp.Body, fileops.MaxFetchBytes, resp.ContentLength, digest)
}

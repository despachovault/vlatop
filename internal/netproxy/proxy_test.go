package netproxy

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestIsBlockedAddr(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"10.0.0.1",
		"10.214.0.1",
		"100.64.0.5",
		"127.0.0.1",
		"169.254.169.254",
		"172.16.0.1",
		"192.168.1.1",
		"224.0.0.1",
		"240.0.0.1",
		"::",
		"::1",
		"fc00::1",
		"fd12:3456::1",
		"fe80::1",
		"ff02::1",
		"::ffff:127.0.0.1",
		"::ffff:192.168.1.10",
		"::ffff:10.0.0.2",
	}
	for _, s := range blocked {
		addr := netip.MustParseAddr(s)
		if !IsBlockedAddr(addr) {
			t.Errorf("expected %s to be blocked", s)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
		"2001:4860:4860::8888",
		"::ffff:1.1.1.1",
	}
	for _, s := range allowed {
		addr := netip.MustParseAddr(s)
		if IsBlockedAddr(addr) {
			t.Errorf("expected %s to be allowed", s)
		}
	}
}

func TestProxyBlocksPrivateConnect(t *testing.T) {
	srv := NewServer("127.0.0.1:0")

	for _, target := range []string{"127.0.0.1:22", "192.168.1.1:80", "10.214.0.1:8080", "[::1]:22", "[fe80::1]:80", "[fd00::1]:443"} {
		req := httptest.NewRequest(http.MethodConnect, "http://"+target, nil)
		req.Host = target
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("CONNECT %s: got status %d, want %d (body=%q)", target, rr.Code, http.StatusForbidden, rr.Body.String())
		}
	}
}

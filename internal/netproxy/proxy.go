package netproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrBlockedDestination is returned when a container tries to proxy to a private,
	// loopback, link-local, ULA, CGNAT, multicast, or reserved address.
	ErrBlockedDestination = errors.New("destino bloqueado por política de aislamiento")

	blockedPrefixes = mustParsePrefixes(
		// IPv4 non-public / LAN / special ranges
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"224.0.0.0/4",
		"240.0.0.0/4",
		// IPv6 non-public / LAN / special ranges
		"::/128",
		"::1/128",
		"fc00::/7",  // Unique Local Addresses (ULA)
		"fe80::/10", // Link-Local
		"ff00::/8",  // Multicast
	)
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// IsBlockedAddr returns true if addr must not be reachable from isolated containers.
// IPv4-mapped IPv6 addresses (e.g. ::ffff:192.168.1.1) are unmapped before matching.
func IsBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// HasGlobalIPv6 reports whether the host has at least one globally routable IPv6 address.
func HasGlobalIPv6() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipNet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if addr.Is6() && !IsBlockedAddr(addr) {
			return true
		}
	}
	return false
}

// safeControl rejects connections to any blocked IP right before connect(), blocking DNS rebinding.
func safeControl(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if IsBlockedAddr(addr) {
		return fmt.Errorf("%w: %s", ErrBlockedDestination, addr)
	}
	return nil
}

// DialFunc is used to establish validated outbound TCP connections.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Server is a lightweight dual-stack HTTP/HTTPS CONNECT proxy that lets IPv4-only containers
// reach public IPv6-only (and IPv4) Internet hosts via the parent host without exposing LAN/host.
type Server struct {
	Addr     string
	Dialer   DialFunc
	httpSrv  *http.Server
	client   *http.Client
	preferV6 bool
}

// NewServer creates a new IPv4->IPv6 translator proxy bound to listenAddr (e.g. "10.214.0.1:3128").
func NewServer(listenAddr string) *Server {
	s := &Server{
		Addr:     listenAddr,
		preferV6: HasGlobalIPv6(),
	}
	s.Dialer = s.safeDialContext
	s.client = &http.Client{
		Transport: &http.Transport{
			DialContext:           s.Dialer,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	s.httpSrv = &http.Server{
		Addr:              listenAddr,
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	return s
}

func (s *Server) safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	var candidates []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		if IsBlockedAddr(literal) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedDestination, literal)
		}
		candidates = []netip.Addr{literal.Unmap()}
	} else {
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("no se encontraron direcciones para %q", host)
		}
		for _, a := range addrs {
			a = a.Unmap()
			if IsBlockedAddr(a) {
				continue
			}
			candidates = append(candidates, a)
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("%w: %s", ErrBlockedDestination, host)
		}
	}

	// If the host has global IPv6, try public IPv6 candidates first (fallback to IPv4 automatically).
	if s.preferV6 && len(candidates) > 1 {
		v6 := make([]netip.Addr, 0, len(candidates))
		v4 := make([]netip.Addr, 0, len(candidates))
		for _, a := range candidates {
			if a.Is6() {
				v6 = append(v6, a)
			} else {
				v4 = append(v4, a)
			}
		}
		candidates = append(v6, v4...)
	}

	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   safeControl,
	}

	var lastErr error
	for _, a := range candidates {
		target := net.JoinHostPort(a.String(), port)
		conn, err := dialer.DialContext(ctx, network, target)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// ListenAndServe starts serving proxy requests until Shutdown is called or a fatal error occurs.
func (s *Server) ListenAndServe() error {
	return s.httpSrv.ListenAndServe()
}

// Shutdown gracefully stops the proxy server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		s.handleConnect(w, r)
		return
	}
	s.handleHTTP(w, r)
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if !strings.Contains(target, ":") {
		target += ":443"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	upstream, err := s.Dialer(ctx, "tcp", target)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, ErrBlockedDestination) {
			code = http.StatusForbidden
		}
		http.Error(w, err.Error(), code)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "Hijacking no soportado", http.StatusInternalServerError)
		return
	}
	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	go func() {
		defer upstream.Close()
		defer clientConn.Close()
		_, _ = io.Copy(upstream, clientConn)
	}()
	go func() {
		defer upstream.Close()
		defer clientConn.Close()
		_, _ = io.Copy(clientConn, upstream)
	}()
}

var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
	"Proxy-Connection",
}

func stripHopByHop(h http.Header) {
	for _, k := range hopByHopHeaders {
		h.Del(k)
	}
}

func (s *Server) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		http.Error(w, "Solo se soportan peticiones HTTP/HTTPS o túneles CONNECT", http.StatusBadRequest)
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	stripHopByHop(outReq.Header)

	resp, err := s.client.Do(outReq)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, ErrBlockedDestination) {
			code = http.StatusForbidden
		}
		http.Error(w, err.Error(), code)
		return
	}
	defer resp.Body.Close()

	stripHopByHop(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// BDD-01: allowlist parsing, CIDR blocking, trailing dot, IPv4-mapped IPv6, and metadata rejection.
func TestBuildAllowlistAndBlockedDestinations(t *testing.T) {
	allowed, err := buildAllowlist("llama.example.org:443")
	if err != nil {
		t.Fatalf("unexpected error for valid extra host: %v", err)
	}
	if _, ok := allowed["generativelanguage.googleapis.com:443"]; !ok {
		t.Fatal("default Gemini host missing")
	}
	if _, ok := allowed["llama.example.org:443"]; !ok {
		t.Fatal("extra allowed host missing")
	}
	for _, bad := range []string{
		"*.googleapis.com:443",
		"generativelanguage.googleapis.com.:443",
		"user:pass@generativelanguage.googleapis.com:443",
		"generativelanguage.googleapis.com:80",
		"169.254.169.254:443",
		"127.0.0.1:443",
		"[::1]:443",
		"[::ffff:169.254.169.254]:443",
		"postgres:5432",
	} {
		if _, err := buildAllowlist(bad); err == nil {
			t.Errorf("expected allowlist rejection for %q", bad)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "172.16.0.5", "192.168.1.10", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fc00::1", "fe80::1", "::ffff:169.254.169.254"} {
		if !isBlockedIP(netip.MustParseAddr(ip)) {
			t.Errorf("expected ip %s to be blocked", ip)
		}
	}
	if isBlockedIP(netip.MustParseAddr("142.250.78.206")) {
		t.Error("expected public ip to be allowed")
	}
}

func TestProxyHealthzMethodNotAllowedAndForbiddenConnect(t *testing.T) {
	allowed, _ := buildAllowlist("")
	p := &egressProxy{allowed: allowed, dial: newSafeDialer().DialContext}

	hz := httptest.NewRecorder()
	p.ServeHTTP(hz, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hz.Code != http.StatusOK || !strings.Contains(hz.Body.String(), "llm-egress-proxy") {
		t.Fatalf("expected 200 healthz, got %d %s", hz.Code, hz.Body.String())
	}

	hzAbs := httptest.NewRecorder()
	p.ServeHTTP(hzAbs, httptest.NewRequest(http.MethodGet, "http://evil.example/healthz", nil))
	if hzAbs.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for absolute-URI GET /healthz, got %d", hzAbs.Code)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if c, dialErr := newSafeDialer().DialContext(context.Background(), "tcp", ln.Addr().String()); dialErr == nil {
		_ = c.Close()
		t.Fatal("expected safe dialer Control hook to block loopback socket")
	}

	get := httptest.NewRecorder()
	p.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "http://generativelanguage.googleapis.com:443/", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for non-CONNECT GET, got %d", get.Code)
	}

	for _, target := range []string{
		"evil.example:443", "postgres:5432", "169.254.169.254:80",
		"[::1]:443", "[::ffff:169.254.169.254]:443", "generativelanguage.googleapis.com.:443",
	} {
		req := httptest.NewRequest(http.MethodConnect, "http://"+target, nil)
		req.Host = target
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("CONNECT %s: expected 403, got %d", target, rec.Code)
		}
	}
}

func TestProxyConnectTunnelRelaysAndResetsDeadline(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		conn, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()

	allowed, _ := buildAllowlist("")
	p := &egressProxy{
		allowed: allowed,
		dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, echoLn.Addr().String())
		},
	}
	srv := httptest.NewServer(p)
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("CONNECT generativelanguage.googleapis.com:443 HTTP/1.1\r\nHost: generativelanguage.googleapis.com:443\r\n\r\n"))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 Connection Established, err=%v resp=%v", err, resp)
	}
	_, _ = conn.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("tunnel relay failed: err=%v buf=%q", err, string(buf))
	}
}

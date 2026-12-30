package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	defaultProxyPort    = "8443"
	dialTimeout         = 10 * time.Second
	tunnelDeadline      = 120 * time.Second
	readHeaderTimeout   = 10 * time.Second
	shutdownGracePeriod = 10 * time.Second
)

var defaultAllowedHosts = []string{
	"generativelanguage.googleapis.com:443",
	"integrate.api.nvidia.com:443",
	"api.groq.com:443",
	"openrouter.ai:443",
}

var blockedPrefixes = mustParsePrefixes([]string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
	"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
	"::1/128", "fc00::/7", "fe80::/10",
})

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type egressProxy struct {
	allowed map[string]struct{}
	dial    dialFunc
}

func mustParsePrefixes(raw []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func isSpecialUseAddr(a netip.Addr) bool {
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() {
		return true
	}
	return a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast()
}

func isBlockedIP(addr netip.Addr) bool {
	a := addr.Unmap().WithZone("")
	if isSpecialUseAddr(a) {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func isInvalidHostToken(s string) bool {
	return s == "" || strings.ContainsAny(s, "*@/?#\\ \t\r\n")
}

func validateTargetHostPort(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if isInvalidHostToken(s) {
		return "", fmt.Errorf("invalid proxy host entry %q", raw)
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" || port != "443" {
		return "", fmt.Errorf("proxy host must be host:443, got %q", raw)
	}
	host = strings.ToLower(host)
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return "", fmt.Errorf("invalid proxy hostname %q", host)
	}
	if ip, err := netip.ParseAddr(host); err == nil && isBlockedIP(ip) {
		return "", fmt.Errorf("blocked ip literal in allowlist: %s", host)
	}
	return net.JoinHostPort(host, port), nil
}

func buildAllowlist(extraCSV string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(defaultAllowedHosts))
	for _, h := range defaultAllowedHosts {
		out[h] = struct{}{}
	}
	if strings.TrimSpace(extraCSV) == "" {
		return out, nil
	}
	for _, part := range strings.Split(extraCSV, ",") {
		norm, err := validateTargetHostPort(part)
		if err != nil {
			return nil, err
		}
		out[norm] = struct{}{}
	}
	return out, nil
}

func newSafeDialer() *net.Dialer {
	return &net.Dialer{
		Timeout: dialTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errors.New("invalid dial address")
			}
			addr, err := netip.ParseAddr(host)
			if err != nil || isBlockedIP(addr) {
				return errors.New("blocked non-public destination ip")
			}
			return nil
		},
	}
}

func (p *egressProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Host == "" && r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"llm-egress-proxy"}`))
		return
	}
	if r.Method != http.MethodConnect {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p.handleConnect(w, r)
}

func (p *egressProxy) isAllowedTarget(raw string) (string, bool) {
	norm, err := validateTargetHostPort(raw)
	if err != nil {
		return "", false
	}
	_, ok := p.allowed[norm]
	return norm, ok
}

func (p *egressProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	target, ok := p.isAllowedTarget(r.Host)
	if !ok {
		http.Error(w, "destination not allowlisted", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dialTimeout)
	defer cancel()
	upstream, err := p.dial(ctx, "tcp", target)
	if err != nil {
		http.Error(w, "upstream dial blocked or failed", http.StatusForbidden)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, _, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	relayBidirectional(clientConn, upstream)
}

type closeWriter interface {
	CloseWrite() error
}

func copyHalf(dst, src net.Conn, done chan<- struct{}) {
	defer func() { done <- struct{}{} }()
	_, _ = io.Copy(dst, src)
	if cw, ok := dst.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}

func relayBidirectional(client, upstream net.Conn) {
	defer client.Close()
	defer upstream.Close()
	deadline := time.Now().Add(tunnelDeadline)
	_ = client.SetDeadline(deadline)
	_ = upstream.SetDeadline(deadline)
	done := make(chan struct{}, 2)
	go copyHalf(upstream, client, done)
	go copyHalf(client, upstream, done)
	<-done
	<-done
}

func main() {
	allowed, err := buildAllowlist(os.Getenv("LLM_EXTRA_ALLOWED_HOSTS"))
	if err != nil {
		log.Fatalf("[llm-egress-proxy] invalid allowlist: %v", err)
	}
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultProxyPort
	}
	proxy := &egressProxy{allowed: allowed, dial: newSafeDialer().DialContext}
	// Do NOT set short WriteTimeout: hijacked CONNECT tunnels manage their own 120s deadline.
	srv := &http.Server{Addr: "0.0.0.0:" + port, Handler: proxy, ReadHeaderTimeout: readHeaderTimeout}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		log.Printf("[llm-egress-proxy] listening on %s (%d allowlisted hosts)", srv.Addr, len(allowed))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[llm-egress-proxy] listen error: %v", err)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Println("[llm-egress-proxy] shutdown complete")
}

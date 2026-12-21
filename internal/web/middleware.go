package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type contextKey int

const (
	requestIDKey contextKey = iota
	clientIPKey
	schemeKey
	identityKey
)

// requestIDFrom returns the request ID stored in ctx, or "".
func requestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

// clientIPFrom returns the client address stored in ctx, or "".
func clientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey).(string)
	return ip
}

// schemeFrom returns the request scheme stored in ctx, or "".
func schemeFrom(ctx context.Context) string {
	s, _ := ctx.Value(schemeKey).(string)
	return s
}

// clientIP returns the resolved client address for r, or the connection's
// remote address when it hasn't been resolved.
func clientIP(r *http.Request) string {
	if ip := clientIPFrom(r.Context()); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// scheme returns the resolved scheme for r: "https" or "http".
func scheme(r *http.Request) string {
	if s := schemeFrom(r.Context()); s != "" {
		return s
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// rateLimitSubject normalizes an address for rate limiting: IPv4 as it is,
// and IPv6 by its /64 prefix so that rotating addresses share a bucket.
func rateLimitSubject(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

var requestCounter atomic.Uint64

// newRequestID returns a random request ID, or a unique fallback if the
// system's random source fails.
func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), requestCounter.Add(1))
}

// statusWriter records the status and size of a response for logging and
// recovery.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	bytes       int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// requestID gives every request a fresh ID, in the response header and the
// request context.
func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// clientInfo resolves the client address and scheme once per request, from
// the connection and, when the peer is a trusted proxy, the forwarded
// headers, and stores them in the request context for logging, rate limits,
// security headers, cookies and later audit events.
func (s *Server) clientInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, scheme := s.resolveClient(r)
		ctx := context.WithValue(r.Context(), clientIPKey, ip)
		ctx = context.WithValue(ctx, schemeKey, scheme)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// resolveClient returns the client address and scheme for r. Forwarded
// headers are trusted only when the connection's remote address is in
// web.trusted_proxies; otherwise the remote address and the connection's
// scheme are used.
func (s *Server) resolveClient(r *http.Request) (ip, scheme string) {
	scheme = "http"
	if r.TLS != nil {
		scheme = "https"
	}
	remote, ok := remoteAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr, scheme
	}
	if !isTrusted(remote, s.trustedProxies) {
		return remote.String(), scheme
	}
	ip = remote.String()
	if len(r.Header.Values("X-Forwarded-For")) > 0 {
		if client, ok := forwardedFor(r, s.trustedProxies); ok {
			ip = client.String()
		} else {
			s.logger.Debug("ignoring malformed X-Forwarded-For from trusted proxy",
				"remote_addr", remote.String(), "request_id", requestIDFrom(r.Context()))
		}
	}
	if len(r.Header.Values("X-Forwarded-Proto")) > 0 {
		if proto, ok := forwardedProto(r); ok {
			scheme = proto
		} else {
			s.logger.Debug("ignoring invalid X-Forwarded-Proto from trusted proxy",
				"remote_addr", remote.String(), "request_id", requestIDFrom(r.Context()))
		}
	}
	return ip, scheme
}

// remoteAddr parses a connection's remote address, unmapping IPv4-mapped
// IPv6 addresses and stripping any zone.
func remoteAddr(addr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.WithZone("").Unmap(), true
}

// isTrusted reports whether ip is in one of the trusted prefixes.
func isTrusted(ip netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// forwardedFor returns the client address from X-Forwarded-For, walking from
// the rightmost address and skipping trusted proxies. It returns false when
// the header is absent, empty or malformed.
func forwardedFor(r *http.Request, trusted []netip.Prefix) (netip.Addr, bool) {
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return netip.Addr{}, false
	}
	var addrs []netip.Addr
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return netip.Addr{}, false
			}
			ip, err := netip.ParseAddr(part)
			if err != nil || ip.Zone() != "" {
				return netip.Addr{}, false
			}
			addrs = append(addrs, ip.Unmap())
		}
	}
	if len(addrs) == 0 {
		return netip.Addr{}, false
	}
	for i := len(addrs) - 1; i >= 0; i-- {
		if !isTrusted(addrs[i], trusted) {
			return addrs[i], true
		}
	}
	return addrs[0], true
}

// forwardedProto returns the rightmost X-Forwarded-Proto value when it is
// "http" or "https", and false otherwise.
func forwardedProto(r *http.Request) (string, bool) {
	values := r.Header.Values("X-Forwarded-Proto")
	if len(values) == 0 {
		return "", false
	}
	var parts []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			parts = append(parts, strings.TrimSpace(part))
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	last := strings.ToLower(parts[len(parts)-1])
	switch last {
	case "http", "https":
		return last, true
	default:
		return "", false
	}
}

// logging writes one structured record per request. Health checks that
// succeed are logged at debug, so probes don't fill the log.
func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"duration", s.now().Sub(start),
			"request_id", requestIDFrom(r.Context()),
			"client_ip", clientIPFrom(r.Context()),
		}
		if r.URL.Path == s.basePath+"/healthz" && sw.status < 400 {
			s.logger.Debug("request", attrs...)
			return
		}
		s.logger.Info("request", attrs...)
	})
}

// securityHeaders sets the headers every response carries. The Content
// Security Policy allows no inline scripts or styles. HTTPS responses also
// carry HSTS and upgrade insecure subresource requests.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.csp(r))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), browsing-topics=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

const baseCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// csp returns the Content Security Policy for a response. HTTPS responses
// also upgrade insecure subresource requests.
func (s *Server) csp(r *http.Request) string {
	if s.isHTTPS(r) {
		return baseCSP + "; upgrade-insecure-requests"
	}
	return baseCSP
}

// recovery turns a panic in a handler into a logged 500 page, without
// exposing the panic to the browser.
func (s *Server) recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		//nolint:contextcheck // the deferred closure uses the request's own context
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(rec)
			}
			s.logger.Error("panic serving request",
				"panic", fmt.Sprint(rec),
				"stack", string(debug.Stack()),
				"request_id", requestIDFrom(r.Context()),
			)
			if sw, ok := w.(*statusWriter); ok && sw.wroteHeader {
				return
			}
			s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		}()
		next.ServeHTTP(w, r)
	})
}

// crossOrigin refuses state-changing cross-origin browser requests, using
// net/http's cross-origin protection.
func (s *Server) crossOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.cop.Check(r); err != nil {
			s.renderError(w, r, http.StatusForbidden, "Cross-origin request refused")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bodyLimit caps every request body at web.max_request_size.
func (s *Server) bodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestSize)
		}
		next.ServeHTTP(w, r)
	})
}

// rateLimit applies the limiter's policy for route, keyed by subject.
func (s *Server) rateLimit(route string, subject func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, retry := s.limiter.Allow(route, subject(r))
		if !ok {
			secs := int(math.Ceil(retry.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			s.renderError(w, r, http.StatusTooManyRequests, "Too many requests")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowMethods refuses a request whose method isn't one of methods, with a
// 405 and an Allow header.
func (s *Server) allowMethods(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	for _, m := range methods {
		if r.Method == m {
			return true
		}
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	s.renderError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
	return false
}

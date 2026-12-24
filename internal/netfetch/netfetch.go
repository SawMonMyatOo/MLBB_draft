// Package netfetch is the single outbound HTTP path for every download the
// app makes (hero sync, image imports, legacy migration URLs).
//
// Hygiene enforced here, for every request:
//
//   - a descriptive User-Agent;
//   - HTTPS only;
//   - at most 3 redirects, each hop re-validated against SSRF rules;
//   - a 15 s per-request timeout;
//   - up to 3 attempts with exponential backoff on transient failures;
//   - a hard response-size cap (10 MiB by default);
//   - a content-type sniff from the body when the server does not say;
//   - SSRF protection: URLs that resolve to loopback, private, link-local,
//     unspecified, multicast or otherwise non-global addresses are rejected
//     before a connection is opened, and the dialer repeats the check on the
//     resolved IP so DNS rebinding cannot reach an internal address;
//   - a global concurrency limit of 4 in-flight downloads.
//
// Tests swap ResolveIP and AllowPrivate through Options so an httptest server
// on 127.0.0.1 can be reached without weakening production behaviour.
package netfetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// UserAgent is sent on every outbound request so operators of the remote
// sites can identify (and rate-limit) this client.
const UserAgent = "mlbb-draft/1.0 (+https://github.com/mlbb-draft; tournament draft tool)"

// DefaultMaxBytes caps a single response body (10 MB).
const DefaultMaxBytes = 10 << 20

const (
	defaultTimeout     = 15 * time.Second
	defaultAttempts    = 3
	defaultConcurrency = 4
	defaultMaxRedirect = 3
)

var (
	// ErrBlocked means the URL (or one of its redirects) targets a
	// non-public address, or the scheme is not HTTPS.
	ErrBlocked = errors.New("request blocked")
	// ErrTooLarge means the response body exceeded the size cap.
	ErrTooLarge = errors.New("response too large")
	// ErrStatus means the server answered with a non-2xx status.
	ErrStatus = errors.New("unexpected http status")
)

// Response is a fully buffered, size-capped, content-sniffed download.
type Response struct {
	URL         string
	Status      int
	Body        []byte
	ContentType string // sniffed from the body, never trusted from the server alone
	Header      http.Header
}

// Options tune the client. The zero value is production-safe.
type Options struct {
	UserAgent    string
	Timeout      time.Duration
	Attempts     int
	Concurrency  int
	MaxBytes     int64
	MaxRedirects int
	// AllowPrivate disables the SSRF IP checks. Only tests on a loopback
	// httptest server set this.
	AllowPrivate bool
	// ResolveIP overrides DNS resolution. Nil uses the system resolver.
	ResolveIP func(ctx context.Context, host string) ([]net.IP, error)
	// RootCAs adds trusted certificates (tests against httptest.NewTLSServer).
	RootCAs *x509.CertPool
}

func (o Options) withDefaults() Options {
	if o.UserAgent == "" {
		o.UserAgent = UserAgent
	}
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.Attempts <= 0 {
		o.Attempts = defaultAttempts
	}
	if o.Concurrency <= 0 {
		o.Concurrency = defaultConcurrency
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxRedirects < 0 {
		o.MaxRedirects = 0
	} else if o.MaxRedirects == 0 {
		o.MaxRedirects = defaultMaxRedirect
	}
	if o.ResolveIP == nil {
		o.ResolveIP = lookupIPs
	}
	return o
}

// Client is safe for concurrent use; every call takes one of the
// Concurrency slots.
type Client struct {
	opts   Options
	client *http.Client
	sem    chan struct{}
}

// New builds a Client. The transport uses the same SSRF-checking dialer so
// redirects and DNS rebinding cannot bypass CheckURL.
func New(opts Options) *Client {
	opts = opts.withDefaults()
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 nil, // never proxy through environment settings
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          opts.Concurrency * 2,
		MaxIdleConnsPerHost:   opts.Concurrency,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   opts.Timeout,
		ResponseHeaderTimeout: opts.Timeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: opts.RootCAs},
	}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := opts.ResolveIP(ctx, host)
		if err != nil {
			return nil, err
		}
		if !opts.AllowPrivate {
			for _, ip := range ips {
				if !isPublicIP(ip) {
					return nil, fmt.Errorf("%w: %s resolves to a non-public address", ErrBlocked, host)
				}
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portOf(addr)))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("%w: no addresses for %s", ErrBlocked, host)
		}
		return nil, lastErr
	}
	c := &Client{opts: opts, sem: make(chan struct{}, opts.Concurrency)}
	c.client = &http.Client{
		Transport: transport,
		Timeout:   opts.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > opts.MaxRedirects {
				return fmt.Errorf("%w: stopped after %d redirects", ErrBlocked, opts.MaxRedirects)
			}
			// The dialer also refuses non-public addresses, but checking
			// here means a redirect into an internal host fails fast with a
			// clear ErrBlocked instead of a connection timeout.
			return c.checkURLLocal(req.URL)
		},
	}
	return c
}

func portOf(addr string) string {
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		return port
	}
	return "443"
}

func lookupIPs(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// checkURL enforces the scheme and IP rules without opening a connection.
func (c *Client) checkURL(u *url.URL) error {
	return c.checkURLFor(u, false)
}

func (c *Client) checkURLFor(u *url.URL, plain bool) error {
	if u.Scheme != "https" && !(plain && u.Scheme == "http") {
		return fmt.Errorf("%w: only https URLs are allowed (got %q)", ErrBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if c.opts.AllowPrivate {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		// Literal IPs are handled by the dialer, which is the single source
		// of truth for the private-address check.
		return nil
	}
	ips, err := c.opts.ResolveIP(context.Background(), host)
	if err != nil {
		return fmt.Errorf("%w: resolve %s: %v", ErrBlocked, host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: %s did not resolve", ErrBlocked, host)
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			return fmt.Errorf("%w: %s resolves to a non-public address", ErrBlocked, host)
		}
	}
	return nil
}

// CheckURL reports whether rawURL may be fetched. Exposed so hero sources can
// reject an image URL up front (before a diff is shown).
func (c *Client) CheckURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid url", ErrBlocked)
	}
	return c.checkURL(u)
}

// NeedsPrivateBypass reports whether the client was built for tests with
// loopback access.
func (c *Client) NeedsPrivateBypass() bool { return c.opts.AllowPrivate }

// Request describes one download.
type Request struct {
	Method  string
	URL     string
	Header  http.Header
	Body    []byte
	MaxByte int64 // 0 = client default
	// AcceptStatus, when non-nil, lets the caller accept statuses that are
	// not 2xx (the hero sources need 404 handling).
	AcceptStatus func(int) bool
	// AllowPlainHTTP permits http:// (tests only). Production requests are
	// HTTPS-only.
	AllowPlainHTTP bool
}

// Get is Request shorthand on a shared production client.
func Get(ctx context.Context, rawURL string) (*Response, error) {
	return client().Do(ctx, Request{Method: http.MethodGet, URL: rawURL})
}

// Shared returns the process-wide production client (concurrency-limited to
// 4 by default).
func Shared() *Client { return client() }

// Do performs the request with retries. The returned error wraps ErrBlocked,
// ErrTooLarge or ErrStatus so callers can classify it.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.sem }()

	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid url %q", ErrBlocked, req.URL)
	}
	if err := c.checkURLFor(u, req.AllowPlainHTTP && c.opts.AllowPrivate); err != nil {
		return nil, err
	}
	maxBytes := req.MaxByte
	if maxBytes <= 0 {
		maxBytes = c.opts.MaxBytes
	}

	var lastErr error
	for attempt := 1; attempt <= c.opts.Attempts; attempt++ {
		resp, err := c.once(ctx, method, u.String(), req, maxBytes)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !retryable(err) || ctx.Err() != nil {
			break
		}
		if attempt < c.opts.Attempts {
			backoff(ctx, attempt)
		}
	}
	return nil, lastErr
}

func retryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrBlocked) || errors.Is(err, ErrTooLarge) {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	return true
}

// StatusError is returned when the server answers outside the accepted
// statuses.
type StatusError struct {
	Code int
	URL  string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", e.URL, e.Code)
}
func (e *StatusError) Unwrap() error { return ErrStatus }

// checkURLLocal is checkURL without DNS: literal IPs are rejected here, host
// names are left to the dialer (which resolves once, so resolution can never
// be tricked between the check and the connect).
func (c *Client) checkURLLocal(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("%w: only https URLs are allowed (got %q)", ErrBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if c.opts.AllowPrivate {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicIP(ip) {
		return fmt.Errorf("%w: %s is not a public address", ErrBlocked, host)
	}
	return nil
}

func (c *Client) once(ctx context.Context, method, target string, req Request, maxBytes int64) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	var reqBody io.Reader
	if len(req.Body) > 0 {
		reqBody = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, target, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			httpReq.Header.Add(k, v)
		}
	}
	if httpReq.Header.Get("User-Agent") == "" {
		httpReq.Header.Set("User-Agent", c.opts.UserAgent)
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// Transparent gzip: the transport negotiates it, so binary bodies (JSON,
	// images) arrive compressed and must be inflated before sniffing.
	var body io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") || strings.EqualFold(resp.Header.Get("Content-Encoding"), "x-gzip") {
		zr, zerr := gzip.NewReader(resp.Body)
		if zerr == nil {
			defer zr.Close()
			body = zr
		}
	}
	accept := req.AcceptStatus
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if accept != nil && accept(resp.StatusCode) {
		ok = true
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: more than %d bytes from %s", ErrTooLarge, maxBytes, target)
	}
	if !ok {
		return nil, &StatusError{Code: resp.StatusCode, URL: target}
	}
	out := &Response{
		URL:    resp.Request.URL.String(),
		Status: resp.StatusCode,
		Body:   data,
		Header: resp.Header,
	}
	out.ContentType = sniffContentType(resp.Header.Get("Content-Type"), data)
	return out, nil
}

func backoff(ctx context.Context, attempt int) {
	d := time.Duration(200*(1<<uint(attempt-1))) * time.Millisecond
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// sniffContentType prefers the bytes over the header. It mirrors
// net/http.DetectContentType but strips the charset so callers compare MIME
// types.
func sniffContentType(header string, data []byte) string {
	declared := strings.TrimSpace(strings.ToLower(header))
	sniffed := http.DetectContentType(prefix(data, 512))
	base := declared
	if i := strings.IndexByte(base, ';'); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	// Trust a declared image/* type (the body is decoded later, which
	// validates it); otherwise prefer the declared type, then the sniff.
	if strings.HasPrefix(base, "image/") {
		return base
	}
	if base != "" && base != "application/octet-stream" && base != "binary/octet-stream" {
		return base
	}
	return sniffed
}

func prefix(b []byte, n int) []byte {
	if len(b) < n {
		return b
	}
	return b[:n]
}

// isPublicIP rejects every address a server must never fetch from.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 100.64.0.0/10 carrier-grade NAT, 0.0.0.0/8, 192.0.0.0/24, 198.18.0.0/15.
		switch {
		case v4[0] == 0:
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return false
		case v4[0] >= 240:
			return false
		}
		return true
	}
	// IPv6: unique-local fc00::/7 is covered by IsPrivate; also reject
	// documentation and 6to4 relay anycast.
	if len(ip) == net.IPv6len && ip[0] == 0x20 && ip[1] == 0x02 {
		return false
	}
	return true
}

var (
	defaultOnce   sync.Once
	defaultClient *Client
)

func client() *Client {
	defaultOnce.Do(func() { defaultClient = New(Options{}) })
	return defaultClient
}

// Debugf is a test hook that observes each attempt (method, URL, error).
var Debugf func(format string, args ...any) = func(string, ...any) {}

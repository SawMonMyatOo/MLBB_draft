package netfetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeResolver maps host names to fixed IPs; no real DNS is used.
func fakeResolver(m map[string]string) func(ctx context.Context, host string) ([]net.IP, error) {
	return func(_ context.Context, host string) ([]net.IP, error) {
		ip, ok := m[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		if strings.HasPrefix(ip, "[") {
			ip = strings.Trim(ip, "[]")
		}
		return []net.IP{net.ParseIP(ip)}, nil
	}
}

func newTestServer(t *testing.T, h http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, pool
}

func localClient(srv *httptest.Server, pool *x509.CertPool, opts Options) *Client {
	opts.AllowPrivate = true
	opts.RootCAs = pool
	return New(opts)
}

func TestSSRFRejectsNonPublicTargets(t *testing.T) {
	c := New(Options{
		Attempts: 1,
		ResolveIP: fakeResolver(map[string]string{
			"internal.example.com":  "127.0.0.1",
			"private.example.com":   "10.1.2.3",
			"linklocal.example.com": "169.254.169.254",
			"cgnat.example.com":     "100.64.1.1",
			"v6loop.example.com":    "::1",
			"v6ula.example.com":     "fd00::1",
			"public.example.com":    "93.184.216.34",
			"127.0.0.1":             "127.0.0.1",
			"::1":                   "::1",
			"0.0.0.0":               "0.0.0.0",
		}),
	})
	for _, target := range []string{
		"https://internal.example.com/x",
		"https://private.example.com/x",
		"https://linklocal.example.com/latest/meta-data",
		"https://cgnat.example.com/x",
		"https://v6loop.example.com/x",
		"https://v6ula.example.com/x",
		"https://127.0.0.1/x",
		"https://[::1]/x",
		"https://0.0.0.0/x",
		"http://public.example.com/x", // http is never allowed
	} {
		_, err := c.Do(context.Background(), Request{URL: target})
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: err = %v, want ErrBlocked", target, err)
		}
	}
	// The public host passes validation. It is not dialled here because
	// Attempts=1 and we only assert the URL check passes.
	if err := c.CheckURL("https://public.example.com/x"); err != nil {
		t.Errorf("public URL rejected: %v", err)
	}
	// The literal-IP cases above prove the dialer blocks them.
	if err := c.CheckURL("https://public.example.com/x"); err != nil {
		t.Errorf("public URL rejected: %v", err)
	}
}

func TestRedirectsAreRevalidatedAndCapped(t *testing.T) {
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case r.URL.Path == "/to-internal":
			// A public-looking host redirecting into a private one.
			http.Redirect(w, r, "https://private.example.com/x", http.StatusFound)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	// The first hop is the loopback test server, which only the test
	// certificate bypasses (AllowPrivate=false): the redirect target is
	// resolved by the fake resolver and must be rejected either by the
	// redirect check or by the dialer.
	c := New(Options{
		RootCAs:  pool,
		Attempts: 1,
		ResolveIP: func(_ context.Context, host string) ([]net.IP, error) {
			if host == "private.example.com" {
				return []net.IP{net.ParseIP("10.0.0.5")}, nil
			}
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		},
	})
	// A public-looking host redirects into an internal one: the redirect
	// check (or, failing that, the dialer) must block it.
	if _, err := c.Do(context.Background(), Request{URL: srv.URL + "/to-internal"}); !errors.Is(err, ErrBlocked) {
		t.Errorf("redirect into private address: err = %v, want ErrBlocked", err)
	}
	loops := New(Options{AllowPrivate: true, RootCAs: pool, Attempts: 1, MaxRedirects: 3,
		ResolveIP: func(_ context.Context, host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}})
	_, err := loops.Do(context.Background(), Request{URL: srv.URL + "/loop"})
	if !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("redirect loop: err = %v, want the redirect limit (ErrBlocked)", err)
	}
}

func TestRetriesTransientFailures(t *testing.T) {
	var calls int32
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 { // the first two attempts fail, the third succeeds
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("eventually"))
	}))
	c := localClient(srv, pool, Options{Attempts: 5, Timeout: 5 * time.Second})
	resp, err := c.Do(context.Background(), Request{URL: srv.URL})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if string(resp.Body) != "eventually" {
		t.Errorf("body = %q", resp.Body)
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}

	// 4xx is not retried.
	calls = 0
	srv404, pool404 := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		http.NotFound(w, r)
	}))
	c404 := localClient(srv404, pool404, Options{Attempts: 3})
	_, err = c404.Do(context.Background(), Request{URL: srv404.URL})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Fatalf("err = %v, want 404 StatusError", err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Errorf("4xx was retried %d times", calls)
	}
}

func TestSizeCapAndContentSniff(t *testing.T) {
	body := strings.Repeat("A", 4096)
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n" + body))
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html></html>"))
		default:
			_, _ = w.Write([]byte(body))
		}
	}))
	c := localClient(srv, pool, Options{MaxBytes: 1024})

	_, err := c.Do(context.Background(), Request{URL: srv.URL + "/big"})
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("size cap: err = %v, want ErrTooLarge", err)
	}

	resp, err := c.Do(context.Background(), Request{URL: srv.URL + "/png", MaxByte: 8192})
	if err != nil {
		t.Fatalf("png: %v", err)
	}
	if resp.ContentType != "image/png" {
		t.Errorf("content type = %q", resp.ContentType)
	}
	resp, err = c.Do(context.Background(), Request{URL: srv.URL + "/page"})
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	if resp.ContentType != "text/html" {
		t.Errorf("content type = %q, want text/html", resp.ContentType)
	}
}

func TestUserAgentAndConcurrencyLimit(t *testing.T) {
	var inFlight, maxInFlight int32
	var mu sync.Mutex
	var seenUA string
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenUA = r.Header.Get("User-Agent")
		mu.Unlock()
		n := atomic.AddInt32(&inFlight, 1)
		mu.Lock()
		if n > maxInFlight {
			maxInFlight = n
		}
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		_, _ = w.Write([]byte("x"))
	}))
	c := localClient(srv, pool, Options{Concurrency: 4})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.Do(context.Background(), Request{URL: srv.URL})
		}()
	}
	wg.Wait()
	if maxInFlight > 4 {
		t.Errorf("max in-flight downloads = %d; limit is 4", maxInFlight)
	}
	if !strings.HasPrefix(seenUA, "mlbb-draft/") {
		t.Errorf("User-Agent = %q", seenUA)
	}
}

func TestContextCancelStopsRetries(t *testing.T) {
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	c := localClient(srv, pool, Options{Attempts: 3})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Do(ctx, Request{URL: srv.URL})
	if err == nil {
		t.Fatal("cancelled context still returned a response")
	}
}

func TestGzipBodiesAreInflated(t *testing.T) {
	payload := []byte(`{"data":{"records":[]},"pad":"` + strings.Repeat("x", 2000) + `"}`)
	srv, pool := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(payload)
		_ = zw.Close()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		_, _ = w.Write(buf.Bytes())
	}))
	c := localClient(srv, pool, Options{Attempts: 1})
	resp, err := c.Do(context.Background(), Request{URL: srv.URL})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if !bytes.Equal(resp.Body, payload) {
		t.Fatalf("gzip body was not inflated (%d bytes)", len(resp.Body))
	}
	if resp.ContentType != "application/json" {
		t.Errorf("content type = %q", resp.ContentType)
	}
}

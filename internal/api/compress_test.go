package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStaticTextIsCompressedWithETagAndLength(t *testing.T) {
	env := newTestEnv(t, "", 5)
	req, err := http.NewRequest(http.MethodGet, env.ts.URL+"/static/admin.css", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("css: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("css status = %d", resp.StatusCode)
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", enc)
	}
	if resp.Header.Get("Content-Length") == "" {
		t.Error("compressed response has no Content-Length")
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("text response has no ETag")
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip: %v", err)
	}
	if !strings.Contains(string(body), "lock-modal") {
		t.Errorf("decompressed CSS does not contain the expected rules (%d bytes)", len(body))
	}

	// A matching If-None-Match short-circuits to 304.
	req2, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/static/admin.css", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", etag)
	resp2, err := http.DefaultTransport.RoundTrip(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotModified {
		t.Errorf("If-None-Match status = %d, want 304", resp2.StatusCode)
	}
}

func TestHTMLPagesAreCompressed(t *testing.T) {
	env := newTestEnv(t, "", 5)
	for _, path := range []string{"/display", "/loading", "/"} {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s = %d", path, resp.StatusCode)
			continue
		}
		if resp.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("%s is not gzip-encoded", path)
		}
		if resp.Header.Get("Content-Length") == "" {
			t.Errorf("%s has no Content-Length", path)
		}
	}
}

func TestJSONIsCompressed(t *testing.T) {
	env := newTestEnv(t, "", 5)
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/api/heroes", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("/api/heroes Content-Encoding = %q", resp.Header.Get("Content-Encoding"))
	}
	if resp.Header.Get("Content-Length") == "" {
		t.Error("/api/heroes has no Content-Length")
	}
	zr, _ := gzip.NewReader(resp.Body)
	body, _ := io.ReadAll(zr)
	if !strings.Contains(string(body), "Miya") {
		t.Error("compressed JSON lost its content")
	}
}

func TestUncompressedFallback(t *testing.T) {
	env := newTestEnv(t, "", 5)
	// No Accept-Encoding: bytes as-is with a real Content-Length.
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/static/store.js", nil)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("unexpected encoding %q", resp.Header.Get("Content-Encoding"))
	}
	if resp.Header.Get("Content-Length") == "" {
		t.Error("identity response has no Content-Length")
	}
}

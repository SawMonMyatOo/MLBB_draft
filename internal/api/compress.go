package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// compressibleTypes are the text responses compressed on the wire (HTML, CSS,
// JS and JSON). Images and fonts are already compressed.
var compressibleTypes = []string{
	"text/html", "text/css", "text/javascript", "application/javascript",
	"application/json", "text/plain", "image/svg+xml",
}

func isCompressible(contentType string) bool {
	ct := contentType
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	for _, t := range compressibleTypes {
		if ct == t {
			return true
		}
	}
	return false
}

// precompress keeps the gzip (and brotli, when available) build of a static
// file so every request is a cheap copy with a real Content-Length.
type precompress struct {
	plain      []byte
	gz         []byte
	br         []byte
	etag       string
	contentTyp string
}

var (
	preMu    sync.RWMutex
	preCache = map[string]*precompress{}
)

func precompressedFor(name, cache string, plain []byte) *precompress {
	key := name + "|" + cache
	preMu.RLock()
	p := preCache[key]
	preMu.RUnlock()
	if p != nil && len(p.plain) == len(plain) && bytes.Equal(p.plain, plain) {
		return p
	}
	sum := sha256.Sum256(plain)
	p = &precompress{
		plain: plain,
		etag:  `"` + hex.EncodeToString(sum[:16]) + `"`,
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = zw.Write(plain)
	_ = zw.Close()
	p.gz = buf.Bytes()
	preMu.RLock()
	fn := brotliFn
	preMu.RUnlock()
	if fn != nil {
		if b, ok := fn(plain); ok {
			p.br = b
		}
	} else if b, ok := brotliCompress(plain); ok {
		p.br = b
	}
	preMu.Lock()
	preCache[key] = p
	preMu.Unlock()
	return p
}

// serveCompressible writes a text response with a strong ETag, an explicit
// Content-Length and gzip/br depending on Accept-Encoding. r may be nil
// (JSON handlers) — then the body is written plain with its length.
func serveCompressible(w http.ResponseWriter, r *http.Request, name, cache, contentType string, plain []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !isCompressible(contentType) || r == nil {
		w.Header().Set("Content-Length", strconv.Itoa(len(plain)))
		if r == nil || r.Method != http.MethodHead {
			_, _ = w.Write(plain)
		}
		return
	}
	w.Header().Add("Vary", "Accept-Encoding")
	p := precompressedFor(name, cache, plain)
	w.Header().Set("ETag", p.etag)
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, p.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ae := r.Header.Get("Accept-Encoding")
	body := p.plain
	switch {
	case p.br != nil && strings.Contains(ae, "br"):
		w.Header().Set("Content-Encoding", "br")
		body = p.br
	case strings.Contains(ae, "gzip"):
		w.Header().Set("Content-Encoding", "gzip")
		body = p.gz
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// brotliCompress reports "not available": the server ships without a brotli
// dependency and uses gzip. Wiring a brotli encoder here (or setting
// SetBrotli) is all that is needed to enable it.
func brotliCompress(plain []byte) ([]byte, bool) { return nil, false }

// SetBrotli installs an optional brotli encoder used for text responses.
func SetBrotli(fn func([]byte) ([]byte, bool)) {
	preMu.Lock()
	brotliFn = fn
	preMu.Unlock()
}

var brotliFn func([]byte) ([]byte, bool)

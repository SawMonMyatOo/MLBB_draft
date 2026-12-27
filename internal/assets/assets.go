// Package assets validates, optimizes and stores images content-addressed by
// the sha256 of the OUTPUT. Files live under <data>/assets/ab/abcdef….webp and
// are served as immutable /assets/... URLs, so duplicates are never stored
// twice.
package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"mlbb-draft/internal/netfetch"
)

var (
	ErrUnsupported = errors.New("unsupported image type")
	ErrTooLarge    = errors.New("image too large")
	ErrFetch       = errors.New("image download failed")
)

// DefaultMaxBytes caps one uploaded or downloaded source image.
const DefaultMaxBytes = 10 << 20

// OriginalsDirName is the optional folder that keeps raw uploads when
// KEEP_ORIGINALS=true.
const OriginalsDirName = "originals"

// Store is the image pipeline for one data directory.
type Store struct {
	dir      string
	maxBytes int64
	net      *netfetch.Client
	keepOrig bool
	// allowPlainHTTP is a test-only escape hatch used by the legacy
	// hero-importer tests (its plain-HTTP sources are approved).
	allowPlainHTTP bool
}

// New builds a store rooted at dir (…/assets). Files from older versions
// (.png/.jpg) keep resolving; new files are content-addressed WebP (or the
// fallback JPEG/PNG when libwebp is unavailable).
//
// maxBytes is the accepted source-image size (MAX_UPLOAD_MB, at most the
// 10 MB download cap); it is also the limit for every download this store
// makes.
func New(dir string, maxBytes int64) *Store {
	if maxBytes <= 0 || maxBytes > 10<<20 {
		maxBytes = 10 << 20
	}
	return &Store{
		dir:      dir,
		maxBytes: maxBytes,
		net:      netfetch.New(netfetch.Options{MaxBytes: maxBytes}),
	}
}

// WithKeepOriginals stores a copy of every accepted upload in
// assets/originals (KEEP_ORIGINALS=true).
func (s *Store) WithKeepOriginals(on bool) *Store {
	s.keepOrig = on
	return s
}

// WithPlainHTTPAllowed lets a test-only caller fetch from an approved
// plain-HTTP source (the legacy importer tests use httptest servers).
func (s *Store) WithPlainHTTPAllowed() *Store {
	s.allowPlainHTTP = true
	return s
}

// WithDownloader replaces the network client entirely (used by the legacy
// hero importer, which has its own approved source list and tests).
func (s *Store) WithDownloader(c *netfetch.Client) *Store {
	if c != nil {
		s.net = c
	}
	return s
}

// WithMaxBytes sets the download cap (MAX_UPLOAD_MB also feeds this).
func (s *Store) WithMaxBytes(n int64) *Store {
	if n > 0 {
		s.maxBytes = n
	}
	return s
}

func (s *Store) Dir() string { return s.dir }

// SaveBytes optimizes an uploaded or downloaded image for kind and stores it.
// The returned URL is /assets/<ab>/<sha256>.<ext>.
func (s *Store) SaveBytes(b []byte, kind Kind) (string, error) {
	res, err := s.OptimizeBytes(b, kind)
	if err != nil {
		return "", err
	}
	s.saveOriginalIfKept(b)
	return s.StoreResult(res)
}

// OptimizeBytes runs the pipeline without writing anything.
func (s *Store) OptimizeBytes(b []byte, kind Kind) (Result, error) {
	if len(b) == 0 {
		return Result{}, fmt.Errorf("%w: empty file", ErrUnsupported)
	}
	// Optimize enforces the absolute 10 MB source cap for every image that
	// enters the app.
	return Optimize(b, kind)
}

// StoreResult writes an optimized image and returns its content-addressed URL.
func (s *Store) StoreResult(res Result) (string, error) {
	sum := sha256.Sum256(res.Bytes)
	hexsum := hex.EncodeToString(sum[:])
	rel := filepath.Join(hexsum[:2], hexsum+res.Ext)
	full := filepath.Join(s.dir, rel)
	urlPath := "/assets/" + hexsum[:2] + "/" + hexsum + res.Ext
	if _, err := os.Stat(full); err == nil {
		return urlPath, nil
	}
	if err := writeAtomic(full, res.Bytes); err != nil {
		// Content-addressed: a concurrent writer may have stored the exact
		// same bytes first (on Windows the rename then fails). Treat the
		// existing file as success when it is present.
		if info, statErr := os.Stat(full); statErr == nil && info.Size() == int64(len(res.Bytes)) {
			return urlPath, nil
		}
		return "", err
	}
	return urlPath, nil
}

func (s *Store) saveOriginal(b []byte) {
	sum := sha256.Sum256(b)
	hexsum := hex.EncodeToString(sum[:])
	dir := filepath.Join(s.dir, OriginalsDirName, hexsum[:2])
	path := filepath.Join(dir, hexsum+originalExt(b))
	if _, err := os.Stat(path); err == nil {
		return
	}
	_ = writeAtomic(path, b)
}

func originalExt(b []byte) string {
	ct := http.DetectContentType(sniffPrefix(b, 512))
	switch ct {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	return ".bin"
}

// ImportURL downloads an image through the shared hygiene client (HTTPS only,
// SSRF checks, size cap, retries) and stores an optimized local copy.
// Hotlinking is never used at runtime.
func (s *Store) ImportURL(ctx context.Context, rawURL string, kind Kind) (string, error) {
	rawURL = normalizeURL(rawURL)
	body, err := s.DownloadImage(ctx, rawURL)
	if err != nil {
		return "", err
	}
	return s.SaveBytes(body, kind)
}

// IsFandomMediaURL reports whether rawURL points at Fandom's image CDN.
// Fandom images live on static.wikia.nocookie.net, which fronts its files
// with a Cloudflare challenge in some networks; those requests can only come
// from the MLBB Fandom wiki but may need the image-proxy transport below.
func IsFandomMediaURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "static.wikia.nocookie.net" || h == "images.wikia.nocookie.net"
}

// FandomProxyURL wraps a Fandom image URL in wsrv.nl, a stateless image
// proxy that fetches the exact Fandom file server-side and returns it.
func FandomProxyURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	origin := strings.TrimPrefix(u.String(), u.Scheme+"://")
	return "https://images.weserv.nl/?url=" + url.QueryEscape(origin) + "&output=png"
}

// DownloadImage fetches an image body through the hygiene client. For Fandom
// CDN URLs a direct request that fails or returns a non-image (for example a
// Cloudflare challenge page) is retried through the Fandom-transparent image
// proxy so the canonical wiki portrait can still be stored locally.
func (s *Store) DownloadImage(ctx context.Context, rawURL string) ([]byte, error) {
	client := s.net
	if client == nil {
		client = netfetch.Shared()
	}
	maxByte := int64(10 << 20)
	if s.maxBytes > 0 && s.maxBytes < maxByte {
		maxByte = s.maxBytes
	}
	return DownloadImageWithClient(ctx, client, rawURL, maxByte, s.allowPlainHTTP)
}

// DownloadImageWithClient is the transport behind DownloadImage; importer and
// sync use it with their own netfetch client.
func DownloadImageWithClient(ctx context.Context, client *netfetch.Client, rawURL string, maxBytes int64, allowPlainHTTP bool) ([]byte, error) {
	rawURL = normalizeURL(rawURL)
	if client == nil {
		client = netfetch.Shared()
	}
	if maxBytes <= 0 || maxBytes > 10<<20 {
		maxBytes = 10 << 20
	}
	try := func(target string) ([]byte, error) {
		resp, err := client.Do(ctx, netfetch.Request{
			Method:  http.MethodGet,
			URL:     target,
			MaxByte: maxBytes,
			// AllowPlainHTTP is only set by the legacy importer in tests (its
			// sources are approved filenames); production stays HTTPS-only.
			AllowPlainHTTP: allowPlainHTTP,
		})
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(resp.ContentType, "image/") {
			return nil, fmt.Errorf("%s is not an image (%s)", target, resp.ContentType)
		}
		return resp.Body, nil
	}
	body, err := try(rawURL)
	if err == nil {
		return body, nil
	}
	if IsFandomMediaURL(rawURL) {
		if proxy := FandomProxyURL(rawURL); proxy != "" {
			if proxied, perr := try(proxy); perr == nil {
				return proxied, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %v", ErrFetch, err)
}

// normalizeURL turns protocol-relative references (//host/path) into https.
func normalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}

// Resolve returns the stored file for a /assets/… URL.
func (s *Store) Resolve(urlPath string) (string, bool) {
	rel, ok := URLToRel(urlPath)
	if !ok {
		return "", false
	}
	full := filepath.Join(s.dir, filepath.FromSlash(rel))
	if _, err := os.Stat(full); err != nil {
		return "", false
	}
	return full, true
}

// URLToRel validates an /assets/ab/<64 hex>.<ext> path and returns the
// relative file path.
func URLToRel(urlPath string) (string, bool) {
	const prefix = "/assets/"
	if !strings.HasPrefix(urlPath, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(urlPath, prefix)
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || len(parts[0]) != 2 {
		return "", false
	}
	name := parts[1]
	dot := strings.LastIndexByte(name, '.')
	if dot != 64 {
		return "", false
	}
	sum := name[:dot]
	for _, c := range sum + parts[0] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	if !strings.HasPrefix(sum, parts[0]) {
		return "", false
	}
	switch strings.ToLower(name[dot:]) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		return "", false
	}
	return rel, true
}

// MIMEFor returns the content type for a stored asset path.
func MIMEFor(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".webp":
		return "image/webp"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	}
	return "application/octet-stream"
}

// Stats summarizes the asset directory for Admin → Data & Backup.
type Stats struct {
	Files      int   `json:"files"`
	TotalBytes int64 `json:"totalBytes"`
	Originals  int   `json:"originals"`
	OrigBytes  int64 `json:"originalBytes"`
}

// AssetsStats walks the store.
func (s *Store) Stats() Stats {
	var st Stats
	root := s.dir
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if strings.HasPrefix(filepath.ToSlash(rel), OriginalsDirName+"/") {
			st.Originals++
			st.OrigBytes += info.Size()
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		st.Files++
		st.TotalBytes += info.Size()
		return nil
	})
	return st
}

// Reoptimize re-encodes every stored image with kindOf (which receives the
// content-addressed URL) and returns a per-file mapping old URL → new URL.
// Unchanged encodings map to themselves so callers can rewrite references
// idempotently; obsolete files are reported in delete.
func (s *Store) Reoptimize(kindOf func(url string) Kind) (remap map[string]string, stats Stats, removed int, err error) {
	return s.ReoptimizeWith(kindOf, nil)
}

// ReoptimizeWith is Reoptimize with per-file source overrides: when
// sources[url] is a stored original (KEEP_ORIGINALS), that file is used
// instead of the already-lossy stored image, so the recompression is computed
// from the best available pixels.
func (s *Store) ReoptimizeWith(kindOf func(url string) Kind, sources map[string][]byte) (remap map[string]string, stats Stats, removed int, err error) {
	remap = map[string]string{}
	root := s.dir
	before := s.Stats()
	entries, err := os.ReadDir(root)
	if err != nil {
		return remap, Stats{}, 0, err
	}
	var files []string
	for _, d := range entries {
		if !d.IsDir() || len(d.Name()) != 2 {
			continue
		}
		sub, err := os.ReadDir(filepath.Join(root, d.Name()))
		if err != nil {
			continue
		}
		for _, f := range sub {
			if f.IsDir() || strings.HasPrefix(f.Name(), ".") {
				continue
			}
			files = append(files, d.Name()+"/"+f.Name())
		}
	}
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		oldURL := "/assets/" + filepath.ToSlash(rel)
		raw, readErr := os.ReadFile(full)
		if readErr != nil {
			continue
		}
		source := raw
		if alt, ok := sources[oldURL]; len(alt) > 0 && ok {
			source = alt
		}
		kind := kindOf(oldURL)
		if _, isOriginal := sources[oldURL]; !isOriginal && IsOptimizedResult(raw, kind) {
			remap[oldURL] = oldURL
			continue
		}
		res, optErr := Optimize(source, kind)
		if optErr != nil {
			// Leave files we cannot decode in place.
			remap[oldURL] = oldURL
			continue
		}
		res.SourceBytes = len(raw)
		if string(res.Bytes) == string(raw) {
			remap[oldURL] = oldURL
			continue
		}
		newURL, saveErr := s.StoreResult(res)
		if saveErr != nil {
			return remap, Stats{}, 0, saveErr
		}
		remap[oldURL] = newURL
	}
	// Report totals before pruning, so the before/after table compares the
	// catalog against everything that actually existed.
	st := before
	// Count files that are no longer referenced by the remap as removed.
	referenced := map[string]bool{}
	for _, v := range remap {
		referenced[v] = true
	}
	for _, rel := range files {
		oldURL := "/assets/" + filepath.ToSlash(rel)
		if referenced[oldURL] {
			continue
		}
		if abs, ok := s.Resolve(oldURL); ok {
			if err := os.Remove(abs); err == nil {
				removed++
			}
		}
	}
	return remap, st, removed, nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(name) }
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func sniffPrefix(b []byte, n int) []byte {
	if len(b) < n {
		return b
	}
	return b[:n]
}

// PreviewReoptimize runs the optimizer over src's files without writing into
// the store: output goes to a scratch directory. It returns the URL remap
// (old URL → candidate URL) and the number of files that would be pruned.
func (s *Store) PreviewReoptimize(kindOf func(string) Kind, src *Store) (remap map[string]string, stats Stats, removed int, err error) {
	remap = map[string]string{}
	before := src.Stats()
	files, err := src.listAssetFiles()
	if err != nil {
		return remap, Stats{}, 0, err
	}
	referenced := map[string]bool{}
	for _, oldURL := range files {
		raw, readErr := src.ReadFile(oldURL)
		if readErr != nil {
			remap[oldURL] = oldURL
			continue
		}
		kind := kindOf(oldURL)
		if IsOptimizedResult(raw, kind) {
			remap[oldURL] = oldURL
			referenced[oldURL] = true
			continue
		}
		res, optErr := Optimize(raw, kind)
		if optErr != nil {
			remap[oldURL] = oldURL
			referenced[oldURL] = true
			continue
		}
		newURL, saveErr := s.StoreResult(res)
		if saveErr != nil {
			return remap, Stats{}, 0, saveErr
		}
		remap[oldURL] = newURL
		referenced[newURL] = true
	}
	for _, oldURL := range files {
		if !referenced[oldURL] {
			removed++
		}
	}
	return remap, before, removed, nil
}

func (s *Store) listAssetFiles() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range entries {
		if !d.IsDir() || len(d.Name()) != 2 {
			continue
		}
		sub, err := os.ReadDir(filepath.Join(s.dir, d.Name()))
		if err != nil {
			continue
		}
		for _, f := range sub {
			if f.IsDir() || strings.HasPrefix(f.Name(), ".") {
				continue
			}
			out = append(out, "/assets/"+d.Name()+"/"+f.Name())
		}
	}
	return out, nil
}

// ReadFile returns the stored bytes of an /assets/ URL.
func (s *Store) ReadFile(url string) ([]byte, error) {
	abs, ok := s.Resolve(url)
	if !ok {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(abs)
}

// KeepOriginals reports the process-wide KEEP_ORIGINALS setting.
func (s *Store) KeepOriginals() bool { return s.keepOrig || KeepOriginals() }

// SaveBytes honours both the per-store flag and KEEP_ORIGINALS.
func (s *Store) saveOriginalIfKept(b []byte) {
	if s.KeepOriginals() {
		s.saveOriginal(b)
	}
}

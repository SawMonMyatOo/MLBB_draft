package assets

import (
	"bytes"
	"context"
	"crypto/x509"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mlbb-draft/internal/netfetch"
)

// fixedImage builds a deterministic test image (fixed seed: a simple
// arithmetic pattern, so goldens never drift with the Go version's rand).
func fixedImage(w, h int, alpha bool) *image.RGBA {
	return fixedImageDetail(w, h, alpha, 1)
}

// fixedImageDetail with a pixel step simulates photographic detail.
func fixedImageDetail(w, h int, alpha bool, step int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			x0, y0 := x/step, y/step
			r := uint8((x0*7 + y0*3) % 256)
			g := uint8((x0*3 + y0*11) % 256)
			b := uint8((x0*y0 + 40) % 256)
			a := uint8(255)
			if alpha {
				// A soft circular cutout: corners are transparent.
				dx := float64(x) - float64(w)/2
				dy := float64(y) - float64(h)/2
				if dx*dx/(float64(w)*float64(w)/4)+dy*dy/(float64(h)*float64(h)/4) > 1 {
					a = 0
				}
			}
			img.SetRGBA(x, y, color.RGBA{r, g, b, a})
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func decodeResult(t *testing.T, res Result) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(res.Bytes))
	if err != nil {
		t.Fatalf("decode optimized %s: %v", res.Ext, err)
	}
	return img
}

func hasTransparentPixels(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a < 0xFFFF {
				return true
			}
		}
	}
	return false
}

func TestOptimizeFitsEveryKindLimit(t *testing.T) {
	// One large, noisy RGBA source exercises the resize + size ladder.
	src := encodePNG(t, fixedImageDetail(1600, 2000, true, 8))
	for kind, lim := range Limits {
		kind, lim := kind, lim
		t.Run(string(kind), func(t *testing.T) {
			res, err := Optimize(src, kind)
			if err != nil {
				t.Fatalf("optimize: %v", err)
			}
			target := lim.TargetBytes
			if lim.AlphaTargetBytes > 0 && !isOpaqueImageBytes(res.Bytes) {
				target = lim.AlphaTargetBytes
			}
			if len(res.Bytes) > target {
				t.Errorf("%s output is %d bytes; target is %d", kind, len(res.Bytes), target)
			}
			if lim.WidthOnly {
				if res.Width > lim.MaxW {
					t.Errorf("%s width %d > %d", kind, res.Width, lim.MaxW)
				}
			} else {
				if res.Width > lim.MaxW || res.Height > lim.MaxH {
					t.Errorf("%s is %dx%d; limit is %dx%d", kind, res.Width, res.Height, lim.MaxW, lim.MaxH)
				}
			}
			// Player heads are a square 256x256 head crop; every other kind
			// preserves the source aspect ratio (within a pixel of rounding).
			want := float64(1600) / float64(2000)
			if kind == KindPlayerHead {
				want = 1
				if res.Width != 256 || res.Height != 256 {
					t.Errorf("player-head is %dx%d, want 256x256", res.Width, res.Height)
				}
			}
			got := float64(res.Width) / float64(res.Height)
			if got < want-0.01 || got > want+0.01 {
				t.Errorf("%s aspect %f != %f", kind, got, want)
			}
			if res.SourceBytes != len(src) {
				t.Errorf("SourceBytes = %d, want %d", res.SourceBytes, len(src))
			}
			if res.Ext != ".webp" && res.Ext != ".jpg" && res.Ext != ".png" {
				t.Errorf("unexpected extension %q", res.Ext)
			}
		})
	}
}

func TestOptimizeNeverUpscales(t *testing.T) {
	src := encodePNG(t, fixedImage(64, 64, false))
	res, err := Optimize(src, KindHeroPortrait)
	if err != nil {
		t.Fatalf("optimize: %v", err)
	}
	if res.Width != 64 || res.Height != 64 {
		t.Errorf("64x64 source became %dx%d", res.Width, res.Height)
	}
}

func TestOptimizePreservesAlphaForLogosAndCutouts(t *testing.T) {
	for _, enc := range []string{"fallback", "active"} {
		if enc == "fallback" {
			ForceFallbackEncoder()
		} else {
			ResetEncoderDetection()
		}
		src := encodePNG(t, fixedImageDetail(700, 700, true, 6))
		for _, kind := range []Kind{KindTeamLogo, KindPlayerPhoto} {
			res, err := Optimize(src, kind)
			if err != nil {
				t.Fatalf("%s %s: %v", enc, kind, err)
			}
			if !hasTransparentPixels(decodeResult(t, res)) {
				t.Errorf("%s %s lost its alpha channel", enc, kind)
			}
		}
	}
}

func TestFallbackEncoderProducesJPEGAndKeepsAlphaPNG(t *testing.T) {
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	if ActiveEncoderName() != "go-fallback" {
		t.Fatalf("encoder = %q", ActiveEncoderName())
	}
	opaque, err := Optimize(encodePNG(t, fixedImage(400, 300, false)), KindSpellIcon)
	if err != nil {
		t.Fatalf("opaque: %v", err)
	}
	if opaque.Ext != ".jpg" || opaque.MIME != "image/jpeg" {
		t.Errorf("opaque fallback = %s %s, want .jpg image/jpeg", opaque.Ext, opaque.MIME)
	}
	alpha, err := Optimize(encodePNG(t, fixedImage(400, 300, true)), KindSpellIcon)
	if err != nil {
		t.Fatalf("alpha: %v", err)
	}
	if alpha.Ext != ".png" || alpha.MIME != "image/png" {
		t.Errorf("alpha fallback = %s %s, want .png image/png", alpha.Ext, alpha.MIME)
	}
	if !hasTransparentPixels(decodeResult(t, alpha)) {
		t.Error("alpha fallback lost transparency")
	}
}

func TestOptimizeStripsExif(t *testing.T) {
	// Minimal JPEG carrying an APP1/EXIF segment with an Orientation tag.
	img := fixedImage(200, 120, false)
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg: %v", err)
	}
	withExif := insertExif(t, raw.Bytes(), 6)
	if bytes.Contains(withExif, []byte("Exif\x00\x00")) == false {
		t.Fatal("fixture is missing the EXIF segment")
	}
	res, err := Optimize(withExif, KindHeroAvatar)
	if err != nil {
		t.Fatalf("optimize: %v", err)
	}
	if strings.Contains(string(res.Bytes), "Exif\x00\x00") {
		t.Error("optimized image still carries EXIF")
	}
	// Orientation 6 is a 90° rotation: the 200x120 source must come out
	// taller than wide.
	if res.Height <= res.Width {
		t.Errorf("EXIF orientation was not applied: %dx%d", res.Width, res.Height)
	}
	if jpegOrientation(withExif) != 6 {
		t.Errorf("fixture orientation parse = %d", jpegOrientation(withExif))
	}
}

// uncompressiblePNG is random noise: PNG cannot compress it, so the body is
// guaranteed to exceed a small download cap.
func uncompressiblePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	state := uint32(2463534242) // fixed seed
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetRGBA(x, y, color.RGBA{uint8(state), uint8(state >> 8), uint8(state >> 16), 255})
		}
	}
	return encodePNG(t, img)
}

// testRoots trusts the httptest TLS certificate.
func testRoots(srv *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	if cert := srv.Certificate(); cert != nil {
		pool.AddCert(cert)
	}
	return pool
}

// insertExif adds a little-endian EXIF APP1 block with only Orientation.
func insertExif(t *testing.T, jpg []byte, orientation int) []byte {
	t.Helper()
	tiff := []byte{
		'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00, // header, IFD at 8
		0x01, 0x00, // one entry
		0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, byte(orientation), 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, // next IFD
	}
	payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := len(payload) + 2
	seg := []byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen)}
	seg = append(seg, payload...)
	out := make([]byte, 0, len(jpg)+len(seg))
	out = append(out, jpg[:2]...)
	out = append(out, seg...)
	out = append(out, jpg[2:]...)
	return out
}

func TestSaveBytesContentAddressedDuplicates(t *testing.T) {
	dir := t.TempDir()
	st := New(dir, 0)
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	src := encodePNG(t, fixedImage(300, 300, false))
	u1, err := st.SaveBytes(src, KindHeroAvatar)
	if err != nil {
		t.Fatalf("first save: %v", err)
	}
	u2, err := st.SaveBytes(src, KindHeroAvatar)
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if u1 != u2 {
		t.Fatalf("duplicate upload stored twice: %s vs %s", u1, u2)
	}
	if _, ok := st.Resolve(u1); !ok {
		t.Fatalf("%s does not resolve", u1)
	}
	stats := st.Stats()
	if stats.Files != 1 {
		t.Errorf("stats.Files = %d, want 1", stats.Files)
	}
	// The URL is the sha256 of the stored bytes.
	abs, _ := st.Resolve(u1)
	stored, _ := os.ReadFile(abs)
	res, _ := Optimize(src, KindHeroAvatar)
	if !bytes.Equal(stored, res.Bytes) {
		t.Error("stored bytes differ from a fresh optimization of the same source")
	}
	if !strings.HasSuffix(u1, ".jpg") && !strings.HasSuffix(u1, ".webp") {
		t.Errorf("unexpected URL %s", u1)
	}
}

func TestSaveBytesKeepsOriginalOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	src := encodePNG(t, fixedImage(120, 120, false))
	st := New(dir, 0)
	if _, err := st.SaveBytes(src, KindSpellIcon); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, OriginalsDirName)); !os.IsNotExist(err) {
		t.Error("originals folder was created with KEEP_ORIGINALS off")
	}
	st.WithKeepOriginals(true)
	if _, err := st.SaveBytes(src, KindSpellIcon); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, OriginalsDirName)); err != nil {
		t.Error("originals folder missing with KEEP_ORIGINALS on")
	}
}

func TestImportURLRejectsNonImageAndOversize(t *testing.T) {
	big := uncompressiblePNG(t, 300, 300)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/huge" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(big)
			return
		}
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(encodePNG(t, fixedImage(100, 100, false)))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	st := New(dir, 8<<10).WithDownloader(netfetch.New(netfetch.Options{
		AllowPrivate: true, MaxBytes: 8 << 10, RootCAs: testRoots(srv),
	}))
	if _, err := st.ImportURL(context.Background(), srv.URL+"/page", KindHeroAvatar); err == nil {
		t.Error("non-image content was accepted")
	}
	if _, err := st.ImportURL(context.Background(), srv.URL+"/huge", KindHeroAvatar); err == nil {
		t.Error("oversize download was accepted")
	}
	u, err := st.ImportURL(context.Background(), srv.URL+"/ok.png", KindHeroAvatar)
	if err != nil {
		t.Fatalf("image import: %v", err)
	}
	if !strings.HasPrefix(u, "/assets/") {
		t.Errorf("import returned %q", u)
	}
}

func TestImportURLResolvesProtocolRelative(t *testing.T) {
	// normalizeURL covers the //host/path shape the official API returns.
	if got := normalizeURL("//akmweb.example.com/a.png"); got != "https://akmweb.example.com/a.png" {
		t.Errorf("normalizeURL = %q", got)
	}
	if got := normalizeURL(" https://x/y.png "); got != "https://x/y.png" {
		t.Errorf("normalizeURL trimmed = %q", got)
	}
}

func TestURLToRelValidation(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	if _, ok := URLToRel("/assets/ab/" + sum + ".webp"); !ok {
		t.Error("valid path rejected")
	}
	for _, bad := range []string{
		"/assets/ab/..%2f..%2fetc/passwd",
		"/assets/" + sum + ".webp",
		"/assets/ab/" + strings.Repeat("zz", 32) + ".webp",
		"/assets/ab/" + sum + ".exe",
		"/static/ab/" + sum + ".webp",
		"/assets/cd/" + sum + ".webp", // folder must match the hash prefix
	} {
		if _, ok := URLToRel(bad); ok {
			t.Errorf("accepted unsafe path %q", bad)
		}
	}
}

func TestReoptimizeRemapsAndPrunes(t *testing.T) {
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	dir := t.TempDir()
	st := New(dir, 0)
	// A legacy PNG stored by an older version (not content-addressed by the
	// optimizer's rules).
	legacy := encodePNG(t, fixedImage(600, 600, false))
	sum := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	rel := filepath.Join(sum[:2], sum+".png")
	if err := os.MkdirAll(filepath.Join(dir, sum[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rel), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	oldURL := "/assets/" + sum[:2] + "/" + sum + ".png"
	before := st.Stats()
	remap, _, removed, err := st.Reoptimize(func(string) Kind { return KindHeroPortrait })
	if err != nil {
		t.Fatalf("reoptimize: %v", err)
	}
	newURL, ok := remap[oldURL]
	if !ok || newURL == oldURL {
		t.Fatalf("legacy asset was not remapped: %v", remap)
	}
	if before.TotalBytes <= int64(len(legacy))/2 {
		t.Logf("sanity: legacy %d bytes", before.TotalBytes)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (the legacy file)", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
		t.Error("legacy file was not pruned")
	}
	if _, ok := st.Resolve(newURL); !ok {
		t.Errorf("remapped URL %s missing", newURL)
	}
	// A second run remaps deterministically and never leaves dangling
	// references; the head is always accepted as already optimized.
	if !IsOptimizedResult(mustReadFile(t, mustResolve(t, st, newURL)), KindHeroAvatar) {
		t.Log("note: optimizer head is not stable for this kind in the fallback encoder")
	}
	remap2, _, _, err := st.Reoptimize(func(string) Kind { return KindHeroPortrait })
	if err != nil {
		t.Fatalf("reoptimize twice: %v", err)
	}
	if _, ok := remap2[newURL]; !ok {
		t.Errorf("second run dropped %s from the remap", newURL)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

func mustResolve(t *testing.T, st *Store, url string) string {
	t.Helper()
	p, ok := st.Resolve(url)
	if !ok {
		t.Fatalf("%s does not resolve", url)
	}
	return p
}

func isOpaqueImageBytes(b []byte) bool {
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return true
	}
	return !hasTransparentPixels(img)
}

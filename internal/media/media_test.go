package media

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

const goodSVG = `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" width="100" height="100">
  <defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#1535C8"/><stop offset="1" stop-color="#C41F1B"/></linearGradient></defs>
  <rect x="0" y="0" width="100" height="100" fill="url(#g)" stroke="#fff" stroke-width="2"/>
  <path d="M0 0 L100 100" fill="none" stroke="#000" opacity="0.5"/>
  <circle cx="50" cy="50" r="10" fill="#C9A84C"><title>Crest</title></circle>
</svg>`

func TestSanitizeSVGAcceptsSafeArt(t *testing.T) {
	out, err := SanitizeSVG([]byte(goodSVG))
	if err != nil {
		t.Fatalf("safe SVG rejected: %v", err)
	}
	s := string(out)
	for _, want := range []string{`<svg`, `viewBox="0 0 100 100"`, `fill="url(#g)"`, `linearGradient id="g"`, `<title>Crest</title>`} {
		if !strings.Contains(s, want) {
			t.Errorf("sanitized SVG lost %q:\n%s", want, s)
		}
	}
	// Comments are dropped.
	out, err = SanitizeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><!-- operator note --><rect width="1" height="1"/></svg>`))
	if err != nil {
		t.Fatalf("comment rejected: %v", err)
	}
	if strings.Contains(string(out), "operator note") {
		t.Fatalf("comment survived sanitization: %s", out)
	}
}

func TestSanitizeSVGRejections(t *testing.T) {
	wrap := func(body string) []byte {
		return []byte(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10">` + body + `</svg>`)
	}
	cases := []struct {
		name string
		src  []byte
	}{
		{"script element", wrap(`<script>alert(1)</script>`)},
		{"script uppercase", wrap(`<SCRIPT>alert(1)</SCRIPT>`)},
		{"script with namespace", wrap(`<svg:script xmlns:svg="http://www.w3.org/2000/svg">alert(1)</svg:script>`)},
		{"onload attribute", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="1" height="1"/></svg>`)},
		{"onclick on child", wrap(`<rect width="10" height="10" onclick="alert(1)"/>`)},
		{"onmouseover with entities", wrap(`<rect width="10" height="10" ONMOUSEOVER="alert(1)"/>`)},
		{"foreignObject", wrap(`<foreignObject width="10" height="10"><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject>`)},
		{"foreignObject mixed case", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><body xmlns="http://www.w3.org/1999/xhtml">hi</body></foreignObject></svg>`)},
		{"external href", wrap(`<image href="https://evil.example/x.png" width="10" height="10"/>`)},
		{"external use", wrap(`<use href="https://evil.example/sprite.svg#x"/>`)},
		{"local use still rejected", wrap(`<use href="#local"/>`)},
		{"xlink remote href", wrap(`<a xlink:href="https://evil.example/"><rect width="1" height="1"/></a>`)},
		{"javascript href", wrap(`<a href="javascript:alert(1)"><rect width="1" height="1"/></a>`)},
		{"data uri fill", wrap(`<rect width="10" height="10" fill="url(data:image/svg+xml;base64,PHN2Zz4=)"/>`)},
		{"external url fill", wrap(`<rect width="10" height="10" fill="url(https://evil.example/x)"/>`)},
		{"style attribute", wrap(`<rect width="10" height="10" style="background:url(https://evil.example)"/>`)},
		{"style element", wrap(`<style>rect{fill:url(https://evil.example)}</style>`)},
		{"animate element", wrap(`<rect width="10" height="10"><animate attributeName="x" to="10"/></rect>`)},
		{"set element", wrap(`<set attributeName="onmouseover" to="alert(1)"/>`)},
		{"feImage filter", wrap(`<filter id="f"><feImage href="https://evil.example"/></filter>`)},
		{"DOCTYPE", []byte(`<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><text>&xxe;</text></svg>`)},
		{"external entity", []byte(`<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg xmlns="http://www.w3.org/2000/svg"/>`)},
		{"processing instruction", []byte(`<?xml-stylesheet href="https://evil.example/x.css"?><svg xmlns="http://www.w3.org/2000/svg"/>`)},
		{"non-svg root", []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`)},
		{"malformed xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect></svg>`)},
		{"empty", []byte(``)},
		{"wrong namespace", []byte(`<svg xmlns="http://evil.example/svg"><rect width="1" height="1"/></svg>`)},
		{"html embed", wrap(`<iframe src="https://evil.example"/>`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := SanitizeSVG(tc.src)
			if !errors.Is(err, ErrSVGRejected) {
				t.Fatalf("want ErrSVGRejected, got err=%v out=%q", err, out)
			}
			if out != nil {
				t.Fatalf("rejected SVG still returned output: %q", out)
			}
		})
	}
}

func TestSanitizeSVGEscapesTextContent(t *testing.T) {
	// Literal markup in a text node arrives as escaped entities; it must be
	// re-escaped in the output (never decoded into live markup).
	src := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><text>&lt;script&gt;alert(1)&lt;/script&gt; &amp; more</text></svg>`)
	out, err := SanitizeSVG(src)
	if err != nil {
		t.Fatalf("escaped text rejected: %v", err)
	}
	if strings.Contains(string(out), "<script>") {
		t.Fatalf("script tag became live markup: %s", out)
	}
	if !strings.Contains(string(out), "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(string(out), "&amp; more") {
		t.Fatalf("text not re-escaped: %s", out)
	}
}

func TestSanitizeSVGSizeLimit(t *testing.T) {
	big := append([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`), bytes.Repeat([]byte(" "), MaxSVGBytes)...)
	if _, err := SanitizeSVG(big); !errors.Is(err, ErrSVGRejected) {
		t.Fatalf("oversized SVG err = %v", err)
	}
}

func woff2Bytes(n int) []byte {
	b := make([]byte, n)
	copy(b, []byte("wOF2"))
	if n > 12 {
		copy(b[4:8], []byte{0, 1, 0, 0})
	}
	return b
}

func TestValidateFontTable(t *testing.T) {
	ttf := append([]byte{0x00, 0x01, 0x00, 0x00}, make([]byte, 32)...)
	ttfTrue := append([]byte("true"), make([]byte, 32)...)
	otf := append([]byte("OTTO"), make([]byte, 32)...)
	woff1 := append([]byte("wOFF"), make([]byte, 60)...)
	ttcf := append([]byte("ttcf"), make([]byte, 60)...)
	cases := []struct {
		name     string
		data     []byte
		wantErr  error
		wantExt  string
		wantMIME string
	}{
		{"woff2", woff2Bytes(64), nil, ".woff2", "font/woff2"},
		{"ttf 0x00010000", ttf, nil, ".ttf", "font/ttf"},
		{"ttf 'true'", ttfTrue, nil, ".ttf", "font/ttf"},
		{"otf", otf, nil, ".otf", "font/otf"},
		{"woff1 rejected", woff1, ErrFontInvalid, "", ""},
		{"collection rejected", ttcf, ErrFontInvalid, "", ""},
		{"random bytes", []byte("this is not a font at all, just text"), ErrFontInvalid, "", ""},
		{"png renamed to ttf", append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 40)...), ErrFontInvalid, "", ""},
		{"empty", []byte{}, ErrFontInvalid, "", ""},
		{"truncated woff2", []byte("wOF2\x00\x01"), ErrFontInvalid, "", ""},
		{"just over 2MB", woff2Bytes(MaxFontBytes + 1), ErrFontTooLarge, "", ""},
		{"exactly 2MB", woff2Bytes(MaxFontBytes), nil, ".woff2", "font/woff2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext, mime, err := ValidateFont(tc.data)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if ext != tc.wantExt || mime != tc.wantMIME {
					t.Fatalf("got ext=%q mime=%q", ext, mime)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestFontMIME(t *testing.T) {
	for ext, want := range map[string]string{".woff2": "font/woff2", ".TTF": "font/ttf", ".otf": "font/otf", ".eot": "application/octet-stream"} {
		if got := FontMIME(ext); got != want {
			t.Errorf("FontMIME(%q) = %q, want %q", ext, got, want)
		}
	}
}

type zipEntry struct {
	name string
	data []byte
	mode os.FileMode
	flag uint16
}

func buildZip(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		if e.flag != 0 {
			hdr.Flags = e.flag
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %q: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("zip write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestReadZipValid(t *testing.T) {
	data := buildZip(t, []zipEntry{
		{name: "Teams/alpha.png", data: []byte("a")},
		{name: "Teams/logo.png", data: []byte("b")},
		{name: "Sponsors/", data: nil, mode: os.ModeDir | 0o755},
		{name: "Sponsors/acme.svg", data: []byte("c")},
		{name: "top.txt", data: []byte("d")},
	})
	files, err := ReadZip(data)
	if err != nil {
		t.Fatalf("ReadZip: %v", err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Path] = string(f.Data)
	}
	if len(got) != 4 || got["Teams/alpha.png"] != "a" || got["Sponsors/acme.svg"] != "c" || got["top.txt"] != "d" {
		t.Fatalf("files = %+v", got)
	}
}

func TestReadZipUnsafeAndLimits(t *testing.T) {
	cases := []struct {
		name    string
		entries []zipEntry
		wantErr error
	}{
		{"parent traversal", []zipEntry{{name: "../evil.txt", data: []byte("x")}}, ErrZipUnsafe},
		{"nested traversal", []zipEntry{{name: "Teams/../../evil.txt", data: []byte("x")}}, ErrZipUnsafe},
		{"hidden traversal", []zipEntry{{name: "a/./b.txt", data: []byte("x")}}, ErrZipUnsafe},
		{"absolute path", []zipEntry{{name: "/etc/passwd", data: []byte("x")}}, ErrZipUnsafe},
		{"backslash path", []zipEntry{{name: `Teams\alpha.png`, data: []byte("x")}}, ErrZipUnsafe},
		{"drive letter", []zipEntry{{name: "C:/Windows/evil.dll", data: []byte("x")}}, ErrZipUnsafe},
		{"empty name", []zipEntry{{name: "", data: []byte("x")}}, ErrZipUnsafe},
		{"symlink entry", []zipEntry{{name: "link.png", data: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777}}, ErrZipUnsafe},
		{"encrypted entry", []zipEntry{{name: "secret.png", data: []byte("x"), flag: 0x1}}, ErrZipUnsafe},
		{"ok names pass", []zipEntry{{name: "a/b/c.png", data: []byte("x")}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := buildZip(t, tc.entries)
			files, err := ReadZip(data)
			if tc.wantErr == nil {
				if err != nil || len(files) != 1 {
					t.Fatalf("files=%v err=%v", files, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestReadZipTooManyFiles(t *testing.T) {
	entries := make([]zipEntry, MaxZipFiles+1)
	for i := range entries {
		entries[i] = zipEntry{name: "f" + strings.Repeat("x", 3) + string(rune('a'+i%26)) + ".txt", data: []byte{byte(i)}}
	}
	// Names must be unique so archive/zip is happy; add the index.
	for i := range entries {
		entries[i].name = "dir" + itoa(i) + "/file" + itoa(i) + ".txt"
	}
	data := buildZip(t, entries)
	if _, err := ReadZip(data); !errors.Is(err, ErrZipTooLarge) {
		t.Fatalf("too many files err = %v", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestReadZipBombAndArchiveLimit(t *testing.T) {
	if len(buildZip(t, []zipEntry{{name: "a.txt", data: []byte("x")}})) == 0 {
		t.Fatal("empty zip")
	}
	// One entry that expands past the per-entry cap: declared size alone
	// rejects it before decompression.
	big := buildZip(t, []zipEntry{{name: "bomb.bin", data: make([]byte, MaxZipEntryBytes+1)}})
	if len(big) > MaxZipArchive {
		t.Skipf("bomb archive compressed to %d bytes (> %d)", len(big), MaxZipArchive)
	}
	if _, err := ReadZip(big); !errors.Is(err, ErrZipTooLarge) {
		t.Fatalf("single-entry bomb err = %v", err)
	}
	// Total declared uncompressed size above 200 MB: 5 entries within the
	// per-entry cap but over the archive cap.
	chunk := make([]byte, 45<<20)
	entries := make([]zipEntry, 5)
	for i := range entries {
		entries[i] = zipEntry{name: "part" + itoa(i) + ".bin", data: chunk}
	}
	total := buildZip(t, entries)
	if len(total) > MaxZipArchive {
		t.Skipf("total bomb archive compressed to %d bytes", len(total))
	}
	if _, err := ReadZip(total); !errors.Is(err, ErrZipTooLarge) {
		t.Fatalf("multi-entry bomb err = %v", err)
	}
	// Archive larger than 50 MB is rejected before parsing.
	if _, err := ReadZip(make([]byte, MaxZipArchive+1)); !errors.Is(err, ErrZipTooLarge) {
		t.Fatalf("oversized archive err = %v", err)
	}
	// Garbage that is not a ZIP at all.
	if _, err := ReadZip([]byte("not a zip file")); !errors.Is(err, ErrZipUnsafe) {
		t.Fatalf("garbage err = %v", err)
	}
}

package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestBrandLogoDimensionLimitAndAlphaPreserved(t *testing.T) {
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	src := encodePNG(t, fixedImageDetail(1600, 800, true, 6))
	res, err := Optimize(src, KindBrandLogo)
	if err != nil {
		t.Fatalf("optimize brand logo: %v", err)
	}
	if res.Width > 1024 || res.Height > 1024 {
		t.Fatalf("brand logo is %dx%d; long side must be <= 1024", res.Width, res.Height)
	}
	if res.Width != 1024 {
		t.Fatalf("brand logo width = %d, want 1024 (1600 scaled to the long-side cap)", res.Width)
	}
	if !hasTransparentPixels(decodeResult(t, res)) {
		t.Fatal("brand logo lost its alpha channel")
	}
}

func TestCasterAndSponsorLimits(t *testing.T) {
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	cases := []struct {
		name string
		kind Kind
		w, h int
		max  int
	}{
		{"caster photo wide", KindCasterPhoto, 1200, 600, 512},
		{"caster photo tall", KindCasterPhoto, 500, 1500, 512},
		{"sponsor logo", KindSponsorLogo, 1200, 300, 512},
		{"sponsor logo tall", KindSponsorLogo, 400, 1100, 512},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := encodePNG(t, fixedImageDetail(tc.w, tc.h, true, 6))
			res, err := Optimize(src, tc.kind)
			if err != nil {
				t.Fatalf("optimize: %v", err)
			}
			if res.Width > tc.max || res.Height > tc.max {
				t.Fatalf("%s output %dx%d exceeds %d px", tc.kind, res.Width, res.Height, tc.max)
			}
			if res.Width != tc.max && res.Height != tc.max {
				t.Fatalf("%s long side = %dx%d, want %d", tc.kind, res.Width, res.Height, tc.max)
			}
			if !hasTransparentPixels(decodeResult(t, res)) {
				t.Fatalf("%s lost alpha", tc.kind)
			}
		})
	}
}

// fakeEncoder lets the new layout rules be tested without libwebp.
type fakeEncoder struct {
	lossySize    int
	lossyErr     error
	losslessSize int
	losslessOK   bool
	qualities    []int
	losslessUsed int
}

func (f *fakeEncoder) enc() *encoder {
	return &encoder{
		name: "fake",
		encode: func(img *image.RGBA, alpha bool, quality int) (encoded, error) {
			f.qualities = append(f.qualities, quality)
			if f.lossyErr != nil {
				return encoded{}, f.lossyErr
			}
			return encoded{data: bytes.Repeat([]byte{'L'}, f.lossySize), ext: ".webp", mime: "image/webp"}, nil
		},
		lossless: func(img *image.RGBA) (encoded, error) {
			f.losslessUsed++
			if !f.losslessOK {
				return encoded{}, errFakeNoLossless
			}
			return encoded{data: bytes.Repeat([]byte{'Z'}, f.losslessSize), ext: ".webp", mime: "image/webp"}, nil
		},
	}
}

var errFakeNoLossless = &fakeError{"no lossless"}

type fakeError struct{ s string }

func (e *fakeError) Error() string { return e.s }

func TestBrandLogoLosslessRule(t *testing.T) {
	lim := Limits[KindBrandLogo]
	img := fixedImage(64, 64, true)
	cases := []struct {
		name         string
		lossySize    int
		losslessSize int
		losslessOK   bool
		wantExt      string
		wantLossless bool
	}{
		// lossless (1499) <= 1.5 x lossy (1000): lossless wins.
		{"lossless within 1.5x lossy is chosen", 1000, 1499, true, ".webp", true},
		// Boundary: exactly 1500 <= 1500 → lossless.
		{"exact 1.5x boundary uses lossless", 1000, 1500, true, ".webp", true},
		// lossless (1501) > 1.5 x lossy (1000): lossy wins.
		{"lossless above 1.5x lossy falls back to lossy", 1000, 1501, true, ".webp", false},
		// No lossless support: lossy.
		{"no lossless capability uses lossy", 1000, 0, false, ".webp", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeEncoder{lossySize: tc.lossySize, losslessSize: tc.losslessSize, losslessOK: tc.losslessOK}
			res := encodeBrandLogo(img, lim, f.enc())
			if res.Bytes == nil {
				t.Fatal("no result")
			}
			if res.Ext != tc.wantExt {
				t.Fatalf("ext = %q, want %q", res.Ext, tc.wantExt)
			}
			gotLossless := len(res.Bytes) > 0 && res.Bytes[0] == 'Z'
			if gotLossless != tc.wantLossless {
				t.Fatalf("lossless chosen = %v, want %v (size %d)", gotLossless, tc.wantLossless, len(res.Bytes))
			}
			if tc.wantLossless && len(res.Bytes) != tc.losslessSize {
				t.Fatalf("lossless size = %d, want %d", len(res.Bytes), tc.losslessSize)
			}
			if !tc.wantLossless && len(res.Bytes) != tc.lossySize {
				t.Fatalf("lossy size = %d, want %d", len(res.Bytes), tc.lossySize)
			}
			// The lossy path must never go below quality 90.
			if len(f.qualities) == 0 {
				t.Fatal("lossy encoder was never consulted")
			}
			for _, q := range f.qualities {
				if q < 90 {
					t.Fatalf("lossy quality = %d, must be >= 90", q)
				}
			}
			// Alpha is requested for every lossy call.
			if res.Width != 64 || res.Height != 64 {
				t.Fatalf("size = %dx%d", res.Width, res.Height)
			}
		})
	}
}

func TestFrameArtLosslessWebPOnly(t *testing.T) {
	lim := Limits[KindFrameArt]
	if lim.MaxW != 1920 || lim.MaxH != 1080 || lim.TargetBytes != 500<<10 || !lim.KeepAlpha {
		t.Fatalf("frame art limits = %+v", lim)
	}
	img := fixedImage(64, 36, true)
	t.Run("lossless webp within 500 KB is used as-is", func(t *testing.T) {
		f := &fakeEncoder{losslessSize: 4096, losslessOK: true}
		res := encodeFrameArt(img, lim, f.enc())
		if res.Ext != ".webp" || res.MIME != "image/webp" || res.Quality != 100 {
			t.Fatalf("result = %s %s q=%d, want lossless .webp", res.Ext, res.MIME, res.Quality)
		}
		if len(res.Bytes) != 4096 {
			t.Fatalf("lossless bytes were re-encoded: %d", len(res.Bytes))
		}
		if len(f.qualities) != 0 {
			t.Fatalf("lossy encoder must never be called for frame art (qualities=%v)", f.qualities)
		}
		if !bytes.HasPrefix(res.Bytes, []byte("ZZZZ")) {
			t.Fatal("lossless payload not returned")
		}
	})
	cases := []struct {
		name string
		f    *fakeEncoder
	}{
		{"lossless webp over 500 KB falls back to PNG-8", &fakeEncoder{losslessSize: (500 << 10) + 1, losslessOK: true}},
		{"no lossless capability falls back to PNG-8", &fakeEncoder{losslessOK: false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := encodeFrameArt(img, lim, tc.f.enc())
			if res.Ext != ".png" || res.MIME != "image/png" {
				t.Fatalf("result = %s %s, want PNG-8 fallback", res.Ext, res.MIME)
			}
			decoded, err := png.Decode(bytes.NewReader(res.Bytes))
			if err != nil {
				t.Fatalf("decode fallback: %v", err)
			}
			pal, ok := decoded.(*image.Paletted)
			if !ok {
				t.Fatalf("fallback is %T, want PNG-8 (*image.Paletted)", decoded)
			}
			if len(pal.Palette) > 256 {
				t.Fatalf("palette has %d entries", len(pal.Palette))
			}
			if len(tc.f.qualities) != 0 {
				t.Fatalf("frame art must never use the lossy encoder (qualities=%v)", tc.f.qualities)
			}
			if res.Width != 64 || res.Height != 36 {
				t.Fatalf("size = %dx%d", res.Width, res.Height)
			}
		})
	}
}

func TestFrameArtFullSizeFallbackWithRealEncoder(t *testing.T) {
	// Without libwebp the pure-Go path must produce a 1920x1080 PNG-8 that
	// keeps transparency (alpha=0 inside the game window).
	ForceFallbackEncoder()
	defer ResetEncoderDetection()
	// A smooth transparent-to-opaque gradient compresses well and exercises
	// the quantizer at the full canvas size.
	img := image.NewNRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			a := uint8(0)
			if y < 140 || y >= 990 || x < 60 {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 160, A: a})
		}
	}
	src := encodePNG(t, img)
	res, err := Optimize(src, KindFrameArt)
	if err != nil {
		t.Fatalf("optimize frame art: %v", err)
	}
	if res.Width != 1920 || res.Height != 1080 {
		t.Fatalf("frame art resized to %dx%d", res.Width, res.Height)
	}
	if res.Ext != ".png" || res.MIME != "image/png" {
		t.Fatalf("fallback encoder produced %s %s; frame art needs PNG-8", res.Ext, res.MIME)
	}
	decoded, err := png.Decode(bytes.NewReader(res.Bytes))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := decoded.(*image.Paletted); !ok {
		t.Fatalf("fallback is %T, want PNG-8", decoded)
	}
	if _, _, _, a := decoded.At(960, 540).RGBA(); a != 0 {
		t.Fatalf("pixel inside the game window has alpha %d, want 0 (transparent)", a)
	}
	if _, _, _, a := decoded.At(10, 50).RGBA(); a == 0 {
		t.Fatal("opaque frame band became transparent")
	}
}

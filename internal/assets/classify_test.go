package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// opaqueSquare returns a fully opaque w×h image.
func opaqueSquare(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// circleIcon returns a 256×256 transparent canvas with a centered opaque disc
// (opaque ratio ≈ π/4 ≈ 0.785).
func circleIcon(r uint8, g uint8, b uint8) *image.NRGBA {
	const size = 256
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	cx, cy := float64(size)/2, float64(size)/2
	rad := float64(size)/2 - 2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if math.Hypot(dx, dy) <= rad {
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			}
		}
	}
	return img
}

// flatCircleIcon returns a 256×256 opaque-corner canvas (e.g. a JPEG avatar)
// with a dark rounded subject on a light background, so corners are uniform
// and the edge midpoints differ from the corner colour.
func flatCircleIcon() *image.NRGBA {
	const size = 256
	img := opaqueSquare(size, size, color.NRGBA{R: 240, G: 240, B: 240, A: 255})
	cx, cy := float64(size)/2, float64(size)/2
	rad := float64(size)/2 - 2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if math.Hypot(dx, dy) <= rad {
				img.SetNRGBA(x, y, color.NRGBA{R: 30, G: 60, B: 120, A: 255})
			}
		}
	}
	return img
}

func TestClassifyImageFixtures(t *testing.T) {
	cases := []struct {
		name string
		img  image.Image
		want string
	}{
		{"opaque 256 square", opaqueSquare(256, 256, color.NRGBA{R: 10, G: 20, B: 30, A: 255}), ClassSquareIcon},
		{"transparent circle 256", circleIcon(200, 40, 40), ClassCircleIcon},
		// A flat icon with opaque corners has opaque ratio 1.0 (outside the
		// 0.70–0.82 circle cutout band), so it stays a square icon.
		{"flat rounded icon with opaque canvas stays square-icon", flatCircleIcon(), ClassSquareIcon},
		{"transparent square 256 stays square-icon", func() image.Image {
			img := opaqueSquare(256, 256, color.NRGBA{R: 100, G: 100, B: 100, A: 255})
			for y := 0; y < 256; y++ {
				for x := 0; x < 8; x++ {
					img.SetNRGBA(x, y, color.NRGBA{})
					img.SetNRGBA(255-x, y, color.NRGBA{})
				}
			}
			return img
		}(), ClassSquareIcon},
		{"portrait 640x360 wide art", opaqueSquare(640, 360, color.NRGBA{R: 80, G: 90, B: 100, A: 255}), ClassPortraitArt},
		{"portrait 400x400 square art", opaqueSquare(400, 400, color.NRGBA{R: 80, G: 90, B: 100, A: 255}), ClassPortraitArt},
		{"portrait 300x600 tall art", opaqueSquare(300, 600, color.NRGBA{R: 80, G: 90, B: 100, A: 255}), ClassPortraitArt},
		{"canonical Fandom portrait 240x390", opaqueSquare(240, 390, color.NRGBA{R: 80, G: 90, B: 100, A: 255}), ClassPortraitArt},
		{"transparent cutout 300x600 art", circleIcon(10, 20, 30), ClassCircleIcon},
		{"small 8x8 icon", opaqueSquare(8, 8, color.NRGBA{R: 1, G: 2, B: 3, A: 255}), ClassSquareIcon},
		{"500x300 non-square short < 400 long < 600 rejects art", opaqueSquare(500, 300, color.NRGBA{R: 80, G: 90, B: 100, A: 255}), ClassSquareIcon},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := encodeTestPNG(t, tc.img)
			got, err := classifyImage(raw)
			if err != nil {
				t.Fatalf("classifyImage: %v", err)
			}
			if got != tc.want {
				t.Fatalf("classify = %q, want %q", got, tc.want)
			}
			got2, err := ClassifyImageBytes(raw)
			if err != nil || got2 != tc.want {
				t.Fatalf("ClassifyImageBytes = %q, %v", got2, err)
			}
			if ClassifyDecoded(tc.img) != tc.want {
				t.Fatalf("ClassifyDecoded = %q, want %q", ClassifyDecoded(tc.img), tc.want)
			}
		})
	}
}

func TestClassifyImageTransparentCutoutPortraitIsArt(t *testing.T) {
	// A tall canvas with a transparent background and a big opaque subject:
	// short side 600 >= 400 makes it portrait-art even though it is a cutout.
	img := image.NewNRGBA(image.Rect(0, 0, 600, 900))
	for y := 100; y < 800; y++ {
		for x := 80; x < 520; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	got, err := ClassifyImage(encodeTestPNG(t, img))
	if err != nil {
		t.Fatalf("ClassifyImage: %v", err)
	}
	if got != ClassPortraitArt {
		t.Fatalf("cutout tall art = %q, want %q", got, ClassPortraitArt)
	}
	if !AcceptsPortraitSlot(got) {
		t.Fatal("portrait-art should be accepted in the portrait slot")
	}
	for _, c := range []string{ClassCircleIcon, ClassSquareIcon, "unknown", ""} {
		if AcceptsPortraitSlot(c) {
			t.Errorf("AcceptsPortraitSlot(%q) = true", c)
		}
	}
}

func TestClassifyImageRejectsGarbage(t *testing.T) {
	if _, err := ClassifyImage([]byte("not an image")); err == nil {
		t.Fatal("garbage classified without error")
	}
}

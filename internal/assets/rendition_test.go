package assets

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func renditionSrc(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 7) % 255), G: uint8((y * 5) % 255), B: uint8(((x + y) * 3) % 255), A: 255})
		}
	}
	return encodeTestPNG(t, img)
}

func TestRenderRenditionNeverUpscalesAndFlagsLowRes(t *testing.T) {
	src := renditionSrc(t, 500, 500)
	res, err := RenderRendition(src, UsageLoading, Crop{X: 50, Y: 50, Zoom: 1})
	if err != nil {
		t.Fatalf("RenderRendition: %v", err)
	}
	if res.Width > 500 || res.Height > 500 {
		t.Fatalf("upscaled: got %dx%d from 500x500", res.Width, res.Height)
	}
	if !res.LowRes {
		t.Fatalf("500px source should be flagged lowRes")
	}
	if len(res.Bytes) == 0 || len(res.Bytes) > RenditionMaxBytes {
		t.Fatalf("bytes=%d exceeds budget %d", len(res.Bytes), RenditionMaxBytes)
	}
	if res.Quality < 85 && res.Quality != 0 {
		t.Fatalf("quality %d < 85", res.Quality)
	}
}

func TestRenderRenditionTargets2xAndBudget(t *testing.T) {
	src := renditionSrc(t, 1200, 2400)
	res, err := RenderRendition(src, UsageLoading, Crop{X: 50, Y: 40, Zoom: 1})
	if err != nil {
		t.Fatalf("RenderRendition: %v", err)
	}
	if res.Width != 344 || res.Height != 940 {
		t.Fatalf("loading rendition = %dx%d, want 344x940", res.Width, res.Height)
	}
	if res.LowRes {
		t.Fatalf("large source flagged lowRes")
	}
	if len(res.Bytes) > RenditionMaxBytes {
		t.Fatalf("rendition %d bytes > %d", len(res.Bytes), RenditionMaxBytes)
	}
}

func TestRenderRenditionDeterministicAndHash(t *testing.T) {
	src := renditionSrc(t, 900, 1600)
	c := Crop{X: 50, Y: 50, Zoom: 1}
	a, err := RenderRendition(src, UsagePick, c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RenderRendition(src, UsagePick, c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes, b.Bytes) {
		t.Fatalf("rendition is not deterministic")
	}
	if RenditionHash(a.Bytes) != RenditionHash(b.Bytes) || RenditionHash(a.Bytes) == "" {
		t.Fatalf("hash mismatch")
	}
	// A different crop changes the rendition (cache key + bytes).
	d, err := RenderRendition(src, UsagePick, Crop{X: 10, Y: 90, Zoom: 1.4})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a.Bytes, d.Bytes) {
		t.Fatalf("crop change did not change rendition")
	}
	if _, err := RenderRendition(src, "nope", c); err == nil {
		t.Fatalf("unknown usage should error")
	}
}

func TestComputeCropRectFocusCoverAndNeverBelowCover(t *testing.T) {
	// Landscape source, portrait target.
	left := ComputeCropRect(2000, 1000, 344, 940, Crop{X: 0, Y: 50, Zoom: 1})
	right := ComputeCropRect(2000, 1000, 344, 940, Crop{X: 100, Y: 50, Zoom: 1})
	if left.Min.X >= right.Min.X {
		t.Fatalf("X focus had no effect: left=%v right=%v", left, right)
	}
	// At zoom 1 the crop always covers the target aspect.
	for _, r := range []image.Rectangle{left, right} {
		got := float64(r.Dx()) / float64(r.Dy())
		want := 344.0 / 940.0
		if diff := got - want; diff > 0.01 || diff < -0.01 {
			t.Fatalf("crop aspect %.3f != target %.3f", got, want)
		}
	}
	// Zoom below 1 is clamped to cover (zoom 1).
	low := ComputeCropRect(2000, 1000, 344, 940, Crop{X: 50, Y: 50, Zoom: 0.2})
	full := ComputeCropRect(2000, 1000, 344, 940, Crop{X: 50, Y: 50, Zoom: 1})
	if low != full {
		t.Fatalf("zoom<1 must clamp to 1: %v vs %v", low, full)
	}
	// Zoom > 1 shrinks the window.
	zoomed := ComputeCropRect(2000, 1000, 344, 940, Crop{X: 50, Y: 50, Zoom: 1.5})
	if zoomed.Dx() >= full.Dx() || zoomed.Dy() >= full.Dy() {
		t.Fatalf("zoom 1.5 did not shrink window: %v vs %v", zoomed, full)
	}
	// Rect stays inside the source.
	if zoomed.Min.X < 0 || zoomed.Min.Y < 0 || zoomed.Max.X > 2000 || zoomed.Max.Y > 1000 {
		t.Fatalf("crop outside source: %v", zoomed)
	}
}

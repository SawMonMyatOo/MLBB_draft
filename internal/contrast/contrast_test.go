package contrast

import (
	"math"
	"testing"
)

func approx(t *testing.T, got, want, tol float64, label string) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.4f, want %.4f (±%.4f)", label, got, want, tol)
	}
}

func TestRatioWCAG(t *testing.T) {
	approx(t, Ratio("#000000", "#FFFFFF"), 21, 1e-6, "black/white")
	approx(t, Ratio("#FFFFFF", "#000000"), 21, 1e-6, "white/black (symmetric)")
	approx(t, Ratio("#777777", "#FFFFFF"), 4.478, 0.01, "#777/white")
	approx(t, Ratio("#FFFFFF", "#FFFFFF"), 1, 1e-6, "same color")
	// #767676 is the classic 4.5:1 threshold color on white.
	if r := Ratio("#767676", "#FFFFFF"); r < 4.5 || r > 4.7 {
		t.Errorf("#767676/white = %.3f, want >= 4.5", r)
	}
	// Alpha is composited over the other color.
	approx(t, Ratio("rgba(0,0,0,0)", "#FFFFFF"), 1, 1e-6, "transparent fg")
	// Invalid colors fail closed.
	if r := Ratio("not-a-color", "#FFFFFF"); r != 1 {
		t.Errorf("invalid ratio = %.2f, want 1", r)
	}
	// Short hex and named colors parse.
	approx(t, Ratio("#fff", "#000"), 21, 1e-6, "short hex")
	approx(t, Ratio("white", "black"), 21, 1e-6, "named colors")
}

func TestThresholdLargeText(t *testing.T) {
	cases := []struct {
		size   float64
		weight int
		want   float64
	}{
		{16, 400, 4.5}, {23.9, 900, 3.0}, {24, 400, 3.0}, {19, 600, 4.5}, {18.9, 900, 4.5},
		{19, 700, 3.0}, {32, 400, 3.0}, {18, 800, 4.5},
	}
	for _, c := range cases {
		if got := Threshold(c.size, c.weight); got != c.want {
			t.Errorf("Threshold(%v,%d) = %v, want %v", c.size, c.weight, got, c.want)
		}
	}
}

func TestChooseInkPreferredAndFallback(t *testing.T) {
	// The preferred color passes on a dark surface and is kept verbatim.
	c := ChooseInk("#FFFFFF", []string{"#0B1118"}, 20, 600)
	if !c.Pass || c.Ink != "#FFFFFF" || c.Backing || c.Outline {
		t.Fatalf("preferred pass = %+v", c)
	}
	// Dark preferred on dark falls back to theme paper (white).
	c = ChooseInk("#111318", []string{"#0B1118"}, 20, 600)
	if !c.Pass || c.Ink != DefaultPaper || c.Ratio < 4.5 {
		t.Fatalf("dark-on-dark fallback = %+v", c)
	}
	// White preferred on silver is readable but dark ink is better: preferred
	// still wins when its worst-case passes the threshold.
	c = ChooseInk("#FFFFFF", []string{"#E8EEF2"}, 20, 600)
	if !c.Pass {
		t.Fatalf("white on silver should pass: %+v", c)
	}
	// Theme tokens are honoured for the fallback pair.
	c = ChooseInk("#000000", []string{"#000000"}, 20, 600, map[string]string{"ink": "#101010", "paper": "#F0F0F0"})
	if !c.Pass || c.Ink != "#F0F0F0" {
		t.Fatalf("theme paper fallback = %+v", c)
	}
	// Mid-grey defeats both ink and paper at 4.5:1, so a backing plate/outline
	// is requested with a warning.
	c = ChooseInk("", []string{"#777777"}, 20, 600)
	if c.Pass || !c.Backing || !c.Outline || c.Warning == "" {
		t.Fatalf("mid-grey backing = %+v", c)
	}
	// Same surface at large-text threshold passes without backing.
	c = ChooseInk("", []string{"#777777"}, 24, 600)
	if !c.Pass || c.Backing {
		t.Fatalf("mid-grey large text = %+v", c)
	}
	// Worst-case across multiple surfaces decides.
	c = ChooseInk("#FFFFFF", []string{"#E8EEF2", "#FFFFFF"}, 16, 400)
	if !c.Pass || c.Ink == "#FFFFFF" {
		t.Fatalf("multi-surface = %+v", c)
	}
	// No surfaces falls back to the default dark base.
	c = ChooseInk("#FFFFFF", nil, 20, 600)
	if !c.Pass || c.Ink != "#FFFFFF" {
		t.Fatalf("nil surfaces = %+v", c)
	}
}

func TestResolveSurfaceSolidGradientPattern(t *testing.T) {
	profile := map[string]any{
		"mode":  "theme",
		"theme": map[string]string{"base": "#0B1118", "trim": "#4FD8FF"},
		"elements": []any{
			map[string]any{"id": "solid", "type": "shape", "z": 10.0, "x": 0.0, "y": 0.0, "w": 500.0, "h": 100.0,
				"style": map[string]any{"fill": "#123456"}},
			map[string]any{"id": "grad", "type": "shape", "z": 11.0, "x": 0.0, "y": 200.0, "w": 500.0, "h": 100.0,
				"style": map[string]any{"gradient": map[string]any{"stops": []any{
					map[string]any{"at": 0.0, "color": "#000000"},
					map[string]any{"at": 1.0, "color": "#FFFFFF"},
				}}}},
			map[string]any{"id": "pat", "type": "shape", "z": 12.0, "x": 0.0, "y": 400.0, "w": 500.0, "h": 100.0,
				"style": map[string]any{}, "props": map[string]any{"pattern": map[string]any{"base": "#101820", "highlight": "#FFBF69"}}},
			// Higher-z shape that does not intersect the target must be ignored.
			map[string]any{"id": "far", "type": "shape", "z": 50.0, "x": 900.0, "y": 900.0, "w": 100.0, "h": 100.0,
				"style": map[string]any{"fill": "#00FF00"}},
		},
	}
	has := func(cols []string, want string) bool {
		for _, c := range cols {
			if c == want {
				return true
			}
		}
		return false
	}
	el := func(y float64) map[string]any {
		return map[string]any{"id": "txt", "type": "text", "z": 30.0, "x": 10.0, "y": y, "w": 200.0, "h": 30.0,
			// Text color must never be returned as a surface.
			"style": map[string]any{"color": "#FF0000", "fontSize": 20.0}}
	}
	solid := ResolveSurface(profile, el(10))
	if !has(solid, "#123456") || has(solid, "#FF0000") {
		t.Errorf("solid surfaces = %v", solid)
	}
	grad := ResolveSurface(profile, el(210))
	if !has(grad, "#000000") || !has(grad, "#FFFFFF") || !has(grad, "#808080") {
		t.Errorf("gradient surfaces should include stops + midpoint: %v", grad)
	}
	pat := ResolveSurface(profile, el(410))
	if !has(pat, "#101820") || !has(pat, "#FFBF69") {
		t.Errorf("pattern surfaces = %v", pat)
	}
	// Own opaque plate/fill counts as a surface.
	own := map[string]any{"id": "own", "type": "text", "z": 30.0, "x": 10.0, "y": 10.0, "w": 200.0, "h": 30.0,
		"style": map[string]any{"fill": "#654321", "color": "#FFFFFF"}}
	cols := ResolveSurface(profile, own)
	if !has(cols, "#654321") || has(cols, "#123456") {
		t.Errorf("own opaque fill should hide the shape behind it: %v", cols)
	}
}

func TestResolveSurfaceCustomPNG16x9(t *testing.T) {
	colors := make([]string, 16*9)
	for i := range colors {
		colors[i] = "#0B1118"
	}
	// Cell (gx=15, gy=8) covers the bottom-right corner: x 1800..1920, y 960..1080.
	colors[8*16+15] = "#A1B2C3"
	profile := map[string]any{"mode": "png", "theme": map[string]string{"base": "#0B1118"}, "customFrameColors": colors}
	el := map[string]any{"id": "t", "type": "text", "z": 30.0, "x": 1850.0, "y": 1000.0, "w": 60.0, "h": 30.0, "style": map[string]any{"color": "#FFFFFF"}}
	cols := ResolveSurface(profile, el)
	found := false
	for _, c := range cols {
		if c == "#A1B2C3" {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom PNG 16x9 grid surface missing: %v", cols)
	}
	// A target in the top-left only sees the top-left cell, not the corner one.
	el2 := map[string]any{"id": "t2", "type": "text", "z": 30.0, "x": 10.0, "y": 10.0, "w": 60.0, "h": 30.0, "style": map[string]any{"color": "#FFFFFF"}}
	for _, c := range ResolveSurface(profile, el2) {
		if c == "#A1B2C3" {
			t.Errorf("unrelated PNG cell leaked into surface: %v", ResolveSurface(profile, el2))
		}
	}
}

func TestResolveSurfaceHighestZAndPolygon(t *testing.T) {
	// A polygon that does not cover the target centre must not become the
	// highest surface (mirrors the silver band / blue triangle separation).
	profile := map[string]any{
		"mode":  "theme",
		"theme": map[string]string{"base": "#0B1118"},
		"elements": []any{
			map[string]any{"id": "under", "type": "shape", "z": 10.0, "x": 0.0, "y": 0.0, "w": 400.0, "h": 100.0,
				"style": map[string]any{"fill": "#111111"}},
			map[string]any{"id": "tri", "type": "shape", "z": 20.0, "x": 0.0, "y": 0.0, "w": 400.0, "h": 100.0,
				"style": map[string]any{"fill": "#222222"},
				"props": map[string]any{"points": "0,0 50,0 50,100 0,100"}},
		},
	}
	el := map[string]any{"id": "t", "type": "text", "z": 30.0, "x": 200.0, "y": 10.0, "w": 150.0, "h": 30.0, "style": map[string]any{"color": "#FFFFFF"}}
	cols := ResolveSurface(profile, el)
	got := map[string]bool{}
	for _, c := range cols {
		got[c] = true
	}
	if got["#222222"] {
		t.Errorf("polygon not covering target centre was used: %v", cols)
	}
	if !got["#111111"] {
		t.Errorf("underlying solid surface missing: %v", cols)
	}
}

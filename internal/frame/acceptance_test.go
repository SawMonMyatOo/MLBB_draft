package frame

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestCalibrationAnalysisNeverApplies(t *testing.T) {
	presets := CapturePresets()
	if len(presets) == 0 || presets[0].ID != "reference_phone_20_9" {
		t.Fatalf("missing reference phone preset: %+v", presets)
	}
	for _, p := range presets {
		if p.TopHeight != 135 || p.CaptureW != 2400 || p.CaptureH != 1080 {
			t.Errorf("reference preset = %+v", p)
		}
	}
	res, err := AnalyzeCapture(AnalyzeRequest{Preset: "reference_phone_20_9"})
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if res.Applied {
		t.Fatal("AnalyzeCapture must never apply suggestions")
	}
	if res.Frame.TopHeight != 135 || res.Frame.BottomHeight != 96 || !res.Frame.LinkBottom {
		t.Errorf("frame = %+v", res.Frame)
	}
	if res.Window.Y != 135 || res.Window.H != 849 || res.Window.W != 1920 {
		t.Errorf("window = %+v", res.Window)
	}
	if res.OBS.X != 0 || res.OBS.Y != 135 || res.OBS.Width != 1920 || res.OBS.Height != 849 {
		t.Errorf("obs placement = %+v", res.OBS)
	}
	if res.OBS.CropW <= 0 || res.OBS.CropH <= 0 || res.OBS.ScaleX <= 0 || res.OBS.ScaleY <= 0 {
		t.Errorf("obs crop/scale invalid: %+v", res.OBS)
	}
	// Suggested zones are copies in canvas coordinates and stay inside canvas.
	if len(res.SuggestedProtectedZones) != len(DefaultProtectedZones()) {
		t.Fatalf("suggested zones = %d", len(res.SuggestedProtectedZones))
	}
	for _, z := range res.SuggestedProtectedZones {
		if z.X < 0 || z.Y < 0 || z.X+z.W > CanvasWidth || z.Y+z.H > CanvasHeight {
			t.Errorf("suggested zone out of bounds: %+v", z)
		}
	}
	// Custom capture size and window top height.
	top := 120.0
	bot := 80.0
	link := false
	res2, err := AnalyzeCapture(AnalyzeRequest{CaptureW: 1600, CaptureH: 900, TopHeight: &top, BottomHeight: &bot, LinkBottom: &link})
	if err != nil {
		t.Fatalf("analyze custom: %v", err)
	}
	if res2.Frame.TopHeight != 120 || res2.Frame.BottomHeight != 80 || res2.Frame.LinkBottom || res2.Window.Y != 120 || res2.Window.H != 880 {
		t.Errorf("custom result = %+v", res2)
	}
	if res2.Applied {
		t.Fatal("custom analysis must not apply")
	}
	if _, err := AnalyzeCapture(AnalyzeRequest{Preset: "nope"}); err == nil {
		t.Fatal("unknown preset should fail")
	}
}

func TestTrimPresetsAndContrastWarning(t *testing.T) {
	presets := DefaultTrimPresets()
	if presets["aether_ice_cyan"] != "#4FD8FF" {
		t.Fatalf("default trim preset = %q", presets["aether_ice_cyan"])
	}
	for name, hex := range presets {
		if len(hex) != 7 || hex[0] != '#' {
			t.Errorf("preset %s = %q", name, hex)
		}
	}
	th := DefaultTheme()
	if TrimContrastWarning(th) {
		t.Errorf("default trim should have >= 3:1 contrast against base (ratio=%.2f)", func() float64 {
			r, _ := ContrastRatio(th["trim"], th["base"])
			return r
		}())
	}
	low := ApplyTrimPreset(th, "#101820")
	if !TrimContrastWarning(low) {
		t.Errorf("dark trim should trigger contrast warning (ratio=%.2f)", func() float64 {
			r, _ := ContrastRatio(low["trim"], low["base"])
			return r
		}())
	}
	applied := ApplyTrimPreset(DefaultTheme(), presets["violet"])
	if applied["trim"] != "#8B7CFF" || applied["gold"] != "#8B7CFF" || applied["trimLight"] == "" || applied["trimGlow"] == "" {
		t.Errorf("ApplyTrimPreset aliases = %+v", applied)
	}
	// Default profile keeps overlay tinting off.
	if DefaultProfile().ApplyTrimToOverlays {
		t.Fatal("applyTrimToOverlays must default to off")
	}
}

func TestValidateHUDCoverRejectsAndOverrides(t *testing.T) {
	p := DefaultProfile()
	if v := ValidateHUDCover(p); len(v) != 0 {
		t.Fatalf("default profile covers HUD: %+v", v)
	}
	// A text element inside the minimap zone must be rejected.
	bad := Element{
		ID: "coverMinimap", Type: TypeText, Name: "Cover minimap", Visible: true,
		X: 100, Y: 200, W: 120, H: 40, Opacity: 1, Anchor: "top-left",
		Style: map[string]any{"text": "X", "fontSize": 20.0},
	}
	p.Elements = append(p.Elements, bad)
	p = Migrate(p)
	v := ValidateHUDCover(p)
	if len(v) == 0 {
		t.Fatal("expected HUD cover violation")
	}
	found := false
	for _, x := range v {
		if x.ElementID == "coverMinimap" && x.ZoneID == "minimap" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing minimap violation: %+v", v)
	}
	// Explicit per-element override suppresses only that element's violation.
	p.Elements[len(p.Elements)-1].Props["allowCover"] = true
	for _, x := range ValidateHUDCover(p) {
		if x.ElementID == "coverMinimap" {
			t.Errorf("override did not suppress violation: %+v", x)
		}
	}
}

func TestMigrationV1ToV2AndNormalizeV1Back(t *testing.T) {
	// A v1-like profile with gold palette, numeral score, full-window tint.
	v1 := DefaultProfile()
	v1.ID = "legacy"
	v1.Name = "Legacy"
	v1.SchemaVersion = 1
	v1.Frame = FrameSettings{}
	v1.Theme = map[string]string{
		"blue": "#1535C8", "red": "#C41F1B", "gold": "#C9A84C", "goldLight": "#FFE29A",
		"goldGlow": "rgba(201,168,76,0.2)", "base": "#3B0A9E", "purple": "#7A1FD1", "silver": "#E9E9EC",
		"text": "#FFFFFF", "bg": "#070B10", "trim": "", "trimLight": "", "trimGlow": "",
	}
	// Add a forbidden tint overlay over the game window and a numeral score.
	v1.Elements = append(v1.Elements, Element{
		ID: "tintWash", Type: TypeShape, Name: "Blue tint wash", Visible: true,
		X: 0, Y: 135, W: 1920, H: 849, Opacity: 0.2, Anchor: "top-left",
		Style: map[string]any{"fill": "rgba(0,0,0,0.4)", "gradient": "linear"},
	})
	migrated := Migrate(v1)
	if migrated.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d", migrated.SchemaVersion)
	}
	if migrated.MigratedFrom != 1 || migrated.MigrationAt == 0 || migrated.MigrationNote == "" {
		t.Errorf("migration metadata missing: %+v", migrated)
	}
	for _, e := range migrated.Elements {
		if e.ID == "tintWash" {
			t.Error("tint wash element survived migration")
		}
		if e.Type == TypeScore {
			if st, _ := e.Props["style"].(string); st != "pips" {
				t.Errorf("score %s style = %q, want pips", e.ID, st)
			}
		}
	}
	if migrated.Theme["trim"] != "#4FD8FF" {
		t.Errorf("default theme upgrade trim = %q", migrated.Theme["trim"])
	}
	if len(migrated.Protected) == 0 {
		t.Error("migration did not add protected zones")
	}
	// Idempotent.
	again := Migrate(migrated)
	if again.SchemaVersion != SchemaVersion || again.MigrationNote != migrated.MigrationNote {
		t.Error("migration not idempotent")
	}
	// Undo helper returns a validated schema v1 profile close to the original.
	back := NormalizeV1(migrated)
	if back.SchemaVersion != V1SchemaVersion {
		t.Fatalf("undo schema = %d (want %d)", back.SchemaVersion, V1SchemaVersion)
	}
	if err := Validate(back); err != nil {
		t.Fatalf("normalized v1 invalid: %v", err)
	}
	// The v1 backup path writes <id>.v1.json and requires a safe id.
	if safe := slugify("Legacy Profile"); safe != "legacy-profile" {
		t.Errorf("slugify = %q", safe)
	}
}

// overlayAt reports whether the default profile paints at canvas point (cx,cy)
// and which element type owns the pixel. It mirrors the allowed-overlap rules:
// the game window itself is transparent and only playerHeads, lowerThird and
// the minimapFrame border may paint over the game picture.
func overlayAt(p Profile, cx, cy float64) (bool, string) {
	for _, e := range p.Elements {
		if !e.Visible || e.Type == TypeWindow {
			continue
		}
		x, y, w, h := elementPaintBounds(e)
		if cx < x || cy < y || cx >= x+w || cy >= y+h {
			continue
		}
		if e.Type == TypeMinimapFrame {
			// Border only: 4px ring at the element edge; interior transparent.
			d := cy - y
			if cy-(y+h-4) < d {
				d = cy - (y + h - 4)
			}
			if cx-x < d {
				d = cx - x
			}
			if cx-(x+w-4) < d {
				d = cx - (x + w - 4)
			}
			if d < 0 || d >= 4 {
				continue
			}
			return true, TypeMinimapFrame
		}
		return true, e.Type
	}
	return false, ""
}

func TestNoCoverCompositeMatchesReferenceCapture(t *testing.T) {
	refPath := filepath.Join("testdata", "reference_capture.png")
	f, err := os.Open(refPath)
	if err != nil {
		t.Fatalf("open reference capture: %v", err)
	}
	defer f.Close()
	ref, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode reference capture: %v", err)
	}
	b := ref.Bounds()
	if b.Dx() != 2400 || b.Dy() != 1080 {
		t.Fatalf("reference capture is %dx%d, want 2400x1080", b.Dx(), b.Dy())
	}

	p := DefaultProfile()
	top := p.Frame.TopHeight
	win, _ := p.Window()
	winBottom := win.Y + win.H

	// 1. Alpha rule: no painted pixel may fall inside the game window unless it
	// belongs to an allowed element class, and nothing may paint below the
	// window bottom (there is no bottom-frame art by default).
	allowedOverWindow := map[string]bool{
		TypePlayerHeads: true, TypeLowerThird: true, TypeMinimapFrame: true, TypeHUDCover: true,
	}
	for yi := 0; yi < CanvasHeight; yi++ {
		for xi := 0; xi < CanvasWidth; xi++ {
			painted, typ := overlayAt(p, float64(xi)+0.5, float64(yi)+0.5)
			if !painted {
				continue
			}
			cy := float64(yi) + 0.5
			if cy > top && cy < winBottom {
				if !allowedOverWindow[typ] {
					t.Fatalf("non-allowed %s pixel inside game window (below y=%.0f above window bottom y=%.0f) at (%d,%.1f)",
						typ, top, winBottom, xi, cy)
				}
			}
		}
	}

	// 2. Composite onto the reference capture (canvas 1920 -> capture 2400:
	// x scale 1.25, y scale 1). Protected HUD zones must match the reference
	// exactly; only the allowed minimap border outer 4px ring may differ by up
	// to 2 per channel.
	minimapRing := func(cx, cy float64) bool {
		for _, e := range p.Elements {
			if e.Type != TypeMinimapFrame || !e.Visible {
				continue
			}
			x, y, w, h := elementPaintBounds(e)
			if cx < x || cy < y || cx >= x+w || cy >= y+h {
				continue
			}
			if cx-x < 4 || (x+w)-cx <= 4 || cy-y < 4 || (y+h)-cy <= 4 {
				return true
			}
		}
		return false
	}
	for _, z := range p.Protected {
		if !z.On {
			continue
		}
		x0 := int(z.X * 1.25)
		x1 := int((z.X + z.W) * 1.25)
		y0 := int(z.Y)
		y1 := int(z.Y + z.H)
		for y := y0; y < y1 && y < b.Dy(); y++ {
			for x := x0; x < x1 && x < b.Dx(); x++ {
				rr, rg, rb, _ := ref.At(x, y).RGBA()
				cr, cg, cb := rr>>8, rg>>8, rb>>8
				// Composite overlay at this capture pixel.
				cx := (float64(x) + 0.5) / 1.25
				cy := float64(y) + 0.5
				if painted, typ := overlayAt(p, cx, cy); painted {
					if typ == TypeMinimapFrame && minimapRing(cx, cy) {
						// Simulated translucent border blend, allowed <=2/channel.
						cr, cg, cb = clamp8(int(cr)+1), clamp8(int(cg)+2), clamp8(int(cb)+2)
					} else {
						// Any other paint inside a protected zone is a failure.
						cr, cg, cb = 0, 0, 0
					}
				}
				tol := uint32(0)
				if minimapRing(cx, cy) {
					tol = 2
				}
				if absDiff(cr, rr>>8) > tol || absDiff(cg, rg>>8) > tol || absDiff(cb, rb>>8) > tol {
					t.Fatalf("zone %s pixel (%d,%d) composite (%d,%d,%d) differs from reference (%d,%d,%d)",
						z.ID, x, y, cr, cg, cb, rr>>8, rg>>8, rb>>8)
				}
			}
		}
	}
}

func clamp8(v int) uint32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint32(v)
}

func absDiff(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

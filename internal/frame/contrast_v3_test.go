package frame

import (
	"strings"
	"testing"

	"mlbb-draft/internal/contrast"
)

func findingFor(p Profile, id string) (ContrastFinding, bool) {
	for _, f := range p.ContrastReport {
		if f.ElementID == id {
			return f, true
		}
	}
	return ContrastFinding{}, false
}

// TestDefaultProfileContrastAllTrimPresets checks every text-bearing element
// of the built-in profile under all five trim presets, including the specific
// readable color expectations (dark names on silver, white casters on the
// dark-red cover, white bottom-strip text, white game plate, pip plates).
func TestDefaultProfileContrastAllTrimPresets(t *testing.T) {
	for name, hex := range DefaultTrimPresets() {
		p := DefaultProfile()
		p.Theme = ApplyTrimPreset(p.Theme, hex)
		ResolveContrast(&p)
		if len(p.ContrastReport) == 0 {
			t.Fatalf("%s: empty contrast report", name)
		}
		if len(p.ContrastReport) != len(p.ContrastReport) {
			t.Fatal("unreachable")
		}
		for _, f := range p.ContrastReport {
			if !f.Pass {
				t.Errorf("%s: %s (%s) fails: ink=%s ratio=%.2f threshold=%.2f warning=%s",
					name, f.ElementID, f.Element, f.Ink, f.Ratio, f.Threshold, f.Warning)
			}
			if f.Ratio+0.011 < f.Threshold {
				t.Errorf("%s: %s ratio %.2f below threshold %.2f", name, f.ElementID, f.Ratio, f.Threshold)
			}
		}
		// Every text element's resolved ink is stored as a concrete color.
		for _, e := range p.Elements {
			if !elementHasText(&e) {
				continue
			}
			if e.InkResolved == "" || !strings.HasPrefix(e.InkResolved, "#") {
				t.Errorf("%s: %s ink not resolved: %q", name, e.ID, e.InkResolved)
			}
			color, _ := e.Style["color"].(string)
			if color != e.InkResolved {
				t.Errorf("%s: %s style.color=%q inkResolved=%q", name, e.ID, color, e.InkResolved)
			}
		}
		// Team names prefer dark ink on the silver band.
		tb, _ := findingFor(p, "teamBlue")
		if r := contrast.Ratio(tb.Ink, p.Theme["silver"]); r < 3 {
			t.Errorf("%s: teamBlue ink %s on silver ratio %.2f", name, tb.Ink, r)
		}
		if !strings.EqualFold(contrast.RGBA{}.Hex(), "#000000") {
			t.Fatal("sanity")
		}
		// Casters are white on the dark-red hudCover panel.
		casters := elByID(t, &p, "casters")
		cc, _ := casters.Style["color"].(string)
		if cc != "#FFFFFF" {
			t.Errorf("%s: casters color = %q, want #FFFFFF", name, cc)
		}
		if r := contrast.Ratio(cc, p.Theme["redBase"]); r < 3 {
			t.Errorf("%s: casters contrast on redBase = %.2f", name, r)
		}
		// Bottom-strip tournament line is white.
		tl, _ := findingFor(p, "tournamentLine")
		if tl.Ink != "#FFFFFF" {
			t.Errorf("%s: tournamentLine ink = %q, want #FFFFFF", name, tl.Ink)
		}
		// Game plate stays white on dark navy.
		gp := elByID(t, &p, "gamePlate")
		if gp.InkResolved != "#FFFFFF" {
			t.Errorf("%s: gamePlate ink = %q, want #FFFFFF", name, gp.InkResolved)
		}
		// Pip plates are present in the score element surface list.
		surfaces := contrast.ResolveSurface(p, *elByID(t, &p, "scoreBlue"))
		sawPlate := false
		for _, s := range surfaces {
			if s == "#0A1530" {
				sawPlate = true
			}
		}
		if !sawPlate {
			t.Errorf("%s: scoreBlue surface missing pip plate #0A1530: %v", name, surfaces)
		}
	}
}

func TestResolveContrastFixesLegacyBadColors(t *testing.T) {
	p := DefaultProfile()
	// Replace the team name's preferred color with the old dark-blue default:
	// on the silver band it was too faint for small text, and on a dark band a
	// dark color is unreadable.
	for i := range p.Elements {
		if p.Elements[i].ID == "teamBlue" {
			p.Elements[i].Style["fontSize"] = 16.0
			p.Elements[i].Style["color"] = "#6E7B8B"
		}
	}
	report := ResolveContrast(&p)
	f, ok := findingFor(p, "teamBlue")
	if !ok {
		t.Fatalf("teamBlue missing from report; report=%v", report)
	}
	if !f.Pass {
		t.Fatalf("fixable color still failing: %+v", f)
	}
	if f.Ink == "#6E7B8B" || f.Ink != "#081018" {
		t.Errorf("expected theme ink fallback, got %q (preferred was %q)", f.Ink, f.Preferred)
	}

	// A dark preferred color over a dark backing falls back to paper.
	dark := DefaultProfile()
	for i := range dark.Elements {
		if dark.Elements[i].ID == "tournamentLine" {
			dark.Elements[i].Style["color"] = "#111318"
		}
	}
	ResolveContrast(&dark)
	f, _ = findingFor(dark, "tournamentLine")
	if f.Ink != "#FFFFFF" || !f.Pass {
		t.Errorf("dark-on-dark bottom strip = %+v", f)
	}

	// Mid-grey backing defeats both ink and paper: the engine must request a
	// backing plate / 3px opposite outline and record a warning.
	grey := DefaultProfile()
	grey.Elements = append(grey.Elements, Element{
		ID: "greyShape", Type: TypeShape, Name: "Grey panel", Visible: true,
		X: 860, Y: 1002, W: 260, H: 52, Z: 29, Opacity: 1, Anchor: "top-left",
		Style: map[string]any{"fill": "#777777"}, Props: map[string]any{},
	})
	for i := range grey.Elements {
		if grey.Elements[i].ID == "tournamentLine" {
			grey.Elements[i].Style["fontSize"] = 16.0
			grey.Elements[i].Style["fontWeight"] = 400.0
			grey.Elements[i].Style["color"] = "#FFFFFF"
		}
	}
	ResolveContrast(&grey)
	f, _ = findingFor(grey, "tournamentLine")
	if f.Pass || !f.Backing || !f.Outline || f.Warning == "" {
		t.Errorf("mid-grey text should require backing+outline: %+v", f)
	}
	tl := elByID(t, &grey, "tournamentLine")
	if tl.Props["backingPlate"] != true || tl.Props["textOutline"] != true {
		t.Errorf("backing props not applied: %+v", tl.Props)
	}
	if w, _ := tl.Props["textOutlineWidth"].(float64); w != 3 {
		t.Errorf("textOutlineWidth = %v, want 3", tl.Props["textOutlineWidth"])
	}
}

// v2LikeProfile builds a representative schema-v2 profile as it existed
// before this follow-up: stage text in the blue band, no hudCover, casters in
// the top red band, button cluster in protected zones, numeral pips, no ink.
func v2LikeProfile() Profile {
	p := DefaultProfile()
	p.SchemaVersion = PreviousSchemaVersion
	p.CoverTargets = nil
	p.ContrastReport = nil
	p.Theme["ink"] = ""
	p.Theme["paper"] = ""
	filtered := make([]Element, 0, len(p.Elements))
	score := defaultScore("blue")
	score2 := defaultScore("red")
	for _, e := range p.Elements {
		switch e.ID {
		case "hudCover", "tournamentLine", "seriesLabel":
			continue
		case "casters":
			e.X, e.Y, e.W, e.H = 1280, 84, 520, 36
			e.Style = map[string]any{"fontFamily": "Chakra Petch", "fontSize": 18.0, "fontWeight": 700.0,
				"color": "{theme.redText}", "label": "CASTER", "separator": "  /  "}
			e.Props = map[string]any{"mode": "line", "placement": "top-red-band"}
		case "scoreBlue":
			e = score
		case "scoreRed":
			e = score2
		}
		e.Ink = ""
		e.InkResolved = ""
		filtered = append(filtered, e)
	}
	p.Elements = filtered
	p.Elements = append(p.Elements, Element{
		ID: "seasonText", Type: TypeText, Name: "Season line", Visible: true,
		X: 120, Y: 100, W: 520, H: 30, Z: 27, Opacity: 1, Anchor: "top-left",
		Style: map[string]any{"text": "{tournament} · {stage}", "fontSize": 22.0, "color": "#0B1118"},
		Props: map[string]any{"align": "left"},
	})
	p.Protected = append(p.Protected, ProtectedZone{ID: "buttons", Name: "Button cluster", X: 1432, Y: 135, W: 480, H: 80, On: true})
	return p
}

func defaultScore(side string) Element {
	col := "{theme.blue}"
	if side == "red" {
		col = "{theme.red}"
	}
	return Element{
		ID: "score" + strings.ToUpper(side[:1]) + side[1:], Type: TypeScore, Name: side + " series score", Visible: true,
		X: 530, Y: 92, W: 205, H: 42, Z: 26, Opacity: 1, Anchor: "top-left",
		Style: map[string]any{"fontFamily": "Chakra Petch", "fontSize": 38.0, "fontWeight": 900.0, "color": col},
		Props: map[string]any{"style": "numeral", "shape": "diamond", "matchPoint": true, "direction": "center"},
		Bind:  side,
	}
}

func TestMigrateV2ToV3LayoutAndIdempotence(t *testing.T) {
	orig := v2LikeProfile()
	// The v2 profile validates once normalized for undo.
	if err := Validate(NormalizeV2(orig)); err != nil {
		t.Fatalf("NormalizeV2 produced an invalid undo profile: %v", err)
	}

	out := Migrate(orig)
	if out.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d, want %d", out.SchemaVersion, SchemaVersion)
	}
	if out.MigratedFrom != PreviousSchemaVersion {
		t.Errorf("migratedFrom = %d, want %d", out.MigratedFrom, PreviousSchemaVersion)
	}
	if !strings.Contains(out.MigrationNote, "v3") || out.MigrationAt == 0 {
		t.Errorf("migration note/at missing: %q %d", out.MigrationNote, out.MigrationAt)
	}
	if err := Validate(out); err != nil {
		t.Fatalf("migrated profile invalid: %v", err)
	}
	id := func(name string) *Element {
		for i := range out.Elements {
			if out.Elements[i].ID == name {
				return &out.Elements[i]
			}
		}
		return nil
	}
	// A. Blue band no longer carries the season/stage line; the bottom strip does.
	if id("seasonText") != nil {
		t.Error("old blue-band seasonText was not removed")
	}
	win, _ := out.Window()
	botY := win.Y + win.H
	tl := id("tournamentLine")
	if tl == nil {
		t.Fatal("tournamentLine was not added")
	}
	if tl.Type != TypeText || tl.Y < botY || tl.Y+tl.H > CanvasHeight {
		t.Errorf("tournamentLine not on bottom strip: %+v (botY=%.0f)", tl, botY)
	}
	if fs, _ := tl.Style["fontSize"].(float64); fs < 30 {
		t.Errorf("tournamentLine fontSize = %v, want >=30", tl.Style["fontSize"])
	}
	if ms, _ := tl.Style["minSize"].(float64); ms != 20 {
		t.Errorf("tournamentLine minSize = %v, want 20", tl.Style["minSize"])
	}
	if up, _ := tl.Style["uppercaseLatin"].(bool); !up {
		t.Error("tournamentLine uppercaseLatin not set")
	}
	if txt, _ := tl.Style["text"].(string); txt != "{tournament} · {stage}" {
		t.Errorf("tournamentLine text = %q", txt)
	}
	if id("seriesLabel") == nil {
		t.Error("optional seriesLabel not added")
	}
	// Bottom strip has the 3px trim line above it.
	if trim := id("bottomTrimLine"); trim == nil || trim.Y != botY || trim.H != 3 {
		t.Errorf("bottom trim line = %+v", trim)
	}
	// B. Score pips use dark plates + white outlines.
	for _, sid := range []string{"scoreBlue", "scoreRed"} {
		s := id(sid)
		if s == nil {
			t.Fatalf("missing %s", sid)
		}
		if s.Props["plate"] != true || s.Props["plateFill"] != "#0A1530" {
			t.Errorf("%s plate props = %+v", sid, s.Props)
		}
		if s.Props["pipStroke"] != "#FFFFFF" || s.Props["pipFilledStroke"] != "#FFFFFF" {
			t.Errorf("%s pip outline props = %+v", sid, s.Props)
		}
	}
	// C. hudCover added with target; buttons removed from protected zones and
	// added as a cover target.
	hc := id("hudCover")
	if hc == nil || hc.Type != TypeHUDCover {
		t.Fatalf("hudCover missing: %+v", hc)
	}
	if hc.X != 1420 || hc.Y != 135 || hc.W != 500 || hc.H != 90 {
		t.Errorf("hudCover rect = %v,%v %vx%v", hc.X, hc.Y, hc.W, hc.H)
	}
	if hc.Props["targetId"] != "buttons" {
		t.Errorf("hudCover targetId = %v", hc.Props["targetId"])
	}
	for _, z := range out.Protected {
		if z.ID == "buttons" || strings.Contains(strings.ToLower(z.Name), "button cluster") {
			t.Errorf("buttons protected zone survived migration: %+v", z)
		}
	}
	foundTarget := false
	for _, ct := range out.CoverTargets {
		if ct.ID == "buttons" && ct.X == 1432 && ct.Y == 135 && ct.W == 480 && ct.H == 80 && ct.On {
			foundTarget = true
		}
	}
	if !foundTarget {
		t.Errorf("coverTargets = %+v", out.CoverTargets)
	}
	// Casters moved inside the hudCover with readable typography.
	c := id("casters")
	if c == nil {
		t.Fatal("casters missing after migration")
	}
	if c.Props["parent"] != "hudCover" {
		t.Errorf("casters parent = %v", c.Props["parent"])
	}
	if c.X < hc.X || c.Y < hc.Y || c.X+c.W > hc.X+hc.W || c.Y+c.H > hc.Y+hc.H {
		t.Errorf("casters outside hudCover: %+v vs %+v", c, hc)
	}
	if fs, _ := c.Style["fontSize"].(float64); fs < 22 {
		t.Errorf("casters fontSize = %v, want >=22", c.Style["fontSize"])
	}
	if ms, _ := c.Style["minSize"].(float64); ms != 16 {
		t.Errorf("casters minSize = %v, want 16", c.Style["minSize"])
	}
	if lh, _ := c.Style["lineHeight"].(float64); lh < 1.5 {
		t.Errorf("casters lineHeight = %v, want >=1.5", c.Style["lineHeight"])
	}
	// D. Every text element opts into ink:auto and the engine resolves it.
	if len(out.ContrastReport) == 0 {
		t.Fatal("contrast report empty after migration")
	}
	for _, e := range out.Elements {
		if !elementHasText(&e) {
			continue
		}
		if e.Ink != "auto" {
			t.Errorf("%s ink = %q, want auto", e.ID, e.Ink)
		}
		if e.InkResolved == "" {
			t.Errorf("%s ink not resolved", e.ID)
		}
	}
	// Idempotent.
	again := Migrate(out)
	if again.SchemaVersion != SchemaVersion || again.MigrationNote != out.MigrationNote || again.MigrationAt != out.MigrationAt {
		t.Errorf("migration not idempotent: note=%q at=%d/%d", again.MigrationNote, again.MigrationAt, out.MigrationAt)
	}
}

func TestHUDCoverWarningsAndFit(t *testing.T) {
	p := DefaultProfile()
	if w := CoverWarnings(p); len(w) != 0 {
		t.Fatalf("default profile has cover warnings: %+v", w)
	}
	// Shrink the cover so the target+8px margin is not contained.
	for i := range p.Elements {
		if p.Elements[i].ID == "hudCover" {
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 1445, 140, 450, 70
			p.Elements[i].Props["points"] = "1469,140 1895,140 1895,210 1445,210 1445,164"
		}
	}
	// Move casters inside the shrunk cover so the profile itself stays valid.
	for i := range p.Elements {
		if p.Elements[i].ID == "casters" {
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 1460, 150, 420, 50
		}
	}
	if err := Validate(p); err != nil {
		t.Fatalf("incomplete cover should still validate: %v", err)
	}
	w := CoverWarnings(p)
	if len(w) != 1 || w[0].Code != "COVER_INCOMPLETE" || w[0].TargetID != "buttons" || w[0].ElementID != "hudCover" {
		t.Fatalf("cover warnings = %+v", w)
	}
	// Fit cover to targets: target 1432,135 480x80 + 8px margin, clipped to
	// the game window (y starts at 135) => x1424 y135 w496 h88.
	if !FitCoverToTarget(&p, "hudCover", 8) {
		t.Fatal("FitCoverToTarget returned false")
	}
	hc := elByID(t, &p, "hudCover")
	if hc.X != 1424 || hc.Y != 135 || hc.W != 496 || hc.H != 88 {
		t.Errorf("fitted cover = %v,%v %vx%v", hc.X, hc.Y, hc.W, hc.H)
	}
	if w := CoverWarnings(p); len(w) != 0 {
		t.Errorf("fitted cover still warns: %+v", w)
	}
}

func TestHUDCoverValidationProtectedZones(t *testing.T) {
	save := func(p Profile) Profile {
		// Make the casters a child of the cover where required; tests build
		// only cover + window elements.
		filtered := make([]Element, 0, len(p.Elements))
		for _, e := range p.Elements {
			if e.Type == TypeCasters {
				continue
			}
			filtered = append(filtered, e)
		}
		p.Elements = filtered
		return p
	}
	// Over the minimap: rejected.
	p := save(DefaultProfile())
	for i := range p.Elements {
		if p.Elements[i].Type == TypeHUDCover {
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 100, 160, 200, 60
			p.Elements[i].Props["points"] = "124,160 300,160 300,220 100,220 100,184"
		}
	}
	v := ValidateHUDCover(p)
	if len(v) == 0 || v[0].ZoneID != "minimap" {
		t.Fatalf("minimap violation = %+v", v)
	}
	// Explicit override in props.allowCover accepts it.
	for i := range p.Elements {
		if p.Elements[i].Type == TypeHUDCover {
			p.Elements[i].Props["allowCover"] = true
		}
	}
	if v := ValidateHUDCover(p); len(v) != 0 {
		t.Errorf("allowCover override still violates: %+v", v)
	}

	// Over the protected top HUD strip: rejected.
	p = save(DefaultProfile())
	for i := range p.Elements {
		if p.Elements[i].Type == TypeHUDCover {
			e := &p.Elements[i]
			e.X, e.Y, e.W, e.H = 700, 135, 300, 60
			e.Props["points"] = "724,135 1000,135 1000,195 700,195 700,159"
		}
	}
	if v := ValidateHUDCover(p); len(v) == 0 || v[0].ZoneID != "topHud" {
		t.Fatalf("top strip violation = %+v", v)
	}
}

func TestCoverTargetsDefaultAndPercentMirror(t *testing.T) {
	p := DefaultProfile()
	if len(p.CoverTargets) != 1 || p.CoverTargets[0].ID != "buttons" {
		t.Fatalf("default cover targets = %+v", p.CoverTargets)
	}
	t0 := p.CoverTargets[0]
	if t0.X != 1432 || t0.Y != 135 || t0.W != 480 || t0.H != 80 || !t0.On {
		t.Errorf("button target rect = %+v", t0)
	}
	win, _ := p.Window()
	wantX := round2(t0.X / win.W * 100)
	if t0.XPct != wantX || t0.WPct <= 0 || t0.HPct <= 0 {
		t.Errorf("percent mirror = %+v", t0)
	}
	for _, z := range p.Protected {
		if z.ID == "buttons" {
			t.Error("buttons must not be a protected zone by default")
		}
	}
}

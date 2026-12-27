package frame

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"mlbb-draft/internal/contrast"
)

// migrateV2ToV3 upgrades a schema-v2 (or freshly migrated v1) profile to the
// v3 broadcast layout. It is idempotent: running it on a v3 profile is a
// no-op apart from normalizing derived percentages and contrast data.
func migrateV2ToV3(p *Profile, originalFrom int) {
	if p.SchemaVersion >= V3SchemaVersion {
		return
	}
	// Normalize metadata. A v1 profile that went through the v2 upgrade keeps
	// its original MigratedFrom (1); a pure v2 profile records 2.
	if originalFrom > 0 && originalFrom < 3 {
		p.MigratedFrom = originalFrom
	}
	def := DefaultProfile()

	// Protected zones: the button cluster is no longer a protected zone; it
	// becomes a cover target.
	protected := make([]ProtectedZone, 0, len(p.Protected))
	for _, z := range p.Protected {
		name := strings.ToLower(z.ID + " " + z.Name)
		if z.ID == "buttons" || strings.Contains(name, "button cluster") {
			continue
		}
		protected = append(protected, z)
	}
	p.Protected = protected
	if len(p.Protected) == 0 {
		p.Protected = DefaultProtectedZones()
	}

	// Cover target list.
	if len(p.CoverTargets) == 0 {
		p.CoverTargets = DefaultCoverTargets()
	}
	hasTarget := false
	for _, t := range p.CoverTargets {
		if t.On {
			hasTarget = true
			break
		}
	}
	if !hasTarget {
		p.CoverTargets = append(p.CoverTargets, DefaultCoverTargets()...)
	}

	// Find default building blocks from the built-in v3 profile.
	var defCover, defCasters, defTournament, defSeriesLabel *Element
	for i := range def.Elements {
		e := def.Elements[i]
		switch e.ID {
		case "hudCover":
			defCover = &e
		case "casters":
			defCasters = &e
		case "tournamentLine":
			defTournament = &e
		case "seriesLabel":
			defSeriesLabel = &e
		}
	}

	// Blue band: remove the long season/stage text; the blue band now only
	// holds the pips and an optional empty short label (e.g. "BO3").
	hasHUDCover := false
	hasTournament := false
	for i := 0; i < len(p.Elements); i++ {
		e := &p.Elements[i]
		switch {
		case e.Type == TypeHUDCover:
			hasHUDCover = true
		case e.ID == "tournamentLine":
			hasTournament = true
		case e.ID == "seasonText" && e.Type == TypeText:
			// Drop the old blue-band stage/tournament line.
			p.Elements = append(p.Elements[:i], p.Elements[i+1:]...)
			i--
			continue
		}
	}

	// Add the red-side hudCover if the profile does not have one yet.
	if !hasHUDCover && defCover != nil {
		p.Elements = append(p.Elements, defCover.Clone())
		hasHUDCover = true
	}

	// Move the casters element into the hudCover if it still has a default
	// top-red-band placement (or overlaps the removed blue-band caption).
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Type != TypeCasters {
			continue
		}
		placement, _ := e.Props["placement"].(string)
		moved := false
		for _, ce := range p.Elements {
			if ce.Type == TypeHUDCover && ce.ID == "hudCover" {
				// default placement or overlapping top band: move into cover.
				if placement == "" || placement == "top-red-band" ||
					(e.Y >= 85 && e.Y < ce.Y+ce.H && e.Y+e.H > ce.Y) {
					moved = true
				}
				// If it already sits inside the cover, keep its position.
				if e.X >= ce.X && e.Y >= ce.Y && e.X+e.W <= ce.X+ce.W+0.5 && e.Y+e.H <= ce.Y+ce.H+0.5 {
					placement = "custom"
					moved = false
				}
				if moved && defCasters != nil {
					*e = defCasters.Clone()
					e.ID = "casters"
				}
			}
		}
		if e.Type == TypeCasters {
			if e.Ink == "" {
				e.Ink = "auto"
			}
			if e.Style == nil {
				e.Style = map[string]any{}
			}
			// Ensure the caster panel typography is fully visible inside the
			// cover: >=22 px, autoFit min 16, line-height >=1.5 for Myanmar.
			if _, ok := e.Style["fontSize"]; !ok {
				e.Style["fontSize"] = 22.0
			}
			if _, ok := e.Style["minSize"]; !ok {
				e.Style["minSize"] = 16.0
			}
			if _, ok := e.Style["lineHeight"]; !ok {
				e.Style["lineHeight"] = 1.5
			}
			if _, ok := e.Style["autoFit"]; !ok {
				e.Style["autoFit"] = true
			}
		}
	}

	// Bottom strip: add the tournament/stage line if missing.
	if !hasTournament && defTournament != nil {
		// Keep it on the current bottom strip even when bottomHeight changed.
		copyEl := defTournament.Clone()
		win, _ := p.Window()
		copyEl.Y = win.Y + win.H + 24
		copyEl.X = 280
		copyEl.W = 1320
		p.Elements = append(p.Elements, copyEl)
	}

	// Optional short label on the blue band, default empty.
	if defSeriesLabel != nil {
		has := false
		for _, e := range p.Elements {
			if e.ID == "seriesLabel" {
				has = true
			}
		}
		if !has {
			p.Elements = append(p.Elements, defSeriesLabel.Clone())
		}
	}

	// Score pips: replace dark-on-blue style with dark plate + white outline.
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Type != TypeScore {
			continue
		}
		if e.Props == nil {
			e.Props = map[string]any{}
		}
		if e.Style == nil {
			e.Style = map[string]any{}
		}
		if st, _ := e.Style["style"].(string); st == "" {
			e.Style["style"] = "pips"
		}
		e.Props["plate"] = true
		e.Props["plateFill"] = "#0A1530"
		e.Props["plateStroke"] = "rgba(255,255,255,0.18)"
		e.Props["pipStroke"] = "#FFFFFF"
		e.Props["pipStrokeWidth"] = 2.0
		e.Props["pipFilledStroke"] = "#FFFFFF"
		e.Props["pipFilledStrokeWidth"] = 1.5
	}
	// Clean up legacy score styles that may be stored in props instead of style.
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Type == TypeScore && e.Props != nil {
			if st, _ := e.Props["style"].(string); st == "numeral" || st == "both" {
				e.Props["style"] = "pips"
			}
		}
	}

	// Every text-bearing element gets ink: auto by default.
	for i := range p.Elements {
		e := &p.Elements[i]
		if elementHasText(e) && e.Ink == "" {
			e.Ink = "auto"
		}
	}

	if p.MigrationNote == "" || originalFrom < 3 {
		p.MigrationNote = "Migrated frame profile to v3: moved {tournament} · {stage} to the bottom strip; blue band keeps pips only; " +
			"removed the button cluster from protected zones and added it as a cover target; added the red-side hudCover with the CASTER label and names inside; " +
			"switched score pips to dark plates with white outlines; enabled automatic text contrast (ink:auto) and hid player heads by default."
	}
	p.MigrationAt = time.Now().UnixMilli()
	SyncCoverTargets(p)
	ResolveContrast(p)
}

// NormalizeV2 fills the fields Validate needs for a schema-v2 profile restored
// from an <id>.v2.json undo backup without applying v3 layout changes.
func NormalizeV2(p Profile) Profile {
	p = NormalizeV1(p)
	p.SchemaVersion = PreviousSchemaVersion
	// All theme tokens required by v3 validation.
	for k, v := range DefaultTheme() {
		if strings.TrimSpace(p.Theme[k]) == "" {
			p.Theme[k] = v
		}
	}
	if p.SchemaVersion == 0 {
		p.SchemaVersion = PreviousSchemaVersion
	}
	for i := range p.Elements {
		if p.Elements[i].Visible == false {
			// keep explicit hidden
		}
	}
	return p
}

// elementHasText reports whether an element renders text that must pass the
// contrast engine.
func elementHasText(e *Element) bool {
	switch e.Type {
	case TypeText, TypeTeamBlock, TypeScore, TypeGamePlate, TypeCasters, TypeLowerThird:
		return true
	}
	return false
}

func elementTextStyle(e *Element) (size float64, weight int) {
	size, weight = 20, 600
	if e.Style == nil {
		return
	}
	if v, ok := numProp(e.Style, "fontSize"); ok && v > 0 {
		size = v
	}
	if v, ok := numProp(e.Style, "fontWeight"); ok && v > 0 {
		weight = int(v)
	}
	switch e.Type {
	case TypeCasters:
		if size < 22 {
			size = 22
		}
		if weight < 700 {
			weight = 700
		}
	case TypeScore:
		// Pips are non-text UI parts: 3:1 threshold.
		size = 26
		weight = 700
	}
	return
}

func preferredTextColor(p Profile, e *Element) string {
	if e.Style == nil {
		return ""
	}
	raw, _ := e.Style["color"].(string)
	if raw == "" {
		return ""
	}
	return ResolveTheme(raw, p.Theme)
}

// ResolveContrast runs the deterministic contrast engine over every
// text-bearing element. For ink:auto it chooses the preferred color when it
// passes, otherwise theme.ink/paper, and stores the concrete result in
// InkResolved plus style.color. When even those fail it adds a backing plate
// and a 3 px opposite-color outline and records a warning in the report.
func ResolveContrast(p *Profile) []ContrastFinding {
	if p == nil {
		return nil
	}
	report := make([]ContrastFinding, 0)
	for i := range p.Elements {
		e := &p.Elements[i]
		if !e.Visible || !elementHasText(e) {
			continue
		}
		if e.Ink == "" {
			e.Ink = "auto"
		}
		if e.Style == nil {
			e.Style = map[string]any{}
		}
		if e.Props == nil {
			e.Props = map[string]any{}
		}
		surfaces := contrast.ResolveSurface(*p, *e)
		preferred := preferredTextColor(*p, e)
		// An explicit ink (not auto) overrides the engine's preferred color.
		if e.Ink != "auto" {
			if v := ResolveTheme(e.Ink, p.Theme); v != "" {
				preferred = v
			}
		}
		if e.Type == TypeGamePlate {
			// The game plate's background comes from its own fill/gradient.
			if len(surfaces) == 0 && e.Style != nil {
				surfaces = []string{ResolveTheme(fmt.Sprint(e.Style["fill"]), p.Theme)}
			}
		}
		size, weight := elementTextStyle(e)
		choice := contrast.ChooseInk(preferred, surfaces, size, weight, p.Theme)
		// For score pips the element color is the pip fill; the plate creates
		// the dark surface. ChooseInk's 3:1 threshold applies (size 26).
		e.Style["color"] = choice.Ink
		e.InkResolved = choice.Ink
		if e.Type == TypeCasters {
			e.Style["labelColor"] = choice.Ink
		}
		if choice.Backing {
			e.Props["backingPlate"] = true
			e.Props["textOutline"] = true
			e.Props["textOutlineWidth"] = 3.0
			outline := p.Theme["paper"]
			if strings.EqualFold(choice.Ink, p.Theme["paper"]) {
				outline = p.Theme["ink"]
			}
			if outline == "" {
				outline = contrast.DefaultInk
			}
			e.Props["textOutlineColor"] = outline
			e.Style["textShadow"] = "0 0 3px " + outline
		} else {
			delete(e.Props, "backingPlate")
			delete(e.Props, "textOutline")
			delete(e.Props, "textOutlineWidth")
			delete(e.Props, "textOutlineColor")
			delete(e.Style, "textShadow")
		}
		report = append(report, ContrastFinding{
			ElementID: e.ID, Element: e.Name, Preferred: preferred, Ink: choice.Ink,
			Ratio: round2(choice.Ratio), Threshold: choice.Threshold, Pass: choice.Pass,
			Backing: choice.Backing, Outline: choice.Outline, Warning: choice.Warning, Surface: choice.Surface,
		})
	}
	p.ContrastReport = report
	return report
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

// SyncCoverTargets keeps the window-percentage mirror of each cover target in
// sync with its pixel rectangle.
func SyncCoverTargets(p *Profile) {
	win, ok := p.Window()
	if !ok || win.W <= 0 || win.H <= 0 {
		win.W, win.H = CanvasWidth, CanvasHeight-DefaultFrameSettings().TopHeight-DefaultFrameSettings().BottomHeight
	}
	for i := range p.CoverTargets {
		t := &p.CoverTargets[i]
		t.XPct = round2(t.X / win.W * 100)
		t.YPct = round2((t.Y - win.Y) / win.H * 100)
		t.WPct = round2(t.W / win.W * 100)
		t.HPct = round2(t.H / win.H * 100)
	}
}

// CoverWarnings returns non-blocking COVER_INCOMPLETE warnings when a visible
// hudCover does not fully contain its target plus the required 8 px margin
// (clipped to the canvas edge, where there is no room for margin).
func CoverWarnings(p Profile) []CoverWarning {
	out := []CoverWarning{}
	const margin = 8.0
	for _, e := range p.Elements {
		if e.Type != TypeHUDCover || !e.Visible {
			continue
		}
		targetID, _ := e.Props["targetId"].(string)
		if targetID == "" {
			continue
		}
		var target *CoverTarget
		for i := range p.CoverTargets {
			if p.CoverTargets[i].ID == targetID {
				target = &p.CoverTargets[i]
				break
			}
		}
		if target == nil || !target.On {
			continue
		}
		ex, ey, ew, eh := elementPaintBounds(e)
		x0 := target.X - margin
		y0 := target.Y - margin
		x1 := target.X + target.W + margin
		y1 := target.Y + target.H + margin
		x0, y0, x1, y1 = clampToCoverArea(p, x0, y0, x1, y1)
		if margin2, _ := numProp(e.Props, "coverMargin"); margin2 > margin {
			// Optional extra margin must be honoured too.
			x0, y0 = target.X-margin2, target.Y-margin2
			x1, y1 = target.X+target.W+margin2, target.Y+target.H+margin2
			x0, y0, x1, y1 = clampToCoverArea(p, x0, y0, x1, y1)
		}
		if !rectInside(x0, y0, x1-x0, y1-y0, ex, ey, ew, eh) {
			out = append(out, CoverWarning{
				Code: "COVER_INCOMPLETE", ElementID: e.ID, TargetID: target.ID, Margin: margin,
				Message: fmt.Sprintf("%s does not fully cover %s plus the %.0f px margin", e.Name, target.Name, margin),
			})
		}
	}
	return out
}

// clampToCoverArea clips a rectangle (usually target + margin) to the game
// window, where a hudCover lives. A target touching the window edge needs no
// margin beyond the window because the frame band already covers that strip.
func clampToCoverArea(p Profile, x0, y0, x1, y1 float64) (float64, float64, float64, float64) {
	ax, ay, aw, ah := 0.0, 0.0, float64(CanvasWidth), float64(CanvasHeight)
	if win, ok := p.Window(); ok && win.W > 0 && win.H > 0 {
		ax, ay, aw, ah = win.X, win.Y, win.W, win.H
	}
	if x0 < ax {
		x0 = ax
	}
	if y0 < ay {
		y0 = ay
	}
	if x1 > ax+aw {
		x1 = ax + aw
	}
	if y1 > ay+ah {
		y1 = ay + ah
	}
	return x0, y0, x1, y1
}

// CoverTargetByID returns a copy of the target.
func (p Profile) CoverTargetByID(id string) (CoverTarget, bool) {
	for _, t := range p.CoverTargets {
		if t.ID == id {
			return t, true
		}
	}
	return CoverTarget{}, false
}

// FitCoverToTarget resizes the named hudCover element to its linked target
// plus margin, clamped to the canvas. It is used by the editor's Fit button.
func FitCoverToTarget(p *Profile, coverID string, margin float64) bool {
	if margin <= 0 {
		margin = 8
	}
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Type != TypeHUDCover || (coverID != "" && e.ID != coverID) {
			continue
		}
		tid, _ := e.Props["targetId"].(string)
		t, ok := p.CoverTargetByID(tid)
		if !ok {
			return false
		}
		x0, y0 := t.X-margin, t.Y-margin
		x1, y1 := t.X+t.W+margin, t.Y+t.H+margin
		x0, y0, x1, y1 = clampToCoverArea(*p, x0, y0, x1, y1)
		e.X, e.Y, e.W, e.H = x0, y0, x1-x0, y1-y0
		// Keep a polygon chamfer consistent with the new rectangle.
		if shape, _ := e.Props["shape"].(string); shape == "polygon" {
			ch, _ := numProp(e.Props, "chamferLeft")
			if ch <= 0 {
				ch = 24
			}
			e.Props["chamferLeft"] = ch
			e.Props["points"] = fmt.Sprintf("%.0f,%.0f %.0f,%.0f %.0f,%.0f %.0f,%.0f %.0f,%.0f",
				x0+ch, y0, x1, y0, x1, y1, x0, y1, x0, y0+ch)
		}
		return true
	}
	return false
}

// ContrastSummary returns the worst failures in a compact form for the admin
// contrast report endpoint.
func ContrastSummary(p Profile) map[string]any {
	warnings := []ContrastFinding{}
	pass := 0
	for _, f := range p.ContrastReport {
		if f.Pass {
			pass++
		} else {
			warnings = append(warnings, f)
		}
	}
	sort.SliceStable(warnings, func(i, j int) bool { return warnings[i].Ratio < warnings[j].Ratio })
	return map[string]any{
		"total": len(p.ContrastReport), "pass": pass, "fail": len(warnings),
		"warnings": warnings, "report": p.ContrastReport,
	}
}

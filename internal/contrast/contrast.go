// Package contrast implements the deterministic WCAG contrast engine used by
// the broadcast frame. It has no IO and no dependency on the frame package so
// both the server and tests can use it freely.
package contrast

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// DefaultInk and DefaultPaper are the two fallback text colors.
const (
	DefaultInk   = "#081018"
	DefaultPaper = "#FFFFFF"
)

// RGBA is a parsed color. Alpha is 0..1.
type RGBA struct{ R, G, B, A float64 }

// ParseColor accepts #rgb, #rrggbb, #rrggbbaa, rgb()/rgba() and the common
// named colors used by the frame renderer.
func ParseColor(s string) (RGBA, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return RGBA{}, false
	}
	switch s {
	case "transparent":
		return RGBA{0, 0, 0, 0}, true
	case "white":
		return RGBA{255, 255, 255, 1}, true
	case "black":
		return RGBA{0, 0, 0, 1}, true
	case "red":
		return RGBA{255, 0, 0, 1}, true
	case "navy":
		return RGBA{0, 0, 128, 1}, true
	}
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		if len(h) == 3 || len(h) == 4 {
			var r, g, b, a strings.Builder
			r.WriteByte(h[0])
			r.WriteByte(h[0])
			g.WriteByte(h[1])
			g.WriteByte(h[1])
			b.WriteByte(h[2])
			b.WriteByte(h[2])
			if len(h) == 4 {
				a.WriteByte(h[3])
				a.WriteByte(h[3])
			} else {
				a.WriteString("ff")
			}
			h = r.String() + g.String() + b.String() + a.String()
		}
		if len(h) == 6 {
			h += "ff"
		}
		if len(h) != 8 {
			return RGBA{}, false
		}
		v, err := strconv.ParseUint(h, 16, 64)
		if err != nil {
			return RGBA{}, false
		}
		return RGBA{float64((v >> 24) & 255), float64((v >> 16) & 255), float64((v >> 8) & 255), float64(v&255) / 255}, true
	}
	if strings.HasPrefix(s, "rgb(") || strings.HasPrefix(s, "rgba(") {
		open := strings.IndexByte(s, '(')
		close := strings.LastIndexByte(s, ')')
		if open < 0 || close <= open {
			return RGBA{}, false
		}
		parts := strings.FieldsFunc(s[open+1:close], func(r rune) bool { return r == ',' || r == '/' || r == ' ' })
		if len(parts) < 3 {
			return RGBA{}, false
		}
		parse := func(p string) (float64, bool) {
			p = strings.TrimSpace(p)
			if strings.HasSuffix(p, "%") {
				f, err := strconv.ParseFloat(strings.TrimSuffix(p, "%"), 64)
				return f * 2.55, err == nil
			}
			f, err := strconv.ParseFloat(p, 64)
			return f, err == nil
		}
		r, ok1 := parse(parts[0])
		g, ok2 := parse(parts[1])
		b, ok3 := parse(parts[2])
		a := 1.0
		ok4 := true
		if len(parts) >= 4 {
			a, ok4 = parse(parts[3])
		}
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return RGBA{}, false
		}
		return RGBA{clamp(r, 0, 255), clamp(g, 0, 255), clamp(b, 0, 255), clamp(a, 0, 1)}, true
	}
	return RGBA{}, false
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Hex renders an opaque RGBA as #RRGGBB.
func (c RGBA) Hex() string {
	return fmt.Sprintf("#%02X%02X%02X", int(c.R+0.5), int(c.G+0.5), int(c.B+0.5))
}

// Composite alpha-blends fg over an opaque bg and returns the result.
func Composite(fg, bg RGBA) RGBA {
	a := fg.A + bg.A*(1-fg.A)
	if a <= 0 {
		return RGBA{0, 0, 0, 1}
	}
	return RGBA{
		R: (fg.R*fg.A + bg.R*bg.A*(1-fg.A)) / a,
		G: (fg.G*fg.A + bg.G*bg.A*(1-fg.A)) / a,
		B: (fg.B*fg.A + bg.B*bg.A*(1-fg.A)) / a,
		A: 1,
	}
}

// Luminance returns WCAG relative luminance (0..1).
func Luminance(c RGBA) float64 {
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// RatioColor returns the WCAG contrast ratio between two opaque colors.
func RatioColor(fg, bg RGBA) float64 {
	l1, l2 := Luminance(fg), Luminance(bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

// Ratio returns the WCAG contrast ratio between fg and bg. Translucent colors
// are composited over the other color (or over the default dark base when
// both are translucent). Unknown colors return 1.
func Ratio(fg, bg string) float64 {
	f, ok1 := ParseColor(fg)
	b, ok2 := ParseColor(bg)
	if !ok1 || !ok2 {
		return 1
	}
	base := RGBA{11, 17, 24, 1}
	if b.A < 1 {
		b = Composite(b, base)
	}
	if f.A < 1 {
		f = Composite(f, b)
	}
	return RatioColor(f, b)
}

// RatioOK reports whether both colors parse and returns their ratio.
func RatioOK(fg, bg string) (float64, bool) {
	f, ok1 := ParseColor(fg)
	b, ok2 := ParseColor(bg)
	if !ok1 || !ok2 {
		return 0, false
	}
	if b.A < 1 {
		b = Composite(b, RGBA{11, 17, 24, 1})
	}
	if f.A < 1 {
		f = Composite(f, b)
	}
	return RatioColor(f, b), true
}

// Threshold is 4.5:1 for normal text and 3:1 for large text (>=24 px or
// >=19 px bold).
func Threshold(sizePx float64, weight int) float64 {
	if sizePx >= 24 || (sizePx >= 19 && weight >= 700) {
		return 3.0
	}
	return 4.5
}

// WorstRatio returns the lowest ratio between fg and any surface.
func WorstRatio(fg string, surfaces []string) (float64, string) {
	worst := math.Inf(1)
	var on string
	for _, s := range surfaces {
		r := Ratio(fg, s)
		if r < worst {
			worst, on = r, s
		}
	}
	if math.IsInf(worst, 1) {
		return 1, ""
	}
	return worst, on
}

// InkChoice is the deterministic result of ChooseInk.
type InkChoice struct {
	Ink       string  `json:"ink"`
	Ratio     float64 `json:"ratio"`
	Threshold float64 `json:"threshold"`
	Pass      bool    `json:"pass"`
	Backing   bool    `json:"backing"`
	Outline   bool    `json:"outline"`
	Warning   string  `json:"warning,omitempty"`
	Surface   string  `json:"surface,omitempty"`
}

// ChooseInk returns the preferred color when its worst-case contrast reaches
// the threshold. Otherwise it picks the better of the theme's ink/paper
// tokens (defaulting to dark ink and white paper). When neither reaches the
// threshold it asks the caller to add a solid backing plate or a 3 px
// opposite-color outline and sets Warning.
func ChooseInk(preferred string, surfaces []string, sizePx float64, weight int, themes ...map[string]string) InkChoice {
	if len(surfaces) == 0 {
		surfaces = []string{"#0B1118"}
	}
	thr := Threshold(sizePx, weight)
	ink, paper := DefaultInk, DefaultPaper
	if len(themes) > 0 && themes[0] != nil {
		if v := strings.TrimSpace(themes[0]["ink"]); v != "" {
			ink = v
		}
		if v := strings.TrimSpace(themes[0]["paper"]); v != "" {
			paper = v
		}
	}
	if preferred != "" {
		if r, on := WorstRatio(preferred, surfaces); r+1e-9 >= thr {
			return InkChoice{Ink: preferred, Ratio: r, Threshold: thr, Pass: true, Surface: on}
		}
	}
	best := ink
	bestR, bestOn := WorstRatio(ink, surfaces)
	if r, on := WorstRatio(paper, surfaces); r > bestR {
		best, bestR, bestOn = paper, r, on
	}
	if bestR+1e-9 >= thr {
		return InkChoice{Ink: best, Ratio: bestR, Threshold: thr, Pass: true, Surface: bestOn}
	}
	outline := ink
	if best == ink {
		outline = paper
	}
	return InkChoice{
		Ink: best, Ratio: bestR, Threshold: thr, Pass: false, Backing: true, Outline: true,
		Warning: fmt.Sprintf("contrast %.1f:1 is below %.1f:1 even after ink/paper fallback; added backing plate/outline %s", bestR, thr, outline),
		Surface: bestOn,
	}
}

// --- Surface resolution ----------------------------------------------------

type surfaceProfile struct {
	Mode         string            `json:"mode"`
	Theme        map[string]string `json:"theme"`
	Elements     []surfaceElement  `json:"elements"`
	CustomFrame  string            `json:"customFrame"`
	CustomColors []string          `json:"customFrameColors"`
}

type surfaceElement struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Visible *bool          `json:"visible"`
	X       float64        `json:"x"`
	Y       float64        `json:"y"`
	W       float64        `json:"w"`
	H       float64        `json:"h"`
	Z       float64        `json:"z"`
	Style   map[string]any `json:"style"`
	Props   map[string]any `json:"props"`
}

func toGeneric(v any) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	return json.Marshal(v)
}

func resolveThemeString(v string, theme map[string]string) string {
	if !strings.Contains(v, "{theme.") {
		return v
	}
	for k, val := range theme {
		v = strings.ReplaceAll(v, "{theme."+k+"}", val)
	}
	return v
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}

func intersects(ax, ay, aw, ah, bx, by, bw, bh float64) bool {
	if aw <= 0 || ah <= 0 || bw <= 0 || bh <= 0 {
		return false
	}
	return ax < bx+bw && ax+aw > bx && ay < by+bh && ay+ah > by
}

func containsPoint(pts [][2]float64, x, y float64) bool {
	inside := false
	for i, j := 0, len(pts)-1; i < len(pts); j, i = i, i+1 {
		xi, yi := pts[i][0], pts[i][1]
		xj, yj := pts[j][0], pts[j][1]
		if ((yi > y) != (yj > y)) && (x < (xj-xi)*(y-yi)/(yj-yi)+xi) {
			inside = !inside
		}
	}
	return inside
}

func parsePoints(v any) [][2]float64 {
	var out [][2]float64
	switch vv := v.(type) {
	case string:
		for _, part := range strings.Fields(vv) {
			xy := strings.Split(part, ",")
			if len(xy) == 2 {
				x, e1 := strconv.ParseFloat(xy[0], 64)
				y, e2 := strconv.ParseFloat(xy[1], 64)
				if e1 == nil && e2 == nil {
					out = append(out, [2]float64{x, y})
				}
			}
		}
	case []any:
		for _, it := range vv {
			switch p := it.(type) {
			case []any:
				if len(p) == 2 {
					out = append(out, [2]float64{number(p[0]), number(p[1])})
				}
			case string:
				xy := strings.Split(p, ",")
				if len(xy) == 2 {
					x, e1 := strconv.ParseFloat(xy[0], 64)
					y, e2 := strconv.ParseFloat(xy[1], 64)
					if e1 == nil && e2 == nil {
						out = append(out, [2]float64{x, y})
					}
				}
			}
		}
	}
	return out
}

// extractBackgroundColors returns the opaque surface colors an element paints
// with. The second result reports whether the element has an opaque own
// fill/gradient/plate that fully covers whatever lies behind it.
func extractBackgroundColors(e surfaceElement, theme map[string]string, base RGBA) ([]string, bool) {
	var colors []string
	seen := map[string]bool{}
	opaqueCover := false
	add := func(v any, own bool) {
		s := resolveThemeString(asString(v), theme)
		if s == "" {
			return
		}
		c, ok := ParseColor(s)
		if !ok || c.A <= 0.02 {
			return
		}
		if own && c.A >= 0.98 {
			opaqueCover = true
		}
		if c.A < 1 {
			c = Composite(c, base)
		}
		h := c.Hex()
		if !seen[h] {
			seen[h] = true
			colors = append(colors, h)
		}
	}
	st, pr := e.Style, e.Props
	if st != nil {
		add(st["fill"], true)
		add(st["background"], true)
		add(st["bg"], true)
		if g, ok := st["gradient"].(map[string]any); ok {
			stops, _ := g["stops"].([]any)
			type stop struct {
				at    float64
				color RGBA
			}
			var ss []stop
			opaqueGrad := len(stops) > 0
			for _, it := range stops {
				sm, _ := it.(map[string]any)
				if sm == nil {
					opaqueGrad = false
					continue
				}
				cs := resolveThemeString(asString(sm["color"]), theme)
				c, ok := ParseColor(cs)
				if !ok {
					opaqueGrad = false
					continue
				}
				if c.A < 0.98 {
					opaqueGrad = false
				}
				if c.A < 1 {
					c = Composite(c, base)
				}
				at := number(sm["at"])
				ss = append(ss, stop{at, c})
				add(cs, false)
			}
			if opaqueGrad {
				opaqueCover = true
			}
			for i := 0; i+1 < len(ss); i++ {
				mid := RGBA{
					R: (ss[i].color.R + ss[i+1].color.R) / 2,
					G: (ss[i].color.G + ss[i+1].color.G) / 2,
					B: (ss[i].color.B + ss[i+1].color.B) / 2, A: 1,
				}
				h := mid.Hex()
				if !seen[h] {
					seen[h] = true
					colors = append(colors, h)
				}
			}
		}
		// Pattern base/highlight colors.
		add(st["patternBase"], false)
		add(st["patternHighlight"], false)
		if pat, ok := st["pattern"].(map[string]any); ok {
			add(pat["base"], false)
			add(pat["highlight"], false)
		}
	}
	if pr != nil {
		for _, k := range []string{"fill", "plateFill", "bg"} {
			add(pr[k], true)
		}
		for _, k := range []string{"base", "highlight", "patternBase", "patternHighlight"} {
			add(pr[k], false)
		}
		if pat, ok := pr["pattern"].(map[string]any); ok {
			add(pat["base"], false)
			add(pat["highlight"], false)
		}
	}
	return colors, opaqueCover
}

// ResolveSurface returns the opaque background colors a text element may sit
// on. profile and element may be frame.Profile/frame.Element values or any
// JSON-compatible maps. It walks lower-z visible elements that intersect the
// target, taking the highest visible layer that actually paints there (solid
// fills, every gradient stop plus midpoints, pattern base/highlight and plate
// fills). For custom PNG frames it uses the precomputed 16x9 color grid.
func ResolveSurface(profile any, element any) []string {
	pb, err := toGeneric(profile)
	if err != nil {
		return []string{"#0B1118"}
	}
	var p surfaceProfile
	if json.Unmarshal(pb, &p) != nil {
		return []string{"#0B1118"}
	}
	eb, err := toGeneric(element)
	if err != nil {
		return []string{"#0B1118"}
	}
	var target surfaceElement
	if json.Unmarshal(eb, &target) != nil {
		return []string{"#0B1118"}
	}
	theme := p.Theme
	if theme == nil {
		theme = map[string]string{}
	}
	baseStr := resolveThemeString(theme["base"], theme)
	if baseStr == "" {
		baseStr = "#0B1118"
	}
	base, ok := ParseColor(baseStr)
	if !ok {
		base = RGBA{11, 17, 24, 1}
	}
	// Target's own opaque fill/backing plate counts as a surface, but its text
	// color never does. An opaque own fill/plate hides everything behind it,
	// so it is the only surface (e.g. score pips sit on their dark plate).
	own, ownOpaque := extractBackgroundColors(target, theme, base)
	out := own
	if ownOpaque {
		return out
	}
	if p.Mode == "png" && len(p.CustomColors) >= 16*9 {
		seen := map[string]bool{}
		for _, c := range out {
			seen[c] = true
		}
		cw, ch := 1920.0/16.0, 1080.0/9.0
		for gy := 0; gy < 9; gy++ {
			for gx := 0; gx < 16; gx++ {
				if intersects(target.X, target.Y, target.W, target.H, float64(gx)*cw, float64(gy)*ch, cw, ch) {
					c := strings.TrimSpace(p.CustomColors[gy*16+gx])
					if c != "" && !seen[c] {
						if cc, ok := ParseColor(c); ok {
							if cc.A < 1 {
								cc = Composite(cc, base)
							}
							h := cc.Hex()
							if !seen[h] {
								seen[h] = true
								out = append(out, h)
							}
						}
					}
				}
			}
		}
	}
	type bg struct {
		e surfaceElement
		i int
	}
	var candidates []bg
	for i, e := range p.Elements {
		if e.Visible != nil && !*e.Visible {
			continue
		}
		if e.Type == "window" {
			continue
		}
		if e.ID == target.ID && e.X == target.X && e.Y == target.Y && e.Type == target.Type {
			continue
		}
		if e.Z > target.Z {
			continue
		}
		if !intersects(target.X, target.Y, target.W, target.H, e.X, e.Y, e.W, e.H) {
			continue
		}
		switch e.Type {
		case "text", "teamBlock", "gamePlate", "casters", "playerHeads", "lowerThird", "image":
			continue
		}
		candidates = append(candidates, bg{e, i})
	}
	// Highest z wins among elements that actually paint at the target centre;
	// polygons must contain the centre so the silver band does not pick up a
	// neighbouring blue triangle.
	cx, cy := target.X+target.W/2, target.Y+target.H/2
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].e.Z > candidates[j].e.Z })
	for _, c := range candidates {
		e := c.e
		pts := parsePoints(e.Props["points"])
		if len(pts) >= 3 && !containsPoint(pts, cx, cy) {
			continue
		}
		cols, _ := extractBackgroundColors(e, theme, base)
		if len(cols) > 0 {
			seen := map[string]bool{}
			for _, c := range out {
				seen[c] = true
			}
			for _, c := range cols {
				if !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
			return out
		}
	}
	if len(out) == 0 {
		out = append(out, base.Hex())
	}
	return out
}

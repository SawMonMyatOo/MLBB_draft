// Package frame holds the broadcast-frame data model: versioned profiles made
// of ordered, positioned elements, their validation/migration rules and the
// token resolver used by text elements. It has no IO so the overlay renderer
// and the API share one definition of a valid profile.
package frame

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SchemaVersion is the current FrameProfile layout.
const SchemaVersion = 6
const PreviousSchemaVersion = 2
const V3SchemaVersion = 3
const V4SchemaVersion = 4
const V5SchemaVersion = 5
const V1SchemaVersion = 1

// ErrInvalid wraps every validation failure (HTTP 400 PROFILE_INVALID).
var ErrInvalid = errors.New("invalid frame profile")

// Canvas is the fixed logical design space.
type Canvas struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

const (
	CanvasWidth  = 1920
	CanvasHeight = 1080
)

// Element types (section 2.1).
const (
	TypeWindow       = "window"
	TypeShape        = "shape"
	TypePattern      = "pattern"
	TypeImage        = "image"
	TypeText         = "text"
	TypeTeamBlock    = "teamBlock"
	TypeScore        = "score"
	TypeGamePlate    = "gamePlate"
	TypeCasters      = "casters"
	TypeMinimapFrame = "minimapFrame"
	TypePlayerHeads  = "playerHeads"
	TypeLowerThird   = "lowerThird"
	TypeHUDCover     = "hudCover"
	TypeCamera       = "camera"
	TypeDecor        = "decor"
)

var elementTypes = map[string]bool{
	TypeWindow: true, TypeShape: true, TypePattern: true, TypeImage: true, TypeText: true,
	TypeTeamBlock: true, TypeScore: true, TypeGamePlate: true, TypeCasters: true, TypeMinimapFrame: true,
	TypePlayerHeads: true, TypeLowerThird: true, TypeHUDCover: true, TypeCamera: true, TypeDecor: true,
}

var anchors = map[string]bool{
	"": true, "top-left": true, "top-center": true, "top-right": true,
	"center": true, "bottom-left": true, "bottom-center": true, "bottom-right": true,
}

var animations = map[string]bool{
	"": true, "none": true, "fade": true, "slide-up": true, "slide-down": true,
	"slide-left": true, "slide-right": true, "pop": true,
}

// Element is one item on the canvas. Style and Props hold the type-specific
// settings (shape points, chamfers, gradients, fonts, pip shapes, …) so the
// model can grow without breaking older profiles.
type Element struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Name     string         `json:"name"`
	Visible  bool           `json:"visible"`
	Locked   bool           `json:"locked"`
	X        float64        `json:"x"`
	Y        float64        `json:"y"`
	W        float64        `json:"w"`
	H        float64        `json:"h"`
	Rotation float64        `json:"rotation"`
	Z        float64        `json:"z"`
	Opacity  float64        `json:"opacity"`
	Anchor   string         `json:"anchor"`
	AnimIn   string         `json:"animIn"`
	AnimOut  string         `json:"animOut"`
	Style    map[string]any `json:"style,omitempty"`
	Bind     string         `json:"bind,omitempty"`
	Props    map[string]any `json:"props,omitempty"`
	// Ink is "auto" or an explicit color/token for text-bearing elements.
	// InkResolved is the concrete color chosen by the contrast engine at save
	// or publish time; the overlay uses it before falling back to Ink.
	Ink         string `json:"ink,omitempty"`
	InkResolved string `json:"inkResolved,omitempty"`
}

// UnmarshalJSON makes a missing "visible" mean true. An explicit false is
// preserved, so hidden layers survive a reload.
func (e *Element) UnmarshalJSON(b []byte) error {
	type alias Element
	aux := struct {
		*alias
		Visible *bool `json:"visible"`
	}{alias: (*alias)(e)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	if aux.Visible != nil {
		e.Visible = *aux.Visible
	} else {
		e.Visible = true
	}
	return nil
}

// Clone deep-copies an element (Style/Props maps are re-encoded).
func (e Element) Clone() Element {
	c := e
	c.Style = cloneMap(e.Style)
	c.Props = cloneMap(e.Props)
	return c
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

// Guide is a HUD safe-zone, stored as percentages of the game window.
type Guide struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	X0   float64 `json:"x0"`
	Y0   float64 `json:"y0"`
	X1   float64 `json:"x1"`
	Y1   float64 `json:"y1"`
}

// BrandSlot links a named logo slot to a Media Library item.
type BrandSlot struct {
	Key       string  `json:"key"`
	Label     string  `json:"label"`
	MediaID   string  `json:"mediaId,omitempty"`
	Fit       string  `json:"fit"`
	MaxSize   float64 `json:"maxSize"`
	Plate     bool    `json:"plate"`
	PlateTone string  `json:"plateTone"`
	Shadow    bool    `json:"shadow"`
}

// SponsorSettings drives the sponsor strip.
type SponsorSettings struct {
	Mode        string `json:"mode"` // "crossfade" | "row"
	IntervalSec int    `json:"intervalSec"`
}

// Profile is one complete broadcast frame design.
// FrameSettings controls the always-transparent game-window geometry.
type FrameSettings struct {
	TopHeight    float64 `json:"topHeight"`
	BottomHeight float64 `json:"bottomHeight"`
	LinkBottom   bool    `json:"linkBottomHeight"`
}

// ProtectedZone is a rectangular in-game HUD no-cover zone in canvas pixels.
type ProtectedZone struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	On   bool    `json:"on"`
}

// CameraZone is a camera-slot placement area in absolute 1920x1080 canvas
// coordinates, matching ProtectedZone's coordinate system.
type CameraZone struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	On   bool    `json:"on"`
}

// Rect is a canvas-space rectangle used by the pure camera fit helper.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// CoverTarget is a rectangle of the game HUD that a hudCover panel is meant
// to hide. It is stored in canvas pixels and mirrored as window percentages.
type CoverTarget struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	// XPct/YPct/WPct/HPct are percentages of the game window (informational,
	// kept in sync by SyncCoverTargetPercents).
	XPct float64 `json:"xPct,omitempty"`
	YPct float64 `json:"yPct,omitempty"`
	WPct float64 `json:"wPct,omitempty"`
	HPct float64 `json:"hPct,omitempty"`
	On   bool    `json:"on"`
}

// ContrastFinding is one row of the deterministic contrast report.
type ContrastFinding struct {
	ElementID string  `json:"elementId"`
	Element   string  `json:"element"`
	Preferred string  `json:"preferred,omitempty"`
	Ink       string  `json:"ink"`
	Ratio     float64 `json:"ratio"`
	Threshold float64 `json:"threshold"`
	Pass      bool    `json:"pass"`
	Backing   bool    `json:"backing,omitempty"`
	Outline   bool    `json:"outline,omitempty"`
	Warning   string  `json:"warning,omitempty"`
	Surface   string  `json:"surface,omitempty"`
}

// CoverWarning is a non-blocking validation warning (HTTP 200 + warnings[]).
type CoverWarning struct {
	Code      string  `json:"code"`
	ElementID string  `json:"elementId,omitempty"`
	TargetID  string  `json:"targetId,omitempty"`
	Message   string  `json:"message"`
	Margin    float64 `json:"margin,omitempty"`
}

type Profile struct {
	SchemaVersion int               `json:"schemaVersion"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Canvas        Canvas            `json:"canvas"`
	Mode          string            `json:"mode"` // "theme" | "png"
	CustomFrame   string            `json:"customFrame,omitempty"`
	Theme         map[string]string `json:"theme"`
	Frame         FrameSettings     `json:"frame"`
	// ApplyTrimToOverlays is off by default: when true, the active trim color
	// also tints the draft/display overlays.
	ApplyTrimToOverlays bool              `json:"applyTrimToOverlays,omitempty"`
	Elements            []Element         `json:"elements"`
	Guides              []Guide           `json:"guides"`
	Protected           []ProtectedZone   `json:"protectedZones,omitempty"`
	CameraZones         []CameraZone      `json:"cameraZones,omitempty"`
	CoverTargets        []CoverTarget     `json:"coverTargets,omitempty"`
	ContrastReport      []ContrastFinding `json:"contrastReport,omitempty"`
	CustomFrameColors   []string          `json:"customFrameColors,omitempty"`
	Branding            []BrandSlot       `json:"branding"`
	Sponsors            SponsorSettings   `json:"sponsors"`
	UpdatedAt           int64             `json:"updatedAt,omitempty"`
	MigratedFrom        int               `json:"migratedFromSchemaVersion,omitempty"`
	MigrationNote       string            `json:"migrationNote,omitempty"`
	MigrationAt         int64             `json:"migrationAt,omitempty"`
}

// ThemeKeys are the recolorable tokens elements reference as {theme.KEY}.
var ThemeKeys = []string{
	"blue", "red", "blueBase", "redBase", "blueText", "redText",
	"trim", "trimLight", "gold", "goldLight", "base", "purple", "silver", "bg", "text",
	"blueGlow", "redGlow", "trimGlow", "goldGlow", "blueTint", "redTint", "blueTintSoft", "redTintSoft",
	"ink", "paper",
}

// DefaultTheme is the Aether / Ice Cyan broadcast palette. "trim" is the
// frame trim token (gold is kept as a legacy alias for older profiles).
func DefaultTheme() map[string]string {
	return map[string]string{
		"blue":         "#4FD8FF",
		"red":          "#FF6A7A",
		"blueBase":     "#0D6E8F",
		"redBase":      "#8F2230",
		"blueText":     "#9BE8FF",
		"redText":      "#FF9AA6",
		"trim":         "#4FD8FF",
		"trimLight":    "#B9F1FF",
		"gold":         "#4FD8FF",
		"goldLight":    "#B9F1FF",
		"base":         "#0B1118",
		"purple":       "#16232E",
		"silver":       "#E8EEF2",
		"bg":           "#070B10",
		"text":         "#F3F8FB",
		"blueGlow":     "rgba(79, 216, 255, 0.18)",
		"redGlow":      "rgba(255, 106, 122, 0.16)",
		"trimGlow":     "rgba(79, 216, 255, 0.22)",
		"goldGlow":     "rgba(79, 216, 255, 0.22)",
		"blueTint":     "rgba(10, 38, 52, 0.92)",
		"redTint":      "rgba(58, 16, 24, 0.92)",
		"blueTintSoft": "rgba(10, 38, 52, 0.36)",
		"redTintSoft":  "rgba(58, 16, 24, 0.34)",
		"ink":          "#081018",
		"paper":        "#FFFFFF",
	}
}

func DefaultFrameSettings() FrameSettings {
	return FrameSettings{TopHeight: 135, BottomHeight: 96, LinkBottom: true}
}

func DefaultProtectedZones() []ProtectedZone {
	return []ProtectedZone{
		{ID: "minimap", Name: "Minimap", X: 80, Y: 135, W: 267, H: 274, On: true},
		{ID: "topHud", Name: "Top HUD strip", X: 635, Y: 135, W: 640, H: 55, On: true},
		{ID: "leftList", Name: "Left player list", X: 80, Y: 409, W: 135, H: 350, On: true},
		{ID: "rightList", Name: "Right player list", X: 1705, Y: 409, W: 135, H: 350, On: true},
	}
}

func DefaultCameraZones() []CameraZone {
	return []CameraZone{
		{ID: "cameraBlue", Name: "Blue camera area", X: 0, Y: 752, W: 390, H: 224, On: true},
		{ID: "cameraRed", Name: "Red camera area", X: 1530, Y: 752, W: 390, H: 224, On: true},
	}
}

// DefaultCoverTargets is the in-game button cluster hidden by the default
// red-side hudCover (derived from the reference phone capture).
func DefaultCoverTargets() []CoverTarget {
	return []CoverTarget{
		{ID: "buttons", Name: "Right button cluster", X: 1432, Y: 135, W: 480, H: 80, XPct: 74.58, YPct: 0, WPct: 25, HPct: 9.42, On: true},
	}
}

// previousDefaultTheme is the palette the built-in layout used before it was
// aligned with the broadcast display. A stored built-in profile that still
// carries these exact values was never customised, so it is upgraded in place.
var previousDefaultTheme = map[string]string{
	"blue":   "#1535C8",
	"red":    "#C41F1B",
	"gold":   "#C9A84C",
	"base":   "#3B0A9E",
	"purple": "#7A1FD1",
	"silver": "#E9E9EC",
}

// DefaultGuides are legacy percentage guides (kept for migration/reference).
func DefaultGuides() []Guide {
	return []Guide{
		{ID: "minimap", Name: "Minimap", X0: 4.2, Y0: 0, X1: 18, Y1: 32},
		{ID: "topHud", Name: "Top HUD strip", X0: 33, Y0: 1, X1: 66, Y1: 5},
		{ID: "leftList", Name: "Left player list", X0: 4, Y0: 32, X1: 11, Y1: 73},
		{ID: "rightList", Name: "Right player list", X0: 89, Y0: 32, X1: 96, Y1: 73},
		{ID: "buttons", Name: "Right button cluster", X0: 77, Y0: 2, X1: 95, Y1: 7},
	}
}

func DefaultTrimPresets() map[string]string {
	return map[string]string{
		"aether_ice_cyan": "#4FD8FF",
		"silver_white":    "#E8EEF2",
		"violet":          "#8B7CFF",
		"emerald":         "#53D89A",
		"amber":           "#FFBF69",
	}
}

func ApplyTrimPreset(theme map[string]string, hex string) map[string]string {
	if theme == nil {
		theme = map[string]string{}
	}
	out := map[string]string{}
	for k, v := range theme {
		out[k] = v
	}
	for k, v := range DefaultTheme() {
		if strings.TrimSpace(out[k]) == "" {
			out[k] = v
		}
	}
	out["trim"] = hex
	out["gold"] = hex
	out["trimLight"] = lightenHex(hex, 0.45)
	out["goldLight"] = out["trimLight"]
	out["trimGlow"] = hexToRGBA(hex, 0.22)
	out["goldGlow"] = out["trimGlow"]
	return out
}

func lightenHex(hex string, amt float64) string {
	r, g, b, ok := parseHexColor(hex)
	if !ok {
		return hex
	}
	to := func(c float64) int {
		v := c + (255-c)*amt
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		return int(v + 0.5)
	}
	return fmt.Sprintf("#%02X%02X%02X", to(r), to(g), to(b))
}
func hexToRGBA(hex string, a float64) string {
	r, g, b, ok := parseHexColor(hex)
	if !ok {
		return fmt.Sprintf("rgba(79,216,255,%.2f)", a)
	}
	return fmt.Sprintf("rgba(%d, %d, %d, %.2f)", int(r+0.5), int(g+0.5), int(b+0.5), a)
}
func parseHexColor(s string) (float64, float64, float64, bool) {
	s = strings.TrimSpace(s)
	if len(s) == 4 && s[0] == '#' {
		s = "#" + string([]byte{s[1], s[1], s[2], s[2], s[3], s[3]})
	}
	if len(s) != 7 || s[0] != '#' {
		return 0, 0, 0, false
	}
	b, err := hexDecode(s[1:])
	if err != nil || len(b) != 3 {
		return 0, 0, 0, false
	}
	return float64(b[0]), float64(b[1]), float64(b[2]), true
}
func hexDecode(s string) ([]byte, error) {
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var v byte
		for j := 0; j < 2; j++ {
			c := s[i*2+j]
			var d byte
			switch {
			case c >= '0' && c <= '9':
				d = c - '0'
			case c >= 'a' && c <= 'f':
				d = c - 'a' + 10
			case c >= 'A' && c <= 'F':
				d = c - 'A' + 10
			default:
				return nil, fmt.Errorf("bad hex")
			}
			v = v*16 + d
		}
		out[i] = v
	}
	return out, nil
}

// DefaultBranding lists the named logo slots (section 8.2).
func DefaultBranding() []BrandSlot {
	slot := func(key, label string) BrandSlot {
		return BrandSlot{Key: key, Label: label, Fit: "contain", MaxSize: 160, PlateTone: "dark"}
	}
	return []BrandSlot{
		slot("logo.center", "Season logo"),
		slot("university_logo", "University logo"),
		slot("university_logo2", "Partner university logo"),
		slot("sponsor_strip", "Sponsor strip"),
		slot("blue_logo", "Blue team logo"),
		slot("red_logo", "Red team logo"),
	}
}

func brandingKeyToBind(key string) string {
	switch key {
	case "blue_logo":
		return "blue.logo"
	case "red_logo":
		return "red.logo"
	}
	return key
}

// MediaRefs lists every Media Library item referenced by a profile: image
// element bindings/mediaIds, the custom PNG frame and branding slots.
func MediaRefs(p Profile) []MediaRef {
	out := []MediaRef{}
	seen := map[string]int{}
	add := func(id, where string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if i, ok := seen[id]; ok {
			out[i].Where += ", " + where
			return
		}
		seen[id] = len(out)
		out = append(out, MediaRef{MediaID: id, Where: where})
	}
	if strings.TrimSpace(p.CustomFrame) != "" {
		add(p.CustomFrame, "custom frame")
	}
	for _, el := range p.Elements {
		if el.Type != TypeImage {
			continue
		}
		if el.Props != nil {
			if id, ok := el.Props["mediaId"].(string); ok {
				add(id, "element "+el.Name)
			}
		}
		// A bind that is a known slot key names a Branding slot, not an id.
		// Slots below resolve those; a bind holding a raw id is also honoured.
		if el.Bind != "" && !isSlotBind(el.Bind) {
			add(el.Bind, "element "+el.Name)
		}
	}
	for _, b := range p.Branding {
		if b.MediaID != "" {
			add(b.MediaID, "slot "+b.Label)
		}
	}
	return out
}

func isSlotBind(bind string) bool {
	switch bind {
	case "season_logo", "logo.center", "university_logo", "university_logo2", "sponsor_strip", "blue.logo", "red.logo", "blue_logo", "red_logo":
		return true
	}
	return false
}

// MediaRef is returned by MediaRefs.
type MediaRef struct {
	MediaID string
	Where   string
}

// Clone deep-copies a profile.
func (p Profile) Clone() Profile {
	c := p
	c.Theme = map[string]string{}
	for k, v := range p.Theme {
		c.Theme[k] = v
	}
	c.Elements = make([]Element, len(p.Elements))
	for i, e := range p.Elements {
		c.Elements[i] = e.Clone()
	}
	c.Guides = append([]Guide(nil), p.Guides...)
	c.Protected = append([]ProtectedZone(nil), p.Protected...)
	c.CameraZones = append([]CameraZone(nil), p.CameraZones...)
	c.Branding = append([]BrandSlot(nil), p.Branding...)
	return c
}

// Migrate upgrades older profiles to SchemaVersion. It is idempotent and
// never rejects; Validate is the gate afterwards.
func Migrate(p Profile) Profile {
	from := p.SchemaVersion
	if p.SchemaVersion <= 0 {
		p.SchemaVersion = V1SchemaVersion
	}
	if p.Canvas.Width == 0 && p.Canvas.Height == 0 {
		p.Canvas = Canvas{Width: CanvasWidth, Height: CanvasHeight}
	}
	if p.Mode == "" {
		p.Mode = "theme"
	}
	if p.Theme == nil {
		p.Theme = map[string]string{}
	}
	for k, v := range DefaultTheme() {
		if strings.TrimSpace(p.Theme[k]) == "" {
			p.Theme[k] = v
		}
	}
	if strings.TrimSpace(p.Theme["trim"]) == "" {
		p.Theme["trim"] = p.Theme["gold"]
	}
	if strings.TrimSpace(p.Theme["trimLight"]) == "" {
		p.Theme["trimLight"] = p.Theme["goldLight"]
	}
	if strings.TrimSpace(p.Theme["trimGlow"]) == "" {
		p.Theme["trimGlow"] = p.Theme["goldGlow"]
	}
	if p.ID == "" && p.Name != "" {
		p.ID = slugify(p.Name)
	}
	// A v1 profile has no frame settings: derive them from its window before
	// normalizing so custom top/bottom geometry survives migration.
	if p.Frame.TopHeight <= 0 {
		if w, ok := p.Window(); ok && w.H > 0 && w.Y >= 0 && w.Y+w.H <= CanvasHeight {
			p.Frame.TopHeight = w.Y
			p.Frame.BottomHeight = CanvasHeight - (w.Y + w.H)
			p.Frame.LinkBottom = true
		}
	}
	if p.Frame.TopHeight <= 0 {
		p.Frame.TopHeight = DefaultFrameSettings().TopHeight
	}
	if p.Frame.BottomHeight < 0 || p.Frame.TopHeight+p.Frame.BottomHeight > CanvasHeight {
		p.Frame.BottomHeight = DefaultFrameSettings().BottomHeight
	}
	if !p.Frame.LinkBottom && p.Frame.BottomHeight == 0 {
		p.Frame.LinkBottom = true
	}
	// normalize window geometry to editable frame settings
	SyncWindowToFrame(&p)

	if p.SchemaVersion < 2 {
		if upgradeLegacyDefaultTheme(&p) {
			if def := DefaultProfile(); def.ID == p.ID {
				theme := map[string]string{}
				for k, v := range p.Theme {
					theme[k] = v
				}
				p.Elements = def.Elements
				p.Guides = def.Guides
				p.Protected = def.Protected
				p.Branding = def.Branding
				p.Sponsors = def.Sponsors
				p.Frame = def.Frame
				p.Theme = theme
				p.MigratedFrom = from
				if p.MigratedFrom == 0 {
					p.MigratedFrom = 1
				}
				p.MigrationAt = time.Now().UnixMilli()
				p.MigrationNote = "Auto-migrated v1 profile to v2 Aether layout; review player heads and protected zones."
				p.SchemaVersion = 2
			}
		}
		if p.SchemaVersion < 2 {
			win, hasWin := p.Window()
			kept := make([]Element, 0, len(p.Elements))
			for _, e := range p.Elements {
				if hasWin && e.Type != TypeWindow && e.Type != TypeMinimapFrame && e.Type != TypePlayerHeads && e.Type != TypeLowerThird {
					if e.W >= win.W-2 && e.H >= win.H-2 && e.X <= win.X+2 && e.Y <= win.Y+2 {
						name := strings.ToLower(e.Name + " " + e.ID)
						if strings.Contains(name, "tint") || strings.Contains(name, "wash") || strings.Contains(name, "overlay") || strings.Contains(name, "glow") {
							continue
						}
						if e.Style != nil {
							if g, ok := e.Style["gradient"]; ok && g != nil {
								continue
							}
							if fill, _ := e.Style["fill"].(string); strings.Contains(strings.ToLower(fill), "rgba") {
								continue
							}
						}
					}
				}
				repl := func(m map[string]any) map[string]any {
					if m == nil {
						return nil
					}
					out := cloneMap(m)
					for k, v := range out {
						if sv, ok := v.(string); ok {
							out[k] = strings.ReplaceAll(strings.ReplaceAll(sv, "{theme.gold}", "{theme.trim}"), "{theme.goldGlow}", "{theme.trimGlow}")
						}
					}
					return out
				}
				e.Style = repl(e.Style)
				e.Props = repl(e.Props)
				if e.Type == TypeScore {
					if e.Props == nil {
						e.Props = map[string]any{}
					}
					if e.Props["style"] == "numeral" || e.Props["style"] == "both" || e.Props["style"] == nil {
						e.Props["style"] = "pips"
					}
					if _, ok := e.Props["matchPoint"]; !ok {
						e.Props["matchPoint"] = true
					}
				}
				if e.Type == TypeTeamBlock {
					if e.Props == nil {
						e.Props = map[string]any{}
					}
					if _, ok := e.Props["showCode"]; !ok {
						e.Props["showCode"] = false
					}
					if e.Style == nil {
						e.Style = map[string]any{}
					}
					if _, ok := e.Style["autoFit"]; !ok {
						e.Style["autoFit"] = true
					}
					if _, ok := e.Style["minSize"]; !ok {
						e.Style["minSize"] = 20.0
					}
				}
				kept = append(kept, e)
			}
			p.Elements = kept
			hasHeadsBlue, hasHeadsRed, hasCasters := false, false, false
			for _, e := range p.Elements {
				if e.Type == TypePlayerHeads && strings.Contains(strings.ToLower(e.ID+e.Bind+fmt.Sprint(e.Props["side"])), "red") {
					hasHeadsRed = true
				}
				if e.Type == TypePlayerHeads && strings.Contains(strings.ToLower(e.ID+e.Bind+fmt.Sprint(e.Props["side"])), "blue") {
					hasHeadsBlue = true
				}
				if e.Type == TypeCasters {
					hasCasters = true
				}
			}
			def := DefaultProfile()
			for _, e := range def.Elements {
				if e.Type == TypePlayerHeads && !hasHeadsBlue && e.ID == "playerHeadsBlue" {
					p.Elements = append(p.Elements, e)
				}
				if e.Type == TypePlayerHeads && !hasHeadsRed && e.ID == "playerHeadsRed" {
					p.Elements = append(p.Elements, e)
				}
				if e.Type == TypeCasters && !hasCasters {
					p.Elements = append(p.Elements, e)
				}
			}
			if len(p.Protected) == 0 {
				p.Protected = DefaultProtectedZones()
			}
			p.Frame = DefaultFrameSettings()
			if w, ok := p.Window(); ok {
				p.Frame.TopHeight = w.Y
				p.Frame.BottomHeight = CanvasHeight - (w.Y + w.H)
				p.Frame.LinkBottom = true
			}
			if p.MigratedFrom == 0 {
				p.MigratedFrom = from
				if p.MigratedFrom == 0 {
					p.MigratedFrom = 1
				}
			}
			p.MigrationAt = time.Now().UnixMilli()
			if p.MigrationNote == "" {
				p.MigrationNote = "Migrated profile schema to v2 (trim token, pip scores, player heads/casters defaults, protected zones)."
			}
			p.SchemaVersion = 2
		}
	}
	if p.SchemaVersion < V3SchemaVersion {
		migrateV2ToV3(&p, from)
		p.SchemaVersion = V3SchemaVersion
	}
	if p.SchemaVersion < V4SchemaVersion {
		migrateV3ToV4(&p, from)
		p.SchemaVersion = V4SchemaVersion
	}
	if p.SchemaVersion < V5SchemaVersion {
		migrateV4ToV5(&p, from)
		p.SchemaVersion = V5SchemaVersion
	}
	if p.SchemaVersion < SchemaVersion {
		migrateV5ToV6(&p, from)
		p.SchemaVersion = SchemaVersion
	}
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Opacity == 0 {
			e.Opacity = 1
		}
		if e.Anchor == "" {
			e.Anchor = "top-left"
		}
		if e.Style == nil {
			e.Style = map[string]any{}
		}
		if e.Props == nil {
			e.Props = map[string]any{}
		}
	}
	if len(p.Guides) == 0 {
		p.Guides = DefaultGuides()
	}
	if len(p.Protected) == 0 {
		p.Protected = DefaultProtectedZones()
	}
	if len(p.CameraZones) == 0 {
		p.CameraZones = DefaultCameraZones()
	}
	if len(p.Branding) == 0 {
		p.Branding = DefaultBranding()
	}
	for i := range p.Branding {
		b := &p.Branding[i]
		if b.Fit == "" {
			b.Fit = "contain"
		}
		if b.PlateTone == "" {
			b.PlateTone = "dark"
		}
	}
	if p.Sponsors.Mode == "" {
		p.Sponsors.Mode = "crossfade"
	}
	if p.Sponsors.IntervalSec <= 0 {
		p.Sponsors.IntervalSec = 8
	}
	if p.Frame.TopHeight <= 0 || p.Frame.BottomHeight < 0 {
		p.Frame = DefaultFrameSettings()
	}
	p.SchemaVersion = SchemaVersion
	return p
}

// NormalizeV1 fills the defaults required by Validate for a schema-v1
// profile without applying any v2 layout/migration changes. It is used when
// an operator has explicitly undone a migration.
func NormalizeV1(p Profile) Profile {
	p.SchemaVersion = V1SchemaVersion
	if p.Canvas.Width == 0 && p.Canvas.Height == 0 {
		p.Canvas = Canvas{Width: CanvasWidth, Height: CanvasHeight}
	}
	if p.Mode == "" {
		p.Mode = "theme"
	}
	if p.Theme == nil {
		p.Theme = map[string]string{}
	}
	for k, v := range DefaultTheme() {
		if strings.TrimSpace(p.Theme[k]) == "" {
			p.Theme[k] = v
		}
	}
	// Preserve the v1 gold palette through the trim aliases.
	if v := strings.TrimSpace(p.Theme["gold"]); v != "" {
		p.Theme["trim"] = v
		p.Theme["gold"] = v
	}
	if v := strings.TrimSpace(p.Theme["goldLight"]); v != "" {
		p.Theme["trimLight"] = v
		p.Theme["goldLight"] = v
	}
	if v := strings.TrimSpace(p.Theme["goldGlow"]); v != "" {
		p.Theme["trimGlow"] = v
		p.Theme["goldGlow"] = v
	}
	if p.ID == "" && p.Name != "" {
		p.ID = slugify(p.Name)
	}
	if p.Frame.TopHeight <= 0 {
		if w, ok := p.Window(); ok && w.H > 0 && w.Y >= 0 && w.Y+w.H <= CanvasHeight {
			p.Frame.TopHeight = w.Y
			p.Frame.BottomHeight = CanvasHeight - (w.Y + w.H)
			p.Frame.LinkBottom = true
		}
	}
	if p.Frame.TopHeight <= 0 {
		p.Frame.TopHeight = DefaultFrameSettings().TopHeight
	}
	if p.Frame.BottomHeight < 0 || p.Frame.TopHeight+p.Frame.BottomHeight > CanvasHeight {
		p.Frame.BottomHeight = DefaultFrameSettings().BottomHeight
	}
	SyncWindowToFrame(&p)
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Opacity == 0 {
			e.Opacity = 1
		}
		if e.Anchor == "" {
			e.Anchor = "top-left"
		}
		if e.Style == nil {
			e.Style = map[string]any{}
		}
		if e.Props == nil {
			e.Props = map[string]any{}
		}
	}
	if len(p.Guides) == 0 {
		p.Guides = DefaultGuides()
	}
	if len(p.Branding) == 0 {
		p.Branding = DefaultBranding()
	}
	for i := range p.Branding {
		b := &p.Branding[i]
		if b.Fit == "" {
			b.Fit = "contain"
		}
		if b.PlateTone == "" {
			b.PlateTone = "dark"
		}
	}
	if p.Sponsors.Mode == "" {
		p.Sponsors.Mode = "crossfade"
	}
	if p.Sponsors.IntervalSec <= 0 {
		p.Sponsors.IntervalSec = 8
	}
	return p
}

func upgradeLegacyDefaultTheme(p *Profile) bool {
	same := true
	for k, v := range previousDefaultTheme {
		if strings.ToUpper(strings.TrimSpace(p.Theme[k])) != v {
			same = false
			break
		}
	}
	if !same {
		return false
	}
	p.Theme = DefaultTheme()
	return true
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 60 {
		out = strings.Trim(out[:60], "-")
	}
	if out == "" {
		out = "profile"
	}
	return out
}

func fin(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func rectsOverlap(ax, ay, aw, ah, bx, by, bw, bh float64) bool {
	if aw <= 0 || ah <= 0 || bw <= 0 || bh <= 0 {
		return false
	}
	return ax < bx+bw && ax+aw > bx && ay < by+bh && ay+ah > by
}

func rectInside(innerX, innerY, innerW, innerH, outerX, outerY, outerW, outerH float64) bool {
	return innerX >= outerX && innerY >= outerY && innerX+innerW <= outerX+outerW && innerY+innerH <= outerY+outerH
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func luminance(hex string) (float64, bool) {
	r, g, b, ok := parseHexColor(hex)
	if !ok {
		return 0, false
	}
	lin := func(c float64) float64 {
		c = c / 255.0
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	R, G, B := lin(r), lin(g), lin(b)
	return 0.2126*R + 0.7152*G + 0.0722*B, true
}
func ContrastRatio(fg, bg string) (float64, bool) {
	l1, ok1 := luminance(fg)
	l2, ok2 := luminance(bg)
	if !ok1 || !ok2 {
		return 0, false
	}
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05), true
}

// TrimContrastWarning reports whether the trim token has less than 3:1
// contrast against the frame's dark base color.
func TrimContrastWarning(theme map[string]string) bool {
	ratio, ok := ContrastRatio(theme["trim"], theme["base"])
	return ok && ratio < 3
}

// SyncWindowToFrame keeps the single window element's geometry aligned with
// frame.topHeight and frame.bottomHeight.
func SyncWindowToFrame(p *Profile) {
	top := clampNum(p.Frame.TopHeight, 0, CanvasHeight)
	bot := clampNum(p.Frame.BottomHeight, 0, CanvasHeight-top)
	p.Frame.TopHeight = top
	p.Frame.BottomHeight = bot
	for i := range p.Elements {
		if p.Elements[i].Type == TypeWindow {
			p.Elements[i].X = 0
			p.Elements[i].Y = top
			p.Elements[i].W = CanvasWidth
			p.Elements[i].H = CanvasHeight - top - bot
			return
		}
	}
}

func clampNum(v, lo, hi float64) float64 {
	if !fin(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (p Profile) Window() (Element, bool) {
	for i := range p.Elements {
		if p.Elements[i].Type == TypeWindow {
			return p.Elements[i], true
		}
	}
	return Element{}, false
}

// HUDCoverViolation reports an element overlapping a protected HUD zone.
type HUDCoverViolation struct {
	ElementID string  `json:"elementId"`
	Element   string  `json:"element"`
	ZoneID    string  `json:"zoneId"`
	Zone      string  `json:"zone"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	W         float64 `json:"w"`
	H         float64 `json:"h"`
}

type HUDCoverError struct {
	Violations []HUDCoverViolation `json:"details"`
}

func (e *HUDCoverError) Error() string {
	if len(e.Violations) == 0 {
		return "frame covers protected HUD zone"
	}
	v := e.Violations[0]
	return fmt.Sprintf("frame covers protected HUD zone: %s overlaps %s", v.Element, v.Zone)
}

// ValidateHUDCover enforces no-cover rules for protected zones and game window.
// Only minimapFrame border over the minimap protected zone is allowed by the
// element type itself (caller may exempt by explicit override in props.allowCover).
func elementPaintBounds(e Element) (float64, float64, float64, float64) {
	if shape, _ := e.Props["shape"].(string); shape == "polygon" {
		pts := parsePointsAny(e.Props["points"])
		if len(pts) > 0 {
			minX, minY, maxX, maxY := pts[0][0], pts[0][1], pts[0][0], pts[0][1]
			for _, pt := range pts {
				if pt[0] < minX {
					minX = pt[0]
				}
				if pt[1] < minY {
					minY = pt[1]
				}
				if pt[0] > maxX {
					maxX = pt[0]
				}
				if pt[1] > maxY {
					maxY = pt[1]
				}
			}
			return minX, minY, maxX - minX, maxY - minY
		}
	}
	return e.X, e.Y, e.W, e.H
}

// elementInsideHUDCover reports whether e is a child (or declared child) of
// a visible hudCover and fully contained inside that panel. Children of the
// panel are part of the allowed window-overlap class.
func elementInsideHUDCover(p Profile, e Element) bool {
	ex, ey, ew, eh := elementPaintBounds(e)
	parent, _ := e.Props["parent"].(string)
	for _, c := range p.Elements {
		if c.Type != TypeHUDCover || !c.Visible || c.ID == e.ID {
			continue
		}
		cx, cy, cw, ch := elementPaintBounds(c)
		inside := rectInside(ex, ey, ew, eh, cx, cy, cw, ch)
		if !inside {
			continue
		}
		// Explicit parent or a default casters element living in the cover.
		if parent == c.ID || (e.Type == TypeCasters && parent == "hudCover") {
			return true
		}
		// A casters element located inside the panel without an explicit
		// parent is treated as a child as well (migration compatibility).
		if e.Type == TypeCasters && (parent == "" || parent == "hudCover") {
			return true
		}
	}
	return false
}

func ValidateHUDCover(p Profile) []HUDCoverViolation {
	win, _ := p.Window()
	winY, winH := win.Y, win.H
	winBottom := winY + winH
	var out []HUDCoverViolation
	isAllowed := func(e Element, z ProtectedZone) bool {
		if v, ok := e.Props["allowCover"].(bool); ok && v {
			return true
		}
		// minimap frame border may overlap minimap zone edges; renderer keeps it
		// as border only. Model allows minimapFrame over minimap zone only.
		if e.Type == TypeMinimapFrame && z.ID == "minimap" {
			return true
		}
		return false
	}
	for _, e := range p.Elements {
		if !e.Visible {
			continue
		}
		if e.Type == TypeWindow {
			continue
		}
		ex, ey, ew, eh := elementPaintBounds(e)
		// Elements over the game picture are forbidden except allow-listed classes.
		if e.Type != TypePlayerHeads && e.Type != TypeLowerThird && e.Type != TypeMinimapFrame && e.Type != TypeHUDCover && e.Type != TypeCamera && !elementInsideHUDCover(p, e) {
			if rectsOverlap(ex, ey, ew, eh, win.X, winY, win.W, winH) {
				allowed := false
				if v, ok := e.Props["allowOverWindow"].(bool); ok && v {
					allowed = true
				}
				if v, ok := e.Props["allowCover"].(bool); ok && v {
					allowed = true
				}
				if !allowed {
					out = append(out, HUDCoverViolation{ElementID: e.ID, Element: e.Name, ZoneID: "game_window", Zone: "Game window", X: ex, Y: ey, W: ew, H: eh})
				}
			}
		}
		for _, z := range p.Protected {
			if !z.On {
				continue
			}
			if rectsOverlap(ex, ey, ew, eh, z.X, z.Y, z.W, z.H) {
				if isAllowed(e, z) {
					continue
				}
				out = append(out, HUDCoverViolation{ElementID: e.ID, Element: e.Name, ZoneID: z.ID, Zone: z.Name, X: ex, Y: ey, W: ew, H: eh})
			}
		}
		_ = winBottom
	}
	return out
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// DecodeProfile unmarshals raw JSON, migrates it and validates the result.
func DecodeProfile(raw []byte) (Profile, error) {
	var p Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		return Profile{}, invalid("invalid JSON: %v", err)
	}
	if p.SchemaVersion > SchemaVersion {
		return Profile{}, invalid("unsupported schemaVersion %d", p.SchemaVersion)
	}
	p = Migrate(p)
	if err := Validate(p); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Validate checks every rule the renderer and editor rely on.
func Validate(p Profile) error {
	if p.SchemaVersion <= 0 || p.SchemaVersion > SchemaVersion {
		return invalid("unsupported schemaVersion %d", p.SchemaVersion)
	}
	if !idRE.MatchString(p.ID) {
		return invalid("id %q must match %s", p.ID, idRE.String())
	}
	if strings.TrimSpace(p.Name) == "" {
		return invalid("name is required")
	}
	if len([]rune(p.Name)) > 80 {
		return invalid("name is too long")
	}
	if p.Canvas.Width != CanvasWidth || p.Canvas.Height != CanvasHeight {
		return invalid("canvas must be %dx%d", CanvasWidth, CanvasHeight)
	}
	if p.Mode != "theme" && p.Mode != "png" {
		return invalid("mode %q", p.Mode)
	}
	if p.Mode == "png" && strings.TrimSpace(p.CustomFrame) == "" {
		return invalid("png mode needs a custom frame media id")
	}
	if strings.TrimSpace(p.CustomFrame) != "" && p.Mode != "png" {
		return invalid("customFrame is only allowed in png mode")
	}
	for k, v := range p.Theme {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return invalid("theme entry %q is empty", k)
		}
		if len(v) > 64 {
			return invalid("theme entry %q is too long", k)
		}
	}
	for _, k := range ThemeKeys {
		if strings.TrimSpace(p.Theme[k]) == "" {
			return invalid("theme.%s is required", k)
		}
	}

	windows := 0
	ids := map[string]bool{}
	for i, e := range p.Elements {
		where := fmt.Sprintf("elements[%d]", i)
		if strings.TrimSpace(e.ID) == "" {
			return invalid("%s: id is required", where)
		}
		where = "element " + e.ID
		if ids[e.ID] {
			return invalid("%s: duplicate id", where)
		}
		ids[e.ID] = true
		if !elementTypes[e.Type] {
			return invalid("%s: unknown type %q", where, e.Type)
		}
		if len([]rune(e.Name)) > 80 {
			return invalid("%s: name is too long", where)
		}
		for name, v := range map[string]float64{
			"x": e.X, "y": e.Y, "w": e.W, "h": e.H, "rotation": e.Rotation, "z": e.Z, "opacity": e.Opacity,
		} {
			if !fin(v) {
				return invalid("%s: %s is not a finite number", where, name)
			}
		}
		if e.W < 0 || e.H < 0 {
			return invalid("%s: width and height cannot be negative", where)
		}
		if e.X < -CanvasWidth || e.X > 2*CanvasWidth || e.Y < -CanvasHeight || e.Y > 2*CanvasHeight {
			return invalid("%s: position is outside the editable range", where)
		}
		if e.W > 2*CanvasWidth || e.H > 2*CanvasHeight {
			return invalid("%s: size is outside the editable range", where)
		}
		if e.Opacity < 0 || e.Opacity > 1 {
			return invalid("%s: opacity must be 0..1", where)
		}
		if !anchors[e.Anchor] {
			return invalid("%s: anchor %q", where, e.Anchor)
		}
		if !animations[e.AnimIn] || !animations[e.AnimOut] {
			return invalid("%s: unknown animation", where)
		}
		switch e.Type {
		case TypeWindow:
			windows++
			if e.W <= 0 || e.H <= 0 {
				return invalid("%s: window needs a positive size", where)
			}
			for _, key := range []string{"chamferTopLeft", "chamferTopRight", "chamferBottomRight", "chamferBottomLeft"} {
				if v, ok := numProp(e.Props, key); ok {
					if v < 0 || v > math.Min(e.W, e.H) {
						return invalid("%s: %s is out of range", where, key)
					}
				}
			}
			if b, ok := e.Props["border"].(bool); ok && b {
				if v, ok := numProp(e.Props, "borderWidth"); ok && (v <= 0 || v > 40) {
					return invalid("%s: borderWidth must be 1..40", where)
				}
			}
		case TypeImage:
			if fit, ok := e.Props["fit"].(string); ok && fit != "" {
				if fit != "contain" && fit != "cover" && fit != "stretch" {
					return invalid("%s: fit %q", where, fit)
				}
			}
			for _, key := range []string{"focalX", "focalY"} {
				if v, ok := numProp(e.Props, key); ok && (v < 0 || v > 1) {
					return invalid("%s: %s must be 0..1", where, key)
				}
			}
		case TypeText:
			if v, ok := numProp(e.Style, "fontSize"); ok && (v < 6 || v > 400) {
				return invalid("%s: fontSize must be 6..400", where)
			}
			if v, ok := numProp(e.Style, "fontWeight"); ok && (v < 100 || v > 900) {
				return invalid("%s: fontWeight must be 100..900", where)
			}
			if v, ok := numProp(e.Style, "minSize"); ok && (v < 4 || v > 400) {
				return invalid("%s: minSize must be 4..400", where)
			}
			if fs, ok := numProp(e.Style, "fontSize"); ok {
				if ms, ok := numProp(e.Style, "minSize"); ok && ms > fs {
					return invalid("%s: minSize cannot exceed fontSize", where)
				}
			}
			if v, ok := numProp(e.Style, "lineHeight"); ok && (v < 0.8 || v > 3) {
				return invalid("%s: lineHeight must be 0.8..3", where)
			}
		case TypeTeamBlock:
			if v, ok := e.Props["layout"].(string); ok && v != "" {
				if v != "logo-left" && v != "logo-right" && v != "stacked" {
					return invalid("%s: layout %q", where, v)
				}
			}
		case TypeScore:
			if v, ok := e.Props["style"].(string); ok && v != "" {
				if v != "numeral" && v != "pips" && v != "both" {
					return invalid("%s: score style %q", where, v)
				}
			}
			if v, ok := e.Props["shape"].(string); ok && v != "" {
				if v != "diamond" && v != "hexagon" && v != "bar" && v != "circle" {
					return invalid("%s: pip shape %q", where, v)
				}
			}
			if v, ok := e.Props["direction"].(string); ok && v != "" {
				if v != "center" && v != "edge" {
					return invalid("%s: pip direction %q", where, v)
				}
			}
		case TypeGamePlate:
			if v, ok := e.Props["shape"].(string); ok && v != "" {
				if v != "plate" && v != "parallelogram" && v != "pill" {
					return invalid("%s: plate shape %q", where, v)
				}
			}
		case TypeCasters:
			if v, ok := e.Props["mode"].(string); ok && v != "" {
				if v != "line" && v != "cards" {
					return invalid("%s: casters mode %q", where, v)
				}
			}
			if v, ok := e.Props["placement"].(string); ok && v != "" {
				if v != "bottom-right-band" && v != "top-red-band" && v != "bottom-left-band" && v != "custom" {
					return invalid("%s: placement %q", where, v)
				}
			}
		case TypeShape, TypeMinimapFrame:
			if v, ok := e.Props["shape"].(string); ok && v != "" {
				switch v {
				case "rect", "chamfer", "parallelogram", "trapezoid", "polygon":
				default:
					return invalid("%s: shape %q", where, v)
				}
			}
		case TypePattern:
			if v, ok := numProp(e.Props, "spacing"); ok && v <= 0 {
				return invalid("%s: spacing must be positive", where)
			}
			if v, ok := numProp(e.Props, "thickness"); ok && v < 0 {
				return invalid("%s: thickness cannot be negative", where)
			}
		case TypePlayerHeads:
			if v, ok := e.Props["side"].(string); ok && v != "" && v != "blue" && v != "red" {
				return invalid("%s: side %q", where, v)
			}
			if v, ok := e.Props["order"].(string); ok && v != "" {
				switch v {
				case "pick", "draft", "slot", "player", "lane", "custom", "heroes", "by-heroes":
				default:
					return invalid("%s: order %q", where, v)
				}
			}
			if v, ok := e.Props["rows"].(float64); ok && (v < 1 || v > 10) {
				return invalid("%s: rows must be 1..10", where)
			}
		case TypeLowerThird:
			// no-op: text/placement validated by common fields
		case TypeHUDCover:
			if v, ok := e.Props["shape"].(string); ok && v != "" && v != "rect" && v != "chamfer" && v != "polygon" {
				return invalid("%s: shape %q", where, v)
			}
			if v, ok := e.Props["targetId"].(string); ok {
				if v != "" {
					found := false
					for _, t := range p.CoverTargets {
						if t.ID == v {
							found = true
							break
						}
					}
					if !found {
						return invalid("%s: targetId %q does not name a coverTarget", where, v)
					}
				}
			}
		}
		if e.Ink != "" && e.Ink != "auto" && len(e.Ink) > 64 {
			return invalid("%s: ink is too long", where)
		}
	}
	if windows != 1 {
		return invalid("exactly one window element is required (found %d)", windows)
	}
	// Children explicitly attached to a hudCover must stay fully inside it.
	for i := range p.Elements {
		e := &p.Elements[i]
		parent, _ := e.Props["parent"].(string)
		if parent != "hudCover" && parent == "" {
			continue
		}
		if parent == "" {
			continue
		}
		px, py, pw, ph := 0.0, 0.0, 0.0, 0.0
		found := false
		for j := range p.Elements {
			c := &p.Elements[j]
			if c.Type == TypeHUDCover && c.ID == parent {
				px, py, pw, ph = elementPaintBounds(*c)
				found = true
				break
			}
		}
		if !found {
			return invalid("element %s: parent %q is not a hudCover", e.ID, parent)
		}
		ex, ey, ew, eh := elementPaintBounds(*e)
		if !rectInside(ex, ey, ew, eh, px, py, pw, ph) {
			return invalid("element %s must stay inside its hudCover parent", e.ID)
		}
	}
	// frame geometry
	if !fin(p.Frame.TopHeight) || !fin(p.Frame.BottomHeight) {
		return invalid("frame heights must be finite")
	}
	if p.Frame.TopHeight < 0 || p.Frame.TopHeight > CanvasHeight {
		return invalid("frame.topHeight must be 0..1080")
	}
	if p.Frame.BottomHeight < 0 || p.Frame.BottomHeight > CanvasHeight {
		return invalid("frame.bottomHeight must be 0..1080")
	}
	var winEl Element
	for _, e := range p.Elements {
		if e.Type == TypeWindow {
			winEl = e
			break
		}
	}
	if winEl.W <= 0 || winEl.H <= 0 {
		return invalid("window needs a positive size")
	}
	if winEl.X != 0 || winEl.W != CanvasWidth {
		return invalid("window must span full canvas width at x=0")
	}
	if math.Abs(winEl.Y-p.Frame.TopHeight) > 0.5 {
		return invalid("window.y must equal frame.topHeight")
	}
	bottomH := CanvasHeight - (winEl.Y + winEl.H)
	if math.Abs(bottomH-p.Frame.BottomHeight) > 0.5 {
		return invalid("frame.bottomHeight must match canvas minus window bottom")
	}
	for _, e := range p.Elements {
		if e.Type == TypeWindow {
			continue
		}
		if e.Y < 0 || e.Y+e.H > CanvasHeight {
			continue
		}
		// top frame elements must not cover the game window
		if e.Type != TypePlayerHeads && e.Type != TypeLowerThird && e.Type != TypeMinimapFrame && e.Type != TypeHUDCover && e.Type != TypeCamera && !elementInsideHUDCover(p, e) {
			// polygon shapes may be full-canvas sized but only paint inside frame; check their points.
			if shape, _ := e.Props["shape"].(string); shape == "polygon" {
				pts := parsePointsAny(e.Props["points"])
				if len(pts) > 0 {
					minY, maxY := pts[0][1], pts[0][1]
					for _, pt := range pts {
						if pt[1] < minY {
							minY = pt[1]
						}
						if pt[1] > maxY {
							maxY = pt[1]
						}
					}
					if minY < p.Frame.TopHeight-0.5 && maxY > p.Frame.TopHeight+0.5 {
						return invalid("element %s overlaps game window from top frame", e.ID)
					}
					if minY < winEl.Y+winEl.H-0.5 && maxY > winEl.Y+winEl.H+0.5 {
						return invalid("element %s overlaps game window from bottom frame", e.ID)
					}
					continue
				}
			}
			if e.Y < p.Frame.TopHeight && e.Y+e.H > p.Frame.TopHeight+0.5 {
				return invalid("element %s overlaps game window from top frame", e.ID)
			}
			if e.Y < winEl.Y+winEl.H && e.Y+e.H > winEl.Y+winEl.H+0.5 && e.Y >= winEl.Y {
				return invalid("element %s overlaps below game window", e.ID)
			}
		}
	}
	// protected zones
	zoneIDs := map[string]bool{}
	for i, z := range p.Protected {
		where := fmt.Sprintf("protectedZones[%d]", i)
		if strings.TrimSpace(z.ID) == "" || zoneIDs[z.ID] {
			return invalid("%s: id is required and must be unique", where)
		}
		zoneIDs[z.ID] = true
		for name, v := range map[string]float64{"x": z.X, "y": z.Y, "w": z.W, "h": z.H} {
			if !fin(v) {
				return invalid("%s: %s must be finite", where, name)
			}
		}
		if z.W < 0 || z.H < 0 || z.X < 0 || z.Y < 0 || z.X+z.W > CanvasWidth+1 || z.Y+z.H > CanvasHeight+1 {
			return invalid("%s: zone out of canvas bounds", where)
		}
	}

	cameraZoneIDs := map[string]bool{}
	for i, z := range p.CameraZones {
		where := fmt.Sprintf("cameraZones[%d]", i)
		if strings.TrimSpace(z.ID) == "" || cameraZoneIDs[z.ID] {
			return invalid("%s: id is required and must be unique", where)
		}
		cameraZoneIDs[z.ID] = true
		for name, v := range map[string]float64{"x": z.X, "y": z.Y, "w": z.W, "h": z.H} {
			if !fin(v) {
				return invalid("%s: %s must be finite", where, name)
			}
		}
		if z.W <= 0 || z.H <= 0 || z.X < 0 || z.Y < 0 || z.X+z.W > CanvasWidth+1 || z.Y+z.H > CanvasHeight+1 {
			return invalid("%s: zone out of canvas bounds", where)
		}
	}

	coverIDs := map[string]bool{}
	for i, t := range p.CoverTargets {
		where := fmt.Sprintf("coverTargets[%d]", i)
		if strings.TrimSpace(t.ID) == "" || coverIDs[t.ID] {
			return invalid("%s: id is required and must be unique", where)
		}
		coverIDs[t.ID] = true
		for name, v := range map[string]float64{"x": t.X, "y": t.Y, "w": t.W, "h": t.H} {
			if !fin(v) {
				return invalid("%s: %s must be finite", where, name)
			}
		}
		if t.W <= 0 || t.H <= 0 || t.X < 0 || t.Y < 0 || t.X+t.W > CanvasWidth+1 || t.Y+t.H > CanvasHeight+1 {
			return invalid("%s: target out of canvas bounds", where)
		}
	}

	guideIDs := map[string]bool{}
	for i, g := range p.Guides {
		where := fmt.Sprintf("guides[%d]", i)
		if strings.TrimSpace(g.ID) == "" || guideIDs[g.ID] {
			return invalid("%s: id is required and must be unique", where)
		}
		guideIDs[g.ID] = true
		if !fin(g.X0) || !fin(g.Y0) || !fin(g.X1) || !fin(g.Y1) {
			return invalid("%s: coordinates must be finite", where)
		}
		if g.X0 < 0 || g.Y0 < 0 || g.X1 > 100 || g.Y1 > 100 || g.X0 >= g.X1 || g.Y0 >= g.Y1 {
			return invalid("%s: guide must satisfy 0 <= x0 < x1 <= 100 and 0 <= y0 < y1 <= 100", where)
		}
	}

	slotKeys := map[string]bool{}
	for i, b := range p.Branding {
		where := fmt.Sprintf("branding[%d]", i)
		if strings.TrimSpace(b.Key) == "" || slotKeys[b.Key] {
			return invalid("%s: key is required and must be unique", where)
		}
		slotKeys[b.Key] = true
		if b.Fit != "contain" && b.Fit != "cover" && b.Fit != "stretch" {
			return invalid("%s: fit %q", where, b.Fit)
		}
		if !fin(b.MaxSize) || b.MaxSize < 0 || b.MaxSize > 1920 {
			return invalid("%s: maxSize must be 0..1920", where)
		}
		if b.PlateTone != "" && b.PlateTone != "dark" && b.PlateTone != "light" {
			return invalid("%s: plateTone %q", where, b.PlateTone)
		}
	}
	if p.Sponsors.Mode != "crossfade" && p.Sponsors.Mode != "row" {
		return invalid("sponsors.mode %q", p.Sponsors.Mode)
	}
	if p.Sponsors.IntervalSec < 1 || p.Sponsors.IntervalSec > 600 {
		return invalid("sponsors.intervalSec must be 1..600")
	}
	return nil
}

func parsePointsAny(v any) [][2]float64 {
	pts := [][2]float64{}
	switch vv := v.(type) {
	case string:
		parts := strings.Fields(vv)
		for _, part := range parts {
			xy := strings.Split(part, ",")
			if len(xy) != 2 {
				continue
			}
			x, err1 := strconv.ParseFloat(xy[0], 64)
			y, err2 := strconv.ParseFloat(xy[1], 64)
			if err1 == nil && err2 == nil {
				pts = append(pts, [2]float64{x, y})
			}
		}
	case []any:
		for _, it := range vv {
			switch p := it.(type) {
			case []any:
				if len(p) == 2 {
					x, ok1 := numProp(map[string]any{"v": p[0]}, "v")
					y, ok2 := numProp(map[string]any{"v": p[1]}, "v")
					if ok1 && ok2 {
						pts = append(pts, [2]float64{x, y})
					}
				}
			case string:
				xy := strings.Split(p, ",")
				if len(xy) == 2 {
					x, err1 := strconv.ParseFloat(xy[0], 64)
					y, err2 := strconv.ParseFloat(xy[1], 64)
					if err1 == nil && err2 == nil {
						pts = append(pts, [2]float64{x, y})
					}
				}
			}
		}
	}
	return pts
}
func numProp(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// ResolveTheme replaces {theme.KEY} inside style color strings with the
// profile's current theme value, so recoloring one theme token retints every
// element that references it.
func ResolveTheme(value string, theme map[string]string) string {
	if !strings.Contains(value, "{theme.") {
		return value
	}
	for k, v := range theme {
		value = strings.ReplaceAll(value, "{theme."+k+"}", v)
	}
	return value
}

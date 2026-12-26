package frame

import "time"

// DefaultProfileID is the built-in profile; its theme follows the broadcast
// display (/display) so the frame and the other overlays read as one package.
const DefaultProfileID = "ucsm-default"

func style(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

// DefaultProfile returns a fresh copy of the built-in "UCSM S2" layout. Every
// coordinate, color, size and label is ordinary profile data, so the Layout
// editor can change any of it without code.
func DefaultProfile() Profile {
	el := func(id, typ, name string, x, y, w, h, z float64, st map[string]any, props map[string]any, bind string) Element {
		return Element{
			ID: id, Type: typ, Name: name, Visible: true,
			X: x, Y: y, W: w, H: h, Z: z, Opacity: 1, Anchor: "top-left",
			Style: st, Props: props, Bind: bind,
		}
	}
	tri := func(id, name, points, fill string, z float64) Element {
		return el(id, TypeShape, name, 0, 0, CanvasWidth, CanvasHeight, z, style("fill", fill), style("shape", "polygon", "points", points), "")
	}
	fs := DefaultFrameSettings()
	winY, topH, botH := fs.TopHeight, fs.TopHeight, fs.BottomHeight
	winH := CanvasHeight - topH - botH
	botY := winY + winH
	elements := []Element{
		// Transparent game cutout (bottom). No fill/tint/gradient over game picture.
		el("window", TypeWindow, "Game window", 0, winY, CanvasWidth, winH, 0, nil,
			style("chamferTopLeft", 0, "chamferTopRight", 0, "chamferBottomRight", 0, "chamferBottomLeft", 0, "border", false, "borderWidth", 0), ""),

		// Top frame (kept above y=135 only).
		el("topBar", TypeShape, "Top header band", 0, 0, 1920, topH, 10,
			style("fill", "{theme.base}", "gradient", style("angle", 90, "stops", []any{
				style("at", 0, "color", "{theme.purple}"), style("at", 1, "color", "{theme.base}"),
			}), "stroke", "{theme.trim}", "strokeWidth", 2), style("shape", "rect"), ""),
		el("topGlowLine", TypeShape, "Trim header underline", 0, topH-3, 1920, 3, 19,
			style("fill", "{theme.trim}", "gradient", style("angle", 90, "stops", []any{
				style("at", 0, "color", "{theme.trim}"), style("at", 1, "color", "{theme.trimLight}"),
			})), style("shape", "rect"), ""),

		// Silver/blue/red bands and trims (frame only).
		tri("silverLeft", "Left silver band", "0,20 570,20 650,92 0,112", "{theme.silver}", 12),
		tri("blueLeft", "Left blue band", "0,112 650,92 735,102 735,135 0,135", "{theme.blueBase}", 13),
		tri("silverRight", "Right silver band", "1920,20 1350,20 1270,92 1920,112", "{theme.silver}", 12),
		tri("redRight", "Right red band", "1920,112 1270,92 1185,102 1185,135 1920,135", "{theme.redBase}", 13),
		tri("trimLeft", "Left trim", "0,112 650,92 735,102 735,108 0,118", "{theme.trim}", 14),
		tri("trimRight", "Right trim", "1920,112 1270,92 1185,102 1185,108 1920,118", "{theme.trim}", 14),

		// Centre plate and game plate.
		el("centrePlate", TypeShape, "Centre header plate", 735, 0, 450, 108, 20,
			style("fill", "{theme.base}", "stroke", "{theme.trim}", "strokeWidth", 3),
			style("shape", "polygon", "points", "735,0 1185,0 1128,108 792,108"), ""),
		el("seasonLogo", TypeImage, "Season crest", 880, 6, 160, 74, 30,
			style("maxSize", 160, "plate", false, "shadow", false), style("fit", "contain", "focalX", 0.5, "focalY", 0.5),
			"season_logo"),
		el("gamePlate", TypeGamePlate, "Game plate", 852, 82, 216, 30, 31,
			style("fill", "{theme.trim}", "gradient", style("angle", 180, "stops", []any{
				style("at", 0, "color", "{theme.trimLight}"), style("at", 1, "color", "{theme.trim}"),
			}), "color", "{theme.base}", "fontFamily", "Chakra Petch", "fontSize", 20, "fontWeight", 800, "letterSpacing", 2),
			style("template", "GAME {game}", "shape", "parallelogram", "animate", true), ""),

		// Team names (dark text on silver), no team-code repetition by default.
		el("teamBlue", TypeTeamBlock, "Blue team", 40, 40, 520, 70, 25,
			style("fontFamily", "Chakra Petch", "fontSize", 38, "fontWeight", 700, "color", "#111318", "codeSize", 22, "logoSize", 64, "autoFit", true, "minSize", 20),
			style("layout", "logo-left", "autoFlip", true, "showCode", false), "blue"),
		el("teamRed", TypeTeamBlock, "Red team", 1360, 40, 520, 70, 25,
			style("fontFamily", "Chakra Petch", "fontSize", 38, "fontWeight", 700, "color", "#111318", "codeSize", 22, "logoSize", 64, "autoFit", true, "minSize", 20),
			style("layout", "logo-left", "autoFlip", true, "showCode", false), "red"),

		// Score pips only (no numeral by default, 26px readable pips). Inside top frame.
		el("scoreBlue", TypeScore, "Blue series score", 560, 96, 160, 38, 26,
			style("fontFamily", "Chakra Petch", "fontSize", 22, "fontWeight", 700, "color", "{theme.blue}", "glow", "{theme.blueGlow}", "gap", 8, "pipSize", 26),
			style("style", "pips", "shape", "diamond", "direction", "center", "matchPoint", true, "plate", false, "labelMatchPoint", "MATCH POINT"), "blue"),
		el("scoreRed", TypeScore, "Red series score", 1200, 96, 160, 38, 26,
			style("fontFamily", "Chakra Petch", "fontSize", 22, "fontWeight", 700, "color", "{theme.red}", "glow", "{theme.redGlow}", "gap", 8, "pipSize", 26),
			style("style", "pips", "shape", "diamond", "direction", "center", "matchPoint", true, "plate", false, "labelMatchPoint", "MATCH POINT"), "red"),

		// Minimap decorative frame only (border outside protected minimap rect).
		// No glow: soft shadows would bleed into the protected HUD rectangle.
		el("minimapFrame", TypeMinimapFrame, "Minimap frame", 76, 131, 275, 274, 40,
			style("fill", "transparent", "stroke", "{theme.trim}", "strokeWidth", 4),
			style("chamferTopLeft", 0, "chamferTopRight", 18, "chamferBottomRight", 0, "chamferBottomLeft", 18, "cutBottomRight", 36), ""),

		// Player head cutouts (2 instances). Default outside protected minimap/list zones.
		el("playerHeadsBlue", TypePlayerHeads, "Blue player heads", 8, 410, 64, 350, 35,
			style("gap", 6, "radius", 8, "stroke", "{theme.blue}", "strokeWidth", 2, "bg", "rgba(0,0,0,0.25)"),
			style("side", "blue", "order", "pick", "rows", 5, "cropMode", "head", "fallback", "silhouette"), "blue"),
		el("playerHeadsRed", TypePlayerHeads, "Red player heads", 1848, 410, 64, 350, 35,
			style("gap", 6, "radius", 8, "stroke", "{theme.red}", "strokeWidth", 2, "bg", "rgba(0,0,0,0.25)"),
			style("side", "red", "order", "pick", "rows", 5, "cropMode", "head", "fallback", "silhouette"), "red"),

		// Bottom frame strip (outside game window).
		el("bottomStrip", TypeShape, "Bottom strip", 0, botY, 1920, botH, 15,
			style("fill", "{theme.base}", "gradient", style("angle", 90, "stops", []any{
				style("at", 0, "color", "{theme.base}"), style("at", 1, "color", "{theme.bg}"),
			}), "stroke", "{theme.trim}", "strokeWidth", 2), style("shape", "rect"), ""),
		// Blue band carries stage/tournament/season text (inside top frame).
		el("seasonText", TypeText, "Season and stage", 40, 106, 500, 26, 30,
			style("fontFamily", "Chakra Petch", "fontSize", 17, "fontWeight", 700, "color", "{theme.blueText}",
				"letterSpacing", 1.0, "lineHeight", 1.3, "autoFit", true, "minSize", 14, "text", "{tournament} \u00b7 {season} \u00b7 {stage}"),
			style("align", "left"), ""),
		el("universityLogo", TypeImage, "University logo", 28, botY+12, 220, 70, 30,
			style("maxSize", 200, "plate", false, "shadow", false), style("fit", "contain", "focalX", 0.5, "focalY", 0.5),
			"university_logo"),
		// Lower-third toast: sits on the bottom strip, outside every protected
		// HUD zone, and stays hidden while its text resolves empty.
		el("lowerThird", TypeLowerThird, "Lower-third toast", 590, botY+14, 740, 64, 34,
			style("fontFamily", "Chakra Petch", "fontSize", 24, "fontWeight", 700, "color", "{theme.text}",
				"fill", "rgba(11,17,24,0.86)", "stroke", "{theme.trim}", "text", ""),
			style("placement", "custom"), ""),
		// Caster label on red top band. Label static; names from state.
		el("casters", TypeCasters, "Casters", 1370, 100, 540, 32, 30,
			style("fontFamily", "Chakra Petch", "fontSize", 18, "fontWeight", 700, "color", "{theme.redText}", "label", "CASTER", "labelColor", "{theme.trim}", "separator", "  /  ", "roleSize", 14, "photoSize", 28, "autoFit", true, "minSize", 16, "lineHeight", 1.5),
			style("mode", "line", "animate", true, "showRoles", false, "placement", "top-red-band"), ""),
	}
	return Profile{
		SchemaVersion:       SchemaVersion,
		ID:                  DefaultProfileID,
		Name:                "UCSM S2 \u2013 Samsung 20:9",
		Canvas:              Canvas{Width: CanvasWidth, Height: CanvasHeight},
		Mode:                "theme",
		Theme:               DefaultTheme(),
		Frame:               DefaultFrameSettings(),
		ApplyTrimToOverlays: false,
		Elements:            elements,
		Guides:              DefaultGuides(),
		Protected:           DefaultProtectedZones(),
		Branding:            DefaultBranding(),
		Sponsors:            SponsorSettings{Mode: "crossfade", IntervalSec: 8},
		UpdatedAt:           time.Now().UnixMilli(),
	}
}

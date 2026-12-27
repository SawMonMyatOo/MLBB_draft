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

		// Centre plate and game plate (white on dark navy).
		el("centrePlate", TypeShape, "Centre header plate", 735, 0, 450, 108, 20,
			style("fill", "{theme.base}", "stroke", "{theme.trim}", "strokeWidth", 3),
			style("shape", "polygon", "points", "735,0 1185,0 1128,108 792,108"), ""),
		el("logo.center", TypeImage, "Season crest", 880, 6, 160, 74, 30,
			style("maxSize", 160, "plate", false, "shadow", false), style("fit", "contain", "focalX", 0.5, "focalY", 0.5),
			"logo.center"),
		el("gamePlate", TypeGamePlate, "Game plate", 852, 82, 216, 30, 31,
			style("fill", "#0A1530", "color", "#FFFFFF", "fontFamily", "Chakra Petch", "fontSize", 20, "fontWeight", 800, "letterSpacing", 2),
			style("template", "GAME {game}", "shape", "parallelogram", "animate", true), ""),

		// Team names (dark text on silver), no team-code repetition by default.
		el("teamBlue", TypeTeamBlock, "Blue team", 40, 40, 520, 70, 25,
			style("fontFamily", "Chakra Petch", "fontSize", 38, "fontWeight", 700, "color", "#111318", "codeSize", 22, "logoSize", 64, "autoFit", true, "minSize", 20),
			style("layout", "logo-left", "autoFlip", true, "showCode", false), "blue"),
		el("teamRed", TypeTeamBlock, "Red team", 1360, 40, 520, 70, 25,
			style("fontFamily", "Chakra Petch", "fontSize", 38, "fontWeight", 700, "color", "#111318", "codeSize", 22, "logoSize", 64, "autoFit", true, "minSize", 20),
			style("layout", "logo-left", "autoFlip", true, "showCode", false), "red"),

		// Score pips only: each group sits on an opaque dark-navy plate, empty
		// pips get a 2 px white outline, filled pips the bright team color with
		// a 1.5 px white outline and the existing glow. Inside top frame.
		el("scoreBlue", TypeScore, "Blue series score", 530, 92, 205, 42, 26,
			style("fontFamily", "Chakra Petch", "fontSize", 22, "fontWeight", 700, "color", "{theme.blue}", "glow", "{theme.blueGlow}", "gap", 8, "pipSize", 26),
			style("style", "pips", "shape", "diamond", "direction", "center", "matchPoint", true, "plate", true,
				"plateFill", "#0A1530", "plateStroke", "rgba(255,255,255,0.18)", "pipStroke", "#FFFFFF", "pipStrokeWidth", 2.0,
				"pipFilledStroke", "#FFFFFF", "pipFilledStrokeWidth", 1.5, "labelMatchPoint", "MATCH POINT"), "blue"),
		el("scoreRed", TypeScore, "Red series score", 1185, 92, 205, 42, 26,
			style("fontFamily", "Chakra Petch", "fontSize", 22, "fontWeight", 700, "color", "{theme.red}", "glow", "{theme.redGlow}", "gap", 8, "pipSize", 26),
			style("style", "pips", "shape", "diamond", "direction", "center", "matchPoint", true, "plate", true,
				"plateFill", "#0A1530", "plateStroke", "rgba(255,255,255,0.18)", "pipStroke", "#FFFFFF", "pipStrokeWidth", 2.0,
				"pipFilledStroke", "#FFFFFF", "pipFilledStrokeWidth", 1.5, "labelMatchPoint", "MATCH POINT"), "red"),

		// Optional short label on the blue band (e.g. BO3); empty by default.
		// The long tournament/stage line lives on the bottom strip.
		el("seriesLabel", TypeText, "Blue band series label", 32, 102, 300, 28, 27,
			style("fontFamily", "Chakra Petch", "fontSize", 20, "fontWeight", 700, "color", "#FFFFFF",
				"letterSpacing", 1.5, "lineHeight", 1.2, "autoFit", true, "minSize", 14, "text", "{seriesLabel}"),
			style("align", "left"), ""),

		// Red-side hudCover: a solid extension of the red band that hides the
		// in-game top-right button cluster. It is opaque, not a wash; it never
		// touches protected zones and joins the red band at y=135.
		el("hudCover", TypeHUDCover, "Red HUD cover (button cluster)", 1420, 135, 500, 90, 28,
			style("fill", "{theme.redBase}", "stroke", "{theme.trim}", "strokeWidth", 3),
			style("shape", "polygon", "chamferLeft", 24, "points", "1444,135 1920,135 1920,225 1420,225 1420,159",
				"targetId", "buttons", "coverMargin", 8.0), ""),

		// CASTER label + names live fully inside the hudCover panel.
		el("casters", TypeCasters, "Casters", 1450, 151, 454, 58, 32,
			style("fontFamily", "Chakra Petch", "fontSize", 22, "fontWeight", 700, "color", "#FFFFFF", "label", "CASTER",
				"labelFill", "#7A1A22", "labelColor", "#FFFFFF", "separator", "  /  ", "roleSize", 14, "photoSize", 28,
				"autoFit", true, "minSize", 16, "lineHeight", 1.5),
			style("mode", "line", "animate", true, "showRoles", false, "placement", "custom", "parent", "hudCover"), ""),

		// Minimap decorative frame only (border outside protected minimap rect).
		// No glow: soft shadows would bleed into the protected HUD rectangle.
		el("minimapFrame", TypeMinimapFrame, "Minimap frame", 76, 131, 275, 274, 40,
			style("fill", "transparent", "stroke", "{theme.trim}", "strokeWidth", 4),
			style("chamferTopLeft", 0, "chamferTopRight", 18, "chamferBottomRight", 0, "chamferBottomLeft", 18, "cutBottomRight", 36), ""),

		// Player head cutouts (2 instances). Default outside protected minimap/list zones.
		el("playerHeadsBlue", TypePlayerHeads, "Blue player heads", 8, 410, 64, 350, 35,
			style("gap", 6, "radius", 8, "stroke", "{theme.blue}", "strokeWidth", 2, "bg", "rgba(0,0,0,0.25)"),
			style("side", "blue", "order", "draft", "rows", 5, "cropMode", "head", "fallback", "silhouette"), "blue"),
		el("playerHeadsRed", TypePlayerHeads, "Red player heads", 1848, 410, 64, 350, 35,
			style("gap", 6, "radius", 8, "stroke", "{theme.red}", "strokeWidth", 2, "bg", "rgba(0,0,0,0.25)"),
			style("side", "red", "order", "draft", "rows", 5, "cropMode", "head", "fallback", "silhouette"), "red"),

		// Camera feeds are opt-in. Their slots stay inside their matching
		// camera zones and do not obscure protected HUD by default.
		// Bottom frame strip (outside game window).
		el("bottomStrip", TypeShape, "Bottom strip", 0, botY, 1920, botH, 15,
			style("fill", "{theme.base}", "gradient", style("angle", 90, "stops", []any{
				style("at", 0, "color", "{theme.base}"), style("at", 1, "color", "{theme.bg}"),
			}), "stroke", "{theme.trim}", "strokeWidth", 2), style("shape", "rect"), ""),
		// 3 px trim line on top of the bottom strip.
		el("bottomTrimLine", TypeShape, "Trim footer line", 0, botY, 1920, 3, 19,
			style("fill", "{theme.trim}", "gradient", style("angle", 90, "stops", []any{
				style("at", 0, "color", "{theme.trim}"), style("at", 1, "color", "{theme.trimLight}"),
			})), style("shape", "rect"), ""),
		el("universityLogo", TypeImage, "University logo", 28, botY+12, 220, 70, 30,
			style("maxSize", 200, "plate", false, "shadow", false), style("fit", "contain", "focalX", 0.5, "focalY", 0.5),
			"university_logo"),
		// Tournament/stage line on the bottom strip between the university logo
		// and the sponsor strip (right). White on dark navy, bold uppercase
		// Latin, >=30 px with autoFit to 20 px.
		el("tournamentLine", TypeText, "Tournament and stage line", 280, botY+24, 1320, 48, 30,
			style("fontFamily", "Chakra Petch", "fontSize", 32, "fontWeight", 700, "color", "#FFFFFF",
				"letterSpacing", 1.0, "lineHeight", 1.25, "autoFit", true, "minSize", 20, "uppercaseLatin", true, "text", "{tournament} \u00b7 {stage}"),
			style("align", "center"), ""),
		el("sponsorStrip", TypeImage, "Sponsor strip", 1660, botY+18, 232, 60, 30,
			style("maxSize", 220, "plate", false, "shadow", false), style("fit", "contain", "focalX", 0.5, "focalY", 0.5),
			"sponsor_strip"),
		// Lower-third toast: sits on the bottom strip, outside every protected
		// HUD zone, and stays hidden while its text resolves empty.
		el("lowerThird", TypeLowerThird, "Lower-third toast", 590, botY+14, 740, 64, 34,
			style("fontFamily", "Chakra Petch", "fontSize", 24, "fontWeight", 700, "color", "{theme.text}",
				"fill", "rgba(11,17,24,0.86)", "stroke", "{theme.trim}", "text", ""),
			style("placement", "custom"), ""),
	}
	elements = append(elements, DefaultCameraElements()...)
	p := Profile{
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
		CameraZones:         DefaultCameraZones(),
		CoverTargets:        DefaultCoverTargets(),
		Branding:            DefaultBranding(),
		Sponsors:            SponsorSettings{Mode: "crossfade", IntervalSec: 8},
		UpdatedAt:           time.Now().UnixMilli(),
	}
	for i := range p.Elements {
		if p.Elements[i].Type == TypeCamera {
			p.Elements[i].Visible = false
		}
		if elementHasText(&p.Elements[i]) {
			p.Elements[i].Ink = "auto"
		}
	}
	SyncCoverTargets(&p)
	ResolveContrast(&p)
	return p
}

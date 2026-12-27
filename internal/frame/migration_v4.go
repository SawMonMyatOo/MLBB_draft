package frame

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func migrateV3ToV4(p *Profile, originalFrom int) {
	if p.SchemaVersion >= V4SchemaVersion {
		return
	}

	if len(p.CameraZones) == 0 {
		p.CameraZones = DefaultCameraZones()
	}
	hasCamera := map[string]bool{}
	hasLogoCenter := false
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.Type == TypeCamera {
			hasCamera[e.ID] = true
		}
		if e.ID == "logo.center" {
			hasLogoCenter = true
		}
	}
	for i := range p.Elements {
		e := &p.Elements[i]
		if e.ID == "seasonLogo" && e.Type == TypeImage && !hasLogoCenter {
			e.ID = "logo.center"
			if e.Bind == "season_logo" {
				e.Bind = "logo.center"
			}
			hasLogoCenter = true
		}
	}
	for i := range p.Branding {
		if p.Branding[i].Key != "season_logo" {
			continue
		}
		hasCenter := false
		for _, b := range p.Branding {
			if b.Key == "logo.center" {
				hasCenter = true
				break
			}
		}
		if !hasCenter {
			p.Branding[i].Key = "logo.center"
		}
	}
	for _, e := range DefaultCameraElements() {
		if !hasCamera[e.ID] {
			p.Elements = append(p.Elements, e)
		}
	}

	if p.MigratedFrom == 0 {
		p.MigratedFrom = originalFrom
		if p.MigratedFrom <= 0 {
			p.MigratedFrom = V3SchemaVersion
		}
	}
	p.MigrationAt = time.Now().UnixMilli()
	note := "Migrated frame profile from v3 to v4: added camera zones and hidden camera slots; migrated seasonLogo to logo.center."
	if p.MigrationNote != "" {
		p.MigrationNote += " " + note
	} else {
		p.MigrationNote = note
	}
}

// DefaultCameraElements returns the two opt-in camera feed slots.
func DefaultCameraElements() []Element {
	return []Element{
		{
			ID: "camera.blue", Type: TypeCamera, Name: "Blue camera", Visible: false,
			X: 8, Y: 762, W: 374, H: 210, Z: 36, Opacity: 1, Anchor: "top-left",
			Style: map[string]any{}, Props: map[string]any{"aspectRatio": "16:9", "zoneId": "cameraBlue"}, Bind: "blue",
		},
		{
			ID: "camera.red", Type: TypeCamera, Name: "Red camera", Visible: false,
			X: 1538, Y: 762, W: 374, H: 210, Z: 36, Opacity: 1, Anchor: "top-left",
			Style: map[string]any{}, Props: map[string]any{"aspectRatio": "16:9", "zoneId": "cameraRed"}, Bind: "red",
		},
	}
}

// CameraZoneFinding is a blocking camera placement error or a non-blocking
// overlap warning. Code FRAME_COVERS_HUD is reserved for blocking findings.
type CameraZoneFinding struct {
	Code      string `json:"code"`
	ElementID string `json:"elementId"`
	ZoneID    string `json:"zoneId,omitempty"`
	Message   string `json:"message"`
	Warning   bool   `json:"warning,omitempty"`
}

// ValidateCameraZones checks camera slots against their configured placement
// zone and protected HUD rectangles. Findings with Warning set are advisory.
func ValidateCameraZones(p Profile) []CameraZoneFinding {
	var findings []CameraZoneFinding
	zones := make(map[string]CameraZone, len(p.CameraZones))
	for _, z := range p.CameraZones {
		if z.On {
			zones[z.ID] = z
		}
	}
	for _, e := range p.Elements {
		if e.Type != TypeCamera {
			continue
		}
		zoneID, _ := e.Props["zoneId"].(string)
		zone, assigned := zones[zoneID]
		if zoneID == "" {
			for _, candidate := range p.CameraZones {
				if candidate.On && rectInside(e.X, e.Y, e.W, e.H, candidate.X, candidate.Y, candidate.W, candidate.H) {
					zone = candidate
					assigned = true
					break
				}
			}
		}
		if !assigned || !rectInside(e.X, e.Y, e.W, e.H, zone.X, zone.Y, zone.W, zone.H) {
			findings = append(findings, CameraZoneFinding{
				Code: "FRAME_COVERS_HUD", ElementID: e.ID, ZoneID: zoneID,
				Message: "camera slot is outside its configured camera zone",
			})
		}
		for _, protected := range p.Protected {
			if protected.On && rectsOverlap(e.X, e.Y, e.W, e.H, protected.X, protected.Y, protected.W, protected.H) {
				findings = append(findings, CameraZoneFinding{
					Code: "FRAME_COVERS_HUD", ElementID: e.ID, ZoneID: protected.ID,
					Message: fmt.Sprintf("camera slot overlaps protected HUD zone %q", protected.Name),
				})
			}
		}
		if !e.Visible {
			continue
		}
		for _, heads := range p.Elements {
			if heads.Type == TypePlayerHeads && heads.Visible &&
				rectsOverlap(e.X, e.Y, e.W, e.H, heads.X, heads.Y, heads.W, heads.H) {
				findings = append(findings, CameraZoneFinding{
					Code: "CAMERA_OVERLAPS_PLAYER_HEADS", ElementID: e.ID, ZoneID: heads.ID,
					Message: "camera slot overlaps playerHeads", Warning: true,
				})
			}
		}
	}
	return findings
}

const cameraFitMargin = 8.0

// FitCameraToFreeArea fits an aspect-ratio slot inside a free canvas rectangle,
// inset by 8 px on each side and centered in the remaining area.
func FitCameraToFreeArea(free Rect, aspectRatio string) (Rect, bool) {
	ratios := map[string]float64{"16:9": 16.0 / 9, "4:3": 4.0 / 3, "1:1": 1, "9:16": 9.0 / 16}
	ratio, ok := ratios[strings.TrimSpace(aspectRatio)]
	if !ok || !fin(free.X) || !fin(free.Y) || !fin(free.W) || !fin(free.H) || free.W <= 2*cameraFitMargin || free.H <= 2*cameraFitMargin {
		return Rect{}, false
	}
	availableW, availableH := free.W-2*cameraFitMargin, free.H-2*cameraFitMargin
	w, h := availableW, availableW/ratio
	if h > availableH {
		h = availableH
		w = h * ratio
	}
	if !fin(w) || !fin(h) || w <= 0 || h <= 0 || math.IsInf(ratio, 0) {
		return Rect{}, false
	}
	return Rect{
		X: free.X + cameraFitMargin + (availableW-w)/2,
		Y: free.Y + cameraFitMargin + (availableH-h)/2,
		W: w,
		H: h,
	}, true
}

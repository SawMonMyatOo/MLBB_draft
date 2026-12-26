package frame

import (
	"fmt"
	"math"
)

// CapturePreset is a known phone/reference capture geometry used by the
// calibration analyzer. Coordinates are capture pixels; the window is always
// the full 1920-wide transparent cutout on the 1920x1080 canvas.
type CapturePreset struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	CaptureW     float64       `json:"captureW"`
	CaptureH     float64       `json:"captureH"`
	TopHeight    float64       `json:"topHeight"`
	BottomHeight float64       `json:"bottomHeight"`
	CoverTargets []CoverTarget `json:"coverTargets,omitempty"`
}

// CapturePresets lists the built-in reference captures.
func CapturePresets() []CapturePreset {
	return []CapturePreset{
		{
			ID:           "reference_phone_20_9",
			Name:         "Reference phone (20:9 capture, window y=135)",
			CaptureW:     2400, // 20:9 phone (1080x2400) rotated to landscape
			CaptureH:     1080,
			TopHeight:    DefaultFrameSettings().TopHeight,
			BottomHeight: DefaultFrameSettings().BottomHeight,
			CoverTargets: DefaultCoverTargets(),
		},
	}
}

// CropRect is an optional manual crop in capture pixels.
type CropRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// AnalyzeRequest describes a reference capture to calibrate against the frame.
type AnalyzeRequest struct {
	Preset       string    `json:"preset"`
	CaptureW     float64   `json:"captureW"`
	CaptureH     float64   `json:"captureH"`
	TopHeight    *float64  `json:"topHeight"`
	BottomHeight *float64  `json:"bottomHeight"`
	LinkBottom   *bool     `json:"linkBottomHeight"`
	Crop         *CropRect `json:"crop,omitempty"`
}

// OBSPlacement is the crop, position and scale to enter in OBS for the game
// capture source (BrowserSource / Game Capture transform).
type OBSPlacement struct {
	CropX  float64 `json:"cropX"`
	CropY  float64 `json:"cropY"`
	CropW  float64 `json:"cropW"`
	CropH  float64 `json:"cropH"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	ScaleX float64 `json:"scaleX"`
	ScaleY float64 `json:"scaleY"`
}

// CalibrationResult is returned by AnalyzeCapture. SuggestedProtectedZones are
// advisory only: the analyzer never applies them to a profile.
type CalibrationResult struct {
	Preset                  string          `json:"preset,omitempty"`
	Window                  CropRect        `json:"window"`
	Frame                   FrameSettings   `json:"frame"`
	OBS                     OBSPlacement    `json:"obs"`
	SuggestedProtectedZones []ProtectedZone `json:"suggestedProtectedZones"`
	SuggestedCoverTargets   []CoverTarget   `json:"suggestedCoverTargets"`
	Applied                 bool            `json:"applied"`
}

func validCaptureDim(v float64, max float64) bool {
	return fin(v) && v >= 16 && v <= max
}

// AnalyzeCapture computes OBS crop/position/scale and suggested protected
// zones for a reference capture. It is pure: no profile is modified.
func AnalyzeCapture(req AnalyzeRequest) (CalibrationResult, error) {
	capW, capH := req.CaptureW, req.CaptureH
	top, bot := DefaultFrameSettings().TopHeight, DefaultFrameSettings().BottomHeight
	link := true
	switch req.Preset {
	case "":
	case "reference_phone_20_9":
		for _, p := range CapturePresets() {
			if p.ID == req.Preset {
				capW, capH, top, bot = p.CaptureW, p.CaptureH, p.TopHeight, p.BottomHeight
				break
			}
		}
	default:
		return CalibrationResult{}, fmt.Errorf("%w: unknown capture preset %q", ErrInvalid, req.Preset)
	}
	if req.CaptureW != 0 || req.CaptureH != 0 {
		if req.CaptureW != 0 {
			capW = req.CaptureW
		}
		if req.CaptureH != 0 {
			capH = req.CaptureH
		}
	}
	if req.TopHeight != nil {
		top = *req.TopHeight
	}
	if req.BottomHeight != nil {
		bot = *req.BottomHeight
	}
	if req.LinkBottom != nil {
		link = *req.LinkBottom
	}
	if !validCaptureDim(capW, 10000) || !validCaptureDim(capH, 10000) {
		return CalibrationResult{}, fmt.Errorf("%w: capture dimensions must be 16..10000", ErrInvalid)
	}
	if !fin(top) || !fin(bot) || top < 0 || bot < 0 || top+bot >= CanvasHeight {
		return CalibrationResult{}, fmt.Errorf("%w: topHeight + bottomHeight must be < %d", ErrInvalid, CanvasHeight)
	}
	win := CropRect{X: 0, Y: top, W: CanvasWidth, H: CanvasHeight - top - bot}
	var crop CropRect
	if req.Crop != nil {
		crop = *req.Crop
		if !fin(crop.X) || !fin(crop.Y) || !fin(crop.W) || !fin(crop.H) ||
			crop.X < 0 || crop.Y < 0 || crop.W < 16 || crop.H < 16 ||
			crop.X+crop.W > capW+0.5 || crop.Y+crop.H > capH+0.5 {
			return CalibrationResult{}, fmt.Errorf("%w: crop must fit inside the capture", ErrInvalid)
		}
	} else {
		// Center-crop the capture to the game window's aspect ratio.
		srcAspect := capW / capH
		dstAspect := win.W / win.H
		if srcAspect > dstAspect {
			crop.H = capH
			crop.W = capH * dstAspect
			crop.X = (capW - crop.W) / 2
			crop.Y = 0
		} else {
			crop.W = capW
			crop.H = capW / dstAspect
			crop.X = 0
			crop.Y = (capH - crop.H) / 2
		}
	}
	obs := OBSPlacement{
		CropX: crop.X, CropY: crop.Y, CropW: crop.W, CropH: crop.H,
		X: win.X, Y: win.Y, Width: win.W, Height: win.H,
		ScaleX: win.W / crop.W, ScaleY: win.H / crop.H,
	}
	// Suggested protected zones map the default HUD rectangles from the
	// reference window (y=135, h=849) into the calibrated window.
	defWinY := DefaultFrameSettings().TopHeight
	defWinH := CanvasHeight - DefaultFrameSettings().TopHeight - DefaultFrameSettings().BottomHeight
	zones := make([]ProtectedZone, 0)
	for _, z := range DefaultProtectedZones() {
		sx := win.W / CanvasWidth
		sy := win.H / defWinH
		zy := win.Y + (z.Y-defWinY)*sy
		if z.ID == "minimap" {
			zy = win.Y
		}
		zones = append(zones, ProtectedZone{
			ID: z.ID, Name: z.Name,
			X: math.Round(z.X * sx), Y: math.Round(zy),
			W: math.Round(z.W * sx), H: math.Round(z.H * sy),
			On: true,
		})
	}
	// The template-matched button cluster supplies a suggested cover target,
	// mapped into the calibrated window using the same scale as the zones.
	coverTargets := make([]CoverTarget, 0, len(DefaultCoverTargets()))
	for _, t := range DefaultCoverTargets() {
		sx := win.W / CanvasWidth
		sy := win.H / defWinH
		ty := win.Y + (t.Y-defWinY)*sy
		if t.Y == defWinY {
			ty = win.Y
		}
		coverTargets = append(coverTargets, CoverTarget{
			ID: t.ID, Name: t.Name,
			X: math.Round(t.X * sx), Y: math.Round(ty),
			W: math.Round(t.W * sx), H: math.Round(t.H * sy), On: true,
		})
	}
	return CalibrationResult{
		Preset:                  req.Preset,
		Window:                  win,
		Frame:                   FrameSettings{TopHeight: top, BottomHeight: bot, LinkBottom: link},
		OBS:                     obs,
		SuggestedProtectedZones: zones,
		SuggestedCoverTargets:   coverTargets,
		Applied:                 false,
	}, nil
}

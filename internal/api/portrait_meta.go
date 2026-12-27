package api

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"

	_ "golang.org/x/image/webp"

	"mlbb-draft/internal/draft"
)

// LowResShortSide is the threshold below which a stored hero portrait is
// flagged LOW-RES in the admin (never hidden silently).
const LowResShortSide = 600

// imageDimensions decodes just the header of an image file.
func imageDimensions(path string) (int, int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

// ApplyPortraitMeta records the stored resolution and the LOW-RES flag for a
// hero's portrait (only for images stored in the asset store; seed refs keep
// whatever metadata they have).
func (s *Service) ApplyPortraitMeta(h *draft.Hero) {
	if h == nil || h.Portrait == "" {
		h.PortraitResolution = nil
		h.LowRes = false
		return
	}
	p, ok := s.assets.Resolve(h.Portrait)
	if !ok {
		return
	}
	w, hh, ok := imageDimensions(p)
	if !ok || w <= 0 || hh <= 0 {
		return
	}
	h.PortraitResolution = &draft.ImageSize{W: w, H: hh}
	short := w
	if hh < short {
		short = hh
	}
	h.LowRes = short < LowResShortSide
}

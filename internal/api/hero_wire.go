package api

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/seed"
)

// heroWire is the API shape of a hero: identical to draft.Hero but with
// image references exposed as loadable paths ("/seed/heroes/1.jpg") so the
// overlays and the admin never need to know the bundled seed layout.
type heroWire struct {
	ID                 int                   `json:"id"`
	LegacyID           string                `json:"legacyId,omitempty"`
	Name               string                `json:"name"`
	Role               string                `json:"role"`
	Role2              string                `json:"role2,omitempty"`
	Lanes              []string              `json:"lanes,omitempty"`
	Tier               string                `json:"tier"`
	Avatar             string                `json:"avatar,omitempty"`
	Portrait           string                `json:"portrait,omitempty"`
	PortraitKind       string                `json:"portraitKind,omitempty"`
	PortraitMissing    bool                  `json:"portraitMissing,omitempty"`
	PortraitResolution *draft.ImageSize      `json:"portraitResolution,omitempty"`
	LowRes             bool                  `json:"lowRes,omitempty"`
	Img                string                `json:"img"`
	CropX              float64               `json:"cropX"`
	CropY              float64               `json:"cropY"`
	Crops              map[string]draft.Crop `json:"crops,omitempty"`
	Info               map[string]any        `json:"info,omitempty"`
	Edited             []string              `json:"edited,omitempty"`
	NeedsTier          bool                  `json:"needsTier,omitempty"`
	RemoteID           string                `json:"remoteId,omitempty"`
}

func toHeroWire(h draft.Hero) heroWire {
	return heroWire{
		ID: h.ID, LegacyID: h.LegacyID, Name: h.Name, Role: h.Role, Role2: h.Role2,
		Lanes: h.Lanes, Tier: h.Tier,
		Avatar: draft.ImageURL(h.Avatar), Portrait: draft.ImageURL(h.Portrait), Img: draft.ImageURL(h.Img),
		PortraitKind: h.PortraitKind, PortraitMissing: h.PortraitMissing,
		PortraitResolution: h.PortraitResolution, LowRes: h.LowRes,
		CropX: h.CropX, CropY: h.CropY, Crops: h.Crops, Info: h.Info, Edited: h.Edited, NeedsTier: h.NeedsTier, RemoteID: h.RemoteID,
	}
}

// heroesPayload is the JSON body of GET /api/heroes and the SSE "heroes" event.
func heroesPayload(list []draft.Hero) []byte {
	wires := make([]heroWire, len(list))
	for i := range list {
		wires[i] = toHeroWire(list[i])
	}
	b, _ := json.Marshal(struct {
		Heroes []heroWire `json:"heroes"`
	}{wires})
	return b
}

// seedLookup resolves a "/seed/…" request: exact path first, then a hero or
// spell name (the catalogue names hero files by game id, e.g. "1.jpg").
func seedLookup(web fs.FS, name string) ([]byte, bool) {
	if web == nil {
		return nil, false
	}
	if b, err := fs.ReadFile(web, SeedAssetPrefix+name); err == nil {
		return b, true
	}
	base := strings.ToLower(path.Base(name))
	stem := strings.TrimSuffix(base, path.Ext(base))
	for _, h := range seed.Heroes() {
		if stem != strings.ToLower(h.Name) {
			continue
		}
		ref := h.Portrait
		if ref == "" {
			ref = h.Avatar
		}
		if ref == "" {
			ref = h.Img
		}
		if b, err := fs.ReadFile(web, SeedAssetPrefix+strings.TrimPrefix(ref, "/seed/")); err == nil {
			return b, true
		}
	}
	for _, sp := range seed.Spells() {
		if stem != strings.ToLower(sp.Name) && stem != strings.ToLower(sp.ID) {
			continue
		}
		if b, err := fs.ReadFile(web, SeedAssetPrefix+strings.TrimPrefix(sp.Img, "/seed/")); err == nil {
			return b, true
		}
	}
	return nil, false
}

// serveSeedImage writes a bundled image with immutable caching.
func serveSeedImage(w http.ResponseWriter, r *http.Request, data []byte, name string) {
	w.Header().Set("Content-Type", contentTypeFor(name))
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(data))
}

package api

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/seed"
)

// Image kind mapping for the admin upload endpoints. Every image that enters
// the app (upload, URL download or hero sync) goes through the same
// optimizer with one of these kinds.
var (
	KindTeamLogo     = assets.KindTeamLogo
	KindPlayerPhoto  = assets.KindPlayerPhoto
	KindHeroAvatar   = assets.KindHeroAvatar
	KindHeroPortrait = assets.KindHeroPortrait
	KindSpellIcon    = assets.KindSpellIcon
)

// --- Hand-edit tracking -----------------------------------------------------

// heroEdits lists the fields an admin form changed, comparing before/after.
// Hero sync keeps these unless "overwrite my edits" is ticked.
func heroEdits(before, after draft.Hero, create bool) []string {
	edited := map[string]bool{}
	if create {
		for _, f := range []string{"name", "role", "tier", "crop", "img"} {
			edited[f] = true
		}
	} else {
		if !strings.EqualFold(strings.TrimSpace(before.Name), strings.TrimSpace(after.Name)) {
			edited["name"] = true
		}
		if before.Role != after.Role {
			edited["role"] = true
		}
		if before.Role2 != after.Role2 {
			edited["role2"] = true
		}
		if before.Tier != after.Tier && after.Tier != "" {
			edited["tier"] = true
		}
		if strings.Join(before.Lanes, ",") != strings.Join(after.Lanes, ",") {
			edited["lanes"] = true
		}
		if before.CropX != after.CropX || before.CropY != after.CropY {
			edited["crop"] = true
		}
		if before.Avatar != after.Avatar || before.Portrait != after.Portrait || before.Img != after.Img {
			edited["img"] = true
			edited["avatar"] = true
			edited["portrait"] = true
		}
	}
	out := make([]string, 0, len(edited))
	for _, f := range []string{"name", "role", "role2", "tier", "lanes", "crop", "img", "avatar", "portrait"} {
		if edited[f] {
			out = append(out, f)
		}
	}
	return out
}

// mergeEdited unions existing and new edit markers, keeping CANONICAL order.
func mergeEdited(existing, added []string) []string {
	set := map[string]bool{}
	for _, f := range existing {
		set[f] = true
	}
	for _, f := range added {
		set[f] = true
	}
	out := make([]string, 0, len(set))
	for _, f := range []string{"name", "role", "role2", "tier", "lanes", "crop", "img", "avatar", "portrait", "needsTier"} {
		if set[f] {
			out = append(out, f)
		}
	}
	return out
}

// seedPortraitRefs returns the bundled seed portrait references keyed by
// lowercase hero name. Bundled artwork already ships full art, so it is not
// treated as a legacy mirrored icon.
var seedPortraitRefs = func() map[string]string {
	out := map[string]string{}
	for _, h := range seed.Heroes() {
		if h.Portrait != "" {
			out[strings.ToLower(strings.TrimSpace(h.Name))] = h.Portrait
		}
	}
	return out
}()

func isSeedHeroPortrait(h *draft.Hero) bool {
	ref, ok := seedPortraitRefs[strings.ToLower(strings.TrimSpace(h.Name))]
	if !ok || h.Portrait == "" {
		return false
	}
	p := strings.TrimPrefix(h.Portrait, "/seed/")
	r := strings.TrimPrefix(ref, "/seed/")
	return strings.EqualFold(p, r)
}

// normalizeHeroImages migrates legacy single-image heroes and keeps the
// avatar/portrait variants consistent. Legacy heroes stored an icon in Img
// (and old builds mirrored it into Portrait): those become avatar-only with
// portrait empty + PortraitMissing=true so overlays know to fall back to the
// avatar with an "icon only" marker until Fetch portraits fills them in.
func normalizeHeroImages(h *draft.Hero) {
	h.Avatar = strings.TrimSpace(h.Avatar)
	h.Portrait = strings.TrimSpace(h.Portrait)
	h.Img = strings.TrimSpace(h.Img)
	if h.Avatar == "" {
		h.Avatar = h.Img
	}
	if h.Img == "" {
		h.Img = h.Avatar
	}
	if h.PortraitKind == "" {
		legacyMirror := h.Portrait != "" && (h.Portrait == h.Avatar || h.Portrait == h.Img)
		if legacyMirror && !isSeedHeroPortrait(h) {
			h.Portrait = ""
		} else if h.Portrait != "" {
			h.PortraitKind = draft.PortraitKindArt
		}
	}
	if h.Portrait == "" {
		h.PortraitMissing = true
		if h.PortraitKind == "" || h.PortraitKind == draft.PortraitKindArt {
			if h.Avatar != "" {
				h.PortraitKind = draft.PortraitKindIconFallback
			} else {
				h.PortraitKind = ""
			}
		}
	} else {
		h.PortraitMissing = false
	}
	// Migrate legacy single crop into per-usage crops.
	if h.Crops == nil {
		h.Crops = map[string]draft.Crop{}
	}
	if _, ok := h.Crops["loading"]; !ok {
		h.Crops["loading"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	if _, ok := h.Crops["pick"]; !ok {
		h.Crops["pick"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	if _, ok := h.Crops["ban"]; !ok {
		h.Crops["ban"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	if h.Avatar == "" && h.Portrait != "" {
		h.Avatar = h.Portrait
		h.Img = h.Avatar
	}
}

// --- asset statistics and optimize -----------------------------------------

// AssetStats returns the totals shown in Admin → Data & Backup. The walk is
// cached briefly: the admin polls it and the directory holds ~200 files.
func (s *Service) AssetStats() assets.Stats {
	statsMu.Lock()
	defer statsMu.Unlock()
	if time.Since(statsAt) < 5*time.Second {
		return statsCache
	}
	statsCache = s.assets.Stats()
	statsAt = time.Now()
	return statsCache
}

var (
	statsMu    sync.Mutex
	statsCache assets.Stats
	statsAt    time.Time
)

// EncoderName reports the active image encoder strategy for the admin UI.
func (s *Service) EncoderName() string { return assets.ActiveEncoderName() }

// OptimizeResult compares the asset library before and after a run.
type OptimizeResult struct {
	DryRun      bool    `json:"dryRun"`
	BeforeFiles int     `json:"beforeFiles"`
	BeforeBytes int64   `json:"beforeBytes"`
	AfterFiles  int     `json:"afterFiles"`
	AfterBytes  int64   `json:"afterBytes"`
	SavedBytes  int64   `json:"savedBytes"`
	SavedPct    float64 `json:"savedPct"`
	Removed     int     `json:"removed"`
	Changed     int     `json:"changed"`
	Encoder     string  `json:"encoder"`
}

// RefKinds builds the "which kind is this stored file?" resolver from the
// current state, hero catalog and spell catalog.
func (s *Service) RefKinds(st draft.State, heroes []draft.Hero, spells []draft.Spell) func(string) assets.Kind {
	refs := []assets.Ref{}
	stateCopy := st.Clone()
	refs = append(refs, assets.StateRefs(&stateCopy, nil)...)
	heroCopy := append([]draft.Hero(nil), heroes...)
	spellCopy := append([]draft.Spell(nil), spells...)
	refs = append(refs, assets.HeroRefs(heroCopy, nil)...)
	refs = append(refs, assets.SpellRefs(spellCopy, nil)...)
	return assets.KindForURL(refs)
}

// Optimize recompresses every stored asset and rewrites every reference
// (state, heroes, spells) in one mutation. Dry runs only report the numbers.
func (s *Service) Optimize(ctx context.Context, dryRun bool) (OptimizeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	s.catalogMu.RLock()
	heroes := append([]draft.Hero(nil), s.heroes...)
	spells := append([]draft.Spell(nil), s.spells...)
	s.catalogMu.RUnlock()
	kindOf := s.RefKinds(st, heroes, spells)

	var remap map[string]string
	var removed int
	var err error
	if dryRun {
		scratch := assets.New(s.assets.Dir(), 0)
		remap, _, removed, err = scratch.PreviewReoptimize(kindOf, s.assets)
	} else {
		remap, _, removed, err = s.assets.Reoptimize(kindOf)
	}
	_ = ctx
	if err != nil {
		return OptimizeResult{}, err
	}
	res := OptimizeResult{
		DryRun:      dryRun,
		BeforeFiles: s.assets.Stats().Files,
		BeforeBytes: s.assets.Stats().TotalBytes,
		Removed:     removed,
		Changed:     countChanges(remap),
		Encoder:     assets.ActiveEncoderName(),
	}
	if dryRun {
		res.AfterFiles = res.BeforeFiles
		res.AfterBytes = res.BeforeBytes - previewSavings(s.assets, remap)
	} else {
		// Rewrite every reference on copies, then commit as one mutation.
		assets.StateRefs(&st, remap)
		assets.HeroRefs(heroes, remap)
		assets.SpellRefs(spells, remap)
		if err := s.st.SaveHeroes(heroes); err != nil {
			return OptimizeResult{}, err
		}
		if err := s.st.SaveSpells(spells); err != nil {
			return OptimizeResult{}, err
		}
		s.catalogMu.Lock()
		s.heroes = heroes
		s.spells = spells
		s.catalogMu.Unlock()
		s.eng.ReplaceState(st)
		after := s.eng.Snapshot()
		s.commitStateLocked(after)
		s.broadcastCatalogLocked("heroes", after.Revision)
		s.broadcastCatalogLocked("spells", after.Revision)
		s.signal()
		stats := s.assets.Stats()
		res.AfterFiles = stats.Files
		res.AfterBytes = stats.TotalBytes
	}
	res.SavedBytes = res.BeforeBytes - res.AfterBytes
	if res.BeforeBytes > 0 {
		res.SavedPct = float64(res.SavedBytes) / float64(res.BeforeBytes) * 100
	}
	return res, nil
}

func countChanges(remap map[string]string) int {
	n := 0
	for k, v := range remap {
		if k != v {
			n++
		}
	}
	return n
}

// PreviewSavings estimates the bytes a remap would save.
func previewSavings(s *assets.Store, remap map[string]string) int64 {
	var saved int64
	seen := map[string]bool{}
	for old, neu := range remap {
		if old == neu || seen[neu] {
			continue
		}
		seen[neu] = true
		o, ok1 := s.Resolve(old)
		n, ok2 := s.Resolve(neu)
		if !ok1 || !ok2 {
			continue
		}
		var a, b int64
		if fi, err := statSize(o); err == nil {
			a = fi
		}
		if fi, err := statSize(n); err == nil {
			b = fi
		}
		if a > b {
			saved += a - b
		}
	}
	return saved
}

// storeImageBytes is the single entry point for uploaded images.
func (s *Service) storeImageBytes(b []byte, kind assets.Kind) (string, error) {
	return s.assets.SaveBytes(b, kind)
}

// storeImageURL downloads (HTTPS only, SSRF-checked) and stores an image.
func (s *Service) storeImageURL(ctx context.Context, rawURL string, kind assets.Kind) (string, error) {
	return s.assets.ImportURL(ctx, rawURL, kind)
}

// humanBytes formats byte counts for CLI output.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func withoutField(list []string, field string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != field {
			out = append(out, v)
		}
	}
	return out
}

// statSize returns the size of a stored file.
func statSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

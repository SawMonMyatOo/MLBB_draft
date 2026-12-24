package api

import (
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
)

// SeedAssetPrefix is the embedded folder that ships the bundled hero and
// spell artwork (web/site/seed). It is served read-only under /seed/ and is
// imported into DATA_DIR/assets on a fresh install, so the app has real hero
// portraits with no network access and no MLBB credentials.
const SeedAssetPrefix = "seed/"

// seedAssetPath maps a seed reference from heroes.json/spells.json ("heroes/
// Miya.png", "battle_spells/Flicker.png") to the embedded path.
func seedAssetPath(ref string) string {
	return SeedAssetPrefix + filepath.ToSlash(strings.TrimPrefix(ref, "/"))
}

// isSeedRef reports whether ref points into the bundled artwork. Both the
// catalogue form ("heroes/Miya.png") and the public form
// ("/seed/heroes/Miya.png") are seed references.
func isSeedRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "/assets/") || strings.HasPrefix(ref, "http") || strings.HasPrefix(ref, "data:") {
		return false
	}
	ref = strings.TrimPrefix(ref, "/")
	ref = strings.TrimPrefix(ref, SeedAssetPrefix)
	return strings.HasPrefix(ref, "heroes/") || strings.HasPrefix(ref, "battle_spells/") || strings.HasPrefix(ref, "players/")
}

// seedURLPath is the public URL of a seed reference ("/seed/heroes/Miya.png"),
// used when the artwork has not been imported into the asset store.
func seedURLPath(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "/") {
		return ref
	}
	return "/" + seedAssetPath(ref)
}

// hasSeedAssets reports whether the embedded site carries the bundled art.
func hasSeedAssets(web fs.FS) bool {
	if web == nil {
		return false
	}
	entries, err := fs.ReadDir(web, SeedAssetPrefix+"heroes")
	return err == nil && len(entries) > 0
}

// seedPlayerPhotos rewrites bundled player photo references through resolve.
func seedPlayerPhotos(st draft.State, resolve func(ref string, kind assets.Kind) string) draft.State {
	out := st.Clone()
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		team := &out.Blue
		if side == draft.SideRed {
			team = &out.Red
		}
		for i := range team.Players {
			if isSeedRef(team.Players[i].Img) {
				team.Players[i].Img = resolve(team.Players[i].Img, assets.KindPlayerPhoto)
			}
		}
	}
	return out
}

// seedBundledAssets imports the bundled artwork into the asset store. It
// returns the updated catalogs and the number of images stored; failures fall
// back to the served /seed/ path so nothing breaks offline.
func seedBundledAssets(web fs.FS, heroes []draft.Hero, spells []draft.Spell, pipe *assets.Store, log *slog.Logger) ([]draft.Hero, []draft.Spell, int) {
	heroCopy := make([]draft.Hero, len(heroes))
	copy(heroCopy, heroes)
	spellCopy := make([]draft.Spell, len(spells))
	copy(spellCopy, spells)
	if !hasSeedAssets(web) {
		// No embedded art: expose the seed references as /seed/... URLs so
		// they resolve to a stable path, then leave them alone.
		for i := range heroCopy {
			ref := heroCopy[i].Img
			if !isSeedRef(ref) {
				ref = heroCopy[i].Portrait
			}
			heroCopy[i].Avatar = draft.ImageURL(ref)
			heroCopy[i].Portrait = draft.ImageURL(ref)
			heroCopy[i].Img = heroCopy[i].Avatar
		}
		for i := range spellCopy {
			spellCopy[i].Img = draft.ImageURL(spellCopy[i].Img)
		}
		return heroCopy, spellCopy, 0
	}
	stored := 0
	resolve := func(ref string, kind assets.Kind) string {
		ref = strings.TrimSpace(ref)
		if ref == "" || strings.HasPrefix(ref, "/assets/") {
			return ref
		}
		lookup := strings.TrimPrefix(ref, "/")
		if !strings.HasPrefix(lookup, SeedAssetPrefix) {
			lookup = seedAssetPath(lookup)
		}
		data, err := fs.ReadFile(web, lookup)
		if err != nil {
			return seedURLPath(ref)
		}
		url, err := pipe.SaveBytes(data, kind)
		if err != nil {
			if log != nil {
				log.Warn("seed asset not imported", "ref", ref, "err", err)
			}
			return seedURLPath(ref)
		}
		stored++
		return url
	}
	for i := range heroCopy {
		h := &heroCopy[i]
		// The bundled files are already optimised (see web/site/seed), so the
		// import only stores them; both variants share the one file and CSS
		// downscales it for the grid/ban icons.
		ref := h.Portrait
		if !isSeedRef(ref) {
			ref = h.Avatar
		}
		if !isSeedRef(ref) {
			ref = h.Img
		}
		if !isSeedRef(ref) {
			continue
		}
		// Two real encodes: the portrait (640 px) for pick slots/loading and a
		// crisp 256 px avatar for the grid, ban slots and the lock dialog.
		h.Portrait = resolve(ref, assets.KindHeroPortrait)
		h.Avatar = resolve(ref, assets.KindHeroAvatar)
		h.Img = h.Avatar
	}
	for i := range spellCopy {
		if isSeedRef(spellCopy[i].Img) {
			spellCopy[i].Img = resolve(spellCopy[i].Img, assets.KindSpellIcon)
		}
	}
	return heroCopy, spellCopy, stored
}

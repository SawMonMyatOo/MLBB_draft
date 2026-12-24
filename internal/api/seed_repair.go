package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/seed"
)

// seedVersionPath records which build of the bundled artwork was imported.
const seedVersionPath = "seed-art.version"

// RepairBundledImages imports the bundled hero, spell and player artwork and
// rewrites the references. It runs on a fresh install and whenever the
// bundled files change (seed-art version stamp), and it restores heroes whose
// images point at files this build no longer ships.
func (s *Service) RepairBundledImages(web fs.FS) bool {
	if !hasSeedAssets(web) {
		return false
	}
	version := seedArtVersion(web)
	stamp := filepath.Join(s.st.Dir(), seedVersionPath)
	// The stamp is written once a build's artwork is installed: from then on
	// only missing images are repaired, so operator uploads always survive.
	firstRun := true
	if b, err := os.ReadFile(stamp); err == nil && string(b) == version {
		firstRun = false
	}
	stored, changed, stateChanged := 0, false, false
	resolve := func(ref string, kind assets.Kind) (string, bool) {
		ref = seedRefOf(ref)
		if !isSeedRef(ref) {
			return draft.ImageURL(ref), false
		}
		data, err := fs.ReadFile(web, seedPathOf(ref))
		if err != nil {
			return "", false
		}
		url, err := s.assets.SaveBytes(data, kind)
		if err != nil {
			s.log.Warn("bundled image not imported", "ref", ref, "err", err)
			return "", false
		}
		stored++
		return url, true
	}
	s.catalogMu.Lock()
	heroes := append([]draft.Hero(nil), s.heroes...)
	for i := range heroes {
		h := &heroes[i]
		ref := seedImageRefFor(web, *h)
		if ref == "" {
			continue
		}
		//
		// Only restore what is missing or still a bundled reference; an image
		// the operator uploaded is never touched. Image provenance is resolved
		// through the data directory (not the LRU/mocked store), so this check
		// is stable across restarts.
		//
		hasImage := imageStored(s.st.Dir(), h.Avatar) && (h.Portrait == "" || imageStored(s.st.Dir(), h.Portrait))
		if hasImage && !isSeedRef(seedRefOf(h.Avatar)) {
			continue
		}
		portrait, ok := resolve(ref, assets.KindHeroPortrait)
		if !ok {
			continue
		}
		avatar, okAvatar := resolve(ref, assets.KindHeroAvatar)
		if !okAvatar {
			avatar = portrait
		}
		h.Portrait = portrait
		h.Avatar = avatar
		h.Img = avatar
		changed = true
	}
	spells := append([]draft.Spell(nil), s.spells...)
	for i := range spells {
		if !isSeedRef(seedRefOf(spells[i].Img)) {
			continue
		}
		if url, ok := resolve(spells[i].Img, assets.KindSpellIcon); ok {
			spells[i].Img = url
			changed = true
		}
	}
	if changed {
		s.heroes, s.spells = heroes, spells
	}
	s.catalogMu.Unlock()

	s.mu.Lock()
	st := s.eng.State()
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		team := &st.Blue
		if side == draft.SideRed {
			team = &st.Red
		}
		for i := range team.Players {
			if !isSeedRef(seedRefOf(team.Players[i].Img)) {
				continue
			}
			if url, ok := resolve(team.Players[i].Img, assets.KindPlayerPhoto); ok {
				team.Players[i].Img = url
				stateChanged = true
			}
		}
	}
	if stateChanged {
		s.eng.ReplaceState(st)
	}
	s.mu.Unlock()

	if changed {
		if err := s.st.SaveHeroes(heroes); err != nil {
			s.log.Error("persist repaired heroes", "err", err)
		}
		if err := s.st.SaveSpells(spells); err != nil {
			s.log.Error("persist repaired spells", "err", err)
		}
	}
	if stateChanged {
		s.mu.Lock()
		after := s.eng.Snapshot()
		s.commitStateLocked(after)
		s.mu.Unlock()
	}
	if stored > 0 || stateChanged {
		s.log.Info("bundled artwork imported", "images", stored, "firstRun", firstRun)
		s.broadcastCatalogLocked("heroes", s.Revision())
		s.broadcastCatalogLocked("spells", s.Revision())
		s.signal()
	}
	if err := os.WriteFile(stamp, []byte(version), 0o644); err != nil {
		s.log.Warn("write seed-art version", "err", err)
	}
	return stored > 0
}

// ImportBundledAssets is called from NewService once the engine exists; it is
// the bundled-artwork pass described above.
func (s *Service) ImportBundledAssets(ctx context.Context, web fs.FS) bool {
	return s.RepairBundledImages(web)
}

// seedArtVersion hashes the bundled artwork names and sizes: a new release
// with re-generated images triggers a repair pass automatically.
func seedArtVersion(web fs.FS) string {
	if web == nil {
		return ""
	}
	h := sha256.New()
	for _, dir := range []string{"heroes", "battle_spells", "players"} {
		entries, err := fs.ReadDir(web, SeedAssetPrefix+dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			h.Write([]byte(dir + "/" + e.Name() + ":" + strconv.FormatInt(info.Size(), 10) + ";"))
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// seedRefOf maps the public seed URL back to the catalogue reference.
func seedRefOf(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "/seed/")
}

// imageStored reports whether an image reference resolves to a file in the
// data directory (assets, bundled /seed/ art or an http URL).
func imageStored(dir, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	if strings.HasPrefix(ref, "/assets/") {
		if _, ok := assets.URLToRel(ref); !ok {
			return false
		}
		abs := filepath.Join(dir, "assets", filepath.FromSlash(strings.TrimPrefix(ref, "/assets/")))
		_, err := os.Stat(abs)
		return err == nil
	}
	return true
}

// assetMissing reports whether an /assets/ reference does not point at a
// stored file.
func assetMissing(pipe *assets.Store, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	if !strings.HasPrefix(ref, "/assets/") {
		return false
	}
	_, ok := pipe.Resolve(ref)
	return !ok
}

// seedPathOf maps a catalogue reference to its embedded path.
func seedPathOf(ref string) string {
	ref = seedRefOf(ref)
	lookup := strings.TrimPrefix(ref, "/")
	if strings.HasPrefix(lookup, SeedAssetPrefix) {
		return lookup
	}
	return seedAssetPath(lookup)
}

// seedImageRefFor picks the bundled art for a hero: a stored seed path that
// still exists, otherwise the art bundled for that hero name.
func seedImageRefFor(web fs.FS, h draft.Hero) string {
	for _, candidate := range []string{h.Portrait, h.Avatar, h.Img} {
		ref := seedRefOf(candidate)
		if !isSeedRef(ref) {
			continue
		}
		if _, err := fs.Stat(web, seedPathOf(ref)); err == nil {
			return ref
		}
	}
	for _, sh := range seed.Heroes() {
		if !strings.EqualFold(sh.Name, h.Name) {
			continue
		}
		ref := sh.Portrait
		if ref == "" {
			ref = sh.Avatar
		}
		if ref == "" {
			ref = sh.Img
		}
		return seedRefOf(ref)
	}
	return ""
}

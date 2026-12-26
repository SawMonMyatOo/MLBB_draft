package assets

import (
	"os"
	"strings"

	"mlbb-draft/internal/draft"
)

// StateRefs rewrites every image reference in a state and returns the list of
// (url, kind) pairs found before rewriting. Pure function: the caller decides
// whether to persist.
func StateRefs(st *draft.State, remap map[string]string) []Ref {
	refs := []Ref{}
	rewrite := func(s *string, kind Kind) {
		if s == nil || *s == "" {
			return
		}
		refs = append(refs, Ref{URL: *s, Kind: kind})
		if v, ok := remap[*s]; ok && v != "" {
			*s = v
		}
	}
	logo := func(s *string) { rewrite(s, KindTeamLogo) }
	logo(&st.Blue.Logo)
	logo(&st.Red.Logo)
	for i := range st.Blue.Players {
		rewrite(&st.Blue.Players[i].Img, KindPlayerPhoto)
		rewrite(&st.Blue.Players[i].HeadImg, KindPlayerHead)
	}
	for i := range st.Red.Players {
		rewrite(&st.Red.Players[i].Img, KindPlayerPhoto)
		rewrite(&st.Red.Players[i].HeadImg, KindPlayerHead)
	}
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		for i := range st.Draft.Picks[side] {
			// Pick locks carry no image, but keep the loop shape explicit.
			_ = i
		}
	}
	return refs
}

// HeroRefs lists and rewrites hero images. The portrait and avatar share the
// same stored file when the source only provided one image, which is why the
// optimizer treats portrait as the primary kind.
func HeroRefs(heroes []draft.Hero, remap map[string]string) []Ref {
	refs := []Ref{}
	for i := range heroes {
		h := &heroes[i]
		for _, f := range []struct {
			val  *string
			kind Kind
		}{{&h.Avatar, KindHeroAvatar}, {&h.Portrait, KindHeroPortrait}, {&h.Img, KindHeroAvatar}} {
			if f.val == nil || *f.val == "" {
				continue
			}
			refs = append(refs, Ref{URL: *f.val, Kind: f.kind})
			if v, ok := remap[*f.val]; ok && v != "" {
				*f.val = v
			}
		}
	}
	return refs
}

// SpellRefs lists and rewrites spell icons.
func SpellRefs(spells []draft.Spell, remap map[string]string) []Ref {
	refs := []Ref{}
	for i := range spells {
		if spells[i].Img == "" {
			continue
		}
		refs = append(refs, Ref{URL: spells[i].Img, Kind: KindSpellIcon})
		if v, ok := remap[spells[i].Img]; ok && v != "" {
			spells[i].Img = v
		}
	}
	return refs
}

// Ref is one image URL discovered in the data plus the kind it belongs to.
type Ref struct {
	URL  string
	Kind Kind
}

// KindForURL picks the kind for a stored file from every reference found.
// A file referenced by both a portrait and an avatar is treated as a
// portrait (the larger limit keeps the icon sharp on big screens).
func KindForURL(refs []Ref) func(string) Kind {
	best := map[string]Kind{}
	rank := map[Kind]int{KindSpellIcon: 1, KindHeroAvatar: 2, KindTeamLogo: 3, KindPlayerPhoto: 4, KindHeroPortrait: 5, KindPlayerHead: 6}
	for _, r := range refs {
		if !strings.HasPrefix(r.URL, "/assets/") {
			continue
		}
		if cur, ok := best[r.URL]; !ok || rank[r.Kind] > rank[cur] {
			best[r.URL] = r.Kind
		}
	}
	return func(url string) Kind {
		if k, ok := best[url]; ok {
			return k
		}
		return KindHeroPortrait
	}
}

// statSize returns the file size of a stored path.
func statSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

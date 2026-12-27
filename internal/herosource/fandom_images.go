package herosource

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// DefaultFandomBaseURL is the public Mobile Legends wiki. Hero images are
// fetched from this wiki only.
const DefaultFandomBaseURL = "https://mobile-legends.fandom.com"

// fandomPortraitFileRE matches the wiki's canonical hero portrait files:
// Hero<number>-portrait.png (for example Hero011-portrait.png for Miya).
// Skin splash art, icons, merged screenshots and the generic Hero000
// placeholder are deliberately not accepted.
var fandomPortraitFileRE = regexp.MustCompile(`(?i)^(?:file:)?hero(\d+)-portrait\.png$`)

// FandomPortraitFile reports whether a wiki file title is a canonical,
// pure hero-art portrait (HeroNNN-portrait.png, excluding the Hero000
// placeholder used by pages that have no portrait yet).
func FandomPortraitFile(title string) bool {
	t := strings.TrimSpace(title)
	// Some API responses return underscores instead of spaces.
	t = strings.ReplaceAll(t, "_", " ")
	m := fandomPortraitFileRE.FindStringSubmatch(t)
	if m == nil {
		return false
	}
	return strings.Trim(m[1], "0") != ""
}

func fandomTitlesURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultFandomBaseURL
	}
	return base
}

// FandomPortrait returns the single canonical portrait image of a hero from
// the wiki's page image (pageimages original). The returned URL is the only
// candidate the caller should download: no generic file search, no skin
// variants, no official CDN and no second fallback image.
func FandomPortrait(ctx context.Context, baseURL, name string, get func(ctx context.Context, rawURL string) ([]byte, error)) (string, bool) {
	name = strings.TrimSpace(name)
	if get == nil || name == "" {
		return "", false
	}
	m := FandomPortraitMap(ctx, baseURL, []string{name}, get)
	u, ok := m[name]
	return u, ok
}

// FandomPortraitMap resolves canonical portraits for several hero names.
// Names that have no HeroNNN-portrait.png on their wiki page (or whose page
// image is the Hero000 placeholder) are omitted from the result.
func FandomPortraitMap(ctx context.Context, baseURL string, names []string, get func(ctx context.Context, rawURL string) ([]byte, error)) map[string]string {
	out := map[string]string{}
	if get == nil {
		return out
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, name)
	}
	base := fandomTitlesURL(baseURL)
	const batchSize = 40
	for start := 0; start < len(clean); start += batchSize {
		end := start + batchSize
		if end > len(clean) {
			end = len(clean)
		}
		batch := clean[start:end]
		q := url.Values{}
		q.Set("action", "query")
		q.Set("prop", "pageimages")
		q.Set("piprop", "original|name")
		q.Set("redirects", "1")
		q.Set("titles", strings.Join(batch, "|"))
		q.Set("format", "json")
		q.Set("formatversion", "2")
		raw, err := get(ctx, base+"/api.php?"+q.Encode())
		if err != nil {
			continue
		}
		var env struct {
			Query struct {
				Normalized []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"normalized"`
				Redirects []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"redirects"`
				Pages []struct {
					Title     string `json:"title"`
					PageImage string `json:"pageimage"`
					Original  *struct {
						Source string `json:"source"`
					} `json:"original"`
				} `json:"pages"`
			} `json:"query"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		alias := map[string]string{}
		for _, n := range env.Query.Normalized {
			alias[n.From] = n.To
		}
		for _, r := range env.Query.Redirects {
			alias[r.From] = r.To
		}
		resolve := func(title string) string {
			cur := title
			for i := 0; i < 6; i++ {
				next, ok := alias[cur]
				if !ok || next == cur {
					break
				}
				cur = next
			}
			return cur
		}
		pages := map[string]struct {
			pageImage string
			source    string
		}{}
		for _, p := range env.Query.Pages {
			img := ""
			if p.Original != nil {
				img = NormalizeImageURL(p.Original.Source)
			}
			pages[p.Title] = struct {
				pageImage string
				source    string
			}{p.PageImage, img}
		}
		for _, name := range batch {
			p, ok := pages[resolve(name)]
			if !ok || p.source == "" || !FandomPortraitFile(p.pageImage) {
				continue
			}
			out[name] = p.source
		}
	}
	return out
}

// EnrichDiffWithFandomImages replaces every remote image URL in the diff's
// New/Updated rows with Fandom-only URLs: the canonical portrait for the hero
// and the Fandom hero-list icon for the avatar. Rows without a canonical
// portrait get an empty PortraitURL so no other source (official CDN, old
// icon fallback or generic search hit) can be downloaded. The hero's metadata
// source is left untouched.
func EnrichDiffWithFandomImages(ctx context.Context, baseURL string, diff *Diff, get func(ctx context.Context, rawURL string) ([]byte, error)) []string {
	return EnrichDiffWithFandomImagesOnly(ctx, baseURL, diff, nil, get)
}

// EnrichDiffWithFandomImagesOnly is EnrichDiffWithFandomImages restricted to
// rows whose remote ID is in only (nil selects every New/Updated row).
func EnrichDiffWithFandomImagesOnly(ctx context.Context, baseURL string, diff *Diff, only map[string]bool, get func(ctx context.Context, rawURL string) ([]byte, error)) []string {
	if diff == nil || get == nil {
		return nil
	}
	selected := func(remote *RemoteHero) bool {
		if remote == nil {
			return false
		}
		return only == nil || only[remote.ID]
	}
	names := []string{}
	seen := map[string]bool{}
	add := func(name string) {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		names = append(names, strings.TrimSpace(name))
	}
	for i := range diff.New {
		if selected(diff.New[i].Remote) {
			add(diff.New[i].Remote.Name)
		}
	}
	for i := range diff.Updated {
		if selected(diff.Updated[i].Remote) {
			add(diff.Updated[i].Remote.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	var warnings []string
	base := fandomTitlesURL(baseURL)
	avatars := map[string]string{}
	// The Fandom hero table carries the wiki's square hero icons. It is used
	// for avatars only; portraits always come from the page's portrait file.
	src := NewFandom(Options{BaseURL: base}, get)
	if list, err := src.List(ctx); err == nil {
		for _, h := range list {
			key := strings.ToLower(strings.TrimSpace(h.Name))
			if key != "" && h.AvatarURL != "" {
				avatars[key] = NormalizeImageURL(h.AvatarURL)
			}
		}
	} else {
		warnings = append(warnings, "fandom hero icons unavailable: "+err.Error())
	}
	portraits := FandomPortraitMap(ctx, base, names, get)
	for i := range diff.New {
		if selected(diff.New[i].Remote) {
			enrichFandomImages(diff.New[i].Remote, avatars, portraits)
		}
	}
	for i := range diff.Updated {
		if selected(diff.Updated[i].Remote) {
			enrichFandomImages(diff.Updated[i].Remote, avatars, portraits)
		}
	}
	for _, name := range names {
		if portraits[name] == "" && len(warnings) < 50 {
			warnings = append(warnings, "hero "+name+": no canonical Fandom portrait (HeroNNN-portrait.png) found")
		}
	}
	return warnings
}

func enrichFandomImages(remote *RemoteHero, avatars, portraits map[string]string) {
	if remote == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(remote.Name))
	remote.AvatarURL = avatars[key]
	remote.PortraitURL = portraits[strings.TrimSpace(remote.Name)]
}

package herosource

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

// fandomPortraitExclude lists file-name fragments that are never full art.
var fandomPortraitExclude = []string{
	"icon", "avatar", "head", "smallmap", "mini", "skill", "emblem",
	"spell", "logo", "badge", "fragment", "sprite", "ui", "button",
	"voice", "audio", "sound", "map", "item",
}

// FandomPortraitCandidates searches the wiki's File namespace for images that
// match the hero name and returns likely portrait art URLs in heuristic
// order. The caller still classifies each download with assets.ClassifyImage
// so icons/avatars that slip through are rejected.
func FandomPortraitCandidates(ctx context.Context, baseURL, name string, get func(ctx context.Context, rawURL string) ([]byte, error)) []string {
	name = strings.TrimSpace(name)
	if get == nil || name == "" {
		return nil
	}
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://mobile-legends.fandom.com"
	}
	q := url.Values{}
	q.Set("action", "query")
	q.Set("generator", "search")
	q.Set("gsrsearch", name)
	q.Set("gsrnamespace", "6")
	q.Set("gsrlimit", "20")
	q.Set("prop", "imageinfo")
	q.Set("iiprop", "url")
	q.Set("format", "json")
	q.Set("formatversion", "2")
	raw, err := get(ctx, base+"/api.php?"+q.Encode())
	if err != nil {
		return nil
	}
	var env struct {
		Query struct {
			Pages []struct {
				Title     string `json:"title"`
				ImageInfo []struct {
					URL string `json:"url"`
				} `json:"imageinfo"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	heroKey := strings.ToLower(strings.ReplaceAll(name, " ", ""))
	type cand struct {
		url   string
		score int
		order int
	}
	var cands []cand
	seen := map[string]bool{}
	for i, p := range env.Query.Pages {
		if len(p.ImageInfo) == 0 {
			continue
		}
		title := strings.TrimSpace(p.Title)
		lower := strings.ToLower(title)
		lower = strings.TrimPrefix(lower, "file:")
		if !strings.HasSuffix(lower, ".png") && !strings.HasSuffix(lower, ".jpg") &&
			!strings.HasSuffix(lower, ".jpeg") && !strings.HasSuffix(lower, ".webp") {
			continue
		}
		fileKey := strings.ToLower(strings.ReplaceAll(strings.TrimSuffix(lower, ".png"), " ", ""))
		if !strings.Contains(fileKey, heroKey) && !strings.Contains(lower, heroKey) {
			// Reject search hits for other heroes/champions.
			continue
		}
		excluded := false
		for _, bad := range fandomPortraitExclude {
			if strings.Contains(lower, bad) {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		score := 0
		for frag, pts := range map[string]int{
			"portrait": 60, "splash": 55, "painting": 55, "poster": 45,
			"full": 35, "art": 30, "render": 25, "model": 20,
			"wallpaper": 20, "default": 10, "skin": 5,
		} {
			if strings.Contains(lower, frag) {
				score += pts
			}
		}
		// Prefer a file named exactly after the hero over skin variants.
		if strings.HasPrefix(fileKey, heroKey) {
			score += 10
		}
		u := NormalizeImageURL(p.ImageInfo[0].URL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		cands = append(cands, cand{url: u, score: score, order: i})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].order < cands[j].order
	})
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.url)
	}
	return out
}

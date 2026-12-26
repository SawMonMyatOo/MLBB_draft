package herosource

import (
	"os"
	"regexp"
	"sort"
	"strings"
)

var (
	resizeSuffixRE = regexp.MustCompile(`(?i)([_\-.@])\d{1,4}x\d{1,4}(\.[a-z]{3,4}(?:$|\?))`)
	ossProcessRE   = regexp.MustCompile(`(?i)([?&])x-oss-process=[^&]*&?`)
	scaleDownRE    = regexp.MustCompile(`(?i)/scale-to-width-down/\d+`)
)

// PortraitFieldsEnv returns the operator-configured portrait field names from
// MLBB_PORTRAIT_FIELDS (comma separated), in priority order.
func PortraitFieldsEnv() []string {
	raw := strings.TrimSpace(os.Getenv("MLBB_PORTRAIT_FIELDS"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// NormalizeImageURL upgrades protocol-relative and plain-HTTP URLs to HTTPS
// and strips tiny resize suffixes so the largest source art is fetched.
func NormalizeImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	} else if strings.HasPrefix(raw, "http://") {
		raw = "https://" + strings.TrimPrefix(raw, "http://")
	}
	// Only rewrite absolute image URLs; local paths (tests, /seed) stay as is.
	if strings.HasPrefix(raw, "https://") {
		raw = resizeSuffixRE.ReplaceAllString(raw, "$2")
		raw = scaleDownRE.ReplaceAllString(raw, "")
		raw = ossProcessRE.ReplaceAllString(raw, "$1")
		raw = strings.TrimRight(raw, "?&")
	}
	return raw
}

func imageFieldScore(name string) (score int, avatarOnly bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.NewReplacer("_", "-", " ", "-").Replace(n)
	avatarOnly = false
	for _, k := range []string{"smallmap", "small-map", "head", "icon", "avatar", "small-icon", "thumb-icon"} {
		if n == k || strings.HasSuffix(n, "-"+k) || strings.HasPrefix(n, k+"-") {
			// "big-head" is portrait art, plain head is avatar.
			if k == "head" && strings.Contains(n, "big") {
				continue
			}
			avatarOnly = true
		}
	}
	if avatarOnly {
		return 0, true
	}
	for i, k := range []string{"painting", "portrait", "splash"} {
		if strings.Contains(n, k) {
			return 110 - i*5, false
		}
	}
	for _, k := range []string{"big-head", "bighead"} {
		if strings.Contains(n, k) {
			return 90, false
		}
	}
	if strings.Contains(n, "poster") {
		return 85, false
	}
	for _, k := range []string{"card-art", "cardart"} {
		if strings.Contains(n, k) {
			return 80, false
		}
	}
	for _, k := range []string{"cover", "large-map", "largemap", "bigmap", "big-map", "wallpaper", "full-art", "fullart", "art"} {
		if strings.Contains(n, k) {
			return 70, false
		}
	}
	for _, k := range []string{"image", "img", "pic", "photo"} {
		if strings.Contains(n, k) {
			return 40, false
		}
	}
	return 10, false
}

// RankImageFields orders source field names for portrait selection. Explicit
// MLBB_PORTRAIT_FIELDS entries come first, then recognised art fields
// (painting/portrait/splash/big-head/poster/card-art/...), while smallmap,
// head, icon and avatar fields are treated as avatar-only and never returned.
func RankImageFields(fields []string) []string {
	env := PortraitFieldsEnv()
	envRank := map[string]int{}
	for i, f := range env {
		envRank[strings.ToLower(strings.TrimSpace(f))] = i
	}
	type item struct {
		name  string
		score int
		order int
	}
	var items []item
	seen := map[string]bool{}
	for i, raw := range fields {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		key := strings.ToLower(f)
		if seen[key] {
			continue
		}
		seen[key] = true
		if r, ok := envRank[key]; ok {
			items = append(items, item{f, 1000 - r, i})
			continue
		}
		score, avatarOnly := imageFieldScore(f)
		if avatarOnly {
			continue
		}
		items = append(items, item{f, score, i})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].order < items[j].order
	})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.name)
	}
	return out
}

// rankImageFields is the package-internal alias for RankImageFields.
func rankImageFields(fields []string) []string { return RankImageFields(fields) }

// Avatar-only fields are those excluded from portrait ranking.
func IsAvatarOnlyField(name string) bool {
	_, a := imageFieldScore(name)
	return a
}

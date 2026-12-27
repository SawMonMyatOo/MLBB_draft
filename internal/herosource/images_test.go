package herosource

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestRankImageFieldsPrefersArtAndExcludesAvatarOnly(t *testing.T) {
	fields := []string{
		"smallmap", "head", "head_icon", "avatar", "small_icon", "icon",
		"img", "image_url", "cover", "big-head", "painting", "splash", "portrait",
		"poster", "card_art", "card-art", "unknown_extra",
	}
	got := RankImageFields(fields)
	wantPrefix := []string{"painting", "portrait", "splash", "big-head", "poster", "card_art", "card-art"}
	if len(got) < len(wantPrefix) {
		t.Fatalf("ranked = %v", got)
	}
	// The top 7 art fields come first (stable order among equal scores).
	for i, w := range wantPrefix {
		if got[i] != w {
			t.Fatalf("ranked[%d] = %q, want %q (all=%v)", i, got[i], w, got)
		}
	}
	// cover and generic image fields come next, then unknown fields.
	pos := map[string]int{}
	for i, f := range got {
		pos[f] = i
	}
	if pos["cover"] >= pos["img"] || pos["img"] >= pos["unknown_extra"] {
		t.Fatalf("generic ordering wrong: %v", got)
	}
	for _, bad := range []string{"smallmap", "head", "head_icon", "avatar", "small_icon", "icon"} {
		if _, ok := pos[bad]; ok {
			t.Errorf("avatar-only field %q was ranked: %v", bad, got)
		}
		if !IsAvatarOnlyField(bad) {
			t.Errorf("IsAvatarOnlyField(%q) = false", bad)
		}
	}
	// big-head is art, not avatar-only.
	if IsAvatarOnlyField("big-head") {
		t.Error("big-head classified avatar-only")
	}
	// Dedupe and trim.
	got = RankImageFields([]string{" portrait ", "portrait", "", "splash"})
	if len(got) != 2 || got[0] != "portrait" || got[1] != "splash" {
		t.Fatalf("dedupe = %v", got)
	}
}

func TestRankImageFieldsEnvOverride(t *testing.T) {
	t.Setenv("MLBB_PORTRAIT_FIELDS", "my_custom_art, painting")
	got := RankImageFields([]string{"splash", "painting", "my_custom_art", "portrait"})
	if len(got) != 4 || got[0] != "my_custom_art" || got[1] != "painting" {
		t.Fatalf("env override ranking = %v", got)
	}
	// Env fields are explicit even if they look avatar-only.
	t.Setenv("MLBB_PORTRAIT_FIELDS", "head")
	got = RankImageFields([]string{"splash", "head"})
	if len(got) != 2 || got[0] != "head" {
		t.Fatalf("explicit env avatar-like field = %v", got)
	}
	// Empty env falls back to heuristics.
	t.Setenv("MLBB_PORTRAIT_FIELDS", " ")
	if PortraitFieldsEnv() != nil {
		t.Fatal("empty env should return nil")
	}
}

func TestNormalizeImageURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"//cdn.example.com/a/b.jpg", "https://cdn.example.com/a/b.jpg"},
		{"http://cdn.example.com/a/b.jpg", "https://cdn.example.com/a/b.jpg"},
		{"https://cdn.example.com/a/b_240x320.png", "https://cdn.example.com/a/b.png"},
		{"https://cdn.example.com/a/b.200x300.jpg?x=1", "https://cdn.example.com/a/b.jpg?x=1"},
		{"https://cdn.example.com/a/b.jpg?x-oss-process=image/resize,w_100", "https://cdn.example.com/a/b.jpg"},
		{"https://cdn.example.com/a/b.jpg?w=100&x-oss-process=image/resize,w_100", "https://cdn.example.com/a/b.jpg?w=100"},
		{"https://static.wikia.nocookie.net/x/scale-to-width-down/50?cb=1", "https://static.wikia.nocookie.net/x?cb=1"},
		{"https://cdn.example.com/a/full@2x.png", "https://cdn.example.com/a/full@2x.png"},
		{"  https://cdn.example.com/a/big_portrait.jpg  ", "https://cdn.example.com/a/big_portrait.jpg"},
		{"/seed/heroes/1.png", "/seed/heroes/1.png"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeImageURL(tc.in); got != tc.want {
			t.Errorf("NormalizeImageURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFandomPortraitFileAcceptsOnlyCanonicalPortraits(t *testing.T) {
	good := []string{
		"Hero011-portrait.png",
		"File:Hero011-portrait.png",
		"file:hero181-portrait.png",
		"File:Hero1001-portrait.png",
	}
	for _, title := range good {
		if !FandomPortraitFile(title) {
			t.Errorf("FandomPortraitFile(%q) = false, want true", title)
		}
	}
	bad := []string{
		"Hero000-portrait.png", // generic placeholder, not a real hero
		"File:Hero000-portrait.png",
		"Hero011-icon.png",
		"Hero011-displaymodel.png",
		"Miya (Moonlight Archer).jpg",
		"Miya splash art.png",
		"Hero011-portrait.jpg",
		"Hero011-portrait.png/revision/latest",
		"",
	}
	for _, title := range bad {
		if FandomPortraitFile(title) {
			t.Errorf("FandomPortraitFile(%q) = true, want false", title)
		}
	}
}

func TestFandomPortraitUsesPageImageOnlyOneResult(t *testing.T) {
	var gotURL string
	get := func(ctx context.Context, rawURL string) ([]byte, error) {
		gotURL = rawURL
		env := map[string]any{
			"query": map[string]any{
				"pages": []map[string]any{
					{
						"title":     "Miya",
						"pageimage": "Hero011-portrait.png",
						"original": map[string]any{
							"source": "http://static.wikia.nocookie.net/mobile-legends/images/8/89/Hero011-portrait.png/revision/latest/scale-to-width-down/240?cb=20250407160822",
						},
					},
				},
			},
		}
		return json.Marshal(env)
	}
	got, ok := FandomPortrait(context.Background(), "https://wiki.example", "Miya", get)
	if !ok {
		t.Fatal("Miya portrait not found")
	}
	// Exactly one URL, upgraded to HTTPS and with the wiki thumbnail suffix
	// stripped so the original portrait is downloaded.
	want := "https://static.wikia.nocookie.net/mobile-legends/images/8/89/Hero011-portrait.png/revision/latest?cb=20250407160822"
	if got != want {
		t.Fatalf("portrait = %q, want %q", got, want)
	}
	u, err := url.Parse(gotURL)
	if err != nil {
		t.Fatalf("query URL: %v", err)
	}
	q := u.Query()
	if q.Get("action") != "query" || q.Get("prop") != "pageimages" || q.Get("piprop") != "original|name" {
		t.Fatalf("fandom query = %q", gotURL)
	}
	if q.Get("generator") != "" || q.Get("gsrsearch") != "" {
		t.Fatalf("portrait lookup must not use generic file search: %q", gotURL)
	}
	if q.Get("titles") != "Miya" || q.Get("redirects") != "1" {
		t.Fatalf("fandom title query = %q", gotURL)
	}
}

func TestFandomPortraitRejectsPlaceholderAndWrongPageImage(t *testing.T) {
	cases := []struct {
		name      string
		pageimage string
		title     string
	}{
		{"Noctis", "Hero000-portrait.png", "File:Hero000-portrait.png"},
		{"Miya", "Hero011-icon.png", "File:Hero011-icon.png"},
		{"Miya", "Miya (Moonlight Archer).jpg", "File:Miya (Moonlight Archer).jpg"},
		{"Miya", "", "File:Miya.png"},
	}
	for _, tc := range cases {
		env := map[string]any{
			"query": map[string]any{
				"pages": []map[string]any{{
					"title":     tc.name,
					"pageimage": tc.pageimage,
					"original":  map[string]any{"source": "https://static.wikia.nocookie.net/mobile-legends/images/x/" + tc.title},
				}},
			},
		}
		raw, _ := json.Marshal(env)
		got, ok := FandomPortrait(context.Background(), "https://wiki.example", tc.name, func(context.Context, string) ([]byte, error) {
			return raw, nil
		})
		if ok || got != "" {
			t.Errorf("%s pageimage=%q: got %q ok=%v, want no portrait", tc.name, tc.pageimage, got, ok)
		}
	}
}

func TestEnrichDiffWithFandomImagesReplacesEveryRemoteImage(t *testing.T) {
	rendered := fixture(t, "fandom_rendered_table.json")
	var sawOfficial bool
	get := func(ctx context.Context, rawURL string) ([]byte, error) {
		if strings.Contains(rawURL, "static.official.example") {
			sawOfficial = true
			return nil, context.Canceled
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			return nil, err
		}
		q := u.Query()
		if q.Get("prop") == "pageimages" {
			env := map[string]any{}
			if strings.Contains(q.Get("titles"), "Miya") {
				env["query"] = map[string]any{
					"pages": []map[string]any{{
						"title":     "Miya",
						"pageimage": "Hero011-portrait.png",
						"original":  map[string]any{"source": "https://static.wiki.example/Hero011-portrait.png/revision/latest?cb=1"},
					}},
				}
			} else {
				env["query"] = map[string]any{
					"pages": []map[string]any{{
						"title":     "Noctis",
						"pageimage": "Hero000-portrait.png",
						"original":  map[string]any{"source": "https://static.wiki.example/Hero000-portrait.png"},
					}},
				}
			}
			return json.Marshal(env)
		}
		if strings.Contains(rawURL, "action=parse") {
			return rendered, nil
		}
		return nil, context.DeadlineExceeded
	}
	miya := &RemoteHero{
		Source: KindOfficial, ID: "official:11", Name: "Miya",
		AvatarURL: "https://static.official.example/smallmap.png", PortraitURL: "https://static.official.example/splash.png",
	}
	noctis := &RemoteHero{
		Source: KindOfficial, ID: "official:135", Name: "Noctis",
		AvatarURL: "https://static.official.example/noctis-icon.png", PortraitURL: "https://static.official.example/noctis-splash.png",
	}
	diff := &Diff{New: []DiffRow{{Remote: miya}}, Updated: []DiffRow{{Remote: noctis}}}
	warnings := EnrichDiffWithFandomImages(context.Background(), "https://wiki.example", diff, get)
	if sawOfficial {
		t.Fatal("enrichment tried to read an official image URL")
	}
	if miya.PortraitURL != "https://static.wiki.example/Hero011-portrait.png/revision/latest?cb=1" {
		t.Fatalf("Miya portrait URL = %q", miya.PortraitURL)
	}
	if !strings.Contains(miya.AvatarURL, "Hero011-icon.png") || strings.Contains(miya.AvatarURL, "official") {
		t.Fatalf("Miya avatar URL = %q, want Fandom list icon", miya.AvatarURL)
	}
	if noctis.PortraitURL != "" || noctis.AvatarURL != "" {
		t.Fatalf("Noctis without canonical portrait must not keep external URLs: %+v", noctis)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "Noctis") && strings.Contains(w, "no canonical Fandom portrait") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing Noctis warning: %v", warnings)
	}
}

func TestFandomPortraitMapHandlesNormalizationRedirectsAndBatches(t *testing.T) {
	var calls int
	var firstQuery string
	get := func(ctx context.Context, rawURL string) ([]byte, error) {
		calls++
		u, _ := url.Parse(rawURL)
		q := u.Query()
		if firstQuery == "" {
			firstQuery = q.Get("titles")
		}
		env := map[string]any{
			"query": map[string]any{
				"normalized": []map[string]any{{"from": "Miya", "to": "Miya"}},
				"redirects":  []map[string]any{{"from": "Yi Sun Shin", "to": "Yi Sun-shin"}},
				"pages": []map[string]any{
					{"title": "Miya", "pageimage": "Hero011-portrait.png", "original": map[string]any{"source": "https://wiki.example/miya.png"}},
					{"title": "Yi Sun-shin", "pageimage": "Hero201-portrait.png", "original": map[string]any{"source": "https://wiki.example/yi.png"}},
					{"title": "Noctis", "pageimage": "Hero000-portrait.png", "original": map[string]any{"source": "https://wiki.example/placeholder.png"}},
				},
			},
		}
		return json.Marshal(env)
	}
	got := FandomPortraitMap(context.Background(), "https://wiki.example", []string{"Miya", "Yi Sun Shin", "Noctis", "Miya", ""}, get)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 batch request", calls)
	}
	if !strings.Contains(firstQuery, "Miya") || !strings.Contains(firstQuery, "Noctis") {
		t.Fatalf("batch titles = %q", firstQuery)
	}
	if len(got) != 2 || got["Miya"] != "https://wiki.example/miya.png" || got["Yi Sun Shin"] != "https://wiki.example/yi.png" {
		t.Fatalf("portrait map = %v", got)
	}
	// Network failure is not fatal.
	got = FandomPortraitMap(context.Background(), "https://wiki.example", []string{"Miya"}, func(context.Context, string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	})
	if len(got) != 0 {
		t.Fatalf("failure map = %v", got)
	}
}

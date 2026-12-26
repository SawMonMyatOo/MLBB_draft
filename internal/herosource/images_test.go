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

func TestFandomPortraitCandidatesHeuristics(t *testing.T) {
	var gotURL string
	get := func(ctx context.Context, rawURL string) ([]byte, error) {
		gotURL = rawURL
		env := map[string]any{
			"query": map[string]any{
				"pages": []map[string]any{
					{"title": "File:Miya Icon.png", "imageinfo": []map[string]any{{"url": "https://wiki.example/icon.png"}}},
					{"title": "File:Miya skill 1.png", "imageinfo": []map[string]any{{"url": "https://wiki.example/skill.png"}}},
					{"title": "File:Miya avatar.png", "imageinfo": []map[string]any{{"url": "https://wiki.example/avatar.png"}}},
					{"title": "File:Other Hero Portrait.png", "imageinfo": []map[string]any{{"url": "https://wiki.example/other.png"}}},
					{"title": "File:Miya.png", "imageinfo": []map[string]any{{"url": "https://wiki.example/miya.png"}}},
					{"title": "File:Miya portrait.png", "imageinfo": []map[string]any{{"url": "http://wiki.example/miya_portrait.png"}}},
					{"title": "File:Miya splash art.jpg", "imageinfo": []map[string]any{{"url": "https://wiki.example/miya_splash_240x320.jpg"}}},
					{"title": "File:Miya notes.txt", "imageinfo": []map[string]any{{"url": "https://wiki.example/notes.txt"}}},
				},
			},
		}
		return json.Marshal(env)
	}
	got := FandomPortraitCandidates(context.Background(), "https://wiki.example", "Miya", get)
	if !strings.Contains(gotURL, "action=query") || !strings.Contains(gotURL, "gsrnamespace=6") {
		t.Fatalf("fandom query = %q", gotURL)
	}
	if u, err := url.Parse(gotURL); err != nil || u.Query().Get("gsrsearch") != "Miya" {
		t.Fatalf("fandom search query = %q (%v)", gotURL, err)
	}
	// "splash art" scores above a plain portrait; resize suffix
	// _240x320 is stripped from the splash URL.
	want := []string{
		"https://wiki.example/miya_splash.jpg",
		"https://wiki.example/miya_portrait.png",
		"https://wiki.example/miya.png",
	}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
	// Network failure is not fatal.
	got = FandomPortraitCandidates(context.Background(), "https://wiki.example", "Miya", func(context.Context, string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	})
	if len(got) != 0 {
		t.Fatalf("failure candidates = %v", got)
	}
}

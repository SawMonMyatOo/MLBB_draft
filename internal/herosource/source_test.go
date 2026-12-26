package herosource

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return b
}

func TestParseOfficialRecordedResponse(t *testing.T) {
	heroes, err := ParseOfficial(fixture(t, "official_list_full.json"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(heroes) != 133 {
		t.Fatalf("parsed %d heroes, want 133", len(heroes))
	}
	byID := map[string]RemoteHero{}
	for _, h := range heroes {
		byID[h.ID] = h
		if h.Name == "" {
			t.Errorf("hero without a name: %+v", h)
		}
		if h.Number <= 0 {
			t.Errorf("%s has no numeric id", h.Name)
		}
		if h.AvatarURL == "" {
			t.Errorf("%s has no avatar", h.Name)
		}
		if !strings.HasPrefix(h.AvatarURL, "https://") {
			t.Errorf("%s avatar is not an absolute https URL: %q", h.Name, h.AvatarURL)
		}
		if h.PortraitURL != "" && !strings.HasPrefix(h.PortraitURL, "https://") {
			t.Errorf("%s portrait is not https: %q", h.Name, h.PortraitURL)
		}
		for _, r := range h.Roles {
			switch r {
			case "Fighter", "Mage", "Marksman", "Assassin", "Tank", "Support":
			default:
				t.Errorf("%s has unmapped role %q", h.Name, r)
			}
		}
	}

	hirara, ok := byID["official:133"]
	if !ok {
		t.Fatalf("hero 133 (Hirara) missing; ids: %v", len(byID))
	}
	if hirara.Name != "Hirara" {
		t.Errorf("hero 133 name = %q", hirara.Name)
	}
	if len(hirara.Roles) != 1 || hirara.Roles[0] != "Assassin" {
		t.Errorf("Hirara roles = %v, want [Assassin]", hirara.Roles)
	}
	if len(hirara.Lanes) != 1 || hirara.Lanes[0] != "Jungle" {
		t.Errorf("Hirara lanes = %v, want [Jungle]", hirara.Lanes)
	}
	if hirara.RawLanes[0] != "Jungle" {
		t.Errorf("raw lanes = %v", hirara.RawLanes)
	}
}

func TestParseOfficialEmptyStringPlaceholdersAndMissingSmallmap(t *testing.T) {
	raw := []byte(`{"data":{"records":[
	  {"data":{"hero":{"data":{"name":"Arlott","smallmap":"//akmweb.example.com/a.png",
	    "sortid":[{"data":{"sort_title":"fighter"}},""],
	    "roadsort":[{"data":{"road_sort_title":"Exp Lane"}},""]}}}},
	  {"data":{"hero":{"data":{"name":"Chip",
	    "sortid":["",null],"roadsort":[""]}}}},
	  {"data":{"hero":{"data":{"name":"","smallmap":"https://x/y.png"}}}},
	  {"data":{}}
	]}}`)
	heroes, err := ParseOfficial(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(heroes) != 2 {
		t.Fatalf("parsed %d heroes, want 2 (nameless rows are skipped)", len(heroes))
	}
	arlott := heroes[0]
	if arlott.AvatarURL != "https://akmweb.example.com/a.png" {
		t.Errorf("protocol-relative avatar not normalized: %q", arlott.AvatarURL)
	}
	if len(arlott.Roles) != 1 || arlott.Roles[0] != "Fighter" {
		t.Errorf("Arlott roles = %v (empty-string tag leaked?)", arlott.Roles)
	}
	if len(arlott.Lanes) != 1 || arlott.Lanes[0] != "EXP" {
		t.Errorf("Arlott lanes = %v", arlott.Lanes)
	}
	chip := heroes[1]
	if chip.AvatarURL != "" || chip.PortraitURL != "" {
		t.Errorf("Chip has images that the source did not provide: %q %q", chip.AvatarURL, chip.PortraitURL)
	}
	if len(chip.Roles) != 0 || len(chip.Lanes) != 0 {
		t.Errorf("Chip gained roles/lanes from empty tags: %v %v", chip.Roles, chip.Lanes)
	}
}

func TestParseOfficialDuplicateNamesAreKeptForDiff(t *testing.T) {
	raw := []byte(`{"data":{"records":[
	  {"data":{"hero":{"data":{"name":"Miya"}}},"hero_id":1},
	  {"data":{"hero":{"data":{"name":"Miya"}}},"hero_id":2}
	]}}`)
	heroes, err := ParseOfficial(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(heroes) != 2 {
		t.Fatalf("parser dropped duplicates; diff must decide (got %d)", len(heroes))
	}
	d := BuildDiff(KindOfficial, heroes, nil)
	if len(d.New) != 1 {
		t.Fatalf("duplicate names produced %d new rows, want 1", len(d.New))
	}
}

func TestParseLegacyRecordedResponse(t *testing.T) {
	// The older recording has the same envelope shape but fewer fields.
	heroes, err := ParseOfficial(fixture(t, "legacy_official_list.json"))
	if err != nil {
		t.Fatalf("legacy parse: %v", err)
	}
	if len(heroes) == 0 {
		t.Fatal("legacy fixture parsed to zero heroes")
	}
	for _, h := range heroes {
		if !strings.HasPrefix(h.AvatarURL, "https://") && h.AvatarURL != "" {
			t.Errorf("%s: %q", h.Name, h.AvatarURL)
		}
	}
}

func TestParseFandom(t *testing.T) {
	heroes, err := ParseFandom(fixture(t, "fandom_parse.json"), "https://mobile-legends.fandom.com")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	names := SortedNames(heroes)
	want := []string{"Balmond", "Chip", "Miya", "Saber"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v, want %v", names, want)
	}
	for _, h := range heroes {
		switch h.Name {
		case "Miya":
			if !strings.HasSuffix(h.AvatarURL, "/wiki/Special:FilePath/Miya.png") {
				t.Errorf("Miya portrait = %q", h.AvatarURL)
			}
		case "Saber":
			if !strings.HasSuffix(h.AvatarURL, "/wiki/Special:FilePath/Saber.png") {
				t.Errorf("Saber ([[Image:]] link) portrait = %q", h.AvatarURL)
			}
		case "Chip":
			if h.AvatarURL != "" {
				t.Errorf("Chip has no file, got %q", h.AvatarURL)
			}
		}
	}
}

func TestFandomAndOfficialSatisfyInterface(t *testing.T) {
	var _ HeroSource = NewOfficial(Options{}, nil)
	var _ HeroSource = NewFandom(Options{}, nil)
	if (&Official{}).Configured() {
		t.Error("official adapter claims to be configured without credentials")
	}
	if _, err := NewOfficial(Options{}, nil).List(context.Background()); err == nil {
		t.Error("unconfigured official adapter returned a list")
	}
}

func catalogHero(id int, name, role, role2 string, tier string) draft.Hero {
	return draft.Hero{ID: id, Name: name, Role: role, Role2: role2, Tier: tier, CropX: 50, CropY: 50}
}

func TestBuildDiffAndApply(t *testing.T) {
	remote := []RemoteHero{
		{Source: KindOfficial, ID: "official:1", Number: 1, Name: "Miya", Roles: []string{"Marksman"}, Lanes: []string{"Gold"},
			AvatarURL: "https://cdn/a1.png", PortraitURL: "https://cdn/p1.png"},
		{Source: KindOfficial, ID: "official:2", Number: 2, Name: "Arlott", Roles: []string{"Fighter", "Assassin"},
			Lanes: []string{"EXP"}, AvatarURL: "https://cdn/a2.png"},
		{Source: KindOfficial, ID: "official:3", Number: 3, Name: "Saber", Roles: []string{"Assassin"},
			AvatarURL: "https://cdn/a3.png"},
	}
	// Local: Miya exists and matches exactly (including local images); Arlott
	// exists but the admin set tier S and crop and has no stored image yet;
	// Saber does not exist; Balmond is local-only.
	local := []draft.Hero{
		{ID: 10, Name: "Miya", Role: "Marksman", Lanes: []string{"Gold"}, Tier: "A", Avatar: "/assets/aa/" + strings.Repeat("a", 64) + ".webp", Portrait: "/assets/aa/" + strings.Repeat("b", 64) + ".webp", CropX: 50, CropY: 50},
		{ID: 11, Name: "Arlott", Role: "Mage", Tier: "S", CropX: 10, CropY: 90, Edited: []string{"role", "tier", "crop"}},
		{ID: 12, Name: "Balmond", Role: "Fighter", Tier: "B"},
	}
	d := BuildDiff(KindOfficial, remote, local)
	if n, u, _, l := d.Counts(); n != 1 || u != 1 || l != 1 {
		t.Fatalf("diff counts new=%d updated=%d local=%d; want 1/1/1", n, u, l)
	}
	if d.New[0].Name != "Saber" {
		t.Errorf("new row = %q", d.New[0].Name)
	}
	var fields []string
	for _, f := range d.Updated[0].Fields {
		fields = append(fields, f.Field)
	}
	if strings.Join(fields, ",") != "role,role2,lanes,avatar" {
		t.Errorf("Arlott changed fields = %v", fields)
	}
	for _, f := range d.Updated[0].Fields {
		if f.Field == "role" && !f.Edited {
			t.Error("hand-edited role was not flagged")
		}
	}

	// Default import: edited role survives, everything else applies.
	added := []draft.Hero{}
	_ = added
	out, res := Apply(d, local, ImportOptions{DefaultTier: "B"})
	if res.Added != 1 || res.Updated != 1 {
		t.Fatalf("apply result = %+v", res)
	}
	byName := map[string]draft.Hero{}
	for _, h := range out {
		byName[h.Name] = h
	}
	if byName["Arlott"].Role != "Mage" {
		t.Errorf("edited role was overwritten: %q", byName["Arlott"].Role)
	}
	// role2 was never hand-edited, so the source's secondary role applies.
	if byName["Arlott"].Role2 != "Assassin" {
		t.Errorf("role2 = %q, want Assassin", byName["Arlott"].Role2)
	}
	if strings.Join(byName["Arlott"].Lanes, ",") != "EXP" {
		t.Errorf("lanes = %v", byName["Arlott"].Lanes)
	}
	if byName["Arlott"].Tier != "S" || byName["Arlott"].CropY != 90 {
		t.Error("tier/crop edit lost")
	}
	saber := byName["Saber"]
	if saber.Tier != "B" || !saber.NeedsTier {
		t.Errorf("new hero tier=%q needsTier=%v", saber.Tier, saber.NeedsTier)
	}
	if saber.RemoteID != "official:3" {
		t.Errorf("new hero remoteId = %q", saber.RemoteID)
	}
	if byName["Miya"].Tier != "A" {
		t.Error("existing tier changed by import")
	}
	if _, ok := byName["Balmond"]; !ok {
		t.Error("local-only hero was removed")
	}

	// Overwrite mode applies the edited role.
	out2, _ := Apply(d, local, ImportOptions{OverwriteEdits: true})
	for _, h := range out2 {
		if h.Name == "Arlott" && h.Role != "Fighter" {
			t.Errorf("overwrite mode kept %q", h.Role)
		}
	}

	// Selecting only Saber imports just that row.
	out3, res3 := Apply(d, local, ImportOptions{Only: map[string]bool{"official:3": true}})
	if res3.Added != 1 || res3.Updated != 0 {
		t.Errorf("selective apply = %+v", res3)
	}
	for _, h := range out3 {
		if h.Name == "Arlott" && h.Role2 != "" {
			t.Error("unselected row was applied")
		}
	}
}

func TestApplyDownloadsImagesThroughResolver(t *testing.T) {
	remote := []RemoteHero{{Source: KindOfficial, ID: "official:9", Number: 9, Name: "Zilong",
		Roles: []string{"Fighter"}, AvatarURL: "https://cdn/a.png", PortraitURL: "https://cdn/p.png"}}
	d := BuildDiff(KindOfficial, remote, nil)
	var calls []string
	out, res := Apply(d, nil, ImportOptions{
		FetchImages: true,
		ResolveImageURL: func(url, kind string) (string, error) {
			calls = append(calls, kind+":"+url)
			return "/assets/" + strings.Repeat("b", 64)[:2] + "/" + strings.Repeat("b", 64) + ".webp", nil
		},
	})
	if len(calls) != 2 || res.ImagesStored != 2 {
		t.Fatalf("resolver calls = %v, stored = %d", calls, res.ImagesStored)
	}
	if len(out) != 1 || out[0].Avatar == "" || out[0].Portrait == "" {
		t.Fatalf("images not stored: %+v", out)
	}
	if out[0].Img != out[0].Avatar {
		t.Error("legacy Img field was not mirrored to the avatar")
	}
}

func TestDiffAndApplyRefetchMissingHeroImage(t *testing.T) {
	// Hero was imported earlier but image is missing (e.g. previous lazy
	// placeholder parse/download failure). Re-sync must surface it as updated
	// and download the image instead of leaving it unchanged.
	remote := []RemoteHero{{Source: KindFandom, ID: "fandom:Alice", Name: "Alice", Roles: []string{"Mage"},
		AvatarURL: "https://cdn.example/Alice.png", PortraitURL: "https://cdn.example/Alice.png"}}
	local := []draft.Hero{{ID: 7, Name: "Alice", Role: "Mage", Tier: "B", CropX: 50, CropY: 50}}
	d := BuildDiff(KindFandom, remote, local)
	if len(d.Updated) != 1 || len(d.Unchanged) != 0 {
		t.Fatalf("expected missing-image hero to be updated, got new=%d updated=%d unchanged=%d", len(d.New), len(d.Updated), len(d.Unchanged))
	}
	var gotAvatarField bool
	for _, f := range d.Updated[0].Fields {
		if f.Field == "avatar" {
			gotAvatarField = true
		}
	}
	if !gotAvatarField {
		t.Fatalf("avatar field change not reported: %+v", d.Updated[0].Fields)
	}
	out, res := Apply(d, local, ImportOptions{FetchImages: true, ResolveImageURL: func(url, kind string) (string, error) {
		return "/assets/aa/" + strings.Repeat("c", 64) + ".webp", nil
	}})
	if res.ImagesStored != 2 {
		t.Fatalf("images stored = %d, want 2 (avatar+portrait)", res.ImagesStored)
	}
	if out[0].Avatar == "" || out[0].Portrait == "" || out[0].Img == "" {
		t.Fatalf("image not applied: %+v", out[0])
	}
}

func TestApplyRefetchesBadDataPlaceholderImage(t *testing.T) {
	remote := []RemoteHero{{Source: KindFandom, ID: "fandom:Alice", Name: "Alice", Roles: []string{"Mage"},
		AvatarURL: "https://cdn.example/Alice.png", PortraitURL: "https://cdn.example/Alice.png"}}
	// Bad old value from lazy-placeholder parse.
	local := []draft.Hero{{ID: 7, Name: "Alice", Role: "Mage", Tier: "B", CropX: 50, CropY: 50,
		Avatar: "data:image/gif;base64,R0lGODlhAQABAIABAAAAAP///yH5BAEAAAEALAAAAAABAAEAQAICTAEAOw%3D%3D", Portrait: "data:image/gif;base64,R0lGODlhAQABAIABAAAAAP///yH5BAEAAAEALAAAAAABAAEAQAICTAEAOw%3D%3D"}}
	d := BuildDiff(KindFandom, remote, local)
	if len(d.Updated) != 1 {
		t.Fatalf("expected data: placeholder hero to be updated, got new=%d updated=%d unchanged=%d", len(d.New), len(d.Updated), len(d.Unchanged))
	}
	out, res := Apply(d, local, ImportOptions{FetchImages: true, ResolveImageURL: func(url, kind string) (string, error) {
		return "/assets/aa/" + strings.Repeat("d", 64) + ".webp", nil
	}})
	if res.ImagesStored != 2 || strings.HasPrefix(out[0].Avatar, "data:") {
		t.Fatalf("placeholder not repaired: stored=%d avatar=%q", res.ImagesStored, out[0].Avatar)
	}
}

func TestIncrementGameLabel(t *testing.T) {
	cases := map[string]string{
		"Game 2":           "Game 3",
		"Game 1":           "Game 2",
		"Grand Final":      "Grand Final 2",
		"7":                "8",
		"Match A / Game 5": "Match A / Game 6",
		"":                 "Game 2",
	}
	for in, want := range cases {
		if got := draft.IncrementGameLabel(in); got != want {
			t.Errorf("IncrementGameLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOfficialListBodyIsValidJSON(t *testing.T) {
	var v map[string]any
	if err := json.Unmarshal([]byte(OfficialListBody), &v); err != nil {
		t.Fatalf("list body: %v", err)
	}
	fields, _ := v["fields"].([]any)
	found := false
	for _, f := range fields {
		if f == "hero.data.smallmap" {
			found = true
		}
	}
	if !found {
		t.Error("list body does not request hero.data.smallmap")
	}
}

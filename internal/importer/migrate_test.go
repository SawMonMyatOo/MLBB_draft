package importer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 20), G: uint8(y * 20), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMigrateLegacyState(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "draft-state.json")
	dst := filepath.Join(dir, "data")
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(tinyPNG(t))

	legacy := map[string]any{
		"heroes": []any{
			map[string]any{"id": "0001", "name": "Miya", "role": "Marksman", "role2": "undefined", "tier": "A", "img": dataURI, "cropX": 42.5, "cropY": 60.25},
			map[string]any{"id": "3191", "name": "Kagura", "role": "Mage", "tier": "S", "img": dataURI, "cropX": 50, "cropY": 50},
			map[string]any{"id": "9001", "name": "Brand New Hero", "role": "Tank", "tier": "B", "img": "data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=", "cropX": 150, "cropY": -5},
		},
		"spellPool": []any{
			map[string]any{"id": "flameshot", "name": "Flameshot", "img": dataURI},
		},
		"draftSequence": []any{
			map[string]any{"side": "blue", "action": "ban"},
			map[string]any{"side": "red", "action": "pick"},
		},
		"blueTeam": map[string]any{
			"name": "BLUE", "code": "BLU", "logo": dataURI, "score": 1,
			"players": []any{
				map[string]any{"name": "Alpha", "role": "EXP", "img": "", "spell": "flameshot"},
			},
		},
		"redTeam": map[string]any{"name": "RED", "code": "RED", "score": 2},
		"draft": map[string]any{
			"status": "completed", "step": 2,
			"bans":  map[string]any{"blue": []any{1, map[string]any{"heroId": "3191"}}, "red": []any{}},
			"picks": map[string]any{"blue": []any{}, "red": []any{}},
		},
		"settings": map[string]any{
			"banTimer": 45, "pickTimer": 40, "swapTimer": 35, "prepTimer": 20, "overtimeTimer": 25,
			"autoAdvance": false, "onTimeout": "random", "heroSortOrder": "alpha",
		},
		"tournament":     map[string]any{"name": "CUP", "stage": "Final", "match": "Game 1", "bestOf": 3},
		"currentTimer":   12,
		"timerMax":       45,
		"lastUpdatedAt":  1700000000000,
		"ignoredNesting": map[string]any{"deep": []any{1, 2, map[string]any{"x": true}}},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	sum, err := Migrate(src, dst, &out)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if sum.Heroes != 134 || sum.Spells != 12 || sum.Sequence != 2 || sum.AssetSaves != 4 {
		t.Fatalf("summary = %+v", sum)
	}
	if len(sum.Warnings) == 0 || !strings.Contains(out.String(), "migrated") {
		t.Fatalf("expected warnings and summary output, warnings=%v out=%s", sum.Warnings, out.String())
	}

	var st draft.State
	loadJSON(t, filepath.Join(dst, "state.json"), &st)
	if st.Revision != 1 || len(st.Sequence) != 2 || st.Draft.Status != draft.StatusDone {
		t.Fatalf("state: rev=%d seq=%d status=%s", st.Revision, len(st.Sequence), st.Draft.Status)
	}
	if st.Blue.Name != "BLUE" || st.Blue.Score != 1 || st.Red.Name != "RED" || st.Red.Score != 2 {
		t.Fatalf("teams: blue=%+v red=%+v", st.Blue, st.Red)
	}
	if !strings.HasPrefix(st.Blue.Logo, "/assets/") {
		t.Fatalf("blue logo = %q", st.Blue.Logo)
	}
	if got := st.Blue.Players[0]; got.Name != "Alpha" || got.Role != "EXP" || got.Spell != "flameshot" {
		t.Fatalf("blue player 0 = %+v", got)
	}
	if got := st.Blue.Players[1]; got.Name != "Player 2" || got.Role != "Jungle" {
		t.Fatalf("blue default player 1 = %+v", got)
	}
	if len(st.Draft.Bans["blue"]) != 2 || st.Draft.Bans["blue"][0].HeroID != 1 || st.Draft.Bans["blue"][1].HeroID != 25 {
		t.Fatalf("bans = %+v", st.Draft.Bans)
	}
	if st.Settings.BanTimer != 45 || st.Settings.OvertimeTimer != 25 || st.Settings.AutoAdvance || st.Settings.OnTimeout != "random" || st.Settings.HeroSortOrder != "alpha" {
		t.Fatalf("settings = %+v", st.Settings)
	}
	if st.Settings.ShowPlayerNames != true {
		t.Fatalf("seed defaults were not preserved: %+v", st.Settings)
	}
	if st.Tournament.Name != "CUP" || st.Tournament.BestOf != 3 || st.Tournament.Stage != "Final" {
		t.Fatalf("tournament = %+v", st.Tournament)
	}

	var heroes []draft.Hero
	loadJSON(t, filepath.Join(dst, "heroes.json"), &heroes)
	if len(heroes) != 134 {
		t.Fatalf("heroes = %d", len(heroes))
	}
	byID := map[int]draft.Hero{}
	for _, h := range heroes {
		byID[h.ID] = h
	}
	miya := byID[1]
	if miya.Name != "Miya" || miya.CropX != 42.5 || miya.CropY != 60.25 || miya.Role2 != "" || miya.LegacyID != "0001" || !strings.HasPrefix(miya.Img, "/assets/") {
		t.Fatalf("Miya = %+v", miya)
	}
	// Legacy img migrated to the avatar slot only; portrait left empty and
	// flagged missing until portrait art is fetched.
	if miya.Avatar != miya.Img || miya.Portrait != "" || miya.PortraitKind != draft.PortraitKindIconFallback || !miya.PortraitMissing {
		t.Fatalf("Miya legacy img migration = %+v", miya)
	}
	kagura := byID[25]
	if kagura.Name != "Kagura" || !strings.HasPrefix(kagura.Img, "/assets/") || kagura.Tier != "S" {
		t.Fatalf("Kagura = %+v", kagura)
	}
	added := byID[273]
	if added.Name != "Brand New Hero" || added.LegacyID != "9001" || added.CropX != 100 || added.CropY != 0 || added.Img != "" || added.Portrait != "" || !added.PortraitMissing {
		t.Fatalf("added hero = %+v", added)
	}

	var spells []draft.Spell
	loadJSON(t, filepath.Join(dst, "spells.json"), &spells)
	if len(spells) != 12 {
		t.Fatalf("spells = %d", len(spells))
	}
	if spells[0].ID != "flameshot" || !strings.HasPrefix(spells[0].Img, "/assets/") {
		t.Fatalf("flameshot = %+v", spells[0])
	}

	// Every /assets URL stored in the catalogs and state exists on disk under
	// assets/<xx>/<hash>.<ext>.
	checkAsset := func(url string) {
		t.Helper()
		if !strings.HasPrefix(url, "/assets/") {
			t.Fatalf("not an asset URL: %q", url)
		}
		full := filepath.Join(dst, "assets", filepath.FromSlash(strings.TrimPrefix(url, "/assets/")))
		info, err := os.Stat(full)
		if err != nil || info.Size() == 0 {
			t.Fatalf("asset %s missing: %v", url, err)
		}
	}
	checkAsset(st.Blue.Logo)
	checkAsset(miya.Img)
	checkAsset(kagura.Img)
	checkAsset(spells[0].Img)
	// state.json stays tiny: no data URIs or image bytes inline.
	stBytes, _ := os.ReadFile(filepath.Join(dst, "state.json"))
	if len(stBytes) > 32<<10 || bytes.Contains(stBytes, []byte("data:image")) {
		t.Fatalf("state.json too large or contains inline images: %d bytes", len(stBytes))
	}
}

func loadJSON(t *testing.T, path string, dst any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

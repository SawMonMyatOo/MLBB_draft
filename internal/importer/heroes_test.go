package importer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/store"
	"mlbb-draft/seed"
)

var assetURLRE = regexp.MustCompile(`^/assets/[0-9a-f]{2}/[0-9a-f]{64}\.(jpg|png)$`)

// testPNG builds a tiny PNG. Opaque images are converted to JPEG by the asset
// store; pass alpha=true to keep PNG output.
func testPNG(t *testing.T, r, g, b uint8, alpha bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	a := uint8(255)
	if alpha {
		a = 128
	}
	c := color.NRGBA{R: r, G: g, B: b, A: a}
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func seedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	return dir
}

func loadHeroes(t *testing.T, dir string) []draft.Hero {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "heroes.json"))
	if err != nil {
		t.Fatalf("read heroes.json: %v", err)
	}
	var heroes []draft.Hero
	if err := json.Unmarshal(raw, &heroes); err != nil {
		t.Fatalf("decode heroes.json: %v", err)
	}
	return heroes
}

func heroByName(t *testing.T, heroes []draft.Hero, name string) (draft.Hero, bool) {
	t.Helper()
	for _, h := range heroes {
		if h.Name == name {
			return h, true
		}
	}
	return draft.Hero{}, false
}

func assertAssetStored(t *testing.T, dir, url string) {
	t.Helper()
	if !assetURLRE.MatchString(url) {
		t.Fatalf("asset url %q does not match /assets/xx/<sha256>.<ext>", url)
	}
	parts := strings.Split(strings.TrimPrefix(url, "/assets/"), "/")
	full := filepath.Join(dir, "assets", parts[0], parts[1])
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("asset file %s missing: %v", full, err)
	}
	if len(data) == 0 {
		t.Fatalf("asset file %s is empty", full)
	}
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk %s: %v", root, err)
	}
	return n
}

func maxHeroID(heroes []draft.Hero) int {
	max := 0
	for _, h := range heroes {
		if h.ID > max {
			max = h.ID
		}
	}
	return max
}

func TestImportHeroesOfficialAPI(t *testing.T) {
	dir := seedDir(t)
	seedHeroes := seed.Heroes()
	seedCount := len(seedHeroes)
	maxSeedID := maxHeroID(seedHeroes)

	portrait := testPNG(t, 0x40, 0x80, 0xC0, false)
	var imageHits atomic.Int32
	var imgSrv *httptest.Server
	imgSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/miya.png" && r.URL.Path != "/aurora.png" {
			http.NotFound(w, r)
			return
		}
		imageHits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(portrait)
	}))
	defer imgSrv.Close()

	record := func(name, image string, sorts, roads []string) map[string]any {
		// The live GMS API appends placeholder "" entries after real tags.
		sortTags := make([]any, 0, len(sorts)+1)
		for _, s := range sorts {
			sortTags = append(sortTags, map[string]any{"data": map[string]any{"sort_title": s}})
		}
		sortTags = append(sortTags, "")
		roadTags := make([]any, 0, len(roads)+1)
		for _, r := range roads {
			roadTags = append(roadTags, map[string]any{"data": map[string]any{"road_sort_title": r}})
		}
		roadTags = append(roadTags, "")
		return map[string]any{
			"id": "rec",
			"data": map[string]any{
				"hero_id": 12345,
				"hero": map[string]any{
					"data": map[string]any{
						"name":     name,
						"smallmap": image,
						"sortid":   sortTags,
						"roadsort": roadTags,
					},
				},
			},
		}
	}

	payload := map[string]any{
		"code":    0,
		"message": "OK",
		"data": map[string]any{
			"records": []map[string]any{
				record("Miya", imgSrv.URL+"/miya.png", []string{"Marksman"}, []string{"Gold Lane"}),
				record("Aurora Test", imgSrv.URL+"/aurora.png", []string{"mage"}, []string{"Roam", "Mid Lane"}),
				record("Mystery", "", []string{"something-new"}, nil),
			},
			"total": 3,
		},
	}

	var apiCalls atomic.Int32
	var apiSrv *httptest.Server
	apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("official API method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("x-appid"); got != "2669606" {
			t.Errorf("x-appid = %q, want 2669606", got)
		}
		if got := r.Header.Get("x-actid"); got != "2669607" {
			t.Errorf("x-actid = %q, want 2669607", got)
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			t.Errorf("Content-Type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"pageSize":200`)) || !bytes.Contains(body, []byte(`hero.data.smallmap`)) {
			t.Errorf("unexpected official request body: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(mustJSON(t, payload))
	}))
	defer apiSrv.Close()

	ctx := context.Background()
	opts := HeroImportOptions{
		DataDir:        dir,
		OfficialURL:    apiSrv.URL,
		FetchImages:    true,
		MaxImageBytes:  1 << 20,
		AllowPlainHTTP: true,
	}
	sum, err := ImportHeroes(ctx, opts)
	if err != nil {
		t.Fatalf("ImportHeroes: %v", err)
	}
	if apiCalls.Load() != 1 {
		t.Errorf("official API calls = %d, want 1", apiCalls.Load())
	}
	if sum.Added != 2 || sum.Updated != 1 || sum.Removed != 0 || sum.Unchanged != 0 {
		t.Errorf("summary = %+v, want Added 2, Updated 1, Unchanged 0 (only 3 heroes are in the source)", sum)
	}
	if sum.Total != seedCount+2 {
		t.Errorf("Total = %d, want %d", sum.Total, seedCount+2)
	}
	if sum.ImagesStored != 2 || sum.ImagesFailed != 0 {
		t.Errorf("images stored/failed = %d/%d, want 2/0", sum.ImagesStored, sum.ImagesFailed)
	}
	if len(sum.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", sum.Warnings)
	}

	heroes := loadHeroes(t, dir)
	if len(heroes) != seedCount+2 {
		t.Fatalf("heroes.json has %d heroes, want %d", len(heroes), seedCount+2)
	}

	// Existing hero keeps curated role/tier and gains lanes + local portrait.
	miya, ok := heroByName(t, heroes, "Miya")
	if !ok {
		t.Fatal("Miya missing after import")
	}
	if miya.ID != 1 || miya.Role != "Marksman" || miya.Tier != "C" {
		t.Errorf("Miya = %+v, want id 1, curated role Marksman, tier C", miya)
	}
	if len(miya.Lanes) != 1 || miya.Lanes[0] != "Gold" {
		t.Errorf("Miya lanes = %v, want [Gold]", miya.Lanes)
	}
	assertAssetStored(t, dir, miya.Img)

	// New heroes get max+1 IDs, official roles/lanes, default tier C.
	aurora, ok := heroByName(t, heroes, "Aurora Test")
	if !ok {
		t.Fatal("Aurora Test missing after import")
	}
	if aurora.ID != maxSeedID+1 {
		t.Errorf("Aurora Test id = %d, want %d", aurora.ID, maxSeedID+1)
	}
	if aurora.Role != "Mage" || aurora.Tier != "C" || aurora.Role2 != "" {
		t.Errorf("Aurora Test fields = %+v, want Mage/C/no secondary", aurora)
	}
	if strings.Join(aurora.Lanes, ",") != "Mid,Roam" {
		t.Errorf("Aurora Test lanes = %v, want [Mid Roam]", aurora.Lanes)
	}
	assertAssetStored(t, dir, aurora.Img)
	if aurora.CropX != 50 || aurora.CropY != 50 {
		t.Errorf("Aurora Test crop = %v,%v, want 50,50", aurora.CropX, aurora.CropY)
	}

	mystery, ok := heroByName(t, heroes, "Mystery")
	if !ok {
		t.Fatal("Mystery missing after import")
	}
	if mystery.ID != maxSeedID+2 {
		t.Errorf("Mystery id = %d, want %d", mystery.ID, maxSeedID+2)
	}
	if mystery.Role != "Fighter" || mystery.Tier != "C" || mystery.Img != "" || len(mystery.Lanes) != 0 {
		t.Errorf("Mystery fields = %+v, want default Fighter/C/no image/no lanes", mystery)
	}

	// Untouched seed heroes stay byte-for-byte equivalent.
	other, _ := heroByName(t, seedHeroes, "Balmond")
	gotOther, _ := heroByName(t, heroes, "Balmond")
	if fmt.Sprintf("%+v", other) != fmt.Sprintf("%+v", gotOther) {
		t.Errorf("untouched hero changed: %+v -> %+v", other, gotOther)
	}

	// Second run is a no-op: no new downloads, nothing marked changed.
	hitsAfterFirst := imageHits.Load()
	if hitsAfterFirst != 2 {
		t.Errorf("image downloads after first run = %d, want 2", hitsAfterFirst)
	}
	rawBefore, _ := os.ReadFile(filepath.Join(dir, "heroes.json"))
	sum2, err := ImportHeroes(ctx, opts)
	if err != nil {
		t.Fatalf("second ImportHeroes: %v", err)
	}
	if sum2.Added != 0 || sum2.Updated != 0 || sum2.Removed != 0 || sum2.Unchanged != 3 || sum2.Total != seedCount+2 || sum2.Changed {
		t.Errorf("second run summary = %+v, want no changes (3 unchanged)", sum2)
	}
	if imageHits.Load() != hitsAfterFirst {
		t.Errorf("second run downloaded %d images, want 0", imageHits.Load()-hitsAfterFirst)
	}
	rawAfter, _ := os.ReadFile(filepath.Join(dir, "heroes.json"))
	if !bytes.Equal(rawBefore, rawAfter) {
		t.Errorf("heroes.json rewritten on a no-op import")
	}

	// RefreshImages downloads portraits again but content addressing keeps the
	// same URLs, so the catalog does not change.
	refresh := opts
	refresh.RefreshImages = true
	sum3, err := ImportHeroes(ctx, refresh)
	if err != nil {
		t.Fatalf("refresh ImportHeroes: %v", err)
	}
	if got := imageHits.Load() - hitsAfterFirst; got != 2 {
		t.Errorf("refresh downloaded %d images, want 2", got)
	}
	if sum3.Changed || sum3.Added != 0 || sum3.Updated != 0 {
		t.Errorf("refresh summary = %+v, want unchanged catalog", sum3)
	}
}

func TestImportHeroesPlainListOverwritePruneAndDryRun(t *testing.T) {
	dir := seedDir(t)
	seedCount := len(seed.Heroes())

	srcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	opaque := testPNG(t, 0x10, 0x90, 0x30, false)
	alpha := testPNG(t, 0xAA, 0x20, 0xCC, true)
	if err := os.WriteFile(filepath.Join(srcDir, "miya.png"), opaque, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "portrait.png"), alpha, 0o644); err != nil {
		t.Fatal(err)
	}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(opaque)

	source := fmt.Sprintf(`[
		{"name":"Miya","role":"tank","role2":"support","tier":"s","lanes":"Roam, Mid, Bogus","cropX":12.345,"cropY":140,"img":"miya.png"},
		{"name":"Nova","role":"Assassin","role2":"assassin","tier":"a","lanes":["Jungle","exp"],"cropX":-5,"cropY":75.5,"imageUrl":%q},
		{"name":"Local Portrait","role":"bogus","tier":"Z","img":"sub/portrait.png"},
		{"name":"nova","role":"Tank","tier":"S"},
		{"name":"   "}
	]`, dataURI)
	srcFile := filepath.Join(srcDir, "heroes.json")
	if err := os.WriteFile(srcFile, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs []string
	sum, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:        dir,
		Source:         srcFile,
		FetchImages:    true,
		Prune:          true,
		MaxImageBytes:  1 << 20,
		AllowPlainHTTP: true,
		Logf: func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		},
	})
	if err != nil {
		t.Fatalf("ImportHeroes: %v", err)
	}
	if sum.Added != 2 || sum.Updated != 1 || sum.Removed != seedCount-1 || sum.Total != 3 {
		t.Errorf("summary = %+v, want Added 2, Updated 1, Removed %d, Total 3", sum, seedCount-1)
	}
	if sum.ImagesStored != 3 || sum.ImagesFailed != 0 {
		t.Errorf("images stored/failed = %d/%d, want 3/0", sum.ImagesStored, sum.ImagesFailed)
	}
	warnText := strings.Join(sum.Warnings, "\n")
	for _, want := range []string{"duplicate hero", "skipped a hero without a name"} {
		if !strings.Contains(warnText, want) {
			t.Errorf("warnings missing %q: %s", want, warnText)
		}
	}
	for _, want := range []string{"Nova", "secondary role", "Local Portrait", "invalid role", "invalid tier"} {
		if !strings.Contains(warnText, want) {
			t.Errorf("warnings missing %q: %s", want, warnText)
		}
	}
	if len(logs) == 0 {
		t.Errorf("Logf was never called")
	}

	heroes := loadHeroes(t, dir)
	if len(heroes) != 3 {
		t.Fatalf("heroes.json has %d heroes, want 3 (prune)", len(heroes))
	}

	miya := heroes[0]
	if miya.Name != "Miya" || miya.ID != 1 {
		t.Fatalf("first hero = %+v, want existing Miya id 1", miya)
	}
	if miya.Role != "Tank" || miya.Role2 != "Support" || miya.Tier != "S" {
		t.Errorf("Miya fields = %+v, want Tank/Support/S", miya)
	}
	if strings.Join(miya.Lanes, ",") != "Mid,Roam" {
		t.Errorf("Miya lanes = %v, want [Mid Roam]", miya.Lanes)
	}
	if miya.CropX != 12.35 || miya.CropY != 100 {
		t.Errorf("Miya crop = %v,%v, want 12.35,100", miya.CropX, miya.CropY)
	}
	assertAssetStored(t, dir, miya.Img)
	if !strings.HasSuffix(miya.Img, ".jpg") {
		t.Errorf("opaque Miya portrait stored as %q, want .jpg", miya.Img)
	}

	nova := heroes[1]
	if nova.Name != "Nova" || nova.Role != "Assassin" || nova.Role2 != "" || nova.Tier != "A" {
		t.Errorf("Nova = %+v, want Assassin, no secondary role, tier A", nova)
	}
	if strings.Join(nova.Lanes, ",") != "EXP,Jungle" {
		t.Errorf("Nova lanes = %v, want [EXP Jungle]", nova.Lanes)
	}
	if nova.CropX != 0 || nova.CropY != 75.5 {
		t.Errorf("Nova crop = %v,%v, want 0,75.5", nova.CropX, nova.CropY)
	}
	assertAssetStored(t, dir, nova.Img)

	local := heroes[2]
	if local.Name != "Local Portrait" || local.Role != "Fighter" || local.Tier != "C" {
		t.Errorf("Local Portrait = %+v, want default Fighter/C", local)
	}
	assertAssetStored(t, dir, local.Img)
	if !strings.HasSuffix(local.Img, ".png") {
		t.Errorf("alpha Local Portrait stored as %q, want .png", local.Img)
	}

	// IDs of replaced heroes continue above the old maximum.
	seedMax := maxHeroID(seed.Heroes())
	if nova.ID != seedMax+1 || local.ID != seedMax+2 {
		t.Errorf("new ids = %d,%d, want %d,%d", nova.ID, local.ID, seedMax+1, seedMax+2)
	}

	// Dry run with a different source and --prune must not touch any file.
	rawBefore, _ := os.ReadFile(filepath.Join(dir, "heroes.json"))
	assetCountBefore := countFiles(t, filepath.Join(dir, "assets"))
	drySrc := filepath.Join(srcDir, "dry.json")
	if err := os.WriteFile(drySrc, []byte(`[{"name":"Ghost","role":"Mage","tier":"B"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	drySum, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:     dir,
		Source:      drySrc,
		FetchImages: true,
		Prune:       true,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run ImportHeroes: %v", err)
	}
	if !drySum.DryRun || !drySum.Changed || drySum.Added != 1 || drySum.Removed != 3 || drySum.Total != 1 {
		t.Errorf("dry-run summary = %+v, want Added 1, Removed 3, Total 1, Changed", drySum)
	}
	rawAfter, _ := os.ReadFile(filepath.Join(dir, "heroes.json"))
	if !bytes.Equal(rawBefore, rawAfter) {
		t.Errorf("dry run modified heroes.json")
	}
	if got := countFiles(t, filepath.Join(dir, "assets")); got != assetCountBefore {
		t.Errorf("dry run changed asset count %d -> %d", assetCountBefore, got)
	}

	// Dry run on a brand new directory must not create it.
	freshDir := filepath.Join(t.TempDir(), "not-created")
	freshSum, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:     freshDir,
		Source:      drySrc,
		FetchImages: true,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run on fresh dir: %v", err)
	}
	if freshSum.Added != 1 || freshSum.Updated != 0 || freshSum.Removed != 0 || freshSum.Total != len(seed.Heroes())+1 {
		t.Errorf("fresh dry-run summary = %+v", freshSum)
	}
	if _, statErr := os.Stat(freshDir); !os.IsNotExist(statErr) {
		t.Errorf("dry run created %s", freshDir)
	}
}

func TestImportHeroesHTTPSourceImageFailureAndNoImages(t *testing.T) {
	dir := seedDir(t)
	seedCount := len(seed.Heroes())
	portrait := testPNG(t, 0xFE, 0xA0, 0x10, false)
	var okHits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list":
			list := []map[string]any{
				{"name": "Broken Portrait", "img": srv.URL + "/missing.png"},
				{"name": "Fine Portrait", "imgUrl": srv.URL + "/ok.png"},
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustJSON(t, list))
		case "/ok.png":
			okHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(portrait)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sum, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:        dir,
		Source:         srv.URL + "/list",
		FetchImages:    true,
		MaxImageBytes:  1 << 20,
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatalf("ImportHeroes: %v", err)
	}
	if sum.Added != 2 || sum.ImagesStored != 1 || sum.ImagesFailed != 1 || sum.Total != seedCount+2 {
		t.Errorf("summary = %+v, want Added 2, ImagesStored 1, ImagesFailed 1", sum)
	}
	warns := strings.Join(sum.Warnings, "\n")
	if !strings.Contains(warns, "Broken Portrait") || !strings.Contains(warns, "404") {
		t.Errorf("warnings = %q, want Broken Portrait + 404", warns)
	}
	heroes := loadHeroes(t, dir)
	broken, _ := heroByName(t, heroes, "Broken Portrait")
	if broken.Img != "" || broken.Role != "Fighter" || broken.Tier != "C" {
		t.Errorf("Broken Portrait = %+v, want no image and defaults", broken)
	}
	fine, _ := heroByName(t, heroes, "Fine Portrait")
	assertAssetStored(t, dir, fine.Img)

	// A second run retries only the failed portrait; the stored one is kept.
	hitsBefore := okHits.Load()
	sum2, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:        dir,
		Source:         srv.URL + "/list",
		FetchImages:    true,
		MaxImageBytes:  1 << 20,
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatalf("second ImportHeroes: %v", err)
	}
	if okHits.Load() != hitsBefore {
		t.Errorf("second run re-downloaded an already stored portrait")
	}
	if sum2.ImagesStored != 0 || sum2.ImagesFailed != 1 {
		t.Errorf("second run summary = %+v, want 0 stored, 1 failed", sum2)
	}

	// Metadata-only mode never downloads images, even for new heroes.
	hitsBefore = okHits.Load()
	list2 := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(list2, []byte(fmt.Sprintf(`[{"name":"No Download","img":%q}]`, srv.URL+"/ok.png")), 0o644); err != nil {
		t.Fatal(err)
	}
	sum3, err := ImportHeroes(context.Background(), HeroImportOptions{
		DataDir:        dir,
		Source:         list2,
		FetchImages:    false,
		MaxImageBytes:  1 << 20,
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatalf("metadata-only ImportHeroes: %v", err)
	}
	if sum3.Added != 1 || sum3.ImagesStored != 0 || sum3.ImagesFailed != 0 {
		t.Errorf("metadata-only summary = %+v, want Added 1 and no image work", sum3)
	}
	if okHits.Load() != hitsBefore {
		t.Errorf("metadata-only mode downloaded an image")
	}
	heroes = loadHeroes(t, dir)
	noDl, _ := heroByName(t, heroes, "No Download")
	if noDl.Img != "" {
		t.Errorf("metadata-only hero got img %q, want empty (never hotlink)", noDl.Img)
	}
}

func TestImportHeroesErrors(t *testing.T) {
	dir := seedDir(t)
	srcDir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(srcDir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	cases := []struct {
		name    string
		source  string
		wantSub string
	}{
		{"missing file", filepath.Join(srcDir, "nope.json"), "open hero source"},
		{"invalid json", write("bad.json", "{not json"), "unrecognized hero source format"},
		{"empty array", write("empty.json", "[]"), "no heroes found"},
		{"wrapped empty", write("wrapped.json", `{"heroes":[]}`), "no heroes found"},
		{"wrong shape", write("shape.json", `{"hello":"world"}`), "unrecognized hero source format"},
		{"empty file", write("blank.json", "  \n"), "hero source is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ImportHeroes(context.Background(), HeroImportOptions{DataDir: dir, Source: tc.source})
			if err == nil {
				t.Fatalf("expected an error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}

	// HTTP error statuses are reported clearly.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/official" {
			_, _ = w.Write([]byte(`{"data":{"records":[]}}`))
			return
		}
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer errSrv.Close()
	if _, err := ImportHeroes(context.Background(), HeroImportOptions{DataDir: dir, Source: errSrv.URL + "/fail"}); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("GET failure error = %v, want HTTP 502", err)
	}
	if _, err := ImportHeroes(context.Background(), HeroImportOptions{DataDir: dir, OfficialURL: errSrv.URL + "/official"}); err == nil || !strings.Contains(err.Error(), "did not contain any hero records") {
		t.Errorf("empty official response error = %v, want record error", err)
	}

	// Nothing was written by any of the failed imports.
	if got := len(loadHeroes(t, dir)); got != len(seed.Heroes()) {
		t.Errorf("heroes.json changed after failed imports: %d heroes", got)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

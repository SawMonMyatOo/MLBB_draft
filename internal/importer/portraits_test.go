package importer

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/store"
)

// solidPNG encodes a w×h opaque PNG. Large enough to classify as portrait art
// when short side >= 400 or non-square long side >= 600.
func solidPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func writeHeroes(t *testing.T, dir string, heroes []draft.Hero) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.SaveHeroes(heroes); err != nil {
		t.Fatalf("save heroes: %v", err)
	}
}

func officialRecord(name, smallmap string, extra map[string]any) map[string]any {
	data := map[string]any{"name": name, "smallmap": smallmap}
	for k, v := range extra {
		data[k] = v
	}
	return map[string]any{
		"id": "rec",
		"data": map[string]any{
			"hero_id": 100 + len(name),
			"hero":    map[string]any{"data": data},
		},
	}
}

func TestFetchPortraitsFallbackChainClassifyAndDefaults(t *testing.T) {
	dir := seedDir(t)

	iconPNG := solidPNG(t, 256, 256, color.NRGBA{R: 200, G: 30, B: 30, A: 255})
	wideArt := solidPNG(t, 640, 360, color.NRGBA{R: 20, G: 80, B: 160, A: 255})
	tallArt := solidPNG(t, 480, 640, color.NRGBA{R: 30, G: 140, B: 70, A: 255})
	fandomArt := solidPNG(t, 640, 420, color.NRGBA{R: 120, G: 60, B: 150, A: 255})

	var hits syncHits
	imgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		switch r.URL.Path {
		case "/icon.png":
			body = iconPNG
		case "/art-wide.png":
			body = wideArt
		case "/art-tall.png":
			body = tallArt
		case "/fandom-art.png":
			body = fandomArt
		default:
			http.NotFound(w, r)
			return
		}
		hits.add(r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(body)
	}))
	defer imgSrv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(imgSrv.Certificate())
	client := netfetch.New(netfetch.Options{AllowPrivate: true, RootCAs: pool, Attempts: 1, Concurrency: 4})

	// Official list: Alpha's top-ranked painting field is an icon (rejected by
	// the classifier), its next field is real wide art; Delta/Foxtrot have
	// tall art; Bravo has no usable official art and falls back to Fandom;
	// Echo has no candidates at all; Charlie is manual.
	official := map[string]any{
		"code": 0, "message": "OK",
		"data": map[string]any{
			"records": []map[string]any{
				officialRecord("Alpha", imgSrv.URL+"/icon.png", map[string]any{
					"painting": imgSrv.URL + "/icon.png",
					"splash":   imgSrv.URL + "/art-wide.png",
				}),
				officialRecord("Bravo", imgSrv.URL+"/icon.png", map[string]any{
					"portrait": imgSrv.URL + "/icon.png",
				}),
				officialRecord("Delta", imgSrv.URL+"/icon.png", map[string]any{
					"painting": imgSrv.URL + "/art-tall.png",
				}),
				officialRecord("Echo", imgSrv.URL+"/icon.png", nil),
				officialRecord("Foxtrot", "", map[string]any{
					"portrait": imgSrv.URL + "/art-tall.png",
				}),
			},
			"total": 5,
		},
	}
	officialJSON, _ := json.Marshal(official)

	fandomSearch, _ := json.Marshal(map[string]any{
		"query": map[string]any{
			"pages": []map[string]any{
				{"title": "File:Bravo Icon.png", "imageinfo": []map[string]any{{"url": imgSrv.URL + "/icon.png"}}},
				{"title": "File:Bravo portrait.png", "imageinfo": []map[string]any{{"url": imgSrv.URL + "/fandom-art.png"}}},
			},
		},
	})
	var fandomSearches atomic.Int32
	httpDo := func(ctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
		if method == http.MethodPost {
			return officialJSON, nil
		}
		if strings.Contains(rawURL, "generator=search") {
			fandomSearches.Add(1)
			return fandomSearch, nil
		}
		return nil, errors.New("no fandom page")
	}

	heroes := []draft.Hero{
		{ID: 1, Name: "Alpha", Avatar: "/seed/a.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 2, Name: "Bravo", Avatar: "/seed/b.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 3, Name: "Charlie", Avatar: "/seed/c.png", Portrait: "/seed/manual.png", PortraitKind: draft.PortraitKindManual},
		{ID: 4, Name: "Delta", Avatar: "/seed/d.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 5, Name: "Echo", Avatar: "/seed/e.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 6, Name: "Foxtrot", Avatar: "", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
	}
	writeHeroes(t, dir, heroes)

	sum, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir:        dir,
		OfficialURL:    "https://official.example/api",
		FandomURL:      "https://fandom.example",
		Client:         client,
		HTTPDo:         httpDo,
		AllowPlainHTTP: true,
		Concurrency:    2,
	})
	if err != nil {
		t.Fatalf("FetchPortraits: %v", err)
	}
	if sum.Total != 6 || sum.Fetched != 4 || sum.Skipped != 1 || sum.Failed != 1 || sum.Missing != 1 {
		t.Fatalf("summary = %+v (warnings=%v)", sum, sum.Warnings)
	}
	if fandomSearches.Load() == 0 {
		t.Fatal("Fandom image search was never queried")
	}
	all := loadHeroes(t, dir)
	byName := map[string]draft.Hero{}
	for _, h := range all {
		byName[h.Name] = h
	}

	alpha := byName["Alpha"]
	if alpha.PortraitKind != draft.PortraitKindArt || alpha.PortraitMissing || alpha.Portrait == "" || alpha.Portrait == "/seed/a.png" {
		t.Fatalf("Alpha = %+v", alpha)
	}
	assertAssetStored(t, dir, alpha.Portrait)
	if alpha.Avatar != "/seed/a.png" {
		t.Fatalf("Alpha existing avatar overwritten: %q", alpha.Avatar)
	}
	// Wide art: cropX 50, cropY 50 (existing crop was 0/0).
	if alpha.CropX != 50 || alpha.CropY != 50 {
		t.Fatalf("Alpha crop = %v,%v, want 50,50", alpha.CropX, alpha.CropY)
	}

	bravo := byName["Bravo"]
	if bravo.PortraitKind != draft.PortraitKindArt || bravo.PortraitMissing || bravo.Portrait == "" {
		t.Fatalf("Bravo Fandom fallback = %+v", bravo)
	}
	assertAssetStored(t, dir, bravo.Portrait)

	charlie := byName["Charlie"]
	if charlie.Portrait != "/seed/manual.png" || charlie.PortraitKind != draft.PortraitKindManual {
		t.Fatalf("manual portrait overwritten: %+v", charlie)
	}

	delta := byName["Delta"]
	if delta.Portrait == "" || delta.PortraitKind != draft.PortraitKindArt || delta.PortraitMissing {
		t.Fatalf("Delta = %+v", delta)
	}
	// Tall art: cropX 50, cropY 20.
	if delta.CropX != 50 || delta.CropY != 20 {
		t.Fatalf("Delta crop = %v,%v, want 50,20", delta.CropX, delta.CropY)
	}

	echo := byName["Echo"]
	if echo.Portrait != "" || !echo.PortraitMissing || echo.PortraitKind != draft.PortraitKindIconFallback {
		t.Fatalf("Echo should stay missing with icon fallback: %+v", echo)
	}

	foxtrot := byName["Foxtrot"]
	if foxtrot.Portrait == "" || foxtrot.Avatar == "" || foxtrot.Avatar == foxtrot.Portrait {
		t.Fatalf("Foxtrot should generate an avatar from missing avatar: %+v", foxtrot)
	}
	assertAssetStored(t, dir, foxtrot.Portrait)
	assertAssetStored(t, dir, foxtrot.Avatar)
	if foxtrot.PortraitKind != draft.PortraitKindArt || foxtrot.PortraitMissing {
		t.Fatalf("Foxtrot kind = %+v", foxtrot)
	}
	if foxtrot.CropX != 50 || foxtrot.CropY != 20 {
		t.Fatalf("Foxtrot crop = %v,%v, want 50,20", foxtrot.CropX, foxtrot.CropY)
	}
	if foxtrot.Img != foxtrot.Avatar {
		t.Fatalf("Foxtrot Img should mirror avatar: img=%q avatar=%q", foxtrot.Img, foxtrot.Avatar)
	}

	// A second run with OnlyMissing skips every fetched art but still retries
	// Echo (missing) and leaves manual Charlie alone.
	beforeHits := hits.snapshot()
	sum2, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir:        dir,
		OnlyMissing:    true,
		OfficialURL:    "https://official.example/api",
		FandomURL:      "https://fandom.example",
		Client:         client,
		HTTPDo:         httpDo,
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatalf("second FetchPortraits: %v", err)
	}
	// Skipped: 4 fetched art + manual Charlie. Echo is retried and fails.
	if sum2.Fetched != 0 || sum2.Skipped != 5 || sum2.Failed != 1 || sum2.Missing != 1 {
		t.Fatalf("OnlyMissing summary = %+v", sum2)
	}
	if got := hits.snapshot(); len(got) != len(beforeHits) {
		t.Fatalf("OnlyMissing downloaded images again: before=%v after=%v", beforeHits, got)
	}
}

type syncHits struct {
	mu  sync.Mutex
	seq []string
}

func (s *syncHits) add(p string) {
	s.mu.Lock()
	s.seq = append(s.seq, p)
	s.mu.Unlock()
}

func (s *syncHits) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seq...)
}

func TestFetchPortraitsNeverOverwritesManualOrEdited(t *testing.T) {
	dir := seedDir(t)
	art := solidPNG(t, 640, 360, color.NRGBA{R: 10, G: 90, B: 140, A: 255})
	imgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(art)
	}))
	defer imgSrv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(imgSrv.Certificate())
	client := netfetch.New(netfetch.Options{AllowPrivate: true, RootCAs: pool, Attempts: 1})

	official := map[string]any{
		"code": 0, "message": "OK",
		"data": map[string]any{
			"records": []map[string]any{
				officialRecord("Manual Hero", "", map[string]any{"portrait": imgSrv.URL + "/portrait.png"}),
				officialRecord("Edited Hero", "", map[string]any{"portrait": imgSrv.URL + "/portrait.png"}),
			},
			"total": 2,
		},
	}
	officialJSON, _ := json.Marshal(official)
	httpDo := func(ctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
		if method == http.MethodPost {
			return officialJSON, nil
		}
		return nil, errors.New("fandom disabled")
	}
	writeHeroes(t, dir, []draft.Hero{
		{ID: 1, Name: "Manual Hero", Avatar: "/seed/m.png", Portrait: "/seed/manual.png", PortraitKind: draft.PortraitKindManual},
		{ID: 2, Name: "Edited Hero", Avatar: "/seed/e.png", Portrait: "/seed/edited.png", PortraitKind: draft.PortraitKindArt, Edited: []string{"portrait"}},
	})

	run := func(force, overwrite bool) *PortraitFetchSummary {
		t.Helper()
		sum, err := FetchPortraits(context.Background(), PortraitFetchOptions{
			DataDir:        dir,
			Force:          force,
			OverwriteEdits: overwrite,
			OfficialURL:    "https://official.example/api",
			FandomURL:      "https://fandom.example",
			Client:         client,
			HTTPDo:         httpDo,
			AllowPlainHTTP: true,
		})
		if err != nil {
			t.Fatalf("FetchPortraits: %v", err)
		}
		return sum
	}
	checkUntouched := func(label string) {
		t.Helper()
		all := loadHeroes(t, dir)
		byName := map[string]draft.Hero{}
		for _, h := range all {
			byName[h.Name] = h
		}
		if h := byName["Manual Hero"]; h.Portrait != "/seed/manual.png" || h.PortraitKind != draft.PortraitKindManual {
			t.Fatalf("%s: manual changed: %+v", label, h)
		}
		if h := byName["Edited Hero"]; h.Portrait != "/seed/edited.png" || !h.IsEdited("portrait") {
			t.Fatalf("%s: edited changed: %+v", label, h)
		}
	}

	// Even with Force, manual portraits and edited portrait fields are kept.
	if sum := run(true, false); sum.Fetched != 0 || sum.Skipped != 2 {
		t.Fatalf("force-only summary = %+v", sum)
	}
	checkUntouched("force without overwrite")

	// Without Force, existing art is skipped regardless.
	if sum := run(false, false); sum.Fetched != 0 || sum.Skipped != 2 {
		t.Fatalf("plain summary = %+v", sum)
	}
	checkUntouched("plain")

	// OverwriteEdits (plus Force for existing art) replaces them.
	sum := run(true, true)
	if sum.Fetched != 2 {
		t.Fatalf("overwrite summary = %+v (warnings=%v)", sum, sum.Warnings)
	}
	all := loadHeroes(t, dir)
	byName := map[string]draft.Hero{}
	for _, h := range all {
		byName[h.Name] = h
	}
	for _, name := range []string{"Manual Hero", "Edited Hero"} {
		h := byName[name]
		if !strings.HasPrefix(h.Portrait, "/assets/") || h.Portrait == "/seed/manual.png" || h.Portrait == "/seed/edited.png" {
			t.Fatalf("%s not overwritten: %+v", name, h)
		}
		assertAssetStored(t, dir, h.Portrait)
	}
}

func TestFetchPortraitsDryRunAndSelected(t *testing.T) {
	dir := seedDir(t)
	official := map[string]any{
		"code": 0, "message": "OK",
		"data": map[string]any{
			"records": []map[string]any{
				officialRecord("One", "", map[string]any{"portrait": "https://cdn.example/one.png"}),
				officialRecord("Two", "", map[string]any{"portrait": "https://cdn.example/two.png"}),
			},
			"total": 2,
		},
	}
	officialJSON, _ := json.Marshal(official)
	httpDo := func(ctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
		if method == http.MethodPost {
			return officialJSON, nil
		}
		return nil, errors.New("fandom disabled")
	}
	writeHeroes(t, dir, []draft.Hero{
		{ID: 1, Name: "One", Avatar: "/seed/1.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 2, Name: "Two", Avatar: "/seed/2.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
	})
	sum, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir: dir, HeroIDs: []int{1}, DryRun: true,
		OfficialURL: "https://official.example/api", FandomURL: "https://fandom.example", HTTPDo: httpDo,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if sum.Total != 1 || sum.Fetched != 1 || !sum.DryRun {
		t.Fatalf("dry-run summary = %+v", sum)
	}
	all := loadHeroes(t, dir)
	for _, h := range all {
		if h.Portrait != "" || !h.PortraitMissing {
			t.Fatalf("dry run modified catalog: %+v", h)
		}
	}
}

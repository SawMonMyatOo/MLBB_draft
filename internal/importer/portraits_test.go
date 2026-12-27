package importer

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/store"
)

// solidPNG encodes a w×h opaque PNG for classifier/store fixtures.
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

type fandomPage struct {
	file string // pageimage file title, e.g. Hero011-portrait.png
	url  string // original image URL
}

// fandomHTTPDo serves the wiki's pageimages API for single-hero lookups. It
// rejects every non-GET request so a test fails loudly if any official API
// call is attempted during portrait fetching.
type fandomHTTPDo struct {
	pages       map[string]fandomPage
	queries     atomic.Int32
	nonGET      atomic.Int32
	badQueries  atomic.Int32
	searchCalls atomic.Int32
}

func (f *fandomHTTPDo) do(ctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
	if method != http.MethodGet {
		f.nonGET.Add(1)
		return nil, fmt.Errorf("unexpected %s %s", method, rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	if q.Get("generator") != "" || q.Get("gsrsearch") != "" {
		f.searchCalls.Add(1)
		return nil, fmt.Errorf("generic file search must not be used: %s", rawURL)
	}
	if q.Get("action") != "query" || q.Get("prop") != "pageimages" || q.Get("piprop") != "original|name" {
		f.badQueries.Add(1)
		return nil, fmt.Errorf("unexpected wiki query: %s", rawURL)
	}
	f.queries.Add(1)
	name := q.Get("titles")
	page, ok := f.pages[name]
	if !ok {
		return []byte(`{"query":{"pages":[]}}`), nil
	}
	orig := map[string]any{"source": page.url}
	env := map[string]any{
		"query": map[string]any{
			"pages": []map[string]any{{
				"title": name, "pageimage": page.file, "original": orig,
			}},
		},
	}
	return json.Marshal(env)
}

func TestFetchPortraitsFandomOnlySingleImage(t *testing.T) {
	dir := seedDir(t)

	iconPNG := solidPNG(t, 256, 256, color.NRGBA{R: 200, G: 30, B: 30, A: 255})
	wideArt := solidPNG(t, 640, 360, color.NRGBA{R: 20, G: 80, B: 160, A: 255})
	// The wiki's canonical Fandom portrait is 240×390; it must classify as
	// portrait art rather than being rejected as a small icon.
	tallArt := solidPNG(t, 240, 390, color.NRGBA{R: 30, G: 140, B: 70, A: 255})

	var hits syncHits
	imgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		switch r.URL.Path {
		case "/alpha.png":
			body = wideArt
		case "/delta.png":
			body = tallArt
		case "/golf.png":
			body = wideArt
		case "/bad-icon.png":
			body = iconPNG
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

	wiki := &fandomHTTPDo{pages: map[string]fandomPage{
		"Alpha":   {"Hero001-portrait.png", imgSrv.URL + "/alpha.png"},
		"Charlie": {"Hero000-portrait.png", imgSrv.URL + "/placeholder.png"},
		"Delta":   {"Hero004-portrait.png", imgSrv.URL + "/delta.png"},
		// The wiki page image exists, but the single file is an icon and is
		// rejected by the classifier. No second candidate may be tried.
		"Echo": {"Hero005-portrait.png", imgSrv.URL + "/bad-icon.png"},
		"Golf": {"Hero007-portrait.png", imgSrv.URL + "/golf.png"},
	}}

	heroes := []draft.Hero{
		{ID: 1, Name: "Alpha", Avatar: "/seed/a.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 2, Name: "Bravo", Avatar: "/seed/b.png", Portrait: "/seed/manual.png", PortraitKind: draft.PortraitKindManual},
		{ID: 3, Name: "Charlie", Avatar: "/seed/c.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 4, Name: "Delta", Avatar: "/seed/d.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 5, Name: "Echo", Avatar: "/seed/e.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 6, Name: "Foxtrot", Avatar: "/seed/f.png", Portrait: "/seed/old-art.png", PortraitKind: draft.PortraitKindArt},
		{ID: 7, Name: "Golf", Avatar: "", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
	}
	writeHeroes(t, dir, heroes)

	sum, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir:        dir,
		FandomURL:      "https://fandom.example",
		Client:         client,
		HTTPDo:         wiki.do,
		AllowPlainHTTP: true,
		Concurrency:    2,
	})
	if err != nil {
		t.Fatalf("FetchPortraits: %v", err)
	}
	if sum.Total != 7 || sum.Fetched != 3 || sum.Skipped != 2 || sum.Failed != 2 || sum.Missing != 2 {
		t.Fatalf("summary = %+v (warnings=%v)", sum, sum.Warnings)
	}
	if wiki.nonGET.Load() != 0 || wiki.badQueries.Load() != 0 || wiki.searchCalls.Load() != 0 {
		t.Fatalf("unexpected requests: nonGET=%d badQueries=%d search=%d", wiki.nonGET.Load(), wiki.badQueries.Load(), wiki.searchCalls.Load())
	}
	// Only heroes that need a fetch ask the wiki (Alpha, Charlie, Delta,
	// Echo, Golf); manual Bravo and existing art Foxtrot are skipped first.
	if got := wiki.queries.Load(); got != 5 {
		t.Fatalf("wiki queries = %d, want 5", got)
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
	if bravo.Portrait != "/seed/manual.png" || bravo.PortraitKind != draft.PortraitKindManual {
		t.Fatalf("manual portrait overwritten: %+v", bravo)
	}

	charlie := byName["Charlie"]
	if charlie.Portrait != "" || !charlie.PortraitMissing || charlie.PortraitKind != draft.PortraitKindIconFallback {
		t.Fatalf("Charlie placeholder portrait must be rejected: %+v", charlie)
	}

	delta := byName["Delta"]
	if delta.Portrait == "" || delta.PortraitKind != draft.PortraitKindArt || delta.PortraitMissing {
		t.Fatalf("Delta = %+v", delta)
	}
	assertAssetStored(t, dir, delta.Portrait)
	// Tall art: cropX 50, cropY 20.
	if delta.CropX != 50 || delta.CropY != 20 {
		t.Fatalf("Delta crop = %v,%v, want 50,20", delta.CropX, delta.CropY)
	}

	echo := byName["Echo"]
	if echo.Portrait != "" || !echo.PortraitMissing || echo.PortraitKind != draft.PortraitKindIconFallback {
		t.Fatalf("Echo icon-classified portrait must be rejected: %+v", echo)
	}
	// Exactly one image was downloaded for Echo; there is no second candidate.
	echoHits := 0
	for _, p := range hits.snapshot() {
		if p == "/bad-icon.png" {
			echoHits++
		}
	}
	if echoHits != 1 {
		t.Fatalf("Echo image downloads = %d, want exactly 1 (all hits: %v)", echoHits, hits.snapshot())
	}

	foxtrot := byName["Foxtrot"]
	if foxtrot.Portrait != "/seed/old-art.png" || foxtrot.PortraitKind != draft.PortraitKindArt {
		t.Fatalf("existing art overwritten without Force: %+v", foxtrot)
	}

	golf := byName["Golf"]
	if golf.Portrait == "" || golf.Avatar == "" || golf.Avatar == golf.Portrait {
		t.Fatalf("Golf should generate an avatar from missing avatar: %+v", golf)
	}
	assertAssetStored(t, dir, golf.Portrait)
	assertAssetStored(t, dir, golf.Avatar)
	if golf.PortraitKind != draft.PortraitKindArt || golf.PortraitMissing {
		t.Fatalf("Golf kind = %+v", golf)
	}
	if golf.Img != golf.Avatar {
		t.Fatalf("Golf Img should mirror avatar: img=%q avatar=%q", golf.Img, golf.Avatar)
	}

	// A second run with OnlyMissing skips every fetched/existing art hero
	// and manual Bravo, but retries the two still-missing heroes.
	beforeHits := hits.snapshot()
	sum2, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir:        dir,
		OnlyMissing:    true,
		FandomURL:      "https://fandom.example",
		Client:         client,
		HTTPDo:         wiki.do,
		AllowPlainHTTP: true,
	})
	if err != nil {
		t.Fatalf("second FetchPortraits: %v", err)
	}
	// Skipped: Alpha, Delta, Golf (art) + Foxtrot (art) + manual Bravo.
	// Charlie/Echo are retried and fail again.
	if sum2.Fetched != 0 || sum2.Skipped != 5 || sum2.Failed != 2 || sum2.Missing != 2 {
		t.Fatalf("OnlyMissing summary = %+v", sum2)
	}
	afterHits := hits.snapshot()
	if len(afterHits) != len(beforeHits)+1 || afterHits[len(afterHits)-1] != "/bad-icon.png" {
		t.Fatalf("OnlyMissing image downloads = %v -> %v, want only Echo retried once", beforeHits, afterHits)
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

	wiki := &fandomHTTPDo{pages: map[string]fandomPage{
		"Manual Hero": {"Hero901-portrait.png", imgSrv.URL + "/manual.png"},
		"Edited Hero": {"Hero902-portrait.png", imgSrv.URL + "/edited.png"},
	}}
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
			FandomURL:      "https://fandom.example",
			Client:         client,
			HTTPDo:         wiki.do,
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
	if wiki.queries.Load() != 0 {
		t.Fatalf("skipped manual/edited heroes must not query the wiki, got %d", wiki.queries.Load())
	}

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
	wiki := &fandomHTTPDo{pages: map[string]fandomPage{
		"One": {"Hero911-portrait.png", "https://static.wiki.example/one.png"},
		"Two": {"Hero912-portrait.png", "https://static.wiki.example/two.png"},
	}}
	writeHeroes(t, dir, []draft.Hero{
		{ID: 1, Name: "One", Avatar: "/seed/1.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
		{ID: 2, Name: "Two", Avatar: "/seed/2.png", PortraitKind: draft.PortraitKindIconFallback, PortraitMissing: true},
	})
	sum, err := FetchPortraits(context.Background(), PortraitFetchOptions{
		DataDir: dir, HeroIDs: []int{1}, DryRun: true,
		FandomURL: "https://fandom.example", HTTPDo: wiki.do,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if sum.Total != 1 || sum.Fetched != 1 || !sum.DryRun {
		t.Fatalf("dry-run summary = %+v", sum)
	}
	if got := wiki.queries.Load(); got != 1 {
		t.Fatalf("dry-run wiki queries = %d, want 1 (selected only)", got)
	}
	if len(wiki.pages) != 2 || wiki.nonGET.Load() != 0 {
		t.Fatalf("unexpected wiki activity")
	}
	all := loadHeroes(t, dir)
	for _, h := range all {
		if h.Portrait != "" || !h.PortraitMissing {
			t.Fatalf("dry run modified catalog: %+v", h)
		}
	}
}

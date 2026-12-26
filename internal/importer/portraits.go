package importer

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"net/http"
	"strings"
	"sync"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/herosource"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/store"
)

// PortraitFetchOptions controls FetchPortraits.
type PortraitFetchOptions struct {
	DataDir string
	// HeroIDs limits the run to selected catalog heroes; nil means all.
	HeroIDs []int
	// OnlyMissing restricts the run to heroes whose portrait is empty or an
	// icon fallback.
	OnlyMissing bool
	// Force re-fetches heroes that already have portrait art.
	Force bool
	// OverwriteEdits also replaces manual portraits and edited portrait
	// fields.
	OverwriteEdits bool
	DryRun         bool
	// OfficialURL/FandomURL override source endpoints (tests / env).
	OfficialURL string
	FandomURL   string
	// Client is the hygiene download client (default netfetch with defaults).
	Client *netfetch.Client
	// AllowPlainHTTP lets tests hit a loopback http server.
	AllowPlainHTTP bool
	// HTTPDo overrides source-list requests (tests injection).
	HTTPDo func(ctx context.Context, method, rawURL string, body []byte) ([]byte, error)
	// Concurrency caps parallel hero fetches (default 4).
	Concurrency int
	Logf        func(format string, args ...any)
}

// PortraitFetchSummary reports the outcome of a portrait fetch run.
type PortraitFetchSummary struct {
	Total    int      `json:"total"`
	Fetched  int      `json:"fetched"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Missing  int      `json:"missing"`
	Changed  int      `json:"changed"`
	Warnings []string `json:"warnings,omitempty"`
	DryRun   bool     `json:"dryRun,omitempty"`
}

func (s *PortraitFetchSummary) warnf(format string, args ...any) {
	if len(s.Warnings) < 50 {
		s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
	}
}

// FetchPortraits fills portrait art for catalog heroes through the fallback
// chain: existing/official ranked art fields -> other official image fields ->
// Fandom wiki images, accepting only images classified as portrait-art. Manual
// portraits and hand-edited portrait fields are never overwritten unless
// OverwriteEdits is set.
func FetchPortraits(ctx context.Context, opts PortraitFetchOptions) (*PortraitFetchSummary, error) {
	if opts.DataDir == "" {
		opts.DataDir = "./data"
	}
	if opts.OfficialURL == "" {
		opts.OfficialURL = OfficialHeroAPIURL
	}
	if opts.FandomURL == "" {
		opts.FandomURL = "https://mobile-legends.fandom.com"
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	if opts.Client == nil {
		opts.Client = netfetch.New(netfetch.Options{})
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	client := &http.Client{Timeout: 20 * time.Second}

	var catalog []draft.Hero
	var st *store.Store
	var err error
	if opts.DryRun {
		catalog, err = readCatalogHeroes(opts.DataDir + "/heroes.json")
		if err != nil {
			return nil, err
		}
	} else {
		st, err = store.Open(opts.DataDir)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		catalog, err = st.LoadHeroes()
		if err != nil {
			return nil, err
		}
	}

	selected := map[int]bool{}
	for _, id := range opts.HeroIDs {
		selected[id] = true
	}

	sum := &PortraitFetchSummary{DryRun: opts.DryRun}
	var storeAssets *assets.Store
	if opts.DryRun {
		storeAssets = assets.New(opts.DataDir+"/assets", 0)
	} else {
		storeAssets = assets.New(st.AssetsDir(), 0).WithDownloader(opts.Client)
	}

	// Lazy source lists shared by all workers.
	var officialOnce, fandomOnce sync.Once
	var officialList, fandomList []herosource.RemoteHero
	loadOfficial := func() []herosource.RemoteHero {
		officialOnce.Do(func() {
			list, ferr := fetchOfficialList(ctx, client, opts)
			if ferr != nil {
				sum.warnf("official hero list unavailable: %v", ferr)
				return
			}
			officialList = list
		})
		return officialList
	}
	loadFandom := func() []herosource.RemoteHero {
		fandomOnce.Do(func() {
			get := func(cctx context.Context, rawURL string) ([]byte, error) {
				if opts.HTTPDo != nil {
					return opts.HTTPDo(cctx, http.MethodGet, rawURL, nil)
				}
				resp, derr := doNetfetch(cctx, opts, rawURL)
				if derr != nil {
					return nil, derr
				}
				return resp.Body, nil
			}
			src := herosource.NewFandom(herosource.Options{BaseURL: opts.FandomURL}, get)
			list, ferr := src.List(ctx)
			if ferr != nil {
				sum.warnf("fandom hero list unavailable: %v", ferr)
				return
			}
			fandomList = list
		})
		return fandomList
	}
	var fandomCandMu sync.Mutex
	fandomCandCache := map[string][]string{}
	loadFandomCandidates := func(name string) []string {
		key := strings.ToLower(strings.TrimSpace(name))
		fandomCandMu.Lock()
		if c, ok := fandomCandCache[key]; ok {
			fandomCandMu.Unlock()
			return c
		}
		fandomCandMu.Unlock()
		get := func(cctx context.Context, rawURL string) ([]byte, error) {
			if opts.HTTPDo != nil {
				return opts.HTTPDo(cctx, http.MethodGet, rawURL, nil)
			}
			resp, derr := doNetfetch(cctx, opts, rawURL)
			if derr != nil {
				return nil, derr
			}
			return resp.Body, nil
		}
		c := herosource.FandomPortraitCandidates(ctx, opts.FandomURL, name, get)
		fandomCandMu.Lock()
		fandomCandCache[key] = c
		fandomCandMu.Unlock()
		return c
	}

	type work struct {
		idx int
		h   draft.Hero
	}
	jobsCh := make(chan work)
	var mu sync.Mutex
	var wg sync.WaitGroup

	skip := func() {
		mu.Lock()
		sum.Skipped++
		mu.Unlock()
	}
	updateCatalog := func(idx int, h draft.Hero, missingOnly bool) (changed bool) {
		mu.Lock()
		defer mu.Unlock()
		old := catalog[idx]
		if missingOnly {
			if old.Portrait == "" && (old.PortraitKind != h.PortraitKind || old.PortraitMissing != h.PortraitMissing) {
				catalog[idx].PortraitKind = h.PortraitKind
				catalog[idx].PortraitMissing = h.PortraitMissing
				sum.Changed++
				return true
			}
			return false
		}
		if old.Portrait != h.Portrait || old.Avatar != h.Avatar || old.PortraitKind != h.PortraitKind ||
			old.PortraitMissing != h.PortraitMissing || old.CropX != h.CropX || old.CropY != h.CropY {
			catalog[idx] = h
			sum.Changed++
			return true
		}
		return false
	}

	process := func(w work) {
		h := w.h
		if h.PortraitKind == draft.PortraitKindManual && !opts.OverwriteEdits {
			skip()
			return
		}
		if h.IsEdited("portrait") && h.Portrait != "" && !opts.OverwriteEdits {
			skip()
			return
		}
		hasArt := h.PortraitKind == draft.PortraitKindArt && h.Portrait != ""
		if hasArt && !opts.Force {
			skip()
			return
		}
		if opts.OnlyMissing && hasArt && !opts.Force {
			skip()
			return
		}

		var candidates []string
		seen := map[string]bool{}
		add := func(u string) {
			u = herosource.NormalizeImageURL(strings.TrimSpace(u))
			if u == "" || seen[u] {
				return
			}
			seen[u] = true
			candidates = append(candidates, u)
		}
		if strings.HasPrefix(h.Portrait, "http://") || strings.HasPrefix(h.Portrait, "https://") {
			add(h.Portrait)
		}
		for _, r := range loadOfficial() {
			if !strings.EqualFold(strings.TrimSpace(r.Name), strings.TrimSpace(h.Name)) {
				continue
			}
			for _, u := range r.PortraitCandidates {
				add(u)
			}
			add(r.PortraitURL)
			break
		}
		for _, u := range loadFandomCandidates(h.Name) {
			add(u)
		}
		for _, r := range loadFandom() {
			if !strings.EqualFold(strings.TrimSpace(r.Name), strings.TrimSpace(h.Name)) {
				continue
			}
			add(r.PortraitURL)
			if r.AvatarURL != r.PortraitURL {
				add(r.AvatarURL)
			}
			break
		}

		if opts.DryRun {
			mu.Lock()
			if len(candidates) > 0 {
				sum.Fetched++
				sum.Changed++
				sum.warnf("dry run: portrait for %s would be fetched", h.Name)
			} else {
				sum.Failed++
				sum.warnf("dry run: no portrait source found for %s", h.Name)
			}
			mu.Unlock()
			return
		}

		var chosen []byte
		for _, rawURL := range candidates {
			resp, derr := doNetfetch(ctx, opts, rawURL)
			if derr != nil {
				continue
			}
			class, cerr := assets.ClassifyImage(resp.Body)
			if cerr != nil || class != assets.ClassPortraitArt {
				continue
			}
			chosen = resp.Body
			break
		}
		if chosen == nil {
			mu.Lock()
			sum.Failed++
			mu.Unlock()
			if h.Portrait == "" {
				mu.Lock()
				sum.Missing++
				mu.Unlock()
				if h.PortraitKind != draft.PortraitKindManual {
					if h.Avatar != "" {
						h.PortraitKind = draft.PortraitKindIconFallback
					}
					h.PortraitMissing = true
				}
				updateCatalog(w.idx, h, true)
			}
			sum.warnf("hero %s: no portrait art found", h.Name)
			return
		}

		stored, serr := storeAssets.SaveBytes(chosen, assets.KindHeroPortrait)
		if serr != nil {
			mu.Lock()
			sum.Failed++
			sum.warnf("hero %s: portrait store failed: %v", h.Name, serr)
			mu.Unlock()
			return
		}
		if h.Avatar == "" || h.Avatar == h.Portrait {
			if res, aerr := assets.AvatarFromPortrait(chosen, 0.5, 0.2); aerr == nil {
				if aurl, aerr2 := storeAssets.SaveBytes(res.Bytes, assets.KindHeroAvatar); aerr2 == nil {
					h.Avatar = aurl
				}
			}
		}
		oldPortrait := h.Portrait
		h.Portrait = stored
		h.PortraitKind = draft.PortraitKindArt
		h.PortraitMissing = false
		h.Img = h.Avatar
		if oldPortrait != stored {
			if (h.CropX == 0 || h.CropX == 50) && (h.CropY == 0 || h.CropY == 50) {
				if cfg, _, derr := image.DecodeConfig(bytes.NewReader(chosen)); derr == nil {
					if cfg.Height > cfg.Width {
						h.CropX, h.CropY = 50, 20
					} else {
						h.CropX, h.CropY = 50, 50
					}
				}
			}
		}
		updateCatalog(w.idx, h, false)
		mu.Lock()
		sum.Fetched++
		mu.Unlock()
		logf("fetched portrait for %s", h.Name)
	}

	wg.Add(opts.Concurrency)
	for i := 0; i < opts.Concurrency; i++ {
		go func() {
			defer wg.Done()
			for w := range jobsCh {
				process(w)
			}
		}()
	}
	for i, h := range catalog {
		if len(selected) > 0 && !selected[h.ID] {
			continue
		}
		sum.Total++
		jobsCh <- work{idx: i, h: h}
	}
	close(jobsCh)
	wg.Wait()

	if !opts.DryRun && sum.Changed > 0 {
		if err := st.SaveHeroes(catalog); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

func doNetfetch(ctx context.Context, opts PortraitFetchOptions, rawURL string) (*netfetch.Response, error) {
	if opts.AllowPlainHTTP || opts.Client.NeedsPrivateBypass() {
		return opts.Client.Do(ctx, netfetch.Request{Method: http.MethodGet, URL: rawURL, AllowPlainHTTP: true})
	}
	return opts.Client.Do(ctx, netfetch.Request{Method: http.MethodGet, URL: rawURL})
}

func fetchOfficialList(ctx context.Context, client *http.Client, opts PortraitFetchOptions) ([]herosource.RemoteHero, error) {
	if opts.HTTPDo != nil {
		body, err := opts.HTTPDo(ctx, http.MethodPost, opts.OfficialURL, []byte(OfficialListBodyForPortraits))
		if err != nil {
			return nil, err
		}
		return herosource.ParseOfficial(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, opts.OfficialURL, strings.NewReader(OfficialListBodyForPortraits))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-lang", "en")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	return herosource.ParseOfficial(body)
}

// OfficialListBodyForPortraits requests the full hero.data object so any
// art field the live API exposes is available to RankImageFields.
const OfficialListBodyForPortraits = herosource.OfficialListBody

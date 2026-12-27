package importer

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"net/http"
	"strings"
	"sync"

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
	// FandomURL overrides the wiki endpoint (tests / env).
	FandomURL string
	// Client is the hygiene download client (default netfetch with defaults).
	Client *netfetch.Client
	// AllowPlainHTTP lets tests hit a loopback http server.
	AllowPlainHTTP bool
	// HTTPDo overrides wiki API requests (tests injection).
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

// FetchPortraits fills portrait art for catalog heroes from the MLBB Fandom
// wiki only. Each hero has exactly one image source: the canonical
// HeroNNN-portrait.png page image (pure default-skin hero art). There is no
// official CDN lookup, no generic wiki file search and no second candidate:
// if that single portrait is missing or rejected by the image classifier, the
// hero stays missing. Manual portraits and hand-edited portrait fields are
// never overwritten unless OverwriteEdits is set.
func FetchPortraits(ctx context.Context, opts PortraitFetchOptions) (*PortraitFetchSummary, error) {
	if opts.DataDir == "" {
		opts.DataDir = "./data"
	}
	if opts.FandomURL == "" {
		opts.FandomURL = herosource.DefaultFandomBaseURL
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

	// One wiki page-image lookup per hero name, cached for the run.
	var fandomMu sync.Mutex
	fandomCache := map[string]string{}
	loadFandomPortrait := func(name string) string {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			return ""
		}
		fandomMu.Lock()
		if u, ok := fandomCache[key]; ok {
			fandomMu.Unlock()
			return u
		}
		fandomMu.Unlock()
		u, _ := herosource.FandomPortrait(ctx, opts.FandomURL, name, get)
		fandomMu.Lock()
		fandomCache[key] = u
		fandomMu.Unlock()
		return u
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

		rawURL := loadFandomPortrait(h.Name)
		if opts.DryRun {
			mu.Lock()
			if rawURL != "" {
				sum.Fetched++
				sum.Changed++
				sum.warnf("dry run: Fandom portrait for %s would be fetched", h.Name)
			} else {
				sum.Failed++
				if h.Portrait == "" {
					sum.Missing++
				}
				sum.warnf("dry run: no canonical Fandom portrait for %s", h.Name)
			}
			mu.Unlock()
			return
		}

		var chosen []byte
		rejectReason := "no canonical Fandom portrait (HeroNNN-portrait.png) found"
		if rawURL != "" {
			body, derr := assets.DownloadImageWithClient(ctx, opts.Client, rawURL, 0, opts.AllowPlainHTTP || opts.Client.NeedsPrivateBypass())
			if derr != nil {
				rejectReason = "Fandom portrait download failed: " + derr.Error()
			} else if class, cerr := assets.ClassifyImage(body); cerr != nil || class != assets.ClassPortraitArt {
				rejectReason = "Fandom portrait is not pure hero art"
			} else {
				chosen = body
			}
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
			sum.warnf("hero %s: %s", h.Name, rejectReason)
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
		logf("fetched Fandom portrait for %s", h.Name)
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

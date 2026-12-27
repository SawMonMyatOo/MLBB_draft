package api

import (
	"context"
	"net/http"
	"os"
	"strings"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/herosource"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/store"
)

// HeroSourceConfigFromEnv reads the hero source configuration. The official
// credentials (appId, sourceId, authorization) are copied from the browser
// dev-tools Network tab on https://www.mobilelegends.com/hero; they rotate,
// so they are configuration and never compiled in.
func HeroSourceConfigFromEnv() HeroSourceConfig {
	return HeroSourceConfig{
		APIBaseURL:    strings.TrimSpace(os.Getenv("MLBB_API_BASE_URL")),
		APIAppID:      strings.TrimSpace(os.Getenv("MLBB_API_APP_ID")),
		APISourceIDs:  strings.TrimSpace(os.Getenv("MLBB_API_SOURCE_IDS")),
		APIAuth:       strings.TrimSpace(os.Getenv("MLBB_API_AUTHORIZATION")),
		FandomBaseURL: strings.TrimSpace(os.Getenv("MLBB_FANDOM_BASE_URL")),
	}
}

// SourceFor builds one adapter for the CLI (no HTTP override).
func SourceFor(cfg HeroSourceConfig, kind herosource.SourceKind, httpDo func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error)) herosource.HeroSource {
	if httpDo == nil {
		httpDo = assetsSharedHTTP
	}
	switch kind {
	case herosource.KindFandom:
		return herosource.NewFandom(herosource.Options{BaseURL: cfg.FandomBaseURL}, func(ctx context.Context, rawURL string) ([]byte, error) {
			return httpDo(ctx, http.MethodGet, rawURL, nil, http.Header{})
		})
	default:
		return herosource.NewOfficial(herosource.Options{
			BaseURL: cfg.APIBaseURL, AppID: cfg.APIAppID, ActID: cfg.APISourceIDs, Auth: cfg.APIAuth,
		}, func(ctx context.Context, rawURL string, body []byte) ([]byte, error) {
			h := http.Header{}
			h.Set("authorization", cfg.APIAuth)
			h.Set("x-appid", cfg.APIAppID)
			h.Set("x-actid", cfg.APISourceIDs)
			h.Set("x-lang", "en")
			h.Set("referer", "https://www.mobilelegends.com/")
			h.Set("Content-Type", "application/json;charset=UTF-8")
			return httpDo(ctx, http.MethodPost, rawURL, body, h)
		})
	}
}

// EnrichDiffWithFandomImages replaces remote hero image URLs in a diff with
// Fandom-only URLs before an import downloads them. Hero metadata still comes
// from whichever source was selected; images always come from the wiki.
func EnrichDiffWithFandomImages(ctx context.Context, cfg HeroSourceConfig, diff *herosource.Diff) []string {
	return herosource.EnrichDiffWithFandomImages(ctx, cfg.FandomBaseURL, diff, func(cctx context.Context, rawURL string) ([]byte, error) {
		return assetsSharedHTTP(cctx, http.MethodGet, rawURL, nil, http.Header{})
	})
}

// EnrichDiffWithFandomImagesOnly is the selected-rows variant used by the
// admin import endpoint.
func EnrichDiffWithFandomImagesOnly(ctx context.Context, cfg HeroSourceConfig, diff *herosource.Diff, only map[string]bool) []string {
	return herosource.EnrichDiffWithFandomImagesOnly(ctx, cfg.FandomBaseURL, diff, only, func(cctx context.Context, rawURL string) ([]byte, error) {
		return assetsSharedHTTP(cctx, http.MethodGet, rawURL, nil, http.Header{})
	})
}

// OptimizeDataDir recompresses the assets of a data directory offline (the
// `mlbb-draft optimize` command). It never talks to a running server.
func OptimizeDataDir(ctx context.Context, dataDir string, dryRun bool, logf func(string, ...any)) (OptimizeResult, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return OptimizeResult{}, err
	}
	defer st.Close()
	if !dryRun {
		defer st.Flush()
	}
	state, err := st.LoadState()
	if err != nil {
		return OptimizeResult{}, err
	}
	heroes, err := st.LoadHeroes()
	if err != nil {
		return OptimizeResult{}, err
	}
	spells, err := st.LoadSpells()
	if err != nil {
		return OptimizeResult{}, err
	}
	pipe := assets.New(st.AssetsDir(), 0).WithKeepOriginals(assets.KeepOriginals())
	refs := []assets.Ref{}
	stateCopy := state.Clone()
	refs = append(refs, assets.StateRefs(&stateCopy, nil)...)
	heroCopy := append([]draft.Hero(nil), heroes...)
	spellCopy := append([]draft.Spell(nil), spells...)
	refs = append(refs, assets.HeroRefs(heroCopy, nil)...)
	refs = append(refs, assets.SpellRefs(spellCopy, nil)...)
	kindOf := assets.KindForURL(refs)
	before := pipe.Stats()
	logf("scanning %d stored images (%s) with the %s encoder…", before.Files, humanBytes(before.TotalBytes), assets.ActiveEncoderName())
	var remap map[string]string
	var removed int
	if dryRun {
		remap, _, removed, err = pipe.PreviewReoptimize(kindOf, pipe)
	} else {
		remap, _, removed, err = pipe.Reoptimize(kindOf)
	}
	if err != nil {
		return OptimizeResult{}, err
	}
	res := OptimizeResult{DryRun: dryRun, Encoder: assets.ActiveEncoderName(), Removed: removed, Changed: countChanges(remap)}
	if dryRun {
		res.BeforeFiles, res.BeforeBytes = before.Files, before.TotalBytes
		res.AfterFiles = res.BeforeFiles
		res.AfterBytes = res.BeforeBytes - previewSavings(pipe, remap)
	} else {
		assets.StateRefs(&state, remap)
		assets.HeroRefs(heroes, remap)
		assets.SpellRefs(spells, remap)
		if err := st.SaveHeroes(heroes); err != nil {
			return OptimizeResult{}, err
		}
		if err := st.SaveSpells(spells); err != nil {
			return OptimizeResult{}, err
		}
		if err := st.SaveState(state); err != nil {
			return OptimizeResult{}, err
		}
		if err := st.Flush(); err != nil {
			return OptimizeResult{}, err
		}
		after := pipe.Stats()
		res.BeforeFiles, res.BeforeBytes = before.Files, before.TotalBytes
		res.AfterFiles, res.AfterBytes = after.Files, after.TotalBytes
	}
	res.SavedBytes = res.BeforeBytes - res.AfterBytes
	if res.BeforeBytes > 0 {
		res.SavedPct = float64(res.SavedBytes) / float64(res.BeforeBytes) * 100
	}
	return res, nil
}

// assetsSharedHTTP is the production outbound client with every hygiene rule
// (shared 4-way concurrency limit, HTTPS only, SSRF checks, retries).
func assetsSharedHTTP(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error) {
	resp, err := netfetch.Shared().Do(ctx, netfetch.Request{
		Method: method, URL: rawURL, Body: body, Header: header, MaxByte: 16 << 20,
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

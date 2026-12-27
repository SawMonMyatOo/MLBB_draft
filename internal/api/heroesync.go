package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/herosource"
	"mlbb-draft/internal/jobs"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/sse"
)

// HeroSourceConfig is the optional configuration of the hero data sources.
// Every field can be provided by env (see cmd): the values copied from the
// official site's dev-tools rotate, so they are never hardcoded.
type HeroSourceConfig struct {
	// Official API credentials (mobilelegends.com/hero dev-tools).
	APIBaseURL   string `json:"apiBaseUrl"`
	APIAppID     string `json:"apiAppId"`
	APISourceIDs string `json:"apiSourceIds"`
	APIAuth      string `json:"apiAuth"`
	// Fandom covers names and portraits when the official API is not
	// configured.
	FandomBaseURL string `json:"fandomBaseUrl"`
}

// Configured reports whether the official API has its credentials.
func (c HeroSourceConfig) OfficialConfigured() bool {
	return strings.TrimSpace(c.APIAppID) != "" && strings.TrimSpace(c.APISourceIDs) != "" &&
		strings.TrimSpace(c.APIAuth) != ""
}

// HeroAvailability is what the background check (startup, then every 24 h)
// found, and what the admin header badge shows.
type HeroAvailability struct {
	Status    string `json:"status"` // unknown | ok | offline | not-configured
	Source    string `json:"source"`
	New       int    `json:"new"`
	Updated   int    `json:"updated"`
	CheckedAt int64  `json:"checkedAt"`
	Error     string `json:"error,omitempty"`
	// Diff is the last computed comparison (cleared when offline).
	Diff *herosource.Diff `json:"diff,omitempty"`
}

func (s *Service) heroAvailabilityPath() string {
	return filepath.Join(s.st.Dir(), "hero-check.json")
}

// HeroAvailability returns the last check result.
func (s *Service) HeroAvailability() HeroAvailability {
	s.heroCheckMu.Lock()
	defer s.heroCheckMu.Unlock()
	return s.heroAvail
}

func (s *Service) loadHeroAvailability() {
	raw, err := os.ReadFile(s.heroAvailabilityPath())
	if err != nil {
		return
	}
	var a HeroAvailability
	if json.Unmarshal(raw, &a) == nil {
		s.heroAvail = a
	}
}

func (s *Service) saveHeroAvailability(a HeroAvailability) {
	// Strip the (large) diff from the persisted copy: the next check
	// recomputes it.
	persisted := a
	persisted.Diff = nil
	persisted.New = 0
	if b, err := json.Marshal(persisted); err == nil {
		_ = os.WriteFile(s.heroAvailabilityPath(), b, 0o644)
	}
}

// sourceHTTP adapts a function (tests) or the hygiene client to the
// herosource expectations.
func (s *Service) sourceHTTP() func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error) {
	if s.heroHTTP != nil {
		return s.heroHTTP
	}
	client := s.heroNet
	if client == nil {
		client = netfetch.New(netfetch.Options{MaxBytes: 16 << 20})
	}
	return func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error) {
		resp, err := client.Do(ctx, netfetch.Request{Method: method, URL: rawURL, Body: body, Header: header, MaxByte: 16 << 20})
		if err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
}

// Sources returns the adapters in preference order.
func (s *Service) Sources() map[herosource.SourceKind]herosource.HeroSource {
	do := s.sourceHTTP()
	official := herosource.NewOfficial(herosource.Options{
		BaseURL: s.sources.APIBaseURL,
		AppID:   s.sources.APIAppID,
		ActID:   s.sources.APISourceIDs,
		Auth:    s.sources.APIAuth,
	}, func(ctx context.Context, rawURL string, body []byte) ([]byte, error) {
		h := http.Header{}
		if s.sources.APIAuth != "" {
			h.Set("authorization", s.sources.APIAuth)
		}
		h.Set("x-appid", s.sources.APIAppID)
		h.Set("x-actid", s.sources.APISourceIDs)
		h.Set("x-lang", "en")
		h.Set("referer", "https://www.mobilelegends.com/")
		h.Set("Content-Type", "application/json;charset=UTF-8")
		h.Set("Accept", "application/json")
		return do(ctx, http.MethodPost, rawURL, body, h)
	})
	fandom := herosource.NewFandom(herosource.Options{BaseURL: s.sources.FandomBaseURL},
		func(ctx context.Context, rawURL string) ([]byte, error) {
			return do(ctx, http.MethodGet, rawURL, nil, http.Header{})
		})
	return map[herosource.SourceKind]herosource.HeroSource{
		herosource.KindOfficial: official,
		herosource.KindFandom:   fandom,
	}
}

// pickSource returns the adapter for kind, or an explanatory error.
func (s *Service) pickSource(kind herosource.SourceKind) (herosource.HeroSource, error) {
	src, ok := s.Sources()[kind]
	if !ok || src == nil {
		return nil, fmt.Errorf("%w: unknown hero source %q", ErrBadRequest, kind)
	}
	if kind == herosource.KindOfficial {
		if o, ok := src.(*herosource.Official); ok && !o.Configured() {
			return nil, fmt.Errorf("%w: the official feed needs MLBB_API_APP_ID, MLBB_API_SOURCE_IDS and MLBB_API_AUTHORIZATION", ErrBadRequest)
		}
	}
	return src, nil
}

// CheckHeroes downloads the source list and computes the diff. It is used by
// the Sync Heroes modal (job) and by the daily background check.
func (s *Service) CheckHeroes(ctx context.Context, kind herosource.SourceKind) (herosource.Diff, error) {
	src, err := s.pickSource(kind)
	if err != nil {
		return herosource.Diff{}, err
	}
	list, err := src.List(ctx)
	if err != nil {
		return herosource.Diff{}, err
	}
	// Discover role/lane icons from the real official response (failures are
	// silent: uploaded icons and bundled fallbacks keep working).
	if o, ok := src.(*herosource.Official); ok {
		s.discoverRoleIconsFromOfficial(ctx, o.RoleIconCandidates())
	}
	s.catalogMu.RLock()
	heroes := append([]draft.Hero(nil), s.heroes...)
	s.catalogMu.RUnlock()
	return herosource.BuildDiff(kind, list, heroes), nil
}

// refreshAvailability runs the background check and stores/broadcasts it.
func (s *Service) refreshAvailability() HeroAvailability {
	kind := herosource.KindOfficial
	if !s.sources.OfficialConfigured() {
		kind = herosource.KindFandom
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := HeroAvailability{Source: string(kind), CheckedAt: time.Now().UnixMilli()}
	diff, err := s.CheckHeroes(ctx, kind)
	if err != nil {
		if errors.Is(err, netfetch.ErrBlocked) || isNetworkError(err) {
			a.Status = "offline"
		} else if errors.Is(err, ErrBadRequest) {
			a.Status = "not-configured"
		} else {
			a.Status = "offline"
		}
		a.Error = err.Error()
	} else {
		a.Status = "ok"
		n, u, _, _ := diff.Counts()
		a.New, a.Updated = n, u
		a.Diff = &diff
	}
	s.heroCheckMu.Lock()
	s.heroAvail = a
	s.heroCheckMu.Unlock()
	s.saveHeroAvailability(a)
	s.broadcastHeroes()
	return a
}

func isNetworkError(err error) bool {
	var se *netfetch.StatusError
	if errors.As(err, &se) {
		return false
	}
	return true
}

// broadcastHeroes sends the availability badge over SSE.
func (s *Service) broadcastHeroes() {
	payload, _ := json.Marshal(struct {
		HeroesAvailable map[string]any `json:"heroesAvailable"`
	}{s.HeroAvailabilityPublic()})
	s.hub.Broadcast(sseHeroesEvent(payload))
}

// StartHeroWatcher runs the check on startup and then every 24 h. It never
// blocks startup and never fails the server. When AUTO_IMPORT_HEROES is on,
// new heroes are imported automatically (toast + catalog broadcast).
func (s *Service) StartHeroWatcher(ctx context.Context) {
	go func() {
		// Small delay so the first page load is not competing with the
		// network round-trip.
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		s.heroWatcherPass(ctx)
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-t.C:
				s.heroWatcherPass(ctx)
			}
		}
	}()
}

func (s *Service) heroWatcherPass(ctx context.Context) {
	a := s.refreshAvailability()
	if a.Status != "ok" || a.New == 0 {
		return
	}
	s.log.Info("hero check", "source", a.Source, "new", a.New, "updated", a.Updated)
	if !s.autoImport {
		s.broadcastSwapToast(s.Revision(), fmt.Sprintf("%d new heroes available", a.New), false)
		return
	}
	// AUTO_IMPORT_HEROES=true: import the new rows with images.
	kind := herosource.SourceKind(a.Source)
	syncMu.Lock()
	defer syncMu.Unlock()
	if _, err := s.StartHeroSync(kind, true, false); err != nil {
		s.log.Warn("auto hero import", "err", err)
	}
}

var syncMu sync.Mutex

// HeroSyncRequest asks for a background sync job.
type HeroSyncRequest struct {
	Source         herosource.SourceKind `json:"source"`
	OverwriteEdits bool                  `json:"overwriteEdits"`
	Only           []string              `json:"only"`
	FetchImages    bool                  `json:"fetchImages"`
}

// StartHeroSync starts a background job and returns its id. progress:
// checking (determinate by page) → downloading images → applying.
func (s *Service) StartHeroSync(kind herosource.SourceKind, fetchImages, overwrite bool) (string, error) {
	if s.jobs.Active("hero-sync") {
		return "", fmt.Errorf("%w: a hero sync is already running", ErrConflict)
	}
	if _, err := s.pickSource(kind); err != nil {
		return "", err
	}
	jobID := s.jobs.StartFor("", "hero-sync", func(jobID string, update jobs.Update) {
		update(jobs.Progress{Message: "Checking the " + string(kind) + " source…"})
		diff, err := s.CheckHeroes(context.Background(), kind)
		if err != nil {
			s.jobs.Fail(jobID, err.Error())
			return
		}
		n, u, _, _ := diff.Counts()
		update(jobs.Progress{Message: fmt.Sprintf("Found %d new, %d updated", n, u), Done: 1, Total: 3})
		// Image downloads run through the same hygiene client with the
		// shared 4-way concurrency limit.
		resolve := s.heroImageResolver(context.Background())
		s.catalogMu.RLock()
		heroes := append([]draft.Hero(nil), s.heroes...)
		s.catalogMu.RUnlock()
		only := map[string]bool(nil)
		if len(diff.New)+len(diff.Updated) == 1 {
			only = map[string]bool{}
			for _, r := range diff.New {
				only[r.Remote.ID] = true
			}
			for _, r := range diff.Updated {
				only[r.Remote.ID] = true
			}
		}
		// Images come from the Fandom wiki only, even when metadata was
		// checked against the official feed.
		var imageWarnings []string
		if fetchImages {
			update(jobs.Progress{Message: "Resolving Fandom portraits…", Done: 1, Total: 3})
			imageWarnings = s.enrichDiffWithFandomImages(context.Background(), &diff, only)
		}
		out, res := herosource.Apply(diff, heroes, herosource.ImportOptions{
			OverwriteEdits:  overwrite,
			FetchImages:     fetchImages,
			ResolveImageURL: resolve,
			Only:            only,
		})
		res.Warnings = append(imageWarnings, res.Warnings...)
		update(jobs.Progress{Message: "Saving the catalog…", Done: 2, Total: 3})
		if err := s.st.SaveHeroes(out); err != nil {
			s.jobs.Fail(jobID, err.Error())
			return
		}
		s.catalogMu.Lock()
		s.heroes = out
		s.catalogMu.Unlock()
		if len(res.Remap) > 0 {
			s.rewriteHeroImageRefs(res.Remap)
		}
		s.catalogChangedLocked("heroes", catalogPayload("heroes", out, nil))
		// Refresh the availability badge from the new catalog.
		a := s.refreshAvailability()
		_ = a
		s.jobs.SetResult(jobID, map[string]any{
			"added": res.Added, "updated": res.Updated, "imagesStored": res.ImagesStored,
			"warnings": res.Warnings,
		})
	})
	return jobID, nil
}

// enrichDiffWithFandomImages rewrites the diff's image URLs so a sync only
// ever downloads hero images from the Fandom wiki. It returns non-fatal
// warnings (icons unavailable, hero has no canonical portrait).
func (s *Service) enrichDiffWithFandomImages(ctx context.Context, diff *herosource.Diff, only map[string]bool) []string {
	do := s.sourceHTTP()
	return herosource.EnrichDiffWithFandomImagesOnly(ctx, s.sources.FandomBaseURL, diff, only, func(cctx context.Context, rawURL string) ([]byte, error) {
		return do(cctx, http.MethodGet, rawURL, nil, http.Header{})
	})
}

// heroImageResolver downloads hero art through the shared hygiene client
// (or the test client) and stores it with the avatar/portrait limits.
func (s *Service) heroImageResolver(ctx context.Context) func(url, imgKind string) (string, error) {
	return func(rawURL, imgKind string) (string, error) {
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		k := assets.KindHeroAvatar
		if imgKind == "portrait" {
			k = assets.KindHeroPortrait
		}
		if s.heroNet != nil {
			return assets.New(s.assets.Dir(), 0).WithDownloader(s.heroNet).ImportURL(cctx, rawURL, k)
		}
		return s.assets.ImportURL(cctx, rawURL, k)
	}
}

// storeDiff remembers the last computed diff for the import endpoint.
func (s *Service) storeDiff(d herosource.Diff) {
	a := s.HeroAvailability()
	a.Diff = &d
	a.Source = string(d.Source)
	a.Status = "ok"
	a.New = len(d.New)
	a.Updated = len(d.Updated)
	a.CheckedAt = time.Now().UnixMilli()
	s.heroCheckMu.Lock()
	s.heroAvail = a
	s.heroCheckMu.Unlock()
}

// ImportResult is what ApplyHeroDiff reports to the admin.
type ImportResult struct {
	Added        int      `json:"added"`
	Updated      int      `json:"updated"`
	Skipped      int      `json:"skipped"`
	ImagesStored int      `json:"imagesStored"`
	Warnings     []string `json:"warnings"`
}

// ApplyHeroDiff merges selected diff rows into the catalog, persists and
// broadcasts one catalog change.
func (s *Service) ApplyHeroDiff(diff herosource.Diff, only []string, overwrite, fetchImages, async bool) (ImportResult, error) {
	sel := map[string]bool(nil)
	if len(only) > 0 {
		sel = map[string]bool{}
		for _, id := range only {
			sel[id] = true
		}
	}
	var resolve func(url, kind string) (string, error)
	var imageWarnings []string
	if fetchImages {
		resolve = s.heroImageResolver(context.Background())
		imageWarnings = s.enrichDiffWithFandomImages(context.Background(), &diff, sel)
	}
	s.catalogMu.RLock()
	heroes := append([]draft.Hero(nil), s.heroes...)
	s.catalogMu.RUnlock()
	out, res := herosource.Apply(diff, heroes, herosource.ImportOptions{
		OverwriteEdits:  overwrite,
		FetchImages:     fetchImages,
		ResolveImageURL: resolve,
		Only:            sel,
	})
	if err := s.st.SaveHeroes(out); err != nil {
		return ImportResult{}, err
	}
	s.mu.Lock()
	s.catalogMu.Lock()
	s.heroes = out
	s.catalogMu.Unlock()
	s.catalogChangedLocked("heroes", catalogPayload("heroes", out, nil))
	s.mu.Unlock()
	return ImportResult{
		Added: res.Added, Updated: res.Updated, Skipped: res.Skipped,
		ImagesStored: res.ImagesStored, Warnings: append(imageWarnings, res.Warnings...),
	}, nil
}

// rewriteHeroImageRefs points pick locks at the new stored hero images when
// the legacy field Img was the only reference (locks store IDs, not URLs, so
// this is a no-op today but keeps the invariant explicit).
func (s *Service) rewriteHeroImageRefs(remap map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = remap
}

// HeroDiffFor returns the last computed diff for the admin modal.
func (s *Service) HeroDiffFor(kind herosource.SourceKind) (herosource.Diff, bool) {
	a := s.HeroAvailability()
	if a.Diff != nil && herosource.SourceKind(a.Source) == kind {
		return *a.Diff, true
	}
	return herosource.Diff{}, false
}

// Jobs exposes the registry.
func (s *Service) Jobs() *jobs.Registry { return s.jobs }

// sseHeroesEvent wraps the availability payload as a "heroes" event so the
// shared store refreshes the catalog and reads the badge from state.
func sseHeroesEvent(payload []byte) sse.Event {
	return sse.Event{Name: "heroesAvailable", Data: payload}
}

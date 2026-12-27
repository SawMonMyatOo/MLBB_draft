package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/jobs"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/screen"
	"mlbb-draft/internal/sse"
	"mlbb-draft/internal/store"
	"mlbb-draft/seed"
)

// Team aliases keep the swap helpers short.
type Team = draft.Team

var (
	ErrBadRequest = errors.New("bad request")
	ErrConflict   = errors.New("conflict")
)

var (
	heroRoles = map[string]bool{
		"Fighter": true, "Mage": true, "Marksman": true,
		"Assassin": true, "Tank": true, "Support": true,
	}
	heroTiers     = map[string]bool{"S": true, "A": true, "B": true, "C": true}
	playerRoles   = map[string]bool{"EXP": true, "Jungle": true, "Mid": true, "Gold": true, "Roam": true, "Custom": true}
	heroLaneNames = map[string]bool{"EXP": true, "Jungle": true, "Mid": true, "Gold": true, "Roam": true}
)

type ServiceConfig struct {
	DataDir     string
	MaxUploadMB int
	Logger      *slog.Logger
	// Web is the embedded site (web.Site()). When set, the bundled hero and
	// spell artwork under seed/ is imported into DATA_DIR/assets on first
	// start, so a fresh install has real images with no network access.
	Web fs.FS
	// Hero source configuration (all optional; the adapters report
	// ErrNotConfigured until the official credentials are set).
	Sources HeroSourceConfig
	// AutoImportHeroes imports new heroes automatically after a background
	// check (AUTO_IMPORT_HEROES=true). Default false.
	AutoImportHeroes bool
	// HeroHTTP is the outbound client used by hero sources (tests pass a
	// client bound to an httptest server). Nil builds the hygiene client.
	HeroHTTP func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error)
	// HeroNetwork optionally replaces the client used for hero image
	// downloads (tests point it at an httptest TLS server).
	HeroNetwork *netfetch.Client
	// ScreenClock overrides the clock used by the /screen countdown (tests).
	ScreenClock screen.Clock
}

// Service owns the engine, store, asset pipeline, SSE hub and scheduler. All
// mutations are serialized here so revision order equals broadcast order.
type Service struct {
	mu     sync.Mutex
	eng    *draft.Engine
	st     *store.Store
	hub    *sse.Hub
	assets *assets.Store
	log    *slog.Logger

	catalogMu sync.RWMutex
	heroes    []draft.Hero
	spells    []draft.Spell

	web       fs.FS
	maxUpload int64
	wake      chan struct{}
	closed    chan struct{}
	runDone   chan struct{}
	closeOnce sync.Once

	// Hero source sync: adapters, job registry, the last check result and
	// the swap-undo snapshot.
	jobs        *jobs.Registry
	sources     HeroSourceConfig
	heroHTTP    func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error)
	heroNet     *netfetch.Client
	autoImport  bool
	heroCheckMu sync.Mutex
	heroAvail   HeroAvailability
	swapMu      sync.Mutex
	swapUndo    *swapSnapshot
	lastSyncMu  sync.Mutex
	lastSyncAt  time.Time

	// Broadcast frame (frame.json) and Media Library (media.json). Lock order
	// is always mu → frameMu → mediaMu; nothing holding frameMu or mediaMu
	// takes s.mu.
	frameMu        sync.Mutex
	frame          frameState
	cameraMu       sync.Mutex
	cameraStatus   map[string]CameraFeedStatus
	cameraStatusAt map[string]time.Time
	mediaMu        sync.Mutex
	media          mediaState
	lastGameN      int
	// autoHideHeads is an atomic mirror of Settings.AutoHideHeadsSec so
	// frameMu holders can start the auto-hide timer without taking s.mu.
	autoHideHeads atomic.Int64
	// /screen countdown clock and default timezone (config TZ).
	screenClock     screen.Clock
	screenTZ        string
	renditionCache  sync.Map
	portraitMu      sync.Mutex
	portraitRunning bool
	lastDraftStatus string
	lastDraftLocks  int
	lastGameRaw     int
}

// settingsSchemaVersion is the current layout of the persisted settings. It
// is informational: on-stream toggles are defaulted through the raw-JSON
// presence check in draft.applySettingsRaw.
const settingsSchemaVersion = 2

// swapSnapshot is the exact pair of team objects captured before a swap, so
// Undo can restore them byte for byte.
type swapSnapshot struct {
	Blue Team  `json:"blue"`
	Red  Team  `json:"red"`
	At   int64 `json:"at"`
}

type snapshotPayload struct {
	State           draft.State    `json:"state"`
	Heroes          []draft.Hero   `json:"heroes"`
	Spells          []draft.Spell  `json:"spells"`
	HeroesAvailable map[string]any `json:"heroesAvailable,omitempty"`
}

func NewService(ctx context.Context, cfg ServiceConfig) (*Service, error) {
	return NewServiceWith(ctx, cfg, nil)
}

// NewServiceWith also reports the active image encoder (startup log).
func NewServiceWith(ctx context.Context, cfg ServiceConfig, onReady func(*Service)) (*Service, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	heroes, err := st.LoadHeroes()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	spells, err := st.LoadSpells()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	if len(spells) == 0 {
		spells = seed.Spells()
	}
	maxMB := cfg.MaxUploadMB
	if maxMB <= 0 {
		maxMB = 5
	}
	s := &Service{
		st:             st,
		hub:            sse.NewHub(256),
		assets:         assets.New(st.AssetsDir(), int64(maxMB)<<20),
		cameraStatus:   map[string]CameraFeedStatus{},
		cameraStatusAt: map[string]time.Time{},
		log:            cfg.Logger,
		heroes:         heroes,
		spells:         spells,
		web:            cfg.Web,
		maxUpload:      int64(maxMB) << 20,
		wake:           make(chan struct{}, 1),
		closed:         make(chan struct{}),
		runDone:        make(chan struct{}),
		sources:        cfg.Sources,
		heroHTTP:       cfg.HeroHTTP,
		heroNet:        cfg.HeroNetwork,
		autoImport:     cfg.AutoImportHeroes,
		screenClock:    cfg.ScreenClock,
		screenTZ:       strings.TrimSpace(os.Getenv("TZ")),
	}
	if s.screenTZ == "" {
		s.screenTZ = "Asia/Bangkok"
	}
	s.jobs = jobs.NewRegistry(func(j jobs.Job) { s.broadcastJob(j) })
	s.loadHeroAvailability()
	state, err := st.LoadState()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	eng := s.newEngine(state)
	eng.Recover(time.Now())
	s.eng = eng
	applyRenditionSizes(state.Settings.RenditionSizesJSON)
	s.recoverScreenLocked()
	s.lastGameN = state.Tournament.DisplayGameNumber()
	s.lastGameRaw = state.Tournament.GameNumber()
	s.lastDraftStatus = state.Draft.Status
	s.lastDraftLocks = stateLockCount(state)
	s.autoHideHeads.Store(int64(state.Settings.AutoHideHeadsSec))
	if err := s.loadMediaLibrary(); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := s.loadFrameState(); err != nil {
		_ = st.Close()
		return nil, err
	}
	// Bundled artwork: a fresh install imports it; an existing data directory
	// repairs images that a new build replaced (seed-art version stamp).
	s.ImportBundledAssets(ctx, cfg.Web)
	if err := st.SaveState(eng.Snapshot()); err != nil {
		_ = st.Close()
		return nil, err
	}
	go s.hub.Run(ctx)
	go s.run(ctx)
	if onReady != nil {
		onReady(s)
	}
	return s, nil
}

func (s *Service) newEngine(st draft.State) *draft.Engine {
	return draft.New(draft.SystemClock{}, st,
		draft.WithKnownHero(s.knownHero),
		draft.WithKnownSpell(s.knownSpell),
		draft.WithAvailableHeroes(s.heroIDs),
	)
}

func (s *Service) knownSpell(id string) bool {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	for i := range s.spells {
		if s.spells[i].ID == id {
			return true
		}
	}
	return false
}

func (s *Service) knownHero(id int) bool {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	for i := range s.heroes {
		if s.heroes[i].ID == id {
			return true
		}
	}
	return false
}

func (s *Service) heroIDs() []int {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	out := make([]int, len(s.heroes))
	for i := range s.heroes {
		out[i] = s.heroes[i].ID
	}
	return out
}

func (s *Service) MaxUploadBytes() int64 { return s.maxUpload }

func (s *Service) Hub() *sse.Hub { return s.hub }

func (s *Service) AssetsDir() string { return s.assets.Dir() }

// SaveImageBytes optimizes an uploaded image for kind and stores it.
func (s *Service) SaveImageBytes(b []byte, kind assets.Kind) (string, error) {
	return s.storeImageBytes(b, kind)
}

// SavePlayerHead crops an uploaded/player photo around fx/fy and stores the
// exact 256x256 WebP cutout (<= 20 KB).
func (s *Service) SavePlayerHead(b []byte, fx, fy float64) (string, error) {
	if len(b) == 0 {
		return "", fmt.Errorf("%w: empty file", assets.ErrUnsupported)
	}
	res, err := assets.OptimizePlayerHead(b, fx, fy)
	if err != nil {
		return "", err
	}
	return s.assets.StoreResult(res)
}

// PhotoBytes reads a stored photo so a head crop can be regenerated from it.
func (s *Service) PhotoBytes(url string) ([]byte, error) {
	p, ok := s.assets.Resolve(url)
	if !ok {
		return nil, fmt.Errorf("%w: photo not found", ErrBadRequest)
	}
	return os.ReadFile(p)
}

// ImportImageURL downloads (HTTPS, SSRF-checked) and stores an image.
func (s *Service) ImportImageURL(ctx context.Context, rawURL string, kind assets.Kind) (string, error) {
	return s.storeImageURL(ctx, rawURL, kind)
}

// SaveHeroImageBytes stores one manually uploaded hero image as both the
// small square avatar and the full portrait rendition (each optimized for
// its own limits), so a single uploaded artwork is usable everywhere.
func (s *Service) SaveHeroImageBytes(b []byte) (avatar, portrait string, err error) {
	avatar, err = s.storeImageBytes(b, assets.KindHeroAvatar)
	if err != nil {
		return "", "", err
	}
	portrait, err = s.storeImageBytes(b, assets.KindHeroPortrait)
	if err != nil {
		return "", "", err
	}
	return avatar, portrait, nil
}

// ImportHeroImageURL downloads one manually supplied hero image URL once and
// stores it as both avatar and portrait renditions.
func (s *Service) ImportHeroImageURL(ctx context.Context, rawURL string) (avatar, portrait string, err error) {
	body, err := s.assets.DownloadImage(ctx, rawURL)
	if err != nil {
		return "", "", err
	}
	return s.SaveHeroImageBytes(body)
}

func (s *Service) Read() draft.State { return s.eng.Snapshot() }

func (s *Service) Revision() int64 { return s.eng.Revision() }

func (s *Service) Heroes() []draft.Hero {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	out := make([]draft.Hero, len(s.heroes))
	copy(out, s.heroes)
	return out
}

func (s *Service) Spells() []draft.Spell {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	out := make([]draft.Spell, len(s.spells))
	copy(out, s.spells)
	return out
}

func (s *Service) Hero(id int) (draft.Hero, bool) {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	for _, h := range s.heroes {
		if h.ID == id {
			return h, true
		}
	}
	return draft.Hero{}, false
}

func (s *Service) Spell(id string) (draft.Spell, bool) {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	for _, sp := range s.spells {
		if sp.ID == id {
			return sp, true
		}
	}
	return draft.Spell{}, false
}

// HeroAvailabilityPublic returns the availability badge for the public
// overlays (no diff: diffs carry remote IDs only, but they are admin data).
func (s *Service) HeroAvailabilityPublic() map[string]any {
	a := s.HeroAvailability()
	return map[string]any{
		"status": a.Status, "source": a.Source, "new": a.New, "updated": a.Updated,
		"checkedAt": a.CheckedAt, "error": a.Error,
	}
}

func (s *Service) SnapshotEvent() sse.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.Snapshot()
	payload := snapshotPayload{State: st, Heroes: s.Heroes(), Spells: s.Spells(), HeroesAvailable: s.HeroAvailabilityPublic()}
	b, err := json.Marshal(payload)
	if err != nil {
		s.log.Error("marshal snapshot", "err", err)
	}
	return sse.Event{ID: st.Revision, Name: "snapshot", Data: b}
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Do runs one engine command under the service lock, persists and broadcasts
// the resulting state. Engine errors leave state untouched.
func (s *Service) Do(fn func(*draft.Engine) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.eng.Snapshot()
	if err := fn(s.eng); err != nil {
		if errors.Is(err, draft.ErrAlreadyUsed) {
			s.toastLocked(before.Revision, "ALREADY USED!")
		}
		return err
	}
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	if msg := transitionToast(before, after); msg != "" {
		s.toastLocked(after.Revision, msg)
	}
	s.signal()
	return nil
}

// markHeroesSeenLocked clears the "N new heroes available" badge without a
// network round-trip.
func (s *Service) markHeroesSeenLocked() {
	s.heroCheckMu.Lock()
	defer s.heroCheckMu.Unlock()
	if s.heroAvail.New == 0 && s.heroAvail.Updated == 0 {
		return
	}
	s.heroAvail.New = 0
	s.heroAvail.Updated = 0
	s.heroAvail.Diff = nil
	s.heroAvail.CheckedAt = time.Now().UnixMilli()
}

func (s *Service) commitStateLocked(st draft.State) {
	if err := s.st.SaveState(st); err != nil {
		s.log.Error("persist state", "err", err)
	}
	b, err := json.Marshal(st)
	if err != nil {
		s.log.Error("marshal state", "err", err)
		return
	}
	s.hub.Broadcast(sse.Event{ID: st.Revision, Name: "state", Data: b})
	// Auto-show casters for N seconds at the start of each game: triggered
	// whenever the game number changes, whichever mutation changed it
	// (Next Game, PATCH /api/series, series reset).
	// DisplayGameNumber (0 and 1 both mean game 1 on stage) keeps Reset from
	// looking like a game change while Next Game advancing the plate still
	// triggers it. A deciding game keeps the plate, so it does not trigger.
	gameChanged := false
	if gameNo := st.Tournament.DisplayGameNumber(); gameNo != s.lastGameN {
		prev := s.lastGameN
		s.lastGameN = gameNo
		gameChanged = true
		s.autoShowCastersOnGameChange(prev, gameNo)
	}
	rawChanged := st.Tournament.GameNumber() != s.lastGameRaw
	locks := stateLockCount(st)
	reset := st.Draft.Status == draft.StatusIdle && st.Draft.Step < 0 &&
		(s.lastDraftStatus != draft.StatusIdle || s.lastDraftLocks > 0)
	s.lastGameRaw = st.Tournament.GameNumber()
	s.lastDraftStatus = st.Draft.Status
	s.lastDraftLocks = locks
	s.autoHideHeads.Store(int64(st.Settings.AutoHideHeadsSec))
	if gameChanged || rawChanged || reset {
		autoShow := st.Settings.AutoShowHeadsOnGameChange && (gameChanged || rawChanged)
		s.resetHeadsOnLifecycle(st.Settings.HeadsDefaultVisible, autoShow, st.Settings.AutoHideHeadsSec)
	}
}

func stateLockCount(st draft.State) int {
	n := 0
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		n += len(st.Draft.Bans[side]) + len(st.Draft.Picks[side])
	}
	return n
}

func (s *Service) toastLocked(revision int64, msg string) {
	b, _ := json.Marshal(struct {
		Message string `json:"message"`
	}{msg})
	s.hub.Broadcast(sse.Event{ID: revision, Name: "toast", Data: b})
}

func transitionToast(before, after draft.State) string {
	switch {
	case after.Draft.Status == draft.StatusDone && before.Draft.Status != draft.StatusDone:
		return "DRAFT COMPLETE!"
	case after.Draft.Status == draft.StatusPaused && before.Draft.Status == draft.StatusRunning:
		return "DRAFT PAUSED"
	case after.Draft.Status == draft.StatusIdle && before.Draft.Status != draft.StatusIdle:
		return "DRAFT RESET"
	case after.Draft.Status == draft.StatusRunning && before.Draft.Status == draft.StatusIdle:
		if label := draft.TurnBanner(after.Sequence, after.Draft.Step); label != "" {
			return label
		}
		return "GET READY"
	case after.Draft.Step != before.Draft.Step && after.Draft.Status != draft.StatusDone:
		return draft.TurnBanner(after.Sequence, after.Draft.Step)
	}
	return ""
}

func (s *Service) nextDeadline() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.eng.NextDeadline()
	if sd, sok := s.screenDeadlineLocked(); sok && (!ok || sd.Before(d)) {
		d, ok = sd, true
	}
	return d, ok
}

func (s *Service) run(ctx context.Context) {
	defer close(s.runDone)
	for {
		var timer *time.Timer
		var timerC <-chan time.Time
		if d, ok := s.nextDeadline(); ok {
			if hd, hok := s.nextHeadsDeadline(); hok && hd.Before(d) {
				d = hd
			}
			if ld, lok := s.nextLogoDeadline(); lok && ld.Before(d) {
				d = ld
			}
			wait := time.Until(d)
			if wait < 0 {
				wait = 0
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		} else if hd, hok := s.nextHeadsDeadline(); hok {
			wait := time.Until(hd)
			if wait < 0 {
				wait = 0
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		} else if ld, lok := s.nextLogoDeadline(); lok {
			wait := time.Until(ld)
			if wait < 0 {
				wait = 0
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		}
		stop := func() {
			if timer != nil {
				timer.Stop()
			}
		}
		select {
		case <-ctx.Done():
			stop()
			return
		case <-s.closed:
			stop()
			return
		case <-s.wake:
			stop()
		case <-timerC:
			s.tick()
			s.tickHeads(time.Now())
			s.tickFrameLogo(time.Now())
		}
	}
}

func (s *Service) tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.eng.Snapshot()
	draftChanged := s.eng.Tick(time.Now())
	screenChanged := s.tickScreenLocked()
	if !draftChanged && !screenChanged {
		return
	}
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	if screenChanged {
		s.broadcastScreenLocked(after)
	}
	if msg := transitionToast(before, after); msg != "" {
		s.toastLocked(after.Revision, msg)
	}
	s.signal()
}

// Close stops the scheduler, disconnects SSE clients and flushes state.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.hub.Close()
		<-s.runDone
		if err := s.st.Close(); err != nil {
			s.log.Error("close store", "err", err)
		}
	})
}

func (s *Service) Backup(w io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.Flush(); err != nil {
		return err
	}
	return s.st.Backup(w)
}

func (s *Service) RestoreBackup(r io.ReaderAt, size int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldRev := s.eng.Revision()
	if err := s.st.Restore(r, size); err != nil {
		return err
	}
	state, err := s.st.LoadState()
	if err != nil {
		return err
	}
	heroes, err := s.st.LoadHeroes()
	if err != nil {
		return err
	}
	spells, err := s.st.LoadSpells()
	if err != nil {
		return err
	}
	s.catalogMu.Lock()
	s.heroes = heroes
	s.spells = spells
	s.catalogMu.Unlock()

	eng := s.newEngine(state)
	eng.SetRevisionFloor(oldRev + 1)
	eng.Recover(time.Now())
	s.eng = eng
	after := s.eng.Snapshot()
	s.lastGameN = after.Tournament.DisplayGameNumber()
	s.lastGameRaw = after.Tournament.GameNumber()
	s.lastDraftStatus = after.Draft.Status
	s.lastDraftLocks = stateLockCount(after)
	s.autoHideHeads.Store(int64(after.Settings.AutoHideHeadsSec))
	if err := s.st.SaveState(after); err != nil {
		return err
	}
	// Frame profiles, casters and the Media Library live in the backup too;
	// reload them and tell the overlays about the restored frame.
	if err := s.loadMediaLibrary(); err != nil {
		return err
	}
	if err := s.loadFrameState(); err != nil {
		return err
	}
	s.frameMu.Lock()
	s.frame.Rev++
	_ = s.saveFrameLocked()
	s.broadcastFrameLocked()
	s.frameMu.Unlock()
	s.broadcastCatalogLocked("heroes", after.Revision)
	s.broadcastCatalogLocked("spells", after.Revision)
	b, _ := json.Marshal(after)
	s.hub.Broadcast(sse.Event{ID: after.Revision, Name: "state", Data: b})
	s.signal()
	return nil
}

func (s *Service) broadcastCatalogLocked(kind string, revision int64) {
	var payload any
	if kind == "heroes" {
		payload = struct {
			Heroes []draft.Hero `json:"heroes"`
		}{s.Heroes()}
	} else {
		payload = struct {
			Spells []draft.Spell `json:"spells"`
		}{s.Spells()}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.hub.Broadcast(sse.Event{ID: revision, Name: kind, Data: b})
}

func catalogPayload(kind string, heroes []draft.Hero, spells []draft.Spell) []byte {
	if kind == "heroes" {
		return heroesPayload(heroes)
	}
	var b []byte
	{
		b, _ = json.Marshal(struct {
			Spells []draft.Spell `json:"spells"`
		}{spells})
	}
	return b
}

func (s *Service) catalogChangedLocked(kind string, payload []byte) {
	s.eng.Touch()
	st := s.eng.Snapshot()
	if err := s.st.SaveState(st); err != nil {
		s.log.Error("persist state", "err", err)
	}
	s.hub.Broadcast(sse.Event{ID: st.Revision, Name: kind, Data: payload})
	b, _ := json.Marshal(st)
	s.hub.Broadcast(sse.Event{ID: st.Revision, Name: "state", Data: b})
	s.signal()
}

func validateHero(h *draft.Hero) error {
	h.Name = strings.TrimSpace(h.Name)
	if h.Name == "" {
		return fmt.Errorf("%w: hero name is required", ErrBadRequest)
	}
	h.Role = strings.TrimSpace(h.Role)
	if !heroRoles[h.Role] {
		return fmt.Errorf("%w: invalid role %q", ErrBadRequest, h.Role)
	}
	h.Role2 = strings.TrimSpace(h.Role2)
	if h.Role2 != "" {
		if !heroRoles[h.Role2] || h.Role2 == h.Role {
			return fmt.Errorf("%w: invalid secondary role %q", ErrBadRequest, h.Role2)
		}
	}
	h.Tier = strings.ToUpper(strings.TrimSpace(h.Tier))
	if h.Tier == "" {
		h.Tier = "C"
	}
	if !heroTiers[h.Tier] {
		return fmt.Errorf("%w: invalid tier %q", ErrBadRequest, h.Tier)
	}
	h.CropX = clamp(h.CropX, 0, 100)
	h.CropY = clamp(h.CropY, 0, 100)
	// Migrate legacy single crop into per-usage crops.
	if h.Crops == nil {
		h.Crops = map[string]draft.Crop{}
	}
	if _, ok := h.Crops["loading"]; !ok {
		h.Crops["loading"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	if _, ok := h.Crops["pick"]; !ok {
		h.Crops["pick"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	if _, ok := h.Crops["ban"]; !ok {
		h.Crops["ban"] = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	lanes := make([]string, 0, len(h.Lanes))
	for _, l := range h.Lanes {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if !heroLaneNames[l] {
			return fmt.Errorf("%w: invalid lane %q", ErrBadRequest, l)
		}
		lanes = append(lanes, l)
	}
	h.Lanes = lanes
	h.Img = strings.TrimSpace(h.Img)
	return nil
}

// CreateHero adds a hero, or updates the existing hero with the same name.
func (s *Service) CreateHero(h draft.Hero) (draft.Hero, error) {
	return s.saveHero(h, true)
}

func (s *Service) UpdateHero(h draft.Hero) (draft.Hero, error) {
	return s.saveHero(h, false)
}

func (s *Service) saveHero(h draft.Hero, create bool) (draft.Hero, error) {
	if err := validateHero(&h); err != nil {
		return draft.Hero{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	idx := -1
	var before draft.Hero
	if create {
		for i := range s.heroes {
			if strings.EqualFold(s.heroes[i].Name, h.Name) {
				s.catalogMu.Unlock()
				return draft.Hero{}, fmt.Errorf("%w: hero name %q already exists", ErrConflict, h.Name)
			}
		}
		maxID := 0
		for i := range s.heroes {
			if s.heroes[i].ID > maxID {
				maxID = s.heroes[i].ID
			}
		}
		h.ID = maxID + 1
		h.LegacyID = ""
	} else {
		for i := range s.heroes {
			if s.heroes[i].ID == h.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			s.catalogMu.Unlock()
			return draft.Hero{}, fmt.Errorf("%w: hero %d", draft.ErrNotFound, h.ID)
		}
		before = s.heroes[idx]
		for i := range s.heroes {
			if i != idx && strings.EqualFold(s.heroes[i].Name, h.Name) {
				s.catalogMu.Unlock()
				return draft.Hero{}, fmt.Errorf("%w: hero name %q already exists", ErrConflict, h.Name)
			}
		}
		// Missing images inherit the stored ones; both variants are kept in
		// step so the overlays always have an avatar and a portrait.
		if h.Avatar == "" {
			h.Avatar = before.Avatar
		}
		if h.Portrait == "" {
			h.Portrait = before.Portrait
		}
		if h.Img == "" {
			h.Img = before.Img
		}
		h.PortraitKind = before.PortraitKind
		h.PortraitMissing = before.PortraitMissing
		if strings.TrimSpace(h.Portrait) != strings.TrimSpace(before.Portrait) {
			if strings.TrimSpace(h.Portrait) != "" {
				h.PortraitKind = draft.PortraitKindManual
				h.PortraitMissing = false
			} else {
				h.PortraitKind = draft.PortraitKindIconFallback
				h.PortraitMissing = true
			}
		}
		h.LegacyID = before.LegacyID
		h.RemoteID = before.RemoteID
		h.Info = before.Info
		// The admin form confirms the tier; clear the "needs tier" marker
		// whenever the tier differs from the default catalogue value.
		h.NeedsTier = before.NeedsTier
		if create {
			h.NeedsTier = false
		}
	}
	if create && strings.TrimSpace(h.Portrait) != "" && h.PortraitKind == "" {
		h.PortraitKind = draft.PortraitKindManual
		h.PortraitMissing = false
	}
	normalizeHeroImages(&h)
	s.ApplyPortraitMeta(&h)
	s.clearRenditionCache()
	if h.NeedsTier && (create || before.Tier != h.Tier) {
		h.NeedsTier = false
	}
	edits := heroEdits(before, h, create)
	if create {
		h.Edited = edits
	} else {
		h.Edited = mergeEdited(before.Edited, edits)
	}
	if !h.NeedsTier {
		h.Edited = withoutField(h.Edited, "needsTier")
	}
	if create {
		s.heroes = append(s.heroes, h)
	} else {
		s.heroes[idx] = h
	}
	saved := h
	err := s.st.SaveHeroes(s.heroes)
	payload := catalogPayload("heroes", s.heroes, nil)
	s.catalogMu.Unlock()
	if err != nil {
		return saved, err
	}
	s.catalogChangedLocked("heroes", payload)
	return saved, nil
}

func (s *Service) DeleteHero(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	idx := -1
	for i := range s.heroes {
		if s.heroes[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.catalogMu.Unlock()
		return fmt.Errorf("%w: hero %d", draft.ErrNotFound, id)
	}
	s.heroes = append(s.heroes[:idx], s.heroes[idx+1:]...)
	err := s.st.SaveHeroes(s.heroes)
	payload := catalogPayload("heroes", s.heroes, nil)
	s.catalogMu.Unlock()
	if err != nil {
		return err
	}
	s.catalogChangedLocked("heroes", payload)
	return nil
}

func spellSlug(name string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		alnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if alnum {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "spell"
	}
	return out
}

func validateSpell(sp *draft.Spell) error {
	sp.Name = strings.TrimSpace(sp.Name)
	if sp.Name == "" {
		return fmt.Errorf("%w: spell name is required", ErrBadRequest)
	}
	sp.Img = strings.TrimSpace(sp.Img)
	return nil
}

func (s *Service) CreateSpell(sp draft.Spell) (draft.Spell, error) {
	return s.saveSpell(sp, true)
}

func (s *Service) UpdateSpell(sp draft.Spell) (draft.Spell, error) {
	return s.saveSpell(sp, false)
}

func (s *Service) saveSpell(sp draft.Spell, create bool) (draft.Spell, error) {
	if err := validateSpell(&sp); err != nil {
		return draft.Spell{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	idx := -1
	if create {
		for i := range s.spells {
			if strings.EqualFold(s.spells[i].Name, sp.Name) {
				s.catalogMu.Unlock()
				return draft.Spell{}, fmt.Errorf("%w: spell name %q already exists", ErrConflict, sp.Name)
			}
		}
		base := spellSlug(sp.Name)
		id := base
		for n := 2; s.spellIDExistsLocked(id); n++ {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		sp.ID = id
		s.spells = append(s.spells, sp)
	} else {
		for i := range s.spells {
			if s.spells[i].ID == sp.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			s.catalogMu.Unlock()
			return draft.Spell{}, fmt.Errorf("%w: spell %q", draft.ErrNotFound, sp.ID)
		}
		for i := range s.spells {
			if i != idx && strings.EqualFold(s.spells[i].Name, sp.Name) {
				s.catalogMu.Unlock()
				return draft.Spell{}, fmt.Errorf("%w: spell name %q already exists", ErrConflict, sp.Name)
			}
		}
		if sp.Img == "" {
			sp.Img = s.spells[idx].Img
		}
		s.spells[idx] = sp
	}
	saved := sp
	err := s.st.SaveSpells(s.spells)
	payload := catalogPayload("spells", nil, s.spells)
	s.catalogMu.Unlock()
	if err != nil {
		return saved, err
	}
	s.catalogChangedLocked("spells", payload)
	return saved, nil
}

func (s *Service) spellIDExistsLocked(id string) bool {
	for i := range s.spells {
		if s.spells[i].ID == id {
			return true
		}
	}
	return false
}

func (s *Service) DeleteSpell(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	idx := -1
	for i := range s.spells {
		if s.spells[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.catalogMu.Unlock()
		return fmt.Errorf("%w: spell %q", draft.ErrNotFound, id)
	}
	s.spells = append(s.spells[:idx], s.spells[idx+1:]...)
	// Clear any player default/pick-lock references so no dead spell IDs
	// remain in state.
	s.eng.ClearSpellReferences(id)
	err := s.st.SaveSpells(s.spells)
	payload := catalogPayload("spells", nil, s.spells)
	s.catalogMu.Unlock()
	if err != nil {
		return err
	}
	s.catalogChangedLocked("spells", payload)
	return nil
}

func (s *Service) ReorderSpells(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	if len(ids) != len(s.spells) {
		s.catalogMu.Unlock()
		return fmt.Errorf("%w: ids must list every spell once", ErrBadRequest)
	}
	byID := make(map[string]draft.Spell, len(s.spells))
	for _, sp := range s.spells {
		byID[sp.ID] = sp
	}
	out := make([]draft.Spell, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		sp, ok := byID[id]
		if !ok || seen[id] {
			s.catalogMu.Unlock()
			return fmt.Errorf("%w: invalid spell id %q", ErrBadRequest, id)
		}
		seen[id] = true
		out = append(out, sp)
	}
	s.spells = out
	err := s.st.SaveSpells(s.spells)
	payload := catalogPayload("spells", nil, s.spells)
	s.catalogMu.Unlock()
	if err != nil {
		return err
	}
	s.catalogChangedLocked("spells", payload)
	return nil
}

func clamp(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

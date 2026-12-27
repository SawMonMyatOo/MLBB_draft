package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/screen"
	"mlbb-draft/internal/sse"
)

// Screen modes accepted by POST /api/screen/mode and /screen/<mode>.
const (
	ScreenModeStarting = "starting"
	ScreenModeBreak    = "break"
	ScreenModeNext     = "next"
	ScreenModeEnding   = "ending"
)

var screenModes = []string{ScreenModeStarting, ScreenModeBreak, ScreenModeNext, ScreenModeEnding}

func validScreenMode(m string) bool {
	for _, x := range screenModes {
		if x == m {
			return true
		}
	}
	return false
}

// ScreenLimits are the hard per-list caps enforced by the API.
const (
	MaxScreenSchedule    = 6
	MaxScreenSocials     = 5
	MaxScreenTicker      = 12
	MaxScreenTickerChars = 180
	MaxScreenPresets     = 24
	MaxScreenMusicBytes  = 20 << 20
	MaxScreenVideoBytes  = 50 << 20
	MaxScreenImageBytes  = 10 << 20
	MaxScreenPresetName  = 60
)

// defaultScreenOnZero is the default on-zero behavior per mode.
func defaultScreenContent(mode string) draft.ScreenContent {
	c := draft.ScreenContent{
		ShowHeader: true, ShowHeadline: true, ShowCountdown: true, ShowLast10: true,
		ShowUpNext: true, ShowSponsors: true, ShowSocials: true,
		CountdownStyle: "digits-bar", UpNextSource: "teams", TickerSpeed: 90,
		OnZeroText: "WE ARE LIVE", OnZeroHoldSec: 6, OnZeroAfter: "hold",
	}
	switch mode {
	case ScreenModeStarting:
		c.Headline = "STARTING SOON"
		c.SubText = "THE DRAFT BEGINS SHORTLY"
		c.LiveInLabel = "LIVE IN"
		c.ShowSchedule = true
		c.ShowCasters = true
		c.ShowTicker = true
	case ScreenModeBreak:
		c.Headline = "BE RIGHT BACK"
		c.SubText = "INTERMISSION"
		c.LiveInLabel = "BACK IN"
		c.CountdownStyle = "digits-ring"
		c.ShowSchedule = true
		c.ShowCasters = false
		c.ShowTicker = true
		c.ShowUpNext = true
	case ScreenModeNext:
		c.Headline = "UP NEXT"
		c.SubText = ""
		c.LiveInLabel = "STARTING IN"
		c.ShowSchedule = true
		c.ShowCasters = true
		c.ShowTicker = true
	case ScreenModeEnding:
		c.Headline = "THANKS FOR WATCHING"
		c.SubText = "SEE YOU NEXT MATCH"
		c.LiveInLabel = ""
		c.ShowCountdown = false
		c.ShowLast10 = false
		c.ShowUpNext = true
		c.ShowSchedule = false
		c.ShowCasters = true
		c.ShowSponsors = true
		c.ShowSocials = true
		c.ShowTicker = false
	}
	return c
}

// DefaultScreen returns the initial /screen state with defaults filled in.
func DefaultScreen() draft.Screen {
	sc := draft.Screen{
		Mode:     ScreenModeStarting,
		Content:  map[string]draft.ScreenContent{},
		Ticker:   []string{"Welcome to the broadcast — stay tuned for the draft!"},
		Socials:  []draft.SocialEntry{},
		Schedule: []draft.ScheduleItem{},
		Presets: []draft.CountdownPreset{
			{ID: "p-preshow", Name: "Pre-show 15:00", Kind: "duration", DurationMs: 15 * 60 * 1000, Mode: ScreenModeStarting, Label: "LIVE IN"},
			{ID: "p-break", Name: "Break 05:00", Kind: "duration", DurationMs: 5 * 60 * 1000, Mode: ScreenModeBreak, Label: "BACK IN"},
			{ID: "p-between", Name: "Between games 02:00", Kind: "duration", DurationMs: 2 * 60 * 1000, Mode: ScreenModeNext, Label: "STARTING IN"},
		},
		Background: draft.ScreenBackground{Kind: "gradient", Overlay: 35},
		Music:      draft.ScreenMusic{Enabled: false, Volume: 40, Loop: true, FadeInSec: 2, FadeOutSec: 5},
		Countdown: draft.Countdown{
			Status: screen.StatusIdle,
			Label:  "LIVE IN",
			OnZero: draft.ScreenOnZero{Text: "WE ARE LIVE", HoldSec: 6, After: "hold"},
		},
	}
	for _, m := range screenModes {
		sc.Content[m] = defaultScreenContent(m)
	}
	return sc
}

// normalizeScreen fills defaults and clamps every field. It never returns an
// error so persisted state is always repairable.
func normalizeScreen(sc *draft.Screen) {
	if sc.Mode == "" || !validScreenMode(sc.Mode) {
		sc.Mode = ScreenModeStarting
	}
	if sc.Content == nil {
		sc.Content = map[string]draft.ScreenContent{}
	}
	for _, m := range screenModes {
		c, ok := sc.Content[m]
		if !ok {
			sc.Content[m] = defaultScreenContent(m)
			continue
		}
		// Empty style/source/label/on-zero mean "use default".
		if c.CountdownStyle == "" {
			c.CountdownStyle = "digits-bar"
		}
		if c.UpNextSource == "" {
			c.UpNextSource = "teams"
		}
		if c.TickerSpeed <= 0 {
			c.TickerSpeed = 90
		}
		if c.TickerSpeed > 400 {
			c.TickerSpeed = 400
		}
		if c.OnZeroAfter == "" {
			c.OnZeroAfter = "hold"
		}
		if c.OnZeroAfter != "hold" && c.OnZeroAfter != "fadeOut" && c.OnZeroAfter != "none" {
			c.OnZeroAfter = "hold"
		}
		if c.OnZeroHoldSec < 0 {
			c.OnZeroHoldSec = 0
		}
		if c.OnZeroHoldSec > 120 {
			c.OnZeroHoldSec = 120
		}
		if c.LiveInLabel == "" {
			switch m {
			case ScreenModeStarting:
				c.LiveInLabel = "LIVE IN"
			case ScreenModeBreak:
				c.LiveInLabel = "BACK IN"
			case ScreenModeNext:
				c.LiveInLabel = "STARTING IN"
			}
		}
		sc.Content[m] = c
	}
	if sc.Schedule == nil {
		sc.Schedule = []draft.ScheduleItem{}
	}
	for i := range sc.Schedule {
		if sc.Schedule[i].ID == "" {
			sc.Schedule[i].ID = "s-" + randomHex(6)
		}
		switch sc.Schedule[i].Status {
		case "upcoming", "live", "done":
		default:
			sc.Schedule[i].Status = "upcoming"
		}
	}
	if sc.Socials == nil {
		sc.Socials = []draft.SocialEntry{}
	}
	for i := range sc.Socials {
		if sc.Socials[i].ID == "" {
			sc.Socials[i].ID = "so-" + randomHex(6)
		}
		if !validSocialIcon(sc.Socials[i].Icon) {
			sc.Socials[i].Icon = "facebook"
		}
	}
	if sc.Ticker == nil {
		sc.Ticker = []string{}
	}
	if sc.Presets == nil {
		sc.Presets = []draft.CountdownPreset{}
	}
	for i := range sc.Presets {
		if sc.Presets[i].ID == "" {
			sc.Presets[i].ID = "p-" + randomHex(6)
		}
		if sc.Presets[i].Kind != screen.KindTarget {
			sc.Presets[i].Kind = screen.KindDuration
		}
		if sc.Presets[i].Mode != "" && !validScreenMode(sc.Presets[i].Mode) {
			sc.Presets[i].Mode = ""
		}
	}
	if sc.Background.Kind == "" {
		sc.Background.Kind = "gradient"
	}
	if sc.Background.Overlay < 0 {
		sc.Background.Overlay = 0
	}
	if sc.Background.Overlay > 100 {
		sc.Background.Overlay = 100
	}
	if sc.Music.Volume <= 0 {
		sc.Music.Volume = 40
	}
	if sc.Music.Volume > 100 {
		sc.Music.Volume = 100
	}
	if sc.Music.FadeInSec < 0 {
		sc.Music.FadeInSec = 0
	}
	if sc.Music.FadeOutSec < 0 {
		sc.Music.FadeOutSec = 0
	}
	if sc.Countdown.Status == "" {
		sc.Countdown.Status = screen.StatusIdle
	}
	switch sc.Countdown.OnZero.After {
	case "hold", "fadeOut", "none":
	default:
		sc.Countdown.OnZero.After = "hold"
	}
	if sc.Countdown.OnZero.Text == "" && sc.Countdown.OnZero.HoldSec == 0 && sc.Countdown.OnZero.Sound == "" {
		sc.Countdown.OnZero = screenOnZeroFromContent(sc.Content[sc.Mode])
	}
	if sc.Countdown.Label == "" {
		sc.Countdown.Label = sc.Content[sc.Mode].LiveInLabel
	}
}

func validSocialIcon(icon string) bool {
	switch icon {
	case "facebook", "tiktok", "youtube", "instagram", "x", "discord":
		return true
	}
	return false
}

func screenOnZeroFromContent(c draft.ScreenContent) draft.ScreenOnZero {
	z := draft.ScreenOnZero{
		Text: c.OnZeroText, HoldSec: c.OnZeroHoldSec, After: c.OnZeroAfter,
		Sound: c.OnZeroSound, ObsScene: c.OnZeroObsScene,
	}
	if z.Text == "" {
		z.Text = "WE ARE LIVE"
	}
	if z.After == "" {
		z.After = "hold"
	}
	return z
}

// ---- countdown conversions -------------------------------------------------

func screenCountdownIn(c draft.Countdown) screen.Countdown {
	return screen.Countdown{
		Status: c.Status, Kind: c.Kind, DurationMs: c.DurationMs,
		EndsAtMs: c.EndsAtMs, RemainingMs: c.RemainingMs, Label: c.Label,
		OnZero: screen.OnZero{
			Text: c.OnZero.Text, HoldSec: c.OnZero.HoldSec, After: c.OnZero.After,
			Sound: c.OnZero.Sound, ObsScene: c.OnZero.ObsScene,
		},
	}
}

func screenCountdownOut(c screen.Countdown) draft.Countdown {
	return draft.Countdown{
		Status: c.Status, Kind: c.Kind, DurationMs: c.DurationMs,
		EndsAtMs: c.EndsAtMs, RemainingMs: c.RemainingMs, Label: c.Label,
		OnZero: draft.ScreenOnZero{
			Text: c.OnZero.Text, HoldSec: c.OnZero.HoldSec, After: c.OnZero.After,
			Sound: c.OnZero.Sound, ObsScene: c.OnZero.ObsScene,
		},
	}
}

func (s *Service) screenClockNow() time.Time {
	if s.screenClock != nil {
		return s.screenClock.Now()
	}
	return time.Now()
}

// screenEngineLocked builds a fresh engine seeded from the persisted
// countdown. The engine is otherwise stateless, so the persisted countdown in
// state.json is the single source of truth (and survives restarts).
func (s *Service) screenEngineLocked(sc *draft.Screen) *screen.Engine {
	e := screen.New(s.screenClock)
	e.Load(screenCountdownIn(sc.Countdown))
	return e
}

// UpdateScreen applies fn to the persisted /screen state under the service
// lock, bumps the revision, persists and broadcasts both the state and the
// screen SSE events.
func (s *Service) UpdateScreen(fn func(*draft.Screen) error) (draft.Screen, error) {
	s.mu.Lock()
	sc := s.eng.ScreenState()
	if len(sc.Content) == 0 && sc.Mode == "" {
		sc = DefaultScreen()
	}
	normalizeScreen(&sc)
	before := sc
	if err := fn(&sc); err != nil {
		s.mu.Unlock()
		return draft.Screen{}, err
	}
	normalizeScreen(&sc)
	if err := s.validateScreenMediaLocked(&sc, &before); err != nil {
		s.mu.Unlock()
		return draft.Screen{}, err
	}
	// Persist the engine's countdown-derived state as-is.
	s.eng.SetScreen(sc)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	s.broadcastScreenLocked(after)
	s.signal()
	s.mu.Unlock()
	return sc, nil
}

// validateScreenMediaLocked rejects references to missing or wrong-kind
// media when background/music changed (existing stored refs are left alone).
func (s *Service) validateScreenMediaLocked(sc *draft.Screen, before *draft.Screen) error {
	bg := sc.Background
	if bg.Kind != before.Background.Kind || bg.MediaID != before.Background.MediaID {
		switch bg.Kind {
		case "none", "gradient":
		case "image":
			kind, ok := s.screenMediaKind(bg.MediaID)
			if !ok {
				return &screenError{code: "MEDIA_NOT_FOUND", msg: "background media was not found"}
			}
			if kind != "image" && kind != "svg" {
				return &screenError{code: "UNSUPPORTED_MEDIA", msg: "background must be an image (or use video)"}
			}
		case "video":
			kind, ok := s.screenMediaKind(bg.MediaID)
			if !ok {
				if _, isURL := s.resolveScreenURL(bg.MediaID); !isURL {
					return &screenError{code: "MEDIA_NOT_FOUND", msg: "background video was not found"}
				}
			} else if kind != "video" {
				return &screenError{code: "UNSUPPORTED_MEDIA", msg: "background is not a video (WebM/MP4)"}
			}
		default:
			return &screenError{code: "UNSUPPORTED_MEDIA", msg: "unknown background kind"}
		}
	}
	mu := sc.Music
	if mu.MediaID != before.Music.MediaID || (mu.MediaID != "" && !before.Music.Enabled && mu.Enabled) {
		if mu.MediaID != "" {
			kind, ok := s.screenMediaKind(mu.MediaID)
			if !ok {
				if _, isURL := s.resolveScreenURL(mu.MediaID); !isURL {
					return &screenError{code: "MEDIA_NOT_FOUND", msg: "music media was not found"}
				}
			} else if kind != "audio" {
				return &screenError{code: "UNSUPPORTED_MEDIA", msg: "music must be an MP3, OGG or M4A file"}
			}
		}
	}
	return nil
}

// screenError carries the API error code required by the screen endpoints.
type screenError struct {
	code string
	msg  string
}

func (e *screenError) Error() string { return e.msg }

func screenErr(code, msg string) error { return &screenError{code: code, msg: msg} }

// ---- resolved payload ------------------------------------------------------

// ScreenTeamPlayer is one player row on the screen page.
type ScreenTeamPlayer struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Photo string `json:"photo,omitempty"`
	Index int    `json:"index"`
}

// ScreenTeam is the team info the screen page needs.
type ScreenTeam struct {
	Name    string             `json:"name"`
	Code    string             `json:"code"`
	Logo    string             `json:"logo,omitempty"`
	Score   int                `json:"score"`
	Players []ScreenTeamPlayer `json:"players"`
}

// ScreenCasterItem is one caster card.
type ScreenCasterItem struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Photo string `json:"photo,omitempty"`
	Color string `json:"color,omitempty"`
}

// ScreenSponsor is one sponsor logo.
type ScreenSponsor struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// ScreenBrand is one brand slot (season / university logo).
type ScreenBrand struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ScreenPayload is the body of GET /api/screen and the SSE "screen" event.
type ScreenPayload struct {
	Rev            int64                          `json:"rev"`
	State          draft.Screen                   `json:"state"`
	Mode           string                         `json:"mode"`
	ServerNowMs    int64                          `json:"serverNowMs"`
	Timezone       string                         `json:"timezone"`
	Content        map[string]draft.ScreenContent `json:"content"`
	BackgroundKind string                         `json:"backgroundKind,omitempty"`
	BackgroundURL  string                         `json:"backgroundUrl,omitempty"`
	MusicURL       string                         `json:"musicUrl,omitempty"`
	Blue           ScreenTeam                     `json:"blue"`
	Red            ScreenTeam                     `json:"red"`
	Tournament     draft.Tournament               `json:"tournament"`
	BestOf         int                            `json:"bestOf"`
	Stage          string                         `json:"stage"`
	GameNo         int                            `json:"gameNo"`
	Casters        []ScreenCasterItem             `json:"casters"`
	Sponsors       []ScreenSponsor                `json:"sponsors"`
	Branding       []ScreenBrand                  `json:"branding"`
	Theme          map[string]string              `json:"theme,omitempty"`
	RoleIcons      map[string]string              `json:"roleIcons"`
	RenditionSizes map[string]assetsRenditionSize `json:"renditionSizes"`
	Media          map[string]map[string]any      `json:"media,omitempty"`
}

// assetsRenditionSize mirrors assets.RenditionSize for the payload.
type assetsRenditionSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

// ScreenState returns the normalized live screen state.
func (s *Service) ScreenState() draft.Screen {
	s.mu.Lock()
	sc := s.eng.ScreenState()
	s.mu.Unlock()
	if len(sc.Content) == 0 && sc.Mode == "" {
		return DefaultScreen()
	}
	normalizeScreen(&sc)
	return sc
}

// ScreenPayload builds the fully resolved screen payload. It takes the
// service lock, so it must not be called with s.mu held.
func (s *Service) ScreenPayload() ScreenPayload { return s.screenPayload(false) }

func (s *Service) screenPayloadLocked() ScreenPayload { return s.screenPayload(true) }

func (s *Service) screenPayload(locked bool) ScreenPayload {
	if !locked {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	sc := s.eng.ScreenState()
	if len(sc.Content) == 0 && sc.Mode == "" {
		sc = DefaultScreen()
	}
	normalizeScreen(&sc)
	st := s.eng.Snapshot()
	now := s.screenClockNow()
	p := ScreenPayload{
		Rev: st.Revision, State: sc, Mode: sc.Mode, ServerNowMs: now.UnixMilli(),
		Timezone: s.screenTZ, Content: sc.Content,
		Tournament: st.Tournament, BestOf: st.Tournament.BestOf, Stage: st.Tournament.Stage,
		GameNo:    st.Tournament.DisplayGameNumber(),
		RoleIcons: s.roleIconURLs(st.Settings),
	}
	if p.Timezone == "" {
		p.Timezone = "Asia/Bangkok"
	}
	if p.BestOf <= 0 {
		p.BestOf = 3
	}
	if p.RoleIcons == nil {
		p.RoleIcons = map[string]string{}
	}
	p.RenditionSizes = map[string]assetsRenditionSize{}
	for k, v := range assets.RenditionSizes() {
		p.RenditionSizes[k] = assetsRenditionSize{W: v.W, H: v.H}
	}
	team := func(t draft.Team) ScreenTeam {
		out := ScreenTeam{Name: t.Name, Code: t.Code, Logo: draft.ImageURL(t.Logo), Score: t.Score}
		for i, pl := range t.Players {
			out.Players = append(out.Players, ScreenTeamPlayer{Name: pl.Name, Role: pl.Role, Photo: draft.ImageURL(pl.Img), Index: i})
		}
		if out.Players == nil {
			out.Players = []ScreenTeamPlayer{}
		}
		return out
	}
	p.Blue = team(st.Blue)
	p.Red = team(st.Red)
	// Background / music resolution.
	switch sc.Background.Kind {
	case "image", "video":
		if url, ok := s.screenMediaURL(sc.Background.MediaID); ok {
			p.BackgroundURL = url
			p.BackgroundKind = sc.Background.Kind
		}
	case "gradient":
		p.BackgroundKind = "gradient"
	}
	if sc.Music.MediaID != "" {
		if url, ok := s.screenMediaURL(sc.Music.MediaID); ok {
			p.MusicURL = url
		}
	}
	// Frame theme, branding, casters, sponsors.
	fr := s.FrameRead()
	if prof, ok := fr["profile"].(map[string]any); ok {
		if th, ok := prof["theme"].(map[string]string); ok {
			p.Theme = th
		}
	}
	if media, ok := fr["media"].(map[string]FrameMediaRef); ok {
		if prof, ok := fr["profile"].(map[string]any); ok {
			if branding, ok := prof["branding"].([]any); ok {
				p.Branding = []ScreenBrand{}
				for _, raw := range branding {
					b, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					key, _ := b["key"].(string)
					label, _ := b["label"].(string)
					mid, _ := b["mediaId"].(string)
					if m, ok := media[mid]; ok && m.URL != "" {
						p.Branding = append(p.Branding, ScreenBrand{Key: key, Label: label, URL: m.URL})
					}
				}
			}
		}
	}
	cv := s.CastersView()
	_ = cv
	p.Casters = []ScreenCasterItem{}
	for _, c := range cv.Casters {
		if !c.Visible {
			continue
		}
		photo := ""
		if c.Photo != "" {
			if it, ok := s.MediaFind(c.Photo); ok {
				photo = it.URL
			}
		}
		p.Casters = append(p.Casters, ScreenCasterItem{Name: c.Name, Role: c.Role, Photo: photo, Color: c.Color})
	}
	p.Sponsors = []ScreenSponsor{}
	if _, items := s.MediaList("sponsors", "", ""); len(items) > 0 {
		for _, it := range items {
			if it.Kind != "image" && it.Kind != "svg" {
				continue
			}
			p.Sponsors = append(p.Sponsors, ScreenSponsor{Name: it.Name, URL: it.URL})
			if len(p.Sponsors) >= 12 {
				break
			}
		}
	}
	return p
}

// broadcastScreenLocked sends the SSE "screen" event ({rev, state} + resolved
// fields). Caller holds s.mu and has already committed the state.
func (s *Service) broadcastScreenLocked(st draft.State) {
	p := s.screenPayloadLocked()
	p.Rev = st.Revision
	b, err := json.Marshal(p)
	if err != nil {
		s.log.Error("marshal screen", "err", err)
		return
	}
	s.hub.Broadcast(sse.Event{ID: st.Revision, Name: "screen", Data: b})
}

// ---- startup / ticking -----------------------------------------------------

// recoverScreenLocked applies restart recovery to the persisted countdown.
func (s *Service) recoverScreenLocked() {
	sc := s.eng.ScreenState()
	if sc.Countdown.Status == "" {
		return
	}
	rec := screen.RestartRecovery(screenCountdownIn(sc.Countdown), s.screenClock)
	if out := screenCountdownOut(rec); out != sc.Countdown {
		sc.Countdown = out
		s.eng.SetScreen(sc)
	}
}

// screenDeadlineLocked returns the countdown's end time when it is running.
func (s *Service) screenDeadlineLocked() (time.Time, bool) {
	sc := s.eng.ScreenState()
	if sc.Countdown.Status != screen.StatusRunning || sc.Countdown.EndsAtMs <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(sc.Countdown.EndsAtMs), true
}

// tickScreenLocked advances the countdown at its deadline. It reports whether
// the countdown state changed.
func (s *Service) tickScreenLocked() bool {
	sc := s.eng.ScreenState()
	if sc.Countdown.Status != screen.StatusRunning {
		return false
	}
	e := s.screenEngineLocked(&sc)
	before := sc.Countdown
	after := screenCountdownOut(e.Tick())
	if after == before {
		return false
	}
	sc.Countdown = after
	s.eng.SetScreen(sc)
	return true
}

// ---- HTTP handlers ---------------------------------------------------------

// handleScreenPage serves /screen (live mode) and the locked /screen/<mode>
// routes. The page reads the mode from the path and ignores live mode changes
// when locked.
func (s *Server) handleScreenPage(w http.ResponseWriter, r *http.Request) {
	if mode := r.PathValue("mode"); mode != "" && !validScreenMode(mode) {
		http.NotFound(w, r)
		return
	}
	s.page("screen.html")(w, r)
}

// handleScreenGet implements GET /api/screen (public).
func (s *Server) handleScreenGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.ScreenPayload())
}

// handleScreenMode implements POST /api/screen/mode {"mode":...}.
func (s *Server) handleScreenMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Mode = strings.TrimSpace(req.Mode)
	if !validScreenMode(req.Mode) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "mode must be starting, break, next or ending")
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		sc.Mode = req.Mode
		c := sc.Content[req.Mode]
		sc.Countdown.OnZero = screenOnZeroFromContent(c)
		sc.Countdown.Label = c.LiveInLabel
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": req.Mode, "screen": s.svc.ScreenPayload()})
}

func writeScreenError(w http.ResponseWriter, err error) {
	var se *screenError
	if errors.As(err, &se) {
		status := http.StatusBadRequest
		switch se.code {
		case "MEDIA_NOT_FOUND":
			status = http.StatusNotFound
		case "UNSUPPORTED_MEDIA":
			status = http.StatusUnsupportedMediaType
		case "TOO_MANY_ITEMS":
			status = http.StatusConflict
		case "TIME_OUT_OF_RANGE":
			status = http.StatusUnprocessableEntity
		}
		writeError(w, status, se.code, se.msg)
		return
	}
	// Engine errors are "CODE: message" strings.
	msg := err.Error()
	code := "BAD_REQUEST"
	if i := strings.Index(msg, ":"); i > 0 {
		cand := strings.TrimSpace(msg[:i])
		switch cand {
		case "INVALID_TIME", "TIME_OUT_OF_RANGE", "TOO_MANY_ITEMS", "MEDIA_NOT_FOUND", "UNSUPPORTED_MEDIA":
			code = cand
			msg = strings.TrimSpace(msg[i+1:])
		}
	}
	status := http.StatusBadRequest
	switch code {
	case "TIME_OUT_OF_RANGE":
		status = http.StatusUnprocessableEntity
	case "TOO_MANY_ITEMS":
		status = http.StatusConflict
	}
	writeError(w, status, code, msg)
}

// handleScreenContentPut implements PUT /api/screen/content.
// Body: {"content": {mode: ScreenContent}, "background": {...}, "music": {...}}
// (background/music optional; content is merged per mode).
func (s *Server) handleScreenContentPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content    map[string]draft.ScreenContent `json:"content"`
		Background *draft.ScreenBackground        `json:"background"`
		Music      *draft.ScreenMusic             `json:"music"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		for m, c := range req.Content {
			if !validScreenMode(m) {
				return screenErr("BAD_REQUEST", "unknown mode "+m)
			}
			if len(c.Headline) > 80 {
				c.Headline = c.Headline[:80]
			}
			if len(c.SubText) > 160 {
				c.SubText = c.SubText[:160]
			}
			if len(c.LiveInLabel) > 40 {
				c.LiveInLabel = c.LiveInLabel[:40]
			}
			if len(c.OnZeroText) > 60 {
				c.OnZeroText = c.OnZeroText[:60]
			}
			switch c.CountdownStyle {
			case "digits", "digits-bar", "digits-ring":
			default:
				if c.CountdownStyle != "" {
					return screenErr("BAD_REQUEST", "countdownStyle must be digits, digits-bar or digits-ring")
				}
			}
			switch c.UpNextSource {
			case "", "teams", "schedule":
			default:
				return screenErr("BAD_REQUEST", "upNextSource must be teams or schedule")
			}
			if c.OnZeroAfter != "" && c.OnZeroAfter != "hold" && c.OnZeroAfter != "fadeOut" && c.OnZeroAfter != "none" {
				return screenErr("BAD_REQUEST", "onZeroAfter must be hold, fadeOut or none")
			}
			sc.Content[m] = mergeScreenContent(sc.Content[m], c)
		}
		if req.Background != nil {
			if req.Background.Kind == "" {
				req.Background.Kind = "gradient"
			}
			sc.Background = *req.Background
		}
		if req.Music != nil {
			sc.Music = *req.Music
			if sc.Music.Volume < 0 {
				sc.Music.Volume = 0
			}
			if sc.Music.Volume > 100 {
				sc.Music.Volume = 100
			}
			if sc.Music.FadeInSec < 0 {
				sc.Music.FadeInSec = 0
			}
			if sc.Music.FadeOutSec < 0 {
				sc.Music.FadeOutSec = 0
			}
		}
		c := sc.Content[sc.Mode]
		sc.Countdown.OnZero = screenOnZeroFromContent(c)
		sc.Countdown.Label = c.LiveInLabel
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "screen": s.svc.ScreenPayload()})
}

// mergeScreenContent overlays explicitly supplied fields. Because boolean
// toggles need to be able to turn blocks OFF, the request is decoded again as
// raw JSON to know which keys were present; absent keys keep the old value.
func mergeScreenContent(old draft.ScreenContent, in draft.ScreenContent) draft.ScreenContent {
	out := old
	if out.Headline == "" && out.SubText == "" && out.LiveInLabel == "" && out.OnZeroText == "" {
		// First write for a mode without defaults: start from defaults.
		// (normalizeScreen already filled defaults, so this rarely triggers.)
		out = defaultScreenContent("")
	}
	if in.Headline != "" || in.SubText != "" || in.LiveInLabel != "" {
		// Text fields are replaced as a group to allow clearing sub-text.
		out.Headline, out.SubText, out.LiveInLabel = in.Headline, in.SubText, in.LiveInLabel
	}
	// Toggle group: the admin always sends the full Content object, so the
	// incoming bools win whenever any toggle or style field is present.
	if in.CountdownStyle != "" || in.UpNextSource != "" || in.OnZeroAfter != "" || in.TickerSpeed != 0 ||
		in.ShowHeader || in.ShowUpNext || in.ShowSchedule || in.ShowCasters || in.ShowSponsors ||
		in.ShowSocials || in.ShowTicker || in.ShowCountdown || in.ShowHeadline || in.ShowLast10 || in.ShowPause {
		out.ShowHeader = in.ShowHeader
		out.ShowUpNext = in.ShowUpNext
		out.ShowSchedule = in.ShowSchedule
		out.ShowCasters = in.ShowCasters
		out.ShowSponsors = in.ShowSponsors
		out.ShowSocials = in.ShowSocials
		out.ShowTicker = in.ShowTicker
		out.ShowCountdown = in.ShowCountdown
		out.ShowHeadline = in.ShowHeadline
		out.ShowLast10 = in.ShowLast10
		out.ShowPause = in.ShowPause
	}
	if in.CountdownStyle != "" {
		out.CountdownStyle = in.CountdownStyle
	}
	if in.UpNextSource != "" {
		out.UpNextSource = in.UpNextSource
	}
	if in.TickerSpeed != 0 {
		out.TickerSpeed = in.TickerSpeed
	}
	if in.OnZeroText != "" {
		out.OnZeroText = in.OnZeroText
	}
	if in.OnZeroHoldSec != 0 || in.OnZeroAfter != "" || in.OnZeroSound != "" || in.OnZeroObsScene != "" {
		out.OnZeroHoldSec = in.OnZeroHoldSec
		if in.OnZeroAfter != "" {
			out.OnZeroAfter = in.OnZeroAfter
		}
		out.OnZeroSound = in.OnZeroSound
		out.OnZeroObsScene = in.OnZeroObsScene
	}
	return out
}

// countdownAction applies one engine action and persists the result.
func (s *Server) screenCountdownAction(w http.ResponseWriter, r *http.Request, fn func(*screen.Engine) error) {
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		e := screen.New(s.svc.screenClock)
		e.Load(screenCountdownIn(sc.Countdown))
		if err := fn(e); err != nil {
			return err
		}
		sc.Countdown = screenCountdownOut(e.State())
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "screen": s.svc.ScreenPayload()})
}

// handleScreenCountdown implements POST /api/screen/countdown/{action}.
func (s *Server) handleScreenCountdown(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "start":
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Start() })
	case "pause":
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Pause() })
	case "resume":
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Resume() })
	case "reset":
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Reset() })
	case "skip":
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Skip() })
	case "add":
		var req struct {
			DeltaMs int64 `json:"deltaMs"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if req.DeltaMs == 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "deltaMs is required")
			return
		}
		s.screenCountdownAction(w, r, func(e *screen.Engine) error { return e.Add(req.DeltaMs) })
	case "set":
		var req struct {
			Kind       string `json:"kind"`
			DurationMs int64  `json:"durationMs"`
			Time       string `json:"time"`
			Date       string `json:"date"`
			TZ         string `json:"tz"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			e := screen.New(s.svc.screenClock)
			e.Load(screenCountdownIn(sc.Countdown))
			switch req.Kind {
			case "duration":
				if req.DurationMs < 0 {
					req.DurationMs = 0
				}
				if err := e.SetDuration(req.DurationMs); err != nil {
					return err
				}
			case "target":
				tz := strings.TrimSpace(req.TZ)
				if tz == "" {
					tz = s.svc.screenTZ
				}
				if err := e.SetTarget(strings.TrimSpace(req.Time), strings.TrimSpace(req.Date), tz); err != nil {
					return err
				}
			default:
				return screenErr("BAD_REQUEST", "kind must be duration or target")
			}
			sc.Countdown = screenCountdownOut(e.State())
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "screen": s.svc.ScreenPayload()})
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown countdown action")
	}
}

// ---- presets ---------------------------------------------------------------

func validatePreset(p *draft.CountdownPreset, clock screen.Clock, defaultTZ string) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return screenErr("BAD_REQUEST", "preset name is required")
	}
	if len([]rune(p.Name)) > MaxScreenPresetName {
		p.Name = string([]rune(p.Name)[:MaxScreenPresetName])
	}
	p.Label = strings.TrimSpace(p.Label)
	if len([]rune(p.Label)) > 40 {
		p.Label = string([]rune(p.Label)[:40])
	}
	if p.Mode != "" && !validScreenMode(p.Mode) {
		return screenErr("BAD_REQUEST", "mode must be starting, break, next, ending or empty")
	}
	if p.Kind == "target" {
		tz := strings.TrimSpace(p.TZ)
		if tz == "" {
			tz = defaultTZ
		}
		e := screen.New(clock)
		// Validate through the engine without keeping the state.
		if err := e.SetTarget(strings.TrimSpace(p.Time), strings.TrimSpace(p.Date), tz); err != nil {
			return err
		}
		p.Time = strings.TrimSpace(p.Time)
		p.Date = strings.TrimSpace(p.Date)
		p.TZ = tz
		p.DurationMs = 0
		return nil
	}
	p.Kind = "duration"
	if p.DurationMs < 0 {
		p.DurationMs = 0
	}
	if p.DurationMs > screen.MaxDurationMs {
		p.DurationMs = screen.MaxDurationMs
	}
	p.Time, p.Date, p.TZ = "", "", ""
	return nil
}

// startPresetLocked applies a preset to the countdown engine.
func (s *Service) startPresetOnScreen(sc *draft.Screen, p draft.CountdownPreset, tz string) error {
	e := screen.New(s.screenClock)
	e.Load(screenCountdownIn(sc.Countdown))
	switch p.Kind {
	case "target":
		ptz := p.TZ
		if ptz == "" {
			ptz = tz
		}
		if err := e.SetTarget(p.Time, p.Date, ptz); err != nil {
			return err
		}
	default:
		if err := e.SetDuration(p.DurationMs); err != nil {
			return err
		}
	}
	if p.Mode != "" && validScreenMode(p.Mode) {
		sc.Mode = p.Mode
	}
	if p.Label != "" {
		e.SetLabel(p.Label)
	} else {
		e.SetLabel(sc.Content[sc.Mode].LiveInLabel)
	}
	c := sc.Content[sc.Mode]
	e.SetOnZero(screen.OnZero{
		Text: c.OnZeroText, HoldSec: c.OnZeroHoldSec, After: c.OnZeroAfter,
		Sound: c.OnZeroSound, ObsScene: c.OnZeroObsScene,
	})
	sc.Countdown = screenCountdownOut(e.State())
	return nil
}

func (s *Server) handleScreenPresets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"presets": s.svc.ScreenState().Presets})
	case http.MethodPost:
		var p draft.CountdownPreset
		if !readJSON(w, r, &p) {
			return
		}
		p.ID = ""
		if err := validatePreset(&p, s.svc.screenClock, s.svc.screenTZ); err != nil {
			writeScreenError(w, err)
			return
		}
		var created draft.CountdownPreset
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			if len(sc.Presets) >= MaxScreenPresets {
				return screenErr("TOO_MANY_ITEMS", fmt.Sprintf("at most %d presets are allowed", MaxScreenPresets))
			}
			p.ID = "p-" + randomHex(6)
			sc.Presets = append(sc.Presets, p)
			created = p
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "preset": created, "presets": s.svc.ScreenState().Presets})
	}
}

func (s *Server) handleScreenPreset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var p draft.CountdownPreset
		if !readJSON(w, r, &p) {
			return
		}
		p.ID = id
		if err := validatePreset(&p, s.svc.screenClock, s.svc.screenTZ); err != nil {
			writeScreenError(w, err)
			return
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Presets {
				if sc.Presets[i].ID == id {
					sc.Presets[i] = p
					return nil
				}
			}
			return screenErr("NOT_FOUND", "preset not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preset": p, "presets": s.svc.ScreenState().Presets})
	case http.MethodDelete:
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Presets {
				if sc.Presets[i].ID == id {
					sc.Presets = append(sc.Presets[:i], sc.Presets[i+1:]...)
					return nil
				}
			}
			return screenErr("NOT_FOUND", "preset not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "presets": s.svc.ScreenState().Presets})
	}
}

func writePresetError(w http.ResponseWriter, err error) {
	var se *screenError
	if errors.As(err, &se) && se.code == "NOT_FOUND" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", se.msg)
		return
	}
	writeScreenError(w, err)
}

// handleScreenPresetStart implements POST /api/screen/presets/{id}/start.
func (s *Server) handleScreenPresetStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		for _, p := range sc.Presets {
			if p.ID == id {
				return s.svc.startPresetOnScreen(sc, p, s.svc.screenTZ)
			}
		}
		return screenErr("NOT_FOUND", "preset not found")
	})
	if err != nil {
		writePresetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "screen": s.svc.ScreenPayload()})
}

// ---- schedule --------------------------------------------------------------

func validateScheduleItem(it *draft.ScheduleItem) error {
	it.Time = strings.TrimSpace(it.Time)
	it.SortKey = strings.TrimSpace(it.SortKey)
	it.TeamA = strings.TrimSpace(it.TeamA)
	it.TeamB = strings.TrimSpace(it.TeamB)
	it.Stage = strings.TrimSpace(it.Stage)
	it.LogoA = strings.TrimSpace(it.LogoA)
	it.LogoB = strings.TrimSpace(it.LogoB)
	if len([]rune(it.Time)) > 40 || len([]rune(it.TeamA)) > 60 || len([]rune(it.TeamB)) > 60 || len([]rune(it.Stage)) > 60 {
		return screenErr("BAD_REQUEST", "schedule fields are too long")
	}
	if it.TeamA == "" || it.TeamB == "" {
		return screenErr("BAD_REQUEST", "teamA and teamB are required")
	}
	switch it.Status {
	case "":
		it.Status = "upcoming"
	case "upcoming", "live", "done":
	default:
		return screenErr("BAD_REQUEST", "status must be upcoming, live or done")
	}
	return nil
}

func (s *Server) handleScreenSchedule(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"schedule": s.svc.ScreenState().Schedule})
	case http.MethodPost:
		var it draft.ScheduleItem
		if !readJSON(w, r, &it) {
			return
		}
		it.ID = ""
		if err := validateScheduleItem(&it); err != nil {
			writeScreenError(w, err)
			return
		}
		it.ID = "s-" + randomHex(6)
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			if len(sc.Schedule) >= MaxScreenSchedule {
				return screenErr("TOO_MANY_ITEMS", fmt.Sprintf("at most %d schedule items are allowed", MaxScreenSchedule))
			}
			sc.Schedule = append(sc.Schedule, it)
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "item": it, "schedule": s.svc.ScreenState().Schedule})
	}
}

func (s *Server) handleScreenScheduleItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var in draft.ScheduleItem
		if !readJSON(w, r, &in) {
			return
		}
		in.ID = id
		if err := validateScheduleItem(&in); err != nil {
			writeScreenError(w, err)
			return
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Schedule {
				if sc.Schedule[i].ID == id {
					sc.Schedule[i] = in
					return nil
				}
			}
			return screenErr("NOT_FOUND", "schedule item not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": in, "schedule": s.svc.ScreenState().Schedule})
	case http.MethodDelete:
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Schedule {
				if sc.Schedule[i].ID == id {
					sc.Schedule = append(sc.Schedule[:i], sc.Schedule[i+1:]...)
					return nil
				}
			}
			return screenErr("NOT_FOUND", "schedule item not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": s.svc.ScreenState().Schedule})
	}
}

// handleScreenScheduleReorder implements POST /api/screen/schedule/reorder.
func (s *Server) handleScreenScheduleReorder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		if len(req.IDs) != len(sc.Schedule) {
			return screenErr("BAD_REQUEST", "ids must list every schedule item exactly once")
		}
		byID := map[string]draft.ScheduleItem{}
		for _, it := range sc.Schedule {
			byID[it.ID] = it
		}
		out := make([]draft.ScheduleItem, 0, len(req.IDs))
		seen := map[string]bool{}
		for _, id := range req.IDs {
			it, ok := byID[id]
			if !ok || seen[id] {
				return screenErr("BAD_REQUEST", "ids must list every schedule item exactly once")
			}
			seen[id] = true
			out = append(out, it)
		}
		sc.Schedule = out
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": s.svc.ScreenState().Schedule})
}

// handleScreenScheduleCSV implements POST /api/screen/schedule/csv
// {"csv":"time,teamA,teamB,stage,status\n..."} (header optional).
func (s *Server) handleScreenScheduleCSV(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CSV     string `json:"csv"`
		Replace bool   `json:"replace"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	rows := parseScheduleCSV(req.CSV)
	if len(rows) == 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "no schedule rows found in the CSV")
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		if req.Replace {
			sc.Schedule = nil
		}
		for _, it := range rows {
			if len(sc.Schedule) >= MaxScreenSchedule {
				return screenErr("TOO_MANY_ITEMS", fmt.Sprintf("at most %d schedule items are allowed", MaxScreenSchedule))
			}
			sc.Schedule = append(sc.Schedule, it)
		}
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": s.svc.ScreenState().Schedule})
}

func parseScheduleCSV(csv string) []draft.ScheduleItem {
	lines := strings.Split(strings.ReplaceAll(csv, "\r\n", "\n"), "\n")
	out := []draft.ScheduleItem{}
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		cols := splitCSVLine(ln)
		for i := range cols {
			cols[i] = strings.TrimSpace(cols[i])
		}
		// Skip an optional header row.
		low := strings.ToLower(strings.Join(cols, ","))
		if strings.HasPrefix(low, "time,") && strings.Contains(low, "team") {
			continue
		}
		if len(cols) < 3 {
			continue
		}
		it := draft.ScheduleItem{
			ID: "s-" + randomHex(6), Time: cols[0], TeamA: cols[1], TeamB: cols[2],
			Status: "upcoming", SortKey: cols[0],
		}
		if len(cols) > 3 {
			it.Stage = cols[3]
		}
		if len(cols) > 4 && cols[4] != "" {
			it.Status = strings.ToLower(cols[4])
		}
		if it.TeamA == "" || it.TeamB == "" {
			continue
		}
		if it.Status != "upcoming" && it.Status != "live" && it.Status != "done" {
			it.Status = "upcoming"
		}
		out = append(out, it)
	}
	return out
}

// splitCSVLine splits one CSV line supporting double-quoted fields.
func splitCSVLine(ln string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for i := 0; i < len(ln); i++ {
		ch := ln[i]
		switch {
		case ch == '"':
			if inQ && i+1 < len(ln) && ln[i+1] == '"' {
				cur.WriteByte('"')
				i++
			} else {
				inQ = !inQ
			}
		case ch == ',' && !inQ:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	out = append(out, cur.String())
	return out
}

// ---- socials ---------------------------------------------------------------

func validateSocial(it *draft.SocialEntry) error {
	it.Icon = strings.ToLower(strings.TrimSpace(it.Icon))
	if !validSocialIcon(it.Icon) {
		return screenErr("BAD_REQUEST", "icon must be facebook, tiktok, youtube, instagram, x or discord")
	}
	it.Handle = strings.TrimSpace(it.Handle)
	if it.Handle == "" {
		return screenErr("BAD_REQUEST", "handle is required")
	}
	if len([]rune(it.Handle)) > 60 {
		it.Handle = string([]rune(it.Handle)[:60])
	}
	return nil
}

func (s *Server) handleScreenSocials(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"socials": s.svc.ScreenState().Socials})
	case http.MethodPost:
		var it draft.SocialEntry
		if !readJSON(w, r, &it) {
			return
		}
		it.ID = ""
		if err := validateSocial(&it); err != nil {
			writeScreenError(w, err)
			return
		}
		it.ID = "so-" + randomHex(6)
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			if len(sc.Socials) >= MaxScreenSocials {
				return screenErr("TOO_MANY_ITEMS", fmt.Sprintf("at most %d social handles are allowed", MaxScreenSocials))
			}
			sc.Socials = append(sc.Socials, it)
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "social": it, "socials": s.svc.ScreenState().Socials})
	}
}

func (s *Server) handleScreenSocial(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var in draft.SocialEntry
		if !readJSON(w, r, &in) {
			return
		}
		in.ID = id
		if err := validateSocial(&in); err != nil {
			writeScreenError(w, err)
			return
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Socials {
				if sc.Socials[i].ID == id {
					sc.Socials[i] = in
					return nil
				}
			}
			return screenErr("NOT_FOUND", "social entry not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "social": in, "socials": s.svc.ScreenState().Socials})
	case http.MethodDelete:
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			for i := range sc.Socials {
				if sc.Socials[i].ID == id {
					sc.Socials = append(sc.Socials[:i], sc.Socials[i+1:]...)
					return nil
				}
			}
			return screenErr("NOT_FOUND", "social entry not found")
		})
		if err != nil {
			writePresetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "socials": s.svc.ScreenState().Socials})
	}
}

// handleScreenSocialsReorder implements POST /api/screen/socials/reorder.
func (s *Server) handleScreenSocialsReorder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		if len(req.IDs) != len(sc.Socials) {
			return screenErr("BAD_REQUEST", "ids must list every social entry exactly once")
		}
		byID := map[string]draft.SocialEntry{}
		for _, it := range sc.Socials {
			byID[it.ID] = it
		}
		out := make([]draft.SocialEntry, 0, len(req.IDs))
		for _, id := range req.IDs {
			it, ok := byID[id]
			if !ok {
				return screenErr("BAD_REQUEST", "unknown social id")
			}
			delete(byID, id)
			out = append(out, it)
		}
		sc.Socials = out
		return nil
	})
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "socials": s.svc.ScreenState().Socials})
}

// ---- ticker ----------------------------------------------------------------

func validateTickerMessage(msg string) (string, error) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "", screenErr("BAD_REQUEST", "ticker message cannot be empty")
	}
	if len([]rune(msg)) > MaxScreenTickerChars {
		return "", screenErr("TOO_MANY_ITEMS", fmt.Sprintf("a ticker message may be at most %d characters", MaxScreenTickerChars))
	}
	return msg, nil
}

func (s *Server) handleScreenTicker(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		sc := s.svc.ScreenState()
		writeJSON(w, http.StatusOK, map[string]any{"ticker": sc.Ticker, "messages": sc.Ticker})
	case http.MethodPost:
		var req struct {
			Text    string   `json:"text"`
			Message string   `json:"message"`
			Items   []string `json:"items"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		msgs := req.Items
		if req.Message != "" {
			msgs = append(msgs, req.Message)
		}
		if req.Text != "" {
			msgs = append(msgs, req.Text)
		}
		if len(msgs) == 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "text is required")
			return
		}
		valid := make([]string, 0, len(msgs))
		for _, m := range msgs {
			v, err := validateTickerMessage(m)
			if err != nil {
				writeScreenError(w, err)
				return
			}
			valid = append(valid, v)
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			if len(sc.Ticker)+len(valid) > MaxScreenTicker {
				return screenErr("TOO_MANY_ITEMS", fmt.Sprintf("at most %d ticker messages are allowed", MaxScreenTicker))
			}
			sc.Ticker = append(sc.Ticker, valid...)
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "ticker": s.svc.ScreenState().Ticker})
	case http.MethodPut:
		var req struct {
			Ticker   []string `json:"ticker"`
			Messages []string `json:"messages"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		list := req.Messages
		if list == nil {
			list = req.Ticker
		}
		valid := make([]string, 0, len(list))
		for _, m := range list {
			v, err := validateTickerMessage(m)
			if err != nil {
				writeScreenError(w, err)
				return
			}
			valid = append(valid, v)
		}
		if len(valid) > MaxScreenTicker {
			writeError(w, http.StatusConflict, "TOO_MANY_ITEMS", fmt.Sprintf("at most %d ticker messages are allowed", MaxScreenTicker))
			return
		}
		_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
			sc.Ticker = valid
			return nil
		})
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ticker": s.svc.ScreenState().Ticker})
	}
}

// handleScreenTickerItem implements DELETE /api/screen/ticker/{index}.
func (s *Server) handleScreenTickerItem(w http.ResponseWriter, r *http.Request) {
	var idx int
	if _, err := fmt.Sscanf(r.PathValue("index"), "%d", &idx); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "index must be a number")
		return
	}
	_, err := s.svc.UpdateScreen(func(sc *draft.Screen) error {
		if idx < 0 || idx >= len(sc.Ticker) {
			return screenErr("NOT_FOUND", "ticker message not found")
		}
		sc.Ticker = append(sc.Ticker[:idx], sc.Ticker[idx+1:]...)
		return nil
	})
	if err != nil {
		writePresetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ticker": s.svc.ScreenState().Ticker})
}

// ---- screen media (video background / music uploads) -----------------------

// ScreenMediaDir is where uploaded background videos and music live.
func (s *Service) ScreenMediaDir() string { return filepath.Join(s.st.Dir(), "screen-media") }

// screenMediaKind classifies a stored screen media file by extension.
func screenMediaKindFromName(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".webm", ".mp4", ".m4v":
		return "video"
	case ".mp3", ".ogg", ".oga", ".m4a":
		return "audio"
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg":
		return "image"
	}
	return ""
}

// screenMediaKind reports the kind of a media reference: a Media Library item
// id, an uploaded /screen-media/... file, or an /assets/... image.
func (s *Service) screenMediaKind(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	if strings.HasPrefix(ref, "/screen-media/") {
		name := strings.TrimPrefix(ref, "/screen-media/")
		if !validScreenMediaName(name) {
			return "", false
		}
		if _, err := os.Stat(filepath.Join(s.ScreenMediaDir(), name)); err != nil {
			return "", false
		}
		return screenMediaKindFromName(name), true
	}
	if strings.HasPrefix(ref, "/assets/") {
		if _, ok := s.assets.Resolve(ref); ok {
			return "image", true
		}
		return "", false
	}
	if it, ok := s.MediaFind(ref); ok {
		return it.Kind, true
	}
	return "", false
}

// resolveScreenURL resolves a screen media reference to a servable URL.
func (s *Service) resolveScreenURL(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	if strings.HasPrefix(ref, "/screen-media/") {
		if _, ok := s.screenMediaKind(ref); ok {
			return ref, true
		}
		return "", false
	}
	if strings.HasPrefix(ref, "/assets/") {
		if _, ok := s.assets.Resolve(ref); ok {
			return ref, true
		}
		return "", false
	}
	if it, ok := s.MediaFind(ref); ok {
		return it.URL, true
	}
	return "", false
}

func (s *Service) screenMediaURL(ref string) (string, bool) { return s.resolveScreenURL(ref) }

func validScreenMediaName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	if path.Base(name) != name {
		return false
	}
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if len(stem) != 64 {
		return false
	}
	for _, c := range stem {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return screenMediaKindFromName(name) != ""
}

// validateScreenMediaBytes checks magic bytes + size for background/music
// uploads. kind is "bg" or "music". It returns the detected category.
func validateScreenMediaBytes(kind, name string, data []byte) (ext, mime, cat string, err error) {
	ext = strings.ToLower(path.Ext(name))
	if len(data) == 0 {
		return "", "", "", screenErr("UNSUPPORTED_MEDIA", "empty file")
	}
	four := data
	if len(four) > 12 {
		four = four[:12]
	}
	isFTYP := len(four) >= 8 && string(four[4:8]) == "ftyp"
	webm := len(data) >= 4 && data[0] == 0x1A && data[1] == 0x45 && data[2] == 0xDF && data[3] == 0xA3
	ogg := len(data) >= 4 && string(data[:4]) == "OggS"
	mp3 := (len(data) >= 3 && string(data[:3]) == "ID3") ||
		(len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0)
	// ISO-BMFF brands: mp4/m4a video brand vs M4A audio brand.
	brand := ""
	if isFTYP {
		end := 12
		if len(data) < end {
			end = len(data)
		}
		if end > 8 {
			brand = string(data[8:end])
		}
	}
	switch kind {
	case "music":
		if len(data) > MaxScreenMusicBytes {
			return "", "", "", screenErr("UNSUPPORTED_MEDIA", "music file exceeds 20 MB")
		}
		switch {
		case mp3:
			return ".mp3", "audio/mpeg", "audio", nil
		case ogg:
			return ".ogg", "audio/ogg", "audio", nil
		case isFTYP && (brand == "M4A " || brand == "M4B " || ext == ".m4a"):
			return ".m4a", "audio/mp4", "audio", nil
		}
		return "", "", "", screenErr("UNSUPPORTED_MEDIA", "music must be MP3, OGG or M4A")
	case "bg":
		if webm {
			if len(data) > MaxScreenVideoBytes {
				return "", "", "", screenErr("UNSUPPORTED_MEDIA", "video file exceeds 50 MB")
			}
			return ".webm", "video/webm", "video", nil
		}
		if isFTYP && ext != ".m4a" && brand != "M4A " {
			if len(data) > MaxScreenVideoBytes {
				return "", "", "", screenErr("UNSUPPORTED_MEDIA", "video file exceeds 50 MB")
			}
			return ".mp4", "video/mp4", "video", nil
		}
		if len(data) > MaxScreenImageBytes {
			return "", "", "", screenErr("UNSUPPORTED_MEDIA", "image file exceeds 10 MB")
		}
		// Image: validated properly by the optimizer in the handler.
		return "", "", "image", nil
	}
	return "", "", "", screenErr("UNSUPPORTED_MEDIA", "unknown media kind")
}

// handleScreenMediaUpload implements POST /api/screen/media (multipart:
// "file", field "kind" = "bg" or "music"). Returns {url, mime, kind}.
func (s *Server) handleScreenMediaUpload(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind == "" {
		kind = "bg"
	}
	if kind != "bg" && kind != "music" && kind != "background" && kind != "video" && kind != "image" && kind != "audio" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "kind must be bg or music")
		return
	}
	maxBytes := int64(MaxScreenVideoBytes)
	if kind == "music" || kind == "audio" {
		kind = "music"
		maxBytes = MaxScreenMusicBytes
	} else {
		kind = "bg"
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(2<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "upload is too large")
		return
	}
	defer r.MultipartForm.RemoveAll()
	fh := firstFile(r, "file")
	if fh == nil {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "file field is required")
		return
	}
	data, err := readPartFile(fh, maxBytes+1)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "upload is too large")
		return
	}
	ext, mime, cat, verr := validateScreenMediaBytes(kind, fh.Filename, data)
	if verr != nil {
		writeScreenError(w, verr)
		return
	}
	if cat == "image" {
		res, oerr := s.svc.assets.OptimizeBytes(data, assets.KindBrandLogo)
		if oerr != nil {
			writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA", "the image could not be decoded")
			return
		}
		url, serr := s.svc.assets.StoreResult(res)
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not store image")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "url": url, "kind": "image", "mime": res.MIME, "bytes": len(res.Bytes)})
		return
	}
	if kind == "music" && cat != "audio" {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA", "music must be MP3, OGG or M4A")
		return
	}
	if kind == "bg" && cat != "video" && cat != "image" {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA", "background must be an image, WebM or MP4 video")
		return
	}
	sum := sha256.Sum256(data)
	name := hex.EncodeToString(sum[:]) + ext
	dir := s.svc.ScreenMediaDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not store media")
		return
	}
	dst := filepath.Join(dir, name)
	if _, err := os.Stat(dst); err != nil {
		tmp := dst + ".tmp"
		if werr := os.WriteFile(tmp, data, 0o644); werr != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not store media")
			return
		}
		_ = os.Rename(tmp, dst)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "url": "/screen-media/" + name, "kind": cat, "mime": mime, "bytes": len(data), "name": fh.Filename,
	})
}

// handleScreenMediaBlob serves uploaded screen videos/audio with Range
// support (OBS/browser video playback needs byte ranges).
func (s *Server) handleScreenMediaBlob(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validScreenMediaName(name) {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.svc.ScreenMediaDir(), name)
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch screenMediaKindFromName(name) {
	case "video":
		if strings.HasSuffix(name, ".webm") {
			w.Header().Set("Content-Type", "video/webm")
		} else {
			w.Header().Set("Content-Type", "video/mp4")
		}
	case "audio":
		switch path.Ext(name) {
		case ".mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
		case ".ogg":
			w.Header().Set("Content-Type", "audio/ogg")
		default:
			w.Header().Set("Content-Type", "audio/mp4")
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// applyRenditionSizes installs the admin-configured size table from the
// settings JSON (empty or invalid entries keep the defaults).
func applyRenditionSizes(raw string) {
	table := assets.DefaultRenditionSizes()
	if strings.TrimSpace(raw) != "" {
		var custom map[string]struct {
			W int `json:"w"`
			H int `json:"h"`
		}
		if json.Unmarshal([]byte(raw), &custom) == nil {
			for k, v := range custom {
				if _, ok := table[k]; ok && v.W >= 32 && v.H >= 32 && v.W <= 4096 && v.H <= 4096 {
					table[k] = assets.RenditionSize{W: v.W, H: v.H}
				}
			}
		}
	}
	assets.SetRenditionSizes(table)
}

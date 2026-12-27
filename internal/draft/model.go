package draft

import (
	"encoding/json"
	"strings"
)

const (
	StatusIdle    = "idle"
	StatusRunning = "running"
	StatusPaused  = "paused"
	StatusDone    = "done"
)

const (
	SideBlue = "blue"
	SideRed  = "red"
	SideBoth = "both"
)

const (
	ActionBan  = "ban"
	ActionPick = "pick"
	ActionSwap = "swap"
)

// History kinds. Every mutation that can be undone gets one.
const (
	KindDraft   = "draft"
	KindSkip    = "skip"
	KindSwap    = "swap"
	KindSwapEnd = "swapend"
)

// Hero is catalog data, not part of the live state broadcast.
//
// Two image variants are kept: Avatar (small square icon for the admin grid,
// ban slots and the lock dialog) and Portrait (large art for pick slots and
// the loading screen). Crops are per-usage focus points for rendition
// generation. Img is the legacy single image and always mirrors Avatar when
// empty.
type Hero struct {
	ID       int      `json:"id"`
	LegacyID string   `json:"legacyId,omitempty"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Role2    string   `json:"role2,omitempty"`
	Lanes    []string `json:"lanes,omitempty"`
	Tier     string   `json:"tier"`
	Avatar   string   `json:"avatar,omitempty"`
	Portrait string   `json:"portrait,omitempty"`
	// PortraitKind records how the portrait was produced: "art" (full art),
	// "icon-fallback" (no art yet, overlays fall back to the avatar) or
	// "manual" (uploaded/assigned by the operator; never overwritten by
	// automatic portrait fetches).
	PortraitKind string `json:"portraitKind,omitempty"`
	// PortraitMissing is true when no portrait art exists yet.
	PortraitMissing bool `json:"portraitMissing,omitempty"`
	// PortraitResolution is the stored size of the portrait (w × h px).
	PortraitResolution *ImageSize `json:"portraitResolution,omitempty"`
	// LowRes is true when the stored portrait is below 600 px on the short
	// side; overlays should flag it rather than hiding it silently.
	LowRes bool `json:"lowRes,omitempty"`
	// Img is kept for older clients and for the admin editor; it is
	// normalized to Avatar on load and by validateHero.
	Img string `json:"img"`
	// CropX/CropY are the legacy single crop, kept for backward compat. New
	// code uses Crops[usage] for per-usage focus points (loading, pick, ban).
	CropX float64 `json:"cropX,omitempty"`
	CropY float64 `json:"cropY,omitempty"`
	// Crops maps usage ("loading", "pick", "ban") to a focus point
	// (x, y in 0..100, zoom ≥ 1.0) used by the rendition endpoint.
	Crops map[string]Crop `json:"crops,omitempty"`
	// Info carries source extras (specialties, relations, difficulty…)
	// shown read-only on the hero editor.
	Info map[string]any `json:"info,omitempty"`
	// Edited lists fields the admin changed by hand ("role", "role2",
	// "lanes", "tier", "crop", "img", "avatar", "portrait", "name"). Hero
	// sync never overwrites them unless "overwrite my edits" is ticked.
	Edited []string `json:"edited,omitempty"`
	// NeedsTier marks a hero imported with the default tier until the
	// admin picks one.
	NeedsTier bool `json:"needsTier,omitempty"`
	// RemoteID is the id used by the hero source ("official:133" or
	// "fandom:Miya"), so re-syncs match heroes even after a rename.
	RemoteID string `json:"remoteId,omitempty"`
}

// Crop is a per-usage focus point for rendition generation.
type Crop struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

// ImageSize is a width × height in pixels.
type ImageSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

// DefaultCrop is the centre-focus crop used when no per-usage crop is set.
var DefaultCrop = Crop{X: 50, Y: 50, Zoom: 1.0}

// CropFor returns the per-usage crop for the hero, falling back to the legacy
// cropX/cropY and then to the default centre focus.
func (h Hero) CropFor(usage string) Crop {
	if h.Crops != nil {
		if c, ok := h.Crops[usage]; ok {
			return c
		}
	}
	if h.CropX != 0 || h.CropY != 0 {
		return Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
	}
	return DefaultCrop
}

// Portrait kind constants.
const (
	PortraitKindArt          = "art"
	PortraitKindIconFallback = "icon-fallback"
	PortraitKindManual       = "manual"
)

// HeroDisplayImage is the portrait when present, else the avatar, else Img.
func (h Hero) HeroDisplayImage() string {
	if h.Portrait != "" {
		return h.Portrait
	}
	return h.ThumbImage()
}

// ImageURL resolves a catalog image reference to a loadable path: seed
// references ("heroes/Miya.png") become "/seed/heroes/Miya.png".
func ImageURL(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "/") || strings.Contains(ref, "://") || strings.HasPrefix(ref, "data:") {
		return ref
	}
	return "/" + ref
}

// HeroThumbImage is the small square icon used where portraits do not fit.
func (h Hero) ThumbImage() string {
	if h.Avatar != "" {
		return h.Avatar
	}
	return h.Img
}

// IsEdited reports whether field was changed by hand.
func (h Hero) IsEdited(field string) bool {
	for _, f := range h.Edited {
		if f == field {
			return true
		}
	}
	return false
}

type Spell struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Img  string `json:"img"`
}

type Player struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Img  string `json:"img,omitempty"`
	// HeadImg is the 256x256 WebP head cutout shown by the frame's playerHeads
	// elements. Unlike Img (a full-body photo), it follows the player when
	// sides are swapped or the next game starts.
	HeadImg string `json:"headImg,omitempty"`
	// HeadFx/HeadFy are the 0..1 focus point used to re-crop HeadImg from Img.
	HeadFx float64 `json:"headFx,omitempty"`
	HeadFy float64 `json:"headFy,omitempty"`
	// Spell is only the pre-fill default used by the lock dialog. The spell a
	// player actually took in a game lives on the pick's Lock record.
	Spell string `json:"spell,omitempty"`
}

type Team struct {
	Name         string    `json:"name"`
	Code         string    `json:"code"`
	Logo         string    `json:"logo,omitempty"`
	Score        int       `json:"score"`
	CameraFeedID string    `json:"cameraFeedId,omitempty"`
	Players      [5]Player `json:"players"`
}

// Step is one expanded ban/pick/swap slot.
type Step struct {
	Side   string `json:"side"`
	Action string `json:"action"`
}

// Turn is a run of consecutive steps with the same Side and Action. A swap is
// always its own turn with side "both". TimerSec overrides the action timer
// for this turn only (the duration is for the whole turn, not per slot).
type Turn struct {
	Side     string `json:"side"`
	Action   string `json:"action"`
	Count    int    `json:"count"`
	TimerSec *int   `json:"timerSec,omitempty"`
}

// Lock is one ban or pick record. Slot is the 1-based index within the side's
// slots for that action. PlayerIndex is 0-based for picks and -1 for bans or
// skipped picks. SpellID is the chosen battle spell for picks ("" = none).
type Lock struct {
	HeroID      int    `json:"heroId"`
	Slot        int    `json:"slot"`
	PlayerIndex int    `json:"playerIndex"`
	SpellID     string `json:"spellId"`
	Skipped     bool   `json:"skipped,omitempty"`
}

// HistoryEntry is enough to reverse every engine mutation.
type HistoryEntry struct {
	Kind   string `json:"kind"`
	Side   string `json:"side,omitempty"`
	Action string `json:"action,omitempty"`
	HeroID int    `json:"heroId,omitempty"`
	Slot   int    `json:"slot,omitempty"`
	Index  int    `json:"index,omitempty"` // legacy slot index (0-based)
	I      int    `json:"i,omitempty"`
	J      int    `json:"j,omitempty"`
	Step   int    `json:"step"`
}

// TimerState is server-authoritative. Clients count down locally from
// EndsAtUnixMs after correcting for ServerNowMs; ticks are never broadcast.
// One timer covers an entire turn.
type TimerState struct {
	Phase        string `json:"phase"`
	DurationMs   int64  `json:"durationMs"`
	EndsAtUnixMs int64  `json:"endsAtUnixMs,omitempty"`
	RemainingMs  int64  `json:"remainingMs,omitempty"`
	ServerNowMs  int64  `json:"serverNowMs"`
}

type Draft struct {
	Status  string            `json:"status"`
	Step    int               `json:"step"`
	Bans    map[string][]Lock `json:"bans"`
	Picks   map[string][]Lock `json:"picks"`
	History []HistoryEntry    `json:"history"`
	Timer   TimerState        `json:"timer"`
	// OT is a per-side reserve of extra milliseconds, consumed once the
	// main turn timer reaches zero.
	OT map[string]int64 `json:"ot,omitempty"`

	// Derived turn position, recomputed by the engine on every change and
	// sent to clients so every view agrees on the active turn.
	TurnIndex   int `json:"turnIndex"`
	TurnCount   int `json:"turnCount"`
	SlotInTurn  int `json:"slotInTurn"`
	SlotsInTurn int `json:"slotsInTurn"`
}

type Settings struct {
	BanTimer        int    `json:"banTimer"`
	PickTimer       int    `json:"pickTimer"`
	SwapTimer       int    `json:"swapTimer"`
	PrepTimer       int    `json:"prepTimer"`
	OvertimeTimer   int    `json:"overtimeTimer"`
	AutoAdvance     bool   `json:"autoAdvance"`
	SoundAlerts     bool   `json:"soundAlerts"`
	WarnAt10        bool   `json:"warnAt10"`
	CritAt5         bool   `json:"critAt5"`
	OnTimeout       string `json:"onTimeout"`
	ShowPlayerNames bool   `json:"showPlayerNames"`
	ShowHeroRoles   bool   `json:"showHeroRoles"`
	ShowTeamLogos   bool   `json:"showTeamLogos"`
	ShowScores      bool   `json:"showScores"`
	ShowHexBg       bool   `json:"showHexBg"`
	ShowDraftOrder  bool   `json:"showDraftOrder"`
	HeroSortOrder   string `json:"heroSortOrder"`
	// "Show on stream" group. Pointer-free bools default to true in
	// normalizeSettings (they were introduced after the first state file).
	ShowTimer           bool `json:"showTimer"`
	ShowActionLabel     bool `json:"showActionLabel"`
	ShowTournamentBar   bool `json:"showTournamentBar"`
	ChevronTowardCenter bool `json:"chevronTowardCenter"`
	// ShowPauseIndicator is the one deliberate status mark allowed on
	// stream, and it is off by default.
	ShowPauseIndicator bool `json:"showPauseIndicator"`
	// Sixth follow-up settings.
	ShowHeroBadge             bool `json:"showHeroBadge"`
	HeadsDefaultVisible       bool `json:"headsDefaultVisible"`
	KeepLineupOrder           bool `json:"keepLineupOrder"`
	ResetRoleChipAfterLock    bool `json:"resetRoleChipAfterLock"`
	AutoHideHeadsSec          int  `json:"autoHideHeadsSec"`
	AutoShowHeadsOnGameChange bool `json:"autoShowHeadsOnGameChange"`
	// Seventh follow-up settings.
	ShowLaneIcon          bool   `json:"showLaneIcon"`
	RoleIconsJSON         string `json:"roleIcons,omitempty"`         // JSON map of role name -> media id/URL (operator uploaded)
	RoleIconsImportedJSON string `json:"roleIconsImported,omitempty"` // JSON map auto-discovered from the official site
	LoadingLayout         string `json:"loadingLayout,omitempty"`     // "split"|"overlay"|"tall"
	LoadingRoleLabel      bool   `json:"loadingRoleLabel,omitempty"`
	LoadingFit            string `json:"loadingFit,omitempty"`      // "cover"|"contain-top"
	LoadingHeroZone       int    `json:"loadingHeroZone,omitempty"` // hero zone height % (0 = layout default)
	LoadingPlayer         string `json:"loadingPlayer,omitempty"`   // "overlay"|"below"|"off"
	LoadingGap            int    `json:"loadingGap,omitempty"`      // card gap px (0 = default 8)
	LoadingMargin         int    `json:"loadingMargin,omitempty"`   // side margin px (0 = default 48)
	LoadingNameSize       int    `json:"loadingNameSize,omitempty"` // player name px (0 = default 30, min 16)
	RenditionSizesJSON    string `json:"renditionSizes,omitempty"`  // JSON map usage -> {w,h} (empty = defaults)
	RoleIconsNote         string `json:"roleIconsNote,omitempty"`
}

type Tournament struct {
	Name   string `json:"name"`
	Stage  string `json:"stage"`
	Match  string `json:"match"`
	BestOf int    `json:"bestOf"`
	Date   string `json:"date,omitempty"`
	// Season is the free-form season label shown in the frame ({season}).
	Season string `json:"season"`
	// GameNo is the authoritative game number ("GAME 2" plates, {game}).
	// 0 means reset / before the first game; the frame plate still shows
	// GAME 1 then. States from before it existed are migrated from the Match
	// label. gameNoSet distinguishes an explicit 0 from a missing legacy field.
	GameNo    int  `json:"gameNo"`
	gameNoSet bool `json:"-"`
}

// UnmarshalJSON records whether gameNo was present so a stored 0 (after a
// reset) survives a reload while legacy states still migrate from the Match
// label.
func (t *Tournament) UnmarshalJSON(b []byte) error {
	type alias Tournament
	aux := struct {
		*alias
		GameNo *int `json:"gameNo"`
	}{alias: (*alias)(t)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	if aux.GameNo != nil {
		t.GameNo = *aux.GameNo
		t.gameNoSet = true
	} else {
		t.GameNo = 0
		t.gameNoSet = false
	}
	return nil
}

// Lineup stores one team's player-head row order for one game. Order lists
// player indexes (0..4) from top to bottom. Mode is "draft", "player", "lane",
// "custom" or "heroes" (the latter derived from the picked hero ids).
type Lineup struct {
	TeamID string `json:"teamId"`
	GameNo int    `json:"gameNo"`
	Mode   string `json:"mode"`
	Order  [5]int `json:"order"`
	Heroes [5]int `json:"heroes,omitempty"`
}

// TeamID is the stable team identity used by lineups. The team code is
// preferred because it survives a side swap (the Team object moves as a unit).
func TeamID(t Team) string {
	if c := strings.TrimSpace(t.Code); c != "" {
		return c
	}
	if n := strings.TrimSpace(t.Name); n != "" {
		return n
	}
	return "team"
}

type State struct {
	Revision   int64      `json:"revision"`
	Sequence   []Turn     `json:"sequence"`
	Blue       Team       `json:"blue"`
	Red        Team       `json:"red"`
	Draft      Draft      `json:"draft"`
	Settings   Settings   `json:"settings"`
	Tournament Tournament `json:"tournament"`
	Lineups    []Lineup   `json:"lineups,omitempty"`
	Screen     *Screen    `json:"screen,omitempty"`
	UpdatedAt  int64      `json:"updatedAt"`
}

// Screen is the pre-show/break/ending screen state. Kept as a pointer so
// legacy states without it remain valid (nil = defaults applied on read).
type Screen struct {
	Mode      string    `json:"mode"`   // starting|break|next|ending|""
	Locked    bool      `json:"locked"` // when true, /screen/<mode> routes ignore live changes
	Countdown Countdown `json:"countdown"`
	// Per-mode content (headline, sub-text, block toggles…).
	Content    map[string]ScreenContent `json:"content,omitempty"`
	Presets    []CountdownPreset        `json:"presets,omitempty"`
	Schedule   []ScheduleItem           `json:"schedule,omitempty"`
	Ticker     []string                 `json:"ticker,omitempty"`
	Socials    []SocialEntry            `json:"socials,omitempty"`
	Background ScreenBackground         `json:"background,omitempty"`
	Music      ScreenMusic              `json:"music,omitempty"`
}

type ScreenContent struct {
	Headline       string `json:"headline,omitempty"`
	SubText        string `json:"subText,omitempty"`
	ShowHeader     bool   `json:"showHeader"`
	ShowUpNext     bool   `json:"showUpNext"`
	ShowSchedule   bool   `json:"showSchedule"`
	ShowCasters    bool   `json:"showCasters"`
	ShowSponsors   bool   `json:"showSponsors"`
	ShowSocials    bool   `json:"showSocials"`
	ShowTicker     bool   `json:"showTicker"`
	CountdownStyle string `json:"countdownStyle,omitempty"` // digits|digits-bar|digits-ring
	LiveInLabel    string `json:"liveInLabel,omitempty"`
	UpNextSource   string `json:"upNextSource,omitempty"` // teams|schedule
	OnZeroText     string `json:"onZeroText,omitempty"`
	OnZeroHoldSec  int    `json:"onZeroHoldSec,omitempty"`
	OnZeroAfter    string `json:"onZeroAfter,omitempty"` // hold|fadeOut|none
	OnZeroSound    string `json:"onZeroSound,omitempty"`
	OnZeroObsScene string `json:"onZeroObsScene,omitempty"`
	ShowPause      bool   `json:"showPause,omitempty"`
	TickerSpeed    int    `json:"tickerSpeed,omitempty"` // px/sec, default 90
	ShowCountdown  bool   `json:"showCountdown"`
	ShowHeadline   bool   `json:"showHeadline"`
	ShowLast10     bool   `json:"showLast10"`
}

type Countdown struct {
	Status      string       `json:"status"` // idle|running|paused|done
	Kind        string       `json:"kind"`   // duration|target
	DurationMs  int64        `json:"durationMs"`
	EndsAtMs    int64        `json:"endsAtMs"`
	RemainingMs int64        `json:"remainingMs"`
	Label       string       `json:"label,omitempty"`
	OnZero      ScreenOnZero `json:"onZero"`
}

// ScreenOnZero is what the /screen page shows when the countdown reaches zero.
type ScreenOnZero struct {
	Text     string `json:"text,omitempty"`
	HoldSec  int    `json:"holdSec,omitempty"`
	After    string `json:"after,omitempty"` // hold|fadeOut|none
	Sound    string `json:"sound,omitempty"`
	ObsScene string `json:"obsScene,omitempty"`
}

type CountdownPreset struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	DurationMs int64  `json:"durationMs"`
	Time       string `json:"time,omitempty"`
	Date       string `json:"date,omitempty"`
	TZ         string `json:"tz,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Label      string `json:"label,omitempty"`
}

type ScheduleItem struct {
	ID      string `json:"id"`
	Time    string `json:"time,omitempty"`    // free text (e.g. "19:30")
	SortKey string `json:"sortKey,omitempty"` // sortable value
	TeamA   string `json:"teamA,omitempty"`
	TeamB   string `json:"teamB,omitempty"`
	LogoA   string `json:"logoA,omitempty"`
	LogoB   string `json:"logoB,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Status  string `json:"status,omitempty"` // upcoming|live|done
}

type SocialEntry struct {
	ID     string `json:"id"`
	Icon   string `json:"icon,omitempty"` // facebook|tiktok|youtube|instagram|x|discord
	Handle string `json:"handle,omitempty"`
}

type ScreenBackground struct {
	Kind         string `json:"kind,omitempty"` // none|gradient|image|video
	MediaID      string `json:"mediaId,omitempty"`
	Overlay      int    `json:"overlay"` // 0-100 darkness overlay
	ReduceMotion bool   `json:"reduceMotion,omitempty"`
}

type ScreenMusic struct {
	Enabled    bool   `json:"enabled"`
	MediaID    string `json:"mediaId,omitempty"`
	Volume     int    `json:"volume"` // 0-100
	Loop       bool   `json:"loop"`
	FadeInSec  int    `json:"fadeInSec"`
	FadeOutSec int    `json:"fadeOutSec"`
}

func (s State) Clone() State {
	c := s
	c.Sequence = cloneTurns(s.Sequence)
	c.Draft.Bans = cloneLocks(s.Draft.Bans)
	c.Draft.Picks = cloneLocks(s.Draft.Picks)
	c.Draft.History = append([]HistoryEntry(nil), s.Draft.History...)
	c.Lineups = append([]Lineup(nil), s.Lineups...)
	if s.Screen != nil {
		sc := *s.Screen
		c.Screen = &sc
		if sc.Content != nil {
			old := sc.Content
			c.Screen.Content = make(map[string]ScreenContent, len(old))
			for k, v := range old {
				c.Screen.Content[k] = v
			}
		}
		if sc.Presets != nil {
			c.Screen.Presets = append([]CountdownPreset(nil), sc.Presets...)
		}
		if sc.Schedule != nil {
			c.Screen.Schedule = append([]ScheduleItem(nil), sc.Schedule...)
		}
		if sc.Ticker != nil {
			c.Screen.Ticker = append([]string(nil), sc.Ticker...)
		}
		if sc.Socials != nil {
			c.Screen.Socials = append([]SocialEntry(nil), sc.Socials...)
		}
	}
	if s.Draft.OT != nil {
		c.Draft.OT = make(map[string]int64, len(s.Draft.OT))
		for k, v := range s.Draft.OT {
			c.Draft.OT[k] = v
		}
	}
	return c
}

func cloneTurns(in []Turn) []Turn {
	out := make([]Turn, len(in))
	for i, t := range in {
		out[i] = t
		if t.TimerSec != nil {
			v := *t.TimerSec
			out[i].TimerSec = &v
		}
	}
	return out
}

func cloneLocks(in map[string][]Lock) map[string][]Lock {
	out := make(map[string][]Lock, len(in))
	for k, v := range in {
		// Keep an empty non-nil slice so JSON always emits [] rather than null.
		out[k] = append(make([]Lock, 0, len(v)), v...)
	}
	return out
}

// StepLabel is used for overlay toasts.
func StepLabel(s Step) string {
	if s.Action == ActionSwap || s.Side == SideBoth {
		return "SWAP PHASE"
	}
	return strings.ToUpper(s.Side) + " SIDE – " + strings.ToUpper(s.Action)
}

// TurnLabel describes a turn, e.g. "RED SIDE – PICK" or "SWAP PHASE".
func TurnLabel(t Turn) string {
	if t.Action == ActionSwap || t.Side == SideBoth {
		return "SWAP PHASE"
	}
	return strings.ToUpper(t.Side) + " SIDE – " + strings.ToUpper(t.Action)
}

// TurnBanner is the overlay banner for the step at the given flat index. For
// multi-slot turns it includes the slot position ("PICK 1 OF 2").
func TurnBanner(turns []Turn, step int) string {
	ex := ExpandTurns(turns)
	if step < 0 || step >= len(ex.Steps) {
		return ""
	}
	ti := ex.TurnOf[step]
	t := turns[ti]
	if t.Action == ActionSwap || t.Side == SideBoth {
		return "SWAP PHASE"
	}
	label := TurnLabel(t)
	if t.Count > 1 {
		label += " " + itoa(ex.InTurn[step]+1) + " OF " + itoa(t.Count)
	}
	return label
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// RecomputeDerived refreshes the turn position fields on the draft. The
// engine calls this on every mutation/load so all views agree.
func (d *Draft) RecomputeDerived(turns []Turn) {
	ex := ExpandTurns(turns)
	d.TurnCount = len(turns)
	switch {
	case d.Step < 0:
		d.TurnIndex = -1
		d.SlotInTurn = 0
		d.SlotsInTurn = 0
	case d.Step >= len(ex.Steps):
		d.TurnIndex = d.TurnCount
		d.SlotInTurn = 0
		d.SlotsInTurn = 0
	default:
		ti := ex.TurnOf[d.Step]
		d.TurnIndex = ti
		d.SlotInTurn = ex.InTurn[d.Step]
		d.SlotsInTurn = turns[ti].Count
	}
}

// --- Legacy state migration -------------------------------------------------

// UnmarshalJSON accepts both the current turn/lock schema and the legacy
// flat-step/slot-array schema. Legacy flat sequences are merged into turns,
// and legacy per-side slot arrays become Lock records with 1-based slots.
func (s *State) UnmarshalJSON(b []byte) error {
	var raw struct {
		Revision   int64           `json:"revision"`
		Sequence   json.RawMessage `json:"sequence"`
		Blue       Team            `json:"blue"`
		Red        Team            `json:"red"`
		Draft      json.RawMessage `json:"draft"`
		Settings   json.RawMessage `json:"settings"`
		Tournament Tournament      `json:"tournament"`
		Lineups    []Lineup        `json:"lineups"`
		UpdatedAt  int64           `json:"updatedAt"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	s.Revision = raw.Revision
	s.Blue = raw.Blue
	s.Red = raw.Red
	s.Tournament = raw.Tournament
	s.Lineups = raw.Lineups
	s.UpdatedAt = raw.UpdatedAt
	applySettingsRaw(s, raw.Settings)

	if len(raw.Sequence) > 0 && string(raw.Sequence) != "null" {
		turns, err := decodeSequence(raw.Sequence)
		if err != nil {
			return err
		}
		s.Sequence = turns
	}
	if len(raw.Draft) > 0 && string(raw.Draft) != "null" {
		d, err := decodeDraft(raw.Draft, s.Blue, s.Red)
		if err != nil {
			return err
		}
		s.Draft = d
	}
	return nil
}

// onStreamKeys are the on-stream toggles that default to ON. They are plain
// bools in Settings, so a settings object from before they existed would
// decode them as false; we only trust a key that is present in the JSON.
var onStreamKeys = map[string]bool{
	"showTimer": true, "showActionLabel": true, "showTournamentBar": true, "showScores": true,
}

func applySettingsRaw(s *State, raw json.RawMessage) {
	var probe map[string]json.RawMessage
	present := map[string]bool{}
	if len(raw) > 0 && json.Unmarshal(raw, &probe) == nil {
		for k := range probe {
			present[k] = true
		}
	}
	var st Settings
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &st)
	}
	s.Settings = st
	defaults := DefaultSettings()
	for k := range onStreamKeys {
		if present[k] {
			continue
		}
		switch k {
		case "showTimer":
			s.Settings.ShowTimer = defaults.ShowTimer
		case "showActionLabel":
			s.Settings.ShowActionLabel = defaults.ShowActionLabel
		case "showTournamentBar":
			s.Settings.ShowTournamentBar = defaults.ShowTournamentBar
		case "showScores":
			s.Settings.ShowScores = defaults.ShowScores
		}
	}
}

func decodeSequence(raw json.RawMessage) ([]Turn, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, nil
	}
	hasCount := false
	for _, it := range items {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(it, &probe); err != nil {
			return nil, err
		}
		if _, ok := probe["count"]; ok {
			hasCount = true
			break
		}
	}
	if hasCount {
		out := make([]Turn, 0, len(items))
		for _, it := range items {
			var t Turn
			if err := json.Unmarshal(it, &t); err != nil {
				return nil, err
			}
			if t.Count <= 0 {
				t.Count = 1
			}
			out = append(out, t)
		}
		return out, nil
	}
	steps := make([]Step, 0, len(items))
	for _, it := range items {
		var st Step
		if err := json.Unmarshal(it, &st); err != nil {
			return nil, err
		}
		steps = append(steps, st)
	}
	return TurnsFromSteps(steps), nil
}

type draftWire struct {
	Status  string           `json:"status"`
	Step    int              `json:"step"`
	Bans    json.RawMessage  `json:"bans"`
	Picks   json.RawMessage  `json:"picks"`
	History json.RawMessage  `json:"history"`
	Timer   TimerState       `json:"timer"`
	OT      map[string]int64 `json:"ot"`

	TurnIndex   int `json:"turnIndex"`
	TurnCount   int `json:"turnCount"`
	SlotInTurn  int `json:"slotInTurn"`
	SlotsInTurn int `json:"slotsInTurn"`
}

func decodeDraft(raw json.RawMessage, blue, red Team) (Draft, error) {
	var w draftWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return Draft{}, err
	}
	d := Draft{
		Status:      w.Status,
		Step:        w.Step,
		Bans:        map[string][]Lock{SideBlue: {}, SideRed: {}},
		Picks:       map[string][]Lock{SideBlue: {}, SideRed: {}},
		History:     []HistoryEntry{},
		Timer:       w.Timer,
		OT:          w.OT,
		TurnIndex:   w.TurnIndex,
		TurnCount:   w.TurnCount,
		SlotInTurn:  w.SlotInTurn,
		SlotsInTurn: w.SlotsInTurn,
	}
	teams := map[string]Team{SideBlue: blue, SideRed: red}
	for _, side := range []string{SideBlue, SideRed} {
		bans, err := decodeLocks(w.Bans, side, ActionBan, teams[side])
		if err != nil {
			return Draft{}, err
		}
		picks, err := decodeLocks(w.Picks, side, ActionPick, teams[side])
		if err != nil {
			return Draft{}, err
		}
		d.Bans[side] = bans
		d.Picks[side] = picks
	}
	if len(w.History) > 0 && string(w.History) != "null" {
		if err := json.Unmarshal(w.History, &d.History); err != nil {
			return Draft{}, err
		}
		for i := range d.History {
			h := &d.History[i]
			if h.Kind == KindDraft || h.Kind == KindSkip {
				if h.Slot <= 0 {
					h.Slot = h.Index + 1
				}
			}
		}
	}
	if d.History == nil {
		d.History = []HistoryEntry{}
	}
	return d, nil
}

// decodeLocks accepts either the legacy per-side array of slots (indexed
// 0-based, no slot field) or the current array of Lock records.
func decodeLocks(raw json.RawMessage, side, action string, team Team) ([]Lock, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []Lock{}, nil
	}
	var bySide map[string][]json.RawMessage
	if err := json.Unmarshal(raw, &bySide); err != nil {
		return nil, err
	}
	items := bySide[side]
	if items == nil {
		return []Lock{}, nil
	}
	isNew := false
	for _, it := range items {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(it, &probe); err != nil {
			return nil, err
		}
		if _, ok := probe["slot"]; ok {
			isNew = true
			break
		}
	}
	out := make([]Lock, 0, len(items))
	if isNew {
		for _, it := range items {
			var l Lock
			if err := json.Unmarshal(it, &l); err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, nil
	}
	// Legacy: array index i is slot i+1. For picks the player index is i and
	// the spell defaults to that player's pre-filled battle spell.
	for i, it := range items {
		var ls struct {
			HeroID  int  `json:"heroId"`
			Skipped bool `json:"skipped"`
		}
		if err := json.Unmarshal(it, &ls); err != nil {
			return nil, err
		}
		if i >= 5 {
			break
		}
		if ls.HeroID == 0 && !ls.Skipped {
			continue // old swap padding
		}
		l := Lock{HeroID: ls.HeroID, Slot: i + 1, PlayerIndex: -1, Skipped: ls.Skipped}
		if action == ActionPick && !ls.Skipped {
			l.PlayerIndex = i
			l.SpellID = team.Players[i].Spell
		}
		out = append(out, l)
	}
	return out, nil
}

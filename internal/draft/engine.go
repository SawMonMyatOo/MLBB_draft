package draft

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Engine is a pure, deterministic draft state machine. It performs no IO and
// knows nothing about HTTP. All mutations are serialized by an internal mutex.
type Engine struct {
	mu         sync.Mutex
	clock      Clock
	st         State
	known      func(int) bool
	knownSpell func(string) bool
	available  func() []int
	randInt    func(int) int
}

type Option func(*Engine)

// WithKnownHero validates that an applied hero exists in the catalog.
func WithKnownHero(fn func(int) bool) Option { return func(e *Engine) { e.known = fn } }

// WithKnownSpell validates pick spell IDs against the spell catalog.
func WithKnownSpell(fn func(string) bool) Option { return func(e *Engine) { e.knownSpell = fn } }

// WithAvailableHeroes supplies the IDs used by OnTimeout=random.
func WithAvailableHeroes(fn func() []int) Option { return func(e *Engine) { e.available = fn } }

// WithRandInt is injectable for deterministic random-timeout tests.
func WithRandInt(fn func(int) int) Option { return func(e *Engine) { e.randInt = fn } }

func New(clock Clock, st State, opts ...Option) *Engine {
	if clock == nil {
		clock = SystemClock{}
	}
	e := &Engine{clock: clock}
	for _, opt := range opts {
		opt(e)
	}
	if e.randInt == nil {
		e.randInt = rand.IntN
	}
	e.st = normalizeState(st)
	return e
}

func normalizeState(st State) State {
	if len(st.Sequence) == 0 {
		st.Sequence = RankedPreset()
	}
	if st.Draft.Bans == nil {
		st.Draft.Bans = map[string][]Lock{}
	}
	if st.Draft.Picks == nil {
		st.Draft.Picks = map[string][]Lock{}
	}
	for _, side := range []string{SideBlue, SideRed} {
		if st.Draft.Bans[side] == nil {
			st.Draft.Bans[side] = []Lock{}
		}
		if st.Draft.Picks[side] == nil {
			st.Draft.Picks[side] = []Lock{}
		}
		sort.SliceStable(st.Draft.Bans[side], func(i, j int) bool { return st.Draft.Bans[side][i].Slot < st.Draft.Bans[side][j].Slot })
		sort.SliceStable(st.Draft.Picks[side], func(i, j int) bool { return st.Draft.Picks[side][i].Slot < st.Draft.Picks[side][j].Slot })
	}
	if st.Draft.History == nil {
		st.Draft.History = []HistoryEntry{}
	}
	if st.Draft.OT == nil {
		st.Draft.OT = map[string]int64{}
	}
	switch st.Draft.Status {
	case StatusIdle, StatusRunning, StatusPaused, StatusDone:
	default:
		st.Draft.Status = StatusIdle
	}
	migrateTournament(&st.Tournament)
	if st.Screen == nil {
		st.Screen = &Screen{Mode: "", Content: map[string]ScreenContent{}}
	}
	ex := ExpandTurns(st.Sequence)
	if st.Draft.Status == StatusIdle {
		st.Draft.Step = -1
	}
	if st.Draft.Step < -1 {
		st.Draft.Step = -1
	}
	if st.Draft.Step > len(ex.Steps) {
		st.Draft.Step = len(ex.Steps)
	}
	st.Draft.RecomputeDerived(st.Sequence)
	return st
}

// DefaultSettings is the seed value for new installs and imports.
func DefaultSettings() Settings {
	return Settings{
		BanTimer: 30, PickTimer: 30, SwapTimer: 30, PrepTimer: 15, OvertimeTimer: 30,
		AutoAdvance: true, SoundAlerts: true, WarnAt10: true, CritAt5: true,
		OnTimeout: "skip", ShowPlayerNames: true,
		ShowTeamLogos: true, ShowScores: true, ShowHexBg: true,
		ShowDraftOrder: false, HeroSortOrder: "id",
		ShowTimer: true, ShowActionLabel: true, ShowTournamentBar: true,
		ShowPauseIndicator: false,
		ShowHeroBadge:      false, HeadsDefaultVisible: false, KeepLineupOrder: false,
		ResetRoleChipAfterLock: false, AutoHideHeadsSec: 0, AutoShowHeadsOnGameChange: false,
		// Seventh follow-up defaults: hero roles hidden on stream by default,
		// lane icons off, Split loading layout, no role label on loading.
		ShowHeroRoles:    false,
		ShowLaneIcon:     false,
		LoadingLayout:    "split",
		LoadingRoleLabel: false,
	}
}

func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Clone()
}

// Snapshot returns a copy with a fresh serverNowMs for clock-offset correction.
func (e *Engine) Snapshot() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.st.Clone()
	st.Draft.Timer.ServerNowMs = e.clock.Now().UnixMilli()
	return st
}

func (e *Engine) Revision() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Revision
}

// Touch increments the revision without changing domain data. Used when a
// catalog changes so clients can order events against the same revision.
func (e *Engine) Touch() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.bumpLocked()
}

// SetLineups replaces the persisted lineup list without bumping the revision.
// The service calls it as part of an atomic state commit (lineup reset/copy).
func (e *Engine) SetLineups(ls []Lineup) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Lineups = append([]Lineup(nil), ls...)
}

// ReplaceLineups installs the lineup list and bumps the revision. It is used
// by the lineup API so the state SSE event carries the new order.
func (e *Engine) ReplaceLineups(ls []Lineup) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Lineups = append([]Lineup(nil), ls...)
	e.bumpLocked()
}

// ScreenState returns a deep copy of the persisted /screen state. A legacy
// state without one yields an empty screen (defaults applied by the caller).
func (e *Engine) ScreenState() Screen {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Screen == nil {
		return Screen{Content: map[string]ScreenContent{}}
	}
	clone := e.st.Clone()
	return *clone.Screen
}

// SetScreen installs the /screen state and bumps the revision so the state
// SSE event carries the change. The caller commits/broadcasts the state.
func (e *Engine) SetScreen(sc Screen) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := sc
	cp.Content = make(map[string]ScreenContent, len(sc.Content))
	for k, v := range sc.Content {
		cp.Content[k] = v
	}
	cp.Presets = append([]CountdownPreset(nil), sc.Presets...)
	cp.Schedule = append([]ScheduleItem(nil), sc.Schedule...)
	cp.Ticker = append([]string(nil), sc.Ticker...)
	cp.Socials = append([]SocialEntry(nil), sc.Socials...)
	e.st.Screen = &cp
	e.bumpLocked()
}

func (e *Engine) bumpLocked() {
	e.st.Draft.RecomputeDerived(e.st.Sequence)
	e.st.Revision++
	e.st.UpdatedAt = e.clock.Now().UnixMilli()
}

func (e *Engine) seqLocked() ExpandedSeq {
	return ExpandTurns(e.st.Sequence)
}

func (e *Engine) Start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusIdle {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	if err := ValidateSequence(e.st.Sequence); err != nil {
		return err
	}
	d.Bans = map[string][]Lock{SideBlue: {}, SideRed: {}}
	d.Picks = map[string][]Lock{SideBlue: {}, SideRed: {}}
	d.History = []HistoryEntry{}
	d.OT = map[string]int64{}
	if e.st.Settings.OvertimeTimer > 0 {
		ms := int64(e.st.Settings.OvertimeTimer) * 1000
		d.OT[SideBlue] = ms
		d.OT[SideRed] = ms
	}
	ex := e.seqLocked()
	// Arm the draft at the opening step/prep, but keep it paused so the
	// operator can confirm the match is ready before the countdown begins.
	// Resume starts the timer.
	d.Status = StatusRunning
	now := e.clock.Now()
	if e.st.Settings.PrepTimer > 0 {
		d.Step = -1
		e.startPrepTimerLocked(now)
	} else {
		d.Step = 0
		e.startTimerForTurnLocked(now, ex.TurnAt(0))
	}
	if d.Timer.EndsAtUnixMs > 0 {
		rem := d.Timer.EndsAtUnixMs - now.UnixMilli()
		if rem < 0 {
			rem = 0
		}
		d.Timer.RemainingMs = rem
		d.Timer.EndsAtUnixMs = 0
	} else {
		d.Timer.RemainingMs = d.Timer.DurationMs
	}
	d.Status = StatusPaused
	e.bumpLocked()
	return nil
}

func (e *Engine) Pause() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	now := e.clock.Now()
	if d.Timer.EndsAtUnixMs > 0 {
		rem := d.Timer.EndsAtUnixMs - now.UnixMilli()
		if rem < 0 {
			rem = 0
		}
		d.Timer.RemainingMs = rem
		d.Timer.EndsAtUnixMs = 0
	}
	d.Status = StatusPaused
	e.bumpLocked()
	return nil
}

func (e *Engine) Resume() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusPaused {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	d.Status = StatusRunning
	// A paused timer with time left resumes from that remaining time. A timer
	// recovered after its deadline already passed (remaining is zero) resumes
	// with an immediate deadline so the scheduler can expire the turn; when
	// auto-advance is off it stays frozen at zero as usual.
	if d.Timer.DurationMs > 0 && (d.Timer.RemainingMs > 0 || e.st.Settings.AutoAdvance) {
		rem := d.Timer.RemainingMs
		if rem < 0 {
			rem = 0
		}
		d.Timer.EndsAtUnixMs = e.clock.Now().Add(time.Duration(rem) * time.Millisecond).UnixMilli()
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) Reset() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Reset Draft also returns the automatic game number to 0; the frame
	// plate keeps showing GAME 1 until the next Next Game advances it.
	e.st.Tournament.SetGameNumber(0)
	e.st.Tournament.Match = syncGameLabel(e.st.Tournament.Match, 1)
	e.resetLocked()
	e.bumpLocked()
	return nil
}

// resetLocked clears picks, bans, history and timer but keeps teams, order
// and settings. The caller bumps the revision.
func (e *Engine) resetLocked() {
	d := &e.st.Draft
	d.Status = StatusIdle
	d.Step = -1
	d.Bans = map[string][]Lock{SideBlue: {}, SideRed: {}}
	d.Picks = map[string][]Lock{SideBlue: {}, SideRed: {}}
	d.History = []HistoryEntry{}
	d.Timer = TimerState{Phase: "idle"}
	d.OT = map[string]int64{}
	// Lineups reset to Custom order for the new/current game unless "Keep
	// lineup order" is ticked, in which case the team's latest earlier-game
	// order is copied forward and replaces any record for this game. Other
	// games' records stay so "Copy from previous game" still works.
	gameNo := e.st.Tournament.GameNumber()
	if e.st.Settings.KeepLineupOrder {
		for _, team := range []Team{e.st.Blue, e.st.Red} {
			tid := TeamID(team)
			var best *Lineup
			for i := range e.st.Lineups {
				l := e.st.Lineups[i]
				if l.TeamID == tid && l.GameNo != gameNo && (best == nil || l.GameNo > best.GameNo) {
					cp := l
					best = &cp
				}
			}
			if best != nil {
				cp := *best
				cp.GameNo = gameNo
				e.st.Lineups = SetLineup(e.st.Lineups, cp)
			}
		}
	} else {
		kept := e.st.Lineups[:0]
		for _, l := range e.st.Lineups {
			if l.GameNo != gameNo {
				kept = append(kept, l)
			}
		}
		e.st.Lineups = kept
	}
}

// Apply locks a hero into the current step using sensible defaults for slot,
// player and spell. Lock is the full API used by the admin dialog.
func (e *Engine) Apply(heroID int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	ex := e.seqLocked()
	slot, playerIndex, spellID := 0, -1, ""
	if d.Step >= 0 && d.Step < len(ex.Steps) {
		step := ex.Steps[d.Step]
		if step.Action == ActionBan || step.Action == ActionPick {
			slot = e.nextFreeSlotLocked(step.Side, step.Action)
			if step.Action == ActionPick {
				playerIndex = e.lowestFreePlayerLocked(step.Side)
				if playerIndex >= 0 {
					spellID = e.defaultSpellLocked(step.Side, playerIndex)
				}
			}
		}
	}
	if err := e.applyLocked(d.Step, heroID, slot, playerIndex, spellID, e.clock.Now()); err != nil {
		return err
	}
	e.bumpLocked()
	return nil
}

// Lock validates and applies one ban/pick slot for the current turn.
func (e *Engine) Lock(expectedStep, heroID, slot, playerIndex int, spellID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.applyLocked(expectedStep, heroID, slot, playerIndex, spellID, e.clock.Now()); err != nil {
		return err
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) applyLocked(expectedStep, heroID, slot, playerIndex int, spellID string, now time.Time) error {
	d := &e.st.Draft
	if d.Status != StatusRunning {
		return fmt.Errorf("%w: draft is %s", ErrNotRunning, d.Status)
	}
	if d.Step < 0 {
		return fmt.Errorf("%w: preparation countdown running", ErrNotRunning)
	}
	ex := e.seqLocked()
	if d.Step >= len(ex.Steps) {
		return fmt.Errorf("%w: step %d", ErrInvalidStep, d.Step)
	}
	step := ex.Steps[d.Step]
	if step.Action != ActionBan && step.Action != ActionPick {
		return fmt.Errorf("%w: current step is %s", ErrNotAPickStep, step.Action)
	}
	if step.Side != SideBlue && step.Side != SideRed {
		return fmt.Errorf("%w: step side is %s", ErrInvalidStep, step.Side)
	}
	if expectedStep != d.Step {
		return fmt.Errorf("%w: expected %d, current %d", ErrStaleStep, expectedStep, d.Step)
	}
	total := e.totalSlotsLocked(step.Side, step.Action)
	if slot < 1 || slot > total {
		return fmt.Errorf("%w: slot %d (must be 1..%d)", ErrInvalidSlot, slot, total)
	}
	if err := e.checkHeroLocked(heroID); err != nil {
		return err
	}
	if e.slotTakenLocked(step.Side, step.Action, slot) {
		return fmt.Errorf("%w: %s %s slot %d", ErrSlotTaken, step.Side, step.Action, slot)
	}
	lock := Lock{HeroID: heroID, Slot: slot, PlayerIndex: -1, SpellID: ""}
	if step.Action == ActionPick {
		if playerIndex < 0 || playerIndex >= 5 {
			return fmt.Errorf("%w: player %d", ErrInvalidIndex, playerIndex)
		}
		if e.playerTakenLocked(step.Side, playerIndex, 0) {
			return fmt.Errorf("%w: player %d", ErrPlayerTaken, playerIndex)
		}
		if spellID != "" && e.knownSpell != nil && !e.knownSpell(spellID) {
			return fmt.Errorf("%w: %q", ErrUnknownSpell, spellID)
		}
		lock.PlayerIndex = playerIndex
		lock.SpellID = spellID
	}
	e.insertLockLocked(step.Side, step.Action, lock)
	d.History = append(d.History, HistoryEntry{
		Kind: KindDraft, Side: step.Side, Action: step.Action,
		HeroID: heroID, Slot: slot, Step: d.Step,
	})
	e.advanceLocked(now)
	return nil
}

// PatchPick changes the battle spell and/or assigned player of an existing
// pick lock. It does not add an undo entry.
func (e *Engine) PatchPick(side string, slot int, spellID *string, playerIndex *int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if side != SideBlue && side != SideRed {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	d := &e.st.Draft
	if d.Status == StatusIdle {
		return fmt.Errorf("%w: draft is idle", ErrNotRunning)
	}
	if d.Status != StatusRunning && d.Status != StatusPaused {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	total := e.totalSlotsLocked(side, ActionPick)
	if slot < 1 || slot > total {
		return fmt.Errorf("%w: pick slot %d", ErrNotFound, slot)
	}
	list := d.Picks[side]
	idx := -1
	for i := range list {
		if list[i].Slot == slot {
			idx = i
			break
		}
	}
	if idx < 0 || list[idx].Skipped || list[idx].HeroID == 0 {
		return fmt.Errorf("%w: pick slot %d", ErrNotFound, slot)
	}
	if playerIndex != nil {
		v := *playerIndex
		if v < 0 || v >= 5 {
			return fmt.Errorf("%w: player %d", ErrInvalidIndex, v)
		}
		if e.playerTakenLocked(side, v, slot) {
			return fmt.Errorf("%w: player %d", ErrPlayerTaken, v)
		}
		list[idx].PlayerIndex = v
	}
	if spellID != nil {
		v := *spellID
		if v != "" && e.knownSpell != nil && !e.knownSpell(v) {
			return fmt.Errorf("%w: %q", ErrUnknownSpell, v)
		}
		list[idx].SpellID = v
	}
	d.Picks[side] = list
	e.bumpLocked()
	return nil
}

// ClearSpellReferences removes a deleted spell from player defaults and pick
// locks. The caller bumps the revision through the catalog change path.
func (e *Engine) ClearSpellReferences(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range []*Team{&e.st.Blue, &e.st.Red} {
		for i := range t.Players {
			if t.Players[i].Spell == id {
				t.Players[i].Spell = ""
			}
		}
	}
	for _, side := range []string{SideBlue, SideRed} {
		list := e.st.Draft.Picks[side]
		for i := range list {
			if list[i].SpellID == id {
				list[i].SpellID = ""
			}
		}
	}
}

func (e *Engine) Swap(side string, i, j int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if side != SideBlue && side != SideRed {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	if i < 0 || j < 0 || i >= 5 || j >= 5 || i == j {
		return fmt.Errorf("%w: swap %d/%d", ErrInvalidIndex, i, j)
	}
	if d.Status != StatusRunning && d.Status != StatusPaused && d.Status != StatusDone {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	ex := e.seqLocked()
	step := d.Step
	if step >= len(ex.Steps) {
		step = len(ex.Steps) - 1
	}
	if step < 0 {
		step = 0
	}
	if err := e.swapLocked(side, i, j); err != nil {
		return err
	}
	d.History = append(d.History, HistoryEntry{Kind: KindSwap, Side: side, I: i, J: j, Step: step})
	e.bumpLocked()
	return nil
}

// swapLocked exchanges only the PlayerIndex of the picks at slots i+1 and j+1.
// Hero, spell and slot stay together with their lock.
func (e *Engine) swapLocked(side string, i, j int) error {
	list := e.st.Draft.Picks[side]
	ai, aj := -1, -1
	for k := range list {
		if list[k].Slot == i+1 {
			ai = k
		}
		if list[k].Slot == j+1 {
			aj = k
		}
	}
	if ai < 0 || aj < 0 || list[ai].Skipped || list[aj].Skipped || list[ai].HeroID == 0 || list[aj].HeroID == 0 {
		return fmt.Errorf("%w: swap %d/%d has no locked picks", ErrInvalidIndex, i, j)
	}
	list[ai].PlayerIndex, list[aj].PlayerIndex = list[aj].PlayerIndex, list[ai].PlayerIndex
	e.st.Draft.Picks[side] = list
	return nil
}

func (e *Engine) FinishSwap() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning && d.Status != StatusPaused {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	ex := e.seqLocked()
	if d.Step < 0 || d.Step >= len(ex.Steps) || ex.Steps[d.Step].Action != ActionSwap {
		return fmt.Errorf("%w: not in swap phase", ErrWrongState)
	}
	e.finishSwapLocked(e.clock.Now())
	e.bumpLocked()
	return nil
}

func (e *Engine) finishSwapLocked(now time.Time) {
	d := &e.st.Draft
	d.History = append(d.History, HistoryEntry{Kind: KindSwapEnd, Step: d.Step})
	e.advanceLocked(now)
}

// Skip is kept as an alias for SkipSlot.
func (e *Engine) Skip() error { return e.SkipSlot() }

// SkipSlot skips only the current slot. If the turn has more slots the same
// turn timer keeps running untouched.
func (e *Engine) SkipSlot() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning && d.Status != StatusPaused {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	if err := e.skipSlotLocked(e.clock.Now()); err != nil {
		return err
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) skipSlotLocked(now time.Time) error {
	d := &e.st.Draft
	ex := e.seqLocked()
	if d.Step < 0 || d.Step >= len(ex.Steps) {
		return fmt.Errorf("%w: step %d", ErrInvalidStep, d.Step)
	}
	step := ex.Steps[d.Step]
	if step.Action == ActionSwap {
		e.finishSwapLocked(now)
		return nil
	}
	if step.Side != SideBlue && step.Side != SideRed {
		return fmt.Errorf("%w: step side is %s", ErrInvalidStep, step.Side)
	}
	slot := e.nextFreeSlotLocked(step.Side, step.Action)
	if slot == 0 {
		return fmt.Errorf("%w: no free %s slot", ErrInvalidSlot, step.Action)
	}
	lock := Lock{Slot: slot, PlayerIndex: -1, Skipped: true}
	e.insertLockLocked(step.Side, step.Action, lock)
	d.History = append(d.History, HistoryEntry{
		Kind: KindSkip, Side: step.Side, Action: step.Action,
		Slot: slot, Step: d.Step,
	})
	e.advanceLocked(now)
	return nil
}

// SkipTurn skips every remaining slot in the current turn, then arms a fresh
// timer for the next turn.
func (e *Engine) SkipTurn() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning && d.Status != StatusPaused {
		return fmt.Errorf("%w: draft is %s", ErrWrongState, d.Status)
	}
	if err := e.skipTurnLocked(e.clock.Now()); err != nil {
		return err
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) skipTurnLocked(now time.Time) error {
	d := &e.st.Draft
	ex := e.seqLocked()
	if d.Step < 0 || d.Step >= len(ex.Steps) {
		return fmt.Errorf("%w: step %d", ErrInvalidStep, d.Step)
	}
	ti := ex.TurnOf[d.Step]
	t := e.st.Sequence[ti]
	if t.Action == ActionSwap || t.Side == SideBoth {
		e.finishSwapLocked(now)
		return nil
	}
	if t.Side != SideBlue && t.Side != SideRed {
		return fmt.Errorf("%w: turn side is %s", ErrInvalidStep, t.Side)
	}
	remaining := t.Count - ex.InTurn[d.Step]
	if remaining < 1 {
		remaining = 1
	}
	filled := 0
	for k := 0; k < remaining; k++ {
		slot := e.nextFreeSlotLocked(t.Side, t.Action)
		if slot == 0 {
			break
		}
		lock := Lock{Slot: slot, PlayerIndex: -1, Skipped: true}
		e.insertLockLocked(t.Side, t.Action, lock)
		d.History = append(d.History, HistoryEntry{
			Kind: KindSkip, Side: t.Side, Action: t.Action,
			Slot: slot, Step: d.Step + k,
		})
		filled++
	}
	d.Step += remaining
	if d.Step >= len(ex.Steps) {
		d.Status = StatusDone
		d.Timer = TimerState{Phase: "complete"}
		return nil
	}
	e.startTimerForTurnLocked(now, ex.TurnOf[d.Step])
	_ = filled
	return nil
}

func (e *Engine) Undo() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if len(d.History) == 0 {
		return ErrNothingToUndo
	}
	wasPaused := d.Status == StatusPaused
	wasDone := d.Status == StatusDone
	ex := e.seqLocked()
	oldTurn := ex.TurnAt(d.Step)
	h := d.History[len(d.History)-1]
	d.History = d.History[:len(d.History)-1]
	switch h.Kind {
	case KindDraft, KindSkip:
		slot := h.Slot
		if slot <= 0 {
			slot = h.Index + 1
		}
		e.removeLockLocked(h.Side, h.Action, slot)
		d.Step = h.Step
	case KindSwap:
		if err := e.swapLocked(h.Side, h.I, h.J); err != nil {
			d.History = append(d.History, h)
			return err
		}
		d.Step = h.Step
	case KindSwapEnd:
		d.Step = h.Step
	default:
		d.History = append(d.History, h)
		return ErrNothingToUndo
	}
	if d.Step < 0 {
		d.Step = 0
	}
	switch {
	case wasPaused:
		d.Status = StatusPaused
	case wasDone:
		d.Status = StatusRunning
	default:
		d.Status = StatusRunning
	}
	newTurn := ex.TurnAt(d.Step)
	if newTurn != oldTurn {
		e.startTimerForTurnLocked(e.clock.Now(), newTurn)
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) SetSequence(turns []Turn) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Draft.Status != StatusIdle {
		return fmt.Errorf("%w: reset the draft before editing the order", ErrWrongState)
	}
	if err := ValidateSequence(turns); err != nil {
		return err
	}
	e.st.Sequence = cloneTurns(turns)
	e.st.Draft.Step = -1
	e.st.Draft.Timer = TimerState{Phase: "idle"}
	e.bumpLocked()
	return nil
}

func (e *Engine) LoadPreset(name string) error {
	turns, err := Preset(name)
	if err != nil {
		return err
	}
	return e.SetSequence(turns)
}

func (e *Engine) SetSettings(s Settings) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s.OnTimeout == "" {
		s.OnTimeout = "skip"
	}
	if s.HeroSortOrder == "" {
		s.HeroSortOrder = "id"
	}
	if err := s.Validate(); err != nil {
		return err
	}
	e.st.Settings = s
	e.bumpLocked()
	return nil
}

func (s Settings) Validate() error {
	for name, v := range map[string]int{
		"ban": s.BanTimer, "pick": s.PickTimer, "swap": s.SwapTimer,
		"prep": s.PrepTimer, "overtime": s.OvertimeTimer,
	} {
		if v < 0 || v > 86400 {
			return fmt.Errorf("%w: %s timer %d", ErrInvalidSettings, name, v)
		}
	}
	if s.OnTimeout != "skip" && s.OnTimeout != "random" {
		return fmt.Errorf("%w: onTimeout %q", ErrInvalidSettings, s.OnTimeout)
	}
	if s.HeroSortOrder != "id" && s.HeroSortOrder != "alpha" {
		return fmt.Errorf("%w: heroSortOrder %q", ErrInvalidSettings, s.HeroSortOrder)
	}
	return nil
}

func (e *Engine) SetTournament(t Tournament) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.BestOf == 0 {
		t.BestOf = 5
	}
	if WinsNeeded(t.BestOf) == 0 {
		// The tournament form keeps its historical error code (400
		// INVALID_SETTINGS); PATCH /api/series uses ErrInvalidBestOf.
		return fmt.Errorf("%w: bestOf %d", ErrInvalidSettings, t.BestOf)
	}
	if t.GameNo < 0 {
		return fmt.Errorf("%w: gameNo %d", ErrInvalidGameNo, t.GameNo)
	}
	if t.GameNo > 999 {
		return fmt.Errorf("%w: gameNo %d", ErrInvalidGameNo, t.GameNo)
	}
	if t.GameNo > t.BestOf {
		return fmt.Errorf("%w: gameNo %d exceeds best of %d", ErrInvalidGameNo, t.GameNo, t.BestOf)
	}
	t.gameNoSet = true
	wins := WinsNeeded(t.BestOf)
	if e.st.Blue.Score > wins || e.st.Red.Score > wins {
		return fmt.Errorf("%w: current score exceeds best of %d", ErrScoreExceedsBO, t.BestOf)
	}
	e.st.Tournament = t
	e.bumpLocked()
	return nil
}

func (e *Engine) UpdateTeam(side, name, code string, score int) error {
	return e.UpdateTeamCamera(side, name, code, score, nil)
}

// UpdateTeamCamera updates the team identity fields and optionally its bound
// broadcast camera as one draft-state revision.
func (e *Engine) UpdateTeamCamera(side, name, code string, score int, cameraFeedID *string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.teamLocked(side)
	if t == nil {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	if score < 0 {
		score = 0
	}
	if wins := WinsNeeded(e.st.Tournament.BestOf); score > wins {
		score = wins
	}
	t.Name = strings.TrimSpace(name)
	t.Code = truncateRunes(strings.TrimSpace(code), 4)
	t.Score = score
	if cameraFeedID != nil {
		t.CameraFeedID = strings.TrimSpace(*cameraFeedID)
	}
	e.bumpLocked()
	return nil
}

func (e *Engine) UpdatePlayer(side string, i int, p Player) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.teamLocked(side)
	if t == nil {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	if i < 0 || i >= 5 {
		return fmt.Errorf("%w: player %d", ErrInvalidIndex, i)
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Role = strings.TrimSpace(p.Role)
	p.Img = t.Players[i].Img
	p.HeadImg = t.Players[i].HeadImg
	p.HeadFx = t.Players[i].HeadFx
	p.HeadFy = t.Players[i].HeadFy
	t.Players[i] = p
	e.bumpLocked()
	return nil
}

func (e *Engine) SetTeamLogo(side, url string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.teamLocked(side)
	if t == nil {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	t.Logo = url
	e.bumpLocked()
	return nil
}

func (e *Engine) SetPlayerPhoto(side string, i int, url string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.teamLocked(side)
	if t == nil {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	if i < 0 || i >= 5 {
		return fmt.Errorf("%w: player %d", ErrInvalidIndex, i)
	}
	t.Players[i].Img = url
	e.bumpLocked()
	return nil
}

// SetPlayerHead installs the 256x256 WebP head cutout and the focus point
// used to produce it. An empty url clears it so the overlay falls back to the
// silhouette.
func (e *Engine) SetPlayerHead(side string, i int, url string, fx, fy float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.teamLocked(side)
	if t == nil {
		return fmt.Errorf("%w: side %q", ErrInvalidStep, side)
	}
	if i < 0 || i >= 5 {
		return fmt.Errorf("%w: player %d", ErrInvalidIndex, i)
	}
	t.Players[i].HeadImg = url
	if url == "" {
		t.Players[i].HeadFx, t.Players[i].HeadFy = 0, 0
	} else {
		if fx >= 0 && fx <= 1 {
			t.Players[i].HeadFx = fx
		}
		if fy >= 0 && fy <= 1 {
			t.Players[i].HeadFy = fy
		}
	}
	e.bumpLocked()
	return nil
}

// SwapSides exchanges the Blue and Red team objects as one unit: name, code,
// logo, players (name, role, photo, default spell) and — unless the admin
// asked to keep the series score on the team — the win score. The clamp
// below is what "one mutation, one revision" means in the engine: nothing
// else changes, and the caller persists and broadcasts the single result.
func (e *Engine) SwapSides(moveScores bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusIdle || len(d.Bans[SideBlue])+len(d.Bans[SideRed])+len(d.Picks[SideBlue])+len(d.Picks[SideRed]) > 0 {
		return ErrDraftInProgress
	}
	blue, red := e.st.Blue, e.st.Red
	if !moveScores {
		blue.Score, red.Score = red.Score, blue.Score
	}
	e.st.Blue, e.st.Red = red, blue
	e.bumpLocked()
	return nil
}

// SetTeams installs both team objects (no revision bump). It is the second
// half of a swap that keeps players on their side: the caller commits once.
func (e *Engine) SetTeams(blue, red Team) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusIdle || len(d.Bans[SideBlue])+len(d.Bans[SideRed])+len(d.Picks[SideBlue])+len(d.Picks[SideRed]) > 0 {
		return false
	}
	e.st.Blue, e.st.Red = cloneTeam(blue), cloneTeam(red)
	return true
}

// SwapSidesUndo restores the exact team objects captured before a swap.
func (e *Engine) SwapSidesUndo(blue, red Team) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Draft.Status != StatusIdle {
		return ErrDraftInProgress
	}
	e.st.Blue, e.st.Red = cloneTeam(blue), cloneTeam(red)
	e.bumpLocked()
	return nil
}

// NextGame scores the winner (+1), optionally swaps sides, advances the game
// number in the match label and resets the draft. It is one atomic mutation:
// Reset is inlined so the whole action is a single revision.
func (e *Engine) NextGame(winner string, swap bool, increment bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := &e.st.Tournament
	wins := WinsNeeded(t.BestOf)
	if wins == 0 {
		wins = WinsNeeded(5)
	}
	// Once a team has reached the wins needed the series is decided and no
	// further game can be started.
	if e.st.Blue.Score >= wins || e.st.Red.Score >= wins {
		return fmt.Errorf("%w: %d-%d in a best of %d", ErrSeriesDecided, e.st.Blue.Score, e.st.Red.Score, t.BestOf)
	}
	switch winner {
	case SideBlue, SideRed, "", "none", "noresult", "draw":
	default:
		return fmt.Errorf("%w: winner %q", ErrInvalidStep, winner)
	}
	// A result that reaches winsNeeded ends the series. Otherwise the draft
	// panel moves on to the next game, which may never go past Best-Of.
	addBlue, addRed := 0, 0
	if winner == SideBlue && e.st.Blue.Score < wins {
		addBlue = 1
	}
	if winner == SideRed && e.st.Red.Score < wins {
		addRed = 1
	}
	decided := e.st.Blue.Score+addBlue >= wins || e.st.Red.Score+addRed >= wins
	cur := t.GameNumber()
	plateCur := cur
	if plateCur < 1 {
		plateCur = 1
	}
	next := cur
	if increment {
		if decided {
			// The series ends with the game just played: keep the plate on
			// that game instead of showing a phantom next game. Reset (0)
			// becomes the explicit game 1.
			if cur < 1 {
				next = 1
			}
		} else {
			next = plateCur + 1
			if next > t.BestOf {
				return fmt.Errorf("%w: game %d of best of %d", ErrGameLimit, plateCur, t.BestOf)
			}
		}
	}
	e.st.Blue.Score += addBlue
	e.st.Red.Score += addRed
	if swap {
		e.st.Blue, e.st.Red = cloneTeam(e.st.Red), cloneTeam(e.st.Blue)
	}
	if increment {
		// GameNo is automatic: Reset sets 0 (the frame still shows GAME 1),
		// every Next Game that starts another game advances the plate by one
		// (0 and 1 both mean game 1 on stage), the deciding game leaves the
		// plate on the game just played and GameNo never exceeds BestOf.
		t.SetGameNumber(next)
		t.Match = syncGameLabel(t.Match, t.DisplayGameNumber())
	}
	e.resetLocked()
	e.bumpLocked()
	return nil
}

// IncrementGameLabel turns "Game 2" into "Game 3" and leaves anything without
// a trailing number untouched ("Semi-final A" stays as it is).
func IncrementGameLabel(match string) string {
	s := strings.TrimSpace(match)
	if s == "" {
		return "Game 2"
	}
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return s + " 2"
	}
	if i == 0 {
		n, err := strconv.Atoi(s)
		if err != nil {
			return s
		}
		return strconv.Itoa(n + 1)
	}
	n, err := strconv.Atoi(s[i:])
	if err != nil {
		return s
	}
	return s[:i] + strconv.Itoa(n+1)
}

// ReplaceState installs a whole state (used after asset optimization rewrote
// image references). The revision is kept and bumped by the caller through
// Touch, so one mutation still produces one revision.
func (e *Engine) ReplaceState(st State) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rev := e.st.Revision
	e.st = normalizeState(st)
	e.st.Revision = rev
}

// SetRevisionFloor keeps event IDs monotonic after a restore replaced the
// state with an older revision.
func (e *Engine) SetRevisionFloor(v int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Revision < v {
		e.st.Revision = v
		e.st.UpdatedAt = e.clock.Now().UnixMilli()
	}
}

// Recover converts a draft that was running when the process stopped into a
// paused draft with the remaining time preserved.
func (e *Engine) Recover(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning {
		return
	}
	if d.Timer.EndsAtUnixMs > 0 {
		rem := d.Timer.EndsAtUnixMs - now.UnixMilli()
		if rem < 0 {
			rem = 0
		}
		d.Timer.RemainingMs = rem
		d.Timer.EndsAtUnixMs = 0
	}
	d.Status = StatusPaused
	e.bumpLocked()
}

// Tick is called by the server scheduler. It returns true when state changed.
func (e *Engine) Tick(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning || d.Timer.EndsAtUnixMs == 0 {
		return false
	}
	if now.UnixMilli() < d.Timer.EndsAtUnixMs {
		return false
	}
	switch d.Timer.Phase {
	case "prep":
		ex := e.seqLocked()
		d.Step = 0
		e.startTimerForTurnLocked(now, ex.TurnAt(0))
	case "swap":
		e.finishSwapLocked(now)
	case "overtime":
		e.expireTurnLocked(now)
	default:
		ex := e.seqLocked()
		ti := ex.TurnAt(d.Step)
		if ti < 0 || ti >= len(e.st.Sequence) {
			return false
		}
		t := e.st.Sequence[ti]
		otMs := int64(e.st.Settings.OvertimeTimer) * 1000
		if t.Side != SideBoth && t.Action != ActionSwap && otMs > 0 && d.OT[t.Side] > 0 {
			grant := d.OT[t.Side]
			if grant > otMs {
				grant = otMs
			}
			d.OT[t.Side] -= grant
			d.Timer = TimerState{
				Phase:        "overtime",
				DurationMs:   grant,
				EndsAtUnixMs: now.Add(time.Duration(grant) * time.Millisecond).UnixMilli(),
			}
			break
		}
		e.expireTurnLocked(now)
	}
	e.bumpLocked()
	return true
}

// expireTurnLocked handles a turn timeout. With auto-advance on, every
// remaining slot in the turn is filled in one state change and the next turn
// gets a fresh full timer. With auto-advance off the timer freezes at zero.
func (e *Engine) expireTurnLocked(now time.Time) {
	d := &e.st.Draft
	ex := e.seqLocked()
	if d.Step < 0 || d.Step >= len(ex.Steps) {
		return
	}
	ti := ex.TurnOf[d.Step]
	t := e.st.Sequence[ti]
	if t.Action == ActionSwap || t.Side == SideBoth {
		e.finishSwapLocked(now)
		return
	}
	if !e.st.Settings.AutoAdvance {
		d.Timer.EndsAtUnixMs = 0
		d.Timer.RemainingMs = 0
		return
	}
	remaining := t.Count - ex.InTurn[d.Step]
	if remaining < 1 {
		remaining = 1
	}
	for k := 0; k < remaining; k++ {
		slot := e.nextFreeSlotLocked(t.Side, t.Action)
		if slot == 0 {
			break
		}
		lock := Lock{Slot: slot, PlayerIndex: -1, Skipped: true}
		kind := KindSkip
		if e.st.Settings.OnTimeout == "random" {
			if id, ok := e.randomHeroLocked(); ok {
				if t.Action == ActionBan {
					lock = Lock{HeroID: id, Slot: slot, PlayerIndex: -1}
					kind = KindDraft
				} else if pi := e.lowestFreePlayerLocked(t.Side); pi >= 0 {
					lock = Lock{HeroID: id, Slot: slot, PlayerIndex: pi, SpellID: e.defaultSpellLocked(t.Side, pi)}
					kind = KindDraft
				}
			}
		}
		e.insertLockLocked(t.Side, t.Action, lock)
		d.History = append(d.History, HistoryEntry{
			Kind: kind, Side: t.Side, Action: t.Action,
			HeroID: lock.HeroID, Slot: slot, Step: d.Step + k,
		})
	}
	d.Step += remaining
	if d.Step >= len(ex.Steps) {
		d.Status = StatusDone
		d.Timer = TimerState{Phase: "complete"}
		return
	}
	e.startTimerForTurnLocked(now, ex.TurnAt(d.Step))
}

func (e *Engine) NextDeadline() (time.Time, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.st.Draft
	if d.Status != StatusRunning || d.Timer.EndsAtUnixMs == 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(d.Timer.EndsAtUnixMs), true
}

func (e *Engine) startPrepTimerLocked(now time.Time) {
	d := &e.st.Draft
	dur := int64(e.st.Settings.PrepTimer) * 1000
	t := TimerState{Phase: "prep", DurationMs: dur}
	if d.Status == StatusPaused {
		t.RemainingMs = dur
	} else if dur > 0 {
		t.EndsAtUnixMs = now.Add(time.Duration(dur) * time.Millisecond).UnixMilli()
	}
	d.Timer = t
}

// startTimerForTurnLocked arms a full fresh timer for a turn. It is only
// called when a NEW turn begins, never when another slot in the same turn
// locks. Duration is the total for the whole turn.
func (e *Engine) startTimerForTurnLocked(now time.Time, turnIdx int) {
	d := &e.st.Draft
	if turnIdx < 0 || turnIdx >= len(e.st.Sequence) {
		if d.Step < 0 {
			e.startPrepTimerLocked(now)
			return
		}
		d.Status = StatusDone
		d.Timer = TimerState{Phase: "complete"}
		return
	}
	t := e.st.Sequence[turnIdx]
	dur := TurnDurationMs(e.st.Settings, t)
	ts := TimerState{Phase: t.Action, DurationMs: dur}
	if d.Status == StatusPaused {
		ts.RemainingMs = dur
	} else if dur > 0 {
		ts.EndsAtUnixMs = now.Add(time.Duration(dur) * time.Millisecond).UnixMilli()
	}
	d.Timer = ts
}

// advanceLocked moves one step forward. Locking a slot inside the current
// turn keeps the running timer; beginning a new turn arms a fresh full timer.
func (e *Engine) advanceLocked(now time.Time) {
	d := &e.st.Draft
	ex := e.seqLocked()
	prevTurn := ex.TurnAt(d.Step)
	d.Step++
	if d.Step >= len(ex.Steps) {
		d.Status = StatusDone
		d.Timer = TimerState{Phase: "complete"}
		return
	}
	nextTurn := ex.TurnOf[d.Step]
	if nextTurn != prevTurn {
		e.startTimerForTurnLocked(now, nextTurn)
	}
}

func (e *Engine) checkHeroLocked(id int) error {
	if id <= 0 {
		return fmt.Errorf("%w: id %d", ErrUnknownHero, id)
	}
	if e.known != nil && !e.known(id) {
		return fmt.Errorf("%w: id %d", ErrUnknownHero, id)
	}
	if e.usedLocked(id) {
		return ErrAlreadyUsed
	}
	return nil
}

func (e *Engine) usedLocked(id int) bool {
	for _, m := range []map[string][]Lock{e.st.Draft.Bans, e.st.Draft.Picks} {
		for _, list := range m {
			for _, l := range list {
				if l.HeroID == id {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) totalSlotsLocked(side, action string) int {
	totals := SlotTotals(e.st.Sequence)
	if m, ok := totals[side]; ok {
		return m[action]
	}
	return 0
}

func (e *Engine) slotTakenLocked(side, action string, slot int) bool {
	list := e.st.Draft.Picks[side]
	if action == ActionBan {
		list = e.st.Draft.Bans[side]
	}
	for _, l := range list {
		if l.Slot == slot {
			return true
		}
	}
	return false
}

func (e *Engine) nextFreeSlotLocked(side, action string) int {
	total := e.totalSlotsLocked(side, action)
	for s := 1; s <= total; s++ {
		if !e.slotTakenLocked(side, action, s) {
			return s
		}
	}
	return 0
}

func (e *Engine) playerTakenLocked(side string, playerIndex, exceptSlot int) bool {
	for _, l := range e.st.Draft.Picks[side] {
		if l.Slot == exceptSlot || l.Skipped {
			continue
		}
		if l.PlayerIndex == playerIndex {
			return true
		}
	}
	return false
}

func (e *Engine) lowestFreePlayerLocked(side string) int {
	for i := 0; i < 5; i++ {
		if !e.playerTakenLocked(side, i, 0) {
			return i
		}
	}
	return -1
}

func (e *Engine) defaultSpellLocked(side string, playerIndex int) string {
	t := e.teamLocked(side)
	if t == nil || playerIndex < 0 || playerIndex >= 5 {
		return ""
	}
	return t.Players[playerIndex].Spell
}

func (e *Engine) insertLockLocked(side, action string, lock Lock) {
	d := &e.st.Draft
	list := d.Picks[side]
	if action == ActionBan {
		list = d.Bans[side]
	}
	list = append(list, lock)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Slot < list[j].Slot })
	if action == ActionBan {
		d.Bans[side] = list
	} else {
		d.Picks[side] = list
	}
}

func (e *Engine) removeLockLocked(side, action string, slot int) {
	d := &e.st.Draft
	list := d.Picks[side]
	if action == ActionBan {
		list = d.Bans[side]
	}
	out := list[:0]
	for _, l := range list {
		if l.Slot == slot {
			continue
		}
		out = append(out, l)
	}
	if action == ActionBan {
		d.Bans[side] = out
	} else {
		d.Picks[side] = out
	}
}

func (e *Engine) teamLocked(side string) *Team {
	switch side {
	case SideBlue:
		return &e.st.Blue
	case SideRed:
		return &e.st.Red
	default:
		return nil
	}
}

func (e *Engine) randomHeroLocked() (int, bool) {
	if e.available == nil {
		return 0, false
	}
	ids := e.available()
	cand := make([]int, 0, len(ids))
	for _, id := range ids {
		if id > 0 && !e.usedLocked(id) {
			cand = append(cand, id)
		}
	}
	if len(cand) == 0 {
		return 0, false
	}
	i := e.randInt(len(cand))
	if i < 0 || i >= len(cand) {
		i = 0
	}
	return cand[i], true
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

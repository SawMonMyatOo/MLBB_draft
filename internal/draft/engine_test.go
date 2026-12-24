package draft

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.UnixMilli(1_700_000_000_000)}
}

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func testState() State {
	st := State{
		Sequence: RankedPreset(),
		Blue: Team{Name: "BLUE TEAM", Code: "BLU", Players: [5]Player{
			{Name: "b1", Role: "EXP", Spell: "flicker"}, {Name: "b2", Role: "Jungle", Spell: "retribution"},
			{Name: "b3", Role: "Mid", Spell: "execute"}, {Name: "b4", Role: "Gold", Spell: "purify"},
			{Name: "b5", Role: "Roam", Spell: "flicker"},
		}},
		Red: Team{Name: "RED TEAM", Code: "RED", Players: [5]Player{
			{Name: "r1", Role: "EXP", Spell: "execute"}, {Name: "r2", Role: "Jungle", Spell: "retribution"},
			{Name: "r3", Role: "Mid", Spell: "flicker"}, {Name: "r4", Role: "Gold", Spell: "purify"},
			{Name: "r5", Role: "Roam", Spell: "flicker"},
		}},
		Settings: Settings{
			BanTimer: 30, PickTimer: 30, SwapTimer: 30, PrepTimer: 0,
			AutoAdvance: true, OnTimeout: "skip", HeroSortOrder: "id",
			ShowPlayerNames: true, ShowHeroRoles: true,
		},
		Tournament: Tournament{Name: "TEST", Stage: "Final", Match: "Game 1", BestOf: 5},
	}
	st.Draft = Draft{
		Status: StatusIdle, Step: -1,
		Bans:    map[string][]Lock{SideBlue: {}, SideRed: {}},
		Picks:   map[string][]Lock{SideBlue: {}, SideRed: {}},
		History: []HistoryEntry{}, Timer: TimerState{Phase: "idle"},
		OT: map[string]int64{},
	}
	return st
}

// multiSeq has multi-slot pick turns: steps
// 0 blue ban, 1-2 red pick x2, 3-4 blue pick x2, 5 red pick, 6 blue pick, 7 swap.
func multiSeq() []Turn {
	return []Turn{
		{Side: SideBlue, Action: ActionBan, Count: 1},
		{Side: SideRed, Action: ActionPick, Count: 2},
		{Side: SideBlue, Action: ActionPick, Count: 2},
		{Side: SideRed, Action: ActionPick, Count: 1},
		{Side: SideBlue, Action: ActionPick, Count: 1},
		{Side: SideBoth, Action: ActionSwap, Count: 1},
	}
}

func stateWithSeq(turns []Turn) State {
	st := testState()
	st.Sequence = turns
	return st
}

var knownSpells = map[string]bool{"flicker": true, "execute": true, "purify": true, "retribution": true}

func newTestEngine(clock Clock, st State) *Engine {
	known := func(id int) bool { return id > 0 && id < 1000 }
	avail := func() []int {
		out := make([]int, 0, 300)
		for i := 1; i < 300; i++ {
			out = append(out, i)
		}
		return out
	}
	return New(clock, st,
		WithKnownHero(known),
		WithKnownSpell(func(id string) bool { return knownSpells[id] }),
		WithAvailableHeroes(avail),
		WithRandInt(func(int) int { return 0 }),
	)
}

func startRunning(t *testing.T, e *Engine) {
	t.Helper()
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
}

func mustLock(t *testing.T, e *Engine, expectedStep, heroID, slot, playerIndex int, spellID string) {
	t.Helper()
	if err := e.Lock(expectedStep, heroID, slot, playerIndex, spellID); err != nil {
		t.Fatalf("lock step=%d hero=%d slot=%d player=%d spell=%q: %v", expectedStep, heroID, slot, playerIndex, spellID, err)
	}
}

func ptrInt(v int) *int       { return &v }
func ptrStr(v string) *string { return &v }

func legacy20Steps() []Step {
	s := make([]Step, 0, 20)
	for i := 0; i < 3; i++ {
		s = append(s, Step{SideBlue, ActionBan}, Step{SideRed, ActionBan})
	}
	for _, side := range []string{SideBlue, SideRed, SideRed, SideBlue, SideBlue, SideRed} {
		s = append(s, Step{side, ActionPick})
	}
	for _, side := range []string{SideRed, SideBlue, SideRed, SideBlue} {
		s = append(s, Step{side, ActionBan})
	}
	for _, side := range []string{SideRed, SideBlue, SideBlue, SideRed} {
		s = append(s, Step{side, ActionPick})
	}
	return s
}

func expectedLegacy20Turns() []Turn {
	return []Turn{
		{SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil},
		{SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil},
		{SideBlue, ActionPick, 1, nil}, {SideRed, ActionPick, 2, nil}, {SideBlue, ActionPick, 2, nil}, {SideRed, ActionPick, 1, nil},
		{SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil},
		{SideRed, ActionPick, 1, nil}, {SideBlue, ActionPick, 2, nil}, {SideRed, ActionPick, 1, nil},
	}
}

func TestPresetsAndTurnValidation(t *testing.T) {
	ranked := RankedPreset()
	if len(ranked) != 17 {
		t.Fatalf("ranked turns = %d, want 17", len(ranked))
	}
	ex := ExpandTurns(ranked)
	if len(ex.Steps) != 21 {
		t.Fatalf("ranked steps = %d, want 21", len(ex.Steps))
	}
	if ranked[0] != (Turn{SideBlue, ActionBan, 1, nil}) || ranked[10] != (Turn{SideBlue, ActionPick, 1, nil}) ||
		ranked[11] != (Turn{SideRed, ActionPick, 2, nil}) || ranked[16] != (Turn{SideBoth, ActionSwap, 1, nil}) {
		t.Fatalf("ranked turns wrong: %+v", ranked)
	}
	totals := SlotTotals(ranked)
	if totals[SideBlue][ActionBan] != 5 || totals[SideRed][ActionBan] != 5 || totals[SideBlue][ActionPick] != 5 || totals[SideRed][ActionPick] != 5 {
		t.Fatalf("ranked slot totals = %+v", totals)
	}

	tournament := TournamentPreset()
	if len(tournament) != 18 || len(ExpandTurns(tournament).Steps) != 21 {
		t.Fatalf("tournament turns/steps = %d/%d, want 18/21", len(tournament), len(ExpandTurns(tournament).Steps))
	}
	wantT := []Turn{
		{SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil},
		{SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil},
		{SideBlue, ActionPick, 1, nil}, {SideRed, ActionPick, 2, nil}, {SideBlue, ActionPick, 2, nil}, {SideRed, ActionPick, 1, nil},
		{SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}, {SideRed, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil},
		{SideRed, ActionPick, 1, nil}, {SideBlue, ActionPick, 2, nil}, {SideRed, ActionPick, 1, nil},
		{SideBoth, ActionSwap, 1, nil},
	}
	if !reflect.DeepEqual(tournament, wantT) {
		t.Fatalf("tournament turns = %+v", tournament)
	}
	totals = SlotTotals(tournament)
	if totals[SideBlue][ActionBan] != 5 || totals[SideRed][ActionBan] != 5 || totals[SideBlue][ActionPick] != 5 || totals[SideRed][ActionPick] != 5 {
		t.Fatalf("tournament slot totals = %+v", totals)
	}

	legacy := Legacy20Preset()
	if !reflect.DeepEqual(legacy, expectedLegacy20Turns()) {
		t.Fatalf("legacy preset = %+v", legacy)
	}
	if len(ExpandTurns(legacy).Steps) != 20 {
		t.Fatalf("legacy steps = %d", len(ExpandTurns(legacy).Steps))
	}
	if _, err := Preset("nope"); !errors.Is(err, ErrInvalidSequence) {
		t.Fatalf("unknown preset err = %v", err)
	}

	bad := []struct {
		name  string
		turns []Turn
	}{
		{"empty", nil},
		{"adjacent same", []Turn{{SideBlue, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}}},
		{"swap not last", []Turn{{SideBoth, ActionSwap, 1, nil}, {SideBlue, ActionPick, 1, nil}}},
		{"swap count 2", []Turn{{SideBoth, ActionSwap, 2, nil}}},
		{"count 0", []Turn{{SideBlue, ActionBan, 0, nil}}},
		{"count 6", []Turn{{SideBlue, ActionBan, 6, nil}}},
		{"count 1 plus 5 picks", []Turn{{SideBlue, ActionPick, 1, nil}, {SideRed, ActionPick, 1, nil}, {SideBlue, ActionPick, 5, nil}}},
		{"ban both", []Turn{{SideBoth, ActionBan, 1, nil}}},
		{"bad action", []Turn{{SideBlue, "dance", 1, nil}}},
		{"timer negative", []Turn{{SideBlue, ActionBan, 1, ptrInt(-1)}}},
		{"timer too big", []Turn{{SideBlue, ActionBan, 1, ptrInt(86401)}}},
		{"two swaps", []Turn{{SideBoth, ActionSwap, 1, nil}, {SideBoth, ActionSwap, 1, nil}}},
	}
	for _, tc := range bad {
		if err := ValidateSequence(tc.turns); !errors.Is(err, ErrInvalidSequence) {
			t.Fatalf("%s: err = %v, want ErrInvalidSequence", tc.name, err)
		}
	}
	good := []Turn{
		{SideBlue, ActionPick, 2, ptrInt(10)},
		{SideRed, ActionPick, 2, ptrInt(0)},
		{SideBlue, ActionPick, 3, nil},
		{SideRed, ActionPick, 3, nil},
		{SideBoth, ActionSwap, 1, ptrInt(86400)},
	}
	if err := ValidateSequence(good); err != nil {
		t.Fatalf("good sequence rejected: %v", err)
	}
}

func TestLegacyFlatStepsMergeToTurns(t *testing.T) {
	got := TurnsFromSteps(legacy20Steps())
	want := expectedLegacy20Turns()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged turns:\n got %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(RankedPreset(), TurnsFromSteps(ExpandTurns(RankedPreset()).Steps)) {
		t.Fatal("ranked preset does not round-trip through flat steps")
	}
}

func TestStartApplyAndDuplicate(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	st := e.State()
	if st.Draft.Status != StatusPaused || st.Draft.Step != 0 {
		t.Fatalf("after start: status=%s step=%d", st.Draft.Status, st.Draft.Step)
	}
	if st.Draft.Timer.Phase != ActionBan || st.Draft.Timer.RemainingMs != 30000 || st.Draft.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("armed timer = %+v", st.Draft.Timer)
	}
	if st.Draft.TurnIndex != 0 || st.Draft.TurnCount != 17 || st.Draft.SlotInTurn != 0 || st.Draft.SlotsInTurn != 1 {
		t.Fatalf("derived armed = %+v", st.Draft)
	}
	if err := e.Apply(1); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("apply while waiting to start err = %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	st = e.State()
	if st.Draft.Status != StatusRunning || st.Draft.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("after resume: status=%s timer=%+v", st.Draft.Status, st.Draft.Timer)
	}
	if err := e.Apply(1); err != nil {
		t.Fatal(err)
	}
	st = e.State()
	if len(st.Draft.Bans[SideBlue]) != 1 || st.Draft.Bans[SideBlue][0].HeroID != 1 || st.Draft.Bans[SideBlue][0].Slot != 1 || st.Draft.Bans[SideBlue][0].PlayerIndex != -1 {
		t.Fatalf("blue bans = %+v", st.Draft.Bans[SideBlue])
	}
	if st.Draft.Step != 1 || st.Draft.Timer.Phase != ActionBan {
		t.Fatalf("step=%d phase=%s", st.Draft.Step, st.Draft.Timer.Phase)
	}
	if err := e.Apply(1); !errors.Is(err, ErrAlreadyUsed) {
		t.Fatalf("duplicate err = %v", err)
	}
	if err := e.Apply(1001); !errors.Is(err, ErrUnknownHero) {
		t.Fatalf("unknown err = %v", err)
	}
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply(2); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("apply while paused err = %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply(2); err != nil {
		t.Fatal(err)
	}
}

// TestTurnTimerContinuityInsideDoublePickTurn verifies that locking the first
// slot of a 2-pick turn does NOT reset the turn timer, and that the next turn
// starts with a fresh full countdown.
func TestTurnTimerContinuityInsideDoublePickTurn(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "") // blue ban -> red pick turn
	turnStart := clock.Now()
	st := e.State().Draft
	wantEnd := turnStart.Add(30 * time.Second).UnixMilli()
	if st.Step != 1 || st.TurnIndex != 1 || st.TurnCount != 6 || st.SlotInTurn != 0 || st.SlotsInTurn != 2 {
		t.Fatalf("after ban: %+v", st)
	}
	if st.Timer.DurationMs != 30000 || st.Timer.EndsAtUnixMs != wantEnd {
		t.Fatalf("red pick turn timer = %+v, want endsAt %d", st.Timer, wantEnd)
	}

	clock.Advance(5 * time.Second)
	mustLock(t, e, 1, 2, 1, 0, "execute") // first red pick (player 0 = execute)
	st = e.State().Draft
	if st.Step != 2 || st.TurnIndex != 1 || st.SlotInTurn != 1 || st.SlotsInTurn != 2 {
		t.Fatalf("mid-turn: %+v", st)
	}
	if st.Timer.EndsAtUnixMs != wantEnd || st.Timer.DurationMs != 30000 || st.Timer.Phase != ActionPick {
		t.Fatalf("timer was reset inside the turn: %+v, want endsAt %d", st.Timer, wantEnd)
	}

	clock.Advance(3 * time.Second)
	mustLock(t, e, 2, 3, 2, 1, "retribution") // second red pick ends the turn
	st = e.State().Draft
	if st.Step != 3 || st.TurnIndex != 2 || st.SlotInTurn != 0 || st.SlotsInTurn != 2 {
		t.Fatalf("after turn: %+v", st)
	}
	wantNext := clock.Now().Add(30 * time.Second).UnixMilli()
	if st.Timer.Phase != ActionPick || st.Timer.DurationMs != 30000 || st.Timer.EndsAtUnixMs != wantNext {
		t.Fatalf("next turn timer = %+v, want starts fresh at %d", st.Timer, wantNext)
	}
	if len(st.Picks[SideRed]) != 2 || st.Picks[SideRed][0].Slot != 1 || st.Picks[SideRed][1].Slot != 2 {
		t.Fatalf("red picks = %+v", st.Picks[SideRed])
	}
}

// TestTimeoutInsideMultiSlotTurn checks that a timeout fills every remaining
// slot of a 2-slot turn in one Tick and gives the next turn a fresh timer.
func TestTimeoutInsideMultiSlotTurn(t *testing.T) {
	for _, mode := range []string{"skip", "random"} {
		t.Run(mode, func(t *testing.T) {
			clock := newFakeClock()
			st := stateWithSeq(multiSeq())
			st.Settings.OnTimeout = mode
			e := newTestEngine(clock, st)
			startRunning(t, e)
			mustLock(t, e, 0, 1, 1, -1, "") // blue ban hero 1, arms red pick x2 turn
			clock.Advance(12 * time.Second)
			if e.Tick(clock.Now()) {
				t.Fatal("tick fired before the turn deadline")
			}
			clock.Advance(18 * time.Second) // 30s after the red pick turn began
			if !e.Tick(clock.Now()) {
				t.Fatal("tick did not fire at the turn deadline")
			}
			got := e.State().Draft
			if got.Step != 3 || got.TurnIndex != 2 || got.SlotInTurn != 0 || got.SlotsInTurn != 2 {
				t.Fatalf("after timeout: %+v", got)
			}
			red := got.Picks[SideRed]
			if len(red) != 2 {
				t.Fatalf("red picks = %+v, want both turn slots filled", red)
			}
			if red[0].Slot != 1 || red[1].Slot != 2 {
				t.Fatalf("slots = %+v", red)
			}
			// Two history entries, one per slot, with their own steps.
			if len(got.History) != 3 {
				t.Fatalf("history = %+v, want ban + 2 auto locks", got.History)
			}
			h1, h2 := got.History[1], got.History[2]
			if h1.Step != 1 || h2.Step != 2 || h1.Slot != 1 || h2.Slot != 2 {
				t.Fatalf("auto history = %+v / %+v", h1, h2)
			}
			if mode == "skip" {
				for i, l := range red {
					if !l.Skipped || l.HeroID != 0 || l.PlayerIndex != -1 || l.SpellID != "" {
						t.Fatalf("skip lock %d = %+v", i, l)
					}
				}
				if h1.Kind != KindSkip || h2.Kind != KindSkip {
					t.Fatalf("history kinds = %s %s", h1.Kind, h2.Kind)
				}
			} else {
				// Blue banned hero 1, so random picks get heroes 2 and 3.
				if red[0].HeroID != 2 || red[0].PlayerIndex != 0 || red[0].SpellID != "execute" || red[0].Skipped {
					t.Fatalf("random lock 0 = %+v", red[0])
				}
				if red[1].HeroID != 3 || red[1].PlayerIndex != 1 || red[1].SpellID != "retribution" || red[1].Skipped {
					t.Fatalf("random lock 1 = %+v", red[1])
				}
				if h1.Kind != KindDraft || h2.Kind != KindDraft || h1.HeroID != 2 || h2.HeroID != 3 {
					t.Fatalf("random history = %+v", got.History)
				}
			}
			// Next turn starts fresh at the moment of the timeout.
			if want := clock.Now().Add(30 * time.Second).UnixMilli(); got.Timer.EndsAtUnixMs != want || got.Timer.DurationMs != 30000 || got.Timer.Phase != ActionPick {
				t.Fatalf("next timer = %+v, want endsAt %d", got.Timer, want)
			}
		})
	}
}

func TestSkipSlotAndSkipTurn(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	if err := e.SkipSlot(); err != nil { // step 0 blue ban
		t.Fatal(err)
	}
	st := e.State().Draft
	if st.Step != 1 || st.TurnIndex != 1 || len(st.Bans[SideBlue]) != 1 || st.Bans[SideBlue][0].Slot != 1 || !st.Bans[SideBlue][0].Skipped {
		t.Fatalf("after skip slot ban: %+v", st)
	}
	turnTimer := st.Timer
	if turnTimer.DurationMs != 30000 || turnTimer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("red pick timer = %+v", turnTimer)
	}

	clock.Advance(9 * time.Second)
	if err := e.SkipSlot(); err != nil { // step 1, first of two red picks
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Step != 2 || st.TurnIndex != 1 || st.SlotInTurn != 1 {
		t.Fatalf("after skip slot mid-turn: %+v", st)
	}
	if st.Timer.EndsAtUnixMs != turnTimer.EndsAtUnixMs {
		t.Fatalf("skip slot inside turn reset the timer: %+v, want endsAt %d", st.Timer, turnTimer.EndsAtUnixMs)
	}
	if len(st.Picks[SideRed]) != 1 || st.Picks[SideRed][0].Slot != 1 || !st.Picks[SideRed][0].Skipped {
		t.Fatalf("red picks = %+v", st.Picks[SideRed])
	}

	clock.Advance(4 * time.Second)
	skipAt := clock.Now()
	if err := e.SkipTurn(); err != nil { // step 2, last remaining slot of the red turn
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Step != 3 || st.TurnIndex != 2 || st.SlotInTurn != 0 {
		t.Fatalf("after skip turn: %+v", st)
	}
	if len(st.Picks[SideRed]) != 2 || st.Picks[SideRed][1].Slot != 2 || !st.Picks[SideRed][1].Skipped {
		t.Fatalf("red picks after skip turn = %+v", st.Picks[SideRed])
	}
	if want := skipAt.Add(30 * time.Second).UnixMilli(); st.Timer.EndsAtUnixMs != want {
		t.Fatalf("next turn timer = %+v, want endsAt %d", st.Timer, want)
	}
	last := st.History[len(st.History)-1]
	if last.Kind != KindSkip || last.Step != 2 || last.Slot != 2 || last.Action != ActionPick {
		t.Fatalf("history last = %+v", last)
	}

	// SkipTurn at the start of a 2-slot turn skips both slots at once.
	skipTurnAt := clock.Now()
	if err := e.SkipTurn(); err != nil { // step 3 blue pick x2
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Step != 5 || st.TurnIndex != 3 || len(st.Picks[SideBlue]) != 2 {
		t.Fatalf("after skip 2-slot turn: step=%d turn=%d picks=%+v", st.Step, st.TurnIndex, st.Picks[SideBlue])
	}
	if st.Picks[SideBlue][0].Slot != 1 || st.Picks[SideBlue][1].Slot != 2 || !st.Picks[SideBlue][0].Skipped || !st.Picks[SideBlue][1].Skipped {
		t.Fatalf("blue skipped picks = %+v", st.Picks[SideBlue])
	}
	if want := skipTurnAt.Add(30 * time.Second).UnixMilli(); st.Timer.EndsAtUnixMs != want {
		t.Fatalf("fresh timer after 2-slot skip turn = %+v", st.Timer)
	}
}

func TestUndoInsideAndAcrossTurn(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "") // step 0 -> 1, red pick turn begins
	turnEnd := clock.Now().Add(30 * time.Second).UnixMilli()

	clock.Advance(5 * time.Second)
	mustLock(t, e, 1, 2, 1, 0, "execute") // step 1 -> 2, still red pick turn
	clock.Advance(4 * time.Second)

	// Undo inside the same turn: step 2 -> 1, timer untouched.
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	st := e.State().Draft
	if st.Step != 1 || st.TurnIndex != 1 || len(st.Picks[SideRed]) != 0 || st.Status != StatusRunning {
		t.Fatalf("after inside-turn undo: %+v", st)
	}
	if st.Timer.EndsAtUnixMs != turnEnd {
		t.Fatalf("inside-turn undo touched the timer: %+v, want endsAt %d", st.Timer, turnEnd)
	}

	clock.Advance(2 * time.Second)
	// Undo across the turn boundary: step 1 -> 0, fresh full timer for turn 0.
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Step != 0 || st.TurnIndex != 0 || len(st.Bans[SideBlue]) != 0 {
		t.Fatalf("after across-turn undo: %+v", st)
	}
	if want := clock.Now().Add(30 * time.Second).UnixMilli(); st.Timer.EndsAtUnixMs != want || st.Timer.DurationMs != 30000 || st.Timer.Phase != ActionBan {
		t.Fatalf("across-turn undo timer = %+v, want endsAt %d", st.Timer, want)
	}
	if err := e.Undo(); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("empty undo err = %v", err)
	}

	// Undo releases the player/spell assignment: the same player can be used again.
	mustLock(t, e, 0, 1, 1, -1, "")
	mustLock(t, e, 1, 2, 1, 0, "execute")
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	mustLock(t, e, 1, 3, 1, 0, "execute")
}

func TestUndoWhilePaused(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "") // red pick turn armed
	clock.Advance(6 * time.Second)
	mustLock(t, e, 1, 2, 1, 0, "execute")
	clock.Advance(4 * time.Second)
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	st := e.State().Draft
	if st.Timer.RemainingMs != 20000 || st.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("paused timer = %+v", st.Timer)
	}
	// Inside-turn undo while paused keeps the frozen remaining time.
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Status != StatusPaused || st.Step != 1 || st.Timer.RemainingMs != 20000 || st.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("paused inside-turn undo = %+v", st)
	}
	// Across-turn undo while paused returns with a fresh full paused timer.
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	st = e.State().Draft
	if st.Status != StatusPaused || st.Step != 0 || st.Timer.RemainingMs != 30000 || st.Timer.EndsAtUnixMs != 0 || st.Timer.Phase != ActionBan {
		t.Fatalf("paused across-turn undo = %+v", st)
	}
}

func TestPauseResumeInMultiSlotTurn(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "") // red pick x2 turn starts now
	mustLock(t, e, 1, 2, 1, 0, "execute")
	clock.Advance(5 * time.Second)
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	st := e.State().Draft
	if st.Timer.RemainingMs != 25000 || st.Timer.EndsAtUnixMs != 0 || st.TurnIndex != 1 || st.SlotInTurn != 1 {
		t.Fatalf("paused mid-turn = %+v", st)
	}
	clock.Advance(90 * time.Second)
	if e.Tick(clock.Now()) {
		t.Fatal("tick fired while paused")
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	st = e.State().Draft
	resumedAt := clock.Now()
	if st.Timer.EndsAtUnixMs != resumedAt.Add(25*time.Second).UnixMilli() {
		t.Fatalf("resumed timer = %+v", st.Timer)
	}
	// Locking the last slot after resume starts the next turn fresh.
	clock.Advance(2 * time.Second)
	mustLock(t, e, 2, 3, 2, 1, "retribution")
	st = e.State().Draft
	if st.Step != 3 || st.TurnIndex != 2 || st.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("after last slot: %+v", st)
	}

	// Same scenario but let the remaining time run out after resuming.
	clock2 := newFakeClock()
	e2 := newTestEngine(clock2, stateWithSeq(multiSeq()))
	startRunning(t, e2)
	mustLock(t, e2, 0, 1, 1, -1, "")
	mustLock(t, e2, 1, 2, 1, 0, "execute")
	clock2.Advance(5 * time.Second)
	if err := e2.Pause(); err != nil {
		t.Fatal(err)
	}
	clock2.Advance(time.Minute)
	if err := e2.Resume(); err != nil {
		t.Fatal(err)
	}
	clock2.Advance(25 * time.Second)
	if !e2.Tick(clock2.Now()) {
		t.Fatal("resumed turn did not expire at its remaining deadline")
	}
	got := e2.State().Draft
	if got.Step != 3 || got.TurnIndex != 2 || len(got.Picks[SideRed]) != 2 || !got.Picks[SideRed][1].Skipped {
		t.Fatalf("after resumed expiry: %+v", got)
	}
	if got.Timer.EndsAtUnixMs != clock2.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("next turn timer after expiry = %+v", got.Timer)
	}
}

func TestPerTurnTimerSecOverride(t *testing.T) {
	override := 10
	clock := newFakeClock()
	st := stateWithSeq([]Turn{
		{Side: SideBlue, Action: ActionPick, Count: 2, TimerSec: &override},
		{Side: SideRed, Action: ActionPick, Count: 1},
		{Side: SideBoth, Action: ActionSwap, Count: 1},
	})
	e := newTestEngine(clock, st)
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	d := e.State().Draft
	if d.Timer.DurationMs != 10000 || d.Timer.RemainingMs != 10000 || d.Timer.Phase != ActionPick {
		t.Fatalf("armed override timer = %+v", d.Timer)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	turnStart := clock.Now()
	if got := e.State().Draft.Timer.EndsAtUnixMs; got != turnStart.Add(10*time.Second).UnixMilli() {
		t.Fatalf("override endsAt = %d", got)
	}
	// First of two picks: total duration stays 10s and deadline does not move.
	clock.Advance(4 * time.Second)
	mustLock(t, e, 0, 1, 1, 0, "flicker")
	d = e.State().Draft
	if d.Timer.DurationMs != 10000 || d.Timer.EndsAtUnixMs != turnStart.Add(10*time.Second).UnixMilli() {
		t.Fatalf("timer after first of two picks = %+v", d.Timer)
	}
	// Timeout at 10s fills the one remaining slot and starts the next turn
	// with the normal 30s PickTimer (not the override, not 20s).
	clock.Advance(6 * time.Second)
	if !e.Tick(clock.Now()) {
		t.Fatal("override turn did not expire")
	}
	d = e.State().Draft
	if d.Step != 2 || d.TurnIndex != 1 || len(d.Picks[SideBlue]) != 2 || !d.Picks[SideBlue][1].Skipped {
		t.Fatalf("after override expiry: %+v", d)
	}
	if d.Timer.DurationMs != 30000 || d.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("next turn timer = %+v", d.Timer)
	}

	// A zero-second override never arms a deadline.
	zero := 0
	st2 := stateWithSeq([]Turn{{Side: SideBlue, Action: ActionBan, Count: 1, TimerSec: &zero}})
	clock2 := newFakeClock()
	e2 := newTestEngine(clock2, st2)
	startRunning(t, e2)
	d2 := e2.State().Draft
	if d2.Timer.DurationMs != 0 || d2.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("zero override timer = %+v", d2.Timer)
	}
	if _, ok := e2.NextDeadline(); ok {
		t.Fatal("zero override should have no deadline")
	}
}

func TestPawnAndBansIgnorePlayerSpell(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	startRunning(t, e)
	// A ban never stores a player or spell even if the caller supplies them.
	if err := e.Lock(0, 1, 1, 3, "not-a-spell"); err != nil {
		t.Fatal(err)
	}
	lock := e.State().Draft.Bans[SideBlue][0]
	if lock.PlayerIndex != -1 || lock.SpellID != "" {
		t.Fatalf("ban lock = %+v", lock)
	}
}

func TestLockValidationErrors(t *testing.T) {
	clock := newFakeClock()
	st := stateWithSeq(multiSeq())
	st.Red.Players[0].Spell = "execute"
	e := newTestEngine(clock, st)

	if err := e.Lock(0, 1, 1, -1, ""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("idle lock err = %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	if err := e.Lock(0, 1, 1, -1, ""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("paused lock err = %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := e.Lock(1, 1, 1, -1, ""); !errors.Is(err, ErrStaleStep) {
		t.Fatalf("stale step err = %v", err)
	}
	if err := e.Lock(0, 1, 0, -1, ""); !errors.Is(err, ErrInvalidSlot) {
		t.Fatalf("slot 0 err = %v", err)
	}
	if err := e.Lock(0, 1, 2, -1, ""); !errors.Is(err, ErrInvalidSlot) {
		t.Fatalf("slot beyond total err = %v", err)
	}
	if err := e.Lock(0, 0, 1, -1, ""); !errors.Is(err, ErrUnknownHero) {
		t.Fatalf("hero 0 err = %v", err)
	}
	if err := e.Lock(0, 1001, 1, -1, ""); !errors.Is(err, ErrUnknownHero) {
		t.Fatalf("unknown hero err = %v", err)
	}
	mustLock(t, e, 0, 1, 1, -1, "")

	// Now on red pick x2 turn (step 1). Hero 1 is already used.
	if err := e.Lock(1, 1, 1, 0, "execute"); !errors.Is(err, ErrAlreadyUsed) {
		t.Fatalf("already used err = %v", err)
	}
	if err := e.Lock(1, 2, 6, 0, "execute"); !errors.Is(err, ErrInvalidSlot) {
		t.Fatalf("pick slot > total err = %v", err)
	}
	if err := e.Lock(1, 2, 1, -1, "execute"); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("player -1 err = %v", err)
	}
	if err := e.Lock(1, 2, 1, 5, "execute"); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("player 5 err = %v", err)
	}
	if err := e.Lock(1, 2, 1, 0, "teleport"); !errors.Is(err, ErrUnknownSpell) {
		t.Fatalf("unknown spell err = %v", err)
	}
	mustLock(t, e, 1, 2, 1, 0, "execute")
	// Still inside the red pick x2 turn, now at step 2. Slot 1 and player 0 are taken.
	if err := e.Lock(2, 3, 1, 1, "retribution"); !errors.Is(err, ErrSlotTaken) {
		t.Fatalf("slot taken err = %v", err)
	}
	if err := e.Lock(2, 3, 2, 0, "retribution"); !errors.Is(err, ErrPlayerTaken) {
		t.Fatalf("player taken err = %v", err)
	}
	// Empty spell is allowed ("None").
	mustLock(t, e, 2, 3, 2, 1, "")

	// Advance to the swap step and verify NOT_A_PICK_STEP.
	if err := e.SkipTurn(); err != nil { // step 3 blue pick x2 -> step 5 red pick
		t.Fatal(err)
	}
	if err := e.SkipTurn(); err != nil { // step 5 red pick -> step 6 blue pick
		t.Fatal(err)
	}
	if err := e.SkipSlot(); err != nil { // step 6 blue pick -> step 7 swap
		t.Fatal(err)
	}
	if err := e.Lock(7, 4, 1, 0, ""); !errors.Is(err, ErrNotAPickStep) {
		t.Fatalf("swap step lock err = %v", err)
	}
}

func TestPatchPick(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	if err := e.PatchPick(SideRed, 1, ptrStr("execute"), nil); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("idle patch err = %v", err)
	}
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "")
	mustLock(t, e, 1, 2, 1, 0, "execute")

	if err := e.PatchPick(SideRed, 1, ptrStr("teleport"), nil); !errors.Is(err, ErrUnknownSpell) {
		t.Fatalf("unknown spell err = %v", err)
	}
	if err := e.PatchPick(SideRed, 1, nil, ptrInt(5)); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("bad player err = %v", err)
	}
	if err := e.PatchPick(SideRed, 9, ptrStr("purify"), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing lock err = %v", err)
	}
	histLen := len(e.State().Draft.History)
	if err := e.PatchPick(SideRed, 1, ptrStr("purify"), ptrInt(2)); err != nil {
		t.Fatal(err)
	}
	lock := e.State().Draft.Picks[SideRed][0]
	if lock.SpellID != "purify" || lock.PlayerIndex != 2 || lock.HeroID != 2 || lock.Slot != 1 {
		t.Fatalf("patched lock = %+v", lock)
	}
	if len(e.State().Draft.History) != histLen {
		t.Fatal("PatchPick must not add an undo entry")
	}
	// Second pick cannot steal player 2.
	mustLock(t, e, 2, 3, 2, 1, "retribution")
	if err := e.PatchPick(SideRed, 2, nil, ptrInt(2)); !errors.Is(err, ErrPlayerTaken) {
		t.Fatalf("player taken on patch err = %v", err)
	}
	// Empty spell clears the battle spell.
	if err := e.PatchPick(SideRed, 1, ptrStr(""), nil); err != nil {
		t.Fatal(err)
	}
	if got := e.State().Draft.Picks[SideRed][0].SpellID; got != "" {
		t.Fatalf("cleared spell = %q", got)
	}

	// Deleting a spell clears player defaults and pick locks.
	e.ClearSpellReferences("retribution")
	st := e.State()
	if st.Red.Players[1].Spell != "" || st.Blue.Players[1].Spell != "" {
		t.Fatalf("player defaults not cleared: %+v / %+v", st.Red.Players[1], st.Blue.Players[1])
	}
	if st.Draft.Picks[SideRed][1].SpellID != "" {
		t.Fatalf("pick lock spell not cleared: %+v", st.Draft.Picks[SideRed][1])
	}

	// Finish the draft through the swap and verify patches are rejected once done.
	mustLock(t, e, 3, 4, 1, 0, "flicker")
	mustLock(t, e, 4, 5, 2, 1, "execute")
	mustLock(t, e, 5, 6, 3, 0, "purify")
	mustLock(t, e, 6, 7, 3, 2, "purify")
	if err := e.FinishSwap(); err != nil {
		t.Fatal(err)
	}
	if err := e.PatchPick(SideRed, 1, ptrStr("purify"), nil); !errors.Is(err, ErrWrongState) {
		t.Fatalf("done patch err = %v", err)
	}
}

func TestSwapExchangesOnlyPlayerIndexAndUndo(t *testing.T) {
	clock := newFakeClock()
	st := stateWithSeq([]Turn{
		{SideBlue, ActionPick, 2, nil},
		{SideRed, ActionPick, 2, nil},
		{SideBlue, ActionPick, 1, nil},
		{SideBoth, ActionSwap, 1, nil},
	})
	e := newTestEngine(clock, st)
	startRunning(t, e)
	// Swap before any locks exist is rejected.
	if err := e.Swap(SideBlue, 0, 2); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("missing lock swap err = %v", err)
	}
	mustLock(t, e, 0, 1, 1, 0, "flicker")
	mustLock(t, e, 1, 2, 2, 1, "execute") // step 2 red pick x2
	mustLock(t, e, 2, 3, 1, 0, "purify")
	mustLock(t, e, 3, 4, 2, 1, "retribution")
	mustLock(t, e, 4, 5, 3, 2, "flicker") // step 5 swap
	before := e.State()
	bp := before.Blue.Players
	if bp[0].Spell != "flicker" || bp[1].Spell != "retribution" || bp[2].Spell != "execute" {
		t.Fatalf("blue player defaults before swap = %+v", bp)
	}

	if err := e.Swap(SideBlue, 0, 2); err != nil {
		t.Fatal(err)
	}
	got := e.State()
	blue := got.Draft.Picks[SideBlue]
	if len(blue) != 3 {
		t.Fatalf("blue picks = %+v", blue)
	}
	// Hero, spell and slot stay with the lock; only PlayerIndex moves.
	if blue[0].HeroID != 1 || blue[0].Slot != 1 || blue[0].SpellID != "flicker" || blue[0].PlayerIndex != 2 {
		t.Fatalf("slot 1 after swap = %+v", blue[0])
	}
	if blue[2].HeroID != 5 || blue[2].Slot != 3 || blue[2].SpellID != "flicker" || blue[2].PlayerIndex != 0 {
		t.Fatalf("slot 3 after swap = %+v", blue[2])
	}
	if blue[1].HeroID != 2 || blue[1].PlayerIndex != 1 || blue[1].SpellID != "execute" {
		t.Fatalf("untouched slot 2 = %+v", blue[1])
	}
	if got.Blue.Players[0].Spell != "flicker" || got.Blue.Players[2].Spell != "execute" {
		t.Fatalf("swap moved player default spells: %+v", got.Blue.Players)
	}
	if h := got.Draft.History[len(got.Draft.History)-1]; h.Kind != KindSwap || h.Side != SideBlue || h.I != 0 || h.J != 2 || h.Step != 5 {
		t.Fatalf("swap history = %+v", h)
	}

	if err := e.FinishSwap(); err != nil {
		t.Fatal(err)
	}
	if got = e.State(); got.Draft.Status != StatusDone || got.Draft.Step != 6 || got.Draft.TurnIndex != got.Draft.TurnCount {
		t.Fatalf("after finish swap: %+v", got.Draft)
	}
	if err := e.Undo(); err != nil { // undo swapend: back at swap with fresh timer
		t.Fatal(err)
	}
	got = e.State()
	if got.Draft.Status != StatusRunning || got.Draft.Step != 5 || got.Draft.Timer.Phase != ActionSwap ||
		got.Draft.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("undo swapend = %+v", got.Draft)
	}
	if err := e.Undo(); err != nil { // undo swap: restore PlayerIndex
		t.Fatal(err)
	}
	got = e.State()
	if got.Draft.Picks[SideBlue][0].PlayerIndex != 0 || got.Draft.Picks[SideBlue][2].PlayerIndex != 2 {
		t.Fatalf("swap not reversed: %+v", got.Draft.Picks[SideBlue])
	}
	if got.Draft.Picks[SideBlue][0].HeroID != 1 || got.Draft.Picks[SideBlue][2].HeroID != 5 || got.Draft.Picks[SideBlue][0].SpellID != "flicker" {
		t.Fatalf("undo swap moved hero/spell: %+v", got.Draft.Picks[SideBlue])
	}
}

func TestPickRejectedOnSwapAndFinishSwapWrongPhase(t *testing.T) {
	clock := newFakeClock()
	st := stateWithSeq([]Turn{{SideBlue, ActionPick, 1, nil}, {SideBoth, ActionSwap, 1, nil}})
	e := newTestEngine(clock, st)
	startRunning(t, e)
	mustLock(t, e, 0, 11, 1, 0, "flicker")
	if err := e.Lock(1, 12, 1, 0, "flicker"); !errors.Is(err, ErrNotAPickStep) {
		t.Fatalf("swap-step lock err = %v", err)
	}
	if err := e.FinishSwap(); err != nil {
		t.Fatal(err)
	}
	got := e.State().Draft
	if got.Status != StatusDone || got.Step != 2 || got.Timer.Phase != "complete" || got.Timer.EndsAtUnixMs != 0 || got.Timer.DurationMs != 0 {
		t.Fatalf("after finish swap = %+v", got)
	}
	if _, ok := e.NextDeadline(); ok {
		t.Fatal("deadline still armed after finish swap")
	}
	clock.Advance(time.Minute)
	if e.Tick(clock.Now()) {
		t.Fatal("done draft must not tick")
	}
	// Undo brings the swap turn back with a fresh full timer.
	if err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	got = e.State().Draft
	if got.Status != StatusRunning || got.Step != 1 || got.Timer.Phase != ActionSwap ||
		got.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("after undo finish swap = %+v", got)
	}
	// FinishSwap while idle/wrong phase is rejected.
	e2 := newTestEngine(clock, testState())
	if err := e2.FinishSwap(); !errors.Is(err, ErrWrongState) {
		t.Fatalf("idle finish swap err = %v", err)
	}
}

func TestRankedDraftWalkTimerPerTurn(t *testing.T) {
	clock := newFakeClock()
	st := testState()
	st.Sequence = RankedPreset()
	e := newTestEngine(clock, st)
	startRunning(t, e)
	ex := ExpandTurns(RankedPreset())
	hero := 1
	for step := 0; step < len(ex.Steps)-1; step++ {
		clock.Advance(2 * time.Second)
		turn := ex.TurnOf[step]
		nextTurn := ex.TurnOf[step+1]
		before := e.State()
		beforeEnd := before.Draft.Timer.EndsAtUnixMs
		spell := ""
		player := -1
		side, action := ex.Steps[step].Side, ex.Steps[step].Action
		slot := 1
		if action == ActionPick {
			slot = len(before.Draft.Picks[side]) + 1
			player = len(before.Draft.Picks[side])
			spell = "flicker"
		} else {
			slot = len(before.Draft.Bans[side]) + 1
		}
		mustLock(t, e, step, hero, slot, player, spell)
		hero++
		got := e.State().Draft
		if got.Step != step+1 {
			t.Fatalf("after step %d: step=%d", step, got.Step)
		}
		if got.TurnIndex != nextTurn {
			t.Fatalf("after step %d: turnIndex=%d want %d", step, got.TurnIndex, nextTurn)
		}
		if nextTurn == turn {
			if got.Timer.EndsAtUnixMs != beforeEnd {
				t.Fatalf("after step %d: timer reset inside turn %d", step, turn)
			}
		} else {
			wantPhase := ex.Steps[step+1].Action
			if got.Timer.Phase != wantPhase || got.Timer.DurationMs != 30000 {
				t.Fatalf("after step %d: timer=%+v", step, got.Timer)
			}
			if want := clock.Now().Add(30 * time.Second).UnixMilli(); got.Timer.EndsAtUnixMs != want {
				t.Fatalf("after step %d: endsAt=%d want %d", step, got.Timer.EndsAtUnixMs, want)
			}
		}
	}
	if got := e.State().Draft; got.Step != 20 || got.Timer.Phase != ActionSwap || got.TurnIndex != 16 {
		t.Fatalf("after final pick: %+v", got)
	}
}

func TestOvertimeReserve(t *testing.T) {
	clock := newFakeClock()
	st := testState()
	st.Settings.OvertimeTimer = 10
	e := newTestEngine(clock, st)
	startRunning(t, e)
	if got := e.State().Draft.OT[SideBlue]; got != 10000 {
		t.Fatalf("blue OT = %d", got)
	}
	clock.Advance(30 * time.Second)
	if !e.Tick(clock.Now()) {
		t.Fatal("tick did not fire")
	}
	got := e.State()
	if got.Draft.Timer.Phase != "overtime" || got.Draft.OT[SideBlue] != 0 || got.Draft.Step != 0 {
		t.Fatalf("overtime state = %+v", got.Draft)
	}
	clock.Advance(10 * time.Second)
	if !e.Tick(clock.Now()) {
		t.Fatal("overtime tick did not fire")
	}
	got = e.State()
	if got.Draft.Step != 1 || len(got.Draft.Bans[SideBlue]) != 1 || !got.Draft.Bans[SideBlue][0].Skipped {
		t.Fatalf("after overtime = %+v", got.Draft)
	}
	if got.Draft.OT[SideRed] != 10000 {
		t.Fatalf("red OT = %d", got.Draft.OT[SideRed])
	}
}

func TestAutoAdvanceOffFreezesAtZero(t *testing.T) {
	clock := newFakeClock()
	st := stateWithSeq(multiSeq())
	st.Settings.AutoAdvance = false
	e := newTestEngine(clock, st)
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "") // red pick x2 turn
	clock.Advance(30 * time.Second)
	if !e.Tick(clock.Now()) {
		t.Fatal("tick did not fire")
	}
	got := e.State().Draft
	if got.Step != 1 || got.Timer.EndsAtUnixMs != 0 || got.Timer.RemainingMs != 0 || len(got.Picks[SideRed]) != 0 || got.TurnIndex != 1 {
		t.Fatalf("frozen state = %+v", got)
	}
	clock.Advance(time.Minute)
	if e.Tick(clock.Now()) {
		t.Fatal("tick fired again after freeze")
	}
}

func TestPrepTimerAndRollIntoFirstTurn(t *testing.T) {
	clock := newFakeClock()
	st := testState()
	st.Settings.PrepTimer = 15
	e := newTestEngine(clock, st)
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	got := e.State().Draft
	if got.Status != StatusPaused || got.Step != -1 || got.Timer.Phase != "prep" || got.TurnIndex != -1 {
		t.Fatalf("prep armed state = %+v", got)
	}
	if got.Timer.DurationMs != 15000 || got.Timer.RemainingMs != 15000 || got.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("prep timer = %+v", got.Timer)
	}
	if err := e.Apply(1); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("apply during prep err = %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	clock.Advance(15 * time.Second)
	if !e.Tick(clock.Now()) {
		t.Fatal("prep tick did not fire")
	}
	got = e.State().Draft
	if got.Status != StatusRunning || got.Step != 0 || got.Timer.Phase != ActionBan || got.TurnIndex != 0 {
		t.Fatalf("after prep = %+v", got)
	}
	if got.Timer.DurationMs != 30000 || got.Timer.EndsAtUnixMs != clock.Now().Add(30*time.Second).UnixMilli() {
		t.Fatalf("first turn timer not full: %+v", got.Timer)
	}
}

func TestRestartRecoveryAndExpiredRecovery(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	startRunning(t, e)
	clock.Advance(12 * time.Second)
	saved := e.Snapshot()

	e2 := newTestEngine(clock, saved)
	e2.Recover(clock.Now())
	st := e2.State()
	if st.Draft.Status != StatusPaused || st.Draft.Timer.RemainingMs != 18000 || st.Draft.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("recovered = %s %+v", st.Draft.Status, st.Draft.Timer)
	}
	if err := e2.Resume(); err != nil {
		t.Fatal(err)
	}
	clock.Advance(18 * time.Second)
	if !e2.Tick(clock.Now()) {
		t.Fatal("tick did not fire after recovery")
	}
	if st = e2.State(); st.Draft.Step != 1 {
		t.Fatalf("step after recovery timeout = %d", st.Draft.Step)
	}

	// Recovered expired timer: resumes immediately and expires on the next tick.
	clock3 := newFakeClock()
	e3 := newTestEngine(clock3, testState())
	startRunning(t, e3)
	clock3.Advance(45 * time.Second)
	e3.Recover(clock3.Now())
	got := e3.State()
	if got.Draft.Status != StatusPaused || got.Draft.Timer.RemainingMs != 0 || got.Draft.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("recovered expired = %s %+v", got.Draft.Status, got.Draft.Timer)
	}
	if err := e3.Resume(); err != nil {
		t.Fatal(err)
	}
	if d, ok := e3.NextDeadline(); !ok || d.After(clock3.Now()) {
		t.Fatalf("resumed deadline = %v ok=%v, want immediate", d, ok)
	}
	if !e3.Tick(clock3.Now()) {
		t.Fatal("Tick did not expire the resumed turn")
	}
	got = e3.State()
	if got.Draft.Step != 1 || got.Draft.Status != StatusRunning || len(got.Draft.Bans[SideBlue]) != 1 || !got.Draft.Bans[SideBlue][0].Skipped {
		t.Fatalf("after expiry: %+v", got.Draft)
	}
}

func TestSequenceEditingAndReset(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	if err := e.SetSequence(RankedPreset()); !errors.Is(err, ErrWrongState) {
		t.Fatalf("set while waiting-to-start err = %v", err)
	}
	if err := e.Reset(); err != nil {
		t.Fatal(err)
	}
	got := e.State().Draft
	if got.Status != StatusIdle || got.Step != -1 || got.TurnIndex != -1 || got.TurnCount != 17 || len(got.History) != 0 {
		t.Fatalf("reset draft = %+v", got)
	}
	// Reset keeps player default spells (only the old implementation cleared them).
	if e.State().Red.Players[0].Spell != "execute" {
		t.Fatalf("reset cleared player default spell: %+v", e.State().Red.Players[0])
	}
	if err := e.SetSequence([]Turn{{SideBlue, ActionBan, 1, nil}}); err != nil {
		t.Fatal(err)
	}
	if err := e.SetSequence([]Turn{{SideBoth, ActionBan, 1, nil}}); !errors.Is(err, ErrInvalidSequence) {
		t.Fatalf("invalid sequence err = %v", err)
	}
	if err := e.SetSequence([]Turn{{SideBlue, ActionBan, 1, nil}, {SideBlue, ActionBan, 1, nil}}); !errors.Is(err, ErrInvalidSequence) {
		t.Fatalf("adjacent identical turns err = %v", err)
	}
	if err := e.LoadPreset("tournament"); err != nil {
		t.Fatal(err)
	}
	st := e.State()
	if len(st.Sequence) != 18 || len(ExpandTurns(st.Sequence).Steps) != 21 || st.Draft.TurnCount != 18 || st.Draft.TurnIndex != -1 {
		t.Fatalf("tournament state = turns %d derived %+v", len(st.Sequence), st.Draft)
	}
}

func TestSettingsAndTeamValidation(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	bad := e.State().Settings
	bad.BanTimer = -1
	if err := e.SetSettings(bad); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("negative timer err = %v", err)
	}
	bad = e.State().Settings
	bad.OnTimeout = "wat"
	if err := e.SetSettings(bad); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("onTimeout err = %v", err)
	}
	if err := e.UpdateTeam(SideBlue, " Team Blue ", "BLUE!", 2); err != nil {
		t.Fatal(err)
	}
	got := e.State()
	if got.Blue.Name != "Team Blue" || got.Blue.Code != "BLUE" || got.Blue.Score != 2 {
		t.Fatalf("team = %+v", got.Blue)
	}
	if err := e.UpdatePlayer(SideBlue, 5, Player{Name: "x"}); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("player index err = %v", err)
	}
	if err := e.SetTournament(Tournament{BestOf: 4}); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("bestOf err = %v", err)
	}
}

func TestNextDeadline(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, testState())
	if _, ok := e.NextDeadline(); ok {
		t.Fatal("deadline while idle")
	}
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.NextDeadline(); ok {
		t.Fatal("waiting-to-start (paused) should have no deadline")
	}
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	d, ok := e.NextDeadline()
	if !ok || !d.Equal(clock.Now().Add(30*time.Second)) {
		t.Fatalf("deadline = %v ok=%v", d, ok)
	}
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.NextDeadline(); ok {
		t.Fatal("deadline while paused")
	}
}

// TestLegacyStateMigration decodes the legacy flat-step / slot-array JSON.
func TestLegacyStateMigration(t *testing.T) {
	legacy := map[string]any{
		"revision": 7,
		"sequence": legacy20Steps(),
		"blue": map[string]any{
			"name": "BLUE", "code": "BLU",
			"players": []any{
				map[string]any{"name": "b1", "role": "EXP", "spell": "flicker"},
				map[string]any{"name": "b2", "role": "Jungle", "spell": "retribution"},
				map[string]any{"name": "b3", "role": "Mid"},
				map[string]any{"name": "b4", "role": "Gold"},
				map[string]any{"name": "b5", "role": "Roam"},
			},
		},
		"red": map[string]any{
			"name": "RED", "code": "RED",
			"players": []any{
				map[string]any{"name": "r1", "role": "EXP", "spell": "execute"},
				map[string]any{"name": "r2", "role": "Jungle", "spell": "purify"},
				map[string]any{"name": "r3", "role": "Mid"},
				map[string]any{"name": "r4", "role": "Gold"},
				map[string]any{"name": "r5", "role": "Roam"},
			},
		},
		"draft": map[string]any{
			"status": "paused", "step": 12,
			"bans": map[string]any{
				"blue": []any{map[string]any{"heroId": 1}, map[string]any{"heroId": 2}, map[string]any{"heroId": 3}, map[string]any{"heroId": 4}},
				"red":  []any{map[string]any{"heroId": 5}, map[string]any{"heroId": 6}, map[string]any{"heroId": 7}, map[string]any{"heroId": 8}},
			},
			"picks": map[string]any{
				"blue": []any{map[string]any{"heroId": 11}, map[string]any{"heroId": 12}, map[string]any{"skipped": true}},
				"red":  []any{map[string]any{"heroId": 21}, map[string]any{"heroId": 22}, map[string]any{"heroId": 23}},
			},
			"history": []any{
				map[string]any{"kind": "draft", "side": "blue", "action": "ban", "heroId": 1, "index": 0, "step": 0},
				map[string]any{"kind": "skip", "side": "blue", "action": "pick", "index": 2, "step": 8},
			},
			"timer": map[string]any{"phase": "ban", "durationMs": 30000, "remainingMs": 12000},
		},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.Sequence, expectedLegacy20Turns()) {
		t.Fatalf("migrated sequence:\n got %+v\nwant %+v", st.Sequence, expectedLegacy20Turns())
	}
	blueBans := st.Draft.Bans[SideBlue]
	if len(blueBans) != 4 || blueBans[0].Slot != 1 || blueBans[3].Slot != 4 || blueBans[2].HeroID != 3 || blueBans[0].PlayerIndex != -1 {
		t.Fatalf("blue bans = %+v", blueBans)
	}
	bluePicks := st.Draft.Picks[SideBlue]
	if len(bluePicks) != 3 {
		t.Fatalf("blue picks = %+v", bluePicks)
	}
	if bluePicks[0].Slot != 1 || bluePicks[0].PlayerIndex != 0 || bluePicks[0].SpellID != "flicker" || bluePicks[0].HeroID != 11 {
		t.Fatalf("blue pick 0 = %+v", bluePicks[0])
	}
	if bluePicks[1].Slot != 2 || bluePicks[1].PlayerIndex != 1 || bluePicks[1].SpellID != "retribution" {
		t.Fatalf("blue pick 1 = %+v", bluePicks[1])
	}
	if bluePicks[2].Slot != 3 || !bluePicks[2].Skipped || bluePicks[2].PlayerIndex != -1 || bluePicks[2].SpellID != "" || bluePicks[2].HeroID != 0 {
		t.Fatalf("blue skipped pick = %+v", bluePicks[2])
	}
	redPicks := st.Draft.Picks[SideRed]
	if len(redPicks) != 3 || redPicks[2].Slot != 3 || redPicks[2].PlayerIndex != 2 || redPicks[2].SpellID != "" || redPicks[2].HeroID != 23 {
		t.Fatalf("red picks = %+v", redPicks)
	}
	if st.Draft.History[0].Slot != 1 || st.Draft.History[1].Slot != 3 {
		t.Fatalf("migrated history = %+v", st.Draft.History)
	}

	// Engine normalize fills derived turn position from the migrated state.
	clock := newFakeClock()
	e := newTestEngine(clock, st)
	got := e.State().Draft
	// step 12 is the first single-ban turn after the first pick block: turn 10.
	if got.TurnIndex != 10 || got.TurnCount != 17 || got.SlotInTurn != 0 || got.SlotsInTurn != 1 {
		t.Fatalf("derived after migration = %+v", got)
	}
}

// TestStateRoundTripCurrentSchema verifies the new JSON shape marshals and
// unmarshals without changing locks or turns.
func TestStateRoundTripCurrentSchema(t *testing.T) {
	clock := newFakeClock()
	e := newTestEngine(clock, stateWithSeq(multiSeq()))
	startRunning(t, e)
	mustLock(t, e, 0, 1, 1, -1, "")
	mustLock(t, e, 1, 2, 1, 0, "execute")
	raw, err := json.Marshal(e.State())
	if err != nil {
		t.Fatal(err)
	}
	var back State
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	orig := e.State()
	if !reflect.DeepEqual(back.Sequence, orig.Sequence) {
		t.Fatalf("sequence round-trip mismatch: %+v vs %+v", back.Sequence, orig.Sequence)
	}
	if !reflect.DeepEqual(back.Draft.Picks, orig.Draft.Picks) || !reflect.DeepEqual(back.Draft.Bans, orig.Draft.Bans) {
		t.Fatalf("locks round-trip mismatch: %+v / %+v", back.Draft.Picks, orig.Draft.Picks)
	}
	// The serialized JSON includes the derived fields and lock ids only.
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	draftObj, _ := wire["draft"].(map[string]any)
	for _, k := range []string{"turnIndex", "turnCount", "slotInTurn", "slotsInTurn"} {
		if _, ok := draftObj[k]; !ok {
			t.Fatalf("state JSON missing %s", k)
		}
	}
}

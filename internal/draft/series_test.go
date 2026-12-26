package draft

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
)

func TestWinsNeeded(t *testing.T) {
	cases := map[int]int{1: 1, 3: 2, 5: 3, 7: 4, 0: 0, 2: 0, 4: 0, 6: 0, 9: 0, -3: 0}
	for bo, want := range cases {
		if got := WinsNeeded(bo); got != want {
			t.Errorf("WinsNeeded(%d) = %d, want %d", bo, got, want)
		}
	}
}

func seriesEngine(bestOf int, blueScore, redScore int) *Engine {
	st := State{
		Revision: 1,
		Sequence: RankedPreset(),
		Blue: Team{Name: "ALPHA", Code: "ALP", Score: blueScore, Logo: "/assets/blue.webp", Players: [5]Player{
			{Name: "A1", Role: "EXP"}, {Name: "A2", Role: "Jungle"}, {Name: "A3", Role: "Mid"},
			{Name: "A4", Role: "Gold"}, {Name: "A5", Role: "Roam"},
		}},
		Red: Team{Name: "BRAVO", Code: "BRV", Score: redScore, Logo: "/assets/red.webp", Players: [5]Player{
			{Name: "B1", Role: "EXP"}, {Name: "B2", Role: "Jungle"}, {Name: "B3", Role: "Mid"},
			{Name: "B4", Role: "Gold"}, {Name: "B5", Role: "Roam"},
		}},
		Settings:   DefaultSettings(),
		Tournament: Tournament{Name: "Cup", Stage: "Final", Match: "Game 1", BestOf: bestOf, Season: "S1", GameNo: 1},
	}
	return New(newFakeClock(), st)
}

type scoreStep struct {
	side  string
	delta int
	err   error
}

func TestAdjustScoreAllBestOfs(t *testing.T) {
	// For each best-of: walk a side up to winsNeeded (allowed), try one more
	// (rejected, score unchanged), then walk back to 0 and try -1 (rejected).
	for _, bo := range []int{1, 3, 5, 7} {
		wins := WinsNeeded(bo)
		for _, side := range []string{SideBlue, SideRed} {
			e := seriesEngine(bo, 0, 0)
			for i := 1; i <= wins; i++ {
				if err := e.AdjustScore(side, 1); err != nil {
					t.Fatalf("BO%d %s +1 to %d: %v", bo, side, i, err)
				}
				st := e.State()
				got := st.Blue.Score
				if side == SideRed {
					got = st.Red.Score
				}
				if got != i {
					t.Fatalf("BO%d %s score = %d, want %d", bo, side, got, i)
				}
			}
			before := e.State()
			if err := e.AdjustScore(side, 1); !errors.Is(err, ErrScoreExceedsBO) {
				t.Fatalf("BO%d %s over cap err = %v", bo, side, err)
			}
			after := e.State()
			if after.Revision != before.Revision || after.Blue.Score != before.Blue.Score || after.Red.Score != before.Red.Score {
				t.Fatalf("BO%d rejected score changed state", bo)
			}
			// Walk back to zero.
			for i := wins; i > 0; i-- {
				if err := e.AdjustScore(side, -1); err != nil {
					t.Fatalf("BO%d %s -1 from %d: %v", bo, side, i, err)
				}
			}
			if err := e.AdjustScore(side, -1); !errors.Is(err, ErrScoreBelowZero) {
				t.Fatalf("BO%d %s below zero err = %v", bo, side, err)
			}
			st := e.State()
			got := st.Blue.Score
			if side == SideRed {
				got = st.Red.Score
			}
			if got != 0 {
				t.Fatalf("BO%d %s score after below-zero attempt = %d", bo, side, got)
			}
		}
	}
}

func TestAdjustScoreRejectsBadInput(t *testing.T) {
	cases := []struct {
		name  string
		bo    int
		start [2]int
		step  scoreStep
		want  error
	}{
		{"unknown side", 5, [2]int{0, 0}, scoreStep{"green", 1, nil}, ErrInvalidSide},
		{"empty side", 5, [2]int{0, 0}, scoreStep{"", 1, nil}, ErrInvalidSide},
		{"zero delta", 5, [2]int{0, 0}, scoreStep{SideBlue, 0, nil}, ErrInvalidStep},
		{"jump past cap", 5, [2]int{2, 0}, scoreStep{SideBlue, 2, nil}, ErrScoreExceedsBO},
		{"red at cap", 3, [2]int{0, 2}, scoreStep{SideRed, 1, nil}, ErrScoreExceedsBO},
		{"red at zero", 3, [2]int{0, 0}, scoreStep{SideRed, -1, nil}, ErrScoreBelowZero},
		{"large negative", 7, [2]int{1, 0}, scoreStep{SideBlue, -2, nil}, ErrScoreBelowZero},
		{"bo1 single win", 1, [2]int{0, 0}, scoreStep{SideBlue, 1, nil}, nil},
		{"bo1 second win blocked", 1, [2]int{1, 0}, scoreStep{SideBlue, 1, nil}, ErrScoreExceedsBO},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := seriesEngine(tc.bo, tc.start[0], tc.start[1])
			err := e.AdjustScore(tc.step.side, tc.step.delta)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			st := e.State()
			if st.Blue.Score != tc.start[0] || st.Red.Score != tc.start[1] {
				t.Fatalf("failed adjustment changed score: %d-%d", st.Blue.Score, st.Red.Score)
			}
		})
	}
}

func intPtr(n int) *int       { return &n }
func strPtr(s string) *string { return &s }

func TestSetSeries(t *testing.T) {
	cases := []struct {
		name     string
		startBO  int
		scores   [2]int
		gameNo   *int
		bestOf   *int
		season   *string
		wantErr  error
		wantBO   int
		wantGame int
		wantSea  string
	}{
		{"change game number", 5, [2]int{1, 1}, intPtr(3), nil, nil, nil, 5, 3, "S1"},
		{"change best of", 5, [2]int{1, 0}, nil, intPtr(3), nil, nil, 3, 1, "S1"},
		{"raise best of", 3, [2]int{2, 0}, nil, intPtr(5), nil, nil, 5, 1, "S1"},
		{"season trimmed", 5, [2]int{0, 0}, nil, nil, strPtr("  Season 2  "), nil, 5, 1, "Season 2"},
		{"season cleared", 5, [2]int{0, 0}, nil, nil, strPtr(""), nil, 5, 1, ""},
		{"all at once", 5, [2]int{1, 1}, intPtr(4), intPtr(7), strPtr("S3"), nil, 7, 4, "S3"},
		{"invalid best of 4", 5, [2]int{0, 0}, nil, intPtr(4), nil, ErrInvalidBestOf, 5, 1, "S1"},
		{"invalid best of 0", 5, [2]int{0, 0}, nil, intPtr(0), nil, ErrInvalidBestOf, 5, 1, "S1"},
		{"game number zero (reset state) allowed", 5, [2]int{0, 0}, intPtr(0), nil, nil, nil, 5, 0, "S1"},
		{"game number above best of rejected", 5, [2]int{0, 0}, intPtr(6), nil, nil, ErrInvalidGameNo, 5, 1, "S1"},
		{"best of lowered below game number", 5, [2]int{0, 0}, intPtr(5), intPtr(3), nil, ErrInvalidGameNo, 5, 1, "S1"},
		{"invalid game number negative", 5, [2]int{0, 0}, intPtr(-2), nil, nil, ErrInvalidGameNo, 5, 1, "S1"},
		{"invalid game number huge", 5, [2]int{0, 0}, intPtr(1000), nil, nil, ErrInvalidGameNo, 5, 1, "S1"},
		{"shrink below blue score", 7, [2]int{3, 0}, nil, intPtr(3), nil, ErrScoreExceedsBO, 7, 1, "S1"},
		{"shrink below red score", 7, [2]int{0, 3}, nil, intPtr(3), nil, ErrScoreExceedsBO, 7, 1, "S1"},
		{"shrink to exact score", 7, [2]int{3, 0}, nil, intPtr(5), nil, nil, 5, 1, "S1"},
		{"shrink with game change is atomic", 7, [2]int{4, 0}, intPtr(3), intPtr(3), strPtr("X"), ErrScoreExceedsBO, 7, 1, "S1"},
		{"shrink below game number with score ok", 7, [2]int{0, 0}, intPtr(6), intPtr(5), nil, ErrInvalidGameNo, 7, 1, "S1"},
		{"raise best of and game number together", 3, [2]int{0, 0}, intPtr(5), intPtr(7), nil, nil, 7, 5, "S1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := seriesEngine(tc.startBO, tc.scores[0], tc.scores[1])
			before := e.Revision()
			err := e.SetSeries(tc.gameNo, tc.bestOf, tc.season)
			st := e.State()
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("want %v, got %v", tc.wantErr, err)
				}
				if e.Revision() != before || st.Tournament.BestOf != tc.wantBO || st.Tournament.GameNo != tc.wantGame || st.Tournament.Season != tc.wantSea {
					t.Fatalf("rejected SetSeries changed state: %+v rev %d→%d", st.Tournament, before, e.Revision())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if e.Revision() != before+1 {
				t.Fatalf("revision = %d, want %d", e.Revision(), before+1)
			}
			if st.Tournament.BestOf != tc.wantBO || st.Tournament.GameNo != tc.wantGame || st.Tournament.Season != tc.wantSea {
				t.Fatalf("tournament = %+v", st.Tournament)
			}
		})
	}
}

func TestResetSeries(t *testing.T) {
	e := seriesEngine(5, 2, 1)
	if err := e.SetSeries(intPtr(3), nil, strPtr("S1")); err != nil {
		t.Fatalf("set series: %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	before := e.Revision()
	if err := e.ResetSeries(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	st := e.State()
	if st.Blue.Score != 0 || st.Red.Score != 0 || st.Tournament.GameNo != 0 || st.Tournament.GameNumber() != 0 || st.Tournament.Match != "Game 1" {
		t.Fatalf("series not reset: %d-%d game %d label %q", st.Blue.Score, st.Red.Score, st.Tournament.GameNo, st.Tournament.Match)
	}
	// Reset stores 0 (shown as GAME 1 on the frame), never a negative value.
	if st.Tournament.DisplayGameNumber() != 1 {
		t.Fatalf("display game after reset = %d, want 1", st.Tournament.DisplayGameNumber())
	}
	// A free-form label without a trailing number is left alone by reset.
	e2 := seriesEngine(5, 1, 0)
	if err := e2.SetTournament(Tournament{Name: "Cup", Stage: "Playoffs", Match: "Upper Bracket Final", BestOf: 5, Season: "S1", GameNo: 2}); err != nil {
		t.Fatalf("set tournament: %v", err)
	}
	if err := e2.ResetSeries(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if got := e2.State().Tournament; got.GameNo != 0 || got.Match != "Upper Bracket Final" {
		t.Fatalf("free-form label after reset = %+v", got)
	}
	if st.Draft.Status != StatusIdle || st.Draft.Step != -1 {
		t.Fatalf("draft not reset: %+v", st.Draft)
	}
	if st.Blue.Name != "ALPHA" || st.Red.Name != "BRAVO" || st.Blue.Logo != "/assets/blue.webp" || st.Red.Players[0].Name != "B1" {
		t.Fatalf("teams/rosters/logos touched by reset: %+v / %+v", st.Blue, st.Red)
	}
	if st.Tournament.BestOf != 5 || st.Tournament.Season != "S1" || st.Blue.Code != "ALP" {
		t.Fatalf("series settings touched: %+v", st.Tournament)
	}
	if e.Revision() != before+1 {
		t.Fatalf("revision = %d, want %d", e.Revision(), before+1)
	}
}

func TestTournamentMigration(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantGame int
		wantBO   int
		wantSea  string
	}{
		{"legacy game label parsed", `{"revision":4,"tournament":{"name":"Cup","stage":"Final","match":"Game 3","bestOf":5},"blue":{"name":"A"},"red":{"name":"B"}}`, 3, 5, ""},
		{"legacy lower case label", `{"tournament":{"match":"game 2","bestOf":3}}`, 2, 3, ""},
		{"label without number", `{"tournament":{"match":"Grand Final","bestOf":7}}`, 1, 7, ""},
		{"empty match", `{"tournament":{"match":"","bestOf":1}}`, 1, 1, ""},
		{"missing bestOf defaults to 5", `{"tournament":{"match":"Game 2"}}`, 2, 5, ""},
		{"invalid bestOf repaired", `{"tournament":{"match":"Game 1","bestOf":4}}`, 1, 5, ""},
		{"new fields preserved", `{"tournament":{"match":"Game 3","gameNo":2,"bestOf":5,"season":"S2"}}`, 2, 5, "S2"},
		{"explicit zero after reset survives reload", `{"tournament":{"match":"Game 1","gameNo":0,"bestOf":5,"season":"S2"}}`, 0, 5, "S2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var st State
			if err := json.Unmarshal([]byte(tc.raw), &st); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			e := New(newFakeClock(), st)
			got := e.State().Tournament
			if got.GameNo != tc.wantGame || got.BestOf != tc.wantBO || got.Season != tc.wantSea {
				t.Fatalf("migrated tournament = %+v, want game=%d bo=%d season=%q", got, tc.wantGame, tc.wantBO, tc.wantSea)
			}
			if got.GameNumber() != tc.wantGame {
				t.Fatalf("GameNumber() = %d", got.GameNumber())
			}
			if got.DisplayGameNumber() != max(1, tc.wantGame) {
				t.Fatalf("DisplayGameNumber() = %d, want %d", got.DisplayGameNumber(), max(1, tc.wantGame))
			}
		})
	}
}

func TestNextGameAdvancesUpToBestOf(t *testing.T) {
	e := seriesEngine(5, 0, 0) // fresh series: GameNo 1 = GAME 1
	steps := []struct {
		winner      string
		wantBlue    int
		wantRed     int
		wantGameNo  int
		wantDisplay int
	}{
		{SideBlue, 1, 0, 2, 2},
		{SideRed, 1, 1, 3, 3},
		{SideBlue, 2, 1, 4, 4},
		{SideRed, 2, 2, 5, 5},
	}
	for i, st := range steps {
		if err := e.NextGame(st.winner, false, true); err != nil {
			t.Fatalf("next game #%d: %v", i+1, err)
		}
		got := e.State()
		if got.Blue.Score != st.wantBlue || got.Red.Score != st.wantRed || got.Tournament.GameNo != st.wantGameNo || got.Tournament.DisplayGameNumber() != st.wantDisplay {
			t.Fatalf("after next game #%d: %d-%d gameNo=%d display=%d", i+1, got.Blue.Score, got.Red.Score, got.Tournament.GameNo, got.Tournament.DisplayGameNumber())
		}
		if want := "Game " + strconv.Itoa(st.wantDisplay); got.Tournament.Match != want {
			t.Fatalf("after next game #%d label = %q, want %q", i+1, got.Tournament.Match, want)
		}
	}
	// Game 5 is on stage (2-2); a no-result cannot start a game 6.
	before := e.State()
	if err := e.NextGame("none", false, true); !errors.Is(err, ErrGameLimit) {
		t.Fatalf("game 6 no-result err = %v, want %v", err, ErrGameLimit)
	}
	if after := e.State(); after.Revision != before.Revision || after.Tournament.GameNo != 5 {
		t.Fatalf("rejected game 6 changed state: rev %d→%d game %d", before.Revision, after.Revision, after.Tournament.GameNo)
	}
	// The deciding fifth game keeps the plate on GAME 5.
	if err := e.NextGame(SideBlue, false, true); err != nil {
		t.Fatalf("deciding game: %v", err)
	}
	got := e.State()
	if got.Blue.Score != 3 || got.Red.Score != 2 || got.Tournament.GameNo != 5 || got.Tournament.DisplayGameNumber() != 5 {
		t.Fatalf("after deciding game: %d-%d gameNo=%d display=%d", got.Blue.Score, got.Red.Score, got.Tournament.GameNo, got.Tournament.DisplayGameNumber())
	}
	// Once the series is decided Next Game is refused in every flavour.
	for _, winner := range []string{SideBlue, SideRed, "none", ""} {
		before := e.State()
		if err := e.NextGame(winner, true, true); !errors.Is(err, ErrSeriesDecided) {
			t.Fatalf("decided series winner %q err = %v, want %v", winner, err, ErrSeriesDecided)
		}
		if after := e.State(); after.Revision != before.Revision || after.Blue.Score != 3 || after.Red.Score != 2 {
			t.Fatalf("rejected Next Game changed state: %d-%d rev %d→%d", after.Blue.Score, after.Red.Score, before.Revision, after.Revision)
		}
	}
}

func TestNextGameFromResetMovesToGameTwo(t *testing.T) {
	// Reset stores GameNo 0, which the frame shows as GAME 1. Next Game starts
	// game 2, keeps the plate in step with a fresh series and never makes the
	// raw game number exceed Best-Of.
	e := seriesEngine(5, 0, 0)
	if err := e.ResetSeries(); err != nil {
		t.Fatalf("reset series: %v", err)
	}
	if got := e.State().Tournament; got.GameNo != 0 || got.DisplayGameNumber() != 1 {
		t.Fatalf("after reset: gameNo=%d display=%d", got.GameNo, got.DisplayGameNumber())
	}
	if err := e.NextGame(SideRed, false, true); err != nil {
		t.Fatalf("next game after reset: %v", err)
	}
	got := e.State()
	if got.Blue.Score != 0 || got.Red.Score != 1 || got.Tournament.GameNo != 2 || got.Tournament.DisplayGameNumber() != 2 || got.Tournament.Match != "Game 2" {
		t.Fatalf("after next game from reset: %d-%d gameNo=%d display=%d label=%q", got.Blue.Score, got.Red.Score, got.Tournament.GameNo, got.Tournament.DisplayGameNumber(), got.Tournament.Match)
	}
	// A no-result from the reset state also moves to GAME 2 with 0-0.
	if err := e.ResetSeries(); err != nil {
		t.Fatalf("reset 2: %v", err)
	}
	if err := e.NextGame("none", false, true); err != nil {
		t.Fatalf("next game none after reset: %v", err)
	}
	got = e.State()
	if got.Tournament.GameNo != 2 || got.Tournament.DisplayGameNumber() != 2 || got.Blue.Score != 0 || got.Red.Score != 0 {
		t.Fatalf("no-result from reset: %+v %d-%d", got.Tournament, got.Blue.Score, got.Red.Score)
	}
}

func TestNextGameStopsAtSeriesDecided(t *testing.T) {
	// BO3 sweep: 2-0 decides after game 2; GameNo stays on GAME 2.
	e := seriesEngine(3, 0, 0)
	if err := e.NextGame(SideBlue, false, true); err != nil {
		t.Fatalf("game 1: %v", err)
	}
	if err := e.NextGame(SideBlue, false, true); err != nil {
		t.Fatalf("game 2: %v", err)
	}
	got := e.State()
	if got.Blue.Score != 2 || got.Tournament.GameNo != 2 || got.Tournament.Match != "Game 2" {
		t.Fatalf("BO3 sweep: %d-%d gameNo=%d label=%q", got.Blue.Score, got.Red.Score, got.Tournament.GameNo, got.Tournament.Match)
	}
	if err := e.NextGame(SideRed, false, true); !errors.Is(err, ErrSeriesDecided) {
		t.Fatalf("after BO3 sweep err = %v, want %v", err, ErrSeriesDecided)
	}

	// BO1 decided on game 1: reset 0 → win sets GameNo 1 (GAME 1).
	e1 := seriesEngine(1, 0, 0)
	if err := e1.ResetSeries(); err != nil {
		t.Fatalf("BO1 reset: %v", err)
	}
	if err := e1.NextGame("none", false, true); !errors.Is(err, ErrGameLimit) {
		t.Fatalf("BO1 no-result err = %v, want %v", err, ErrGameLimit)
	}
	if err := e1.NextGame(SideRed, false, true); err != nil {
		t.Fatalf("BO1 deciding win: %v", err)
	}
	got = e1.State()
	if got.Red.Score != 1 || got.Tournament.GameNo != 1 || got.Tournament.DisplayGameNumber() != 1 {
		t.Fatalf("BO1 after win: %d-%d gameNo=%d display=%d", got.Blue.Score, got.Red.Score, got.Tournament.GameNo, got.Tournament.DisplayGameNumber())
	}
	if err := e1.NextGame(SideBlue, false, true); !errors.Is(err, ErrSeriesDecided) {
		t.Fatalf("BO1 after decided err = %v, want %v", err, ErrSeriesDecided)
	}
}

func TestSwapSidesCarriesScores(t *testing.T) {
	// Swapping sides moves the team objects (and their series scores) to the
	// other side; the frame overlay reads blue/red from state so it follows.
	e := seriesEngine(5, 2, 1)
	if err := e.SwapSides(true); err != nil {
		t.Fatalf("swap: %v", err)
	}
	st := e.State()
	if st.Blue.Name != "BRAVO" || st.Red.Name != "ALPHA" {
		t.Fatalf("teams did not swap: %s / %s", st.Blue.Name, st.Red.Name)
	}
	if st.Blue.Score != 1 || st.Red.Score != 2 {
		t.Fatalf("scores did not follow teams: %d-%d", st.Blue.Score, st.Red.Score)
	}
	if st.Blue.Players[0].Name != "B1" || st.Red.Players[0].Name != "A1" {
		t.Fatalf("rosters did not follow: %s / %s", st.Blue.Players[0].Name, st.Red.Players[0].Name)
	}
	// After the swap the +1/-1 adjustments apply to the new sides.
	if err := e.AdjustScore(SideBlue, 1); err != nil {
		t.Fatalf("adjust after swap: %v", err)
	}
	if st = e.State(); st.Blue.Score != 2 || st.Red.Score != 2 {
		t.Fatalf("score after swap adjustment = %d-%d", st.Blue.Score, st.Red.Score)
	}
	if err := e.AdjustScore(SideBlue, 1); err != nil {
		t.Fatalf("blue to match point: %v", err)
	}
	if err := e.AdjustScore(SideBlue, 1); !errors.Is(err, ErrScoreExceedsBO) {
		t.Fatalf("blue over cap after swap err = %v", err)
	}
	if err := e.AdjustScore(SideRed, 1); err != nil {
		t.Fatalf("red to match point: %v", err)
	}
	if err := e.AdjustScore(SideRed, 1); !errors.Is(err, ErrScoreExceedsBO) {
		t.Fatalf("red over cap after swap err = %v", err)
	}
	if st = e.State(); st.Blue.Score != 3 || st.Red.Score != 3 {
		t.Fatalf("final score after swap = %d-%d", st.Blue.Score, st.Red.Score)
	}
}

func TestUpdateTeamClampsScoreToWinsNeeded(t *testing.T) {
	e := seriesEngine(3, 0, 0)
	if err := e.UpdateTeam(SideBlue, "ALPHA", "ALP", 9); err != nil {
		t.Fatalf("UpdateTeam: %v", err)
	}
	if got := e.State().Blue.Score; got != 2 {
		t.Fatalf("blue score = %d, want clamped to 2 (BO3)", got)
	}
	if err := e.UpdateTeam(SideRed, "BRAVO", "BRV", -4); err != nil {
		t.Fatalf("UpdateTeam: %v", err)
	}
	if got := e.State().Red.Score; got != 0 {
		t.Fatalf("red score = %d, want 0", got)
	}
}

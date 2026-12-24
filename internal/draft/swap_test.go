package draft

import (
	"errors"
	"testing"
)

func engineWithTeams() *Engine {
	st := State{
		Revision: 1,
		Sequence: RankedPreset(),
		Blue: Team{Name: "ALPHA", Code: "ALP", Score: 2, Players: [5]Player{
			{Name: "A1", Role: "EXP"}, {Name: "A2", Role: "Jungle"}, {Name: "A3", Role: "Mid"},
			{Name: "A4", Role: "Gold"}, {Name: "A5", Role: "Roam"},
		}},
		Red: Team{Name: "BRAVO", Code: "BRV", Score: 1, Players: [5]Player{
			{Name: "B1", Role: "EXP"}, {Name: "B2", Role: "Jungle"}, {Name: "B3", Role: "Mid"},
			{Name: "B4", Role: "Gold"}, {Name: "B5", Role: "Roam"},
		}},
		Settings:   DefaultSettings(),
		Tournament: Tournament{Name: "Cup", Stage: "Final", Match: "Game 1", BestOf: 5},
	}
	return New(newFakeClock(), st)
}

func TestSwapSidesEngine(t *testing.T) {
	e := engineWithTeams()
	before := e.Revision()
	if err := e.SwapSides(true); err != nil {
		t.Fatalf("swap: %v", err)
	}
	st := e.State()
	if st.Blue.Name != "BRAVO" || st.Red.Name != "ALPHA" || st.Blue.Score != 1 || st.Red.Score != 2 {
		t.Fatalf("swap with scores: %+v / %+v", st.Blue, st.Red)
	}
	if st.Blue.Players[0].Name != "B1" {
		t.Errorf("players did not move: %q", st.Blue.Players[0].Name)
	}
	if st.Revision != before+1 {
		t.Errorf("swap used %d revisions", st.Revision-before)
	}

	e2 := engineWithTeams()
	if err := e2.SwapSides(false); err != nil {
		t.Fatalf("swap: %v", err)
	}
	st = e2.State()
	if st.Blue.Score != 2 || st.Red.Score != 1 {
		t.Errorf("scores should stay: %d/%d", st.Blue.Score, st.Red.Score)
	}
}

func TestSwapSidesRejectedWhileBusy(t *testing.T) {
	e := engineWithTeams()
	if err := e.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := e.SwapSides(true); !errors.Is(err, ErrDraftInProgress) {
		t.Fatalf("swap while armed: %v", err)
	}
}

func TestSwapSidesUndoRestoresExactTeams(t *testing.T) {
	e := engineWithTeams()
	blue, red := e.State().Blue, e.State().Red
	if err := e.SwapSides(false); err != nil {
		t.Fatal(err)
	}
	if err := e.SwapSidesUndo(blue, red); err != nil {
		t.Fatal(err)
	}
	st := e.State()
	if st.Blue.Name != "ALPHA" || st.Blue.Score != 2 || st.Red.Name != "BRAVO" || st.Red.Score != 1 {
		t.Fatalf("undo: %+v / %+v", st.Blue, st.Red)
	}
}

func TestNextGameEngine(t *testing.T) {
	e := engineWithTeams()
	e.st.Settings.PrepTimer = 0
	if err := e.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := e.SkipSlot(); err != nil {
		t.Fatalf("skip: %v", err)
	}
	before := e.Revision()
	if err := e.NextGame(SideRed, true, true); err != nil {
		t.Fatalf("next game: %v", err)
	}
	st := e.State()
	// BRAVO (red) won a point, then the teams swapped sides.
	if st.Blue.Name != "BRAVO" || st.Blue.Score != 2 {
		t.Errorf("winner: blue=%q score=%d", st.Blue.Name, st.Blue.Score)
	}
	if st.Red.Score != 2 {
		t.Errorf("loser score = %d", st.Red.Score)
	}
	if st.Tournament.Match != "Game 2" {
		t.Errorf("match = %q", st.Tournament.Match)
	}
	if st.Draft.Status != StatusIdle || st.Draft.Step != -1 || len(st.Draft.Picks[SideBlue]) != 0 {
		t.Errorf("draft not reset: %+v", st.Draft)
	}
	if st.Revision != before+1 {
		t.Errorf("next game used %d revisions", st.Revision-before)
	}
}

func TestNextGameNoResultKeepsScores(t *testing.T) {
	e := engineWithTeams()
	if err := e.NextGame("none", false, false); err != nil {
		t.Fatal(err)
	}
	st := e.State()
	if st.Blue.Score != 2 || st.Red.Score != 1 || st.Blue.Name != "ALPHA" || st.Tournament.Match != "Game 1" {
		t.Fatalf("no-result changed state: %+v", st.Blue)
	}
	if err := e.NextGame("purple", false, false); !errors.Is(err, ErrInvalidStep) {
		t.Errorf("unknown winner: %v", err)
	}
}

func TestIncrementGameLabelVariants(t *testing.T) {
	cases := map[string]string{"Game 1": "Game 2", "Game 9": "Game 10", "Match A": "Match A 2", "": "Game 2", "3": "4"}
	for in, want := range cases {
		if got := IncrementGameLabel(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

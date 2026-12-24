package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
)

// seedTeams gives each side a distinct identity and score.
func seedTeams(t *testing.T, env *testEnv) {
	t.Helper()
	base := env.ts.URL
	mustPatch := func(path string, body any) {
		resp, b := doJSON(t, http.MethodPatch, base+path, "", body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s = %d %s", path, resp.StatusCode, b)
		}
	}
	mustPatch("/api/teams/blue", map[string]any{"name": "ALPHA", "code": "ALP", "score": 2})
	mustPatch("/api/teams/red", map[string]any{"name": "BRAVO", "code": "BRV", "score": 1})
	resp, b := doJSON(t, http.MethodPut, base+"/api/teams/blue/players/0", "", map[string]any{"name": "AlphaOne", "role": "EXP"})
	if resp.StatusCode != 200 {
		t.Fatalf("blue player = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPut, base+"/api/teams/red/players/0", "", map[string]any{"name": "BravoOne", "role": "EXP"})
	if resp.StatusCode != 200 {
		t.Fatalf("red player = %d %s", resp.StatusCode, b)
	}
}

func TestSwapSidesMovesTeamsAsOneUnit(t *testing.T) {
	env := newTestEnv(t, "", 5)
	seedTeams(t, env)
	base := env.ts.URL
	before := getState(t, env, "")
	rev := before.Revision

	resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	after := getState(t, env, "")
	if after.Blue.Name != "BRAVO" || after.Red.Name != "ALPHA" {
		t.Fatalf("names after swap: blue=%q red=%q", after.Blue.Name, after.Red.Name)
	}
	if after.Blue.Score != 1 || after.Red.Score != 2 {
		t.Errorf("scores moved with the teams: blue=%d red=%d", after.Blue.Score, after.Red.Score)
	}
	if after.Blue.Players[0].Name != "BravoOne" || after.Red.Players[0].Name != "AlphaOne" {
		t.Errorf("players did not move: blue=%q red=%q", after.Blue.Players[0].Name, after.Red.Players[0].Name)
	}
	if after.Revision != rev+1 {
		t.Errorf("swap produced %d revisions, want 1", after.Revision-rev)
	}
	// Everything except the teams is untouched.
	if after.Sequence[0].Side != before.Sequence[0].Side || after.Draft.Status != before.Draft.Status {
		t.Error("swap changed unrelated state")
	}
}

func TestSwapSidesCanKeepScoresAndPlayers(t *testing.T) {
	env := newTestEnv(t, "", 5)
	seedTeams(t, env)
	base := env.ts.URL
	resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "",
		map[string]any{"moveScores": false, "movePlayers": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Blue.Name != "BRAVO" || st.Red.Name != "ALPHA" {
		t.Fatalf("identity did not move: blue=%q red=%q", st.Blue.Name, st.Red.Name)
	}
	if st.Blue.Score != 2 || st.Red.Score != 1 {
		t.Errorf("scores stayed on their side: blue=%d red=%d", st.Blue.Score, st.Red.Score)
	}
	if st.Blue.Players[0].Name != "AlphaOne" || st.Red.Players[0].Name != "BravoOne" {
		t.Errorf("players stayed on their side: blue=%q red=%q", st.Blue.Players[0].Name, st.Red.Players[0].Name)
	}
}

func TestSwapSidesRejectedWhileDraftInProgress(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	rev := getState(t, env, "").Revision

	resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("swap while paused = %d %s, want 409", resp.StatusCode, b)
	}
	var apiErr apiError
	if err := json.Unmarshal(b, &apiErr); err != nil || apiErr.Code != "DRAFT_IN_PROGRESS" {
		t.Fatalf("error body = %s", b)
	}
	if got := getState(t, env, "").Revision; got != rev {
		t.Errorf("rejected swap bumped the revision to %d", got)
	}
}

func TestSwapSidesUndoRestoresExactly(t *testing.T) {
	env := newTestEnv(t, "", 5)
	seedTeams(t, env)
	base := env.ts.URL
	before := getState(t, env, "")
	if resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", map[string]any{"moveScores": false}); resp.StatusCode != 200 {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	swapped := getState(t, env, "")
	if swapped.Blue.Name == before.Blue.Name {
		t.Fatal("swap did not change sides")
	}
	resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides/undo", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("undo = %d %s", resp.StatusCode, b)
	}
	after := getState(t, env, "")
	if !teamsEqual(after.Blue, before.Blue) || !teamsEqual(after.Red, before.Red) {
		t.Fatalf("undo did not restore the exact team objects:\n before=%+v\n after=%+v", before.Blue, after.Blue)
	}

	// A second undo has nothing to restore.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/teams/swap-sides/undo", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("second undo = %d, want 404", resp.StatusCode)
	}
}

func teamsEqual(a, b draft.Team) bool {
	if a.Name != b.Name || a.Code != b.Code || a.Score != b.Score || a.Logo != b.Logo {
		return false
	}
	for i := range a.Players {
		if a.Players[i] != b.Players[i] {
			return false
		}
	}
	return true
}

func TestSwapSidesOneStateEventPerSwap(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	resp, r := openEvents(t, base+"/api/events", 0)
	_ = resp
	readEvent(t, r, "snapshot")
	start := getState(t, env, "").Revision
	if resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	ev := readEvent(t, r, "state")
	if ev.id != start+1 {
		t.Fatalf("state event id = %d, want %d", ev.id, start+1)
	}
	// The toast that carries the undo action follows on the same revision.
	toast := readEvent(t, r, "toast")
	if toast.id != ev.id {
		t.Errorf("toast id = %d, want %d", toast.id, ev.id)
	}
	if !strings.Contains(toast.data, "/api/teams/swap-sides/undo") || !strings.Contains(toast.data, "10000") {
		t.Errorf("toast is missing the 10 s undo action: %s", toast.data)
	}
}

func TestSwapSidesPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	env := newTestEnvAt(t, dir)
	seedTeams(t, env)
	base := env.ts.URL
	if resp, b := doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	swapped := getState(t, env, "")
	if swapped.Blue.Name != "BRAVO" {
		t.Fatalf("swap did not apply: %q", swapped.Blue.Name)
	}
	env.close()

	ctx, cancel := cancelableContext()
	defer cancel()
	svc, err := NewService(ctx, ServiceConfig{DataDir: dir})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer svc.Close()
	restored := svc.Read()
	if restored.Blue.Name != "BRAVO" || restored.Red.Name != "ALPHA" || restored.Blue.Score != 1 {
		t.Fatalf("restart lost the swap: blue=%q red=%q", restored.Blue.Name, restored.Red.Name)
	}
}

func TestNextGameScoresSwapsAndRenumbers(t *testing.T) {
	env := newTestEnv(t, "", 5)
	seedTeams(t, env)
	base := env.ts.URL
	// Pretend a game is in progress: one pick locked and a running draft.
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	resp, b := doJSON(t, http.MethodPost, base+"/api/draft/lock", "", map[string]any{
		"expectedStep": 0, "heroId": 1, "slot": 1, "playerIndex": 0, "spellId": "",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("lock = %d %s", resp.StatusCode, b)
	}
	before := getState(t, env, "")
	rev := before.Revision

	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "",
		map[string]any{"winner": "red", "swap": true, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	after := getState(t, env, "")
	// Red won and earned a point, then the teams swapped sides.
	if after.Blue.Name != "BRAVO" || after.Blue.Score != 2 {
		t.Errorf("winner did not score and swap: blue=%q score=%d", after.Blue.Name, after.Blue.Score)
	}
	if after.Red.Name != "ALPHA" || after.Red.Score != 2 {
		t.Errorf("loser side wrong: red=%q score=%d", after.Red.Name, after.Red.Score)
	}
	if after.Tournament.Match != "Game 2" {
		t.Errorf("game label = %q, want Game 2 (Game 1 + 1)", after.Tournament.Match)
	}
	if after.Draft.Status != draft.StatusIdle || after.Draft.Step != -1 || len(after.Draft.Picks["blue"]) != 0 {
		t.Errorf("draft was not reset: %+v", after.Draft)
	}
	if after.Revision != rev+1 {
		t.Errorf("next game used %d revisions, want 1", after.Revision-rev)
	}
}

func TestNextGameNoResult(t *testing.T) {
	env := newTestEnv(t, "", 5)
	seedTeams(t, env)
	base := env.ts.URL
	resp, b := doJSON(t, http.MethodPost, base+"/api/teams/next-game", "",
		map[string]any{"winner": "none", "swap": false, "increment": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Blue.Name != "ALPHA" || st.Blue.Score != 2 || st.Red.Score != 1 {
		t.Errorf("no-result changed scores or sides: %+v", st.Blue)
	}
	if st.Tournament.Match != "Game 1" {
		t.Errorf("match label changed: %q", st.Tournament.Match)
	}
}

func TestNextGameRejectsUnknownWinner(t *testing.T) {
	env := newTestEnv(t, "", 5)
	resp, _ := doJSON(t, http.MethodPost, env.ts.URL+"/api/teams/next-game", "", map[string]any{"winner": "purple"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

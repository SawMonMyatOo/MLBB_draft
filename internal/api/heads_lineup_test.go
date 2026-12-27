package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"mlbb-draft/internal/draft"
)

type headsPayload struct {
	Seq     int64 `json:"seq"`
	Visible struct {
		Blue bool `json:"blue"`
		Red  bool `json:"red"`
	} `json:"visible"`
	HideAt  int64 `json:"hideAt"`
	Instant bool  `json:"instant"`
}

func getHeads(t *testing.T, env *testEnv) headsPayload {
	t.Helper()
	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/api/frame/heads", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/frame/heads = %d %s", resp.StatusCode, b)
	}
	var h headsPayload
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatalf("decode heads: %v (%s)", err, b)
	}
	return h
}

func postHeads(t *testing.T, env *testEnv, tok string, body any) headsPayload {
	t.Helper()
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/frame/heads", tok, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/frame/heads = %d %s", resp.StatusCode, b)
	}
	var out struct {
		OK    bool         `json:"ok"`
		Heads headsPayload `json:"heads"`
	}
	if err := json.Unmarshal(b, &out); err != nil || !out.OK {
		t.Fatalf("decode heads response: %v (%s)", err, b)
	}
	return out.Heads
}

func toggleHeads(t *testing.T, env *testEnv, tok, side string) headsPayload {
	t.Helper()
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/frame/heads/toggle", tok, map[string]any{"side": side})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/frame/heads/toggle = %d %s", resp.StatusCode, b)
	}
	var out struct {
		OK    bool         `json:"ok"`
		Heads headsPayload `json:"heads"`
	}
	if err := json.Unmarshal(b, &out); err != nil || !out.OK {
		t.Fatalf("decode toggle response: %v (%s)", err, b)
	}
	return out.Heads
}

func TestFrameHeadsDefaultPartialToggleAndSSE(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	base := env.ts.URL

	// Default hidden after server start, and a fresh load is always instant.
	h := getHeads(t, env)
	if h.Visible.Blue || h.Visible.Red || !h.Instant {
		t.Fatalf("initial heads = %+v, want hidden + instant", h)
	}
	// The frame payload carries the same heads state.
	resp0, fb := doReq(t, http.MethodGet, base+"/api/frame", "", "", nil)
	if resp0.StatusCode != 200 {
		t.Fatalf("GET /api/frame = %d %s", resp0.StatusCode, fb)
	}
	var fp struct {
		Heads *headsPayload `json:"heads"`
	}
	if err := json.Unmarshal(fb, &fp); err != nil || fp.Heads == nil {
		t.Fatalf("GET /api/frame heads: %v (%s)", err, fb)
	}
	if fp.Heads.Seq != h.Seq || !fp.Heads.Instant {
		t.Fatalf("frame heads = %+v, want seq=%d instant", fp.Heads, h.Seq)
	}
	// Non-GET heads endpoints are admin-only.
	resp, b := doJSON(t, http.MethodPost, base+"/api/frame/heads", "", map[string]any{"blue": true})
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/heads/toggle", "", map[string]any{"side": "blue"})
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")

	// Listen for the small frame-heads SSE event.
	sseResp, r := openEvents(t, base+"/api/events", 0)
	defer sseResp.Body.Close()
	readEvent(t, r, "snapshot")

	// Partial update: only blue changes.
	h = postHeads(t, env, "tok", map[string]any{"blue": true})
	if !h.Visible.Blue || h.Visible.Red {
		t.Fatalf("partial blue = %+v", h)
	}
	if h.Seq <= getHeads(t, env).Seq-1 {
		t.Fatalf("seq did not advance: %+v", h)
	}
	ev := readEvent(t, r, "frame-heads")
	var ep headsPayload
	if err := json.Unmarshal([]byte(ev.data), &ep); err != nil {
		t.Fatalf("decode frame-heads SSE: %v (%s)", err, ev.data)
	}
	if ep.Seq != h.Seq || ep.Instant || !ep.Visible.Blue || ep.Visible.Red {
		t.Fatalf("frame-heads SSE = %+v, want seq=%d instant=false blue only", ep, h.Seq)
	}
	// Partial update: red only keeps blue.
	h = postHeads(t, env, "tok", map[string]any{"red": true})
	if !h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("partial red = %+v", h)
	}
	// Empty body is rejected.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/heads", "tok", map[string]any{})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")

	// Toggle blue off, red stays.
	h = toggleHeads(t, env, "tok", "blue")
	if h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("toggle blue = %+v", h)
	}
	// Toggle red off.
	h = toggleHeads(t, env, "tok", "red")
	if h.Visible.Blue || h.Visible.Red {
		t.Fatalf("toggle red = %+v", h)
	}
	// Toggle both: neither visible -> both visible.
	h = toggleHeads(t, env, "tok", "both")
	if !h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("toggle both from hidden = %+v", h)
	}
	// Toggle both again: either visible -> both hidden.
	h = toggleHeads(t, env, "tok", "both")
	if h.Visible.Blue || h.Visible.Red {
		t.Fatalf("toggle both from visible = %+v", h)
	}
	// Invalid side.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/heads/toggle", "tok", map[string]any{"side": "green"})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_SIDE")
}

func TestFrameHeadsResetAndAutoHide(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	base := env.ts.URL

	// Show both, then Reset Draft returns heads to the default hidden state.
	postHeads(t, env, "tok", map[string]any{"blue": true, "red": true})
	if h := getHeads(t, env); !h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("heads not shown: %+v", h)
	}
	resp, b := doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d %s", resp.StatusCode, b)
	}
	if h := getHeads(t, env); h.Visible.Blue || h.Visible.Red {
		t.Fatalf("heads not hidden after reset: %+v", h)
	}

	// headsDefaultVisible=true makes Reset show both.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"headsDefaultVisible": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	if h := getHeads(t, env); !h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("headsDefaultVisible not applied on reset: %+v", h)
	}

	// Auto-hide N seconds: show, then the server hides both when the deadline passes.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"headsDefaultVisible": false, "autoHideHeadsSec": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings autoHide = %d %s", resp.StatusCode, b)
	}
	doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	h := postHeads(t, env, "tok", map[string]any{"blue": true})
	if h.HideAt <= time.Now().UnixMilli() {
		t.Fatalf("auto-hide deadline not set: %+v", h)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		h = getHeads(t, env)
		if !h.Visible.Blue && !h.Visible.Red {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("heads did not auto-hide: %+v", h)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Auto-show when the game number changes.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"autoHideHeadsSec": 0, "autoShowHeadsOnGameChange": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings autoShow = %d %s", resp.StatusCode, b)
	}
	if h := getHeads(t, env); h.Visible.Blue || h.Visible.Red {
		t.Fatalf("heads should still be hidden before game change: %+v", h)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "tok", map[string]any{"gameNo": 2})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("series patch = %d %s", resp.StatusCode, b)
	}
	if h := getHeads(t, env); !h.Visible.Blue || !h.Visible.Red {
		t.Fatalf("autoShowHeadsOnGameChange did not show heads: %+v", h)
	}
}

// completeDraftForLineup plays a full ranked draft with the given player index
// for each pick slot. It returns the hero IDs in pick-slot order per side.
func completeDraftForLineup(t *testing.T, env *testEnv, tok string, bluePlayers, redPlayers [5]int) (blueHeroes, redHeroes [5]int) {
	t.Helper()
	base := env.ts.URL
	resp, b := doJSON(t, http.MethodPatch, base+"/api/settings", tok, map[string]any{"prepTimer": 0})
	if resp.StatusCode != 200 {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/start", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/resume", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d %s", resp.StatusCode, b)
	}
	ex := draft.ExpandTurns(draft.RankedPreset())
	players := map[string][5]int{"blue": bluePlayers, "red": redPlayers}
	pickIdx := map[string]int{"blue": 0, "red": 0}
	banIdx := map[string]int{"blue": 0, "red": 0}
	nextHero := 1
	for step := 0; step < len(ex.Steps); step++ {
		want := ex.Steps[step]
		if want.Action != draft.ActionBan && want.Action != draft.ActionPick {
			continue
		}
		id := nextHero
		nextHero++
		var body map[string]any
		if want.Action == draft.ActionBan {
			banIdx[want.Side]++
			body = lockBody(step, id, banIdx[want.Side], -1, "")
		} else {
			pi := pickIdx[want.Side]
			player := players[want.Side][pi]
			pickIdx[want.Side]++
			body = lockBody(step, id, pi+1, player, "")
			if want.Side == "blue" {
				blueHeroes[pi] = id
			} else {
				redHeroes[pi] = id
			}
		}
		resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", tok, body)
		if resp.StatusCode != 200 {
			t.Fatalf("step %d lock = %d %s", step, resp.StatusCode, b)
		}
	}
	return blueHeroes, redHeroes
}

type lineupPayload struct {
	OK      bool                  `json:"ok"`
	Lineup  LineupView            `json:"lineup"`
	Lineups map[string]LineupView `json:"lineups"`
}

func putLineup(t *testing.T, env *testEnv, tok, side string, body any) (int, []byte) {
	t.Helper()
	resp, b := doJSON(t, http.MethodPut, env.ts.URL+"/api/lineup/"+side, tok, body)
	return resp.StatusCode, b
}

func decodeLineup(t *testing.T, b []byte) lineupPayload {
	t.Helper()
	var out lineupPayload
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode lineup: %v (%s)", err, b)
	}
	return out
}

func frameLineups(t *testing.T, env *testEnv) map[string]LineupView {
	t.Helper()
	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/api/frame", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/frame = %d %s", resp.StatusCode, b)
	}
	var fp struct {
		Lineups map[string]LineupView `json:"lineups"`
	}
	if err := json.Unmarshal(b, &fp); err != nil {
		t.Fatalf("decode frame lineups: %v (%s)", err, b)
	}
	return fp.Lineups
}

func TestLineupModesErrorsAndByHeroes(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	base := env.ts.URL

	// Custom lineups work before the draft; invalid requests are rejected.
	if code, b := putLineup(t, env, "tok", "blue", map[string]any{"mode": "custom", "order": []int{2, 0, 1, 4, 3}}); code != 200 {
		t.Fatalf("custom before draft = %d %s", code, b)
	}
	code, b := putLineup(t, env, "tok", "blue", map[string]any{"mode": "custom", "order": []int{0, 0, 1, 2, 3}})
	if code != 400 {
		t.Fatalf("duplicate order = %d %s", code, b)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(b, &e)
	if e.Code != "INVALID_ORDER" {
		t.Fatalf("duplicate order code = %q (%s)", e.Code, b)
	}
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "custom", "order": []int{0, 1, 2}})
	if code != 400 {
		t.Fatalf("short order = %d %s", code, b)
	}
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "bogus"})
	if code != 400 {
		t.Fatalf("bogus mode = %d %s", code, b)
	}
	code, b = putLineup(t, env, "tok", "green", map[string]any{"mode": "draft"})
	if code != 400 {
		t.Fatalf("bad side = %d %s", code, b)
	}
	// Explicitly select Draft order before the draft starts.
	if code, b := putLineup(t, env, "tok", "blue", map[string]any{"mode": "draft"}); code != 200 {
		t.Fatalf("draft mode before start = %d %s", code, b)
	}
	// By-heroes before all five picks are locked: 409 DRAFT_INCOMPLETE.
	resp, b := doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{1, 2, 3, 4, 5}})
	expectError(t, resp, b, http.StatusConflict, "DRAFT_INCOMPLETE")

	// Set blue roles so Lane order is non-trivial: player0=Roam, 1=EXP, 2=Gold, 3=Jungle, 4=Mid.
	roles := [5]string{"Roam", "EXP", "Gold", "Jungle", "Mid"}
	for i, role := range roles {
		resp, b = doJSON(t, http.MethodPut, base+"/api/teams/blue/players/"+itoa(i), "tok", map[string]string{
			"name": "B" + itoa(i), "role": role, "spell": "",
		})
		if resp.StatusCode != 200 {
			t.Fatalf("set blue player %d = %d %s", i, resp.StatusCode, b)
		}
	}
	blueHeroes, redHeroes := completeDraftForLineup(t, env, "tok", [5]int{3, 1, 4, 0, 2}, [5]int{0, 1, 2, 3, 4})

	// Draft order (default) follows pick-slot order: player indices [3,1,4,0,2].
	ls := frameLineups(t, env)
	if ls["blue"].Mode != draft.LineupDraft || ls["blue"].Order != [5]int{3, 1, 4, 0, 2} {
		t.Fatalf("default draft order = %+v", ls["blue"])
	}
	if ls["blue"].GameNo != 1 || ls["blue"].TeamID == "" || ls["blue"].TeamID != ls["red"].TeamID && ls["blue"].TeamID == "" {
		t.Fatalf("lineup metadata = %+v", ls["blue"])
	}
	// Player number mode.
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "player"})
	if code != 200 {
		t.Fatalf("player mode = %d %s", code, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.Mode != draft.LineupPlayer || lp.Lineup.Order != [5]int{0, 1, 2, 3, 4} {
		t.Fatalf("player mode lineup = %+v", lp.Lineup)
	}
	// Lane order: EXP(1), Jungle(3), Mid(4), Gold(2), Roam(0).
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "lane"})
	if code != 200 {
		t.Fatalf("lane mode = %d %s", code, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.Order != [5]int{1, 3, 4, 2, 0} {
		t.Fatalf("lane order = %v", lp.Lineup.Order)
	}
	// Custom order.
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "custom", "order": []int{2, 0, 1, 4, 3}})
	if code != 200 {
		t.Fatalf("custom mode = %d %s", code, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.Mode != draft.LineupCustom || lp.Lineup.Order != [5]int{2, 0, 1, 4, 3} {
		t.Fatalf("custom lineup = %+v", lp.Lineup)
	}
	// Draft mode re-derives from pick locks.
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "draft"})
	if code != 200 {
		t.Fatalf("draft mode = %d %s", code, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.Order != [5]int{3, 1, 4, 0, 2} {
		t.Fatalf("draft order after re-derive = %v", lp.Lineup.Order)
	}

	// By in-game heroes: the order of hero IDs maps to the players who picked them.
	// blueHeroes[slot] = hero; playerIndex by slot = [3,1,4,0,2].
	// hero order [slot4, slot0, slot2, slot1, slot3] -> players [2,3,4,1,0].
	heroOrder := []int{blueHeroes[4], blueHeroes[0], blueHeroes[2], blueHeroes[1], blueHeroes[3]}
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": heroOrder})
	if resp.StatusCode != 200 {
		t.Fatalf("by-heroes = %d %s", resp.StatusCode, b)
	}
	lp := decodeLineup(t, b)
	if lp.Lineup.Mode != draft.LineupHeroes || lp.Lineup.Order != [5]int{2, 3, 4, 1, 0} {
		t.Fatalf("by-heroes lineup = %+v", lp.Lineup)
	}
	if lp.Lineup.Heroes != [5]int{heroOrder[0], heroOrder[1], heroOrder[2], heroOrder[3], heroOrder[4]} {
		t.Fatalf("by-heroes stored heroes = %v", lp.Lineup.Heroes)
	}
	// A hero not picked by blue (red's hero) -> 409 HERO_NOT_PICKED.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{redHeroes[0], blueHeroes[1], blueHeroes[2], blueHeroes[3], blueHeroes[4]}})
	expectError(t, resp, b, http.StatusConflict, "HERO_NOT_PICKED")
	// Unknown hero -> 409 HERO_NOT_PICKED.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{9999, blueHeroes[1], blueHeroes[2], blueHeroes[3], blueHeroes[4]}})
	expectError(t, resp, b, http.StatusConflict, "HERO_NOT_PICKED")
	// Duplicate / wrong count -> 400 INVALID_ORDER.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{blueHeroes[0], blueHeroes[0], blueHeroes[2], blueHeroes[3], blueHeroes[4]}})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_ORDER")
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{blueHeroes[0], blueHeroes[1]}})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_ORDER")
	// Admin-only.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "", map[string]any{"heroIds": heroOrder})
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")

	// Pairing after a draft swap: swapping picks 0 and 1 exchanges PlayerIndex,
	// so Draft order and by-heroes follow the new (player, hero) pairs.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", "tok", map[string]any{"side": "blue", "i": 0, "j": 1})
	if resp.StatusCode != 200 {
		t.Fatalf("draft swap = %d %s", resp.StatusCode, b)
	}
	code, b = putLineup(t, env, "tok", "blue", map[string]any{"mode": "draft"})
	if code != 200 {
		t.Fatalf("draft after swap = %d %s", code, b)
	}
	// slot0 hero now belongs to player 1, slot1 hero to player 3 -> [1,3,4,0,2].
	if lp := decodeLineup(t, b); lp.Lineup.Order != [5]int{1, 3, 4, 0, 2} {
		t.Fatalf("draft order after draft swap = %v", lp.Lineup.Order)
	}
	// by-heroes in pick-slot order now maps to [1,3,4,0,2].
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/blue/by-heroes", "tok", map[string]any{"heroIds": []int{blueHeroes[0], blueHeroes[1], blueHeroes[2], blueHeroes[3], blueHeroes[4]}})
	if resp.StatusCode != 200 {
		t.Fatalf("by-heroes after swap = %d %s", resp.StatusCode, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.Order != [5]int{1, 3, 4, 0, 2} {
		t.Fatalf("by-heroes order after draft swap = %v", lp.Lineup.Order)
	}
}

func TestLineupMoveMakesCustomAdjacentSwap(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	defer env.cleanup()

	initial := frameLineups(t, env)["blue"]
	if initial.Mode != draft.LineupCustom || initial.Order != [5]int{0, 1, 2, 3, 4} {
		t.Fatalf("new lineup default = %+v, want custom [0 1 2 3 4]", initial)
	}
	if code, b := putLineup(t, env, "tok", "blue", map[string]any{"mode": "draft"}); code != 200 {
		t.Fatalf("set draft mode = %d %s", code, b)
	}
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/lineup/blue/move", "tok",
		map[string]any{"from": 0, "to": 1, "expectedRev": env.svc.Read().Revision})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move row = %d %s", resp.StatusCode, b)
	}
	got := decodeLineup(t, b).Lineup
	if got.Mode != draft.LineupCustom || got.Order != [5]int{1, 0, 2, 3, 4} {
		t.Fatalf("adjacent move = %+v, want custom [1 0 2 3 4]", got)
	}
}

func TestLineupFollowsTeamSwapAndResetsNextGame(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	base := env.ts.URL
	completeDraftForLineup(t, env, "tok", [5]int{0, 1, 2, 3, 4}, [5]int{0, 1, 2, 3, 4})

	before := getState(t, env, "tok")
	blueTeamID := draft.TeamID(before.Blue)
	redTeamID := draft.TeamID(before.Red)
	// Blue custom lineup, red lane lineup.
	if code, b := putLineup(t, env, "tok", "blue", map[string]any{"mode": "custom", "order": []int{2, 0, 1, 4, 3}}); code != 200 {
		t.Fatalf("blue custom = %d %s", code, b)
	}
	if code, b := putLineup(t, env, "tok", "red", map[string]any{"mode": "custom", "order": []int{4, 3, 2, 1, 0}}); code != 200 {
		t.Fatalf("red custom = %d %s", code, b)
	}

	// Reset with "Keep lineup order" carries the team's order to game 0 and
	// leaves the draft idle so sides can be swapped.
	resp, b := doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"keepLineupOrder": true})
	if resp.StatusCode != 200 {
		t.Fatalf("keepLineupOrder on = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("reset = %d %s", resp.StatusCode, b)
	}
	// Swap sides: the lineup follows the TEAM, not the side.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "tok", map[string]any{"moveScores": true, "movePlayers": true})
	if resp.StatusCode != 200 {
		t.Fatalf("swap sides = %d %s", resp.StatusCode, b)
	}
	ls := frameLineups(t, env)
	if ls["red"].TeamID != blueTeamID || ls["red"].Order != [5]int{2, 0, 1, 4, 3} || ls["red"].Mode != draft.LineupCustom {
		t.Fatalf("blue team lineup did not follow to red: %+v", ls["red"])
	}
	if ls["blue"].TeamID != redTeamID || ls["blue"].Order != [5]int{4, 3, 2, 1, 0} || ls["blue"].Mode != draft.LineupCustom {
		t.Fatalf("red team lineup did not follow to blue: %+v", ls["blue"])
	}

	// Next Game (no keep): lineups reset to Draft order for the new game
	// (game 0 counts as game 1 on stage, so the next game is game 2).
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"keepLineupOrder": false})
	if resp.StatusCode != 200 {
		t.Fatalf("keepLineupOrder off = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "tok", map[string]any{"winner": "blue", "swap": false, "increment": true})
	if resp.StatusCode != 200 {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	ls = frameLineups(t, env)
	if ls["blue"].GameNo != 2 || ls["red"].GameNo != 2 {
		t.Fatalf("next game lineup gameNo = %+v", ls)
	}
	if ls["blue"].Mode != draft.LineupCustom || ls["blue"].Order != [5]int{0, 1, 2, 3, 4} {
		t.Fatalf("blue lineup not reset on next game: %+v", ls["blue"])
	}
	if ls["red"].Mode != draft.LineupCustom || ls["red"].Order != [5]int{0, 1, 2, 3, 4} {
		t.Fatalf("red lineup not reset on next game: %+v", ls["red"])
	}

	// Copy from previous game brings the team's game-1 lineup forward.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/red/copy-previous", "tok", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("copy previous = %d %s", resp.StatusCode, b)
	}
	lp := decodeLineup(t, b)
	if lp.Lineup.Mode != draft.LineupCustom || lp.Lineup.Order != [5]int{2, 0, 1, 4, 3} || lp.Lineup.GameNo != 2 {
		t.Fatalf("copied lineup = %+v", lp.Lineup)
	}
	// No previous lineup for game 2's blue team (it was red in game 1 and had
	// a lineup, so copy works); a fresh team with no history gets 409.
	env2 := newTestEnv(t, "tok", 5)
	resp, b = doJSON(t, http.MethodPost, env2.ts.URL+"/api/lineup/blue/copy-previous", "tok", nil)
	expectError(t, resp, b, http.StatusConflict, "NO_PREVIOUS_LINEUP")

	// Keep lineup order: Next Game carries the team's latest order forward.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"keepLineupOrder": true})
	if resp.StatusCode != 200 {
		t.Fatalf("keepLineupOrder = %d %s", resp.StatusCode, b)
	}
	// Red (old blue team) currently has custom [2,0,1,4,3] in game 2.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "tok", map[string]any{"winner": "red", "swap": false, "increment": true})
	if resp.StatusCode != 200 {
		t.Fatalf("next game keep = %d %s", resp.StatusCode, b)
	}
	ls = frameLineups(t, env)
	if ls["red"].GameNo != 3 || ls["red"].Mode != draft.LineupCustom || ls["red"].Order != [5]int{2, 0, 1, 4, 3} {
		t.Fatalf("keepLineupOrder did not carry red lineup: %+v", ls["red"])
	}
	// Game 1's red lineup (the old blue team's custom order) is still stored
	// and can be copied to the current game.
	resp, b = doJSON(t, http.MethodPost, base+"/api/lineup/red/copy-previous", "tok", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("copy previous for game 3 = %d %s", resp.StatusCode, b)
	}
	if lp := decodeLineup(t, b); lp.Lineup.GameNo != 3 || lp.Lineup.Order != [5]int{2, 0, 1, 4, 3} {
		t.Fatalf("copied game-3 lineup = %+v", lp.Lineup)
	}
	// Reset Draft with keepLineupOrder returns game number to 0 and carries the
	// latest order forward for the team on each side.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("reset = %d %s", resp.StatusCode, b)
	}
	ls = frameLineups(t, env)
	if ls["red"].GameNo != 0 || ls["red"].Mode != draft.LineupCustom || ls["red"].Order != [5]int{2, 0, 1, 4, 3} {
		t.Fatalf("keepLineupOrder did not carry red lineup across reset: %+v", ls["red"])
	}
	// Without keepLineupOrder, Reset returns to the default Custom order.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "tok", map[string]any{"keepLineupOrder": false})
	if resp.StatusCode != 200 {
		t.Fatalf("keepLineupOrder off = %d %s", resp.StatusCode, b)
	}
	doJSON(t, http.MethodPost, base+"/api/draft/reset", "tok", nil)
	ls = frameLineups(t, env)
	if ls["red"].Mode != draft.LineupCustom || ls["red"].Order != [5]int{0, 1, 2, 3, 4} {
		t.Fatalf("reset without keep should default to custom order: %+v", ls["red"])
	}
}

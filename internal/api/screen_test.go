package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode %s: %v", string(b), err)
	}
	return m
}

func wantStatus(t *testing.T, label string, resp *http.Response, body []byte, code int) {
	t.Helper()
	if resp.StatusCode != code {
		t.Fatalf("%s: status %d, want %d; body=%s", label, resp.StatusCode, code, string(body))
	}
}

func wantErrorCode(t *testing.T, label string, resp *http.Response, body []byte, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("%s: status %d, want %d; body=%s", label, resp.StatusCode, status, string(body))
	}
	m := decodeMap(t, body)
	if m["code"] != code {
		t.Fatalf("%s: code %v, want %s; body=%s", label, m["code"], code, string(body))
	}
	if _, ok := m["error"]; !ok {
		t.Fatalf("%s: missing error message; body=%s", label, string(body))
	}
}

func TestScreenGetIsPublicAndModeNeedsAuth(t *testing.T) {
	env := newTestEnv(t, "tok", 0)
	base := env.ts.URL

	resp, body := doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
	wantStatus(t, "GET /api/screen", resp, body, http.StatusOK)
	m := decodeMap(t, body)
	if m["mode"] != "starting" {
		t.Fatalf("default mode = %v", m["mode"])
	}
	if _, ok := m["serverNowMs"]; !ok {
		t.Fatalf("payload missing serverNowMs")
	}
	st, _ := m["state"].(map[string]any)
	if st == nil || st["countdown"] == nil {
		t.Fatalf("payload missing state.countdown")
	}
	sizes, _ := m["renditionSizes"].(map[string]any)
	loading, _ := sizes["loading"].(map[string]any)
	if loading == nil || loading["w"] != float64(344) || loading["h"] != float64(940) {
		t.Fatalf("renditionSizes.loading = %v", sizes["loading"])
	}

	// Non-GET /api/screen/* requires the admin token.
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/mode", "", map[string]any{"mode": "break"})
	wantStatus(t, "POST mode without token", resp, body, http.StatusUnauthorized)
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/countdown/start", "", nil)
	wantStatus(t, "POST countdown without token", resp, body, http.StatusUnauthorized)
	resp, body = doJSON(t, http.MethodPut, base+"/api/screen/content", "", map[string]any{"content": map[string]any{}})
	wantStatus(t, "PUT content without token", resp, body, http.StatusUnauthorized)

	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/mode", "tok", map[string]any{"mode": "break"})
	wantStatus(t, "POST mode with token", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
	wantStatus(t, "GET after mode", resp, body, http.StatusOK)
	if decodeMap(t, body)["mode"] != "break" {
		t.Fatalf("mode not updated")
	}
}

func TestScreenCountdownActionsAndErrors(t *testing.T) {
	env := newTestEnv(t, "", 0)
	base := env.ts.URL
	post := func(path string, body map[string]any) (*http.Response, []byte) {
		return doJSON(t, http.MethodPost, base+path, "", body)
	}
	getCd := func() map[string]any {
		resp, b := doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
		wantStatus(t, "GET screen", resp, b, http.StatusOK)
		m := decodeMap(t, b)
		st := m["state"].(map[string]any)
		return st["countdown"].(map[string]any)
	}

	// Duration set starts running.
	resp, body := post("/api/screen/countdown/set", map[string]any{"kind": "duration", "durationMs": 90000})
	wantStatus(t, "set duration", resp, body, http.StatusOK)
	cd := getCd()
	if cd["status"] != "running" || cd["kind"] != "duration" || cd["durationMs"] != float64(90000) {
		t.Fatalf("after set duration: %v", cd)
	}
	// +1 min extends a running countdown and keeps it running.
	resp, body = post("/api/screen/countdown/add", map[string]any{"deltaMs": 60000})
	wantStatus(t, "add", resp, body, http.StatusOK)
	cd = getCd()
	if cd["status"] != "running" || cd["durationMs"].(float64) < 145000 || cd["durationMs"].(float64) > 150000 {
		t.Fatalf("after add: %v", cd)
	}
	// Pause freezes remaining; resume keeps running.
	resp, body = post("/api/screen/countdown/pause", nil)
	wantStatus(t, "pause", resp, body, http.StatusOK)
	cd = getCd()
	if cd["status"] != "paused" {
		t.Fatalf("after pause: %v", cd)
	}
	rem := cd["remainingMs"].(float64)
	if rem <= 0 || rem > 150000 {
		t.Fatalf("paused remaining = %v", rem)
	}
	resp, body = post("/api/screen/countdown/resume", nil)
	wantStatus(t, "resume", resp, body, http.StatusOK)
	if getCd()["status"] != "running" {
		t.Fatalf("resume did not restart")
	}
	// -1 min clamps at zero and a further negative stays at zero.
	resp, body = post("/api/screen/countdown/add", map[string]any{"deltaMs": -600000})
	wantStatus(t, "subtract clamp", resp, body, http.StatusOK)
	if cd = getCd(); cd["durationMs"] != float64(0) {
		t.Fatalf("clamped duration = %v", cd["durationMs"])
	}
	// Skip goes to done.
	resp, body = post("/api/screen/countdown/skip", nil)
	wantStatus(t, "skip", resp, body, http.StatusOK)
	cd = getCd()
	if cd["status"] != "done" || cd["remainingMs"] != float64(0) {
		t.Fatalf("after skip: %v", cd)
	}
	// Reset -> idle.
	resp, body = post("/api/screen/countdown/reset", nil)
	wantStatus(t, "reset", resp, body, http.StatusOK)
	if getCd()["status"] != "idle" {
		t.Fatalf("reset did not clear status")
	}

	// Target clock time (rolls to next day if needed).
	loc, _ := time.LoadLocation("Asia/Bangkok")
	tomorrow := time.Now().In(loc).Add(24 * time.Hour).Format("2006-01-02")
	resp, body = post("/api/screen/countdown/set", map[string]any{"kind": "target", "time": "19:30", "date": tomorrow, "tz": "Asia/Bangkok"})
	wantStatus(t, "set target", resp, body, http.StatusOK)
	cd = getCd()
	if cd["status"] != "running" || cd["kind"] != "target" {
		t.Fatalf("after set target: %v", cd)
	}
	if cd["endsAtMs"].(float64) <= float64(time.Now().UnixMilli()) {
		t.Fatalf("target endsAt is not in the future: %v", cd["endsAtMs"])
	}

	// Error codes.
	resp, body = post("/api/screen/countdown/set", map[string]any{"kind": "target", "time": "25:99"})
	wantErrorCode(t, "invalid target", resp, body, http.StatusBadRequest, "INVALID_TIME")
	resp, body = post("/api/screen/countdown/set", map[string]any{"kind": "duration", "durationMs": int64(100 * 3600 * 1000)})
	wantStatus(t, "duration clamps to 99:59:59", resp, body, http.StatusOK)
	if cd = getCd(); cd["durationMs"].(float64) > 359999000 {
		t.Fatalf("duration not clamped: %v", cd["durationMs"])
	}
	far := time.Now().In(loc).Add(100 * 24 * time.Hour).Format("2006-01-02")
	resp, body = post("/api/screen/countdown/set", map[string]any{"kind": "target", "time": "19:30", "date": far, "tz": "Asia/Bangkok"})
	wantErrorCode(t, "target too far", resp, body, http.StatusUnprocessableEntity, "TIME_OUT_OF_RANGE")
}

func TestScreenContentPresetsAndLimits(t *testing.T) {
	env := newTestEnv(t, "", 0)
	base := env.ts.URL

	// PUT content merges per mode, including turning booleans off.
	resp, body := doJSON(t, http.MethodPut, base+"/api/screen/content", "", map[string]any{
		"content": map[string]any{
			"starting": map[string]any{
				"headline": "စတင်တော့မည်", "subText": "START", "liveInLabel": "စတင်ရန်",
				"countdownStyle": "digits-ring", "showTicker": false, "showUpNext": false,
				"onZeroText": "LIVE!", "onZeroHoldSec": 4, "onZeroAfter": "fadeOut", "onZeroSound": "chime",
			},
		},
	})
	wantStatus(t, "PUT content", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
	wantStatus(t, "GET", resp, body, http.StatusOK)
	m := decodeMap(t, body)
	content := m["content"].(map[string]any)["starting"].(map[string]any)
	if content["headline"] != "စတင်တော့မည်" || content["showTicker"] != false || content["showUpNext"] != false {
		t.Fatalf("content not saved: %v", content)
	}
	if content["onZeroAfter"] != "fadeOut" || content["onZeroSound"] != "chime" {
		t.Fatalf("on-zero fields not saved: %v", content)
	}
	// Bad enum values are rejected.
	resp, body = doJSON(t, http.MethodPut, base+"/api/screen/content", "", map[string]any{
		"content": map[string]any{"starting": map[string]any{"countdownStyle": "bogus"}},
	})
	wantStatus(t, "bad countdown style", resp, body, http.StatusBadRequest)

	// Unknown background media id -> MEDIA_NOT_FOUND.
	resp, body = doJSON(t, http.MethodPut, base+"/api/screen/content", "", map[string]any{
		"content":    map[string]any{},
		"background": map[string]any{"kind": "image", "mediaId": "does-not-exist", "overlay": 20},
	})
	wantErrorCode(t, "unknown bg media", resp, body, http.StatusNotFound, "MEDIA_NOT_FOUND")

	// Presets: create, start (switches mode), delete.
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/presets", "", map[string]any{
		"name": "Break 3 min", "kind": "duration", "durationMs": 180000, "mode": "break", "label": "BACK IN",
	})
	wantStatus(t, "create preset", resp, body, http.StatusCreated)
	preset := decodeMap(t, body)["preset"].(map[string]any)
	id := preset["id"].(string)
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/presets/"+id+"/start", "", nil)
	wantStatus(t, "start preset", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
	m = decodeMap(t, body)
	if m["mode"] != "break" {
		t.Fatalf("preset start did not switch mode: %v", m["mode"])
	}
	cd := m["state"].(map[string]any)["countdown"].(map[string]any)
	if cd["status"] != "running" || cd["durationMs"] != float64(180000) || cd["label"] != "BACK IN" {
		t.Fatalf("preset countdown = %v", cd)
	}
	resp, body = doJSON(t, http.MethodDelete, base+"/api/screen/presets/"+id, "", nil)
	wantStatus(t, "delete preset", resp, body, http.StatusOK)

	// Schedule limit 6.
	for i := 0; i < 6; i++ {
		resp, body = doJSON(t, http.MethodPost, base+"/api/screen/schedule", "", map[string]any{
			"time": "19:0" + string(rune('0'+i)), "teamA": "Team A", "teamB": "Team B", "stage": "Group", "status": "upcoming",
		})
		wantStatus(t, "add schedule", resp, body, http.StatusCreated)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/schedule", "", map[string]any{"teamA": "X", "teamB": "Y"})
	wantErrorCode(t, "7th schedule item", resp, body, http.StatusConflict, "TOO_MANY_ITEMS")
	// CSV replace keeps the limit enforced.
	var rows []string
	for i := 0; i < 7; i++ {
		rows = append(rows, "20:0"+string(rune('0'+i))+",A,B,Stage,upcoming")
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/schedule/csv", "", map[string]any{"csv": strings.Join(rows, "\n"), "replace": true})
	wantErrorCode(t, "CSV over limit", resp, body, http.StatusConflict, "TOO_MANY_ITEMS")

	// Socials limit 5.
	for i := 0; i < 5; i++ {
		resp, body = doJSON(t, http.MethodPost, base+"/api/screen/socials", "", map[string]any{"icon": "facebook", "handle": "@team" + string(rune('0'+i))})
		wantStatus(t, "add social", resp, body, http.StatusCreated)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/socials", "", map[string]any{"icon": "x", "handle": "@extra"})
	wantErrorCode(t, "6th social", resp, body, http.StatusConflict, "TOO_MANY_ITEMS")

	// Ticker: append, reject overlong message, replace list, delete by index.
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/ticker", "", map[string]any{"text": "Welcome!"})
	wantStatus(t, "add ticker", resp, body, http.StatusCreated)
	resp, body = doJSON(t, http.MethodPost, base+"/api/screen/ticker", "", map[string]any{"text": strings.Repeat("x", 181)})
	wantErrorCode(t, "overlong ticker", resp, body, http.StatusConflict, "TOO_MANY_ITEMS")
	resp, body = doJSON(t, http.MethodPut, base+"/api/screen/ticker", "", map[string]any{"messages": []string{"one", "two"}})
	wantStatus(t, "replace ticker", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodDelete, base+"/api/screen/ticker/0", "", nil)
	wantStatus(t, "delete ticker", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodGet, base+"/api/screen/ticker", "", nil)
	wantStatus(t, "get ticker", resp, body, http.StatusOK)
	tk := decodeMap(t, body)["ticker"].([]any)
	if len(tk) != 1 || tk[0] != "two" {
		t.Fatalf("ticker after delete = %v", tk)
	}
}

func TestScreenSSEAndLockedPages(t *testing.T) {
	env := newTestEnv(t, "", 0)
	base := env.ts.URL

	respSSE, r := openEvents(t, base+"/api/events", 0)
	defer respSSE.Body.Close()
	// Trigger a screen update, then read until the screen event arrives.
	resp, body := doJSON(t, http.MethodPost, base+"/api/screen/mode", "", map[string]any{"mode": "ending"})
	wantStatus(t, "set mode ending", resp, body, http.StatusOK)
	ev := readEvent(t, r, "screen")
	m := decodeMap(t, []byte(ev.data))
	if m["mode"] != "ending" {
		t.Fatalf("screen SSE mode = %v", m["mode"])
	}
	if m["state"] == nil || m["serverNowMs"] == nil {
		t.Fatalf("screen SSE payload incomplete")
	}

	// Screen page routes: live and locked modes, all 200 and referencing the renderer.
	for _, path := range []string{"/screen", "/screen.html", "/screen/starting", "/screen/break", "/screen/next", "/screen/ending", "/screen?mode=break&lock=1"} {
		resp, body = doReq(t, http.MethodGet, base+path, "", "", nil)
		wantStatus(t, "GET "+path, resp, body, http.StatusOK)
		page := string(body)
		if !strings.Contains(page, "/static/screen.js") || !strings.Contains(page, "/static/store.js") {
			t.Errorf("%s does not load store.js + screen.js", path)
		}
		for _, id := range []string{"screenRoot", "last10", "postZero", "wipeA", "wipeB", "scrMain", "tickerTrack"} {
			if !strings.Contains(page, `id="`+id+`"`) {
				t.Errorf("%s missing #%s", path, id)
			}
		}
	}
	// Unknown mode falls through to the live /screen page.
	resp, body = doReq(t, http.MethodGet, base+"/screen/bogus", "", "", nil)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /screen/bogus = %d", resp.StatusCode)
	}
}

func TestScreenMusicUploadSavedAndResolvedInPayload(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	mp3 := append([]byte("ID3"), bytes.Repeat([]byte{0}, 64)...)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "theme.mp3")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(mp3)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, base+"/api/screen/media?kind=music", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload music: %v", err)
	}
	var rb bytes.Buffer
	_, _ = rb.ReadFrom(resp.Body)
	resp.Body.Close()
	wantStatus(t, "upload music", resp, rb.Bytes(), http.StatusCreated)
	up := decodeMap(t, rb.Bytes())
	mediaURL, _ := up["url"].(string)
	if !strings.HasPrefix(mediaURL, "/screen-media/") || !strings.HasSuffix(mediaURL, ".mp3") {
		t.Fatalf("uploaded music url = %q", mediaURL)
	}

	// The uploaded file is served publicly with the audio type.
	resp, blob := doReq(t, http.MethodGet, base+mediaURL, "", "", nil)
	wantStatus(t, "GET uploaded music", resp, blob, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "audio/mpeg") {
		t.Fatalf("music content type = %q", ct)
	}

	// Saving music settings keeps the uploaded URL and exposes it in the
	// public /api/screen payload the /screen page plays from.
	resp, bodyBytes := doJSON(t, http.MethodPut, base+"/api/screen/content", "", map[string]any{
		"content": map[string]any{},
		"music": map[string]any{
			"enabled": true, "mediaId": mediaURL, "volume": 55, "loop": true, "fadeInSec": 1, "fadeOutSec": 2,
		},
	})
	wantStatus(t, "save music", resp, bodyBytes, http.StatusOK)
	resp, bodyBytes = doJSON(t, http.MethodGet, base+"/api/screen", "", nil)
	wantStatus(t, "get screen", resp, bodyBytes, http.StatusOK)
	m := decodeMap(t, bodyBytes)
	if m["musicUrl"] != mediaURL {
		t.Fatalf("payload musicUrl = %v, want %s", m["musicUrl"], mediaURL)
	}
	st := m["state"].(map[string]any)
	mu := st["music"].(map[string]any)
	if mu["enabled"] != true || mu["mediaId"] != mediaURL || mu["volume"] != float64(55) {
		t.Fatalf("saved music = %v", mu)
	}
}

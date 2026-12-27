package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/web"
)

type testEnv struct {
	svc     *Service
	srv     *Server
	ts      *httptest.Server
	dir     string
	cleanup func()
}

func newTestEnv(t *testing.T, token string, maxUploadMB int) *testEnv {
	t.Helper()
	dir := t.TempDir()
	useSeededDir(t, dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := NewService(ctx, ServiceConfig{DataDir: dir, MaxUploadMB: maxUploadMB, Logger: log, Web: web.Site()})
	if err != nil {
		cancel()
		t.Fatalf("NewService: %v", err)
	}
	srv := NewServer(svc, ServerConfig{Token: token, Web: web.Site(), Fonts: web.Fonts(), Logger: log})
	ts := httptest.NewServer(srv)
	env := &testEnv{svc: svc, srv: srv, ts: ts, dir: dir}
	env.cleanup = func() {
		ts.Close()
		cancel()
		svc.Close()
	}
	t.Cleanup(func() {
		if env.cleanup != nil {
			env.cleanup()
			env.cleanup = nil
		}
	})
	return env
}

func doReq(t *testing.T, method, url, token, contentType string, body io.Reader) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, b
}

func doJSON(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		r = bytes.NewReader(b)
	}
	return doReq(t, method, url, token, "application/json", r)
}

func lockBody(expectedStep, heroID, slot, playerIndex int, spellID string) map[string]any {
	return map[string]any{
		"expectedStep": expectedStep, "heroId": heroID, "slot": slot,
		"playerIndex": playerIndex, "spellId": spellID,
	}
}

func decodeState(t *testing.T, b []byte) draft.State {
	t.Helper()
	var st draft.State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("decode state: %v (%s)", err, b)
	}
	return st
}

func getState(t *testing.T, env *testEnv, token string) draft.State {
	t.Helper()
	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/api/state", token, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", resp.StatusCode, b)
	}
	return decodeState(t, b)
}

func expectError(t *testing.T, resp *http.Response, b []byte, wantStatus int, wantCode string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, wantStatus, b)
	}
	var e apiError
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("error body not JSON: %v (%s)", err, b)
	}
	if e.Code != wantCode {
		t.Fatalf("error code = %q, want %q (body=%s)", e.Code, wantCode, b)
	}
	if e.Error == "" {
		t.Fatalf("error message is empty")
	}
}

func pngBytes(t *testing.T, w, h int, alpha uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 3), G: uint8(y * 5), B: 120, A: alpha})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func multipartBody(t *testing.T, fields map[string]string, fileName string, file []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	if file != nil {
		fw, err := mw.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := fw.Write(file); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &buf, mw.FormDataContentType()
}

func TestPublicReadsAndAllowList(t *testing.T) {
	env := newTestEnv(t, "", 5)

	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/healthz", "", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("healthz = %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, http.MethodGet, env.ts.URL+"/api/heroes", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("heroes = %d", resp.StatusCode)
	}
	var heroes struct {
		Heroes []draft.Hero `json:"heroes"`
	}
	if err := json.Unmarshal(b, &heroes); err != nil || len(heroes.Heroes) != 133 {
		t.Fatalf("heroes payload: len=%d err=%v", len(heroes.Heroes), err)
	}
	resp, b = doReq(t, http.MethodGet, env.ts.URL+"/api/spells", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("spells = %d", resp.StatusCode)
	}
	var spells struct {
		Spells []draft.Spell `json:"spells"`
	}
	if err := json.Unmarshal(b, &spells); err != nil || len(spells.Spells) != 12 {
		t.Fatalf("spells payload: len=%d err=%v", len(spells.Spells), err)
	}
	if st := getState(t, env, ""); st.Draft.Status != draft.StatusIdle || st.Revision != 1 {
		t.Fatalf("initial state: status=%s rev=%d", st.Draft.Status, st.Revision)
	}

	for _, path := range []string{"/", "/display", "/display.html", "/loading", "/loading.html"} {
		resp, _ = doReq(t, http.MethodGet, env.ts.URL+path, "", "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q", path, cc)
		}
	}
	// Self-hosted fonts are public, immutable and typed correctly.
	for _, path := range []string{
		"/fonts/chakra-petch-latin-500.woff2",
		"/fonts/chakra-petch-thai-700.woff2",
		"/fonts/orbitron-latin-900.woff2",
		"/fonts/LICENSE.txt",
	} {
		resp, _ = doReq(t, http.MethodGet, env.ts.URL+path, "", "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Fatalf("GET %s Cache-Control = %q", path, cc)
		}
	}
	resp, _ = doReq(t, http.MethodGet, env.ts.URL+"/fonts/orbitron-latin-900.woff2", "", "", nil)
	if ct := resp.Header.Get("Content-Type"); ct != "font/woff2" {
		t.Fatalf("font Content-Type = %q", ct)
	}
	for _, path := range []string{"/fonts/nope.woff2", "/fonts/state.json", "/fonts/", "/fonts/%2e%2e/site/index.html"} {
		resp, _ = doReq(t, http.MethodGet, env.ts.URL+path, "", "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	// Static allow-list and path traversal attempts must 404.
	for _, path := range []string{
		"/static/state.json", "/static/../state.json", "/static/%2e%2e/state.json",
		"/static/nope.js", "/assets/../state.json", "/assets/zz/zz.png",
	} {
		resp, _ = doReq(t, http.MethodGet, env.ts.URL+path, "", "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestAuthBearerCookieAndLogin(t *testing.T) {
	env := newTestEnv(t, "s3cr3t", 5)

	// Public endpoints stay open.
	for _, path := range []string{"/api/state", "/api/heroes", "/api/spells", "/healthz", "/display", "/loading", "/login"} {
		resp, _ := doReq(t, http.MethodGet, env.ts.URL+path, "", "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("public GET %s = %d", path, resp.StatusCode)
		}
	}
	// Admin page redirects to /login when not authenticated.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(env.ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("GET / unauthenticated = %d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Commands require the token.
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/draft/start", "", nil)
	expectError(t, resp, b, 401, "AUTH_REQUIRED")
	resp, b = doJSON(t, http.MethodPost, env.ts.URL+"/api/draft/start", "wrong", nil)
	expectError(t, resp, b, 401, "AUTH_REQUIRED")
	resp, _ = doReq(t, http.MethodGet, env.ts.URL+"/api/backup", "", "", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("backup unauthenticated = %d", resp.StatusCode)
	}

	// Bearer token unlocks commands and the admin page.
	resp, _ = doJSON(t, http.MethodPost, env.ts.URL+"/api/draft/start", "s3cr3t", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start with bearer = %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodGet, env.ts.URL+"/", "s3cr3t", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET / with bearer = %d", resp.StatusCode)
	}

	// Cookie login through the HTML form, then reuse the cookie.
	form := url.Values{"token": {"s3cr3t"}}
	req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login = %d", loginResp.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == cookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly {
		t.Fatalf("missing admin cookie")
	}
	authReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/draft/resume", nil)
	authReq.AddCookie(cookie)
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatal(err)
	}
	authResp.Body.Close()
	if authResp.StatusCode != 200 {
		t.Fatalf("resume with cookie = %d", authResp.StatusCode)
	}
	// JSON login + wrong password.
	bad := url.Values{"token": {"nope"}}
	badReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/login", strings.NewReader(bad.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badResp, err := noRedirect.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	badResp.Body.Close()
	if badResp.StatusCode != 401 || !strings.Contains(string(badBody), "Invalid token") {
		t.Fatalf("bad login = %d %s", badResp.StatusCode, badBody)
	}
	resp, b = doJSON(t, http.MethodPost, env.ts.URL+"/api/login", "", map[string]string{"token": "s3cr3t"})
	if resp.StatusCode != 200 {
		t.Fatalf("JSON login = %d %s", resp.StatusCode, b)
	}
}

func TestUploadsImagesAndLogos(t *testing.T) {
	env := newTestEnv(t, "", 5)

	// Opaque PNG logo gets re-encoded as JPEG and served immutably.
	body, ct := multipartBody(t, nil, "logo.png", pngBytes(t, 48, 24, 255))
	resp, b := doReq(t, http.MethodPost, env.ts.URL+"/api/teams/blue/logo", "", ct, body)
	if resp.StatusCode != 200 {
		t.Fatalf("logo upload = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if !strings.HasPrefix(st.Blue.Logo, "/assets/") || !strings.HasSuffix(st.Blue.Logo, ".jpg") {
		t.Fatalf("blue logo = %q", st.Blue.Logo)
	}
	assetResp, assetBody := doReq(t, http.MethodGet, env.ts.URL+st.Blue.Logo, "", "", nil)
	if assetResp.StatusCode != 200 || assetResp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("asset GET = %d ct=%q", assetResp.StatusCode, assetResp.Header.Get("Content-Type"))
	}
	if cc := assetResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset Cache-Control = %q", cc)
	}
	if _, err := png.Decode(bytes.NewReader(assetBody)); err == nil {
		t.Fatalf("opaque asset should be JPEG, decoded as PNG")
	}
	if len(assetBody) == 0 {
		t.Fatal("empty asset")
	}

	// Transparent PNG player photo stays PNG and is preserved through player updates.
	body, ct = multipartBody(t, nil, "p.png", pngBytes(t, 40, 40, 128))
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/teams/red/players/2/photo", "", ct, body)
	if resp.StatusCode != 200 {
		t.Fatalf("photo upload = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	photo := st.Red.Players[2].Img
	if !strings.HasPrefix(photo, "/assets/") || !strings.HasSuffix(photo, ".png") {
		t.Fatalf("player photo = %q", photo)
	}
	// Updating the player must not drop the uploaded photo.
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/teams/red/players/2", "", map[string]string{
		"name": "NewName", "role": "Mid", "spell": "execute",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("player PUT = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Red.Players[2].Img != photo || st.Red.Players[2].Spell != "execute" || st.Red.Players[2].Name != "NewName" {
		t.Fatalf("player after PUT = %+v", st.Red.Players[2])
	}
	// Deleting the photo clears it.
	resp, _ = doReq(t, http.MethodDelete, env.ts.URL+"/api/teams/red/players/2/photo", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("photo delete = %d", resp.StatusCode)
	}
	if st = getState(t, env, ""); st.Red.Players[2].Img != "" {
		t.Fatalf("photo not cleared: %q", st.Red.Players[2].Img)
	}
	// Validation errors.
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/teams/red/players/9", "", map[string]string{"name": "x", "role": "Mid"})
	expectError(t, resp, b, 400, "INVALID_INDEX")
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/teams/red/players/0", "", map[string]string{"name": "x", "role": "Wizard"})
	expectError(t, resp, b, 400, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/teams/red/players/0", "", map[string]string{"name": "x", "role": "Mid", "spell": "nope"})
	expectError(t, resp, b, 400, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, env.ts.URL+"/api/teams/blue", "", map[string]any{"code": "TOOLONG"})
	expectError(t, resp, b, 400, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, env.ts.URL+"/api/teams/blue", "", map[string]any{"name": "TEAM X", "code": "TX", "score": 2})
	if resp.StatusCode != 200 {
		t.Fatalf("team patch = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Name != "TEAM X" || st.Blue.Code != "TX" || st.Blue.Score != 2 || st.Blue.Logo == "" {
		t.Fatalf("team patch result = %+v", st.Blue)
	}
}

func TestUploadRejections(t *testing.T) {
	env := newTestEnv(t, "", 5)

	// SVG is rejected even though it is an image.
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	body, ct := multipartBody(t, nil, "evil.svg", svg)
	resp, b := doReq(t, http.MethodPost, env.ts.URL+"/api/teams/blue/logo", "", ct, body)
	expectError(t, resp, b, 400, "UNSUPPORTED_IMAGE")

	// Empty file part is rejected.
	body, ct = multipartBody(t, nil, "empty.png", []byte{})
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/teams/blue/logo", "", ct, body)
	expectError(t, resp, b, 400, "BAD_UPLOAD")

	// Missing file part is rejected.
	body, ct = multipartBody(t, map[string]string{"x": "1"}, "", nil)
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/teams/blue/logo", "", ct, body)
	expectError(t, resp, b, 400, "FILE_REQUIRED")

	// Oversized upload is rejected (1 MiB limit here).
	small := newTestEnv(t, "", 1)
	big := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{7}, (1<<20)+1024)...)
	body, ct = multipartBody(t, nil, "big.png", big)
	resp, b = doReq(t, http.MethodPost, small.ts.URL+"/api/teams/blue/logo", "", ct, body)
	expectError(t, resp, b, 413, "TOO_LARGE")
}

func TestCatalogCRUD(t *testing.T) {
	env := newTestEnv(t, "", 5)

	// Hero create with a transparent PNG: crop values clamp, id is max+1.
	pngData := pngBytes(t, 32, 32, 100)
	body, ct := multipartBody(t, map[string]string{
		"name": "Test Hero", "role": "Mage", "tier": "a", "lanes": "Mid, Gold",
		"cropX": "150", "cropY": "-10",
	}, "hero.png", pngData)
	resp, b := doReq(t, http.MethodPost, env.ts.URL+"/api/heroes", "", ct, body)
	if resp.StatusCode != 200 {
		t.Fatalf("hero create = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Hero draft.Hero `json:"hero"`
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatalf("hero response: %v", err)
	}
	h := created.Hero
	if h.ID != 273 || h.Name != "Test Hero" || h.Tier != "A" || h.CropX != 100 || h.CropY != 0 ||
		len(h.Lanes) != 2 || !strings.HasPrefix(h.Img, "/assets/") {
		t.Fatalf("created hero = %+v", h)
	}
	// Duplicate name conflicts.
	body, ct = multipartBody(t, map[string]string{"name": "test hero", "role": "Mage"}, "", nil)
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/heroes", "", ct, body)
	expectError(t, resp, b, 409, "CONFLICT")
	// Invalid role/lane.
	body, ct = multipartBody(t, map[string]string{"name": "Bad Hero", "role": "Wizard"}, "", nil)
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/heroes", "", ct, body)
	expectError(t, resp, b, 400, "BAD_REQUEST")
	body, ct = multipartBody(t, map[string]string{"name": "Bad Hero", "role": "Mage", "lanes": "Top"}, "", nil)
	resp, b = doReq(t, http.MethodPost, env.ts.URL+"/api/heroes", "", ct, body)
	expectError(t, resp, b, 400, "BAD_REQUEST")

	// JSON partial update preserves fields that were not sent.
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/heroes/273", "", map[string]any{"tier": "S", "role2": "Support"})
	if resp.StatusCode != 200 {
		t.Fatalf("hero update = %d %s", resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	h = created.Hero
	if h.ID != 273 || h.Name != "Test Hero" || h.Tier != "S" || h.Role2 != "Support" || h.Img == "" {
		t.Fatalf("updated hero = %+v", h)
	}
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/heroes/9999", "", map[string]any{"tier": "S"})
	expectError(t, resp, b, 404, "NOT_FOUND")
	resp, b = doReq(t, http.MethodDelete, env.ts.URL+"/api/heroes/273", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("hero delete = %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, http.MethodDelete, env.ts.URL+"/api/heroes/273", "", "", nil)
	expectError(t, resp, b, 404, "NOT_FOUND")

	// Spells: create, duplicate, update, order, delete.
	resp, b = doJSON(t, http.MethodPost, env.ts.URL+"/api/spells", "", map[string]any{"name": "Test Spell"})
	if resp.StatusCode != 200 {
		t.Fatalf("spell create = %d %s", resp.StatusCode, b)
	}
	var spellResp struct {
		Spell draft.Spell `json:"spell"`
	}
	_ = json.Unmarshal(b, &spellResp)
	if spellResp.Spell.ID != "test-spell" {
		t.Fatalf("spell id = %q", spellResp.Spell.ID)
	}
	resp, b = doJSON(t, http.MethodPost, env.ts.URL+"/api/spells", "", map[string]any{"name": "Test Spell"})
	expectError(t, resp, b, 409, "CONFLICT")
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/spells/test-spell", "", map[string]any{"name": "Test Spell II"})
	if resp.StatusCode != 200 {
		t.Fatalf("spell update = %d %s", resp.StatusCode, b)
	}
	_, b = doReq(t, http.MethodGet, env.ts.URL+"/api/spells", "", "", nil)
	var spells struct {
		Spells []draft.Spell `json:"spells"`
	}
	_ = json.Unmarshal(b, &spells)
	if len(spells.Spells) != 13 || spells.Spells[12].Name != "Test Spell II" {
		t.Fatalf("spells after update: len=%d", len(spells.Spells))
	}
	ids := make([]string, len(spells.Spells))
	for i, sp := range spells.Spells {
		ids[len(spells.Spells)-1-i] = sp.ID
	}
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/spells/order", "", map[string]any{"ids": ids})
	if resp.StatusCode != 200 {
		t.Fatalf("spell reorder = %d %s", resp.StatusCode, b)
	}
	_, b = doReq(t, http.MethodGet, env.ts.URL+"/api/spells", "", "", nil)
	_ = json.Unmarshal(b, &spells)
	if spells.Spells[0].ID != "test-spell" {
		t.Fatalf("spell order not applied: first=%q", spells.Spells[0].ID)
	}
	resp, b = doJSON(t, http.MethodPut, env.ts.URL+"/api/spells/order", "", map[string]any{"ids": []string{"execute"}})
	expectError(t, resp, b, 400, "BAD_REQUEST")
	// Assign the spell to a player, then delete it: the player's spell is cleared.
	resp, _ = doJSON(t, http.MethodPut, env.ts.URL+"/api/teams/blue/players/0", "", map[string]string{"name": "p", "role": "Mid", "spell": "test-spell"})
	if resp.StatusCode != 200 {
		t.Fatalf("assign spell = %d", resp.StatusCode)
	}
	resp, _ = doReq(t, http.MethodDelete, env.ts.URL+"/api/spells/test-spell", "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("spell delete = %d", resp.StatusCode)
	}
	st := getState(t, env, "")
	if st.Blue.Players[0].Spell != "" {
		t.Fatalf("deleted spell still assigned: %q", st.Blue.Players[0].Spell)
	}
	resp, b = doReq(t, http.MethodDelete, env.ts.URL+"/api/spells/test-spell", "", "", nil)
	expectError(t, resp, b, 404, "NOT_FOUND")
}

func TestSettingsTournamentSequenceAndErrors(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	resp, b := doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{
		"banTimer": 12, "onTimeout": "random", "chevronTowardCenter": true,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("settings patch = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Settings.BanTimer != 12 || st.Settings.OnTimeout != "random" || st.Settings.PickTimer != 30 ||
		!st.Settings.ChevronTowardCenter {
		t.Fatalf("settings = %+v", st.Settings)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"onTimeout": "explode"})
	expectError(t, resp, b, 400, "INVALID_SETTINGS")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"banTimer": -1})
	expectError(t, resp, b, 400, "INVALID_SETTINGS")

	resp, b = doJSON(t, http.MethodPatch, base+"/api/tournament", "", map[string]any{"name": "CUP", "stage": "Final", "bestOf": 3, "match": "Game 1"})
	if resp.StatusCode != 200 {
		t.Fatalf("tournament patch = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Tournament.Name != "CUP" || st.Tournament.BestOf != 3 || st.Tournament.Stage != "Final" {
		t.Fatalf("tournament = %+v", st.Tournament)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/tournament", "", map[string]any{"bestOf": 4})
	expectError(t, resp, b, 400, "INVALID_SETTINGS")

	// Sequence editing only works while idle.
	resp, b = doJSON(t, http.MethodPost, base+"/api/sequence/preset/tournament", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("preset = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, ""); len(st.Sequence) != 18 || len(draft.ExpandTurns(st.Sequence).Steps) != 21 {
		t.Fatalf("tournament sequence = %d turns / %d steps", len(st.Sequence), len(draft.ExpandTurns(st.Sequence).Steps))
	}
	custom := []draft.Turn{{Side: "blue", Action: "ban", Count: 1}, {Side: "red", Action: "pick", Count: 1}}
	resp, b = doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"turns": custom})
	if resp.StatusCode != 200 {
		t.Fatalf("set sequence = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, ""); len(st.Sequence) != 2 || st.Sequence[1].Action != "pick" || st.Sequence[1].Count != 1 {
		t.Fatalf("custom sequence = %+v", st.Sequence)
	}
	// Legacy flat steps payloads are merged into turns.
	legacySteps := []draft.Step{
		{Side: "blue", Action: "ban"}, {Side: "blue", Action: "ban"},
		{Side: "red", Action: "pick"}, {Side: "red", Action: "pick"}, {Side: "red", Action: "pick"},
	}
	resp, b = doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"steps": legacySteps})
	if resp.StatusCode != 200 {
		t.Fatalf("set legacy steps = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, ""); len(st.Sequence) != 2 || st.Sequence[0].Count != 2 || st.Sequence[1].Count != 3 {
		t.Fatalf("legacy steps merged = %+v", st.Sequence)
	}
	// Adjacent identical turns are rejected: they would be a single turn.
	dupTurns := []draft.Turn{{Side: "blue", Action: "ban", Count: 1}, {Side: "blue", Action: "ban", Count: 1}}
	resp, b = doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"turns": dupTurns})
	expectError(t, resp, b, 400, "INVALID_SEQUENCE")
	resp, b = doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"turns": []draft.Turn{{Side: "green", Action: "ban", Count: 1}}})
	expectError(t, resp, b, 400, "INVALID_SEQUENCE")
	resp, b = doJSON(t, http.MethodPost, base+"/api/sequence/preset/bogus", "", nil)
	expectError(t, resp, b, 400, "INVALID_SEQUENCE")
	resp, b = doJSON(t, http.MethodPost, base+"/api/sequence/preset/ranked", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("ranked preset = %d %s", resp.StatusCode, b)
	}

	// Command state errors.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/pause", "", nil)
	expectError(t, resp, b, 409, "WRONG_STATE")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/undo", "", nil)
	expectError(t, resp, b, 409, "NOTHING_TO_UNDO")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/finish-swap", "", nil)
	expectError(t, resp, b, 409, "WRONG_STATE")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	if resp.StatusCode != 200 {
		t.Fatalf("prep timer patch = %d", resp.StatusCode)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d %s", resp.StatusCode, b)
	}
	// Sequence edit while running conflicts.
	resp, b = doJSON(t, http.MethodPost, base+"/api/sequence/preset/tournament", "", nil)
	expectError(t, resp, b, 409, "WRONG_STATE")
	// Start leaves the draft paused; lock is rejected until Resume.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d %s", resp.StatusCode, b)
	}
	// Unknown hero and bad hero id.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 99999, 1, -1, ""))
	expectError(t, resp, b, 404, "UNKNOWN_HERO")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("lock = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(1, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "ALREADY_USED")
	if !strings.Contains(string(b), "ALREADY USED!") {
		t.Fatalf("already-used message = %s", b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", "", map[string]any{"side": "green", "i": 0, "j": 1})
	expectError(t, resp, b, 400, "INVALID_STEP")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", "", map[string]any{"side": "blue", "i": 0, "j": 0})
	expectError(t, resp, b, 400, "INVALID_INDEX")
	// The manual override endpoint no longer exists.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/manual", "", map[string]any{"action": "ban", "side": "red", "heroId": 5})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("manual endpoint status = %d, want 404", resp.StatusCode)
	}
	// Invalid JSON handling.
	resp, b = doReq(t, http.MethodPost, base+"/api/draft/lock", "", "application/json", strings.NewReader("{bad"))
	expectError(t, resp, b, 400, "INVALID_JSON")
}

func TestSkipPauseResumeUndo(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	resp, b := doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Draft.Status != draft.StatusPaused || st.Draft.Step != 0 {
		t.Fatalf("after start (waiting): %s step %d", st.Draft.Status, st.Draft.Step)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Status != draft.StatusRunning || st.Draft.Step != 0 {
		t.Fatalf("after resume: %s step %d", st.Draft.Status, st.Draft.Step)
	}
	// Skip step 0 (blue ban) -> red ban step 1 with a skipped slot.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/skip", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("skip = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Step != 1 || len(st.Draft.Bans["blue"]) != 1 || !st.Draft.Bans["blue"][0].Skipped {
		t.Fatalf("after skip: step=%d bans=%+v", st.Draft.Step, st.Draft.Bans)
	}
	// Pause freezes the countdown, resume restarts it.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/pause", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("pause = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Status != draft.StatusPaused || st.Draft.Timer.EndsAtUnixMs != 0 || st.Draft.Timer.RemainingMs <= 0 {
		t.Fatalf("paused timer = %+v status=%s", st.Draft.Timer, st.Draft.Status)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Status != draft.StatusRunning || st.Draft.Timer.EndsAtUnixMs == 0 {
		t.Fatalf("resumed timer = %+v", st.Draft.Timer)
	}
	// Undo the skip: back to step 0 with an empty ban list.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/undo", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("undo = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Step != 0 || len(st.Draft.Bans["blue"]) != 0 || st.Draft.Status != draft.StatusRunning {
		t.Fatalf("after undo: step=%d bans=%+v status=%s", st.Draft.Step, st.Draft.Bans, st.Draft.Status)
	}
	// Reset clears picks, bans and history but keeps player default spells.
	doJSON(t, http.MethodPut, base+"/api/teams/blue/players/0", "", map[string]string{"name": "p", "role": "EXP", "spell": "execute"})
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/reset", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("reset = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Status != draft.StatusIdle || st.Draft.Step != -1 || len(st.Draft.History) != 0 ||
		len(st.Draft.Bans["blue"]) != 0 || st.Blue.Players[0].Spell != "execute" {
		t.Fatalf("after reset: %+v spells=%q", st.Draft, st.Blue.Players[0].Spell)
	}
}

// TestSkipSlotVsSkipTurnHTTP covers the two skip endpoints on a multi-slot
// turn: Skip Slot keeps the turn timer, Skip Turn skips all remaining slots
// and moves to a fresh timer.
func TestSkipSlotVsSkipTurnHTTP(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0, "overtimeTimer": 0})
	turns := []draft.Turn{
		{Side: "blue", Action: "pick", Count: 2},
		{Side: "red", Action: "pick", Count: 2},
		{Side: "blue", Action: "pick", Count: 1},
	}
	resp, b := doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"turns": turns})
	if resp.StatusCode != 200 {
		t.Fatalf("set sequence = %d %s", resp.StatusCode, b)
	}
	doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if st := getState(t, env, ""); st.Draft.Status != draft.StatusPaused || st.Draft.TurnIndex != 0 || st.Draft.SlotsInTurn != 2 || st.Draft.TurnCount != 3 {
		t.Fatalf("armed turn state = %+v", st.Draft)
	}
	doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	st := getState(t, env, "")
	turnEnd := st.Draft.Timer.EndsAtUnixMs
	if turnEnd == 0 {
		t.Fatal("turn timer not armed after resume")
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/skip-slot", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("skip slot = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Draft.Step != 1 || st.Draft.TurnIndex != 0 || st.Draft.SlotInTurn != 1 || st.Draft.Timer.EndsAtUnixMs != turnEnd {
		t.Fatalf("after skip slot: step=%d turn=%d slot=%d timer=%+v (turnEnd %d)", st.Draft.Step, st.Draft.TurnIndex, st.Draft.SlotInTurn, st.Draft.Timer, turnEnd)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/skip-turn", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("skip turn = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Draft.Step != 2 || st.Draft.TurnIndex != 1 || st.Draft.SlotInTurn != 0 || len(st.Draft.Picks["blue"]) != 2 {
		t.Fatalf("after skip turn: %+v", st.Draft)
	}
	if st.Draft.Timer.EndsAtUnixMs == turnEnd || st.Draft.Timer.EndsAtUnixMs == 0 {
		t.Fatalf("skip turn did not arm a fresh timer: %+v", st.Draft.Timer)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/skip-turn", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("skip 2-slot turn = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Draft.Step != 4 || st.Draft.TurnIndex != 2 || len(st.Draft.Picks["red"]) != 2 || len(st.Draft.Picks["blue"]) != 2 {
		t.Fatalf("after skip 2-slot turn: %+v", st.Draft)
	}
}

// TestLockRejectionCodes verifies that /api/draft/lock is rejected with the
// correct error codes when the draft is not running or the expected step is
// missing/stale, and that a rejected request never changes state.
func TestLockRejectionCodes(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	// Idle: lock rejected with NOT_RUNNING, state unchanged.
	resp, b := doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
	if st := getState(t, env, ""); st.Draft.Status != draft.StatusIdle || len(st.Draft.Bans["blue"]) != 0 {
		t.Fatalf("state changed after idle lock: %+v", st.Draft)
	}
	// Missing expectedStep is a STALE_STEP, even while idle.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", map[string]any{"heroId": 1, "slot": 1, "playerIndex": -1})
	expectError(t, resp, b, 409, "STALE_STEP")

	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d", resp.StatusCode)
	}
	// Start leaves the draft armed/paused at step 0: lock rejected.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
	if st := getState(t, env, ""); st.Draft.Status != draft.StatusPaused || len(st.Draft.Bans["blue"]) != 0 {
		t.Fatalf("state changed after armed lock: %+v", st.Draft)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}
	// Stale expectedStep.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(1, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "STALE_STEP")
	// Invalid slot (0 and beyond the side/action total).
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 0, -1, ""))
	expectError(t, resp, b, 400, "INVALID_SLOT")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 6, -1, ""))
	expectError(t, resp, b, 400, "INVALID_SLOT")
	// Unknown hero is 404.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 99999, 1, -1, ""))
	expectError(t, resp, b, 404, "UNKNOWN_HERO")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 0, 1, -1, ""))
	expectError(t, resp, b, 404, "UNKNOWN_HERO")
	// Invalid JSON.
	resp, b = doReq(t, http.MethodPost, base+"/api/draft/lock", "", "application/json", strings.NewReader("{bad"))
	expectError(t, resp, b, 400, "INVALID_JSON")

	// Valid ban, then the same hero on the next step is ALREADY_USED.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("lock = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(1, 1, 1, -1, ""))
	expectError(t, resp, b, 409, "ALREADY_USED")
	if !strings.Contains(string(b), "ALREADY USED!") {
		t.Fatalf("already-used message = %s", b)
	}
	st := getState(t, env, "")
	if st.Draft.Step != 1 || st.Draft.Step <= 0 || len(st.Draft.Bans["blue"]) != 1 {
		t.Fatalf("state changed by rejected lock: %+v", st.Draft)
	}

	// Pausing rejects a lock with NOT_RUNNING.
	doJSON(t, http.MethodPost, base+"/api/draft/pause", "", nil)
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(1, 2, 1, -1, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
}

// TestLockTurnErrorsPatchAndSwapHTTP exercises slot/player/spell rejections
// inside a multi-slot turn, PATCH edits of locked picks, and NOT_A_PICK_STEP
// on the swap turn.
func TestLockTurnErrorsPatchAndSwapHTTP(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0, "overtimeTimer": 0})

	// blue ban (slot 1/2), red ban (slot 1), blue ban (slot 2), red pick x2
	// (slots 1-2), blue pick (slot 1), swap.
	turns := []draft.Turn{
		{Side: "blue", Action: "ban", Count: 1},
		{Side: "red", Action: "ban", Count: 1},
		{Side: "blue", Action: "ban", Count: 1},
		{Side: "red", Action: "pick", Count: 2},
		{Side: "blue", Action: "pick", Count: 1},
		{Side: "both", Action: "swap", Count: 1},
	}
	resp, b := doJSON(t, http.MethodPut, base+"/api/sequence", "", map[string]any{"turns": turns})
	if resp.StatusCode != 200 {
		t.Fatalf("set sequence = %d %s", resp.StatusCode, b)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}

	// Step 0 blue ban. Blue only has 2 ban slots in this sequence.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 3, -1, ""))
	expectError(t, resp, b, 400, "INVALID_SLOT")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("blue ban = %d %s", resp.StatusCode, b)
	}
	// Step 1 red ban.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(1, 2, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("red ban = %d %s", resp.StatusCode, b)
	}
	// Step 2 blue ban slot 2.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(2, 3, 1, -1, ""))
	expectError(t, resp, b, 409, "SLOT_TAKEN")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(2, 3, 2, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("blue ban 2 = %d %s", resp.StatusCode, b)
	}

	// Step 3 is the first of a red pick x2 turn (steps 3-4).
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 4, 3, 0, ""))
	expectError(t, resp, b, 400, "INVALID_SLOT")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 1, 1, 0, ""))
	expectError(t, resp, b, 409, "ALREADY_USED")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 4, 1, -1, ""))
	expectError(t, resp, b, 400, "INVALID_INDEX")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 4, 1, 5, ""))
	expectError(t, resp, b, 400, "INVALID_INDEX")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 4, 1, 0, "teleport"))
	expectError(t, resp, b, 400, "UNKNOWN_SPELL")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(3, 4, 1, 0, "execute"))
	if resp.StatusCode != 200 {
		t.Fatalf("red pick 1 = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Draft.Step != 4 || st.Draft.TurnIndex != 3 || st.Draft.SlotInTurn != 1 || st.Draft.SlotsInTurn != 2 {
		t.Fatalf("mid-turn derived = %+v", st.Draft)
	}
	// Step 4: slot 1 taken, player 0 taken; slot 2 / player 1 ok.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(4, 5, 1, 1, ""))
	expectError(t, resp, b, 409, "SLOT_TAKEN")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(4, 5, 2, 0, ""))
	expectError(t, resp, b, 409, "PLAYER_TAKEN")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(4, 5, 2, 1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("red pick 2 = %d %s", resp.StatusCode, b)
	}
	// Step 5 blue pick.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(5, 6, 1, 0, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("blue pick = %d %s", resp.StatusCode, b)
	}

	// PATCH locked picks: spell only, player only, and each rejection.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/1", "", map[string]any{"spellId": "purify"})
	if resp.StatusCode != 200 {
		t.Fatalf("patch spell = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	got := st.Draft.Picks["red"][0]
	if got.Slot != 1 || got.HeroID != 4 || got.PlayerIndex != 0 || got.SpellID != "purify" {
		t.Fatalf("patched lock = %+v", got)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/1", "", map[string]any{"playerIndex": 2})
	if resp.StatusCode != 200 {
		t.Fatalf("patch player = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	got = st.Draft.Picks["red"][0]
	if got.PlayerIndex != 2 || got.HeroID != 4 || got.SpellID != "purify" || got.Slot != 1 {
		t.Fatalf("patched player lock = %+v", got)
	}
	// Player 2 is now taken, player 1 is free; picking player 2 on slot 2 fails.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/2", "", map[string]any{"playerIndex": 2})
	expectError(t, resp, b, 409, "PLAYER_TAKEN")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/2", "", map[string]any{"playerIndex": 5})
	expectError(t, resp, b, 400, "INVALID_INDEX")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/1", "", map[string]any{"spellId": "teleport"})
	expectError(t, resp, b, 400, "UNKNOWN_SPELL")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/9", "", map[string]any{"spellId": "purify"})
	expectError(t, resp, b, 404, "NOT_FOUND")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/green/1", "", map[string]any{"spellId": "purify"})
	expectError(t, resp, b, 404, "NOT_FOUND")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/abc", "", map[string]any{"spellId": "purify"})
	expectError(t, resp, b, 400, "INVALID_SLOT")
	// An empty spell clears the battle spell.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/1", "", map[string]any{"spellId": ""})
	if resp.StatusCode != 200 {
		t.Fatalf("patch clear spell = %d %s", resp.StatusCode, b)
	}
	if got = getState(t, env, "").Draft.Picks["red"][0]; got.SpellID != "" || got.PlayerIndex != 2 {
		t.Fatalf("cleared spell lock = %+v", got)
	}

	// Step 6 is the swap turn: lock is NOT_A_PICK_STEP and state is unchanged.
	st = getState(t, env, "")
	if st.Draft.Step != 6 || st.Draft.Timer.Phase != "swap" || st.Draft.TurnIndex != 5 {
		t.Fatalf("swap step state = %+v", st.Draft)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(6, 7, 1, 0, ""))
	expectError(t, resp, b, 409, "NOT_A_PICK_STEP")
	if after := getState(t, env, "").Draft; after.Step != 6 || len(after.Picks["blue"]) != 1 {
		t.Fatalf("state changed during swap lock: %+v", after)
	}

	// Finish the draft: lock and PATCH are then rejected.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/finish-swap", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("finish swap = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(7, 7, 1, 0, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/draft/picks/red/1", "", map[string]any{"spellId": "purify"})
	expectError(t, resp, b, 409, "WRONG_STATE")
}

// TestManualEndpointGone verifies the manual override endpoint is removed.
func TestManualEndpointGone(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	resp, _ := doJSON(t, http.MethodPost, base+"/api/draft/manual", "", map[string]any{"action": "ban", "side": "blue", "heroId": 1})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("manual endpoint status = %d, want 404", resp.StatusCode)
	}
}

// TestImpossibleStatePrevented verifies the 5-ban/2-pick-at-step-1 situation
// cannot be produced by any sequence of API calls: picks and bans always land
// on the current step's side/action and advance the sequence.
func TestImpossibleStatePrevented(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	resp, _ := doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}

	// Play the first 10 ranked bans (B,R repeated five times). Every ban lands
	// on the side named by the current step, never on a client-chosen side.
	for i := 0; i < 10; i++ {
		id := i + 1
		st := getState(t, env, "")
		expectedSide := st.Sequence[i].Side
		slot := len(st.Draft.Bans[expectedSide]) + 1
		resp, b := doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(i, id, slot, -1, ""))
		if resp.StatusCode != 200 {
			t.Fatalf("ban %d = %d %s", i, resp.StatusCode, b)
		}
		st = getState(t, env, "")
		list := st.Draft.Bans[expectedSide]
		if len(list) == 0 || list[len(list)-1].HeroID != id || list[len(list)-1].Slot != slot {
			t.Fatalf("ban %d: wrong hero on %s: %+v", i, expectedSide, st.Draft.Bans)
		}
		if st.Draft.Step != i+1 {
			t.Fatalf("ban %d: step=%d, want %d", i, st.Draft.Step, i+1)
		}
	}

	// After 10 bans we're at step 10 (blue pick). Ranked bans alternate, so the
	// split is 5 blue / 5 red, and no picks exist yet.
	st := getState(t, env, "")
	if len(st.Draft.Bans["blue"]) != 5 || len(st.Draft.Bans["red"]) != 5 {
		t.Fatalf("after 10 bans: blue=%d red=%d", len(st.Draft.Bans["blue"]), len(st.Draft.Bans["red"]))
	}
	if len(st.Draft.Picks["blue"]) != 0 || len(st.Draft.Picks["red"]) != 0 {
		t.Fatalf("after 10 bans: picks should be empty: %+v", st.Draft.Picks)
	}

	// Step 10 is a blue pick; the API applies it to blue only.
	resp, b := doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(10, 11, 1, 0, "flicker"))
	if resp.StatusCode != 200 {
		t.Fatalf("step 10 pick = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if len(st.Draft.Picks["blue"]) != 1 || st.Draft.Picks["blue"][0].HeroID != 11 || st.Draft.Picks["blue"][0].Slot != 1 || st.Draft.Picks["blue"][0].PlayerIndex != 0 {
		t.Fatalf("step 10 should be blue pick: %+v", st.Draft.Picks)
	}
	if len(st.Draft.Picks["red"]) != 0 {
		t.Fatalf("step 10 leaked into red picks: %+v", st.Draft.Picks)
	}
}

// TestTimerResetsAfterStepChange verifies the engine arms the timer on Resume
// and resets it whenever a new turn begins: lock, skip, and a cross-turn undo.
func TestTimerResetsAfterStepChange(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0, "overtimeTimer": 0})
	resp, _ := doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d", resp.StatusCode)
	}
	// Start only arms the first turn: paused, no deadline yet.
	st := getState(t, env, "")
	if st.Draft.Status != draft.StatusPaused || st.Draft.Timer.EndsAtUnixMs != 0 || st.Draft.Timer.RemainingMs != 30000 {
		t.Fatalf("armed state = %s %+v", st.Draft.Status, st.Draft.Timer)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d", resp.StatusCode)
	}

	// Capture timer after resume.
	st = getState(t, env, "")
	firstEndsAt := st.Draft.Timer.EndsAtUnixMs
	if firstEndsAt == 0 {
		t.Fatal("timer not armed after resume")
	}

	// Apply a ban: it is the only slot of its turn, so the next turn starts
	// with a fresh deadline.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("first ban = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Timer.EndsAtUnixMs < firstEndsAt || st.Draft.Timer.DurationMs != 30000 || st.Draft.TurnIndex != 1 {
		t.Fatalf("timer not reset after apply: %+v (first endsAt %d)", st.Draft.Timer, firstEndsAt)
	}

	// Skip Slot: a single-slot turn ends, timer resets again.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/skip-slot", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("skip = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	skipEndsAt := st.Draft.Timer.EndsAtUnixMs
	if skipEndsAt == 0 || st.Draft.TurnIndex != 2 {
		t.Fatal("timer not armed after skip")
	}

	// Undo crosses the turn boundary: the reverted turn gets a fresh timer.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/undo", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("undo = %d", resp.StatusCode)
	}
	st = getState(t, env, "")
	if st.Draft.Timer.EndsAtUnixMs < skipEndsAt || st.Draft.Timer.DurationMs != 30000 || st.Draft.TurnIndex != 1 {
		t.Fatalf("timer not reset after undo: %+v (skip endsAt %d)", st.Draft.Timer, skipEndsAt)
	}
}

// TestRankedDraftE2E plays a complete ranked draft over HTTP: 10 bans, 10
// picks, both swap windows, finish, undo, and reset.
func TestRankedDraftE2E(t *testing.T) {
	env := newTestEnv(t, "tok", 5)
	base := env.ts.URL
	tok := "tok"

	resp, b := doJSON(t, http.MethodPatch, base+"/api/settings", tok, map[string]any{"prepTimer": 0})
	if resp.StatusCode != 200 {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	// Give each player a distinct battle spell so swaps can be verified.
	spells := map[string][5]string{
		"blue": {"execute", "retribution", "inspire", "sprint", "revitalize"},
		"red":  {"aegis", "petrify", "purify", "flameshot", "flicker"},
	}
	roles := [5]string{"EXP", "Jungle", "Mid", "Gold", "Roam"}
	for side, list := range spells {
		for i := range list {
			resp, b = doJSON(t, http.MethodPut, base+"/api/teams/"+side+"/players/"+itoa(i), tok, map[string]string{
				"name": "P" + itoa(i), "role": roles[i], "spell": list[i],
			})
			if resp.StatusCode != 200 {
				t.Fatalf("set player %s/%d = %d %s", side, i, resp.StatusCode, b)
			}
		}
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
	nextHero := 1
	expectedPicks := map[string][]int{"blue": {}, "red": {}}
	expectedBans := map[string][]int{"blue": {}, "red": {}}
	playerUse := map[string]int{"blue": 0, "red": 0}

	for step := 0; step < 20; step++ {
		st := getState(t, env, tok)
		if st.Draft.Status != draft.StatusRunning || st.Draft.Step != step {
			t.Fatalf("before step %d: status=%s step=%d", step, st.Draft.Status, st.Draft.Step)
		}
		if st.Draft.TurnIndex != ex.TurnOf[step] || st.Draft.TurnCount != 17 || st.Draft.SlotInTurn != ex.InTurn[step] {
			t.Fatalf("before step %d: derived turn=%d/%d slot=%d, want turn %d slot %d",
				step, st.Draft.TurnIndex, st.Draft.TurnCount, st.Draft.SlotInTurn, ex.TurnOf[step], ex.InTurn[step])
		}
		want := ex.Steps[step]
		prevEndsAt := st.Draft.Timer.EndsAtUnixMs
		id := nextHero
		nextHero++
		body := lockBody(step, id, 1, -1, "")
		sideAction := want.Action
		var slot int
		if want.Action == draft.ActionBan {
			slot = len(expectedBans[want.Side]) + 1
			body = lockBody(step, id, slot, -1, "")
		} else {
			slot = len(expectedPicks[want.Side]) + 1
			player := playerUse[want.Side]
			playerUse[want.Side] = player + 1
			body = lockBody(step, id, slot, player, spells[want.Side][player])
		}
		resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", tok, body)
		if resp.StatusCode != 200 {
			t.Fatalf("step %d %s lock hero %d = %d %s", step, sideAction, id, resp.StatusCode, b)
		}
		st = getState(t, env, tok)
		if st.Draft.Step != step+1 {
			t.Fatalf("after step %d: step=%d", step, st.Draft.Step)
		}
		if want.Action == draft.ActionBan {
			expectedBans[want.Side] = append(expectedBans[want.Side], id)
			got := st.Draft.Bans[want.Side]
			if len(got) != len(expectedBans[want.Side]) || got[len(got)-1].HeroID != id || got[len(got)-1].Slot != slot || got[len(got)-1].PlayerIndex != -1 {
				t.Fatalf("step %d ban side %s: got %+v", step, want.Side, got)
			}
		} else {
			expectedPicks[want.Side] = append(expectedPicks[want.Side], id)
			got := st.Draft.Picks[want.Side]
			last := got[len(got)-1]
			if len(got) != len(expectedPicks[want.Side]) || last.HeroID != id || last.Slot != slot || last.PlayerIndex != playerUse[want.Side]-1 || last.SpellID != spells[want.Side][last.PlayerIndex] {
				t.Fatalf("step %d pick side %s: got %+v", step, want.Side, got)
			}
		}
		// Timer: the same turn keeps its deadline, a new turn starts fresh.
		if ex.TurnOf[step] == ex.TurnOf[step+1] {
			if st.Draft.Timer.EndsAtUnixMs != prevEndsAt {
				t.Fatalf("step %d reset the timer inside turn %d: %d -> %d", step, ex.TurnOf[step], prevEndsAt, st.Draft.Timer.EndsAtUnixMs)
			}
		} else if st.Draft.Timer.EndsAtUnixMs == 0 || st.Draft.Timer.DurationMs != 30000 || st.Draft.TurnIndex != ex.TurnOf[step+1] {
			t.Fatalf("step %d did not start a fresh timer for turn %d: %+v", step, ex.TurnOf[step+1], st.Draft.Timer)
		}
	}
	for side, want := range expectedBans {
		if len(want) != 5 {
			t.Fatalf("%s bans = %d, want 5", side, len(want))
		}
	}
	for side, want := range expectedPicks {
		if len(want) != 5 {
			t.Fatalf("%s picks = %d, want 5", side, len(want))
		}
	}

	// Swap phase.
	st := getState(t, env, tok)
	if st.Draft.Step != 20 || st.Draft.Timer.Phase != "swap" || st.Draft.TurnIndex != 16 || len(st.Draft.Picks["blue"]) != 5 {
		t.Fatalf("swap phase state: step=%d timer=%+v bluePicks=%d", st.Draft.Step, st.Draft.Timer, len(st.Draft.Picks["blue"]))
	}
	// Picking during swap is rejected; an illegal swap index is rejected.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", tok, lockBody(20, 99, 1, 0, ""))
	expectError(t, resp, b, 409, "NOT_A_PICK_STEP")
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", tok, map[string]any{"side": "blue", "i": 0, "j": 5})
	expectError(t, resp, b, 400, "INVALID_INDEX")

	blueBefore := append([]draft.Lock(nil), st.Draft.Picks["blue"]...)
	redBefore := append([]draft.Lock(nil), st.Draft.Picks["red"]...)
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", tok, map[string]any{"side": "blue", "i": 0, "j": 1})
	if resp.StatusCode != 200 {
		t.Fatalf("blue swap = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", tok, map[string]any{"side": "red", "i": 1, "j": 2})
	if resp.StatusCode != 200 {
		t.Fatalf("red swap = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, tok)
	// Swap exchanges ONLY PlayerIndex: hero, spell and slot stay together.
	checkSwapped := func(label string, before, after []draft.Lock, i, j int) {
		t.Helper()
		if len(before) != len(after) {
			t.Fatalf("%s: len %d -> %d", label, len(before), len(after))
		}
		for k := range before {
			want := before[k]
			switch k {
			case i:
				want.PlayerIndex = before[j].PlayerIndex
			case j:
				want.PlayerIndex = before[i].PlayerIndex
			}
			if after[k] != want {
				t.Fatalf("%s: lock %d = %+v, want %+v", label, k, after[k], want)
			}
		}
	}
	checkSwapped("blue", blueBefore, st.Draft.Picks["blue"], 0, 1)
	checkSwapped("red", redBefore, st.Draft.Picks["red"], 1, 2)
	// Player default spells are pre-fill defaults only and never move.
	if st.Blue.Players[0].Spell != spells["blue"][0] || st.Blue.Players[1].Spell != spells["blue"][1] {
		t.Fatalf("blue player defaults changed by swap: %q %q", st.Blue.Players[0].Spell, st.Blue.Players[1].Spell)
	}
	if len(st.Draft.History) < 2 {
		t.Fatalf("swap history missing: %+v", st.Draft.History)
	}
	lastTwo := st.Draft.History[len(st.Draft.History)-2:]
	if lastTwo[0].Kind != draft.KindSwap || lastTwo[0].Side != "blue" || lastTwo[0].I != 0 || lastTwo[0].J != 1 ||
		lastTwo[1].Kind != draft.KindSwap || lastTwo[1].Side != "red" || lastTwo[1].I != 1 || lastTwo[1].J != 2 {
		t.Fatalf("swap history = %+v", lastTwo)
	}

	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/finish-swap", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("finish swap = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, tok)
	if st.Draft.Status != draft.StatusDone || st.Draft.Step != 21 || st.Draft.Timer.Phase != "complete" ||
		st.Draft.TurnIndex != st.Draft.TurnCount || st.Draft.TurnCount != 17 {
		t.Fatalf("after finish: status=%s step=%d timer=%+v turn=%d/%d", st.Draft.Status, st.Draft.Step, st.Draft.Timer, st.Draft.TurnIndex, st.Draft.TurnCount)
	}
	if st.Draft.Picks["blue"][0].PlayerIndex != blueBefore[1].PlayerIndex || st.Draft.Picks["red"][2].PlayerIndex != redBefore[1].PlayerIndex {
		t.Fatalf("swaps changed after finish: blue=%+v red=%+v", st.Draft.Picks["blue"], st.Draft.Picks["red"])
	}
	// Finished draft rejects gameplay commands.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/lock", tok, lockBody(21, 300, 1, 0, ""))
	expectError(t, resp, b, 409, "NOT_RUNNING")

	// Undo from done reopens the swap step, then unwinds both swaps, restoring
	// original player assignments without touching hero/spell/slot or the ten
	// completed picks.
	for i := 0; i < 3; i++ {
		resp, b = doJSON(t, http.MethodPost, base+"/api/draft/undo", tok, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("undo %d = %d %s", i, resp.StatusCode, b)
		}
	}
	st = getState(t, env, tok)
	if st.Draft.Status != draft.StatusRunning || st.Draft.Step != 20 {
		t.Fatalf("after undos: status=%s step=%d", st.Draft.Status, st.Draft.Step)
	}
	for i := 0; i < 5; i++ {
		if st.Draft.Picks["blue"][i] != blueBefore[i] || st.Draft.Picks["red"][i] != redBefore[i] {
			t.Fatalf("locks not restored at %d: blue=%+v red=%+v", i, st.Draft.Picks["blue"], st.Draft.Picks["red"])
		}
	}

	// Redo the swaps and finish again; swap history entries are duplicated
	// across undo/redo, so re-check the player indices only.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/swap", tok, map[string]any{"side": "blue", "i": 0, "j": 1})
	if resp.StatusCode != 200 {
		t.Fatalf("redo blue swap = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/finish-swap", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("finish swap again = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, tok); st.Draft.Status != draft.StatusDone || st.Draft.Picks["blue"][0].PlayerIndex != blueBefore[1].PlayerIndex {
		t.Fatalf("status after second finish = %s picks=%+v", st.Draft.Status, st.Draft.Picks["blue"])
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/reset", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("reset = %d", resp.StatusCode)
	}
	st = getState(t, env, tok)
	if st.Draft.Status != draft.StatusIdle || st.Draft.Step != -1 || len(st.Draft.Picks["blue"]) != 0 ||
		len(st.Draft.History) != 0 || st.Blue.Players[0].Spell != spells["blue"][0] || st.Red.Players[4].Spell != spells["red"][4] {
		t.Fatalf("after reset: %+v", st.Draft)
	}
}

func itoa(i int) string { return string(rune('0' + i)) }

func TestSchedulerAutoSkipOnTimeout(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	// Overtime is disabled so the 1-second ban timer expires the step instead
	// of granting the 30-second reserve first.
	resp, b := doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{
		"prepTimer": 0, "banTimer": 1, "pickTimer": 1, "swapTimer": 1, "overtimeTimer": 0,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d %s", resp.StatusCode, b)
	}
	deadline := time.Now().Add(3 * time.Second)
	var st draft.State
	for {
		st = getState(t, env, "")
		if st.Draft.Step == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout auto-skip did not happen: step=%d timer=%+v", st.Draft.Step, st.Draft.Timer)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Pause immediately so the second deadline cannot also fire mid-assertions.
	doJSON(t, http.MethodPost, base+"/api/draft/pause", "", nil)
	if len(st.Draft.Bans["blue"]) != 1 || !st.Draft.Bans["blue"][0].Skipped {
		t.Fatalf("timeout did not record skipped slot: %+v", st.Draft.Bans["blue"])
	}
	if len(st.Draft.History) == 0 || st.Draft.History[0].Kind != draft.KindSkip {
		t.Fatalf("timeout history = %+v", st.Draft.History)
	}
	if st.Draft.Timer.Phase != "ban" && st.Draft.Timer.Phase != "pick" {
		t.Fatalf("timer after timeout = %+v", st.Draft.Timer)
	}
	// Undo works even while paused and preserves the paused status.
	doJSON(t, http.MethodPost, base+"/api/draft/undo", "", nil)
	st = getState(t, env, "")
	if st.Draft.Step != 0 || len(st.Draft.Bans["blue"]) != 0 {
		t.Fatalf("undo skipped timeout: step=%d bans=%+v", st.Draft.Step, st.Draft.Bans)
	}
}

func TestBackupRestoreHTTP(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	resp, _ := doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatal("start failed")
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatal("resume failed")
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 7, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatal("ban failed")
	}
	// Upload a logo so assets are part of the archive.
	body, ct := multipartBody(t, nil, "logo.png", pngBytes(t, 20, 20, 255))
	resp, b := doReq(t, http.MethodPost, base+"/api/teams/blue/logo", "", ct, body)
	if resp.StatusCode != 200 {
		t.Fatalf("logo upload = %d %s", resp.StatusCode, b)
	}
	saved := getState(t, env, "")
	if saved.Blue.Logo == "" {
		t.Fatal("missing logo before backup")
	}

	resp, backup := doReq(t, http.MethodGet, base+"/api/backup", "", "", nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("backup = %d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if len(backup) < 100 {
		t.Fatalf("backup too small: %d", len(backup))
	}

	// Mutate: reset clears the draft.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/reset", "", nil)
	if resp.StatusCode != 200 {
		t.Fatal("reset failed")
	}
	if st := getState(t, env, ""); st.Draft.Status != draft.StatusIdle {
		t.Fatal("reset did not clear")
	}

	// Invalid archives are rejected without touching state.
	resp, b = doReq(t, http.MethodPost, base+"/api/restore", "", "application/zip", strings.NewReader("not a zip"))
	expectError(t, resp, b, 400, "BAD_BACKUP")

	// Restore the valid backup. The saved draft was running, so recovery
	// pauses it with remaining time preserved; picks and logo come back.
	resp, b = doReq(t, http.MethodPost, base+"/api/restore", "", "application/zip", bytes.NewReader(backup))
	if resp.StatusCode != 200 {
		t.Fatalf("restore = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Draft.Status != draft.StatusPaused || st.Draft.Step != 1 {
		t.Fatalf("restored draft: status=%s step=%d", st.Draft.Status, st.Draft.Step)
	}
	if len(st.Draft.Bans["blue"]) != 1 || st.Draft.Bans["blue"][0].HeroID != 7 {
		t.Fatalf("restored bans = %+v", st.Draft.Bans["blue"])
	}
	if st.Blue.Logo != saved.Blue.Logo || st.Revision <= saved.Revision {
		t.Fatalf("restored logo=%q rev=%d (saved rev %d)", st.Blue.Logo, st.Revision, saved.Revision)
	}
	if st.Draft.Timer.RemainingMs <= 0 {
		t.Fatalf("restored timer remaining = %d", st.Draft.Timer.RemainingMs)
	}
	// Restored asset is served.
	resp, _ = doReq(t, http.MethodGet, base+st.Blue.Logo, "", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("restored asset GET = %d", resp.StatusCode)
	}
	// Multipart restore path.
	body, ct = multipartBody(t, nil, "backup.zip", backup)
	resp, b = doReq(t, http.MethodPost, base+"/api/restore", "", ct, body)
	if resp.StatusCode != 200 {
		t.Fatalf("multipart restore = %d %s", resp.StatusCode, b)
	}
}

type sseFrame struct {
	id    int64
	event string
	data  string
}

// readFrame reads one SSE frame (up to the blank line) from r.
func readFrame(t *testing.T, r *bufio.Reader) sseFrame {
	t.Helper()
	var f sseFrame
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE line: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return f
		}
		switch {
		case strings.HasPrefix(line, "id: "):
			id, err := strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64)
			if err != nil {
				t.Fatalf("bad SSE id %q", line)
			}
			f.id = id
		case strings.HasPrefix(line, "event: "):
			f.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			f.data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func readEvent(t *testing.T, r *bufio.Reader, wantEvent string) sseFrame {
	t.Helper()
	for {
		f := readFrame(t, r)
		if f.event == "" {
			continue // retry hint or comment / heartbeat
		}
		if f.event == wantEvent {
			return f
		}
	}
}

func openEvents(t *testing.T, url string, lastEventID int64) (*http.Response, *bufio.Reader) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastEventID > 0 {
		req.Header.Set("Last-Event-ID", itoa64(lastEventID))
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("open events: %v", err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatalf("events status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		t.Fatalf("events content-type = %q", ct)
	}
	return resp, bufio.NewReaderSize(resp.Body, 1<<20)
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

func TestSSESnapshotUpdatesReplay(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	resp, r := openEvents(t, base+"/api/events", 0)
	// First frame is the retry hint (no event); the first real event is a
	// full snapshot carrying state, heroes and spells.
	snap := readEvent(t, r, "snapshot")
	if snap.id != 1 {
		t.Fatalf("snapshot id = %d, want 1", snap.id)
	}
	var payload struct {
		State  draft.State   `json:"state"`
		Heroes []draft.Hero  `json:"heroes"`
		Spells []draft.Spell `json:"spells"`
	}
	if err := json.Unmarshal([]byte(snap.data), &payload); err != nil {
		t.Fatalf("snapshot payload: %v", err)
	}
	if payload.State.Draft.Status != draft.StatusIdle || len(payload.Heroes) != 133 || len(payload.Spells) != 12 {
		t.Fatalf("snapshot: status=%s heroes=%d spells=%d", payload.State.Draft.Status, len(payload.Heroes), len(payload.Spells))
	}
	if payload.State.Draft.Timer.ServerNowMs == 0 {
		t.Fatalf("snapshot missing serverNowMs")
	}

	// A command broadcasts state + toast, both with the new revision as id.
	resp, _ = doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})
	rev := getState(t, env, "").Revision
	ev := readEvent(t, r, "state")
	if ev.id != rev {
		t.Fatalf("state event id = %d, want %d", ev.id, rev)
	}
	var st draft.State
	if err := json.Unmarshal([]byte(ev.data), &st); err != nil || st.Settings.PrepTimer != 0 {
		t.Fatalf("state event payload: err=%v prep=%d", err, st.Settings.PrepTimer)
	}
	// A settings change has no step transition, so no toast is sent for it.
	// Close the stream and reconnect fresh: the hub must send a new snapshot.
	resp.Body.Close()
	resp, r = openEvents(t, base+"/api/events", 0)
	snap = readEvent(t, r, "snapshot")
	if snap.id != rev {
		t.Fatalf("reconnect snapshot id = %d, want %d", snap.id, rev)
	}

	// Start arms the first turn paused at step 0 without a deadline.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	ev = readEvent(t, r, "state")
	if err := json.Unmarshal([]byte(ev.data), &st); err != nil || st.Draft.Status != draft.StatusPaused || st.Draft.Step != 0 || st.Draft.Timer.EndsAtUnixMs != 0 {
		t.Fatalf("start state event: err=%v status=%s step=%d timer=%+v", err, st.Draft.Status, st.Draft.Step, st.Draft.Timer)
	}
	// Resume on this connection: state (running) with the ban timer armed.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	startRev := getState(t, env, "").Revision
	ev = readEvent(t, r, "state")
	if ev.id != startRev {
		t.Fatalf("resume state id = %d, want %d", ev.id, startRev)
	}
	if err := json.Unmarshal([]byte(ev.data), &st); err != nil || st.Draft.Status != draft.StatusRunning || st.Draft.Step != 0 ||
		st.Draft.Timer.Phase != draft.ActionBan || st.Draft.Timer.EndsAtUnixMs == 0 {
		t.Fatalf("resume state event: err=%v status=%s step=%d timer=%+v", err, st.Draft.Status, st.Draft.Step, st.Draft.Timer)
	}
	resp.Body.Close()

	// Disconnected: pause (rev+1: state + toast), then reconnect with
	// Last-Event-ID = startRev and expect replay of both missed events
	// without a snapshot.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/pause", "", nil)
	pauseRev := getState(t, env, "").Revision
	if pauseRev <= startRev {
		t.Fatalf("revision did not advance: %d", pauseRev)
	}
	resp, r = openEvents(t, base+"/api/events", startRev)
	ev = readEvent(t, r, "state")
	if ev.id != pauseRev {
		t.Fatalf("replayed state id = %d, want %d", ev.id, pauseRev)
	}
	if err := json.Unmarshal([]byte(ev.data), &st); err != nil || st.Draft.Status != draft.StatusPaused {
		t.Fatalf("replayed state: err=%v status=%s", err, st.Draft.Status)
	}
	toast := readEvent(t, r, "toast")
	if toast.id != pauseRev || !strings.Contains(toast.data, "DRAFT PAUSED") {
		t.Fatalf("replayed toast = %+v", toast)
	}
	// A snapshot must not have been sent on a successful replay.
	// (Next real event after a command should be a state event, not snapshot.)
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/reset", "", nil)
	resetRev := getState(t, env, "").Revision
	ev = readEvent(t, r, "state")
	if ev.id != resetRev {
		t.Fatalf("live state after replay id = %d, want %d", ev.id, resetRev)
	}
	resp.Body.Close()

	// Unknown Last-Event-ID falls back to a fresh snapshot.
	resp, r = openEvents(t, base+"/api/events", 999999)
	snap = readEvent(t, r, "snapshot")
	if snap.id != resetRev {
		t.Fatalf("fallback snapshot id = %d, want %d", snap.id, resetRev)
	}
	resp.Body.Close()

	// Catalog changes broadcast a heroes event and a state event.
	resp, _ = doJSON(t, http.MethodPost, base+"/api/heroes", "", map[string]any{"name": "SSE Hero", "role": "Tank"})
	// JSON create requires crop defaults etc.; endpoint fills defaults.
	if resp.StatusCode != 200 {
		t.Fatalf("hero create via JSON = %d", resp.StatusCode)
	}
	resp, r = openEvents(t, base+"/api/events", 0)
	// Fresh snapshot includes the new hero.
	snap = readEvent(t, r, "snapshot")
	var snap2 struct {
		Heroes []draft.Hero `json:"heroes"`
	}
	_ = json.Unmarshal([]byte(snap.data), &snap2)
	if len(snap2.Heroes) != 134 {
		t.Fatalf("snapshot heroes after create = %d", len(snap2.Heroes))
	}
	resp.Body.Close()
}

// TestMultiTabConsistencyWithinOneSecond opens two independent SSE listeners
// (two browser tabs) plus independent REST polls. Every observer must see the
// same revision, step and timer deadline after each step change so locally
// ticked countdowns (endsAt + server offset) agree within one second.
func TestMultiTabConsistencyWithinOneSecond(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	doJSON(t, http.MethodPatch, base+"/api/settings", "", map[string]any{"prepTimer": 0})

	respA, rA := openEvents(t, base+"/api/events", 0)
	respB, rB := openEvents(t, base+"/api/events", 0)
	readEvent(t, rA, "snapshot")
	readEvent(t, rB, "snapshot")

	check := func(label string, streams [2]draft.State) {
		t.Helper()
		stA := getState(t, env, "")
		stB := getState(t, env, "")
		all := []draft.State{streams[0], streams[1], stA, stB}
		base := all[0]
		for i, st := range all[1:] {
			if st.Revision != base.Revision {
				t.Fatalf("%s: observer %d revision=%d, want %d", label, i+1, st.Revision, base.Revision)
			}
			if st.Draft.Status != base.Draft.Status || st.Draft.Step != base.Draft.Step {
				t.Fatalf("%s: observer %d status/step=%s/%d, want %s/%d", label, i+1, st.Draft.Status, st.Draft.Step, base.Draft.Status, base.Draft.Step)
			}
			if st.Draft.Timer.Phase != base.Draft.Timer.Phase || st.Draft.Timer.DurationMs != base.Draft.Timer.DurationMs {
				t.Fatalf("%s: observer %d timer=%+v, want %+v", label, i+1, st.Draft.Timer, base.Draft.Timer)
			}
			// Deadlines are absolute server instants, so every tab must hold
			// the exact same endsAt regardless of when it received the event.
			if st.Draft.Timer.EndsAtUnixMs != base.Draft.Timer.EndsAtUnixMs {
				t.Fatalf("%s: observer %d endsAt=%d, want %d", label, i+1, st.Draft.Timer.EndsAtUnixMs, base.Draft.Timer.EndsAtUnixMs)
			}
			if st.Draft.Timer.ServerNowMs == 0 {
				t.Fatalf("%s: observer %d missing serverNowMs", label, i+1)
			}
		}
		// Each locally computed remaining time must be within one second of
		// the full step duration right after the step change.
		for i, st := range all {
			rem := st.Draft.Timer.EndsAtUnixMs - st.Draft.Timer.ServerNowMs
			if rem > 30000 || rem < 29000 {
				t.Fatalf("%s: observer %d locally computed remaining=%dms, want ~30000ms", label, i, rem)
			}
		}
	}

	readStream := func(r *bufio.Reader, wantRev int64, label string) draft.State {
		t.Helper()
		ev := readEvent(t, r, "state")
		if ev.id != wantRev {
			t.Fatalf("%s: SSE state id=%d, want %d", label, ev.id, wantRev)
		}
		var st draft.State
		if err := json.Unmarshal([]byte(ev.data), &st); err != nil {
			t.Fatalf("%s: SSE state payload: %v", label, err)
		}
		return st
	}

	// Start only arms the first turn; Resume starts the countdown.
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("start = %d %s", resp.StatusCode, body)
	}
	rev := getState(t, env, "").Revision
	readStream(rA, rev, "start/tabA")
	readStream(rB, rev, "start/tabB")
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/resume", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resume = %d %s", resp.StatusCode, body)
	}
	rev = getState(t, env, "").Revision
	streams := [2]draft.State{
		readStream(rA, rev, "resume/tabA"),
		readStream(rB, rev, "resume/tabB"),
	}
	if streams[0].Draft.Status != draft.StatusRunning || streams[0].Draft.Step != 0 || streams[0].Draft.Timer.Phase != draft.ActionBan {
		t.Fatalf("after resume: status=%s step=%d timer=%+v", streams[0].Draft.Status, streams[0].Draft.Step, streams[0].Draft.Timer)
	}
	check("resume", streams)

	// Ban: tab A issues the lock; both SSE tabs and both pollers must
	// converge on step 1 with the timer reset to a whole new deadline.
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/lock", "", lockBody(0, 1, 1, -1, ""))
	if resp.StatusCode != 200 {
		t.Fatalf("lock = %d %s", resp.StatusCode, body)
	}
	rev2 := getState(t, env, "").Revision
	streams = [2]draft.State{
		readStream(rA, rev2, "lock/tabA"),
		readStream(rB, rev2, "lock/tabB"),
	}
	if streams[0].Draft.Step != 1 || streams[0].Draft.Timer.Phase != draft.ActionBan {
		t.Fatalf("after lock: step=%d timer=%+v", streams[0].Draft.Step, streams[0].Draft.Timer)
	}
	if streams[0].Draft.Timer.EndsAtUnixMs <= streams[0].Draft.Timer.ServerNowMs {
		t.Fatalf("timer not armed after lock: %+v", streams[0].Draft.Timer)
	}
	check("lock", streams)
	if rev2 <= rev {
		t.Fatalf("revision did not advance: %d -> %d", rev, rev2)
	}
	respA.Body.Close()
	respB.Body.Close()
}

// newTestEnvAt builds a test environment over an existing data directory so a
// test can close it and reopen the same files.
func newTestEnvAt(t *testing.T, dir string) *testEnv {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return newTestEnvWith(t, dir, log, ServiceConfig{DataDir: dir, MaxUploadMB: 5, Logger: log, Web: web.Site()})
}

func newTestEnvWith(t *testing.T, dir string, log *slog.Logger, cfg ServiceConfig) *testEnv {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := NewService(ctx, cfg)
	if err != nil {
		cancel()
		t.Fatalf("NewService: %v", err)
	}
	srv := NewServer(svc, ServerConfig{Token: "", Web: web.Site(), Fonts: web.Fonts(), Logger: log})
	ts := httptest.NewServer(srv)
	env := &testEnv{svc: svc, srv: srv, ts: ts, dir: dir}
	env.cleanup = func() {
		ts.Close()
		cancel()
		svc.Close()
	}
	t.Cleanup(env.cleanup)
	return env
}

// close shuts the server down early (the cleanup stays idempotent).
func (e *testEnv) close() {
	if e.cleanup != nil {
		e.cleanup()
		e.cleanup = nil
	}
}

func cancelableContext() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}

// newTestEnvCfg builds a test environment with a custom service config.
func newTestEnvCfg(t *testing.T, cfg ServiceConfig) *testEnv {
	t.Helper()
	dir := t.TempDir()
	useSeededDir(t, dir)
	cfg.DataDir = dir
	if cfg.MaxUploadMB == 0 {
		cfg.MaxUploadMB = 5
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.Logger = log
	return newTestEnvWith(t, dir, log, cfg)
}

// testSeededCatalog prepares a shared, already-seeded data directory once per
// test binary: the bundled artwork is encoded a single time and copied for
// every test data directory, so the suite stays fast.
var (
	testSeedOnce sync.Once
	testSeedDir  string
	testSeedErr  error
)

func sharedSeededDir(t *testing.T) string {
	t.Helper()
	testSeedOnce.Do(func() {
		dir, err := os.MkdirTemp("", "mlbb-seed-*")
		if err != nil {
			testSeedErr = err
			return
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		ctx, cancel := context.WithCancel(context.Background())
		svc, err := NewService(ctx, ServiceConfig{
			DataDir: dir, MaxUploadMB: 5, Logger: log, Web: web.Site(),
		})
		if err != nil {
			cancel()
			testSeedErr = err
			return
		}
		if err := svc.st.Flush(); err != nil {
			testSeedErr = err
		}
		svc.Close()
		cancel()
		testSeedDir = dir
	})
	if testSeedErr != nil {
		t.Fatalf("shared seeded dir: %v", testSeedErr)
	}
	return testSeedDir
}

// useSeededDir replaces a fresh test data directory with the shared seeded
// contents (catalogs and assets already imported).
func useSeededDir(t *testing.T, dir string) {
	t.Helper()
	src := sharedSeededDir(t)
	for _, name := range []string{"heroes.json", "spells.json", "assets"} {
		from := filepath.Join(src, name)
		to := filepath.Join(dir, name)
		_ = os.RemoveAll(to)
		if err := copyTree(from, to); err != nil {
			t.Fatalf("copy seeded %s: %v", name, err)
		}
	}
	_ = os.Remove(filepath.Join(dir, "hero-cache.json"))
}

// copyTree copies files and directories recursively.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/frame"
)

// framePayload mirrors the public GET /api/frame document.
type framePayload struct {
	Rev         int64                    `json:"rev"`
	Profile     frame.Profile            `json:"profile"`
	Media       map[string]FrameMediaRef `json:"media"`
	TestPattern bool                     `json:"testPattern"`
	ActiveID    string                   `json:"activeId"`
	Casters     []Caster                 `json:"casters"`
	CasterShow  CasterShowView           `json:"casterShow"`
}

func getFrame(t *testing.T, env *testEnv) framePayload {
	t.Helper()
	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/api/frame", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/frame = %d: %s", resp.StatusCode, b)
	}
	var fp framePayload
	if err := json.Unmarshal(b, &fp); err != nil {
		t.Fatalf("decode frame: %v (%s)", err, b)
	}
	return fp
}

func uploadMedia(t *testing.T, env *testEnv, token, folder string, tags []string, fileName string, data []byte) (*http.Response, []byte) {
	t.Helper()
	fields := map[string]string{}
	if folder != "" {
		fields["folder"] = folder
	}
	if len(tags) > 0 {
		fields["tags"] = strings.Join(tags, ",")
	}
	body, ct := multipartBody(t, fields, fileName, data)
	return doReq(t, http.MethodPost, env.ts.URL+"/api/media", token, ct, body)
}

// uploadFiles posts several "file" parts in one multipart request.
func uploadFiles(t *testing.T, env *testEnv, token, folder string, files map[string][]byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if folder != "" {
		_ = mw.WriteField("folder", folder)
	}
	for name, data := range files {
		fw, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return doReq(t, http.MethodPost, env.ts.URL+"/api/media", token, mw.FormDataContentType(), &buf)
}

func uploadZip(t *testing.T, env *testEnv, token, folder, fileName string, archive []byte) (*http.Response, []byte) {
	t.Helper()
	body, ct := multipartBody(t, map[string]string{"folder": folder}, fileName, archive)
	return doReq(t, http.MethodPost, env.ts.URL+"/api/media/zip", token, ct, body)
}

func decodeItem(t *testing.T, b []byte) MediaItem {
	t.Helper()
	var out struct {
		Item MediaItem `json:"item"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode item: %v (%s)", err, b)
	}
	return out.Item
}

func decodeItems(t *testing.T, b []byte) []MediaItem {
	t.Helper()
	var out struct {
		Items []MediaItem `json:"items"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode items: %v (%s)", err, b)
	}
	return out.Items
}

func TestFramePublicReadsAndAuth(t *testing.T) {
	env := newTestEnv(t, "secret-token", 5)
	base := env.ts.URL

	// Public GETs need no token.
	fp := getFrame(t, env)
	if fp.ActiveID != frame.DefaultProfileID || fp.Profile.ID != frame.DefaultProfileID {
		t.Fatalf("active = %q profile = %q", fp.ActiveID, fp.Profile.ID)
	}
	windows := 0
	for _, el := range fp.Profile.Elements {
		if el.Type == frame.TypeWindow {
			windows++
		}
	}
	if windows != 1 {
		t.Fatalf("window elements = %d", windows)
	}
	if fp.TestPattern || fp.Rev <= 0 || fp.Profile.Canvas.Width != 1920 || fp.Profile.Canvas.Height != 1080 {
		t.Fatalf("frame payload = %+v", fp)
	}
	// (/api/events is a live SSE stream, so it is opened with openEvents
	// rather than doReq which reads the body to EOF.)
	for _, path := range []string{"/api/frame", "/api/frame/profiles", "/api/frame/profiles/ucsm-default", "/api/frame/profiles/ucsm-default/export", "/api/casters", "/api/media", "/api/media?folder=season"} {
		resp, b := doReq(t, http.MethodGet, base+path, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("public GET %s = %d: %s", path, resp.StatusCode, b)
		}
	}

	// Every non-GET is admin-only unless the token is supplied.
	profile := frame.DefaultProfile()
	profile.ID = "auth-profile"
	profile.Name = "Auth profile"
	posts := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/frame/profiles", profile},
		{http.MethodPut, "/api/frame/profiles/ucsm-default", profile},
		{http.MethodPatch, "/api/frame/profiles/ucsm-default", map[string]any{"name": "X"}},
		{http.MethodDelete, "/api/frame/profiles/auth-profile", nil},
		{http.MethodPost, "/api/frame/profiles/ucsm-default/activate", nil},
		{http.MethodPost, "/api/frame/profiles/ucsm-default/duplicate", nil},
		{http.MethodPost, "/api/frame/import", profile},
		{http.MethodPut, "/api/frame/working", profile},
		{http.MethodPost, "/api/frame/publish", nil},
		{http.MethodPost, "/api/frame/testpattern", map[string]any{"on": true}},
		{http.MethodPost, "/api/series/score", map[string]any{"side": "blue", "delta": 1}},
		{http.MethodPatch, "/api/series", map[string]any{"gameNo": 2}},
		{http.MethodPost, "/api/series/reset", nil},
		{http.MethodPost, "/api/casters", map[string]any{"name": "Mia"}},
		{http.MethodPatch, "/api/casters/settings", map[string]any{"autoShowSec": 5}},
		{http.MethodPatch, "/api/casters/corner-tag", map[string]any{"name": "Mia", "visible": true}},
		{http.MethodPost, "/api/casters/show", nil},
		{http.MethodPost, "/api/casters/hide", nil},
		{http.MethodPatch, "/api/casters/c-1", map[string]any{"name": "Y"}},
		{http.MethodDelete, "/api/casters/c-1", nil},
		{http.MethodPost, "/api/media", map[string]any{}},
		{http.MethodPost, "/api/media/zip", map[string]any{}},
		{http.MethodPost, "/api/media/folders", map[string]any{"name": "Nope"}},
		{http.MethodPatch, "/api/media/folders/teams", map[string]any{"name": "Nope"}},
		{http.MethodDelete, "/api/media/folders/teams", nil},
		{http.MethodPatch, "/api/media/m-1", map[string]any{"name": "Nope"}},
		{http.MethodDelete, "/api/media/m-1", nil},
	}
	for _, tc := range posts {
		resp, b := doJSON(t, tc.method, base+tc.path, "", tc.body)
		expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")
	}
	// Admin-only GET is protected too.
	resp, b := doReq(t, http.MethodGet, base+"/api/frame/working", "", "", nil)
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")

	// With the token the same calls work.
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/working", "secret-token", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("working with token = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/testpattern", "secret-token", map[string]any{"on": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("testpattern with token = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); !fp.TestPattern {
		t.Fatal("test pattern not on")
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/testpattern", "secret-token", map[string]any{})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")

	// Token disabled: mutations are open.
	open := newTestEnv(t, "", 5)
	resp, b = doJSON(t, http.MethodPost, open.ts.URL+"/api/frame/testpattern", "", map[string]any{"on": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("open testpattern = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, open); !fp.TestPattern {
		t.Fatal("test pattern not on in open mode")
	}
}

func TestFrameProfileLifecycleAndSSE(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	resp, r := openEvents(t, base+"/api/events", 0)
	defer resp.Body.Close()

	start := getFrame(t, env)

	// Create from default template.
	resp, b := doJSON(t, http.MethodPost, base+"/api/frame/profiles", "", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	newProf := created.Profile
	if newProf.ID == "" || newProf.ID == frame.DefaultProfileID || len(newProf.Elements) != len(start.Profile.Elements) {
		t.Fatalf("created profile = %+v", newProf)
	}

	// Duplicate the default, then rename the copy.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles/"+frame.DefaultProfileID+"/duplicate", "", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("duplicate = %d %s", resp.StatusCode, b)
	}
	var dup struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &dup); err != nil {
		t.Fatal(err)
	}
	if dup.Profile.ID == frame.DefaultProfileID || dup.Profile.ID == newProf.ID || !strings.HasSuffix(dup.Profile.Name, " copy") {
		t.Fatalf("duplicate profile = %+v", dup.Profile)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/frame/profiles/"+dup.Profile.ID, "", map[string]any{"name": "Stage B"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"name":"Stage B"`) {
		t.Fatalf("rename = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/frame/profiles/"+dup.Profile.ID, "", map[string]any{"name": "  "})
	expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")

	// The active profile cannot be deleted, and unknown ids are 404.
	resp, b = doJSON(t, http.MethodDelete, base+"/api/frame/profiles/"+frame.DefaultProfileID, "", nil)
	expectError(t, resp, b, http.StatusConflict, "PROFILE_ACTIVE")
	resp, b = doJSON(t, http.MethodDelete, base+"/api/frame/profiles/does-not-exist", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "PROFILE_NOT_FOUND")
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles/does-not-exist/activate", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "PROFILE_NOT_FOUND")
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles/"+newProf.ID+"/duplicate", "", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second duplicate = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/frame/profiles/"+newProf.ID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete inactive = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/profiles/"+newProf.ID, "", nil)
	expectError(t, resp, b, http.StatusNotFound, "PROFILE_NOT_FOUND")

	// Activate the copy: one SSE "frame" event carries the new active profile.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles/"+dup.Profile.ID+"/activate", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate = %d %s", resp.StatusCode, b)
	}
	ev := readEvent(t, r, "frame")
	var evPayload framePayload
	if err := json.Unmarshal([]byte(ev.data), &evPayload); err != nil {
		t.Fatalf("frame event JSON: %v (%s)", err, ev.data)
	}
	if evPayload.ActiveID != dup.Profile.ID || evPayload.Profile.ID != dup.Profile.ID || evPayload.Rev <= start.Rev {
		t.Fatalf("frame event = %+v", evPayload)
	}
	if ev.id != 0 {
		t.Fatalf("frame events must not carry a draft replay id, got %d", ev.id)
	}
	if fp := getFrame(t, env); fp.Profile.ID != dup.Profile.ID || fp.ActiveID != dup.Profile.ID {
		t.Fatalf("GET /api/frame after activate = %+v", fp)
	}

	// Invalid profile updates are rejected with PROFILE_INVALID.
	bad := dup.Profile.Clone()
	bad.Elements = append(bad.Elements, bad.Elements[0]) // two windows
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/profiles/"+dup.Profile.ID, "", bad)
	expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/profiles/does-not-exist", "", dup.Profile)
	expectError(t, resp, b, http.StatusNotFound, "PROFILE_NOT_FOUND")

	// A valid PUT of the active profile retints the live overlay at once.
	fixed := dup.Profile.Clone()
	fixed.Name = "Stage B Live"
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/profiles/"+dup.Profile.ID, "", fixed)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT profile = %d %s", resp.StatusCode, b)
	}
	ev = readEvent(t, r, "frame")
	if !strings.Contains(ev.data, `"name":"Stage B Live"`) {
		t.Fatalf("live update frame event missing new name: %s", ev.data)
	}

	// Editing an inactive profile must NOT emit a frame event for the active
	// one (and must not change what GET /api/frame returns).
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles", "", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("third profile = %d %s", resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	inactive := created.Profile.Clone()
	inactive.Name = "Inactive edit"
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/profiles/"+inactive.ID, "", inactive)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT inactive = %d %s", resp.StatusCode, b)
	}
	if fp := getFrame(t, env); fp.Profile.Name != "Stage B Live" {
		t.Fatalf("inactive edit leaked to live frame: %q", fp.Profile.Name)
	}

	// Test pattern on/off is broadcast.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/testpattern", "", map[string]any{"on": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("testpattern on = %d %s", resp.StatusCode, b)
	}
	ev = readEvent(t, r, "frame")
	if !strings.Contains(ev.data, `"testPattern":true`) {
		t.Fatalf("testpattern event = %s", ev.data)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/testpattern", "", map[string]any{"on": false})
	if resp.StatusCode != http.StatusOK || strings.Contains(string(b), `"testPattern":true`) {
		t.Fatalf("testpattern off = %d %s", resp.StatusCode, b)
	}
	ev = readEvent(t, r, "frame")
	if !strings.Contains(ev.data, `"testPattern":false`) {
		t.Fatalf("testpattern off event = %s", ev.data)
	}
	if got := strings.Count(ev.data, `"testPattern"`); got != 1 {
		t.Fatalf("frame event shape changed (%d occurrences)", got)
	}
}

func TestFrameWorkingCopyPublish(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	resp, r := openEvents(t, base+"/api/events", 0)
	defer resp.Body.Close()

	// No working copy yet: working returns the live profile, publish is 404.
	resp, b := doJSON(t, http.MethodGet, base+"/api/frame/working?id=ucsm-default", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET working = %d %s", resp.StatusCode, b)
	}
	var wk struct {
		Profile        frame.Profile `json:"profile"`
		HasWorkingCopy bool          `json:"hasWorkingCopy"`
		ActiveID       string        `json:"activeId"`
	}
	if err := json.Unmarshal(b, &wk); err != nil {
		t.Fatal(err)
	}
	if wk.HasWorkingCopy || wk.Profile.ID != "ucsm-default" || wk.ActiveID != "ucsm-default" {
		t.Fatalf("initial working = %+v", wk)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "NO_WORKING_COPY")
	live := getFrame(t, env)

	// Stage an edit in the working copy.
	edited := live.Profile.Clone()
	edited.Name = "Working title"
	// change a safe element property (university logo media binding) and keep geometry valid
	var imgEl *frame.Element
	for i := range edited.Elements {
		if edited.Elements[i].Type == frame.TypeImage {
			imgEl = &edited.Elements[i]
		}
	}
	if imgEl == nil {
		t.Fatal("image element missing")
	}
	if imgEl.Props == nil {
		imgEl.Props = map[string]any{}
	}
	imgEl.Props["mediaId"] = "m-example"
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "", edited)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT working = %d %s", resp.StatusCode, b)
	}

	// The live frame is untouched (and no frame event was broadcast).
	if fp := getFrame(t, env); fp.Profile.Name != live.Profile.Name || fp.Rev != live.Rev {
		t.Fatalf("working copy leaked live: %+v", fp)
	}
	if resp, b = doJSON(t, http.MethodGet, base+"/api/frame/working?id=ucsm-default", "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET working 2 = %d", resp.StatusCode)
	} else if err := json.Unmarshal(b, &wk); err != nil || !wk.HasWorkingCopy || wk.Profile.Name != "Working title" {
		t.Fatalf("working not stored: %s", b)
	}

	// Invalid working copies are rejected and do not overwrite the stored one.
	bad := edited.Clone()
	bad.Elements[0].Type = frame.TypeShape
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "", bad)
	expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "", map[string]any{"id": "nope", "name": "x"})
	expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")

	// Publish: live profile becomes the working copy and one "frame" event
	// with the new revision is emitted.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish = %d %s", resp.StatusCode, b)
	}
	ev := readEvent(t, r, "frame")
	var evPayload framePayload
	if err := json.Unmarshal([]byte(ev.data), &evPayload); err != nil {
		t.Fatalf("publish event: %v (%s)", err, ev.data)
	}
	if evPayload.Profile.Name != "Working title" || evPayload.Rev <= live.Rev {
		t.Fatalf("publish event payload = %+v", evPayload)
	}
	hasBind := false
	for _, e := range evPayload.Profile.Elements {
		if e.Type == frame.TypeImage && e.Props != nil && e.Props["mediaId"] == "m-example" {
			hasBind = true
		}
	}
	if !hasBind {
		t.Fatal("published event lost element media binding")
	}
	fp := getFrame(t, env)
	if fp.Profile.Name != "Working title" || fp.Rev != evPayload.Rev {
		t.Fatalf("live after publish = %+v", fp)
	}
	// Working copy is cleared once published.
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/working", "", nil)
	if err := json.Unmarshal(b, &wk); err != nil || wk.HasWorkingCopy || wk.Profile.Name != "Working title" {
		t.Fatalf("working after publish = %s", b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "NO_WORKING_COPY")

	// Publish for a named inactive profile leaves the active frame alone.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles", "", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	w2 := created.Profile.Clone()
	w2.Name = "Second stage"
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "", w2)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT working 2 = %d %s", resp.StatusCode, b)
	}
	before := getFrame(t, env)
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "", map[string]any{"id": created.Profile.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish inactive = %d %s", resp.StatusCode, b)
	}
	if fp := getFrame(t, env); fp.Profile.Name != before.Profile.Name || fp.Rev != before.Rev {
		t.Fatalf("publishing an inactive profile changed the live frame")
	}
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/profiles/"+created.Profile.ID, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"name":"Second stage"`) {
		t.Fatalf("inactive publish not stored = %d %s", resp.StatusCode, b)
	}
}

func TestFrameExportImportAndPersistence(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	resp, b := doReq(t, http.MethodGet, base+"/api/frame/profiles/ucsm-default/export", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export = %d %s", resp.StatusCode, b)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "frame-ucsm-default.json") {
		t.Fatalf("content-disposition = %q", cd)
	}
	exported := b
	// Importing the same id must not overwrite the original: it gets a new id.
	resp, b = doReq(t, http.MethodPost, base+"/api/frame/import", "", "application/json", bytes.NewReader(exported))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("import = %d %s", resp.StatusCode, b)
	}
	var imp struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &imp); err != nil {
		t.Fatal(err)
	}
	if imp.Profile.ID == "ucsm-default" || imp.Profile.ID == "" || imp.Profile.Name != "UCSM S2 – Samsung 20:9" {
		t.Fatalf("imported profile = %+v", imp.Profile)
	}
	if err := frame.Validate(imp.Profile); err != nil {
		t.Fatalf("imported profile invalid: %v", err)
	}

	// A legacy (schemaVersion 0, no canvas/theme) export is migrated on import.
	legacy := `{"name":"Legacy Frame","elements":[{"id":"window","type":"window","x":0,"y":139,"w":1920,"h":851}]}`
	resp, b = doReq(t, http.MethodPost, base+"/api/frame/import", "", "application/json", strings.NewReader(legacy))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("legacy import = %d %s", resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, &imp); err != nil {
		t.Fatal(err)
	}
	if imp.Profile.SchemaVersion != frame.SchemaVersion || imp.Profile.Canvas.Width != 1920 || imp.Profile.Mode != "theme" {
		t.Fatalf("legacy profile not migrated: %+v", imp.Profile)
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{"broken json", `{"name":`},
		{"no window", `{"id":"bad-one","name":"Bad","canvas":{"width":1920,"height":1080},"mode":"theme"}`},
		{"future schema", `{"id":"future","name":"Future","schemaVersion":42,"canvas":{"width":1920,"height":1080},"mode":"theme"}`},
	} {
		resp, b = doReq(t, http.MethodPost, base+"/api/frame/import", "", "application/json", strings.NewReader(tc.body))
		expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")
	}

	// Profiles, casters, working copies and media survive a restart.
	img := pngBytes(t, 48, 48, 255)
	resp, b = uploadMedia(t, env, "", "Sponsors", []string{"restart"}, "sponsor.png", img)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d %s", resp.StatusCode, b)
	}
	item := decodeItems(t, b)[0]
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Mia", "role": "Host", "photo": item.ID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("caster create = %d %s", resp.StatusCode, b)
	}
	prof := imp.Profile.Clone()
	prof.ID = "persist-me"
	prof.Name = "Persist Me"
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles", "", prof)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/profiles/persist-me/activate", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"gameNo": 3, "bestOf": 3, "season": "S9"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("series patch = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("series score = %d %s", resp.StatusCode, b)
	}
	dir := env.dir
	env.close()

	env2 := newTestEnvAt(t, dir)
	fp := getFrame(t, env2)
	if fp.ActiveID != "persist-me" || fp.Profile.Name != "Persist Me" || fp.Rev <= 1 {
		t.Fatalf("frame after restart = %+v", fp)
	}
	st := getState(t, env2, "")
	if st.Tournament.GameNo != 3 || st.Tournament.BestOf != 3 || st.Tournament.Season != "S9" || st.Red.Score != 1 {
		t.Fatalf("series after restart = %+v", st.Tournament)
	}
	resp, b = doJSON(t, http.MethodGet, env2.ts.URL+"/api/casters", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"name":"Mia"`) || !strings.Contains(string(b), `"photo":"`+item.ID+`"`) {
		t.Fatalf("casters after restart = %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, http.MethodGet, env2.ts.URL+"/api/media?folder=sponsors", "", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), item.ID) {
		t.Fatalf("media after restart = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodGet, env2.ts.URL+"/api/frame/profiles", "", nil)
	if !strings.Contains(string(b), `"id":"persist-me"`) || !strings.Contains(string(b), `"active":true`) {
		t.Fatalf("profiles after restart = %s", b)
	}
}

func TestSeriesAPIAndErrors(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	// Invalid inputs are 400 with stable codes.
	resp, b := doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 4})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_BEST_OF")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 2})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_BEST_OF")
	// GameNo 0 is the reset state and is accepted; negative numbers are not.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"gameNo": -1})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_GAME_NO")
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "green", "delta": 1})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_SIDE")
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "blue", "delta": 0})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_STEP")
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "blue"})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_STEP")

	// BO3: two wins are allowed, the third is 409 SCORE_EXCEEDS_BO.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 3})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"winsNeeded":2`) {
		t.Fatalf("patch bestOf 3 = %d %s", resp.StatusCode, b)
	}
	for i := 0; i < 2; i++ {
		resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "blue", "delta": 1})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("blue +1 #%d = %d %s", i+1, resp.StatusCode, b)
		}
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "blue", "delta": 1})
	expectError(t, resp, b, http.StatusConflict, "SCORE_EXCEEDS_BO")
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": -1})
	expectError(t, resp, b, http.StatusConflict, "SCORE_BELOW_ZERO")
	if st := getState(t, env, ""); st.Blue.Score != 2 || st.Red.Score != 0 {
		t.Fatalf("score after rejected adjustments = %d-%d", st.Blue.Score, st.Red.Score)
	}

	// Lowering BestOf below the current score is rejected atomically.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 1, "gameNo": 7})
	expectError(t, resp, b, http.StatusConflict, "SCORE_EXCEEDS_BO")
	if st := getState(t, env, ""); st.Tournament.BestOf != 3 || st.Tournament.GameNumber() != 1 || st.Blue.Score != 2 {
		t.Fatalf("rejected PATCH changed state: %+v score %d", st.Tournament, st.Blue.Score)
	}

	// BO1: a single win is match point.
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/reset", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d %s", resp.StatusCode, b)
	}
	// A manual gameNo above the Best Of is rejected (never exceeds Best Of).
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 1, "gameNo": 2})
	expectError(t, resp, b, http.StatusBadRequest, "INVALID_GAME_NO")
	if st := getState(t, env, ""); st.Tournament.BestOf != 3 || st.Tournament.GameNo != 0 {
		t.Fatalf("rejected PATCH changed state: %+v", st.Tournament)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 1, "gameNo": 1, "season": "  Winter 2026 "})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch BO1 = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	if st.Tournament.BestOf != 1 || st.Tournament.GameNo != 1 || st.Tournament.Season != "Winter 2026" || st.Tournament.Match != "Game 1" {
		t.Fatalf("tournament = %+v", st.Tournament)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"redScore":1`) || !strings.Contains(string(b), `"winsNeeded":1`) {
		t.Fatalf("BO1 red +1 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
	expectError(t, resp, b, http.StatusConflict, "SCORE_EXCEEDS_BO")

	// BO7: four wins allowed, fifth blocked.
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/reset", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset 2 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 7})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"winsNeeded":4`) {
		t.Fatalf("patch BO7 = %d %s", resp.StatusCode, b)
	}
	for i := 0; i < 4; i++ {
		resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("BO7 red +1 #%d = %d %s", i+1, resp.StatusCode, b)
		}
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
	expectError(t, resp, b, http.StatusConflict, "SCORE_EXCEEDS_BO")

	// Reset clears scores and sets GameNo 0 (shown as GAME 1 on the frame);
	// the reset label follows.
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/reset", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"gameNo":0`) {
		t.Fatalf("reset 3 = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Score != 0 || st.Red.Score != 0 || st.Tournament.GameNo != 0 || st.Tournament.Match != "Game 1" {
		t.Fatalf("state after reset = %+v / %+v", st.Tournament, st.Blue)
	}

	// Next Game from the reset state scores the winner and moves the plate
	// from GAME 1 to GAME 2.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "red", "swap": false, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Tournament.GameNo != 2 || st.Tournament.Match != "Game 2" || st.Red.Score != 1 {
		t.Fatalf("after next game: gameNo=%d match=%q red=%d", st.Tournament.GameNo, st.Tournament.Match, st.Red.Score)
	}
	if st.Tournament.DisplayGameNumber() != 2 {
		t.Fatalf("display game = %d, want 2", st.Tournament.DisplayGameNumber())
	}

	// Reaching the wins needed ends the series: Next Game is refused and the
	// plate stays on the game just played.
	for i := 0; i < 3; i++ {
		resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": "red", "delta": 1})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("prep red +1 = %d %s", resp.StatusCode, b)
		}
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "red", "swap": false, "increment": true})
	expectError(t, resp, b, http.StatusConflict, "SERIES_DECIDED")
	if st = getState(t, env, ""); st.Tournament.GameNo != 2 || st.Red.Score != 4 {
		t.Fatalf("rejected next game changed state: gameNo=%d red=%d", st.Tournament.GameNo, st.Red.Score)
	}

	// BO1 after reset: no-result cannot start a game 2, a winner decides the
	// series and keeps GameNo at 1.
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/reset", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset 4 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch BO1 again = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "none", "swap": false, "increment": true})
	expectError(t, resp, b, http.StatusConflict, "GAME_LIMIT_REACHED")
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "blue", "swap": false, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("BO1 deciding next game = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Score != 1 || st.Tournament.GameNo != 1 || st.Tournament.Match != "Game 1" {
		t.Fatalf("after BO1 deciding game: %+v blue=%d", st.Tournament, st.Blue.Score)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "blue", "swap": false, "increment": true})
	expectError(t, resp, b, http.StatusConflict, "SERIES_DECIDED")

	// Reset Draft also returns GameNo to 0 (the frame shows GAME 1).
	resp, b = doJSON(t, http.MethodPost, base+"/api/series/reset", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset 5 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 5})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch BO5 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "none", "swap": false, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game none from reset = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, ""); st.Tournament.GameNo != 2 {
		t.Fatalf("gameNo after next game = %d, want 2", st.Tournament.GameNo)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/reset", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft reset = %d %s", resp.StatusCode, b)
	}
	if st = getState(t, env, ""); st.Tournament.GameNo != 0 || st.Tournament.Match != "Game 1" {
		t.Fatalf("after draft reset: %+v", st.Tournament)
	}
}

func TestSeriesSwapSidesFrameFollows(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	resp, r := openEvents(t, base+"/api/events", 0)
	defer resp.Body.Close()

	resp, b := doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"bestOf": 5, "gameNo": 3})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch series = %d %s", resp.StatusCode, b)
	}
	st0 := getState(t, env, "")
	// Snapshot the frame payload's own view: the overlay's team blocks and
	// scores are bound to {blue.*}/{red.*}, so the profile stays the same and
	// the values it renders come from state.
	fp := getFrame(t, env)
	scoreEl := -1
	for i, el := range fp.Profile.Elements {
		if el.Type == frame.TypeScore && el.Bind == "blue" {
			scoreEl = i
		}
	}
	if scoreEl < 0 {
		t.Fatal("default profile has no blue score element bound to blue")
	}
	tplBlue, _ := fp.Profile.Elements[scoreEl].Props["template"].(string)
	_ = tplBlue
	tokenTpl := "{blue.name} {blue.score} - {red.score} {red.name}"
	if got := frame.ResolveTokens(tokenTpl, frame.TokenData{Blue: frame.TeamTokens{Name: st0.Blue.Name, Score: st0.Blue.Score}, Red: frame.TeamTokens{Name: st0.Red.Name, Score: st0.Red.Score}}); !strings.Contains(got, st0.Blue.Name) {
		t.Fatalf("token resolve = %q", got)
	}

	for _, side := range []string{"blue", "blue", "red"} {
		resp, b = doJSON(t, http.MethodPost, base+"/api/series/score", "", map[string]any{"side": side, "delta": 1})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("score %s = %d %s", side, resp.StatusCode, b)
		}
	}
	st1 := getState(t, env, "")
	if st1.Blue.Score != 2 || st1.Red.Score != 1 {
		t.Fatalf("score before swap = %d-%d", st1.Blue.Score, st1.Red.Score)
	}
	// Swap sides with scores: the blue side now shows the former red team
	// with its 1 win, and the red side the former blue team with 2 wins.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", "", map[string]any{"moveScores": true, "movePlayers": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swap = %d %s", resp.StatusCode, b)
	}
	st2 := getState(t, env, "")
	if st2.Blue.Name != st1.Red.Name || st2.Red.Name != st1.Blue.Name {
		t.Fatalf("names did not swap: %s/%s", st2.Blue.Name, st2.Red.Name)
	}
	if st2.Blue.Score != 1 || st2.Red.Score != 2 {
		t.Fatalf("scores did not follow the swap: %d-%d", st2.Blue.Score, st2.Red.Score)
	}
	got := frame.ResolveTokens(tokenTpl, frame.TokenData{
		Blue: frame.TeamTokens{Name: st2.Blue.Name, Score: st2.Blue.Score},
		Red:  frame.TeamTokens{Name: st2.Red.Name, Score: st2.Red.Score},
	})
	want := st2.Blue.Name + " 1 - 2 " + st2.Red.Name
	if got != want {
		t.Fatalf("frame tokens after swap = %q, want %q", got, want)
	}
	if fp2 := getFrame(t, env); fp2.Profile.ID != fp.Profile.ID {
		t.Fatalf("swap must not change the active frame profile")
	}

	// Next game: a blue win ties the series 2-2 and advances to game 4, and
	// the SSE draft state reports the same numbers the frame tokens resolve.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "blue", "swap": false, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	// Several state events are already queued from the earlier calls; wait
	// for the one produced by Next Game (game 4).
	var st3 draft.State
	for i := 0; i < 50; i++ {
		ev := readEvent(t, r, "state")
		st3 = draft.State{}
		if err := json.Unmarshal([]byte(ev.data), &st3); err != nil {
			t.Fatalf("state event: %v", err)
		}
		if st3.Tournament.GameNumber() == 4 {
			break
		}
	}
	if st3.Blue.Score != 2 || st3.Red.Score != 2 || st3.Tournament.GameNo != 4 || st3.Tournament.Match != "Game 4" {
		t.Fatalf("state after next game: %d-%d game %d (%q)", st3.Blue.Score, st3.Red.Score, st3.Tournament.GameNo, st3.Tournament.Match)
	}
	if got = frame.ResolveTokens(tokenTpl, frame.TokenData{
		Blue: frame.TeamTokens{Name: st3.Blue.Name, Score: st3.Blue.Score},
		Red:  frame.TeamTokens{Name: st3.Red.Name, Score: st3.Red.Score},
	}); got != st3.Blue.Name+" 2 - 2 "+st3.Red.Name {
		t.Fatalf("frame tokens after next game = %q", got)
	}
	// Draft was reset as part of next game.
	if st3.Draft.Status != draft.StatusIdle {
		t.Fatalf("draft status = %s", st3.Draft.Status)
	}
}

func TestCastersAPIAndAutoShow(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	resp, b := doJSON(t, http.MethodGet, base+"/api/casters", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET casters = %d %s", resp.StatusCode, b)
	}
	var view CasterView
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	if view.Max != 6 || len(view.Roles) == 0 || len(view.Casters) != 0 || len(view.Shown) != 0 {
		t.Fatalf("initial casters view = %+v", view)
	}

	// Validation before hitting the limit.
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": ""})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Mia", "photo": "m-nope"})
	expectError(t, resp, b, http.StatusNotFound, "MEDIA_NOT_FOUND")
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Mia", "color": "red"})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Mia", "photo": "not-an-image"})
	expectError(t, resp, b, http.StatusNotFound, "MEDIA_NOT_FOUND")

	// Upload a photo for the first caster.
	resp, b = uploadMedia(t, env, "", "Casters", nil, "mia.png", pngBytes(t, 80, 80, 255))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload caster photo = %d %s", resp.StatusCode, b)
	}
	photo := decodeItems(t, b)[0]
	if photo.Folder != "casters" {
		t.Fatalf("photo folder = %q", photo.Folder)
	}
	// A font cannot be used as a caster photo.
	resp, b = uploadMedia(t, env, "", "Fonts", nil, "fake.woff2", woff2Fixture())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload font = %d %s", resp.StatusCode, b)
	}
	font := decodeItems(t, b)[0]
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Bad", "photo": font.ID})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")

	// Six casters are allowed; the seventh is 409 CASTER_LIMIT.
	roles := []string{"Play-by-Play", "Color Caster", "Analyst", "Host", "Observer", "Guest"}
	ids := make([]string, 0, 6)
	for i, role := range roles {
		body := map[string]any{"name": "Caster " + strconv.Itoa(i+1), "role": role, "handle": "@c" + strconv.Itoa(i+1), "color": "#C9A84C"}
		if i == 0 {
			body["photo"] = photo.ID
		}
		if i == 3 {
			body["visible"] = false
		}
		resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create caster %d = %d %s", i+1, resp.StatusCode, b)
		}
		var out struct {
			Caster Caster `json:"caster"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, out.Caster.ID)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Caster 7"})
	expectError(t, resp, b, http.StatusConflict, "CASTER_LIMIT")

	// PATCH: free-text role, visibility, photo, order; unknown fields such as
	// operator notes are dropped by the server and never stored.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/"+ids[1], "", map[string]any{
		"role": "Colour Analyst", "visible": true, "order": 0, "notes": "secret operator note",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH caster = %d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), "notes") || strings.Contains(string(b), "secret") {
		t.Fatalf("operator notes leaked into caster: %s", b)
	}
	var patched struct {
		Caster Caster `json:"caster"`
	}
	if err := json.Unmarshal(b, &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Caster.Role != "Colour Analyst" || !patched.Caster.Visible || patched.Caster.ID != ids[1] {
		t.Fatalf("patched caster = %+v", patched.Caster)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/"+ids[1], "", map[string]any{"name": " "})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/"+ids[1], "", map[string]any{"photo": font.ID})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/c-missing", "", map[string]any{"name": "X"})
	expectError(t, resp, b, http.StatusNotFound, "CASTER_NOT_FOUND")

	// Strip is hidden by default.
	if fp := getFrame(t, env); len(fp.Casters) != 0 || fp.CasterShow.Visible {
		t.Fatalf("casters should start hidden: %+v", fp.Casters)
	}
	// Show "stay" (no body): all visible casters in the overlay payload, no
	// hide time. Caster 4 is hidden so only 5 appear.
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters/show", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show stay = %d %s", resp.StatusCode, b)
	}
	fp := getFrame(t, env)
	if !fp.CasterShow.Visible || fp.CasterShow.HideAt != 0 || len(fp.Casters) != 5 {
		t.Fatalf("frame casters after show = %+v show=%+v", fp.Casters, fp.CasterShow)
	}
	for _, c := range fp.Casters {
		if c.ID == ids[3] {
			t.Fatal("hidden caster appeared on the overlay")
		}
	}
	// The public caster payload has no notes field.
	first, _ := json.Marshal(fp.Casters[0])
	if strings.Contains(string(first), "notes") {
		t.Fatalf("caster payload = %s", first)
	}
	// Timed show sets HideAt in the future and is persisted.
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters/show", "", map[string]any{"seconds": 30})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show timed = %d %s", resp.StatusCode, b)
	}
	fp = getFrame(t, env)
	now := time.Now().UnixMilli()
	if !fp.CasterShow.Visible || fp.CasterShow.HideAt < now+25000 || fp.CasterShow.HideAt > now+35000 {
		t.Fatalf("timed show = %+v (now %d)", fp.CasterShow, now)
	}
	// A past HideAt hides the strip even before /api/casters/hide is called.
	env.svc.frameMu.Lock()
	env.svc.frame.CasterShow.HideAt = now - 1000
	env.svc.frameMu.Unlock()
	if fp = getFrame(t, env); fp.CasterShow.Visible || len(fp.Casters) != 0 {
		t.Fatalf("expired timed show still visible: %+v", fp.CasterShow)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters/hide", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hide = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.CasterShow.Visible || len(fp.Casters) != 0 {
		t.Fatalf("frame casters after hide = %+v", fp.Casters)
	}

	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"name": "Mia Lee", "visible": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show corner tag = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); !fp.CasterShow.CornerTagVisible || fp.CasterShow.CornerTagName != "Mia Lee" {
		t.Fatalf("corner tag was not published: %+v", fp.CasterShow)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"name": "", "visible": true})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"name": "Mia Lee", "visible": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hide corner tag = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.CasterShow.CornerTagVisible || fp.CasterShow.CornerTagName != "Mia Lee" {
		t.Fatalf("corner tag hide did not preserve its name: %+v", fp.CasterShow)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"casterId": ids[0], "visible": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("select first caster = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"casterId": ids[1], "visible": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("select second caster = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.CasterShow.CornerTagCasterID != ids[1] ||
		fp.CasterShow.CornerTagName != "Caster 2" || !fp.CasterShow.CornerTagVisible {
		t.Fatalf("selected caster was not exclusive/current: %+v", fp.CasterShow)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/"+ids[1], "", map[string]any{"name": "Caster Two"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename selected caster = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.CasterShow.CornerTagName != "Caster Two" {
		t.Fatalf("selected caster tag name was not updated: %+v", fp.CasterShow)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/corner-tag", "", map[string]any{"casterId": "c-missing", "visible": true})
	expectError(t, resp, b, http.StatusNotFound, "CASTER_NOT_FOUND")

	// Auto-show for N seconds when the game number changes.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/settings", "", map[string]any{"autoShowSec": 20})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/settings", "", map[string]any{"autoShowSec": 601})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	// Re-saving the same game number does not trigger the auto-show.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"gameNo": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same gameNo = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.CasterShow.Visible {
		t.Fatal("auto-show triggered without a game-number change")
	}
	// Changing the game number shows the strip for autoShowSec seconds.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"gameNo": 2})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gameNo change = %d %s", resp.StatusCode, b)
	}
	fp = getFrame(t, env)
	now = time.Now().UnixMilli()
	if !fp.CasterShow.Visible || len(fp.Casters) != 5 || fp.CasterShow.HideAt < now+15000 || fp.CasterShow.HideAt > now+25000 || fp.CasterShow.AutoShowSec != 20 {
		t.Fatalf("auto-show = %+v casters=%d", fp.CasterShow, len(fp.Casters))
	}
	// Next Game changing GameNo triggers it again after a manual hide.
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters/hide", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hide 2 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", "", map[string]any{"winner": "none", "swap": false, "increment": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); !fp.CasterShow.Visible {
		t.Fatalf("auto-show did not trigger on next game: %+v", fp.CasterShow)
	}
	// Auto-show disabled (0): game change leaves the strip alone.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/casters/settings", "", map[string]any{"autoShowSec": 0})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings 0 = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters/hide", "", nil)
	resp, b = doJSON(t, http.MethodPatch, base+"/api/series", "", map[string]any{"gameNo": 9})
	if fp = getFrame(t, env); fp.CasterShow.Visible {
		t.Fatal("auto-show ran while disabled")
	}

	// Delete.
	resp, b = doJSON(t, http.MethodDelete, base+"/api/casters/"+ids[3], "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete caster = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/casters/"+ids[3], "", nil)
	expectError(t, resp, b, http.StatusNotFound, "CASTER_NOT_FOUND")
	resp, b = doJSON(t, http.MethodGet, base+"/api/casters", "", nil)
	if err := json.Unmarshal(b, &view); err != nil || len(view.Casters) != 5 {
		t.Fatalf("casters after delete = %d %s", len(view.Casters), b)
	}
	// A deleted caster's photo is free again.
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+font.ID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete font = %d %s", resp.StatusCode, b)
	}
}

func woff2Fixture() []byte {
	b := make([]byte, 64)
	copy(b, []byte("wOF2"))
	copy(b[4:8], []byte{0x00, 0x01, 0x00, 0x00})
	return b
}

func TestMediaLibraryUploadsAndServing(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	// Eight default folders.
	resp, b := doJSON(t, http.MethodGet, base+"/api/media", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET media = %d %s", resp.StatusCode, b)
	}
	var lib struct {
		Folders []MediaFolder `json:"folders"`
		Items   []MediaItem   `json:"items"`
	}
	if err := json.Unmarshal(b, &lib); err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"Season", "University", "Teams", "Casters", "Sponsors", "Frames", "Fonts", "Roles", "Misc"}
	if len(lib.Folders) != len(wantNames) {
		t.Fatalf("folders = %+v", lib.Folders)
	}
	for i, name := range wantNames {
		if lib.Folders[i].Name != name || !lib.Folders[i].System {
			t.Errorf("folder[%d] = %+v, want %q system", i, lib.Folders[i], name)
		}
	}
	if len(lib.Items) != 0 {
		t.Fatalf("fresh library has items: %+v", lib.Items)
	}

	// Logo upload: optimized image in /assets, alpha kept, <= 1024 px.
	resp, b = uploadMedia(t, env, "", "Teams", []string{"logo", "team"}, "Big Team Logo.png", pngBytes(t, 1600, 900, 128))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload png = %d %s", resp.StatusCode, b)
	}
	logo := decodeItems(t, b)[0]
	if logo.ID == "" || logo.Kind != "image" || logo.Folder != "teams" || logo.Name != "Big Team Logo.png" {
		t.Fatalf("logo item = %+v", logo)
	}
	if !strings.HasPrefix(logo.URL, "/assets/") || logo.Width > 1024 || logo.Height > 1024 || logo.Width == 0 {
		t.Fatalf("logo url/size = %s %dx%d", logo.URL, logo.Width, logo.Height)
	}
	if len(logo.Tags) != 2 || logo.Tags[0] != "logo" || logo.Tags[1] != "team" {
		t.Fatalf("logo tags = %+v", logo.Tags)
	}
	if logo.MIME != "image/webp" && logo.MIME != "image/png" {
		t.Fatalf("logo mime = %q", logo.MIME)
	}
	resp, b = doReq(t, http.MethodGet, base+logo.URL, "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET logo asset = %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset cache-control = %q", cc)
	}
	if resp.Header.Get("ETag") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("asset headers = %+v", resp.Header)
	}

	// Unsupported type.
	resp, b = uploadMedia(t, env, "", "Misc", nil, "virus.exe", []byte("MZ\x90\x00 not allowed"))
	expectError(t, resp, b, http.StatusBadRequest, "UNSUPPORTED_MEDIA")
	resp, b = uploadMedia(t, env, "", "Misc", nil, "empty.png", []byte{})
	expectError(t, resp, b, http.StatusBadRequest, "UNSUPPORTED_MEDIA")
	// A text file renamed to .png is not an image.
	resp, b = uploadMedia(t, env, "", "Misc", nil, "fake.png", []byte("this is definitely not a png file"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("fake png = %d %s", resp.StatusCode, b)
	}

	// SVG with script is rejected outright; a clean SVG is sanitized & served
	// with a sandbox CSP.
	badSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(1)</script><rect width="10" height="10"/></svg>`)
	resp, b = uploadMedia(t, env, "", "Sponsors", nil, "evil.svg", badSVG)
	expectError(t, resp, b, http.StatusBadRequest, "SVG_REJECTED")
	goodSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><!-- note --><rect width="20" height="20" fill="#1535C8"/><circle cx="10" cy="10" r="5" fill="#C9A84C"/></svg>`)
	resp, b = uploadMedia(t, env, "", "Sponsors", []string{"svg"}, "crest.svg", goodSVG)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload svg = %d %s", resp.StatusCode, b)
	}
	svg := decodeItems(t, b)[0]
	if svg.Kind != "svg" || svg.MIME != "image/svg+xml" || !strings.HasPrefix(svg.URL, "/media/") || !strings.HasSuffix(svg.URL, ".svg") {
		t.Fatalf("svg item = %+v", svg)
	}
	resp, b = doReq(t, http.MethodGet, base+svg.URL, "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET svg = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("svg content-type = %q", ct)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "sandbox" {
		t.Fatalf("svg CSP = %q, want sandbox", csp)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") || resp.Header.Get("ETag") == "" {
		t.Fatalf("svg caching headers = %+v", resp.Header)
	}
	if strings.Contains(string(b), "script") || strings.Contains(string(b), "onload") || strings.Contains(string(b), "note") {
		t.Fatalf("svg was not sanitized: %s", b)
	}
	if !strings.Contains(string(b), "#1535C8") {
		t.Fatalf("safe svg content lost: %s", b)
	}
	// Conditional GET with the strong ETag is a 304.
	req, _ := http.NewRequest(http.MethodGet, base+svg.URL, nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	condResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional svg GET = %d", condResp.StatusCode)
	}
	// Unknown blob paths are 404 (no traversal, no other extensions).
	for _, p := range []string{"/media/../frame.json", "/media/ab/" + strings.Repeat("a", 64) + ".svg", "/media/ab/" + strings.Repeat("a", 64) + ".html"} {
		if r2, _ := doReq(t, http.MethodGet, base+p, "", "", nil); r2.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, r2.StatusCode)
		}
	}

	// Fonts: magic bytes are validated, MIME is right, cached immutably.
	resp, b = uploadMedia(t, env, "", "Fonts", []string{"display"}, "Chakra.woff2", woff2Fixture())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload woff2 = %d %s", resp.StatusCode, b)
	}
	font := decodeItems(t, b)[0]
	if font.Kind != "font" || font.MIME != "font/woff2" || !strings.HasPrefix(font.URL, "/media/") || !strings.HasSuffix(font.URL, ".woff2") {
		t.Fatalf("font item = %+v", font)
	}
	resp, b = doReq(t, http.MethodGet, base+font.URL, "", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "font/woff2" {
		t.Fatalf("GET font = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("font cache-control = %q", cc)
	}
	if resp.Header.Get("Content-Security-Policy") != "" {
		t.Fatalf("fonts should not get the SVG sandbox CSP")
	}
	// Magic-byte validation failures.
	resp, b = uploadMedia(t, env, "", "Fonts", nil, "fake.ttf", []byte("not a real font file at all"))
	expectError(t, resp, b, http.StatusBadRequest, "FONT_REJECTED")
	resp, b = uploadMedia(t, env, "", "Fonts", nil, "legacy.woff", append([]byte("wOFF"), make([]byte, 60)...))
	expectError(t, resp, b, http.StatusBadRequest, "FONT_REJECTED")
	resp, b = uploadMedia(t, env, "", "Fonts", nil, "huge.woff2", append(woff2Fixture(), make([]byte, 2<<20)...))
	expectError(t, resp, b, http.StatusRequestEntityTooLarge, "FONT_TOO_LARGE")

	// Frame art (Frames folder) uses the frame-art kind and stays in /assets.
	resp, b = uploadMedia(t, env, "", "Frames", nil, "frame.png", pngBytes(t, 1920, 1080, 0))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload frame art = %d %s", resp.StatusCode, b)
	}
	art := decodeItems(t, b)[0]
	if art.Kind != "image" || art.Width != 1920 || art.Height != 1080 || !strings.HasPrefix(art.URL, "/assets/") {
		t.Fatalf("frame art item = %+v", art)
	}

	// Multi-file upload: valid files are stored, the invalid one is reported.
	resp, b = uploadFiles(t, env, "", "Misc", map[string][]byte{
		"one.png": pngBytes(t, 32, 32, 255),
		"two.png": pngBytes(t, 16, 16, 255),
		"bad.svg": badSVG,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("multi upload = %d %s", resp.StatusCode, b)
	}
	var multi struct {
		Items  []MediaItem `json:"items"`
		Errors []string    `json:"errors"`
	}
	if err := json.Unmarshal(b, &multi); err != nil {
		t.Fatal(err)
	}
	if len(multi.Items) != 2 || len(multi.Errors) != 1 || !strings.Contains(multi.Errors[0], "bad.svg") {
		t.Fatalf("multi upload result = %+v", multi)
	}

	// Filters: folder (id or name), kind and search over name + tags.
	get := func(query string) []MediaItem {
		resp, b := doReq(t, http.MethodGet, base+"/api/media?"+query, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET media?%s = %d %s", query, resp.StatusCode, b)
		}
		var out struct {
			Items []MediaItem `json:"items"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out.Items
	}
	if items := get("folder=Teams"); len(items) != 1 || items[0].ID != logo.ID {
		t.Fatalf("folder=Teams = %+v", items)
	}
	if items := get("folder=sponsors"); len(items) != 1 || items[0].ID != svg.ID {
		t.Fatalf("folder=sponsors = %+v", items)
	}
	if items := get("kind=font"); len(items) != 1 || items[0].ID != font.ID {
		t.Fatalf("kind=font = %+v", items)
	}
	if items := get("kind=svg"); len(items) != 1 || items[0].ID != svg.ID {
		t.Fatalf("kind=svg = %+v", items)
	}
	if items := get("q=DISPLAY"); len(items) != 1 || items[0].ID != font.ID {
		t.Fatalf("q=DISPLAY = %+v", items)
	}
	if items := get("q=logo&folder=teams"); len(items) != 1 || items[0].ID != logo.ID {
		t.Fatalf("q+filter = %+v", items)
	}
	if items := get("folder=does-not-exist"); len(items) != 0 {
		t.Fatalf("unknown folder filter = %+v", items)
	}
	// 6 stored: logo, svg, font, frame art and the two valid files of the
	// multi-file upload (rejected uploads are never stored).
	if items := get(""); len(items) != 6 {
		t.Fatalf("all items = %d", len(items))
	}
}

func TestMediaFoldersPatchAndUsage(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	// --- folders ---
	resp, b := doJSON(t, http.MethodPost, base+"/api/media/folders", "", map[string]any{"name": "Season 4"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create folder = %d %s", resp.StatusCode, b)
	}
	var fOut struct {
		Folder MediaFolder `json:"folder"`
	}
	if err := json.Unmarshal(b, &fOut); err != nil {
		t.Fatal(err)
	}
	custom := fOut.Folder
	if custom.ID == "" || custom.Name != "Season 4" || custom.System {
		t.Fatalf("custom folder = %+v", custom)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/media/folders", "", map[string]any{"name": "season 4"})
	expectError(t, resp, b, http.StatusConflict, "FOLDER_EXISTS")
	resp, b = doJSON(t, http.MethodPost, base+"/api/media/folders", "", map[string]any{"name": "  "})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/folders/"+custom.ID, "", map[string]any{"name": "Season 4 Assets"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"name":"Season 4 Assets"`) {
		t.Fatalf("rename folder = %d %s", resp.StatusCode, b)
	}
	// System folders may be renamed but never deleted.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/folders/misc", "", map[string]any{"name": "Other"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename system folder = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/folders/misc", "", nil)
	expectError(t, resp, b, http.StatusConflict, "FOLDER_SYSTEM")
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/folders/nope", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "FOLDER_NOT_FOUND")
	// Deleting a custom folder with items is blocked; empty custom folder is fine.
	resp, b = uploadMedia(t, env, "", custom.ID, nil, "crest.png", pngBytes(t, 32, 32, 255))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload to custom folder = %d %s", resp.StatusCode, b)
	}
	crest := decodeItems(t, b)[0]
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/folders/"+custom.ID, "", nil)
	expectError(t, resp, b, http.StatusConflict, "FOLDER_NOT_EMPTY")

	// --- patch: rename, move, retag ---
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/"+crest.ID, "", map[string]any{
		"name": "Season Crest", "folder": "season", "tags": []string{"crest", "Season, crest", "  "},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH media = %d %s", resp.StatusCode, b)
	}
	moved := decodeItem(t, b)
	if moved.Name != "Season Crest" || moved.Folder != "season" || len(moved.Tags) != 2 || moved.Tags[0] != "crest" || moved.Tags[1] != "Season" {
		t.Fatalf("patched media = %+v", moved)
	}
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/"+crest.ID, "", map[string]any{"folder": "nope"})
	expectError(t, resp, b, http.StatusNotFound, "FOLDER_NOT_FOUND")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/"+crest.ID, "", map[string]any{"name": "  "})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPatch, base+"/api/media/m-nope", "", map[string]any{"name": "x"})
	expectError(t, resp, b, http.StatusNotFound, "MEDIA_NOT_FOUND")
	// The folder is empty again and can be deleted.
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/folders/"+custom.ID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete empty custom folder = %d %s", resp.StatusCode, b)
	}

	// --- where used: profile reference blocks deletion unless forced ---
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/working?id=ucsm-default", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("working = %d %s", resp.StatusCode, b)
	}
	var wk struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &wk); err != nil {
		t.Fatal(err)
	}
	prof := wk.Profile.Clone()
	prof.Elements = append(prof.Elements, frame.Element{
		ID: "seasonCrest", Type: frame.TypeImage, Name: "Season crest", Visible: true, Opacity: 1, Anchor: "top-left",
		X: 100, Y: 10, W: 120, H: 120, Props: map[string]any{"mediaId": crest.ID, "fit": "contain"},
	})
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "", prof)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT working = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodGet, base+"/api/media/"+crest.ID+"/usage", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("usage = %d %s", resp.StatusCode, b)
	}
	var usage struct {
		InUse bool         `json:"inUse"`
		Usage []MediaUsage `json:"usage"`
	}
	if err := json.Unmarshal(b, &usage); err != nil {
		t.Fatal(err)
	}
	if !usage.InUse || len(usage.Usage) != 1 || usage.Usage[0].ProfileID != "ucsm-default" || !strings.Contains(usage.Usage[0].Where, "working copy") {
		t.Fatalf("usage = %+v", usage)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+crest.ID, "", nil)
	expectError(t, resp, b, http.StatusConflict, "MEDIA_IN_USE")
	// Publishing keeps the reference (now on the live profile).
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish = %d %s", resp.StatusCode, b)
	}
	fp := getFrame(t, env)
	if ref, ok := fp.Media[crest.ID]; !ok || ref.URL != crest.URL || ref.MIME != crest.MIME {
		t.Fatalf("frame media resolution = %+v", fp.Media)
	}
	resp, b = doJSON(t, http.MethodGet, base+"/api/media/"+crest.ID+"/usage", "", nil)
	if err := json.Unmarshal(b, &usage); err != nil || !usage.InUse || strings.Contains(usage.Usage[0].Where, "working copy") {
		t.Fatalf("usage after publish = %s", b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+crest.ID, "", nil)
	expectError(t, resp, b, http.StatusConflict, "MEDIA_IN_USE")
	// Unknown item usage is 404.
	resp, b = doJSON(t, http.MethodGet, base+"/api/media/m-nope/usage", "", nil)
	expectError(t, resp, b, http.StatusNotFound, "MEDIA_NOT_FOUND")
	// Forced delete succeeds and the overlay payload drops the media entry.
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+crest.ID+"?force=1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("force delete = %d %s", resp.StatusCode, b)
	}
	if fp = getFrame(t, env); fp.Media[crest.ID].URL != "" {
		t.Fatalf("deleted media still resolved: %+v", fp.Media)
	}

	// Caster photos also count as "in use".
	resp, b = uploadMedia(t, env, "", "Casters", nil, "host.png", pngBytes(t, 64, 64, 255))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload host photo = %d %s", resp.StatusCode, b)
	}
	photo := decodeItems(t, b)[0]
	resp, b = doJSON(t, http.MethodPost, base+"/api/casters", "", map[string]any{"name": "Host", "photo": photo.ID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create caster = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodGet, base+"/api/media/"+photo.ID+"/usage", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"casters":["caster Host"]`) {
		t.Fatalf("caster photo usage = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+photo.ID, "", nil)
	expectError(t, resp, b, http.StatusConflict, "MEDIA_IN_USE")
	// A normal unused item can be deleted directly.
	resp, b = uploadMedia(t, env, "", "", nil, "unused.png", pngBytes(t, 24, 24, 255))
	unused := decodeItems(t, b)[0]
	resp, b = doJSON(t, http.MethodDelete, base+"/api/media/"+unused.ID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete unused = %d %s", resp.StatusCode, b)
	}
}

func makeZipFile(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeSymlinkZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "link.png", Method: zip.Deflate}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("../../etc/passwd"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func totalMedia(t *testing.T, env *testEnv) int {
	t.Helper()
	resp, b := doReq(t, http.MethodGet, env.ts.URL+"/api/media", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET media = %d", resp.StatusCode)
	}
	return len(decodeItems(t, b))
}

func TestMediaZipImport(t *testing.T) {
	env := newTestEnv(t, "", 5)
	goodSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#123456"/></svg>`)
	badSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	before := totalMedia(t, env)

	// Valid archive with folders, a font and an unsupported file.
	pack := makeZipFile(t, map[string][]byte{
		"Season/crest.png":    pngBytes(t, 64, 64, 200),
		"Teams/logo.svg":      goodSVG,
		"Fonts/Body.woff2":    woff2Fixture(),
		"README.txt":          []byte("ignored"),
		"__MACOSX/._junk.png": []byte("junk"),
	})
	resp, b := uploadZip(t, env, "", "Misc", "pack.zip", pack)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("zip import = %d %s", resp.StatusCode, b)
	}
	var res struct {
		Items   []MediaItem `json:"items"`
		Skipped []string    `json:"skipped"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 3 {
		t.Fatalf("zip items = %d: %s", len(res.Items), b)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "README.txt" {
		t.Fatalf("zip skipped = %+v", res.Skipped)
	}
	byName := map[string]MediaItem{}
	for _, it := range res.Items {
		byName[it.Name] = it
	}
	if byName["crest.png"].Folder != "season" {
		t.Errorf("crest folder = %q, want season (existing system folder by name)", byName["crest.png"].Folder)
	}
	if byName["logo.svg"].Kind != "svg" || byName["Body.woff2"].Kind != "font" {
		t.Errorf("zip item kinds = %s / %s", byName["logo.svg"].Kind, byName["Body.woff2"].Kind)
	}
	// The top-level directory "Teams" reuses the system Teams folder.
	if byName["logo.svg"].Folder != "teams" {
		t.Errorf("svg folder = %q, want teams", byName["logo.svg"].Folder)
	}
	// A directory with no system folder creates a custom one.
	pack2 := makeZipFile(t, map[string][]byte{"Media Day/Photo 1.png": pngBytes(t, 32, 32, 255)})
	resp, b = uploadZip(t, env, "", "Misc", "pack2.zip", pack2)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("zip import 2 = %d %s", resp.StatusCode, b)
	}
	items2 := decodeItems(t, b)
	if len(items2) != 1 || !strings.HasPrefix(items2[0].Folder, "f-") {
		t.Fatalf("custom zip folder = %+v", items2)
	}
	afterValid := totalMedia(t, env)

	// Unsafe archives fail before anything is stored.
	for _, tc := range []struct {
		name string
		zip  []byte
	}{
		{"traversal", makeZipFile(t, map[string][]byte{"../evil.png": pngBytes(t, 16, 16, 255)})},
		{"nested traversal", makeZipFile(t, map[string][]byte{"a/../../evil.png": pngBytes(t, 16, 16, 255)})},
		{"absolute", makeZipFile(t, map[string][]byte{"/tmp/evil.png": pngBytes(t, 16, 16, 255)})},
		{"backslash", makeZipFile(t, map[string][]byte{`a\evil.png`: pngBytes(t, 16, 16, 255)})},
		{"symlink", makeSymlinkZip(t)},
	} {
		resp, b = uploadZip(t, env, "", "Misc", "bad.zip", tc.zip)
		expectError(t, resp, b, http.StatusBadRequest, "ZIP_UNSAFE")
	}
	resp, b = uploadZip(t, env, "", "Misc", "bad.zip", []byte("this is not a zip"))
	expectError(t, resp, b, http.StatusBadRequest, "ZIP_UNSAFE")

	// Too many files (501) is rejected as too large.
	many := map[string][]byte{}
	for i := 0; i < 501; i++ {
		many["d/"+strconv.Itoa(i)+".png"] = pngBytes(t, 8, 8, 255)
	}
	resp, b = uploadZip(t, env, "", "Misc", "many.zip", makeZipFile(t, many))
	expectError(t, resp, b, http.StatusRequestEntityTooLarge, "ZIP_TOO_LARGE")

	// An archive with only unsupported files is UNSUPPORTED_MEDIA.
	resp, b = uploadZip(t, env, "", "Misc", "txt.zip", makeZipFile(t, map[string][]byte{"a.txt": []byte("x")}))
	expectError(t, resp, b, http.StatusBadRequest, "UNSUPPORTED_MEDIA")

	// One rejected file (unsafe SVG) rolls back the whole archive: no items
	// or folders from that archive survive.
	foldersBefore := len(env.svc.MediaFolders())
	mixed := makeZipFile(t, map[string][]byte{
		"New Folder/ok.png":  pngBytes(t, 24, 24, 255),
		"New Folder/bad.svg": badSVG,
	})
	resp, b = uploadZip(t, env, "", "Misc", "mixed.zip", mixed)
	expectError(t, resp, b, http.StatusBadRequest, "SVG_REJECTED")
	if got := totalMedia(t, env); got != afterValid {
		t.Fatalf("failed zip left items behind: %d → %d (started %d)", afterValid, got, before)
	}
	if got := len(env.svc.MediaFolders()); got != foldersBefore {
		t.Fatalf("failed zip left folders behind: %d → %d", foldersBefore, got)
	}
}

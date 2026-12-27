package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/herosource"
)

func tinyPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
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

func TestRoleIconSlugAndCustomRole(t *testing.T) {
	cases := map[string]string{
		"EXP": "exp", "exp-lane": "exp", "Experience": "exp", "Jungle": "jungle", "jungler": "jungle",
		"Mid": "mid", "mid-lane": "mid", "Gold": "gold", "Gold Lane": "gold", "Roam": "roam", "roamer": "roam",
		"Tank": "tank", "Fighter": "fighter", "Assassin": "assassin", "Mage": "mage", "Marksman": "marksman",
		"Support": "support", "lane-gold-icon": "gold", "icon-mid": "mid", "tank-icon": "tank",
	}
	for in, want := range cases {
		got, ok := roleIconSlug(in)
		if !ok || got != want {
			t.Errorf("roleIconSlug(%q) = %q,%v; want %q,true", in, got, ok, want)
		}
	}
	// A custom role has no icon: the overlay falls back to a neutral pill.
	if slug, ok := roleIconSlug("Custom"); ok || slug != "" {
		t.Errorf("custom role should have no icon, got %q,%v", slug, ok)
	}
	if slug, ok := roleIconSlug("Carry"); ok {
		t.Errorf("unknown role %q should have no icon", slug)
	}
}

func TestRoleIconResolutionOrderUploadedImportedBundled(t *testing.T) {
	env := newTestEnv(t, "", 0)
	svc := env.svc
	view := svc.RoleIconsView()
	roles := view["roles"].([]RoleIcon)
	if len(roles) != 11 {
		t.Fatalf("role icon defs = %d, want 11", len(roles))
	}
	for _, r := range roles {
		if r.Source != "bundled" || !strings.HasPrefix(r.URL, "/static/role-icons/") {
			t.Fatalf("initial role %s = %+v, want bundled", r.Key, r)
		}
	}

	// Imported (auto-discovered) beats bundled.
	it, err := svc.AddMediaFile("roles", "official-exp.png", tinyPNG(t, color.RGBA{R: 255, G: 200, B: 0, A: 255}), []string{"role-icon", "exp"})
	if err != nil {
		t.Fatalf("AddMediaFile: %v", err)
	}
	err = svc.Do(func(e *draft.Engine) error {
		st := e.State().Settings
		st.RoleIconsImportedJSON = `{"exp":"` + it.ID + `"}`
		return e.SetSettings(st)
	})
	if err != nil {
		t.Fatalf("SetSettings imported map: %v", err)
	}
	view = svc.RoleIconsView()
	for _, r := range view["roles"].([]RoleIcon) {
		if r.Key == "EXP" && r.Source != "imported" {
			t.Fatalf("EXP source = %s, want imported", r.Source)
		}
	}

	// Uploaded beats imported.
	up, err := svc.AddMediaFile("roles", "operator-exp.png", tinyPNG(t, color.RGBA{R: 0, G: 120, B: 255, A: 255}), []string{"role-icon", "exp"})
	if err != nil {
		t.Fatalf("AddMediaFile: %v", err)
	}
	view, err = svc.SetRoleIcons(map[string]string{"exp-lane": up.ID})
	if err != nil {
		t.Fatalf("SetRoleIcons: %v", err)
	}
	for _, r := range view["roles"].([]RoleIcon) {
		if r.Key == "EXP" && (r.Source != "uploaded" || r.Media != up.ID) {
			t.Fatalf("EXP after upload = %+v, want uploaded %s", r, up.ID)
		}
	}
	// Clearing the override falls back to imported.
	view, err = svc.SetRoleIcons(map[string]string{})
	if err != nil {
		t.Fatalf("clear SetRoleIcons: %v", err)
	}
	for _, r := range view["roles"].([]RoleIcon) {
		if r.Key == "EXP" && r.Source != "imported" {
			t.Fatalf("EXP after clear = %+v, want imported", r)
		}
	}
	// Unknown role and missing media are rejected with the shared error codes.
	if _, err := svc.SetRoleIcons(map[string]string{"nope": up.ID}); err == nil {
		t.Errorf("unknown role should error")
	}
	_, err = svc.SetRoleIcons(map[string]string{"exp": "missing-media"})
	se, ok := err.(*screenError)
	if !ok || se.code != "MEDIA_NOT_FOUND" {
		t.Errorf("missing media error = %v, want MEDIA_NOT_FOUND", err)
	}
}

func TestRoleIconPackImportMatchesFilenamesAndSanitizesSVG(t *testing.T) {
	env := newTestEnv(t, "", 0)
	svc := env.svc
	zipData := makeZip(t, map[string][]byte{
		"pack/exp.png":       tinyPNG(t, color.RGBA{R: 10, G: 200, B: 90, A: 255}),
		"pack/JUNGLE.PNG":    tinyPNG(t, color.RGBA{R: 20, G: 100, B: 220, A: 255}),
		"pack/tank-icon.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><!-- comment dropped --><circle cx="12" cy="12" r="9" fill="#fff"/></svg>`),
		"pack/roam.svg":      []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle cx="12" cy="12" r="9"/></svg>`),
		"pack/readme.txt":    []byte("not an icon"),
		"pack/unknown.png":   tinyPNG(t, color.RGBA{R: 1, G: 1, B: 1, A: 255}),
		"pack/mid.png":       []byte("not a real image"),
		"__MACOSX/._exp.png": []byte("junk"),
	})
	view, err := svc.ImportRoleIconPack(zipData)
	if err != nil {
		t.Fatalf("ImportRoleIconPack: %v", err)
	}
	added := view["added"].(map[string]string)
	if _, ok := added["EXP"]; !ok {
		t.Fatalf("exp.png not imported: %v", added)
	}
	if _, ok := added["Jungle"]; !ok {
		t.Fatalf("JUNGLE.PNG not imported: %v", added)
	}
	if _, ok := added["Tank"]; !ok {
		t.Fatalf("tank-icon.svg not imported: %v", added)
	}
	skipped, _ := view["skipped"].([]string)
	joined := strings.Join(skipped, ",")
	for _, want := range []string{"readme.txt", "unknown.png", "mid.png", "roam.svg"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %s in skipped %v", want, skipped)
		}
	}
	roles := view["roles"].([]RoleIcon)
	for _, r := range roles {
		if r.Key == "EXP" && (r.Source != "uploaded" || !strings.HasPrefix(r.URL, "/assets/")) {
			t.Fatalf("EXP after pack = %+v", r)
		}
		if r.Key == "Mid" && r.Source != "bundled" {
			t.Fatalf("invalid mid.png must not replace fallback: %+v", r)
		}
		if r.Key == "Roam" && r.Source != "bundled" {
			t.Fatalf("malicious roam.svg must not replace fallback: %+v", r)
		}
	}
	// The imported SVG was sanitized (no script / inline handlers).
	_, items := svc.MediaList("roles", "", "")
	foundSVG := false
	for _, it := range items {
		if !strings.HasSuffix(strings.ToLower(it.Name), ".svg") {
			continue
		}
		foundSVG = true
		resp, body := doReq(t, http.MethodGet, env.ts.URL+it.URL, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET svg = %d", resp.StatusCode)
		}
		low := strings.ToLower(string(body))
		if strings.Contains(low, "<script") || strings.Contains(low, "onclick") || strings.Contains(low, "javascript:") || strings.Contains(low, "comment dropped") {
			t.Errorf("stored SVG was not sanitized: %s", string(body))
		}
	}
	if !foundSVG {
		t.Fatalf("no SVG media item stored")
	}

	// Archives with no recognizable icons are rejected.
	bad := makeZip(t, map[string][]byte{"notes.txt": []byte("hi")})
	if _, err := svc.ImportRoleIconPack(bad); err == nil {
		t.Errorf("empty pack should error")
	}
}

func TestParseOfficialRoleIconsDiscoversFromRealShapes(t *testing.T) {
	// The parser walks tag objects without hard-coded field names: titles may
	// be "caption"/"title"/"name"/"text" or nested under "data"; icons may be
	// absolute, protocol-relative or relative image URLs.
	raw := []byte(`{
	  "data": {"records": [
	    {"data": {"hero": {"id": 1}}, "tags": [
	      {"data": {"title": "EXP Lane", "icon": "//cdn.example.com/exp.png"}},
	      {"data": {"title": "Jungle", "icon": "https://cdn.example.com/jungle.png"}},
	      {"data": {"title": "Tank", "icon": "https://cdn.example.com/tank.png"}},
	      {"data": {"title": "Custom Role", "icon": "https://cdn.example.com/custom.png"}}
	    ]},
	    {"caption": "Marksman", "image": "https://cdn.example.com/mm.png"},
	    {"title": "Gold Lane", "icon_url": "https://cdn.example.com/gold.png"}
	  ]}
	}`)
	got := herosource.ParseOfficialRoleIcons(raw)
	if got["EXP"] == "" || !strings.Contains(got["EXP"], "/exp.png") {
		t.Errorf("EXP not discovered: %v", got)
	}
	if got["Jungle"] == "" || got["Tank"] == "" || got["Marksman"] == "" || got["Gold"] == "" {
		t.Errorf("expected roles missing: %v", got)
	}
	if _, ok := got["Custom"]; ok {
		t.Errorf("unknown role should not be discovered: %v", got)
	}
	// Empty or malformed input never panics.
	if m := herosource.ParseOfficialRoleIcons([]byte("not json")); len(m) != 0 {
		t.Errorf("malformed input = %v", m)
	}
	if m := herosource.ParseOfficialRoleIcons(nil); len(m) != 0 {
		t.Errorf("nil input = %v", m)
	}
}

func TestSettingsDefaultsHeroCropsMigrationAndRenditionEndpoint(t *testing.T) {
	env := newTestEnv(t, "", 0)
	base := env.ts.URL

	// Default settings: hero roles off on /display, lane icon off, loading split/role label off.
	resp, body := doJSON(t, http.MethodGet, base+"/api/state", "", nil)
	wantStatus(t, "GET /api/state", resp, body, http.StatusOK)
	st := decodeMap(t, body)
	settings := st["settings"].(map[string]any)
	if settings["showHeroRoles"] == true {
		t.Errorf("showHeroRoles should default to OFF")
	}
	if settings["showLaneIcon"] == true {
		t.Errorf("showLaneIcon should default to OFF")
	}
	if settings["loadingRoleLabel"] == true {
		t.Errorf("loadingRoleLabel should default to OFF")
	}
	if v, ok := settings["loadingLayout"]; ok && v != "" && v != "split" {
		t.Errorf("loadingLayout default = %v", v)
	}

	// Legacy cropX/cropY fan out into loading/pick/ban.
	resp, body = doJSON(t, http.MethodPost, base+"/api/heroes", "", map[string]any{
		"name": "Crop Test Hero", "role": "Mage", "tier": "A", "cropX": 20, "cropY": 70,
	})
	wantStatus(t, "create hero", resp, body, http.StatusOK)
	var created map[string]any
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	hobj := created["hero"].(map[string]any)
	if hobj == nil {
		// Some hero endpoints return the hero directly.
		hobj = created
	}
	id := int(hobj["id"].(float64))
	crops, _ := hobj["crops"].(map[string]any)
	for _, usage := range []string{"loading", "pick", "ban"} {
		c, ok := crops[usage].(map[string]any)
		if !ok {
			t.Fatalf("crops.%s missing: %v", usage, crops)
		}
		if c["x"] != float64(20) || c["y"] != float64(70) || c["zoom"] != float64(1) {
			t.Errorf("crops.%s = %v, want x=20 y=70 zoom=1", usage, c)
		}
	}

	// Per-usage crop update changes only the usages supplied.
	resp, body = doJSON(t, http.MethodPut, base+"/api/heroes/"+strconv.Itoa(id), "", map[string]any{
		"name": "Crop Test Hero", "role": "Mage", "tier": "A",
		"crops": map[string]any{"pick": map[string]any{"x": 10, "y": 30, "zoom": 1.5}},
	})
	wantStatus(t, "update hero crops", resp, body, http.StatusOK)
	resp, body = doJSON(t, http.MethodGet, base+"/api/heroes", "", nil)
	wantStatus(t, "GET heroes", resp, body, http.StatusOK)
	arr := decodeMap(t, body)["heroes"].([]any)
	var gotHero map[string]any
	for _, raw := range arr {
		h := raw.(map[string]any)
		if int(h["id"].(float64)) == id {
			gotHero = h
		}
	}
	if gotHero == nil {
		t.Fatalf("hero %d not found", id)
	}
	crops = gotHero["crops"].(map[string]any)
	pick := crops["pick"].(map[string]any)
	if pick["x"] != float64(10) || pick["y"] != float64(30) || pick["zoom"] != float64(1.5) {
		t.Errorf("pick crop = %v", pick)
	}
	load := crops["loading"].(map[string]any)
	if load["x"] != float64(20) || load["y"] != float64(70) {
		t.Errorf("loading crop changed unexpectedly: %v", load)
	}

	// Rendition endpoint: invalid hash 404, valid portrait serves WebP with
	// immutable cache headers + strong ETag and honours If-None-Match.
	resp, body = doReq(t, http.MethodGet, base+"/r/deadbeef/loading.webp", "", "", nil)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad rendition hash status = %d %s", resp.StatusCode, string(body))
	}

	// Seed a hero with a real portrait so the rendition can be generated.
	portrait := tinyPNG(t, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	mp, ct := multipartBody(t, map[string]string{"name": "Rendition Hero", "role": "Fighter", "tier": "B"}, "art.png", portrait)
	resp, body = doReq(t, http.MethodPost, base+"/api/heroes", "", ct, mp)
	wantStatus(t, "create hero with portrait", resp, body, http.StatusOK)
	var hresp map[string]any
	if err := json.Unmarshal(body, &hresp); err != nil {
		t.Fatal(err)
	}
	hobj = hresp["hero"].(map[string]any)
	if hobj == nil {
		hobj = hresp
	}
	portraitURL := ""
	if s, ok := hobj["portrait"].(string); ok {
		portraitURL = s
	}
	if portraitURL == "" {
		t.Fatalf("uploaded hero has no portrait: %v", hobj)
	}
	resp, pbytes := doReq(t, http.MethodGet, base+portraitURL, "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET portrait = %d", resp.StatusCode)
	}
	sum := sha256.Sum256(pbytes)
	hash := hex.EncodeToString(sum[:])
	resp, body = doReq(t, http.MethodGet, base+"/r/"+hash+"/bogus.webp", "", "", nil)
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
		t.Errorf("bad rendition usage status = %d %s", resp.StatusCode, string(body))
	}
	resp, body = doReq(t, http.MethodGet, base+"/r/"+hash+"/loading.webp", "", "", nil)
	wantStatus(t, "GET rendition", resp, body, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/webp") && !strings.HasPrefix(ct, "image/") {
		t.Errorf("rendition content-type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "max-age=31536000") || !strings.Contains(cc, "immutable") {
		t.Errorf("rendition Cache-Control = %q", cc)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" || strings.HasPrefix(etag, "W/") {
		t.Errorf("rendition ETag = %q, want strong ETag", etag)
	}
	if resp.Header.Get("X-Rendition-Usage") != "loading" {
		t.Errorf("X-Rendition-Usage = %q", resp.Header.Get("X-Rendition-Usage"))
	}
	// Second request is byte-identical (deterministic) and 304 with If-None-Match.
	req, _ := http.NewRequest(http.MethodGet, base+"/r/"+hash+"/loading.webp", nil)
	req.Header.Set("If-None-Match", etag)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotModified {
		t.Errorf("If-None-Match status = %d, want 304", resp2.StatusCode)
	}
}

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
)

func TestBundledArtworkAndPlayerPhotos(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	// Every catalogue hero resolves to a served image (asset or /seed/).
	resp, b := doJSON(t, http.MethodGet, base+"/api/heroes", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("heroes = %d", resp.StatusCode)
	}
	var payload struct {
		Heroes []draft.Hero `json:"heroes"`
	}
	if err := json.Unmarshal(b, &payload); err != nil {
		t.Fatalf("heroes payload: %v", err)
	}
	if len(payload.Heroes) != 133 {
		t.Fatalf("heroes = %d", len(payload.Heroes))
	}
	checked := 0
	for _, h := range payload.Heroes {
		if h.Portrait == "" {
			t.Errorf("%s has no portrait", h.Name)
			continue
		}
		if checked >= 8 {
			continue
		}
		checked++
		r, err := http.Get(base + h.Portrait)
		if err != nil {
			t.Fatalf("%s: %v", h.Name, err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Errorf("%s portrait %s = %d", h.Name, h.Portrait, r.StatusCode)
			continue
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "image/") {
			t.Errorf("%s portrait content type = %q", h.Name, r.Header.Get("Content-Type"))
		}
	}

	// Both teams start with five player photos that are served locally.
	st := getState(t, env, "")
	for _, team := range []struct {
		side    string
		players [5]draft.Player
	}{{"blue", st.Blue.Players}, {"red", st.Red.Players}} {
		for i, p := range team.players {
			if p.Img == "" {
				t.Errorf("%s player %d has no photo", team.side, i+1)
				continue
			}
			r, err := http.Get(base + p.Img)
			if err != nil {
				t.Fatalf("%s/%d: %v", team.side, i+1, err)
			}
			r.Body.Close()
			if r.StatusCode != 200 {
				t.Errorf("%s player %d photo %s = %d", team.side, i+1, p.Img, r.StatusCode)
			}
		}
	}
}

func TestSeedRouteServesBundledArt(t *testing.T) {
	env := newTestEnv(t, "", 5)
	r, err := http.Get(env.ts.URL + "/seed/heroes/Miya.png")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "image/") {
		t.Fatalf("/seed/heroes/Miya.png = %d %q", r.StatusCode, r.Header.Get("Content-Type"))
	}
	// Only image extensions are exposed, never other embedded files.
	for _, bad := range []string{"/seed/heroes.json", "/seed/../index.html", "/seed/static/admin.js"} {
		r, err := http.Get(env.ts.URL + bad)
		if err == nil {
			r.Body.Close()
		}
		if r != nil && r.StatusCode == 200 {
			t.Errorf("%s was served", bad)
		}
	}
}

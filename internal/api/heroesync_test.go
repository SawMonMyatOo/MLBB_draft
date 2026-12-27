package api

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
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
	"mlbb-draft/internal/netfetch"
)

// officialFixtureServer serves the recorded list on the GMS path pattern and
// images on /img/… (both plain HTTP: the test HTTP hook is not HTTPS-only).
func officialFixtureServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "herosource", "testdata", "official_list_full.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var calls int32
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/gms/source/"):
			if got := r.Header.Get("authorization"); got != "test-auth" {
				t.Errorf("authorization = %q", got)
			}
			if got := r.Header.Get("x-appid"); got != "1001" {
				t.Errorf("x-appid = %q", got)
			}
			if got := r.Header.Get("x-actid"); got != "2002" {
				t.Errorf("x-actid = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		case strings.HasPrefix(r.URL.Path, "/img/"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(squarePNG)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// squarePNG is a small 64x64 RGBA PNG used as hero art.
var squarePNG = func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 120, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}()

func TestHeroSyncDiffImportAndEditedProtection(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "herosource", "testdata", "official_list_full.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	// Feed = the recorded list plus two heroes the catalog does not have yet.
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("fixture json: %v", err)
	}
	records := doc["data"].(map[string]any)["records"].([]any)
	fixture, _ := officialFixtureServer(t)
	extra := func(name string, id int) map[string]any {
		return map[string]any{"id": "rec-" + name, "data": map[string]any{
			"hero_id": id,
			"hero": map[string]any{"data": map[string]any{
				"name": name, "smallmap": fixture.URL + "/img/" + name + ".png",
				"sortid":   []any{map[string]any{"data": map[string]any{"sort_title": "mage"}}, ""},
				"roadsort": []any{map[string]any{"data": map[string]any{"road_sort_title": "Mid Lane"}}, ""},
			}},
		}}
	}
	doc["data"].(map[string]any)["records"] = append(records, extra("Test Nova", 9001), extra("Test Quill", 9002))
	feed, _ := json.Marshal(doc)

	pool := x509.NewCertPool()
	pool.AddCert(fixture.Certificate())
	netClient := netfetch.New(netfetch.Options{AllowPrivate: true, RootCAs: pool, Attempts: 1})
	env := newTestEnvCfg(t, ServiceConfig{
		MaxUploadMB: 5,
		HeroNetwork: netClient,
		Sources: HeroSourceConfig{
			APIBaseURL: fixture.URL, APIAppID: "1001", APISourceIDs: "2002", APIAuth: "test-auth",
		},
		HeroHTTP: func(ctx context.Context, method, rawURL string, body []byte, header http.Header) ([]byte, error) {
			if strings.HasPrefix(rawURL, fixture.URL+"/api/gms/source/") {
				if got := header.Get("authorization"); got != "test-auth" {
					t.Errorf("authorization = %q", got)
				}
				if got := header.Get("x-appid"); got != "1001" || header.Get("x-actid") != "2002" {
					t.Errorf("x-appid/x-actid = %q/%q", got, header.Get("x-appid"))
				}
				return feed, nil
			}
			// Hero images are resolved from the Fandom wiki only, even when
			// the metadata diff came from the official feed. Serve the two
			// new heroes' canonical portraits and wiki-list icons.
			if strings.Contains(rawURL, "mobile-legends.fandom.com") {
				u, _ := url.Parse(rawURL)
				q := u.Query()
				names := []string{"Test Nova", "Test Quill"}
				if q.Get("action") == "parse" {
					rows := ""
					for i, name := range names {
						id := 9001 + i
						rows += fmt.Sprintf(`<tr><td><img src="%s/img/%s-icon.png"/></td><td><b>%s,</b> the Test</td><td>%d</td><td>Mage</td><td>Burst</td><td>Mid Lane</td></tr>`,
							fixture.URL, name, name, id)
					}
					html := `<table><tbody>` + rows + `</tbody></table>`
					out, _ := json.Marshal(map[string]any{"parse": map[string]any{"title": "List of heroes", "text": html}})
					return out, nil
				}
				if q.Get("prop") == "pageimages" {
					pages := []map[string]any{}
					for _, name := range strings.Split(q.Get("titles"), "|") {
						if name == "Test Nova" || name == "Test Quill" {
							id := 9001
							if name == "Test Quill" {
								id = 9002
							}
							pages = append(pages, map[string]any{
								"title":     name,
								"pageimage": fmt.Sprintf("Hero%d-portrait.png", id),
								"original":  map[string]any{"source": fmt.Sprintf("%s/img/%s-portrait.png", fixture.URL, name)},
							})
						}
					}
					out, _ := json.Marshal(map[string]any{"query": map[string]any{"pages": pages}})
					return out, nil
				}
				return []byte(`{"query":{"pages":[]}}`), nil
			}
			resp, err := netClient.Do(ctx, netfetch.Request{Method: method, URL: rawURL, Body: body})
			if err != nil {
				return nil, err
			}
			return resp.Body, nil
		},
	})
	base := env.ts.URL
	// Hand-edit a catalogue hero and add a local-only one.
	var hirara draft.Hero
	for _, h := range env.svc.Heroes() {
		if h.Name == "Hirara" {
			hirara = h
		}
	}
	if hirara.ID == 0 {
		t.Fatal("seed catalogue has no Hirara")
	}
	resp0, b0 := doJSON(t, http.MethodPut, base+"/api/heroes/"+strconv.Itoa(hirara.ID), "", map[string]any{
		"role": "Fighter", "tier": "S",
	})
	if resp0.StatusCode != 200 {
		t.Fatalf("edit Hirara = %d %s", resp0.StatusCode, b0)
	}
	resp1, b1 := doJSON(t, http.MethodPost, base+"/api/heroes", "", map[string]any{"name": "Home Hero", "role": "Tank", "tier": "B"})
	if resp1.StatusCode != 200 {
		t.Fatalf("create local-only = %d %s", resp1.StatusCode, b1)
	}

	// Check: two new heroes; only rows the source disagrees with are updated.
	resp, b := doJSON(t, http.MethodPost, base+"/api/heroes/check", "", map[string]any{"source": "official"})
	if resp.StatusCode != 200 {
		t.Fatalf("check = %d %s", resp.StatusCode, b)
	}
	var check struct {
		Diff struct {
			New []struct {
				Name   string
				Remote struct{ ID string }
			}
			Updated []struct {
				Name   string
				Fields []struct {
					Field  string
					Edited bool
				}
			}
			Unchanged []struct{ Name string }
			LocalOnly []struct{ Name string }
		}
	}
	if err := json.Unmarshal(b, &check); err != nil {
		t.Fatalf("check payload: %v", err)
	}
	if len(check.Diff.New) != 2 {
		t.Fatalf("new = %d, want 2 (Test Nova, Test Quill)", len(check.Diff.New))
	}
	hiraraRow := -1
	for i, row := range check.Diff.Updated {
		if row.Name == "Hirara" {
			hiraraRow = i
		}
	}
	if hiraraRow < 0 {
		t.Fatalf("edited Hirara is missing from the updated rows (%d rows)", len(check.Diff.Updated))
	}
	sawEditedRole := false
	for _, f := range check.Diff.Updated[hiraraRow].Fields {
		if f.Field == "role" && f.Edited {
			sawEditedRole = true
		}
	}
	if !sawEditedRole {
		t.Error("hand-edited role was not flagged in the diff")
	}
	// Rows where the source agrees are unchanged, not updated, once the
	// local lanes were aligned (the seeded catalogue carries hand-curated
	// lanes that a plain sync must not flag forever).
	if len(check.Diff.Unchanged)+len(check.Diff.Updated) != len(env.svc.Heroes())-1 {
		t.Errorf("unexpected unchanged/updated split: %d/%d", len(check.Diff.Unchanged), len(check.Diff.Updated))
	}
	foundLocal := false
	for _, row := range check.Diff.LocalOnly {
		if row.Name == "Home Hero" {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Errorf("local-only diff = %+v, want Home Hero", check.Diff.LocalOnly)
	}

	// Import only the new rows, with images.
	only := []string{check.Diff.New[0].Remote.ID, check.Diff.New[1].Remote.ID}
	resp, b = doJSON(t, http.MethodPost, base+"/api/heroes/import", "", map[string]any{
		"source": "official", "only": only, "fetchImages": true,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("import = %d %s", resp.StatusCode, b)
	}
	var imp struct {
		Result ImportResult `json:"result"`
	}
	_ = json.Unmarshal(b, &imp)
	if imp.Result.Added != 2 || imp.Result.ImagesStored < 2 {
		t.Errorf("import result = %+v, want 2 added with images", imp.Result)
	}
	var nova draft.Hero
	for _, h := range env.svc.Heroes() {
		if h.Name == "Test Nova" {
			nova = h
		}
		if h.Name == "Hirara" && (h.Role != "Fighter" || h.Tier != "S") {
			t.Errorf("import overwrote a hand edit: %+v", h)
		}
	}
	if nova.ID == 0 {
		t.Fatal("Test Nova was not added")
	}
	if nova.Tier != "B" || !nova.NeedsTier {
		t.Errorf("new hero tier=%q needsTier=%v, want B + needs tier", nova.Tier, nova.NeedsTier)
	}
	if !strings.HasPrefix(nova.Avatar, "/assets/") || !strings.HasPrefix(nova.Portrait, "/assets/") {
		t.Errorf("new hero images are not local: %q %q", nova.Avatar, nova.Portrait)
	}
	if nova.Role != "Mage" {
		t.Errorf("new hero role = %q", nova.Role)
	}
	if len(nova.Lanes) != 1 || nova.Lanes[0] != "Mid" {
		t.Errorf("new hero lanes = %v", nova.Lanes)
	}
}

func TestHeroSyncJobAndOfflineStaysUsable(t *testing.T) {
	// Point the official feed at a dead server: the app must keep working.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer dead.Close()
	env := newTestEnvCfg(t, ServiceConfig{
		Sources: HeroSourceConfig{APIBaseURL: dead.URL, APIAppID: "1", APISourceIDs: "2", APIAuth: "x"},
		HeroHTTP: func(ctx context.Context, method, url string, body []byte, header http.Header) ([]byte, error) {
			req, _ := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(resp.Body)
			if resp.StatusCode != 200 {
				return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			return buf.Bytes(), nil
		},
	})
	base := env.ts.URL
	// The catalog still serves the seeded heroes.
	resp, b := doJSON(t, http.MethodGet, base+"/api/heroes", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Miya") {
		t.Fatalf("heroes endpoint with a dead source: %d", resp.StatusCode)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/heroes/sync", "", map[string]any{"source": "official"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("sync = %d %s", resp.StatusCode, b)
	}
	var started struct {
		JobID string `json:"jobId"`
	}
	_ = json.Unmarshal(b, &started)
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, b = doJSON(t, http.MethodGet, base+"/api/jobs/"+started.JobID, "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("job = %d %s", resp.StatusCode, b)
		}
		var job struct {
			Status string
			Error  string
		}
		_ = json.Unmarshal(b, &job)
		if job.Status == "failed" || job.Status == "done" {
			if job.Status != "failed" {
				t.Errorf("job status = %q, want failed (source is down)", job.Status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not finish: %s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The app still runs the draft.
	resp, b = doJSON(t, http.MethodPost, base+"/api/draft/start", "", nil)
	if resp.StatusCode != 200 {
		t.Errorf("start after a failed sync = %d %s", resp.StatusCode, b)
	}
}

func TestHeroSyncRequiresConfiguration(t *testing.T) {
	env := newTestEnv(t, "", 5)
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/heroes/sync", "", map[string]any{"source": "official"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured official sync = %d %s, want 400", resp.StatusCode, b)
	}
	if !strings.Contains(string(b), "MLBB_API_") {
		t.Errorf("error does not explain the missing env: %s", b)
	}
}

func TestHeroesAvailableAndStatsEndpoints(t *testing.T) {
	env := newTestEnv(t, "", 5)
	resp, b := doJSON(t, http.MethodGet, env.ts.URL+"/api/heroes/available", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "heroesAvailable") {
		t.Fatalf("available = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodGet, env.ts.URL+"/api/assets/stats", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "encoder") {
		t.Fatalf("stats = %d %s", resp.StatusCode, b)
	}
}

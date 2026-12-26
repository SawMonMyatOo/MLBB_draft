package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/webp"

	"mlbb-draft/internal/frame"
)

func TestFrameSaveAndPublishRejectHUDCover(t *testing.T) {
	env := newTestEnv(t, "secret-token", 5)
	base := env.ts.URL
	live := getFrame(t, env).Profile.Clone()

	cover := frame.Element{
		ID: "hudCoverBad", Type: frame.TypeHUDCover, Name: "HUD cover", Visible: true,
		X: 100, Y: 200, W: 120, H: 40, Opacity: 1, Anchor: "top-left",
		Style: map[string]any{"text": "X", "fontSize": 20.0},
		Props: map[string]any{},
	}
	bad := live.Clone()
	bad.Elements = append(bad.Elements, cover)

	resp, b := doJSON(t, http.MethodPut, base+"/api/frame/working", "secret-token", bad)
	expectError(t, resp, b, http.StatusUnprocessableEntity, "FRAME_COVERS_HUD")
	var e struct {
		Code    string                    `json:"code"`
		Details []frame.HUDCoverViolation `json:"details"`
	}
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("decode 422 body: %v (%s)", err, b)
	}
	sawMinimap := false
	for _, d := range e.Details {
		if d.ElementID == "hudCoverBad" && d.ZoneID == "minimap" {
			sawMinimap = true
		}
	}
	if !sawMinimap {
		t.Fatalf("422 details missing minimap violation: %s", b)
	}
	// Rejected working copy must not have been stored.
	if _, _, err := env.svc.FrameWorking(frame.DefaultProfileID); err != nil {
		t.Fatal(err)
	}
	if _, has, _ := env.svc.FrameWorking(frame.DefaultProfileID); has {
		t.Fatal("rejected working copy was stored")
	}

	// Explicit per-element override allows saving and publishing.
	bad.Elements[len(bad.Elements)-1].Props["allowCover"] = true
	resp, b = doJSON(t, http.MethodPut, base+"/api/frame/working", "secret-token", bad)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT working with override = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "secret-token", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish with override = %d %s", resp.StatusCode, b)
	}

	// Publish independently re-validates the stored working copy and returns
	// 422 even if a violating copy reached storage another way.
	bad2 := live.Clone()
	for i := range bad2.Elements {
		if bad2.Elements[i].ID == "hudCover" {
			bad2.Elements[i].X, bad2.Elements[i].Y = 100, 200
			bad2.Elements[i].W, bad2.Elements[i].H = 120, 40
			bad2.Elements[i].Props["points"] = "100,200 220,200 220,240 100,240"
		}
	}
	filtered := bad2.Elements[:0]
	for _, el := range bad2.Elements {
		if el.ID != "casters" {
			filtered = append(filtered, el)
		}
	}
	bad2.Elements = filtered
	env.svc.frameMu.Lock()
	env.svc.frame.Working[frame.DefaultProfileID] = bad2
	env.svc.frameMu.Unlock()
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/publish", "secret-token", nil)
	expectError(t, resp, b, http.StatusUnprocessableEntity, "FRAME_COVERS_HUD")
	env.svc.frameMu.Lock()
	delete(env.svc.frame.Working, frame.DefaultProfileID)
	env.svc.frameMu.Unlock()
}

func TestFrameCalibrationAPI(t *testing.T) {
	env := newTestEnv(t, "secret-token", 5)
	base := env.ts.URL

	// Public read of presets, geometry and trim presets.
	resp, b := doReq(t, http.MethodGet, base+"/api/frame/calibration", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET calibration = %d %s", resp.StatusCode, b)
	}
	var cal struct {
		Presets     []frame.CapturePreset `json:"presets"`
		TrimPresets map[string]string     `json:"trimPresets"`
		Frame       frame.FrameSettings   `json:"frame"`
	}
	if err := json.Unmarshal(b, &cal); err != nil {
		t.Fatalf("decode calibration: %v (%s)", err, b)
	}
	if len(cal.Presets) == 0 || cal.Presets[0].ID != "reference_phone_20_9" ||
		!strings.Contains(cal.Presets[0].Name, "Reference phone") || cal.Presets[0].CaptureW != 2400 ||
		cal.Presets[0].TopHeight != 135 {
		t.Fatalf("presets = %+v", cal.Presets)
	}
	if cal.TrimPresets["aether_ice_cyan"] != "#4FD8FF" || cal.Frame.TopHeight != 135 || cal.Frame.BottomHeight != 96 {
		t.Fatalf("calibration data = %+v", cal)
	}

	// Analyze is admin-only and never applies suggestions.
	req := map[string]any{"preset": "reference_phone_20_9"}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/calibration/analyze", "", req)
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")

	before := getFrame(t, env)
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/calibration/analyze", "secret-token", req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("analyze = %d %s", resp.StatusCode, b)
	}
	var out struct {
		Result frame.CalibrationResult `json:"result"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode analyze: %v (%s)", err, b)
	}
	r := out.Result
	if r.Applied || r.Window.Y != 135 || r.Window.H != 849 || r.OBS.Width != 1920 || r.OBS.Height != 849 ||
		r.OBS.ScaleX <= 0 || r.OBS.ScaleY <= 0 || len(r.SuggestedProtectedZones) != len(frame.DefaultProtectedZones()) {
		t.Fatalf("analyze result = %+v", r)
	}
	after := getFrame(t, env)
	if after.Rev != before.Rev || after.Profile.UpdatedAt != before.Profile.UpdatedAt {
		t.Fatal("analyze modified the live profile")
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/calibration/analyze", "secret-token", map[string]any{"preset": "unknown"})
	expectError(t, resp, b, http.StatusBadRequest, "PROFILE_INVALID")
}

func TestFrameMigrationBackupUndoAndMigrate(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL

	v1 := frame.DefaultProfile().Clone()
	v1.ID = "legacy-v1"
	v1.Name = "Legacy frame v1"
	v1.SchemaVersion = frame.V1SchemaVersion
	v1.Frame = frame.FrameSettings{}
	v1.Theme = map[string]string{
		"blue": "#1535C8", "red": "#C41F1B", "blueBase": "#0D6E8F", "redBase": "#8F2230",
		"blueText": "#9BE8FF", "redText": "#FF9AA6",
		"gold": "#C9A84C", "goldLight": "#FFE29A", "goldGlow": "rgba(201, 168, 76, 0.2)",
		"base": "#3B0A9E", "purple": "#7A1FD1", "silver": "#E9E9EC", "bg": "#070B10", "text": "#FFFFFF",
	}
	for i := range v1.Elements {
		if v1.Elements[i].ID == "tintWash" {
			v1.Elements = append(v1.Elements[:i], v1.Elements[i+1:]...)
			break
		}
	}
	v1.Elements = append(v1.Elements, frame.Element{
		ID: "tintWash", Type: frame.TypeShape, Name: "Blue tint wash", Visible: true,
		X: 0, Y: 135, W: 1920, H: 849, Opacity: 0.2, Anchor: "top-left",
		Style: map[string]any{"fill": "rgba(0, 0, 0, 0.4)", "gradient": map[string]any{"angle": 90.0}},
		Props: map[string]any{"shape": "rect"},
	})
	for i := range v1.Elements {
		if v1.Elements[i].ID == "scoreBlue" {
			if v1.Elements[i].Props == nil {
				v1.Elements[i].Props = map[string]any{}
			}
			v1.Elements[i].Props["style"] = "numeral"
		}
	}

	// Creating/importing a v1 profile backs it up and migrates it to v3.
	resp, b := doJSON(t, http.MethodPost, base+"/api/frame/profiles", "", v1)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create v1 = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	p := created.Profile
	if p.ID != "legacy-v1" || p.SchemaVersion != frame.SchemaVersion || p.MigratedFrom != frame.V1SchemaVersion ||
		p.MigrationAt == 0 || p.MigrationNote == "" {
		t.Fatalf("migrated profile metadata = %+v", p)
	}
	if p.Theme["trim"] != "#4FD8FF" {
		t.Errorf("migrated trim = %q, want Ice Cyan", p.Theme["trim"])
	}
	for _, el := range p.Elements {
		if el.ID == "tintWash" {
			t.Error("tint wash survived migration")
		}
		if el.ID == "scoreBlue" {
			if st, _ := el.Props["style"].(string); st != "pips" {
				t.Errorf("scoreBlue style = %q, want pips", st)
			}
		}
	}
	backupPath := filepath.Join(env.dir, "legacy-v1.v1.json")
	rawBackup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("v2 backup missing: %v", err)
	}
	var backup frame.Profile
	if err := json.Unmarshal(rawBackup, &backup); err != nil {
		t.Fatalf("decode backup: %v", err)
	}
	if backup.SchemaVersion != frame.V1SchemaVersion || backup.Theme["gold"] != "#C9A84C" {
		t.Fatalf("backup = %+v", backup)
	}
	hasTint := false
	for _, el := range backup.Elements {
		if el.ID == "tintWash" {
			hasTint = true
		}
	}
	if !hasTint {
		t.Fatal("backup lost the original tint wash element")
	}

	// Migration list reports the backup and notes.
	resp, b = doJSON(t, http.MethodGet, base+"/api/frame/migrations", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET migrations = %d %s", resp.StatusCode, b)
	}
	var mig struct {
		Backups []FrameMigrationBackup `json:"backups"`
	}
	if err := json.Unmarshal(b, &mig); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, bk := range mig.Backups {
		if bk.ID == "legacy-v1" {
			found = true
			if bk.File != "legacy-v1.v1.json" || bk.Undone || bk.SchemaVersion != frame.V1SchemaVersion || bk.MigrationNote == "" {
				t.Fatalf("backup row = %+v", bk)
			}
		}
	}
	if !found {
		t.Fatalf("legacy backup not listed: %s", b)
	}

	// Undo restores the v2 layout, gold trim, tint wash and numeral score.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/migrations/legacy-v1/undo", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("undo = %d %s", resp.StatusCode, b)
	}
	var undone struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &undone); err != nil {
		t.Fatal(err)
	}
	u := undone.Profile
	if u.SchemaVersion != frame.V1SchemaVersion || u.Theme["trim"] != "#C9A84C" {
		t.Fatalf("undone profile = %+v", u)
	}
	hasTint = false
	for _, el := range u.Elements {
		if el.ID == "tintWash" {
			hasTint = true
		}
		if el.ID == "scoreBlue" {
			if st, _ := el.Props["style"].(string); st != "numeral" {
				t.Errorf("undone scoreBlue style = %q, want numeral", st)
			}
		}
	}
	if !hasTint {
		t.Fatal("undo did not restore the tint wash element")
	}

	// Undo is idempotent and survives a restart without auto re-migration.
	resp, b = doJSON(t, http.MethodPost, base+"/api/frame/migrations/legacy-v1/undo", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second undo = %d %s", resp.StatusCode, b)
	}
	dir := env.dir
	env.close()
	env2 := newTestEnvAt(t, dir)
	base2 := env2.ts.URL
	resp, b = doJSON(t, http.MethodGet, base2+"/api/frame/profiles/legacy-v1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET profile after restart = %d %s", resp.StatusCode, b)
	}
	var got struct {
		Profile frame.Profile `json:"profile"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Profile.SchemaVersion != frame.V1SchemaVersion {
		t.Fatalf("undo did not survive restart: schema=%d", got.Profile.SchemaVersion)
	}
	// The backup file is not overwritten by auto-migration on restart.
	raw2, err := os.ReadFile(filepath.Join(dir, "legacy-v1.v1.json"))
	if err != nil || !bytes.Equal(raw2, rawBackup) {
		t.Fatal("v2 backup changed across undo/restart")
	}
	// Listing after restart still marks the migration as undone.
	resp, b = doJSON(t, http.MethodGet, base2+"/api/frame/migrations", "", nil)
	if err := json.Unmarshal(b, &mig); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, bk := range mig.Backups {
		if bk.ID == "legacy-v1" {
			found = true
			if !bk.Undone {
				t.Fatalf("backup after restart not marked undone: %+v", bk)
			}
		}
	}
	if !found {
		t.Fatal("backup missing after restart")
	}

	// Migrate again upgrades to v3 and clears the undone state; a second
	// migrate is idempotent.
	resp, b = doJSON(t, http.MethodPost, base2+"/api/frame/profiles/legacy-v1/migrate", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("migrate = %d %s", resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	m1 := created.Profile
	if m1.SchemaVersion != frame.SchemaVersion || m1.MigrationNote == "" || m1.MigrationAt == 0 {
		t.Fatalf("re-migrated profile = %+v", m1)
	}
	resp, b = doJSON(t, http.MethodPost, base2+"/api/frame/profiles/legacy-v1/migrate", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second migrate = %d %s", resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	if created.Profile.MigrationAt != m1.MigrationAt || created.Profile.MigrationNote != m1.MigrationNote {
		t.Fatal("migrate is not idempotent")
	}
	resp, b = doJSON(t, http.MethodGet, base2+"/api/frame/migrations", "", nil)
	if err := json.Unmarshal(b, &mig); err != nil {
		t.Fatal(err)
	}
	for _, bk := range mig.Backups {
		if bk.ID == "legacy-v1" && bk.Undone {
			t.Fatal("backup still marked undone after migrate")
		}
	}
}

func TestPlayerHeadUploadCropClearAndSideFollow(t *testing.T) {
	env := newTestEnv(t, "secret-token", 5)
	base := env.ts.URL
	token := "secret-token"

	// Auth is required for head mutations.
	body, ct := multipartBody(t, map[string]string{"fx": "0.5", "fy": "0.25"}, "head.png", pngBytes(t, 400, 500, 255))
	resp, b := doReq(t, http.MethodPost, base+"/api/teams/blue/players/0/head", "", ct, body)
	expectError(t, resp, b, http.StatusUnauthorized, "AUTH_REQUIRED")

	// Upload a head cutout: stored as a 256x256 WebP <= 20 KB.
	body, ct = multipartBody(t, map[string]string{"fx": "0.5", "fy": "0.25"}, "head.png", pngBytes(t, 400, 500, 255))
	resp, b = doReq(t, http.MethodPost, base+"/api/teams/blue/players/0/head", token, ct, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload head = %d %s", resp.StatusCode, b)
	}
	st := getState(t, env, "")
	headURL := st.Blue.Players[0].HeadImg
	if !strings.HasPrefix(headURL, "/assets/") || !strings.HasSuffix(headURL, ".webp") {
		t.Fatalf("head URL = %q", headURL)
	}
	if st.Blue.Players[0].HeadFx != 0.5 || st.Blue.Players[0].HeadFy != 0.25 {
		t.Fatalf("head focus = %v,%v", st.Blue.Players[0].HeadFx, st.Blue.Players[0].HeadFy)
	}
	raw, err := env.svc.assets.ReadFile(headURL)
	if err != nil {
		t.Fatalf("read stored head: %v", err)
	}
	if len(raw) > 20<<10 {
		t.Fatalf("head is %d bytes, limit is %d", len(raw), 20<<10)
	}
	if !bytes.HasPrefix(raw, []byte("RIFF")) || len(raw) < 12 || string(raw[8:12]) != "WEBP" {
		t.Fatalf("stored head is not WebP (prefix % x)", raw[:minInt(len(raw), 12)])
	}
	img, err := webp.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode stored WebP: %v", err)
	}
	if bb := img.Bounds(); bb.Dx() != 256 || bb.Dy() != 256 {
		t.Fatalf("head is %dx%d, want 256x256", bb.Dx(), bb.Dy())
	}

	// Re-crop with a new focus point.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/teams/blue/players/0/head", token, map[string]any{"fx": 0.35, "fy": 0.4})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recrop head = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Players[0].HeadImg == "" || st.Blue.Players[0].HeadFx != 0.35 || st.Blue.Players[0].HeadFy != 0.4 {
		t.Fatalf("recropped player = %+v", st.Blue.Players[0])
	}
	headURL = st.Blue.Players[0].HeadImg

	// A side swap moves the player object (and its head cutout) to the other
	// side; the next game swap moves it back.
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/swap-sides", token, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swap sides = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Red.Players[0].HeadImg != headURL {
		t.Fatalf("after swap red head = %q, want %q", st.Red.Players[0].HeadImg, headURL)
	}
	resp, b = doJSON(t, http.MethodPost, base+"/api/teams/next-game", token, map[string]any{"winner": "none", "swap": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next game = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Players[0].HeadImg != headURL {
		t.Fatalf("after next game blue head = %q, want %q", st.Blue.Players[0].HeadImg, headURL)
	}

	// Clear via PATCH, then upload and remove via DELETE.
	resp, b = doJSON(t, http.MethodPatch, base+"/api/teams/blue/players/0/head", token, map[string]any{"clear": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear head = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Players[0].HeadImg != "" || st.Blue.Players[0].HeadFx != 0 || st.Blue.Players[0].HeadFy != 0 {
		t.Fatalf("cleared player = %+v", st.Blue.Players[0])
	}
	body, ct = multipartBody(t, map[string]string{"fx": "0.5", "fy": "0.2"}, "head.png", pngBytes(t, 300, 300, 255))
	resp, b = doReq(t, http.MethodPost, base+"/api/teams/blue/players/0/head", token, ct, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second upload = %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, http.MethodDelete, base+"/api/teams/blue/players/0/head", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete head = %d %s", resp.StatusCode, b)
	}
	st = getState(t, env, "")
	if st.Blue.Players[0].HeadImg != "" {
		t.Fatalf("head not removed: %+v", st.Blue.Players[0])
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

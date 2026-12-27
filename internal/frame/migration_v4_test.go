package frame

import (
	"strings"
	"testing"
)

func TestMigrateV3ToV4PreservesCenterLogoAndIsIdempotent(t *testing.T) {
	p := DefaultProfile()
	p.SchemaVersion = V3SchemaVersion
	p.CameraZones = nil
	cameraFree := p.Elements[:0]
	for _, e := range p.Elements {
		if e.Type != TypeCamera {
			cameraFree = append(cameraFree, e)
		}
	}
	p.Elements = cameraFree
	logo := elByID(t, &p, "logo.center")
	logo.ID = "seasonLogo"
	logo.Bind = "season_logo"
	logo.X, logo.Y, logo.W, logo.H = 870, 8, 180, 70
	p.Branding[0].Key = "season_logo"
	p.Branding[0].MediaID = "legacy-season-image"

	got := Migrate(p)
	if got.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d, want %d", got.SchemaVersion, SchemaVersion)
	}
	if got.MigratedFrom != V3SchemaVersion || !strings.Contains(got.MigrationNote, "v4") || got.MigrationAt == 0 {
		t.Fatalf("migration metadata missing: from=%d note=%q at=%d", got.MigratedFrom, got.MigrationNote, got.MigrationAt)
	}
	center := elByID(t, &got, "logo.center")
	if center.Bind != "logo.center" || center.X != 870 || center.Y != 8 || center.W != 180 || center.H != 70 {
		t.Fatalf("legacy center logo behavior was not preserved: %+v", center)
	}
	if got.Branding[0].Key != "logo.center" || got.Branding[0].MediaID != "legacy-season-image" {
		t.Fatalf("legacy branding slot not migrated: %+v", got.Branding[0])
	}
	for _, id := range []string{"camera.blue", "camera.red"} {
		camera := elByID(t, &got, id)
		if camera.Type != TypeCamera || camera.Visible {
			t.Errorf("%s = type %q, visible %v; want hidden camera slot", id, camera.Type, camera.Visible)
		}
	}
	if len(got.CameraZones) != 2 {
		t.Fatalf("camera zones = %d, want 2", len(got.CameraZones))
	}
	if err := Validate(got); err != nil {
		t.Fatalf("migrated profile invalid: %v", err)
	}
	again := Migrate(got)
	if again.MigrationAt != got.MigrationAt || again.MigrationNote != got.MigrationNote {
		t.Fatalf("migration changed metadata on second pass: %+v vs %+v", again, got)
	}
}

func TestSchemaV6AcceptsCameraAndDecorElementTypes(t *testing.T) {
	p := DefaultProfile()
	p.Elements = append(p.Elements, Element{
		ID: "decor.sample", Type: TypeDecor, Name: "Frame decoration", Visible: true,
		X: 10, Y: 10, W: 20, H: 20, Opacity: 1, Anchor: "top-left",
	})
	if err := Validate(p); err != nil {
		t.Fatalf("camera/decor schema elements should validate: %v", err)
	}
}

func TestValidateCameraZonesReportsBlockingFindingsAndHeadsWarning(t *testing.T) {
	p := DefaultProfile()
	if got := ValidateCameraZones(p); len(got) != 0 {
		t.Fatalf("default camera layout findings: %+v", got)
	}
	camera := elByID(t, &p, "camera.blue")

	camera.X = 900
	findings := ValidateCameraZones(p)
	if !hasCameraFinding(findings, "FRAME_COVERS_HUD", "camera.blue", false) {
		t.Fatalf("leaving zone must produce FRAME_COVERS_HUD: %+v", findings)
	}

	camera.X, camera.Y, camera.W, camera.H = 100, 150, 100, 100
	findings = ValidateCameraZones(p)
	if !hasCameraFinding(findings, "FRAME_COVERS_HUD", "camera.blue", false) {
		t.Fatalf("protected HUD overlap must produce FRAME_COVERS_HUD: %+v", findings)
	}

	camera.X, camera.Y, camera.W, camera.H = 8, 856, 199, 112
	camera.Visible = true
	heads := elByID(t, &p, "playerHeadsBlue")
	heads.X, heads.Y, heads.W, heads.H, heads.Visible = 20, 860, 80, 80, true
	findings = ValidateCameraZones(p)
	if !hasCameraFinding(findings, "CAMERA_OVERLAPS_PLAYER_HEADS", "camera.blue", true) {
		t.Fatalf("player-head overlap must be a warning: %+v", findings)
	}
	if hasCameraFinding(findings, "FRAME_COVERS_HUD", "camera.blue", false) {
		t.Fatalf("player-head overlap alone must not block: %+v", findings)
	}
}

func hasCameraFinding(findings []CameraZoneFinding, code, id string, warning bool) bool {
	for _, finding := range findings {
		if finding.Code == code && finding.ElementID == id && finding.Warning == warning {
			return true
		}
	}
	return false
}

func TestFitCameraToFreeAreaAspectRatiosAndMargins(t *testing.T) {
	free := Rect{X: 20, Y: 40, W: 520, H: 360}
	for _, ratio := range []string{"16:9", "4:3", "1:1", "9:16"} {
		t.Run(ratio, func(t *testing.T) {
			got, ok := FitCameraToFreeArea(free, ratio)
			if !ok {
				t.Fatal("fit failed")
			}
			if got.X < free.X+8 || got.Y < free.Y+8 || got.X+got.W > free.X+free.W-8 || got.Y+got.H > free.Y+free.H-8 {
				t.Fatalf("fit violates 8px inset: %+v", got)
			}
			want := map[string]float64{"16:9": 16.0 / 9, "4:3": 4.0 / 3, "1:1": 1, "9:16": 9.0 / 16}[ratio]
			if diff := got.W/got.H - want; diff < -1e-9 || diff > 1e-9 {
				t.Fatalf("aspect ratio = %v, want %v", got.W/got.H, want)
			}
		})
	}
	if _, ok := FitCameraToFreeArea(free, "wide"); ok {
		t.Fatal("unsupported aspect ratio unexpectedly fit")
	}
}

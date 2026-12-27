package frame

import "testing"

func TestMigrateV5EnlargesAndBottomAlignsDefaultCameras(t *testing.T) {
	p := DefaultProfile()
	p.SchemaVersion = V5SchemaVersion
	p.CameraZones = []CameraZone{
		{ID: "cameraBlue", Name: "Blue camera area", X: 0, Y: 772, W: 280, H: 204, On: true},
		{ID: "cameraRed", Name: "Red camera area", X: 1640, Y: 772, W: 280, H: 204, On: true},
	}
	for i := range p.Elements {
		switch p.Elements[i].ID {
		case "camera.blue":
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 8, 800, 264, 148.5
		case "camera.red":
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 1648, 800, 264, 148.5
		}
	}

	got := Migrate(p)
	if got.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d, want %d", got.SchemaVersion, SchemaVersion)
	}
	for _, want := range DefaultCameraElements() {
		camera := elByID(t, &got, want.ID)
		if camera.X != want.X || camera.Y != want.Y || camera.W != want.W || camera.H != want.H {
			t.Errorf("%s geometry = (%v,%v,%v,%v), want (%v,%v,%v,%v)",
				camera.ID, camera.X, camera.Y, camera.W, camera.H, want.X, want.Y, want.W, want.H)
		}
		if camera.Y+camera.H >= 984 {
			t.Errorf("%s overlaps the lower frame: bottom=%v", camera.ID, camera.Y+camera.H)
		}
	}
	for _, want := range DefaultCameraZones() {
		found := false
		for _, zone := range got.CameraZones {
			if zone.ID == want.ID {
				found = zone == want
			}
		}
		if !found {
			t.Errorf("camera zone %q was not migrated to its bottom layout", want.ID)
		}
	}
	if err := Validate(got); err != nil {
		t.Fatalf("migrated profile invalid: %v", err)
	}
}

func TestMigrateV5PreservesCustomCameraGeometry(t *testing.T) {
	p := DefaultProfile()
	p.SchemaVersion = V5SchemaVersion
	for i := range p.Elements {
		if p.Elements[i].ID == "camera.blue" {
			p.Elements[i].X = 28
		}
	}
	p.CameraZones = []CameraZone{{ID: "cameraBlue", Name: "Custom blue area", X: 0, Y: 700, W: 440, H: 270, On: true}}

	got := Migrate(p)
	camera := elByID(t, &got, "camera.blue")
	if camera.X != 28 {
		t.Fatalf("custom camera x = %v; want 28", camera.X)
	}
	if got.CameraZones[0].Name != "Custom blue area" || got.CameraZones[0].W != 440 {
		t.Fatalf("custom camera zone changed: %+v", got.CameraZones[0])
	}
}

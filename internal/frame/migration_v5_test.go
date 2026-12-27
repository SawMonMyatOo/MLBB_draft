package frame

import "testing"

func TestMigrateV4EnlargesDefaultCamerasAndZones(t *testing.T) {
	p := DefaultProfile()
	p.SchemaVersion = V4SchemaVersion
	p.CameraZones = []CameraZone{
		{ID: "cameraBlue", Name: "Blue camera area", X: 0, Y: 772, W: 215, H: 204, On: true},
		{ID: "cameraRed", Name: "Red camera area", X: 1705, Y: 772, W: 215, H: 204, On: true},
	}
	for i := range p.Elements {
		switch p.Elements[i].ID {
		case "camera.blue":
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 8, 856, 199, 112
		case "camera.red":
			p.Elements[i].X, p.Elements[i].Y, p.Elements[i].W, p.Elements[i].H = 1713, 856, 199, 112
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
	}
	for _, want := range DefaultCameraZones() {
		found := false
		for _, zone := range got.CameraZones {
			if zone.ID == want.ID {
				found = zone == want
			}
		}
		if !found {
			t.Errorf("camera zone %q was not enlarged to its default", want.ID)
		}
	}
	if err := Validate(got); err != nil {
		t.Fatalf("migrated profile invalid: %v", err)
	}
}

func TestMigrateV4PreservesCustomCameraLayout(t *testing.T) {
	p := DefaultProfile()
	p.SchemaVersion = V4SchemaVersion
	for i := range p.Elements {
		if p.Elements[i].ID == "camera.blue" {
			p.Elements[i].X = 20
		}
	}
	p.CameraZones = []CameraZone{{ID: "cameraBlue", Name: "Custom blue area", X: 0, Y: 760, W: 300, H: 220, On: true}}

	got := Migrate(p)
	camera := elByID(t, &got, "camera.blue")
	if camera.X != 20 {
		t.Fatalf("custom camera x = %v; want 20", camera.X)
	}
	if got.CameraZones[0].Name != "Custom blue area" || got.CameraZones[0].W != 300 {
		t.Fatalf("custom camera zone changed: %+v", got.CameraZones[0])
	}
}

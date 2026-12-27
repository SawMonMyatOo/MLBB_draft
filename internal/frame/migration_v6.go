package frame

import "time"

func migrateV5ToV6(p *Profile, originalFrom int) {
	if p.SchemaVersion >= SchemaVersion {
		return
	}

	defaultZones := DefaultCameraZones()
	oldZones := map[string]CameraZone{
		"cameraBlue": {ID: "cameraBlue", Name: "Blue camera area", X: 0, Y: 772, W: 280, H: 204, On: true},
		"cameraRed":  {ID: "cameraRed", Name: "Red camera area", X: 1640, Y: 772, W: 280, H: 204, On: true},
	}
	if len(p.CameraZones) == 0 {
		p.CameraZones = defaultZones
	} else {
		for i := range p.CameraZones {
			old, ok := oldZones[p.CameraZones[i].ID]
			if ok && p.CameraZones[i] == old {
				for _, next := range defaultZones {
					if next.ID == old.ID {
						p.CameraZones[i] = next
						break
					}
				}
			}
		}
	}

	defaultCameras := DefaultCameraElements()
	oldCameras := map[string]Element{
		"camera.blue": {ID: "camera.blue", X: 8, Y: 800, W: 264, H: 148.5},
		"camera.red":  {ID: "camera.red", X: 1648, Y: 800, W: 264, H: 148.5},
	}
	for i := range p.Elements {
		old, ok := oldCameras[p.Elements[i].ID]
		if !ok {
			continue
		}
		e := &p.Elements[i]
		if e.X != old.X || e.Y != old.Y || e.W != old.W || e.H != old.H {
			continue
		}
		for _, next := range defaultCameras {
			if next.ID == e.ID {
				e.X, e.Y, e.W, e.H = next.X, next.Y, next.W, next.H
				break
			}
		}
	}

	if p.MigratedFrom == 0 {
		p.MigratedFrom = originalFrom
		if p.MigratedFrom <= 0 {
			p.MigratedFrom = V5SchemaVersion
		}
	}
	p.MigrationAt = time.Now().UnixMilli()
	note := "Migrated frame profile from v5 to v6: enlarged and bottom-aligned the default camera slots."
	if p.MigrationNote != "" {
		p.MigrationNote += " " + note
	} else {
		p.MigrationNote = note
	}
}

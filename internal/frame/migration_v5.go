package frame

import "time"

func migrateV4ToV5(p *Profile, originalFrom int) {
	if p.SchemaVersion >= V5SchemaVersion {
		return
	}

	defaultZones := DefaultCameraZones()
	oldZones := map[string]CameraZone{
		"cameraBlue": {ID: "cameraBlue", Name: "Blue camera area", X: 0, Y: 772, W: 215, H: 204, On: true},
		"cameraRed":  {ID: "cameraRed", Name: "Red camera area", X: 1705, Y: 772, W: 215, H: 204, On: true},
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
		"camera.blue": {ID: "camera.blue", X: 8, Y: 856, W: 199, H: 112},
		"camera.red":  {ID: "camera.red", X: 1713, Y: 856, W: 199, H: 112},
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
			p.MigratedFrom = V4SchemaVersion
		}
	}
	p.MigrationAt = time.Now().UnixMilli()
	note := "Migrated frame profile from v4 to v5: enlarged the default blue and red camera slots."
	if p.MigrationNote != "" {
		p.MigrationNote += " " + note
	} else {
		p.MigrationNote = note
	}
}

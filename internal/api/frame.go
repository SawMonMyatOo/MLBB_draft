package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mlbb-draft/internal/frame"
	"mlbb-draft/internal/sse"
)

// frameState is persisted as DATA_DIR/frame.json. Rev is the frame revision,
// independent from the draft revision, and is carried by the SSE "frame"
// event ({rev, profile, …}).
type frameState struct {
	Rev         int64                    `json:"rev"`
	ActiveID    string                   `json:"activeId"`
	TestPattern bool                     `json:"testPattern"`
	Profiles    []frame.Profile          `json:"profiles"`
	Working     map[string]frame.Profile `json:"working,omitempty"`
	Casters     []Caster                 `json:"casters"`
	CasterShow  CasterShow               `json:"casterShow"`
	Heads       HeadsState               `json:"heads"`
	Cameras     CameraState              `json:"cameras"`
	Logos       FrameLogoState           `json:"logos"`
	// SkipMigration holds profile ids whose migration was explicitly undone by
	// an operator. They stay on schema v1 until "Migrate" is run again.
	SkipMigration map[string]bool `json:"skipMigration,omitempty"`
}

// FrameMediaRef is a Media Library item resolved for the overlay.
type FrameMediaRef struct {
	URL    string `json:"url"`
	Kind   string `json:"kind"`
	MIME   string `json:"mime"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Name   string `json:"name"`
}

// FrameProfileSummary is one row of GET /api/frame/profiles.
type FrameProfileSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mode      string `json:"mode"`
	Active    bool   `json:"active"`
	Elements  int    `json:"elements"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// loadFrameState reads frame.json or installs the default profile.
func (s *Service) loadFrameState() error {
	var fs frameState
	found, err := s.st.LoadDoc("frame.json", &fs)
	if err != nil {
		return fmt.Errorf("load frame: %w", err)
	}
	if !found || len(fs.Profiles) == 0 {
		fs = frameState{
			Rev:      1,
			ActiveID: frame.DefaultProfileID,
			Profiles: []frame.Profile{frame.DefaultProfile()},
		}
	}
	if fs.Working == nil {
		fs.Working = map[string]frame.Profile{}
	}
	if fs.SkipMigration == nil {
		fs.SkipMigration = map[string]bool{}
	}
	if fs.Rev <= 0 {
		fs.Rev = 1
	}
	migrated := false
	for i := range fs.Profiles {
		if fs.SkipMigration[fs.Profiles[i].ID] {
			switch fs.Profiles[i].SchemaVersion {
			case frame.V1SchemaVersion:
				fs.Profiles[i] = frame.NormalizeV1(fs.Profiles[i])
			case frame.PreviousSchemaVersion:
				fs.Profiles[i] = frame.NormalizeV2(fs.Profiles[i])
			}
			continue
		}
		if fs.Profiles[i].SchemaVersion < frame.SchemaVersion {
			s.backupProfileLocked(fs.Profiles[i])
			migrated = true
		}
		fs.Profiles[i] = frame.Migrate(fs.Profiles[i])
		frame.SyncCoverTargets(&fs.Profiles[i])
		frame.ResolveContrast(&fs.Profiles[i])
	}
	for id, w := range fs.Working {
		if fs.SkipMigration[id] {
			switch w.SchemaVersion {
			case frame.V1SchemaVersion:
				fs.Working[id] = frame.NormalizeV1(w)
			case frame.PreviousSchemaVersion:
				fs.Working[id] = frame.NormalizeV2(w)
			}
			continue
		}
		w = frame.Migrate(w)
		w.ID = id
		frame.SyncCoverTargets(&w)
		frame.ResolveContrast(&w)
		fs.Working[id] = w
	}
	// Validate stored profiles; replace broken ones with the default so a
	// corrupt frame.json can never take the server down.
	valid := fs.Profiles[:0]
	for _, p := range fs.Profiles {
		if err := frame.Validate(p); err != nil || validateCameraZones(p) != nil {
			migrated = true
			continue
		}
		valid = append(valid, p)
	}
	if len(valid) != len(fs.Profiles) {
		fs.Profiles = valid
	}
	if len(fs.Profiles) == 0 {
		fs.Profiles = []frame.Profile{frame.DefaultProfile()}
		migrated = true
	}
	if fs.findProfile(fs.ActiveID) < 0 {
		fs.ActiveID = fs.Profiles[0].ID
		migrated = true
	}
	for id := range fs.Working {
		if fs.findProfile(id) < 0 {
			delete(fs.Working, id)
			migrated = true
		}
	}
	if fs.Casters == nil {
		fs.Casters = []Caster{}
	}
	fs.Cameras = normalizeCameraState(fs.Cameras)
	fs.Logos = normalizeFrameLogoState(fs.Logos)
	if fs.CasterShow.AutoShowSec < 0 {
		fs.CasterShow.AutoShowSec = 0
	}
	s.frame = fs
	if !found || migrated {
		return s.saveFrameLocked()
	}
	return nil
}

func (fs *frameState) findProfile(id string) int {
	for i := range fs.Profiles {
		if fs.Profiles[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Service) saveFrameLocked() error {
	if err := s.st.SaveDoc("frame.json", s.frame); err != nil {
		s.log.Error("persist frame", "err", err)
		return err
	}
	return nil
}

// backupProfileLocked writes DATA_DIR/<id>.v<schema>.json once, before a
// profile is upgraded, so "Undo migration" can restore the original design.
// v1 profiles keep the historical <id>.v1.json name; v2 profiles use
// <id>.v2.json.
func (s *Service) backupProfileLocked(p frame.Profile) string {
	if p.SchemaVersion >= frame.SchemaVersion || p.SchemaVersion <= 0 {
		return ""
	}
	id := safeFilename(p.ID)
	if id == "" || id == "profile" {
		return ""
	}
	path := filepath.Join(s.st.Dir(), fmt.Sprintf("%s.v%d.json", id, p.SchemaVersion))
	if _, err := os.Stat(path); err == nil {
		return path
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return ""
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		s.log.Error("backup frame profile", "err", err, "path", path, "schema", p.SchemaVersion)
		return ""
	}
	return path
}

// backupV1ProfileLocked is kept for callers that explicitly handle v1.
func (s *Service) backupV1ProfileLocked(p frame.Profile) string {
	if p.SchemaVersion != frame.V1SchemaVersion {
		return s.backupProfileLocked(p)
	}
	return s.backupProfileLocked(p)
}

// FrameMigrationBackup describes a saved v1 profile that can be restored.
type FrameMigrationBackup struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	File          string `json:"file"`
	SchemaVersion int    `json:"schemaVersion"`
	Undone        bool   `json:"undone"`
	MigrationNote string `json:"migrationNote,omitempty"`
	MigrationAt   int64  `json:"migrationAt,omitempty"`
}

// FrameMigrationBackups lists available v1 backups and current migration notes.
func (s *Service) FrameMigrationBackups() []FrameMigrationBackup {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	dir := s.st.Dir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []FrameMigrationBackup{}
	}
	byID := map[string]FrameMigrationBackup{}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		var id string
		switch {
		case strings.HasSuffix(name, ".v3.json"):
			id = strings.TrimSuffix(name, ".v3.json")
		case strings.HasSuffix(name, ".v2.json"):
			id = strings.TrimSuffix(name, ".v2.json")
		case strings.HasSuffix(name, ".v1.json"):
			id = strings.TrimSuffix(name, ".v1.json")
		default:
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var p frame.Profile
		if json.Unmarshal(b, &p) != nil {
			continue
		}
		byID[id] = FrameMigrationBackup{
			ID: id, Name: p.Name, File: name,
			SchemaVersion: p.SchemaVersion, Undone: s.frame.SkipMigration[id],
		}
	}
	for _, p := range s.frame.Profiles {
		if b, ok := byID[p.ID]; ok {
			b.MigrationNote = p.MigrationNote
			b.MigrationAt = p.MigrationAt
			byID[p.ID] = b
		}
	}
	out := make([]FrameMigrationBackup, 0, len(byID))
	for _, b := range byID {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// FrameUndoMigration restores the newest versioned profile backup and prevents
// automatic re-migration until the operator explicitly chooses Migrate.
func (s *Service) FrameUndoMigration(id string) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if safeFilename(id) == "" || safeFilename(id) == "profile" {
		return frame.Profile{}, fmt.Errorf("%w: migration backup %s", ErrProfileNotFound, id)
	}
	// Prefer the most recent backup, then progressively older versions.
	var b []byte
	var err error
	for _, name := range []string{safeFilename(id) + ".v3.json", safeFilename(id) + ".v2.json", safeFilename(id) + ".v1.json"} {
		b, err = os.ReadFile(filepath.Join(s.st.Dir(), name))
		if err == nil {
			break
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return frame.Profile{}, fmt.Errorf("%w: migration backup %s", ErrProfileNotFound, id)
		}
		return frame.Profile{}, err
	}
	p := frame.Profile{}
	if json.Unmarshal(b, &p) != nil {
		return frame.Profile{}, fmt.Errorf("%w: corrupt backup", frame.ErrInvalid)
	}
	p.ID = id
	if p.SchemaVersion <= 0 || p.SchemaVersion >= frame.SchemaVersion {
		p.SchemaVersion = frame.PreviousSchemaVersion
	}
	if p.SchemaVersion == frame.V1SchemaVersion {
		p = frame.NormalizeV1(p)
	} else if p.SchemaVersion == frame.PreviousSchemaVersion {
		p = frame.NormalizeV2(p)
	}
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	if err := validateCameraZones(p); err != nil {
		return frame.Profile{}, err
	}
	i := s.frame.findProfile(id)
	if i < 0 {
		s.frame.Profiles = append(s.frame.Profiles, p)
		i = len(s.frame.Profiles) - 1
	} else {
		s.frame.Profiles[i] = p
	}
	p.MigrationNote = ""
	p.MigrationAt = 0
	p.MigratedFrom = 0
	if s.frame.SkipMigration == nil {
		s.frame.SkipMigration = map[string]bool{}
	}
	s.frame.SkipMigration[id] = true
	delete(s.frame.Working, id)
	s.frameChangedLocked(id == s.frame.ActiveID)
	return s.frame.Profiles[i].Clone(), nil
}

// FrameMigrateProfile re-applies the v1 -> v2 migration to a profile restored
// by Undo migration and removes the skip flag.
func (s *Service) FrameMigrateProfile(id string) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	s.backupV1ProfileLocked(s.frame.Profiles[i])
	p := frame.Migrate(s.frame.Profiles[i])
	p.ID = id
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	if err := validateCameraZones(p); err != nil {
		return frame.Profile{}, err
	}
	s.frame.Profiles[i] = p
	delete(s.frame.SkipMigration, id)
	delete(s.frame.Working, id)
	s.frameChangedLocked(id == s.frame.ActiveID)
	return p.Clone(), nil
}

// FrameCalibrationData returns the analyzer's reference presets and the live
// frame geometry / protected HUD zones for the calibration editor.
func (s *Service) FrameCalibrationData() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	p := s.frame.Profiles[s.frame.findProfile(s.frame.ActiveID)]
	return map[string]any{
		"presets":          frame.CapturePresets(),
		"frame":            p.Frame,
		"protectedZones":   p.Protected,
		"coverTargets":     p.CoverTargets,
		"defaultCover":     frame.DefaultCoverTargets(),
		"trimPresets":      frame.DefaultTrimPresets(),
		"trimContrastWarn": frame.TrimContrastWarning(p.Theme),
	}
}

// FrameAnalyzeCapture computes suggested OBS placement (pure, never applies).
func (s *Service) FrameAnalyzeCapture(req frame.AnalyzeRequest) (frame.CalibrationResult, error) {
	return frame.AnalyzeCapture(req)
}

// framePayloadLocked builds the public overlay payload. Caller holds frameMu.
// Media lookups take the media lock for a short copy; no caller holds the
// media lock while taking frameMu.
func (s *Service) framePayloadLocked() map[string]any {
	now := time.Now()
	p := s.frame.Profiles[s.frame.findProfile(s.frame.ActiveID)].Clone()
	logos := normalizeFrameLogoState(s.frame.Logos)
	for i := range p.Branding {
		if p.Branding[i].Key == "logo.center" && len(logos.Items) > 0 {
			p.Branding[i].MediaID = logos.Items[logos.ActiveIndex]
		}
	}
	for i := range p.Elements {
		if p.Elements[i].ID == "logo.center" {
			p.Elements[i].Visible = logos.Visible
		}
	}
	media := map[string]FrameMediaRef{}
	resolve := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if it, ok := s.MediaFind(id); ok {
			media[it.ID] = FrameMediaRef{
				URL: it.URL, Kind: it.Kind, MIME: it.MIME, Width: it.Width, Height: it.Height, Name: it.Name,
			}
		}
	}
	for _, ref := range frame.MediaRefs(p) {
		resolve(ref.MediaID)
	}
	// Caster photos are Media Library ids too; the overlay needs their URLs
	// to draw the cards. Only public-safe fields are exposed.
	for _, c := range s.frame.Casters {
		resolve(c.Photo)
	}
	shown := s.shownCastersLocked(now)
	show := s.publicCasterShowLocked(now, len(shown) > 0)
	st := s.Read()
	return map[string]any{
		"rev":         s.frame.Rev,
		"profile":     p,
		"media":       media,
		"testPattern": s.frame.TestPattern,
		"activeId":    s.frame.ActiveID,
		"casters":     shown,
		"casterShow":  show,
		"heads":       s.headsPayloadLocked(now),
		"cameras":     s.cameraOverlayLocked(),
		"logos":       logos,
		"lineups":     LineupsView(st),
		"heroBadge":   st.Settings.ShowHeroBadge,
	}
}

func (s *Service) broadcastFrameLocked() {
	payload := s.framePayloadLocked()
	if payload == nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		s.log.Error("marshal frame", "err", err)
		return
	}
	// ID 0: frame events use their own rev inside the payload and are not
	// part of the draft replay ring. Overlays re-fetch GET /api/frame on
	// reconnect, so a dropped frame event can never roll them back.
	s.hub.Broadcast(sse.Event{Name: "frame", Data: b})
}

// frameChangedLocked bumps the frame revision, persists and (for live
// changes) broadcasts the SSE "frame" event. Caller holds frameMu.
func (s *Service) frameChangedLocked(broadcast bool) {
	s.frame.Rev++
	_ = s.saveFrameLocked()
	if broadcast {
		s.broadcastFrameLocked()
	}
}

// FrameRead returns the public payload of the live frame.
func (s *Service) FrameRead() map[string]any {
	s.frameMu.Lock()
	p := s.framePayloadLocked()
	s.frameMu.Unlock()
	return p
}

// FrameProfiles lists profile summaries.
func (s *Service) FrameProfiles() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	out := make([]FrameProfileSummary, 0, len(s.frame.Profiles))
	for _, p := range s.frame.Profiles {
		out = append(out, FrameProfileSummary{
			ID: p.ID, Name: p.Name, Mode: p.Mode, Active: p.ID == s.frame.ActiveID,
			Elements: len(p.Elements), UpdatedAt: p.UpdatedAt,
		})
	}
	return map[string]any{"rev": s.frame.Rev, "activeId": s.frame.ActiveID, "profiles": out}
}

// FrameProfile returns the live profile by id.
func (s *Service) FrameProfile(id string) (frame.Profile, bool) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, false
	}
	return s.frame.Profiles[i].Clone(), true
}

// FrameWorking returns the working copy for id (or the active profile when
// id is empty) and whether a separate working copy exists.
func (s *Service) FrameWorking(id string) (frame.Profile, bool, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if id == "" {
		id = s.frame.ActiveID
	}
	w, ok := s.frame.Working[id]
	if ok {
		return w.Clone(), true, nil
	}
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, false, ErrProfileNotFound
	}
	return s.frame.Profiles[i].Clone(), false, nil
}

func (s *Service) persistProfileLocked(p frame.Profile, broadcast bool) {
	s.frame.Rev++
	if broadcast {
		// frameChangedLocked requires the profile to be installed first, so
		// only save here and broadcast after the caller installs it.
		_ = s.saveFrameLocked()
		return
	}
	_ = s.saveFrameLocked()
}

// FrameNewProfile creates a new inactive profile from the built-in default
// layout with a unique id and name ("New profile", "New profile 2", …).
func (s *Service) FrameNewProfile() (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	taken := func(name string) bool {
		ln := strings.ToLower(name)
		for _, p := range s.frame.Profiles {
			if strings.ToLower(p.Name) == ln {
				return true
			}
		}
		return false
	}
	name := "New profile"
	for i := 2; i < 100 && taken(name); i++ {
		name = fmt.Sprintf("New profile %d", i)
	}
	p := frame.DefaultProfile()
	p.ID = newProfileID(s.frame)
	p.Name = name
	p.UpdatedAt = time.Now().UnixMilli()
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	if err := validateCameraZones(p); err != nil {
		return frame.Profile{}, err
	}
	s.frame.Profiles = append(s.frame.Profiles, p.Clone())
	s.frameChangedLocked(false)
	return p.Clone(), nil
}

// FrameRev returns the current frame revision.
func (s *Service) FrameRev() int64 {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	return s.frame.Rev
}

// FrameActiveID returns the active profile id.
func (s *Service) FrameActiveID() string {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	return s.frame.ActiveID
}

// FrameCreateProfile stores a new, inactive profile.
func (s *Service) FrameCreateProfile(p frame.Profile) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.backupProfileLocked(p)
	p = frame.Migrate(p)
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if strings.TrimSpace(p.ID) == "" {
		p.ID = newProfileID(s.frame)
	}
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	if s.frame.findProfile(p.ID) >= 0 {
		return frame.Profile{}, fmt.Errorf("%w: %s", ErrProfileExists, p.ID)
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles = append(s.frame.Profiles, p.Clone())
	s.frameChangedLocked(false)
	return p.Clone(), nil
}

// FrameUpdateProfile replaces a stored profile (validated). Updating the
// active profile retints the live overlay immediately.
func (s *Service) FrameUpdateProfile(id string, p frame.Profile) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	p.ID = id
	if p.SchemaVersion < frame.SchemaVersion {
		s.backupProfileLocked(p)
	} else if s.frame.Profiles[i].SchemaVersion < frame.SchemaVersion {
		s.backupProfileLocked(s.frame.Profiles[i])
	}
	p = frame.Migrate(p)
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	if err := validateCameraZones(p); err != nil {
		return frame.Profile{}, err
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles[i] = p.Clone()
	s.frameChangedLocked(id == s.frame.ActiveID)
	return p.Clone(), nil
}

// FrameRenameProfile changes only the display name.
func (s *Service) FrameRenameProfile(id, name string) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return frame.Profile{}, fmt.Errorf("%w: name must be 1..80 characters", frame.ErrInvalid)
	}
	s.frame.Profiles[i].Name = name
	s.frame.Profiles[i].UpdatedAt = time.Now().UnixMilli()
	s.frameChangedLocked(id == s.frame.ActiveID)
	return s.frame.Profiles[i].Clone(), nil
}

// FrameDeleteProfile removes an inactive profile and its working copy.
func (s *Service) FrameDeleteProfile(id string) error {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	if id == s.frame.ActiveID {
		return fmt.Errorf("%w: activate another profile first", ErrProfileActive)
	}
	if len(s.frame.Profiles) <= 1 {
		return ErrProfileLast
	}
	s.frame.Profiles = append(s.frame.Profiles[:i], s.frame.Profiles[i+1:]...)
	delete(s.frame.Working, id)
	s.frameChangedLocked(false)
	return nil
}

// FrameActivate switches the live overlay to id with the next frame event;
// the browser overlay cross-fades (300 ms) without any restart.
func (s *Service) FrameActivate(id string) (map[string]any, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if s.frame.findProfile(id) < 0 {
		return nil, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	s.frame.ActiveID = id
	s.frameChangedLocked(true)
	return s.framePayloadLocked(), nil
}

// FrameDuplicate copies a profile under a new id.
func (s *Service) FrameDuplicate(id string) (frame.Profile, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	i := s.frame.findProfile(id)
	if i < 0 {
		return frame.Profile{}, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	cp := s.frame.Profiles[i].Clone()
	cp.ID = newProfileID(s.frame)
	name := strings.TrimSpace(cp.Name + " copy")
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	cp.Name = name
	cp.UpdatedAt = time.Now().UnixMilli()
	if err := frame.Validate(cp); err != nil {
		return frame.Profile{}, err
	}
	s.frame.Profiles = append(s.frame.Profiles, cp)
	s.frameChangedLocked(false)
	return cp.Clone(), nil
}

// FrameExport returns the profile as an indented JSON document.
func (s *Service) FrameExport(id string) ([]byte, error) {
	p, ok := s.FrameProfile(id)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	p.UpdatedAt = 0
	return json.MarshalIndent(p, "", "  ")
}

// FrameImport decodes, migrates and validates an exported profile. A
// colliding id gets a fresh one so importing never overwrites a design.
func (s *Service) FrameImport(raw []byte) (frame.Profile, error) {
	p, err := frame.DecodeProfile(raw)
	if err != nil {
		return frame.Profile{}, err
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if p.ID == "" || s.frame.findProfile(p.ID) >= 0 {
		p.ID = newProfileID(s.frame)
	}
	if p.SchemaVersion < frame.SchemaVersion {
		s.backupProfileLocked(p)
	}
	p.SchemaVersion = frame.SchemaVersion
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if err := frame.Validate(p); err != nil {
		return frame.Profile{}, err
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles = append(s.frame.Profiles, p.Clone())
	s.frameChangedLocked(false)
	return p.Clone(), nil
}

// FrameDiscardWorking removes an unpublished working copy without touching
// the live profile.
func (s *Service) FrameDiscardWorking(id string) error {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if id == "" {
		id = s.frame.ActiveID
	}
	if _, ok := s.frame.Working[id]; !ok {
		return fmt.Errorf("%w for %s", ErrNoWorkingCopy, id)
	}
	delete(s.frame.Working, id)
	return s.saveFrameLocked()
}

// FramePutWorking stores the editor's working copy for a profile. It never
// touches the live overlay until FramePublish is called.
func (s *Service) FramePutWorking(p frame.Profile) (int64, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	p = frame.Migrate(p)
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if err := frame.Validate(p); err != nil {
		return s.frame.Rev, err
	}
	if err := validateCameraZones(p); err != nil {
		return s.frame.Rev, err
	}
	if v := frame.ValidateHUDCover(p); len(v) > 0 {
		return s.frame.Rev, &frame.HUDCoverError{Violations: v}
	}
	if s.frame.findProfile(p.ID) < 0 {
		return s.frame.Rev, fmt.Errorf("%w: %s", ErrProfileNotFound, p.ID)
	}
	p.UpdatedAt = time.Now().UnixMilli()
	// Saving a working copy does not touch the live frame, so the live frame
	// revision is intentionally left unchanged (no SSE event either).
	s.frame.Working[p.ID] = p.Clone()
	if err := s.saveFrameLocked(); err != nil {
		return s.frame.Rev, err
	}
	return s.frame.Rev, nil
}

// FramePublish copies the working copy into the live profile, removes the
// working copy and broadcasts the new frame in one revision.
func (s *Service) FramePublish(id string) (map[string]any, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if id == "" {
		id = s.frame.ActiveID
	}
	i := s.frame.findProfile(id)
	if i < 0 {
		return nil, fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	w, ok := s.frame.Working[id]
	if !ok {
		return nil, fmt.Errorf("%w for %s", ErrNoWorkingCopy, id)
	}
	w.ID = id
	frame.SyncCoverTargets(&w)
	frame.ResolveContrast(&w)
	if err := frame.Validate(w); err != nil {
		return nil, err
	}
	if err := validateCameraZones(w); err != nil {
		return nil, err
	}
	if v := frame.ValidateHUDCover(w); len(v) > 0 {
		return nil, &frame.HUDCoverError{Violations: v}
	}
	w.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles[i] = w.Clone()
	delete(s.frame.Working, id)
	if id == s.frame.ActiveID {
		s.frameChangedLocked(true)
		return s.framePayloadLocked(), nil
	}
	// Publishing an inactive profile leaves the live overlay untouched: no
	// revision bump and no SSE event.
	if err := s.saveFrameLocked(); err != nil {
		return nil, err
	}
	return s.framePayloadLocked(), nil
}

// FrameSetTestPattern turns the calibration test pattern on/off. Only the
// "on" state is ever sent to the overlay, so operator-only UI never renders.
func (s *Service) FrameSetTestPattern(on bool) map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.frame.TestPattern = on
	s.frameChangedLocked(true)
	return s.framePayloadLocked()
}

// frameMediaChanged is called after any media/caster change that could alter
// what the frame resolves. It bumps the frame revision and broadcasts.
func (s *Service) frameMediaChanged() {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.frameChangedLocked(true)
}

func newProfileID(fs frameState) string {
	for i := 0; i < 100; i++ {
		id := "profile-" + randomHex(4)
		if fs.findProfile(id) < 0 {
			return id
		}
	}
	return "profile-" + randomHex(8)
}

// sortedCastersLocked returns casters ordered by Order then by slice position.
func (s *Service) sortedCastersLocked() []Caster {
	out := append([]Caster(nil), s.frame.Casters...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// shownCastersLocked returns the casters the overlay may show right now.
func (s *Service) shownCastersLocked(now time.Time) []Caster {
	out := []Caster{}
	if !s.casterShowActiveLocked(now) {
		return out
	}
	for _, c := range s.sortedCastersLocked() {
		if c.Visible {
			out = append(out, c)
		}
	}
	return out
}

func (s *Service) casterShowActiveLocked(now time.Time) bool {
	sh := s.frame.CasterShow
	if !sh.Visible {
		return false
	}
	if sh.HideAt > 0 && now.UnixMilli() >= sh.HideAt {
		return false
	}
	return true
}

// CasterShowView is the public "show casters" state sent to overlays.
type CasterShowView struct {
	Visible           bool   `json:"visible"`
	HideAt            int64  `json:"hideAt,omitempty"`
	AutoShowSec       int    `json:"autoShowSec"`
	CornerTagCasterID string `json:"cornerTagCasterId,omitempty"`
	CornerTagVisible  bool   `json:"cornerTagVisible"`
	CornerTagName     string `json:"cornerTagName,omitempty"`
}

func (s *Service) publicCasterShowLocked(now time.Time, anyShown bool) CasterShowView {
	active := s.casterShowActiveLocked(now)
	v := CasterShowView{
		Visible: active && anyShown, AutoShowSec: s.frame.CasterShow.AutoShowSec,
		CornerTagCasterID: s.frame.CasterShow.CornerTagCasterID,
		CornerTagVisible:  s.frame.CasterShow.CornerTagVisible,
		CornerTagName:     s.frame.CasterShow.CornerTagName,
	}
	if active && anyShown {
		v.HideAt = s.frame.CasterShow.HideAt
	}
	return v
}

// autoShowCastersOnGameChange implements "Auto-show for N seconds at the
// start of each game": triggered when the game number changes.
func (s *Service) autoShowCastersOnGameChange(prev, next int) {
	if prev == next {
		return
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	sec := s.frame.CasterShow.AutoShowSec
	if sec <= 0 {
		return
	}
	any := false
	for _, c := range s.frame.Casters {
		if c.Visible {
			any = true
			break
		}
	}
	if !any {
		return
	}
	s.frame.CasterShow.Visible = true
	s.frame.CasterShow.HideAt = time.Now().Add(time.Duration(sec) * time.Second).UnixMilli()
	s.frameChangedLocked(true)
}

// FrameHandlers uses this shared helper to decode an optional JSON body.
func decodeOptionalJSON(raw []byte, dst any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

// isNotFound lets handlers treat wrapped not-found errors uniformly.
func isNotFound(err error) bool {
	return errors.Is(err, ErrProfileNotFound) || errors.Is(err, ErrMediaNotFound) || errors.Is(err, ErrCasterNotFound) || errors.Is(err, ErrFolderNotFound)
}

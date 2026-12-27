package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/frame"
	"mlbb-draft/internal/media"
)

// maxMediaBody caps one multipart upload request (a few files at once) and
// the ZIP import path (50 MB archive + form overhead).
const maxMediaBody = 56 << 20

// readRawBody reads a bounded request body.
func readRawBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	b, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "request body is too large")
		} else {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "could not read request body")
		}
		return nil, false
	}
	return b, true
}

// --- Frame: public read -----------------------------------------------------

// handleFrame implements GET /api/frame: the active profile, resolved media
// URLs, caster strip state and the calibration test-pattern flag.
func (s *Server) handleFrame(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.FrameRead())
}

// handleFrameProfiles implements GET /api/frame/profiles.
func (s *Server) handleFrameProfiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.FrameProfiles())
}

// handleFrameProfileGet implements GET /api/frame/profiles/{id}.
func (s *Server) handleFrameProfileGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.svc.FrameProfile(id)
	if !ok {
		writeError(w, http.StatusNotFound, "PROFILE_NOT_FOUND", "profile not found: "+id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": p})
}

// handleFrameWorking implements GET /api/frame/working?id= (admin). It
// returns the unpublished working copy when one exists, otherwise the live
// profile, plus hasWorkingCopy so the editor can show Publish / Revert.
func (s *Server) handleFrameWorking(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	p, has, err := s.svc.FrameWorking(id)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profile": p, "hasWorkingCopy": has, "rev": s.svc.FrameRev(),
		"activeId": s.svc.FrameActiveID(),
	})
}

// handleFrameProfileCreate implements POST /api/frame/profiles. An empty
// body creates a new profile from the built-in default layout; a JSON body is
// validated as a full profile (a missing id is generated).
func (s *Server) handleFrameProfileCreate(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, 8<<20)
	if !ok {
		return
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		out, err := s.svc.FrameNewProfile()
		if err != nil {
			writeServiceError(w, err, s.log)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "profile": out})
		return
	}
	var p frame.Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		writeError(w, http.StatusBadRequest, "PROFILE_INVALID", "invalid JSON: "+err.Error())
		return
	}
	out, err := s.svc.FrameCreateProfile(p)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "profile": out})
}

// handleFrameProfilePut implements PUT /api/frame/profiles/{id}.
func (s *Server) handleFrameProfilePut(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, 8<<20)
	if !ok {
		return
	}
	var p frame.Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		writeError(w, http.StatusBadRequest, "PROFILE_INVALID", "invalid JSON: "+err.Error())
		return
	}
	out, err := s.svc.FrameUpdateProfile(r.PathValue("id"), p)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": out, "rev": s.svc.FrameRev()})
}

// handleFrameProfilePatch implements PATCH /api/frame/profiles/{id}: rename.
func (s *Server) handleFrameProfilePatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	out, err := s.svc.FrameRenameProfile(r.PathValue("id"), req.Name)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": out, "rev": s.svc.FrameRev()})
}

// handleFrameProfileDelete implements DELETE /api/frame/profiles/{id}.
func (s *Server) handleFrameProfileDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.FrameDeleteProfile(r.PathValue("id")); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rev": s.svc.FrameRev()})
}

// handleFrameActivate implements POST /api/frame/profiles/{id}/activate.
func (s *Server) handleFrameActivate(w http.ResponseWriter, r *http.Request) {
	payload, err := s.svc.FrameActivate(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "activeId": s.svc.FrameActiveID(), "frame": payload})
}

// handleFrameDuplicate implements POST /api/frame/profiles/{id}/duplicate.
func (s *Server) handleFrameDuplicate(w http.ResponseWriter, r *http.Request) {
	out, err := s.svc.FrameDuplicate(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "profile": out})
}

// handleFrameExport implements GET /api/frame/profiles/{id}/export.
func (s *Server) handleFrameExport(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.FrameExport(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	id := r.PathValue("id")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="frame-`+safeFilename(id)+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// handleFrameImport implements POST /api/frame/import (raw JSON profile, the
// same document produced by export).
func (s *Server) handleFrameImport(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, 8<<20)
	if !ok {
		return
	}
	p, err := s.svc.FrameImport(raw)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "profile": p})
}

// handleFramePutWorking implements PUT /api/frame/working (raw JSON profile).
// It only stores the editor's working copy; the live overlay is unchanged
// until POST /api/frame/publish.
func (s *Server) handleFramePutWorking(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, 8<<20)
	if !ok {
		return
	}
	p, err := frame.DecodeProfile(raw)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	rev, err := s.svc.FramePutWorking(p)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	warnings := frame.CoverWarnings(p)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rev": rev, "warnings": warnings})
}

// handleFrameDiscardWorking implements DELETE /api/frame/working?id=.
func (s *Server) handleFrameDiscardWorking(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if err := s.svc.FrameDiscardWorking(id); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rev": s.svc.FrameRev()})
}

// handleFramePublish implements POST /api/frame/publish. Body {"id": "..."}
// is optional and defaults to the active profile. Publishing copies the
// working copy live and emits one SSE "frame" event.
func (s *Server) handleFramePublish(w http.ResponseWriter, r *http.Request) {
	req := struct {
		ID string `json:"id"`
	}{}
	if r.ContentLength != 0 {
		if !readJSON(w, r, &req) {
			return
		}
	}
	id := strings.TrimSpace(req.ID)
	warnings := []frame.CoverWarning{}
	if wp, _, werr := s.svc.FrameWorking(id); werr == nil {
		warnings = frame.CoverWarnings(wp)
	}
	payload, err := s.svc.FramePublish(id)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "frame": payload, "warnings": warnings})
}

// handleFrameContrastReport implements GET /api/frame/contrast-report: the
// deterministic contrast report of the active live profile plus non-blocking
// cover warnings. Admin-only because it exposes operator warnings.
func (s *Server) handleFrameContrastReport(w http.ResponseWriter, r *http.Request) {
	p, ok := s.svc.FrameProfile(s.svc.FrameActiveID())
	if !ok {
		writeError(w, http.StatusNotFound, "PROFILE_NOT_FOUND", "active profile not found")
		return
	}
	out := frame.ContrastSummary(p)
	out["coverWarnings"] = frame.CoverWarnings(p)
	out["rev"] = s.svc.FrameRev()
	writeJSON(w, http.StatusOK, out)
}

// handleFrameTestPattern implements POST /api/frame/testpattern {on: bool}.
func (s *Server) handleFrameTestPattern(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On *bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.On == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "on is required")
		return
	}
	payload := s.svc.FrameSetTestPattern(*req.On)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "on": *req.On, "frame": payload})
}

// handleFrameCalibration implements GET /api/frame/calibration: reference
// presets, live frame geometry, protected zones and trim presets. Public-safe
// (no operator-only information).
func (s *Server) handleFrameCalibration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.FrameCalibrationData())
}

// handleFrameCalibrationAnalyze implements POST /api/frame/calibration/analyze.
// It returns OBS crop/position/scale and suggested protected zones; nothing is
// applied automatically (result.applied is always false).
func (s *Server) handleFrameCalibrationAnalyze(w http.ResponseWriter, r *http.Request) {
	var req frame.AnalyzeRequest
	if !readJSON(w, r, &req) {
		return
	}
	out, err := s.svc.FrameAnalyzeCapture(req)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": out})
}

// handleFrameMigrations implements GET /api/frame/migrations (admin).
func (s *Server) handleFrameMigrations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"backups": s.svc.FrameMigrationBackups()})
}

// handleFrameMigrationUndo implements POST /api/frame/migrations/{id}/undo.
func (s *Server) handleFrameMigrationUndo(w http.ResponseWriter, r *http.Request) {
	p, err := s.svc.FrameUndoMigration(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "profile": p, "rev": s.svc.FrameRev(),
		"backups": s.svc.FrameMigrationBackups(),
	})
}

// handleFrameMigrateProfile implements POST /api/frame/profiles/{id}/migrate.
func (s *Server) handleFrameMigrateProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.svc.FrameMigrateProfile(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "profile": p, "rev": s.svc.FrameRev(),
		"backups": s.svc.FrameMigrationBackups(),
	})
}

// --- Series -----------------------------------------------------------------

// handleSeriesScore implements POST /api/series/score {side, delta}.
func (s *Server) handleSeriesScore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Side  string `json:"side"`
		Delta *int   `json:"delta"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Delta == nil {
		writeError(w, http.StatusBadRequest, "INVALID_STEP", "delta is required")
		return
	}
	if err := s.svc.Do(func(e *draft.Engine) error { return e.AdjustScore(req.Side, *req.Delta) }); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	st := s.svc.Read()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "revision": s.svc.Revision(),
		"blueScore": st.Blue.Score, "redScore": st.Red.Score,
		"winsNeeded": draft.WinsNeeded(st.Tournament.BestOf), "bestOf": st.Tournament.BestOf,
	})
}

// handleSeriesPatch implements PATCH /api/series {gameNo?, bestOf?, season?}.
func (s *Server) handleSeriesPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GameNo *int    `json:"gameNo"`
		BestOf *int    `json:"bestOf"`
		Season *string `json:"season"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	beforeGame := s.svc.Read().Tournament.GameNumber()
	if err := s.svc.Do(func(e *draft.Engine) error {
		return e.SetSeries(req.GameNo, req.BestOf, req.Season)
	}); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	// commitStateLocked already ran the auto-show check, so nothing more is
	// needed here beyond reporting the new state.
	st := s.svc.Read()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "revision": s.svc.Revision(), "tournament": st.Tournament,
		"previousGameNo": beforeGame,
		"winsNeeded":     draft.WinsNeeded(st.Tournament.BestOf),
	})
}

// handleSeriesReset implements POST /api/series/reset.
func (s *Server) handleSeriesReset(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Do(func(e *draft.Engine) error { return e.ResetSeries() }); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	st := s.svc.Read()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "revision": s.svc.Revision(),
		"blueScore": st.Blue.Score, "redScore": st.Red.Score,
		"gameNo": st.Tournament.GameNumber(),
	})
}

// --- Casters ----------------------------------------------------------------

// handleCasters implements GET /api/casters.
func (s *Server) handleCasters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.CastersView())
}

// handleCasterCreate implements POST /api/casters.
func (s *Server) handleCasterCreate(w http.ResponseWriter, r *http.Request) {
	req := struct {
		Name    string `json:"name"`
		Role    string `json:"role"`
		Handle  string `json:"handle"`
		Photo   string `json:"photo"`
		Color   string `json:"color"`
		Visible *bool  `json:"visible"`
		Order   int    `json:"order"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	c := Caster{Name: req.Name, Role: req.Role, Handle: req.Handle, Photo: req.Photo, Color: req.Color, Visible: true, Order: req.Order}
	if req.Visible != nil {
		c.Visible = *req.Visible
	}
	out, err := s.svc.CasterCreate(c)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "caster": out})
}

// handleCasterPatch implements PATCH /api/casters/{id}.
func (s *Server) handleCasterPatch(w http.ResponseWriter, r *http.Request) {
	var p CasterPatch
	if !readJSON(w, r, &p) {
		return
	}
	out, err := s.svc.CasterUpdate(r.PathValue("id"), p)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "caster": out})
}

// handleCasterDelete implements DELETE /api/casters/{id}.
func (s *Server) handleCasterDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CasterDelete(r.PathValue("id")); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleCasterSettings implements PATCH /api/casters/settings {autoShowSec}.
func (s *Server) handleCasterSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoShowSec *int `json:"autoShowSec"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.AutoShowSec == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "autoShowSec is required")
		return
	}
	sh, err := s.svc.CasterSetSettings(*req.AutoShowSec)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "show": sh})
}

// handleCasterCornerTag saves the editable caster microphone tag.
func (s *Server) handleCasterCornerTag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string  `json:"name"`
		CasterID *string `json:"casterId"`
		Visible  *bool   `json:"visible"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Visible == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "visible is required")
		return
	}
	var sh CasterShow
	var err error
	if req.CasterID != nil {
		sh, err = s.svc.CasterSelectCornerTag(*req.CasterID, *req.Visible)
	} else {
		sh, err = s.svc.CasterSetCornerTag(req.Name, *req.Visible)
	}
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "show": sh})
}

// handleCastersShow implements POST /api/casters/show {seconds?, stay?}.
// Omitting the body (or stay=true, or seconds=0) keeps the strip up until
// POST /api/casters/hide; a positive seconds value auto-hides after N seconds.
func (s *Server) handleCastersShow(w http.ResponseWriter, r *http.Request) {
	req := struct {
		Seconds int  `json:"seconds"`
		Stay    bool `json:"stay"`
	}{}
	if r.ContentLength != 0 {
		if !readJSON(w, r, &req) {
			return
		}
	}
	sh, err := s.svc.CasterShowStrip(req.Seconds, req.Stay)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "show": sh})
}

// handleCastersHide implements POST /api/casters/hide.
func (s *Server) handleCastersHide(w http.ResponseWriter, r *http.Request) {
	sh := s.svc.CasterHideStrip()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "show": sh})
}

// --- Media Library ----------------------------------------------------------

// mediaFolderAndTags pulls the optional folder and comma/array tags from a
// multipart form.
func mediaFolderAndTags(r *http.Request) (folder string, tags []string) {
	folder = strings.TrimSpace(r.FormValue("folder"))
	for _, raw := range r.MultipartForm.Value["tags"] {
		tags = append(tags, raw)
	}
	if len(tags) == 1 && strings.HasPrefix(strings.TrimSpace(tags[0]), "[") {
		var arr []string
		if json.Unmarshal([]byte(tags[0]), &arr) == nil {
			tags = arr
		}
	}
	return folder, tags
}

// handleMediaList implements GET /api/media?folder=&q=&kind=. folder accepts
// a folder id or name; "all" or empty lists every folder.
func (s *Server) handleMediaList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	folders, items := s.svc.MediaList(q.Get("folder"), q.Get("q"), q.Get("kind"))
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders, "items": items})
}

// handleMediaUpload implements POST /api/media (multipart, one or more "file"
// parts; fields "folder" and "tags" are optional). Every file is processed
// independently: valid files are stored and reported in items, invalid files
// in errors. If nothing succeeds, the first error's status/code is returned.
func (s *Server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMediaBody)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "upload is too large")
		} else {
			writeError(w, http.StatusBadRequest, "BAD_MULTIPART", "invalid multipart form")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		files = r.MultipartForm.File["files"]
	}
	if len(files) == 0 {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "at least one file field is required")
		return
	}
	if len(files) > 100 {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "at most 100 files per upload")
		return
	}
	folder, tags := mediaFolderAndTags(r)
	result := MediaUploadResult{Items: []MediaItem{}, Errors: []string{}}
	var firstErr error
	for _, fh := range files {
		data, err := readPartFile(fh, 11<<20)
		if err != nil {
			result.Errors = append(result.Errors, fh.Filename+": "+err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		it, err := s.svc.AddMediaFile(folder, fh.Filename, data, tags)
		if err != nil {
			result.Errors = append(result.Errors, fh.Filename+": "+err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		result.Items = append(result.Items, it)
	}
	if len(result.Items) == 0 {
		if firstErr == nil {
			firstErr = ErrUnsupportedMedia
		}
		writeServiceError(w, firstErr, s.log)
		return
	}
	if len(result.Items) > 0 {
		s.svc.frameMediaChanged()
	}
	status := http.StatusCreated
	if len(result.Errors) == 0 {
		result.Errors = nil
	}
	writeJSON(w, status, map[string]any{"ok": true, "items": result.Items, "errors": result.Errors})
}

func readPartFile(fh *multipart.FileHeader, max int64) ([]byte, error) {
	if fh.Size > max {
		return nil, assets.ErrTooLarge
	}
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, assets.ErrTooLarge
	}
	return b, nil
}

// handleMediaZip implements POST /api/media/zip (multipart: "file" or
// "archive" ZIP, optional "folder" and "tags"). Archives are validated in
// memory before anything is stored; directory names become folders.
func (s *Server) handleMediaZip(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMediaBody+media.MaxZipArchive)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, http.StatusRequestEntityTooLarge, "ZIP_TOO_LARGE", "zip archive is too large")
		} else {
			writeError(w, http.StatusBadRequest, "BAD_MULTIPART", "invalid multipart form")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	fh := firstFile(r, "file", "archive")
	if fh == nil {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "archive file field is required")
		return
	}
	data, err := readPartFile(fh, media.MaxZipArchive+1)
	if err != nil {
		if errors.Is(err, assets.ErrTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "ZIP_TOO_LARGE", "zip archive is too large")
			return
		}
		writeError(w, http.StatusBadRequest, "ZIP_UNSAFE", err.Error())
		return
	}
	if len(data) > media.MaxZipArchive {
		writeError(w, http.StatusRequestEntityTooLarge, "ZIP_TOO_LARGE", "zip archive is too large")
		return
	}
	folder, tags := mediaFolderAndTags(r)
	items, skipped, err := s.svc.ImportMediaZip(folder, data, tags)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.svc.frameMediaChanged()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "items": items, "skipped": skipped})
}

func firstFile(r *http.Request, names ...string) *multipart.FileHeader {
	if r.MultipartForm == nil {
		return nil
	}
	for _, n := range names {
		if fs := r.MultipartForm.File[n]; len(fs) > 0 {
			return fs[0]
		}
	}
	return nil
}

// handleMediaFolderCreate implements POST /api/media/folders {name}.
func (s *Server) handleMediaFolderCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	f, err := s.svc.AddMediaFolder(req.Name)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "folder": f})
}

// handleMediaFolderPatch implements PATCH /api/media/folders/{id} {name}.
func (s *Server) handleMediaFolderPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	f, err := s.svc.RenameMediaFolder(r.PathValue("id"), req.Name)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "folder": f})
}

// handleMediaFolderDelete implements DELETE /api/media/folders/{id}.
func (s *Server) handleMediaFolderDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteMediaFolder(r.PathValue("id")); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMediaUsage implements GET /api/media/{id}/usage. It reports every
// frame profile (live or working copy) and every caster that uses the item.
func (s *Server) handleMediaUsage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.svc.MediaFind(id); !ok {
		writeError(w, http.StatusNotFound, "MEDIA_NOT_FOUND", "media item not found: "+id)
		return
	}
	usage := s.svc.MediaUsage(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "inUse": len(usage) > 0, "usage": usage,
		"casters": s.svc.CasterPhotoRefs(id),
	})
}

// handleMediaPatch implements PATCH /api/media/{id} {name?, folder?, tags?}.
func (s *Server) handleMediaPatch(w http.ResponseWriter, r *http.Request) {
	var p MediaPatch
	if !readJSON(w, r, &p) {
		return
	}
	it, err := s.svc.UpdateMedia(r.PathValue("id"), p)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": it})
}

// handleMediaDelete implements DELETE /api/media/{id}?force=1. Deleting an
// item referenced by a profile or a caster returns 409 MEDIA_IN_USE unless
// force is set.
func (s *Server) handleMediaDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if err := s.svc.DeleteMedia(id, force); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.svc.frameMediaChanged()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "forced": force})
}

// handleMediaBlob serves content-addressed SVG and font files from
// DATA_DIR/media. Like /assets the URL contains the sha256 of the bytes, so
// the response is immutable with a strong ETag. SVG is always served with a
// sandbox CSP (and nosniff) so it can only ever be used as an <img> source.
func (s *Server) handleMediaBlob(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	if !mediaBlobRE(p) {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.svc.MediaDir(), filepath.FromSlash(p))
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	name := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(name))
	w.Header().Set("Content-Type", media.FontMIME(ext))
	if ext == ".svg" {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		w.Header().Set("ETag", `"`+name[:dot]+`"`)
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func safeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "profile"
	}
	return b.String()
}

// itoa is a tiny helper for query parameters.
func queryInt(r *http.Request, key string, def int) int {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// --- Frame heads & lineups -------------------------------------------------

func (s *Server) handleFrameHeads(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.FrameHeads())
}

func (s *Server) handleFrameHeadsSet(w http.ResponseWriter, r *http.Request) {
	req := struct {
		Blue *bool `json:"blue"`
		Red  *bool `json:"red"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Blue == nil && req.Red == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "blue or red is required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "heads": s.svc.FrameSetHeads(req.Blue, req.Red)})
}

func (s *Server) handleFrameHeadsToggle(w http.ResponseWriter, r *http.Request) {
	req := struct {
		Side string `json:"side"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	out, err := s.svc.FrameToggleHeads(req.Side)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "heads": out})
}

func (s *Server) handleLineupPut(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	req := struct {
		Mode             string `json:"mode"`
		Order            []int  `json:"order"`
		CopyPrevious     bool   `json:"copyPrevious"`
		CopyFromPrevious bool   `json:"copyFromPrevious"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	var order [5]int
	hasOrder := req.Order != nil
	if hasOrder {
		if len(req.Order) != 5 {
			writeError(w, http.StatusBadRequest, "INVALID_ORDER", "order must be a permutation of [0,1,2,3,4]")
			return
		}
		copy(order[:], req.Order)
	}
	copyPrev := req.CopyPrevious || req.CopyFromPrevious
	out, err := s.svc.LineupSet(side, req.Mode, order, hasOrder, copyPrev)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleLineupByHeroes(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	req := struct {
		HeroIDs []int `json:"heroIds"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	out, err := s.svc.LineupByHeroes(side, req.HeroIDs)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleLineupCopyPrevious(w http.ResponseWriter, r *http.Request) {
	out, err := s.svc.LineupCopyPrevious(r.PathValue("side"))
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

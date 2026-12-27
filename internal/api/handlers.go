package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"mlbb-draft/internal/draft"
)

const maxRestoreBytes = 512 << 20

func validSide(side string) bool {
	return side == draft.SideBlue || side == draft.SideRed
}

func (s *Server) runCommand(w http.ResponseWriter, fn func(*draft.Engine) error) {
	if err := s.svc.Do(fn); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.writeOK(w)
}

func (s *Server) cmdStart(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.Start() })
}

func (s *Server) cmdPause(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.Pause() })
}

func (s *Server) cmdResume(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.Resume() })
}

func (s *Server) cmdReset(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Do(func(e *draft.Engine) error { return e.Reset() }); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.svc.ResetHeadsForReset()
	s.writeOK(w)
}

func (s *Server) cmdUndo(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.Undo() })
}

func (s *Server) cmdSkipSlot(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.SkipSlot() })
}

func (s *Server) cmdSkipTurn(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.SkipTurn() })
}

func (s *Server) cmdFinishSwap(w http.ResponseWriter, r *http.Request) {
	s.runCommand(w, func(e *draft.Engine) error { return e.FinishSwap() })
}

func (s *Server) cmdLock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExpectedStep *int   `json:"expectedStep"`
		HeroID       int    `json:"heroId"`
		Slot         int    `json:"slot"`
		PlayerIndex  int    `json:"playerIndex"`
		SpellID      string `json:"spellId"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ExpectedStep == nil {
		writeError(w, http.StatusConflict, "STALE_STEP", "expectedStep is required")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error {
		return e.Lock(*req.ExpectedStep, req.HeroID, req.Slot, req.PlayerIndex, req.SpellID)
	})
}

func (s *Server) cmdPatchPick(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	slot, err := strconv.Atoi(r.PathValue("slot"))
	if err != nil || slot < 1 {
		writeError(w, http.StatusBadRequest, "INVALID_SLOT", "slot must be a positive integer")
		return
	}
	var req struct {
		SpellID     *string `json:"spellId"`
		PlayerIndex *int    `json:"playerIndex"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.runCommand(w, func(e *draft.Engine) error {
		return e.PatchPick(side, slot, req.SpellID, req.PlayerIndex)
	})
}

func (s *Server) cmdSwap(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Side string `json:"side"`
		I    int    `json:"i"`
		J    int    `json:"j"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.Swap(req.Side, req.I, req.J) })
}

func (s *Server) handleSetSequence(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Turns []draft.Turn `json:"turns"`
		Steps []draft.Step `json:"steps"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var turns []draft.Turn
	switch {
	case req.Turns != nil:
		turns = req.Turns
	case req.Steps != nil:
		// Legacy flat-step payload: merge consecutive identical steps.
		turns = draft.TurnsFromSteps(req.Steps)
	default:
		writeError(w, http.StatusBadRequest, "INVALID_SEQUENCE", "turns is required")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetSequence(turns) })
}

func (s *Server) handlePreset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name != "ranked" && name != "tournament" && name != "legacy20" {
		writeError(w, http.StatusBadRequest, "INVALID_SEQUENCE", "unknown preset")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.LoadPreset(name) })
}

type settingsPatch struct {
	BanTimer        *int    `json:"banTimer"`
	PickTimer       *int    `json:"pickTimer"`
	SwapTimer       *int    `json:"swapTimer"`
	PrepTimer       *int    `json:"prepTimer"`
	OvertimeTimer   *int    `json:"overtimeTimer"`
	AutoAdvance     *bool   `json:"autoAdvance"`
	SoundAlerts     *bool   `json:"soundAlerts"`
	WarnAt10        *bool   `json:"warnAt10"`
	CritAt5         *bool   `json:"critAt5"`
	OnTimeout       *string `json:"onTimeout"`
	ShowPlayerNames *bool   `json:"showPlayerNames"`
	ShowHeroRoles   *bool   `json:"showHeroRoles"`
	ShowTeamLogos   *bool   `json:"showTeamLogos"`
	ShowHexBg       *bool   `json:"showHexBg"`
	ShowDraftOrder  *bool   `json:"showDraftOrder"`
	HeroSortOrder   *string `json:"heroSortOrder"`
	// "Show on stream" group (section D). Pointer bools so an explicit
	// false is distinguishable from an omitted key.
	ShowTimer                 *bool `json:"showTimer"`
	ShowActionLabel           *bool `json:"showActionLabel"`
	ShowTournamentBar         *bool `json:"showTournamentBar"`
	ChevronTowardCenter       *bool `json:"chevronTowardCenter"`
	ShowScores                *bool `json:"showScores"`
	ShowPauseIndicator        *bool `json:"showPauseIndicator"`
	ShowHeroBadge             *bool `json:"showHeroBadge"`
	HeadsDefaultVisible       *bool `json:"headsDefaultVisible"`
	KeepLineupOrder           *bool `json:"keepLineupOrder"`
	ResetRoleChipAfterLock    *bool `json:"resetRoleChipAfterLock"`
	AutoHideHeadsSec          *int  `json:"autoHideHeadsSec"`
	AutoShowHeadsOnGameChange *bool `json:"autoShowHeadsOnGameChange"`
	// Seventh follow-up settings.
	ShowLaneIcon          *bool   `json:"showLaneIcon"`
	RoleIconsJSON         *string `json:"roleIcons"`
	RoleIconsImportedJSON *string `json:"roleIconsImported,omitempty"`
	LoadingLayout         *string `json:"loadingLayout"`
	LoadingRoleLabel      *bool   `json:"loadingRoleLabel"`
	LoadingFit            *string `json:"loadingFit"`
	LoadingHeroZone       *int    `json:"loadingHeroZone"`
	LoadingPlayer         *string `json:"loadingPlayer"`
	LoadingGap            *int    `json:"loadingGap"`
	LoadingMargin         *int    `json:"loadingMargin"`
	LoadingNameSize       *int    `json:"loadingNameSize"`
	RenditionSizesJSON    *string `json:"renditionSizes,omitempty"`
}

func (p settingsPatch) apply(st *draft.Settings) {
	setInt := func(dst *int, src *int) {
		if src != nil {
			*dst = *src
		}
	}
	setBool := func(dst *bool, src *bool) {
		if src != nil {
			*dst = *src
		}
	}
	setInt(&st.BanTimer, p.BanTimer)
	setInt(&st.PickTimer, p.PickTimer)
	setInt(&st.SwapTimer, p.SwapTimer)
	setInt(&st.PrepTimer, p.PrepTimer)
	setInt(&st.OvertimeTimer, p.OvertimeTimer)
	setBool(&st.AutoAdvance, p.AutoAdvance)
	setBool(&st.SoundAlerts, p.SoundAlerts)
	setBool(&st.WarnAt10, p.WarnAt10)
	setBool(&st.CritAt5, p.CritAt5)
	if p.OnTimeout != nil {
		st.OnTimeout = *p.OnTimeout
	}
	setBool(&st.ShowPlayerNames, p.ShowPlayerNames)
	setBool(&st.ShowHeroRoles, p.ShowHeroRoles)
	setBool(&st.ShowTeamLogos, p.ShowTeamLogos)
	setBool(&st.ShowHexBg, p.ShowHexBg)
	setBool(&st.ShowDraftOrder, p.ShowDraftOrder)
	if p.HeroSortOrder != nil {
		st.HeroSortOrder = *p.HeroSortOrder
	}
	setBool(&st.ShowTimer, p.ShowTimer)
	setBool(&st.ShowActionLabel, p.ShowActionLabel)
	setBool(&st.ShowTournamentBar, p.ShowTournamentBar)
	setBool(&st.ChevronTowardCenter, p.ChevronTowardCenter)
	setBool(&st.ShowScores, p.ShowScores)
	setBool(&st.ShowPauseIndicator, p.ShowPauseIndicator)
	setBool(&st.ShowHeroBadge, p.ShowHeroBadge)
	setBool(&st.HeadsDefaultVisible, p.HeadsDefaultVisible)
	setBool(&st.KeepLineupOrder, p.KeepLineupOrder)
	setBool(&st.ResetRoleChipAfterLock, p.ResetRoleChipAfterLock)
	setBool(&st.AutoShowHeadsOnGameChange, p.AutoShowHeadsOnGameChange)
	if p.AutoHideHeadsSec != nil {
		if *p.AutoHideHeadsSec < 0 {
			st.AutoHideHeadsSec = 0
		} else {
			st.AutoHideHeadsSec = *p.AutoHideHeadsSec
		}
	}
	setBool(&st.ShowLaneIcon, p.ShowLaneIcon)
	setBool(&st.LoadingRoleLabel, p.LoadingRoleLabel)
	if p.RoleIconsJSON != nil {
		st.RoleIconsJSON = *p.RoleIconsJSON
	}
	if p.RoleIconsImportedJSON != nil {
		st.RoleIconsImportedJSON = *p.RoleIconsImportedJSON
	}
	if p.LoadingLayout != nil {
		switch *p.LoadingLayout {
		case "split", "overlay", "tall":
			st.LoadingLayout = *p.LoadingLayout
		}
	}
	if p.LoadingFit != nil {
		switch *p.LoadingFit {
		case "cover", "contain-top":
			st.LoadingFit = *p.LoadingFit
		}
	}
	if p.LoadingPlayer != nil {
		switch *p.LoadingPlayer {
		case "overlay", "below", "off":
			st.LoadingPlayer = *p.LoadingPlayer
		}
	}
	setClamped := func(dst *int, src *int, lo, hi int) {
		if src == nil {
			return
		}
		v := *src
		if v < lo {
			v = lo
		}
		if v > hi {
			v = hi
		}
		*dst = v
	}
	setClamped(&st.LoadingHeroZone, p.LoadingHeroZone, 0, 95)
	setClamped(&st.LoadingGap, p.LoadingGap, 0, 40)
	setClamped(&st.LoadingMargin, p.LoadingMargin, 0, 200)
	setClamped(&st.LoadingNameSize, p.LoadingNameSize, 0, 80)
	if p.RenditionSizesJSON != nil {
		st.RenditionSizesJSON = *p.RenditionSizesJSON
	}
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var p settingsPatch
	if !readJSON(w, r, &p) {
		return
	}
	if p.RoleIconsJSON != nil {
		// Validate the role icon map before saving (unknown roles / missing
		// media are rejected instead of silently dropped).
		var icons map[string]string
		if strings.TrimSpace(*p.RoleIconsJSON) != "" {
			if err := json.Unmarshal([]byte(*p.RoleIconsJSON), &icons); err == nil {
				for k, v := range icons {
					if _, ok := roleIconSlug(k); !ok {
						writeError(w, http.StatusBadRequest, "BAD_REQUEST", "unknown role "+k)
						return
					}
					if strings.TrimSpace(v) != "" {
						if _, ok := s.svc.resolveRoleIconRef(v); !ok {
							writeError(w, http.StatusNotFound, "MEDIA_NOT_FOUND", "role icon "+k+" references unknown media")
							return
						}
					}
				}
			}
		}
	}
	if p.RenditionSizesJSON != nil {
		applyRenditionSizes(*p.RenditionSizesJSON)
		s.svc.clearRenditionCache()
	}
	s.runCommand(w, func(e *draft.Engine) error {
		st := e.State().Settings
		p.apply(&st)
		return e.SetSettings(st)
	})
}

func (s *Server) handleTournament(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name   *string `json:"name"`
		Stage  *string `json:"stage"`
		Match  *string `json:"match"`
		BestOf *int    `json:"bestOf"`
		Date   *string `json:"date"`
	}
	if !readJSON(w, r, &p) {
		return
	}
	if p.BestOf != nil && *p.BestOf != 1 && *p.BestOf != 3 && *p.BestOf != 5 && *p.BestOf != 7 {
		writeError(w, http.StatusBadRequest, "INVALID_SETTINGS", "bestOf must be 1, 3, 5 or 7")
		return
	}
	for _, v := range []*string{p.Name, p.Stage, p.Match} {
		if v != nil && strings.TrimSpace(*v) == "" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "tournament fields cannot be empty")
			return
		}
	}
	s.runCommand(w, func(e *draft.Engine) error {
		t := e.State().Tournament
		if p.Name != nil {
			t.Name = strings.TrimSpace(*p.Name)
		}
		if p.Stage != nil {
			t.Stage = strings.TrimSpace(*p.Stage)
		}
		if p.Match != nil {
			t.Match = strings.TrimSpace(*p.Match)
		}
		if p.BestOf != nil {
			t.BestOf = *p.BestOf
		}
		if p.Date != nil {
			t.Date = strings.TrimSpace(*p.Date)
		}
		return e.SetTournament(t)
	})
}

func (s *Server) handleTeamPatch(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	var p struct {
		Name         *string `json:"name"`
		Code         *string `json:"code"`
		Score        *int    `json:"score"`
		CameraFeedID *string `json:"cameraFeedId"`
	}
	if !readJSON(w, r, &p) {
		return
	}
	if p.Name != nil && strings.TrimSpace(*p.Name) == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "team name cannot be empty")
		return
	}
	if p.Code != nil && len([]rune(strings.TrimSpace(*p.Code))) > 4 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "team code must be at most 4 characters")
		return
	}
	if p.Score != nil && *p.Score < 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "score cannot be negative")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error {
		st := e.State()
		t := st.Blue
		if side == draft.SideRed {
			t = st.Red
		}
		if p.Name != nil {
			t.Name = strings.TrimSpace(*p.Name)
		}
		if p.Code != nil {
			t.Code = strings.TrimSpace(*p.Code)
		}
		if p.Score != nil {
			t.Score = *p.Score
		}
		if p.CameraFeedID != nil {
			feedID := strings.TrimSpace(*p.CameraFeedID)
			if feedID != "" && !s.svc.CameraFeedExists(feedID) {
				return fmt.Errorf("%w: camera feed not found", draft.ErrNotFound)
			}
			return e.UpdateTeamCamera(side, t.Name, t.Code, t.Score, &feedID)
		}
		return e.UpdateTeam(side, t.Name, t.Code, t.Score)
	})
}

func parsePlayerIndex(s string) (int, bool) {
	i, err := strconv.Atoi(s)
	if err != nil || i < 0 || i >= 5 {
		return 0, false
	}
	return i, true
}

func (s *Server) handlePlayerPut(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	var req struct {
		Name  string `json:"name"`
		Role  string `json:"role"`
		Spell string `json:"spell"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Role = strings.TrimSpace(req.Role)
	if !playerRoles[req.Role] {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid player role")
		return
	}
	if req.Spell != "" {
		if _, ok := s.svc.Spell(req.Spell); !ok {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "unknown spell")
			return
		}
	}
	s.runCommand(w, func(e *draft.Engine) error {
		return e.UpdatePlayer(side, i, draft.Player{Name: req.Name, Role: req.Role, Spell: req.Spell})
	})
}

type uploadForm struct {
	values  map[string]string
	file    []byte
	hasFile bool
}

// parseMultipart enforces the configured upload limit and extracts the first
// "file" part plus scalar form values.
func (s *Server) parseMultipart(w http.ResponseWriter, r *http.Request) (*uploadForm, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, s.svc.MaxUploadBytes()+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "upload exceeds limit")
		} else {
			writeError(w, http.StatusBadRequest, "BAD_MULTIPART", "invalid multipart form")
		}
		return nil, false
	}
	defer r.MultipartForm.RemoveAll()
	f := &uploadForm{values: map[string]string{}}
	for k, v := range r.MultipartForm.Value {
		if len(v) > 0 {
			f.values[k] = v[0]
		}
	}
	file, _, err := r.FormFile("file")
	if err == nil {
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, s.svc.MaxUploadBytes()+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_UPLOAD", "could not read uploaded file")
			return nil, false
		}
		if int64(len(data)) > s.svc.MaxUploadBytes() {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "file exceeds upload limit")
			return nil, false
		}
		if len(data) == 0 {
			writeError(w, http.StatusBadRequest, "BAD_UPLOAD", "uploaded file is empty")
			return nil, false
		}
		f.file = data
		f.hasFile = true
	} else if !errors.Is(err, http.ErrMissingFile) {
		writeError(w, http.StatusBadRequest, "BAD_UPLOAD", "invalid file field")
		return nil, false
	}
	return f, true
}

func (s *Server) handleTeamLogo(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	f, ok := s.parseMultipart(w, r)
	if !ok {
		return
	}
	if !f.hasFile {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "file field is required")
		return
	}
	url, err := s.svc.SaveImageBytes(f.file, KindTeamLogo)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetTeamLogo(side, url) })
}

func (s *Server) handleTeamLogoDelete(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetTeamLogo(side, "") })
}

func (s *Server) handlePlayerPhoto(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	f, ok := s.parseMultipart(w, r)
	if !ok {
		return
	}
	if !f.hasFile {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "file field is required")
		return
	}
	url, err := s.svc.SaveImageBytes(f.file, KindPlayerPhoto)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerPhoto(side, i, url) })
}

func (s *Server) handlePlayerPhotoDelete(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerPhoto(side, i, "") })
}

// parseHeadFocus reads optional fx/fy form or JSON values in 0..1.
func parseHeadFocus(vals map[string]string, defX, defY float64) (float64, float64, bool) {
	fx, fy := defX, defY
	for k, dst := range map[string]*float64{"fx": &fx, "fy": &fy} {
		raw, ok := vals[k]
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || v < 0 || v > 1 {
			return 0, 0, false
		}
		*dst = v
	}
	return fx, fy, true
}

// handlePlayerHead implements POST /api/teams/{side}/players/{i}/head.
// Multipart "file" (or fromPhoto=1 to crop the existing photo) produces an
// exact 256x256 WebP head cutout <= 20 KB.
func (s *Server) handlePlayerHead(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	f, ok := s.parseMultipart(w, r)
	if !ok {
		return
	}
	fx, fy, ok := parseHeadFocus(f.values, 0.5, 0.25)
	if !ok {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "fx/fy must be 0..1")
		return
	}
	src := f.file
	if !f.hasFile {
		st := s.svc.Read()
		photo := ""
		if side == draft.SideBlue {
			photo = st.Blue.Players[i].Img
		} else {
			photo = st.Red.Players[i].Img
		}
		b, err := s.svc.PhotoBytes(photo)
		if err != nil {
			writeServiceError(w, err, s.log)
			return
		}
		src = b
	}
	url, err := s.svc.SavePlayerHead(src, fx, fy)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerHead(side, i, url, fx, fy) })
}

// handlePlayerHeadPatch implements PATCH /api/teams/{side}/players/{i}/head
// for re-cropping the existing photo or clearing the head (clear=true).
func (s *Server) handlePlayerHeadPatch(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	var req struct {
		FX    *float64 `json:"fx"`
		FY    *float64 `json:"fy"`
		Clear bool     `json:"clear"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Clear {
		s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerHead(side, i, "", 0, 0) })
		return
	}
	st := s.svc.Read()
	p := st.Blue.Players[i]
	if side == draft.SideRed {
		p = st.Red.Players[i]
	}
	photo := p.Img
	if photo == "" {
		photo = p.HeadImg
	}
	b, err := s.svc.PhotoBytes(photo)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	fx, fy := p.HeadFx, p.HeadFy
	if fx == 0 {
		fx = 0.5
	}
	if fy == 0 {
		fy = 0.25
	}
	if req.FX != nil {
		if *req.FX < 0 || *req.FX > 1 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "fx must be 0..1")
			return
		}
		fx = *req.FX
	}
	if req.FY != nil {
		if *req.FY < 0 || *req.FY > 1 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "fy must be 0..1")
			return
		}
		fy = *req.FY
	}
	url, err := s.svc.SavePlayerHead(b, fx, fy)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerHead(side, i, url, fx, fy) })
}

func (s *Server) handlePlayerHeadDelete(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if !validSide(side) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown team side")
		return
	}
	i, ok := parsePlayerIndex(r.PathValue("i"))
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "player index must be 0..4")
		return
	}
	s.runCommand(w, func(e *draft.Engine) error { return e.SetPlayerHead(side, i, "", 0, 0) })
}

// --- Heroes ---

type heroJSON struct {
	Name        *string               `json:"name"`
	Role        *string               `json:"role"`
	Role2       *string               `json:"role2"`
	Tier        *string               `json:"tier"`
	Lanes       *[]string             `json:"lanes"`
	CropX       *float64              `json:"cropX"`
	CropY       *float64              `json:"cropY"`
	Crops       map[string]draft.Crop `json:"crops"`
	ImageURL    string                `json:"imageUrl"`
	PortraitURL string                `json:"portraitUrl"`
}

// applyHeroCrops accepts per-usage crop updates. Only the three known usages
// (loading, pick, ban) are stored; zoom is clamped to [1.0, 2.5]. When a
// legacy cropX/cropY was sent in the same request, usages that were not
// explicitly present in the map follow those values.
func applyHeroCrops(h *draft.Hero, in map[string]draft.Crop, legacy bool) {
	if h.Crops == nil {
		h.Crops = map[string]draft.Crop{}
	}
	for _, usage := range []string{"loading", "pick", "ban"} {
		c, ok := in[usage]
		if !ok {
			if legacy {
				c = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
			} else if cur, exists := h.Crops[usage]; exists {
				c = cur
			} else {
				c = draft.Crop{X: h.CropX, Y: h.CropY, Zoom: 1.0}
			}
		}
		if c.X < 0 {
			c.X = 0
		} else if c.X > 100 {
			c.X = 100
		}
		if c.Y < 0 {
			c.Y = 0
		} else if c.Y > 100 {
			c.Y = 100
		}
		if c.Zoom == 0 {
			c.Zoom = 1.0
		}
		if c.Zoom < 1.0 {
			c.Zoom = 1.0
		} else if c.Zoom > 2.5 {
			c.Zoom = 2.5
		}
		h.Crops[usage] = c
	}
}

func splitLanes(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) handleHeroCreate(w http.ResponseWriter, r *http.Request) {
	s.handleHeroUpsert(w, r, 0, false)
}

func (s *Server) handleHeroUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "hero id must be a positive integer")
		return
	}
	s.handleHeroUpsert(w, r, id, true)
}

func (s *Server) handleHeroUpsert(w http.ResponseWriter, r *http.Request, id int, update bool) {
	var h draft.Hero
	if update {
		existing, ok := s.svc.Hero(id)
		if !ok {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "hero not found")
			return
		}
		h = existing
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		f, ok := s.parseMultipart(w, r)
		if !ok {
			return
		}
		v := f.values
		if val, ok := v["name"]; ok {
			h.Name = val
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "hero name is required")
			return
		}
		if val, ok := v["role"]; ok {
			h.Role = val
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "hero role is required")
			return
		}
		if val, ok := v["role2"]; ok {
			h.Role2 = val
		}
		if val, ok := v["tier"]; ok {
			h.Tier = val
		}
		if val, ok := v["lanes"]; ok {
			h.Lanes = splitLanes(val)
		}
		if val, ok := v["cropX"]; ok {
			fv, err := strconv.ParseFloat(val, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "cropX must be a number")
				return
			}
			h.CropX = fv
		} else if !update {
			h.CropX = 50
		}
		if val, ok := v["cropY"]; ok {
			fv, err := strconv.ParseFloat(val, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "cropY must be a number")
				return
			}
			h.CropY = fv
		} else if !update {
			h.CropY = 50
		}
		if val, ok := v["crops"]; ok && strings.TrimSpace(val) != "" {
			var crops map[string]draft.Crop
			if err := json.Unmarshal([]byte(val), &crops); err == nil {
				applyHeroCrops(&h, crops, false)
			}
		}
		imageURL := strings.TrimSpace(v["imageUrl"])
		portraitURL := strings.TrimSpace(v["imageUrlPortrait"])
		if f.hasFile {
			avatar, portrait, err := s.svc.SaveHeroImageBytes(f.file)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			h.Avatar = avatar
			h.Portrait = portrait
			h.PortraitKind = draft.PortraitKindManual
			h.PortraitMissing = false
		} else if imageURL != "" {
			avatar, portrait, err := s.svc.ImportHeroImageURL(r.Context(), imageURL)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			h.Avatar = avatar
			h.Portrait = portrait
			h.PortraitKind = draft.PortraitKindManual
			h.PortraitMissing = false
		}
		if pf, ph, perr := r.FormFile("portrait"); perr == nil {
			defer pf.Close()
			data, rerr := io.ReadAll(io.LimitReader(pf, s.svc.MaxUploadBytes()+1))
			if rerr != nil {
				writeError(w, http.StatusBadRequest, "BAD_UPLOAD", "could not read portrait")
				return
			}
			url, err := s.svc.SaveImageBytes(data, KindHeroPortrait)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			_ = ph
			h.Portrait = url
		} else if portraitURL != "" {
			url, err := s.svc.ImportImageURL(r.Context(), portraitURL, KindHeroPortrait)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			h.Portrait = url
		}
		h.Img = h.Avatar
	} else {
		var in heroJSON
		if !readJSON(w, r, &in) {
			return
		}
		if in.Name != nil {
			h.Name = *in.Name
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "hero name is required")
			return
		}
		if in.Role != nil {
			h.Role = *in.Role
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "hero role is required")
			return
		}
		if in.Role2 != nil {
			h.Role2 = *in.Role2
		}
		if in.Tier != nil {
			h.Tier = *in.Tier
		}
		if in.Lanes != nil {
			h.Lanes = *in.Lanes
		}
		if in.CropX != nil {
			h.CropX = *in.CropX
		} else if !update {
			h.CropX = 50
		}
		if in.CropY != nil {
			h.CropY = *in.CropY
		} else if !update {
			h.CropY = 50
		}
		if in.Crops != nil {
			applyHeroCrops(&h, in.Crops, in.CropX != nil || in.CropY != nil)
		}
		if strings.TrimSpace(in.ImageURL) != "" {
			avatar, portrait, err := s.svc.ImportHeroImageURL(r.Context(), in.ImageURL)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			h.Avatar = avatar
			h.Portrait = portrait
			h.PortraitKind = draft.PortraitKindManual
			h.PortraitMissing = false
			h.Img = avatar
		}
		if strings.TrimSpace(in.PortraitURL) != "" {
			url, err := s.svc.ImportImageURL(r.Context(), in.PortraitURL, KindHeroPortrait)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			h.Portrait = url
			h.PortraitKind = draft.PortraitKindManual
			h.PortraitMissing = false
		}
	}

	var saved draft.Hero
	var err error
	if update {
		saved, err = s.svc.UpdateHero(h)
	} else {
		saved, err = s.svc.CreateHero(h)
	}
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hero": toHeroWire(saved), "revision": s.svc.Revision()})
}

func (s *Server) handleHeroDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_INDEX", "hero id must be a positive integer")
		return
	}
	if err := s.svc.DeleteHero(id); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.writeOK(w)
}

// --- Spells ---

func (s *Server) handleSpellCreate(w http.ResponseWriter, r *http.Request) {
	s.handleSpellUpsert(w, r, "", false)
}

func (s *Server) handleSpellUpdate(w http.ResponseWriter, r *http.Request) {
	s.handleSpellUpsert(w, r, r.PathValue("id"), true)
}

func (s *Server) handleSpellUpsert(w http.ResponseWriter, r *http.Request, id string, update bool) {
	var sp draft.Spell
	if update {
		existing, ok := s.svc.Spell(id)
		if !ok {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "spell not found")
			return
		}
		sp = existing
	} else {
		sp.ID = ""
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		f, ok := s.parseMultipart(w, r)
		if !ok {
			return
		}
		if val, ok := f.values["name"]; ok {
			sp.Name = val
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "spell name is required")
			return
		}
		imageURL := strings.TrimSpace(f.values["imageUrl"])
		if f.hasFile {
			url, err := s.svc.SaveImageBytes(f.file, KindSpellIcon)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			sp.Img = url
		} else if imageURL != "" {
			url, err := s.svc.ImportImageURL(r.Context(), imageURL, KindSpellIcon)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			sp.Img = url
		}
	} else {
		var in struct {
			Name     *string `json:"name"`
			ImageURL string  `json:"imageUrl"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Name != nil {
			sp.Name = *in.Name
		} else if !update {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "spell name is required")
			return
		}
		if strings.TrimSpace(in.ImageURL) != "" {
			url, err := s.svc.ImportImageURL(r.Context(), in.ImageURL, KindSpellIcon)
			if err != nil {
				writeServiceError(w, err, s.log)
				return
			}
			sp.Img = url
		}
	}
	var saved draft.Spell
	var err error
	if update {
		saved, err = s.svc.UpdateSpell(sp)
	} else {
		saved, err = s.svc.CreateSpell(sp)
	}
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "spell": saved, "revision": s.svc.Revision()})
}

func (s *Server) handleSpellDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteSpell(r.PathValue("id")); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.writeOK(w)
}

func (s *Server) handleSpellOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.svc.ReorderSpells(req.IDs); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.writeOK(w)
}

// --- Backup / restore ---

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	name := "mlbb-draft-backup-" + time.Now().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if err := s.svc.Backup(w); err != nil {
		s.log.Error("backup failed", "err", err)
	}
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxRestoreBytes+(1<<20))
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) || strings.Contains(err.Error(), "request body too large") {
				writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "backup too large")
			} else {
				writeError(w, http.StatusBadRequest, "BAD_MULTIPART", "invalid multipart form")
			}
			return
		}
		defer r.MultipartForm.RemoveAll()
		f, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "file field is required")
			return
		}
		defer f.Close()
		size, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_BACKUP", "could not read backup file")
			return
		}
		if size <= 0 || size > maxRestoreBytes {
			writeError(w, http.StatusBadRequest, "BAD_BACKUP", "invalid backup size")
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_BACKUP", "could not read backup file")
			return
		}
		if err := s.svc.RestoreBackup(f, size); err != nil {
			writeServiceError(w, err, s.log)
			return
		}
		s.writeOK(w)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreBytes+1)
	tmp, err := os.CreateTemp("", "mlbb-restore-*.zip")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not buffer backup")
		return
	}
	name := tmp.Name()
	defer os.Remove(name)
	defer tmp.Close()
	n, err := io.Copy(tmp, r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "backup too large")
		} else {
			writeError(w, http.StatusBadRequest, "BAD_BACKUP", "could not read backup")
		}
		return
	}
	if n <= 0 {
		writeError(w, http.StatusBadRequest, "BAD_BACKUP", "backup body is empty")
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not buffer backup")
		return
	}
	if err := s.svc.RestoreBackup(tmp, n); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	s.writeOK(w)
}

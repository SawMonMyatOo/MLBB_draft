package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/frame"
)

type FrameLogoState struct {
	Items       []string `json:"items"`
	Mode        string   `json:"mode"`
	IntervalSec int      `json:"intervalSec"`
	ActiveIndex int      `json:"activeIndex"`
	Visible     bool     `json:"visible"`
	NextAt      int64    `json:"nextAt,omitempty"`
}

func normalizeFrameLogoState(s FrameLogoState) FrameLogoState {
	if s.Items == nil {
		s.Items = []string{}
		s.Visible = true
	}
	if s.Mode != "single" && s.Mode != "rotate" && s.Mode != "manual" {
		s.Mode = "single"
	}
	if s.IntervalSec < 3 || s.IntervalSec > 60 {
		s.IntervalSec = 8
	}
	if s.ActiveIndex < 0 || s.ActiveIndex >= len(s.Items) {
		s.ActiveIndex = 0
	}
	if s.Mode == "rotate" && len(s.Items) > 1 {
		if s.NextAt <= 0 {
			s.NextAt = time.Now().Add(time.Duration(s.IntervalSec) * time.Second).UnixMilli()
		}
	} else {
		s.NextAt = 0
	}
	return s
}

func (s *Service) FrameLogoConfig() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	logos := normalizeFrameLogoState(s.frame.Logos)
	items := make([]map[string]any, 0, len(logos.Items))
	for _, id := range logos.Items {
		if item, ok := s.MediaFind(id); ok {
			items = append(items, map[string]any{
				"id": item.ID, "name": item.Name, "url": item.URL,
				"width": item.Width, "height": item.Height, "mime": item.MIME,
				"storedBytes": item.StoredBytes,
			})
		}
	}
	profile := s.frame.Profiles[s.frame.findProfile(s.frame.ActiveID)].Clone()
	var element *frame.Element
	for i := range profile.Elements {
		if profile.Elements[i].ID == "logo.center" {
			element = &profile.Elements[i]
			break
		}
	}
	if element == nil {
		return map[string]any{"items": items, "logos": logos, "element": nil, "activeId": s.frame.ActiveID}
	}
	return map[string]any{"items": items, "logos": logos, "element": element, "activeId": s.frame.ActiveID}
}

type frameLogoUpdate struct {
	Items       *[]string `json:"items"`
	Mode        *string   `json:"mode"`
	IntervalSec *int      `json:"intervalSec"`
	ActiveIndex *int      `json:"activeIndex"`
	Visible     *bool     `json:"visible"`
	X           *float64  `json:"x"`
	Y           *float64  `json:"y"`
	W           *float64  `json:"w"`
	H           *float64  `json:"h"`
	Opacity     *float64  `json:"opacity"`
	Fit         *string   `json:"fit"`
	Plate       *bool     `json:"plate"`
	PlateTone   *string   `json:"plateTone"`
	Shadow      *bool     `json:"shadow"`
}

func (s *Service) FrameLogoUpdate(req frameLogoUpdate) error {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	logos := normalizeFrameLogoState(s.frame.Logos)
	if req.Items != nil {
		if len(*req.Items) > 4 {
			return fmt.Errorf("%w: up to four logos are supported", frame.ErrInvalid)
		}
		seen := map[string]bool{}
		items := make([]string, 0, len(*req.Items))
		for _, raw := range *req.Items {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			if _, ok := s.MediaFind(id); !ok {
				return fmt.Errorf("%w: logo media item not found", frame.ErrInvalid)
			}
			seen[id] = true
			items = append(items, id)
		}
		logos.Items = items
	}
	if req.Mode != nil {
		mode := strings.TrimSpace(*req.Mode)
		if mode != "single" && mode != "rotate" && mode != "manual" {
			return fmt.Errorf("%w: logo mode must be single, rotate or manual", frame.ErrInvalid)
		}
		logos.Mode = mode
	}
	if req.IntervalSec != nil {
		if *req.IntervalSec < 3 || *req.IntervalSec > 60 {
			return fmt.Errorf("%w: logo interval must be 3..60 seconds", frame.ErrInvalid)
		}
		logos.IntervalSec = *req.IntervalSec
	}
	if req.ActiveIndex != nil {
		if *req.ActiveIndex < 0 || *req.ActiveIndex >= len(logos.Items) {
			return fmt.Errorf("%w: selected logo index is out of range", frame.ErrInvalid)
		}
		logos.ActiveIndex = *req.ActiveIndex
	}
	if req.Visible != nil {
		logos.Visible = *req.Visible
	}
	logos = normalizeFrameLogoState(logos)
	if logos.Mode == "rotate" {
		logos.NextAt = time.Now().Add(time.Duration(logos.IntervalSec) * time.Second).UnixMilli()
	}
	i := s.frame.findProfile(s.frame.ActiveID)
	if i < 0 {
		return ErrProfileNotFound
	}
	p := s.frame.Profiles[i].Clone()
	var element *frame.Element
	for j := range p.Elements {
		if p.Elements[j].ID == "logo.center" {
			element = &p.Elements[j]
			break
		}
	}
	if element == nil {
		return fmt.Errorf("%w: center logo element is missing", frame.ErrInvalid)
	}
	if req.X != nil {
		if !finiteLogoNumber(*req.X) || *req.X < 0 || *req.X > frame.CanvasWidth {
			return fmt.Errorf("%w: logo x must be inside the canvas", frame.ErrInvalid)
		}
		element.X = *req.X
	}
	if req.Y != nil {
		if !finiteLogoNumber(*req.Y) || *req.Y < 0 || *req.Y >= 135 {
			return fmt.Errorf("%w: logo must stay above the protected HUD strip", frame.ErrInvalid)
		}
		element.Y = *req.Y
	}
	if req.W != nil {
		if !finiteLogoNumber(*req.W) || *req.W <= 0 || *req.W > frame.CanvasWidth {
			return fmt.Errorf("%w: logo width must be positive and fit the canvas", frame.ErrInvalid)
		}
		element.W = *req.W
	}
	if req.H != nil {
		if !finiteLogoNumber(*req.H) || *req.H <= 0 || *req.H > 135 {
			return fmt.Errorf("%w: logo height must fit above the protected HUD strip", frame.ErrInvalid)
		}
		element.H = *req.H
	}
	if element.X+element.W > frame.CanvasWidth || element.Y+element.H > 135 {
		return fmt.Errorf("%w: logo must stay above the protected HUD strip", frame.ErrInvalid)
	}
	if req.Opacity != nil {
		if !finiteLogoNumber(*req.Opacity) || *req.Opacity < 0 || *req.Opacity > 1 {
			return fmt.Errorf("%w: logo opacity must be 0..1", frame.ErrInvalid)
		}
		element.Opacity = *req.Opacity
	}
	if element.Style == nil {
		element.Style = map[string]any{}
	}
	if element.Props == nil {
		element.Props = map[string]any{}
	}
	if req.Fit != nil {
		if *req.Fit != "contain" && *req.Fit != "cover" {
			return fmt.Errorf("%w: logo fit must be contain or cover", frame.ErrInvalid)
		}
		element.Props["fit"] = *req.Fit
	}
	if req.Plate != nil {
		element.Props["plate"] = *req.Plate
	}
	if req.PlateTone != nil {
		if *req.PlateTone != "dark" && *req.PlateTone != "light" && *req.PlateTone != "auto" {
			return fmt.Errorf("%w: invalid logo plate tone", frame.ErrInvalid)
		}
		element.Props["plateTone"] = *req.PlateTone
	}
	if req.Shadow != nil {
		element.Props["shadow"] = *req.Shadow
	}
	for j := range p.Branding {
		if p.Branding[j].Key == "logo.center" {
			p.Branding[j].MediaID = ""
			if len(logos.Items) > 0 {
				p.Branding[j].MediaID = logos.Items[logos.ActiveIndex]
			}
		}
	}
	frame.SyncCoverTargets(&p)
	frame.ResolveContrast(&p)
	if err := frame.Validate(p); err != nil {
		return err
	}
	if err := validateCameraZones(p); err != nil {
		return err
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles[i] = p
	s.frame.Logos = logos
	s.frameChangedLocked(true)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func finiteLogoNumber(value float64) bool {
	return value == value && value < 1e9 && value > -1e9
}

func (s *Service) FrameLogoSetVisible(visible bool) error {
	return s.FrameLogoUpdate(frameLogoUpdate{Visible: &visible})
}

func (s *Service) FrameLogoNext() error {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	logos := normalizeFrameLogoState(s.frame.Logos)
	if len(logos.Items) == 0 {
		return errors.New("no center logos have been uploaded")
	}
	logos.ActiveIndex = (logos.ActiveIndex + 1) % len(logos.Items)
	logos.Mode = "manual"
	logos.NextAt = 0
	s.frame.Logos = logos
	i := s.frame.findProfile(s.frame.ActiveID)
	if i < 0 {
		return ErrProfileNotFound
	}
	p := s.frame.Profiles[i].Clone()
	for j := range p.Branding {
		if p.Branding[j].Key == "logo.center" {
			p.Branding[j].MediaID = logos.Items[logos.ActiveIndex]
		}
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.frame.Profiles[i] = p
	s.frameChangedLocked(true)
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) nextLogoDeadline() (time.Time, bool) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	logos := normalizeFrameLogoState(s.frame.Logos)
	if logos.Mode != "rotate" || len(logos.Items) < 2 || !logos.Visible {
		return time.Time{}, false
	}
	return time.UnixMilli(logos.NextAt), true
}

func (s *Service) tickFrameLogo(now time.Time) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	logos := normalizeFrameLogoState(s.frame.Logos)
	if logos.Mode != "rotate" || len(logos.Items) < 2 || !logos.Visible || now.UnixMilli() < logos.NextAt {
		return
	}
	logos.ActiveIndex = (logos.ActiveIndex + 1) % len(logos.Items)
	logos.NextAt = now.Add(time.Duration(logos.IntervalSec) * time.Second).UnixMilli()
	i := s.frame.findProfile(s.frame.ActiveID)
	if i < 0 {
		s.log.Error("rotate center logo", "err", ErrProfileNotFound)
		return
	}
	p := s.frame.Profiles[i].Clone()
	for j := range p.Branding {
		if p.Branding[j].Key == "logo.center" {
			p.Branding[j].MediaID = logos.Items[logos.ActiveIndex]
		}
	}
	p.UpdatedAt = now.UnixMilli()
	s.frame.Profiles[i] = p
	s.frame.Logos = logos
	s.frameChangedLocked(true)
}

func (s *Server) handleFrameLogo(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.svc.FrameLogoConfig())
		return
	}
	var req frameLogoUpdate
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.svc.FrameLogoUpdate(req); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "logo": s.svc.FrameLogoConfig()})
}

func (s *Server) handleFrameLogoVisibility(w http.ResponseWriter, r *http.Request) {
	visible := strings.HasSuffix(r.URL.Path, "/show")
	if err := s.svc.FrameLogoSetVisible(visible); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "visible": visible})
}

func (s *Server) handleFrameLogoNext(w http.ResponseWriter, r *http.Request) {
	cfg := s.svc.FrameLogoConfig()
	logos, _ := cfg["logos"].(FrameLogoState)
	if len(logos.Items) == 0 {
		writeError(w, http.StatusConflict, "NO_LOGO", "upload a logo before rotating")
		return
	}
	if err := s.svc.FrameLogoNext(); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "logo": s.svc.FrameLogoConfig()})
}

func (s *Server) handleFrameLogoUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "logo upload is limited to 25 MB")
		} else {
			writeError(w, http.StatusBadRequest, "NOT_AN_IMAGE", "upload must be a multipart image file")
		}
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "NOT_AN_IMAGE", "logo file is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "DECODE_FAILED", "could not read logo file")
		return
	}
	if len(data) > 25<<20 {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "logo upload is limited to 25 MB")
		return
	}
	cfg := s.svc.FrameLogoConfig()
	logos, _ := cfg["logos"].(FrameLogoState)
	if len(logos.Items) >= 4 {
		writeError(w, http.StatusConflict, "TOO_MANY_LOGOS", "up to four centre logos are supported")
		return
	}
	item, err := s.svc.AddMediaFile("season", header.Filename, data, []string{"center-logo"})
	if err != nil {
		switch {
		case errors.Is(err, assets.ErrTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", err.Error())
		case errors.Is(err, assets.ErrUnsupported), errors.Is(err, ErrUnsupportedMedia):
			writeError(w, http.StatusUnsupportedMediaType, "NOT_AN_IMAGE", err.Error())
		default:
			writeServiceError(w, err, s.log)
		}
		return
	}
	items := append(append([]string(nil), logos.Items...), item.ID)
	active := len(items) - 1
	mode := "single"
	visible := true
	if err := s.svc.FrameLogoUpdate(frameLogoUpdate{Items: &items, ActiveIndex: &active, Mode: &mode, Visible: &visible}); err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "item": item, "logo": s.svc.FrameLogoConfig(),
		"stored": fmt.Sprintf("Stored %dx%d %s, %d KB", item.Width, item.Height, item.MIME, (item.StoredBytes+1023)/1024),
	})
}

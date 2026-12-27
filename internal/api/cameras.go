package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"mlbb-draft/internal/frame"
	"mlbb-draft/internal/sse"
	"mlbb-draft/internal/vdo"
)

const (
	cameraMaxFeeds = 4
	cameraMaxBody  = 4 << 10
)

func validateCameraZones(p frame.Profile) error {
	var violations []frame.HUDCoverViolation
	for _, finding := range frame.ValidateCameraZones(p) {
		if finding.Warning {
			continue
		}
		violations = append(violations, frame.HUDCoverViolation{
			ElementID: finding.ElementID, Element: finding.ElementID,
			ZoneID: finding.ZoneID, Zone: finding.Message,
		})
	}
	if len(violations) > 0 {
		return &frame.HUDCoverError{Violations: violations}
	}
	return nil
}

type CameraFeed struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Host        string            `json:"host"`
	StreamID    string            `json:"streamId"`
	Args        map[string]string `json:"args,omitempty"`
	Room        string            `json:"room,omitempty"`
	Scene       string            `json:"scene,omitempty"`
	Password    string            `json:"password,omitempty"`
	BitrateKbps int               `json:"bitrateKbps"`
	Cover       bool              `json:"cover"`
}

type CameraSlot struct {
	BindingMode string      `json:"bindingMode"`
	FeedID      string      `json:"feedId,omitempty"`
	Style       CameraStyle `json:"style"`
}

type CameraStyle struct {
	Preset      string  `json:"preset"`
	Aspect      string  `json:"aspect"`
	Fit         string  `json:"fit"`
	FocalX      float64 `json:"focalX"`
	FocalY      float64 `json:"focalY"`
	Zoom        float64 `json:"zoom"`
	Mirror      bool    `json:"mirror"`
	BorderWidth float64 `json:"borderWidth"`
	BorderColor string  `json:"borderColor"`
	Chamfer     float64 `json:"chamfer"`
	Glow        float64 `json:"glow"`
	Shadow      bool    `json:"shadow"`
	Background  string  `json:"background"`
	LabelMode   string  `json:"labelMode"`
	Label       string  `json:"label,omitempty"`
	OnNoSignal  string  `json:"onNoSignal"`
	ConnectWhen string  `json:"connectWhen"`
}

type CameraVisible struct {
	Left  bool `json:"left"`
	Right bool `json:"right"`
}

type CameraState struct {
	Feeds []CameraFeed `json:"feeds"`
	Slots struct {
		Left  CameraSlot `json:"left"`
		Right CameraSlot `json:"right"`
	} `json:"slots"`
	Visible CameraVisible `json:"visible"`
	Swapped bool          `json:"swapped"`
	Seq     int64         `json:"seq"`
}

type CameraFeedStatus struct {
	State string `json:"state"`
	At    int64  `json:"ts"`
}

func defaultCameraStyle() CameraStyle {
	return CameraStyle{
		Preset: "esports", Aspect: "16:9", Fit: "cover", FocalX: 0.5, FocalY: 0.5,
		Zoom: 1, BorderWidth: 6, BorderColor: "side", Chamfer: 12, Glow: 0.55,
		Background: "#111318", LabelMode: "none", OnNoSignal: "placeholder",
		ConnectWhen: "always",
	}
}

func defaultCameraState() CameraState {
	s := CameraState{Feeds: []CameraFeed{}}
	s.Slots.Left = CameraSlot{BindingMode: "followTeam", Style: defaultCameraStyle()}
	s.Slots.Right = CameraSlot{BindingMode: "followTeam", Style: defaultCameraStyle()}
	return s
}

func normalizeCameraState(s CameraState) CameraState {
	if s.Feeds == nil {
		s.Feeds = []CameraFeed{}
	}
	def := defaultCameraState()
	if s.Slots.Left.BindingMode == "" {
		s.Slots.Left.BindingMode = def.Slots.Left.BindingMode
	}
	if s.Slots.Right.BindingMode == "" {
		s.Slots.Right.BindingMode = def.Slots.Right.BindingMode
	}
	s.Slots.Left.Style = normalizeCameraStyle(s.Slots.Left.Style)
	s.Slots.Right.Style = normalizeCameraStyle(s.Slots.Right.Style)
	if s.Seq < 0 {
		s.Seq = 0
	}
	return s
}

func normalizeCameraStyle(s CameraStyle) CameraStyle {
	d := defaultCameraStyle()
	if s.Preset == "" {
		s.Preset = d.Preset
	}
	if s.Aspect == "" {
		s.Aspect = d.Aspect
	}
	if s.Fit == "" {
		s.Fit = d.Fit
	}
	if s.Zoom < 1 {
		s.Zoom = d.Zoom
	}
	if s.Zoom > 3 {
		s.Zoom = 3
	}
	if s.FocalX < 0 || s.FocalX > 1 {
		s.FocalX = d.FocalX
	}
	if s.FocalY < 0 || s.FocalY > 1 {
		s.FocalY = d.FocalY
	}
	if s.BorderWidth < 0 || s.BorderWidth > 12 {
		s.BorderWidth = d.BorderWidth
	}
	if s.BorderColor == "" {
		s.BorderColor = d.BorderColor
	}
	if s.Chamfer < 0 || s.Chamfer > 64 {
		s.Chamfer = d.Chamfer
	}
	if s.Glow < 0 || s.Glow > 1 {
		s.Glow = d.Glow
	}
	if s.Background == "" {
		s.Background = d.Background
	}
	if s.LabelMode == "" {
		s.LabelMode = d.LabelMode
	}
	if s.OnNoSignal == "" {
		s.OnNoSignal = d.OnNoSignal
	}
	if s.ConnectWhen == "" {
		s.ConnectWhen = d.ConnectWhen
	}
	return s
}

func (s *Service) CameraFeedExists(id string) bool {
	if strings.TrimSpace(id) == "" {
		return true
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	for _, f := range s.frame.Cameras.Feeds {
		if f.ID == id {
			return true
		}
	}
	return false
}

func cameraIframeURL(feed CameraFeed) (string, error) {
	link := vdo.Link{Host: feed.Host, StreamID: feed.StreamID, Args: map[string]string{}}
	for k, v := range feed.Args {
		link.Args[k] = v
	}
	if feed.Room != "" {
		link.Args["room"] = feed.Room
		link.Args["solo"] = "1"
	}
	if feed.Scene != "" {
		link.Args["scene"] = feed.Scene
	}
	if feed.Password != "" {
		link.Args["password"] = feed.Password
	}
	if feed.BitrateKbps > 0 {
		link.Args["videobitrate"] = fmt.Sprint(feed.BitrateKbps)
	}
	if feed.Cover {
		link.Args["cover"] = "1"
	} else {
		link.Args["cover"] = "0"
	}
	return vdo.BuildIframeURL(link)
}

func (s *Service) cameraLink(input, defaultRoom string) (CameraFeed, []string, error) {
	link, err := vdo.Parse(input)
	if err != nil {
		return CameraFeed{}, nil, err
	}
	feed := CameraFeed{
		Host: link.Host, StreamID: link.StreamID, Args: link.Args,
		BitrateKbps: 1500, Cover: true,
	}
	feed.Room = link.Args["room"]
	if feed.Room == "" {
		feed.Room = strings.TrimSpace(defaultRoom)
		if feed.Room != "" {
			if feed.Args == nil {
				feed.Args = map[string]string{}
			}
			feed.Args["room"] = feed.Room
			if _, err := vdo.BuildIframeURL(vdo.Link{
				Host: feed.Host, StreamID: feed.StreamID, Args: map[string]string{"room": feed.Room},
			}); err != nil {
				return CameraFeed{}, nil, err
			}
		}
	}
	feed.Scene = link.Args["scene"]
	feed.Password = link.Args["password"]
	if raw := link.Args["videobitrate"]; raw != "" {
		var n int
		if _, err := fmt.Sscan(raw, &n); err != nil || n < 100 || n > 10000 {
			return CameraFeed{}, nil, errors.New("videobitrate must be 100..10000")
		}
		feed.BitrateKbps = n
	}
	if raw := link.Args["cover"]; raw != "" {
		feed.Cover = raw != "0" && strings.ToLower(raw) != "false"
	}
	return feed, link.Warnings, nil
}

func (s *Service) cameraConfigLocked() map[string]any {
	state := normalizeCameraState(s.frame.Cameras)
	feeds := make([]map[string]any, 0, len(state.Feeds))
	s.cameraMu.Lock()
	status := make(map[string]CameraFeedStatus, len(s.cameraStatus))
	for id, v := range s.cameraStatus {
		status[id] = v
	}
	s.cameraMu.Unlock()
	for _, feed := range state.Feeds {
		u, err := cameraIframeURL(feed)
		if err != nil {
			s.log.Error("build camera viewer URL", "feedId", feed.ID, "err", err)
			continue
		}
		feeds = append(feeds, map[string]any{
			"id": feed.ID, "name": feed.Name, "host": feed.Host,
			"streamId": feed.StreamID, "room": feed.Room, "iframeUrl": u,
			"bitrateKbps": feed.BitrateKbps, "cover": feed.Cover,
			"status": status[feed.ID],
		})
	}
	return map[string]any{
		"feeds": feeds, "slots": state.Slots, "visible": state.Visible,
		"swapped": state.Swapped, "seq": state.Seq, "status": status,
	}
}

func (s *Service) cameraOverlayLocked() map[string]any {
	state := normalizeCameraState(s.frame.Cameras)
	draftState := s.eng.State()
	feedFor := func(side string, slot CameraSlot) map[string]any {
		id := slot.FeedID
		if slot.BindingMode != "manual" {
			team := draftState.Blue
			if side == "right" {
				team = draftState.Red
			}
			id = team.CameraFeedID
		}
		for _, feed := range state.Feeds {
			if feed.ID != id {
				continue
			}
			u, err := cameraIframeURL(feed)
			if err != nil {
				s.log.Error("build camera viewer URL", "feedId", feed.ID, "err", err)
				return nil
			}
			return map[string]any{"id": feed.ID, "name": feed.Name, "url": u}
		}
		return nil
	}
	left, right := feedFor("left", state.Slots.Left), feedFor("right", state.Slots.Right)
	if state.Swapped {
		left, right = right, left
	}
	return map[string]any{
		"visible": state.Visible, "swapped": state.Swapped, "seq": state.Seq,
		"slots": map[string]any{
			"left":  map[string]any{"feed": left, "style": state.Slots.Left.Style},
			"right": map[string]any{"feed": right, "style": state.Slots.Right.Style},
		},
	}
}

func (s *Service) broadcastCameraStateLocked() {
	state := normalizeCameraState(s.frame.Cameras)
	b, err := json.Marshal(map[string]any{
		"seq": state.Seq, "visible": state.Visible, "swapped": state.Swapped,
		"slots": state.Slots, "camera": s.cameraOverlayLocked(),
	})
	if err != nil {
		s.log.Error("marshal camera state", "err", err)
		return
	}
	s.hub.Broadcast(sse.Event{Name: "frame-cameras", Data: b})
	s.hub.Broadcast(sse.Event{Name: "cameras", Data: []byte("{}")})
}

func (s *Service) cameraChangedLocked() {
	s.frame.Cameras = normalizeCameraState(s.frame.Cameras)
	s.frame.Cameras.Seq++
	if err := s.saveFrameLocked(); err != nil {
		s.log.Error("persist camera settings", "err", err)
	}
	s.broadcastCameraStateLocked()
}

func (s *Service) CameraConfig() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	return s.cameraConfigLocked()
}

func (s *Service) CameraSnapshotEvent() sse.Event {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	b, err := json.Marshal(map[string]any{
		"seq": s.frame.Cameras.Seq, "visible": s.frame.Cameras.Visible,
		"swapped": s.frame.Cameras.Swapped, "slots": s.frame.Cameras.Slots,
		"camera": s.cameraOverlayLocked(),
	})
	if err != nil {
		s.log.Error("marshal camera snapshot", "err", err)
		return sse.Event{Name: "frame-cameras", Data: []byte("{}")}
	}
	return sse.Event{Name: "frame-cameras", Data: b}
}

func (s *Service) cameraFeedByIDLocked(id string) int {
	for i := range s.frame.Cameras.Feeds {
		if s.frame.Cameras.Feeds[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Server) handleCameraParse(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Link string `json:"link"`
		Room string `json:"room"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	feed, warnings, err := s.svc.cameraLink(req.Link, req.Room)
	if err != nil {
		writeCameraLinkError(w, err)
		return
	}
	u, err := cameraIframeURL(feed)
	if err != nil {
		writeCameraLinkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": feed.Host, "streamId": feed.StreamID, "iframeUrl": u, "warnings": warnings,
	})
}

func (s *Server) handleCameras(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.svc.CameraConfig())
		return
	}
	if r.URL.Path == "/api/cameras/feeds/parse" {
		s.handleCameraParse(w, r)
		return
	}
}

func (s *Server) handleCamerasGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.CameraConfig())
}

func (s *Server) handleCameraFeedPatchRoute(w http.ResponseWriter, r *http.Request) {
	s.handleCameraFeedPatch(w, r, r.PathValue("id"))
}

func (s *Server) handleCameraFeedDeleteRoute(w http.ResponseWriter, r *http.Request) {
	s.handleCameraFeedDelete(w, r, r.PathValue("id"))
}

func (s *Server) handleCameraFeeds(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.handleCameraFeedCreate(w, r)
		return
	}
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodPatch:
		s.handleCameraFeedPatch(w, r, id)
	case http.MethodDelete:
		s.handleCameraFeedDelete(w, r, id)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func writeCameraLinkError(w http.ResponseWriter, err error) {
	code := "INVALID_LINK"
	var parseErr *vdo.Error
	if errors.As(err, &parseErr) {
		code = string(parseErr.Code)
	}
	writeError(w, http.StatusBadRequest, code, err.Error())
}

func (s *Server) cameraFeedRequest(raw []byte, old *CameraFeed) (CameraFeed, error) {
	var req struct {
		Name        string `json:"name"`
		Link        string `json:"link"`
		Room        string `json:"room"`
		BitrateKbps int    `json:"bitrateKbps"`
		Cover       *bool  `json:"cover"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return CameraFeed{}, err
	}
	feed, _, err := s.svc.cameraLink(req.Link, req.Room)
	if err != nil {
		return CameraFeed{}, err
	}
	if old != nil {
		feed.ID = old.ID
	}
	feed.Name = strings.TrimSpace(req.Name)
	if feed.Name == "" && old != nil {
		feed.Name = old.Name
	}
	if feed.Name == "" || len([]rune(feed.Name)) > 60 {
		return CameraFeed{}, errors.New("feed name must be 1..60 characters")
	}
	if req.BitrateKbps > 0 {
		feed.BitrateKbps = req.BitrateKbps
	}
	if req.BitrateKbps != 0 && (req.BitrateKbps < 100 || req.BitrateKbps > 10000) {
		return CameraFeed{}, errors.New("bitrateKbps must be 100..10000")
	}
	if req.Cover != nil {
		feed.Cover = *req.Cover
	}
	return feed, nil
}

func (s *Server) handleCameraFeedCreate(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, cameraMaxBody)
	if !ok {
		return
	}
	feed, err := s.cameraFeedRequest(raw, nil)
	if err != nil {
		writeCameraLinkError(w, err)
		return
	}
	s.svc.frameMu.Lock()
	defer s.svc.frameMu.Unlock()
	s.svc.frame.Cameras = normalizeCameraState(s.svc.frame.Cameras)
	if len(s.svc.frame.Cameras.Feeds) >= cameraMaxFeeds {
		writeError(w, http.StatusConflict, "TOO_MANY_FEEDS", "at most four camera feeds are supported")
		return
	}
	feed.ID = "cam-" + randomHex(6)
	s.svc.frame.Cameras.Feeds = append(s.svc.frame.Cameras.Feeds, feed)
	s.svc.cameraChangedLocked()
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "feedId": feed.ID})
}

func (s *Server) handleCameraFeedPatch(w http.ResponseWriter, r *http.Request, id string) {
	s.svc.frameMu.Lock()
	idx := s.svc.cameraFeedByIDLocked(id)
	if idx < 0 {
		s.svc.frameMu.Unlock()
		writeError(w, http.StatusNotFound, "FEED_NOT_FOUND", "camera feed not found")
		return
	}
	old := s.svc.frame.Cameras.Feeds[idx]
	s.svc.frameMu.Unlock()
	raw, ok := readRawBody(w, r, cameraMaxBody)
	if !ok {
		return
	}
	feed, err := s.cameraFeedRequest(raw, &old)
	if err != nil {
		writeCameraLinkError(w, err)
		return
	}
	s.svc.frameMu.Lock()
	idx = s.svc.cameraFeedByIDLocked(id)
	if idx < 0 {
		s.svc.frameMu.Unlock()
		writeError(w, http.StatusNotFound, "FEED_NOT_FOUND", "camera feed not found")
		return
	}
	s.svc.frame.Cameras.Feeds[idx] = feed
	s.svc.cameraChangedLocked()
	s.svc.frameMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "feedId": id})
}

func (s *Server) handleCameraFeedDelete(w http.ResponseWriter, r *http.Request, id string) {
	force := r.URL.Query().Get("force") == "true"
	st := s.svc.Read()
	inUse := st.Blue.CameraFeedID == id || st.Red.CameraFeedID == id
	s.svc.frameMu.Lock()
	idx := s.svc.cameraFeedByIDLocked(id)
	if idx < 0 {
		s.svc.frameMu.Unlock()
		writeError(w, http.StatusNotFound, "FEED_NOT_FOUND", "camera feed not found")
		return
	}
	inUse = inUse || (s.svc.frame.Cameras.Slots.Left.BindingMode == "manual" && s.svc.frame.Cameras.Slots.Left.FeedID == id) ||
		(s.svc.frame.Cameras.Slots.Right.BindingMode == "manual" && s.svc.frame.Cameras.Slots.Right.FeedID == id)
	if inUse && !force {
		s.svc.frameMu.Unlock()
		writeError(w, http.StatusConflict, "FEED_IN_USE", "camera feed is bound to a team or slot")
		return
	}
	s.svc.frame.Cameras.Feeds = append(s.svc.frame.Cameras.Feeds[:idx], s.svc.frame.Cameras.Feeds[idx+1:]...)
	s.svc.cameraChangedLocked()
	s.svc.frameMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCameraSlot(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	if side != "left" && side != "right" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown camera slot")
		return
	}
	var req struct {
		BindingMode *string      `json:"bindingMode"`
		FeedID      *string      `json:"feedId"`
		Style       *CameraStyle `json:"style"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.svc.frameMu.Lock()
	c := &s.svc.frame.Cameras
	slot := &c.Slots.Left
	if side == "right" {
		slot = &c.Slots.Right
	}
	if req.BindingMode != nil {
		mode := strings.TrimSpace(*req.BindingMode)
		if mode != "manual" && mode != "followTeam" {
			s.svc.frameMu.Unlock()
			writeError(w, http.StatusBadRequest, "INVALID_BINDING", "bindingMode must be followTeam or manual")
			return
		}
		slot.BindingMode = mode
	}
	if req.FeedID != nil {
		id := strings.TrimSpace(*req.FeedID)
		if id != "" && s.svc.cameraFeedByIDLocked(id) < 0 {
			s.svc.frameMu.Unlock()
			writeError(w, http.StatusBadRequest, "FEED_NOT_FOUND", "camera feed not found")
			return
		}
		slot.FeedID = id
	}
	if req.Style != nil {
		slot.Style = normalizeCameraStyle(*req.Style)
	}
	s.svc.cameraChangedLocked()
	s.svc.frameMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCameraVisibility(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sides []string `json:"sides"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Sides) == 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "sides is required")
		return
	}
	seen := map[string]bool{}
	for _, side := range req.Sides {
		if (side != "left" && side != "right") || seen[side] {
			writeError(w, http.StatusBadRequest, "INVALID_SIDE", "sides must contain unique left/right values")
			return
		}
		seen[side] = true
	}
	s.svc.frameMu.Lock()
	c := &s.svc.frame.Cameras
	for _, side := range req.Sides {
		switch side {
		case "left":
			if r.URL.Path == "/api/cameras/toggle" {
				c.Visible.Left = !c.Visible.Left
			} else {
				c.Visible.Left = r.URL.Path == "/api/cameras/show"
			}
		case "right":
			if r.URL.Path == "/api/cameras/toggle" {
				c.Visible.Right = !c.Visible.Right
			} else {
				c.Visible.Right = r.URL.Path == "/api/cameras/show"
			}
		}
	}
	s.svc.cameraChangedLocked()
	out := c.Visible
	s.svc.frameMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "visible": out})
}

func (s *Server) handleCameraSwapReset(w http.ResponseWriter, r *http.Request) {
	s.handleCameraSwap(w, r)
}

func (s *Server) handleCameraSwap(w http.ResponseWriter, r *http.Request) {
	s.svc.frameMu.Lock()
	if strings.HasSuffix(r.URL.Path, "/reset") {
		s.svc.frame.Cameras.Swapped = false
	} else {
		s.svc.frame.Cameras.Swapped = !s.svc.frame.Cameras.Swapped
	}
	s.svc.cameraChangedLocked()
	swapped := s.svc.frame.Cameras.Swapped
	s.svc.frameMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "swapped": swapped})
}

func (s *Server) handleCameraStatus(w http.ResponseWriter, r *http.Request) {
	raw, ok := readRawBody(w, r, 1024)
	if !ok {
		return
	}
	var req struct {
		FeedID string `json:"feedId"`
		State  string `json:"state"`
		TS     int64  `json:"ts"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid camera status body")
		return
	}
	if req.State != "connecting" && req.State != "live" && req.State != "nosignal" {
		writeError(w, http.StatusBadRequest, "INVALID_STATUS", "state must be connecting, live or nosignal")
		return
	}
	if !s.svc.CameraFeedExists(req.FeedID) {
		writeError(w, http.StatusNotFound, "FEED_NOT_FOUND", "camera feed not found")
		return
	}
	now := time.Now()
	s.svc.cameraMu.Lock()
	if last := s.svc.cameraStatusAt[req.FeedID]; now.Sub(last) < time.Second {
		s.svc.cameraMu.Unlock()
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "camera status updates are limited to one per second")
		return
	}
	s.svc.cameraStatusAt[req.FeedID] = now
	s.svc.cameraStatus[req.FeedID] = CameraFeedStatus{State: req.State, At: now.UnixMilli()}
	s.svc.cameraMu.Unlock()
	s.svc.hub.Broadcast(sse.Event{Name: "cameras", Data: []byte(`{"statusUpdated":true}`)})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleCameraFit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ElementID string `json:"elementId"`
		Aspect    string `json:"aspect"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ElementID != "camera.blue" && req.ElementID != "camera.red" {
		writeError(w, http.StatusBadRequest, "INVALID_CAMERA", "elementId must be camera.blue or camera.red")
		return
	}
	profile, _, err := s.svc.FrameWorking("")
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	var selected *frame.Element
	for i := range profile.Elements {
		if profile.Elements[i].ID == req.ElementID && profile.Elements[i].Type == frame.TypeCamera {
			selected = &profile.Elements[i]
			break
		}
	}
	if selected == nil {
		writeError(w, http.StatusNotFound, "CAMERA_SLOT_NOT_FOUND", "camera element not found in active profile")
		return
	}
	zoneID, _ := selected.Props["zoneId"].(string)
	var zone *frame.CameraZone
	for i := range profile.CameraZones {
		if profile.CameraZones[i].ID == zoneID && profile.CameraZones[i].On {
			zone = &profile.CameraZones[i]
			break
		}
	}
	if zone == nil {
		writeError(w, http.StatusUnprocessableEntity, "FRAME_COVERS_HUD", "camera slot has no active camera zone")
		return
	}
	fitted, ok := frame.FitCameraToFreeArea(frame.Rect{X: zone.X, Y: zone.Y, W: zone.W, H: zone.H}, req.Aspect)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ASPECT", "aspect must be 16:9, 4:3, 1:1 or 9:16")
		return
	}
	selected.X, selected.Y, selected.W, selected.H = fitted.X, fitted.Y, fitted.W, fitted.H
	selected.Props["aspectRatio"] = req.Aspect
	rev, err := s.svc.FramePutWorking(profile)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "element": selected, "rev": rev, "warnings": frame.CoverWarnings(profile)})
}

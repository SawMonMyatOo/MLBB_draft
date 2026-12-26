package api

import (
	"encoding/json"
	"fmt"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/sse"
)

// HeadsVisible is the on-air visibility of the two player-head columns.
type HeadsVisible struct {
	Blue bool `json:"blue"`
	Red  bool `json:"red"`
}

// HeadsState is persisted in frame.json (state.frame.heads).
type HeadsState struct {
	Seq     int64        `json:"seq"`
	Visible HeadsVisible `json:"visible"`
	// HideAt is the server-authoritative auto-hide deadline (Unix ms, 0 none).
	HideAt int64 `json:"hideAt,omitempty"`
}

func (s *Service) headsPayloadLocked(now time.Time) map[string]any {
	h := s.frame.Heads
	if h.HideAt > 0 && now.UnixMilli() >= h.HideAt {
		h.Visible = HeadsVisible{}
		h.HideAt = 0
	}
	return map[string]any{
		"seq":     h.Seq,
		"visible": h.Visible,
		"hideAt":  h.HideAt,
		// A fresh page load/refresh always renders the current state in its
		// final position without a slide animation.
		"instant": true,
	}
}

func (s *Service) broadcastHeadsLocked(instant bool) {
	h := s.frame.Heads
	now := time.Now()
	if h.HideAt > 0 && now.UnixMilli() >= h.HideAt {
		h.Visible = HeadsVisible{}
		h.HideAt = 0
		s.frame.Heads = h
	}
	payload := map[string]any{
		"seq":     h.Seq,
		"visible": h.Visible,
		"hideAt":  h.HideAt,
		"instant": instant,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.hub.Broadcast(sse.Event{Name: "frame-heads", Data: b})
}

// FrameHeads returns the current public heads state.
func (s *Service) FrameHeads() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	return s.headsPayloadLocked(time.Now())
}

// FrameSetHeads updates one or both sides (partial update), bumps the heads
// sequence, persists and broadcasts the small frame-heads SSE event.
func (s *Service) FrameSetHeads(blue, red *bool) map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	if cur.HideAt > 0 && now.UnixMilli() >= cur.HideAt {
		cur.Visible = HeadsVisible{}
		cur.HideAt = 0
	}
	old := cur.Visible
	if blue != nil {
		cur.Visible.Blue = *blue
	}
	if red != nil {
		cur.Visible.Red = *red
	}
	s.applyHeadsLocked(cur, old, now)
	return s.headsPayloadLocked(now)
}

// FrameToggleHeads flips one side, or both: "both" hides both when either is
// visible and shows both otherwise.
func (s *Service) FrameToggleHeads(side string) (map[string]any, error) {
	if side != "blue" && side != "red" && side != "both" {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue, red or both"}
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	if cur.HideAt > 0 && now.UnixMilli() >= cur.HideAt {
		cur.Visible = HeadsVisible{}
		cur.HideAt = 0
	}
	old := cur.Visible
	switch side {
	case "blue":
		cur.Visible.Blue = !cur.Visible.Blue
	case "red":
		cur.Visible.Red = !cur.Visible.Red
	case "both":
		show := !(cur.Visible.Blue || cur.Visible.Red)
		cur.Visible = HeadsVisible{Blue: show, Red: show}
	}
	s.applyHeadsLocked(cur, old, now)
	return s.headsPayloadLocked(now), nil
}

func (s *Service) applyHeadsLocked(cur HeadsState, old HeadsVisible, now time.Time) {
	// Auto-hide timer starts whenever a side transitions hidden -> visible.
	newlyVisible := (cur.Visible.Blue && !old.Blue) || (cur.Visible.Red && !old.Red)
	if newlyVisible {
		if sec := s.autoHideHeadsSec(); sec > 0 {
			cur.HideAt = now.Add(time.Duration(sec) * time.Second).UnixMilli()
		} else {
			cur.HideAt = 0
		}
	}
	if !cur.Visible.Blue && !cur.Visible.Red {
		cur.HideAt = 0
	}
	cur.Seq++
	s.frame.Heads = cur
	_ = s.saveFrameLocked()
	s.broadcastHeadsLocked(false)
}

// autoHideHeadsSec reads the setting without taking s.mu (frameMu callers
// cannot take s.mu because state commits hold s.mu and then take frameMu).
func (s *Service) autoHideHeadsSec() int {
	return int(s.autoHideHeads.Load())
}

// nextHeadsDeadline reports the next frame-heads auto-hide deadline.
func (s *Service) nextHeadsDeadline() (time.Time, bool) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	h := s.frame.Heads
	if h.HideAt > 0 && (h.Visible.Blue || h.Visible.Red) {
		return time.UnixMilli(h.HideAt), true
	}
	return time.Time{}, false
}

// tickHeads hides visible heads once their auto-hide deadline passed.
func (s *Service) tickHeads(now time.Time) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	h := s.frame.Heads
	if h.HideAt <= 0 || now.UnixMilli() < h.HideAt || (!h.Visible.Blue && !h.Visible.Red) {
		return
	}
	old := h.Visible
	h.Visible = HeadsVisible{}
	h.HideAt = 0
	s.applyHeadsLocked(h, old, now)
}

// resetHeadsOnLifecycle sets the default hidden state after server start, new
// game or Reset. When autoShow is true both sides are shown (with optional
// auto-hide).
func (s *Service) resetHeadsOnLifecycle(defaultVisible, autoShow bool, autoHideSec int) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	vis := HeadsVisible{Blue: defaultVisible, Red: defaultVisible}
	if autoShow {
		vis = HeadsVisible{Blue: true, Red: true}
	}
	cur.Visible = vis
	if autoShow && autoHideSec > 0 {
		cur.HideAt = now.Add(time.Duration(autoHideSec) * time.Second).UnixMilli()
	} else {
		cur.HideAt = 0
	}
	cur.Seq++
	s.frame.Heads = cur
	_ = s.saveFrameLocked()
	s.broadcastHeadsLocked(false)
}

// ResetHeadsForReset applies the configured default visibility after an
// explicit Reset Draft, even when the draft was already idle.
func (s *Service) ResetHeadsForReset() {
	st := s.Read()
	s.resetHeadsOnLifecycle(st.Settings.HeadsDefaultVisible, false, st.Settings.AutoHideHeadsSec)
}

// LineupView is the resolved lineup shape exposed to overlays and admin.
type LineupView struct {
	Side     string `json:"side"`
	TeamID   string `json:"teamId"`
	GameNo   int    `json:"gameNo"`
	Mode     string `json:"mode"`
	Order    [5]int `json:"order"`
	Stored   [5]int `json:"storedOrder"`
	Heroes   [5]int `json:"heroes,omitempty"`
	RowCount int    `json:"rowCount"`
}

// LineupsView resolves both sides' current lineups.
func LineupsView(st draft.State) map[string]LineupView {
	out := map[string]LineupView{}
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		l := draft.CurrentLineup(st, side)
		eff := draft.EffectiveOrderFor(st, side, l)
		out[side] = LineupView{
			Side: side, TeamID: l.TeamID, GameNo: l.GameNo, Mode: l.Mode,
			Order: eff, Stored: l.Order, Heroes: l.Heroes, RowCount: 5,
		}
	}
	return out
}

// LineupSet implements PUT /api/lineup/{side}. The service derives and stores
// the team-scoped lineup for the current game.
func (s *Service) LineupSet(side, mode string, order [5]int, hasOrder bool, copyPrevious bool) (map[string]any, error) {
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	ls := append([]draft.Lineup(nil), st.Lineups...)
	if copyPrevious {
		var ok bool
		ls, ok = draft.CopyLineupFromPrevious(ls, teamID, gameNo)
		if !ok {
			return nil, &draft.LineupError{Code: "NO_PREVIOUS_LINEUP", Message: "no previous-game lineup to copy"}
		}
	} else {
		if mode == "" {
			mode = draft.LineupDraft
		}
		if err := draft.ValidateLineupRequest(st, side, mode, order, hasOrder); err != nil {
			return nil, err
		}
		l := draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: mode, Order: order}
		switch mode {
		case draft.LineupDraft:
			l.Order = draft.DraftOrder(st, side)
		case draft.LineupPlayer:
			l.Order = draft.DefaultOrder()
		case draft.LineupLane:
			l.Order = draft.LaneOrder(st, side)
		case draft.LineupCustom:
			l.Order = order
		case draft.LineupHeroes:
			l.Order = order
			if hasOrder && draft.IsValidOrder(order) {
				for i, pi := range order {
					for _, lk := range st.Draft.Picks[side] {
						if lk.PlayerIndex == pi && lk.HeroID != 0 {
							l.Heroes[i] = lk.HeroID
						}
					}
				}
			}
		}
		ls = draft.SetLineup(ls, l)
	}
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// LineupByHeroes implements POST /api/lineup/{side}/by-heroes.
func (s *Service) LineupByHeroes(side string, heroIDs []int) (map[string]any, error) {
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	if len(heroIDs) != 5 {
		return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "heroIds must contain exactly 5 hero ids"}
	}
	seen := map[int]bool{}
	for _, h := range heroIDs {
		if h == 0 || seen[h] {
			return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "heroIds must be 5 distinct hero ids"}
		}
		seen[h] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if draft.TeamPickCount(st, side) < 5 {
		return nil, &draft.LineupError{Code: "DRAFT_INCOMPLETE", Message: "all five picks for this team must be locked first"}
	}
	picked := map[int]bool{}
	for _, l := range st.Draft.Picks[side] {
		if l.HeroID != 0 {
			picked[l.HeroID] = true
		}
	}
	for _, h := range heroIDs {
		if !picked[h] {
			return nil, &draft.LineupError{Code: "HERO_NOT_PICKED", Message: fmt.Sprintf("hero %d was not picked by this team", h)}
		}
	}
	order, ok := draft.DeriveByHeroes(st, side, heroIDs)
	if !ok {
		return nil, &draft.LineupError{Code: "HERO_NOT_PICKED", Message: "could not map heroes to picked players"}
	}
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var heroes [5]int
	copy(heroes[:], heroIDs)
	l := draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupHeroes, Order: order, Heroes: heroes}
	ls := draft.SetLineup(st.Lineups, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// LineupCopyPrevious implements POST /api/lineup/{side}/copy-previous.
func (s *Service) LineupCopyPrevious(side string) (map[string]any, error) {
	return s.LineupSet(side, "", [5]int{}, false, true)
}

func (s *Service) lineupResponse(st draft.State, side string) map[string]any {
	v := LineupsView(st)
	return map[string]any{
		"ok": true, "revision": st.Revision, "lineup": v[side], "lineups": v,
	}
}

package api

import (
	"encoding/json"
	"fmt"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/jobs"
	"mlbb-draft/internal/sse"
)

// TeamsSwap performs the Blue ↔ Red team swap as one mutation: one revision,
// one persisted state, one SSE "state" event, and an undo snapshot that is
// kept for the toast action.
func (s *Service) TeamsSwap(moveScores, movePlayers bool) (int64, error) {
	return s.teamsSwapWithSnapshot(moveScores, movePlayers, true)
}

func (s *Service) teamsSwapWithSnapshot(moveScores, movePlayers bool, remember bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if st.Draft.Status != draft.StatusIdle || hasLocks(st) {
		return st.Revision, draft.ErrDraftInProgress
	}
	if remember {
		s.setSwapSnapshot(st)
	}
	if err := s.eng.SwapSides(moveScores); err != nil {
		return st.Revision, err
	}
	if !movePlayers {
		// The team objects moved as a unit, so put each side's previous
		// roster back: only the identity (name, code, logo, team settings)
		// and — when ticked — the score moved. SwapSides already put the
		// red team in st.Blue and the blue team in st.Red.
		swapped := s.eng.State()
		blue := swapped.Blue
		red := swapped.Red
		blue.Players = st.Blue.Players
		red.Players = st.Red.Players
		if !s.eng.SetTeams(blue, red) {
			return st.Revision, draft.ErrDraftInProgress
		}
	}
	after := s.finishTeamMutationLocked()
	return after.Revision, nil
}

func hasLocks(st draft.State) bool {
	n := 0
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		n += len(st.Draft.Bans[side]) + len(st.Draft.Picks[side])
	}
	return n > 0
}

func (s *Service) finishTeamMutationLocked() draft.State {
	st := s.eng.Snapshot()
	s.commitStateLocked(st)
	return st
}

// TeamsSwapUndo restores the exact team objects captured before a swap.
func (s *Service) TeamsSwapUndo() (int64, error) {
	s.swapMu.Lock()
	snap := s.swapUndo
	s.swapMu.Unlock()
	if snap == nil {
		return s.Revision(), fmt.Errorf("%w: nothing to undo", draft.ErrNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.eng.SwapSidesUndo(snap.Blue, snap.Red); err != nil {
		return s.Revision(), err
	}
	s.swapMu.Lock()
	s.swapUndo = nil
	s.swapMu.Unlock()
	after := s.finishTeamMutationLocked()
	return after.Revision, nil
}

func (s *Service) setSwapSnapshot(st draft.State) {
	s.swapMu.Lock()
	s.swapUndo = &swapSnapshot{Blue: cloneTeam(st.Blue), Red: cloneTeam(st.Red), At: time.Now().UnixMilli()}
	s.swapMu.Unlock()
}

func cloneTeam(t draft.Team) draft.Team {
	c := t
	c.Players = t.Players
	return c
}

// TeamsNextGame scores the winner, optionally swaps sides, renumbers the game
// and resets the draft in one atomic mutation.
func (s *Service) TeamsNextGame(winner string, swap, increment bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Next Game always resets the draft, so a finished game may start the
	// next one from any status (running, paused or done).
	before := s.eng.State()
	if err := s.eng.NextGame(winner, swap, increment); err != nil {
		return before.Revision, err
	}
	if swap {
		s.setSwapSnapshot(before)
	}
	after := s.finishTeamMutationLocked()
	return after.Revision, nil
}

// broadcastSwapToast sends the toast with the optional 10 s undo action.
func (s *Service) broadcastSwapToast(revision int64, message string, undoable bool) {
	payload := map[string]any{"message": message}
	if undoable {
		payload["action"] = map[string]string{
			"label": "Undo",
			"path":  "/api/teams/swap-sides/undo",
		}
		payload["ttlMs"] = 10000
	}
	b, _ := json.Marshal(payload)
	s.hub.Broadcast(sse.Event{ID: revision, Name: "toast", Data: b})
}

// broadcastJob publishes job progress so the Sync Heroes modal can show a
// live progress bar without polling.
func (s *Service) broadcastJob(j jobs.Job) {
	b, err := json.Marshal(j)
	if err != nil {
		return
	}
	s.hub.Broadcast(sse.Event{Name: "job", Data: b})
}

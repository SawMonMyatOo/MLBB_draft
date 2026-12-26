package draft

import (
	"fmt"
	"strconv"
	"strings"
)

// WinsNeeded is the number of game wins a team needs to take a series:
// BO1 → 1, BO3 → 2, BO5 → 3, BO7 → 4.
func WinsNeeded(bestOf int) int {
	switch bestOf {
	case 1, 3, 5, 7:
		return bestOf/2 + 1
	}
	return 0
}

// GameNumber is the authoritative raw game number. 0 means the series was
// just reset (before game 1); older states only stored it in the free-form
// Match label, and migrateTournament fills GameNo from that label.
func (t Tournament) GameNumber() int {
	if t.GameNo < 0 {
		return 0
	}
	return t.GameNo
}

// DisplayGameNumber is the number shown on the frame game plate ({game}):
// a reset state (0) still shows GAME 1.
func (t Tournament) DisplayGameNumber() int {
	if t.GameNo < 1 {
		return 1
	}
	return t.GameNo
}

// SetGameNumber stores an explicit game number (0 is allowed and marks the
// reset state). Callers sync the legacy Match label through syncGameLabel.
func (t *Tournament) SetGameNumber(n int) {
	t.GameNo = n
	t.gameNoSet = true
}

// parseTrailingNumber returns the number at the end of "Game 2" (2) and 0
// when the label carries no trailing number.
func parseTrailingNumber(label string) int {
	s := strings.TrimSpace(label)
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return 0
	}
	n, err := strconv.Atoi(s[i:])
	if err != nil || n < 1 || n > 999 {
		return 0
	}
	return n
}

// syncGameLabel rewrites the trailing number of a label such as "Game 3" to
// gameNo. Labels without a trailing number ("Grand Final") are unchanged.
func syncGameLabel(label string, gameNo int) string {
	if parseTrailingNumber(label) == 0 || gameNo <= 0 {
		return label
	}
	s := strings.TrimSpace(label)
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	return s[:i] + strconv.Itoa(gameNo)
}

// migrateTournament upgrades persisted tournaments that predate Season/GameNo
// and repairs a missing or invalid BestOf.
func migrateTournament(t *Tournament) {
	if WinsNeeded(t.BestOf) == 0 {
		t.BestOf = 5
	}
	if t.GameNo < 0 {
		t.GameNo = 0
		t.gameNoSet = true
	}
	if !t.gameNoSet && t.GameNo <= 0 {
		if n := parseTrailingNumber(t.Match); n > 0 {
			t.GameNo = n
		} else {
			t.GameNo = 1
		}
		t.gameNoSet = true
	}
	if t.GameNo > 999 {
		t.GameNo = 999
	}
}

// AdjustScore applies a series score delta (+1/-1) to one side. Scores are
// clamped server-side: they can never leave 0..winsNeeded.
func (e *Engine) AdjustScore(side string, delta int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if side != SideBlue && side != SideRed {
		return fmt.Errorf("%w: side %q", ErrInvalidSide, side)
	}
	if delta == 0 {
		return fmt.Errorf("%w: delta must not be zero", ErrInvalidStep)
	}
	team := e.teamLocked(side)
	wins := WinsNeeded(e.st.Tournament.BestOf)
	next := team.Score + delta
	if next > wins {
		return fmt.Errorf("%w: %s already has %d of %d wins", ErrScoreExceedsBO, side, team.Score, wins)
	}
	if next < 0 {
		return fmt.Errorf("%w: %s score cannot go below 0", ErrScoreBelowZero, side)
	}
	team.Score = next
	e.bumpLocked()
	return nil
}

// SetSeries updates the series settings in one mutation. Lowering BestOf
// below a team's current score is rejected with ErrScoreExceedsBO.
func (e *Engine) SetSeries(gameNo, bestOf *int, season *string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.st.Tournament
	if bestOf != nil {
		if WinsNeeded(*bestOf) == 0 {
			return fmt.Errorf("%w: bestOf %d (use 1, 3, 5 or 7)", ErrInvalidBestOf, *bestOf)
		}
		t.BestOf = *bestOf
	}
	if season != nil {
		t.Season = strings.TrimSpace(*season)
	}
	wins := WinsNeeded(t.BestOf)
	if e.st.Blue.Score > wins || e.st.Red.Score > wins {
		return fmt.Errorf("%w: current score exceeds best of %d", ErrScoreExceedsBO, t.BestOf)
	}
	if gameNo != nil {
		if *gameNo < 0 || *gameNo > 999 {
			return fmt.Errorf("%w: gameNo %d", ErrInvalidGameNo, *gameNo)
		}
		t.SetGameNumber(*gameNo)
	}
	// GameNo never exceeds the Best-Of: lowering BestOf below the current
	// game (or passing a manual gameNo above it) is rejected atomically.
	if t.GameNumber() > t.BestOf {
		return fmt.Errorf("%w: gameNo %d exceeds best of %d", ErrInvalidGameNo, t.GameNumber(), t.BestOf)
	}
	if gameNo != nil {
		// Keep the legacy Match label in sync when it ends with a number
		// ("Game 3"); free-form labels are left alone. A reset (0) still
		// labels the upcoming game as Game 1.
		t.Match = syncGameLabel(t.Match, t.DisplayGameNumber())
	}
	e.st.Tournament = t
	e.bumpLocked()
	return nil
}

// ResetSeries clears both series scores, returns the game number to 0 (the
// frame plate shows GAME 1) and resets the draft (teams, logos and roster stay
// untouched).
func (e *Engine) ResetSeries() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Blue.Score = 0
	e.st.Red.Score = 0
	e.st.Tournament.SetGameNumber(0)
	e.st.Tournament.Match = syncGameLabel(e.st.Tournament.Match, 1)
	e.resetLocked()
	e.bumpLocked()
	return nil
}

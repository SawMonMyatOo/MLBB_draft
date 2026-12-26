package draft

import "errors"

// Typed errors returned by the engine. The HTTP layer maps these to 4xx
// responses with a stable machine-readable code.
var (
	ErrWrongState      = errors.New("command not allowed in the current state")
	ErrNotRunning      = errors.New("draft is not running")
	ErrNotAPickStep    = errors.New("current step is not a ban or pick step")
	ErrStaleStep       = errors.New("stale step")
	ErrAlreadyUsed     = errors.New("hero already used")
	ErrUnknownHero     = errors.New("unknown hero")
	ErrSlotTaken       = errors.New("slot already locked")
	ErrPlayerTaken     = errors.New("player already assigned")
	ErrInvalidSlot     = errors.New("invalid slot")
	ErrUnknownSpell    = errors.New("unknown spell")
	ErrInvalidIndex    = errors.New("index out of range")
	ErrScoreExceedsBO  = errors.New("score exceeds best-of")
	ErrScoreBelowZero  = errors.New("score cannot go below zero")
	ErrInvalidBestOf   = errors.New("invalid best-of")
	ErrInvalidGameNo   = errors.New("invalid game number")
	ErrSeriesDecided   = errors.New("series is decided")
	ErrGameLimit       = errors.New("game limit reached")
	ErrInvalidSide     = errors.New("invalid side")
	ErrInvalidStep     = errors.New("invalid step")
	ErrInvalidSequence = errors.New("invalid sequence")
	ErrInvalidSettings = errors.New("invalid settings")
	ErrNothingToUndo   = errors.New("nothing to undo")
	ErrNotFound        = errors.New("not found")

	// ErrDraftInProgress is returned when a team-level action (swap sides,
	// next game) is attempted while picks or bans exist or the draft is not
	// idle. The HTTP layer maps it to 409 DRAFT_IN_PROGRESS.
	ErrDraftInProgress = errors.New("reset the draft first")
)

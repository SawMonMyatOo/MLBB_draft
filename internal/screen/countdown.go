// Package screen implements the server-authoritative countdown engine used by
// the /screen pre-show / break / ending pages. It is pure (no IO) and works
// with an injected clock so it can be tested with a fake clock.
package screen

import (
	"errors"
	"time"
)

// Status values.
const (
	StatusIdle    = "idle"
	StatusRunning = "running"
	StatusPaused  = "paused"
	StatusDone    = "done"
)

// Kind values.
const (
	KindDuration = "duration"
	KindTarget   = "target"
)

// After values for OnZero.
const (
	AfterHold    = "hold"
	AfterFadeOut = "fadeOut"
	AfterNone    = "none"
)

// MaxDurationMs is the maximum countdown duration: 99:59:59.
const MaxDurationMs = 99*60*60*1000 + 59*60*1000 + 59*1000

// Clock is injected for deterministic testing.
type Clock interface {
	Now() time.Time
}

// SystemClock uses the real clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// FakeClock is a manually-advanceable clock for tests.
type FakeClock struct {
	NowFunc func() time.Time
}

func (f *FakeClock) Now() time.Time {
	if f.NowFunc != nil {
		return f.NowFunc()
	}
	return time.Now()
}

// OnZero describes what happens when the countdown reaches zero.
type OnZero struct {
	Text     string `json:"text,omitempty"`     // e.g. "WE ARE LIVE"
	HoldSec  int    `json:"holdSec,omitempty"`  // show Text for N seconds
	After    string `json:"after,omitempty"`    // hold|fadeOut|none
	Sound    string `json:"sound,omitempty"`    // media id, optional
	ObsScene string `json:"obsScene,omitempty"` // optional OBS scene name
}

// Countdown is the server-authoritative countdown state.
type Countdown struct {
	Status      string `json:"status"`      // idle|running|paused|done
	Kind        string `json:"kind"`        // duration|target
	DurationMs  int64  `json:"durationMs"`  // original duration (duration mode)
	EndsAtMs    int64  `json:"endsAtMs"`    // unix ms, valid when running
	RemainingMs int64  `json:"remainingMs"` // valid when paused
	Label       string `json:"label,omitempty"`
	OnZero      OnZero `json:"onZero"`
}

// Engine is the countdown state machine.
type Engine struct {
	clock Clock
	c     Countdown
}

// New creates an engine in the idle state.
func New(clock Clock) *Engine {
	if clock == nil {
		clock = SystemClock{}
	}
	return &Engine{clock: clock, c: Countdown{Status: StatusIdle}}
}

// State returns a copy of the current countdown.
func (e *Engine) State() Countdown {
	return e.c
}

// Load installs a persisted countdown (e.g. after a restart). Call Tick or
// RestartRecovery afterwards to apply clock drift.
func (e *Engine) Load(c Countdown) {
	if c.Status == "" {
		c.Status = StatusIdle
	}
	e.c = c
}

// Tick applies clock drift: if running and endsAt is in the past, move to done
// (or on-zero hold). Call this on every state read to keep status current.
func (e *Engine) Tick() Countdown {
	switch e.c.Status {
	case StatusRunning:
		if now := e.clock.Now().UnixMilli(); now >= e.c.EndsAtMs {
			e.c.Status = StatusDone
			e.c.RemainingMs = 0
		} else {
			e.c.RemainingMs = e.c.EndsAtMs - now
		}
	case StatusPaused:
		// RemainingMs stays as set.
	}
	return e.c
}

// SetDuration starts or updates a duration-based countdown. Extending a running
// countdown keeps it running.
func (e *Engine) SetDuration(durationMs int64) error {
	if durationMs < 0 {
		durationMs = 0
	}
	if durationMs > MaxDurationMs {
		durationMs = MaxDurationMs
	}
	now := e.clock.Now().UnixMilli()
	endsAt := now + durationMs
	wasRunning := e.c.Status == StatusRunning
	e.c = Countdown{
		Status:      StatusRunning,
		Kind:        KindDuration,
		DurationMs:  durationMs,
		EndsAtMs:    endsAt,
		RemainingMs: durationMs,
		Label:       e.c.Label,
		OnZero:      e.c.OnZero,
	}
	if !wasRunning {
		e.c.Status = StatusRunning
	}
	return nil
}

// SetTarget starts a target-clock countdown. The time is "HH:MM" in the given
// timezone; if it already passed today, it rolls to the next day. An optional
// date overrides the day.
func (e *Engine) SetTarget(timeStr, dateStr, tzStr string) error {
	loc, err := time.LoadLocation(tzStr)
	if err != nil {
		loc = time.UTC
	}
	now := e.clock.Now().In(loc)
	var target time.Time
	if dateStr != "" {
		d, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			return errors.New("INVALID_TIME: invalid date")
		}
		t, err := time.Parse("15:04", timeStr)
		if err != nil {
			return errors.New("INVALID_TIME: invalid time")
		}
		target = time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), 0, 0, loc)
	} else {
		t, err := time.Parse("15:04", timeStr)
		if err != nil {
			return errors.New("INVALID_TIME: invalid time")
		}
		target = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, loc)
		if !target.After(now) {
			target = target.AddDate(0, 0, 1) // roll to next day
		}
	}
	durationMs := target.UnixMilli() - now.UnixMilli()
	if durationMs > MaxDurationMs {
		return errors.New("TIME_OUT_OF_RANGE: target too far in the future")
	}
	if durationMs < 0 {
		durationMs = 0
	}
	if err := e.SetDuration(durationMs); err != nil {
		return err
	}
	e.c.Kind = KindTarget
	return nil
}

// Add adds deltaMs to the current countdown (can be negative). Clamps to
// [0, MaxDurationMs]. A running countdown stays running.
func (e *Engine) Add(deltaMs int64) error {
	now := e.clock.Now().UnixMilli()
	var remaining int64
	switch e.c.Status {
	case StatusRunning:
		remaining = e.c.EndsAtMs - now
	case StatusPaused:
		remaining = e.c.RemainingMs
	case StatusDone, StatusIdle:
		remaining = 0
	}
	remaining += deltaMs
	if remaining < 0 {
		remaining = 0
	}
	if remaining > MaxDurationMs {
		remaining = MaxDurationMs
	}
	return e.SetDuration(remaining)
}

// Start begins the countdown from its current remaining time (idle -> running,
// paused -> running). A done countdown restarts from its original duration.
func (e *Engine) Start() error {
	switch e.c.Status {
	case StatusIdle:
		if e.c.DurationMs > 0 {
			return e.SetDuration(e.c.DurationMs)
		}
		return nil
	case StatusPaused:
		return e.SetDuration(e.c.RemainingMs)
	case StatusDone:
		return e.SetDuration(e.c.DurationMs)
	case StatusRunning:
		return nil
	}
	return nil
}

// Pause pauses a running countdown.
func (e *Engine) Pause() error {
	if e.c.Status != StatusRunning {
		return nil
	}
	now := e.clock.Now().UnixMilli()
	if now > e.c.EndsAtMs {
		e.c.Status = StatusDone
		e.c.RemainingMs = 0
		return nil
	}
	e.c.Status = StatusPaused
	e.c.RemainingMs = e.c.EndsAtMs - now
	return nil
}

// Resume resumes a paused countdown.
func (e *Engine) Resume() error {
	if e.c.Status != StatusPaused {
		return nil
	}
	return e.SetDuration(e.c.RemainingMs)
}

// Reset clears the countdown back to idle.
func (e *Engine) Reset() error {
	e.c = Countdown{Status: StatusIdle, Label: e.c.Label, OnZero: e.c.OnZero}
	return nil
}

// Skip advances directly to zero (done) and triggers on-zero state.
func (e *Engine) Skip() error {
	e.c.Status = StatusDone
	e.c.EndsAtMs = e.clock.Now().UnixMilli()
	e.c.RemainingMs = 0
	return nil
}

// SetLabel updates the "LIVE IN" label.
func (e *Engine) SetLabel(label string) {
	e.c.Label = label
}

// SetOnZero updates the on-zero behavior.
func (e *Engine) SetOnZero(o OnZero) {
	e.c.OnZero = o
}

// Recover restarts a countdown after a server restart:
// - running with endsAt in the future -> continues running
// - running with endsAt in the past -> done
// - paused -> keeps remaining time
// - done -> stays done
func (e *Engine) Recover() Countdown {
	e.Tick()
	return e.c
}

// RestartRecovery applies recovery logic to a loaded state. Call this once at
// startup with the last persisted countdown.
func RestartRecovery(c Countdown, clock Clock) Countdown {
	e := New(clock)
	e.c = c
	return e.Recover()
}

func (e *Engine) setEndsAt(endsAt int64) {
	e.c.EndsAtMs = endsAt
	now := e.clock.Now().UnixMilli()
	if endsAt > now {
		e.c.RemainingMs = endsAt - now
	} else {
		e.c.RemainingMs = 0
	}
}

package screen

import (
	"testing"
	"time"
)

func fixedTime(t time.Time) *FakeClock {
	return &FakeClock{NowFunc: func() time.Time { return t }}
}

func TestCountdownSetDurationStartStop(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	// Idle -> start with duration.
	if err := e.SetDuration(60000); err != nil {
		t.Fatalf("SetDuration: %v", err)
	}
	s := e.Tick()
	if s.Status != StatusRunning {
		t.Fatalf("expected running, got %s", s.Status)
	}
	if s.RemainingMs != 60000 {
		t.Fatalf("expected 60000 remaining, got %d", s.RemainingMs)
	}

	// Advance 30 seconds.
	clk.NowFunc = func() time.Time { return base.Add(30 * time.Second) }
	s = e.Tick()
	if s.RemainingMs != 30000 {
		t.Fatalf("expected 30000 remaining after 30s, got %d", s.RemainingMs)
	}

	// Pause.
	if err := e.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	s = e.Tick()
	if s.Status != StatusPaused {
		t.Fatalf("expected paused, got %s", s.Status)
	}
	if s.RemainingMs != 30000 {
		t.Fatalf("expected 30000 remaining while paused, got %d", s.RemainingMs)
	}

	// Advance while paused (should not change).
	clk.NowFunc = func() time.Time { return base.Add(5 * time.Minute) }
	s = e.Tick()
	if s.RemainingMs != 30000 {
		t.Fatalf("expected remaining frozen while paused, got %d", s.RemainingMs)
	}

	// Resume.
	if err := e.Resume(); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	s = e.Tick()
	if s.Status != StatusRunning {
		t.Fatalf("expected running after resume, got %s", s.Status)
	}
}

func TestCountdownPauseResumeExactness(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetDuration(123456); err != nil {
		t.Fatal(err)
	}
	// Pause after exactly 10001 ms.
	clk.NowFunc = func() time.Time { return base.Add(10001 * time.Millisecond) }
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	s := e.Tick()
	if s.RemainingMs != 123456-10001 {
		t.Fatalf("expected %d remaining after pause, got %d", 123456-10001, s.RemainingMs)
	}
	// Resume 1 hour later (clock jumped).
	clk.NowFunc = func() time.Time { return base.Add(2 * time.Hour) }
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	s = e.Tick()
	if s.RemainingMs != 123456-10001 {
		t.Fatalf("expected %d remaining after resume, got %d", 123456-10001, s.RemainingMs)
	}
}

func TestCountdownClamps(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetDuration(-5000); err != nil {
		t.Fatal(err)
	}
	s := e.Tick()
	if s.DurationMs != 0 {
		t.Fatalf("expected clamped duration 0, got %d", s.DurationMs)
	}

	if err := e.SetDuration(MaxDurationMs + 1); err != nil {
		t.Fatal(err)
	}
	s = e.Tick()
	if s.DurationMs != MaxDurationMs {
		t.Fatalf("expected clamped duration %d, got %d", MaxDurationMs, s.DurationMs)
	}

	// Add negative beyond zero: first set a tiny duration, then subtract a lot.
	if err := e.SetDuration(1000); err != nil {
		t.Fatal(err)
	}
	if err := e.Add(-999999); err != nil {
		t.Fatal(err)
	}
	s = e.Tick()
	if s.RemainingMs != 0 {
		t.Fatalf("expected 0 after big negative add, got %d", s.RemainingMs)
	}
}

func TestCountdownSkipToZero(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetDuration(3600000); err != nil {
		t.Fatal(err)
	}
	if err := e.Skip(); err != nil {
		t.Fatal(err)
	}
	s := e.Tick()
	if s.Status != StatusDone {
		t.Fatalf("expected done after skip, got %s", s.Status)
	}
	if s.RemainingMs != 0 {
		t.Fatalf("expected 0 remaining after skip, got %d", s.RemainingMs)
	}
}

func TestCountdownTargetTimeRollover(t *testing.T) {
	base := time.Date(2026, 12, 27, 23, 30, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	// Target 00:30 next day (rolled over).
	if err := e.SetTarget("00:30", "", "UTC"); err != nil {
		t.Fatalf("SetTarget: %v", err)
	}
	s := e.Tick()
	if s.Status != StatusRunning {
		t.Fatalf("expected running, got %s", s.Status)
	}
	// Should be about 60 minutes = 3600000 ms.
	if s.DurationMs < 3599000 || s.DurationMs > 3601000 {
		t.Fatalf("expected ~3600000 ms for next-day rollover, got %d", s.DurationMs)
	}
}

func TestCountdownTargetInvalidTime(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetTarget("25:00", "", "UTC"); err == nil {
		t.Fatal("expected error for invalid time")
	}
}

func TestCountdownOnZeroHold(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)
	e.SetOnZero(OnZero{Text: "WE ARE LIVE", HoldSec: 10, After: AfterHold})

	if err := e.SetDuration(1000); err != nil {
		t.Fatal(err)
	}
	// Advance past zero.
	clk.NowFunc = func() time.Time { return base.Add(2 * time.Second) }
	s := e.Tick()
	if s.Status != StatusDone {
		t.Fatalf("expected done after zero, got %s", s.Status)
	}
	if s.OnZero.Text != "WE ARE LIVE" {
		t.Fatalf("expected on-zero text preserved, got %q", s.OnZero.Text)
	}
}

func TestCountdownRestartRecovery(t *testing.T) {
	// Running with endsAt in the future continues.
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	future := base.Add(5 * time.Minute)
	c := Countdown{Status: StatusRunning, Kind: KindDuration, DurationMs: 300000, EndsAtMs: future.UnixMilli(), RemainingMs: 300000}
	rec := RestartRecovery(c, fixedTime(base))
	if rec.Status != StatusRunning {
		t.Fatalf("expected running after recovery, got %s", rec.Status)
	}

	// Expired while down -> done.
	expired := base.Add(-5 * time.Minute)
	c2 := Countdown{Status: StatusRunning, Kind: KindDuration, DurationMs: 300000, EndsAtMs: expired.UnixMilli(), RemainingMs: 0}
	rec2 := RestartRecovery(c2, fixedTime(base))
	if rec2.Status != StatusDone {
		t.Fatalf("expected done after expiry, got %s", rec2.Status)
	}

	// Paused keeps remaining.
	c3 := Countdown{Status: StatusPaused, RemainingMs: 123000}
	rec3 := RestartRecovery(c3, fixedTime(base))
	if rec3.RemainingMs != 123000 || rec3.Status != StatusPaused {
		t.Fatalf("expected paused with 123000 remaining, got %s/%d", rec3.Status, rec3.RemainingMs)
	}
}

func TestCountdownAddKeepsRunning(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetDuration(60000); err != nil {
		t.Fatal(err)
	}
	// Add 10 minutes while running (after 30s elapsed).
	clk.NowFunc = func() time.Time { return base.Add(30 * time.Second) }
	if err := e.Add(600000); err != nil {
		t.Fatal(err)
	}
	s := e.Tick()
	if s.Status != StatusRunning {
		t.Fatalf("expected running after add, got %s", s.Status)
	}
	// Remaining was 60000-30000=30000, plus 600000 = 630000.
	if s.RemainingMs < 629000 || s.RemainingMs > 631000 {
		t.Fatalf("expected ~630000 remaining, got %d", s.RemainingMs)
	}
}

func TestCountdownReset(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clk := fixedTime(base)
	e := New(clk)

	if err := e.SetDuration(60000); err != nil {
		t.Fatal(err)
	}
	if err := e.Reset(); err != nil {
		t.Fatal(err)
	}
	s := e.Tick()
	if s.Status != StatusIdle {
		t.Fatalf("expected idle after reset, got %s", s.Status)
	}
}

// Ensure the constants compile.
var (
	_ = StatusIdle
	_ = StatusRunning
	_ = StatusPaused
	_ = StatusDone
	_ = KindDuration
	_ = KindTarget
	_ = AfterHold
	_ = AfterFadeOut
	_ = AfterNone
)

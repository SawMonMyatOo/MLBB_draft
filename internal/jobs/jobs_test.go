package jobs

import (
	"sync"
	"testing"
	"time"
)

func TestRegistryLifecycle(t *testing.T) {
	var mu sync.Mutex
	var events []Job
	r := NewRegistry(func(j Job) {
		mu.Lock()
		events = append(events, j)
		mu.Unlock()
	})
	done := make(chan struct{})
	id := r.StartFor("fixed", "test", func(jobID string, update Update) {
		if jobID != "fixed" {
			t.Errorf("jobID = %q", jobID)
		}
		update(Progress{Message: "half", Done: 1, Total: 2})
		close(done)
		r.SetResult(jobID, map[string]any{"ok": true})
	})
	if id != "fixed" {
		t.Fatalf("id = %q", id)
	}
	<-done
	deadline := time.Now().Add(2 * time.Second)
	for {
		j, ok := r.Get("fixed")
		if ok && j.Status == StatusDone {
			if j.Result["ok"] != true {
				t.Errorf("result = %v", j.Result)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not finish: %+v", j)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	n := len(events)
	mu.Unlock()
	if n < 3 {
		t.Errorf("expected start/progress/result events, got %d", n)
	}
}

func TestRegistryFailureAndActive(t *testing.T) {
	r := NewRegistry(nil)
	release := make(chan struct{})
	id := r.Start("slow", func(update Update) {
		update(Progress{Message: "waiting"})
		<-release
	})
	if !r.Active("slow") {
		t.Error("running job is not active")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for r.Active("slow") {
		if time.Now().After(deadline) {
			t.Fatal("job never left the running state")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if j, _ := r.Get(id); j.Status != StatusDone {
		t.Errorf("status = %q, want done (a function that returns is a success)", j.Status)
	}

	fail := r.Start("failing", func(update Update) {
		// the registry cannot know which id the function got, so failures
		// are reported through StartFor in production; here we only check
		// that a panic is contained.
		panic("boom")
	})
	deadline = time.Now().Add(2 * time.Second)
	for {
		j, ok := r.Get(fail)
		if ok && j.Status == StatusFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("panicking job = %+v", j)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := r.Get("missing"); ok {
		t.Error("unknown job id resolved")
	}
}

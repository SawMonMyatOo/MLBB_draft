// Package jobs runs short background tasks (hero sync, asset optimization)
// and reports progress through a job id, polled with GET /api/jobs/{id} and
// broadcast over SSE as "job" events.
package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// Status is the lifecycle of one job.
type Status string

const (
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
)

// Job is a snapshot of one background task.
type Job struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Status    Status         `json:"status"`
	Message   string         `json:"message"`
	Done      int            `json:"done"`
	Total     int            `json:"total"`
	Result    map[string]any `json:"result,omitempty"`
	Error     string         `json:"error,omitempty"`
	StartedAt int64          `json:"startedAt"`
	EndedAt   int64          `json:"endedAt,omitempty"`
}

// Progress is what a job function reports as it advances.
type Progress struct {
	Message string
	Done    int
	Total   int
	// Result is published when the job finishes.
	Result map[string]any
}

// Update sends progress from inside a running job.
type Update func(Progress)

// Registry keeps the last 64 jobs. Safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	jobs    map[string]*Job
	order   []string
	maxKeep int
	// notify is called after every state change (SSE broadcast hook).
	notify func(Job)
}

// NewRegistry builds a registry; notify may be nil.
func NewRegistry(notify func(Job)) *Registry {
	return &Registry{jobs: map[string]*Job{}, maxKeep: 64, notify: notify}
}

// SetNotify installs the broadcast hook after construction.
func (r *Registry) SetNotify(fn func(Job)) {
	r.mu.Lock()
	r.notify = fn
	r.mu.Unlock()
}

// Start launches fn in a goroutine and returns the new job id.
func (r *Registry) Start(kind string, fn func(Update)) string {
	return r.StartFor("", kind, func(_ string, update Update) { fn(update) })
}

// StartFor is Start with the job id echoed into the update callback, so the
// function can report progress and its result without a wrapper.
func (r *Registry) StartFor(id, kind string, fn func(string, Update)) string {
	if id == "" {
		id = newID()
	}
	j := &Job{ID: id, Kind: kind, Status: StatusRunning, StartedAt: time.Now().UnixMilli()}
	r.mu.Lock()
	r.jobs[id] = j
	r.order = append(r.order, id)
	for len(r.order) > r.maxKeep {
		delete(r.jobs, r.order[0])
		r.order = r.order[1:]
	}
	hook := r.notify
	snap := *j
	r.mu.Unlock()
	if hook != nil {
		hook(snap)
	}
	go func() {
		// finished flips on explicitly once fn returns normally; the
		// deferred cleanup only marks the job done when fn exited early
		// (panic) or skipped SetResult/Fail itself.
		finished := false
		defer func() {
			if rec := recover(); rec != nil {
				r.Fail(id, "internal error")
				return
			}
			if !finished {
				r.SetResult(id, nil)
				return
			}
			// fn returned: make sure a job that did not set a result still
			// leaves the running state (SetResult is idempotent).
			r.ensureFinished(id)
		}()
		fn(id, func(p Progress) { r.apply(id, p) })
		finished = true
	}()
	return id
}

func (r *Registry) apply(id string, p Progress) {
	r.mu.Lock()
	j, ok := r.jobs[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	if p.Message != "" {
		j.Message = p.Message
	}
	if p.Total > 0 {
		j.Total = p.Total
	}
	if p.Done >= 0 {
		j.Done = p.Done
	}
	if j.Status == StatusQueued {
		j.Status = StatusRunning
	}
	hook := r.notify
	snap := *j
	r.mu.Unlock()
	if hook != nil {
		hook(snap)
	}
}

// Update reports progress.
func (r *Registry) Update(id string, p Progress) { r.apply(id, p) }

// SetResult attaches the final result and marks the job done.
func (r *Registry) SetResult(id string, result map[string]any) {
	r.mu.Lock()
	j, ok := r.jobs[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	j.Result = result
	j.Status = StatusDone
	j.EndedAt = time.Now().UnixMilli()
	j.Done = j.Total
	hook := r.notify
	snap := *j
	r.mu.Unlock()
	if hook != nil {
		hook(snap)
	}
}

// Fail marks the job failed.
func (r *Registry) Fail(id, msg string) {
	r.mu.Lock()
	j, ok := r.jobs[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	j.Status = StatusFailed
	j.Error = msg
	j.EndedAt = time.Now().UnixMilli()
	hook := r.notify
	snap := *j
	r.mu.Unlock()
	if hook != nil {
		hook(snap)
	}
}

// ensureFinished marks a job done if its function returned without calling
// SetResult or Fail.
func (r *Registry) ensureFinished(id string) {
	r.mu.Lock()
	j, ok := r.jobs[id]
	if !ok || (j.Status != StatusQueued && j.Status != StatusRunning) {
		r.mu.Unlock()
		return
	}
	j.Status = StatusDone
	j.EndedAt = time.Now().UnixMilli()
	hook := r.notify
	snap := *j
	r.mu.Unlock()
	if hook != nil {
		hook(snap)
	}
}

// Get returns a snapshot of one job.
func (r *Registry) Get(id string) (Job, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// Active reports whether any job of the kind is still running.
func (r *Registry) Active(kind string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.Kind == kind && (j.Status == StatusQueued || j.Status == StatusRunning) {
			return true
		}
	}
	return false
}

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}

// Package store persists the small live state and catalogs as plain JSON
// files under DATA_DIR. State writes are debounced (300 ms) and atomic
// (temp file, fsync, rename). Images never enter state.json.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/seed"
)

var ErrClosed = errors.New("store is closed")

const debounce = 300 * time.Millisecond

type Store struct {
	dir string

	saveCh   chan []byte
	flushCh  chan chan error
	done     chan struct{}
	loopDone chan struct{}

	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	errMu     sync.Mutex
	lastErr   error
}

// Open prepares DATA_DIR, seeds missing files with the built-in catalog and
// starts the debounced writer goroutine. Callers must Close it on shutdown.
func Open(dir string) (*Store, error) {
	if dir == "" {
		dir = "./data"
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(abs, "assets"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		dir:      abs,
		saveCh:   make(chan []byte, 16),
		flushCh:  make(chan chan error),
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
	}
	if err := s.ensureDefaults(); err != nil {
		return nil, err
	}
	go s.loop()
	return s, nil
}

func (s *Store) Dir() string        { return s.dir }
func (s *Store) AssetsDir() string  { return filepath.Join(s.dir, "assets") }
func (s *Store) statePath() string  { return filepath.Join(s.dir, "state.json") }
func (s *Store) heroesPath() string { return filepath.Join(s.dir, "heroes.json") }
func (s *Store) spellsPath() string { return filepath.Join(s.dir, "spells.json") }

func (s *Store) ensureDefaults() error {
	type seedFile struct {
		path string
		data func() ([]byte, error)
	}
	files := []seedFile{
		{s.statePath(), func() ([]byte, error) { return json.Marshal(seed.DefaultState()) }},
		{s.heroesPath(), func() ([]byte, error) { return json.Marshal(seed.Heroes()) }},
		{s.spellsPath(), func() ([]byte, error) { return json.Marshal(seed.Spells()) }},
	}
	for _, f := range files {
		if _, err := os.Stat(f.path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		b, err := f.data()
		if err != nil {
			return err
		}
		if err := writeFileAtomic(f.path, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) LoadState() (draft.State, error) {
	var st draft.State
	if err := loadJSON(s.statePath(), &st); err != nil {
		return st, fmt.Errorf("load state: %w", err)
	}
	return st, nil
}

func (s *Store) LoadHeroes() ([]draft.Hero, error) {
	var h []draft.Hero
	if err := loadJSON(s.heroesPath(), &h); err != nil {
		return nil, fmt.Errorf("load heroes: %w", err)
	}
	if h == nil {
		h = []draft.Hero{}
	}
	return h, nil
}

func (s *Store) LoadSpells() ([]draft.Spell, error) {
	var sp []draft.Spell
	if err := loadJSON(s.spellsPath(), &sp); err != nil {
		return nil, fmt.Errorf("load spells: %w", err)
	}
	if sp == nil {
		sp = []draft.Spell{}
	}
	return sp, nil
}

// docNameRE restricts auxiliary documents (frame.json, media.json, …) to
// plain lowercase names directly inside DATA_DIR.
var docNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]*\.json$`)

// LoadDoc reads an auxiliary JSON document. found is false (with nil error)
// when the file does not exist yet.
func (s *Store) LoadDoc(name string, dst any) (found bool, err error) {
	if !docNameRE.MatchString(name) {
		return false, fmt.Errorf("invalid document name %q", name)
	}
	path := filepath.Join(s.dir, name)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := loadJSON(path, dst); err != nil {
		return false, err
	}
	return true, nil
}

// SaveDoc atomically writes an auxiliary JSON document.
func (s *Store) SaveDoc(name string, v any) error {
	if !docNameRE.MatchString(name) {
		return fmt.Errorf("invalid document name %q", name)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	err = writeFileAtomic(filepath.Join(s.dir, name), b, 0o644)
	if err != nil {
		s.setErr(err)
	}
	return err
}

func loadJSON(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// SaveState queues a compact snapshot. The writer fsyncs at most once per
// debounce window; Close and Flush force it out.
func (s *Store) SaveState(st draft.State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.saveCh <- b
	return nil
}

func (s *Store) SaveHeroes(h []draft.Hero) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return s.writeCatalog(s.heroesPath(), b)
}

func (s *Store) SaveSpells(sp []draft.Spell) error {
	b, err := json.Marshal(sp)
	if err != nil {
		return err
	}
	return s.writeCatalog(s.spellsPath(), b)
}

func (s *Store) writeCatalog(path string, b []byte) error {
	err := writeFileAtomic(path, b, 0o644)
	if err != nil {
		s.setErr(err)
	}
	return err
}

func (s *Store) loop() {
	defer close(s.loopDone)
	var pending []byte
	var timer *time.Timer
	var timerC <-chan time.Time
	for {
		select {
		case b := <-s.saveCh:
			pending = b
			if timer == nil {
				timer = time.NewTimer(debounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(debounce)
			}
			timerC = timer.C
		case <-timerC:
			if pending != nil {
				if err := writeFileAtomic(s.statePath(), pending, 0o644); err != nil {
					s.setErr(err)
				}
				pending = nil
			}
			timerC = nil
			timer = nil
		case reply := <-s.flushCh:
			if timer != nil {
				timer.Stop()
				timer = nil
				timerC = nil
			}
			var err error
			if pending != nil {
				err = writeFileAtomic(s.statePath(), pending, 0o644)
				if err != nil {
					s.setErr(err)
				}
				pending = nil
			}
			reply <- err
		case <-s.done:
			if timer != nil {
				timer.Stop()
			}
			if pending != nil {
				if err := writeFileAtomic(s.statePath(), pending, 0o644); err != nil {
					s.setErr(err)
				}
			}
			return
		}
	}
}

// Flush forces any debounced state write to disk and returns write errors.
func (s *Store) Flush() error {
	reply := make(chan error, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.flushCh <- reply
	s.mu.Unlock()
	if err := <-reply; err != nil {
		return err
	}
	return s.LastError()
}

func (s *Store) LastError() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.lastErr
}

func (s *Store) setErr(err error) {
	if err == nil {
		return
	}
	s.errMu.Lock()
	s.lastErr = err
	s.errMu.Unlock()
}

// Close flushes pending writes and stops the writer goroutine. Safe to call
// more than once.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.done)
		s.mu.Unlock()
		<-s.loopDone
	})
	return s.LastError()
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

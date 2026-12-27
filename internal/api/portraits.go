package api

import (
	"context"
	"fmt"
	"net/http"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/importer"
	"mlbb-draft/internal/jobs"
)

// PortraitFetchRequest is the body of POST /api/heroes/portraits/fetch.
type PortraitFetchRequest struct {
	// Scope: "all", "selected" (needs heroIds) or "missing" (empty/icon fallback).
	Scope          string `json:"scope"`
	HeroIDs        []int  `json:"heroIds"`
	Force          bool   `json:"force"`
	OverwriteEdits bool   `json:"overwriteEdits"`
	DryRun         bool   `json:"dryRun"`
}

// StartPortraitFetch launches a background portrait fetch job and returns its id.
func (s *Service) StartPortraitFetch(req PortraitFetchRequest) (string, error) {
	scope := req.Scope
	if scope == "" {
		scope = "missing"
	}
	if scope != "all" && scope != "selected" && scope != "missing" {
		return "", &draft.LineupError{Code: "BAD_REQUEST", Message: "scope must be all, selected or missing"}
	}
	if scope == "selected" && len(req.HeroIDs) == 0 {
		return "", &draft.LineupError{Code: "BAD_REQUEST", Message: "heroIds is required for scope=selected"}
	}
	s.portraitMu.Lock()
	if s.portraitRunning {
		s.portraitMu.Unlock()
		return "", ErrConflict
	}
	s.portraitRunning = true
	s.portraitMu.Unlock()
	opts := importer.PortraitFetchOptions{
		DataDir:        s.st.Dir(),
		FandomURL:      s.sources.FandomBaseURL,
		OnlyMissing:    scope == "missing",
		Force:          req.Force,
		OverwriteEdits: req.OverwriteEdits,
		DryRun:         req.DryRun,
	}
	if scope == "selected" {
		opts.HeroIDs = req.HeroIDs
	}
	jobID := s.jobs.StartFor("", "portraits", func(jobID string, update jobs.Update) {
		defer func() {
			s.portraitMu.Lock()
			s.portraitRunning = false
			s.portraitMu.Unlock()
		}()
		update(jobs.Progress{Message: "Fetching Fandom hero portraits…"})
		opts.Logf = func(format string, args ...any) {
			update(jobs.Progress{Message: fmt.Sprintf(format, args...)})
		}
		if s.heroNet != nil {
			opts.Client = s.heroNet
			opts.AllowPlainHTTP = s.heroNet.NeedsPrivateBypass()
		}
		if s.heroHTTP != nil {
			dofn := s.heroHTTP
			opts.HTTPDo = func(cctx context.Context, method, rawURL string, body []byte) ([]byte, error) {
				return dofn(cctx, method, rawURL, body, nil)
			}
		}
		ctx := context.Background()
		sum, err := importer.FetchPortraits(ctx, opts)
		if err != nil {
			s.jobs.Fail(jobID, err.Error())
			return
		}
		if !opts.DryRun && sum.Changed > 0 {
			heroes, lerr := s.st.LoadHeroes()
			if lerr == nil {
				s.mu.Lock()
				s.catalogMu.Lock()
				s.heroes = heroes
				s.catalogMu.Unlock()
				s.catalogChangedLocked("heroes", catalogPayload("heroes", heroes, nil))
				s.mu.Unlock()
			}
		}
		s.jobs.SetResult(jobID, map[string]any{
			"total": sum.Total, "fetched": sum.Fetched, "skipped": sum.Skipped,
			"failed": sum.Failed, "missing": sum.Missing, "changed": sum.Changed,
			"warnings": sum.Warnings, "dryRun": sum.DryRun,
		})
	})
	return jobID, nil
}

// handlePortraitFetch implements POST /api/heroes/portraits/fetch.
func (s *Server) handlePortraitFetch(w http.ResponseWriter, r *http.Request) {
	var req PortraitFetchRequest
	if r.ContentLength != 0 && !readJSON(w, r, &req) {
		return
	}
	id, err := s.svc.StartPortraitFetch(req)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "jobId": id})
}

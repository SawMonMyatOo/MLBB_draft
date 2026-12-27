package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/frame"
	"mlbb-draft/internal/media"
	"mlbb-draft/internal/sse"
	"mlbb-draft/internal/store"
)

const (
	cookieName = "mlbb_admin"
	loginHTML  = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>MLBB Draft — Admin login</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #0c0c0e; color: #E8E0D0;
         font-family: "Segoe UI", system-ui, sans-serif; }
  form { width: min(360px, 90vw); background: #161616; border: 1px solid #2a2a2a; border-top: 3px solid #C9A84C;
         border-radius: 12px; padding: 28px; box-shadow: 0 18px 50px rgba(0,0,0,.5); }
  h1 { margin: 0 0 6px; font-size: 20px; letter-spacing: .04em; }
  p { margin: 0 0 18px; color: #888; font-size: 13px; }
  label { display: block; font-size: 12px; text-transform: uppercase; letter-spacing: .08em; color: #C9A84C; margin-bottom: 6px; }
  input { width: 100%; box-sizing: border-box; padding: 11px 12px; border-radius: 8px; border: 1px solid #333;
          background: #0c0c0e; color: #E8E0D0; font-size: 15px; }
  input:focus { outline: 2px solid #F0D080; outline-offset: 1px; border-color: #C9A84C; }
  button { margin-top: 16px; width: 100%; padding: 11px; border: 0; border-radius: 8px; background: #C9A84C;
           color: #14100a; font-weight: 800; font-size: 14px; cursor: pointer; }
  button:hover { background: #F0D080; }
</style>
</head>
<body>
<form method="post" action="/api/login">
  <h1>MLBB Draft Control</h1>
  <p>Enter the admin token to control the draft.</p>
  <label for="token">Admin token</label>
  <input id="token" name="token" type="password" autocomplete="current-password" required autofocus>
  <button type="submit">Unlock</button>
</form>
</body>
</html>`
)

var assetPathRE = regexp.MustCompile(`^[0-9a-f]{2}/[0-9a-f]{64}\.(png|jpe?g|webp|gif)$`)

type ServerConfig struct {
	Token  string
	Web    fs.FS
	Fonts  fs.FS
	Logger *slog.Logger
}

type Server struct {
	svc       *Service
	token     string
	tokenHash string
	web       fs.FS
	fonts     fs.FS
	log       *slog.Logger
	mux       *http.ServeMux
}

func NewServer(svc *Service, cfg ServerConfig) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	sum := sha256.Sum256([]byte(cfg.Token))
	s := &Server{
		svc:       svc,
		token:     cfg.Token,
		tokenHash: hex.EncodeToString(sum[:]),
		web:       cfg.Web,
		fonts:     cfg.Fonts,
		log:       cfg.Logger,
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /healthz", s.handleHealth)
	m.HandleFunc("GET /api/state", s.handleState)
	m.HandleFunc("GET /api/heroes", s.handleHeroes)
	m.HandleFunc("GET /api/spells", s.handleSpells)
	m.HandleFunc("GET /api/events", s.handleEvents)
	m.HandleFunc("GET /api/backup", s.admin(s.handleBackup))
	m.HandleFunc("POST /api/restore", s.admin(s.handleRestore))

	m.HandleFunc("POST /api/login", s.handleLogin)
	m.HandleFunc("POST /api/logout", s.handleLogout)
	m.HandleFunc("GET /login", s.handleLoginPage)

	// Draft commands (admin).
	m.HandleFunc("POST /api/draft/start", s.admin(s.cmdStart))
	m.HandleFunc("POST /api/draft/pause", s.admin(s.cmdPause))
	m.HandleFunc("POST /api/draft/resume", s.admin(s.cmdResume))
	m.HandleFunc("POST /api/draft/reset", s.admin(s.cmdReset))
	m.HandleFunc("POST /api/draft/undo", s.admin(s.cmdUndo))
	m.HandleFunc("POST /api/draft/skip-slot", s.admin(s.cmdSkipSlot))
	m.HandleFunc("POST /api/draft/skip-turn", s.admin(s.cmdSkipTurn))
	m.HandleFunc("POST /api/draft/skip", s.admin(s.cmdSkipSlot))
	m.HandleFunc("POST /api/draft/finish-swap", s.admin(s.cmdFinishSwap))
	m.HandleFunc("POST /api/draft/lock", s.admin(s.cmdLock))
	m.HandleFunc("PATCH /api/draft/picks/{side}/{slot}", s.admin(s.cmdPatchPick))
	m.HandleFunc("POST /api/draft/swap", s.admin(s.cmdSwap))

	// Broadcast frame: profiles, working copy/publish, test pattern.
	m.HandleFunc("GET /api/frame", s.handleFrame)
	m.HandleFunc("GET /api/frame/working", s.admin(s.handleFrameWorking))
	m.HandleFunc("GET /api/frame/profiles", s.handleFrameProfiles)
	m.HandleFunc("POST /api/frame/profiles", s.admin(s.handleFrameProfileCreate))
	m.HandleFunc("GET /api/frame/profiles/{id}", s.handleFrameProfileGet)
	m.HandleFunc("PUT /api/frame/profiles/{id}", s.admin(s.handleFrameProfilePut))
	m.HandleFunc("PATCH /api/frame/profiles/{id}", s.admin(s.handleFrameProfilePatch))
	m.HandleFunc("DELETE /api/frame/profiles/{id}", s.admin(s.handleFrameProfileDelete))
	m.HandleFunc("POST /api/frame/profiles/{id}/activate", s.admin(s.handleFrameActivate))
	m.HandleFunc("POST /api/frame/profiles/{id}/duplicate", s.admin(s.handleFrameDuplicate))
	m.HandleFunc("GET /api/frame/profiles/{id}/export", s.handleFrameExport)
	m.HandleFunc("POST /api/frame/import", s.admin(s.handleFrameImport))
	m.HandleFunc("PUT /api/frame/working", s.admin(s.handleFramePutWorking))
	m.HandleFunc("DELETE /api/frame/working", s.admin(s.handleFrameDiscardWorking))
	m.HandleFunc("POST /api/frame/publish", s.admin(s.handleFramePublish))
	m.HandleFunc("POST /api/frame/testpattern", s.admin(s.handleFrameTestPattern))
	m.HandleFunc("GET /api/frame/contrast-report", s.admin(s.handleFrameContrastReport))
	m.HandleFunc("GET /api/frame/heads", s.handleFrameHeads)
	m.HandleFunc("POST /api/frame/heads", s.admin(s.handleFrameHeadsSet))
	m.HandleFunc("POST /api/frame/heads/toggle", s.admin(s.handleFrameHeadsToggle))
	m.HandleFunc("GET /api/frame/heads/resolved", s.handleHeadsResolved)
	m.HandleFunc("POST /api/lineup/{side}/swap", s.admin(s.handleLineupSwap))
	m.HandleFunc("POST /api/lineup/{side}/move", s.admin(s.handleLineupMove))
	m.HandleFunc("POST /api/lineup/{side}/reset", s.admin(s.handleLineupReset))
	m.HandleFunc("POST /api/lineup/{side}/reverse", s.admin(s.handleLineupReverse))
	m.HandleFunc("PUT /api/lineup/{side}", s.admin(s.handleLineupPut))
	m.HandleFunc("POST /api/lineup/{side}/by-heroes", s.admin(s.handleLineupByHeroes))
	m.HandleFunc("POST /api/lineup/{side}/copy-previous", s.admin(s.handleLineupCopyPrevious))
	m.HandleFunc("GET /api/frame/calibration", s.handleFrameCalibration)
	m.HandleFunc("POST /api/frame/calibration/analyze", s.admin(s.handleFrameCalibrationAnalyze))
	m.HandleFunc("GET /api/frame/migrations", s.admin(s.handleFrameMigrations))
	m.HandleFunc("POST /api/frame/migrations/{id}/undo", s.admin(s.handleFrameMigrationUndo))
	m.HandleFunc("POST /api/frame/profiles/{id}/migrate", s.admin(s.handleFrameMigrateProfile))
	m.HandleFunc("GET /api/frame/logo", s.admin(s.handleFrameLogo))
	m.HandleFunc("PUT /api/frame/logo", s.admin(s.handleFrameLogo))
	m.HandleFunc("POST /api/frame/logo/upload", s.admin(s.handleFrameLogoUpload))
	m.HandleFunc("POST /api/frame/logo/show", s.admin(s.handleFrameLogoVisibility))
	m.HandleFunc("POST /api/frame/logo/hide", s.admin(s.handleFrameLogoVisibility))
	m.HandleFunc("POST /api/frame/logo/next", s.admin(s.handleFrameLogoNext))
	m.HandleFunc("POST /api/frame/cameras/fit", s.admin(s.handleCameraFit))

	// VDO.Ninja view-only camera feeds and on-air slot state.
	m.HandleFunc("GET /api/cameras", s.admin(s.handleCamerasGet))
	m.HandleFunc("POST /api/cameras/feeds/parse", s.admin(s.handleCameraParse))
	m.HandleFunc("POST /api/cameras/feeds", s.admin(s.handleCameraFeedCreate))
	m.HandleFunc("PATCH /api/cameras/feeds/{id}", s.admin(s.handleCameraFeedPatchRoute))
	m.HandleFunc("DELETE /api/cameras/feeds/{id}", s.admin(s.handleCameraFeedDeleteRoute))
	m.HandleFunc("PATCH /api/cameras/slots/{side}", s.admin(s.handleCameraSlot))
	m.HandleFunc("POST /api/cameras/swap", s.admin(s.handleCameraSwap))
	m.HandleFunc("POST /api/cameras/swap/reset", s.admin(s.handleCameraSwap))
	m.HandleFunc("POST /api/cameras/show", s.admin(s.handleCameraVisibility))
	m.HandleFunc("POST /api/cameras/hide", s.admin(s.handleCameraVisibility))
	m.HandleFunc("POST /api/cameras/toggle", s.admin(s.handleCameraVisibility))
	m.HandleFunc("POST /api/cameras/status", s.handleCameraStatus)

	// Series control (scores, game number, best-of).
	m.HandleFunc("POST /api/series/score", s.admin(s.handleSeriesScore))
	m.HandleFunc("PATCH /api/series", s.admin(s.handleSeriesPatch))
	m.HandleFunc("POST /api/series/reset", s.admin(s.handleSeriesReset))

	// Casters.
	m.HandleFunc("GET /api/casters", s.handleCasters)
	m.HandleFunc("POST /api/casters", s.admin(s.handleCasterCreate))
	m.HandleFunc("PATCH /api/casters/settings", s.admin(s.handleCasterSettings))
	m.HandleFunc("PATCH /api/casters/corner-tag", s.admin(s.handleCasterCornerTag))
	m.HandleFunc("POST /api/casters/show", s.admin(s.handleCastersShow))
	m.HandleFunc("POST /api/casters/hide", s.admin(s.handleCastersHide))
	m.HandleFunc("PATCH /api/casters/{id}", s.admin(s.handleCasterPatch))
	m.HandleFunc("DELETE /api/casters/{id}", s.admin(s.handleCasterDelete))

	// Media Library.
	m.HandleFunc("GET /api/media", s.handleMediaList)
	m.HandleFunc("POST /api/media", s.admin(s.handleMediaUpload))
	m.HandleFunc("POST /api/media/zip", s.admin(s.handleMediaZip))
	m.HandleFunc("POST /api/media/folders", s.admin(s.handleMediaFolderCreate))
	m.HandleFunc("PATCH /api/media/folders/{id}", s.admin(s.handleMediaFolderPatch))
	m.HandleFunc("DELETE /api/media/folders/{id}", s.admin(s.handleMediaFolderDelete))
	m.HandleFunc("GET /api/media/{id}/usage", s.handleMediaUsage)
	m.HandleFunc("PATCH /api/media/{id}", s.admin(s.handleMediaPatch))
	m.HandleFunc("DELETE /api/media/{id}", s.admin(s.handleMediaDelete))

	m.HandleFunc("PUT /api/sequence", s.admin(s.handleSetSequence))
	m.HandleFunc("POST /api/sequence/preset/{name}", s.admin(s.handlePreset))
	m.HandleFunc("PATCH /api/settings", s.admin(s.handleSettings))

	// Role icons (lane + hero roles).
	m.HandleFunc("GET /api/role-icons", s.handleRoleIcons)
	m.HandleFunc("PUT /api/role-icons", s.admin(s.handleRoleIcons))
	m.HandleFunc("POST /api/role-icons", s.admin(s.handleRoleIcons))
	m.HandleFunc("POST /api/role-icons/pack", s.admin(s.handleRoleIconPack))

	// Pre-show / break / ending screen (/screen).
	m.HandleFunc("GET /api/screen", s.handleScreenGet)
	m.HandleFunc("POST /api/screen/mode", s.admin(s.handleScreenMode))
	m.HandleFunc("PUT /api/screen/content", s.admin(s.handleScreenContentPut))
	m.HandleFunc("POST /api/screen/countdown/{action}", s.admin(s.handleScreenCountdown))
	m.HandleFunc("POST /api/screen/media", s.admin(s.handleScreenMediaUpload))
	m.HandleFunc("GET /api/screen/presets", s.handleScreenPresets)
	m.HandleFunc("POST /api/screen/presets", s.admin(s.handleScreenPresets))
	m.HandleFunc("PATCH /api/screen/presets/{id}", s.admin(s.handleScreenPreset))
	m.HandleFunc("PUT /api/screen/presets/{id}", s.admin(s.handleScreenPreset))
	m.HandleFunc("DELETE /api/screen/presets/{id}", s.admin(s.handleScreenPreset))
	m.HandleFunc("POST /api/screen/presets/{id}/start", s.admin(s.handleScreenPresetStart))
	m.HandleFunc("GET /api/screen/schedule", s.handleScreenSchedule)
	m.HandleFunc("POST /api/screen/schedule", s.admin(s.handleScreenSchedule))
	m.HandleFunc("POST /api/screen/schedule/reorder", s.admin(s.handleScreenScheduleReorder))
	m.HandleFunc("POST /api/screen/schedule/csv", s.admin(s.handleScreenScheduleCSV))
	m.HandleFunc("PATCH /api/screen/schedule/{id}", s.admin(s.handleScreenScheduleItem))
	m.HandleFunc("DELETE /api/screen/schedule/{id}", s.admin(s.handleScreenScheduleItem))
	m.HandleFunc("GET /api/screen/socials", s.handleScreenSocials)
	m.HandleFunc("POST /api/screen/socials", s.admin(s.handleScreenSocials))
	m.HandleFunc("POST /api/screen/socials/reorder", s.admin(s.handleScreenSocialsReorder))
	m.HandleFunc("PATCH /api/screen/socials/{id}", s.admin(s.handleScreenSocial))
	m.HandleFunc("DELETE /api/screen/socials/{id}", s.admin(s.handleScreenSocial))
	m.HandleFunc("GET /api/screen/ticker", s.handleScreenTicker)
	m.HandleFunc("POST /api/screen/ticker", s.admin(s.handleScreenTicker))
	m.HandleFunc("PUT /api/screen/ticker", s.admin(s.handleScreenTicker))
	m.HandleFunc("DELETE /api/screen/ticker/{index}", s.admin(s.handleScreenTickerItem))
	m.HandleFunc("PATCH /api/tournament", s.admin(s.handleTournament))
	m.HandleFunc("PATCH /api/teams/{side}", s.admin(s.handleTeamPatch))
	m.HandleFunc("PUT /api/teams/{side}/players/{i}", s.admin(s.handlePlayerPut))
	m.HandleFunc("POST /api/teams/{side}/logo", s.admin(s.handleTeamLogo))
	m.HandleFunc("DELETE /api/teams/{side}/logo", s.admin(s.handleTeamLogoDelete))
	m.HandleFunc("POST /api/teams/{side}/players/{i}/photo", s.admin(s.handlePlayerPhoto))
	m.HandleFunc("DELETE /api/teams/{side}/players/{i}/photo", s.admin(s.handlePlayerPhotoDelete))
	m.HandleFunc("POST /api/teams/{side}/players/{i}/head", s.admin(s.handlePlayerHead))
	m.HandleFunc("PATCH /api/teams/{side}/players/{i}/head", s.admin(s.handlePlayerHeadPatch))
	m.HandleFunc("DELETE /api/teams/{side}/players/{i}/head", s.admin(s.handlePlayerHeadDelete))

	m.HandleFunc("POST /api/teams/swap-sides", s.admin(s.cmdSwapSides))
	m.HandleFunc("POST /api/teams/swap-sides/undo", s.admin(s.cmdSwapSidesUndo))
	m.HandleFunc("POST /api/teams/next-game", s.admin(s.cmdNextGame))
	m.HandleFunc("POST /api/heroes/sync", s.admin(s.cmdStartHeroSync))
	m.HandleFunc("POST /api/heroes/check", s.admin(s.cmdHeroCheck))
	m.HandleFunc("POST /api/heroes/import", s.admin(s.handleHeroImport))
	m.HandleFunc("GET /api/heroes/available", s.handleHeroesAvailable)
	m.HandleFunc("POST /api/heroes/portraits/fetch", s.admin(s.handlePortraitFetch))
	m.HandleFunc("GET /api/jobs/{id}", s.admin(s.handleJob))
	m.HandleFunc("GET /api/assets/stats", s.admin(s.handleAssetsStats))
	m.HandleFunc("POST /api/assets/optimize", s.admin(s.handleOptimize))

	m.HandleFunc("POST /api/heroes", s.admin(s.handleHeroCreate))
	m.HandleFunc("PUT /api/heroes/{id}", s.admin(s.handleHeroUpdate))
	m.HandleFunc("DELETE /api/heroes/{id}", s.admin(s.handleHeroDelete))
	m.HandleFunc("POST /api/spells", s.admin(s.handleSpellCreate))
	m.HandleFunc("PUT /api/spells/order", s.admin(s.handleSpellOrder))
	m.HandleFunc("PUT /api/spells/{id}", s.admin(s.handleSpellUpdate))
	m.HandleFunc("DELETE /api/spells/{id}", s.admin(s.handleSpellDelete))

	// Pages and static files.
	m.HandleFunc("GET /{$}", s.handleIndex)
	m.HandleFunc("GET /control", s.handleControl)
	m.HandleFunc("GET /control.html", s.handleControl)
	m.HandleFunc("GET /display", s.page("display.html"))
	m.HandleFunc("GET /display.html", s.page("display.html"))
	m.HandleFunc("GET /loading", s.page("loading.html"))
	m.HandleFunc("GET /loading.html", s.page("loading.html"))
	m.HandleFunc("GET /frame", s.framePage)
	m.HandleFunc("GET /frame.html", s.framePage)
	m.HandleFunc("GET /screen", s.handleScreenPage)
	m.HandleFunc("GET /screen.html", s.handleScreenPage)
	m.HandleFunc("GET /screen/{mode}", s.handleScreenPage)
	m.HandleFunc("GET /static/{path...}", s.handleStatic)
	m.HandleFunc("GET /fonts/{path...}", s.handleFonts)
	m.HandleFunc("GET /r/{hash}/{file}", s.handleRendition)
	m.HandleFunc("GET /screen-media/{name}", s.handleScreenMediaBlob)
	m.HandleFunc("GET /seed/{path...}", s.handleSeed)
	m.HandleFunc("GET /assets/{path...}", s.handleAsset)
	m.HandleFunc("GET /media/{path...}", s.handleMediaBlob)
}

// ServeHTTP adds panic recovery and access logging around the mux.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sw := &statusWriter{ResponseWriter: w, req: r}
	start := time.Now()
	defer func() {
		if rec := recover(); rec != nil {
			s.log.Error("panic in handler", "err", fmt.Sprint(rec), "path", r.URL.Path, "stack", string(debug.Stack()))
			if !sw.wrote {
				writeError(sw, http.StatusInternalServerError, "INTERNAL", "internal server error")
			}
		}
		if r.URL.Path != "/api/events" {
			s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "ms", time.Since(start).Milliseconds())
		}
	}()
	s.mux.ServeHTTP(sw, r)
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	req    *http.Request
}

// Request exposes the request to response helpers (Accept-Encoding).
func (w *statusWriter) Request() *http.Request { return w.req }

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func tokenEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (s *Server) isAdmin(r *http.Request) bool {
	if s.token == "" {
		return true
	}
	if h := r.Header.Get("Authorization"); h != "" {
		parts := strings.Fields(h)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && tokenEqual(parts[1], s.token) {
			return true
		}
	}
	if c, err := r.Cookie(cookieName); err == nil && tokenEqual(c.Value, s.tokenHash) {
		return true
	}
	return false
}

func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	if s.token == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			writeError(w, http.StatusUnauthorized, "AUTH_REQUIRED", "admin token required")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.token == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, loginHTML)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.token == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	ct := r.Header.Get("Content-Type")
	isForm := strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data")
	token := ""
	if isForm {
		if err := r.ParseForm(); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid login form")
			return
		}
		token = r.PostFormValue("token")
	} else {
		var req struct {
			Token string `json:"token"`
		}
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid JSON body")
			return
		}
		token = req.Token
	}
	if !tokenEqual(token, s.token) {
		if isForm {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, strings.Replace(loginHTML, "<p>Enter the admin token to control the draft.</p>", "<p style=\"color:#FF5A5A\">Invalid token. Try again.</p>", 1))
			return
		}
		writeError(w, http.StatusUnauthorized, "AUTH_FAILED", "invalid admin token")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: s.tokenHash, Path: "/", MaxAge: 12 * 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
	if isForm {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": s.svc.Revision()})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Read())
}

func (s *Server) handleHeroes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	serveText(w, http.StatusOK, r.Header.Get("Accept-Encoding"), heroesPayload(s.svc.Heroes()))
}

func (s *Server) handleSpells(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"spells": s.svc.Spells()})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && !s.isAdmin(r) {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	s.serveWeb(w, r, "index.html", "no-store")
}

// handleControl serves the quick operator page. It mutates live on-air heads
// and lineups, so it is protected by the admin token like the main panel.
func (s *Server) handleControl(w http.ResponseWriter, r *http.Request) {
	if s.token != "" && !s.isAdmin(r) {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	s.serveWeb(w, r, "control.html", "no-store")
}

func (s *Server) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveWeb(w, r, name, "no-store")
	}
}

func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request, name, cache string) {
	s.serveFS(w, r, s.web, name, cache)
}

func (s *Server) serveFS(w http.ResponseWriter, r *http.Request, fsys fs.FS, name, cache string) {
	if fsys == nil {
		http.NotFound(w, r)
		return
	}
	if strings.EqualFold(filepath.Ext(name), ".html") && w.Header().Get("Content-Security-Policy") == "" {
		frameSrc := "'none'"
		if name == "index.html" {
			frameSrc = strings.Join(append([]string{"'self'"}, vdoFrameSources()...), " ")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; frame-src "+frameSrc+"; object-src 'none'; base-uri 'self'")
	}
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := contentTypeFor(name)
	if isCompressible(ct) {
		// Strong ETag + explicit Content-Length + gzip/br for text assets.
		serveCompressible(w, r, name, cache, ct, b)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}

func contentTypeFor(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".json":
		return "application/json; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	case ".txt":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

var staticExts = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".svg": true, ".png": true,
	".jpg": true, ".jpeg": true, ".webp": true, ".ico": true, ".woff2": true,
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	if name == "" || !fs.ValidPath(name) || !staticExts[strings.ToLower(filepath.Ext(name))] {
		http.NotFound(w, r)
		return
	}
	// The admin script and stylesheet change with every build; revalidate so a
	// stale copy can never break the control panel.
	s.serveWeb(w, r, "static/"+name, "no-cache")
}

// handleSeed serves the bundled hero and spell artwork (web/site/seed). The
// files are immutable build artifacts, so they are cached for a year.
func (s *Server) handleSeed(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	if name == "" || !fs.ValidPath(name) || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp":
	default:
		http.NotFound(w, r)
		return
	}
	data, ok := seedLookup(s.web, name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveSeedImage(w, r, data, name)
}

func (s *Server) handleFonts(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	if name == "" || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".woff2" && ext != ".txt" {
		http.NotFound(w, r)
		return
	}
	s.serveFS(w, r, s.fonts, name, "public, max-age=31536000, immutable")
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	if !assetPathRE.MatchString(p) {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.svc.AssetsDir(), filepath.FromSlash(p))
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	name := filepath.Base(p)
	w.Header().Set("Content-Type", assets.MIMEFor(name))
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The file name IS the sha256 of the bytes, so it is a strong ETag.
	dot := strings.LastIndexByte(name, '.')
	if dot > 0 {
		w.Header().Set("ETag", `"`+name[:dot]+`"`)
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	rc := http.NewResponseController(w)

	lastID := int64(0)
	raw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	if raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			lastID = v
		}
	}
	client, replay, replayOK := s.svc.Hub().Subscribe(lastID, 64)
	defer s.svc.Hub().Unsubscribe(client)

	// write sends one frame under a short write deadline, then clears the
	// deadline so idle clients survive until the next heartbeat.
	write := func(ev sse.Event) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		var err error
		if ev.Name == "heartbeat" {
			_, err = io.WriteString(w, ": ping\n\n")
		} else {
			err = writeSSE(w, ev)
		}
		_ = rc.SetWriteDeadline(time.Time{})
		return err == nil
	}

	_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := io.WriteString(w, "retry: 3000\n\n")
	_ = rc.SetWriteDeadline(time.Time{})
	if err != nil {
		return
	}
	// sentRev is the newest revision the client is known to hold. Live
	// events older than a full snapshot (queued between Subscribe and
	// SnapshotEvent) must not roll the client back.
	sentRev := lastID
	if replayOK {
		for _, ev := range replay {
			if !write(ev) {
				return
			}
			if ev.ID > sentRev {
				sentRev = ev.ID
			}
		}
	} else {
		snap := s.svc.SnapshotEvent()
		if !write(snap) {
			return
		}
		sentRev = snap.ID
	}
	if !write(s.svc.CameraSnapshotEvent()) {
		return
	}
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-client.Done():
			return
		case ev := <-client.Events():
			if ev.ID > 0 && ev.ID < sentRev {
				continue
			}
			if !write(ev) {
				return
			}
			if ev.ID > sentRev {
				sentRev = ev.ID
			}
			flusher.Flush()
		}
	}
}

func (s *Server) framePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; frame-src "+strings.Join(vdoFrameSources(), " ")+"; object-src 'none'; base-uri 'self'")
	s.serveWeb(w, r, "frame.html", "no-store")
}

func vdoFrameSources() []string {
	hosts := []string{"https://vdo.ninja"}
	seen := map[string]bool{"vdo.ninja": true}
	for _, host := range strings.FieldsFunc(os.Getenv("VDO_ALLOWED_HOSTS"), func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		host = strings.ToLower(strings.TrimSpace(host))
		if safeFrameHost(host) && !seen[host] {
			hosts = append(hosts, "https://"+host)
			seen[host] = true
		}
	}
	return hosts
}

func safeFrameHost(host string) bool {
	if host == "" || len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if part == "" || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func writeSSE(w io.Writer, ev sse.Event) error {
	var b strings.Builder
	b.Grow(len(ev.Data) + 64)
	if ev.ID > 0 {
		fmt.Fprintf(&b, "id: %d\n", ev.ID)
	}
	if ev.Name != "" {
		fmt.Fprintf(&b, "event: %s\n", ev.Name)
	}
	b.WriteString("data: ")
	b.Write(ev.Data)
	b.WriteString("\n\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// --- JSON helpers and error mapping ---

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte(`{"error":"internal server error","code":"INTERNAL"}`)
		status = http.StatusInternalServerError
	}
	b = append(b, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var ae string
	if rw, ok := w.(requestAware); ok {
		ae = rw.Request().Header.Get("Accept-Encoding")
	}
	serveText(w, status, ae, b)
}

// requestAware is implemented by the access-log wrapper so JSON responses can
// honour Accept-Encoding.
type requestAware interface{ Request() *http.Request }

// serveText writes a text body with gzip when the client accepts it, an
// explicit Content-Length and a strong ETag (good for conditional GETs).
func serveText(w http.ResponseWriter, status int, acceptEncoding string, b []byte) {
	sum := sha256.Sum256(b)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Add("Vary", "Accept-Encoding")
	if strings.Contains(acceptEncoding, "gzip") && len(b) > 512 {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		_, _ = zw.Write(b)
		_ = zw.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: msg, Code: code})
}

func writeServiceError(w http.ResponseWriter, err error, log *slog.Logger) {
	var cover *frame.HUDCoverError
	if errors.As(err, &cover) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":   cover.Error(),
			"code":    "FRAME_COVERS_HUD",
			"details": cover.Violations,
		})
		return
	}
	var le *draft.LineupError
	if errors.As(err, &le) {
		status := http.StatusBadRequest
		if le.Code == "HERO_NOT_PICKED" || le.Code == "DRAFT_INCOMPLETE" || le.Code == "NO_PREVIOUS_LINEUP" {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": le.Message, "code": le.Code})
		return
	}
	status, code, msg := classifyError(err)
	if status >= 500 && log != nil {
		log.Error("api error", "err", err, "code", code)
	}
	writeError(w, status, code, msg)
}

func classifyError(err error) (status int, code, msg string) {
	msg = err.Error()
	switch {
	case errors.Is(err, ErrBadRequest):
		return 400, "BAD_REQUEST", msg
	case errors.Is(err, ErrConflict):
		return 409, "CONFLICT", msg
	case errors.Is(err, draft.ErrAlreadyUsed):
		return 409, "ALREADY_USED", "ALREADY USED!"
	case errors.Is(err, draft.ErrUnknownHero):
		return 404, "UNKNOWN_HERO", msg
	case errors.Is(err, draft.ErrWrongState):
		return 409, "WRONG_STATE", msg
	case errors.Is(err, draft.ErrNotRunning):
		return 409, "NOT_RUNNING", msg
	case errors.Is(err, draft.ErrNotAPickStep):
		return 409, "NOT_A_PICK_STEP", msg
	case errors.Is(err, draft.ErrStaleStep):
		return 409, "STALE_STEP", msg
	case errors.Is(err, draft.ErrSlotTaken):
		return 409, "SLOT_TAKEN", msg
	case errors.Is(err, draft.ErrPlayerTaken):
		return 409, "PLAYER_TAKEN", msg
	case errors.Is(err, draft.ErrInvalidSlot):
		return 400, "INVALID_SLOT", msg
	case errors.Is(err, draft.ErrUnknownSpell):
		return 400, "UNKNOWN_SPELL", msg
	case errors.Is(err, draft.ErrInvalidIndex):
		return 400, "INVALID_INDEX", msg
	case errors.Is(err, draft.ErrScoreExceedsBO):
		return 409, "SCORE_EXCEEDS_BO", msg
	case errors.Is(err, draft.ErrScoreBelowZero):
		return 409, "SCORE_BELOW_ZERO", msg
	case errors.Is(err, draft.ErrInvalidBestOf):
		return 400, "INVALID_BEST_OF", msg
	case errors.Is(err, draft.ErrInvalidGameNo):
		return 400, "INVALID_GAME_NO", msg
	case errors.Is(err, draft.ErrSeriesDecided):
		return 409, "SERIES_DECIDED", msg
	case errors.Is(err, draft.ErrGameLimit):
		return 409, "GAME_LIMIT_REACHED", msg
	case errors.Is(err, draft.ErrInvalidSide):
		return 400, "INVALID_SIDE", msg
	case errors.Is(err, ErrProfileActive):
		return 409, "PROFILE_ACTIVE", msg
	case errors.Is(err, ErrProfileLast):
		return 409, "PROFILE_LAST", msg
	case errors.Is(err, ErrProfileNotFound):
		return 404, "PROFILE_NOT_FOUND", msg
	case errors.Is(err, ErrProfileExists):
		return 409, "PROFILE_EXISTS", msg
	case errors.Is(err, ErrNoWorkingCopy):
		return 404, "NO_WORKING_COPY", msg
	case errors.Is(err, ErrMediaNotFound):
		return 404, "MEDIA_NOT_FOUND", msg
	case errors.Is(err, ErrMediaInUse):
		return 409, "MEDIA_IN_USE", msg
	case errors.Is(err, ErrFolderNotFound):
		return 404, "FOLDER_NOT_FOUND", msg
	case errors.Is(err, ErrFolderExists):
		return 409, "FOLDER_EXISTS", msg
	case errors.Is(err, ErrFolderNotEmpty):
		return 409, "FOLDER_NOT_EMPTY", msg
	case errors.Is(err, ErrFolderSystem):
		return 409, "FOLDER_SYSTEM", msg
	case errors.Is(err, ErrCasterNotFound):
		return 404, "CASTER_NOT_FOUND", msg
	case errors.Is(err, ErrCasterLimit):
		return 409, "CASTER_LIMIT", msg
	case errors.Is(err, ErrUnsupportedMedia):
		return 400, "UNSUPPORTED_MEDIA", msg
	case errors.Is(err, frame.ErrInvalid):
		return 400, "PROFILE_INVALID", msg
	case errors.Is(err, media.ErrSVGRejected):
		return 400, "SVG_REJECTED", msg
	case errors.Is(err, media.ErrFontInvalid):
		return 400, "FONT_REJECTED", msg
	case errors.Is(err, media.ErrFontTooLarge):
		return 413, "FONT_TOO_LARGE", msg
	case errors.Is(err, media.ErrZipTooLarge):
		return 413, "ZIP_TOO_LARGE", msg
	case errors.Is(err, media.ErrZipUnsafe):
		return 400, "ZIP_UNSAFE", msg
	case errors.Is(err, draft.ErrInvalidStep):
		return 400, "INVALID_STEP", msg
	case errors.Is(err, draft.ErrInvalidSequence):
		return 400, "INVALID_SEQUENCE", msg
	case errors.Is(err, draft.ErrInvalidSettings):
		return 400, "INVALID_SETTINGS", msg
	case errors.Is(err, draft.ErrNothingToUndo):
		return 409, "NOTHING_TO_UNDO", "nothing to undo"
	case errors.Is(err, draft.ErrNotFound):
		return 404, "NOT_FOUND", msg
	case errors.Is(err, draft.ErrDraftInProgress):
		return 409, "DRAFT_IN_PROGRESS", "reset the draft first"
	case errors.Is(err, assets.ErrUnsupported):
		return 400, "UNSUPPORTED_IMAGE", msg
	case errors.Is(err, assets.ErrTooLarge):
		return 413, "TOO_LARGE", msg
	case errors.Is(err, assets.ErrFetch):
		return 502, "IMAGE_FETCH_FAILED", msg
	case errors.Is(err, store.ErrBadBackup):
		return 400, "BAD_BACKUP", msg
	case errors.Is(err, store.ErrClosed):
		return 503, "UNAVAILABLE", "service is shutting down"
	default:
		return 500, "INTERNAL", "internal server error"
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "request body too large")
		} else if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "request body is empty")
		} else {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid JSON body")
		}
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "unexpected trailing JSON")
		return false
	}
	return true
}

func (s *Server) writeOK(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": s.svc.Revision()})
}

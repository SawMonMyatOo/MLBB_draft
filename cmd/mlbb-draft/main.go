// Command mlbb-draft is the single binary for the MLBB draft server and its
// maintenance commands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mlbb-draft/internal/api"
	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/herosource"
	"mlbb-draft/internal/importer"
	"mlbb-draft/internal/store"
	"mlbb-draft/web"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `mlbb-draft — MLBB tournament draft server

Usage:
  mlbb-draft serve          run the HTTP server, SSE stream and timer scheduler
  mlbb-draft migrate        import a legacy draft-state.json into a data dir
  mlbb-draft import-heroes  refresh the hero roster from the official or Fandom source
  mlbb-draft optimize       recompress every stored image and rewrite references
  mlbb-draft backup         write a data dir to a zip archive
  mlbb-draft restore        replace a data dir from a backup zip

Run "mlbb-draft <command> -h" for command flags.

Environment for serve:
  PORT                    listen port (default 3000)
  DATA_DIR                state and asset directory (default ./data)
  ADMIN_TOKEN             optional admin token; when empty the admin API is open
  MAX_UPLOAD_MB           upload limit in MiB (default 5)
  LOG_LEVEL               debug | info | warn | error (default info)
  KEEP_ORIGINALS          keep raw uploads in assets/originals (default false)
  MLBB_API_APP_ID         appId from the mobilelegends.com/hero dev-tools
  MLBB_API_SOURCE_IDS     sourceId from the same request URL
  MLBB_API_AUTHORIZATION  authorization header value from the same request
  MLBB_FANDOM_BASE_URL    override the Fandom wiki base URL
  AUTO_IMPORT_HEROES      import new heroes after a check (default false)`)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "serve":
		return cmdServe()
	case "migrate":
		return cmdMigrate(args[1:], stdout, stderr)
	case "import-heroes":
		return cmdImportHeroes(args[1:], stdout, stderr)
	case "optimize":
		return cmdOptimize(args[1:], stdout, stderr)
	case "backup":
		return cmdBackup(args[1:], stdout, stderr)
	case "restore":
		return cmdRestore(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		l = slog.LevelDebug
	case "warn", "warning":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(log *slog.Logger, key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		log.Warn("invalid integer env; using default", "key", key, "value", raw, "default", def)
		return def
	}
	return v
}

func cmdServe() int {
	log := newLogger(os.Getenv("LOG_LEVEL"))
	port := envInt(log, "PORT", 3000)
	dataDir := envOr("DATA_DIR", "./data")
	token := os.Getenv("ADMIN_TOKEN")
	maxUploadMB := envInt(log, "MAX_UPLOAD_MB", 5)
	if maxUploadMB <= 0 {
		maxUploadMB = 5
	}
	if port <= 0 || port > 65535 {
		log.Error("invalid PORT", "port", port)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	keepOrig := strings.EqualFold(os.Getenv("KEEP_ORIGINALS"), "true") || os.Getenv("KEEP_ORIGINALS") == "1"
	if keepOrig {
		assets.EnableKeepOriginals()
	}
	autoImport := strings.EqualFold(os.Getenv("AUTO_IMPORT_HEROES"), "true") || os.Getenv("AUTO_IMPORT_HEROES") == "1"
	heroSources := api.HeroSourceConfigFromEnv()
	svc, err := api.NewServiceWith(ctx, api.ServiceConfig{
		DataDir:          dataDir,
		MaxUploadMB:      maxUploadMB,
		Logger:           log,
		Sources:          heroSources,
		AutoImportHeroes: autoImport,
		Web:              web.Site(),
	}, func(s *api.Service) {
		log.Info("image encoder active", "encoder", s.EncoderName())
		if heroSources.OfficialConfigured() {
			log.Info("official hero feed configured", "appId", heroSources.APIAppID)
		} else {
			log.Warn("official hero feed not configured; set MLBB_API_APP_ID, MLBB_API_SOURCE_IDS and MLBB_API_AUTHORIZATION (the Fandom wiki is used instead)")
		}
	})
	if err != nil {
		log.Error("startup failed", "err", err)
		return 1
	}
	defer svc.Close()
	svc.StartHeroWatcher(ctx)

	if token == "" {
		log.Warn("ADMIN_TOKEN is not set: the admin API is OPEN to anyone who can reach this port")
	} else {
		log.Info("admin token authentication enabled")
	}

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           api.NewServer(svc, api.ServerConfig{Token: token, Web: web.Site(), Fonts: web.Fonts(), Logger: log}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // SSE streams are long-lived; per-write deadlines are set in the handler.
		IdleTimeout:       120 * time.Second,
	}
	srv.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelWarn)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("mlbb-draft listening", "port", port, "data", dataDir, "auth", token != "", "maxUploadMB", maxUploadMB)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen failed", "err", err)
			return 1
		}
	case <-ctx.Done():
		log.Info("shutting down")
		svc.Hub().Close() // unblock long-lived SSE handlers so Shutdown can finish
		shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := srv.Shutdown(shCtx); err != nil {
			log.Warn("graceful shutdown timed out", "err", err)
			_ = srv.Close()
		}
		cancel()
		svc.Close()
	}
	return 0
}

func cmdMigrate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "draft-state.json", "legacy draft-state.json file")
	to := fs.String("to", "./data", "new data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if _, err := importer.Migrate(*from, *to, stdout); err != nil {
		fmt.Fprintln(stderr, "migrate:", err)
		return 1
	}
	// Recompress the migrated images once so the new data directory starts
	// inside the size table.
	assets.EnableKeepOriginalsFromEnv()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, optErr := api.OptimizeDataDir(ctx, *to, false, func(format string, a ...any) {
		fmt.Fprintf(stdout, format+"\n", a...)
	})
	if optErr != nil {
		// A failed optimization must not fail the migration itself.
		fmt.Fprintln(stderr, "migrate: image optimization skipped:", optErr)
		return 0
	}
	fmt.Fprintf(stdout, "images optimized: %d files, %s -> %s (saved %.1f%%, %d pruned)\n",
		res.AfterFiles, humanBytes(res.BeforeBytes), humanBytes(res.AfterBytes), res.SavedPct, res.Removed)
	return 0
}

func cmdImportHeroes(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import-heroes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", envOr("DATA_DIR", "./data"), "data directory whose heroes.json and assets/ are updated")
	source := fs.String("source", "", "official | fandom — hero data source (default: official, or fandom when not configured)")
	sourceFile := fs.String("file", "", "read the roster from this JSON file instead of the network (offline import)")
	noImages := fs.Bool("no-images", false, "import hero metadata only; do not download portraits")
	refreshImages := fs.Bool("refresh-images", false, "with --file: download source portraits again and replace local images")
	prune := fs.Bool("prune", false, "with --file: remove catalog heroes that are not present in the source")
	dryRun := fs.Bool("dry-run", false, "report what would change without writing files or downloading images")
	force := fs.Bool("force", false, "overwrite fields the admin edited by hand (or refetch existing portrait art with --portraits-only)")
	portraitsOnly := fs.Bool("portraits-only", false, "only fetch/repair hero portrait art for the existing catalog")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "import-heroes: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *sourceFile == "" && *source != "" && *source != "official" && *source != "fandom" {
		// Backwards compatibility: a file path or URL is a legacy source.
		*sourceFile = *source
	}
	if *portraitsOnly {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		sum, err := importer.FetchPortraits(ctx, importer.PortraitFetchOptions{
			DataDir: *data, FandomURL: api.HeroSourceConfigFromEnv().FandomBaseURL,
			Force: *force, DryRun: *dryRun, OverwriteEdits: *force,
			Logf: func(format string, a ...any) { fmt.Fprintf(stdout, format+"\n", a...) },
		})
		if err != nil {
			fmt.Fprintln(stderr, "import-heroes:", err)
			return 1
		}
		fmt.Fprintf(stdout, "portraits: %d total, %d fetched, %d skipped, %d missing, %d failed, %d changed\n",
			sum.Total, sum.Fetched, sum.Skipped, sum.Missing, sum.Failed, sum.Changed)
		for _, w := range sum.Warnings {
			fmt.Fprintln(stdout, "warning:", w)
		}
		return 0
	}
	if *sourceFile != "" {
		return importHeroesFile(*sourceFile, *data, !*noImages, *refreshImages, *prune, *dryRun, stdout, stderr)
	}
	kind := herosource.SourceKind(strings.ToLower(strings.TrimSpace(*source)))
	if kind == "" {
		kind = herosource.KindOfficial
		if !api.HeroSourceConfigFromEnv().OfficialConfigured() {
			kind = herosource.KindFandom
		}
	}
	return importHeroesSource(kind, *data, *dryRun, *force, !*noImages, stdout, stderr)
}

// importHeroesSource diffs a live source against the catalog and imports with
// the same edited-field protection as the Sync Heroes modal.
func importHeroesSource(kind herosource.SourceKind, dataDir string, dryRun, force, images bool, stdout, stderr io.Writer) int {
	assets.EnableKeepOriginalsFromEnv()
	st, err := store.Open(dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "import-heroes:", err)
		return 1
	}
	defer st.Close()
	catalog, err := st.LoadHeroes()
	if err != nil {
		fmt.Fprintln(stderr, "import-heroes:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	src := api.SourceFor(api.HeroSourceConfigFromEnv(), kind, nil)
	list, err := src.List(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "import-heroes: %s source: %v\n", kind, err)
		return 1
	}
	diff := herosource.BuildDiff(kind, list, catalog)
	n, u, un, l := diff.Counts()
	fmt.Fprintf(stdout, "%s source: %d heroes — %d new, %d updated, %d unchanged, %d local-only\n", kind, len(list), n, u, un, l)
	for _, row := range diff.New {
		fmt.Fprintf(stdout, "  + %s\n", row.Name)
	}
	for _, row := range diff.Updated {
		var fields []string
		for _, f := range row.Fields {
			mark := ""
			if f.Edited {
				mark = " (edited: kept unless --force)"
			}
			fields = append(fields, f.Field+mark)
		}
		fmt.Fprintf(stdout, "  ~ %s: %s\n", row.Name, strings.Join(fields, ", "))
	}
	if dryRun {
		fmt.Fprintln(stdout, "dry run: nothing written")
		return 0
	}
	if n == 0 && u == 0 {
		fmt.Fprintln(stdout, "hero roster already up to date")
		return 0
	}
	// Metadata may come from either source, but hero images are always
	// resolved from the MLBB Fandom wiki.
	if images {
		for _, w := range api.EnrichDiffWithFandomImages(ctx, api.HeroSourceConfigFromEnv(), &diff) {
			fmt.Fprintln(stdout, "warning:", w)
		}
	}
	pipe := assets.New(st.AssetsDir(), 0).WithKeepOriginals(assets.KeepOriginals())
	resolve := func(url, imgKind string) (string, error) {
		k := assets.KindHeroAvatar
		if imgKind == "portrait" {
			k = assets.KindHeroPortrait
		}
		return pipe.ImportURL(ctx, url, k)
	}
	out, res := herosource.Apply(diff, catalog, herosource.ImportOptions{
		OverwriteEdits: force, FetchImages: images, ResolveImageURL: resolve, DefaultTier: "B",
	})
	if err := st.SaveHeroes(out); err != nil {
		fmt.Fprintln(stderr, "import-heroes:", err)
		return 1
	}
	fmt.Fprintf(stdout, "imported: %d added, %d updated, %d images stored\n", res.Added, res.Updated, res.ImagesStored)
	for _, w := range res.Warnings {
		fmt.Fprintln(stdout, "warning:", w)
	}
	return 0
}

// importHeroesFile is the offline --file path through the legacy importer.
func importHeroesFile(src, dataDir string, images, refresh, prune, dryRun bool, stdout, stderr io.Writer) int {
	maxUploadMB := 5
	if raw := strings.TrimSpace(os.Getenv("MAX_UPLOAD_MB")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			maxUploadMB = v
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sum, err := importer.ImportHeroes(ctx, importer.HeroImportOptions{
		DataDir:       dataDir,
		Source:        src,
		FetchImages:   images,
		RefreshImages: refresh,
		Prune:         prune,
		DryRun:        dryRun,
		MaxImageBytes: int64(maxUploadMB) << 20,
		Logf: func(format string, a ...any) {
			fmt.Fprintf(stdout, format+"\n", a...)
		},
	})
	if err != nil {
		fmt.Fprintln(stderr, "import-heroes:", err)
		return 1
	}
	mode := ""
	if sum.DryRun {
		mode = " (dry run: nothing written)"
	}
	fmt.Fprintf(stdout, "hero roster: %d total, %d added, %d updated, %d unchanged, %d removed; portraits: %d stored, %d failed%s\n",
		sum.Total, sum.Added, sum.Updated, sum.Unchanged, sum.Removed, sum.ImagesStored, sum.ImagesFailed, mode)
	for _, w := range sum.Warnings {
		fmt.Fprintln(stdout, "warning:", w)
	}
	if !sum.Changed && !sum.DryRun {
		fmt.Fprintln(stdout, "hero roster already up to date")
	}
	return 0
}

func cmdOptimize(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("optimize", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", envOr("DATA_DIR", "./data"), "data directory whose assets are recompressed")
	dryRun := fs.Bool("dry-run", false, "print the before/after table without writing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	assets.EnableKeepOriginalsFromEnv()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := api.OptimizeDataDir(ctx, *data, *dryRun, func(format string, a ...any) {
		fmt.Fprintf(stdout, format+"\n", a...)
	})
	if err != nil {
		fmt.Fprintln(stderr, "optimize:", err)
		return 1
	}
	mode := ""
	if *dryRun {
		mode = " (dry run: nothing written)"
	}
	fmt.Fprintf(stdout, "\nencoder: %s%s\n", res.Encoder, mode)
	fmt.Fprintf(stdout, "%-8s %8s %12s\n", "", "files", "size")
	fmt.Fprintf(stdout, "%-8s %8d %12s\n", "before", res.BeforeFiles, humanBytes(res.BeforeBytes))
	fmt.Fprintf(stdout, "%-8s %8d %12s\n", "after", res.AfterFiles, humanBytes(res.AfterBytes))
	fmt.Fprintf(stdout, "saved: %5.1f%% (%s), %d files removed, %d rewritten\n",
		res.SavedPct, humanBytes(res.BeforeBytes-res.AfterBytes), res.Removed, res.Changed)
	return 0
}

// humanBytes formats byte counts for the CLI table.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func cmdBackup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "./data", "data directory to back up")
	out := fs.String("out", "mlbb-draft-backup.zip", "output zip file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := store.Open(*data)
	if err != nil {
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	defer st.Close()
	if err := st.Flush(); err != nil {
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	abs, err := filepath.Abs(*out)
	if err != nil {
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	tmp := abs + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	if err := st.Backup(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintln(stderr, "backup:", err)
		return 1
	}
	fmt.Fprintf(stdout, "backup written to %s\n", abs)
	return 0
}

func cmdRestore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "./data", "data directory to restore into")
	from := fs.String("from", "mlbb-draft-backup.zip", "backup zip file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, err := os.Open(*from)
	if err != nil {
		fmt.Fprintln(stderr, "restore:", err)
		return 1
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		fmt.Fprintln(stderr, "restore:", err)
		return 1
	}
	st, err := store.Open(*data)
	if err != nil {
		fmt.Fprintln(stderr, "restore:", err)
		return 1
	}
	if err := st.Restore(f, info.Size()); err != nil {
		_ = st.Close()
		fmt.Fprintln(stderr, "restore:", err)
		return 1
	}
	if err := st.Close(); err != nil {
		fmt.Fprintln(stderr, "restore:", err)
		return 1
	}
	fmt.Fprintf(stdout, "restored %s into %s\n", *from, *data)
	return 0
}

# MLBB Draft — Control Panel & OBS Overlays

A complete rewrite of the Mobile Legends: Bang Bang tournament draft tool in Go: a live
pick/ban draft engine, an admin control panel, and three OBS-ready browser sources
(broadcast display, loading screen and the profile-driven broadcast frame).

- **One static binary** (`CGO_ENABLED=0`) with the web UI embedded — no Node.js, no
  Python, no database, no npm, no runtime CDN.
- **Server-driven live state** over Server-Sent Events, so the admin panel and every OBS
  overlay stay in sync without polling.
- **Local assets only**: uploads, downloads and migrated images are validated, resized
  and stored content-addressed under `DATA_DIR/assets`.
- **Stdlib-first Go 1.22+** (`net/http` method+path routing, `encoding/json`, `embed`,
  `log/slog`, `context`, `os/signal`); the only dependency is `golang.org/x/image`.

---

## Quick start

Requires Go 1.22 or newer.

```bash
# Build a single static binary into bin/
make build          # or: CGO_ENABLED=0 go build -o bin/mlbb-draft ./cmd/mlbb-draft

# Run the server (state and assets live in ./data by default)
./bin/mlbb-draft serve
# or directly: go run ./cmd/mlbb-draft serve
```

Open:

| URL | What it is |
| --- | --- |
| `http://localhost:3000/` | Admin control panel |
| `http://localhost:3000/display` | 1920×1080 broadcast display overlay (OBS browser source) |
| `http://localhost:3000/loading` | 1920×1080 loading screen overlay (OBS browser source) |
| `http://localhost:3000/frame` | 1920×1080 transparent broadcast frame overlay (OBS browser source) |
| `http://localhost:3000/healthz` | Health check (`ok`) |

On Windows without `make`, use the `go build` / `go run` commands shown above.

### Environment (`serve`)

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORT` | `3000` | HTTP listen port. |
| `DATA_DIR` | `./data` | Directory for `state.json`, `heroes.json`, `spells.json` and `assets/`. Created and seeded on first start. |
| `ADMIN_TOKEN` | *(empty)* | When set, the admin panel, admin API, backup and restore require logging in at `/login` with this token. When empty, the admin side is open — the server logs a warning. |
| `MAX_UPLOAD_MB` | `5` | Upload / image-import size limit in MiB (also caps portraits fetched by `import-heroes`). |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `KEEP_ORIGINALS` | `false` | Keep raw uploads in `assets/originals/`. |
| `MLBB_API_APP_ID`, `MLBB_API_SOURCE_IDS`, `MLBB_API_AUTHORIZATION` | *(empty)* | Official hero feed credentials (see *Hero import / sync*). Without them the Fandom wiki is used. |
| `MLBB_FANDOM_BASE_URL` | `https://mobile-legends.fandom.com` | Override the fallback wiki. |
| `AUTO_IMPORT_HEROES` | `false` | Import new heroes automatically after a check. |

> **Set `ADMIN_TOKEN` whenever the port is reachable by anyone else.** Overlays
> (`/display`, `/loading`, `/frame`) and their read-only data (`/api/state`,
> `/api/heroes`, `/api/spells`, `/api/events`, `/api/frame`, `/api/frame/profiles`,
> `/api/casters`, `/api/media`) stay public so OBS or other machines can display them
> without credentials. For internet exposure put the server behind an HTTPS reverse
> proxy.

---

## What is included

### Draft engine

- **Presets:** *Ranked* (10 alternating bans, 10 snake picks, 1 swap step — 21 steps),
  *Tournament (MPL)* (3 bans each, 6 picks, 2 bans each, 4 picks, swap — 21 steps) and
  *Legacy 20* (the old production order, no swap).
- **Custom ban/pick order** editor (add/remove/move/edit steps, up to any length) —
  editable only while the draft is idle.
- **Timers & rules:** ban, pick, swap, preparation and overtime timers (0 disables a
  timer; each up to 86 400 s). Optional preparation countdown before the first ban/pick.
  Sound alerts, warning threshold (≤ 10 s) and critical threshold (≤ 5 s). On step
  timeout: **auto-advance** off pauses the clock, on either skips the step or picks a
  random unused hero (`skip` / `random`). Overtime grants each side extra time on their
  own steps and shows a `+OT` badge on the overlay.
- **Live control:** Start, Pause, Resume, Skip step, Undo last action, Reset Draft and
  Reset Series (clears both scores, sets Game No to 0 and resets the draft).
- **Quick Ban / Pick:** click a hero to apply it to the live step, or use manual override
  modes (Ban blue/red, Pick blue/red) that do not advance the draft.
- **Swap phase:** after the pick steps, swap any two of the five picks per team, then
  finish the swap phase. Supports undo.
- **Undo** reverts picks, bans, skips, manual actions, swaps and the swap-phase finish.

### Admin control panel (`/`)

- **Draft Control:** live status, timer, phase/step progress, live board of bans/picks
  per team, quick ban/pick grid with role filters, search and sorting.
- **Timer & Rules:** all five timers, auto-advance, sound alerts, warning (≤ 10 s) and
  critical (≤ 5 s) thresholds, and the timeout action (`skip` / `random`).
- **Ban/Pick Order:** presets plus a custom sequence editor.
- **Teams (Blue / Red):** team name, short code, score, logo upload/remove, and five
  players per team (name, role, battle spell, photo upload/remove).
- **Hero Pool:** add/edit/delete heroes with portrait upload or image URL, crop focus
  (X/Y, applied as `object-position` on the overlays), role, secondary role, tier and
  lanes; search, role filter and A–Z / by-ID sorting.
- **Spell Pool:** add/edit/delete battle spells with icon upload/URL, and reorder them.
- **Tournament Info:** tournament name, stage, match, best-of, date and a read-only
  **Game No** field driven by the draft panel (never typed by the operator; see
  *Game number semantics* below).
- **Display Settings:** toggle player names, hero roles, team logos, scores, hex
  background and draft order on the display and loading overlays; copy/open the OBS
  display, loading and frame URLs.
- **Data & Backup:** download a `.zip` backup, restore from a backup, session statistics.

The panel is framework-free: every dynamic value is written with `textContent` or
`createElement` (never HTML strings), and every change is confirmed by the server's
revision counter and the SSE stream.

### OBS overlays

Create three **Browser Sources** at **1920×1080** (no custom CSS needed):

- `http://<server>:3000/display` — broadcast display: team names, codes, logos, scores,
  tournament footer, timer digits and bar, the acting team's action label
  ("BAN", "PICK 1 OF 2"), the animated active-side chevrons, pick/ban slots with the
  next-to-fill highlight, battle spell icons and the optional draft order panel.
- `http://<server>:3000/loading` — loading screen: team headers with logos, `VS`, five
  player cards per side with the cropped hero portrait, battle spell icon, player photo
  and name. Missing images fall back to initials/placeholders, never to remote assets.
- `http://<server>:3000/frame` — broadcast frame: a transparent 1920×1080 canvas whose
  **game window** is fully transparent (alpha 0) so the game capture shows through, with
  the profile's bands, trims, team names/logos, series scores (numeral and/or win pips),
  the `GAME n` plate, minimap frame, casters, season/stage text and sponsor strip drawn
  around it. It renders the active Frame profile (`ucsm-default` by default) from
  `GET /api/frame` and follows the live SSE `frame` revision, so profile, caster and
  test-pattern changes apply without reloading. The plate shows `GAME 1` when Game No is
  0 (after a reset), otherwise `GAME <Game No>`. Text is written with `textContent`
  only, and missing images fall back gracefully.

  The built-in profile uses the same design language as the rest of the package: the
  `/display` palette (gold `#D7B45A` / `#FFE29A` trims, soft blue `#6BB9FF` and red
  `#FF7474` team colours, near-black panels `#0D1019`/`#0B0D15`, warm text `#F2ECDF`),
  the display's Chakra Petch team names and numerals, a hex-patterned header with the
  gold underline, blue/red side columns with score plates, the gold gradient `GAME n`
  plate and the gold-trimmed minimap frame — so the frame, display and loading screen
  look like one broadcast package. Every colour is a `theme` token (`blue`, `red`,
  `gold`, `goldLight`, `base`, `purple`, `silver`, `bg`, `text`, `blueBase`, `redBase`,
  `blueText`, `redText`, `blueGlow`, `redGlow`, `goldGlow`, `blueTint`, `redTint`,
  `blueTintSoft`, `redTintSoft`) that can be recoloured in the profile. A stored
  `ucsm-default` profile that still carries the old palette is upgraded to the new
  bundled layout automatically on start; recoloured or edited profiles are left alone.

The display and loading pages preload and decode every hero avatar and portrait (plus team
logos and spell icons) referenced by the current state before showing them, keep their own
local countdown synced to the server clock, and update in place over SSE. When the admin
swaps sides they slide across and cross-fade in about 500 ms without ever flashing empty.
The frame page preloads/decodes its media and waits for its self-hosted webfonts
(Oxanium, Chakra Petch, Orbitron, Noto Sans Myanmar for Burmese text with a ≥ 1.5
line-height) before its first paint, keeps the last good frame if SSE drops and
re-fetches on reconnect (frame events are not replayed).

JavaScript payloads are kept small (display/loading under 40 KB per page including the
shared script; the frame renderer under 64 KB) and there are no external fonts, scripts
or images.

#### What may appear on air (broadcast-safe vs operator-only)

By construction — the overlay scripts contain no render code for the operator
elements — `/display`, `/loading` and `/frame` only ever show broadcast information.
The frame's calibration test pattern is only drawn while the admin explicitly enables
it and never together with the live frame.

| Broadcast-safe (stays on air) | Operator-only (never on `/display`, `/loading` or `/frame`) |
| --- | --- |
| Timer digits and bar | `PAUSED` text or banner (unless the *Pause indicator* toggle is on) |
| Active-side chevrons (section E) | `TURN x/y`, `STEP x/y` counters |
| Action label for the acting team ("BAN", "PICK 1 OF 2") | `LIVE` / connection badge, `READY` / `WAITING TO START` |
| Prep countdown labelled `DRAFT STARTS IN` | Error messages and toasts |
| Tournament name, stage and game (footer) | Undo / skip / timeout internals |
| Team names, logos, scores | Draft order (optional panel the operator may enable) |
| Bans, picks, player names, battle spells | |

Pausing freezes the timer digits and bar silently and stops the chevron animation at
medium brightness. There is no text — unless the admin turns on **Display Settings →
Show on stream → Pause indicator**, which shows a subtle `PAUSED` mark. Idle and
completed drafts show `--` with no chevrons.

#### Active-side chevrons

The 5-chevron indicator flanks the timer on the acting team's side (blue left pointing
left, red right pointing right; both on the swap turn). Each chevron is an inline-SVG
styled angular arrowhead that fades `0.15 → 1 → 0.15` while sliding ~14 px toward the
team, offset 120 ms apart on a 1.2 s loop. At ≤ 10 s the cycle speeds to 0.8 s (orange),
at ≤ 5 s to 0.5 s (red), matching the timer's warning settings. Only `transform` and
`opacity` animate. The pointing direction lives in one CSS custom property
(`--chev-dir`); the *Chevrons point to centre* toggle mirrors both clusters.

---

## Swap Sides & Next Game

In a best-of series the teams alternate sides every game.

- **Swap Sides** (Draft Control, or on either team page) opens a confirm dialog styled
  like the pick-confirm dialog (Enter confirms, Esc cancels) with two checkboxes, both on
  by default: *Move scores with the teams* and *Move players and photos with the teams*.
  The team name, short code, logo, players (name, role, photo, default spell) and score
  move as one unit. A toast with an **Undo** action stays for 10 seconds.
- Swapping is only allowed while the draft is idle (no bans or picks locked). In any other
  state the API returns `409 {"code":"DRAFT_IN_PROGRESS"}` and the button is disabled with
  the hint *Reset the draft first*.
- **Next Game** asks *Who won?* (Blue / Red / No result) and *Swap sides* (default on).
  Confirming scores the winner, swaps sides if ticked, advances Game No (automatic — there
  is no manual increment switch), updates the match label and resets the draft — all in
  one atomic action. It is disabled and refused once the series is decided.
- **Reset Series** clears both scores, sets Game No to 0 (the frame shows `GAME 1`) and
  resets the draft, keeping teams, players, logos, order and settings.

### Game number semantics (automatic Game No)

Game No is derived from the draft panel and cannot be typed. The server stores
`tournament.gameNo`; the frame and every `{game}` token display
`max(1, gameNo)`.

| Situation | Stored Game No | Shown on frame / `{game}` |
| --- | --- | --- |
| Fresh install / migrated legacy data | `1` | `GAME 1` |
| Reset Draft / Reset Series | `0` | `GAME 1` |
| Next Game, ordinary result | previous plate + 1 (at least 2) | `GAME 2`, `GAME 3`, … |
| Next Game, deciding result (winner reaches wins needed) | unchanged (`max(1, current)`) | the game just played |

- **Best Of bounds:** with a Best Of 5, wins needed is 3 and the plate runs `GAME 1` …
  `GAME 5`. Game No never exceeds the Best Of; lowering Best Of below the stored Game No
  is rejected (`400 INVALID_GAME_NO`).
- **Series decided:** as soon as either team reaches the wins needed (BO5 → 3, BO3 → 2,
  BO7 → 4, BO1 → 1), Next Game is locked. A deciding result keeps the plate on the game
  just played (no phantom next game); any further Next Game returns
  `409 {"code":"SERIES_DECIDED"}`.
- **Last possible game:** on the final game of the series (for example Game 5 at 2–2) a
  *No result* Next Game cannot advance past the Best Of and returns
  `409 {"code":"GAME_LIMIT_REACHED"}`; a Blue/Red win is accepted and decides the series.
- **From reset:** Reset stores Game No `0` so the frame shows `GAME 1`. The next Next Game
  moves the plate to `GAME 2` and stores Game No `2` (the skipped raw `1` is only the
  display clamp).
- **Labels and caster auto-show:** the match label stays in sync with the displayed plate
  (`Game 1`, `Game 2`, …), and the caster auto-show triggers when the displayed game
  advances — not when Reset Draft returns Game No to 0.

`PATCH /api/series` still accepts `{gameNo}` for scripts, bounded to `0..bestOf`; the
admin UI does not expose it.

---

## Hero import / sync from official sources

Hero data (images, names, roles, lanes and extra info) can be pulled from the official
Mobile Legends site instead of uploading everything by hand.

- **Official (primary)**: the JSON API behind `https://www.mobilelegends.com/hero`
  (`api.gms.moontontech.com/api/gms/source/<appId>/<sourceId>`).
- **Fandom (fallback)**: the public MediaWiki API of the Mobile Legends wiki. The list
  page only transcludes a template, so the adapter follows it to the rendered hero table
  and reads name, icon, roles and lane recommendations.
- **Manual**: the existing upload form stays.

### Copying the official credentials

The official appId, sourceId and authorization value rotate, so they are configuration
and never compiled in:

1. Open <https://www.mobilelegends.com/hero> in Chrome and open DevTools → **Network**.
2. Reload the page and filter for `gms/source`.
3. Open that request: the URL ends in `/api/gms/source/<appId>/<sourceId>`, and the
   request headers contain `authorization`, `x-appid` and `x-actid` (actid = sourceId).
4. Copy them into the environment:

   ```bash
   export MLBB_API_APP_ID='<appId>'
   export MLBB_API_SOURCE_IDS='<sourceId>'
   export MLBB_API_AUTHORIZATION='<authorization header value>'
   ```

Without those values the Fandom wiki is used automatically. The list response is parsed
loosely: `hero_id`, `hero.data.name`, `hero.data.smallmap` (protocol-relative URLs are
upgraded to HTTPS), `hero.data.sortid[].data.sort_title` (role) and
`hero.data.roadsort[].data.road_sort_title` (lane) are mapped when present; the empty
`""` placeholders the live API appends to tag arrays are skipped; any large portrait
field (`cover`, `large_map`, `splash`) becomes the portrait variant. Unknown extra fields
are kept in `Hero.Info` and shown read-only on the hero editor.

### Bundled offline artwork (no credentials needed)

The app ships the hero portraits, the battle-spell icons and a set of default
player cutouts (taken from the operator's own art folders) under
`web/site/seed/`. On the first start of a fresh data directory they are imported
into `DATA_DIR/assets` (already optimised: ~3.5 MB total), so every hero, spell
and player shows real art with **no network access and no MLBB credentials**.
The same files stay available read-only under `/seed/…`. Replace any of them
with the hero editor or the team pages whenever you have your own photos.

### Two image variants

Each hero keeps an **avatar** (small square icon: hero grid, ban slots, confirm dialog)
and a **portrait** (large art: pick slots, loading screen). If the source only provides
one image it is used for both. Both honor the admin's `cropX/cropY` (object-position).
A hero imported without a confirmed tier gets tier `B` plus a visible *needs tier* marker.

### Sync Heroes (admin → Hero Pool)

**Sync Heroes** opens a modal: choose *Official* or *Fandom* (the default when the
official credentials are missing — no key needed), press **Check for updates**
(a background job with a progress bar; `POST /api/heroes/sync` returns a job id, polled
with `GET /api/jobs/{id}` or watched through SSE `job` events) and review the diff tabs
**New** (checked by default), **Updated**, **Unchanged** and **Local-only**. *Import
selected* downloads and compresses the images and adds or updates the heroes.
"Import selected" only applies the rows you tick in the current tab: it adds new heroes,
applies changed roles/lanes/images, and rows in *Unchanged* or *Local-only* are never
touched. Hero art itself is already bundled offline (see below), so syncing is only for
new heroes or fresher artwork.

Hand edits are tracked in `Hero.Edited` (`role`, `tier`, `crop`, `img`, …) and are never
overwritten unless *Overwrite my edits* is ticked. On startup and every 24 h the source is
checked in the background (non-blocking, failure-tolerant) and the admin header shows
*N new heroes available*; nothing is imported automatically unless
`AUTO_IMPORT_HEROES=true`.

Command line:

```bash
mlbb-draft import-heroes --source official|fandom [--dry-run] [--force]
mlbb-draft import-heroes --file roster.json      # offline import of a local file
```

### Network hygiene (every download the app makes)

A descriptive `User-Agent`; HTTPS only; at most 3 redirects; a 15 s timeout; up to 3
attempts with exponential backoff; a 10 MB size cap; a content-type sniff; a global
concurrency limit of 4; and SSRF protection that rejects loopback, private, link-local and
other non-global addresses (re-checked on the resolved IP so DNS rebinding cannot reach an
internal host). Images already stored (same URL or same SHA-256) are not downloaded
again. Nothing is ever hotlinked: everything is saved locally, and if the network is down
the app keeps working from the local catalog.

> **Usage rights.** Hero art belongs to its owner (Moonton). It is bundled/downloaded only
> to broadcast this game's tournaments; the operator is responsible for usage rights.

---

## Image compression (`internal/assets`)

Every image that enters the app (upload, URL download or hero sync) goes through one
optimizer with these limits (Catmull-Rom resize, never upscaling, EXIF applied then
stripped, all metadata removed):

| Type | Max size | Target file size |
| --- | --- | --- |
| Hero avatar | 256×256 | ≤ 25 KB |
| Hero portrait | 640 px wide | ≤ 90 KB |
| Team logo | 512 px long side | ≤ 40 KB (alpha kept) |
| Player photo (9:16 cutout) | 540×960 | ≤ 130 KB (alpha kept) |
| Spell icon | 128×128 | ≤ 12 KB |

**Format policy.** Output is WebP when libwebp is available. Lossy WebP starts at quality
80 for opaque images (alpha-capable WebP for logos and cutouts); if the result is above
the target the quality drops in steps of 5 down to a floor of 60, then the dimensions
shrink by 10% and the ladder restarts. Raw uploads are kept in `assets/originals/` only
when `KEEP_ORIGINALS=true` (default false).

**Encoder strategy, and why.** Go's standard library cannot encode lossy WebP. The app
uses (a) the `cwebp` binary from libwebp-tools when it is on `PATH` — the Docker image
installs it in an Alpine runtime — with (b) an automatic pure-Go fallback (`image/jpeg`
for opaque images, a palette-reduced `image/png` for alpha) so it still runs on a bare
machine with no extra tools. The active encoder is reported at startup and in
Admin → Data & Backup.

Storage is content-addressed by the SHA-256 of the **output**, so duplicates are never
stored twice, and files are served with
`Cache-Control: public, max-age=31536000, immutable` plus a strong ETag (the hash is the
file name). HTML, CSS, JS and JSON get gzip (or br if available) and an explicit
`Content-Length` through the standard library.

Recompress everything, rewrite the references and print a before/after table:

```bash
mlbb-draft optimize [--dry-run]
```

The same appears in Admin → Data & Backup as total size, file count and **Optimize now**
(preview or apply).

---

## Docker

```bash
# Build and start in the background
docker compose up -d --build
# or: make docker-up
```

- Multi-stage build: `golang:1.22-alpine` builds a static binary; the runtime image is
  `alpine` with CA certificates, a non-root `app` user and a `HEALTHCHECK` on `/healthz`.
- Data persists in the named volume `mlbb-data` (`/app/data` in the container). To keep
  data in a host directory instead, replace the `volumes:` line in `docker-compose.yml`
  with `- ./data:/app/data`.
- Configure with a `.env` file next to `docker-compose.yml`:

  ```dotenv
  PORT=3000
  ADMIN_TOKEN=change-me-to-a-long-random-token
  MAX_UPLOAD_MB=5
  LOG_LEVEL=info
  ```

- To run a maintenance command inside the running image (stop the server container
  first when it writes to the same data directory):

  ```bash
  # Stop the running server first (e.g. docker compose stop), then:
  docker compose run --rm --no-deps mlbb-draft import-heroes --data /app/data
  ```

  Or use `docker build -t mlbb-draft .` / `make docker` and run the image directly with
  `-v mlbb-data:/app/data -p 3000:3000`.

---

## Command line

```text
mlbb-draft serve          run the HTTP server, SSE stream and timer scheduler
mlbb-draft migrate        import a legacy draft-state.json into a data dir
mlbb-draft import-heroes  refresh the hero roster and portraits in a data dir
mlbb-draft backup         write a data dir to a zip archive
mlbb-draft restore        replace a data dir from a backup zip
```

Run `mlbb-draft <command> -h` for flags. Stop the server before running any command
that writes to its `DATA_DIR` (`import-heroes`, `restore`); the server keeps its own
in-memory copy of state and catalogs.

### `serve`

See [Environment](#environment-serve). Handles `SIGINT`/`SIGTERM` gracefully: closes SSE
streams, shuts down HTTP, flushes pending state writes.

### `migrate` — import the legacy Node app data

```bash
mlbb-draft migrate --from path/to/draft-state.json --to ./data
```

Reads the old JSON state (including base64 `data:image/...` hero, spell, player and logo
images and the legacy spell/hero IDs), stores images under `assets/`, maps the old
sequence and settings, teams, scores, picks/bans and tournament info into the new data
directory, and prints a summary with any unresolved slots. Legacy admin passwords and
sessions are intentionally not migrated — use `ADMIN_TOKEN`.

### `import-heroes` — refresh the hero roster

```bash
# Official feed (or Fandom when the credentials are not set) into ./data
mlbb-draft import-heroes --source official --data ./data
mlbb-draft import-heroes --source fandom --dry-run

# Overwrite fields you edited by hand
mlbb-draft import-heroes --source official --force

# Offline: import a local JSON file without downloading portraits
mlbb-draft import-heroes --file roster.json --data ./data --no-images
```

| Flag | Meaning |
| --- | --- |
| `--data <dir>` | Data directory to update (default `DATA_DIR` or `./data`). Seeded on first use. |
| `--source official\|fandom` | Hero data source (default: official, or fandom when the credentials are missing). |
| `--file <path>` | Read the roster from a local JSON file instead of the network (offline). |
| (bundled) | Hero, spell and player images under `web/site/seed/` are imported automatically on a fresh start. |
| `--force` | Overwrite fields the admin edited by hand. |
| `--no-images` | Import metadata only; never download portraits (empty `img` stays empty — the app never hotlinks). |
| `--refresh-images` | Download source portraits again and replace images that are already stored locally. |
| `--prune` | Remove catalog heroes that are not present in the source. |
| `--dry-run` | Report what would change; writes no files and downloads no images. |

**Accepted source formats**

1. The official GMS response (`data.records[].data.hero.data` with `name`, `smallmap`,
   `sortid`, `roadsort`) — parsed for hero name, portrait URL, role and lanes.
2. A plain array of hero objects, or `{"heroes":[...]}` (the legacy `draft-state.json`
   layout works too):

   ```json
   [
     {
       "name": "Miya",
       "role": "Marksman",
       "role2": "",
       "tier": "B",
       "lanes": ["Gold"],
       "img": "portraits/miya.png",
       "cropX": 55,
       "cropY": 10
     }
   ]
   ```

   `lanes` may be a list or a comma-separated string. Images can be a URL
   (`img`, `imgUrl` or `imageUrl`), a `data:image/...` URI, a local file path (relative
   paths resolve against the source file), or an existing `/assets/...` path.

**Merge rules**

- Existing heroes are matched by name (case-insensitive) and keep their ID and curated
  details. Hand-written lists update the fields they explicitly set; the official API
  only fills gaps (role if missing, lanes if empty) so event-specific roles, tiers and
  crop focus survive re-imports.
- New heroes get the next IDs above the catalog maximum, default tier `C`, crop `50/50`,
  and the role/lanes from the source (falling back to `Fighter` and no lanes).
- Portraits for new heroes, heroes without a local `/assets/` image, or all heroes with
  `--refresh-images` are downloaded once, resized to 512 px and stored content-addressed.
  A failed portrait is reported as a warning and leaves the hero without an image; the
  next run retries it. Re-running the same source is a no-op.
- `--prune` is destructive: double-check the source covers your full roster first
  (`--dry-run` will show what would be removed).

### `backup` / `restore`

```bash
mlbb-draft backup  --data ./data --out mlbb-draft-backup.zip
mlbb-draft restore --data ./data --from mlbb-draft-backup.zip
```

A backup zip contains `state.json`, `heroes.json`, `spells.json` and every referenced
file under `assets/`. The same operations are available in the admin panel under
*Data & Backup* (restore asks for confirmation and replaces all current data).

---

## Data directory layout

```text
DATA_DIR/
├── state.json     live draft, teams, tournament, settings (debounced ~300 ms, atomic writes)
├── heroes.json    hero catalog
├── spells.json    battle spell catalog
├── hero-check.json   last background hero-source check (badge)
└── assets/
    ├── ab/
    │   └── abcdef…64 hex….webp|jpg|png   content-addressed images, /assets/ab/<hash>.<ext>
    └── originals/     raw uploads, only with KEEP_ORIGINALS=true
```

- `state.json` is never rewritten with trailing partial data: writes go to a temp file,
  are fsynced and renamed. Images are immutable and deduplicated by the SHA-256 of the
  optimized output.
- Fresh data directories are seeded from `seed/heroes.json` (133 heroes with roles and
  tiers), `seed/spells.json` (battle spells) and a default idle ranked state.
- Backups, migration and hero imports operate on these plain files, so the data is easy
  to inspect, archive and move between machines.

---

## API overview

All responses are JSON unless noted. Mutations return `{ "ok": true, "revision": N }`
(hero/spell upserts also return the saved object) and are pushed to every client as SSE
events. Errors are `{ "error": "...", "code": "..." }`.

| Method & path | Auth | Purpose |
| --- | --- | --- |
| `GET /healthz` | public | Health check. |
| `GET /api/state`, `GET /api/heroes`, `GET /api/spells` | public | Current state and catalogs. |
| `GET /api/events` | public | SSE stream: `snapshot`, `state`, `heroes`, `spells`, `toast` (with optional `action`), `job`, `heroesAvailable`, `frame` (carries its own `rev`; not replayed). |
| `GET /api/frame`, `GET /api/frame/profiles`, `GET /api/frame/profiles/{id}`, `GET /api/frame/profiles/{id}/export`, `GET /api/frame/working` | public (`working` admin) | Live frame payload (active profile, resolved media, casters, `testPattern`), profile list/detail/export, working copy. |
| `POST \| PUT \| PATCH \| DELETE /api/frame/profiles…`, `POST /api/frame/import`, `PUT /api/frame/working`, `POST /api/frame/publish`, `POST /api/frame/testpattern` | admin | Frame profile CRUD, duplicate/activate, import, working-copy edits/publish and test-pattern toggle. |
| `POST /api/series/score`, `PATCH /api/series`, `POST /api/series/reset` | admin | Direct score adjustment, bounded series settings (`bestOf`, `gameNo` 0..BestOf, `season`), reset scores + Game No to 0. |
| `GET /api/casters`, `GET /api/media` | public | Caster list/show state and Media Library listings (public fields only). |
| `POST \| PATCH \| DELETE /api/casters…`, `POST /api/casters/show\|hide`, `POST \| PATCH \| DELETE /api/media…`, `POST /api/media/zip`, `POST /api/media/folders` | admin | Caster management, on-air show/hide timer, Media Library uploads/folders/rename/delete. |
| `POST /api/login`, `POST /api/logout`, `GET /login` | — | Token login/logout (`ADMIN_TOKEN`); sets/clears the `mlbb_admin` HttpOnly cookie. |
| `POST /api/draft/start\|pause\|resume\|skip\|undo\|reset\|finish-swap` | admin | Draft lifecycle control. |
| `POST /api/draft/lock`, `PATCH /api/draft/picks/{side}/{slot}`, `POST /api/draft/swap` | admin | Lock a ban/pick (`{expectedStep, heroId, slot, playerIndex, spellId}`), change a pick's player/spell, swap two picks `{side,i,j}`. |
| `POST /api/draft/skip-slot`, `POST /api/draft/skip-turn` | admin | Skip the current slot or every remaining slot in the turn. |
| `POST /api/teams/swap-sides`, `POST /api/teams/swap-sides/undo`, `POST /api/teams/next-game` | admin | Swap Blue/Red (`{moveScores, movePlayers}`, idle only, `409 DRAFT_IN_PROGRESS` otherwise), undo the swap, score + swap + auto-advance Game No + reset (`{winner, swap, increment}`; `409 SERIES_DECIDED` / `GAME_LIMIT_REACHED`). |
| `POST /api/heroes/sync`, `POST /api/heroes/check`, `POST /api/heroes/import`, `GET /api/heroes/available`, `GET /api/jobs/{id}` | admin (`available` public) | Background hero sync job, diff check, import selected rows, availability badge, job progress. |
| `GET /api/assets/stats`, `POST /api/assets/optimize[?dryRun=1]` | admin | Stored image count/size/encoder and the recompression run. |
| `PUT /api/sequence`, `POST /api/sequence/preset/{ranked\|tournament\|legacy20}` | admin | Save a custom ban/pick order or load a preset (idle only). |
| `PATCH /api/settings`, `PATCH /api/tournament` | admin | Timers, rules, display toggles, sorting; tournament info (`gameNo` bounded to `0..bestOf`, `400 INVALID_GAME_NO`). |
| `PATCH /api/teams/{blue\|red}` | admin | Team name, code, score. |
| `PUT /api/teams/{side}/players/{0-4}` | admin | Player name, role, spell. |
| `POST\|DELETE /api/teams/{side}/logo`, `POST\|DELETE /api/teams/{side}/players/{i}/photo` | admin | Image upload (multipart field `file`) / removal. |
| `POST /api/heroes`, `PUT\|DELETE /api/heroes/{id}` | admin | Hero CRUD (JSON, multipart `file`, or `imageUrl`). |
| `POST /api/spells`, `PUT\|DELETE /api/spells/{id}`, `PUT /api/spells/order` | admin | Spell CRUD and ordering. |
| `GET /api/backup`, `POST /api/restore` | admin | Download zip / restore zip (multipart field `file`). |

When `ADMIN_TOKEN` is empty, "admin" endpoints need no login. When it is set, both pages
and APIs on the admin side require the session cookie; API calls return `401` and the
admin page redirects to `/login`.

---

## Development

```bash
go test ./...              # full test suite
go test -race ./...        # race detector (needs a C compiler)
go vet ./...
gofmt -l .
```

Or via `make`: `make test`, `make test-race`, `make vet`, `make fmt-check`, `make build`.

```text
cmd/mlbb-draft/      CLI entry point (serve, migrate, import-heroes, optimize, backup, restore)
internal/draft/      pure draft engine, presets, validation, timer state machine, series/game number rules
internal/frame/      frame profile model, validation, tokens and the default UCSM layout
internal/media/      Media Library storage and metadata
internal/store/      atomic JSON persistence and backup zip handling
internal/assets/     image optimizer (WebP via cwebp with a Go fallback), content-addressed storage
internal/herosource/ official + Fandom adapters, diff and edited-field protection
internal/netfetch/   outbound HTTP hygiene (HTTPS, SSRF checks, retries, size cap, 4-way limit)
internal/jobs/       background job registry (hero sync, asset optimization)
internal/api/        HTTP server, auth, handlers, SSE integration, scheduler
internal/sse/        fan-out event hub
internal/importer/   legacy state migration and hero roster/portrait import
seed/                embedded default heroes, spells and state
web/site/            embedded admin panel, display/loading/frame overlays
web/site/static/     shared store/SSE client, admin script and stylesheet
```

Front-end ground rules kept by the tests in `web/web_test.go`:

- no external URLs, CDNs, web fonts or frameworks in any shipped page or asset;
- no `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `eval` or
  `new Function` — dynamic DOM is built with `createElement`, `textContent` and
  attributes only;
- every `$('id')` lookup in `admin.js` must match an `id` present in `index.html`;
- overlay pages stay under a 42 KB JavaScript budget each (inline + referenced scripts;
  the frame renderer has a 68 KB budget), with self-hosted fonts only;
- `/control` is served by the same server and protected by the same admin token as `/`;
  its script also only uses `createElement`/`textContent` and `$('id')` lookups that
  exist in `control.html`;
- `frame.html` keeps the game window transparent (no opaque backdrop) and displays
  `max(1, gameNo)` on the game plate.

---

## Troubleshooting

- **"ADMIN_TOKEN is not set" in the log** — the admin panel and admin API are open to
  anyone who can reach the port. Set `ADMIN_TOKEN` if that is not what you want.
- **Forgot the admin token / token changed** — set a new `ADMIN_TOKEN` and restart; old
  session cookies become invalid and you will be asked to log in again at `/login`.
- **OBS overlay does not update** — confirm the browser source URL points at this server
  and that `/display`, `/loading` or `/frame` loads in a normal browser on the same
  machine; check the connection pill in the admin top bar (it shows `LIVE` when the SSE
  stream is up). The frame overlay re-fetches `/api/frame` on reconnect and keeps the last
  good frame on screen meanwhile.
- **`/frame` shows a dark background instead of the game** — make sure the OBS Browser
  Source uses a transparent background (no custom CSS) and points at `/frame`; in a normal
  browser the area around the frame is simply white/transparent. If a dark grid is shown,
  turn off the frame test pattern in the admin panel.
- **Next Game is disabled or returns 409** — the series is decided (`SERIES_DECIDED`,
  either team has reached the wins needed) or the last possible game was sent with no
  result (`GAME_LIMIT_REACHED`). Use Reset Series to start a new series.
- **Overlay images look shifted** — portraits use `object-position`; adjust the X/Y crop
  sliders in the hero editor. Missing images intentionally show initials rather than
  fetching anything from the internet.
- **`import-heroes` fails to reach the official API** — it needs outbound HTTPS to
  `api.gms.moontontech.com` and the portrait CDN. Use `--source <file>` with an exported
  roster JSON to import offline; use `--no-images` for metadata only.
- **Docker container restarts or data disappears after recreation** — data lives in the
  `mlbb-data` volume (or your bind mount). `docker compose down -v` deletes the volume.
- **Port already in use** — set `PORT` (compose `.env` or environment) to another port.
- **Hero sync says "not configured"** — set `MLBB_API_APP_ID`, `MLBB_API_SOURCE_IDS` and
  `MLBB_API_AUTHORIZATION` (see *Copying the official credentials*), or switch the source
  to Fandom.
- **"Go fallback (JPEG/PNG)" in Data & Backup** — `cwebp` is not on `PATH`. Install
  libwebp-tools (the Docker image includes it) to store WebP instead.
- **`mlbb-draft optimize` warns about oversized files** — extremely noisy art may stay
  above its target even at the smallest dimension; the table still prints real savings.

---

## Manual acceptance checklist — sixth follow-up (`/frame` v3, contrast, cover, lineups, portraits, `/control`)

Run `go vet ./... && go test ./... -count=1` first, then start the server with a test
`DATA_DIR` (copy an existing v2 `data/` folder to exercise the schema migration) and
check each item in a normal browser plus OBS. The Playwright-independent Go tests cover
the contrast math, classifier, lineups, heads API and page invariants; the items below
need eyes on real pixels.

### 1. `/frame` v3 layout and bottom strip
- [ ] Start the server with an existing v2 data dir. Open Admin → Frame. The migration
  notice lists the changes (stage/tournament moved to the bottom strip, `buttons`
  removed from protected zones, `buttons` cover target added, red `hudCover` added and
  casters moved inside, pip plates, `ink:auto` resolved). A `<id>.v2.json` backup exists
  in the data dir. Undo restores the v2 profile.
- [ ] Bottom strip: `{tournament} · {stage}` is white on dark navy, Latin text
  UPPERCASE, ≥30 px (autoFit floor 20 px), 3 px trim line above. Clear the tournament or
  stage token and confirm the separator disappears instead of leaving `·` or double
  spaces. Try a long tournament name (40+ chars) and confirm it shrinks but stays readable.
- [ ] Blue band: only series pips plus the optional short `seriesLabel` (empty by
  default). Pips sit on opaque dark-navy plates; empty pips are a 2 px white/paper
  outline; won pips are filled team colour with a 1.5 px white outline + glow. Place the
  frame over a bright game HUD and confirm pips stay ≥3:1 distinguishable.
- [ ] `hudCover` panel: red-side panel at x 1420–1920 / y 135–225 with a 24 px left
  chamfer and trim outline. Overlay it on a live/paused game HUD: it fully hides the
  default button cluster at x 1432–1912 / y 135–215 with at least 8 px margin and never
  covers a protected zone. Move/resize it over the minimap or top strip and save: the
  request fails with 422 `FRAME_COVERS_HUD` and the editor explains which protected zone
  was hit.
- [ ] Shrink the cover so it no longer covers a target + 8 px. Saving still succeeds
  (HTTP 200 with a `COVER_INCOMPLETE` warning) and the warning appears in the contrast
  card and publish report; it never blocks publishing. `hud-cover` is allowed inside the
  transparent window (the validator only allows minimap border, player heads, toasts and
  the cover there).
- [ ] Casters: the label plate and names sit inside the red cover panel, white, ≥22 px,
  Burmese names use line-height ≥1.5 and autoFit down to 16 px (crossfade/scroll only
  when the line actually overflows). Remove all visible casters: names and label hide but
  the red panel stays on screen. Add 2 long Burmese names and one long Latin name.

### 2. Cover targets and calibration
- [ ] Frame → Cover targets lists the `buttons` target with name, x/y/w/h and window
  percentages. Edit a value: the percentage mirror updates. “Fit cover to targets” grows
  the `hudCover` to the active target + 8 px margin (chamfer preserved).
- [ ] Select the reference phone preset in Calibration. Its matching cover target is
  loaded into the working copy (not saved until you save). Run “Analyze” on a reference
  capture: a `suggestedCoverTargets` entry appears and “Apply suggested cover target”
  copies it into the working copy only; running Analyze never changes the live frame by
  itself.
- [ ] Add a new cover target with “Add cover target”, point the `hudCover` at it and save.

### 3. Contrast engine (pixels, all five trim presets)
Run the frame over **each** trim preset — Ice Cyan, Silver/White, Violet, Emerald, Amber —
and inspect a frame containing a 24-character team name, a Burmese caster name and a long
tournament line:
- [ ] Ice Cyan, Violet, Emerald, Amber: team names are white/paper with dark backing,
  bottom-strip text stays white on navy, game plate stays white on navy, pip plates keep
  their team fill.
- [ ] Silver/White: team names resolve to dark ink (not white on white), efficient
  contrast remains ≥4.5 normal text / ≥3.0 for large or bold text.
- [ ] White casters on the dark-red `hudCover` panel are ≥4.5:1 and stay legible over a
  bright game HUD (solid panel).
- [ ] Frame → Contrast engine badge shows `ALL PASS` after “Fix contrast” and
  `N WARNING(S)` when an element was forced to a colour that fails. “Refresh report”
  reloads `GET /api/frame/contrast-report`. Publishing with failures asks a non-blocking
  “Publish live with N contrast warnings?” confirmation, refreshes the report after
  publish, and warnings never block publishing.
- [ ] Changing the theme re-runs the engine on save; `ink:auto` elements are stored as
  concrete colours afterwards. Editor live badge updates while editing colours.
- [ ] Regression: manually set a team name to low-contrast colours (e.g. white on
  silver), save and confirm the engine flags/resolves it instead of silently accepting
  the bad pair. Render an element over a gradient/pattern/custom PNG and confirm the
  resolved ink is chosen against every stop/midpoint/highlight/16×9 sample.

### 4. Player heads, lineups and `/control`
- [ ] Fresh server start, new game and Reset Draft: heads are hidden (`frame.heads`
  visible false). Admin → Frame → Player heads → live controls toggle Blue/Red/Both; the
  OBS `/frame` source animates Blue sliding in from the left edge and Red from the right
  (450 ms, stagger top→bottom 70 ms, fade 0→1), and hides reverse bottom→top (350 ms,
  stagger 50 ms, ends `visibility:hidden`). The canvas itself is never hidden by any
  admin control.
- [ ] Toggle a side mid-animation: it reverses smoothly from its current position
  (Web Animations API), with no jump or flash.
- [ ] Refresh an OBS browser source while a side is already visible: it appears at its
  final position immediately with no animation (`instant:true`).
- [ ] Hotkeys Alt+1 (Blue), Alt+2 (Red), Alt+H (Both) work in admin and on `/control`.
  Change them in the hotkey inputs, save, reload and confirm the new keys stick
  (localStorage); `/` no longer triggers anything unexpectedly while typing in an input.
- [ ] Auto-hide N seconds: show heads, wait N seconds; they hide via SSE. Auto-show on
  game number change: Next Game shows both sides. “Show player heads by default after
  reset” starts them visible after Reset Draft. Promote a different team code to test.
- [ ] Admin → Player heads → Lineup: switch Blue/Red; row# / drag handle / head /
  player+role / hero avatar+name render; the preview has the “PREVIEW VS IN-GAME”
  reference backdrop with five row guides. When a side is hidden on air its rows are
  ghosted at 50% with a dashed outline and a `HIDDEN ON AIR` chip (admin-only; not in
  `/frame`). The hero badge is always shown in admin preview; turn “Hero badge on air”
  off and confirm the OBS frame renders heads without badges, then on and confirm badges.
- [ ] Lineup modes: Draft order (default) follows pick lock `PlayerIndex`; Player number
  is 1–5; Lane order is EXP/Jungle/Mid/Gold/Roam; Custom drag reorders rows and saves
  `{"mode":"custom","order":[…]}`; By in-game heroes lists only that team's five locked
  picks, disables already-used heroes, and POSTs `heroIds` (the server derives order).
  Try before all 5 picks → 409 `DRAFT_INCOMPLETE`; try a non-picked hero → 409
  `HERO_NOT_PICKED`. Lock a pick and confirm the paired hero follows `PlayerIndex` even
  after Swap Sides (team identity, not side).
- [ ] Next Game / Reset Draft resets lineups to current game; tick “Keep lineup order”
  (admin or `/control`) and confirm the latest order carries forward. “Copy from previous
  game” copies the latest earlier-game lineup for the team into the current game.
- [ ] `/control`: requires admin login when `ADMIN_TOKEN` is set (redirects to `/login`),
  shows large-touch Blue/Red/Both toggles with live state, hotkey config, compact lineup
  with drag/ghost/chip and Apply/Copy previous, and a draft snapshot line. State stays in
  sync with admin and OBS via SSE.

### 5. Quick search reset
- [ ] Type `fre` in Quick Ban/Pick → `Freya` appears. Confirm a pick: after the success
  toast the search box is empty, the × button hides, the list re-renders all heroes
  (role chip and sort preserved by default) and focus is back in the search box. With
  “Reset role chip to ALL after lock” ON the role chip resets to ALL instead.
- [ ] Cancel the confirm dialog: the search text and focused state are preserved.
  Force a server rejection (e.g. another operator locks the same hero / STALE_STEP): the
  text stays. An external step change (SSE from another admin) does not clear the text.
- [ ] × clears the field and refocuses; Esc clears when the field is focused; `/` from
  anywhere outside an open dialog focuses the search. The quick counter updates on every
  keystroke.

### 6. Hero avatars vs portraits and import
- [ ] Quick-pick grid, lock dialog combobox, role chips and head badges use the square
  `avatar`. Pick slots, ban slots, `/display`, `/loading` cards and the confirm dialog's
  large preview use the `portrait` art. Existing migrated heroes show `icon only` chips
  and the Hero Pool “Missing portraits” panel instead of stretched square icons.
- [ ] “Fetch missing portraits” / “Fetch all” / checkbox-select + “Fetch selected” start a
  background job; the progress bar and message advance through `/api/jobs/{id}` and the
  grid refreshes when done. Retry on a missing row and “Upload / edit” open the right UI.
- [ ] Hero editor: avatar preview (square) and portrait/crop preview are separate; crop
  sliders preview the portrait. A manual upload is never overwritten by Fetch all/selected
  unless “Overwrite my edits” is ticked, and never touches edited fields unless the
  overwrite option is set. `portraitKind` shows `art`, `icon-fallback` or `manual`.
- [ ] CLI: `mlbb-draft import-heroes --portraits-only --dry-run` lists what would be
  fetched without writing; `--portraits-only --force` refetches icon-fallback entries and
  leaves manual portraits alone. Check the resulting portrait files are ≤640 px wide WebP
  (≤90 KB, cutout ≤130 KB) and avatars are square icons or 256×256 face crops.

### 7. Manual OBS acceptance
- [ ] Scene with game capture + `/frame` Browser Source (1920×1080, transparent
  background, no custom CSS): cover hides the in-game button cluster over live game,
  minimap and top bar stay visible, heads slide in/out over gameplay, pip plates and
  bottom strip stay readable, no operator-only UI (test pattern, ghost chips, warnings)
  is visible on air.
- [ ] `/display` and `/loading` still update through the same SSE stream; pick/ban art
  fills the slots; loading cards show portraits.

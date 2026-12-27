/*
 * MLBB Draft — admin control panel script.
 *
 * No dependencies, no build step, no CDN. Loaded after /static/store.js and
 * talks to the same-origin JSON API with cookie (or bearer) auth. Live state
 * arrives through DraftKit.Store over /api/events; every DOM change goes
 * through textContent and createElement — never raw HTML strings.
 */
(function () {
  'use strict';

  // ---------------------------------------------------------------------
  // Constants & module state
  // ---------------------------------------------------------------------
  var HERO_ROLES = ['Fighter', 'Mage', 'Marksman', 'Assassin', 'Tank', 'Support'];
  var HERO_TIERS = ['S', 'A', 'B', 'C'];
  var PLAYER_ROLES = ['EXP', 'Jungle', 'Mid', 'Gold', 'Roam', 'Custom'];
  var DEFAULT_ROLES = ['EXP', 'Jungle', 'Mid', 'Gold', 'Roam'];
  var SIDES = ['blue', 'red'];
  var MAX_TIMER = 86400;

  var store = null;
  var dirty = {
    timer: false,
    seq: false,
    tour: false,
    team: { blue: false, red: false }
  };
  var playerRows = { blue: [], red: [] };
  var logoFailed = { blue: '', red: '' };

  var seqDraft = null;
  var quickBusy = false;
  var lockDlg = null;
  var swapSel = { blue: null, red: null };
  var swapBusy = false;
  var spellOrderBusy = false;

  var quickFilter = { search: '', role: '' };
  var poolFilter = { search: '', role: '' };
  var sortPendingValue = null;

  var portraitJob = { id: '', timer: 0, busy: false };
  var portraitSelected = {};
  var lineupUi = { side: 'blue', draft: null, dragFrom: -1, busy: false, mode: 'custom' };
  var headsLive = { visible: { blue: false, red: false }, loaded: false };
  var contrastState = { total: 0, pass: 0, fail: 0, warnings: [], report: [], coverWarnings: [], rev: 0 };
  var HOTKEY_KEY = 'mlbb-draft.hotkeys';

  var dispPending = {};
  var cameraAdmin = { config: null, parsed: null, editingId: '' };
  var casterAdmin = { view: null };

  var heroEditing = null;
  var heroObjectUrl = null;
  var spellEditing = null;
  var spellObjectUrl = null;
  var confirmResolve = null;

  // ---------------------------------------------------------------------
  // Tiny DOM helpers (safe by construction)
  // ---------------------------------------------------------------------
  function $(id) {
    return document.getElementById(id);
  }

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function clear(node) {
    while (node && node.firstChild) node.removeChild(node.firstChild);
  }

  function setText(node, text) {
    if (node && node.textContent !== text) node.textContent = text;
  }

  function setVal(node, value) {
    if (node && node.value !== value) node.value = value;
  }

  function sideTitle(side) {
    return side === 'red' ? 'Red' : 'Blue';
  }

  function sideUpper(side) {
    return side === 'red' ? 'RED' : 'BLUE';
  }

  function toInt(raw, fallback) {
    var s = String(raw === undefined || raw === null ? '' : raw).trim();
    if (s === '') return fallback;
    var n = Number(s);
    if (!isFinite(n)) return fallback;
    return Math.round(n);
  }

  function clampInt(raw, lo, hi, fallback) {
    var n = toInt(raw, fallback);
    return Math.max(lo, Math.min(hi, n));
  }

  // ---- Automatic series / game number helpers (mirror internal/draft) ----
  // Game No is never typed by the operator: Reset stores 0 (the frame shows
  // GAME 1), Next Game advances it and it never passes the Best Of.
  function winsNeededOf(st) {
    var bo = st && st.tournament ? Number(st.tournament.bestOf) : 0;
    if (bo === 1 || bo === 3 || bo === 5 || bo === 7) return Math.floor(bo / 2) + 1;
    return 3;
  }

  function seriesDecided(st) {
    if (!st) return false;
    var wins = winsNeededOf(st);
    var b = Number(st.blue && st.blue.score) || 0;
    var r = Number(st.red && st.red.score) || 0;
    return b >= wins || r >= wins;
  }

  function gameNoOf(st) {
    var n = st && st.tournament ? Number(st.tournament.gameNo) : 1;
    if (!isFinite(n) || n < 0) return 1;
    return Math.floor(n);
  }

  function displayGameNo(st) {
    var n = gameNoOf(st);
    return n < 1 ? 1 : n;
  }

  function atGameLimit(st) {
    var bo = st && st.tournament ? Number(st.tournament.bestOf) : 1;
    return displayGameNo(st) >= (bo > 0 ? bo : 1);
  }

  function sideWord(side) {
    if (side === 'blue') return 'Blue';
    if (side === 'red') return 'Red';
    return 'No result';
  }

  function initialsOf(name, fallback) {
    var parts = String(name || '').trim().split(/\s+/).filter(Boolean);
    if (!parts.length) return fallback || '?';
    var out;
    if (parts.length > 1) out = parts[0].charAt(0) + parts[parts.length - 1].charAt(0);
    else out = parts[0].slice(0, 2);
    return out.toUpperCase();
  }

  function roleClass(role) {
    return 'role-' + String(role || '').toLowerCase().replace(/[^a-z]/g, '');
  }

  function stepLabel(step) {
    if (!step) return '';
    if (step.action === 'swap' || step.side === 'both') return 'SWAP PHASE';
    return sideUpper(step.side) + ' ' + String(step.action || '').toUpperCase();
  }

  function sortOf(st) {
    return st && st.settings && st.settings.heroSortOrder === 'alpha' ? 'alpha' : 'id';
  }

  // fitText shrinks a single-line label from its CSS size down to minPx until
  // it fits its box, then falls back to an ellipsis. Zero-width (hidden)
  // elements are left untouched.
  function fitText(node, minPx) {
    if (!node) return;
    var max = parseFloat(node.getAttribute('data-fit-max'));
    if (!isFinite(max) || max <= 0) {
      max = parseFloat(window.getComputedStyle(node).fontSize) || 16;
      node.setAttribute('data-fit-max', String(max));
    }
    var floor = minPx > 0 ? minPx : 12;
    if (floor > max) floor = max;
    node.style.whiteSpace = 'nowrap';
    node.style.overflow = 'hidden';
    node.style.textOverflow = 'clip';
    var size = max;
    node.style.fontSize = size + 'px';
    if (node.clientWidth > 0) {
      while (size > floor && node.scrollWidth > node.clientWidth) {
        size = Math.max(floor, size - 1);
        node.style.fontSize = size + 'px';
      }
      if (node.scrollWidth > node.clientWidth) node.style.textOverflow = 'ellipsis';
    }
  }

  function turnCountOf(t) {
    return Math.max(1, Number(t && t.count) || 1);
  }

  function countSteps(turns) {
    var out = { bans: 0, picks: 0, swaps: 0, steps: 0, turns: (turns || []).length };
    for (var i = 0; i < (turns || []).length; i++) {
      var t = turns[i] || {};
      var n = turnCountOf(t);
      out.steps += n;
      if (t.action === 'ban') out.bans += n;
      else if (t.action === 'pick') out.picks += n;
      else if (t.action === 'swap') out.swaps++;
    }
    return out;
  }

  // sequenceSummary matches the Phase Progress header:
  // "17 turns · 21 steps · 10 bans · 10 picks · 1 swap".
  function sequenceSummary(turns) {
    var c = countSteps(turns);
    return c.turns + ' turns · ' + c.steps + ' steps · ' + c.bans + ' bans · ' + c.picks + ' picks · ' +
      c.swaps + ' swap' + (c.swaps === 1 ? '' : 's');
  }

  // sequenceCounts derives how many ban/pick slots a side owns from the turns
  // themselves, so custom orders render the exact number of slots.
  function sequenceCounts(turns, side) {
    var out = { ban: 0, pick: 0 };
    for (var i = 0; i < (turns || []).length; i++) {
      var t = turns[i] || {};
      if (t.side !== side) continue;
      var n = turnCountOf(t);
      if (t.action === 'ban') out.ban += n;
      else if (t.action === 'pick') out.pick += n;
    }
    return out;
  }

  function findLock(list, slotNum) {
    list = list || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && Number(list[i].slot) === Number(slotNum)) return list[i];
    }
    return null;
  }

  function locksFor(st, side, action) {
    var d = (st && st.draft) || {};
    var map = action === 'ban' ? d.bans : d.picks;
    return (map && map[side]) || [];
  }

  // openTurnSlots returns the side/action of the active turn and the lowest
  // free slots that are still open in it. The first is the next to fill.
  function openTurnSlots(st) {
    var out = { active: false, side: '', action: '', open: [], next: 0 };
    var d = (st && st.draft) || {};
    var status = d.status || 'idle';
    if (status !== 'running' && status !== 'paused') return out;
    var view = store.stepView();
    var step = view.step;
    var turns = st.sequence || [];
    var prep = view.isPrep;
    if (!step && prep && turns.length) step = { side: turns[0].side, action: turns[0].action };
    if (!step || (step.action !== 'ban' && step.action !== 'pick')) return out;
    if (step.side !== 'blue' && step.side !== 'red') return out;
    var list = locksFor(st, step.side, step.action);
    var taken = {};
    for (var i = 0; i < list.length; i++) if (list[i]) taken[Number(list[i].slot)] = true;
    var total = sequenceCounts(turns, step.side)[step.action];
    var remaining = prep ? (view.slotsInTurn || 1) : ((view.slotsInTurn || turnCountOf(view.turn)) - (view.slotInTurn || 0));
    if (remaining < 1) remaining = 1;
    for (var slot = 1; slot <= total && remaining > 0; slot++) {
      if (taken[slot]) continue;
      out.open.push(slot);
      remaining--;
    }
    out.active = out.open.length > 0;
    out.side = step.side;
    out.action = step.action;
    out.next = out.open.length ? out.open[0] : 0;
    return out;
  }

  function seatLabel(side, action) {
    return sideUpper(side) + ' ' + String(action || '').toUpperCase();
  }

  function playerForLock(team, lock, fallbackIndex) {
    var players = (team && team.players) || [];
    if (lock && !lock.skipped) {
      if (lock.playerIndex >= 0 && lock.playerIndex < players.length) return players[lock.playerIndex] || {};
      return {};
    }
    if (fallbackIndex >= 0 && fallbackIndex < players.length) return players[fallbackIndex] || {};
    return {};
  }

  // ---------------------------------------------------------------------
  // Toasts
  // ---------------------------------------------------------------------
  function toast(message, kind, action) {
    var host = $('toasts');
    if (!host || !message) return;
    while (host.children.length >= 4) host.removeChild(host.firstChild);
    var item = el('div', 'toast-item ' + (kind || 'info'), String(message));
    var life = action && action.ttlMs ? action.ttlMs : 3200;
    if (action && action.label) {
      item.classList.add('has-action');
      var btn = el('button', 'toast-action', String(action.label));
      btn.type = 'button';
      btn.addEventListener('click', function () {
        if (item.parentNode === host) host.removeChild(item);
        if (typeof action.run === 'function') action.run();
      });
      item.appendChild(btn);
      var bar = el('span', 'toast-life');
      bar.style.animationDuration = Math.round(life) + 'ms';
      item.appendChild(bar);
    }
    host.appendChild(item);
    setTimeout(function () {
      item.classList.add('out');
    }, Math.max(600, life - 420));
    setTimeout(function () {
      if (item.parentNode === host) host.removeChild(item);
    }, life);
  }

  function onServerToast(payload) {
    var message = typeof payload === 'string' ? payload : (payload && payload.message);
    var kind = 'info';
    if (/ALREADY USED/i.test(message)) kind = 'warn';
    else if (/DRAFT COMPLETE/i.test(message)) kind = 'ok';
    var action = null;
    var act = payload && payload.action;
    if (act && act.path) {
      // The server offers an Undo for e.g. Swap Sides; the button calls the
      // same admin API path while the toast is still on screen.
      action = {
        label: act.label || 'Undo',
        ttlMs: Number(payload.ttlMs) || 10000,
        run: function () {
          api('POST', act.path, {}).then(function () {
            toast('Undone', 'ok');
          }).catch(fail);
        }
      };
    }
    toast(message, kind, action);
  }

  // ---------------------------------------------------------------------
  // API helper: same-origin fetch, JSON errors, 401 -> /login
  // ---------------------------------------------------------------------
  function api(method, path, body) {
    var init = {
      method: method,
      credentials: 'same-origin',
      headers: { 'Accept': 'application/json' }
    };
    if (body !== undefined && body !== null) {
      if (typeof FormData !== 'undefined' && body instanceof FormData) {
        init.body = body;
      } else {
        init.headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(body);
      }
    }
    return fetch(path, init).then(function (res) {
      if (res.status === 401) {
        var authErr = new Error('Your session has expired. Redirecting to login…');
        authErr.auth = true;
        window.location.href = '/login';
        throw authErr;
      }
      return res.text().then(function (text) {
        var data = null;
        if (text) {
          try {
            data = JSON.parse(text);
          } catch (parseErr) {
            data = null;
          }
        }
        if (!res.ok) {
          var err = new Error((data && (data.error || data.code)) || ('Request failed (' + res.status + ')'));
          err.status = res.status;
          err.code = data && data.code;
          err.details = data && data.details;
          throw err;
        }
        return data || {};
      });
    }, function () {
      throw new Error('Network error — could not reach the server.');
    });
  }

  function fail(err) {
    if (err && err.auth) return;
    toast((err && err.message) || 'Request failed', 'err');
  }

  // draftErrorText maps the engine's typed rejection codes to short, uppercase
  // operator-facing explanations used when the SSE broadcast is unavailable.
  function draftErrorText(err) {
    if (!err) return 'REQUEST FAILED';
    if (err.code === 'NOT_RUNNING') return 'DRAFT IS NOT RUNNING';
    if (err.code === 'NOT_A_PICK_STEP') return 'CURRENT STEP IS NOT A BAN OR PICK';
    if (err.code === 'ALREADY_USED') return 'ALREADY USED!';
    return err.message || 'Request failed';
  }

  function waitRevision(rev, timeoutMs) {
    if (typeof rev !== 'number' || !store) return Promise.resolve();
    var deadline = Date.now() + (timeoutMs || 3000);
    return new Promise(function (resolve) {
      (function check() {
        if ((store.state && store.state.revision >= rev) || Date.now() >= deadline) {
          resolve();
          return;
        }
        setTimeout(check, 40);
      })();
    });
  }

  function busy(btn) {
    return !!(btn && btn.dataset && btn.dataset.busy === '1');
  }

  function setBusy(btn, on) {
    if (!btn) return;
    if (on) btn.dataset.busy = '1';
    else delete btn.dataset.busy;
    refreshButtons();
  }

  function setBtn(node, disabled) {
    if (!node) return;
    node.disabled = !!disabled || busy(node);
  }

  // ---------------------------------------------------------------------
  // Draft labels (kept in sync with the OBS display overlay)
  // ---------------------------------------------------------------------
  function statusBadgeText(status) {
    switch (status) {
      case 'running': return 'RUNNING';
      case 'paused': return 'PAUSED';
      case 'done': return 'DONE';
      default: return 'IDLE';
    }
  }

  function statusLine(st) {
    var d = st.draft || {};
    switch (d.status) {
      case 'running': return store.timeUp() ? 'TIME UP — timer is holding at 00' :
        ((d.timer && d.timer.phase === 'prep') ? 'Preparation countdown' : 'Draft in progress');
      case 'paused': return 'Draft paused — timers are frozen';
      case 'done': return 'Draft complete';
      default: return 'Ready to start';
    }
  }

  function phaseLabelOf(st) {
    var d = st.draft || {};
    var t = d.timer || {};
    if (d.status === 'idle') return 'READY';
    if (d.status === 'done') return 'COMPLETE';
    if (d.status === 'paused') return t.phase === 'overtime' ? 'PAUSED · OVERTIME' : 'PAUSED';
    if (store.timeUp()) return 'TIME UP';
    switch (t.phase) {
      case 'prep': return 'GET READY · PREP';
      case 'ban': return 'BAN PHASE';
      case 'pick': return 'PICK PHASE';
      case 'swap': return 'SWAP PHASE';
      case 'overtime': return 'OVERTIME';
      case 'complete': return 'COMPLETE';
      default: return 'LIVE';
    }
  }

  function turnLabelOf(st) {
    var d = st.draft || {};
    var view = store.stepView();
    var banner = store.turnBanner();
    if (d.status === 'idle') return 'WAITING TO START';
    if (d.status === 'done') return 'DRAFT COMPLETE';
    if (d.status === 'paused') return '— PAUSED —';
    if (view.isPrep) return banner ? 'GET READY — ' + banner : 'GET READY';
    if (view.turn && view.turn.action === 'swap') return 'SWAP PHASE — FINAL ADJUSTMENTS';
    if (d.timer && d.timer.phase === 'overtime') return banner ? 'OVERTIME — ' + banner : 'OVERTIME';
    if (banner) return banner;
    return 'DRAFT COMPLETE';
  }

  // turnStatusText builds "TURN 8 of 15 · RED PICK 1 of 2" for the draft
  // status line. Swap turns read "TURN 17 of 17 · SWAP PHASE".
  function turnStatusText(view, status) {
    if (!view.turn || view.turnIndex < 0) return '';
    var t = view.turn;
    var parts = ['TURN ' + Math.min(view.turnCount, view.turnIndex + 1) + ' of ' + view.turnCount];
    if (t.action === 'swap' || t.side === 'both') {
      parts.push('SWAP PHASE');
    } else {
      var seat = sideUpper(t.side) + ' ' + String(t.action || '').toUpperCase();
      var n = Math.max(1, Number(t.count) || 1);
      if (n > 1) seat += ' ' + ((view.slotInTurn || 0) + 1) + ' of ' + n;
      parts.push(seat);
    }
    var out = parts.join(' · ');
    return status === 'paused' ? 'PAUSED · ' + out : out;
  }

  function stepMetaOf(st) {
    var d = st.draft || {};
    var view = store.stepView();
    var status = d.status || 'idle';
    var total = view.total || 0;
    var turns = view.turnCount || 0;
    if (status === 'idle') return 'WAITING TO START · ' + turns + ' TURNS · ' + total + ' STEPS';
    if (status === 'done') return 'DRAFT COMPLETE · ' + turns + ' TURNS · ' + total + ' STEPS';
    if (view.isPrep) {
      return 'PREP · TURN 1 of ' + turns + ' · STEP 1 / ' + total;
    }
    var line = turnStatusText(view, status);
    if (line) return line;
    var n = Math.min(total, Math.max(0, view.index + 1));
    return (status === 'paused' ? 'PAUSED · ' : '') + 'TURN 0 · STEP ' + n + ' / ' + total;
  }

  function inSwapPhase(st) {
    var d = st && st.draft;
    if (!d) return false;
    if (d.status !== 'running' && d.status !== 'paused') return false;
    var view = store.stepView();
    return !!(view.step && view.step.action === 'swap');
  }

  // ---------------------------------------------------------------------
  // Image helpers
  // ---------------------------------------------------------------------
  // mountThumb fills a compact image box with a cropped hero image or a text
  // fallback. Only same-origin asset URLs (or explicit http(s)/raster data
  // URLs) are accepted by DraftKit.isSafeUrl.
  function mountThumb(box, url, crop, fbText, fbCls) {
    clear(box);
    var hasImg = !!(url && DraftKit.isSafeUrl(url));
    if (hasImg) {
      var img = el('img');
      img.alt = '';
      img.decoding = 'async';
      // Admin grids load lazily; overlays preload and decode everything.
      img.loading = 'lazy';
      img.style.objectPosition = crop || '50% 50%';
      img.src = url;
      var retried = false;
      img.addEventListener('error', function () {
        if (img.parentNode !== box) return;
        if (!retried && /^\/seed\//.test(url)) {
          // Bundled art renamed between builds: ask again once after the
          // catalogue refresh, then fall back to the placeholder.
          retried = true;
          var hero = store.heroByImage ? store.heroByImage(url) : null;
          if (hero) {
            img.src = heroArtSvg(hero.name);
            return;
          }
        }
        clear(box);
        box.appendChild(el('div', fbCls || 'thumb-fb', fbText));
      });
      box.appendChild(img);
    } else {
      box.appendChild(el('div', fbCls || 'thumb-fb', fbText));
    }
  }

  function bindBrokenImage(img, onFail) {
    img.addEventListener('error', function () {
      if (img.getAttribute('src')) onFail();
    });
  }

  // ---------------------------------------------------------------------
  // Header, timer clock, connection pill and section navigation
  // ---------------------------------------------------------------------
  function renderHeader(st) {
    var d = st.draft || {};
    var status = d.status || 'idle';
    var badge = statusBadgeText(status);
    var badgeCls = 'status-badge ' + status;
    var sb = $('sessionBadge');
    var db = $('dcStatusBadge');
    if (sb.textContent !== badge) sb.textContent = badge;
    if (db.textContent !== badge) db.textContent = badge;
    if (sb.className !== badgeCls) sb.className = badgeCls;
    if (db.className !== badgeCls) db.className = badgeCls;
    setText($('dcStatusText'), statusLine(st));
    setText($('dcPhase'), phaseLabelOf(st));
    var turn = turnLabelOf(st);
    setText($('dcTurn'), turn);
    setText($('sessionTurn'), turn);
    setText($('dcStepMeta'), stepMetaOf(st));
    updateClock();
  }

  function updateClock() {
    if (!store || !store.state) return;
    var st = store.state;
    var d = st.draft || {};
    var s = st.settings || {};
    var status = d.status || 'idle';
    var live = store.timerLive();
    var ms = store.remainingMs();
    var secs = Math.max(0, Math.ceil(ms / 1000));
    var idle = status === 'idle' || status === 'done';
    var text = idle ? '—' : DraftKit.clockText(ms);
    var hdr = $('sessionTimer');
    var big = $('dcTimer');
    if (hdr.textContent !== text) hdr.textContent = text;
    if (big.textContent !== text) big.textContent = text;
    var mod = '';
    if (status === 'paused') mod += ' frozen';
    if (live) {
      if (secs <= 5 && s.critAt5 !== false) mod += ' crit';
      else if (secs <= 10 && s.warnAt10 !== false) mod += ' warn';
    }
    var hc = 'hdr-timer' + mod;
    var bc = 'dc-timer' + mod;
    if (hdr.className !== hc) hdr.className = hc;
    if (big.className !== bc) big.className = bc;
    updateLockClock();
  }

  function onConnection(info) {
    var connected = !!(info && info.connected);
    var pill = $('connPill');
    pill.className = 'conn-pill ' + (connected ? 'live' : 'off');
    setText($('connText'), connected ? 'LIVE' : 'RECONNECTING');
  }

  function activateSection(id, updateHash) {
    var sections = document.querySelectorAll('.section[data-section]');
    var items = document.querySelectorAll('.side-item[data-section]');
    var valid = false;
    var i;
    for (i = 0; i < sections.length; i++) {
      if (sections[i].getAttribute('data-section') === id) valid = true;
    }
    if (!valid) id = 'draft';
    for (i = 0; i < sections.length; i++) {
      sections[i].classList.toggle('active', sections[i].getAttribute('data-section') === id);
    }
    for (i = 0; i < items.length; i++) {
      items[i].classList.toggle('active', items[i].getAttribute('data-section') === id);
    }
    if (updateHash) {
      try {
        history.replaceState(null, '', '#' + id);
      } catch (hashErr) {
        /* file: or sandboxed contexts may refuse history updates */
      }
    }
  }

  function sectionFromHash() {
    var raw = String(window.location.hash || '').replace(/^#/, '');
    return raw || 'draft';
  }

  // ---------------------------------------------------------------------
  // Draft Control: phase progress, live board, swap phase, quick picks
  // ---------------------------------------------------------------------
  // Chips in Phase Progress are one per TURN. Progress dots show how many of
  // the turn's slots are already locked.
  function renderPhaseSteps(st) {
    var host = $('phaseSteps');
    clear(host);
    var turns = st.sequence || [];
    var d = st.draft || {};
    var status = d.status || 'idle';
    var view = store.stepView();
    var current = -1;
    if (status === 'running' || status === 'paused') {
      current = view.isPrep ? 0 : view.turnIndex;
    }
    var stepCursor = 0;
    for (var i = 0; i < turns.length; i++) {
      var t = turns[i] || {};
      var n = turnCountOf(t);
      var chip = el('div', 'phase-step turn-chip');
      if (status === 'done' || (current >= 0 && i < current)) chip.classList.add('done');
      if (current >= 0 && i === current && status !== 'done') chip.classList.add('current');
      chip.title = 'Turn ' + (i + 1) + ' · step' + (n === 1 ? ' ' : 's ') +
        (n === 1 ? (stepCursor + 1) : (stepCursor + 1) + '–' + (stepCursor + n));
      chip.appendChild(el('span', 'phase-num', String(i + 1)));
      var side = t.side === 'blue' ? 'blue' : (t.side === 'red' ? 'red' : 'both');
      chip.appendChild(el('span', 'phase-side ' + side, side === 'both' ? 'BOTH' : side.toUpperCase()));
      chip.appendChild(el('span', 'phase-act', String(t.action || '').toUpperCase()));
      if (n > 1) chip.appendChild(el('span', 'phase-count', '×' + n));
      if (t.timerSec !== undefined && t.timerSec !== null) {
        chip.appendChild(el('span', 'phase-timer', t.timerSec + 's'));
      }
      var dots = el('span', 'phase-dots');
      var list = (t.action === 'ban' || t.action === 'pick') ? locksFor(st, t.side, t.action) : [];
      var base = (t.action === 'ban' || t.action === 'pick') ? turnSlotBase(turns, i) : 0;
      for (var k = 0; k < n; k++) {
        var dot = el('span', 'phase-dot');
        var lock = list.length ? findLock(list, base + k + 1) : null;
        var occupied = status === 'done' || (current >= 0 && i < current) ||
          (!!lock && (lock.skipped || !!lock.heroId));
        if (t.action === 'swap') occupied = status === 'done' || (current >= 0 && i < current);
        if (occupied) dot.classList.add('filled');
        if (i === current && status !== 'done' && k === (view.isPrep ? 0 : (view.slotInTurn || 0))) dot.classList.add('now');
        dots.appendChild(dot);
      }
      chip.appendChild(dots);
      host.appendChild(chip);
      stepCursor += n;
    }
    setText($('orderSummary'), sequenceSummary(turns));
  }

  function turnSlotBase(turns, idx) {
    var t = turns[idx] || {};
    var n = 0;
    for (var i = 0; i < idx; i++) {
      var p = turns[i] || {};
      if (p.side === t.side && p.action === t.action) n += turnCountOf(p);
    }
    return n;
  }

  // boardRow renders locks matched by their 1-based Slot. Every open slot of
  // the active turn gets the gold "active" border; the next one to fill also
  // gets "next" and pulses strongest.
  function boardRow(label, kind, slots, team, total, activeSet, nextSlot, side) {
    var rowEl = el('div', 'board-row ' + (kind === 'ban' ? 'bans' : 'picks'));
    rowEl.appendChild(el('div', 'board-lbl', label));
    var grid = el('div', 'board-slots');
    var count = Math.max(total || 0, 0);
    for (var i = 0; i < count; i++) {
      var slotNum = i + 1;
      var slot = findLock(slots, slotNum);
      var hasSlot = !!(slot && (slot.skipped || slot.heroId));
      var hero = hasSlot && !slot.skipped ? store.hero(slot.heroId) : null;
      var cell = el('div', 'board-slot');
      // A locked pick can be re-opened to change its player or battle spell
      // (PATCH /api/draft/picks/{side}/{slot}) until the draft is done.
      if (kind === 'pick' && slot && !slot.skipped && slot.heroId && store && store.state) {
        var stNow = store.state.draft || {};
        if (stNow.status === 'running' || stNow.status === 'paused') {
          cell.classList.add('editable');
          cell.title = 'Click to change this pick’s player or battle spell';
          (function (slotNumber) {
            cell.addEventListener('click', function () {
              openEditPickDialog(side, slotNumber);
            });
          })(slotNum);
        }
      }
      var thumb = el('div', 'board-thumb');
      if (slot && slot.skipped) {
        cell.classList.add('skip');
        thumb.textContent = 'SKIP';
      } else if (slot && slot.heroId) {
        cell.classList.add('filled');
        if (hero) mountThumb(thumb, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'thumb-fb');
        else thumb.textContent = '#' + slot.heroId;
      } else {
        cell.classList.add('empty');
        if (activeSet && activeSet[slotNum]) cell.classList.add('active');
        if (slotNum === nextSlot) cell.classList.add('next');
        thumb.textContent = String(slotNum);
      }
      cell.appendChild(thumb);
      var heroEl = el('div', 'board-hero', '\u00a0');
      if (slot && slot.skipped) heroEl.textContent = 'Skipped';
      else if (slot && slot.heroId) heroEl.textContent = hero ? hero.name : ('Hero #' + slot.heroId);
      fitText(heroEl, 11);
      cell.appendChild(heroEl);
      if (kind === 'pick') {
        var player = playerForLock(team, slot, -1);
        var pname = slot && !slot.skipped ? (player.name || '') : '';
        var pEl = el('div', 'board-player', pname || '\u00a0');
        fitText(pEl, 11);
        cell.appendChild(pEl);
      }
      grid.appendChild(cell);
    }
    rowEl.appendChild(grid);
    return rowEl;
  }

  function boardSide(side, st) {
    var team = st[side] || {};
    var box = el('div', 'board-side ' + side);
    var head = el('div', 'board-head');
    head.appendChild(el('span', 'side-mark ' + side));
    var nameEl = el('div', 'board-name', team.name || (sideTitle(side) + ' Team'));
    fitText(nameEl, 14);
    head.appendChild(nameEl);
    var score = el('div', 'board-score', String(team.score || 0));
    score.title = 'Win score';
    head.appendChild(score);
    box.appendChild(head);
    var d = st.draft || {};
    var counts = sequenceCounts(st.sequence || [], side);
    var open = openTurnSlots(st);
    var bans = (d.bans && d.bans[side]) || [];
    var picks = (d.picks && d.picks[side]) || [];
    var banSet = null;
    var banNext = 0;
    var pickSet = null;
    var pickNext = 0;
    if (open.active && open.side === side) {
      var set = {};
      for (var i = 0; i < open.open.length; i++) set[open.open[i]] = true;
      if (open.action === 'ban') {
        banSet = set;
        banNext = open.next;
      } else if (open.action === 'pick') {
        pickSet = set;
        pickNext = open.next;
      }
    }
    box.appendChild(boardRow('BANS', 'ban', bans, team, counts.ban, banSet, banNext, side));
    box.appendChild(boardRow('PICKS', 'pick', picks, team, counts.pick, pickSet, pickNext, side));
    return box;
  }

  function renderBoard(st) {
    var host = $('draftBoard');
    clear(host);
    host.appendChild(boardSide('blue', st));
    host.appendChild(boardSide('red', st));
  }

  function onSwapClick(side, i) {
    if (swapBusy || !store.state) return;
    var cur = swapSel[side];
    if (cur === null || cur === undefined) {
      swapSel[side] = i;
      renderSwapArea(store.state);
      return;
    }
    if (cur === i) {
      swapSel[side] = null;
      renderSwapArea(store.state);
      return;
    }
    swapBusy = true;
    api('POST', '/api/draft/swap', { side: side, i: cur, j: i }).then(function () {
      swapSel[side] = null;
      toast(sideTitle(side) + ' picks ' + (cur + 1) + ' and ' + (i + 1) + ' swapped', 'ok');
    }).catch(function (err) {
      swapSel[side] = null;
      fail(err);
    }).then(function () {
      swapBusy = false;
      if (store.state) renderSwapArea(store.state);
      refreshButtons();
    });
  }

  function swapCard(side, i, team, st, canSwap) {
    var picks = (st.draft && st.draft.picks && st.draft.picks[side]) || [];
    var slot = findLock(picks, i + 1);
    var hero = slot && !slot.skipped && slot.heroId ? store.hero(slot.heroId) : null;
    var selected = swapSel[side] === i;
    var card = el('button', 'swap-card' + (selected ? ' selected' : ''));
    card.type = 'button';
    card.disabled = !canSwap || !slot || slot.skipped || !slot.heroId;
    card.setAttribute('aria-pressed', selected ? 'true' : 'false');
    var thumb = el('div', 'swap-thumb');
    if (slot && slot.skipped) thumb.textContent = '—';
    else if (slot && slot.heroId) {
      if (hero) mountThumb(thumb, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'thumb-fb');
      else thumb.textContent = '#' + slot.heroId;
    } else thumb.textContent = String(i + 1);
    card.appendChild(thumb);
    var info = el('div', 'swap-info');
    var title = slot && slot.skipped ? 'Skipped slot' : (slot && slot.heroId ? (hero ? hero.name : 'Hero #' + slot.heroId) : 'Empty slot');
    var heroEl = el('div', 'swap-hero', title);
    fitText(heroEl, 12);
    info.appendChild(heroEl);
    // Player shown here comes from the lock record, not the seat index.
    var player = playerForLock(team, slot, -1);
    var pname = slot && !slot.skipped ? (player.name || '') : '';
    info.appendChild(el('div', 'swap-sub', 'Pick ' + (i + 1) + (pname ? ' · ' + pname : '')));
    card.appendChild(info);
    if (selected) card.appendChild(el('span', 'swap-sel-tag', '1st'));
    card.addEventListener('click', function () {
      onSwapClick(side, i);
    });
    return card;
  }

  function renderSwapArea(st) {
    var area = $('swapArea');
    var active = inSwapPhase(st);
    area.hidden = !active;
    if (!active) {
      swapSel.blue = null;
      swapSel.red = null;
      return;
    }
    for (var s = 0; s < SIDES.length; s++) {
      var side = SIDES[s];
      var host = $(side === 'blue' ? 'swapBlue' : 'swapRed');
      clear(host);
      var team = st[side] || {};
      for (var i = 0; i < 5; i++) host.appendChild(swapCard(side, i, team, st, !swapBusy));
    }
    var hint;
    if (swapBusy) hint = 'Applying swap…';
    else if (swapSel.blue !== null || swapSel.red !== null) hint = 'Now click the second pick on the same team to swap them. Click the selected pick again to cancel.';
    else if (st.draft.status === 'paused') hint = 'Draft is paused — you can still rearrange picks. Click two picks on the same team to swap them, then finish the swap phase.';
    else hint = 'Click two picks on the same team to swap their players. Each pick keeps its hero, spell and order slot. Finish the swap phase when done.';
    setText($('swapHint'), hint);
  }

  function filterHeroes(list, filter, sort) {
    var q = String(filter.search || '').toLowerCase();
    var role = filter.role || '';
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var h = list[i];
      if (role && h.role !== role && h.role2 !== role) continue;
      if (q) {
        var hay = [h.name, h.role, h.role2 || '', (h.lanes || []).join(' '), h.tier || ''].join(' ').toLowerCase();
        if (hay.indexOf(q) < 0) continue;
      }
      out.push(h);
    }
    out.sort(function (a, b) {
      if (sort === 'alpha') {
        var c = String(a.name || '').localeCompare(String(b.name || ''), undefined, { sensitivity: 'base' });
        if (c !== 0) return c;
      }
      return (Number(a.id) || 0) - (Number(b.id) || 0);
    });
    return out;
  }

  // ---------------------------------------------------------------------
  // Lock confirmation dialog
  // Clicking a hero only opens this dialog. Nothing is sent until Confirm.
  // The server still owns side/action/slot rules and the turn countdown.
  // ---------------------------------------------------------------------
  function lockTakenPlayers(st, side, excludeSlot) {
    var out = {};
    var list = locksFor(st, side, 'pick');
    for (var i = 0; i < list.length; i++) {
      var l = list[i];
      if (!l || l.skipped) continue;
      if (excludeSlot && Number(l.slot) === Number(excludeSlot)) continue;
      if (l.playerIndex >= 0) out[Number(l.playerIndex)] = true;
    }
    return out;
  }

  function defaultSpellFor(st, side, playerIndex) {
    var team = (st && st[side]) || {};
    var player = team.players && team.players[playerIndex];
    var id = player && player.spell ? String(player.spell) : '';
    if (id && store.spell(id)) return id;
    return '';
  }

  function lockErrorMessage(code) {
    switch (code) {
      case 'NOT_RUNNING': return 'The draft is not running.';
      case 'NOT_A_PICK_STEP': return 'The current step is not a ban or pick.';
      case 'STALE_STEP': return 'The draft moved on — review and confirm again.';
      case 'ALREADY_USED': return 'That hero is already used.';
      case 'SLOT_TAKEN': return 'That order slot is already taken.';
      case 'PLAYER_TAKEN': return 'That player is already assigned to another pick.';
      case 'INVALID_SLOT': return 'That order slot is not valid.';
      case 'UNKNOWN_SPELL': return 'That battle spell no longer exists.';
      case 'UNKNOWN_HERO': return 'That hero no longer exists in the pool.';
      case 'NOT_FOUND': return 'That pick no longer exists.';
      case 'INVALID_INDEX': return 'That player or pick index is not valid.';
      default: return '';
    }
  }

  function lockFilteredHeroes(query) {
    var heroes = store.heroes || [];
    var q = String(query || '').trim().toLowerCase();
    var used = store.usedHeroIds();
    var out = [];
    for (var i = 0; i < heroes.length; i++) {
      var h = heroes[i];
      if (q && String(h.name || '').toLowerCase().indexOf(q) < 0) continue;
      out.push({ hero: h, used: used.has(Number(h.id)) });
    }
    var sort = sortOf(store.state);
    out.sort(function (a, b) {
      var an = a.hero || {};
      var bn = b.hero || {};
      if (sort === 'alpha') {
        var c = String(an.name || '').localeCompare(String(bn.name || ''), undefined, { sensitivity: 'base' });
        if (c !== 0) return c;
      }
      return (Number(an.id) || 0) - (Number(bn.id) || 0);
    });
    return out;
  }

  function lockHighlightedHero() {
    if (!lockDlg) return null;
    var list = lockFilteredHeroes(lockDlg.heroQuery);
    if (!list.length) return null;
    if (lockDlg.highlight >= 0 && lockDlg.highlight < list.length && !list[lockDlg.highlight].used) {
      return list[lockDlg.highlight].hero;
    }
    for (var i = 0; i < list.length; i++) {
      if (!list[i].used) return list[i].hero;
    }
    return null;
  }

  function selectLockHero(hero, closeList) {
    if (!lockDlg || !hero) return;
    lockDlg.heroId = Number(hero.id);
    lockDlg.heroQuery = hero.name || '';
    lockDlg.heroOpen = false;
    lockDlg.highlight = -1;
    lockDlg.serverMsg = '';
    paintLockDialog();
  }

  function openLockDialog(hero) {
    if (!store || !store.state || quickBusy) return;
    var d = store.state.draft || {};
    if (d.status !== 'running') {
      if (!store.connected) toast('DRAFT IS NOT RUNNING', 'warn');
      return;
    }
    var view = store.stepView();
    var step = view.step;
    if (view.isPrep || !step || (step.action !== 'ban' && step.action !== 'pick')) return;
    if (step.side !== 'blue' && step.side !== 'red') return;
    var side = step.side;
    var action = step.action;
    var total = sequenceCounts(store.state.sequence || [], side)[action];
    var locks = locksFor(store.state, side, action);
    var occupied = {};
    for (var i = 0; i < locks.length; i++) if (locks[i]) occupied[Number(locks[i].slot)] = true;
    var slot = 0;
    for (var s = 1; s <= total; s++) {
      if (!occupied[s]) {
        slot = s;
        break;
      }
    }
    if (!slot) {
      toast('No free ' + seatLabel(side, action) + ' slot is left.', 'warn');
      return;
    }
    if (!hero || store.usedHeroIds().has(Number(hero.id))) {
      toast('ALREADY USED!', 'warn');
      return;
    }
    var playerIndex = -1;
    var spellId = '';
    if (action === 'pick') {
      var taken = lockTakenPlayers(store.state, side, slot);
      playerIndex = -1;
      for (var p = 0; p < 5; p++) {
        if (!taken[p]) {
          playerIndex = p;
          break;
        }
      }
      if (playerIndex < 0) playerIndex = 0;
      spellId = defaultSpellFor(store.state, side, playerIndex);
    }
    lockDlg = {
      expectedStep: d.step,
      turnIndex: view.turnIndex,
      side: side,
      action: action,
      heroId: Number(hero.id),
      heroQuery: hero.name || '',
      heroOpen: false,
      highlight: -1,
      slot: slot,
      playerIndex: playerIndex,
      spellId: spellId,
      openedAt: Date.now(),
      busy: false,
      serverMsg: ''
    };
    $('lockError').hidden = true;
    $('lockError').textContent = '';
    $('lockModal').hidden = false;
    $('lockHeroSearch').setAttribute('aria-expanded', 'false');
    paintLockDialog();
    setTimeout(function () {
      if (!lockDlg) return;
      try {
        $('lockConfirmBtn').focus();
      } catch (focusErr) {
        /* ignore */
      }
    }, 0);
  }

  // Re-opens a locked pick to change only its player and battle spell.
  // Hero, slot and order are fixed; the server keeps the same uniqueness rules.
  function openEditPickDialog(side, slot) {
    if (!store || !store.state || quickBusy) return;
    if (side !== 'blue' && side !== 'red') return;
    var d = store.state.draft || {};
    if (d.status !== 'running' && d.status !== 'paused') return;
    var locks = locksFor(store.state, side, 'pick');
    var lock = findLock(locks, slot);
    if (!lock || lock.skipped || !lock.heroId) return;
    var view = store.stepView();
    lockDlg = {
      mode: 'edit',
      expectedStep: d.step,
      turnIndex: view.turnIndex,
      side: side,
      action: 'pick',
      editSlot: Number(slot),
      heroId: Number(lock.heroId),
      heroQuery: '',
      heroOpen: false,
      highlight: -1,
      slot: Number(slot),
      playerIndex: lock.playerIndex >= 0 ? Number(lock.playerIndex) : 0,
      spellId: lock.spellId ? String(lock.spellId) : '',
      openedAt: Date.now(),
      busy: false,
      serverMsg: ''
    };
    $('lockError').hidden = true;
    $('lockError').textContent = '';
    $('lockModal').hidden = false;
    $('lockHeroSearch').setAttribute('aria-expanded', 'false');
    paintLockDialog();
    setTimeout(function () {
      if (!lockDlg) return;
      try {
        $('lockConfirmBtn').focus();
      } catch (focusErr) {
        /* ignore */
      }
    }, 0);
  }

  function closeLockDialog(refocus) {
    var modal = $('lockModal');
    if (modal && !modal.hidden) modal.hidden = true;
    lockDlg = null;
    var list = $('lockHeroList');
    if (list) {
      list.hidden = true;
      clear(list);
    }
    $('lockHeroSearch').setAttribute('aria-expanded', 'false');
    if (refocus) setTimeout(refocusGrid, 0);
  }

  function refocusGrid() {
    var grid = $('quickHeroGrid');
    if (!grid) return;
    var tiles = grid.querySelectorAll('.hero-tile');
    for (var i = 0; i < tiles.length; i++) {
      if (!tiles[i].disabled) {
        try {
          tiles[i].focus();
        } catch (focusErr) {
          /* ignore */
        }
        return;
      }
    }
    try {
      $('quickSearch').focus();
    } catch (focusErr2) {
      /* ignore */
    }
  }

  function lockValidation() {
    if (!lockDlg || !store || !store.state) return { ok: false, msg: 'The draft is not ready.' };
    var st = store.state;
    var d = st.draft || {};
    var isEdit = lockDlg.mode === 'edit';
    if (isEdit) {
      if (d.status !== 'running' && d.status !== 'paused') return { ok: false, msg: 'The draft is not running.' };
      var totalE = sequenceCounts(st.sequence || [], lockDlg.side).pick;
      if (lockDlg.slot < 1 || lockDlg.slot > totalE) return { ok: false, msg: 'That pick slot is not valid.' };
      var cur = findLock(locksFor(st, lockDlg.side, 'pick'), lockDlg.slot);
      if (!cur || cur.skipped || Number(cur.heroId) !== Number(lockDlg.heroId)) {
        return { ok: false, msg: 'That pick no longer exists.' };
      }
    } else {
      if (d.status !== 'running') return { ok: false, msg: 'The draft is not running.' };
      var view = store.stepView();
      if (view.isPrep || !view.step || d.step !== lockDlg.expectedStep ||
        view.step.action !== lockDlg.action || view.step.side !== lockDlg.side) {
        return { ok: false, msg: 'The draft has moved on.' };
      }
      var hero = store.hero(lockDlg.heroId);
      if (!hero) return { ok: false, msg: 'Choose a hero from the list.' };
      if (store.usedHeroIds().has(Number(hero.id))) return { ok: false, msg: 'That hero is already used.' };
      var total = sequenceCounts(st.sequence || [], lockDlg.side)[lockDlg.action];
      if (lockDlg.slot < 1 || lockDlg.slot > total) return { ok: false, msg: 'Choose a valid order slot.' };
      if (findLock(locksFor(st, lockDlg.side, lockDlg.action), lockDlg.slot)) {
        return { ok: false, msg: 'Order ' + lockDlg.slot + ' is already taken.' };
      }
    }
    if (lockDlg.action === 'pick') {
      if (lockDlg.playerIndex < 0 || lockDlg.playerIndex > 4) {
        return { ok: false, msg: 'Choose a player for this pick.' };
      }
      var taken = lockTakenPlayers(st, lockDlg.side, lockDlg.slot);
      if (taken[lockDlg.playerIndex]) return { ok: false, msg: 'That player is already assigned to another pick.' };
      if (lockDlg.spellId && !store.spell(lockDlg.spellId)) {
        return { ok: false, msg: 'Choose a valid battle spell.' };
      }
    }
    return { ok: true, msg: '' };
  }

  function paintLockHeroList() {
    var list = $('lockHeroList');
    clear(list);
    if (!lockDlg) return;
    var open = !!lockDlg.heroOpen;
    list.hidden = !open;
    $('lockHeroSearch').setAttribute('aria-expanded', open ? 'true' : 'false');
    if (!open) return;
    var items = lockFilteredHeroes(lockDlg.heroQuery);
    if (!items.length) {
      list.appendChild(el('div', 'combo-empty', 'No heroes match.'));
      return;
    }
    var renderIdx = 0;
    for (var i = 0; i < items.length; i++) {
      (function (item, idx) {
        var hero = item.hero;
        var btn = el('button', 'combo-item' + (Number(hero.id) === Number(lockDlg.heroId) ? ' selected' : '') +
          (idx === lockDlg.highlight ? ' active' : '') + (item.used ? ' used' : ''));
        btn.type = 'button';
        btn.setAttribute('role', 'option');
        btn.setAttribute('aria-selected', Number(hero.id) === Number(lockDlg.heroId) ? 'true' : 'false');
        btn.disabled = item.used;
        var thumb = el('span', 'combo-thumb');
        mountThumb(thumb, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'tile-fb');
        btn.appendChild(thumb);
        var nameEl = el('span', 'combo-name', hero.name || 'Unnamed');
        btn.appendChild(nameEl);
        var roleLine = (hero.role || '') + (hero.role2 ? ' / ' + hero.role2 : '');
        btn.appendChild(el('span', 'combo-role', item.used ? 'USED' : roleLine));
        btn.addEventListener('mousedown', function (ev) {
          ev.preventDefault();
        });
        btn.addEventListener('click', function () {
          selectLockHero(hero, true);
        });
        list.appendChild(btn);
        renderIdx++;
      })(items[i], i);
    }
    return renderIdx;
  }

  function paintLockDialog() {
    if (!lockDlg || !store || !store.state) return;
    var st = store.state;
    var d = st.draft || {};
    var action = lockDlg.action;
    var side = lockDlg.side;
    var isEdit = lockDlg.mode === 'edit';
    var view = store.stepView();
    var total = sequenceCounts(st.sequence || [], side)[action];
    var locks = locksFor(st, side, action);
    var occupied = {};
    for (var i = 0; i < locks.length; i++) if (locks[i]) occupied[Number(locks[i].slot)] = true;

    // Header: "BLUE · PICK 2 of 2".
    var overlay = $('lockModal');
    var overCls = 'modal-overlay lock-overlay ' + (side === 'red' ? 'side-red' : 'side-blue');
    if (overlay.className !== overCls) overlay.className = overCls;
    var title = isEdit
      ? sideUpper(side) + ' · EDIT PICK ' + lockDlg.slot
      : sideUpper(side) + ' · ' + String(action).toUpperCase();
    if (!isEdit && view.slotsInTurn > 1) {
      title += ' ' + ((view.slotInTurn || 0) + 1) + ' of ' + view.slotsInTurn;
    }
    setText($('lockTitle'), title);

    // Left: hero portrait, name, role tags.
    var hero = store.hero(lockDlg.heroId);
    var portrait = $('lockPortrait');
    clear(portrait);
    var art = hero ? (hero.portrait || hero.avatar || hero.img) : '';
    if (hero && DraftKit.isSafeUrl(art)) {
      var img = el('img');
      img.alt = hero.name || 'Hero';
      img.decoding = 'async';
      img.style.objectPosition = DraftKit.cropPosition(hero);
      img.src = art;
      img.addEventListener('error', function () {
        if (img.parentNode !== portrait) return;
        clear(portrait);
        portrait.appendChild(el('div', 'lock-portrait-fb', initialsOf(hero.name, 'HERO')));
      });
      portrait.appendChild(img);
    } else {
      portrait.appendChild(el('div', 'lock-portrait-fb', hero ? initialsOf(hero.name, 'HERO') : 'HERO'));
    }
    setText($('lockHeroName'), hero ? (hero.name || 'Hero') : 'No hero selected');
    var roles = $('lockRoles');
    clear(roles);
    if (hero) {
      if (hero.role) roles.appendChild(el('span', 'role-tag ' + roleClass(hero.role), hero.role));
      if (hero.role2) roles.appendChild(el('span', 'role-tag ' + roleClass(hero.role2), hero.role2));
    }

    // Hero combobox (hidden while editing an existing pick: the hero is fixed).
    var search = $('lockHeroSearch');
    $('lockHeroField').hidden = isEdit;
    if (isEdit) {
      $('lockHeroList').hidden = true;
      search.setAttribute('aria-expanded', 'false');
    } else {
      if (document.activeElement !== search) setVal(search, lockDlg.heroQuery);
      paintLockHeroList();
    }

    // Player + spell only for picks.
    $('lockPlayerField').hidden = action !== 'pick';
    $('lockSpellField').hidden = action !== 'pick';
    if (action === 'pick') {
      var team = st[side] || {};
      var players = team.players || [];
      var taken = lockTakenPlayers(st, side, lockDlg.slot);
      var sel = $('lockPlayer');
      clear(sel);
      for (var p = 0; p < 5; p++) {
        var pl = players[p] || {};
        var opt = makeSeqOption(String(p), (p + 1) + '. ' + (pl.name || ('Player ' + (p + 1))) +
          (pl.role ? ' — ' + pl.role : ''));
        if (taken[p]) opt.disabled = true;
        sel.appendChild(opt);
      }
      setVal(sel, String(lockDlg.playerIndex));
      var curPlayer = (lockDlg.playerIndex >= 0 && lockDlg.playerIndex < players.length)
        ? (players[lockDlg.playerIndex] || {}) : {};
      var photo = $('lockPlayerPhoto');
      clear(photo);
      if (DraftKit.isSafeUrl(curPlayer.img)) {
        var pimg = el('img');
        pimg.alt = curPlayer.name || 'Player';
        pimg.decoding = 'async';
        pimg.src = curPlayer.img;
        pimg.addEventListener('error', function () {
          if (pimg.parentNode !== photo) return;
          clear(photo);
          photo.appendChild(el('span', 'lock-player-initials', initialsOf(curPlayer.name, 'P')));
        });
        photo.appendChild(pimg);
      } else {
        photo.appendChild(el('span', 'lock-player-initials', initialsOf(curPlayer.name, 'P')));
      }
      setText($('lockPlayerName'), curPlayer.name || ('Player ' + (lockDlg.playerIndex + 1)));
      setText($('lockPlayerRole'), curPlayer.role || '—');

      // Battle spells: None + every spell in Spell Pool order.
      var spellsHost = $('lockSpells');
      clear(spellsHost);
      var noneBtn = el('button', 'lock-spell' + (lockDlg.spellId === '' ? ' selected' : ''));
      noneBtn.type = 'button';
      noneBtn.setAttribute('aria-pressed', lockDlg.spellId === '' ? 'true' : 'false');
      var noneIco = el('span', 'lock-spell-ico none', '∅');
      noneBtn.appendChild(noneIco);
      noneBtn.appendChild(el('span', 'lock-spell-name', 'None'));
      noneBtn.addEventListener('click', function () {
        if (!lockDlg) return;
        lockDlg.spellId = '';
        lockDlg.serverMsg = '';
        paintLockDialog();
      });
      spellsHost.appendChild(noneBtn);
      var spellList = store.spells || [];
      for (var sp = 0; sp < spellList.length; sp++) {
        (function (spell) {
          var id = String(spell.id || '');
          var btn = el('button', 'lock-spell' + (lockDlg.spellId === id ? ' selected' : ''));
          btn.type = 'button';
          btn.setAttribute('aria-pressed', lockDlg.spellId === id ? 'true' : 'false');
          var ico = el('span', 'lock-spell-ico');
          if (DraftKit.isSafeUrl(spell.img)) {
            var simg = el('img');
            simg.alt = spell.name || id;
            simg.decoding = 'async';
            simg.src = spell.img;
            simg.addEventListener('error', function () {
              if (simg.parentNode !== ico) return;
              clear(ico);
              ico.textContent = singleLetter(spell.name || id, '?');
            });
            ico.appendChild(simg);
          } else {
            ico.textContent = singleLetter(spell.name || id, '?');
          }
          btn.appendChild(ico);
          btn.appendChild(el('span', 'lock-spell-name', spell.name || id));
          btn.addEventListener('click', function () {
            if (!lockDlg) return;
            lockDlg.spellId = id;
            lockDlg.serverMsg = '';
            paintLockDialog();
          });
          spellsHost.appendChild(btn);
        })(spellList[sp]);
      }
    }

    // ORDER segmented control 1..N (fixed while editing an existing pick).
    var orderHost = $('lockOrder');
    clear(orderHost);
    orderHost.parentNode.hidden = isEdit;
    if (!isEdit) {
      for (var o = 1; o <= total; o++) {
        (function (slotNum) {
          var btn = el('button', 'lock-order-btn' + (lockDlg.slot === slotNum ? ' selected' : ''));
          btn.type = 'button';
          btn.textContent = String(slotNum);
          btn.setAttribute('aria-pressed', lockDlg.slot === slotNum ? 'true' : 'false');
          btn.setAttribute('aria-label', 'Order ' + slotNum);
          btn.disabled = !!occupied[slotNum];
          btn.addEventListener('click', function () {
            if (!lockDlg) return;
            lockDlg.slot = slotNum;
            lockDlg.serverMsg = '';
            paintLockDialog();
          });
          orderHost.appendChild(btn);
        })(o);
      }
    }

    // Confirm enablement + inline error.
    var check = lockValidation();
    var confirmBtn = $('lockConfirmBtn');
    confirmBtn.disabled = !check.ok || !!lockDlg.busy;
    confirmBtn.textContent = '';
    var confirmLabel = isEdit ? (lockDlg.busy ? 'Saving… ' : 'Save Pick ') : (lockDlg.busy ? 'Locking… ' : 'Confirm ');
    confirmBtn.appendChild(document.createTextNode(confirmLabel));
    var hint = el('span', 'key-hint', 'Enter');
    confirmBtn.appendChild(hint);
    var errBox = $('lockError');
    var msg = lockDlg.serverMsg || (!check.ok ? check.msg : '');
    errBox.hidden = !msg;
    setText(errBox, msg || '');
    updateLockClock();
  }

  function confirmLock() {
    if (!lockDlg || lockDlg.busy) return;
    var check = lockValidation();
    if (!check.ok) {
      lockDlg.serverMsg = '';
      paintLockDialog();
      return;
    }
    var dlg = lockDlg;
    dlg.busy = true;
    dlg.serverMsg = '';
    paintLockDialog();
    var isEdit = dlg.mode === 'edit';
    var payload = isEdit
      ? { playerIndex: dlg.playerIndex, spellId: dlg.spellId || '' }
      : {
        expectedStep: dlg.expectedStep,
        heroId: dlg.heroId,
        slot: dlg.slot,
        playerIndex: dlg.action === 'pick' ? dlg.playerIndex : -1,
        spellId: dlg.action === 'pick' ? (dlg.spellId || '') : ''
      };
    var method = isEdit ? 'PATCH' : 'POST';
    var path = isEdit
      ? '/api/draft/picks/' + encodeURIComponent(dlg.side) + '/' + dlg.slot
      : '/api/draft/lock';
    api(method, path, payload).then(function (res) {
      if (lockDlg === dlg) closeLockDialog(true);
      toast(isEdit ? 'Pick updated' : (dlg.action === 'pick' ? 'Pick locked' : 'Ban locked'), 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store && store.state) render();
        if (!isEdit) resetQuickAfterLock(store && store.state);
        else refocusGrid();
      });
    }, function (err) {
      if (lockDlg !== dlg) {
        if (err && err.code !== 'STALE_STEP') fail(err);
        return;
      }
      dlg.busy = false;
      if (err && err.auth) return;
      if (err && err.code === 'STALE_STEP') {
        // The server's current step is no longer the one this dialog was
        // opened for: the turn ended (timeout, skip or another operator).
        closeLockDialog(true);
        toast("Time's up – step skipped", 'warn');
        return;
      }
      dlg.serverMsg = lockErrorMessage(err && err.code) || (err && err.message) || 'Request failed';
      paintLockDialog();
    });
  }

  function handleLockDialogKey(ev) {
    if (!lockDlg) return false;
    var elapsed = Date.now() - lockDlg.openedAt;
    if (ev.key === 'Escape') {
      ev.preventDefault();
      closeLockDialog(true);
      return true;
    }
    if (ev.key === 'Tab') {
      var modal = $('lockModal');
      var nodes = modal.querySelectorAll('button, input, select, [tabindex]:not([tabindex="-1"])');
      var focusables = [];
      for (var i = 0; i < nodes.length; i++) {
        if (!nodes[i].disabled && !nodes[i].hidden && nodes[i].offsetParent !== null) focusables.push(nodes[i]);
      }
      if (!focusables.length) return true;
      var first = focusables[0];
      var last = focusables[focusables.length - 1];
      var active = document.activeElement;
      if (ev.shiftKey) {
        if (active === first || !modal.contains(active)) {
          ev.preventDefault();
          last.focus();
        }
      } else if (active === last || !modal.contains(active)) {
        ev.preventDefault();
        first.focus();
      }
      return true;
    }
    if (ev.key === 'Enter') {
      ev.preventDefault();
      if (elapsed < 250) return true;
      var target = ev.target;
      if (target === $('lockHeroSearch')) {
        var hero = lockHighlightedHero();
        if (hero) selectLockHero(hero, true);
        try {
          $('lockConfirmBtn').focus();
        } catch (focusErr) {
          /* ignore */
        }
        return true;
      }
      if (target === $('lockCancelBtn')) {
        closeLockDialog(true);
        return true;
      }
      confirmLock();
      return true;
    }
    return false;
  }

  // Called on every server state render: close the dialog if the step, turn or
  // running status changed underneath the operator.
  function syncLockDialog(st) {
    if (!lockDlg || lockDlg.busy || !st) return;
    var d = st.draft || {};
    var view = store.stepView();
    if (lockDlg.mode === 'edit') {
      // Editing a locked pick stays valid across turn changes, but not once
      // the draft is reset/idle/done or that pick disappears.
      if (d.status !== 'running' && d.status !== 'paused') {
        closeLockDialog(true);
        toast('Draft is not running – dialog closed', 'warn');
        return;
      }
      var cur = findLock(locksFor(st, lockDlg.side, 'pick'), lockDlg.editSlot);
      if (!cur || cur.skipped || Number(cur.heroId) !== Number(lockDlg.heroId)) {
        closeLockDialog(true);
        toast('Pick changed – dialog closed', 'warn');
        return;
      }
      paintLockDialog();
      return;
    }
    if (d.status !== 'running') {
      closeLockDialog(true);
      toast(d.status === 'paused' ? 'Draft paused – dialog closed' : 'Draft is not running – dialog closed', 'warn');
      return;
    }
    if (view.isPrep || !view.step || d.step !== lockDlg.expectedStep || view.turnIndex !== lockDlg.turnIndex ||
      view.step.action !== lockDlg.action || view.step.side !== lockDlg.side) {
      closeLockDialog(true);
      toast('Turn changed – dialog closed', 'warn');
      return;
    }
    paintLockDialog();
  }

  function updateLockClock() {
    var box = $('lockClock');
    if (!box) return;
    if (!lockDlg || !store || !store.state) return;
    var ms = store.remainingMs();
    var secs = Math.max(0, Math.ceil(ms / 1000));
    var text = DraftKit.clockText(ms);
    if (box.textContent !== text) box.textContent = text;
    var d = store.state.draft || {};
    var live = store.timerLive();
    var cls = 'lock-clock';
    if (live) {
      if (secs <= 5) cls += ' crit';
      else if (secs <= 10) cls += ' warn';
    }
    if (d.status === 'paused') cls += ' frozen';
    if (box.className !== cls) box.className = cls;
    var liveBox = $('lockLive');
    var lc = 'lock-live' + (live ? '' : ' frozen');
    if (liveBox.className !== lc) liveBox.className = lc;
  }

  function heroTile(hero, used, disabled, allow) {
    var tile = el('button', 'hero-tile');
    tile.type = 'button';
    tile.disabled = !!disabled;
    if (used) tile.classList.add('used');
    var roleLine = (hero.role || '') + (hero.role2 ? ' / ' + hero.role2 : '');
    tile.title = (hero.name || 'Hero') + (roleLine ? ' — ' + roleLine : '');
    var thumb = el('div', 'tile-thumb');
    mountThumb(thumb, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'tile-fb');
    if (hero.tier) thumb.appendChild(el('span', 'tile-tier tier-' + hero.tier, hero.tier + ' TIER'));
    if (used) thumb.appendChild(el('span', 'tile-used', 'USED'));
    tile.appendChild(thumb);
    var body = el('div', 'tile-body');
    body.appendChild(el('div', 'tile-name', hero.name || 'Unnamed'));
    body.appendChild(el('div', 'tile-role', roleLine || 'No role'));
    tile.appendChild(body);
    tile.addEventListener('click', function () {
      if (!allow) return;
      openLockDialog(hero);
    });
    return tile;
  }

  function syncQuickClear() {
    var btn = $('quickSearchClear');
    var inp = $('quickSearch');
    if (btn) btn.hidden = !(inp && inp.value);
  }

  function focusQuickSearch() {
    try {
      $('quickSearch').focus();
    } catch (focusErr) {
      /* ignore */
    }
  }

  function setQuickSearch(value, focus) {
    quickFilter.search = String(value || '');
    setVal($('quickSearch'), quickFilter.search);
    syncQuickClear();
    if (store && store.state) renderQuick(store.state);
    if (focus) focusQuickSearch();
  }

  function resetQuickAfterLock(st) {
    quickFilter.search = '';
    setVal($('quickSearch'), '');
    syncQuickClear();
    var s = (st && st.settings) || {};
    if (s.resetRoleChipAfterLock) {
      quickFilter.role = '';
      var chips = $('quickRoleChips').querySelectorAll('.chip');
      for (var i = 0; i < chips.length; i++) {
        chips[i].classList.toggle('active', chips[i].getAttribute('data-role') === 'all');
      }
    }
    if (st) renderQuick(st);
    focusQuickSearch();
  }

  function renderQuickGrid(st, allow) {
    var grid = $('quickHeroGrid');
    clear(grid);
    if (grid.classList) grid.classList.toggle('locked', !allow);
    var heroes = store.heroes || [];
    var list = filterHeroes(heroes, quickFilter, sortOf(st));
    if (!heroes.length) {
      grid.appendChild(el('div', 'empty-state', 'No heroes in the pool yet. Add heroes on the Hero Pool page first.'));
      setText($('quickCount'), '0 HEROES');
      return;
    }
    var used = store.usedHeroIds();
    for (var i = 0; i < list.length; i++) {
      var hero = list[i];
      var isUsed = used.has(Number(hero.id));
      grid.appendChild(heroTile(hero, isUsed, !allow || isUsed || quickBusy, allow));
    }
    if (!list.length) grid.appendChild(el('div', 'empty-state', 'No heroes match the current search or role filter.'));
    setText($('quickCount'), list.length + ' OF ' + heroes.length + (heroes.length === 1 ? ' HERO' : ' HEROES'));
  }

  function renderQuick(st) {
    var d = st.draft || {};
    var status = d.status || 'idle';
    var view = store.stepView();
    var step = view.step;
    // Only a running draft on a ban/pick step accepts hero clicks. Prep,
    // swap, pause, idle and done all lock the grid.
    var liveStep = status === 'running' && !view.isPrep && !!step && (step.action === 'ban' || step.action === 'pick');
    var allow = liveStep;
    var ctx = $('quickContext');
    var cls = 'context-line';
    var text;
    if (status === 'idle') {
      text = 'IDLE — START THE DRAFT TO BEGIN.';
    } else if (status === 'done') {
      cls += ' done';
      text = 'DONE — DRAFT COMPLETE. UNDO OR RESET TO CONTINUE.';
    } else if (status === 'paused') {
      cls += ' warn';
      text = 'PAUSED — RESUME TO CONTINUE THE CURRENT TURN.';
    } else if (view.isPrep) {
      cls += ' warn';
      text = 'RUNNING — PREP COUNTDOWN. FIRST TURN: ' + stepLabel(step) + '.';
    } else if (step && step.action === 'swap') {
      cls += ' swap';
      text = 'RUNNING — SWAP PHASE. REARRANGE PLAYERS ABOVE, THEN FINISH SWAP.';
    } else if (liveStep) {
      cls += ' live';
      text = 'RUNNING — ' + (turnStatusText(view, status) || stepLabel(step)) +
        '. CLICK A HERO TO REVIEW & CONFIRM THE LOCK.';
    } else {
      text = 'RUNNING — WAITING FOR THE NEXT TURN…';
    }
    if (ctx.className !== cls) ctx.className = cls;
    if (ctx.textContent !== text) ctx.textContent = text;
    renderQuickGrid(st, allow);
  }

  function renderDraft(st) {
    renderPhaseSteps(st);
    renderBoard(st);
    renderSwapArea(st);
    renderQuick(st);
    refreshButtons();
  }

  // ---------------------------------------------------------------------
  // Timer & Rules form
  // ---------------------------------------------------------------------
  function readTimerForm() {
    var fields = [
      ['setBanTimer', 'banTimer', 'Ban timer'],
      ['setPickTimer', 'pickTimer', 'Pick timer'],
      ['setSwapTimer', 'swapTimer', 'Swap timer'],
      ['setPrepTimer', 'prepTimer', 'Preparation timer'],
      ['setOvertimeTimer', 'overtimeTimer', 'Overtime timer']
    ];
    var out = {};
    for (var i = 0; i < fields.length; i++) {
      var node = $(fields[i][0]);
      var raw = String(node.value).trim();
      if (!/^\d+$/.test(raw)) {
        return { error: fields[i][2] + ' must be a whole number of seconds between 0 and ' + MAX_TIMER + '.' };
      }
      var n = parseInt(raw, 10);
      if (!isFinite(n) || n < 0 || n > MAX_TIMER) {
        return { error: fields[i][2] + ' must be between 0 and ' + MAX_TIMER + ' seconds.' };
      }
      out[fields[i][1]] = n;
    }
    var hideRaw = String($('setAutoHideHeadsSec').value).trim();
    if (!/^\d+$/.test(hideRaw)) {
      return { error: 'Auto-hide heads must be a whole number of seconds between 0 and ' + MAX_TIMER + '.' };
    }
    var hideSec = parseInt(hideRaw, 10);
    if (!isFinite(hideSec) || hideSec < 0 || hideSec > MAX_TIMER) {
      return { error: 'Auto-hide heads must be between 0 and ' + MAX_TIMER + ' seconds.' };
    }
    out.autoHideHeadsSec = hideSec;
    out.autoAdvance = $('setAutoAdvance').checked;
    out.soundAlerts = $('setSoundAlerts').checked;
    out.warnAt10 = $('setWarnAt10').checked;
    out.critAt5 = $('setCritAt5').checked;
    out.keepLineupOrder = $('setKeepLineupOrder').checked;
    out.resetRoleChipAfterLock = $('setResetRoleChipAfterLock').checked;
    out.showHeroBadge = $('setShowHeroBadge').checked;
    out.headsDefaultVisible = $('setHeadsDefaultVisible').checked;
    out.autoShowHeadsOnGameChange = $('setAutoShowHeads').checked;
    out.onTimeout = $('setOnTimeout').value === 'random' ? 'random' : 'skip';
    return { value: out };
  }

  function syncTimerForm(st) {
    if (dirty.timer || !st) return;
    var s = st.settings || {};
    setVal($('setBanTimer'), String(s.banTimer != null ? s.banTimer : 0));
    setVal($('setPickTimer'), String(s.pickTimer != null ? s.pickTimer : 0));
    setVal($('setSwapTimer'), String(s.swapTimer != null ? s.swapTimer : 0));
    setVal($('setPrepTimer'), String(s.prepTimer != null ? s.prepTimer : 0));
    setVal($('setOvertimeTimer'), String(s.overtimeTimer != null ? s.overtimeTimer : 0));
    $('setAutoAdvance').checked = s.autoAdvance !== false;
    $('setSoundAlerts').checked = s.soundAlerts !== false;
    $('setWarnAt10').checked = s.warnAt10 !== false;
    $('setCritAt5').checked = s.critAt5 !== false;
    $('setKeepLineupOrder').checked = !!s.keepLineupOrder;
    $('setResetRoleChipAfterLock').checked = !!s.resetRoleChipAfterLock;
    $('setShowHeroBadge').checked = !!s.showHeroBadge;
    $('setHeadsDefaultVisible').checked = !!s.headsDefaultVisible;
    $('setAutoShowHeads').checked = !!s.autoShowHeadsOnGameChange;
    setVal($('setAutoHideHeadsSec'), String(s.autoHideHeadsSec != null ? s.autoHideHeadsSec : 0));
    if ($('lineupKeepOrder')) $('lineupKeepOrder').checked = !!s.keepLineupOrder;
    if ($('lineupHeroBadge')) $('lineupHeroBadge').checked = !!s.showHeroBadge;
    var t = s.onTimeout === 'random' ? 'random' : 'skip';
    if ($('setOnTimeout').value !== t) $('setOnTimeout').value = t;
  }

  function markTimerDirty() {
    if (dirty.timer) return;
    dirty.timer = true;
    refreshButtons();
  }

  function saveSettings() {
    var btn = $('btnSaveSettings');
    if (busy(btn)) return;
    var res = readTimerForm();
    if (res.error) {
      toast(res.error, 'err');
      return;
    }
    setBusy(btn, true);
    api('PATCH', '/api/settings', res.value).then(function (resp) {
      dirty.timer = false;
      toast('Timer & rules saved', 'ok');
      return waitRevision(resp && resp.revision).then(function () {
        if (store.state) render();
      });
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  // ---------------------------------------------------------------------
  // Ban/Pick Order editor
  // ---------------------------------------------------------------------
  function seqLockedNow() {
    var st = store && store.state;
    return !st || !st.draft || st.draft.status !== 'idle';
  }

  function normTimer(v) {
    if (v === undefined || v === null || String(v).trim() === '') return '';
    return String(v).trim();
  }

  function loadSeqFromState() {
    var turns = (store.state && store.state.sequence) || [];
    seqDraft = [];
    for (var i = 0; i < turns.length; i++) {
      var t = turns[i] || {};
      var item = {
        side: t.side === 'red' ? 'red' : (t.side === 'both' ? 'both' : 'blue'),
        action: t.action === 'pick' ? 'pick' : (t.action === 'swap' ? 'swap' : 'ban'),
        count: turnCountOf(t)
      };
      if (t.timerSec !== undefined && t.timerSec !== null) item.timerSec = Number(t.timerSec);
      seqDraft.push(item);
    }
  }

  function seqEqual(a, b) {
    if (!a || !b || a.length !== b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (a[i].side !== b[i].side || a[i].action !== b[i].action) return false;
      if (turnCountOf(a[i]) !== turnCountOf(b[i])) return false;
      if (normTimer(a[i].timerSec) !== normTimer(b[i].timerSec)) return false;
    }
    return true;
  }

  function markSeqDirty() {
    dirty.seq = true;
    refreshButtons();
  }

  function updateSeqCount() {
    setText($('seqCountText'), sequenceSummary(seqDraft || []));
  }

  // turnsError mirrors the engine's sequence validation so the operator gets
  // an immediate, specific reason before the request is sent.
  function turnsError(turns) {
    if (!turns || !turns.length) return 'Add at least one turn before saving the order.';
    var picks = { blue: 0, red: 0 };
    var swapAt = -1;
    var prevKey = '';
    for (var i = 0; i < turns.length; i++) {
      var t = turns[i] || {};
      if (t.action === 'swap') {
        if (swapAt >= 0) return 'Only one swap turn is allowed.';
        if (i !== turns.length - 1) return 'A swap turn must be the very last turn.';
        if (t.side !== 'both') return 'A swap turn applies to both sides.';
        if (Number(t.count) !== 1) return 'A swap turn cannot have a count above 1.';
        swapAt = i;
        prevKey = '';
      } else {
        if (t.side !== 'blue' && t.side !== 'red') return 'Turn ' + (i + 1) + ' needs a side.';
        if (t.action !== 'ban' && t.action !== 'pick') return 'Turn ' + (i + 1) + ' needs an action.';
        var rawC = String(t.count === undefined || t.count === null ? '' : t.count).trim();
        if (!/^\d+$/.test(rawC)) return 'Turn ' + (i + 1) + ' count must be a whole number from 1 to 5.';
        var c = parseInt(rawC, 10);
        if (c < 1 || c > 5) return 'Turn ' + (i + 1) + ' count must be between 1 and 5.';
        var key = t.side + '|' + t.action;
        if (key === prevKey) {
          return 'Turn ' + i + ' and turn ' + (i + 1) +
            ' are the same side and action. Merge them into one turn with a higher count.';
        }
        prevKey = key;
        if (t.action === 'pick') picks[t.side] += c;
      }
      var rawT = normTimer(t.timerSec);
      if (rawT !== '') {
        if (!/^\d+$/.test(rawT)) return 'Turn ' + (i + 1) + ' timer override must be a whole number of seconds.';
        var ts = parseInt(rawT, 10);
        if (ts < 0 || ts > MAX_TIMER) {
          return 'Turn ' + (i + 1) + ' timer override must be between 0 and ' + MAX_TIMER + ' seconds.';
        }
      }
    }
    if (picks.blue > 5 || picks.red > 5) return 'Each side can have at most 5 pick slots.';
    return '';
  }

  function turnsPayload(turns) {
    var out = [];
    for (var i = 0; i < turns.length; i++) {
      var t = turns[i] || {};
      var item = {
        side: t.action === 'swap' ? 'both' : t.side,
        action: t.action,
        count: t.action === 'swap' ? 1 : parseInt(String(t.count), 10)
      };
      var rawT = normTimer(t.timerSec);
      if (rawT !== '') item.timerSec = parseInt(rawT, 10);
      out.push(item);
    }
    return out;
  }

  function renderOrder(st) {
    var locked = seqLockedNow();
    if (!seqDraft) loadSeqFromState();
    if (locked && dirty.seq) {
      dirty.seq = false;
      loadSeqFromState();
    }
    if (!dirty.seq && !seqEqual(seqDraft, st.sequence || [])) loadSeqFromState();
    renderSeqEditor(st);
    updateSeqCount();
  }

  function makeSeqOption(value, label) {
    var o = el('option', '', label);
    o.value = value;
    return o;
  }

  function seqRow(i, locked, isCurrent) {
    var turn = seqDraft[i];
    var isSwap = turn.action === 'swap';
    var row = el('div', 'seq-row turn-row' + (isCurrent ? ' is-current' : '') + (isSwap ? ' is-swap' : ''));
    row.appendChild(el('div', 'seq-num', String(i + 1)));

    // Side.
    var sideSel = el('select', 'inp seq-side side-' + (isSwap ? 'both' : (turn.side || 'blue')));
    sideSel.setAttribute('aria-label', 'Turn ' + (i + 1) + ' side');
    if (isSwap) {
      sideSel.appendChild(makeSeqOption('both', 'Both sides'));
      sideSel.value = 'both';
      sideSel.disabled = true;
    } else {
      sideSel.appendChild(makeSeqOption('blue', 'Blue side'));
      sideSel.appendChild(makeSeqOption('red', 'Red side'));
      sideSel.value = turn.side === 'red' ? 'red' : 'blue';
      sideSel.disabled = locked;
      sideSel.addEventListener('change', function () {
        seqDraft[i].side = sideSel.value === 'red' ? 'red' : 'blue';
        markSeqDirty();
        renderSeqEditor(store.state);
        updateSeqCount();
      });
    }

    // Action. Swap rows are created only with "+ Swap Phase" and stay swap.
    var actSel = el('select', 'inp seq-act');
    actSel.setAttribute('aria-label', 'Turn ' + (i + 1) + ' action');
    actSel.appendChild(makeSeqOption('ban', 'Ban'));
    actSel.appendChild(makeSeqOption('pick', 'Pick'));
    if (isSwap) actSel.appendChild(makeSeqOption('swap', 'Swap phase'));
    actSel.value = turn.action;
    actSel.disabled = locked || isSwap;
    actSel.addEventListener('change', function () {
      var v = actSel.value === 'pick' ? 'pick' : 'ban';
      seqDraft[i].action = v;
      markSeqDirty();
      renderSeqEditor(store.state);
      updateSeqCount();
    });

    // Count (1-5, always 1 for swap).
    var countInp = el('input', 'inp seq-count');
    countInp.type = 'number';
    countInp.min = '1';
    countInp.max = '5';
    countInp.step = '1';
    countInp.inputMode = 'numeric';
    countInp.value = isSwap ? '1' : String(turnCountOf(turn));
    countInp.disabled = locked || isSwap;
    countInp.setAttribute('aria-label', 'Turn ' + (i + 1) + ' slot count');
    countInp.title = isSwap ? 'A swap turn is always one slot' : 'Slots in this turn (1–5), sharing one timer';
    countInp.addEventListener('input', function () {
      seqDraft[i].count = countInp.value;
      markSeqDirty();
      updateSeqCount();
    });

    // Optional timer override for this turn only.
    var timerInp = el('input', 'inp seq-timer');
    timerInp.type = 'number';
    timerInp.min = '0';
    timerInp.max = String(MAX_TIMER);
    timerInp.step = '1';
    timerInp.inputMode = 'numeric';
    timerInp.placeholder = 'Default';
    timerInp.value = normTimer(turn.timerSec);
    timerInp.disabled = locked;
    timerInp.setAttribute('aria-label', 'Turn ' + (i + 1) + ' timer override in seconds');
    timerInp.title = 'Optional timer override for this turn only (blank uses the action timer)';
    timerInp.addEventListener('input', function () {
      seqDraft[i].timerSec = timerInp.value;
      markSeqDirty();
    });

    var tools = el('div', 'seq-tools');
    var up = el('button', 'seq-btn', '↑');
    up.type = 'button';
    up.title = 'Move turn up';
    up.setAttribute('aria-label', 'Move turn ' + (i + 1) + ' up');
    up.disabled = locked || i === 0 || isSwap;
    up.addEventListener('click', function () {
      if (i === 0 || isSwap) return;
      var tmp = seqDraft[i - 1];
      seqDraft[i - 1] = seqDraft[i];
      seqDraft[i] = tmp;
      markSeqDirty();
      renderSeqEditor(store.state);
      updateSeqCount();
    });

    var down = el('button', 'seq-btn', '↓');
    down.type = 'button';
    down.title = 'Move turn down';
    down.setAttribute('aria-label', 'Move turn ' + (i + 1) + ' down');
    var nextIsSwap = i + 1 < seqDraft.length && seqDraft[i + 1].action === 'swap';
    down.disabled = locked || isSwap || i === seqDraft.length - 1 || nextIsSwap;
    down.addEventListener('click', function () {
      if (i >= seqDraft.length - 1 || nextIsSwap || isSwap) return;
      var tmp = seqDraft[i + 1];
      seqDraft[i + 1] = seqDraft[i];
      seqDraft[i] = tmp;
      markSeqDirty();
      renderSeqEditor(store.state);
      updateSeqCount();
    });

    var remove = el('button', 'seq-btn', '✕');
    remove.type = 'button';
    remove.title = 'Remove turn';
    remove.setAttribute('aria-label', 'Remove turn ' + (i + 1));
    remove.disabled = locked;
    remove.addEventListener('click', function () {
      seqDraft.splice(i, 1);
      markSeqDirty();
      renderSeqEditor(store.state);
      updateSeqCount();
    });

    tools.appendChild(up);
    tools.appendChild(down);
    tools.appendChild(remove);

    row.appendChild(sideSel);
    row.appendChild(actSel);
    row.appendChild(countInp);
    row.appendChild(timerInp);
    row.appendChild(tools);
    return row;
  }

  function renderSeqEditor(st) {
    var host = $('seqEditor');
    var locked = seqLockedNow();
    var current = -1;
    var d = st && st.draft;
    if (d && (d.status === 'running' || d.status === 'paused')) {
      var view = store.stepView();
      current = view.isPrep ? 0 : view.turnIndex;
    }
    var sig = (locked ? 'L' : 'U') + '|' + current + '|' + JSON.stringify(seqDraft || []);
    if (host.getAttribute('data-sig') === sig) return;
    host.setAttribute('data-sig', sig);
    clear(host);
    if (!seqDraft || !seqDraft.length) {
      host.appendChild(el('div', 'seq-empty', 'No turns yet. Use the buttons below to add bans, picks or a swap phase.'));
      return;
    }
    for (var i = 0; i < seqDraft.length; i++) host.appendChild(seqRow(i, locked, current === i));
  }

  function addSeqStep(spec) {
    if (seqLockedNow()) return;
    if (!seqDraft) loadSeqFromState();
    var parts = String(spec || '').split('-');
    var hasSwap = false;
    for (var i = 0; i < seqDraft.length; i++) if (seqDraft[i].action === 'swap') hasSwap = true;
    if (parts[0] === 'swap') {
      if (hasSwap) {
        toast('Only one swap turn is allowed, and it is always last.', 'warn');
        return;
      }
      seqDraft.push({ side: 'both', action: 'swap', count: 1 });
    } else if ((parts[0] === 'blue' || parts[0] === 'red') && (parts[1] === 'ban' || parts[1] === 'pick')) {
      // Insert before a trailing swap turn.
      var at = seqDraft.length;
      if (at > 0 && seqDraft[at - 1].action === 'swap') at--;
      var prev = at > 0 ? seqDraft[at - 1] : null;
      if (prev && prev.action === parts[1] && prev.side === parts[0]) {
        // Adjacent identical turns are invalid: extend the existing turn.
        var c = turnCountOf(prev);
        if (c >= 5) {
          toast('A turn can hold at most 5 slots.', 'warn');
          return;
        }
        prev.count = c + 1;
      } else {
        if (seqDraft.length >= 200) {
          toast('That sequence is too long.', 'warn');
          return;
        }
        seqDraft.splice(at, 0, { side: parts[0], action: parts[1], count: 1 });
      }
    } else return;
    markSeqDirty();
    renderSeqEditor(store.state);
    updateSeqCount();
    var rows = $('seqEditor').querySelectorAll('.seq-row');
    if (rows.length) rows[Math.min(rows.length - 1, seqDraft.length - 1)].scrollIntoView({ block: 'nearest' });
  }

  function applyPreset(name, btn) {
    if (seqLockedNow() || busy(btn)) return;
    var run = function () {
      if (busy(btn)) return;
      setBusy(btn, true);
      api('POST', '/api/sequence/preset/' + encodeURIComponent(name), {}).then(function (res) {
        dirty.seq = false;
        toast('Sequence preset applied', 'ok');
        return waitRevision(res && res.revision).then(function () {
          if (store.state) render();
        });
      }).catch(fail).then(function () {
        setBusy(btn, false);
      });
    };
    if (dirty.seq) {
      askConfirm({
        title: 'Apply Preset',
        message: 'Replace your unsaved custom order with this preset? Unsaved turns will be lost.',
        okText: 'Apply Preset'
      }).then(function (ok) {
        if (ok) run();
      });
    } else {
      run();
    }
  }

  function saveOrder() {
    var btn = $('btnSaveOrder');
    if (busy(btn) || seqLockedNow()) return;
    var err = turnsError(seqDraft || []);
    if (err) {
      toast(err, 'err');
      return;
    }
    var turns = turnsPayload(seqDraft || []);
    setBusy(btn, true);
    api('PUT', '/api/sequence', { turns: turns }).then(function (res) {
      dirty.seq = false;
      toast('Ban/pick order saved', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store.state) render();
      });
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  // ---------------------------------------------------------------------
  // Teams: identity, logos and the five player rows per side
  // ---------------------------------------------------------------------
  function markTeamDirty(side) {
    if (dirty.team[side]) return;
    dirty.team[side] = true;
    refreshButtons();
  }

  function readTeamForm(side) {
    var name = $(side + 'Name').value.trim();
    var code = $(side + 'Code').value.trim();
    var scoreRaw = $(side + 'Score').value.trim();
    if (!name) return { error: sideTitle(side) + ' team name cannot be empty.' };
    if (Array.from(code).length > 4) return { error: 'Short code must be at most 4 characters.' };
    if (!/^\d+$/.test(scoreRaw)) return { error: 'Win score must be a whole number (0 or more).' };
    var score = parseInt(scoreRaw, 10);
    if (!isFinite(score) || score < 0) return { error: 'Win score must be a whole number (0 or more).' };
    return { value: { name: name, code: code, score: score } };
  }

  function renderTeamLogo(side, team) {
    var img = $(side + 'LogoImg');
    var fb = $(side + 'LogoFb');
    var url = (team && team.logo) || '';
    var label = String((team && (team.code || team.name)) || sideTitle(side)).trim().slice(0, 4).toUpperCase() || 'TEAM';
    if (fb.textContent !== label) fb.textContent = label;
    var ok = !!url && DraftKit.isSafeUrl(url) && logoFailed[side] !== url;
    if (ok) {
      if (img.getAttribute('src') !== url) img.src = url;
      img.hidden = false;
      fb.hidden = true;
    } else {
      img.hidden = true;
      img.removeAttribute('src');
      fb.hidden = false;
    }
  }

  function syncTeamForm(side, st) {
    var team = st[side] || {};
    if (!dirty.team[side]) {
      setVal($(side + 'Name'), team.name || '');
      setVal($(side + 'Code'), team.code || '');
      setVal($(side + 'Score'), String(team.score != null ? team.score : 0));
    }
    renderTeamLogo(side, team);
  }

  function saveTeam(side) {
    var btn = $('btnSaveTeam' + sideTitle(side));
    if (busy(btn)) return;
    var res = readTeamForm(side);
    if (res.error) {
      toast(res.error, 'err');
      return;
    }
    setBusy(btn, true);
    api('PATCH', '/api/teams/' + side, res.value).then(function (resp) {
      dirty.team[side] = false;
      toast(sideTitle(side) + ' team saved', 'ok');
      return waitRevision(resp && resp.revision).then(function () {
        if (store.state) render();
      });
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  function resetTeam(side) {
    dirty.team[side] = false;
    if (store.state) syncTeamForm(side, store.state);
    refreshButtons();
  }

  function uploadLogo(side) {
    var input = $(side + 'LogoFile');
    var f = input.files && input.files[0];
    input.value = '';
    if (!f) return;
    logoFailed[side] = '';
    var fd = new FormData();
    fd.append('file', f);
    api('POST', '/api/teams/' + side + '/logo', fd).then(function () {
      toast(sideTitle(side) + ' team logo updated', 'ok');
    }).catch(fail);
  }

  function removeLogo(side) {
    var team = (store.state && store.state[side]) || {};
    if (!team.logo) {
      toast('No team logo to remove.', 'info');
      return;
    }
    api('DELETE', '/api/teams/' + side + '/logo').then(function () {
      logoFailed[side] = '';
      toast(sideTitle(side) + ' team logo removed', 'ok');
    }).catch(fail);
  }

  function updateRowState(row) {
    row.root.classList.toggle('dirty', row.dirty);
    row.saveBtn.disabled = !row.dirty || busy(row.saveBtn);
    row.resetBtn.disabled = !row.dirty || busy(row.resetBtn);
  }

  function markRowDirty(row) {
    if (row.dirty) return;
    row.dirty = true;
    updateRowState(row);
  }

  function refreshRowSpells(row) {
    var spells = (store && store.spells) || [];
    var sigParts = [];
    var i;
    for (i = 0; i < spells.length; i++) sigParts.push(spells[i].id + '\u0001' + (spells[i].name || ''));
    var sig = sigParts.join('\u0002');
    if (row.spellSig === sig) return;
    var prev = row.spellSel.value;
    row.spellSig = sig;
    clear(row.spellSel);
    row.spellSel.appendChild(makeSeqOption('', 'None'));
    for (i = 0; i < spells.length; i++) {
      row.spellSel.appendChild(makeSeqOption(spells[i].id, spells[i].name || spells[i].id));
    }
    if (row.dirty && prev && store.spell(prev)) row.spellSel.value = prev;
  }

  function renderPlayerPhoto(row, p) {
    var url = (p && p.img) || '';
    var ok = !!url && DraftKit.isSafeUrl(url) && row.badImg !== url;
    var label = initialsOf(p && p.name, 'P' + (row.i + 1));
    if (row.fb.textContent !== label) row.fb.textContent = label;
    if (ok) {
      if (row.img.getAttribute('src') !== url) row.img.src = url;
      row.img.hidden = false;
      row.fb.hidden = true;
    } else {
      row.img.hidden = true;
      row.img.removeAttribute('src');
      row.fb.hidden = false;
    }
    row.removeBtn.disabled = !url;
    // 256x256 WebP head cutout preview (silhouette when missing).
    var headUrl = (p && p.headImg) || '';
    var headOk = !!headUrl && DraftKit.isSafeUrl(headUrl) && row.badHead !== headUrl;
    if (headOk) {
      if (row.headImg.getAttribute('src') !== headUrl) row.headImg.src = headUrl;
      row.headImg.hidden = false;
      row.headFb.hidden = true;
      row.headImg.onerror = function () {
        row.badHead = headUrl;
        row.headImg.hidden = true;
        row.headFb.hidden = false;
      };
    } else {
      row.headImg.hidden = true;
      row.headImg.removeAttribute('src');
      row.headFb.hidden = false;
    }
    row.headRemoveBtn.disabled = !headUrl;
    row.headCropBtn.disabled = !url;
  }

  function syncPlayerRow(row, st, force) {
    if (!st) return;
    var team = st[row.side] || {};
    var p = (team.players && team.players[row.i]) || {};
    renderPlayerPhoto(row, p);
    refreshRowSpells(row);
    if (!row.dirty || force) {
      setVal(row.nameInp, p.name || '');
      var role = PLAYER_ROLES.indexOf(p.role) >= 0 ? p.role : DEFAULT_ROLES[row.i];
      if (row.roleSel.value !== role) row.roleSel.value = role;
      var spell = p.spell && store.spell(p.spell) ? p.spell : '';
      if (row.spellSel.value !== spell) row.spellSel.value = spell;
    }
    updateRowState(row);
  }

  function savePlayerRow(row) {
    var btn = row.saveBtn;
    if (busy(btn)) return;
    var name = row.nameInp.value.trim();
    var role = row.roleSel.value;
    var spell = row.spellSel.value || '';
    if (PLAYER_ROLES.indexOf(role) < 0) {
      toast('Choose a valid player role.', 'err');
      return;
    }
    if (spell && !store.spell(spell)) {
      toast('That spell no longer exists. Pick another one.', 'err');
      return;
    }
    setBusy(btn, true);
    api('PUT', '/api/teams/' + row.side + '/players/' + row.i, { name: name, role: role, spell: spell }).then(function (resp) {
      row.dirty = false;
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' saved', 'ok');
      return waitRevision(resp && resp.revision).then(function () {
        if (store.state) render();
      });
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  function uploadPlayerPhoto(row) {
    var f = row.fileInput.files && row.fileInput.files[0];
    row.fileInput.value = '';
    if (!f || row.photoBusy) return;
    row.photoBusy = true;
    row.badImg = '';
    var fd = new FormData();
    fd.append('file', f);
    api('POST', '/api/teams/' + row.side + '/players/' + row.i + '/photo', fd).then(function () {
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' photo updated', 'ok');
    }).catch(function (err) {
      if (err && err.auth) return;
      fail(err);
    }).then(function () {
      row.photoBusy = false;
    });
  }

  function removePlayerPhoto(row) {
    if (!store.state) return;
    var team = store.state[row.side] || {};
    var p = team.players && team.players[row.i];
    if (!p || !p.img) return;
    api('DELETE', '/api/teams/' + row.side + '/players/' + row.i + '/photo').then(function () {
      row.badImg = '';
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' photo removed', 'ok');
    }).catch(fail);
  }

  function uploadPlayerHead(row) {
    var f = row.headInput.files && row.headInput.files[0];
    row.headInput.value = '';
    if (!f || row.photoBusy) return;
    row.photoBusy = true;
    row.badHead = '';
    var fd = new FormData();
    fd.append('file', f);
    api('POST', '/api/teams/' + row.side + '/players/' + row.i + '/head', fd).then(function () {
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' head updated', 'ok');
    }).catch(function (err) {
      if (err && err.auth) return;
      fail(err);
    }).then(function () {
      row.photoBusy = false;
    });
  }

  function cropPlayerHead(row) {
    if (row.photoBusy) return;
    row.photoBusy = true;
    row.badHead = '';
    api('PATCH', '/api/teams/' + row.side + '/players/' + row.i + '/head', {}).then(function () {
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' head re-cropped', 'ok');
    }).catch(function (err) {
      if (err && err.auth) return;
      fail(err);
    }).then(function () {
      row.photoBusy = false;
    });
  }

  function removePlayerHead(row) {
    if (!store.state) return;
    var team = store.state[row.side] || {};
    var p = team.players && team.players[row.i];
    if (!p || !p.headImg) return;
    api('DELETE', '/api/teams/' + row.side + '/players/' + row.i + '/head').then(function () {
      row.badHead = '';
      toast(sideTitle(row.side) + ' player ' + (row.i + 1) + ' head removed', 'ok');
    }).catch(fail);
  }

  function makePlayerRow(side, i) {
    var row = { side: side, i: i, dirty: false, badImg: '', badHead: '', spellSig: null, photoBusy: false };
    row.root = el('div', 'player-row');

    var photoCol = el('div', 'player-photo-col');
    var photo = el('div', 'player-photo');
    row.img = el('img', 'photo-img');
    row.img.alt = '';
    row.img.hidden = true;
    row.fb = el('div', 'photo-fb');
    photo.appendChild(row.img);
    photo.appendChild(row.fb);
    photo.appendChild(el('span', 'photo-num', '#' + (i + 1)));
    row.img.addEventListener('error', function () {
      var failed = row.img.getAttribute('src');
      if (failed) row.badImg = failed;
      row.img.hidden = true;
      row.fb.hidden = false;
    });
    photoCol.appendChild(photo);

    var photoBtns = el('div', 'photo-btns');
    row.uploadBtn = el('button', 'btn btn-ghost', 'Photo');
    row.uploadBtn.type = 'button';
    row.uploadBtn.title = 'Upload player photo';
    row.removeBtn = el('button', 'btn btn-ghost', 'Remove');
    row.removeBtn.type = 'button';
    row.removeBtn.title = 'Remove player photo';
    photoBtns.appendChild(row.uploadBtn);
    photoBtns.appendChild(row.removeBtn);
    photoCol.appendChild(photoBtns);

    // Broadcast head cutout: 256x256 WebP <= 20 KB or silhouette fallback.
    var headBox = el('div', 'player-head');
    row.headImg = el('img', 'head-img');
    row.headImg.alt = '';
    row.headImg.hidden = true;
    row.headFb = el('div', 'head-fb', 'HEAD');
    headBox.appendChild(row.headImg);
    headBox.appendChild(row.headFb);
    photoCol.appendChild(headBox);
    var headBtns = el('div', 'photo-btns head-btns');
    row.headUploadBtn = el('button', 'btn btn-ghost btn-sm', 'Head');
    row.headUploadBtn.type = 'button';
    row.headUploadBtn.title = 'Upload a 256x256 head cutout (WebP, <= 20 KB)';
    row.headCropBtn = el('button', 'btn btn-ghost btn-sm', 'Crop');
    row.headCropBtn.type = 'button';
    row.headCropBtn.title = 'Crop the head from the current player photo';
    row.headRemoveBtn = el('button', 'btn btn-ghost btn-sm', 'Clear');
    row.headRemoveBtn.type = 'button';
    row.headRemoveBtn.title = 'Remove head cutout (use silhouette)';
    headBtns.appendChild(row.headUploadBtn);
    headBtns.appendChild(row.headCropBtn);
    headBtns.appendChild(row.headRemoveBtn);
    photoCol.appendChild(headBtns);

    row.fileInput = el('input');
    row.fileInput.type = 'file';
    row.fileInput.accept = 'image/*';
    row.fileInput.hidden = true;
    photoCol.appendChild(row.fileInput);
    row.headInput = el('input');
    row.headInput.type = 'file';
    row.headInput.accept = 'image/*';
    row.headInput.hidden = true;
    photoCol.appendChild(row.headInput);
    row.root.appendChild(photoCol);

    var fields = el('div', 'player-fields');

    var nameField = el('label', 'field name');
    nameField.appendChild(el('span', 'lbl', 'Player ' + (i + 1) + ' name'));
    row.nameInp = el('input', 'inp');
    row.nameInp.type = 'text';
    row.nameInp.maxLength = 40;
    row.nameInp.autocomplete = 'off';
    row.nameInp.placeholder = 'Player name';
    nameField.appendChild(row.nameInp);
    fields.appendChild(nameField);

    var roleField = el('label', 'field role');
    roleField.appendChild(el('span', 'lbl', 'Role'));
    row.roleSel = el('select', 'inp');
    for (var r = 0; r < PLAYER_ROLES.length; r++) {
      row.roleSel.appendChild(makeSeqOption(PLAYER_ROLES[r], PLAYER_ROLES[r]));
    }
    row.roleSel.value = DEFAULT_ROLES[i];
    roleField.appendChild(row.roleSel);
    fields.appendChild(roleField);

    var spellField = el('label', 'field spell');
    spellField.appendChild(el('span', 'lbl', 'Battle spell'));
    row.spellSel = el('select', 'inp');
    spellField.appendChild(row.spellSel);
    fields.appendChild(spellField);
    row.root.appendChild(fields);

    var actions = el('div', 'player-actions');
    actions.appendChild(el('span', 'dirty-dot'));
    row.saveBtn = el('button', 'btn btn-gold btn-sm', 'Save');
    row.saveBtn.type = 'button';
    row.resetBtn = el('button', 'btn btn-ghost btn-sm', 'Reset');
    row.resetBtn.type = 'button';
    actions.appendChild(row.saveBtn);
    actions.appendChild(row.resetBtn);
    row.root.appendChild(actions);

    row.nameInp.addEventListener('input', function () {
      markRowDirty(row);
    });
    row.roleSel.addEventListener('change', function () {
      markRowDirty(row);
    });
    row.spellSel.addEventListener('change', function () {
      markRowDirty(row);
    });
    row.saveBtn.addEventListener('click', function () {
      savePlayerRow(row);
    });
    row.resetBtn.addEventListener('click', function () {
      row.dirty = false;
      syncPlayerRow(row, store.state, true);
      refreshButtons();
    });
    row.uploadBtn.addEventListener('click', function () {
      row.fileInput.click();
    });
    row.fileInput.addEventListener('change', function () {
      uploadPlayerPhoto(row);
    });
    row.removeBtn.addEventListener('click', function () {
      removePlayerPhoto(row);
    });
    row.headUploadBtn.addEventListener('click', function () {
      row.headInput.click();
    });
    row.headInput.addEventListener('change', function () {
      uploadPlayerHead(row);
    });
    row.headCropBtn.addEventListener('click', function () {
      cropPlayerHead(row);
    });
    row.headRemoveBtn.addEventListener('click', function () {
      removePlayerHead(row);
    });
    row.roleSel.value = DEFAULT_ROLES[i];
    return row;
  }

  function buildPlayerRows(side) {
    var host = $(side + 'Players');
    clear(host);
    playerRows[side] = [];
    for (var i = 0; i < 5; i++) {
      var row = makePlayerRow(side, i);
      playerRows[side].push(row);
      host.appendChild(row.root);
    }
  }

  function renderTeam(side, st) {
    syncTeamForm(side, st);
    var rows = playerRows[side] || [];
    for (var i = 0; i < rows.length; i++) syncPlayerRow(rows[i], st, false);
  }

  // ---------------------------------------------------------------------
  // Button enable/disable state
  // ---------------------------------------------------------------------
  function refreshButtons() {
    var st = store && store.state;
    var loaded = !!st;
    var d = loaded ? (st.draft || {}) : {};
    var status = loaded ? (d.status || 'idle') : 'idle';
    var view = loaded ? store.stepView() : { step: null, index: -1, total: 0, isPrep: false };
    var swapActive = inSwapPhase(st);
    var history = (d.history && d.history.length) || 0;
    var i;

    // State-aware command buttons (invalid ones are disabled, not hidden):
    // Idle = Start; Running = Pause, Skip, Undo, Reset;
    // Paused = Resume, Undo, Reset; Done = Undo, Reset.
    setBtn($('btnStart'), !loaded || status !== 'idle');
    setBtn($('btnPause'), !loaded || status !== 'running');
    setBtn($('btnResume'), !loaded || status !== 'paused');
    setBtn($('btnSkipSlot'), !loaded || status !== 'running' || view.isPrep);
    setBtn($('btnSkipTurn'), !loaded || status !== 'running' || view.isPrep);
    setBtn($('btnUndo'), !loaded || history === 0);
    setBtn($('btnReset'), !loaded || status === 'idle');
    setBtn($('btnFinishSwap'), !swapActive);

    setBtn($('btnSaveSettings'), !dirty.timer);
    setBtn($('btnResetSettings'), !dirty.timer);
    $('settingsDirty').hidden = !dirty.timer;

    var locked = !loaded || status !== 'idle';
    setBtn($('presetRanked'), locked);
    setBtn($('presetTournament'), locked);
    setBtn($('presetLegacy'), locked);
    var addBtns = $('seqAddBar').querySelectorAll('button');
    for (i = 0; i < addBtns.length; i++) setBtn(addBtns[i], locked);
    setBtn($('btnSaveOrder'), locked || !dirty.seq);
    setBtn($('btnResetOrder'), !dirty.seq);
    $('orderLockedHint').hidden = !locked;
    $('seqDirtyPill').hidden = !dirty.seq;

    for (i = 0; i < SIDES.length; i++) {
      var side = SIDES[i];
      var word = sideTitle(side);
      setBtn($('btnSaveTeam' + word), !dirty.team[side]);
      setBtn($('btnResetTeam' + word), !dirty.team[side]);
      $(side + 'TeamDirty').hidden = !dirty.team[side];
      var rows = playerRows[side] || [];
      for (var r = 0; r < rows.length; r++) updateRowState(rows[r]);
    }

    setBtn($('btnSaveTournament'), !dirty.tour);
    setBtn($('btnResetTournament'), !dirty.tour);
    $('tourDirty').hidden = !dirty.tour;

    // Swap Sides is idle-only; in any other state the button explains why.
    var swapLocked = !loaded || sidesLocked(st);
    var hint = $('swapSidesHint');
    var why = !loaded ? '' : (status !== 'idle' || swapLocked ? 'Reset the draft first' : '');
    setBtn($('btnSwapSides'), swapLocked);
    setBtn($('btnSwapSidesBlue'), swapLocked);
    setBtn($('btnSwapSidesRed'), swapLocked);
    // Next Game is locked once either team has reached the wins needed.
    var decided = loaded && seriesDecided(st);
    setBtn($('btnNextGame'), !loaded || decided);
    setBtn($('btnResetSeries'), !loaded);
    var ngHint = $('nextGameHint');
    if (ngHint) {
      var msg = '';
      if (decided) {
        var t = st.tournament || {};
        msg = 'Series decided at ' + ((st.blue && st.blue.score) || 0) + '–' + ((st.red && st.red.score) || 0) +
          ' (Best of ' + (t.bestOf || 1) + '). Next Game is locked — use Reset Series to start a new one.';
      } else if (loaded && atGameLimit(st)) {
        msg = 'GAME ' + displayGameNo(st) + ' is the last possible game (Best of ' + ((st.tournament && st.tournament.bestOf) || 1) +
          '). Next Game only accepts a Blue or Red win that decides the series.';
      }
      ngHint.hidden = !msg;
      if (msg) setText(ngHint, msg);
    }
    if (hint) {
      hint.hidden = !why;
      if (why) setText(hint, why + ' — sides can only swap while the draft is idle.');
    }
    renderAdminChevrons(st, status);

    setBtn($('btnBackup'), false);
    setBtn($('btnRestore'), false);
    refreshHeroesBadge();
  }

  // refreshHeroesBadge shows "N new heroes available" in the admin header.
  function refreshHeroesBadge() {
    var badge = $('heroesBadge');
    if (!badge) return;
    var info = store && store.heroBadge ? store.heroBadge() : null;
    if (!info) {
      badge.hidden = true;
      return;
    }
    badge.hidden = false;
    setText(badge, info.count + (info.count === 1 ? ' new hero available' : ' new heroes available'));
    badge.title = 'Source: ' + info.source + ' · click to review';
  }

  // renderAdminChevrons mirrors the on-air active-side indicator inside the
  // Draft Control status block.
  function renderAdminChevrons(st, status) {
    var host = $('dcChev');
    if (!host) return;
    clear(host);
    var d = (st && st.draft) || {};
    var view = st ? store.stepView() : null;
    if (!view || view.isPrep || !view.step || status === 'idle' || status === 'done') return;
    var side = view.step.side;
    var paused = status === 'paused';
    var sides = side === 'both' ? ['blue', 'red'] : [side];
    for (var k = 0; k < sides.length; k++) {
      var cluster = el('span', 'admin-chevrons ' + sides[k] + (paused ? ' paused' : ''));
      for (var i = 0; i < 5; i++) cluster.appendChild(el('span', 'chevron'));
      host.appendChild(cluster);
    }
  }

  // ---------------------------------------------------------------------
  // Hero Pool: filters, cards, add/edit modal, delete
  // ---------------------------------------------------------------------
  function buildChips(host, filter, rerender) {
    clear(host);
    var roles = [''].concat(HERO_ROLES);
    for (var i = 0; i < roles.length; i++) {
      (function (role) {
        var btn = el('button', 'chip' + (filter.role === role ? ' active' : ''), role || 'All');
        btn.type = 'button';
        btn.setAttribute('data-role', role || 'all');
        btn.addEventListener('click', function () {
          filter.role = role;
          var all = host.querySelectorAll('.chip');
          for (var k = 0; k < all.length; k++) all[k].classList.toggle('active', all[k] === btn);
          rerender();
        });
        host.appendChild(btn);
      })(roles[i]);
    }
  }

  function renderSortSelects(st) {
    if (sortPendingValue !== null) return;
    var sort = sortOf(st);
    var qs = $('quickSort');
    var ps = $('poolSort');
    if (qs.value !== sort) qs.value = sort;
    if (ps.value !== sort) ps.value = sort;
  }

  function onSortChange() {
    var val = this.value === 'alpha' ? 'alpha' : 'id';
    var st = store && store.state;
    if (st && sortOf(st) === val && sortPendingValue === null) return;
    sortPendingValue = val;
    api('PATCH', '/api/settings', { heroSortOrder: val }).then(function (res) {
      return waitRevision(res && res.revision);
    }).catch(function (err) {
      if (err && !err.auth) fail(err);
    }).then(function () {
      sortPendingValue = null;
      if (store && store.state) {
        renderSortSelects(store.state);
        renderHeroPool(store.state);
        renderQuick(store.state);
      }
    });
  }

  function heroNeedsPortrait(hero) {
    if (!hero) return false;
    return !!hero.portraitMissing || !hero.portrait || hero.portraitKind === 'icon-fallback';
  }

  function portraitMissingHeroes() {
    var out = [];
    var heroes = (store && store.heroes) || [];
    for (var i = 0; i < heroes.length; i++) {
      if (heroNeedsPortrait(heroes[i])) out.push(heroes[i]);
    }
    return out;
  }

  function updatePortraitSelectedButton() {
    var n = Object.keys(portraitSelected).length;
    var btn = $('btnPortraitFetchSelected');
    if (btn) {
      btn.disabled = !n || portraitJob.busy;
      btn.textContent = n ? ('Fetch selected (' + n + ')') : 'Fetch selected';
    }
  }

  function renderPortraitPanel() {
    if (!$('portraitPanel')) return;
    var heroes = (store && store.heroes) || [];
    var missing = portraitMissingHeroes();
    var iconOnly = 0;
    for (var i = 0; i < missing.length; i++) {
      if (missing[i].portraitKind === 'icon-fallback' || missing[i].portraitMissing) iconOnly++;
    }
    setText($('portraitSummary'), missing.length
      ? (missing.length + ' of ' + heroes.length + ' missing portrait art' + (iconOnly ? ' · ' + iconOnly + ' icon fallback' : ''))
      : ('All ' + heroes.length + ' heroes have portrait art'));
    var host = $('portraitMissingList');
    clear(host);
    if (!missing.length) {
      host.appendChild(el('p', 'hint', 'No missing portraits. Use “Fetch all” to re-check the Fandom wiki.'));
      updatePortraitSelectedButton();
      return;
    }
    for (var m = 0; m < missing.length; m++) {
      (function (hero) {
        var row = el('div', 'portrait-miss-row');
        var av = el('div', 'portrait-miss-av');
        mountThumb(av, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'thumb-fb');
        row.appendChild(av);
        var meta = el('div', 'portrait-miss-meta');
        meta.appendChild(el('div', 'portrait-miss-name', hero.name || 'Unnamed'));
        meta.appendChild(el('span', 'icon-only-chip', 'ICON ONLY'));
        meta.appendChild(el('div', 'hint', hero.portraitKind === 'manual'
          ? 'Manual portrait missing file' : 'No portrait art — overlays fall back to the avatar icon.'));
        row.appendChild(meta);
        var retry = el('button', 'btn btn-ghost btn-sm', 'Retry');
        retry.type = 'button';
        retry.disabled = portraitJob.busy;
        retry.addEventListener('click', function () {
          startPortraitFetch('selected', [Number(hero.id)], true);
        });
        row.appendChild(retry);
        var upload = el('button', 'btn btn-gold btn-sm', 'Upload / edit');
        upload.type = 'button';
        upload.addEventListener('click', function () { openHeroModal(hero); });
        row.appendChild(upload);
        host.appendChild(row);
      })(missing[m]);
    }
    updatePortraitSelectedButton();
  }

  function renderPortraitJob(job) {
    var box = $('portraitProgress');
    var fill = $('portraitProgressFill');
    var text = $('portraitProgressText');
    if (!box) return;
    if (!job) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    var frac = job.total > 0 ? Math.max(0, Math.min(1, job.done / job.total)) : (job.status === 'running' ? 0.35 : 0);
    if (fill) fill.style.width = Math.round(frac * 100) + '%';
    var msg = job.message || 'Fetching portraits…';
    if (job.status === 'done' && job.result) {
      var r = job.result;
      msg = 'Done · fetched ' + (r.fetched || 0) + ', skipped ' + (r.skipped || 0) + ', failed ' + (r.failed || 0) +
        (r.missing ? ', still missing ' + r.missing : '') + (r.dryRun ? ' (dry run)' : '');
    } else if (job.status === 'failed') {
      msg = 'Failed: ' + (job.error || 'unknown error');
    }
    setText(text, msg);
  }

  function pollPortraitJob(id) {
    clearTimeout(portraitJob.timer);
    (function tick() {
      api('GET', '/api/jobs/' + encodeURIComponent(id)).then(function (job) {
        if (!job) return;
        renderPortraitJob(job);
        if (job.status === 'done' || job.status === 'failed') {
          portraitJob.busy = false;
          portraitJob.id = '';
          if (job.status === 'done') {
            portraitSelected = {};
            toast('Portrait fetch finished', 'ok');
          } else {
            toast('Portrait fetch failed: ' + (job.error || 'unknown error'), 'err');
          }
          if (store && store.state) renderHeroPool(store.state);
          renderPortraitPanel();
          updatePortraitSelectedButton();
          return;
        }
        portraitJob.timer = setTimeout(tick, 300);
      }).catch(function () {
        portraitJob.timer = setTimeout(tick, 600);
      });
    })();
  }

  function startPortraitFetch(scope, heroIds, force) {
    if (portraitJob.busy) return;
    portraitJob.busy = true;
    updatePortraitSelectedButton();
    renderPortraitPanel();
    var body = {
      scope: scope,
      heroIds: heroIds || [],
      force: !!($('portraitForce') && $('portraitForce').checked) || !!force,
      overwriteEdits: !!($('portraitOverwriteEdits') && $('portraitOverwriteEdits').checked)
    };
    renderPortraitJob({ status: 'running', message: 'Starting portrait fetch…', total: 0, done: 0 });
    api('POST', '/api/heroes/portraits/fetch', body).then(function (res) {
      if (!res || !res.jobId) throw new Error('The server did not return a job id.');
      portraitJob.id = res.jobId;
      toast('Portrait fetch started', 'ok');
      pollPortraitJob(res.jobId);
    }).catch(function (err) {
      portraitJob.busy = false;
      renderPortraitJob(null);
      updatePortraitSelectedButton();
      renderPortraitPanel();
      fail(err);
    });
  }

  function heroCard(hero) {
    var card = el('div', 'hero-card');
    var main = el('button', 'hc-main');
    main.type = 'button';
    main.title = 'Edit ' + (hero.name || 'hero');
    var thumb = el('div', 'hc-thumb');
    // Admin grids show the small square avatar (hero.avatar / legacy img).
    mountThumb(thumb, hero.avatar || hero.img, DraftKit.cropPosition(hero), initialsOf(hero.name, '?'), 'hc-fb');
    if (hero.tier) thumb.appendChild(el('span', 'tile-tier tier-' + hero.tier, hero.tier + ' TIER'));
    main.appendChild(thumb);
    var body = el('div', 'hc-body');
    body.appendChild(el('div', 'hc-name', hero.name || 'Unnamed'));
    var roles = el('div', 'hc-roles');
    if (hero.role) roles.appendChild(el('span', 'role-tag ' + roleClass(hero.role), hero.role));
    if (hero.role2) roles.appendChild(el('span', 'role-tag ' + roleClass(hero.role2), hero.role2));
    if (!hero.role) roles.appendChild(el('span', 'role-tag', 'No role'));
    body.appendChild(roles);
    body.appendChild(el('div', 'hc-lanes', (hero.lanes && hero.lanes.length) ? hero.lanes.join(' · ') : 'No lanes set'));
    if (heroNeedsPortrait(hero)) body.appendChild(el('span', 'icon-only-chip', 'ICON ONLY'));
    var pres = hero.portraitResolution || null;
    var pShort = pres && pres.w && pres.h ? Math.min(Number(pres.w), Number(pres.h)) : 0;
    var lowRes = !!hero.lowRes || (pShort > 0 && pShort < 600);
    if (pres && pres.w && pres.h) {
      body.appendChild(el('div', 'hc-res', pres.w + ' × ' + pres.h + (lowRes ? ' · LOW-RES' : '')));
    }
    if (lowRes) body.appendChild(el('span', 'hc-lowres', 'LOW-RES ⚠'));
    main.appendChild(body);
    if (hero.needsTier) card.classList.add('needs-tier');
    main.addEventListener('click', function () {
      openHeroModal(hero);
    });
    card.appendChild(main);
    var pick = el('label', 'hc-pick');
    var pbox = el('input');
    pbox.type = 'checkbox';
    pbox.checked = !!portraitSelected[Number(hero.id)];
    pbox.title = 'Select for portrait fetch';
    pbox.addEventListener('change', function () {
      if (pbox.checked) portraitSelected[Number(hero.id)] = true;
      else delete portraitSelected[Number(hero.id)];
      updatePortraitSelectedButton();
    });
    pick.appendChild(pbox);
    pick.appendChild(el('span', '', 'Select'));
    card.appendChild(pick);
    var actions = el('div', 'hc-actions');
    var edit = el('button', 'btn btn-ghost', 'Edit');
    edit.type = 'button';
    edit.addEventListener('click', function () {
      openHeroModal(hero);
    });
    var del = el('button', 'btn btn-danger', 'Delete');
    del.type = 'button';
    del.addEventListener('click', function () {
      deleteHero(hero);
    });
    actions.appendChild(edit);
    if (heroNeedsPortrait(hero) || lowRes) {
      var refetch = el('button', 'btn btn-gold', 'Re-fetch portrait');
      refetch.type = 'button';
      refetch.disabled = portraitJob.busy;
      refetch.addEventListener('click', function () {
        startPortraitFetch('selected', [Number(hero.id)], true);
      });
      actions.appendChild(refetch);
    }
    actions.appendChild(del);
    card.appendChild(actions);
    return card;
  }

  function deleteHero(hero) {
    askConfirm({
      title: 'Delete Hero',
      message: 'Delete "' + (hero.name || 'this hero') + '" from the hero pool? Existing draft slots that use this hero will fall back to a placeholder. This cannot be undone.',
      okText: 'Delete Hero',
      danger: true
    }).then(function (ok) {
      if (!ok) return;
      api('DELETE', '/api/heroes/' + encodeURIComponent(String(hero.id))).then(function () {
        toast('Hero deleted', 'ok');
      }).catch(fail);
    });
  }

  function renderHeroPool(st) {
    var grid = $('heroPoolGrid');
    clear(grid);
    var heroes = (store && store.heroes) || [];
    if (!heroes.length) {
      grid.appendChild(el('div', 'empty-state', 'No heroes in the pool yet. Use "Add Hero" to create the first one.'));
      setText($('poolCount'), '0 heroes');
      renderSortSelects(st);
      renderPortraitPanel();
      return;
    }
    var list = filterHeroes(heroes, poolFilter, sortOf(st));
    for (var i = 0; i < list.length; i++) grid.appendChild(heroCard(list[i]));
    if (!list.length) grid.appendChild(el('div', 'empty-state', 'No heroes match the current search or role filter.'));
    setText($('poolCount'), 'Showing ' + list.length + ' of ' + heroes.length + (heroes.length === 1 ? ' hero' : ' heroes'));
    renderSortSelects(st);
    renderPortraitPanel();
  }

  // --- Hero editor modal ---
  function revokeHeroPreview() {
    if (!heroObjectUrl) return;
    try {
      URL.revokeObjectURL(heroObjectUrl);
    } catch (revokeErr) {
      /* ignore */
    }
    heroObjectUrl = null;
  }

  function heroError(msg) {
    var box = $('heroFormError');
    if (msg) {
      box.textContent = msg;
      box.hidden = false;
    } else {
      box.textContent = '';
      box.hidden = true;
    }
  }

  // heroArtForEdit picks the portrait (falls back to the avatar/legacy img).
  function heroArtForEdit(hero) {
    if (!hero) return '';
    return hero.portrait || hero.avatar || hero.img || '';
  }

  function updateHeroPreview() {
    var x = clampInt($('heroCropX').value, 0, 100, 50);
    var y = clampInt($('heroCropY').value, 0, 100, 50);
    var z = clampInt($('heroCropZoom') ? $('heroCropZoom').value : 100, 100, 250, 100) / 100;
    setText($('heroCropXVal'), x + '%');
    setText($('heroCropYVal'), y + '%');
    setText($('heroCropZoomVal'), z.toFixed(2) + '×');
    if (heroCropDraft) {
      heroCropDraft[heroCropUsage] = { x: x, y: y, zoom: z };
    }
    var img = $('heroPreviewImg');
    if (img && !img.hidden) {
      img.style.objectPosition = x + '% ' + y + '%';
      img.style.transform = 'scale(' + z + ')';
    }
    renderHeroCropPreviews();
  }

  function updateHeroAvatarPreview(hero) {
    var img = $('heroAvatarImg');
    var fb = $('heroAvatarFb');
    if (!img || !fb) return;
    var url = hero ? (hero.avatar || hero.img || '') : '';
    var ok = !!url && DraftKit.isSafeUrl(url);
    fb.hidden = ok;
    img.hidden = !ok;
    if (ok) img.src = url;
    else img.removeAttribute('src');
    var kind = hero && hero.portraitKind ? hero.portraitKind : '';
    var label = 'Portrait: ';
    if (!hero) label += 'new hero';
    else if (kind === 'manual') label += 'manual upload';
    else if (hero.portraitMissing || kind === 'icon-fallback' || !hero.portrait) {
      label = 'Portrait missing — icon only (overlays fall back to the avatar)';
    } else if (kind === 'art') label += 'full art';
    else label += (kind || 'art');
    setText($('heroImageKind'), label);
  }

  function openHeroModal(hero) {
    heroEditing = hero || null;
    revokeHeroPreview();
    $('heroModalTitle').textContent = hero ? 'Edit Hero' : 'Add Hero';
    $('heroName').value = hero ? (hero.name || '') : '';
    $('heroRole').value = hero && HERO_ROLES.indexOf(hero.role) >= 0 ? hero.role : 'Fighter';
    $('heroRole2').value = hero && hero.role2 && HERO_ROLES.indexOf(hero.role2) >= 0 ? hero.role2 : '';
    $('heroTier').value = hero && HERO_TIERS.indexOf(hero.tier) >= 0 ? hero.tier : 'C';
    var lanes = (hero && hero.lanes) || [];
    var boxes = $('heroLanes').querySelectorAll('input[type="checkbox"]');
    for (var i = 0; i < boxes.length; i++) boxes[i].checked = lanes.indexOf(boxes[i].value) >= 0;
    heroCropDraft = defaultHeroCrops(hero);
    heroCropUsage = 'loading';
    setVal($('heroCropUsage'), 'loading');
    $('heroCropX').value = Math.round(heroCropDraft.loading.x);
    $('heroCropY').value = Math.round(heroCropDraft.loading.y);
    $('heroCropZoom').value = Math.round(heroCropDraft.loading.zoom * 100);
    $('heroFile').value = '';
    $('heroImageUrl').value = '';
    $('heroImageHint').textContent = hero
      ? 'Upload a new image or paste a link to replace both variants. Edit the resize crop with the live previews below before saving; leave both empty to keep the current image.'
      : 'Optional. Downloaded, resized and stored locally (avatar ≤ 256 px, portrait ≤ 1280 px). Edit the resize crop with the live previews before saving.';
    if ($('heroTierHint')) $('heroTierHint').hidden = !(hero && hero.needsTier);
    renderHeroInfo(hero);
    var img = $('heroPreviewImg');
    var fb = $('heroPreviewFb');
    var url = heroArtForEdit(hero);
    var ok = !!url && DraftKit.isSafeUrl(url);
    fb.textContent = ok ? '\u00a0' : 'NO IMAGE';
    fb.hidden = ok;
    img.hidden = !ok;
    if (ok) {
      img.src = url;
    } else {
      img.removeAttribute('src');
    }
    syncHeroCropInputs();
    renderHeroCropPreviews();
    updateHeroAvatarPreview(hero || null);
    updateHeroResizeInfo();
    heroError('');
    $('heroModal').hidden = false;
    setTimeout(function () {
      try {
        $('heroName').focus();
      } catch (focusErr) {
        /* ignore */
      }
    }, 20);
  }

  // renderHeroInfo shows the source extras read-only (INFO panel).
  function renderHeroInfo(hero) {
    var box = $('heroInfoPanel');
    var body = $('heroInfoBody');
    if (!box || !body) return;
    clear(body);
    var info = hero && hero.info ? hero.info : null;
    var keys = info ? Object.keys(info) : [];
    if (!keys.length) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    for (var i = 0; i < keys.length; i++) {
      var key = keys[i];
      var val = info[key];
      var text;
      if (val === null || val === undefined) continue;
      if (typeof val === 'object') {
        try {
          text = JSON.stringify(val).substring(0, 160);
        } catch (jsonErr) {
          text = '(object)';
        }
      } else {
        text = String(val);
      }
      var row = el('div', 'info-row');
      row.appendChild(el('span', 'info-key', key));
      row.appendChild(el('span', 'info-val', text));
      body.appendChild(row);
    }
  }

  function closeHeroModal() {
    $('heroModal').hidden = true;
    heroEditing = null;
    heroCropDraft = null;
    heroCropDrag = null;
    $('heroFile').value = '';
    revokeHeroPreview();
  }

  function saveHero() {
    var btn = $('heroSaveBtn');
    if (busy(btn)) return;
    var editing = heroEditing;
    var name = $('heroName').value.trim();
    var role = $('heroRole').value;
    var role2 = $('heroRole2').value;
    var tier = $('heroTier').value;
    var cropX = clampInt($('heroCropX').value, 0, 100, 50);
    var cropY = clampInt($('heroCropY').value, 0, 100, 50);
    var lanes = [];
    var boxes = $('heroLanes').querySelectorAll('input[type="checkbox"]');
    for (var i = 0; i < boxes.length; i++) {
      if (boxes[i].checked) lanes.push(boxes[i].value);
    }
    if (!name) {
      heroError('Hero name is required.');
      return;
    }
    if (HERO_ROLES.indexOf(role) < 0) {
      heroError('Choose a valid primary role.');
      return;
    }
    if (role2 && (HERO_ROLES.indexOf(role2) < 0 || role2 === role)) {
      heroError('Secondary role must be a different valid role.');
      return;
    }
    if (HERO_TIERS.indexOf(tier) < 0) {
      heroError('Choose a valid tier.');
      return;
    }
    heroError('');
    if (heroCropDraft) {
      heroCropDraft[heroCropUsage] = {
        x: clampInt($('heroCropX').value, 0, 100, 50),
        y: clampInt($('heroCropY').value, 0, 100, 50),
        zoom: clampInt($('heroCropZoom').value, 100, 250, 100) / 100
      };
    }
    var crops = heroCropDraft || defaultHeroCrops(editing);
    var file = $('heroFile').files && $('heroFile').files[0];
    var imageUrl = $('heroImageUrl').value.trim();
    var body;
    if (file) {
      body = new FormData();
      body.append('name', name);
      body.append('role', role);
      body.append('role2', role2);
      body.append('tier', tier);
      body.append('lanes', lanes.join(','));
      body.append('cropX', String(cropX));
      body.append('cropY', String(cropY));
      body.append('crops', JSON.stringify(crops));
      body.append('file', file);
    } else {
      body = { name: name, role: role, role2: role2, tier: tier, lanes: lanes, cropX: cropX, cropY: cropY, crops: crops };
      if (imageUrl) body.imageUrl = imageUrl;
    }
    var path = editing ? '/api/heroes/' + encodeURIComponent(String(editing.id)) : '/api/heroes';
    setBusy(btn, true);
    api(editing ? 'PUT' : 'POST', path, body).then(function (res) {
      setBusy(btn, false);
      closeHeroModal();
      toast(editing ? 'Hero updated' : 'Hero added', 'ok');
      // The server owns the hand-edit markers; re-render from its answer.
      waitRevision(res && res.revision).then(function () {
        if (store.state) render();
      });
    }, function (err) {
      setBusy(btn, false);
      if (err && err.auth) return;
      heroError((err && err.message) || 'Could not save hero.');
    });
  }

  // ---------------------------------------------------------------------
  // Spell Pool: ordered list, add/edit modal, delete
  // ---------------------------------------------------------------------
  function singleLetter(text, fallback) {
    var s = String(text || '').trim();
    return s ? s.charAt(0).toUpperCase() : (fallback || '?');
  }

  function spellIcon(sp) {
    var box = el('div', 'spell-icon');
    var url = (sp && sp.img) || '';
    if (url && DraftKit.isSafeUrl(url)) {
      var img = el('img');
      img.alt = '';
      img.decoding = 'async';
      img.src = url;
      img.addEventListener('error', function () {
        if (img.parentNode !== box) return;
        clear(box);
        box.appendChild(el('div', 'spell-icon-fb', singleLetter(sp.name || sp.id, '?')));
      });
      box.appendChild(img);
    } else {
      box.appendChild(el('div', 'spell-icon-fb', singleLetter(sp.name || sp.id, '?')));
    }
    return box;
  }

  function spellRow(sp, index, total) {
    var row = el('div', 'spell-row');
    var order = el('div', 'spell-order');
    var up = el('button', 'order-btn', '▲');
    up.type = 'button';
    up.title = 'Move up';
    up.setAttribute('aria-label', 'Move ' + (sp.name || sp.id) + ' up');
    up.disabled = spellOrderBusy || index === 0;
    up.addEventListener('click', function () {
      moveSpell(index, -1);
    });
    var down = el('button', 'order-btn', '▼');
    down.type = 'button';
    down.title = 'Move down';
    down.setAttribute('aria-label', 'Move ' + (sp.name || sp.id) + ' down');
    down.disabled = spellOrderBusy || index === total - 1;
    down.addEventListener('click', function () {
      moveSpell(index, 1);
    });
    order.appendChild(up);
    order.appendChild(down);
    row.appendChild(order);
    row.appendChild(spellIcon(sp));
    var meta = el('div', 'spell-meta');
    meta.appendChild(el('div', 'spell-name', sp.name || sp.id));
    meta.appendChild(el('div', 'spell-id', sp.id));
    row.appendChild(meta);
    var actions = el('div', 'spell-actions');
    var edit = el('button', 'btn btn-ghost btn-sm', 'Edit');
    edit.type = 'button';
    edit.addEventListener('click', function () {
      openSpellModal(sp);
    });
    var del = el('button', 'btn btn-danger btn-sm', 'Delete');
    del.type = 'button';
    del.addEventListener('click', function () {
      deleteSpell(sp);
    });
    actions.appendChild(edit);
    actions.appendChild(del);
    row.appendChild(actions);
    return row;
  }

  function renderSpells(st) {
    var host = $('spellList');
    clear(host);
    var spells = (store && store.spells) || [];
    setText($('spellCount'), spells.length + (spells.length === 1 ? ' spell' : ' spells'));
    if (!spells.length) {
      host.appendChild(el('div', 'empty-state', 'No battle spells yet. Use "Add Spell" to create one.'));
      return;
    }
    for (var i = 0; i < spells.length; i++) host.appendChild(spellRow(spells[i], i, spells.length));
  }

  function moveSpell(index, delta) {
    if (spellOrderBusy || !store) return;
    var spells = store.spells || [];
    var j = index + delta;
    if (index < 0 || index >= spells.length || j < 0 || j >= spells.length) return;
    var ids = [];
    var i;
    for (i = 0; i < spells.length; i++) ids.push(spells[i].id);
    var tmp = ids[index];
    ids[index] = ids[j];
    ids[j] = tmp;
    spellOrderBusy = true;
    if (store.state) renderSpells(store.state);
    api('PUT', '/api/spells/order', { ids: ids }).then(function (res) {
      toast('Spell order saved', 'ok');
      return waitRevision(res && res.revision);
    }).catch(fail).then(function () {
      spellOrderBusy = false;
      if (store.state) render();
    });
  }

  function deleteSpell(sp) {
    askConfirm({
      title: 'Delete Spell',
      message: 'Delete "' + (sp.name || sp.id) + '" from the spell pool? Players currently assigned this spell will have it cleared.',
      okText: 'Delete Spell',
      danger: true
    }).then(function (ok) {
      if (!ok) return;
      api('DELETE', '/api/spells/' + encodeURIComponent(sp.id)).then(function () {
        toast('Spell deleted', 'ok');
      }).catch(fail);
    });
  }

  // --- Spell editor modal ---
  function revokeSpellPreview() {
    if (!spellObjectUrl) return;
    try {
      URL.revokeObjectURL(spellObjectUrl);
    } catch (revokeErr) {
      /* ignore */
    }
    spellObjectUrl = null;
  }

  function spellError(msg) {
    var box = $('spellFormError');
    if (msg) {
      box.textContent = msg;
      box.hidden = false;
    } else {
      box.textContent = '';
      box.hidden = true;
    }
  }

  function openSpellModal(spell) {
    spellEditing = spell || null;
    revokeSpellPreview();
    $('spellModalTitle').textContent = spell ? 'Edit Spell' : 'Add Spell';
    $('spellName').value = spell ? (spell.name || '') : '';
    $('spellFile').value = '';
    $('spellImageUrl').value = '';
    $('spellFileHint').textContent = spell
      ? 'Upload a new image or paste an image link to replace the current icon. Leave both empty to keep it.'
      : 'Optional. The image is downloaded, resized and stored locally by the server.';
    var img = $('spellPreviewImg');
    var fb = $('spellPreviewFb');
    var url = spell && spell.img ? spell.img : '';
    var ok = !!url && DraftKit.isSafeUrl(url);
    fb.textContent = singleLetter(spell && (spell.name || spell.id), '?');
    fb.hidden = ok;
    img.hidden = !ok;
    if (ok) img.src = url;
    else img.removeAttribute('src');
    spellError('');
    $('spellModal').hidden = false;
    setTimeout(function () {
      try {
        $('spellName').focus();
      } catch (focusErr) {
        /* ignore */
      }
    }, 20);
  }

  function closeSpellModal() {
    $('spellModal').hidden = true;
    spellEditing = null;
    $('spellFile').value = '';
    revokeSpellPreview();
  }

  function saveSpell() {
    var btn = $('spellSaveBtn');
    if (busy(btn)) return;
    var editing = spellEditing;
    var name = $('spellName').value.trim();
    if (!name) {
      spellError('Spell name is required.');
      return;
    }
    spellError('');
    var file = $('spellFile').files && $('spellFile').files[0];
    var imageUrl = $('spellImageUrl').value.trim();
    var body;
    if (file) {
      body = new FormData();
      body.append('name', name);
      body.append('file', file);
    } else {
      body = { name: name };
      if (imageUrl) body.imageUrl = imageUrl;
    }
    var path = editing ? '/api/spells/' + encodeURIComponent(editing.id) : '/api/spells';
    setBusy(btn, true);
    api(editing ? 'PUT' : 'POST', path, body).then(function () {
      setBusy(btn, false);
      closeSpellModal();
      toast(editing ? 'Spell updated' : 'Spell added', 'ok');
    }, function (err) {
      setBusy(btn, false);
      if (err && err.auth) return;
      spellError((err && err.message) || 'Could not save spell.');
    });
  }

  // ---------------------------------------------------------------------
  // Confirmation dialog (promise-based, replaces window.confirm)
  // ---------------------------------------------------------------------
  // nextWinnerSel is the "Who won?" segmented choice in the Next Game dialog.
  var nextWinnerSel = 'blue';
  var nextGameCtx = null;

  function setWinnerSeg(winner) {
    nextWinnerSel = winner || 'none';
    var host = $('nextWinner');
    var btns = host ? host.querySelectorAll('.seg-btn') : [];
    for (var i = 0; i < btns.length; i++) {
      var active = btns[i].getAttribute('data-winner') === nextWinnerSel;
      btns[i].classList.toggle('active', active);
      btns[i].setAttribute('aria-pressed', active ? 'true' : 'false');
    }
    if (nextGameCtx) updateNextGameDialog();
  }

  // nextGameOutcome predicts what the server will do for the picked winner:
  // a deciding result keeps the plate and locks Next Game, a non-deciding
  // result advances to the next game, and no result is refused on the last
  // possible game of the series.
  function nextGameOutcome(st, winner) {
    var t = st.tournament || {};
    var bo = Number(t.bestOf) || 1;
    var wins = winsNeededOf(st);
    var blue = Number(st.blue && st.blue.score) || 0;
    var red = Number(st.red && st.red.score) || 0;
    var game = displayGameNo(st);
    var nb = blue + (winner === 'blue' && blue < wins ? 1 : 0);
    var nr = red + (winner === 'red' && red < wins ? 1 : 0);
    var decided = nb >= wins || nr >= wins;
    if (decided) {
      return {
        locked: false,
        text: 'Score this game as a ' + sideWord(winner) + ' win (' + nb + '–' + nr + '). That decides the Best of ' + bo +
          ': the plate stays on GAME ' + game + ' and Next Game locks until the series is reset.'
      };
    }
    if (game >= bo) {
      return {
        locked: true,
        text: 'GAME ' + game + ' is the last possible game of this Best of ' + bo + '. Pick Blue or Red so the winning result can decide the series.'
      };
    }
    return {
      locked: false,
      text: 'Score this game with ' + sideWord(winner).toLowerCase() + ' (' + nb + '–' + nr + '), advance to GAME ' + (game + 1) +
        ' and reset the draft. Game No is updated automatically.'
    };
  }

  function updateNextGameDialog() {
    if (!nextGameCtx) return;
    var out = nextGameOutcome(nextGameCtx, currentWinnerSide(nextGameCtx));
    setText($('confirmMessage'), out.text);
    var okBtn = $('confirmOkBtn');
    if (okBtn) {
      okBtn.disabled = !!out.locked;
      okBtn.title = out.locked ? 'Pick Blue or Red to decide the series' : '';
    }
  }

  // winnerForCurrentBlue maps the dialog choice onto a side: "Blue"/"Red"
  // refer to the teams as they stand NOW, before any swap.
  function currentWinnerSide(st) {
    if (nextWinnerSel === 'none') return 'none';
    return nextWinnerSel === 'red' ? 'red' : 'blue';
  }

  function askConfirm(opts) {
    opts = opts || {};
    return new Promise(function (resolve) {
      if (confirmResolve) {
        var prev = confirmResolve;
        confirmResolve = null;
        prev(false);
      }
      confirmResolve = resolve;
      setText($('confirmTitle'), opts.title || 'Confirm');
      setText($('confirmMessage'), opts.message || '');
      var okBtn = $('confirmOkBtn');
      okBtn.textContent = opts.okText || 'Confirm';
      okBtn.className = 'btn ' + (opts.danger ? 'btn-danger' : 'btn-gold');
      okBtn.disabled = false;
      okBtn.title = '';
      $('confirmOptions').hidden = !opts.options;
      if (opts.options) {
        $('optMoveScores').checked = true;
        $('optMovePlayers').checked = true;
      }
      $('nextGameOptions').hidden = !opts.nextGame;
      nextGameCtx = null;
      if (opts.nextGame) {
        $('optSwapSides').checked = true;
        nextGameCtx = opts.state || (store && store.state) || null;
        setWinnerSeg('blue');
      }
      $('confirmModal').hidden = false;
      setTimeout(function () {
        try {
          $('confirmCancelBtn').focus();
        } catch (focusErr) {
          /* ignore */
        }
      }, 20);
    });
  }

  function closeConfirm(result) {
    var modal = $('confirmModal');
    if (modal.hidden) {
      if (confirmResolve) {
        var stale = confirmResolve;
        confirmResolve = null;
        stale(false);
      }
      return;
    }
    modal.hidden = true;
    nextGameCtx = null;
    var okReset = $('confirmOkBtn');
    if (okReset) {
      okReset.disabled = false;
      okReset.title = '';
    }
    var r = confirmResolve;
    confirmResolve = null;
    if (r) r(!!result);
  }

  // ---------------------------------------------------------------------
  // Swap Sides & Next Game (team-level, idle-only actions)
  // ---------------------------------------------------------------------
  function sidesLocked(st) {
    if (!st || !st.draft) return true;
    var d = st.draft;
    if (d.status !== 'idle') return true;
    var sides = ['blue', 'red'];
    for (var i = 0; i < sides.length; i++) {
      if ((d.bans && d.bans[sides[i]] && d.bans[sides[i]].length) ||
        (d.picks && d.picks[sides[i]] && d.picks[sides[i]].length)) return true;
    }
    return false;
  }

  function swapSides() {
    if (!store || !store.state) return;
    if (sidesLocked(store.state)) {
      toast('Reset the draft first', 'warn');
      return;
    }
    var st = store.state;
    askConfirm({
      title: 'Swap Sides',
      message: 'Move ' + (st.blue.name || 'Blue Team') + ' to the red side and ' + (st.red.name || 'Red Team') +
        ' to the blue side? One click, with a 10-second undo.',
      okText: 'Swap Sides',
      options: true
    }).then(function (ok) {
      if (!ok) return;
      var moveScores = $('optMoveScores').checked;
      var movePlayers = $('optMovePlayers').checked;
      api('POST', '/api/teams/swap-sides', { moveScores: moveScores, movePlayers: movePlayers }).then(function (res) {
        toast('Sides swapped', 'ok');
        return waitRevision(res && res.revision).then(function () {
          if (store.state) render();
        });
      }).catch(fail);
    });
  }

  function nextGame() {
    if (!store || !store.state) return;
    var st = store.state;
    if (seriesDecided(st)) {
      toast('Series decided — use Reset Series to start a new one.', 'warn');
      return;
    }
    askConfirm({
      title: 'Next Game',
      message: 'Score this game and reset the draft for the next game.',
      okText: 'Start Next Game',
      nextGame: true,
      state: st
    }).then(function (ok) {
      if (!ok) return;
      // Game No is automatic now: Next Game always advances it (within the
      // Best Of), so there is no manual increment switch.
      var payload = {
        winner: currentWinnerSide(st),
        swap: $('optSwapSides').checked,
        increment: true
      };
      api('POST', '/api/teams/next-game', payload).then(function (res) {
        toast('Next game ready', 'ok');
        return waitRevision(res && res.revision).then(function () {
          if (store.state) render();
        });
      }).catch(fail);
    });
  }

  function resetSeries() {
    runDraftAction('/api/series/reset', $('btnResetSeries'), 'Series reset', {
      title: 'Reset Series',
      message: 'Clear both series scores, set Game No to 0 (the frame shows GAME 1) and reset the draft? Teams, players, logos, order and settings are kept.',
      okText: 'Reset Series',
      danger: true
    });
  }

// syncOfficialConfigured mirrors the server rule: the official feed needs
// MLBB_API_APP_ID / SOURCE_IDS / AUTHORIZATION, which the admin cannot see.
// Until the server reports otherwise the modal starts on Fandom, which needs
// no credentials.
var syncOfficialConfigured = false;

// syncState drives the Sync Heroes modal: the last diff, the active tab and
// the rows the operator ticked.
var syncState = { diff: null, tab: 'new', selected: {}, job: null, source: 'fandom' };

// heroArtSvg draws a deterministic placeholder portrait for heroes that have
// no artwork yet, so the sync list always shows something recognisable.
function heroArtSvg(name) {
  name = String(name || 'HERO');
  var initial = initialsOf(name, 'H');
  var hue = 0;
  for (var i = 0; i < name.length; i++) hue = (hue * 31 + name.charCodeAt(i)) % 360;
  var h1 = 'hsl(' + hue + ',45%,32%)';
  var h2 = 'hsl(' + ((hue + 40) % 360) + ',55%,14%)';
  // Data-URI SVGs do not need an xmlns; keeping it out also keeps this file
  // free of external URLs (enforced by web_test.go).
  var svg =
    '<svg width="320" height="420" viewBox="0 0 320 420">' +
    '<defs><linearGradient id="g" x1="0" y1="0" x2="0" y2="1">' +
    '<stop offset="0" stop-color="' + h1 + '"/><stop offset="1" stop-color="' + h2 + '"/>' +
    '</linearGradient></defs>' +
    '<rect width="320" height="420" fill="url(#g)"/>' +
    '<circle cx="160" cy="150" r="62" fill="rgba(255,255,255,.10)"/>' +
    '<path d="M60 420c0-70 44-118 100-118s100 48 100 118z" fill="rgba(255,255,255,.08)"/>' +
    '<text x="160" y="168" text-anchor="middle" font-family="Chakra Petch, sans-serif" ' +
    'font-size="54" font-weight="700" fill="rgba(255,226,154,.85)">' + initial + '</text>' +
    '<text x="160" y="300" text-anchor="middle" font-family="Chakra Petch, sans-serif" ' +
    'font-size="26" font-weight="600" letter-spacing="2" fill="rgba(255,255,255,.75)">' +
    name.substring(0, 12).toUpperCase() + '</text>' +
    '</svg>';
  return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg);
}

function syncFallbackArt(img, name) {
  var fallback = heroArtSvg(name);
  var current = img.getAttribute('src');
  img.addEventListener('error', function () {
    if (img.getAttribute('src') === fallback) return;
    img.src = fallback;
  });
  if (!DraftKit.isSafeUrl(current)) img.src = fallback;
}

function openSyncModal() {
  $('syncModal').hidden = false;
  $('syncTabs').hidden = true;
  $('syncList').textContent = '';
  $('syncProgress').hidden = true;
  $('btnHeroImport').disabled = true;
  syncState.diff = null;
  syncState.selected = {};
  syncState.tab = 'new';
  var source = syncOfficialConfigured ? 'official' : 'fandom';
  $('syncSource').value = source;
  syncState.source = source;
  setText($('syncNotice'), 'Choose a source and press "Check for updates". Tick the heroes to add or update, then press "Import selected" to fetch their images and save them.');
  setTimeout(function () {
    try {
      $('btnHeroCheck').focus();
    } catch (focusErr) {
      /* ignore */
    }
  }, 20);
}

    function closeSyncModal() {
    $('syncModal').hidden = true;
  }

  function syncProgress(on, text, frac) {
    var box = $('syncProgress');
    box.hidden = !on;
    if (!on) return;
    setText($('syncProgressText'), text || 'Working…');
    var fill = $('syncProgressFill');
    if (typeof frac === 'number') fill.style.width = Math.max(0, Math.min(100, frac * 100)).toFixed(1) + '%';
    else fill.classList.add('indeterminate');
  }

  function checkHeroes() {
    var source = $('syncSource').value === 'fandom' ? 'fandom' : 'official';
    syncState.source = source;
    $('btnHeroCheck').disabled = true;
    $('syncLive').hidden = false;
    setText($('syncStage'), 'CHECKING');
    syncProgress(true, 'Checking the ' + source + ' source…', 0.2);
    // A job gives progress; the job id is polled via /api/jobs/{id} and the
    // SSE "job" event pushes the same updates.
    api('POST', '/api/heroes/sync', { source: source }).then(function (res) {
      syncState.job = res && res.jobId ? res.jobId : null;
      if (syncState.job) pollJob(syncState.job);
    }).catch(function (err) {
      // Fall back to the direct check when a job cannot start.
      syncProgress(true, 'Checking the ' + source + ' source…', 0.5);
      api('POST', '/api/heroes/check', { source: source }).then(function (res) {
        renderSyncDiff(res && res.diff, source);
        syncProgress(false);
        $('syncLive').hidden = true;
        $('btnHeroCheck').disabled = false;
      }).catch(function (err2) {
        syncProgress(false);
        $('syncLive').hidden = true;
        $('btnHeroCheck').disabled = false;
        setText($('syncNotice'), (err2 && err2.message) || (err && err.message) || 'The source could not be reached. The local catalog keeps working.');
      });
    });
  }

  function pollJob(id) {
    var tries = 0;
    (function tick() {
      tries++;
      api('GET', '/api/jobs/' + encodeURIComponent(id)).then(function (job) {
        if (!job) return;
        if (job.status === 'failed') {
          syncProgress(false);
          $('syncLive').hidden = true;
          $('btnHeroCheck').disabled = false;
          setText($('syncNotice'), job.error || 'The source could not be reached. The local catalog keeps working.');
          return;
        }
        if (job.status === 'done') {
          syncProgress(false);
          $('syncLive').hidden = true;
          $('btnHeroCheck').disabled = false;
          var result = job.result || {};
          if (result.added !== undefined) {
            toast('Imported ' + result.added + ' new, ' + result.updated + ' updated heroes', 'ok');
          }
          // Ask for a fresh diff so the tabs reflect the new catalog.
          api('POST', '/api/heroes/check', { source: syncState.source }).then(function (res) {
            renderSyncDiff(res && res.diff, syncState.source);
          }).catch(function () {
            /* keep the previous diff */
          });
          return;
        }
        var frac = job.total > 0 ? job.done / job.total : 0.35;
        syncProgress(true, job.message || 'Working…', frac);
        if (tries < 400) setTimeout(tick, 250);
      }).catch(function () {
        if (tries < 3) setTimeout(tick, 400);
      });
    })();
  }

  function syncRows(diff) {
    var rows = [];
    var i;
    if (syncState.tab === 'new') {
      for (i = 0; i < (diff.new || []).length; i++) rows.push(diff.new[i]);
    } else if (syncState.tab === 'updated') {
      for (i = 0; i < (diff.updated || []).length; i++) rows.push(diff.updated[i]);
    } else if (syncState.tab === 'unchanged') {
      for (i = 0; i < (diff.unchanged || []).length; i++) rows.push(diff.unchanged[i]);
    } else {
      for (i = 0; i < (diff.localOnly || []).length; i++) rows.push(diff.localOnly[i]);
    }
    return rows;
  }

  function renderSyncDiff(diff, source) {
    if (!diff) return;
    syncState.diff = diff;
    syncState.source = source || syncState.source;
    setText($('syncCountNew'), String((diff.new || []).length));
    setText($('syncCountUpdated'), String((diff.updated || []).length));
    setText($('syncCountUnchanged'), String((diff.unchanged || []).length));
    setText($('syncCountLocal'), String((diff.localOnly || []).length));
    $('syncTabs').hidden = false;
    var tabs = $('syncTabs').querySelectorAll('.sync-tab');
    for (var t = 0; t < tabs.length; t++) {
      tabs[t].classList.toggle('active', tabs[t].getAttribute('data-tab') === syncState.tab);
    }
    // New rows start selected; updated rows start selected too, unless they
    // only carry hand-edited fields.
    var rows = syncRows(diff);
    var list = $('syncList');
    clear(list);
    var selectable = syncState.tab === 'new' || syncState.tab === 'updated';
    var selectedCount = 0;
    for (var i = 0; i < rows.length; i++) {
      rows[i].__idx = i;
      var key = (rows[i].remote && rows[i].remote.id) || ('local:' + rows[i].heroId);
      if (!(key in syncState.selected)) {
        syncState.selected[key] = selectable;
      }
      if (selectable && syncState.selected[key]) selectedCount++;
      list.appendChild(syncRow(rows[i], key, selectable));
    }
    var importBtn = $('btnHeroImport');
    importBtn.disabled = selectedCount === 0;
    setText(importBtn, selectedCount ? 'Import selected (' + selectedCount + ')' : 'Import selected');
    setText($('syncNotice'), selectedCount + ' of ' + rows.length + ' rows selected in this tab. ' +
      (syncState.tab === 'unchanged' ? 'Nothing to import here.' : 'Hand-edited fields are kept unless "Overwrite my edits" is ticked.'));
    if (syncState.tab === 'unchanged' || syncState.tab === 'local') {
      importBtn.disabled = true;
    }
  }

  function syncRow(row, key, selectable) {
    var item = el('div', 'sync-row ' + (row.status || ''));
    if (selectable) {
      var box = el('input', 'sync-check');
      box.type = 'checkbox';
      box.checked = !!syncState.selected[key];
      box.addEventListener('change', function () {
        syncState.selected[key] = box.checked;
        var n = 0;
        var rows = syncRows(syncState.diff);
        for (var i = 0; i < rows.length; i++) {
          var k = (rows[i].remote && rows[i].remote.id) || ('local:' + rows[i].heroId);
          if (syncState.selected[k]) n++;
        }
        $('btnHeroImport').disabled = n === 0;
        setText($('btnHeroImport'), n ? 'Import selected (' + n + ')' : 'Import selected');
      });
      item.appendChild(box);
    } else {
      item.appendChild(el('span', 'sync-check spacer'));
    }
    var remote = row.remote || {};
    var thumb = el('div', 'sync-thumb');
    var img = remote.avatarUrl || '';
    if (row.status === 'local') {
      // Local-only heroes come from the catalog: show their stored avatar.
      var local = store.hero ? store.hero(row.heroId) : null;
      img = local ? (local.avatar || local.img || '') : '';
    }
    var im = el('img');
    im.alt = row.name || '';
    im.loading = 'lazy';
    im.decoding = 'async';
    im.src = img;
    syncFallbackArt(im, row.name || 'HERO');
    thumb.appendChild(im);
    item.appendChild(thumb);
    var main = el('div', 'sync-main');
    main.appendChild(el('div', 'sync-name', row.name || '(unnamed)'));
    var roles = (remote.roles || []).slice(0, 2);
    if (row.status === 'local') {
      var lh = store.hero ? store.hero(row.heroId) : null;
      roles = lh ? [lh.role, lh.role2].filter(Boolean) : [];
    }
    if (roles.length) main.appendChild(el('div', 'sync-roles', roles.join(' · ')));
    if (row.needsTier) main.appendChild(el('div', 'sync-flag', 'NEEDS TIER'));
    if (row.fields && row.fields.length) {
      var changes = [];
      for (var f = 0; f < row.fields.length; f++) {
        var ch = row.fields[f];
        changes.push(ch.field + (ch.edited ? ' (edited)' : '') + ': ' + (ch.from || '—') + ' → ' + ch.to);
      }
      main.appendChild(el('div', 'sync-changes', changes.join(' · ')));
    }
    item.appendChild(main);
    return item;
  }

    function importSelected() {
    if (!syncState.diff) return;
    var rows = syncRows(syncState.diff);
    var only = [];
    for (var i = 0; i < rows.length; i++) {
      var key = (rows[i].remote && rows[i].remote.id) || '';
      if (key && syncState.selected[key]) only.push(key);
    }
    if (!only.length) return;
    var btn = $('btnHeroImport');
    btn.disabled = true;
    syncProgress(true, 'Importing ' + only.length + ' heroes…', 0.5);
    api('POST', '/api/heroes/import', {
      source: syncState.source,
      only: only,
      overwriteEdits: $('syncOverwrite').checked,
      fetchImages: $('syncFetchImages').checked
    }).then(function (res) {
      syncProgress(false);
      var result = (res && res.result) || {};
      toast('Imported ' + (result.added || 0) + ' new, ' + (result.updated || 0) + ' updated heroes', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store.state) render();
      });
    }).catch(function (err) {
      syncProgress(false);
      btn.disabled = false;
      syncProgress(true, (err && err.message) || 'Import failed', 1);
      syncProgress(false);
    });
  }

  // ---------------------------------------------------------------------
  // Image assets: stats + "Optimize now"
  // ---------------------------------------------------------------------
  function loadAssetStats() {
    api('GET', '/api/assets/stats').then(function (res) {
      var stats = (res && res.stats) || {};
      setText($('dataAssetSize'), humanSize(stats.totalBytes || 0));
      setText($('dataAssetCount'), String(stats.files || 0));
      setText($('dataEncoder'), res && res.encoder === 'cwebp' ? 'cwebp (WebP)' : 'Go fallback (JPEG/PNG)');
    }).catch(function () {
      setText($('dataAssetSize'), '—');
    });
  }

  function humanSize(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    var units = ['KB', 'MB', 'GB'];
    var v = n / 1024;
    var u = 0;
    while (v >= 1024 && u < units.length - 1) {
      v /= 1024;
      u++;
    }
    return (v >= 100 ? v.toFixed(0) : v.toFixed(1)) + ' ' + units[u];
  }

  function optimizeAssets(dryRun) {
    var btn = dryRun ? $('btnOptimizeDry') : $('btnOptimize');
    if (busy(btn)) return;
    setBusy(btn, true);
    setText($('optimizeResult'), dryRun ? 'Calculating savings…' : 'Recompressing every stored image…');
    api('POST', '/api/assets/optimize' + (dryRun ? '?dryRun=1' : ''), {}).then(function (res) {
      setBusy(btn, false);
      var r = (res && res.result) || {};
      var pct = Math.max(0, Math.round((r.savedPct || 0) * 10) / 10);
      setText($('optimizeResult'), (dryRun ? 'Preview: ' : 'Done: ') +
        r.beforeFiles + ' files → ' + r.afterFiles + ' files · ' + humanSize(r.beforeBytes) + ' → ' +
        humanSize(r.afterBytes) + ' · saved ' + pct + '% (' + humanSize(r.savedBytes || 0) + ')' +
        (r.removed ? ' · ' + r.removed + ' pruned' : ''));
      if (!dryRun) {
        toast('Assets optimized — saved ' + pct + '%', 'ok');
        loadAssetStats();
        return waitRevision(res && res.revision).then(function () {
          if (store.state) render();
        });
      }
    }).catch(function (err) {
      setBusy(btn, false);
      setText($('optimizeResult'), (err && err.message) || 'Optimization failed.');
      if (err && err.auth) return;
      fail(err);
    });
  }

  // ---------------------------------------------------------------------
  // Draft actions
  // ---------------------------------------------------------------------
  function runDraftAction(path, btn, okMsg, confirmOpts) {
    if (!store || busy(btn)) return;
    var run = function () {
      if (busy(btn)) return;
      setBusy(btn, true);
      api('POST', path, {}).then(function (res) {
        if (okMsg) toast(okMsg, 'ok');
        return waitRevision(res && res.revision).then(function () {
          if (store && store.state) render();
        });
      }).catch(fail).then(function () {
        setBusy(btn, false);
      });
    };
    if (confirmOpts) {
      askConfirm(confirmOpts).then(function (ok) {
        if (ok) run();
      });
    } else {
      run();
    }
  }

  function confirmFinishSwap(btn) {
    askConfirm({
      title: 'Finish Swap Phase',
      message: 'Finish the swap phase now and advance the draft? You can still undo this afterwards.',
      okText: 'Finish Swap'
    }).then(function (ok) {
      if (ok) runDraftAction('/api/draft/finish-swap', btn, 'Swap phase finished');
    });
  }

  function skipSlot() {
    if (!store || !store.state) return;
    var view = store.stepView();
    if (view.step && view.step.action === 'swap') {
      confirmFinishSwap($('btnSkipSlot'));
      return;
    }
    var label = stepLabel(view.step) || 'current slot';
    var turnInfo = view.slotsInTurn > 1
      ? ' Slot ' + ((view.slotInTurn || 0) + 1) + ' of ' + view.slotsInTurn + ' in this turn will be skipped; the turn timer keeps running for the remaining slots.'
      : '';
    askConfirm({
      title: 'Skip Current Slot',
      message: 'Skip ' + label + '? The active slot will be marked as skipped on the broadcast overlay.' + turnInfo +
        ' You can undo this afterwards.',
      okText: 'Skip Slot'
    }).then(function (ok) {
      if (ok) runDraftAction('/api/draft/skip-slot', $('btnSkipSlot'), 'Slot skipped');
    });
  }

  function skipTurn() {
    if (!store || !store.state) return;
    var view = store.stepView();
    if (view.step && view.step.action === 'swap') {
      confirmFinishSwap($('btnSkipTurn'));
      return;
    }
    var t = view.turn;
    if (!t || t.action === 'swap') return;
    var n = turnCountOf(t);
    var remaining = Math.max(1, n - (view.slotInTurn || 0));
    var label = seatLabel(view.step ? view.step.side : t.side, t.action);
    askConfirm({
      title: 'Skip Remaining Turn',
      message: 'Skip all ' + remaining + ' remaining slot' + (remaining === 1 ? '' : 's') + ' of ' + label +
        '? Every remaining slot in this turn is marked as skipped and the next turn starts with a fresh timer. You can undo this afterwards.',
      okText: 'Skip Turn',
      danger: true
    }).then(function (ok) {
      if (ok) runDraftAction('/api/draft/skip-turn', $('btnSkipTurn'), 'Turn skipped');
    });
  }

  function resetDraft() {
    runDraftAction('/api/draft/reset', $('btnReset'), 'Draft reset', {
      title: 'Reset Draft',
      message: 'Reset the draft? All picks, bans, history and overtime are cleared, Game No returns to 0 (the frame shows GAME 1) and the draft returns to idle. Teams, scores, ban/pick order and settings are kept.',
      okText: 'Reset Draft',
      danger: true
    });
  }

  // ---------------------------------------------------------------------
  // Tournament Info
  // ---------------------------------------------------------------------
  function markTourDirty() {
    if (dirty.tour) return;
    dirty.tour = true;
    refreshButtons();
  }

  function syncTournament(st) {
    if (!st) return;
    var t = st.tournament || {};
    // Game No is read-only and always live, even while other fields have
    // unsaved edits (it is not part of the PATCH /api/tournament form).
    setVal($('tourGameNo'), String(gameNoOf(st)));
    if (dirty.tour) return;
    setVal($('tourName'), t.name || '');
    setVal($('tourStage'), t.stage || '');
    setVal($('tourMatch'), t.match || '');
    var bo = [1, 3, 5, 7].indexOf(Number(t.bestOf)) >= 0 ? String(t.bestOf) : '1';
    if ($('tourBestOf').value !== bo) $('tourBestOf').value = bo;
    setVal($('tourDate'), t.date || '');
  }

  function saveTournament() {
    var btn = $('btnSaveTournament');
    if (busy(btn)) return;
    var name = $('tourName').value.trim();
    var stage = $('tourStage').value.trim();
    var match = $('tourMatch').value.trim();
    var date = $('tourDate').value.trim();
    var bestOf = parseInt($('tourBestOf').value, 10);
    if ([1, 3, 5, 7].indexOf(bestOf) < 0) bestOf = 1;
    if (!name) {
      toast('Tournament name cannot be empty.', 'err');
      return;
    }
    if (!stage) {
      toast('Stage / round cannot be empty.', 'err');
      return;
    }
    if (!match) {
      toast('Match / game cannot be empty.', 'err');
      return;
    }
    if (date && !/^\d{4}-\d{2}-\d{2}$/.test(date)) {
      toast('Date must be a valid YYYY-MM-DD value or left empty.', 'err');
      return;
    }
    setBusy(btn, true);
    api('PATCH', '/api/tournament', { name: name, stage: stage, match: match, bestOf: bestOf, date: date }).then(function (resp) {
      dirty.tour = false;
      toast('Tournament info saved', 'ok');
      return waitRevision(resp && resp.revision).then(function () {
        if (store && store.state) render();
      });
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  function resetTournament() {
    dirty.tour = false;
    if (store && store.state) syncTournament(store.state);
    refreshButtons();
  }

  // ---------------------------------------------------------------------
  // Display Settings & OBS URLs
  // ---------------------------------------------------------------------
  function renderDisplayUrls() {
    var origin = window.location.origin && window.location.origin !== 'null' ? window.location.origin : '';
    setVal($('displayUrl'), origin + '/display');
    setVal($('loadingUrl'), origin + '/loading');
    setVal($('frameUrl'), origin + '/frame');
    $('btnOpenDisplay').href = '/display';
    $('btnOpenLoading').href = '/loading';
    $('btnOpenFrame').href = '/frame';
  }

  function syncDisplay(st) {
    renderDisplayUrls();
    if (!st) return;
    var s = st.settings || {};
    var boxes = document.querySelectorAll('input[data-display-setting]');
    for (var i = 0; i < boxes.length; i++) {
      var key = boxes[i].getAttribute('data-display-setting');
      if (!key || dispPending[key]) continue;
      var val = onStreamDefault(key) ? s[key] !== false : !!s[key];
      if (boxes[i].checked !== val) boxes[i].checked = val;
      if (boxes[i].disabled) boxes[i].disabled = false;
    }
  }

  // onStreamDefault: toggles that default to ON (someone turning them off is
  // a change), versus opt-in toggles (pause indicator, chevrons to centre).
  function onStreamDefault(key) {
    return key === 'showTimer' || key === 'showTimerBar' || key === 'showActionLabel' ||
      key === 'showTournamentBar' || key === 'showScores';
  }

  function onDisplayToggle(box) {
    if (!box || !store) return;
    var key = box.getAttribute('data-display-setting');
    if (!key || dispPending[key] || !store.state) return;
    var val = !!box.checked;
    var s = store.state.settings || {};
    if (onStreamDefault(key) && (s[key] !== false) === val) return;
    if (!onStreamDefault(key) && !!s[key] === val) return;
    dispPending[key] = val;
    box.disabled = true;
    var patch = {};
    patch[key] = val;
    api('PATCH', '/api/settings', patch).then(function (res) {
      return waitRevision(res && res.revision, 4000).then(function () {
        return res;
      });
    }).catch(function (err) {
      if (err && !err.auth) fail(err);
    }).then(function () {
      delete dispPending[key];
      box.disabled = false;
      if (store && store.state) syncDisplay(store.state);
      else if (store) box.checked = !val;
    });
  }

  function legacyCopy(input) {
    if (!input) return false;
    try {
      input.focus();
      input.select();
      if (input.setSelectionRange) input.setSelectionRange(0, input.value.length);
      return !!document.execCommand('copy');
    } catch (copyErr) {
      return false;
    }
  }

  function copyUrl(input) {
    if (!input) return;
    var text = input.value || '';
    if (!text) return;
    var legacy = function () {
      var ok = legacyCopy(input);
      toast(ok ? 'URL copied to clipboard' : 'Could not copy automatically — the URL is selected, press Ctrl+C.', ok ? 'ok' : 'warn');
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        toast('URL copied to clipboard', 'ok');
      }, legacy);
    } else {
      legacy();
    }
  }

  // ---------------------------------------------------------------------
  // Data & Backup
  // ---------------------------------------------------------------------
  function renderData(st) {
    var d = st.draft || {};
    var status = d.status || 'idle';
    var counts = countSteps(st.sequence || []);
    setText($('dataRevText'), 'rev ' + (st.revision != null ? st.revision : '—'));
    setText($('dataSessionText'), statusBadgeText(status) + ' · ' + counts.turns + ' turns / ' + counts.steps + ' steps');
    setText($('dataHeroCount'), String(((store && store.heroes) || []).length));
    setText($('dataSpellCount'), String(((store && store.spells) || []).length));
    // Asset stats are an admin-only request: refresh them at most every 15 s.
    var now = Date.now();
    if (renderData._lastAssetAt === undefined || now - renderData._lastAssetAt > 15000) {
      renderData._lastAssetAt = now;
      loadAssetStats();
    }
  }

  function filenameFromDisposition(cd) {
    if (!cd) return '';
    var m = /filename\*?=(?:UTF-8''|")?([^";]+)/i.exec(cd);
    if (!m) return '';
    var raw = m[1].replace(/"$/, '').trim();
    if (!raw) return '';
    try {
      return decodeURIComponent(raw);
    } catch (decodeErr) {
      return raw;
    }
  }

  function downloadBackup() {
    var btn = $('btnBackup');
    if (busy(btn)) return;
    setBusy(btn, true);
    fetch('/api/backup', {
      method: 'GET',
      credentials: 'same-origin',
      headers: { 'Accept': 'application/zip, application/json' }
    }).then(function (res) {
      if (res.status === 401) {
        var authErr = new Error('Your session has expired. Redirecting to login…');
        authErr.auth = true;
        window.location.href = '/login';
        throw authErr;
      }
      if (!res.ok) {
        return res.text().then(function (text) {
          var msg = 'Backup failed (' + res.status + ')';
          try {
            var data = JSON.parse(text);
            if (data && (data.error || data.code)) msg = data.error || data.code;
          } catch (parseErr) {
            /* use default message */
          }
          var er = new Error(msg);
          er.status = res.status;
          throw er;
        });
      }
      var name = filenameFromDisposition(res.headers.get('Content-Disposition')) || 'mlbb-draft-backup.zip';
      return res.blob().then(function (blob) {
        var url = URL.createObjectURL(blob);
        var a = document.createElement('a');
        a.href = url;
        a.download = name;
        a.rel = 'noopener';
        a.style.display = 'none';
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        setTimeout(function () {
          try {
            URL.revokeObjectURL(url);
          } catch (revokeErr) {
            /* ignore */
          }
        }, 60000);
        toast('Backup downloaded (' + Math.max(1, Math.round(blob.size / 1024)) + ' KB)', 'ok');
      });
    }).catch(function (err) {
      if (err && !err.auth) fail(err);
    }).then(function () {
      setBusy(btn, false);
    });
  }

  function resetLocalDirty() {
    if (lockDlg) closeLockDialog(false);
    dirty.timer = false;
    dirty.seq = false;
    dirty.tour = false;
    dirty.team.blue = false;
    dirty.team.red = false;
    seqDraft = null;
    swapSel.blue = null;
    swapSel.red = null;
    sortPendingValue = null;
    dispPending = {};
    logoFailed.blue = '';
    logoFailed.red = '';
    var boxes = document.querySelectorAll('input[data-display-setting]');
    for (var b = 0; b < boxes.length; b++) boxes[b].disabled = false;
    for (var s = 0; s < SIDES.length; s++) {
      var rows = playerRows[SIDES[s]] || [];
      for (var r = 0; r < rows.length; r++) {
        rows[r].dirty = false;
        rows[r].badImg = '';
      }
    }
  }

  function restoreBackup() {
    var btn = $('btnRestore');
    if (busy(btn)) return;
    var input = $('restoreFile');
    var f = input.files && input.files[0];
    if (!f) {
      toast('Choose a backup .zip file first.', 'warn');
      return;
    }
    askConfirm({
      title: 'Restore Backup',
      message: 'Restore "' + f.name + '"? This replaces all current draft data, teams, catalog, settings and uploaded images. This cannot be undone.',
      okText: 'Restore Backup',
      danger: true
    }).then(function (ok) {
      if (!ok) return;
      var fd = new FormData();
      fd.append('file', f, f.name);
      setBusy(btn, true);
      api('POST', '/api/restore', fd).then(function (resp) {
        resetLocalDirty();
        toast('Backup restored', 'ok');
        return waitRevision(resp && resp.revision, 5000).then(function () {
          input.value = '';
          if (store && store.state) render();
          refreshButtons();
        });
      }).catch(fail).then(function () {
        setBusy(btn, false);
      });
    });
  }

  // ---------------------------------------------------------------------
  // Hero / Spell previews for the editor modals
  // ---------------------------------------------------------------------
  function showHeroPreview() {
    var img = $('heroPreviewImg');
    var fb = $('heroPreviewFb');
    var url = heroArtForEdit(heroEditing);
    var ok = !!url && DraftKit.isSafeUrl(url);
    fb.textContent = ok ? '\u00a0' : 'NO IMAGE';
    fb.hidden = ok;
    img.hidden = !ok;
    if (ok) {
      img.src = url;
      img.style.objectPosition = DraftKit.cropPosition(heroEditing || {});
    } else {
      img.removeAttribute('src');
    }
    updateHeroPreview();
    updateHeroAvatarPreview(heroEditing);
    updateHeroResizeInfo();
  }

  function previewHeroFile(file) {
    var img = $('heroPreviewImg');
    var fb = $('heroPreviewFb');
    revokeHeroPreview();
    if (!file) {
      showHeroPreview();
      return;
    }
    var url = '';
    try {
      url = URL.createObjectURL(file);
    } catch (objErr) {
      url = '';
    }
    if (!url) {
      showHeroPreview();
      return;
    }
    heroObjectUrl = url;
    fb.hidden = true;
    img.hidden = false;
    img.src = url;
    var av = $('heroAvatarImg');
    var afb = $('heroAvatarFb');
    if (av && afb) { av.src = url; av.hidden = false; afb.hidden = true; }
    setText($('heroImageKind'), 'New upload — saved as both avatar and portrait');
    updateHeroPreview();
    updateHeroResizeInfo();
  }

  function spellFallbackLetter() {
    var typed = $('spellName').value.trim();
    if (typed) return singleLetter(typed, '?');
    if (spellEditing) return singleLetter(spellEditing.name || spellEditing.id, '?');
    return '?';
  }

  function showSpellPreview() {
    var img = $('spellPreviewImg');
    var fb = $('spellPreviewFb');
    var url = spellEditing && spellEditing.img ? spellEditing.img : '';
    var ok = !!url && DraftKit.isSafeUrl(url);
    fb.textContent = spellFallbackLetter();
    fb.hidden = ok;
    img.hidden = !ok;
    if (ok) img.src = url;
    else img.removeAttribute('src');
  }

  function previewSpellFile(file) {
    var img = $('spellPreviewImg');
    var fb = $('spellPreviewFb');
    revokeSpellPreview();
    if (!file) {
      showSpellPreview();
      return;
    }
    var url = '';
    try {
      url = URL.createObjectURL(file);
    } catch (objErr) {
      url = '';
    }
    if (!url) {
      showSpellPreview();
      return;
    }
    spellObjectUrl = url;
    fb.hidden = true;
    img.hidden = false;
    img.src = url;
  }

  // ---------------------------------------------------------------------
  // Logout
  // ---------------------------------------------------------------------
  function logout() {
    var btn = $('btnLogout');
    if (busy(btn)) return;
    setBusy(btn, true);
    api('POST', '/api/logout', {}).then(function () {
      if (store) store.stop();
      window.location.href = '/login';
    }).catch(function (err) {
      setBusy(btn, false);
      fail(err);
    });
  }

  // ---------------------------------------------------------------------
  // Global render
  // ---------------------------------------------------------------------
  function render() {
    if (!store || !store.state) return;
    var st = store.state;
    syncLockDialog(st);
    renderHeader(st);
    renderDraft(st);
    syncTimerForm(st);
    renderOrder(st);
    renderTeam('blue', st);
    renderTeam('red', st);
    renderHeroPool(st);
    renderSpells(st);
    syncTournament(st);
    syncDisplay(st);
    syncLoadingSettings(st);
    renderData(st);
    headsFromStore();
    renderHeadsLive();
    renderLineup(st);
    refreshButtons();
  }

  // ---------------------------------------------------------------------
  // Broadcast Frame editor (v2): working copy, geometry, trim, HUD zones,
  // player-head mapping, calibration analyzer and migration undo.
  // ---------------------------------------------------------------------
  var frameEd = {
    id: '', profiles: [], working: null, hasWorking: false,
    presets: [], trimPresets: {}, calResult: null, backups: [], loaded: false, busy: false
  };

  function frameEl(prof, id) {
    var els = (prof && prof.elements) || [];
    for (var i = 0; i < els.length; i++) if (els[i] && els[i].id === id) return els[i];
    return null;
  }

  function frameHeadEl(prof, side) {
    var els = (prof && prof.elements) || [];
    for (var i = 0; i < els.length; i++) {
      var e = els[i];
      if (!e || e.type !== 'playerHeads') continue;
      var tag = String(e.id || '') + ' ' + String(e.bind || '') + ' ' + String((e.props && e.props.side) || '');
      if (side === 'red' && tag.toLowerCase().indexOf('red') >= 0) return e;
      if (side === 'blue' && tag.toLowerCase().indexOf('red') < 0) return e;
    }
    return null;
  }

  function frameParseHex(hex) {
    var s = String(hex || '').trim();
    if (/^#[0-9a-fA-F]{3}$/.test(s)) s = '#' + s[1] + s[1] + s[2] + s[2] + s[3] + s[3];
    if (!/^#[0-9a-fA-F]{6}$/.test(s)) return null;
    return [parseInt(s.slice(1, 3), 16), parseInt(s.slice(3, 5), 16), parseInt(s.slice(5, 7), 16)];
  }

  function frameLum(hex) {
    var rgb = frameParseHex(hex);
    if (!rgb) return null;
    function lin(c) {
      c = c / 255;
      return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
    }
    return 0.2126 * lin(rgb[0]) + 0.7152 * lin(rgb[1]) + 0.0722 * lin(rgb[2]);
  }

  function frameContrast(a, b) {
    var l1 = frameLum(a), l2 = frameLum(b);
    if (l1 === null || l2 === null) return 0;
    if (l1 < l2) { var t = l1; l1 = l2; l2 = t; }
    return (l1 + 0.05) / (l2 + 0.05);
  }

  function frameLighten(hex, amt) {
    var rgb = frameParseHex(hex);
    if (!rgb) return hex;
    function to(c) {
      var v = c + (255 - c) * amt;
      return Math.max(0, Math.min(255, Math.round(v)));
    }
    function h2(v) { var s = v.toString(16).toUpperCase(); return s.length < 2 ? '0' + s : s; }
    return '#' + h2(to(rgb[0])) + h2(to(rgb[1])) + h2(to(rgb[2]));
  }

  function frameRgba(hex, a) {
    var rgb = frameParseHex(hex);
    if (!rgb) return 'rgba(79, 216, 255, ' + a + ')';
    return 'rgba(' + rgb[0] + ', ' + rgb[1] + ', ' + rgb[2] + ', ' + a + ')';
  }

  function frameApplyTrim(hex) {
    var p = frameEd.working;
    if (!p || !frameParseHex(hex)) return;
    if (!p.theme) p.theme = {};
    var light = frameLighten(hex, 0.45);
    p.theme.trim = hex;
    p.theme.gold = hex;
    p.theme.trimLight = light;
    p.theme.goldLight = light;
    p.theme.trimGlow = frameRgba(hex, 0.22);
    p.theme.goldGlow = p.theme.trimGlow;
    paintFrameEditor();
  }

  function frameSetStatus(text, isErr) {
    var node = $('frameStatus');
    if (!node) return;
    node.textContent = text;
    node.style.color = isErr ? '#FF9A9A' : '';
  }

  function frameErrorText(err) {
    if (!err) return 'Request failed';
    if (err.code === 'FRAME_COVERS_HUD' && err.details && err.details.length) {
      var tags = [];
      for (var i = 0; i < err.details.length; i++) {
        var d = err.details[i] || {};
        tags.push((d.element || d.elementId || 'element') + ' → ' + (d.zone || d.zoneId || 'zone'));
      }
      return 'FRAME_COVERS_HUD: ' + tags.join('; ');
    }
    return err.message || 'Request failed';
  }

  function paintFrameEditor() {
    var p = frameEd.working;
    if (!p) return;
    var f = p.frame || {};
    setVal($('frameTopHeight'), String(Math.round(Number(f.topHeight) || 0)));
    setVal($('frameBottomHeight'), String(Math.round(Number(f.bottomHeight) || 0)));
    var link = $('frameLinkBottom');
    if (link) link.checked = !!f.linkBottomHeight;
    var winX = 0, winY = Number(f.topHeight) || 0;
    var winH = 1080 - winY - (Number(f.bottomHeight) || 0);
    setText($('frameWindowInfo'), 'Window: x=' + winX + ', y=' + Math.round(winY) + ', 1920 × ' + Math.max(0, Math.round(winH)));

    // Trim color + contrast warning (< 3:1 against frame base).
    var theme = p.theme || {};
    setVal($('frameTrimColor'), String(theme.trim || '#4FD8FF'));
    var warn = $('frameTrimWarn');
    var ratio = frameContrast(theme.trim, theme.base || '#0B1118');
    if (warn) {
      if (ratio < 3) {
        warn.hidden = false;
        warn.textContent = 'Contrast warning: trim ' + (theme.trim || '') + ' vs base ' + (theme.base || '') +
          ' is ' + ratio.toFixed(2) + ':1 (below 3:1).';
      } else {
        warn.hidden = true;
        warn.textContent = '';
      }
    }
    var at = $('frameApplyTrim');
    if (at) at.checked = !!p.applyTrimToOverlays;

    // Selected trim preset highlight.
    var sel = $('frameTrimPreset');
    if (sel) {
      var keys = Object.keys(frameEd.trimPresets || {});
      var cur = String(theme.trim || '').toUpperCase();
      sel.value = '';
      for (var k = 0; k < keys.length; k++) {
        if (String(frameEd.trimPresets[keys[k]] || '').toUpperCase() === cur) { sel.value = frameEd.trimPresets[keys[k]]; break; }
      }
    }

    paintFrameZones();
    paintFrameCovers();
    paintFrameContrast();
    paintFrameHeads();
    setText($('frameStatus'), frameEd.hasWorking
      ? 'Working copy loaded (unpublished). Profile ' + p.id + ' · schema v' + (p.schemaVersion || 0) +
        (p.migrationNote ? ' · ' + p.migrationNote : '')
      : 'Live profile ' + p.id + ' · schema v' + (p.schemaVersion || 0) +
        (p.migrationNote ? ' · ' + p.migrationNote : ''));
    $('frameStatus').style.color = '';
    $('btnFrameDiscard').disabled = !frameEd.hasWorking;
  }

  function paintFrameZones() {
    var host = $('frameZones');
    if (!host) return;
    clear(host);
    var p = frameEd.working;
    var zones = (p && p.protectedZones) || [];
    for (var i = 0; i < zones.length; i++) {
      (function (z, idx) {
        var row = el('div', 'frame-zone-row');
        var onBox = el('input');
        onBox.type = 'checkbox';
        onBox.checked = !!z.on;
        onBox.title = 'Protect this zone';
        onBox.addEventListener('change', function () { z.on = onBox.checked; });
        row.appendChild(onBox);
        var nameInp = el('input', 'inp');
        nameInp.type = 'text';
        nameInp.value = z.name || z.id || '';
        nameInp.setAttribute('aria-label', 'Zone name');
        nameInp.addEventListener('input', function () { z.name = nameInp.value; });
        row.appendChild(nameInp);
        var fields = ['x', 'y', 'w', 'h'];
        for (var k = 0; k < fields.length; k++) {
          (function (key) {
            var num = el('input', 'inp');
            num.type = 'number';
            num.value = String(Math.round(Number(z[key]) || 0));
            num.setAttribute('aria-label', key.toUpperCase());
            num.addEventListener('input', function () {
              var v = parseFloat(num.value);
              if (isFinite(v)) z[key] = v;
            });
            row.appendChild(num);
          })(fields[k]);
        }
        host.appendChild(row);
      })(zones[i], i);
    }
  }

  function frameWindowOf(p) {
    var f = (p && p.frame) || {};
    var top = Number(f.topHeight) || 0;
    var bot = Number(f.bottomHeight) || 0;
    return { x: 0, y: top, w: 1920, h: Math.max(1, 1080 - top - bot) };
  }

  function frameCoverWarningsClient(p) {
    var out = [];
    if (!p) return out;
    var win = frameWindowOf(p);
    var els = p.elements || [];
    var targets = p.coverTargets || [];
    for (var i = 0; i < els.length; i++) {
      var e = els[i];
      if (!e || e.type !== 'hudCover' || e.visible === false) continue;
      var tid = e.props && e.props.targetId;
      if (!tid) continue;
      var t = null;
      for (var j = 0; j < targets.length; j++) if (targets[j].id === tid) { t = targets[j]; break; }
      if (!t || !t.on) continue;
      var margin = 8;
      if (e.props && Number(e.props.coverMargin) > margin) margin = Number(e.props.coverMargin);
      var x0 = t.x - margin, y0 = t.y - margin, x1 = t.x + t.w + margin, y1 = t.y + t.h + margin;
      x0 = Math.max(win.x, x0); y0 = Math.max(win.y, y0);
      x1 = Math.min(win.x + win.w, x1); y1 = Math.min(win.y + win.h, y1);
      var inside = Number(e.x) <= x0 + 0.01 && Number(e.y) <= y0 + 0.01 &&
        Number(e.x) + Number(e.w) >= x1 - 0.01 && Number(e.y) + Number(e.h) >= y1 - 0.01;
      if (!inside) {
        out.push({
          code: 'COVER_INCOMPLETE', elementId: e.id, targetId: t.id, margin: margin,
          message: (e.name || e.id) + ' does not fully cover ' + (t.name || t.id) + ' plus the ' + margin + ' px margin'
        });
      }
    }
    return out;
  }

  function paintFrameContrast() {
    var p = frameEd.working;
    if (!p) return;
    var report = Array.isArray(p.contrastReport) && p.contrastReport.length ? p.contrastReport : contrastState.report;
    report = report || [];
    var fail = [];
    for (var i = 0; i < report.length; i++) if (report[i] && !report[i].pass) fail.push(report[i]);
    var covers = frameCoverWarningsClient(p);
    var badge = $('frameContrastBadge');
    if (badge) {
      if (!report.length) {
        badge.textContent = 'NO REPORT';
        badge.className = 'contrast-badge warn';
      } else if (fail.length) {
        badge.textContent = fail.length + ' WARNING' + (fail.length === 1 ? '' : 'S');
        badge.className = 'contrast-badge warn';
      } else {
        badge.textContent = 'ALL PASS';
        badge.className = 'contrast-badge ok';
      }
    }
    setText($('frameContrastSummary'), report.length
      ? ('Layout report: ' + (report.length - fail.length) + ' / ' + report.length + ' pass · ' +
        fail.length + ' warning' + (fail.length === 1 ? '' : 's') + ' (warnings never block publish).')
      : 'No contrast report yet. Save or Refresh report.');
    var host = $('frameContrastList');
    if (host) {
      clear(host);
      var shown = fail.length ? fail : report.slice(0, 40);
      for (var k = 0; k < shown.length; k++) {
        var f = shown[k];
        var row = el('div', 'contrast-row' + (f.pass ? ' pass' : ' fail'));
        row.appendChild(el('span', 'contrast-el', (f.element || f.elementId || 'element') + (f.elementId ? ' [' + f.elementId + ']' : '')));
        row.appendChild(el('span', 'contrast-ratio', Number(f.ratio || 0).toFixed(2) + ':1 / ' + Number(f.threshold || 0).toFixed(1)));
        row.appendChild(el('span', 'contrast-ink', String(f.ink || '')));
        var note = f.warning || '';
        if (f.backing) note += (note ? ' · ' : '') + 'backing plate';
        if (f.outline) note += (note ? ' · ' : '') + '3px outline';
        if (f.surface) note += (note ? ' · ' : '') + 'surface ' + f.surface;
        if (note) row.appendChild(el('span', 'contrast-note', note));
        host.appendChild(row);
      }
      if (!shown.length) host.appendChild(el('p', 'hint', 'All checks pass.'));
    }
    var cw = $('frameCoverWarnings');
    if (cw) {
      clear(cw);
      if (covers.length) {
        cw.appendChild(el('div', 'cover-warn-title', 'COVER_INCOMPLETE (non-blocking)'));
        for (var c = 0; c < covers.length; c++) {
          cw.appendChild(el('div', 'cover-warn-row', covers[c].message));
        }
      }
    }
  }

  function loadContrastReport() {
    return api('GET', '/api/frame/contrast-report').then(function (data) {
      data = data || {};
      contrastState = {
        total: data.total || 0, pass: data.pass || 0, fail: data.fail || 0,
        warnings: data.warnings || [], report: data.report || [],
        coverWarnings: data.coverWarnings || [], rev: data.rev || 0
      };
      paintFrameContrast();
      return data;
    }).catch(function () { return null; });
  }

  function paintFrameCovers() {
    var host = $('frameCoverTargets');
    if (!host) return;
    var p = frameEd.working;
    clear(host);
    var targets = (p && p.coverTargets) || [];
    if (!targets.length) {
      host.appendChild(el('p', 'hint', 'No cover targets yet. Add one to tell the hudCover what to hide.'));
      return;
    }
    var win = frameWindowOf(p);
    for (var i = 0; i < targets.length; i++) {
      (function (t) {
        var row = el('div', 'frame-cover-row');
        var onBox = el('input');
        onBox.type = 'checkbox';
        onBox.checked = t.on !== false;
        onBox.title = 'Use this cover target';
        onBox.addEventListener('change', function () { t.on = onBox.checked; paintFrameContrast(); });
        row.appendChild(onBox);
        var nameInp = el('input', 'inp');
        nameInp.type = 'text';
        nameInp.value = t.name || t.id || '';
        nameInp.setAttribute('aria-label', 'Cover target name');
        nameInp.addEventListener('input', function () { t.name = nameInp.value; });
        row.appendChild(nameInp);
        var fields = ['x', 'y', 'w', 'h'];
        for (var k = 0; k < fields.length; k++) {
          (function (key) {
            var num = el('input', 'inp');
            num.type = 'number';
            num.value = String(Math.round(Number(t[key]) || 0));
            num.setAttribute('aria-label', 'Cover target ' + key.toUpperCase());
            num.addEventListener('input', function () {
              var v = parseFloat(num.value);
              if (isFinite(v)) {
                t[key] = v;
                t.xPct = Math.round((t.x / win.w) * 10000) / 100;
                t.yPct = Math.round(((t.y - win.y) / win.h) * 10000) / 100;
                t.wPct = Math.round((t.w / win.w) * 10000) / 100;
                t.hPct = Math.round((t.h / win.h) * 10000) / 100;
                setText(pct, Math.round(t.xPct) + '% / ' + Math.round(t.yPct) + '% / ' +
                  Math.round(t.wPct) + '% / ' + Math.round(t.hPct) + '%');
                paintFrameContrast();
              }
            });
            row.appendChild(num);
          })(fields[k]);
        }
        t.xPct = Math.round((t.x / win.w) * 10000) / 100;
        t.yPct = Math.round(((t.y - win.y) / win.h) * 10000) / 100;
        t.wPct = Math.round((t.w / win.w) * 10000) / 100;
        t.hPct = Math.round((t.h / win.h) * 10000) / 100;
        var pct = el('span', 'cover-pct hint', Math.round(t.xPct) + '% / ' + Math.round(t.yPct) + '% / ' +
          Math.round(t.wPct) + '% / ' + Math.round(t.hPct) + '% of window');
        row.appendChild(pct);
        host.appendChild(row);
      })(targets[i]);
    }
  }

  function fitCoverToTargets(p) {
    if (!p) return false;
    var els = p.elements || [];
    var targets = p.coverTargets || [];
    var win = frameWindowOf(p);
    var changed = false;
    for (var i = 0; i < els.length; i++) {
      var e = els[i];
      if (!e || e.type !== 'hudCover') continue;
      var tid = e.props && e.props.targetId;
      var t = null;
      for (var j = 0; j < targets.length; j++) if (targets[j].id === tid && targets[j].on !== false) { t = targets[j]; break; }
      if (!t && targets.length) {
        for (var k = 0; k < targets.length; k++) if (targets[k].on !== false) { t = targets[k]; break; }
        if (t && e.props) e.props.targetId = t.id;
      }
      if (!t) continue;
      var margin = 8;
      if (e.props && Number(e.props.coverMargin) > margin) margin = Number(e.props.coverMargin);
      var x0 = Math.max(win.x, t.x - margin), y0 = Math.max(win.y, t.y - margin);
      var x1 = Math.min(win.x + win.w, t.x + t.w + margin), y1 = Math.min(win.y + win.h, t.y + t.h + margin);
      e.x = x0; e.y = y0; e.w = x1 - x0; e.h = y1 - y0;
      if (e.props && e.props.shape === 'polygon') {
        var ch = Number(e.props.chamferLeft) > 0 ? Number(e.props.chamferLeft) : 24;
        e.props.chamferLeft = ch;
        e.props.points = (x0 + ch) + ',' + y0 + ' ' + x1 + ',' + y0 + ' ' + x1 + ',' + y1 + ' ' +
          x0 + ',' + y1 + ' ' + x0 + ',' + (y0 + ch);
      }
      changed = true;
    }
    return changed;
  }

  function paintFrameHeads() {
    var p = frameEd.working;
    if (!p) return;
    SIDES.forEach(function (side) {
      var e = frameHeadEl(p, side);
      var pr = (e && e.props) || {};
      var sel = $(side === 'blue' ? 'frameHeadsOrderBlue' : 'frameHeadsOrderRed');
      var inp = $(side === 'blue' ? 'frameHeadsCustomBlue' : 'frameHeadsCustomRed');
      if (sel) sel.value = pr.order || 'pick';
      if (inp) {
        var co = Array.isArray(pr.customOrder) ? pr.customOrder : [];
        inp.value = co.join(',');
        inp.disabled = (pr.order || 'pick') !== 'custom';
      }
    });
  }

  function frameLoadList(selectId) {
    return api('GET', '/api/frame/profiles').then(function (data) {
      frameEd.profiles = data.profiles || [];
      var sel = $('frameProfileSel');
      if (sel) {
        clear(sel);
        for (var i = 0; i < frameEd.profiles.length; i++) {
          var pr = frameEd.profiles[i];
          sel.appendChild(makeSeqOption(pr.id, (pr.name || pr.id) + (pr.active ? ' (live)' : '')));
        }
        if (selectId) sel.value = selectId;
      }
      return data;
    });
  }

  function frameLoadWorking(id) {
    var q = id ? ('?id=' + encodeURIComponent(id)) : '';
    return api('GET', '/api/frame/working' + q).then(function (data) {
      frameEd.working = data.profile || null;
      frameEd.hasWorking = !!data.hasWorkingCopy;
      frameEd.id = (data.profile && data.profile.id) || id || data.activeId || '';
      paintFrameEditor();
      var sel = $('frameProfileSel');
      if (sel) sel.value = frameEd.id;
      return data;
    });
  }

  function frameLoadMigrations() {
    return api('GET', '/api/frame/migrations').then(function (data) {
      frameEd.backups = data.backups || [];
      paintFrameMigrations();
      return data;
    }).catch(function () { return { backups: [] }; });
  }

  function paintFrameMigrations() {
    var host = $('frameMigrationList');
    if (!host) return;
    clear(host);
    if (!frameEd.backups.length) {
      host.appendChild(el('p', 'hint', 'No v1 migration backups found.'));
      return;
    }
    frameEd.backups.forEach(function (b) {
      var row = el('div', 'frame-mig-row');
      var text = b.id + ' · ' + (b.name || '') + ' · ' + b.file +
        (b.undone ? ' · currently v1 (undo applied)' : '') +
        (b.migrationNote ? ' · ' + b.migrationNote : '');
      var label = el('div', 'hint', text);
      label.style.flex = '1 1 320px';
      label.style.margin = '0';
      row.appendChild(label);
      var undo = el('button', 'btn btn-ghost btn-sm', b.undone ? 'Undo applied' : 'Undo migration');
      undo.type = 'button';
      undo.disabled = !!b.undone;
      undo.addEventListener('click', function () {
        api('POST', '/api/frame/migrations/' + encodeURIComponent(b.id) + '/undo', {}).then(function () {
          toast('Restored v1 backup for ' + b.id, 'ok');
          return frameLoadList(frameEd.id).then(function () {
            if (frameEd.id === b.id) return frameLoadWorking(b.id);
          }).then(frameLoadMigrations);
        }).catch(function (err) { fail(err); });
      });
      row.appendChild(undo);
      var migrate = el('button', 'btn btn-ghost btn-sm', 'Migrate');
      migrate.type = 'button';
      migrate.addEventListener('click', function () {
        api('POST', '/api/frame/profiles/' + encodeURIComponent(b.id) + '/migrate', {}).then(function () {
          toast('Migrated ' + b.id + ' to schema v2', 'ok');
          return frameLoadList(frameEd.id).then(function () {
            if (frameEd.id === b.id) return frameLoadWorking(b.id);
          }).then(frameLoadMigrations);
        }).catch(function (err) { fail(err); });
      });
      row.appendChild(migrate);
      host.appendChild(row);
    });
  }

  function loadFrameEditor() {
    return Promise.all([
      api('GET', '/api/frame/calibration').catch(function () { return {}; }),
      api('GET', '/api/frame/profiles').catch(function () { return {}; }),
      api('GET', '/api/frame/working').catch(function () { return {}; }),
      api('GET', '/api/frame/migrations').catch(function () { return {}; }),
      api('GET', '/api/frame').catch(function () { return {}; })
    ]).then(function (res) {
      var cal = res[0] || {};
      frameEd.presets = cal.presets || [];
      frameEd.trimPresets = cal.trimPresets || {};
      frameEd.backups = (res[3] && res[3].backups) || [];
      if ($('frameTestPattern')) $('frameTestPattern').checked = !!(res[4] && res[4].testPattern);
      frameEd.profiles = (res[1] && res[1].profiles) || [];
      var sel = $('frameProfileSel');
      if (sel) {
        clear(sel);
        for (var i = 0; i < frameEd.profiles.length; i++) {
          var pr = frameEd.profiles[i];
          sel.appendChild(makeSeqOption(pr.id, (pr.name || pr.id) + (pr.active ? ' (live)' : '')));
        }
      }
      var calSel = $('frameCalPreset');
      if (calSel) {
        clear(calSel);
        for (var c = 0; c < frameEd.presets.length; c++) {
          calSel.appendChild(makeSeqOption(frameEd.presets[c].id, frameEd.presets[c].name || frameEd.presets[c].id));
        }
      }
      var trimSel = $('frameTrimPreset');
      if (trimSel) {
        clear(trimSel);
        trimSel.appendChild(makeSeqOption('', 'Custom'));
        var names = {
          aether_ice_cyan: 'Aether / Ice Cyan', silver_white: 'Silver-White',
          violet: 'Violet', emerald: 'Emerald', amber: 'Amber'
        };
        Object.keys(frameEd.trimPresets).forEach(function (key) {
          trimSel.appendChild(makeSeqOption(frameEd.trimPresets[key], names[key] || key));
        });
      }
      var w = res[2] || {};
      frameEd.working = w.profile || null;
      frameEd.hasWorking = !!w.hasWorkingCopy;
      frameEd.id = (w.profile && w.profile.id) || w.activeId || '';
      if (sel && frameEd.id) sel.value = frameEd.id;
      paintFrameEditor();
      paintFrameMigrations();
      loadContrastReport();
      frameEd.loaded = true;
      if (calSel && frameEd.presets.length) {
        var first = frameEd.presets[0];
        setVal($('frameCalW'), String(first.captureW || 2400));
        setVal($('frameCalH'), String(first.captureH || 1080));
      }
    }).catch(function (err) {
      frameSetStatus('Could not load frame editor: ' + frameErrorText(err), true);
    });
  }

  function frameWithBusy(btn, fn) {
    if (frameEd.busy) return;
    frameEd.busy = true;
    setBusy(btn, true);
    Promise.resolve().then(fn).catch(function (err) {
      if (err && err.auth) return;
      frameSetStatus(frameErrorText(err), true);
      toast(frameErrorText(err), 'err');
    }).then(function () {
      frameEd.busy = false;
      setBusy(btn, false);
    });
  }

  function saveFrameWorking(btn, quiet) {
    var p = frameEd.working;
    if (!p) return Promise.resolve();
    return api('PUT', '/api/frame/working', p).then(function () {
      frameEd.hasWorking = true;
      if (!quiet) frameSetStatus('Working copy saved (not yet live).');
      return frameLoadWorking(frameEd.id);
    });
  }

  function wireFrameEditor() {
    on('frameProfileSel', 'change', function () {
      var id = $('frameProfileSel').value;
      frameLoadWorking(id).catch(fail);
    });
    on('btnFrameNew', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () {
        return api('POST', '/api/frame/profiles', {}).then(function (resp) {
          var id = resp.profile && resp.profile.id;
          toast('Created profile ' + (id || ''), 'ok');
          return frameLoadList(id).then(function () { return frameLoadWorking(id); });
        });
      });
    });
    on('btnFrameSave', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    on('btnFramePublish', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () {
        return saveFrameWorking(ev.currentTarget, true).then(function () {
          var report = (frameEd.working && frameEd.working.contrastReport) || contrastState.report || [];
          var fails = report.filter(function (f) { return f && !f.pass; });
          if (fails.length) {
            var ok = window.confirm('Publish live with ' + fails.length + ' contrast warning' +
              (fails.length === 1 ? '' : 's') + '? Warnings never block publishing.');
            if (!ok) {
              frameSetStatus('Publish cancelled — ' + fails.length + ' contrast warning(s) remain in the report below.');
              return null;
            }
          }
          return api('POST', '/api/frame/publish', { id: frameEd.id });
        }).then(function (res) {
          if (res === null) return null;
          toast('Frame published live', 'ok');
          return frameLoadList(frameEd.id).then(function () { return frameLoadWorking(frameEd.id); }).then(function () {
            return loadContrastReport();
          });
        });
      });
    });
    on('btnFrameDiscard', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () {
        return api('DELETE', '/api/frame/working?id=' + encodeURIComponent(frameEd.id)).then(function () {
          toast('Working copy discarded', 'ok');
          return frameLoadWorking(frameEd.id);
        });
      });
    });
    on('frameTestPattern', 'change', function () {
      var on = !!$('frameTestPattern').checked;
      api('POST', '/api/frame/testpattern', { on: on }).then(function () {
        toast(on ? 'Calibration test pattern ON' : 'Test pattern OFF', 'ok');
      }).catch(function (err) {
        $('frameTestPattern').checked = !on;
        fail(err);
      });
    });
    function applyGeometry() {
      var p = frameEd.working;
      if (!p) return;
      var top = Math.max(0, Math.min(1080, toInt($('frameTopHeight').value, 135)));
      var bot = Math.max(0, Math.min(1080 - top, toInt($('frameBottomHeight').value, 96)));
      var link = !!$('frameLinkBottom').checked;
      p.frame = { topHeight: top, bottomHeight: bot, linkBottomHeight: link };
      var win = frameEl(p, 'window');
      if (!win) {
        for (var i = 0; i < (p.elements || []).length; i++) if (p.elements[i].type === 'window') { win = p.elements[i]; break; }
      }
      if (win) {
        win.x = 0;
        win.y = top;
        win.w = 1920;
        win.h = 1080 - top - bot;
      }
      paintFrameEditor();
    }
    ['frameTopHeight', 'frameBottomHeight', 'frameLinkBottom'].forEach(function (id) {
      on(id, 'change', applyGeometry);
    });
    on('btnFrameSaveZones', 'click', function (ev) {
      applyGeometry();
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    on('btnFrameFixContrast', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () {
        return saveFrameWorking(ev.currentTarget, true).then(function () {
          return loadContrastReport();
        }).then(function () {
          frameSetStatus('Contrast fix saved: ink:auto resolved to concrete colors on the working copy.');
          toast('Contrast engine re-ran and saved', 'ok');
        });
      });
    });
    on('btnFrameContrastReport', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () { return loadContrastReport(); });
    });
    on('btnFrameAddCover', 'click', function () {
      var p = frameEd.working;
      if (!p) return;
      if (!Array.isArray(p.coverTargets)) p.coverTargets = [];
      var n = p.coverTargets.length + 1;
      var id = 'cover' + n;
      while (p.coverTargets.some(function (t) { return t && t.id === id; })) {
        n++; id = 'cover' + n;
      }
      p.coverTargets.push({ id: id, name: 'Cover target ' + n, x: 1432, y: 135, w: 480, h: 80, on: true });
      paintFrameCovers();
      paintFrameContrast();
    });
    on('btnFrameFitCover', 'click', function (ev) {
      if (!frameEd.working) return;
      if (!fitCoverToTargets(frameEd.working)) {
        toast('No active cover target is linked to the hudCover panel.', 'warn');
        return;
      }
      paintFrameEditor();
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    on('btnFrameSaveCovers', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    on('btnFrameAddZone', 'click', function () {
      var p = frameEd.working;
      if (!p) return;
      if (!Array.isArray(p.protectedZones)) p.protectedZones = [];
      var n = p.protectedZones.length + 1;
      p.protectedZones.push({ id: 'zone' + n, name: 'Custom zone ' + n, x: 600, y: 135, w: 100, h: 100, on: false });
      paintFrameZones();
    });
    on('frameTrimPreset', 'change', function () {
      var hex = $('frameTrimPreset').value;
      if (/^#[0-9a-fA-F]{6}$/.test(hex)) frameApplyTrim(hex);
    });
    on('frameTrimColor', 'change', function () {
      frameApplyTrim($('frameTrimColor').value);
    });
    on('frameApplyTrim', 'change', function () {
      if (!frameEd.working) return;
      frameEd.working.applyTrimToOverlays = !!$('frameApplyTrim').checked;
    });
    on('btnFrameSaveHeads', 'click', function (ev) {
      applyFrameHeadsFromUi();
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    SIDES.forEach(function (side) {
      var sel = $(side === 'blue' ? 'frameHeadsOrderBlue' : 'frameHeadsOrderRed');
      var inp = $(side === 'blue' ? 'frameHeadsCustomBlue' : 'frameHeadsCustomRed');
      if (sel) sel.addEventListener('change', function () {
        if (inp) inp.disabled = sel.value !== 'custom';
      });
    });
    on('frameCalPreset', 'change', function () {
      var id = $('frameCalPreset').value;
      for (var i = 0; i < frameEd.presets.length; i++) {
        if (frameEd.presets[i].id === id) {
          var preset = frameEd.presets[i];
          setVal($('frameCalW'), String(preset.captureW));
          setVal($('frameCalH'), String(preset.captureH));
          // Phone presets carry their matching cover target; load it into the
          // working copy (never saved until the operator saves).
          if (frameEd.working && Array.isArray(preset.coverTargets) && preset.coverTargets.length) {
            if (!Array.isArray(frameEd.working.coverTargets)) frameEd.working.coverTargets = [];
            for (var t = 0; t < preset.coverTargets.length; t++) {
              var src = preset.coverTargets[t];
              var copy = { id: src.id, name: src.name, x: src.x, y: src.y, w: src.w, h: src.h, on: src.on !== false };
              var found = false;
              for (var w = 0; w < frameEd.working.coverTargets.length; w++) {
                if (frameEd.working.coverTargets[w].id === copy.id) {
                  frameEd.working.coverTargets[w] = copy;
                  found = true;
                  break;
                }
              }
              if (!found) frameEd.working.coverTargets.push(copy);
            }
            paintFrameCovers();
            paintFrameContrast();
          }
        }
      }
    });
    on('btnFrameAnalyze', 'click', function (ev) {
      frameWithBusy(ev.currentTarget, function () {
        var req = {
          preset: $('frameCalPreset').value,
          captureW: toInt($('frameCalW').value, 2400),
          captureH: toInt($('frameCalH').value, 1080)
        };
        if (frameEd.working && frameEd.working.frame) {
          req.topHeight = frameEd.working.frame.topHeight;
          req.bottomHeight = frameEd.working.frame.bottomHeight;
          req.linkBottomHeight = !!frameEd.working.frame.linkBottomHeight;
        }
        return api('POST', '/api/frame/calibration/analyze', req).then(function (resp) {
          frameEd.calResult = resp.result || null;
          var out = $('frameCalResult');
          if (out) out.textContent = JSON.stringify(frameEd.calResult, null, 2);
          $('frameCalApplyRow').hidden = !frameEd.calResult;
        });
      });
    });
    on('btnFrameApplyZones', 'click', function (ev) {
      var r = frameEd.calResult;
      if (!r || !frameEd.working) return;
      frameEd.working.protectedZones = (r.suggestedProtectedZones || []).slice();
      paintFrameZones();
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
    on('btnFrameApplyCover', 'click', function (ev) {
      var r = frameEd.calResult;
      if (!r || !frameEd.working) return;
      var sugg = r.suggestedCoverTargets || [];
      if (!sugg.length) {
        toast('No suggested cover target in the analyzer result.', 'warn');
        return;
      }
      if (!Array.isArray(frameEd.working.coverTargets)) frameEd.working.coverTargets = [];
      for (var i = 0; i < sugg.length; i++) {
        var src = sugg[i];
        var copy = { id: src.id, name: src.name, x: src.x, y: src.y, w: src.w, h: src.h, on: src.on !== false };
        var found = false;
        for (var j = 0; j < frameEd.working.coverTargets.length; j++) {
          if (frameEd.working.coverTargets[j].id === copy.id) {
            frameEd.working.coverTargets[j] = copy; found = true; break;
          }
        }
        if (!found) frameEd.working.coverTargets.push(copy);
      }
      paintFrameEditor();
      frameWithBusy(ev.currentTarget, function () { return saveFrameWorking(ev.currentTarget, false); });
    });
  }

  function applyFrameHeadsFromUi() {
    var p = frameEd.working;
    if (!p) return;
    SIDES.forEach(function (side) {
      var e = frameHeadEl(p, side);
      if (!e) return;
      if (!e.props) e.props = {};
      var sel = $(side === 'blue' ? 'frameHeadsOrderBlue' : 'frameHeadsOrderRed');
      var inp = $(side === 'blue' ? 'frameHeadsCustomBlue' : 'frameHeadsCustomRed');
      var order = sel ? sel.value : 'pick';
      e.props.order = order;
      if (order === 'custom') {
        var raw = inp ? inp.value : '';
        var parts = String(raw).split(',').map(function (s) { return s.trim(); }).filter(Boolean);
        e.props.customOrder = parts;
      }
    });
  }

  // ---------------------------------------------------------------------
  // Live player-head visibility (on air) + hotkeys
  // ---------------------------------------------------------------------
  function headsFromStore() {
    if (store && store.frameHeads && typeof store.frameHeads === 'object') {
      headsLive.visible = {
        blue: !!(store.frameHeads.visible && store.frameHeads.visible.blue),
        red: !!(store.frameHeads.visible && store.frameHeads.visible.red)
      };
      headsLive.hideAt = store.frameHeads.hideAt || 0;
      headsLive.loaded = true;
      return true;
    }
    return false;
  }

  function renderHeadsLive() {
    var v = headsLive.visible || {};
    var status = $('frameHeadsStatus');
    if (status) {
      var txt = 'Blue: ' + (v.blue ? 'SHOWN' : 'hidden') + ' · Red: ' + (v.red ? 'SHOWN' : 'hidden');
      if ((v.blue || v.red) && headsLive.hideAt) {
        var left = Math.max(0, Math.round((headsLive.hideAt - Date.now()) / 1000));
        txt += ' · auto-hide in ' + left + 's';
      }
      setText(status, txt);
    }
    var bb = $('btnHeadsBlue'), br = $('btnHeadsRed'), both = $('btnHeadsBoth');
    if (bb) { bb.textContent = v.blue ? 'Hide Blue' : 'Show Blue'; bb.classList.toggle('active-on', !!v.blue); }
    if (br) { br.textContent = v.red ? 'Hide Red' : 'Show Red'; br.classList.toggle('active-on', !!v.red); }
    if (both) both.textContent = (v.blue && v.red) ? 'Hide both' : 'Show both';
  }

  function loadHeadsState() {
    return api('GET', '/api/frame/heads').then(function (data) {
      if (data && data.visible) {
        headsLive.visible = { blue: !!data.visible.blue, red: !!data.visible.red };
        headsLive.hideAt = data.hideAt || 0;
        headsLive.loaded = true;
      }
      renderHeadsLive();
    }).catch(function () { /* keep defaults */ });
  }

  function toggleHeadsSide(side) {
    api('POST', '/api/frame/heads/toggle', { side: side }).then(function (res) {
      var h = (res && res.heads) || {};
      if (h.visible) {
        headsLive.visible = { blue: !!h.visible.blue, red: !!h.visible.red };
        headsLive.hideAt = h.hideAt || 0;
      }
      renderHeadsLive();
    }).catch(fail);
  }

  function setHeadsBoth() {
    var v = headsLive.visible || {};
    var show = !(v.blue && v.red);
    api('POST', '/api/frame/heads', { blue: show, red: show }).then(function (res) {
      var h = (res && res.heads) || {};
      if (h.visible) {
        headsLive.visible = { blue: !!h.visible.blue, red: !!h.visible.red };
        headsLive.hideAt = h.hideAt || 0;
      }
      renderHeadsLive();
    }).catch(fail);
  }

  function loadHotkeys() {
    var def = { blue: 'Alt+1', red: 'Alt+2', both: 'Alt+H' };
    try {
      var raw = window.localStorage.getItem(HOTKEY_KEY);
      if (raw) {
        var parsed = JSON.parse(raw);
        if (parsed && typeof parsed === 'object') {
          if (parsed.blue) def.blue = String(parsed.blue);
          if (parsed.red) def.red = String(parsed.red);
          if (parsed.both) def.both = String(parsed.both);
        }
      }
    } catch (e) { /* localStorage unavailable: keep defaults */ }
    return def;
  }

  function saveHotkeysFromUi() {
    var next = {
      blue: String($('hkBlue').value || '').trim() || 'Alt+1',
      red: String($('hkRed').value || '').trim() || 'Alt+2',
      both: String($('hkBoth').value || '').trim() || 'Alt+H'
    };
    try {
      window.localStorage.setItem(HOTKEY_KEY, JSON.stringify(next));
      toast('Hotkeys saved', 'ok');
    } catch (e) {
      toast('Could not save hotkeys in this browser.', 'warn');
    }
    setVal($('hkBlue'), next.blue); setVal($('hkRed'), next.red); setVal($('hkBoth'), next.both);
    return next;
  }

  function matchHotkey(ev, spec) {
    var parts = String(spec || '').split('+').map(function (s) { return s.trim().toLowerCase(); }).filter(Boolean);
    if (!parts.length) return false;
    var key = parts[parts.length - 1];
    var needAlt = parts.indexOf('alt') >= 0, needCtrl = parts.indexOf('ctrl') >= 0 || parts.indexOf('control') >= 0;
    var needShift = parts.indexOf('shift') >= 0;
    if (!!ev.altKey !== needAlt || !!ev.ctrlKey !== needCtrl || !!ev.shiftKey !== needShift) return false;
    if (ev.metaKey) return false;
    var got = String(ev.key || '').toLowerCase();
    if (key === 'space') key = ' ';
    return got === key;
  }

  function handleHeadHotkey(ev) {
    var tag = ev.target && ev.target.tagName ? String(ev.target.tagName).toLowerCase() : '';
    var typing = tag === 'input' || tag === 'textarea' || tag === 'select' ||
      (ev.target && ev.target.isContentEditable);
    if (typing && !ev.altKey && !ev.ctrlKey && !ev.metaKey) return false;
    var hk = loadHotkeys();
    if (matchHotkey(ev, hk.blue)) { ev.preventDefault(); toggleHeadsSide('blue'); return true; }
    if (matchHotkey(ev, hk.red)) { ev.preventDefault(); toggleHeadsSide('red'); return true; }
    if (matchHotkey(ev, hk.both)) { ev.preventDefault(); setHeadsBoth(); return true; }
    return false;
  }

  // Lineup row move via Alt+↑ / Alt+↓
  function onLineupRowKey(ev) {
    if (ev.altKey && !ev.ctrlKey && !ev.metaKey) {
      var row = ev.target && ev.target.closest ? ev.target.closest('.lineup-row') : null;
      if (!row) return;
      var rowIdx = Number(row.getAttribute('data-row'));
      if (ev.key === 'ArrowUp') { ev.preventDefault(); moveRow(lineupUi.side, rowIdx, -1); }
      if (ev.key === 'ArrowDown') { ev.preventDefault(); moveRow(lineupUi.side, rowIdx, 1); }
    }
  }
  window.addEventListener('keydown', onLineupRowKey);

  // ---------------------------------------------------------------------
  // Lineup panel (admin Frame -> Player heads)
  // ---------------------------------------------------------------------
  function lineupTeamId(team) {
    var c = String((team && team.code) || '').trim();
    if (c) return c;
    var n = String((team && team.name) || '').trim();
    return n || 'team';
  }

  function lineupDraftOrder(st, side) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []).slice();
    picks.sort(function (a, b) {
      return (Number(a.slot) || 0) - (Number(b.slot) || 0) || 0;
    });
    var used = [false, false, false, false, false], out = [];
    for (var i = 0; i < picks.length; i++) {
      var pi = Number(picks[i].playerIndex);
      if (picks[i].skipped || pi < 0 || pi > 4 || used[pi]) continue;
      used[pi] = true; out.push(pi);
    }
    for (var k = 0; k < 5; k++) if (!used[k]) out.push(k);
    return out;
  }

  function lineupLaneOrder(st, side) {
    var players = (st[side] && st[side].players) || [];
    var rows = [];
    for (var i = 0; i < 5; i++) {
      var role = String((players[i] && players[i].role) || '').toLowerCase();
      var idx = role.indexOf('exp') === 0 ? 0 : role.indexOf('jungle') === 0 ? 1 : role.indexOf('mid') === 0 ? 2 :
        role.indexOf('gold') === 0 ? 3 : role.indexOf('roam') === 0 ? 4 : 5;
      rows.push({ pi: i, idx: idx });
    }
    rows.sort(function (a, b) { return a.idx - b.idx || a.pi - b.pi; });
    return rows.map(function (r) { return r.pi; });
  }

  function lineupStored(st, side) {
    var team = st[side] || {};
    var tid = lineupTeamId(team);
    var gameNo = st.tournament ? Number(st.tournament.gameNo) || 0 : 0;
    var list = st.lineups || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].teamId === tid && Number(list[i].gameNo) === gameNo) return list[i];
    }
    return { teamId: tid, gameNo: gameNo, mode: 'custom', order: [0, 1, 2, 3, 4] };
  }

  function lineupPickFor(st, side, pi) {
    var picks = (st.draft && st.draft.picks && st.draft.picks[side]) || [];
    for (var i = 0; i < picks.length; i++) {
      var l = picks[i];
      if (l && !l.skipped && Number(l.playerIndex) === Number(pi) && l.heroId) return l;
    }
    return null;
  }

  function lineupEffective(st, side, rec) {
    var mode = rec.mode || 'draft';
    if (mode === 'player') return [0, 1, 2, 3, 4];
    if (mode === 'lane') return lineupLaneOrder(st, side);
    if (mode === 'custom' || mode === 'heroes') {
      if (Array.isArray(rec.order) && rec.order.length === 5) {
        if (mode === 'custom') return rec.order.slice();
        var mapped = [], byPlayer = {};
        for (var i = 0; i < 5; i++) {
          var l = lineupPickFor(st, side, i);
          if (l) byPlayer[Number(l.heroId)] = i;
        }
        var ok = true;
        for (var h = 0; h < 5; h++) {
          var pi = byPlayer[Number(rec.heroes && rec.heroes[h])];
          if (pi === undefined) { ok = false; break; }
          mapped.push(pi);
        }
        if (ok) return mapped;
        return rec.order.slice();
      }
    }
    return lineupDraftOrder(st, side);
  }

  function lineupKey(st, side, rec) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []);
    var sig = picks.map(function (l) { return l ? (l.slot + ':' + l.playerIndex + ':' + (l.heroId || 0)) : ''; }).join(',');
    return side + '|' + rec.teamId + '|' + rec.gameNo + '|' + (rec.mode || 'custom') + '|' +
      JSON.stringify(rec.order || []) + '|' + JSON.stringify(rec.heroes || []) + '|' + sig;
  }

  function lineupSidePickedHeroes(st, side) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []).slice();
    picks.sort(function (a, b) { return (Number(a.slot) || 0) - (Number(b.slot) || 0); });
    var out = [];
    for (var i = 0; i < picks.length; i++) {
      var l = picks[i];
      if (!l || l.skipped || !l.heroId) continue;
      var exists = false;
      for (var k = 0; k < out.length; k++) if (Number(out[k].heroId) === Number(l.heroId)) exists = true;
      if (!exists) out.push(l);
      if (out.length >= 5) break;
    }
    return out;
  }

  function renderLineup(st) {
    if (!st || !$('lineupRows')) return;
    var side = lineupUi.side === 'red' ? 'red' : 'blue';
    var rec = lineupStored(st, side);
    var key = lineupKey(st, side, rec);
    if (lineupUi.key !== key || !lineupUi.draft) {
      lineupUi.key = key;
      lineupUi.draft = lineupEffective(st, side, rec);
      lineupUi.mode = rec.mode || 'custom';
      var picked = lineupSidePickedHeroes(st, side);
      lineupUi.heroOrder = picked.map(function (l) { return Number(l.heroId); });
      while (lineupUi.heroOrder.length < 5) lineupUi.heroOrder.push(0);
      if (Array.isArray(rec.heroes) && rec.mode === 'heroes' && rec.heroes.length === 5) {
        var any = false;
        for (var z = 0; z < 5; z++) if (rec.heroes[z]) any = true;
        if (any) lineupUi.heroOrder = rec.heroes.map(function (v) { return Number(v) || 0; });
      }
    }
    var modeSel = $('lineupMode');
    if (modeSel && modeSel.value !== lineupUi.mode) modeSel.value = lineupUi.mode;
    var bBtn = $('btnLineupBlue'), rBtn = $('btnLineupRed');
    if (bBtn) bBtn.classList.toggle('active', side === 'blue');
    if (rBtn) rBtn.classList.toggle('active', side === 'red');
    var team = st[side] || {};
    var players = team.players || [];
    var gameNo = rec.gameNo;
    setText($('lineupStatus'), sideUpper(side) + ' · ' + (team.name || 'Team') + ' · Game ' + (gameNo < 1 ? 1 : gameNo) +
      ' · ' + (lineupUi.mode === 'draft' ? 'Draft order' : lineupUi.mode === 'player' ? 'Player number' :
        lineupUi.mode === 'lane' ? 'Lane order' : lineupUi.mode === 'custom' ? 'Custom drag' : 'By in-game heroes'));
    var host = $('lineupRows');
    clear(host);
    var guides = $('lineupGuides');
    if (guides && !guides.children.length) {
      for (var g = 0; g < 5; g++) guides.appendChild(el('div', 'lineup-guide'));
    }
    var hiddenOnAir = !(headsLive.visible && headsLive.visible[side]);
    if (lineupUi.mode === 'heroes') {
      renderLineupByHeroes(st, side, host, hiddenOnAir);
      return;
    }
    var canDrag = lineupUi.mode === 'custom';
    for (var row = 0; row < 5; row++) {
      (function (rowIdx) {
        var pi = Number(lineupUi.draft[rowIdx]);
        if (!(pi >= 0 && pi < 5)) pi = rowIdx;
        var p = players[pi] || {};
        var line = lineupPickFor(st, side, pi);
        var hero = line ? store.hero(line.heroId) : null;
        var elRow = el('div', 'lineup-row');
        if (canDrag) elRow.setAttribute('draggable', 'true');
        if (hiddenOnAir) elRow.classList.add('ghost-on-air');
        elRow.setAttribute('data-pi', String(pi));
        elRow.setAttribute('data-row', String(rowIdx));
        elRow.appendChild(el('span', 'lineup-grip', canDrag ? '⋮⋮' : '·'));
        elRow.appendChild(el('span', 'lineup-num', String(rowIdx + 1)));
        // Up/Down buttons for reordering.
        var btns = el('div', 'lineup-btns');
        var upBtn = el('button', 'btn btn-link btn-sm', '↑');
        upBtn.setAttribute('aria-label', 'Move player up');
        upBtn.title = 'Move player up (Alt+↑)';
        upBtn.disabled = rowIdx === 0;
        upBtn.addEventListener('click', function (ev) { ev.preventDefault(); moveRow(side, rowIdx, -1); });
        var downBtn = el('button', 'btn btn-link btn-sm', '↓');
        downBtn.setAttribute('aria-label', 'Move player down');
        downBtn.title = 'Move player down (Alt+↓)';
        downBtn.disabled = rowIdx === 4;
        downBtn.addEventListener('click', function (ev) { ev.preventDefault(); moveRow(side, rowIdx, 1); });
        btns.appendChild(upBtn);
        btns.appendChild(downBtn);
        elRow.appendChild(btns);
        var head = el('div', 'lineup-head');
        mountThumb(head, p.headImg || p.img || '', '50% 20%', initialsOf(p.name, '?'), 'thumb-fb');
        // Admin preview always shows the picked-hero badge (even when off on air).
        if (hero) {
          var hb = el('span', 'head-badge');
          var hbi = el('img');
          var hbUrl = DraftKit.isSafeUrl(store.heroThumb(hero)) ? store.heroThumb(hero) : '';
          if (hbUrl) { hbi.src = hbUrl; hbi.alt = ''; } else hbi.alt = initialsOf(hero.name, '?');
          hb.appendChild(hbi);
          head.appendChild(hb);
        }
        elRow.appendChild(head);
        if (hiddenOnAir) elRow.appendChild(el('span', 'ghost-chip', 'HIDDEN ON AIR'));
        var who = el('div', 'lineup-who');
        who.appendChild(el('div', 'lineup-player', p.name || ('Player ' + (pi + 1))));
        who.appendChild(el('div', 'hint', p.role || '—'));
        elRow.appendChild(who);
        var heroBox = el('div', 'lineup-hero');
        if (hero) {
          var hav = el('div', 'lineup-hero-av');
          mountThumb(hav, store.heroThumb(hero), '50% 50%', initialsOf(hero.name, '?'), 'thumb-fb');
          heroBox.appendChild(hav);
          heroBox.appendChild(el('span', 'lineup-hero-name', hero.name || 'Hero'));
        } else {
          heroBox.appendChild(el('span', 'hint', 'No pick yet'));
        }
        elRow.appendChild(heroBox);
        elRow.addEventListener('dragstart', function (ev) {
          lineupUi.dragFrom = rowIdx;
          if (ev.dataTransfer) {
            ev.dataTransfer.effectAllowed = 'move';
            try { ev.dataTransfer.setData('text/plain', String(rowIdx)); } catch (e) { /* ignore */ }
          }
          elRow.classList.add('dragging');
        });
        elRow.addEventListener('dragend', function () { elRow.classList.remove('dragging'); });
        elRow.addEventListener('dragover', function (ev) { ev.preventDefault(); });
        elRow.addEventListener('drop', function (ev) {
          ev.preventDefault();
          var from = lineupUi.dragFrom;
          if (from === null || from === undefined || from < 0) {
            var raw = ev.dataTransfer ? ev.dataTransfer.getData('text/plain') : '';
            from = toInt(raw, -1);
          }
          if (from < 0 || from > 4 || from === rowIdx) return;
          var moved = lineupUi.draft.splice(from, 1)[0];
          lineupUi.draft.splice(rowIdx, 0, moved);
          lineupUi.mode = 'custom';
          if (store && store.state) renderLineup(store.state);
        });
        host.appendChild(elRow);
      })(row);
    }
  }

  function moveRow(side, from, delta) {
    if (lineupUi.busy) return;
    lineupUi.busy = true;
    var to = from + delta;
    if (to < 0 || to > 4) { lineupUi.busy = false; return; }
    api('POST', '/api/lineup/' + side + '/move', {
      from: from, to: to, expectedRev: Number(store.state.revision) || 0
    }).then(function (res) {
      lineupUi.busy = false;
      if (res && res.order) {
        // Update local draft order from the server's returned order.
        lineupUi.draft = res.order.map(function (v) { return Number(v); });
        lineupUi.mode = 'custom';
        if (store && store.state) renderLineup(store.state);
        // Show "Saved" feedback.
        toast('Lineup reordered', 'ok');
      }
    }).catch(function (err) {
      lineupUi.busy = false;
      var msg = err && err.code === 'STALE_LINEUP' ? 'STALE_LINEUP: reload and retry.' :
        err && err.code === 'INVALID_ORDER' ? 'INVALID_ORDER: choose valid rows.' :
          err && err.message ? err.message : 'Request failed';
      toast(msg, 'warn');
    });
  }

  function renderLineupByHeroes(st, side, host, hiddenOnAir) {
    var picked = lineupSidePickedHeroes(st, side);
    var byId = {};
    for (var i = 0; i < picked.length; i++) byId[Number(picked[i].heroId)] = picked[i];
    for (var row = 0; row < 5; row++) {
      (function (rowIdx) {
        var rowEl = el('div', 'lineup-row lineup-row-hero');
        if (hiddenOnAir) rowEl.classList.add('ghost-on-air');
        rowEl.appendChild(el('span', 'lineup-grip', '·'));
        rowEl.appendChild(el('span', 'lineup-num', String(rowIdx + 1)));
        if (hiddenOnAir) rowEl.appendChild(el('span', 'ghost-chip', 'HIDDEN ON AIR'));
        var chosen = Number(lineupUi.heroOrder[rowIdx]) || 0;
        var sel = el('select', 'inp inp-sm lineup-hero-select');
        sel.setAttribute('aria-label', 'Hero for row ' + (rowIdx + 1));
        sel.appendChild(makeSeqOption('', picked.length ? 'Choose picked hero…' : 'Draft not complete'));
        for (var h = 0; h < picked.length; h++) {
          var hid = Number(picked[h].heroId);
          var hero = store.hero(hid);
          var usedElsewhere = false;
          for (var q = 0; q < 5; q++) if (q !== rowIdx && Number(lineupUi.heroOrder[q]) === hid) usedElsewhere = true;
          var opt = makeSeqOption(String(hid), (hero && hero.name) || ('Hero ' + hid));
          if (usedElsewhere) { opt.disabled = true; opt.textContent += ' (used)'; }
          sel.appendChild(opt);
        }
        sel.value = chosen ? String(chosen) : '';
        sel.addEventListener('change', function () {
          lineupUi.heroOrder[rowIdx] = toInt(sel.value, 0);
          if (store && store.state) renderLineup(store.state);
        });
        rowEl.appendChild(sel);
        var hero = chosen ? store.hero(chosen) : null;
        var heroBox = el('div', 'lineup-hero');
        if (hero) {
          var hav = el('div', 'lineup-hero-av');
          mountThumb(hav, store.heroThumb(hero), '50% 50%', initialsOf(hero.name, '?'), 'thumb-fb');
          heroBox.appendChild(hav);
          heroBox.appendChild(el('span', 'lineup-hero-name', hero.name || 'Hero'));
          var line = byId[chosen];
          if (line) {
            var p = ((st[side] && st[side].players) || [])[Number(line.playerIndex)] || {};
            heroBox.appendChild(el('span', 'hint', ' → ' + (p.name || ('Player ' + (Number(line.playerIndex) + 1)))));
          }
        } else {
          heroBox.appendChild(el('span', 'hint', picked.length < 5 ? 'Waiting for all 5 picks' : 'Pick a hero'));
        }
        rowEl.appendChild(heroBox);
        host.appendChild(rowEl);
      })(row);
    }
  }

  function applyLineup() {
    if (lineupUi.busy || !store || !store.state) return;
    var side = lineupUi.side === 'red' ? 'red' : 'blue';
    var mode = $('lineupMode') ? $('lineupMode').value : 'draft';
    var btn = $('btnLineupApply');
    lineupUi.busy = true;
    setBusy(btn, true);
    var p;
    if (mode === 'heroes') {
      var ids = (lineupUi.heroOrder || []).map(function (v) { return Number(v) || 0; });
      if (ids.length !== 5 || ids.some(function (v) { return !v; })) {
        lineupUi.busy = false; setBusy(btn, false);
        toast('Choose the team’s five picked heroes in row order first.', 'warn');
        return;
      }
      p = api('POST', '/api/lineup/' + side + '/by-heroes', { heroIds: ids });
    } else if (mode === 'custom') {
      p = api('PUT', '/api/lineup/' + side, { mode: 'custom', order: (lineupUi.draft || []).map(function (v) { return Number(v); }) });
    } else {
      // Preset modes: compute the order and write it into custom, then stay custom.
      var body = { mode: mode };
      if (mode === 'draft') body.order = lineupDraftOrder(store.state, side);
      else if (mode === 'player') body.order = [0, 1, 2, 3, 4];
      else if (mode === 'lane') body.order = lineupLaneOrder(store.state, side);
      else if (mode === 'heroes') {
        var ids = (lineupUi.heroOrder || []).map(function (v) { return Number(v) || 0; });
        if (ids.length !== 5 || ids.some(function (v) { return !v; })) {
          lineupUi.busy = false; setBusy(btn, false);
          toast('Choose the team’s five picked heroes in row order first.', 'warn');
          return;
        }
        p = api('POST', '/api/lineup/' + side + '/by-heroes', { heroIds: ids });
      } else {
        p = null;
      }
      if (p) {
        p = api('PUT', '/api/lineup/' + side, body);
      }
    }
    p.then(function (res) {
      lineupUi.key = null;
      lineupUi.mode = 'custom'; // after apply, always stay in custom so it’s editable
      toast('Lineup updated', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store && store.state) { renderLineup(store.state); }
      });
    }).catch(function (err) {
      var msg = err && err.code === 'HERO_NOT_PICKED' ? 'HERO_NOT_PICKED: that hero was not picked by this team.' :
        err && err.code === 'DRAFT_INCOMPLETE' ? 'DRAFT_INCOMPLETE: lock all five picks for this team first.' :
          err && err.code === 'INVALID_ORDER' ? 'INVALID_ORDER: choose valid order.' : null;
      if (msg) toast(msg, 'warn'); else fail(err);
    }).then(function () {
      lineupUi.busy = false;
      setBusy(btn, false);
    });
  }

  function copyPreviousLineup() {
    if (lineupUi.busy || !store || !store.state) return;
    var side = lineupUi.side === 'red' ? 'red' : 'blue';
    var btn = $('btnLineupCopyPrev');
    lineupUi.busy = true;
    setBusy(btn, true);
    api('POST', '/api/lineup/' + side + '/copy-previous', {}).then(function (res) {
      lineupUi.key = null;
      toast('Copied previous-game lineup', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store && store.state) renderLineup(store.state);
      });
    }).catch(function (err) {
      if (err && err.code === 'NO_PREVIOUS_LINEUP') toast('No previous-game lineup exists for this team yet.', 'warn');
      else fail(err);
    }).then(function () {
      lineupUi.busy = false;
      setBusy(btn, false);
    });
  }

  function patchBoolSetting(key, val, label) {
    api('PATCH', '/api/settings', (function () { var o = {}; o[key] = !!val; return o; })()).then(function (res) {
      toast((label || 'Setting') + (val ? ' ON' : ' OFF'), 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store && store.state) render();
      });
    }).catch(function (err) {
      if (store && store.state) render();
      fail(err);
    });
  }

  // ---------------------------------------------------------------------
  // Camera feeds and centre logo
  // ---------------------------------------------------------------------
  function cameraFeedName(feed) {
    return String(feed && feed.name || '').trim();
  }

  function renderCameraFeedOptions(feeds) {
    var ids = ['cameraLeftFeed', 'cameraRightFeed', 'cameraTeamBlue', 'cameraTeamRed'];
    for (var i = 0; i < ids.length; i++) {
      var sel = $(ids[i]);
      if (!sel) continue;
      var old = sel.value;
      clear(sel);
      var first = el('option', '', ids[i].indexOf('Team') >= 0 ? 'No camera' : 'Automatic / none');
      first.value = '';
      sel.appendChild(first);
      for (var k = 0; k < feeds.length; k++) {
        var opt = el('option', '', cameraFeedName(feeds[k]) || feeds[k].id);
        opt.value = feeds[k].id;
        sel.appendChild(opt);
      }
      if (old) sel.value = old;
    }
  }

  function renderCameraFeedList() {
    var host = $('cameraFeedList');
    if (!host) return;
    clear(host);
    var config = cameraAdmin.config || {};
    var feeds = config.feeds || [];
    setText($('cameraFeedCount'), feeds.length + ' / 4');
    if (!feeds.length) {
      host.appendChild(el('p', 'hint', 'No camera feeds configured.'));
      return;
    }
    for (var i = 0; i < feeds.length; i++) {
      (function (feed) {
        var row = el('div', 'camera-feed-row');
        var main = el('div', 'camera-feed-main');
        main.appendChild(el('strong', '', cameraFeedName(feed) || 'Unnamed feed'));
        main.appendChild(el('span', 'muted small', String(feed.host || '') + (feed.streamId ? ' / ' + feed.streamId : '') +
          (feed.room ? ' · room ' + feed.room : '')));
        var status = feed.status && feed.status.state ? feed.status.state : 'unknown';
        main.appendChild(el('span', 'camera-feed-status', status));
        var actions = el('div', 'camera-feed-actions');
        var edit = el('button', 'btn btn-ghost btn-sm', 'Edit');
        edit.type = 'button';
        edit.addEventListener('click', function () {
          cameraAdmin.editingId = feed.id;
          cameraAdmin.parsed = null;
          stopCameraPreview('Paste the feed link again, then validate or update.');
          setVal($('cameraFeedName'), cameraFeedName(feed));
          setVal($('cameraFeedLink'), '');
          setVal($('cameraFeedRoom'), feed.room || 'view');
          setText($('cameraParseStatus'), 'Paste the feed link again, then validate or update.');
          $('cameraFeedLink').focus();
        });
        var del = el('button', 'btn btn-danger btn-sm', 'Delete');
        del.type = 'button';
        del.addEventListener('click', function () {
          if (!window.confirm('Delete this camera feed?')) return;
          api('DELETE', '/api/cameras/feeds/' + encodeURIComponent(feed.id), null).catch(function (err) {
            if (err && err.code === 'FEED_IN_USE') {
              if (window.confirm('This feed is in use. Remove it anyway?')) {
                api('DELETE', '/api/cameras/feeds/' + encodeURIComponent(feed.id) + '?force=true', null).then(loadCameraAdmin).catch(fail);
              }
            } else fail(err);
          }).then(function () { return loadCameraAdmin(); }).catch(fail);
        });
        actions.appendChild(edit); actions.appendChild(del);
        row.appendChild(main); row.appendChild(actions); host.appendChild(row);
      })(feeds[i]);
    }
  }

  function applyCameraConfig(config) {
    cameraAdmin.config = config || {};
    var feeds = cameraAdmin.config.feeds || [];
    renderCameraFeedOptions(feeds);
    if (store && store.state) {
      var blue = store.state.blue || {}, red = store.state.red || {};
      setVal($('cameraTeamBlue'), blue.cameraFeedId || '');
      setVal($('cameraTeamRed'), red.cameraFeedId || '');
    }
    var slots = cameraAdmin.config.slots || {};
    var left = slots.left || {}, right = slots.right || {};
    setVal($('cameraLeftBinding'), left.bindingMode || 'followTeam');
    setVal($('cameraLeftFeed'), left.feedId || '');
    setVal($('cameraRightBinding'), right.bindingMode || 'followTeam');
    setVal($('cameraRightFeed'), right.feedId || '');
    var ls = left.style || {}, rs = right.style || {};
    setVal($('cameraStylePreset'), ls.preset || 'esports');
    setVal($('cameraStyleAspect'), ls.aspect || '16:9');
    setVal($('cameraStyleFit'), ls.fit || 'cover');
    if ($('cameraStyleMirror')) $('cameraStyleMirror').checked = !!ls.mirror;
    var visible = cameraAdmin.config.visible || {};
    setText($('cameraStatusText'), 'Left: ' + (visible.left ? 'shown' : 'hidden') + ' · Right: ' + (visible.right ? 'shown' : 'hidden') +
      ' · Swapped: ' + (cameraAdmin.config.swapped ? 'yes' : 'no'));
    renderCameraFeedList();
  }

  function loadCameraAdmin() {
    return api('GET', '/api/cameras').then(applyCameraConfig).catch(function (err) {
      setText($('cameraStatusText'), 'Camera API unavailable: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function updateCameraPreviewSettings() {
    var wrap = $('cameraPreviewWrap');
    if (!wrap) return;
    var parts = String(($('cameraPreviewAspect') || {}).value || '16:9').split(':');
    var width = Number(parts[0]), height = Number(parts[1]);
    if (!(width > 0) || !(height > 0)) { width = 16; height = 9; }
    wrap.style.aspectRatio = width + ' / ' + height;
    wrap.classList.toggle('mirror', !!(($('cameraPreviewMirror') || {}).checked));
  }

  function stopCameraPreview(message) {
    var iframe = $('cameraFeedPreview'), wrap = $('cameraPreviewWrap'), button = $('btnCameraPreview');
    if (iframe) iframe.removeAttribute('src');
    if (wrap) wrap.hidden = true;
    if (button) {
      button.textContent = 'Start preview';
      button.disabled = !cameraViewerURL();
    }
    setText($('cameraPreviewStatus'), message || 'Validate a link before starting a muted preview.');
  }

  function cameraViewerURL() {
    if (!cameraAdmin.parsed || !cameraAdmin.parsed.iframeUrl) return '';
    try {
      var url = new URL(cameraAdmin.parsed.iframeUrl, window.location.href);
      var expectedHost = String(cameraAdmin.parsed.host || 'vdo.ninja').toLowerCase();
      if (url.protocol !== 'https:' || url.hostname.toLowerCase() !== expectedHost || !url.searchParams.get('view')) return '';
      return url.href;
    } catch (ignore) {
      return '';
    }
  }

  function updateCameraViewerLink() {
    var openViewer = $('btnCameraOpenViewer');
    var viewerURL = cameraViewerURL();
    if (openViewer) {
      openViewer.hidden = !viewerURL;
      if (viewerURL) openViewer.href = viewerURL;
      else openViewer.removeAttribute('href');
    }
    return viewerURL;
  }

  function startCameraPreview() {
    var wrap = $('cameraPreviewWrap'), iframe = $('cameraFeedPreview'), button = $('btnCameraPreview');
    var viewerURL = cameraViewerURL();
    if (!viewerURL || !wrap || !iframe || !button) {
      stopCameraPreview('Validate a VDO.Ninja link first.');
      return;
    }
    if (!wrap.hidden) return;
    updateCameraPreviewSettings();
    iframe.src = viewerURL;
    wrap.hidden = false;
    button.textContent = 'Stop preview';
    button.disabled = false;
    setText($('cameraPreviewStatus'), 'Muted preview opened. The camera must be actively publishing with this stream ID.');
  }

  function toggleCameraPreview() {
    var wrap = $('cameraPreviewWrap');
    if (wrap && !wrap.hidden) {
      stopCameraPreview('Preview stopped.');
      return;
    }
    startCameraPreview();
  }

  function cameraPreviewMessage(ev) {
    var iframe = $('cameraFeedPreview'), wrap = $('cameraPreviewWrap');
    if (!iframe || !wrap || wrap.hidden || !iframe.src || ev.source !== iframe.contentWindow) return;
    try {
      if (ev.origin !== new URL(iframe.src).origin) return;
    } catch (ignore) {
      return;
    }
    var data = ev.data;
    if (typeof data === 'string') {
      try { data = JSON.parse(data); } catch (ignoreJSON) { return; }
    }
    if (!data || data.action !== 'view-connection' || !data.UUID) return;
    setText($('cameraPreviewStatus'), data.value
      ? 'Camera connected. If the image is still blank, check the publisher camera and permissions.'
      : 'No camera is currently connected. Start publishing with this stream ID.');
  }

  function parseCameraLink() {
    var link = String($('cameraFeedLink').value || '').trim();
    var name = String($('cameraFeedName').value || '').trim();
    var room = String($('cameraFeedRoom').value || '').trim();
    if (!link) { setText($('cameraParseStatus'), 'Enter a VDO.Ninja link first.'); return; }
    cameraAdmin.parsed = null;
    updateCameraViewerLink();
    stopCameraPreview('Validating link…');
    setText($('cameraParseStatus'), 'Validating…');
    api('POST', '/api/cameras/feeds/parse', { name: name, link: link, room: room }).then(function (data) {
      cameraAdmin.parsed = data;
      var previewButton = $('btnCameraPreview');
      var viewerURL = updateCameraViewerLink();
      if (previewButton) previewButton.disabled = !viewerURL;
      setText($('cameraParseStatus'), 'Valid link' + (data && data.host ? ' · ' + data.host : '') +
        (data && data.warnings && data.warnings.length ? ' · ' + data.warnings.join(', ') : '.'));
      startCameraPreview();
      toast('Camera link validated', 'ok');
    }).catch(function (err) {
      cameraAdmin.parsed = null;
      updateCameraViewerLink();
      stopCameraPreview('Validate a link before starting a muted preview.');
      setText($('cameraParseStatus'), 'Invalid link: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function saveCameraFeed() {
    var link = String($('cameraFeedLink').value || '').trim();
    var name = String($('cameraFeedName').value || '').trim();
    var room = String($('cameraFeedRoom').value || '').trim();
    if (!link) { fail(new Error('Enter a VDO.Ninja link.')); return; }
    if (!name) { fail(new Error('Enter a feed name.')); return; }
    var editing = !!cameraAdmin.editingId;
    var method = editing ? 'PATCH' : 'POST';
    var path = editing ? '/api/cameras/feeds/' + encodeURIComponent(cameraAdmin.editingId) : '/api/cameras/feeds';
    api(method, path, { name: name, link: link, room: room }).then(function () {
      cameraAdmin.editingId = '';
      cameraAdmin.parsed = null;
      updateCameraViewerLink();
      stopCameraPreview('Feed saved. Validate another link to preview it.');
      setVal($('cameraFeedName'), '');
      setVal($('cameraFeedLink'), '');
      setVal($('cameraFeedRoom'), 'view');
      setText($('cameraParseStatus'), 'Feed saved.');
      toast(editing ? 'Camera feed updated' : 'Camera feed saved', 'ok');
      return loadCameraAdmin();
    }).catch(fail);
  }

  function saveCameraSlots() {
    var left = { bindingMode: $('cameraLeftBinding').value, feedId: $('cameraLeftFeed').value };
    var right = { bindingMode: $('cameraRightBinding').value, feedId: $('cameraRightFeed').value };
    Promise.all([
      api('PATCH', '/api/cameras/slots/left', left),
      api('PATCH', '/api/cameras/slots/right', right),
      api('PATCH', '/api/teams/blue', { cameraFeedId: $('cameraTeamBlue').value }),
      api('PATCH', '/api/teams/red', { cameraFeedId: $('cameraTeamRed').value })
    ]).then(function () {
      toast('Camera slots and team assignments saved', 'ok');
      return loadCameraAdmin();
    }).catch(fail);
  }

  function cameraStylePayload() {
    return { preset: $('cameraStylePreset').value, aspect: $('cameraStyleAspect').value, fit: $('cameraStyleFit').value,
      focalX: 0.5, focalY: 0.5, zoom: 1, mirror: !!$('cameraStyleMirror').checked,
      borderWidth: 3, borderColor: 'side', chamfer: 12, glow: 0.3, shadow: false,
      background: '#111318', labelMode: 'none', onNoSignal: 'placeholder', connectWhen: 'always' };
  }

  function saveCameraStyle(side) {
    api('PATCH', '/api/cameras/slots/' + side, { style: cameraStylePayload() }).then(function () {
      toast(sideTitle(side) + ' camera style saved', 'ok');
      return loadCameraAdmin();
    }).catch(fail);
  }

  function fitCameraSlot(side) {
    var aspect = $('cameraFitAspect') ? $('cameraFitAspect').value : '16:9';
    api('POST', '/api/frame/cameras/fit', { elementId: side === 'left' ? 'camera.blue' : 'camera.red', aspect: aspect })
      .then(function (data) {
        toast((sideTitle(side)) + ' camera fitted to free area', 'ok');
        if (data && data.warnings && data.warnings.length) toast(data.warnings.join(', '), 'warn');
      }).catch(fail);
  }

  function cameraVisibility(path, sides) {
    api('POST', path, { sides: sides }).then(loadCameraAdmin).catch(fail);
  }

  function logoPayloadFromDOM() {
    var p = {
      visible: !!$('frameLogoVisible').checked,
      mode: $('frameLogoMode') ? $('frameLogoMode').value : 'single',
      intervalSec: clampInt($('frameLogoInterval') ? $('frameLogoInterval').value : 8, 3, 60, 8),
      activeIndex: clampInt($('frameLogoActive') ? $('frameLogoActive').value : 0, 0, 3, 0),
      fit: $('frameLogoFit') ? $('frameLogoFit').value : 'contain',
      plate: !!($('frameLogoPlate') && $('frameLogoPlate').checked),
      shadow: !!($('frameLogoShadow') && $('frameLogoShadow').checked)
    };
    var fields = [
      ['x', 'frameLogoX'], ['y', 'frameLogoY'], ['w', 'frameLogoW'], ['h', 'frameLogoH'], ['opacity', 'frameLogoOpacity']
    ];
    for (var i = 0; i < fields.length; i++) {
      var node = $(fields[i][1]);
      if (!node) continue;
      var value = Number(node.value);
      if (isFinite(value)) p[fields[i][0]] = value;
    }
    if ($('frameLogoPlateTone')) p.plateTone = String($('frameLogoPlateTone').value || '').trim();
    return p;
  }

  function applyLogoConfig(data) {
    data = data || {};
    var logo = data.logo || data.config || data;
    var state = logo.logos || logo;
    var element = logo.element || {};
    var visible = state.visible;
    if (visible === undefined && typeof logo.visible === 'boolean') visible = logo.visible;
    if ($('frameLogoVisible')) $('frameLogoVisible').checked = !!visible;
    if (state.mode) setVal($('frameLogoMode'), state.mode);
    if (state.intervalSec !== undefined) setVal($('frameLogoInterval'), state.intervalSec);
    if (state.activeIndex !== undefined) setVal($('frameLogoActive'), state.activeIndex);
    if (element.x !== undefined) setVal($('frameLogoX'), element.x);
    if (element.y !== undefined) setVal($('frameLogoY'), element.y);
    if (element.w !== undefined) setVal($('frameLogoW'), element.w);
    if (element.h !== undefined) setVal($('frameLogoH'), element.h);
    if (element.opacity !== undefined) setVal($('frameLogoOpacity'), element.opacity);
    var props = element.props || {};
    if (props.fit) setVal($('frameLogoFit'), props.fit);
    if (props.plate !== undefined && $('frameLogoPlate')) $('frameLogoPlate').checked = !!props.plate;
    if (props.plateTone) setVal($('frameLogoPlateTone'), props.plateTone);
    if (props.shadow !== undefined && $('frameLogoShadow')) $('frameLogoShadow').checked = !!props.shadow;
    var items = logo.items || [];
    var activeSelect = $('frameLogoActive');
    if (activeSelect) {
      var active = state.activeIndex || 0;
      clear(activeSelect);
      if (!items.length) activeSelect.appendChild(el('option', '', 'No uploaded logos'));
      for (var i = 0; i < items.length; i++) {
        var opt = el('option', '', items[i].name || 'Logo ' + (i + 1));
        opt.value = String(i);
        activeSelect.appendChild(opt);
      }
      activeSelect.value = String(active);
    }
    var activeItem = items[state.activeIndex || 0] || null;
    var url = (activeItem && activeItem.url) || logo.url || logo.path || logo.src || data.url || '';
    var preview = $('frameLogoPreview');
    if (preview) {
      if (url) { preview.hidden = false; preview.src = url; } else preview.hidden = true;
    }
    setText($('frameLogoStatusBadge'), visible ? 'VISIBLE' : 'HIDDEN');
    setText($('frameLogoStatus'), url ? 'Logo loaded.' : 'Logo configuration loaded; no logo image is set.');
  }

  function loadFrameLogo() {
    return api('GET', '/api/frame/logo').then(applyLogoConfig).catch(function (err) {
      setText($('frameLogoStatusBadge'), 'UNAVAILABLE');
      setText($('frameLogoStatus'), 'Centre-logo API unavailable: ' + ((err && err.message) || 'Request failed'));
    });
  }

  function renderCasterAdminList() {
    var view = casterAdmin.view || {}, show = view.show || {}, list = view.casters || [];
    var host = $('frameCasterList');
    clear(host);
    if (!list.length) {
      host.appendChild(el('div', 'empty-state', 'No caster names yet. Add one above.'));
    }
    for (var i = 0; i < list.length; i++) {
      (function (caster) {
        var row = el('div', 'caster-admin-row');
        var pick = el('input');
        pick.type = 'radio'; pick.name = 'frameCasterTagSelected'; pick.value = caster.id;
        pick.checked = caster.id === show.cornerTagCasterId;
        pick.setAttribute('aria-label', 'Select ' + caster.name);
        pick.addEventListener('change', function () {
          if (pick.checked) selectCasterCornerTag(caster.id);
        });
        var name = el('input', 'inp inp-sm caster-admin-name');
        name.type = 'text'; name.maxLength = 40; name.value = caster.name || '';
        name.setAttribute('data-caster-id', caster.id);
        name.setAttribute('aria-label', 'Caster name');
        var remove = el('button', 'btn btn-danger btn-sm', 'Remove');
        remove.type = 'button'; remove.setAttribute('aria-label', 'Remove ' + caster.name);
        remove.addEventListener('click', function () { deleteCasterName(caster); });
        row.appendChild(pick); row.appendChild(name); row.appendChild(remove);
        host.appendChild(row);
      })(list[i]);
    }
    var add = $('btnFrameCasterAdd');
    if (add) add.disabled = list.length >= (view.max || 6);
    syncCasterAdminState(show);
  }

  function syncCasterAdminState(show) {
    show = show || {};
    if ($('frameCasterTagVisible')) $('frameCasterTagVisible').checked = show.cornerTagVisible === true;
    var host = $('frameCasterList');
    var radios = host ? host.querySelectorAll('input[name="frameCasterTagSelected"]') : [];
    for (var i = 0; i < radios.length; i++) radios[i].checked = radios[i].value === show.cornerTagCasterId;
    setText($('frameCasterTagBadge'), show.cornerTagVisible ? 'VISIBLE' : 'HIDDEN');
    setText($('frameCasterTagStatus'), show.cornerTagVisible
      ? 'Caster tag is showing: ' + (show.cornerTagName || 'selected caster')
      : (show.cornerTagCasterId ? 'Selected: ' + (show.cornerTagName || 'caster') + ' · tag hidden.' : 'Caster tag is hidden.'));
  }

  function applyCasterCornerTag(data) {
    if (data && Array.isArray(data.casters)) {
      casterAdmin.view = data;
      renderCasterAdminList();
    } else {
      casterAdmin.view = casterAdmin.view || {};
      if (data && data.show) casterAdmin.view.show = data.show;
      syncCasterAdminState(casterAdmin.view.show);
    }
  }

  function loadCasterCornerTag() {
    return api('GET', '/api/casters').then(importLegacyCasterTag).then(function (data) {
      applyCasterCornerTag(data);
    }).catch(function (err) {
      setText($('frameCasterTagBadge'), 'UNAVAILABLE');
      setText($('frameCasterTagStatus'), 'Caster settings unavailable: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function importLegacyCasterTag(view) {
    var show = view && view.show || {}, list = view && view.casters || [];
    if (!show.cornerTagName || show.cornerTagCasterId) return Promise.resolve(view);
    var existing = null;
    for (var i = 0; i < list.length; i++) {
      if (list[i].name === show.cornerTagName) { existing = list[i]; break; }
    }
    if (existing) {
      return api('PATCH', '/api/casters/corner-tag', {
        casterId: existing.id, visible: show.cornerTagVisible === true
      }).then(function () { return api('GET', '/api/casters'); });
    }
    if (list.length >= (view.max || 6)) return Promise.resolve(view);
    return api('POST', '/api/casters', { name: show.cornerTagName, visible: false }).then(function (created) {
      return api('PATCH', '/api/casters/corner-tag', {
        casterId: created.caster.id, visible: show.cornerTagVisible === true
      });
    }).then(function () { return api('GET', '/api/casters'); });
  }

  function selectCasterCornerTag(id) {
    var show = (casterAdmin.view && casterAdmin.view.show) || {};
    api('PATCH', '/api/casters/corner-tag', {
      casterId: id, visible: show.cornerTagVisible === true
    }).then(function (data) {
      applyCasterCornerTag(data);
    }).catch(fail);
  }

  function addCasterName() {
    var input = $('frameCasterNewName');
    var name = String(input && input.value || '').trim();
    if (!name) { fail(new Error('Enter a caster name first.')); return; }
    api('POST', '/api/casters', { name: name, visible: false }).then(function () {
      if (input) input.value = '';
      toast('Caster name added', 'ok');
      return loadCasterCornerTag();
    }).catch(fail);
  }

  function saveCasterNames() {
    var host = $('frameCasterList');
    var inputs = host ? host.querySelectorAll('[data-caster-id]') : [];
    var updates = [];
    for (var i = 0; i < inputs.length; i++) {
      var name = String(inputs[i].value || '').trim();
      if (!name) { fail(new Error('Caster names cannot be empty.')); return; }
      updates.push(api('PATCH', '/api/casters/' + encodeURIComponent(inputs[i].getAttribute('data-caster-id')), { name: name }));
    }
    Promise.all(updates).then(function () {
      toast('Caster names saved', 'ok');
      return loadCasterCornerTag();
    }).catch(fail);
  }

  function deleteCasterName(caster) {
    if (!window.confirm('Remove caster "' + caster.name + '"?')) return;
    api('DELETE', '/api/casters/' + encodeURIComponent(caster.id)).then(function () {
      toast('Caster name removed', 'ok');
      return loadCasterCornerTag();
    }).catch(fail);
  }

  function saveCasterCornerTag() {
    var show = (casterAdmin.view && casterAdmin.view.show) || {};
    var visible = !!$('frameCasterTagVisible').checked;
    var selectedID = show.cornerTagCasterId || '';
    if (visible && !selectedID && !show.cornerTagName) {
      fail(new Error('Select a caster before showing the name tag.'));
      return;
    }
    var body = selectedID
      ? { casterId: selectedID, visible: visible }
      : { name: show.cornerTagName || '', visible: visible };
    api('PATCH', '/api/casters/corner-tag', body).then(function (data) {
      applyCasterCornerTag(data);
      toast(visible ? 'Caster name tag shown' : 'Caster name tag hidden', 'ok');
    }).catch(fail);
  }

  function saveFrameLogo() {
    api('PUT', '/api/frame/logo', logoPayloadFromDOM()).then(function (data) {
      applyLogoConfig(data);
      toast('Centre logo configuration saved', 'ok');
    }).catch(fail);
  }

  function uploadFrameLogo() {
    var input = $('frameLogoFile');
    if (!input || !input.files || !input.files.length) { fail(new Error('Choose a logo image first.')); return; }
    var fd = new FormData();
    fd.append('file', input.files[0]);
    api('POST', '/api/frame/logo/upload', fd).then(function (data) {
      applyLogoConfig(data);
      if (data && data.stored) setText($('frameLogoStatus'), data.stored);
      toast('Centre logo uploaded', 'ok');
    }).catch(fail);
  }

  function frameLogoAction(path, label) {
    api('POST', path, {}).then(function (data) {
      applyLogoConfig(data);
      toast(label, 'ok');
    }).catch(fail);
  }

  // ---------------------------------------------------------------------
  // Event wiring
  // ---------------------------------------------------------------------
  function on(id, evt, fn) {
    var node = $(id);
    if (node) node.addEventListener(evt, fn);
  }

  function logoErrorHandler(side) {
    return function () {
      var img = $(side + 'LogoImg');
      var team = (store && store.state && store.state[side]) || {};
      var url = team.logo || '';
      if (url && img.getAttribute('src') === url) {
        logoFailed[side] = url;
        if (store && store.state) renderTeamLogo(side, team);
      }
    };
  }

  function wireUi() {
    window.addEventListener('hashchange', function () {
      activateSection(sectionFromHash(), false);
    });

    on('btnLogout', 'click', logout);

    on('btnCameraParse', 'click', parseCameraLink);
    on('btnCameraPreview', 'click', toggleCameraPreview);
    on('cameraPreviewAspect', 'change', updateCameraPreviewSettings);
    on('cameraPreviewMirror', 'change', updateCameraPreviewSettings);
    on('cameraFeedPreview', 'load', function () {
      if ($('cameraPreviewWrap') && !$('cameraPreviewWrap').hidden) {
        setText($('cameraPreviewStatus'), 'VDO.Ninja viewer loaded. Waiting for the camera to connect…');
      }
    });
    window.addEventListener('message', cameraPreviewMessage);
    on('cameraFeedLink', 'input', function () {
      cameraAdmin.parsed = null;
      updateCameraViewerLink();
      stopCameraPreview();
    });
    on('cameraFeedRoom', 'input', function () {
      cameraAdmin.parsed = null;
      updateCameraViewerLink();
      stopCameraPreview();
    });
    on('btnCameraAdd', 'click', saveCameraFeed);
    on('btnCameraSaveSlots', 'click', saveCameraSlots);
    on('btnCameraSaveStyleLeft', 'click', function () { saveCameraStyle('left'); });
    on('btnCameraSaveStyleRight', 'click', function () { saveCameraStyle('right'); });
    on('btnCameraShowLeft', 'click', function () { cameraVisibility('/api/cameras/show', ['left']); });
    on('btnCameraHideLeft', 'click', function () { cameraVisibility('/api/cameras/hide', ['left']); });
    on('btnCameraShowRight', 'click', function () { cameraVisibility('/api/cameras/show', ['right']); });
    on('btnCameraHideRight', 'click', function () { cameraVisibility('/api/cameras/hide', ['right']); });
    on('btnCameraToggleBoth', 'click', function () { cameraVisibility('/api/cameras/toggle', ['left', 'right']); });
    on('btnCameraSwap', 'click', function () { api('POST', '/api/cameras/swap', {}).then(loadCameraAdmin).catch(fail); });
    on('btnCameraResetSwap', 'click', function () { api('POST', '/api/cameras/swap/reset', {}).then(loadCameraAdmin).catch(fail); });
    on('btnCameraFitLeft', 'click', function () { fitCameraSlot('left'); });
    on('btnCameraFitRight', 'click', function () { fitCameraSlot('right'); });
    on('btnFrameLogoUpload', 'click', uploadFrameLogo);
    on('btnFrameCasterAdd', 'click', addCasterName);
    on('btnFrameCasterNamesSave', 'click', saveCasterNames);
    on('btnFrameCasterTagSave', 'click', saveCasterCornerTag);
    on('frameCasterNewName', 'keydown', function (ev) {
      if (ev.key === 'Enter') { ev.preventDefault(); addCasterName(); }
    });
    on('btnFrameLogoSave', 'click', saveFrameLogo);
    on('btnFrameLogoShow', 'click', function () { frameLogoAction('/api/frame/logo/show', 'Centre logo shown'); });
    on('btnFrameLogoHide', 'click', function () { frameLogoAction('/api/frame/logo/hide', 'Centre logo hidden'); });
    on('btnFrameLogoNext', 'click', function () { frameLogoAction('/api/frame/logo/next', 'Centre logo advanced'); });

    // --- Draft control ---
    on('btnStart', 'click', function () {
      runDraftAction('/api/draft/start', $('btnStart'), 'Draft started');
    });
    on('btnPause', 'click', function () {
      runDraftAction('/api/draft/pause', $('btnPause'), 'Draft paused');
    });
    on('btnResume', 'click', function () {
      runDraftAction('/api/draft/resume', $('btnResume'), 'Draft resumed');
    });
    on('btnSkipSlot', 'click', skipSlot);
    on('btnSkipTurn', 'click', skipTurn);
    on('btnUndo', 'click', function () {
      runDraftAction('/api/draft/undo', $('btnUndo'), 'Last action undone');
    });
    on('btnReset', 'click', resetDraft);
    on('btnFinishSwap', 'click', function () {
      runDraftAction('/api/draft/finish-swap', $('btnFinishSwap'), 'Swap phase finished');
    });

    on('quickSearch', 'input', function () {
      quickFilter.search = this.value;
      syncQuickClear();
      if (store && store.state) renderQuick(store.state);
    });
    on('quickSearch', 'keydown', function (ev) {
      if (ev.key !== 'Escape') return;
      if (this.value) {
        ev.preventDefault();
        ev.stopPropagation();
        setQuickSearch('', true);
      }
    });
    on('quickSearchClear', 'click', function () {
      setQuickSearch('', true);
    });

    // --- Live player heads toggles + hotkeys + lineup ---
    on('btnHeadsBlue', 'click', function () { toggleHeadsSide('blue'); });
    on('btnHeadsRed', 'click', function () { toggleHeadsSide('red'); });
    on('btnHeadsBoth', 'click', setHeadsBoth);
    on('btnSaveHotkeys', 'click', saveHotkeysFromUi);
    on('btnLineupBlue', 'click', function () {
      lineupUi.side = 'blue'; lineupUi.key = null;
      if (store && store.state) renderLineup(store.state);
    });
    on('btnLineupRed', 'click', function () {
      lineupUi.side = 'red'; lineupUi.key = null;
      if (store && store.state) renderLineup(store.state);
    });
    on('lineupMode', 'change', function () {
      var mode = this.value;
      if (!store || !store.state) return;
      var st = store.state, side = lineupUi.side === 'red' ? 'red' : 'blue';
      lineupUi.mode = mode;
      if (mode === 'draft') lineupUi.draft = lineupDraftOrder(st, side);
      else if (mode === 'player') lineupUi.draft = [0, 1, 2, 3, 4];
      else if (mode === 'lane') lineupUi.draft = lineupLaneOrder(st, side);
      else if (mode === 'heroes') {
        var picked = lineupSidePickedHeroes(st, side);
        lineupUi.heroOrder = picked.map(function (l) { return Number(l.heroId); });
        while (lineupUi.heroOrder.length < 5) lineupUi.heroOrder.push(0);
      }
    });

    // --- Reverse order and Reset to 1-5 buttons ---
    on('btnLineupReverse', 'click', function () {
      if (lineupUi.busy) return;
      api('POST', '/api/lineup/' + lineupUi.side + '/reverse').then(function (res) {
        if (res && res.order) {
          lineupUi.draft = res.order.map(function (v) { return Number(v); });
          lineupUi.mode = 'custom';
          if (store && store.state) renderLineup(store.state);
          toast('Order reversed', 'ok');
        }
      }).catch(function (err) {
        var msg = err && err.code === 'STALE_LINEUP' ? 'STALE_LINEUP: reload and retry.' :
          err && err.message ? err.message : 'Request failed';
        toast(msg, 'warn');
      });
    });
    on('btnLineupReset', 'click', function () {
      if (lineupUi.busy) return;
      api('POST', '/api/lineup/' + lineupUi.side + '/reset').then(function (res) {
        if (res && res.order) {
          lineupUi.draft = res.order.map(function (v) { return Number(v); });
          lineupUi.mode = 'custom';
          if (store && store.state) renderLineup(store.state);
          toast('Order reset to 1–5', 'ok');
        }
      }).catch(function (err) {
        var msg = err && err.code === 'STALE_LINEUP' ? 'STALE_LINEUP: reload and retry.' :
          err && err.message ? err.message : 'Request failed';
        toast(msg, 'warn');
      });
    });
    on('btnLineupApply', 'click', applyLineup);
    on('btnLineupCopyPrev', 'click', copyPreviousLineup);
    on('lineupKeepOrder', 'change', function () {
      patchBoolSetting('keepLineupOrder', this.checked, 'Keep lineup order');
    });
    on('lineupHeroBadge', 'change', function () {
      patchBoolSetting('showHeroBadge', this.checked, 'Hero badge on air');
    });

    // --- Lock confirm dialog ---
    on('lockCancelBtn', 'click', function () {
      closeLockDialog(true);
    });
    on('lockConfirmBtn', 'click', confirmLock);
    on('lockModal', 'click', function (ev) {
      if (ev.target === $('lockModal')) closeLockDialog(true);
    });
    on('lockPlayer', 'change', function () {
      if (!lockDlg) return;
      lockDlg.playerIndex = clampInt(this.value, 0, 4, 0);
      lockDlg.spellId = defaultSpellFor(store.state, lockDlg.side, lockDlg.playerIndex);
      lockDlg.serverMsg = '';
      paintLockDialog();
    });
    on('lockHeroSearch', 'input', function () {
      if (!lockDlg) return;
      lockDlg.heroQuery = this.value;
      var q = String(this.value || '').trim().toLowerCase();
      var heroes = store.heroes || [];
      var exactId = 0;
      if (q) {
        for (var h = 0; h < heroes.length; h++) {
          if (String(heroes[h].name || '').toLowerCase() === q) {
            exactId = Number(heroes[h].id);
            break;
          }
        }
      }
      lockDlg.heroId = exactId;
      lockDlg.heroOpen = true;
      lockDlg.highlight = -1;
      lockDlg.serverMsg = '';
      var items = lockFilteredHeroes(lockDlg.heroQuery);
      for (var k = 0; k < items.length; k++) {
        if (!items[k].used) {
          lockDlg.highlight = k;
          break;
        }
      }
      paintLockDialog();
    });
    on('lockHeroSearch', 'focus', function () {
      if (!lockDlg || lockDlg.heroOpen) return;
      lockDlg.heroOpen = true;
      paintLockHeroList();
    });
    on('lockHeroSearch', 'keydown', function (ev) {
      if (!lockDlg) return;
      if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp') return;
      ev.preventDefault();
      if (!lockDlg.heroOpen) {
        lockDlg.heroOpen = true;
        paintLockHeroList();
      }
      var items = lockFilteredHeroes(lockDlg.heroQuery);
      if (!items.length) return;
      var cur = lockDlg.highlight >= 0 ? lockDlg.highlight : (ev.key === 'ArrowDown' ? -1 : items.length);
      var step = ev.key === 'ArrowDown' ? 1 : -1;
      for (var tries = 0; tries < items.length; tries++) {
        cur += step;
        if (cur < 0) cur = items.length - 1;
        if (cur >= items.length) cur = 0;
        if (!items[cur].used) {
          lockDlg.highlight = cur;
          break;
        }
      }
      paintLockHeroList();
    });

    // --- Timer & rules ---
    var timerInputs = ['setBanTimer', 'setPickTimer', 'setSwapTimer', 'setPrepTimer', 'setOvertimeTimer', 'setAutoHideHeadsSec'];
    for (var t = 0; t < timerInputs.length; t++) on(timerInputs[t], 'input', markTimerDirty);
    on('setOnTimeout', 'change', markTimerDirty);
    var timerChecks = ['setAutoAdvance', 'setSoundAlerts', 'setWarnAt10', 'setCritAt5',
      'setKeepLineupOrder', 'setResetRoleChipAfterLock', 'setShowHeroBadge', 'setHeadsDefaultVisible', 'setAutoShowHeads'];
    for (var c = 0; c < timerChecks.length; c++) on(timerChecks[c], 'change', markTimerDirty);
    on('btnSaveSettings', 'click', saveSettings);
    on('btnResetSettings', 'click', function () {
      dirty.timer = false;
      if (store && store.state) syncTimerForm(store.state);
      refreshButtons();
    });

    // --- Ban/pick order ---
    on('presetRanked', 'click', function () {
      applyPreset('ranked', this);
    });
    on('presetTournament', 'click', function () {
      applyPreset('tournament', this);
    });
    on('presetLegacy', 'click', function () {
      applyPreset('legacy20', this);
    });
    var addBtns = $('seqAddBar').querySelectorAll('button');
    for (var a = 0; a < addBtns.length; a++) {
      (function (btn) {
        btn.addEventListener('click', function () {
          addSeqStep(btn.getAttribute('data-add'));
        });
      })(addBtns[a]);
    }
    on('btnSaveOrder', 'click', saveOrder);
    on('btnResetOrder', 'click', function () {
      dirty.seq = false;
      loadSeqFromState();
      if (store && store.state) renderOrder(store.state);
      refreshButtons();
    });

    // --- Teams & players ---
    for (var s = 0; s < SIDES.length; s++) {
      (function (side) {
        var title = sideTitle(side);
        var markDirty = function () {
          markTeamDirty(side);
        };
        on(side + 'Name', 'input', markDirty);
        on(side + 'Code', 'input', markDirty);
        on(side + 'Score', 'input', markDirty);
        on(side + 'LogoUpload', 'click', function () {
          $(side + 'LogoFile').click();
        });
        on(side + 'LogoFile', 'change', function () {
          uploadLogo(side);
        });
        on(side + 'LogoRemove', 'click', function () {
          removeLogo(side);
        });
        on(side + 'LogoImg', 'error', logoErrorHandler(side));
        on('btnSaveTeam' + title, 'click', function () {
          saveTeam(side);
        });
        on('btnResetTeam' + title, 'click', function () {
          resetTeam(side);
        });
      })(SIDES[s]);
    }

    // --- Hero pool ---
    on('btnAddHero', 'click', function () {
      openHeroModal(null);
    });
    on('btnPortraitFetchMissing', 'click', function () { startPortraitFetch('missing', []); });
    on('btnPortraitFetchAll', 'click', function () { startPortraitFetch('all', []); });
    on('btnPortraitFetchSelected', 'click', function () {
      var ids = Object.keys(portraitSelected).map(function (k) { return Number(k); });
      if (!ids.length) { toast('Select heroes first.', 'warn'); return; }
      startPortraitFetch('selected', ids);
    });
    on('portraitForce', 'change', function () { updatePortraitSelectedButton(); });
    on('portraitOverwriteEdits', 'change', function () { updatePortraitSelectedButton(); });
    on('poolSearch', 'input', function () {
      poolFilter.search = this.value;
      if (store && store.state) renderHeroPool(store.state);
    });
    on('quickSort', 'change', onSortChange);
    on('poolSort', 'change', onSortChange);

    on('heroModalClose', 'click', closeHeroModal);
    on('heroCancelBtn', 'click', closeHeroModal);
    on('heroSaveBtn', 'click', saveHero);
    on('heroCropX', 'input', updateHeroPreview);
    on('heroCropY', 'input', updateHeroPreview);
    on('heroFile', 'change', function () {
      var f = this.files && this.files[0];
      previewHeroFile(f || null);
    });
    on('heroPreviewImg', 'error', function () {
      $('heroPreviewImg').hidden = true;
      $('heroPreviewFb').hidden = false;
      updateHeroResizeInfo();
    });
    on('heroModal', 'click', function (ev) {
      if (ev.target === $('heroModal')) closeHeroModal();
    });

    // --- Spell pool ---
    on('btnAddSpell', 'click', function () {
      openSpellModal(null);
    });
    on('spellModalClose', 'click', closeSpellModal);
    on('spellCancelBtn', 'click', closeSpellModal);
    on('spellSaveBtn', 'click', saveSpell);
    on('spellFile', 'change', function () {
      var f = this.files && this.files[0];
      previewSpellFile(f || null);
    });
    on('spellName', 'input', function () {
      if ($('spellPreviewImg').hidden) $('spellPreviewFb').textContent = spellFallbackLetter();
    });
    on('spellPreviewImg', 'error', function () {
      $('spellPreviewImg').hidden = true;
      var fb = $('spellPreviewFb');
      fb.textContent = spellFallbackLetter();
      fb.hidden = false;
    });
    on('spellModal', 'click', function (ev) {
      if (ev.target === $('spellModal')) closeSpellModal();
    });

    // --- Tournament info ---
    var tourInputs = ['tourName', 'tourStage', 'tourMatch', 'tourDate'];
    for (var ti = 0; ti < tourInputs.length; ti++) on(tourInputs[ti], 'input', markTourDirty);
    on('tourBestOf', 'change', markTourDirty);
    on('btnSaveTournament', 'click', saveTournament);
    on('btnResetTournament', 'click', resetTournament);

    // --- Display settings & URLs ---
    var boxes = document.querySelectorAll('input[data-display-setting]');
    for (var d = 0; d < boxes.length; d++) {
      (function (box) {
        box.addEventListener('change', function () {
          onDisplayToggle(box);
        });
      })(boxes[d]);
    }
    on('btnCopyDisplay', 'click', function () {
      copyUrl($('displayUrl'));
    });
    on('btnCopyLoading', 'click', function () {
      copyUrl($('loadingUrl'));
    });
    on('btnCopyFrame', 'click', function () {
      copyUrl($('frameUrl'));
    });

    // --- Seventh follow-up: loading, role icons, crops, screens ---
    wireSeventh();

    // --- Broadcast Frame editor ---
    wireFrameEditor();

    // --- Data & backup ---
    on('btnBackup', 'click', downloadBackup);
    on('btnRestore', 'click', restoreBackup);

    // --- Swap sides / next game ---
    on('btnSwapSides', 'click', swapSides);
    on('btnSwapSidesBlue', 'click', swapSides);
    on('btnSwapSidesRed', 'click', swapSides);
    on('btnNextGame', 'click', nextGame);
    on('btnResetSeries', 'click', resetSeries);
    on('nextWinner', 'click', function (ev) {
      var btn = ev.target && ev.target.closest ? ev.target.closest('[data-winner]') : null;
      if (btn) setWinnerSeg(btn.getAttribute('data-winner'));
    });

    // --- Sync heroes ---
    on('btnSyncHeroes', 'click', openSyncModal);
    on('btnSyncClose', 'click', closeSyncModal);
    on('syncModal', 'click', function (ev) {
      if (ev.target === $('syncModal')) closeSyncModal();
    });
    on('btnHeroCheck', 'click', checkHeroes);
    on('btnHeroImport', 'click', importSelected);
    on('syncOverwrite', 'change', function () {
      // Re-evaluate the current tab with the overwrite preference.
      if (syncState.diff) renderSyncDiff(syncState.diff, syncState.source);
    });
    var syncTabBtns = $('syncTabs').querySelectorAll('.sync-tab');
    for (var stb = 0; stb < syncTabBtns.length; stb++) {
      (function (btn) {
        btn.addEventListener('click', function () {
          syncState.tab = btn.getAttribute('data-tab');
          syncState.selected = {};
          renderSyncDiff(syncState.diff, syncState.source);
        });
      })(syncTabBtns[stb]);
    }
    on('heroesBadge', 'click', openSyncModal);

    // --- Image assets ---
    on('btnOptimize', 'click', function () {
      optimizeAssets(false);
    });
    on('btnOptimizeDry', 'click', function () {
      optimizeAssets(true);
    });

    // --- Confirm dialog ---
    on('confirmOkBtn', 'click', function () {
      closeConfirm(true);
    });
    on('confirmCancelBtn', 'click', function () {
      closeConfirm(false);
    });
    on('confirmClose', 'click', function () {
      closeConfirm(false);
    });
    on('confirmModal', 'click', function (ev) {
      if (ev.target === $('confirmModal')) closeConfirm(false);
    });
    document.addEventListener('keydown', function (ev) {
      // The lock dialog handles Escape, Tab (focus trap) and Enter itself.
      if (lockDlg && handleLockDialogKey(ev)) return;
      if (handleHeadHotkey(ev)) return;
      var tag = ev.target && ev.target.tagName ? String(ev.target.tagName).toLowerCase() : '';
      var typing = tag === 'input' || tag === 'textarea' || tag === 'select' ||
        (ev.target && ev.target.isContentEditable);
      var anyModal = (lockDlg) || !$('confirmModal').hidden || !$('heroModal').hidden ||
        !$('spellModal').hidden || !$('syncModal').hidden;
      if (ev.key === '/' && !ev.ctrlKey && !ev.altKey && !ev.metaKey && !typing && !anyModal) {
        ev.preventDefault();
        focusQuickSearch();
        return;
      }
      if (ev.key !== 'Escape') return;
      if (!$('confirmModal').hidden) {
        closeConfirm(false);
        return;
      }
      if (!$('heroModal').hidden) {
        closeHeroModal();
        return;
      }
      if (!$('spellModal').hidden) closeSpellModal();
      if (!$('syncModal').hidden) closeSyncModal();
    });
  }


  // ---------------------------------------------------------------------
  // Seventh follow-up: loading screen options + preflight, role icons,
  // hero crop picker and the /screen operator panel.
  // ---------------------------------------------------------------------
  var loadPending = false;
  var roleIconsLoaded = false;
  var roleIconsData = null;
  var scrPayload = null;
  var scrContentMode = '';
  var scrCdHintTimer = 0;
  var heroCropDraft = null;
  var heroCropUsage = 'loading';
  var heroCropDrag = null;

  function setInp(node, value) {
    if (node && document.activeElement !== node) setVal(node, value);
  }

  function reloadLoadingPreview() {
    var fr = $('loadingPreview');
    if (fr) fr.src = '/loading?t=' + Date.now();
  }

  function syncLoadingSettings(st) {
    var s = (st && st.settings) || {};
    setInp($('loadLayout'), s.loadingLayout || 'split');
    setInp($('loadFit'), s.loadingFit || 'cover');
    setInp($('loadPlayer'), s.loadingPlayer || 'overlay');
    setInp($('loadHeroZone'), String(Number(s.loadingHeroZone) || 0));
    setInp($('loadGap'), String(Number(s.loadingGap) || 0));
    setInp($('loadMargin'), String(Number(s.loadingMargin) || 0));
    setInp($('loadNameSize'), String(Number(s.loadingNameSize) || 0));
    var rl = $('loadRoleLabel');
    if (rl && document.activeElement !== rl) rl.checked = !!s.loadingRoleLabel;
    renderLoadingPreflight();
  }

  function saveLoadingSettings(reset) {
    var btn = $('btnSaveLoading');
    if (busy(btn) || loadPending) return;
    var patch;
    if (reset) {
      patch = {
        loadingLayout: 'split', loadingFit: 'cover', loadingPlayer: 'overlay',
        loadingHeroZone: 0, loadingGap: 0, loadingMargin: 0, loadingNameSize: 0, loadingRoleLabel: false
      };
    } else {
      patch = {
        loadingLayout: $('loadLayout').value,
        loadingFit: $('loadFit').value,
        loadingPlayer: $('loadPlayer').value,
        loadingHeroZone: clampInt($('loadHeroZone').value, 0, 92, 0),
        loadingGap: clampInt($('loadGap').value, 0, 60, 0),
        loadingMargin: clampInt($('loadMargin').value, 0, 200, 0),
        loadingNameSize: clampInt($('loadNameSize').value, 0, 64, 0),
        loadingRoleLabel: !!$('loadRoleLabel').checked
      };
    }
    loadPending = true;
    if (!reset) setBusy(btn, true);
    api('PATCH', '/api/settings', patch).then(function () {
      toast(reset ? 'Loading options reset' : 'Loading options saved', 'ok');
      reloadLoadingPreview();
    }).catch(fail).then(function () {
      loadPending = false;
      setBusy(btn, false);
    });
  }

  function renderLoadingPreflight() {
    var host = $('loadPreflightList');
    if (!host) return;
    clear(host);
    var heroes = (store && store.heroes) || [];
    if (!heroes.length) {
      host.appendChild(el('p', 'hint', 'No heroes in the pool yet.'));
      return;
    }
    var sizes = (scrPayload && scrPayload.renditionSizes) || {};
    var target = sizes.loading || { w: 344, h: 940 };
    for (var i = 0; i < heroes.length; i++) {
      (function (hero) {
        var res = hero.portraitResolution || null;
        var rw = res && res.w ? Number(res.w) : 0;
        var rh = res && res.h ? Number(res.h) : 0;
        var ratio = rw > 0 && rh > 0 ? Math.min(rw / target.w, rh / target.h) : 0;
        var low = !!(hero.lowRes || (rw > 0 && rh > 0 && (ratio < 1 || Math.min(rw, rh) < 600)));
        var row = el('div', 'pf-row' + (low ? ' low' : ''));
        row.appendChild(el('span', 'pf-name', hero.name || 'Unnamed'));
        row.appendChild(el('span', 'pf-res', rw && rh ? (rw + ' × ' + rh) : 'no portrait'));
        row.appendChild(el('span', 'pf-target', 'target ' + target.w + ' × ' + target.h));
        row.appendChild(el('span', 'pf-ratio', ratio > 0 ? (ratio.toFixed(2) + '×') : '—'));
        row.appendChild(el('span', 'pf-flag ' + (low ? 'bad' : 'ok'), low ? 'LOW-RES ⚠' : '✓ OK'));
        var fix = el('button', 'btn btn-ghost btn-sm', low ? 'Fix (re-fetch)' : 'Re-fetch');
        fix.type = 'button';
        fix.disabled = portraitJob.busy;
        fix.addEventListener('click', function () {
          startPortraitFetch('selected', [Number(hero.id)], true);
        });
        row.appendChild(fix);
        host.appendChild(row);
      })(heroes[i]);
    }
  }

  // --- Role icons ---
  function loadRoleIcons() {
    api('GET', '/api/role-icons').then(function (data) {
      roleIconsData = data || {};
      roleIconsLoaded = true;
      renderRoleIcons();
    }).catch(function () { /* ignore */ });
  }

  function renderRoleIcons() {
    var host = $('roleIconList');
    if (!host || !roleIconsData) return;
    clear(host);
    var roles = roleIconsData.roles || [];
    var items = roleIconsData.items || [];
    setText($('roleIconsNote'), roleIconsData.note || '');
    for (var i = 0; i < roles.length; i++) {
      (function (r) {
        var row = el('div', 'role-icon-row');
        var img = document.createElement('img');
        img.alt = r.key || '';
        img.decoding = 'async';
        img.src = DraftKit.isSafeUrl(r.url) ? r.url : '';
        row.appendChild(img);
        var meta = el('div', 'role-icon-meta');
        meta.appendChild(el('div', 'role-icon-name', r.key || r.slug));
        meta.appendChild(el('span', 'role-icon-kind', (r.kind || '') + ' · ' + (r.source || 'bundled')));
        row.appendChild(meta);
        var sel = document.createElement('select');
        sel.className = 'inp inp-sm';
        var optNone = document.createElement('option');
        optNone.value = '';
        optNone.textContent = 'Use fallback / imported';
        sel.appendChild(optNone);
        for (var j = 0; j < items.length; j++) {
          var it = items[j] || {};
          var opt = document.createElement('option');
          opt.value = it.id || '';
          opt.textContent = it.name || it.id || 'icon';
          if (r.media && it.id === r.media) opt.selected = true;
          sel.appendChild(opt);
        }
        sel.addEventListener('change', function () {
          saveRoleIcon(r.slug, sel.value, sel);
        });
        row.appendChild(sel);
        var uploadId = 'roleIconUpload-' + r.slug;
        var uploadLabel = el('label', 'btn btn-ghost btn-sm as-btn', 'Upload');
        uploadLabel.setAttribute('for', uploadId);
        uploadLabel.title = 'Upload a replacement icon for ' + (r.key || r.slug);
        var uploadInput = el('input', 'inp file-input');
        uploadInput.id = uploadId;
        uploadInput.type = 'file';
        uploadInput.hidden = true;
        uploadInput.accept = 'image/png,image/jpeg,image/webp,image/gif,image/svg+xml';
        uploadInput.addEventListener('change', function () {
          uploadRoleIcon(r.slug, uploadInput, uploadLabel);
        });
        row.appendChild(uploadLabel);
        row.appendChild(uploadInput);
        host.appendChild(row);
      })(roles[i]);
    }
  }

  function saveRoleIcon(slug, mediaId, sel) {
    var map = {};
    var roles = (roleIconsData && roleIconsData.roles) || [];
    for (var i = 0; i < roles.length; i++) {
      var r = roles[i];
      if (r.slug === slug) continue;
      if (r.source === 'uploaded' && r.media) map[r.slug] = r.media;
    }
    if (mediaId) map[slug] = mediaId;
    return api('PUT', '/api/role-icons', { icons: map }).then(function (res) {
      if (res && res.view) {
        roleIconsData = res.view;
        renderRoleIcons();
      }
      toast('Role icons saved', 'ok');
    }).catch(function (err) {
      fail(err);
      loadRoleIcons();
      throw err;
    });
  }

  function uploadRoleIcon(slug, input, btn) {
    var file = input.files && input.files[0];
    if (!file || busy(btn)) return;
    var form = new FormData();
    form.append('file', file, file.name);
    form.append('folder', 'roles');
    form.append('tags', JSON.stringify(['role-icon', slug]));
    setBusy(btn, true);
    api('POST', '/api/media', form).then(function (res) {
      var item = res && res.items && res.items[0];
      if (!item || !item.id) throw new Error('The icon uploaded but the server did not return a media id.');
      return saveRoleIcon(slug, item.id);
    }).then(function () {
      toast((slug.charAt(0).toUpperCase() + slug.slice(1)) + ' icon uploaded and applied', 'ok');
    }).catch(function (err) {
      fail(err);
    }).then(function () {
      input.value = '';
      setBusy(btn, false);
    });
  }

  function uploadRolePack() {
    var input = $('rolePackFile');
    var f = input.files && input.files[0];
    if (!f) {
      toast('Choose a ZIP icon pack first.', 'warn');
      return;
    }
    var btn = $('btnUploadRolePack');
    if (busy(btn)) return;
    var fd = new FormData();
    fd.append('file', f, f.name);
    setBusy(btn, true);
    api('POST', '/api/role-icons/pack', fd).then(function (res) {
      if (res && res.view) {
        roleIconsData = res.view;
        renderRoleIcons();
      }
      input.value = '';
      toast('Icon pack imported', 'ok');
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  // --- Hero crop picker ---
  function defaultHeroCrops(hero) {
    var base = {
      x: hero && typeof hero.cropX === 'number' ? hero.cropX : 50,
      y: hero && typeof hero.cropY === 'number' ? hero.cropY : 50,
      zoom: 1
    };
    var out = {};
    var src = (hero && hero.crops) || {};
    var usages = ['loading', 'pick', 'ban'];
    for (var i = 0; i < usages.length; i++) {
      var c = src[usages[i]];
      out[usages[i]] = c ? { x: Number(c.x) || 0, y: Number(c.y) || 0, zoom: Math.max(1, Number(c.zoom) || 1) } : { x: base.x, y: base.y, zoom: 1 };
    }
    return out;
  }

  function heroCropArt() {
    if (!$('heroPreviewImg').hidden && $('heroPreviewImg').getAttribute('src')) return $('heroPreviewImg').getAttribute('src');
    return heroArtForEdit(heroEditing);
  }

  function renderHeroCropPreviews() {
    var host = $('heroCropPreviews');
    if (!host || !heroCropDraft) return;
    clear(host);
    var url = heroCropArt();
    var ok = !!url && DraftKit.isSafeUrl(url);
    var shapes = [['loading', 'Loading'], ['pick', 'Pick'], ['ban', 'Ban']];
    for (var i = 0; i < shapes.length; i++) {
      var key = shapes[i][0];
      var c = heroCropDraft[key];
      var box = el('div', 'crop-prev crop-prev-' + key + (key === heroCropUsage ? ' active' : ''));
      box.title = 'Edit ' + shapes[i][1] + ' crop';
      var img = document.createElement('img');
      img.alt = shapes[i][1] + ' crop preview';
      img.decoding = 'async';
      if (ok) {
        img.src = url;
        img.style.objectPosition = c.x + '% ' + c.y + '%';
        img.style.transform = 'scale(' + (c.zoom || 1) + ')';
      }
      box.appendChild(img);
      box.appendChild(el('span', 'crop-prev-label', shapes[i][1] + ' ' + Math.round(c.x) + '/' + Math.round(c.y) + ' ' + (c.zoom || 1).toFixed(2) + '×'));
      (function (usage) {
        box.addEventListener('click', function () {
          $('heroCropUsage').value = usage;
          onHeroCropUsageChange();
        });
      })(key);
      host.appendChild(box);
    }
  }

  function syncHeroCropInputs() {
    if (!heroCropDraft) return;
    var c = heroCropDraft[heroCropUsage] || { x: 50, y: 50, zoom: 1 };
    $('heroCropX').value = Math.round(c.x);
    $('heroCropY').value = Math.round(c.y);
    $('heroCropZoom').value = Math.round((c.zoom || 1) * 100);
    setText($('heroCropXVal'), Math.round(c.x) + '%');
    setText($('heroCropYVal'), Math.round(c.y) + '%');
    setText($('heroCropZoomVal'), (c.zoom || 1).toFixed(2) + '×');
    var img = $('heroPreviewImg');
    if (img && !img.hidden) {
      img.style.objectPosition = Math.round(c.x) + '% ' + Math.round(c.y) + '%';
      img.style.transform = 'scale(' + (c.zoom || 1) + ')';
    }
  }

  function onHeroCropUsageChange() {
    if (!heroCropDraft) return;
    heroCropUsage = $('heroCropUsage').value;
    if (heroCropUsage !== 'loading' && heroCropUsage !== 'pick' && heroCropUsage !== 'ban') heroCropUsage = 'loading';
    syncHeroCropInputs();
    renderHeroCropPreviews();
  }

  function faceFocus() {
    if (!heroCropDraft) return;
    // Heuristic face focus for MLBB hero portraits: upper-middle, slightly zoomed.
    heroCropDraft[heroCropUsage] = { x: 50, y: 28, zoom: 1.2 };
    syncHeroCropInputs();
    renderHeroCropPreviews();
  }

  function resetHeroCrop() {
    if (!heroCropDraft) return;
    heroCropDraft[heroCropUsage] = { x: 50, y: 50, zoom: 1 };
    syncHeroCropInputs();
    renderHeroCropPreviews();
  }

  // updateHeroResizeInfo explains how the source image will be stored and
  // shown, next to the live preview, before the operator saves the hero.
  function updateHeroResizeInfo() {
    var info = $('heroResizeInfo');
    if (!info) return;
    var img = $('heroPreviewImg');
    if (!img || img.hidden || !img.getAttribute('src')) {
      info.textContent = 'Choose or fetch a portrait to preview its stored resize.';
      return;
    }
    var nw = img.naturalWidth || 0;
    var nh = img.naturalHeight || 0;
    if (!nw || !nh) {
      info.textContent = 'Resize preview: the portrait is fitted to 1280 px on its long side (never upscaled); cards use the per-usage crops below.';
      return;
    }
    var scale = Math.min(1, 1280 / Math.max(nw, nh));
    var ow = Math.max(1, Math.round(nw * scale));
    var oh = Math.max(1, Math.round(nh * scale));
    var low = Math.min(ow, oh) < 600 ? ' · LOW-RES (short side under 600 px)' : '';
    info.textContent = 'Source ' + nw + ' × ' + nh + ' px → stored ' + ow + ' × ' + oh + ' px WebP (fitted, never upscaled)' + low + '. Cards render the crops below without upscaling.';
  }

  // Drag on the main preview to reposition the crop for the selected usage.
  function startHeroCropDrag(ev) {
    if (!heroCropDraft) return;
    if (typeof ev.button === 'number' && ev.button !== 0) return;
    var img = $('heroPreviewImg');
    var box = $('heroCropBox');
    if (!img || !box || img.hidden) return;
    var c = heroCropDraft[heroCropUsage] || { x: 50, y: 50, zoom: 1 };
    heroCropDrag = {
      id: ev.pointerId, clientX: ev.clientX, clientY: ev.clientY,
      startX: c.x, startY: c.y, zoom: Math.max(1, c.zoom || 1),
      width: Math.max(1, box.clientWidth || 1), height: Math.max(1, box.clientHeight || 1)
    };
    try {
      if (img.setPointerCapture) img.setPointerCapture(ev.pointerId);
    } catch (capErr) {
      /* pointer capture is optional */
    }
    if (ev.preventDefault) ev.preventDefault();
  }

  function moveHeroCropDrag(ev) {
    var d = heroCropDrag;
    if (!d || ev.pointerId !== d.id || !heroCropDraft) return;
    var nx = clampInt(Math.round(d.startX - ((ev.clientX - d.clientX) / d.width) * (100 / d.zoom)), 0, 100, 50);
    var ny = clampInt(Math.round(d.startY - ((ev.clientY - d.clientY) / d.height) * (100 / d.zoom)), 0, 100, 50);
    heroCropDraft[heroCropUsage] = { x: nx, y: ny, zoom: d.zoom };
    syncHeroCropInputs();
    renderHeroCropPreviews();
    if (ev.preventDefault) ev.preventDefault();
  }

  function endHeroCropDrag(ev) {
    if (heroCropDrag && ev.pointerId === heroCropDrag.id) heroCropDrag = null;
  }

  // --- Screens operator panel ---
  function rpc(path, method, body) {
    return api(method, path, body === undefined ? {} : body).then(function (res) {
      if (res && res.screen) applyScreenPayload(res.screen);
      return res;
    });
  }

  function applyScreenPayload(p) {
    if (!p || !p.state) return;
    scrPayload = p;
    var sc = p.state;
    var cd = sc.countdown || {};
    var mode = p.mode || sc.mode || 'starting';
    var modeBtns = document.querySelectorAll('[data-screen-mode]');
    for (var i = 0; i < modeBtns.length; i++) {
      var m = modeBtns[i].getAttribute('data-screen-mode');
      modeBtns[i].classList.toggle('active', m === mode);
    }
    var rem = 0;
    if (cd.status === 'running' && cd.endsAtMs) rem = Math.max(0, cd.endsAtMs - (Number(p.serverNowMs) || Date.now()));
    else if (cd.status === 'paused') rem = Number(cd.remainingMs) || 0;
    else rem = Number(cd.durationMs) || 0;
    var total = Math.max(0, Math.ceil(rem / 1000));
    var hh = Math.floor(total / 3600), mm = Math.floor((total % 3600) / 60), ss = total % 60;
    function p2(n) { return n < 10 ? '0' + n : String(n); }
    setText($('scrCdState'), String(cd.status || 'idle').toUpperCase() + ' · ' + p2(hh) + ':' + p2(mm) + ':' + p2(ss) + (cd.label ? ' · ' + cd.label : ''));
    renderScreenPresets(sc.presets || []);
    renderScreenSchedule(sc.schedule || []);
    renderScreenTicker(sc.ticker || []);
    renderScreenSocials(sc.socials || []);
    syncScreenBackground(sc, p);
    var selMode = $('scrContentMode').value || 'starting';
    if (selMode !== scrContentMode || !scrContentMode) fillScreenContent(selMode, p);
  }

  function fillScreenContent(mode, p) {
    var content = (p && p.content) || {};
    var sc = (p && p.state) || {};
    var c = content[mode] || (sc.content && sc.content[mode]) || {};
    scrContentMode = mode;
    setVal($('scrHeadline'), c.headline || '');
    setVal($('scrSubText'), c.subText || '');
    setVal($('scrLiveLabel'), c.liveInLabel || 'LIVE IN');
    setVal($('scrCountdownStyle'), c.countdownStyle || 'digits-bar');
    setVal($('scrUpNextSource'), c.upNextSource || 'teams');
    setVal($('scrTickerSpeed'), String(Number(c.tickerSpeed) || 90));
    setVal($('scrOnZeroText'), c.onZeroText || 'WE ARE LIVE');
    setVal($('scrOnZeroHold'), String(c.onZeroHoldSec === undefined || c.onZeroHoldSec === null ? 6 : c.onZeroHoldSec));
    setVal($('scrOnZeroAfter'), c.onZeroAfter || 'hold');
    setVal($('scrOnZeroSound'), c.onZeroSound || '');
    setVal($('scrOnZeroObs'), c.onZeroObsScene || '');
    $('scrShowHeader').checked = c.showHeader !== false;
    $('scrShowHeadline').checked = c.showHeadline !== false;
    $('scrShowCountdown').checked = c.showCountdown !== false;
    $('scrShowLast10').checked = c.showLast10 !== false;
    $('scrShowUpNext').checked = c.showUpNext !== false;
    $('scrShowSchedule').checked = c.showSchedule !== false;
    $('scrShowCasters').checked = c.showCasters !== false;
    $('scrShowSponsors').checked = c.showSponsors !== false;
    $('scrShowSocials').checked = c.showSocials !== false;
    $('scrShowTicker').checked = c.showTicker !== false;
    $('scrShowPause').checked = c.showPause === true;
    $('scrShowCredits').checked = c.showCredits === true || c.credits === true;
  }

  function saveScreenContent() {
    var btn = $('btnSaveScrContent');
    if (busy(btn)) return;
    var mode = $('scrContentMode').value || 'starting';
    var c = {
      headline: $('scrHeadline').value,
      subText: $('scrSubText').value,
      liveInLabel: $('scrLiveLabel').value,
      countdownStyle: $('scrCountdownStyle').value,
      upNextSource: $('scrUpNextSource').value,
      tickerSpeed: clampInt($('scrTickerSpeed').value, 20, 400, 90),
      onZeroText: $('scrOnZeroText').value,
      onZeroHoldSec: clampInt($('scrOnZeroHold').value, 0, 120, 6),
      onZeroAfter: $('scrOnZeroAfter').value,
      onZeroSound: $('scrOnZeroSound').value,
      onZeroObsScene: $('scrOnZeroObs').value,
      showHeader: $('scrShowHeader').checked,
      showHeadline: $('scrShowHeadline').checked,
      showCountdown: $('scrShowCountdown').checked,
      showLast10: $('scrShowLast10').checked,
      showPause: $('scrShowPause').checked,
      showUpNext: $('scrShowUpNext').checked,
      showSchedule: $('scrShowSchedule').checked,
      showCasters: $('scrShowCasters').checked,
      showSponsors: $('scrShowSponsors').checked,
      showSocials: $('scrShowSocials').checked,
      showTicker: $('scrShowTicker').checked,
      credits: $('scrShowCredits').checked
    };
    var body = { content: {} };
    body.content[mode] = c;
    setBusy(btn, true);
    rpc('/api/screen/content', 'PUT', body).then(function () {
      toast('Screen content saved', 'ok');
    }).catch(fail).then(function () {
      setBusy(btn, false);
    });
  }

  function parseDurationText(raw) {
    var s = String(raw || '').trim();
    if (!s) return 0;
    var parts = s.split(':');
    if (parts.length === 2) parts.unshift('0');
    if (parts.length !== 3) return NaN;
    var h = Number(parts[0]), m = Number(parts[1]), sec = Number(parts[2]);
    if (!isFinite(h) || !isFinite(m) || !isFinite(sec) || m < 0 || m > 59 || sec < 0 || sec > 59 || h < 0) return NaN;
    if (String(parts[0]).indexOf('.') >= 0 || String(parts[1]).indexOf('.') >= 0 || String(parts[2]).indexOf('.') >= 0) return NaN;
    if (parts[1].length !== 2 || parts[2].length !== 2) return NaN;
    return ((h * 60 + m) * 60 + sec) * 1000;
  }

  function setScreenCountdownDuration() {
    var ms = parseDurationText($('scrCdTime').value);
    if (isNaN(ms)) {
      toast('Duration must be HH:MM:SS (e.g. 00:15:00)', 'warn');
      return;
    }
    rpc('/api/screen/countdown/set', 'POST', { kind: 'duration', durationMs: ms }).then(function () {
      toast('Countdown duration set', 'ok');
    }).catch(screenActionFail);
  }

  function setScreenCountdownTarget() {
    var time = String($('scrCdTarget').value || '').trim();
    if (!time) {
      toast('Enter a target clock time (HH:MM)', 'warn');
      return;
    }
    rpc('/api/screen/countdown/set', 'POST', {
      kind: 'target', time: time, date: String($('scrCdDate').value || '').trim(),
      tz: String($('scrCdTZ').value || '').trim()
    }).then(function () {
      toast('Countdown target set', 'ok');
    }).catch(screenActionFail);
  }

  function screenActionFail(err) {
    if (err && err.auth) return;
    var code = (err && err.code) || '';
    if (code === 'INVALID_TIME' || code === 'TIME_OUT_OF_RANGE') {
      toast((err.message || 'Invalid time') + (code === 'INVALID_TIME' ? ' (use HH:MM, optional YYYY-MM-DD)' : ''), 'warn');
      return;
    }
    fail(err);
  }

  function screenCountdownAction(action, body) {
    rpc('/api/screen/countdown/' + action, 'POST', body || {}).then(function () {
      if (action === 'start' || action === 'resume' || action === 'pause' || action === 'reset' || action === 'skip') {
        toast('Countdown ' + action, 'ok');
      }
    }).catch(screenActionFail);
  }

  function screenAdd(deltaMin) {
    rpc('/api/screen/countdown/add', 'POST', { deltaMs: deltaMin * 60000 }).catch(screenActionFail);
  }

  function saveScreenPreset() {
    var name = String($('scrPresetName').value || '').trim();
    if (!name) {
      toast('Give the preset a name first.', 'warn');
      return;
    }
    var p = { name: name, kind: 'duration', durationMs: parseDurationText($('scrCdTime').value), mode: $('scrContentMode').value || 'starting', label: $('scrLiveLabel').value || 'LIVE IN' };
    if (isNaN(p.durationMs)) {
      toast('Duration must be HH:MM:SS', 'warn');
      return;
    }
    rpc('/api/screen/presets', 'POST', p).then(function () {
      $('scrPresetName').value = '';
      toast('Preset saved', 'ok');
    }).catch(screenActionFail);
  }

  function renderScreenPresets(list) {
    var host = $('scrPresetList');
    if (!host) return;
    clear(host);
    if (!list.length) {
      host.appendChild(el('p', 'hint', 'No saved presets yet. Set a duration above, name it and save it here.'));
      return;
    }
    for (var i = 0; i < list.length; i++) {
      (function (p) {
        var row = el('div', 'scr-row');
        var ms = Number(p.durationMs) || 0;
        var secs = Math.round(ms / 1000);
        var meta = el('div', 'scr-row-main');
        meta.appendChild(el('b', '', p.name || 'Preset'));
        meta.appendChild(el('span', 'hint', ' ' + (p.kind === 'target' ? (p.time || '') + (p.date ? ' ' + p.date : '') : Math.floor(secs / 60) + ':' + ('0' + (secs % 60)).slice(-2)) + (p.mode ? ' · ' + p.mode : '') + (p.label ? ' · ' + p.label : '')));
        row.appendChild(meta);
        var start = el('button', 'btn btn-gold btn-sm', 'Start');
        start.type = 'button';
        start.addEventListener('click', function () {
          rpc('/api/screen/presets/' + encodeURIComponent(p.id) + '/start', 'POST', {}).then(function () {
            toast('Preset started', 'ok');
          }).catch(screenActionFail);
        });
        row.appendChild(start);
        var del = el('button', 'btn btn-danger btn-sm', 'Delete');
        del.type = 'button';
        del.addEventListener('click', function () {
          rpc('/api/screen/presets/' + encodeURIComponent(p.id), 'DELETE').catch(fail);
        });
        row.appendChild(del);
        host.appendChild(row);
      })(list[i]);
    }
  }

  // --- Schedule ---
  function renderScreenSchedule(list) {
    var host = $('scrScheduleList');
    if (!host) return;
    clear(host);
    setText($('scrScheduleCount'), list.length + ' / 6');
    if (!list.length) {
      host.appendChild(el('p', 'hint', 'No schedule items yet.'));
      return;
    }
    for (var i = 0; i < list.length; i++) {
      (function (it, idx) {
        var row = el('div', 'scr-row');
        var main = el('div', 'scr-row-main');
        main.appendChild(el('b', '', (it.time || '--:--') + '  ' + (it.teamA || 'TBD') + ' vs ' + (it.teamB || 'TBD')));
        main.appendChild(el('span', 'hint', ' ' + (it.stage || '') + ' · ' + (it.status || 'upcoming')));
        row.appendChild(main);
        var up = el('button', 'btn btn-ghost btn-sm', '↑');
        up.type = 'button';
        up.disabled = idx === 0;
        up.title = 'Move up';
        up.addEventListener('click', function () { moveScreenItem('/api/screen/schedule/reorder', list, idx, -1); });
        row.appendChild(up);
        var down = el('button', 'btn btn-ghost btn-sm', '↓');
        down.type = 'button';
        down.disabled = idx === list.length - 1;
        down.title = 'Move down';
        down.addEventListener('click', function () { moveScreenItem('/api/screen/schedule/reorder', list, idx, 1); });
        row.appendChild(down);
        var nextStatus = (it.status || 'upcoming') === 'upcoming' ? 'live' : ((it.status === 'live') ? 'done' : 'upcoming');
        var st = el('button', 'btn btn-ghost btn-sm', nextStatus.toUpperCase());
        st.type = 'button';
        st.title = 'Cycle status';
        st.addEventListener('click', function () {
          var patch = { time: it.time || '', sortKey: it.sortKey || '', teamA: it.teamA || '', teamB: it.teamB || '', logoA: it.logoA || '', logoB: it.logoB || '', stage: it.stage || '', status: nextStatus };
          rpc('/api/screen/schedule/' + encodeURIComponent(it.id), 'PATCH', patch).catch(fail);
        });
        row.appendChild(st);
        var del = el('button', 'btn btn-danger btn-sm', 'Delete');
        del.type = 'button';
        del.addEventListener('click', function () {
          rpc('/api/screen/schedule/' + encodeURIComponent(it.id), 'DELETE').catch(fail);
        });
        row.appendChild(del);
        host.appendChild(row);
      })(list[i], i);
    }
  }

  function moveScreenItem(path, list, idx, dir) {
    var ids = [];
    for (var i = 0; i < list.length; i++) ids.push(list[i].id);
    var j = idx + dir;
    if (j < 0 || j >= ids.length) return;
    var tmp = ids[idx]; ids[idx] = ids[j]; ids[j] = tmp;
    rpc(path, 'POST', { ids: ids }).catch(fail);
  }

  function addScreenSchedule() {
    var it = {
      time: $('scrSchTime').value.trim(), teamA: $('scrSchTeamA').value.trim(), teamB: $('scrSchTeamB').value.trim(),
      stage: $('scrSchStage').value.trim(), status: $('scrSchStatus').value
    };
    if (!it.teamA && !it.teamB) {
      toast('Enter at least one team name.', 'warn');
      return;
    }
    rpc('/api/screen/schedule', 'POST', it).then(function () {
      $('scrSchTime').value = ''; $('scrSchTeamA').value = ''; $('scrSchTeamB').value = ''; $('scrSchStage').value = '';
      toast('Schedule item added', 'ok');
    }).catch(fail);
  }

  function importScreenCsv(replace) {
    var csv = $('scrCsv').value;
    if (!csv.trim()) {
      toast('Paste CSV rows first.', 'warn');
      return;
    }
    rpc('/api/screen/schedule/csv', 'POST', { csv: csv, replace: !!replace }).then(function () {
      $('scrCsv').value = '';
      toast('CSV imported', 'ok');
    }).catch(fail);
  }

  // --- Ticker & socials ---
  function renderScreenTicker(list) {
    var host = $('scrTickerList');
    if (!host) return;
    clear(host);
    setText($('scrTickerCount'), String(list.length));
    if (!list.length) {
      host.appendChild(el('p', 'hint', 'No ticker messages yet.'));
      return;
    }
    for (var i = 0; i < list.length; i++) {
      (function (msg, idx) {
        var row = el('div', 'scr-row');
        row.appendChild(el('div', 'scr-row-main', msg));
        var up = el('button', 'btn btn-ghost btn-sm', '↑');
        up.type = 'button'; up.disabled = idx === 0;
        up.addEventListener('click', function () { moveScreenTicker(list, idx, -1); });
        row.appendChild(up);
        var down = el('button', 'btn btn-ghost btn-sm', '↓');
        down.type = 'button'; down.disabled = idx === list.length - 1;
        down.addEventListener('click', function () { moveScreenTicker(list, idx, 1); });
        row.appendChild(down);
        var del = el('button', 'btn btn-danger btn-sm', 'Delete');
        del.type = 'button';
        del.addEventListener('click', function () {
          rpc('/api/screen/ticker/' + idx, 'DELETE').catch(fail);
        });
        row.appendChild(del);
        host.appendChild(row);
      })(list[i], i);
    }
  }

  function moveScreenTicker(list, idx, dir) {
    var out = list.slice();
    var j = idx + dir;
    if (j < 0 || j >= out.length) return;
    var tmp = out[idx]; out[idx] = out[j]; out[j] = tmp;
    rpc('/api/screen/ticker', 'PUT', { messages: out }).catch(fail);
  }

  function addScreenTicker() {
    var input = $('scrTickerInput');
    var text = input.value.trim();
    if (!text) return;
    rpc('/api/screen/ticker', 'POST', { text: text }).then(function () {
      input.value = '';
    }).catch(fail);
  }

  function renderScreenSocials(list) {
    var host = $('scrSocialList');
    if (!host) return;
    clear(host);
    setText($('scrSocialCount'), list.length + ' / 5');
    if (!list.length) {
      host.appendChild(el('p', 'hint', 'No socials yet.'));
      return;
    }
    var icons = ['facebook', 'tiktok', 'youtube', 'instagram', 'x', 'discord'];
    for (var i = 0; i < list.length; i++) {
      (function (s, idx) {
        var row = el('div', 'scr-row');
        var sel = document.createElement('select');
        sel.className = 'inp inp-sm';
        for (var k = 0; k < icons.length; k++) {
          var opt = document.createElement('option');
          opt.value = icons[k]; opt.textContent = icons[k];
          if ((s.icon || 'facebook') === icons[k]) opt.selected = true;
          sel.appendChild(opt);
        }
        sel.addEventListener('change', function () {
          rpc('/api/screen/socials/' + encodeURIComponent(s.id), 'PATCH', { icon: sel.value, handle: s.handle || '' }).catch(fail);
        });
        row.appendChild(sel);
        row.appendChild(el('div', 'scr-row-main', s.handle || ''));
        var up = el('button', 'btn btn-ghost btn-sm', '↑');
        up.type = 'button'; up.disabled = idx === 0;
        up.addEventListener('click', function () { moveScreenItem('/api/screen/socials/reorder', list, idx, -1); });
        row.appendChild(up);
        var down = el('button', 'btn btn-ghost btn-sm', '↓');
        down.type = 'button'; down.disabled = idx === list.length - 1;
        down.addEventListener('click', function () { moveScreenItem('/api/screen/socials/reorder', list, idx, 1); });
        row.appendChild(down);
        var del = el('button', 'btn btn-danger btn-sm', 'Delete');
        del.type = 'button';
        del.addEventListener('click', function () {
          rpc('/api/screen/socials/' + encodeURIComponent(s.id), 'DELETE').catch(fail);
        });
        row.appendChild(del);
        host.appendChild(row);
      })(list[i], i);
    }
  }

  function addScreenSocial() {
    var handle = $('scrSocialHandle').value.trim();
    if (!handle) {
      toast('Enter a handle or page name.', 'warn');
      return;
    }
    rpc('/api/screen/socials', 'POST', { icon: $('scrSocialIcon').value, handle: handle }).then(function () {
      $('scrSocialHandle').value = '';
    }).catch(fail);
  }

  // --- Background & music ---
  function syncScreenBackground(sc, p) {
    var bg = sc.background || {};
    setInp($('scrBgKind'), bg.kind || 'gradient');
    setInp($('scrBgMedia'), bg.mediaId || '');
    var ov = bg.overlay === undefined || bg.overlay === null ? 35 : Number(bg.overlay);
    setInp($('scrBgOverlay'), String(ov));
    setText($('scrBgOverlayVal'), ov + '%');
    var rm = $('scrBgReduce');
    if (rm && document.activeElement !== rm) rm.checked = !!bg.reduceMotion;
    var mu = sc.music || {};
    setInp($('scrMusicMedia'), mu.mediaId || '');
    var vol = mu.volume === undefined || mu.volume === null ? 40 : Number(mu.volume);
    setInp($('scrMusicVolume'), String(vol));
    setText($('scrMusicVolumeVal'), vol + '%');
    setInp($('scrMusicFadeIn'), String(mu.fadeInSec || 0));
    setInp($('scrMusicFadeOut'), String(mu.fadeOutSec || 0));
    var en = $('scrMusicEnabled');
    if (en && document.activeElement !== en) en.checked = !!mu.enabled;
    var lp = $('scrMusicLoop');
    if (lp && document.activeElement !== lp) lp.checked = mu.loop !== false;
  }

  function uploadScreenMedia(kind, inputId, targetInputId, btn) {
    var input = $(inputId);
    var f = input.files && input.files[0];
    if (!f) {
      toast('Choose a file first.', 'warn');
      return;
    }
    if (busy(btn)) return;
    var fd = new FormData();
    fd.append('file', f, f.name);
    setBusy(btn, true);
    api('POST', '/api/screen/media?kind=' + encodeURIComponent(kind), fd).then(function (res) {
      var url = (res && res.url) || '';
      if (url) setVal($(targetInputId), url);
      input.value = '';
      toast('Uploaded (' + Math.round((Number(res && res.bytes) || 0) / 1024) + ' KB)', 'ok');
    }).catch(function (err) {
      if (err && err.code === 'UNSUPPORTED_MEDIA') toast(err.message || 'Unsupported media type', 'warn');
      else fail(err);
    }).then(function () {
      setBusy(btn, false);
    });
  }

  function saveScreenBackground() {
    var sc = (scrPayload && scrPayload.state) || {};
    var bg = {
      kind: $('scrBgKind').value, mediaId: $('scrBgMedia').value.trim(),
      overlay: clampInt($('scrBgOverlay').value, 0, 100, 35), reduceMotion: !!$('scrBgReduce').checked
    };
    var body = { content: {} };
    body.background = bg;
    rpc('/api/screen/content', 'PUT', body).then(function () {
      toast('Background saved', 'ok');
    }).catch(fail).then(function () { void sc; });
  }

  function saveScreenMusic() {
    var mu = {
      enabled: !!$('scrMusicEnabled').checked, mediaId: $('scrMusicMedia').value.trim(),
      volume: clampInt($('scrMusicVolume').value, 0, 100, 40), loop: !!$('scrMusicLoop').checked,
      fadeInSec: clampInt($('scrMusicFadeIn').value, 0, 30, 0), fadeOutSec: clampInt($('scrMusicFadeOut').value, 0, 60, 0)
    };
    var body = { content: {} };
    body.music = mu;
    rpc('/api/screen/content', 'PUT', body).then(function () {
      toast('Music settings saved', 'ok');
    }).catch(fail);
  }

  function selectScreenTab(name) {
    var tabs = [['Live', 'scrTabLive', 'scrPanelLive'], ['Content', 'scrTabContent', 'scrPanelContent'],
      ['Schedule', 'scrTabSchedule', 'scrPanelSchedule'], ['Ticker', 'scrTabTicker', 'scrPanelTicker'],
      ['Bg', 'scrTabBg', 'scrPanelBg']];
    for (var i = 0; i < tabs.length; i++) {
      var on = tabs[i][0] === name;
      var tb = $(tabs[i][1]);
      var pn = $(tabs[i][2]);
      if (tb) tb.classList.toggle('active', on);
      if (pn) pn.hidden = !on;
    }
    if (name === 'Content' && scrPayload) fillScreenContent($('scrContentMode').value || 'starting', scrPayload);
  }

  function wireSeventh() {
    on('btnSaveLoading', 'click', function () { saveLoadingSettings(false); });
    on('btnResetLoading', 'click', function () { saveLoadingSettings(true); });
    on('btnReloadLoading', 'click', reloadLoadingPreview);
    on('btnUploadRolePack', 'click', uploadRolePack);
    on('btnReloadRoleIcons', 'click', loadRoleIcons);
    on('heroCropUsage', 'change', onHeroCropUsageChange);
    on('heroCropZoom', 'input', function () {
      if (!heroCropDraft) return;
      var z = clampInt($('heroCropZoom').value, 100, 250, 100) / 100;
      heroCropDraft[heroCropUsage].zoom = z;
      updateHeroPreview();
    });
    on('btnFaceFocus', 'click', faceFocus);
    on('btnHeroCropReset', 'click', resetHeroCrop);
    on('heroPreviewImg', 'load', updateHeroResizeInfo);
    on('heroPreviewImg', 'pointerdown', startHeroCropDrag);
    on('heroPreviewImg', 'pointermove', moveHeroCropDrag);
    on('heroPreviewImg', 'pointerup', endHeroCropDrag);
    on('heroPreviewImg', 'pointercancel', endHeroCropDrag);

    on('scrTabLive', 'click', function () { selectScreenTab('Live'); });
    on('scrTabContent', 'click', function () { selectScreenTab('Content'); });
    on('scrTabSchedule', 'click', function () { selectScreenTab('Schedule'); });
    on('scrTabTicker', 'click', function () { selectScreenTab('Ticker'); });
    on('scrTabBg', 'click', function () { selectScreenTab('Bg'); });

    var modeIds = ['scrModeStarting', 'scrModeBreak', 'scrModeNext', 'scrModeEnding'];
    for (var i = 0; i < modeIds.length; i++) {
      (function (id) {
        on(id, 'click', function () {
          var btn = $(id);
          var m = btn.getAttribute('data-screen-mode');
          rpc('/api/screen/mode', 'POST', { mode: m }).then(function () {
            toast('Screen mode: ' + m, 'ok');
          }).catch(fail);
        });
      })(modeIds[i]);
    }
    on('scrCdSetDuration', 'click', setScreenCountdownDuration);
    on('scrCdSetTarget', 'click', setScreenCountdownTarget);
    on('scrCdStart', 'click', function () { screenCountdownAction('start'); });
    on('scrCdPause', 'click', function () { screenCountdownAction('pause'); });
    on('scrCdResume', 'click', function () { screenCountdownAction('resume'); });
    on('scrCdReset', 'click', function () { screenCountdownAction('reset'); });
    on('scrCdSkip', 'click', function () { screenCountdownAction('skip'); });
    on('scrAdd10', 'click', function () { screenAdd(10); });
    on('scrAdd5', 'click', function () { screenAdd(5); });
    on('scrAdd1', 'click', function () { screenAdd(1); });
    on('scrAddMinus1', 'click', function () { screenAdd(-1); });
    on('btnScrSavePreset', 'click', saveScreenPreset);
    on('btnScrReloadPreview', 'click', function () {
      var fr = $('scrPreview');
      if (fr) fr.src = '/screen?t=' + Date.now();
    });
    on('scrContentMode', 'change', function () {
      if (scrPayload) fillScreenContent($('scrContentMode').value, scrPayload);
    });
    on('btnSaveScrContent', 'click', saveScreenContent);
    on('btnScrAddSchedule', 'click', addScreenSchedule);
    on('btnScrImportCsv', 'click', function () { importScreenCsv(false); });
    on('btnScrImportCsvReplace', 'click', function () { importScreenCsv(true); });
    on('btnScrAddTicker', 'click', addScreenTicker);
    on('scrTickerInput', 'keydown', function (ev) { if (ev.key === 'Enter') addScreenTicker(); });
    on('btnScrAddSocial', 'click', addScreenSocial);
    on('scrBgOverlay', 'input', function () { setText($('scrBgOverlayVal'), $('scrBgOverlay').value + '%'); });
    on('scrMusicVolume', 'input', function () { setText($('scrMusicVolumeVal'), $('scrMusicVolume').value + '%'); });
    on('btnScrUploadBg', 'click', function () { uploadScreenMedia('bg', 'scrBgFile', 'scrBgMedia', $('btnScrUploadBg')); });
    on('btnSaveScrBg', 'click', saveScreenBackground);
    on('btnScrUploadMusic', 'click', function () { uploadScreenMedia('music', 'scrMusicFile', 'scrMusicMedia', $('btnScrUploadMusic')); });
    on('btnSaveScrMusic', 'click', saveScreenMusic);
  }

  function loadScreenAdmin() {
    api('GET', '/api/screen').then(function (p) {
      applyScreenPayload(p);
    }).catch(function () { /* ignore */ });
    loadRoleIcons();
  }


  // ---------------------------------------------------------------------
  // Boot
  // ---------------------------------------------------------------------
  function init() {
    store = new DraftKit.Store();

    buildChips($('quickRoleChips'), quickFilter, function () {
      if (store && store.state) renderQuick(store.state);
    });
    buildChips($('poolRoleChips'), poolFilter, function () {
      if (store && store.state) renderHeroPool(store.state);
    });
    buildPlayerRows('blue');
    buildPlayerRows('red');

    wireUi();
    (function () {
      var hk = loadHotkeys();
      setVal($('hkBlue'), hk.blue); setVal($('hkRed'), hk.red); setVal($('hkBoth'), hk.both);
    })();
    syncQuickClear();
    loadHeadsState();

    store.on('update', function () {
      render();
    });
    store.on('frame-heads', function (payload) {
      if (payload && payload.visible) {
        headsLive.visible = { blue: !!payload.visible.blue, red: !!payload.visible.red };
        headsLive.hideAt = payload.hideAt || 0;
        headsLive.loaded = true;
      }
      renderHeadsLive();
    });
    store.on('cameras', function () { loadCameraAdmin(); });
    store.on('toast', onServerToast);
    store.on('connection', onConnection);
    store.on('screen', function (p) { applyScreenPayload(p); });
    store.on('heroesAvailable', function () {
      refreshHeroesBadge();
      if (!$('syncModal').hidden && syncState.diff && store.heroBadge && store.heroBadge().diff) {
        renderSyncDiff(store.heroBadge().diff, $('syncSource').value);
      }
    });

    activateSection(sectionFromHash(), false);
    renderDisplayUrls();
    refreshButtons();
    loadFrameEditor();
    loadCameraAdmin();
    loadCasterCornerTag();
    loadFrameLogo();
    loadScreenAdmin();
    // Web fonts can land after the first paint and change every text width;
    // re-render once they are ready so labels and tiles are never laid out
    // against a fallback font.
    if (document.fonts && document.fonts.ready) {
      document.fonts.ready.then(function () {
        if (store && store.state) render();
      });
    }
    store.start();
    setInterval(updateClock, 100);
    // fitText may first run against fallback metrics (or before the CSS
    // fonts.ready promise resolves). Explicitly load each face the UI uses,
    // then re-render so shrunk labels/ellipses use the real glyph widths.
    if (document.fonts && document.fonts.load) {
      Promise.all([
        document.fonts.load('500 16px "Chakra Petch"'),
        document.fonts.load('600 16px "Chakra Petch"'),
        document.fonts.load('700 16px "Chakra Petch"'),
        document.fonts.load('700 16px "Orbitron"'),
        document.fonts.load('900 16px "Orbitron"')
      ]).then(function () {
        if (store && store.state) render();
      }, function () { /* keep fallback-fit labels */ });
    }
    document.body.setAttribute('data-ready', '1');
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();

/* MLBB Draft — /control quick operator page (heads visibility + compact lineups). */
(function () {
  'use strict';

  var HOTKEY_KEY = 'mlbb-draft.hotkeys';
  var store = new DraftKit.Store();
  var heads = { visible: { blue: false, red: false }, hideAt: 0, loaded: false };
  var ui = { side: 'blue', key: '', mode: 'custom', draft: null, heroOrder: [], dragFrom: -1, busy: false };
  var cameraUi = { visible: { left: false, right: false }, swapped: false };
  var logoUi = { visible: false };
  var casterUi = { casters: [], show: {} };
  var clockTimer = 0;

  function $(id) { return document.getElementById(id); }

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }

  function clear(node) {
    while (node && node.firstChild) node.removeChild(node.firstChild);
  }

  function setText(id, text) {
    var n = typeof id === 'string' ? $(id) : id;
    if (n) n.textContent = String(text);
  }

  function setVal(id, value) {
    var n = typeof id === 'string' ? $(id) : id;
    if (n && n.value !== String(value)) n.value = String(value);
  }

  function toInt(v, fallback) {
    var n = parseInt(String(v), 10);
    return isFinite(n) ? n : fallback;
  }

  function setBusy(btn, busy) {
    if (!btn) return;
    btn.disabled = !!busy;
    btn.classList.toggle('busy', !!busy);
  }

  function toast(msg, kind) {
    if (typeof window.mlbbToast === 'function') {
      window.mlbbToast(msg, kind);
      return;
    }
    var box = $('ctlToast');
    if (!box) {
      box = el('div', 'ctl-toast');
      box.id = 'ctlToast';
      box.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:99;display:flex;flex-direction:column;gap:6px;max-width:340px;';
      document.body.appendChild(box);
    }
    var item = el('div', 'btn ' + (kind === 'err' ? 'btn-danger' : kind === 'ok' ? 'btn-gold' : 'btn-ghost'), msg);
    item.style.cssText = 'pointer-events:none;text-align:left;padding:10px 12px;';
    box.appendChild(item);
    setTimeout(function () { if (item.parentNode) item.parentNode.removeChild(item); }, 3200);
  }

  function api(method, path, body) {
    var init = {
      method: method,
      credentials: 'same-origin',
      headers: { 'Accept': 'application/json' }
    };
    if (body !== undefined && body !== null) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    return fetch(path, init).then(function (res) {
      if (res.status === 401) {
        window.location.href = '/login';
        var authErr = new Error('Session expired.');
        authErr.auth = true;
        throw authErr;
      }
      return res.text().then(function (text) {
        var data = null;
        if (text) {
          try { data = JSON.parse(text); } catch (e) { data = null; }
        }
        if (!res.ok) {
          var err = new Error((data && (data.error || data.code)) || ('Request failed (' + res.status + ')'));
          err.status = res.status;
          err.code = data && data.code;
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

  function waitRevision(rev) {
    if (!rev) return Promise.resolve(store.state);
    return new Promise(function (resolve) {
      var started = Date.now();
      (function poll() {
        if (store.state && Number(store.state.revision) >= Number(rev)) { resolve(store.state); return; }
        if (Date.now() - started > 4000) { resolve(store.state); return; }
        setTimeout(poll, 40);
      })();
    });
  }

  // ------------------------------------------------------------------ heads
  function applyHeads(payload) {
    if (!payload) return;
    var v = payload.visible || payload.heads && payload.heads.visible || payload;
    heads.visible = { blue: !!(v && v.blue), red: !!(v && v.red) };
    heads.hideAt = payload.hideAt || (payload.heads && payload.heads.hideAt) || 0;
    heads.loaded = true;
    renderHeads();
    if (store.state) renderLineup(store.state);
  }

  function renderHeads() {
    var v = heads.visible || {};
    var b = $('ctlHeadsBlue'), r = $('ctlHeadsRed'), both = $('ctlHeadsBoth');
    if (b) {
      b.className = 'touch-btn' + (v.blue ? ' on-blue' : '');
      b.setAttribute('aria-pressed', v.blue ? 'true' : 'false');
      setText('ctlHeadsBlueSub', v.blue ? 'ON AIR' : 'hidden');
    }
    if (r) {
      r.className = 'touch-btn' + (v.red ? ' on-red' : '');
      r.setAttribute('aria-pressed', v.red ? 'true' : 'false');
      setText('ctlHeadsRedSub', v.red ? 'ON AIR' : 'hidden');
    }
    if (both) {
      var all = !!(v.blue && v.red);
      both.className = 'touch-btn' + (all ? ' on-both' : '');
      setText('ctlHeadsBothLabel', all ? 'HIDE BOTH' : 'SHOW BOTH');
    }
    var txt = 'Blue: ' + (v.blue ? 'SHOWN' : 'hidden') + ' · Red: ' + (v.red ? 'SHOWN' : 'hidden');
    if ((v.blue || v.red) && heads.hideAt) {
      var left = Math.max(0, Math.round((heads.hideAt - Date.now()) / 1000));
      txt += ' · auto-hide in ' + left + 's';
    }
    setText('ctlHeadsStatus', txt);
  }

  function loadHeads() {
    api('GET', '/api/frame/heads').then(applyHeads).catch(function () { /* defaults */ });
  }

  function toggleSide(side) {
    api('POST', '/api/frame/heads/toggle', { side: side }).then(function (res) {
      applyHeads(res);
    }).catch(fail);
  }

  function toggleBoth() {
    var v = heads.visible || {};
    var show = !(v.blue && v.red);
    api('POST', '/api/frame/heads', { blue: show, red: show }).then(function (res) {
      applyHeads(res);
    }).catch(fail);
  }

  // ---------------------------------------------------------------- camera & logo
  function applyCameraState(config) {
    if (!config) return;
    var v = config.visible || {};
    cameraUi.visible = { left: !!v.left, right: !!v.right };
    cameraUi.swapped = !!config.swapped;
    var leftShow = $('ctlCameraLeftShow'), leftHide = $('ctlCameraLeftHide');
    var rightShow = $('ctlCameraRightShow'), rightHide = $('ctlCameraRightHide');
    if (leftShow) leftShow.classList.toggle('on-blue', cameraUi.visible.left);
    if (leftHide) leftHide.classList.toggle('on-red', !cameraUi.visible.left);
    if (rightShow) rightShow.classList.toggle('on-blue', cameraUi.visible.right);
    if (rightHide) rightHide.classList.toggle('on-red', !cameraUi.visible.right);
    var both = $('ctlCameraBoth');
    var all = cameraUi.visible.left && cameraUi.visible.right;
    if (both) {
      both.classList.toggle('on-both', all);
      setText('ctlCameraBothLabel', all ? 'HIDE BOTH' : 'SHOW BOTH');
    }
    setText('ctlCameraSwapSub', cameraUi.swapped ? 'swapped' : 'normal');
    setText('ctlCameraStatus', 'Left: ' + (cameraUi.visible.left ? 'shown' : 'hidden') +
      ' · Right: ' + (cameraUi.visible.right ? 'shown' : 'hidden') +
      ' · Swap: ' + (cameraUi.swapped ? 'swapped' : 'normal'));
  }

  function loadCameraState() {
    api('GET', '/api/cameras').then(applyCameraState).catch(function (err) {
      setText('ctlCameraStatus', 'Camera API unavailable: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function cameraAction(path, sides) {
    api('POST', path, sides ? { sides: sides } : {}).then(function (res) {
      if (res && res.visible) applyCameraState({ visible: res.visible, swapped: cameraUi.swapped });
      return loadCameraState();
    }).catch(fail);
  }

  function cameraBoth() {
    var show = !(cameraUi.visible.left && cameraUi.visible.right);
    cameraAction('/api/cameras/' + (show ? 'show' : 'hide'), ['left', 'right']);
  }

  function applyCasterControl(data) {
    if (data && Array.isArray(data.casters)) casterUi.casters = data.casters;
    if (data && data.show) casterUi.show = data.show;
    var host = $('ctlCasterChoices'), selectedID = casterUi.show.cornerTagCasterId || '';
    clear(host);
    if (!casterUi.casters.length) {
      var empty = el('div', 'empty-state', casterUi.show.cornerTagName
        ? 'Current tag name: ' + casterUi.show.cornerTagName + ' · Add and manage caster names in Full admin.'
        : 'No caster names saved yet. Add names in Full admin.');
      host.appendChild(empty);
    }
    for (var i = 0; i < casterUi.casters.length; i++) {
      (function (caster) {
        var option = el('label', 'control-caster-option');
        var radio = el('input');
        radio.type = 'radio'; radio.name = 'ctlCasterSelected'; radio.value = caster.id;
        radio.checked = caster.id === selectedID;
        if (radio.checked) option.classList.add('selected');
        radio.addEventListener('change', function () {
          if (radio.checked) selectCasterControl(caster.id);
        });
        option.appendChild(radio);
        option.appendChild(el('span', '', caster.name || 'Unnamed caster'));
        host.appendChild(option);
      })(casterUi.casters[i]);
    }
    var showButton = $('ctlCasterShow'), hideButton = $('ctlCasterHide');
    var canShow = !!selectedID || !!casterUi.show.cornerTagName;
    if (showButton) {
      showButton.disabled = !canShow;
      showButton.classList.toggle('on-both', casterUi.show.cornerTagVisible === true);
    }
    if (hideButton) {
      hideButton.classList.toggle('on-red', casterUi.show.cornerTagVisible !== true);
    }
    setText('ctlCasterStatus', casterUi.show.cornerTagVisible
      ? 'ON AIR: ' + (casterUi.show.cornerTagName || 'caster tag')
      : (casterUi.show.cornerTagName ? 'Hidden: ' + casterUi.show.cornerTagName : 'Caster name tag is hidden.'));
  }

  function loadCasterControl() {
    return api('GET', '/api/casters').then(applyCasterControl).catch(function (err) {
      setText('ctlCasterStatus', 'Caster API unavailable: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function selectCasterControl(id) {
    api('PATCH', '/api/casters/corner-tag', {
      casterId: id, visible: casterUi.show.cornerTagVisible === true
    }).then(applyCasterControl).catch(fail);
  }

  function setCasterTagVisibility(visible) {
    var selectedID = casterUi.show.cornerTagCasterId || '';
    if (visible && !selectedID && !casterUi.show.cornerTagName) {
      toast('Select a caster name in Full admin first.', 'warn');
      return;
    }
    var body = selectedID
      ? { casterId: selectedID, visible: visible }
      : { name: casterUi.show.cornerTagName || '', visible: visible };
    api('PATCH', '/api/casters/corner-tag', body).then(function (data) {
      applyCasterControl(data);
      toast(visible ? 'Caster name shown on frame' : 'Caster name hidden', 'ok');
    }).catch(fail);
  }

  function applyLogoState(data) {
    if (!data) return;
    var full = data.logo || data;
    var logos = full.logos || full;
    logoUi.visible = logos.visible !== undefined ? !!logos.visible : !!full.visible;
    var show = $('ctlLogoShow'), hide = $('ctlLogoHide');
    if (show) show.classList.toggle('on-both', logoUi.visible);
    if (hide) hide.classList.toggle('on-red', !logoUi.visible);
    setText('ctlLogoStatus', 'Centre logo: ' + (logoUi.visible ? 'visible' : 'hidden'));
  }

  function loadLogoState() {
    api('GET', '/api/frame/logo').then(applyLogoState).catch(function (err) {
      setText('ctlLogoStatus', 'Logo API unavailable: ' + ((err && err.message) || 'Request failed'));
      fail(err);
    });
  }

  function logoAction(path, label) {
    api('POST', path, {}).then(function (res) {
      applyLogoState(res);
      toast(label, 'ok');
      return loadLogoState();
    }).catch(fail);
  }

  // ----------------------------------------------------------------- hotkeys
  function loadHotkeys() {
    var def = { blue: 'Alt+1', red: 'Alt+2', both: 'Alt+H' };
    try {
      var raw = window.localStorage.getItem(HOTKEY_KEY);
      if (raw) {
        var p = JSON.parse(raw);
        if (p && typeof p === 'object') {
          if (p.blue) def.blue = String(p.blue);
          if (p.red) def.red = String(p.red);
          if (p.both) def.both = String(p.both);
        }
      }
    } catch (e) { /* keep defaults */ }
    return def;
  }

  function saveHotkeys() {
    var next = {
      blue: String($('ctlHkBlue').value || '').trim() || 'Alt+1',
      red: String($('ctlHkRed').value || '').trim() || 'Alt+2',
      both: String($('ctlHkBoth').value || '').trim() || 'Alt+H'
    };
    try {
      window.localStorage.setItem(HOTKEY_KEY, JSON.stringify(next));
      setText('ctlHotkeyStatus', 'Hotkeys saved: ' + next.blue + ' / ' + next.red + ' / ' + next.both);
      toast('Hotkeys saved', 'ok');
    } catch (e) {
      toast('Could not save hotkeys in this browser.', 'warn');
    }
    setVal('ctlHkBlue', next.blue); setVal('ctlHkRed', next.red); setVal('ctlHkBoth', next.both);
  }

  function matchHotkey(ev, spec) {
    var parts = String(spec || '').split('+').map(function (s) { return s.trim().toLowerCase(); }).filter(Boolean);
    if (!parts.length) return false;
    var key = parts[parts.length - 1];
    var needAlt = parts.indexOf('alt') >= 0;
    var needCtrl = parts.indexOf('ctrl') >= 0 || parts.indexOf('control') >= 0;
    var needShift = parts.indexOf('shift') >= 0;
    if (!!ev.altKey !== needAlt || !!ev.ctrlKey !== needCtrl || !!ev.shiftKey !== needShift) return false;
    if (ev.metaKey) return false;
    if (key === 'space') key = ' ';
    return String(ev.key || '').toLowerCase() === key;
  }

  function onKey(ev) {
    var tag = ev.target && ev.target.tagName ? String(ev.target.tagName).toLowerCase() : '';
    var typing = tag === 'input' || tag === 'textarea' || tag === 'select' || (ev.target && ev.target.isContentEditable);
    if (typing && !ev.altKey && !ev.ctrlKey && !ev.metaKey) return;
    var hk = loadHotkeys();
    if (matchHotkey(ev, hk.blue)) { ev.preventDefault(); toggleSide('blue'); }
    else if (matchHotkey(ev, hk.red)) { ev.preventDefault(); toggleSide('red'); }
    else if (matchHotkey(ev, hk.both)) { ev.preventDefault(); toggleBoth(); }
  }

  // ------------------------------------------------------------------ lineup
  function teamId(team) {
    var c = String((team && team.code) || '').trim();
    if (c) return c;
    var n = String((team && team.name) || '').trim();
    return n || 'team';
  }

  function draftOrder(st, side) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []).slice();
    picks.sort(function (a, b) { return (Number(a.slot) || 0) - (Number(b.slot) || 0); });
    var used = [false, false, false, false, false], out = [];
    for (var i = 0; i < picks.length; i++) {
      var pi = Number(picks[i].playerIndex);
      if (picks[i].skipped || !(pi >= 0 && pi < 5) || used[pi]) continue;
      used[pi] = true; out.push(pi);
    }
    for (var k = 0; k < 5; k++) if (!used[k]) out.push(k);
    return out;
  }

  function laneOrder(st, side) {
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

  function storedLineup(st, side) {
    var tid = teamId(st[side] || {});
    var gameNo = st.tournament ? Number(st.tournament.gameNo) || 0 : 0;
    var list = st.lineups || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].teamId === tid && Number(list[i].gameNo) === gameNo) return list[i];
    }
    return { teamId: tid, gameNo: gameNo, mode: 'custom', order: [0, 1, 2, 3, 4] };
  }

  function pickFor(st, side, pi) {
    var picks = (st.draft && st.draft.picks && st.draft.picks[side]) || [];
    for (var i = 0; i < picks.length; i++) {
      var l = picks[i];
      if (l && !l.skipped && Number(l.playerIndex) === Number(pi) && l.heroId) return l;
    }
    return null;
  }

  function pickedHeroes(st, side) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []).slice();
    picks.sort(function (a, b) { return (Number(a.slot) || 0) - (Number(b.slot) || 0); });
    var out = [];
    for (var i = 0; i < picks.length; i++) {
      var l = picks[i];
      if (!l || l.skipped || !l.heroId) continue;
      var dup = false;
      for (var k = 0; k < out.length; k++) if (Number(out[k].heroId) === Number(l.heroId)) dup = true;
      if (!dup) out.push(l);
      if (out.length >= 5) break;
    }
    return out;
  }

  function effectiveOrder(st, side, rec) {
    var mode = rec.mode || 'custom';
    if (mode === 'player') return [0, 1, 2, 3, 4];
    if (mode === 'lane') return laneOrder(st, side);
    if (mode === 'custom' && Array.isArray(rec.order) && rec.order.length === 5) return rec.order.slice();
    if (mode === 'heroes' && Array.isArray(rec.order) && rec.order.length === 5) {
      var byHero = {}, i;
      for (i = 0; i < 5; i++) {
        var l = pickFor(st, side, i);
        if (l) byHero[Number(l.heroId)] = i;
      }
      var mapped = [], ok = true;
      for (i = 0; i < 5; i++) {
        var pi = byHero[Number(rec.heroes && rec.heroes[i])];
        if (pi === undefined) { ok = false; break; }
        mapped.push(pi);
      }
      if (ok) return mapped;
      return rec.order.slice();
    }
    return draftOrder(st, side);
  }

  function rowKey(st, side, rec) {
    var picks = ((st.draft && st.draft.picks && st.draft.picks[side]) || []);
    var sig = picks.map(function (l) { return l ? (l.slot + ':' + l.playerIndex + ':' + (l.heroId || 0)) : ''; }).join(',');
    return side + '|' + rec.teamId + '|' + rec.gameNo + '|' + (rec.mode || 'custom') + '|' +
      JSON.stringify(rec.order || []) + '|' + JSON.stringify(rec.heroes || []) + '|' + sig;
  }

  function mountThumb(box, url, fbText) {
    var ok = !!url && DraftKit.isSafeUrl(url);
    if (ok) {
      var img = el('img');
      img.src = url;
      img.alt = '';
      box.appendChild(img);
    } else {
      box.appendChild(el('span', 'thumb-fb', fbText || '?'));
    }
  }

  function initials(name) {
    var s = String(name || '').trim();
    if (!s) return '?';
    var parts = s.split(/\s+/);
    if (parts.length > 1) return (parts[0].charAt(0) + parts[parts.length - 1].charAt(0)).toUpperCase();
    return s.slice(0, 2).toUpperCase();
  }

  function renderLineup(st) {
    if (!st) return;
    var side = ui.side === 'red' ? 'red' : 'blue';
    var rec = storedLineup(st, side);
    var key = rowKey(st, side, rec);
    if (ui.key !== key || !ui.draft) {
      ui.key = key;
      ui.draft = effectiveOrder(st, side, rec);
      ui.mode = rec.mode || 'custom';
      var picked = pickedHeroes(st, side);
      ui.heroOrder = picked.map(function (l) { return Number(l.heroId); });
      while (ui.heroOrder.length < 5) ui.heroOrder.push(0);
      if (rec.mode === 'heroes' && Array.isArray(rec.heroes) && rec.heroes.length === 5) {
        var any = false;
        for (var z = 0; z < 5; z++) if (rec.heroes[z]) any = true;
        if (any) ui.heroOrder = rec.heroes.map(function (v) { return Number(v) || 0; });
      }
    }
    var modeSel = $('ctlLineupMode');
    if (modeSel && modeSel.value !== ui.mode) modeSel.value = ui.mode;
    var bb = $('ctlLineupBlue'), rb = $('ctlLineupRed');
    if (bb) bb.classList.toggle('active', side === 'blue');
    if (rb) rb.classList.toggle('active', side === 'red');
    var keep = $('ctlLineupKeep');
    if (keep && st.settings) keep.checked = !!st.settings.keepLineupOrder;
    var team = st[side] || {};
    var players = team.players || [];
    var modeNames = { draft: 'Draft order', player: 'Player number', lane: 'Lane order', custom: 'Custom drag', heroes: 'By in-game heroes' };
    setText('ctlLineupStatus', (side === 'red' ? 'RED' : 'BLUE') + ' · ' + (team.name || 'Team') + ' · Game ' +
      ((rec.gameNo || 0) < 1 ? 1 : rec.gameNo) + ' · ' + (modeNames[ui.mode] || ui.mode));
    var host = $('ctlLineupRows');
    clear(host);
    var guides = $('ctlLineupGuides');
    if (guides && !guides.children.length) {
      for (var g = 0; g < 5; g++) guides.appendChild(el('div', 'lineup-guide'));
    }
    var hiddenOnAir = !(heads.visible && heads.visible[side]);
    if (ui.mode === 'heroes') {
      renderByHeroes(st, side, host, hiddenOnAir);
      return;
    }
    var canDrag = ui.mode === 'custom';
    for (var row = 0; row < 5; row++) {
      (function (rowIdx) {
        var pi = Number(ui.draft[rowIdx]);
        if (!(pi >= 0 && pi < 5)) pi = rowIdx;
        var p = players[pi] || {};
        var line = pickFor(st, side, pi);
        var hero = line ? store.hero(line.heroId) : null;
        var rowEl = el('div', 'lineup-row');
        if (canDrag) rowEl.setAttribute('draggable', 'true');
        if (hiddenOnAir) rowEl.classList.add('ghost-on-air');
        rowEl.appendChild(el('span', 'lineup-grip', canDrag ? '⋮⋮' : '·'));
        rowEl.appendChild(el('span', 'lineup-num', String(rowIdx + 1)));
        var btns = el('div', 'lineup-btns');
        var up = el('button', 'btn btn-ghost btn-sm', '↑');
        up.type = 'button';
        up.setAttribute('aria-label', 'Move player up');
        up.title = 'Move player up';
        up.disabled = rowIdx === 0;
        up.addEventListener('click', function () { moveLineupRow(side, rowIdx, -1); });
        var down = el('button', 'btn btn-ghost btn-sm', '↓');
        down.type = 'button';
        down.setAttribute('aria-label', 'Move player down');
        down.title = 'Move player down';
        down.disabled = rowIdx === 4;
        down.addEventListener('click', function () { moveLineupRow(side, rowIdx, 1); });
        btns.appendChild(up);
        btns.appendChild(down);
        rowEl.appendChild(btns);
        var head = el('div', 'lineup-head');
        mountThumb(head, p.headImg || p.img || '', initials(p.name));
        if (hero) {
          var hb = el('span', 'head-badge');
          mountThumb(hb, store.heroThumb(hero), initials(hero.name));
          head.appendChild(hb);
        }
        rowEl.appendChild(head);
        var who = el('div', 'lineup-who');
        who.appendChild(el('div', 'lineup-player', p.name || ('Player ' + (pi + 1))));
        who.appendChild(el('div', 'hint', p.role || '—'));
        rowEl.appendChild(who);
        var heroBox = el('div', 'lineup-hero');
        if (hero) {
          var hav = el('div', 'lineup-hero-av');
          mountThumb(hav, store.heroThumb(hero), initials(hero.name));
          heroBox.appendChild(hav);
          heroBox.appendChild(el('span', 'lineup-hero-name', hero.name || 'Hero'));
        } else {
          heroBox.appendChild(el('span', 'hint', 'No pick yet'));
        }
        rowEl.appendChild(heroBox);
        if (hiddenOnAir) rowEl.appendChild(el('span', 'ghost-chip', 'HIDDEN ON AIR'));
        if (canDrag) {
          rowEl.addEventListener('dragstart', function (ev) {
            ui.dragFrom = rowIdx;
            if (ev.dataTransfer) {
              ev.dataTransfer.effectAllowed = 'move';
              try { ev.dataTransfer.setData('text/plain', String(rowIdx)); } catch (e) { /* ignore */ }
            }
            rowEl.classList.add('dragging');
          });
          rowEl.addEventListener('dragend', function () { rowEl.classList.remove('dragging'); });
          rowEl.addEventListener('dragover', function (ev) { ev.preventDefault(); });
          rowEl.addEventListener('drop', function (ev) {
            ev.preventDefault();
            var from = ui.dragFrom;
            if (from === null || from === undefined || from < 0) {
              from = toInt(ev.dataTransfer ? ev.dataTransfer.getData('text/plain') : '', -1);
            }
            if (from < 0 || from > 4 || from === rowIdx) return;
            var moved = ui.draft.splice(from, 1)[0];
            ui.draft.splice(rowIdx, 0, moved);
            if (store.state) renderLineup(store.state);
          });
        }
        host.appendChild(rowEl);
      })(row);
    }
  }

  function moveLineupRow(side, from, delta) {
    if (ui.busy || !store.state) return;
    var to = from + delta;
    if (to < 0 || to > 4) return;
    ui.busy = true;
    api('POST', '/api/lineup/' + side + '/move', {
      from: from, to: to, expectedRev: Number(store.state.revision) || 0
    }).then(function (res) {
      ui.key = '';
      return waitRevision(res && res.revision).then(function () {
        if (store.state) renderLineup(store.state);
        toast('Lineup reordered', 'ok');
      });
    }).catch(fail).then(function () {
      ui.busy = false;
    });
  }

  function renderByHeroes(st, side, host, hiddenOnAir) {
    var picked = pickedHeroes(st, side);
    var byId = {};
    for (var i = 0; i < picked.length; i++) byId[Number(picked[i].heroId)] = picked[i];
    for (var row = 0; row < 5; row++) {
      (function (rowIdx) {
        var rowEl = el('div', 'lineup-row lineup-row-hero');
        if (hiddenOnAir) rowEl.classList.add('ghost-on-air');
        rowEl.appendChild(el('span', 'lineup-grip', '·'));
        rowEl.appendChild(el('span', 'lineup-num', String(rowIdx + 1)));
        var chosen = Number(ui.heroOrder[rowIdx]) || 0;
        var sel = el('select', 'inp inp-sm lineup-hero-select');
        sel.setAttribute('aria-label', 'Hero for row ' + (rowIdx + 1));
        var ph = el('option', '', picked.length ? 'Choose picked hero…' : 'Draft not complete');
        ph.value = '';
        sel.appendChild(ph);
        for (var h = 0; h < picked.length; h++) {
          var hid = Number(picked[h].heroId);
          var hero = store.hero(hid);
          var used = false;
          for (var q = 0; q < 5; q++) if (q !== rowIdx && Number(ui.heroOrder[q]) === hid) used = true;
          var opt = el('option', '', ((hero && hero.name) || ('Hero ' + hid)) + (used ? ' (used)' : ''));
          opt.value = String(hid);
          if (used) opt.disabled = true;
          sel.appendChild(opt);
        }
        sel.value = chosen ? String(chosen) : '';
        sel.addEventListener('change', function () {
          ui.heroOrder[rowIdx] = toInt(sel.value, 0);
          if (store.state) renderLineup(store.state);
        });
        rowEl.appendChild(sel);
        var hero = chosen ? store.hero(chosen) : null;
        var heroBox = el('div', 'lineup-hero');
        if (hero) {
          var hav = el('div', 'lineup-hero-av');
          mountThumb(hav, store.heroThumb(hero), initials(hero.name));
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
        if (hiddenOnAir) rowEl.appendChild(el('span', 'ghost-chip', 'HIDDEN ON AIR'));
        host.appendChild(rowEl);
      })(row);
    }
  }

  function applyLineup() {
    if (ui.busy || !store.state) return;
    var side = ui.side === 'red' ? 'red' : 'blue';
    var mode = $('ctlLineupMode').value;
    var btn = $('ctlLineupApply');
    var p;
    if (mode === 'heroes') {
      var ids = (ui.heroOrder || []).map(function (v) { return Number(v) || 0; });
      if (ids.length !== 5 || ids.some(function (v) { return !v; })) {
        toast('Choose the team’s five picked heroes in row order first.', 'warn');
        return;
      }
      p = api('POST', '/api/lineup/' + side + '/by-heroes', { heroIds: ids });
    } else {
      var body = { mode: mode };
      if (mode === 'custom') body.order = (ui.draft || []).map(function (v) { return Number(v); });
      p = api('PUT', '/api/lineup/' + side, body);
    }
    ui.busy = true;
    setBusy(btn, true);
    p.then(function (res) {
      ui.key = '';
      toast('Lineup updated', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store.state) renderLineup(store.state);
      });
    }).catch(function (err) {
      var msg = err && err.code === 'HERO_NOT_PICKED' ? 'HERO_NOT_PICKED: that hero was not picked by this team.' :
        err && err.code === 'DRAFT_INCOMPLETE' ? 'DRAFT_INCOMPLETE: lock all five picks for this team first.' :
          err && err.code === 'INVALID_ORDER' ? 'INVALID_ORDER: choose five distinct heroes.' : null;
      if (msg) toast(msg, 'err'); else fail(err);
    }).then(function () {
      ui.busy = false;
      setBusy(btn, false);
    });
  }

  function copyPrevious() {
    if (ui.busy || !store.state) return;
    var side = ui.side === 'red' ? 'red' : 'blue';
    var btn = $('ctlLineupCopyPrev');
    ui.busy = true;
    setBusy(btn, true);
    api('POST', '/api/lineup/' + side + '/copy-previous', {}).then(function (res) {
      ui.key = '';
      toast('Copied previous-game lineup', 'ok');
      return waitRevision(res && res.revision).then(function () {
        if (store.state) renderLineup(store.state);
      });
    }).catch(function (err) {
      if (err && err.code === 'NO_PREVIOUS_LINEUP') toast('No previous-game lineup exists for this team yet.', 'warn');
      else fail(err);
    }).then(function () {
      ui.busy = false;
      setBusy(btn, false);
    });
  }

  function patchKeep(checked) {
    api('PATCH', '/api/settings', { keepLineupOrder: !!checked }).then(function (res) {
      toast('Keep lineup order ' + (checked ? 'ON' : 'OFF'), 'ok');
      return waitRevision(res && res.revision);
    }).catch(function (err) {
      if (store.state) renderLineup(store.state);
      fail(err);
    });
  }

  // ------------------------------------------------------------------ draft
  function renderDraftSnapshot(st) {
    if (!st) return;
    var blue = (st.blue && st.blue.name) || 'Blue';
    var red = (st.red && st.red.name) || 'Red';
    var game = (st.tournament && st.tournament.gameNo) < 1 ? 1 : (st.tournament && st.tournament.gameNo) || 1;
    var draft = st.draft || {};
    var status = draft.status || 'idle';
    var stepText = '';
    if (status === 'running' || status === 'paused') {
      stepText = ' · step ' + (Number(draft.stepIndex) + 1) + ' · ' + (status === 'paused' ? 'PAUSED' : 'running');
    }
    setText('ctlDraftStatus', 'Game ' + game + ' · ' + blue + ' vs ' + red + ' · ' + status + stepText);
  }

  function setConn(connected) {
    var pill = $('ctlConn');
    if (pill) pill.className = 'conn-pill ' + (connected ? 'on' : 'off');
    setText('ctlConnText', connected ? 'LIVE' : 'RECONNECTING');
  }

  // ------------------------------------------------------------------ screen
  var scr = { payload: null, receivedAt: 0 };

  function parseScrDuration(text) {
    var parts = String(text || '').trim().split(':');
    if (parts.length < 2 || parts.length > 3) return NaN;
    var h = parts.length === 3 ? Number(parts[0]) : 0;
    var m = Number(parts[parts.length - 2]);
    var s = Number(parts[parts.length - 1]);
    if (!isFinite(h) || !isFinite(m) || !isFinite(s)) return NaN;
    if (h < 0 || h > 99 || m < 0 || m > 59 || s < 0 || s > 59) return NaN;
    if (Math.floor(h) !== h || Math.floor(m) !== m || Math.floor(s) !== s) return NaN;
    return ((h * 60 + m) * 60 + s) * 1000;
  }

  function fmtScrMs(ms) {
    var total = Math.max(0, Math.round(ms / 1000));
    var h = Math.floor(total / 3600), m = Math.floor((total % 3600) / 60), s = total % 60;
    function p2(n) { return (n < 10 ? '0' : '') + n; }
    return p2(h) + ':' + p2(m) + ':' + p2(s);
  }

  function scrRemainingMs() {
    var p = scr.payload;
    if (!p || !p.state || !p.state.countdown) return 0;
    var cd = p.state.countdown;
    if (cd.status === 'running') {
      var now = Number(p.serverNowMs) + (Date.now() - scr.receivedAt);
      return Math.max(0, Number(cd.endsAtMs) - now);
    }
    if (cd.status === 'paused') return Math.max(0, Number(cd.remainingMs) || 0);
    return 0;
  }

  function renderScreenControl() {
    var p = scr.payload;
    var modes = ['starting', 'break', 'next', 'ending'];
    var ids = { starting: 'ctlScrStarting', break: 'ctlScrBreak', next: 'ctlScrNext', ending: 'ctlScrEnding' };
    var active = p && p.mode;
    for (var i = 0; i < modes.length; i++) {
      var btn = $(ids[modes[i]]);
      if (btn) btn.classList.toggle('on-blue', active === modes[i]);
    }
    if (!p) return;
    var cd = (p.state && p.state.countdown) || {};
    var rem = scrRemainingMs();
    if (cd.status === 'done') {
      setText('ctlScrStatus', 'Mode: ' + active + ' · countdown DONE · ' + (cd.onZero && cd.onZero.text ? cd.onZero.text : 'on-zero state') + (cd.onZero && cd.onZero.after === 'fadeOut' ? ' · fades out on stream' : ''));
    } else if (cd.status === 'running') {
      setText('ctlScrStatus', 'Mode: ' + active + ' · RUNNING · ' + fmtScrMs(rem) + ' remaining' + (cd.label ? ' · ' + cd.label : ''));
    } else if (cd.status === 'paused') {
      setText('ctlScrStatus', 'Mode: ' + active + ' · PAUSED · ' + fmtScrMs(rem) + ' remaining' + (cd.label ? ' · ' + cd.label : ''));
    } else {
      setText('ctlScrStatus', 'Mode: ' + active + ' · countdown idle' + (cd.label ? ' · ' + cd.label : ''));
    }
    renderScreenPresets((p.state && p.state.presets) || []);
  }

  var scrPresetKey = '';

  function renderScreenPresets(list) {
    var host = $('ctlScrPresets');
    if (!host) return;
    var key = '';
    for (var k = 0; k < list.length; k++) key += (list[k].id || '') + '|' + (list[k].name || '') + ';';
    if (key === scrPresetKey && host.firstChild) return;
    scrPresetKey = key;
    clear(host);
    host.appendChild(el('span', '', 'Presets: '));
    if (!list.length) {
      host.appendChild(el('span', 'hint', 'none saved (create them in Admin → Screens)'));
      return;
    }
    for (var i = 0; i < list.length; i++) {
      (function (pre) {
        var btn = el('button', 'btn btn-ghost btn-sm', pre.name || 'Preset');
        btn.type = 'button';
        btn.title = (pre.mode ? pre.mode + ' · ' : '') + (pre.kind === 'target' ? (pre.time || '') + (pre.date ? ' ' + pre.date : '') : fmtScrMs(Number(pre.durationMs) || 0));
        btn.addEventListener('click', function () {
          api('POST', '/api/screen/presets/' + encodeURIComponent(pre.id) + '/start', {}).then(function () {
            toast('Preset started: ' + (pre.name || pre.id), 'ok');
          }).catch(fail);
        });
        host.appendChild(btn);
      })(list[i]);
    }
  }

  function applyScreenPayload(p) {
    if (!p || !p.state) return;
    scr.payload = p;
    scr.receivedAt = Date.now();
    renderScreenControl();
  }

  function scrAction(action) {
    api('POST', '/api/screen/countdown/' + action, {}).then(function () {
      return refreshScreen();
    }).catch(fail);
  }

  function refreshScreen() {
    return api('GET', '/api/screen').then(applyScreenPayload).catch(function () { /* SSE will catch up */ });
  }

  function setScrDuration() {
    var ms = parseScrDuration($('ctlScrDuration').value);
    if (isNaN(ms)) {
      toast('Duration must be HH:MM:SS (max 99:59:59)', 'warn');
      return;
    }
    api('POST', '/api/screen/countdown/set', { kind: 'duration', durationMs: ms }).then(function () {
      toast('Countdown set and started: ' + fmtScrMs(ms), 'ok');
      return refreshScreen();
    }).catch(function (err) {
      if (err && err.code === 'TIME_OUT_OF_RANGE') toast('Countdown is limited to 99:59:59.', 'warn');
      else fail(err);
    });
  }

  function scrAdd(min) {
    api('POST', '/api/screen/countdown/add', { deltaMs: min * 60000 }).then(function () {
      return refreshScreen();
    }).catch(fail);
  }

  function setScrMode(mode) {
    api('POST', '/api/screen/mode', { mode: mode }).then(function () {
      toast('Screen mode: ' + mode, 'ok');
      return refreshScreen();
    }).catch(fail);
  }

  // ----------------------------------------------------------------- wiring
  function wire() {
    var b = $('ctlHeadsBlue'), r = $('ctlHeadsRed'), both = $('ctlHeadsBoth');
    if (b) b.addEventListener('click', function () { toggleSide('blue'); });
    if (r) r.addEventListener('click', function () { toggleSide('red'); });
    if (both) both.addEventListener('click', toggleBoth);
    var cb = {
      ctlCameraLeftShow: function () { cameraAction('/api/cameras/show', ['left']); },
      ctlCameraLeftHide: function () { cameraAction('/api/cameras/hide', ['left']); },
      ctlCameraRightShow: function () { cameraAction('/api/cameras/show', ['right']); },
      ctlCameraRightHide: function () { cameraAction('/api/cameras/hide', ['right']); },
      ctlCameraBoth: cameraBoth,
      ctlCameraSwap: function () { api('POST', '/api/cameras/swap', {}).then(loadCameraState).catch(fail); },
      ctlCameraReset: function () { api('POST', '/api/cameras/swap/reset', {}).then(loadCameraState).catch(fail); },
      ctlCasterShow: function () { setCasterTagVisibility(true); },
      ctlCasterHide: function () { setCasterTagVisibility(false); },
      ctlLogoShow: function () { logoAction('/api/frame/logo/show', 'Centre logo shown'); },
      ctlLogoHide: function () { logoAction('/api/frame/logo/hide', 'Centre logo hidden'); },
      ctlLogoNext: function () { logoAction('/api/frame/logo/next', 'Centre logo advanced'); }
    };
    Object.keys(cb).forEach(function (id) {
      var node = $(id);
      if (node) node.addEventListener('click', cb[id]);
    });
    var save = $('ctlSaveHotkeys');
    if (save) save.addEventListener('click', saveHotkeys);
    var bb = $('ctlLineupBlue'), rb = $('ctlLineupRed');
    if (bb) bb.addEventListener('click', function () { ui.side = 'blue'; ui.key = ''; if (store.state) renderLineup(store.state); });
    if (rb) rb.addEventListener('click', function () { ui.side = 'red'; ui.key = ''; if (store.state) renderLineup(store.state); });
    var mode = $('ctlLineupMode');
    if (mode) mode.addEventListener('change', function () {
      if (!store.state) return;
      var st = store.state, side = ui.side === 'red' ? 'red' : 'blue';
      ui.mode = mode.value;
      if (ui.mode === 'draft') ui.draft = draftOrder(st, side);
      else if (ui.mode === 'player') ui.draft = [0, 1, 2, 3, 4];
      else if (ui.mode === 'lane') ui.draft = laneOrder(st, side);
      else if (ui.mode === 'heroes') {
        var picked = pickedHeroes(st, side);
        ui.heroOrder = picked.map(function (l) { return Number(l.heroId); });
        while (ui.heroOrder.length < 5) ui.heroOrder.push(0);
      }
      renderLineup(st);
    });
    var apply = $('ctlLineupApply');
    if (apply) apply.addEventListener('click', applyLineup);
    var copy = $('ctlLineupCopyPrev');
    if (copy) copy.addEventListener('click', copyPrevious);
    var keep = $('ctlLineupKeep');
    if (keep) keep.addEventListener('change', function () { patchKeep(keep.checked); });
    var scrModeIds = ['ctlScrStarting', 'ctlScrBreak', 'ctlScrNext', 'ctlScrEnding'];
    for (var i = 0; i < scrModeIds.length; i++) {
      (function (id) {
        var mb = $(id);
        if (mb) mb.addEventListener('click', function () { setScrMode(mb.getAttribute('data-screen-mode')); });
      })(scrModeIds[i]);
    }
    var scrClicks = {
      ctlScrSetDuration: setScrDuration,
      ctlScrStart: function () { scrAction('start'); },
      ctlScrPause: function () { scrAction('pause'); },
      ctlScrResume: function () { scrAction('resume'); },
      ctlScrReset: function () { scrAction('reset'); },
      ctlScrSkip: function () { scrAction('skip'); },
      ctlScrAdd10: function () { scrAdd(10); },
      ctlScrAdd5: function () { scrAdd(5); },
      ctlScrAdd1: function () { scrAdd(1); },
      ctlScrMinus1: function () { scrAdd(-1); }
    };
    Object.keys(scrClicks).forEach(function (id) {
      var sb = $(id);
      if (sb) sb.addEventListener('click', scrClicks[id]);
    });
    var scrDur = $('ctlScrDuration');
    if (scrDur) scrDur.addEventListener('keydown', function (ev) { if (ev.key === 'Enter') setScrDuration(); });
    document.addEventListener('keydown', onKey);
  }

  function boot() {
    var hk = loadHotkeys();
    setVal('ctlHkBlue', hk.blue); setVal('ctlHkRed', hk.red); setVal('ctlHkBoth', hk.both);
    wire();
    loadHeads();
    loadCameraState();
    loadCasterControl();
    loadLogoState();
    window.addEventListener('focus', loadCasterControl);
    store.on('update', function () {
      if (store.state) renderLineup(store.state);
      renderDraftSnapshot(store.state);
    });
    store.on('connection', function (p) { setConn(!!(p && p.connected)); });
    store.on('frame-heads', function (payload) { applyHeads(payload); });
    store.on('frame', function (payload) {
      if (payload && payload.casterShow) applyCasterControl({ show: payload.casterShow });
    });
    store.on('cameras', function () { loadCameraState(); });
    store.on('screen', function (payload) { applyScreenPayload(payload); });
    store.start();
    if (store.screenPayload) applyScreenPayload(store.screenPayload);
    refreshScreen();
    clockTimer = setInterval(function () {
      if ((heads.visible.blue || heads.visible.red) && heads.hideAt) renderHeads();
      if (scr.payload) renderScreenControl();
    }, 500);
    void clockTimer;
    document.body.setAttribute('data-ready', '1');
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
  else boot();
})();

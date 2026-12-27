/* MLBB Draft client store (shared by admin + OBS overlays). */
/*
* DraftKit — shared browser store for the OBS overlays and admin UI.
*
* No dependencies, no build step, no CDN. Usage:
*
*   var store = new DraftKit.Store();       // connects to /api/events
*   store.on('update', render);             // snapshot/state/catalog changed
*   store.on('toast', showToast);           // {message} server toasts
*   store.on('connection', setConnected);   // {connected:boolean}
*   store.start();
*
* Timer model: the server is authoritative. A state payload carries
* draft.timer.endsAtUnixMs plus serverNowMs; we compute a clock offset once
* per payload and count down locally (remainingMs / timerSeconds). No timer
* ticks travel over SSE.
*/
(function (global) {
'use strict';
var RECONNECT_MS = 3000;
function parseJSON(text) {
try {
return JSON.parse(text);
} catch (err) {
return null;
}
}
function clampNum(value, lo, hi) {
var n = Number(value);
if (!isFinite(n)) return lo;
return Math.max(lo, Math.min(hi, n));
}
function cropFor(hero,usage){var c=hero&&hero.crops&&usage?hero.crops[usage]:null;if(c&&typeof c==='object'){var z=Number(c.zoom);return{x:clampNum(c.x,0,100),y:clampNum(c.y,0,100),zoom:isFinite(z)&&z>=1?Math.min(z,8):1};}return{x:clampNum(hero&&typeof hero.cropX==='number'&&isFinite(hero.cropX)?hero.cropX:50,0,100),y:clampNum(hero&&typeof hero.cropY==='number'&&isFinite(hero.cropY)?hero.cropY:50,0,100),zoom:1};}
function cropPosition(hero,usage){var c=cropFor(hero,usage);return c.x+'% '+c.y+'%';}
function portraitHash(hero){var m=/^\/assets\/[0-9a-f]{2}\/([0-9a-f]{64})\.[a-z0-9]+(?:[?#].*)?$/i.exec(hero&&hero.portrait?String(hero.portrait):'');return m?m[1].toLowerCase():'';}
function renditionUrl(hero,usage){var h=portraitHash(hero);if(!h||!usage)return'';var c=cropFor(hero,usage);return'/r/'+h+'/'+usage+'.webp?v='+Math.round(c.x)+'-'+Math.round(c.y)+'-'+Math.round(c.zoom*100);}
function clockText(ms) {
var secs = Math.max(0, Math.ceil((Number(ms) || 0) / 1000));
return secs < 10 ? '0' + secs : String(secs);
}
function expandTurns(turns) {
var steps = [];
var turnOf = [];
var inTurn = [];
turns = turns || [];
for (var ti = 0; ti < turns.length; ti++) {
var t = turns[ti] || {};
var n = Math.max(1, Number(t.count) || 1);
for (var k = 0; k < n; k++) {
steps.push({ side: t.side, action: t.action });
turnOf.push(ti);
inTurn.push(k);
}
}
return { turns: turns, steps: steps, turnOf: turnOf, inTurn: inTurn };
}
function isSafeUrl(raw) {
if (typeof raw !== 'string') return false;
var u = raw.trim();
if (!u) return false;
if (/^\/(assets|static|seed|screen-media|media)\//.test(u)) return true;
if (/^https?:\/\//i.test(u)) return true;
if (/^data:image\/(png|jpe?g|webp|gif);/i.test(u)) return true;
return false;
}
function Store(options) {
options = options || {};
this.url = options.url || '/api/events';
this.state = null;
this.frame = null;
this.frameHeads = null;
this.heroes = [];
this.spells = [];
this.connected = false;
this.lastRevision = 0;
this._lastEventId = '';
this._offset = 0;
this._listeners = {};
this._heroById = new Map();
this._spellById = new Map();
this.swapGen = 0;
this._blueName = null;
this.heroBadgeData = null;
this._es = null;
this._reconnectTimer = null;
this._watchdog = null;
this._openWatchdog = null;
this._stopped = false;
}
Store.prototype.on = function (name, fn) {
if (typeof fn !== 'function') return function () {};
var list = this._listeners[name] || (this._listeners[name] = []);
list.push(fn);
var self = this;
return function () {
self.off(name, fn);
};
};
Store.prototype.off = function (name, fn) {
var list = this._listeners[name];
if (!list) return;
var i = list.indexOf(fn);
if (i >= 0) list.splice(i, 1);
};
Store.prototype._emit = function (name, payload) {
var list = this._listeners[name];
if (!list || !list.length) return;
list = list.slice();
for (var i = 0; i < list.length; i++) {
try {
list[i](payload);
} catch (err) {
if (global.console && console.error) console.error('[DraftKit] listener error', err);
}
}
};
Store.prototype.start = function () {
this._stopped = false;
if (!this._es && !this._reconnectTimer) this._connect();
};
Store.prototype.stop = function () {
this._stopped = true;
clearTimeout(this._reconnectTimer);
this._reconnectTimer = null;
clearTimeout(this._watchdog);
this._watchdog = null;
clearTimeout(this._openWatchdog);
this._openWatchdog = null;
if (this._es) {
this._dropEs(this._es);
}
};
Store.prototype._dropEs = function (es) {
if (this._es === es) this._es = null;
clearTimeout(this._watchdog);
this._watchdog = null;
clearTimeout(this._openWatchdog);
this._openWatchdog = null;
es.onopen = null;
es.onerror = null;
try {
es.close();
} catch (err) {
/* already closed */
}
this._setConnected(false);
};
Store.prototype._setConnected = function (connected) {
if (this.connected === connected) return;
this.connected = connected;
this._emit('connection', { connected: connected });
};
Store.prototype._scheduleReconnect = function () {
if (this._stopped || this._reconnectTimer) return;
var self = this;
this._reconnectTimer = setTimeout(function () {
self._reconnectTimer = null;
self._connect();
}, RECONNECT_MS);
};
Store.prototype._connect = function () {
if (this._stopped) return;
this._reconnectTimer = null;
var url = this.url;
if (this._lastEventId) {
url += (url.indexOf('?') >= 0 ? '&' : '?') + 'lastEventId=' + encodeURIComponent(this._lastEventId);
}
var es;
try {
es = new global.EventSource(url);
} catch (err) {
this._scheduleReconnect();
return;
}
this._es = es;
var self = this;
clearTimeout(this._openWatchdog);
this._openWatchdog = setTimeout(function () {
if (self._es === es && es.readyState !== 1) {
self._dropEs(es);
self._scheduleReconnect();
}
}, 8000);
es.onopen = function () {
if (self._es !== es) return;
clearTimeout(self._openWatchdog);
self._openWatchdog = null;
clearTimeout(self._watchdog);
self._watchdog = null;
self._setConnected(true);
};
es.onerror = function () {
if (self._es !== es) return;
self._setConnected(false);
if (es.readyState === 2) {
self._dropEs(es);
self._scheduleReconnect();
return;
}
clearTimeout(self._watchdog);
self._watchdog = setTimeout(function () {
if (self._es === es && es.readyState !== 1) {
self._dropEs(es);
self._scheduleReconnect();
}
}, 5000);
};
function listen(name, handler) {
es.addEventListener(name, function (ev) {
if (self._es !== es) return;
if (ev.lastEventId) self._lastEventId = ev.lastEventId;
handler(ev);
});
}
listen('snapshot', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || !payload.state) return;
self._setHeroes(Array.isArray(payload.heroes) ? payload.heroes : []);
self._setSpells(Array.isArray(payload.spells) ? payload.spells : []);
if (payload.heroesAvailable) self.heroBadgeData = payload.heroesAvailable;
self._applyState(payload.state);
self._emit('update', self);
self._emit('snapshot', self);
});
listen('state', function (ev) {
var st = parseJSON(ev.data);
if (!st || typeof st !== 'object') return;
if (self.state && typeof st.revision === 'number' && typeof self.state.revision === 'number' &&
st.revision < self.state.revision) {
return; // stale live event queued before the snapshot
}
self._applyState(st);
self._emit('update', self);
});
listen('heroes', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || !Array.isArray(payload.heroes)) return;
self._setHeroes(payload.heroes);
self._emit('update', self);
});
listen('spells', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || !Array.isArray(payload.spells)) return;
self._setSpells(payload.spells);
self._emit('update', self);
});
listen('toast', function (ev) {
var payload = parseJSON(ev.data);
if (payload && typeof payload.message === 'string' && payload.message) {
self._emit('toast', payload);
}
});
listen('job', function (ev) {
var payload = parseJSON(ev.data);
if (payload && payload.id) self._emit('job', payload);
});
listen('heroesAvailable', function (ev) {
var payload = parseJSON(ev.data);
if (payload && payload.heroesAvailable) {
self.heroBadgeData = payload.heroesAvailable;
self._emit('heroesAvailable', self.heroBadgeData);
}
});
// Frame profile / caster / test-pattern live updates. Frame events carry no
// SSE id (the revision lives inside the payload); overlays re-fetch
// GET /api/frame on reconnect and compare rev themselves.
listen('frame', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || typeof payload !== 'object' || !payload.profile) return;
self.frame = payload;
self._emit('frame', payload);
});
// Small player-head visibility event: {seq, visible:{blue,red}, instant, hideAt}.
listen('frame-heads', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || typeof payload !== 'object') return;
self.frameHeads = payload;
self._emit('frame-heads', payload);
});
listen('frame-cameras', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || typeof payload !== 'object') return;
self.frameCameras = payload;
self._emit('frame-cameras', payload);
});
listen('cameras', function (ev) {
var payload = parseJSON(ev.data);
if (payload && typeof payload === 'object') self._emit('cameras', payload);
});
listen('screen', function (ev) {
var payload = parseJSON(ev.data);
if (!payload || !payload.state) return;
self.screenPayload = payload;
self._emit('screen', payload);
});
};
Store.prototype._applyState = function (st) {
this.state = st;
this._noteSides(st);
if (typeof st.revision === 'number' && st.revision > this.lastRevision) {
this.lastRevision = st.revision;
}
var timer = st.draft && st.draft.timer;
if (timer && typeof timer.serverNowMs === 'number' && timer.serverNowMs > 0) {
this._offset = timer.serverNowMs - Date.now();
}
};
Store.prototype._setHeroes = function (list) {
this.heroes = list;
var map = new Map();
for (var i = 0; i < list.length; i++) {
var h = list[i];
if (h && h.id !== undefined && h.id !== null) map.set(Number(h.id), h);
}
this._heroById = map;
};
Store.prototype._setSpells = function (list) {
this.spells = list;
var map = new Map();
for (var i = 0; i < list.length; i++) {
var sp = list[i];
if (sp && sp.id !== undefined && sp.id !== null) map.set(String(sp.id), sp);
}
this._spellById = map;
};
Store.prototype.hero = function (id) {
var n = Number(id);
if (!isFinite(n)) return null;
return this._heroById.get(n) || null;
};
Store.prototype.spell = function (id) {
if (id === undefined || id === null) return null;
return this._spellById.get(String(id)) || null;
};
// heroThumb is the small square icon (grids, ban slots, lock dialog).
Store.prototype.heroThumb = function (hero) {
if (!hero) return '';
return hero.avatar || hero.img || hero.portrait || '';
};
// heroPortrait is the large art (pick slots, loading screen), falling back
// to the icon when the source only provided one image.
Store.prototype.heroPortrait = function (hero) {
if (!hero) return '';
return hero.portrait || hero.avatar || hero.img || '';
};
// heroByImage finds the hero whose avatar/portrait/img matches a URL.
Store.prototype.heroByImage = function (url) {
if (!url) return null;
var list = this.heroes || [];
for (var i = 0; i < list.length; i++) {
var h = list[i];
if (h.avatar === url || h.portrait === url || h.img === url) return h;
}
return null;
};
Store.prototype.heroImage = function (hero) {
return this.heroPortrait(hero);
};
// swapGen increments whenever the teams change sides, so overlays can play
// the 500 ms cross-slide without ever showing an empty column.
Store.prototype._noteSides = function (st) {
if (!st || !st.blue || !st.red) {
this.swapGen = 0;
this._blueName = null;
return;
}
var key = String(st.blue.name) + '|' + String(st.blue.code);
if (this._blueName === null) {
this._blueName = key;
this.swapGen = 0;
return;
}
if (key !== this._blueName) {
this._blueName = key;
this.swapGen = (this.swapGen || 0) + 1;
}
};
// heroesAvailable is the "N new heroes available" badge payload.
Store.prototype.heroBadge = function () {
var b = this.heroBadgeData;
if (!b) return null;
if (b.status !== 'ok') return null;
var n = (Number(b.new) || 0) + (Number(b.updated) || 0);
if (n <= 0) return null;
return { count: n, new: Number(b.new) || 0, updated: Number(b.updated) || 0, source: b.source, diff: b.diff || null };
};
Store.prototype.heroForSlot = function (slot) {
if (!slot || slot.skipped || !slot.heroId) return null;
return this.hero(slot.heroId);
};
Store.prototype.lockForSlot = function (list, slot) {
list = list || [];
for (var i = 0; i < list.length; i++) {
if (list[i] && Number(list[i].slot) === Number(slot)) return list[i];
}
return null;
};
Store.prototype.turns = function () {
var st = this.state;
return (st && Array.isArray(st.sequence)) ? st.sequence : [];
};
Store.prototype.expanded = function () {
return expandTurns(this.turns());
};
Store.prototype.totalSlots = function (side, action) {
var turns = this.turns();
var n = 0;
for (var i = 0; i < turns.length; i++) {
var t = turns[i] || {};
if (t.side === side && t.action === action) n += Math.max(1, Number(t.count) || 1);
}
return n;
};
Store.prototype.usedHeroIds = function () {
var used = new Set();
var st = this.state;
if (!st || !st.draft) return used;
var kinds = ['bans', 'picks'];
var sides = ['blue', 'red'];
for (var k = 0; k < kinds.length; k++) {
var bySide = st.draft[kinds[k]] || {};
for (var s = 0; s < sides.length; s++) {
var list = bySide[sides[s]] || [];
for (var i = 0; i < list.length; i++) {
if (list[i] && list[i].heroId) used.add(Number(list[i].heroId));
}
}
}
return used;
};
Store.prototype.stepView = function () {
var st = this.state;
var empty = {
step: null, turn: null, index: -1, total: 0, isPrep: false,
turnIndex: -1, turnCount: 0, slotInTurn: 0, slotsInTurn: 0
};
if (!st || !st.draft) return empty;
var turns = Array.isArray(st.sequence) ? st.sequence : [];
var ex = expandTurns(turns);
var d = st.draft;
empty.turnCount = turns.length;
var prep = !!(d.timer && d.timer.phase === 'prep' && d.step < 0);
var curTurn = (d.status === 'running' || d.status === 'paused');
if (prep) {
var t0 = turns[0] || null;
return {
step: ex.steps[0] || null, turn: t0, index: 0, total: ex.steps.length, isPrep: true,
turnIndex: t0 ? 0 : -1, turnCount: turns.length, slotInTurn: 0,
slotsInTurn: t0 ? Math.max(1, Number(t0.count) || 1) : 0
};
}
var idx = typeof d.step === 'number' ? d.step : -1;
var inRange = idx >= 0 && idx < ex.steps.length;
var ti = -1;
if (curTurn && typeof d.turnIndex === 'number' && d.turnIndex >= 0 && d.turnIndex < turns.length) {
ti = d.turnIndex;
} else if (inRange) {
ti = ex.turnOf[idx];
}
var t = ti >= 0 ? turns[ti] : null;
var slotInTurn = 0;
if (t) {
if (curTurn && typeof d.slotInTurn === 'number') slotInTurn = d.slotInTurn;
else if (inRange) slotInTurn = ex.inTurn[idx];
}
return {
step: inRange ? ex.steps[idx] : null,
turn: t,
index: inRange ? idx : idx,
total: ex.steps.length,
isPrep: false,
turnIndex: ti,
turnCount: turns.length,
slotInTurn: slotInTurn,
slotsInTurn: t ? Math.max(1, Number(t.count) || 1) : 0
};
};
Store.prototype.turnBanner = function () {
var v = this.stepView();
if (!v.turn) return '';
var t = v.turn;
if (t.action === 'swap' || t.side === 'both') return 'SWAP PHASE';
var label = (t.side === 'red' ? 'RED' : 'BLUE') + ' SIDE – ' + String(t.action || '').toUpperCase();
if (v.slotsInTurn > 1) label += ' ' + (v.slotInTurn + 1) + ' OF ' + v.slotsInTurn;
return label;
};
Store.prototype.timeUp = function () {
var st = this.state;
if (!st || !st.draft) return false;
var d = st.draft;
var t = d.timer || {};
if (d.status !== 'running') return false;
if (t.phase !== 'ban' && t.phase !== 'pick' && t.phase !== 'swap') return false;
return (Number(t.durationMs) || 0) > 0 && !(t.endsAtUnixMs > 0) && !(t.remainingMs > 0);
};
Store.prototype.now = function () {
return Date.now() + this._offset;
};
Store.prototype.timerLive = function () {
var st = this.state;
if (!st || !st.draft || st.draft.status !== 'running') return false;
var t = st.draft.timer || {};
return typeof t.endsAtUnixMs === 'number' && t.endsAtUnixMs > 0;
};
Store.prototype.remainingMs = function (atMs) {
var now = typeof atMs === 'number' ? atMs : this.now();
var st = this.state;
if (!st || !st.draft) return 0;
var d = st.draft;
var t = d.timer || {};
if (d.status === 'running' && typeof t.endsAtUnixMs === 'number' && t.endsAtUnixMs > 0) {
return Math.max(0, t.endsAtUnixMs - now);
}
if (typeof t.remainingMs === 'number' && t.remainingMs > 0) {
return t.remainingMs;
}
if (typeof t.endsAtUnixMs === 'number' && t.endsAtUnixMs > 0) {
return Math.max(0, t.endsAtUnixMs - now);
}
return 0;
};
Store.prototype.timerSeconds = function (atMs) {
return Math.max(0, Math.ceil(this.remainingMs(atMs) / 1000));
};
function Audio(enabled) {
this.enabled = typeof enabled === 'function' ? enabled : function () { return true; };
this.ctx = null;
}
Audio.prototype._context = function () {
var Ctor = global.AudioContext || global.webkitAudioContext;
if (!Ctor) return null;
if (!this.ctx) {
try {
this.ctx = new Ctor();
} catch (err) {
this.ctx = null;
}
}
return this.ctx;
};
Audio.prototype.unlock = function () {
var ctx = this._context();
if (!ctx) return;
try {
if (ctx.state === 'suspended' && ctx.resume) {
var p = ctx.resume();
if (p && p.catch) p.catch(function () {});
}
} catch (err) {
/* audio is optional */
}
};
Audio.prototype.tone = function (freq, ms, gain, delaySec, type) {
if (!this.enabled()) return;
var ctx = this._context();
if (!ctx) return;
try {
if (ctx.state === 'suspended' && ctx.resume) {
var p = ctx.resume();
if (p && p.catch) p.catch(function () {});
}
var t0 = ctx.currentTime + (delaySec || 0);
var dur = Math.max(0.03, (ms || 100) / 1000);
var osc = ctx.createOscillator();
var g = ctx.createGain();
osc.type = type || 'sine';
osc.frequency.setValueAtTime(freq, t0);
g.gain.setValueAtTime(0.0001, t0);
g.gain.exponentialRampToValueAtTime(Math.max(0.001, gain || 0.06), t0 + 0.012);
g.gain.exponentialRampToValueAtTime(0.0001, t0 + dur);
osc.connect(g);
g.connect(ctx.destination);
osc.start(t0);
osc.stop(t0 + dur + 0.03);
} catch (err) {
/* audio is optional */
}
};
Audio.prototype.chord = function (freqs, ms, gain) {
for (var i = 0; i < freqs.length; i++) {
this.tone(freqs[i], ms, gain, i * 0.07, 'triangle');
}
};
Audio.prototype.pick = function () {
this.chord([523.25, 783.99], 110, 0.07);
};
Audio.prototype.ban = function () {
this.tone(233.08, 150, 0.075, 0, 'triangle');
this.tone(174.61, 190, 0.065, 0.09, 'triangle');
};
Audio.prototype.skip = function () {
this.tone(329.63, 120, 0.05, 0, 'sine');
};
Audio.prototype.warn = function () {
this.tone(659.25, 70, 0.05, 0, 'sine');
};
Audio.prototype.tick = function () {
this.tone(880, 60, 0.055, 0, 'sine');
};
Audio.prototype.timeout = function () {
this.tone(392, 180, 0.075, 0, 'square');
this.tone(261.63, 260, 0.07, 0.14, 'square');
};
Audio.prototype.complete = function () {
this.chord([523.25, 659.25, 783.99, 1046.5], 160, 0.085);
};
global.DraftKit = {
Store: Store,
Audio: Audio,
cropPosition: cropPosition,
cropFor: cropFor,
portraitHash: portraitHash,
renditionUrl: renditionUrl,
clockText: clockText,
isSafeUrl: isSafeUrl,
expandTurns: expandTurns
};
})(window);
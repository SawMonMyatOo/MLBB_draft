/* MLBB Draft — /screen pre-show / break / up-next / ending overlay.
   Renders server-authoritative state from GET /api/screen and the SSE "screen"
   event. Never writes a time value itself: the countdown is derived locally
   from endsAtMs + the server clock offset, so every client agrees within 1s. */
(function () {
  'use strict';
  var store = new DraftKit.Store();
  function $(id) { return document.getElementById(id); }
  var stage = $('stage');
  var root = $('screenRoot');
  var main = $('scrMain');
  var els = {
    bgLayer: $('bgLayer'), bgMedia: $('bgMedia'), bgOverlay: $('bgOverlay'), bgParticles: $('bgParticles'),
    wipeA: $('wipeA'), wipeB: $('wipeB'),
    scrHead: $('scrHead'), tourLine: $('tourLine'), seasonLine: $('seasonLine'), stageLine: $('stageLine'),
    brandSeason: $('brandSeason'), brandUni: $('brandUni'),
    tickerWrap: $('tickerWrap'), tickerTrack: $('tickerTrack'),
    last10: $('last10'), last10Digit: $('last10Digit'), last10Ring: $('last10Ring'),
    postZero: $('postZero'), pzText: $('pzText'), pauseInd: $('pauseInd'),
    credits: $('credits'), creditsTrack: $('creditsTrack'), music: $('music')
  };

  /* ---- locked mode routes: /screen/<mode>, /screen?mode=x&lock=1 ---- */
  function validMode(m) { return m === 'starting' || m === 'break' || m === 'next' || m === 'ending'; }
  var lockedMode = '';
  (function () {
    var path = String(location.pathname || '');
    var m = /^\/screen\/([a-z]+)\/?$/.exec(path);
    if (m && validMode(m[1])) lockedMode = m[1];
    if (!lockedMode) {
      var q = new URLSearchParams(location.search || '');
      var qm = q.get('mode');
      if (qm && validMode(qm) && q.get('lock') === '1') lockedMode = qm;
    }
  })();

  function fitStage() {
    var w = window.innerWidth || 1920;
    var h = window.innerHeight || 1080;
    var s = Math.min(w / 1920, h / 1080);
    stage.style.transform = 'translate(' + ((w - 1920 * s) / 2) + 'px,' + ((h - 1080 * s) / 2) + 'px) scale(' + s + ')';
  }
  window.addEventListener('resize', fitStage);
  fitStage();

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }
  function safe(url) { return url && DraftKit.isSafeUrl(url) ? url : ''; }
  function setText(node, text) { node.textContent = text === undefined || text === null ? '' : String(text); }

  /* ---- particles (created once; DOM transform/opacity animations only) ---- */
  (function particles() {
    if (!els.bgParticles) return;
    var seed = 1337;
    function rnd() { seed = (seed * 16807) % 2147483647; return (seed - 1) / 2147483646; }
    var frag = document.createDocumentFragment();
    for (var i = 0; i < 26; i++) {
      var p = el('span', 'particle');
      var size = 3 + Math.floor(rnd() * 7);
      p.style.width = size + 'px';
      p.style.height = size + 'px';
      p.style.left = Math.round(rnd() * 1920) + 'px';
      p.style.top = Math.round(300 + rnd() * 900) + 'px';
      p.style.animationDuration = (11 + rnd() * 14).toFixed(1) + 's';
      p.style.animationDelay = (-rnd() * 20).toFixed(1) + 's';
      frag.appendChild(p);
    }
    els.bgParticles.appendChild(frag);
  })();

  /* ---- state ---- */
  var payload = null;
  var clockOffset = 0; // serverNow - localNow
  var currentMode = '';
  var mainSig = '';
  var renderedKey = '';
  var countdown = null;
  var tickTimer = 0;
  var lastTickSec = -1;
  var last10RunKey = '';
  var last10Seen = {};
  var zeroRunKey = '';
  var zeroSoundPlayed = {};
  var lastRevision = -1;
  var refreshTimer = 0;
  var audioCtx = null;

  function nowServer() { return Date.now() + clockOffset; }

  /* ---- theme ---- */
  function applyTheme(p) {
    var th = p.theme || {};
    var rs = document.documentElement.style;
    if (th.trim) { rs.setProperty('--trim', th.trim); rs.setProperty('--trim-light', th.trimLight || th.trim); }
    if (th.trimLight) rs.setProperty('--trim-light', th.trimLight);
    if (th.trimGlow) rs.setProperty('--trim-glow', th.trimGlow);
    else if (th.trim) rs.setProperty('--trim-glow', hexAlpha(th.trim, .38));
    if (th.blue) rs.setProperty('--blue', th.blue);
    if (th.red) rs.setProperty('--red', th.red);
    if (th.text) { rs.setProperty('--text', th.text); rs.setProperty('--ink', th.text); }
  }
  function hexAlpha(hex, a) {
    var m = /^#?([0-9a-f]{6})$/i.exec(String(hex || ''));
    if (!m) return 'rgba(201,168,76,' + a + ')';
    var n = parseInt(m[1], 16);
    return 'rgba(' + ((n >> 16) & 255) + ',' + ((n >> 8) & 255) + ',' + (n & 255) + ',' + a + ')';
  }

  /* ---- header ---- */
  function renderHeader(p, c) {
    els.scrHead.hidden = c.showHeader === false;
    var tour = p.tournament || {};
    setText(els.tourLine, tour.name || 'MLBB CHAMPIONSHIP SERIES');
    var season = [];
    if (tour.season) season.push(tour.season);
    if (tour.match) season.push(tour.match);
    setText(els.seasonLine, season.join(' · '));
    var stageBits = [];
    if (tour.stage) stageBits.push(tour.stage);
    if (p.bestOf) stageBits.push('BEST OF ' + p.bestOf);
    if (p.gameNo) stageBits.push('GAME ' + p.gameNo);
    setText(els.stageLine, stageBits.join('  ·  '));
    els.seasonLine.hidden = season.length === 0;
    // Branding logos: season (left) and university (right).
    var branding = p.branding || [];
    var seasonURL = '', uniURL = '';
    for (var i = 0; i < branding.length; i++) {
      var b = branding[i] || {};
      var key = String(b.key || '').toLowerCase();
      if (!seasonURL && (key.indexOf('season') >= 0 || key === 'left')) seasonURL = safe(b.url);
      if (!uniURL && (key.indexOf('university') >= 0 || key.indexOf('uni') >= 0 || key === 'right')) uniURL = safe(b.url);
    }
    setImg(els.brandSeason, seasonURL);
    setImg(els.brandUni, uniURL);
  }
  function setImg(img, url) {
    if (url) {
      if (img.getAttribute('data-src') !== url) {
        img.setAttribute('data-src', url);
        img.src = url;
      }
      img.hidden = false;
      img.onerror = function () { img.hidden = true; };
    } else {
      img.hidden = true;
      img.removeAttribute('src');
      img.removeAttribute('data-src');
    }
  }

  /* ---- background ---- */
  var currentBgURL = '';
  function renderBackground(sc, p) {
    var bg = sc.background || {};
    var kind = p.backgroundKind || bg.kind || 'gradient';
    var url = safe(p.backgroundUrl);
    els.bgLayer.hidden = kind === 'none';
    var reduce = !!bg.reduceMotion;
    stage.classList.toggle('bg-reduce', reduce || !!bg.paused);
    root.classList.toggle('bg-reduce', reduce);
    if (bg.overlay !== undefined && bg.overlay !== null) els.bgOverlay.style.opacity = String(Math.max(0, Math.min(100, Number(bg.overlay) || 0)) / 100);
    if ((kind === 'image' || kind === 'video') && url) {
      if (currentBgURL !== url || els.bgMedia.getAttribute('data-kind') !== kind) {
        currentBgURL = url;
        els.bgMedia.setAttribute('data-kind', kind);
        while (els.bgMedia.firstChild) els.bgMedia.removeChild(els.bgMedia.firstChild);
        if (kind === 'video' && /\.(webm|mp4|m4v)([?#].*)?$/i.test(url)) {
          var v = document.createElement('video');
          v.muted = true; v.defaultMuted = true; v.loop = true; v.autoplay = true; v.playsInline = true;
          v.setAttribute('muted', ''); v.setAttribute('playsinline', '');
          v.preload = 'auto'; v.src = url;
          v.addEventListener('error', function () { v.style.display = 'none'; });
          els.bgMedia.appendChild(v);
          var pr = v.play(); if (pr && pr.catch) pr.catch(function () { });
        } else {
          var img = document.createElement('img');
          img.alt = ''; img.decoding = 'async'; img.src = url;
          img.addEventListener('error', function () { img.style.display = 'none'; });
          els.bgMedia.appendChild(img);
        }
      }
      els.bgMedia.hidden = false;
    } else {
      els.bgMedia.hidden = true;
      currentBgURL = '';
      els.bgMedia.removeAttribute('data-kind');
      while (els.bgMedia.firstChild) els.bgMedia.removeChild(els.bgMedia.firstChild);
    }
    // Background music: default OFF; only plays when enabled and a URL exists.
    var mu = sc.music || {};
    var murl = safe(p.musicUrl);
    if (mu.enabled && murl) {
      if (els.music.getAttribute('data-src') !== murl) {
        els.music.setAttribute('data-src', murl);
        els.music.src = murl;
      }
      els.music.loop = mu.loop !== false;
      els.music.volume = Math.max(0, Math.min(100, Number(mu.volume) || 40)) / 100;
      tryPlayMusic();
    } else {
      if (!els.music.paused) { try { els.music.pause(); } catch (e) { } }
      els.music.removeAttribute('src');
      els.music.removeAttribute('data-src');
    }
  }

  // Browser autoplay policies may reject play() until the page receives a
  // gesture. Retry on the next interaction; OBS sources usually allow it at
  // once. A rejected promise is expected, never an error.
  function tryPlayMusic() {
    if (!els.music || els.music.paused === false) return;
    if (!els.music.getAttribute('src')) return;
    var mp = els.music.play();
    if (mp && mp.catch) mp.catch(function () { });
  }
  ['pointerdown', 'keydown', 'touchstart'].forEach(function (evt) {
    document.addEventListener(evt, tryPlayMusic, { passive: true });
  });

  /* ---- screen blocks ---- */
  function renderMain(p, mode, c) {
    var sc = p.state || {};
    var casters = p.casters || [];
    var sponsors = p.sponsors || [];
    var socials = sc.socials || [];
    var schedule = sc.schedule || [];
    var ticker = sc.ticker || [];
    var sigParts = [mode, JSON.stringify(c), JSON.stringify(sc.schedule || []), JSON.stringify(sc.socials || []),
      JSON.stringify(p.casters || []), JSON.stringify(p.sponsors || []), JSON.stringify(p.branding || []),
      JSON.stringify(p.tournament || {}), JSON.stringify(p.blue || {}), JSON.stringify(p.red || {}),
      p.bestOf, p.stage, p.gameNo, JSON.stringify(sc.background || {})];
    var sig = sigParts.join('|');
    if (sig === mainSig) return;
    mainSig = sig;

    while (main.firstChild) main.removeChild(main.firstChild);
    var heroRow = el('div', 'hero-row');
    var primary = el('div', 'primary' + (mode === 'ending' ? ' ending' : ''));
    var side = el('div', 'side-col');
    heroRow.appendChild(primary);

    /* Headline */
    if (c.showHeadline !== false) {
      var hw = el('div', 'headline-wrap');
      var head = el('div', 'headline', c.headline || '');
      hw.appendChild(head);
      hw.appendChild(el('div', 'headline-rule'));
      if (c.subText) hw.appendChild(el('div', 'subtext', c.subText));
      primary.appendChild(hw);
    }

    /* Ending: MATCH RESULT block + next match + thank-you */
    if (mode === 'ending') {
      primary.appendChild(buildResult(p));
      var nextBits = nextMatchInfo(p, schedule, c);
      if (nextBits) {
        var nm = el('div', 'next-match-line');
        nm.appendChild(document.createTextNode('NEXT MATCH: '));
        var nb = el('b', '', nextBits);
        nm.appendChild(nb);
        primary.appendChild(nm);
      }
      if (c.subText) primary.appendChild(el('div', 'thankyou', c.subText));
    }

    /* Countdown panel */
    if (c.showCountdown !== false) {
      primary.appendChild(buildCountdown(c));
    }

    /* Up Next card */
    if (c.showUpNext !== false && mode !== 'ending') {
      var up = buildUpNext(p, schedule, c);
      if (up) side.appendChild(up);
    }

    /* Schedule rail */
    if (c.showSchedule !== false && schedule.length) {
      side.appendChild(buildRail(schedule));
    }

    if (side.firstChild) heroRow.appendChild(side);
    main.appendChild(heroRow);
    var heads = main.querySelectorAll('.headline');
    for (var hi = 0; hi < heads.length; hi++) autoFit(heads[hi], 78, 34, 1);

    /* Lower strips */
    var strips = el('div', 'strips');
    if (c.showCasters !== false && casters.length) strips.appendChild(buildCasters(casters));
    if (c.showSponsors !== false && sponsors.length) strips.appendChild(buildSponsors(sponsors));
    if (c.showSocials !== false && socials.length) strips.appendChild(buildSocials(socials));
    if (strips.firstChild) main.appendChild(strips);

    /* Credits loop (ending only, when there is something to credit) */
    renderCredits(mode, c, casters, sponsors, schedule);

    /* Last-10 overlay lives in its own layer; ensure it is above content */
    if (mode === 'ending' && c.showCountdown === false) {
      els.last10.hidden = true;
    }
  }

  function autoFit(node, max, min, maxLines) {
    node.style.fontSize = max + 'px';
    if (!node.clientWidth) return;
    var size = max;
    var guard = 0;
    while (size > min && guard++ < 80) {
      var overW = node.scrollWidth > node.clientWidth + 1;
      var overH = maxLines && node.scrollHeight > size * 1.35 * maxLines + 6;
      if (!overW && !overH) break;
      size -= 2;
      node.style.fontSize = size + 'px';
    }
  }

  function buildResult(p) {
    var wrap = el('div', 'result-block');
    wrap.appendChild(el('div', 'result-title', 'MATCH RESULT'));
    var row = el('div', 'result-row');
    var blue = p.blue || {};
    var red = p.red || {};
    var bs = Number(blue.score) || 0;
    var rs = Number(red.score) || 0;
    var maxPips = Math.max(1, Number(p.bestOf) || 3);
    row.appendChild(resultTeam('blue', 'BLUE', blue, bs, bs > rs, maxPips, p.stage));
    var vs = el('div', 'result-vs');
    vs.appendChild(el('span', '', 'VS'));
    row.appendChild(vs);
    row.appendChild(resultTeam('red', 'RED', red, rs, rs > bs, maxPips, p.stage));
    wrap.appendChild(row);
    return wrap;
  }
  function resultTeam(side, fallback, team, score, winner, maxPips, stageName) {
    var box = el('div', 'result-team ' + side + (winner ? ' winner' : ''));
    var left = el('div');
    left.style.minWidth = '0';
    var name = el('div', 'rt-name', team.name || fallback + ' TEAM');
    left.appendChild(name);
    var pips = el('div', 'rt-pips');
    var maxShow = Math.min(7, Math.max(maxPips, score));
    for (var i = 0; i < maxShow; i++) pips.appendChild(el('i', i < score ? 'on' : ''));
    left.appendChild(pips);
    box.appendChild(left);
    var right = el('div', 'rt-right');
    right.appendChild(el('div', 'rt-score', String(score)));
    if (winner) {
      var tag = el('div', 'winner-tag', 'WINNER');
      right.appendChild(tag);
      if (stageName) tag.title = stageName;
    }
    box.appendChild(right);
    return box;
  }

  function nextMatchInfo(p, schedule, c) {
    for (var i = 0; i < schedule.length; i++) {
      if (schedule[i] && schedule[i].status === 'upcoming') {
        var it = schedule[i];
        var bits = [];
        if (it.time) bits.push(it.time);
        bits.push((it.teamA || 'TBD') + ' vs ' + (it.teamB || 'TBD'));
        if (it.stage) bits.push(it.stage);
        return bits.join('  ·  ');
      }
    }
    if (schedule.length) {
      var last = schedule[schedule.length - 1];
      if (last && last.teamA && last.teamB) return last.teamA + ' vs ' + last.teamB + (last.stage ? '  ·  ' + last.stage : '');
    }
    var blue = p.blue || {}, red = p.red || {};
    if (blue.name && red.name) return blue.name + ' vs ' + red.name;
    return c.subText || '';
  }

  function buildCountdown(c) {
    var style = c.countdownStyle || 'digits-bar';
    var panel = el('div', 'cd-panel');
    panel.id = 'cdPanel';
    panel.setAttribute('data-style', style);
    var label = el('div', 'cd-label', '');
    label.id = 'cdLabel';
    panel.appendChild(label);
    var row = el('div', 'cd-digits-row');
    if (style === 'digits-ring') {
      var wrap = el('div', 'cd-wrap');
      var digits = el('div', 'cd-digits', '00:00');
      digits.id = 'cdDigits';
      var units = el('div', 'cd-units');
      units.id = 'cdUnits';
      wrap.appendChild(digits);
      wrap.appendChild(units);
      // ring
      var ring = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      ring.setAttribute('class', 'cd-ring');
      ring.setAttribute('viewBox', '0 0 100 100');
      var bgc = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
      bgc.setAttribute('class', 'ring-bg'); bgc.setAttribute('cx', '50'); bgc.setAttribute('cy', '50'); bgc.setAttribute('r', '44');
      var fgc = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
      fgc.setAttribute('class', 'ring-fg'); fgc.id = 'cdRingFg';
      fgc.setAttribute('cx', '50'); fgc.setAttribute('cy', '50'); fgc.setAttribute('r', '44');
      fgc.setAttribute('stroke-dasharray', '276.46'); fgc.setAttribute('stroke-dashoffset', '0');
      ring.appendChild(bgc); ring.appendChild(fgc);
      row.appendChild(ring);
      row.appendChild(wrap);
      // Move ring to the left of the digits, vertically centered.
    } else {
      var wrap2 = el('div', 'cd-wrap');
      var digits2 = el('div', 'cd-digits', '00:00');
      digits2.id = 'cdDigits';
      var units2 = el('div', 'cd-units');
      units2.id = 'cdUnits';
      wrap2.appendChild(digits2);
      wrap2.appendChild(units2);
      row.appendChild(wrap2);
    }
    panel.appendChild(row);
    if (style === 'digits-bar') {
      var bar = el('div', 'cd-bar');
      bar.id = 'cdBar';
      var fill = el('div', 'cd-bar-fill');
      fill.id = 'cdBarFill';
      bar.appendChild(fill);
      panel.appendChild(bar);
    }
    return panel;
  }

  function buildUpNext(p, schedule, c) {
    var source = c.upNextSource || 'teams';
    var blue = p.blue || {}, red = p.red || {};
    var item = null;
    if (source === 'schedule') {
      for (var i = 0; i < schedule.length; i++) {
        if (schedule[i] && schedule[i].status !== 'done') { item = schedule[i]; break; }
      }
      if (!item) return null;
    }
    var box = el('div', 'upnext');
    var title = el('div', 'upnext-title');
    title.appendChild(el('span', '', 'UP NEXT'));
    var meta = [];
    if (p.bestOf) meta.push('BO' + p.bestOf);
    if (p.gameNo) meta.push('GAME ' + p.gameNo);
    title.appendChild(el('span', 'upnext-meta', meta.join(' · ')));
    box.appendChild(title);
    var teams = el('div', 'upnext-teams');
    var teamA = item ? { name: item.teamA, logo: '' } : { name: blue.name || 'BLUE TEAM', logo: blue.logo || '' };
    var teamB = item ? { name: item.teamB, logo: '' } : { name: red.name || 'RED TEAM', logo: red.logo || '' };
    teams.appendChild(upNextTeam('blue', teamA));
    teams.appendChild(el('div', 'upnext-vs', 'VS'));
    teams.appendChild(upNextTeam('red', teamB));
    box.appendChild(teams);
    var info = el('div', 'upnext-info');
    if (item) {
      if (item.stage) info.appendChild(el('span', '', item.stage));
      if (item.time) info.appendChild(el('span', '', item.time));
      if (item.status === 'live') info.appendChild(el('span', 'bo', 'LIVE NOW'));
    } else {
      if (p.stage) info.appendChild(el('span', '', p.stage));
      info.appendChild(el('span', 'bo', 'BEST OF ' + (Number(p.bestOf) || 3)));
      if (p.gameNo) info.appendChild(el('span', '', 'GAME ' + p.gameNo));
    }
    box.appendChild(info);
    return box;
  }
  function upNextTeam(side, t) {
    var box = el('div', 'upnext-team ' + side);
    var url = safe(t.logo);
    if (url) {
      var img = document.createElement('img');
      img.alt = ''; img.decoding = 'async'; img.src = url;
      img.addEventListener('error', function () { img.style.display = 'none'; var fb = img.nextSibling; if (fb) fb.hidden = false; });
      box.appendChild(img);
    }
    var code = String(t.name || side).replace(/[^A-Za-z0-9]/g, '').substring(0, 3).toUpperCase() || side.substring(0, 3).toUpperCase();
    var fb = el('div', 'upnext-fb', code);
    if (url) fb.hidden = true;
    box.appendChild(fb);
    box.appendChild(el('div', 'upnext-name', t.name || (side === 'blue' ? 'BLUE TEAM' : 'RED TEAM')));
    return box;
  }

  function buildRail(schedule) {
    var rail = el('div', 'rail');
    rail.appendChild(el('div', 'rail-title', 'SCHEDULE'));
    var nextMarked = false;
    for (var i = 0; i < schedule.length && i < 6; i++) {
      var it = schedule[i] || {};
      var status = it.status || 'upcoming';
      var row = el('div', 'rail-item ' + status);
      if (status === 'upcoming' && !nextMarked) { row.classList.add('next'); nextMarked = true; }
      row.appendChild(el('div', 'r-time', it.time || ''));
      var m = el('div', 'r-match', (it.teamA || 'TBD') + ' vs ' + (it.teamB || 'TBD'));
      row.appendChild(m);
      if (status === 'live') row.appendChild(el('span', 'r-badge', 'LIVE'));
      else if (row.classList.contains('next')) row.appendChild(el('span', 'r-badge', 'NEXT'));
      else row.appendChild(el('span', 'r-badge', ''));
      if (it.stage) row.appendChild(el('div', 'r-stage', it.stage));
      else row.appendChild(el('div', 'r-stage', ''));
      rail.appendChild(row);
    }
    return rail;
  }

  function buildCasters(casters) {
    var strip = el('div', 'strip');
    strip.appendChild(el('span', 'strip-label', 'CASTERS'));
    for (var i = 0; i < casters.length; i++) {
      var c = casters[i] || {};
      var card = el('div', 'caster-card');
      var ph = el('div', 'caster-photo');
      var url = safe(c.photo);
      if (url) {
        var img = document.createElement('img');
        img.alt = c.name || ''; img.decoding = 'async'; img.src = url;
        ph.appendChild(img);
      } else {
        ph.appendChild(el('span', 'caster-init', String(c.name || '?').trim().charAt(0).toUpperCase() || '?'));
      }
      card.appendChild(ph);
      var meta = el('div', 'caster-meta');
      meta.appendChild(el('div', 'caster-name', c.name || ''));
      if (c.role) meta.appendChild(el('div', 'caster-role', c.role));
      card.appendChild(meta);
      strip.appendChild(card);
    }
    return strip;
  }

  function buildSponsors(sponsors) {
    var strip = el('div', 'strip');
    strip.appendChild(el('span', 'strip-label', 'SPONSORS'));
    for (var i = 0; i < sponsors.length && i < 12; i++) {
      var s = sponsors[i] || {};
      var url = safe(s.url);
      if (!url) continue;
      var item = el('div', 'sponsor-item');
      item.style.animationDelay = (-i * 0.9).toFixed(1) + 's';
      var img = document.createElement('img');
      img.alt = s.name || 'sponsor'; img.decoding = 'async'; img.src = url;
      img.addEventListener('error', function () { this.style.display = 'none'; });
      item.appendChild(img);
      strip.appendChild(item);
    }
    return strip;
  }

  /* Compact original SVG glyphs for social icons. */
  var SOCIAL_PATHS = {
    facebook: 'M13 3h-2.5C8.6 3 7 4.6 7 6.5V9H5v3h2v7h3v-7h2.2l.4-3H10V6.8c0-.7.3-1 1-1h2V3z',
    tiktok: 'M14 3c.4 2 1.7 3.4 4 3.7V9c-1.5.1-2.8-.3-4-1v6.2c0 3-2.3 5.3-5.2 5.3C6 19.5 4 17.6 4 15c0-2.7 2.2-4.8 5-4.8.4 0 .8 0 1.2.1v3c-.4-.2-.8-.2-1.2-.2-1.1 0-2 .8-2 1.9 0 1 .9 1.8 2 1.8 1.3 0 2.2-.9 2.2-2.4V3H14z',
    youtube: 'M21 8.2c-.2-1.4-.9-2-2.2-2.2C17 5.6 12 5.6 12 5.6s-5 0-6.8.4C3.9 6.2 3.2 6.8 3 8.2 2.6 9.5 2.6 12 2.6 12s0 2.5.4 3.8c.2 1.4.9 2 2.2 2.2 1.8.4 6.8.4 6.8.4s5 0 6.8-.4c1.3-.2 2-.8 2.2-2.2.4-1.3.4-3.8.4-3.8s0-2.5-.4-3.8zM10 15V9l5 3-5 3z',
    instagram: 'M12 8.2A3.8 3.8 0 1015.8 12 3.8 3.8 0 0012 8.2zm0 6.2A2.4 2.4 0 1114.4 12 2.4 2.4 0 0112 14.4zM17 4H7a3 3 0 00-3 3v10a3 3 0 003 3h10a3 3 0 003-3V7a3 3 0 00-3-3zm1.4 12.4a1.8 1.8 0 01-1.8 1.8H7.4a1.8 1.8 0 01-1.8-1.8V7.4a1.8 1.8 0 011.8-1.8h9.2a1.8 1.8 0 011.8 1.8zM16.5 7.6a.9.9 0 11-.9.9.9.9 0 01.9-.9z',
    x: 'M17.5 3h3l-6.6 7.5L21.6 21h-5.9l-4.3-5.6L6.4 21H3.3l7-8L2.6 3h6l3.9 5.2L17.5 3zm-1 16.2h1.7L7.7 4.7H5.9l10.6 14.5z',
    discord: 'M19.3 5.6A16.6 16.6 0 0015.2 4.3l-.5 1a15 15 0 00-5.4 0l-.5-1A16.6 16.6 0 004.7 5.6C2.2 9.3 1.5 12.9 1.8 16.4A16.8 16.8 0 007 19l.9-1.4a10.7 10.7 0 01-1.7-.8l.4-.3a11.9 11.9 0 0010.8 0l.4.3a10.7 10.7 0 01-1.7.8L17 19a16.8 16.8 0 005.2-2.6c.4-4.1-.6-7.7-2.9-10.8zM8.7 14.2c-1 0-1.8-.9-1.8-2s.8-2 1.8-2 1.8.9 1.8 2-.8 2-1.8 2zm6.6 0c-1 0-1.8-.9-1.8-2s.8-2 1.8-2 1.8.9 1.8 2-.8 2-1.8 2z'
  };
  function buildSocials(socials) {
    var strip = el('div', 'strip');
    for (var i = 0; i < socials.length && i < 5; i++) {
      var s = socials[i] || {};
      var item = el('div', 'social-item');
      var icon = String(s.icon || 'facebook').toLowerCase();
      var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      svg.setAttribute('viewBox', '0 0 24 24');
      svg.setAttribute('aria-hidden', 'true');
      var path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      path.setAttribute('d', SOCIAL_PATHS[icon] || SOCIAL_PATHS.facebook);
      svg.appendChild(path);
      item.appendChild(svg);
      item.appendChild(el('span', '', s.handle || ''));
      strip.appendChild(item);
    }
    return strip;
  }

  function renderCredits(mode, c, casters, sponsors, schedule) {
    if (mode !== 'ending') {
      els.credits.hidden = true;
      return;
    }
    var items = [];
    for (var i = 0; i < casters.length; i++) if (casters[i] && casters[i].name) items.push(['CASTER', casters[i].name + (casters[i].role ? ' — ' + casters[i].role : '')]);
    for (var j = 0; j < sponsors.length; j++) if (sponsors[j] && sponsors[j].name) items.push(['SPONSOR', sponsors[j].name]);
    var show = (c.credits === true || c.showCredits === true) && items.length > 0;
    if (!show) { els.credits.hidden = true; return; }
    while (els.creditsTrack.firstChild) els.creditsTrack.removeChild(els.creditsTrack.firstChild);
    for (var k = 0; k < items.length; k++) {
      var row = el('div');
      row.appendChild(el('b', '', items[k][0]));
      row.appendChild(document.createTextNode(items[k][1]));
      els.creditsTrack.appendChild(row);
    }
    els.credits.hidden = false;
  }

  /* ---- ticker ---- */
  function renderTicker(sc, c, mode) {
    var ticker = sc.ticker || [];
    var show = c.showTicker !== false && ticker.length > 0 && mode !== 'ending';
    els.tickerWrap.hidden = !show;
    if (!show) return;
    var msgKey = ticker.join('\u0001') + '|' + (c.tickerSpeed || 90);
    if (els.tickerTrack.getAttribute('data-key') === msgKey) return;
    els.tickerTrack.setAttribute('data-key', msgKey);
    while (els.tickerTrack.firstChild) els.tickerTrack.removeChild(els.tickerTrack.firstChild);
    for (var i = 0; i < ticker.length; i++) {
      var s = el('span');
      s.appendChild(el('b', '', '◆'));
      s.appendChild(document.createTextNode(String(ticker[i] || '')));
      els.tickerTrack.appendChild(s);
    }
    var speed = Math.max(20, Math.min(400, Number(c.tickerSpeed) || 90));
    // Speed is px/sec in the 1920 stage; estimate width from text length so
    // the scroll duration stays stable regardless of message count.
    var textLen = ticker.join('   ').length;
    var width = Math.max(1200, textLen * 16 + ticker.length * 110);
    els.tickerTrack.style.animationDuration = (width / speed).toFixed(1) + 's';
  }

  /* ---- countdown engine (client side, server-authoritative) ---- */
  function computeRemaining(cd) {
    if (!cd) return 0;
    if (cd.status === 'running') {
      if (cd.endsAtMs > 0) return Math.max(0, cd.endsAtMs - nowServer());
      return Math.max(0, Number(cd.remainingMs) || 0);
    }
    if (cd.status === 'paused') return Math.max(0, Number(cd.remainingMs) || 0);
    if (cd.status === 'done') return 0;
    return Math.max(0, Number(cd.durationMs) || Number(cd.remainingMs) || 0);
  }
  function fmtTime(remMs) {
    var total = Math.max(0, Math.ceil(remMs / 1000));
    var h = Math.floor(total / 3600);
    var m = Math.floor((total % 3600) / 60);
    var s = total % 60;
    function p(n) { return n < 10 ? '0' + n : String(n); }
    if (total >= 3600 || h > 0) return p(h) + ':' + p(m) + ':' + p(s);
    return p(m) + ':' + p(s);
  }

  function ensureCountdownElements() {
    return {
      panel: $('cdPanel'), digits: $('cdDigits'), units: $('cdUnits'),
      label: $('cdLabel'), bar: $('cdBarFill'), ring: $('cdRingFg')
    };
  }

  function runKey(cd) {
    return [cd.status, cd.kind, cd.durationMs, cd.endsAtMs, cd.remainingMs].join(':');
  }

  function updateCountdown() {
    if (!payload) return;
    var sc = payload.state || {};
    var cd = sc.countdown || {};
    var mode = lockedMode || payload.mode || sc.mode || 'starting';
    var c = (payload.content && payload.content[mode]) || sc.content && sc.content[mode] || {};
    var dom = ensureCountdownElements();
    if (!dom.panel || !dom.digits) return;

    var status = cd.status || 'idle';
    var rem = computeRemaining(cd);
    var key = runKey(cd);

    // Pause indicator (optional, off by default).
    els.pauseInd.hidden = !(c.showPause === true && status === 'paused');

    // Per-second tick: update digits, pulse, warning colour.
    var sec = Math.ceil(rem / 1000);
    var title = (cd.label || c.liveInLabel || '').trim();
    setText(dom.label, title);
    dom.label.hidden = !title;
    if (dom.digits.textContent !== fmtTime(rem)) {
      dom.digits.textContent = fmtTime(rem);
    }
    // Style: digits >= 180px, shrink only if it would overflow the panel.
    var digitsLen = dom.digits.textContent.length;
    var fs = digitsLen >= 8 ? 180 : 210;
    dom.digits.style.fontSize = fs + 'px';
    // Units row.
    var useH = rem >= 3600000 || digitsLen >= 8;
    var unitsText = useH ? 'HOURS|MINUTES|SECONDS' : 'MINUTES|SECONDS';
    if (dom.units.getAttribute('data-u') !== unitsText) {
      dom.units.setAttribute('data-u', unitsText);
      while (dom.units.firstChild) dom.units.removeChild(dom.units.firstChild);
      var names = unitsText.split('|');
      for (var u = 0; u < names.length; u++) dom.units.appendChild(el('span', '', names[u]));
    }
    var total = Number(cd.durationMs) || Number(cd.remainingMs) || 0;
    if (status === 'running' && cd.endsAtMs > 0 && cd.durationMs > 0) total = Number(cd.durationMs) || total;
    if (status === 'paused' && cd.durationMs > 0) total = Number(cd.durationMs);
    var frac = total > 0 ? Math.max(0, Math.min(1, rem / total)) : 1;
    if (dom.bar) dom.bar.style.transform = 'scaleX(' + frac.toFixed(4) + ')';
    if (dom.ring) {
      var circ = 276.46;
      dom.ring.setAttribute('stroke-dashoffset', (circ * (1 - frac)).toFixed(2));
    }
    var isRun = status === 'running' && cd.endsAtMs > 0;
    var over = isRun && rem <= 0;
    dom.panel.classList.toggle('warning', (status === 'running' || status === 'paused') && rem > 0 && rem <= 60000);
    if (sec !== lastTickSec) {
      lastTickSec = sec;
      if (status === 'running' && rem > 0) {
        dom.panel.classList.remove('tick-pulse');
        void dom.panel.offsetWidth;
        dom.panel.classList.add('tick-pulse');
      }
    }

    // Last-10 big centered overlay (default ON; only for running countdowns).
    var wantLast10 = c.showLast10 !== false && c.showCountdown !== false && status === 'running' && rem > 0 && rem <= 10000;
    if (wantLast10) {
      if (!last10Seen[key]) {
        // Show for this run; never replay after a reload that lands post-zero.
        last10RunKey = key;
      }
      last10Seen[key] = true;
      var digit = Math.max(1, Math.min(10, Math.ceil(rem / 1000)));
      els.last10.hidden = false;
      setText(els.last10Digit, String(digit));
      els.last10.classList.toggle('warn', digit <= 3);
      var lf = Math.max(0, Math.min(1, rem / 10000));
      // Ring drains over the last 10 seconds (circumference 2π·248 ≈ 1558).
      if (els.last10Ring) els.last10Ring.setAttribute('stroke-dashoffset', (1558 * (1 - lf)).toFixed(1));
      if (els.last10Digit.getAttribute('data-d') !== String(digit)) {
        els.last10Digit.setAttribute('data-d', String(digit));
        els.last10Digit.style.animation = 'none';
        void els.last10Digit.offsetWidth;
        els.last10Digit.style.animation = '';
      }
    } else {
      els.last10.hidden = true;
      els.last10Digit.removeAttribute('data-d');
    }

    // On-zero / post-zero state.
    var zeroed = status === 'done' || (isRun && rem <= 0);
    if (zeroed) {
      var onZero = cd.onZero || {};
      var text = onZero.text || c.onZeroText || 'WE ARE LIVE';
      var holdSec = Number(onZero.holdSec);
      if (!isFinite(holdSec) || holdSec < 0) holdSec = 0;
      var after = onZero.after || c.onZeroAfter || 'hold';
      if (after !== 'fadeOut' && after !== 'none') after = 'hold';
      var zeroAt = cd.endsAtMs > 0 ? cd.endsAtMs : nowServer();
      var elapsed = Math.max(0, nowServer() - zeroAt);
      // On-zero chime: play once per countdown run (never on a reload that
      // already landed post-zero).
      var sound = onZero.sound || c.onZeroSound || '';
      if (status === 'done' && sound && !zeroSoundPlayed[key] && elapsed < 15000) {
        zeroSoundPlayed[key] = true;
        playChime();
      }
      setText(els.pzText, text);
      if (after === 'none' && elapsed >= holdSec * 1000) {
        els.postZero.hidden = true;
        stage.classList.remove('fade-out');
      } else if (after === 'fadeOut' && elapsed >= holdSec * 1000) {
        els.postZero.hidden = true;
        stage.classList.add('fade-out');
      } else {
        els.postZero.hidden = false;
        stage.classList.remove('fade-out');
      }
      els.last10.hidden = true;
    } else {
      els.postZero.hidden = true;
      stage.classList.remove('fade-out');
    }
  }

  function playChime() {
    try {
      var Ctx = window.AudioContext || window.webkitAudioContext;
      if (!Ctx) return;
      if (!audioCtx) audioCtx = new Ctx();
      if (audioCtx.state === 'suspended' && audioCtx.resume) audioCtx.resume();
      var t0 = audioCtx.currentTime;
      var notes = [523.25, 659.25, 783.99, 1046.5];
      for (var i = 0; i < notes.length; i++) {
        var osc = audioCtx.createOscillator();
        var gain = audioCtx.createGain();
        osc.type = 'triangle';
        osc.frequency.value = notes[i];
        gain.gain.setValueAtTime(0.0001, t0 + i * 0.12);
        gain.gain.exponentialRampToValueAtTime(0.12, t0 + i * 0.12 + 0.02);
        gain.gain.exponentialRampToValueAtTime(0.0001, t0 + i * 0.12 + 0.32);
        osc.connect(gain); gain.connect(audioCtx.destination);
        osc.start(t0 + i * 0.12); osc.stop(t0 + i * 0.12 + 0.36);
      }
    } catch (e) { /* audio is best-effort on stream */ }
  }

  /* ---- mode transition: 600ms two-colour wipe + content cross-fade ---- */
  function playTransition(cb) {
    els.wipeA.classList.remove('run-a'); els.wipeB.classList.remove('run-b');
    void els.wipeA.offsetWidth;
    els.wipeA.classList.add('run-a'); els.wipeB.classList.add('run-b');
    root.classList.add('content-fade');
    window.setTimeout(function () {
      cb();
      root.classList.remove('content-fade');
    }, 300);
    window.setTimeout(function () {
      root.classList.remove('content-fade');
      els.wipeA.classList.remove('run-a'); els.wipeB.classList.remove('run-b');
    }, 640);
  }

  /* ---- apply payload ---- */
  function applyPayload(p, fromSSE) {
    if (!p || !p.state) return;
    payload = p;
    clockOffset = Number(p.serverNowMs) - Date.now();
    if (!isFinite(clockOffset)) clockOffset = 0;
    var sc = p.state;
    if (p.rev !== undefined && p.rev >= 0) lastRevision = p.rev;
    applyTheme(p);
    var mode = lockedMode || p.mode || sc.mode || 'starting';
    if (!validMode(mode)) mode = 'starting';
    var c = (p.content && p.content[mode]) || (sc.content && sc.content[mode]) || {};
    // Locked routes ignore live mode changes entirely (mode is fixed), but
    // still follow content/countdown updates for that mode.
    renderBackground(sc, p);
    renderHeader(p, c);
    renderTicker(sc, c, mode);
    var modeChanged = mode !== currentMode;
    function paint() {
      renderMain(p, mode, c);
      updateCountdown();
    }
    if (modeChanged && currentMode !== '') {
      playTransition(paint);
    } else {
      paint();
    }
    currentMode = mode;
    if (!tickTimer) tickTimer = window.setInterval(updateCountdown, 100);
  }

  function refreshScreen() {
    fetch('/api/screen', { cache: 'no-store' }).then(function (r) { return r.ok ? r.json() : null; }).then(function (p) {
      if (p && p.state) applyPayload(p, false);
    }).catch(function () { /* keep the last good state on SSE drop */ });
  }
  function scheduleRefresh() {
    if (refreshTimer) return;
    refreshTimer = window.setTimeout(function () {
      refreshTimer = 0;
      refreshScreen();
    }, 250);
  }

  store.on('screen', function (p) { applyPayload(p, true); });
  store.on('update', function () {
    if (!store.state) return;
    var rev = typeof store.state.revision === 'number' ? store.state.revision : 0;
    if (rev !== lastStateRev) {
      lastStateRev = rev;
      // Draft teams/scores changed: re-resolve the screen payload (Up Next,
      // Ending result). The initial snapshot does not need an extra fetch.
      if (snapshotSeen) scheduleRefresh();
    }
  });
  store.on('snapshot', function () { snapshotSeen = true; });
  var lastStateRev = -1;
  var snapshotSeen = false;

  /* Pause background loops when the tab/OBS source is hidden. */
  document.addEventListener('visibilitychange', function () {
    stage.classList.toggle('bg-paused', !!document.hidden);
  });
  // Pause music when hidden (stream source hidden in OBS).
  document.addEventListener('visibilitychange', function () {
    if (!payload) return;
    if (document.hidden) {
      if (!els.music.paused) { try { els.music.pause(); } catch (e) { } }
    } else {
      var sc = payload.state || {};
      var mu = sc.music || {};
      if (mu.enabled) tryPlayMusic();
      updateCountdown();
    }
  });

  /* Preload + decode images and fonts before the first paint (E.7). */
  function preloadPayload(p) {
    var urls = [];
    function add(u) { u = safe(u); if (u && urls.indexOf(u) < 0) urls.push(u); }
    var b = p.branding || [];
    for (var i = 0; i < b.length; i++) add(b[i] && b[i].url);
    var sp = p.sponsors || [];
    for (var j = 0; j < sp.length; j++) add(sp[j] && sp[j].url);
    var ca = p.casters || [];
    for (var k = 0; k < ca.length; k++) add(ca[k] && ca[k].photo);
    add(p.backgroundUrl);
    var jobs = [];
    for (var u = 0; u < urls.length; u++) {
      jobs.push(new Promise(function (resolve) {
        var img = new Image();
        img.onload = function () {
          if (img.decode) img.decode().then(resolve, resolve); else resolve();
        };
        img.onerror = resolve;
        img.src = urls[u];
      }));
    }
    return Promise.all(jobs);
  }
  function waitFonts() {
    if (document.fonts && document.fonts.ready) {
      return Promise.race([document.fonts.ready, new Promise(function (resolve) { window.setTimeout(resolve, 1500); })]);
    }
    return Promise.resolve();
  }

  /* First boot: fetch state, preload art + fonts, decode, then reveal. */
  var booted = false;
  function boot() {
    fetch('/api/screen', { cache: 'no-store' }).then(function (r) { return r.ok ? r.json() : null; }).then(function (p) {
      return waitFonts().then(function () {
        return preloadPayload(p || {}).then(function () { return p; });
      });
    }).catch(function () { return null; }).then(function (p) {
      stage.classList.add('fade-instant');
      if (p && p.state) applyPayload(p, false);
      booted = true;
      // Reveal on the next frame so decoded images / fonts paint first.
      requestAnimationFrame(function () {
        requestAnimationFrame(function () {
          stage.classList.remove('fade-instant');
          store.start();
        });
      });
    });
  }
  boot();
})();

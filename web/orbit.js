'use strict';

// Orbit draws all agents in one world: robots in the middle, the places they
// work at around them. Everything it shows comes from steps, git and GitHub.
const Orbit = (() => {
  const get = id => document.getElementById(id);
  const cv = get('orbit');
  const g = cv.getContext('2d');
  const lanes = get('lanes');
  const lg = lanes.getContext('2d');
  const calm = matchMedia('(prefers-reduced-motion: reduce)');
  const N = { night: '#11152a', deep: '#0d1022', panel: '#1a1f3a', side: '#151a33', lift: '#232a4c', line: '#2a3054', edge: '#3b4272', ink: '#f7f5f3', quiet: '#a7abc6', violet: '#5b5ea6', lilac: '#a9abf0', yellow: '#f2c14e', coral: '#f3a59c', mint: '#8fd3c7' };
  const TEAM = [N.violet, N.mint, N.coral, '#7fb4ea', '#d9a0dc', '#c9cf7a'];
  const PLACES = { you: ['You', N.ink], code: ['Code', N.lilac], test: ['Tests', N.coral], git: ['GitHub', '#8286d8'], srv: ['Servers', N.mint], web: ['Web', N.yellow] };
  const CARDS = { code: [320, 215, 420, 236], git: [1280, 225, 390, 268], srv: [1280, 652, 410, 262], web: [320, 652, 350, 196], you: [800, 768, 360, 126] };
  const SLOTS = [[800, 320], [960, 545], [640, 545], [1010, 330], [590, 330], [800, 500]];
  const RANK = { git: 3, test: 3, you: 3, srv: 2, code: 1, web: 1 };
  const TAU = Math.PI * 2;
  const clamp = (v, a = 0, b = 1) => Math.max(a, Math.min(b, v));
  const mix = (a, b, k) => a + (b - a) * k;
  const ease = k => (k < 0.5 ? 4 * k ** 3 : 1 - (-2 * k + 2) ** 3 / 2);
  const out = k => 1 - (1 - k) ** 3;
  const cardOf = place => (place === 'test' ? 'code' : place);

  const actors = new Map();
  const colors = new Map();
  let repos = [];
  let events = []; // Results worth telling, by time.
  let fired = new Set();
  let loaded = false;
  let chosen = '';
  let follow = false;
  let camMode = 'film';
  let film = null; // { marks, total, pos, playing }
  let clock = 0; // Animation time in seconds.
  let tv = Date.now(); // The moment shown.
  let W = 0;
  let H = 0;
  let cam = null;
  let hand = false;
  let shot = { to: 'all', from: 0, until: 0 };
  let wishes = []; // Moments the camera should not miss.
  let flights = [];
  let bursts = [];
  let cards = {};

  const color = id => {
    if (!colors.has(id)) colors.set(id, TEAM[colors.size % TEAM.length]);
    return colors.get(id);
  };

  // ---- Data

  function update(v) {
    const here = new Set();
    for (const a of v.actors) {
      here.add(a.id);
      const old = actors.get(a.id);
      if (old) Object.assign(old, a);
      else actors.set(a.id, { ...a, color: a.parent ? N.yellow : color(a.id), steps: [], byId: new Map(), at: -1, cur: null, since: -9, slot: -1, x: 800, y: 430, show: 0, look: 0 });
    }
    // Helpers that finished leave the list, but the replay still needs them.
    for (const a of actors.values()) if (!here.has(a.id)) a.status = 'gone';
    for (const s of v.steps) {
      const a = actors.get(s.actor);
      if (!a) continue;
      s.t = Date.parse(s.time) || 0;
      s.e = Date.parse(s.end) || 0;
      if (!s.t) continue;
      const old = a.byId.get(s.id);
      if (old) { Object.assign(old, s); continue; }
      a.byId.set(s.id, s);
      a.steps.push(s);
      a.unsorted = true;
    }
    for (const a of actors.values()) {
      if (a.unsorted) {
        const cur = a.steps[a.at];
        a.steps.sort((x, y) => x.t - y.t || x.id - y.id);
        if (a.steps.length > 400) a.steps.splice(0, a.steps.length - 400).forEach(s => a.byId.delete(s.id));
        a.at = cur ? a.steps.indexOf(cur) : -1;
        a.unsorted = false;
      }
    }
    if (v.repos) repos = v.repos;
    findEvents();
    if (!loaded) {
      loaded = true;
      events.forEach(e => fired.add(e.key));
      jump(Date.now());
    }
    if (film) { const keep = film; film = makeFilm(); film.pos = Math.min(keep.pos, film.total); film.playing = keep.playing; }
    controls();
    wake();
  }

  function findEvents() {
    const list = [];
    const add = (key, t, mark, tone, title, text, extra) => t && list.push({ key, t, mark, tone, title, text, ...extra });
    for (const a of actors.values()) {
      for (const s of a.steps) {
        const key = a.id + s.id;
        if (s.act === 'spawn') add(key, s.t, '+', N.yellow, 'Helper started', s.title.replace(/^Start subagent: /, ''));
        else if (s.act === 'ask') add(key, s.t, '?', N.yellow, 'Your answer is needed', a.name, { focus: 'you' });
        else if (s.place === 'test' && s.e) {
          const bad = s.failed || s.state === 'failed';
          const sum = [s.failed && `${s.failed} failed`, s.passed && `${s.passed} passed`].filter(Boolean).join(', ');
          if (bad) add(key, s.e, '!', N.coral, 'Tests failed', sum || s.title, { focus: 'test', burst: N.coral });
          else if (s.passed) add(key, s.e, '✓', N.mint, 'Tests passed', sum, { focus: 'test', burst: N.mint });
        } else if (s.act === 'deploy' && s.e) {
          const ok = s.state === 'done';
          add(key, s.e, ok ? '✓' : '!', ok ? N.mint : N.coral, ok ? 'Server step finished' : 'Server step failed', `${s.host}: ${s.title}`, { focus: 'srv', burst: ok ? N.mint : N.coral });
        }
      }
    }
    for (const r of repos) {
      for (const c of r.commits) add(r.id + c.h + 'c', c.t, '•', N.lilac, 'Commit made', c.title, { repo: r.id });
      for (const p of r.pushes) {
        const before = r.pushes.filter(q => q.branch === p.branch && q.t < p.t).pop();
        const n = r.commits.filter(c => c.branch === p.branch && c.t <= p.t && c.t > (before ? before.t : p.t - 3600e3)).length;
        add(r.id + p.h + p.t, p.t, '↑', N.lilac, `Pushed to ${r.name}`, p.branch, { repo: r.id, push: clamp(n, 1, 4), focus: 'git' });
      }
      const seen = new Set();
      const checked = (hash, checks) => {
        if (!hash || !checks.length || seen.has(hash) || checks.some(c => c.state === 'running')) return;
        seen.add(hash);
        const bad = checks.filter(c => c.state === 'failed').length;
        const word = n => (n === 1 ? '1 check' : `${n} checks`);
        add(r.id + hash + 'k', Math.max(...checks.map(c => c.end || 0)), bad ? '!' : '✓', bad ? N.coral : N.mint,
          bad ? `${word(bad)} failed` : checks.length === 1 ? 'The check passed' : `All ${checks.length} checks passed`, r.name, { repo: r.id, focus: 'git', burst: bad ? N.coral : N.mint });
      };
      for (const p of r.github?.pulls || []) {
        add(`${r.id}#${p.n}o`, p.created, '#', N.lilac, `Pull request ${p.n} opened`, p.title, { repo: r.id, focus: 'git' });
        add(`${r.id}#${p.n}m`, p.merged, '✓', N.lilac, `Pull request ${p.n} merged`, p.title, { repo: r.id, focus: 'git', burst: N.lilac });
        checked(p.h, p.checks);
      }
      if (r.github) checked(r.github.mainHash, r.github.mainChecks);
    }
    events = list.sort((a, b) => a.t - b.t);
  }

  // Live results can arrive late, so each one is told once instead of by time.
  function tell(before) {
    for (const e of events) {
      if (film ? e.t <= before || e.t > tv : fired.has(e.key) || e.t > tv) continue;
      if (!film) {
        fired.add(e.key);
        if (tv - e.t > 180e3) continue;
      }
      const c = e.focus && CARDS[cardOf(e.focus)];
      if (e.push && !calm.matches) {
        for (let i = 0; i < e.push; i++) flights.push({ at: clock + i * 0.4, color: i % 2 ? N.mint : N.lilac });
        // The flight starts now, so the camera has to be there now.
        wishes = [{ to: 'all', at: clock, hold: 2.2 }, { to: 'git', at: clock + 3, hold: 3.5 }];
        shot.until = 0;
      } else if (e.focus) wishes.push({ to: e.focus, at: clock, hold: 3.5 });
      if (e.burst && c) bursts.push({ x: c[0], y: c[1], r: 150, at: clock, color: e.burst });
      if (e.repo) cards.repo = { id: e.repo, at: clock };
    }
  }

  // ---- Time

  function makeFilm() {
    const list = [];
    const crew = shownInFilm();
    for (const a of crew) for (const s of a.steps) { list.push(s.t); if (s.e) list.push(s.e); }
    list.sort((a, b) => a - b);
    const times = list.slice(-700);
    if (crew.some(a => !film && a.status === 'working')) times.push(Date.now());
    const ids = new Set(crew.map(a => a.repo));
    const from = times[0] || Date.now();
    for (const e of events) if (e.repo && ids.has(e.repo) && e.t > from) times.push(e.t);
    times.sort((a, b) => a - b);
    // Long pauses are cut short, quick steps get time to be seen.
    let at = 0;
    const marks = times.map((t, i) => {
      if (i) at += clamp((t - times[i - 1]) / 1000, 0, 2.5);
      return { t, at };
    });
    return { marks, total: at + 3, pos: 0, playing: false };
  }

  function shownInFilm() {
    const list = [...actors.values()];
    return follow && chosen ? list.filter(a => a.id === chosen || a.parent === chosen || a.id === actors.get(chosen)?.parent) : list;
  }

  function momentAt(pos) {
    const m = film.marks;
    if (!m.length) return Date.now();
    let lo = 0;
    let hi = m.length - 1;
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (m[mid].at <= pos) lo = mid; else hi = mid - 1; }
    const a = m[lo];
    const b = m[lo + 1];
    return b && b.at > a.at ? mix(a.t, b.t, (pos - a.at) / (b.at - a.at)) : a.t + (pos - a.at) * 1000;
  }

  const lastBefore = (a, t) => {
    let lo = -1;
    let hi = a.steps.length - 1;
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (a.steps[mid].t <= t) lo = mid; else hi = mid - 1; }
    return lo;
  };

  // jump shows a moment without playing what led to it.
  function jump(t) {
    tv = t;
    flights = [];
    bursts = [];
    wishes = [];
    cards = {};
    cam = null;
    shot = { to: 'all', from: clock, until: clock + 1 };
    for (const a of actors.values()) {
      a.at = lastBefore(a, t);
      a.cur = null;
      for (let i = a.at; i >= 0 && i > a.at - 30 && !a.cur; i--) if (a.steps[i].act !== 'say') a.cur = a.steps[i];
      a.since = clock - 9;
      for (let i = 0; i <= a.at; i++) remember(a, a.steps[i], clock - 9);
      a.show = visible(a) ? 1 : 0;
    }
  }

  function remember(a, s, at) {
    const place = cardOf(s.place);
    if (!place) return;
    const old = cards[place];
    if (!old || at > old.at || s.t >= old.s.t) cards[place] = { s, a, at };
    if (place === 'srv') {
      cards.hosts = [s.host || 'A server', ...(cards.hosts || []).filter(h => h !== (s.host || 'A server'))].slice(0, 3);
    }
    if (place === 'web') cards.pages = [s, ...(cards.pages || []).filter(x => x !== s)].slice(0, 3);
    if (place === 'code' && s.file) cards.files = [s.file, ...(cards.files || []).filter(f => f !== s.file)].slice(0, 6);
  }

  // Every step stays on screen for a moment, even if it took no time at all.
  function advance(a) {
    const goal = lastBefore(a, tv);
    if (goal < a.at) a.at = goal;
    while (a.at < goal && clock - a.since > 0.9) {
      let next = a.at + 1;
      if (goal - a.at > 3) {
        next = goal;
        for (let i = Math.max(a.at + 1, goal - 6); i < goal; i++) if ((RANK[a.steps[i].place] || 0) >= 3) { next = i; break; }
      }
      a.at = next;
      const s = a.steps[next];
      if (s.act === 'say') continue;
      a.cur = s;
      a.since = clock;
      remember(a, s, clock);
    }
  }

  const running = (a, s) => !!s && (s.e ? tv < s.e : film ? !!s.state && a.steps[a.at] === s : s.state === 'running');
  const needs = a => (film ? a.cur?.act === 'ask' && running(a, a.cur) : a.status === 'waiting');
  const works = a => (film ? a.at >= 0 : a.status === 'working');
  function placeOf(a) {
    if (needs(a)) return 'you';
    if (!a.cur || !a.cur.place) return '';
    return running(a, a.cur) || clock - a.since < 3.2 ? a.cur.place : '';
  }
  function visible(a) {
    if (film) {
      const s = a.steps[a.at];
      return !!s && shownInFilm().includes(a) && (running(a, s) || tv - Math.max(s.t, s.e) < 120e3);
    }
    if (a.status === 'gone') return false;
    return a.status === 'working' || a.status === 'waiting' || a.id === chosen || (a.status !== 'finished' && tv - a.seen < 900e3);
  }
  function doing(a) {
    if (needs(a)) return 'Needs your answer';
    if (!film && a.status === 'idle') return 'Done, your turn';
    if (!film && a.status === 'finished') return 'Finished';
    if (a.cur && (running(a, a.cur) || placeOf(a))) return a.cur.act === 'prompt' ? 'Reading your message' : a.cur.title;
    return 'Thinking';
  }

  // ---- Drawing helpers

  const rr = (x, y, w, h, r) => { g.beginPath(); g.roundRect(x, y, w, h, r); };
  const font = (size, o) => `${o.w || 500} ${size}px ${o.mono ? 'ui-monospace, Menlo, Consolas, monospace' : o.w >= 600 ? 'Jakarta, sans-serif' : 'Inter, sans-serif'}`;
  const widths = new Map();
  function width(s, f) {
    const key = f + s;
    let w = widths.get(key);
    if (w === undefined) {
      if (widths.size > 3000) widths.clear();
      g.font = f;
      widths.set(key, (w = g.measureText(s).width));
    }
    return w;
  }
  const cuts = new Map();
  function fit(s, max, f) {
    if (width(s, f) <= max) return s;
    const key = `${f}${Math.round(max)}|${s}`;
    if (!cuts.has(key)) {
      if (cuts.size > 2000) cuts.clear();
      let lo = 0;
      let hi = s.length;
      g.font = f;
      while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (g.measureText(s.slice(0, mid) + '…').width <= max) lo = mid; else hi = mid - 1; }
      cuts.set(key, s.slice(0, lo).trimEnd() + '…');
    }
    return cuts.get(key);
  }
  function txt(s, x, y, size, c, o = {}) {
    const f = font(size, o);
    if (o.max) s = fit(s, o.max, f);
    g.font = f;
    g.textAlign = o.a || 'left';
    g.textBaseline = 'middle';
    g.fillStyle = c;
    g.fillText(s, x, y);
  }
  function wrap(s, max, size, o, rows) {
    const f = font(size, o);
    const list = [''];
    for (const word of s.replace(/\s+/g, ' ').split(' ')) {
      const l = list[list.length - 1];
      if (!l || width(`${l} ${word}`, f) <= max) list[list.length - 1] = l ? `${l} ${word}` : word;
      else if (list.length < rows) list.push(word);
      else { list[list.length - 1] = `${l} …`; break; }
    }
    return list.map(l => fit(l, max, f));
  }
  function disc(x, y, r, c, a = 1) { const old = g.globalAlpha; g.globalAlpha = old * a; g.fillStyle = c; g.beginPath(); g.arc(x, y, Math.max(0, r), 0, TAU); g.fill(); g.globalAlpha = old; }
  function mark(x, y, r, bad) {
    g.strokeStyle = N.night;
    g.lineWidth = r * 0.28;
    g.lineCap = g.lineJoin = 'round';
    g.beginPath();
    if (bad) { g.moveTo(x - r * 0.35, y - r * 0.35); g.lineTo(x + r * 0.35, y + r * 0.35); g.moveTo(x + r * 0.35, y - r * 0.35); g.lineTo(x - r * 0.35, y + r * 0.35); }
    else { g.moveTo(x - r * 0.42, y + r * 0.04); g.lineTo(x - r * 0.1, y + r * 0.36); g.lineTo(x + r * 0.46, y - r * 0.32); }
    g.stroke();
  }
  function robot(x, y, r, c, o) {
    if (r < 1) return;
    if (!calm.matches && !o.asleep) y += Math.sin(clock * 3 + r) * r * 0.05;
    disc(x, y, r * 1.22, c, 0.28);
    disc(x, y, r, c);
    const dark = c === N.violet ? '#fff' : N.night;
    g.fillStyle = dark;
    rr(x - r * 0.44, y - r * 0.24, r * 0.88, r * 0.62, r * 0.2);
    g.fill();
    g.fillRect(x - r * 0.035, y - r * 0.5, r * 0.07, r * 0.28);
    disc(x, y - r * 0.54, r * 0.1, o.busy && (clock * 3) % 1 < 0.5 ? N.ink : c === N.yellow ? N.night : N.yellow);
    const shut = o.asleep || (!calm.matches && (clock + r) % 3.7 < 0.12);
    g.fillStyle = c;
    for (const s of [-1, 1]) { g.beginPath(); g.ellipse(x + s * r * 0.2 + o.look * r * 0.09, y + r * 0.06, r * 0.085, r * (shut ? 0.015 : 0.1), 0, 0, TAU); g.fill(); }
  }
  const CAT = new Path2D('M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8z');
  function glyph(p, x, y, s, c) {
    g.save();
    g.translate(x, y);
    g.scale(s / 16, s / 16);
    g.fillStyle = g.strokeStyle = c;
    g.lineWidth = 1.7;
    g.lineCap = g.lineJoin = 'round';
    if (p === 'git') { g.translate(-8, -8); g.fill(CAT); } else {
      g.beginPath();
      if (p === 'code') { g.moveTo(-3.5, -4.5); g.lineTo(-7.5, 0); g.lineTo(-3.5, 4.5); g.moveTo(3.5, -4.5); g.lineTo(7.5, 0); g.lineTo(3.5, 4.5); g.moveTo(1.2, -6); g.lineTo(-1.2, 6); }
      if (p === 'test') { g.moveTo(-3, -7); g.lineTo(3, -7); g.moveTo(-1.8, -7); g.lineTo(-1.8, -2); g.lineTo(-6, 6.5); g.lineTo(6, 6.5); g.lineTo(1.8, -2); g.lineTo(1.8, -7); g.moveTo(-3.6, 2.5); g.lineTo(3.6, 2.5); }
      if (p === 'srv') { g.roundRect(-7, -6.5, 14, 5.6, 1.5); g.roundRect(-7, 0.9, 14, 5.6, 1.5); g.moveTo(-4, -3.7); g.lineTo(-3.9, -3.7); g.moveTo(-4, 3.7); g.lineTo(-3.9, 3.7); }
      if (p === 'web') { g.arc(0, 0, 7, 0, TAU); g.moveTo(-7, 0); g.lineTo(7, 0); g.moveTo(0, -7); g.ellipse(0, 0, 3.2, 7, 0, -Math.PI / 2, Math.PI * 1.5); }
      if (p === 'you') { g.arc(0, -3, 3.4, 0, TAU); g.moveTo(-6.5, 7); g.quadraticCurveTo(0, -1.5, 6.5, 7); }
      g.stroke();
    }
    g.restore();
  }

  // ---- What is inside each card

  const busyIn = place => [...actors.values()].some(a => a.show > 0.3 && cardOf(placeOf(a)) === place);
  const typed = (list, k) => {
    let left = Math.floor(list.reduce((n, l) => n + l.length + 1, 0) * k);
    const some = [];
    for (const l of list) { if (left <= 0) break; some.push(l.slice(0, left)); left -= l.length + 1; }
    return some;
  };
  // A terminal: the command types itself, the output follows once it is known.
  function terminal(x, y, w, h, c) {
    rr(x, y, w, h, 9);
    g.fillStyle = N.deep;
    g.fill();
    if (!c) return;
    const { s, a, at } = c;
    const rows = Math.floor((h - 10) / 17);
    const k = calm.matches ? 1 : clamp((clock - at) / 0.9);
    const live = running(a, s);
    const shown = live ? [] : s.out || [];
    const room = Math.max(1, rows - Math.min(shown.length, rows - 2));
    const cmd = s.cmd || [s.title];
    const list = typed(cmd.length > room ? [...cmd.slice(0, room - 1), '…'] : cmd, k).map((l, i) => [i ? `  ${l}` : `$ ${l}`, N.ink]);
    if (k === 1) for (const l of shown.slice(-(rows - list.length) || shown.length)) if (list.length < rows) list.push([l, s.state === 'failed' ? N.coral : N.mint]);
    list.forEach(([l, col], i) => txt(l, x + 11, y + 14 + i * 17, 11.5, col, { mono: true, max: w - 20 }));
    if (live && list.length < rows && (clock * 1.6) % 1 < 0.55) { g.fillStyle = N.yellow; g.fillRect(x + 11, y + 7 + list.length * 17, 7, 13); }
  }

  function codeCard(x, y, w, h) {
    const c = cards.code;
    if (!c) { txt('No files opened yet', x + 18, y + 24, 13, N.quiet); return; }
    const { s, a, at } = c;
    if (s.place === 'test') {
      terminal(x + 12, y + 8, w - 24, h - 66, c);
      const live = running(a, s);
      const n = 42;
      const q = (w - 32) / n;
      const total = (s.passed || 0) + (s.failed || 0);
      const bad = live ? 0 : s.failed ? Math.max(1, Math.round((s.failed / total) * n)) : s.state === 'failed' && !total ? n : 0;
      for (let i = 0; i < n; i++) {
        const wave = (((clock * 30 - i) % n) + n) % n < 8;
        g.fillStyle = live ? (wave ? N.yellow : N.line) : i >= n - bad ? N.coral : total ? N.mint : N.edge;
        rr(x + 16 + i * q, y + h - 48, q - 2, 13, 1.5);
        g.fill();
      }
      const sum = live ? 'Running' : total ? [s.failed && `${s.failed} failed`, s.passed && `${s.passed} passed`].filter(Boolean).join(', ') : s.state === 'failed' ? 'Failed' : 'Finished';
      txt(sum, x + 16, y + h - 18, 14, bad ? N.coral : total && !live ? N.mint : N.ink, { w: 700 });
      return;
    }
    if (!s.file) { terminal(x + 12, y + 8, w - 24, h - 20, c); return; }
    const list = cards.files || [s.file];
    rr(x, y, 104, h, [0, 0, 0, 14]);
    g.fillStyle = N.side;
    g.fill();
    list.forEach((f, i) => {
      const on = f === s.file;
      if (on) { rr(x + 6, y + 7 + i * 25, 92, 22, 6); g.fillStyle = N.violet; g.fill(); }
      txt(f, x + 13, y + 18 + i * 25, 12, on ? '#fff' : N.quiet, { max: 80 });
    });
    const k = calm.matches ? 1 : clamp((clock - at) / 1.8);
    const rows = Math.floor((h - 12) / 18);
    const add = s.add || [];
    const del = (s.del || []).slice(0, Math.max(1, rows - Math.max(1, Math.min(add.length, Math.ceil(rows / 2)))));
    const text = [...del.map(l => [l, N.coral]), ...typed(add.slice(0, rows - del.length), k).map(l => [l, N.mint])];
    if (!text.length) for (const l of (s.out || []).slice(0, rows)) text.push([l.replace(/^\s*\d+(?:→|\s\s)/, ''), '#c9ccea']);
    if (!text.length) txt(s.act === 'read' ? 'Reading' : 'Writing', x + 118, y + 18, 13, N.quiet);
    text.forEach(([l, col], i) => {
      const ly = y + 16 + i * 18;
      if (col !== '#c9ccea') { const old = g.globalAlpha; g.globalAlpha = old * 0.14; g.fillStyle = col; g.fillRect(x + 104, ly - 9, w - 104, 18); g.globalAlpha = old; }
      txt(l, x + 116, ly, 11.5, col, { mono: true, max: w - 128 });
      if (i === text.length - 1 && add.length && k < 1) { g.fillStyle = N.yellow; g.fillRect(x + 117 + Math.min(w - 128, width(l, font(11.5, { mono: true }))), ly - 7, 2, 14); }
    });
  }

  // The state of a check at the moment shown, so the replay is right as well.
  const checkAt = c => (c.start && c.start > tv ? '' : c.end && c.end > tv ? 'running' : c.state);
  function gitRepo() {
    const c = cards.git;
    const told = cards.repo;
    const id = c && (!told || c.at >= told.at) ? c.a.repo : told ? told.id : actors.get(chosen)?.repo;
    return repos.find(r => r.id === id) || repos.filter(r => r.pushes.length).sort((a, b) => b.pushes[b.pushes.length - 1].t - a.pushes[a.pushes.length - 1].t)[0] || repos[0];
  }
  function gitCard(x, y, w, h) {
    const r = gitRepo();
    if (!r) { terminal(x + 12, y + 8, w - 24, h - 20, cards.git); return; }
    const pushes = r.pushes.filter(p => p.t <= tv);
    const push = pushes[pushes.length - 1];
    const branch = push ? push.branch : r.branch;
    const hub = r.github;
    const main = hub?.main || 'main';
    const side = !!branch && branch !== main;
    const pull = hub?.pulls.find(p => p.branch === branch && p.created <= tv);
    const merged = pull && pull.merged && pull.merged <= tv;
    const commits = r.commits.filter(c => c.t <= tv && c.branch === (branch || r.branch)).slice(side ? -5 : -10);
    const by = y + 22;
    g.strokeStyle = N.edge;
    g.lineWidth = 3;
    g.lineCap = 'round';
    g.beginPath();
    g.moveTo(x + 18, by);
    g.lineTo(x + w - 18, by);
    g.stroke();
    const dot = (cx, cy, c) => {
      const sent = push && c.t <= push.t;
      disc(cx, cy, 6, sent ? N.lilac : N.yellow);
      const age = (tv - c.t) / 1000;
      if (!calm.matches && age < 2) { g.strokeStyle = N.yellow; g.lineWidth = 2; g.globalAlpha *= 1 - age / 2; g.beginPath(); g.arc(cx, cy, 6 + age * 10, 0, TAU); g.stroke(); g.globalAlpha /= 1 - age / 2 || 1; }
    };
    if (side) {
      for (let i = 0; i < 3; i++) disc(x + 26 + i * 25, by, 5, N.quiet);
      const end = x + 112 + Math.max(1, commits.length) * 24;
      g.strokeStyle = N.lilac;
      g.lineWidth = 3;
      g.beginPath();
      g.moveTo(x + 76, by);
      g.bezierCurveTo(x + 90, by, x + 90, by + 24, x + 106, by + 24);
      g.lineTo(end, by + 24);
      if (merged) g.bezierCurveTo(end + 16, by + 24, end + 12, by, end + 30, by);
      g.stroke();
      commits.forEach((c, i) => dot(x + 120 + i * 24, by + 24, c));
      if (merged) disc(end + 32, by, 7, N.lilac);
      txt(branch, end + 14 + (merged ? 24 : 0), by + 25, 12, N.lilac, { max: Math.max(40, x + w - 18 - end - 14 - (merged ? 24 : 0)) });
    } else commits.forEach((c, i) => dot(x + 26 + i * 25, by, c));
    txt(main, x + w - 18, by - 12, 12, N.quiet, { a: 'right', max: 90 });

    let ly = y + 72;
    if (pull) {
      const state = merged ? 'Merged' : pull.state === 'closed' ? 'Closed' : 'Open';
      txt(`#${pull.n} ${pull.title}`, x + 18, ly, 14, N.ink, { w: 700, max: w - 114 });
      rr(x + w - 82, ly - 11, 64, 22, 11);
      g.fillStyle = merged ? N.violet : pull.state === 'closed' ? N.edge : N.mint;
      g.fill();
      txt(state, x + w - 50, ly, 12, state === 'Open' ? N.night : '#fff', { a: 'center', w: 600 });
    } else {
      const c = commits[commits.length - 1];
      txt(c ? c.title : 'No new commits', x + 18, ly, 14, c ? N.ink : N.quiet, { w: c ? 700 : 500, max: w - 36 });
    }
    const all = (pull && !merged ? pull.checks : !side || merged ? hub?.mainChecks : null) || [];
    const order = { failed: 0, running: 1, passed: 2, skipped: 3 };
    const checks = all.map(c => ({ ...c, now: checkAt(c) })).filter(c => c.now).sort((a, b) => order[a.now] - order[b.now]);
    const chips = cards.git && running(cards.git.a, cards.git.s) ? cards.git.s.chain || [] : [];
    const rows = chips.length > 1 ? 3 : 4;
    ly += 34;
    checks.slice(0, checks.length > rows ? rows - 1 : rows).forEach((c, i) => {
      const cy = ly + i * 27;
      const cx = x + 28;
      const live = c.now === 'running';
      const tone = c.now === 'failed' ? N.coral : c.now === 'skipped' ? N.edge : N.mint;
      if (live) {
        g.lineWidth = 3;
        g.strokeStyle = N.line;
        g.beginPath(); g.arc(cx, cy, 8, 0, TAU); g.stroke();
        g.strokeStyle = N.yellow;
        g.beginPath(); g.arc(cx, cy, 8, clock * 5, clock * 5 + 1.8); g.stroke();
      } else { disc(cx, cy, 9, tone); mark(cx, cy, 9, c.now === 'failed'); }
      txt(c.name, x + 46, cy, 13, N.ink, { max: 150 });
      const bx = x + 206;
      const bw = w - 224;
      rr(bx, cy - 3, bw, 6, 3);
      g.fillStyle = live ? N.line : tone;
      g.fill();
      if (live) { rr(bx + ((clock * 0.7 + i * 0.3) % 1) * (bw - 40), cy - 3, 40, 6, 3); g.fillStyle = N.yellow; g.fill(); }
    });
    if (checks.length > rows) txt(`and ${checks.length - rows + 1} more`, x + 46, ly + (rows - 1) * 27, 13, N.quiet);
    if (!checks.length) {
      const why = !hub ? 'Checks are not available for this repository' : hub.error || (push && tv - push.t < 90e3 ? 'Waiting for GitHub to start the checks' : 'No checks to show');
      txt(why, x + 18, ly, 13, N.quiet, { max: w - 36 });
    }
    // What the running command will do. Which part is done isn't known.
    if (chips.length > 1) {
      let cx = x + 18;
      for (const c of chips) {
        const cw = width(c, font(12, { w: 600 })) + 18;
        if (cx + cw > x + w - 12) break;
        rr(cx, y + h - 34, cw, 22, 11);
        g.fillStyle = N.lift;
        g.fill();
        txt(c, cx + 9, y + h - 23, 12, N.lilac, { w: 600 });
        cx += cw + 6;
      }
    }
  }

  function srvCard(x, y, w, h) {
    const hosts = cards.hosts || [];
    if (!hosts.length) { txt('No server used yet', x + 18, y + 24, 13, N.quiet); return; }
    const hw = (w - 32 - (hosts.length - 1) * 14) / Math.max(2, hosts.length);
    // Keep each server in its place while the work moves between them.
    [...hosts].sort().forEach((host, i) => {
      const sx = x + 16 + i * (hw + 14);
      const user = [...actors.values()].find(a => a.show > 0.3 && placeOf(a) === 'srv' && (a.cur.host || 'A server') === host);
      const reboot = user && user.cur.act === 'deploy' && running(user, user.cur);
      txt(host, sx, y + 12, 13, user ? N.ink : N.quiet, { w: 700, max: hw });
      for (let k = 0; k < 4; k++) {
        const on = reboot ? (clock * 1.4) % 1.6 > k * 0.3 : !!user;
        rr(sx, y + 26 + k * 18, hw, 14, 4);
        g.fillStyle = on ? '#2b335c' : '#20264a';
        g.fill();
        for (let j = 0; j < 4; j++) {
          const lit = on && !calm.matches && Math.sin(clock * 11 + k * 2.1 + j * 1.7 + i * 9) > 0.1;
          disc(sx + 9 + j * 8, y + 33 + k * 18, 2.1, lit ? (reboot ? N.yellow : N.mint) : N.edge);
        }
      }
    });
    terminal(x + 12, y + 104, w - 24, h - 116, cards.srv);
  }

  function webCard(x, y, w, h) {
    const list = cards.pages || [];
    if (!list.length) { txt('Nothing looked up yet', x + 18, y + 24, 13, N.quiet); return; }
    const name = s => s.query || s.title;
    rr(x + 14, y + 6, w - 28, 25, 12);
    g.fillStyle = N.deep;
    g.fill();
    txt(name(list[0]).replace(/^https?:\/\//, ''), x + 28, y + 19, 12, N.ink, { max: w - 56 });
    const c = cards.web;
    const live = c && running(c.a, c.s);
    list.forEach((s, i) => {
      const ly = y + 54 + i * 33;
      if (!i && busyIn('web')) { const old = g.globalAlpha; g.globalAlpha = old * 0.15; rr(x + 10, ly - 14, w - 20, 31, 8); g.fillStyle = N.yellow; g.fill(); g.globalAlpha = old; }
      txt(s.title, x + 20, ly - 2, 13, i ? N.quiet : N.ink, { w: 600, max: w - 40 });
      rr(x + 20, ly + 10, w - 40, 3, 1.5);
      g.fillStyle = N.line;
      g.fill();
      if (!i && live) { rr(x + 20 + ((clock * 0.8) % 1) * (w - 100), ly + 10, 60, 3, 1.5); g.fillStyle = N.yellow; g.fill(); }
    });
  }

  function youCard(x, y, w) {
    const who = [...actors.values()].find(a => a.show > 0.3 && needs(a));
    const asked = who?.cur?.act === 'ask' ? who.cur.query || 'The agent asked you something' : who ? 'It needs your OK or an answer' : '';
    const c = cards.you;
    const said = asked || (c && c.s.act === 'prompt' ? c.s.title : '');
    if (!said) { txt('No message yet', x + 18, y + 24, 13, N.quiet); return; }
    const rows = wrap(said, w - 56, 13.5, { w: 600 }, 2);
    rr(x + 14, y + 2, w - 28, rows.length * 19 + 15, 14);
    g.fillStyle = asked ? N.yellow : N.lift;
    g.fill();
    rows.forEach((l, i) => txt(l, x + 28, y + 19 + i * 19, 13.5, asked ? N.night : N.ink, { w: 600 }));
    if (asked) txt('Answer in your terminal', x + 28, y + 74, 12.5, N.quiet);
  }

  const INSIDE = { code: codeCard, git: gitCard, srv: srvCard, web: webCard, you: youCard };
  const lit = { code: 0, git: 0, srv: 0, web: 0, you: 0 };
  function drawCard(p) {
    const [cx, cy, w, h] = CARDS[p];
    const x = cx - w / 2;
    const y = cy - h / 2;
    const tests = p === 'code' && cards.code?.s.place === 'test';
    const sign = tests ? 'test' : p;
    const [name, tone] = PLACES[sign];
    g.save();
    g.globalAlpha = mix(0.6, 1, lit[p]);
    rr(x, y, w, h, 16);
    g.fillStyle = N.panel;
    g.fill();
    g.strokeStyle = lit[p] > 0.1 ? tone : N.line;
    g.lineWidth = 1.5 + lit[p];
    g.stroke();
    glyph(sign, x + 23, y + 20, 15, tone);
    txt(name, x + 42, y + 20.5, 14, N.ink, { w: 700 });
    const right = p === 'git' ? gitRepo()?.name : cards[p] && p !== 'you' ? cards[p].a.name : '';
    if (right) txt(right, x + w - 18, y + 20.5, 12.5, p === 'git' ? N.quiet : cards[p].a.color === N.violet ? N.lilac : cards[p].a.color, { a: 'right', max: w - 140 });
    rr(x, y + 38, w, h - 38, [0, 0, 16, 16]);
    g.clip();
    INSIDE[p](x, y + 38, w, h - 38);
    g.restore();
  }

  // ---- Robots

  function seat() {
    const want = [...actors.values()].filter(visible).sort((a, b) =>
      (b.id === chosen) - (a.id === chosen) || needs(b) - needs(a) || works(b) - works(a) || b.seen - a.seen).slice(0, SLOTS.length);
    for (const a of actors.values()) if (a.slot >= 0 && a.show < 0.05 && !want.includes(a)) a.slot = -1;
    const taken = new Set([...actors.values()].map(a => a.slot));
    for (const a of want) {
      if (a.slot >= 0) continue;
      const free = SLOTS.findIndex((_, i) => !taken.has(i));
      if (free < 0) break;
      a.slot = free;
      taken.add(free);
      [a.x, a.y] = SLOTS[free];
    }
    return want;
  }
  function move(dt) {
    const want = seat();
    const k = calm.matches ? 1 : Math.min(1, dt * 4.5);
    for (const a of actors.values()) {
      const on = a.slot >= 0 && want.includes(a);
      a.show += ((on ? 1 : 0) - a.show) * k;
      if (a.slot < 0) continue;
      const home = SLOTS[a.slot];
      const c = CARDS[cardOf(placeOf(a))];
      const gx = c ? mix(home[0], c[0], 0.07) : home[0];
      const gy = c ? mix(home[1], c[1], 0.07) : home[1];
      a.x += (gx - a.x) * k;
      a.y += (gy - a.y) * k;
      a.look += ((c ? Math.sign(c[0] - home[0]) : 0) - a.look) * k;
    }
    for (const p in lit) lit[p] += ((busyIn(p) ? 1 : 0) - lit[p]) * k;
  }
  const size = a => (a.parent ? 24 : a.id === chosen ? 44 : 36) * a.show;

  function wire(a) {
    const c = CARDS[cardOf(placeOf(a))];
    if (!c || a.show < 0.3) return;
    const grow = calm.matches ? 1 : ease(clamp((clock - a.since) / 0.7));
    const mx = (a.x + c[0]) / 2 + (a.y - c[1]) * 0.16;
    const my = (a.y + c[1]) / 2 + (c[0] - a.x) * 0.1;
    const at = f => [(1 - f) ** 2 * a.x + 2 * (1 - f) * f * mx + f * f * c[0], (1 - f) ** 2 * a.y + 2 * (1 - f) * f * my + f * f * c[1]];
    g.strokeStyle = a.color;
    g.lineWidth = 3;
    g.globalAlpha = 0.75 * a.show * grow;
    g.beginPath();
    g.moveTo(a.x, a.y);
    g.quadraticCurveTo(mx, my, c[0], c[1]);
    g.stroke();
    if (!calm.matches && !needs(a)) {
      // Reading comes towards the robot, writing goes out.
      const back = ['read', 'web', 'search', 'prompt', 'http'].includes(a.cur?.act);
      for (let i = 0; i < 4; i++) {
        const f = (clock * 0.5 + i / 4) % 1;
        const [x, y] = at(back ? 1 - f : f);
        disc(x, y, 6, N.night);
        disc(x, y, 4.5, i % 2 ? N.yellow : N.ink);
      }
    }
    g.globalAlpha = 1;
  }
  function drawActor(a) {
    if (a.show < 0.03 || a.slot < 0) return;
    const r = size(a);
    const asleep = !needs(a) && !works(a);
    g.globalAlpha = a.show * (asleep ? 0.6 : 1);
    robot(a.x, a.y, r, a.color, { busy: running(a, a.cur), asleep, look: a.look });
    if (a.show > 0.6) {
      const name = fit(a.name, 165, font(14, { w: 700 }));
      const text = fit(doing(a), 165, font(13, {}));
      const w = Math.max(width(name, font(14, { w: 700 })), width(text, font(13, {}))) + 22;
      const y = a.y + r * 1.22 + 10;
      rr(a.x - w / 2, y, w, 42, 11);
      g.fillStyle = '#11152ae6';
      g.fill();
      txt(name, a.x, y + 13, 14, a.color === N.violet ? N.lilac : a.color, { a: 'center', w: 700 });
      txt(text, a.x, y + 30, 13, N.ink, { a: 'center' });
    }
    if (needs(a)) {
      const x = a.x + r * 0.9;
      const y = a.y - r * 0.9;
      const p = (clock * 0.8) % 1;
      if (!calm.matches) { g.globalAlpha = 1 - p; g.strokeStyle = N.yellow; g.lineWidth = 2; g.beginPath(); g.arc(x, y, 14 + p * 20, 0, TAU); g.stroke(); g.globalAlpha = 1; }
      disc(x, y, 15, N.yellow);
      txt('?', x, y + 1, 19, N.night, { a: 'center', w: 800 });
    }
    g.globalAlpha = 1;
  }

  // ---- Camera

  function direct() {
    wishes = wishes.filter(w => clock - w.at < 4);
    const empty = !shot.wish && shot.to !== 'all' && !busyIn(cardOf(shot.to));
    if (clock < shot.until && !empty) return;
    const next = wishes.shift();
    if (next) { shot = { to: next.to, from: clock, until: clock + next.hold, wish: true }; return; }
    const busy = [...actors.values()].filter(a => a.show > 0.5 && placeOf(a));
    const need = busy.find(needs);
    const lead = busy.find(a => a.id === chosen) || need || busy.sort((a, b) => b.since - a.since)[0];
    if (!lead || (shot.to !== 'all' && busy.length > 1) || clock - shot.from > 10) {
      if (shot.to !== 'all' || !lead) { shot = { to: 'all', from: clock, until: clock + 3.5 }; return; }
    }
    const to = placeOf(lead);
    if (to !== shot.to) shot = { to, from: clock, until: clock + 4.5 };
  }
  function aim() {
    const phone = W < 700;
    const wide = Math.min(W / 1590, H / 850);
    const all = [800, 460, wide];
    if (follow && chosen && actors.has(chosen) && camMode === 'film') {
      const a = actors.get(chosen);
      const c = CARDS[cardOf(placeOf(a))];
      if (!c) return [a.slot < 0 ? 800 : a.x, a.slot < 0 ? 440 : a.y + 20, Math.max(wide, 0.6) * 1.25];
      return frameFor(a, c, wide, phone);
    }
    if (camMode === 'all') return all;
    direct();
    const c = CARDS[cardOf(shot.to)];
    if (!c) return all;
    const at = [...actors.values()].find(a => a.show > 0.5 && cardOf(placeOf(a)) === cardOf(shot.to));
    return at ? frameFor(at, c, wide, phone) : [c[0], c[1], clamp(Math.min(W / (c[2] + 120), H / (c[3] + 120)), wide, wide * 1.7)];
  }
  // Shows a card together with the robot that works there.
  function frameFor(a, c, wide, phone) {
    if (phone) return [c[0], c[1], W / (c[2] + 24)];
    const x0 = Math.min(a.x - 125, c[0] - c[2] / 2) - 24;
    const x1 = Math.max(a.x + 125, c[0] + c[2] / 2) + 24;
    const y0 = Math.min(a.y - 60, c[1] - c[3] / 2) - 24;
    const y1 = Math.max(a.y + 115, c[1] + c[3] / 2) + 24;
    return [(x0 + x1) / 2, (y0 + y1) / 2, clamp(Math.min(W / (x1 - x0), H / (y1 - y0)), wide, 1.7)];
  }

  // ---- Frame

  function draw(dt) {
    const scale = Math.min(2, devicePixelRatio || 1);
    W = cv.clientWidth;
    H = cv.clientHeight;
    const w = Math.round(W * scale);
    const h = Math.round(H * scale);
    if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h; }
    if (!hand || !cam) {
      const to = aim();
      cam = !cam || calm.matches ? to : cam.map((c, i) => mix(c, to[i], Math.min(1, dt * 2.6)));
    }
    g.setTransform(scale, 0, 0, scale, 0, 0);
    g.globalAlpha = 1;
    g.fillStyle = N.night;
    g.fillRect(0, 0, W, H);
    g.translate(W / 2, H / 2);
    g.scale(cam[2], cam[2]);
    g.translate(-cam[0], -cam[1]);
    g.lineWidth = 1.5;
    g.lineCap = 'round';
    g.strokeStyle = N.edge;
    for (let i = 1; i < 4; i++) {
      g.save();
      g.translate(800, 440);
      if (!calm.matches) g.rotate(clock * 0.025 * (i % 2 ? 1 : -1));
      g.setLineDash([2, 13]);
      g.beginPath();
      g.arc(0, 0, 130 * i + 40, 0, TAU);
      g.stroke();
      g.restore();
    }
    const list = [...actors.values()].sort((a, b) => (a.id === chosen) - (b.id === chosen));
    list.forEach(wire);
    for (const p in CARDS) drawCard(p);
    flights = flights.filter(f => clock - f.at < 1.7);
    for (const f of flights) {
      const k = (clock - f.at) / 1.6;
      if (k < 0 || k > 1) continue;
      const at = q => [mix(530, 1090, q), 215 - Math.sin(q * Math.PI) * 120];
      for (let j = 7; j; j--) { const [x, y] = at(ease(clamp(k - j * 0.025))); disc(x, y, 10 - j, f.color, 0.5 - j * 0.06); }
      const [x, y] = at(ease(k));
      rr(x - 20, y - 14, 40, 28, 6);
      g.fillStyle = f.color;
      g.fill();
      g.fillStyle = N.night;
      g.fillRect(x - 10, y - 4, 20, 2.5);
      g.fillRect(x - 10, y + 3, 13, 2.5);
    }
    bursts = bursts.filter(b => clock - b.at < 1);
    for (const b of calm.matches ? [] : bursts) {
      const k = clock - b.at;
      g.globalAlpha = 1 - k;
      g.strokeStyle = b.color;
      g.lineWidth = 8;
      g.beginPath();
      g.arc(b.x, b.y, b.r * out(k), 0, TAU);
      g.stroke();
      for (let i = 0; i < 9; i++) { const q = (i / 9) * TAU + 0.3; const d = b.r * (0.5 + 0.8 * out(k)); disc(b.x + Math.cos(q) * d, b.y + Math.sin(q) * d, 8, b.color); }
      g.globalAlpha = 1;
    }
    list.forEach(drawActor);
    if (loaded && !list.some(a => a.show > 0.05)) {
      robot(800, 420, 46, N.violet, { asleep: true, look: 0 });
      txt(film ? 'Nobody was working at this moment' : 'No agent is working right now', 800, 508, 16, N.ink, { a: 'center', w: 700 });
      if (!film) txt('Start Claude Code in a terminal and it shows up here.', 800, 532, 13.5, N.quiet, { a: 'center' });
    }
  }

  // ---- Words around the scene

  const put = (e, s) => { if (e.textContent !== s) e.textContent = s; };
  let newsKey = '';
  let wordsAt = 0;
  function words() {
    if (clock - wordsAt < 0.25 && clock > wordsAt) return;
    wordsAt = clock;
    const pool = [...actors.values()].filter(a => a.show > 0.5);
    const lead = pool.find(a => a.id === chosen) || pool.filter(works).sort((a, b) => (b.steps[b.at]?.t || 0) - (a.steps[a.at]?.t || 0))[0];
    let line = null;
    for (let i = lead ? lead.at : -1; i >= 0 && !line; i--) if (lead.steps[i].act === 'say' || lead.steps[i].act === 'prompt') line = lead.steps[i];
    const text = !loaded ? 'Looking for your agents' : !line ? '' : (line.act === 'prompt' ? 'You: ' : '') + line.title.replace(/[*`#]/g, '').replace(/\s+/g, ' ');
    put(get('sub'), text);

    const news = events.filter(e => e.t <= tv && tv - e.t < 3600e3).slice(-3);
    const key = news.map(e => e.key).join();
    if (key !== newsKey) {
      const old = newsKey.split(',');
      newsKey = key;
      get('news').replaceChildren(...news.map(e => {
        const d = document.createElement('div');
        const [i, b, s] = ['i', 'b', 'span'].map(t => document.createElement(t));
        i.textContent = e.mark;
        i.style.setProperty('--c', e.tone);
        b.textContent = e.title;
        s.textContent = e.text;
        d.append(i, b, s);
        if (!old.includes(e.key) && !calm.matches) d.animate([{ transform: 'translateX(60px)', opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 350, easing: 'cubic-bezier(0,0,.2,1)' });
        return d;
      }));
    }
    for (const b of document.querySelectorAll('[data-actor]')) {
      const a = actors.get(b.dataset.actor);
      if (a && a.status !== 'gone' && (film || a.status !== 'finished')) put(b.querySelector('.doing'), film && !visible(a) ? 'Not active at this moment' : doing(a));
    }
    put(get('clock'), film ? new Date(tv).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '');
    drawLanes();
  }

  let strip = null; // The film as laid out for the lanes while live.
  let stripAt = -99;
  function drawLanes() {
    if (!film && (clock - stripAt > 2 || !strip)) { strip = makeFilm(); stripAt = clock; }
    const f = film || strip;
    const scale = Math.min(2, devicePixelRatio || 1);
    const w = lanes.clientWidth;
    const h = lanes.clientHeight;
    if (!w || !f) return;
    if (lanes.width !== Math.round(w * scale) || lanes.height !== Math.round(h * scale)) { lanes.width = Math.round(w * scale); lanes.height = Math.round(h * scale); }
    lg.setTransform(scale, 0, 0, scale, 0, 0);
    lg.clearRect(0, 0, w, h);
    const m = f.marks;
    if (!m.length) return;
    const x = t => {
      let lo = 0;
      let hi = m.length - 1;
      while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (m[mid].t <= t) lo = mid; else hi = mid - 1; }
      const n = m[lo + 1];
      const at = n && n.t > m[lo].t ? mix(m[lo].at, n.at, clamp((t - m[lo].t) / (n.t - m[lo].t))) : m[lo].at;
      return (at / f.total) * w;
    };
    const crew = shownInFilm().filter(a => a.steps.length && a.steps[a.steps.length - 1].t >= m[0].t)
      .sort((a, b) => (b.id === chosen) - (a.id === chosen) || b.steps[b.steps.length - 1].t - a.steps[a.steps.length - 1].t).slice(0, 3);
    crew.forEach((a, row) => {
      a.steps.forEach((s, i) => {
        if (s.t < m[0].t || !s.place) return;
        const x0 = x(s.t);
        const end = s.e || a.steps[i + 1]?.t || Date.now();
        lg.fillStyle = PLACES[s.place][1];
        lg.beginPath();
        lg.roundRect(x0, row * 15 + 2, Math.max(2, x(end) - x0 - 1), 12, 3);
        lg.fill();
      });
    });
    const head = film ? (film.pos / film.total) * w : w - 2;
    lg.fillStyle = N.ink;
    lg.fillRect(clamp(head, 0, w - 2), 0, 2, h);
    lanes.setAttribute('aria-valuenow', film ? Math.round((film.pos / film.total) * 100) : 100);
  }

  function controls() {
    get('golive').hidden = get('speedbox').hidden = !film;
    put(get('play'), !film ? 'Replay' : film.playing ? 'Pause' : film.pos >= film.total ? 'Play again' : 'Play');
    for (const b of document.querySelectorAll('[data-cam]')) b.setAttribute('aria-pressed', !hand && b.dataset.cam === camMode);
  }

  // ---- Loop

  let last = 0;
  let frame = 0;
  let timer = 0;
  function tick(now) {
    frame = 0;
    if (document.hidden || !cv.offsetParent) return;
    const dt = Math.min(0.1, (now - last) / 1000);
    if (dt < 0.03) { wake(); return; } // At most 30 frames a second.
    last = now;
    clock += dt;
    const before = tv;
    if (film) {
      if (film.playing) {
        film.pos = Math.min(film.total, film.pos + dt * Number(get('speed').value));
        if (film.pos >= film.total) { film.playing = false; controls(); }
      }
      tv = momentAt(film.pos);
    } else tv = Date.now();
    for (const a of actors.values()) advance(a);
    tell(before);
    move(dt);
    draw(dt);
    words();
    // Slow down when nothing happens, to spare the battery.
    const quiet = film ? !film.playing && clock - pokedAt > 3 : clock - pokedAt > 3 && ![...actors.values()].some(a => a.show > 0.05 && (works(a) || needs(a) || a.show < 0.95));
    if (quiet) { if (!timer) timer = setTimeout(() => { timer = 0; wake(); }, 250); } else wake();
  }
  let pokedAt = 0;
  function wake() { if (!frame) frame = requestAnimationFrame(tick); }
  function poke() { pokedAt = clock; wake(); }

  // ---- Controls

  function seek(pos) {
    if (!film) film = makeFilm();
    film.pos = clamp(pos, 0, film.total);
    jump(momentAt(film.pos));
    controls();
    poke();
  }
  function live() {
    film = null;
    events.forEach(e => { if (e.t <= Date.now()) fired.add(e.key); });
    jump(Date.now());
    controls();
    poke();
  }
  get('play').onclick = () => {
    if (!film || film.pos >= film.total) { seek(0); film.playing = true; } else film.playing = !film.playing;
    controls();
    poke();
  };
  get('golive').onclick = live;
  const toFilm = e => { const b = lanes.getBoundingClientRect(); seek(((e.clientX - b.left) / b.width) * (film || makeFilm()).total); };
  lanes.onpointerdown = e => { lanes.setPointerCapture(e.pointerId); if (film) film.playing = false; toFilm(e); };
  lanes.onpointermove = e => { if (e.buttons) toFilm(e); };
  lanes.onkeydown = e => {
    const by = { ArrowLeft: -3, ArrowRight: 3 }[e.key];
    if (!by) return;
    e.preventDefault();
    const f = film || makeFilm();
    seek((film ? film.pos : f.total) + by);
  };
  for (const b of document.querySelectorAll('[data-cam]')) b.onclick = () => { camMode = b.dataset.cam; hand = false; controls(); poke(); };
  get('full').onclick = () => { if (document.fullscreenElement) document.exitFullscreen(); else document.documentElement.requestFullscreen(); };
  document.addEventListener('fullscreenchange', () => put(get('full'), document.fullscreenElement ? 'Leave full screen' : 'Full screen'));
  document.addEventListener('visibilitychange', () => { if (!document.hidden && !film && loaded) { jump(Date.now()); } poke(); });
  new ResizeObserver(poke).observe(cv);
  document.fonts?.ready.then(() => { widths.clear(); cuts.clear(); poke(); });

  const fingers = new Map();
  function zoom(x, y, by) {
    if (!cam) return;
    const z = clamp(cam[2] * by, 0.2, 4);
    cam = [cam[0] + (x - W / 2) * (1 / cam[2] - 1 / z), cam[1] + (y - H / 2) * (1 / cam[2] - 1 / z), z];
    hand = true;
    controls();
    poke();
  }
  cv.addEventListener('wheel', e => { e.preventDefault(); zoom(e.offsetX, e.offsetY, Math.exp(-e.deltaY * 0.0014)); }, { passive: false });
  cv.onpointerdown = e => { cv.setPointerCapture(e.pointerId); fingers.set(e.pointerId, [e.offsetX, e.offsetY]); };
  cv.onpointerup = cv.onpointercancel = e => fingers.delete(e.pointerId);
  cv.onpointermove = e => {
    const old = fingers.get(e.pointerId);
    if (!old || !cam) return;
    const now = [e.offsetX, e.offsetY];
    const other = [...fingers].find(([id]) => id !== e.pointerId)?.[1];
    if (other) zoom((now[0] + other[0]) / 2, (now[1] + other[1]) / 2, Math.hypot(now[0] - other[0], now[1] - other[1]) / (Math.hypot(old[0] - other[0], old[1] - other[1]) || 1));
    else if (hand || Math.hypot(now[0] - old[0], now[1] - old[1]) > 3) {
      cam = [cam[0] - (now[0] - old[0]) / cam[2], cam[1] - (now[1] - old[1]) / cam[2], cam[2]];
      hand = true;
      controls();
      poke();
    } else return;
    fingers.set(e.pointerId, now);
  };

  controls();
  return {
    update, color,
    choose(id, on) { chosen = id; follow = on; strip = null; if (film) seek(0); poke(); },
    wake: poke,
  };
})();

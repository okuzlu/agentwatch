'use strict';

const $ = id => document.getElementById(id);
// All text goes in through textContent, never as HTML.
const el = (tag, cls, text) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
};

let sessions = [];
let picked = { session: '', agent: '', repo: '', mode: 'session' };
let source;
let olderOpen = false;
let files = new Map();
const items = new Map();

function ago(ms) {
  if (!ms) return '';
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 5) return 'just now';
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} d ago`;
}

// The world is one stream for all agents. The steps and code of the picked
// session come from a second one, and only while they are on screen.
let world;
let worldOf = null;

function watch() {
  const s = sessions.find(x => x.id === picked.session);
  const extra = s && s.status === 'finished' ? s.id : '';
  if (worldOf === extra) return;
  worldOf = extra;
  if (world) world.close();
  const mine = new EventSource('/api/world?' + new URLSearchParams({ session: extra }));
  world = mine;
  const on = (name, fn) => mine.addEventListener(name, e => { if (world === mine) fn(JSON.parse(e.data)); });
  mine.onopen = () => { if (world === mine) { $('link').classList.remove('lost'); lost = false; showLink(); } };
  mine.onerror = () => {
    if (world !== mine) return;
    lost = true;
    $('link').textContent = 'Connection lost. If agentwatch was restarted, open its new link.';
    $('link').classList.add('lost');
  };
  on('sessions', showSessions);
  on('world', Orbit.update);
}
let lost = false;

function connect() {
  if (source) source.close();
  source = null;
  items.clear();
  files = new Map();
  view = null;
  $('feed').replaceChildren();
  $('files').replaceChildren(el('p', 'empty', picked.session ? 'Reading changes' : 'Pick an agent to see its code.'));
  $('summary').textContent = '';
  if (!picked.session || document.body.dataset.view === 'orbit') return;
  const mine = new EventSource('/api/events?' + new URLSearchParams(picked));
  source = mine;
  const on = (name, fn) => mine.addEventListener(name, e => { if (source === mine) fn(JSON.parse(e.data)); });
  // After a lost connection everything is sent again, with new numbers.
  mine.onopen = () => { if (source === mine) { items.clear(); $('feed').replaceChildren(); } };
  on('feed', showFeed);
  on('diff', showDiff);
}

function pick(change) {
  picked = { ...picked, ...change };
  connect();
  showSessions(sessions);
  watch();
}

// ---- Agents

const SVG = 'http://www.w3.org/2000/svg';
function face(color) {
  const s = document.createElementNS(SVG, 'svg');
  s.setAttribute('viewBox', '0 0 44 44');
  s.setAttribute('aria-hidden', 'true');
  const dark = color === '#5b5ea6' ? '#fff' : '#11152a';
  const add = (tag, a) => { const e = document.createElementNS(SVG, tag); for (const k in a) e.setAttribute(k, a[k]); s.append(e); };
  add('circle', { cx: 22, cy: 22, r: 21, fill: color });
  add('rect', { x: 12, y: 17, width: 20, height: 14, rx: 5, fill: dark });
  add('rect', { x: 21, y: 11, width: 2, height: 7, fill: dark });
  add('circle', { cx: 22, cy: 10, r: 2.6, fill: color === '#f2c14e' ? '#11152a' : '#f2c14e' });
  add('circle', { cx: 18, cy: 24, r: 2.2, fill: color });
  add('circle', { cx: 26, cy: 24, r: 2.2, fill: color });
  return s;
}

function card(id, name, status, text, color, on, act) {
  const b = el('button', `agent ${status}`);
  b.type = 'button';
  b.append(face(color), el('b', '', name), el('span', 'doing', text));
  b.title = name;
  b.setAttribute('aria-pressed', on);
  b.dataset.actor = id;
  b.style.setProperty('--c', color);
  b.onclick = act;
  return b;
}

let following = false;
function toggle(session, agent) {
  const same = picked.session === session && picked.agent === agent;
  // In the orbit a second click lets go again.
  following = document.body.dataset.view === 'orbit' && same ? !following : true;
  Orbit.choose(following ? (agent ? `${session}/${agent}` : session) : '', following);
  if (same) showSessions(sessions);
  else pick({ session, agent, repo: picked.session === session ? picked.repo : '' });
}

function showLink() {
  if (lost) return;
  const n = sessions.filter(s => s.status === 'working').length;
  const w = sessions.filter(s => s.status === 'waiting').length;
  $('link').textContent = `${n} working${w ? `, ${w} ${w === 1 ? 'needs' : 'need'} you` : ''}`;
  document.title = w ? `(${w}) agentwatch` : 'agentwatch';
}

function showSessions(list) {
  sessions = list;
  if (!picked.session && list.length) {
    const first = list.find(s => s.status === 'working' && s.repos.length) || list.find(s => s.status !== 'finished') || list[0];
    picked = { ...picked, session: first.id };
    connect();
    if (first.status === 'finished') watch();
  }
  const focus = document.activeElement?.dataset?.actor;
  const words = new Map([...document.querySelectorAll('[data-actor]')].map(b => [b.dataset.actor, b.querySelector('.doing').textContent]));
  const now = document.createDocumentFragment();
  const older = el('details', 'older');
  older.open = olderOpen;
  older.ontoggle = () => { olderOpen = older.open; };
  const done = list.filter(s => s.status === 'finished');
  older.append(el('summary', '', `Finished today (${done.length})`));
  const order = { waiting: 0, working: 1, unknown: 2, idle: 3, finished: 4 };
  const orbit = document.body.dataset.view === 'orbit';
  for (const s of [...list].sort((a, b) => order[a.status] - order[b.status])) {
    const box = s.status === 'finished' ? older : now;
    const mine = picked.session === s.id && (!orbit || following);
    const text = s.status === 'finished' ? `Closed ${ago(s.updated)}` : s.status === 'working' ? words.get(s.id) || s.detail : s.detail;
    box.append(card(s.id, s.name, s.status, text, Orbit.color(s.id), mine && !picked.agent, () => toggle(s.id, '')));
    for (const a of s.agents) {
      const id = `${s.id}/${a.id}`;
      if (a.status !== 'working' && (orbit || picked.session !== s.id)) continue;
      box.append(card(id, a.name, `${a.status} sub`, a.status === 'working' ? words.get(id) || 'Working' : 'Finished', '#f2c14e', mine && picked.agent === a.id, () => toggle(s.id, a.id)));
    }
  }
  if (done.length) now.append(older);
  if (!list.length) now.append(el('p', 'empty', 'No sessions in this time window. Start Claude Code in a terminal and it shows up here.'));
  $('sessions').replaceChildren(now);
  if (focus) document.querySelector(`[data-actor="${CSS.escape(focus)}"]`)?.focus();

  const s = list.find(x => x.id === picked.session);
  const a = s?.agents.find(x => x.id === picked.agent);
  $('who').textContent = a ? a.name : s ? s.name : 'This session is gone';
  $('state').textContent = a ? `Helper of ${s.name}` : s ? `${s.detail}, in ${s.folder}` : 'Pick another one from the list.';
  showLink();
  showRepos(s);
}

function showRepos(s) {
  const select = $('repo');
  const want = [['', s?.repos.length ? `${s.repos[0].name} (latest)` : 'no repository'],
    ...(s?.repos || []).map(r => [r.id, r.name])];
  const key = JSON.stringify(want);
  if (select.dataset.key !== key) {
    select.dataset.key = key;
    select.replaceChildren(...want.map(([value, text]) => { const o = el('option', '', text); o.value = value; return o; }));
  }
  select.value = picked.repo;
  showSummary();
}

// ---- Activity

function showFeed(list) {
  const feed = $('feed');
  const atEnd = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 60;
  for (const it of list) {
    const old = items.get(it.id);
    if (old) updateEntry(old, it);
    else {
      const e = newEntry(it);
      e.dataset.time = Date.parse(it.time) || 0;
      items.set(it.id, e);
      // Claude Code can write a step before the message that led to it.
      let after = feed.lastElementChild;
      while (after && +e.dataset.time && +after.dataset.time > +e.dataset.time) after = after.previousElementSibling;
      if (after) after.after(e);
      else feed.prepend(e);
    }
  }
  while (items.size > 600) {
    const [id, e] = items.entries().next().value;
    items.delete(id);
    e.remove();
  }
  if (atEnd) feed.scrollTop = feed.scrollHeight;
  $('latest').hidden = atEnd;
}

const marks = { running: 'Running', done: '', failed: 'Failed', stopped: 'Stopped' };

function newEntry(it) {
  if (it.kind !== 'tool') return el('div', `entry ${it.kind}`, it.title);
  const d = el('details', 'entry tool');
  const summary = el('summary');
  summary.append(el('span', '', it.title), el('span', 'mark'));
  d.append(summary);
  d.ontoggle = () => { if (d.open) loadRaw(d, it.id); };
  updateEntry(d, it);
  return d;
}

function updateEntry(e, it) {
  if (it.kind !== 'tool') return;
  e.className = `entry tool ${it.state}`;
  e.querySelector('.mark').textContent = marks[it.state] ?? it.state;
  e.title = `${it.tool}, ${new Date(it.time).toLocaleTimeString()}`;
  if (e.open) loadRaw(e, it.id);
}

async function loadRaw(e, id) {
  const q = new URLSearchParams({ session: picked.session, agent: picked.agent, id });
  let parts;
  try {
    const res = await fetch('/api/item?' + q);
    if (!res.ok) throw new Error(await res.text());
    const raw = await res.json();
    parts = [raw.input];
    if (raw.output) parts.push(raw.output);
    else if (raw.state === 'running') parts.push('Output appears when this step ends.');
  } catch (err) {
    parts = [err.message];
  }
  e.querySelectorAll('pre').forEach(p => p.remove());
  e.append(...parts.map(p => el('pre', '', p)));
}

// ---- Code

let view = null;

function showSummary() {
  const s = sessions.find(x => x.id === picked.session);
  const p = $('summary');
  if (!view || !s) { p.textContent = ''; return; }
  const n = view.files.length;
  let text = view.error || !view.repo ? '' : n === 1 ? '1 file changed.' : `${n} files changed.`;
  if (view.cut) text += ' There is more than fits here, so some of it is left out.';
  const repo = s.repos.find(r => r.id === view.repo);
  if (repo && s.status === 'finished') text += ' This session is closed, so later changes are included too.';
  if (repo?.shared?.length) {
    const names = repo.shared.slice(0, 3).join(', ') + (repo.shared.length > 3 ? ` and ${repo.shared.length - 3} more` : '');
    text += ` Other sessions were in this repository, so some changes may be theirs: ${names}.`;
  }
  p.textContent = text;
}

function showDiff(d) {
  view = d;
  showSummary();
  const box = $('files');
  if (d.error || !d.files.length) {
    files = new Map();
    const why = d.error ? `Can't read the changes: ${d.error}`
      : !d.repo ? "This session hasn't worked in a git repository, so there is no code to compare."
      : picked.mode === 'uncommitted' ? 'Everything is committed.' : 'No code changes yet. They show up here as soon as a file is saved.';
    box.replaceChildren(el('p', 'empty', why));
    return;
  }
  const first = files.size === 0;
  const next = new Map();
  const top = box.scrollTop;
  d.files.forEach((f, i) => {
    const old = files.get(f.path);
    let entry;
    if (old && old.f.text === f.text && old.f.note === f.note && old.f.status === f.status) {
      entry = old;
      entry.f = f;
    } else {
      entry = fileEntry(f, old, first ? i < 5 : old ? old.box.open : true, !first);
    }
    next.set(f.path, entry);
  });
  files = next;
  const order = [...next.values()].map(e => e.box);
  if (order.length !== box.children.length || order.some((e, i) => box.children[i] !== e)) {
    box.replaceChildren(...order);
    box.scrollTop = top;
  }
  tickTimes();
}

function fileEntry(f, old, open, mark) {
  const box = el('details', 'file');
  const summary = el('summary');
  const when = el('span', 'when');
  summary.append(el('span', 'path', f.path));
  if (f.status !== 'changed') summary.append(el('span', 'when', f.status));
  if (f.added) summary.append(el('span', 'plus', `+${f.added}`));
  if (f.deleted) summary.append(el('span', 'minus', `−${f.deleted}`));
  summary.append(when);
  box.append(summary);
  if (f.note) box.append(el('div', 'note', f.note));
  const entry = { f, box, when };
  let drawn = false;
  const draw = () => {
    if (drawn || !box.open || !f.text) return;
    drawn = true;
    const known = new Map();
    if (old) for (const l of old.f.text.split('\n')) known.set(l, (known.get(l) || 0) + 1);
    const body = el('div', 'body');
    const lines = el('div', 'lines');
    for (const l of f.text.split('\n')) {
      const kind = l[0] === '+' ? 'add' : l[0] === '-' ? 'del' : l.startsWith('@@') ? 'hunk' : '';
      const row = el('div', kind, l);
      const left = known.get(l) || 0;
      if (left) known.set(l, left - 1);
      else if (mark && (kind === 'add' || kind === 'del')) row.classList.add('fresh');
      lines.append(row);
    }
    body.append(lines);
    box.append(body);
  };
  box.ontoggle = draw;
  box.open = open;
  draw();
  return entry;
}

function tickTimes() {
  for (const { f, when } of files.values()) when.textContent = ago(f.changed);
}
setInterval(tickTimes, 5000);

// ---- Controls

function show(name) {
  const was = document.body.dataset.view;
  document.body.dataset.view = name;
  for (const b of document.querySelectorAll('[data-tab]')) b.setAttribute('aria-pressed', b.dataset.tab === name);
  if ((was === 'orbit') !== (name === 'orbit')) { connect(); showSessions(sessions); }
  Orbit.wake();
}
for (const b of document.querySelectorAll('[data-tab]')) b.onclick = () => show(b.dataset.tab);
for (const b of document.querySelectorAll('[data-mode]')) {
  b.onclick = () => {
    for (const x of document.querySelectorAll('[data-mode]')) x.setAttribute('aria-pressed', x === b);
    pick({ mode: b.dataset.mode });
  };
}
$('repo').onchange = e => pick({ repo: e.target.value });
$('latest').onclick = () => { $('feed').scrollTop = $('feed').scrollHeight; };
$('feed').onscroll = e => {
  const f = e.target;
  if (f.scrollHeight - f.scrollTop - f.clientHeight < 60) $('latest').hidden = true;
};

show('orbit');
watch();

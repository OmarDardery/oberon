// Oberon home screen. The daemon starts a kiosk browser on this page with
// a one-time boot token in the URL fragment. Remote keys arrive as real key presses
// through Umbriel's virtual keyboard, so navigation is ordinary keydown
// handling: arrows move, Enter opens, the Menu key opens options, Escape
// (the remote's Back) closes whatever is open.
import { iconSVG, esc } from '../icons.js';
import { followTheme, wallpaperURL } from '../theme.js';

const $ = (id) => document.getElementById(id);

// The daemon passes a one-time boot token in the URL fragment, which sits on
// the browser's command line where other local users can read it. Swap it
// at once for a session token that never appears there; a reload reuses the
// session token from sessionStorage.
let token = sessionStorage.getItem('oberon-home-token') || '';

async function signIn() {
  const m = location.hash.match(/boot=([0-9a-f]+)/);
  if (!m) return;
  history.replaceState(null, '', location.pathname);
  const res = await fetch('/api/home/session', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ boot: m[1] }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  token = data.token;
  sessionStorage.setItem('oberon-home-token', token);
}

let state = null;
let focusKey = null; // data-key of the focused element
let opening = null;
let menu = null; // { items: [{label, run}], index }

// ---------- API ----------

async function api(path, body, method) {
  const res = await fetch(path, {
    method: method || (body === undefined ? 'GET' : 'POST'),
    headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

async function act(label, fn) {
  try {
    await fn();
  } catch (err) {
    toast(`${label}: ${err.message}`);
  }
}

function toast(text) {
  const t = $('toast');
  t.textContent = text;
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), 5000);
}

function connect() {
  const es = new EventSource('/api/events?token=' + encodeURIComponent(token));
  es.addEventListener('state', (e) => {
    state = JSON.parse(e.data);
    render();
  });
  es.onerror = () => setStatus('Reconnecting…');
}

function setStatus(text) {
  const el = $('status');
  el.hidden = !text;
  el.textContent = text;
}

// ---------- Render ----------

const apps = () => (state?.apps || []).filter((a) => !a.hidden);
const appById = (id) => (state?.apps || []).find((a) => a.id === id);

function tileHTML(a, row) {
  return `<div class="tile nav" role="button" tabindex="-1" data-row="${row}" data-key="${row}:${esc(a.id)}" data-id="${esc(a.id)}"${a.color ? ` style="--app:${esc(a.color)}"` : ''}>
    ${iconSVG(a.icon, a.name)}<div class="name">${esc(a.name)}</div><span class="dot" hidden></span></div>`;
}

function syncRow(el, list, row) {
  const ids = list.map((a) => a.id).join(',');
  if (el.dataset.ids !== ids) {
    el.dataset.ids = ids;
    el.innerHTML = list.map((a) => tileHTML(a, row)).join('');
  }
  for (const a of list) {
    const t = el.querySelector(`[data-id="${CSS.escape(a.id)}"]`);
    t.querySelector('.dot').hidden = !a.running;
    t.classList.toggle('opening', opening === a.id);
    t.classList.toggle('showing', !!a.showing);
  }
}

function render() {
  if (!state) return;
  $('title').textContent = state.title || 'Oberon';
  document.title = state.title || 'Oberon';
  if (followTheme(state.style)) paintWallpaper();

  const all = apps();
  const tiles = $('tiles');
  if (!all.length) {
    tiles.dataset.ids = '';
    tiles.innerHTML =
      '<p class="empty">No apps yet. Add some to <code>programs.oberon.apps</code> in your NixOS config, or add a website from the phone remote’s Apps tab.</p>';
  } else {
    syncRow(tiles, all, 'apps');
  }
  const running = all.filter((a) => a.running);
  $('row-running').hidden = running.length === 0;
  syncRow($('running'), running, 'running');

  // Keep focus on something that still exists.
  if (!focusKey || !document.querySelector(`[data-key="${CSS.escape(focusKey)}"]`)) {
    const first = document.querySelector('#tiles .tile') || document.querySelector('.act');
    focusKey = first ? first.dataset.key || keyOf(first) : null;
  }
  paintFocus();

  const p = state.pairing;
  $('pairing').hidden = !(p && p.code);
  if (p && p.code) {
    $('code').textContent = p.code;
    $('pair-url').textContent = state.remoteURLs?.[0] || 'the Oberon remote';
    const left = Math.max(0, new Date(p.expires) - Date.now());
    $('code-left').style.width = `${(left / 120000) * 100}%`;
  }

  $('saver').hidden = !state.screensaver;
  $('remote-hint').textContent = state.remoteURLs?.length ? `Remote: ${state.remoteURLs[0]}` : '';

  if (!state.connected) setStatus('Waiting for Umbriel');
  else if (!state.keyboard) setStatus('Remote keys unavailable');
  else setStatus('');
}

// The new wallpaper is loaded first, so the old one stays until it is there.
async function paintWallpaper() {
  const style = state.style;
  let url = '';
  if (style.wallpaper) {
    const img = new Image();
    img.src = url = new URL(wallpaperURL(style, token), location.href).href;
    await img.decode().catch(() => (url = ''));
  }
  if (state.style.rev !== style.rev) return; // changed again meanwhile
  document.body.style.setProperty('--wallpaper', url ? `url("${url}")` : 'none');
  document.body.classList.toggle('wallpapered', !!url);
}

function keyOf(el) {
  if (!el.dataset.key) el.dataset.key = 'act:' + el.dataset.act;
  return el.dataset.key;
}

function navEls() {
  return [...document.querySelectorAll('.nav')].filter((el) => el.offsetParent !== null);
}

function paintFocus() {
  for (const el of navEls()) {
    const on = keyOf(el) === focusKey;
    el.classList.toggle('focused', on);
    if (on && el.classList.contains('tile')) el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }
  const el = document.querySelector(`[data-key="${CSS.escape(focusKey || '')}"]`);
  const a = el?.dataset.id ? appById(el.dataset.id) : null;
  if (a) {
    $('focus-name').textContent = a.name;
    $('focus-detail').textContent =
      opening === a.id
        ? 'Opening…'
        : (a.showing ? 'On screen' : a.running ? 'Running' : 'Not started') +
          ' · OK to open · ☰ for options' +
          (a.shortcut ? ` · ${a.url}` : '');
  } else if (el) {
    $('focus-name').textContent = el.textContent;
    $('focus-detail').textContent = 'OK to choose';
  } else {
    $('focus-name').textContent = '';
    $('focus-detail').textContent = '';
  }
}

// Spatial navigation: the nearest element in the pressed direction.
function move(dir) {
  const els = navEls();
  const cur = els.find((e) => keyOf(e) === focusKey);
  if (!cur) {
    if (els[0]) focusKey = keyOf(els[0]);
    paintFocus();
    return;
  }
  const c = center(cur);
  let best = null;
  let bestScore = Infinity;
  for (const el of els) {
    if (el === cur) continue;
    const p = center(el);
    const dx = p.x - c.x;
    const dy = p.y - c.y;
    const horizontal = dir === 'left' || dir === 'right';
    const ok = { left: dx < -4, right: dx > 4, up: dy < -4, down: dy > 4 }[dir];
    if (!ok) continue;
    const along = horizontal ? Math.abs(dx) : Math.abs(dy);
    const across = horizontal ? Math.abs(dy) : Math.abs(dx);
    // Moving sideways stays in the row; moving up or down picks the nearest column.
    const score = horizontal ? along + across * 6 : along * 2 + across;
    if (score < bestScore) {
      bestScore = score;
      best = el;
    }
  }
  if (best) {
    focusKey = keyOf(best);
    paintFocus();
  }
}

function center(el) {
  const r = el.getBoundingClientRect();
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
}

// ---------- Actions ----------

async function open(id) {
  opening = id;
  render();
  await act('Couldn’t open', () => api(`/api/apps/${encodeURIComponent(id)}/open`, {}));
  opening = null;
  render();
}

function choose(el) {
  if (!el) return;
  if (el.dataset.id) return open(el.dataset.id);
  switch (el.dataset.act) {
    case 'pair':
      return act('Couldn’t start pairing', () => api('/api/pair/start', {}));
    case 'overview':
      return act('Couldn’t open the overview', () => api('/api/overview', {}));
    case 'style':
      return openStyleMenu();
    case 'screen-off':
      return act('Couldn’t turn the screen off', () => api('/api/screen', { action: 'off' }));
  }
}

// ---------- Options menu ----------

function openMenu(el) {
  if (!el) return;
  const a = el.dataset.id ? appById(el.dataset.id) : null;
  if (!a) return;
  const items = [{ label: a.showing ? 'Show it' : 'Open', run: () => open(a.id) }];
  if (a.running) {
    items.push({ label: 'Restart', run: () => act('Couldn’t restart', () => api(`/api/apps/${encodeURIComponent(a.id)}/restart`, {})) });
    items.push({ label: 'Stop', run: () => act('Couldn’t stop', () => api(`/api/apps/${encodeURIComponent(a.id)}/stop`, {})) });
  }
  if (a.shortcut) {
    items.push({
      label: 'Remove this website',
      danger: true,
      run: () => act('Couldn’t remove', () => api(`/api/shortcuts/${encodeURIComponent(a.id)}`, undefined, 'DELETE')),
    });
  }
  items.push({ label: 'Cancel', run: () => {} });
  showMenu(a.name, items);
}

// The wallpaper and the fine-tuning are in the remote's settings.
function openStyleMenu() {
  const { id, styles, overridden } = state.style;
  const items = styles.map((s) => ({
    label: s.label,
    on: s.id === id,
    run: () => act('Couldn’t change the style', () => api('/api/style', { style: s.id }, 'PATCH')),
  }));
  if (overridden) {
    items.push({
      label: 'Reset to the NixOS settings',
      run: () => act('Couldn’t reset the style', () => api('/api/style', undefined, 'DELETE')),
    });
  }
  items.push({ label: 'Cancel', run: () => {} });
  showMenu('Style', items, Math.max(0, items.findIndex((it) => it.on)));
}

function showMenu(title, items, index = 0) {
  menu = { items, index };
  $('menu-title').textContent = title;
  $('menu').hidden = false;
  paintMenu();
}

function paintMenu() {
  $('menu-items').innerHTML = menu.items
    .map((it, i) => `<button class="menu-item${i === menu.index ? ' focused' : ''}${it.danger ? ' danger' : ''}${it.on ? ' on' : ''}" data-i="${i}">${esc(it.label)}</button>`)
    .join('');
}

function closeMenu() {
  menu = null;
  $('menu').hidden = true;
}

function runMenu(i) {
  const it = menu.items[i];
  closeMenu();
  it.run();
}

// ---------- Input ----------

// A keyboard plugged into the TV types into this page even when the screen is
// off or the screensaver covers it. Like on the phone, that first key only
// wakes the TV.
const asleep = () => !!state && (state.screensaver || !state.screenOn);

document.addEventListener('keydown', (e) => {
  if (asleep()) {
    e.preventDefault();
    return;
  }
  if (state?.pairing?.code) {
    // The code covers the screen; keys shouldn't press what's behind it.
    e.preventDefault();
    if (e.key === 'Escape') act('Couldn’t close the code', () => api('/api/pair/start', undefined, 'DELETE'));
    return;
  }
  const dir = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }[e.key];
  if (menu) {
    e.preventDefault();
    if (dir === 'up') menu.index = (menu.index + menu.items.length - 1) % menu.items.length;
    else if (dir === 'down') menu.index = (menu.index + 1) % menu.items.length;
    else if (e.key === 'Enter' || e.key === ' ') return runMenu(menu.index);
    else if (e.key === 'Escape' || e.key === 'ContextMenu' || e.key === 'Backspace') return closeMenu();
    paintMenu();
    return;
  }
  const focused = document.querySelector(`[data-key="${CSS.escape(focusKey || '')}"]`);
  if (dir) {
    e.preventDefault();
    move(dir);
  } else if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    choose(focused);
  } else if (e.key === 'ContextMenu') {
    e.preventDefault();
    openMenu(focused);
  } else if (e.key === 'Escape') {
    $('toast').hidden = true;
  }
});

document.addEventListener('click', (e) => {
  const item = e.target.closest('.menu-item');
  if (item) return runMenu(Number(item.dataset.i));
  if (menu && e.target.closest('#menu') && !e.target.closest('.menu-card')) return closeMenu();
  const el = e.target.closest('.nav');
  if (el) {
    focusKey = keyOf(el);
    paintFocus();
    choose(el);
  }
});

document.addEventListener('contextmenu', (e) => {
  const el = e.target.closest('.tile');
  e.preventDefault();
  if (el) {
    focusKey = keyOf(el);
    paintFocus();
    openMenu(el);
  }
});

// Show the cursor only while the remote's touchpad moves it.
let cursorTimer;
document.addEventListener('mousemove', () => {
  document.body.classList.add('pointer');
  clearTimeout(cursorTimer);
  cursorTimer = setTimeout(() => document.body.classList.remove('pointer'), 3000);
});

// ---------- Clock and screensaver ----------

function tick() {
  const now = new Date();
  const hm = now.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  $('clock').textContent = hm;
  $('saver-clock').textContent = hm;
  $('saver-date').textContent = now.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long' });
  if (state?.pairing?.code) render();
}

// Move the screensaver somewhere new every 30 s to spare the panel.
function drift() {
  const body = $('saver-body');
  body.style.left = `${20 + Math.random() * 60}%`;
  body.style.top = `${25 + Math.random() * 50}%`;
}

signIn()
  .catch((e) => setStatus(`Sign-in failed: ${e.message}`))
  .then(() => {
    if (!token) setStatus('No token: open this page from the Oberon daemon');
    else connect();
  });
tick();
drift();
setInterval(tick, 1000);
setInterval(drift, 30000);

// Oberon home screen. The daemon starts a kiosk browser on this page with
// its token in the URL fragment. Remote arrow keys arrive as real key presses
// through Umbriel's virtual keyboard, so navigation is ordinary keydown handling.
import { iconSVG, esc } from '../icons.js';

const $ = (id) => document.getElementById(id);

const token = (() => {
  const m = location.hash.match(/token=([0-9a-f]+)/);
  if (m) {
    sessionStorage.setItem('oberon-home-token', m[1]);
    history.replaceState(null, '', location.pathname);
    return m[1];
  }
  return sessionStorage.getItem('oberon-home-token') || '';
})();

let state = null;
let focusId = null;
let opening = null;

async function api(path, body) {
  const res = await fetch(path, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.statusText);
  return res.json();
}

function connect() {
  const es = new EventSource('/api/events?token=' + encodeURIComponent(token));
  es.addEventListener('state', (e) => {
    state = JSON.parse(e.data);
    setStatus('');
    render();
  });
  es.onerror = () => {
    setStatus('Reconnecting…');
  };
}

function setStatus(text) {
  const el = $('status');
  el.hidden = !text;
  el.textContent = text;
}

function visibleApps() {
  return (state?.apps || []).filter((a) => !a.hidden);
}

function render() {
  if (!state) return;
  $('title').textContent = state.title || 'Oberon';
  document.title = state.title || 'Oberon';
  const apps = visibleApps();
  const tiles = $('tiles');

  if (!apps.length) {
    tiles.innerHTML = '<p class="empty">No apps yet. Add some to <code>programs.oberon.apps</code> in your NixOS config, or to <code>~/.config/oberon/config.json</code>.</p>';
  } else {
    const ids = apps.map((a) => a.id).join(',');
    if (tiles.dataset.ids !== ids) {
      tiles.dataset.ids = ids;
      tiles.innerHTML = apps
        .map(
          (a) => `<div class="tile" role="option" tabindex="-1" data-id="${esc(a.id)}"${a.color ? ` style="--accent:${esc(a.color)}"` : ''}>
            ${iconSVG(a.icon, a.name)}<div class="name">${esc(a.name)}</div><span class="dot" hidden></span></div>`,
        )
        .join('');
    }
    for (const a of apps) {
      const el = tiles.querySelector(`[data-id="${CSS.escape(a.id)}"]`);
      el.querySelector('.dot').hidden = !a.running;
      el.classList.toggle('opening', opening === a.id);
    }
    if (!focusId || !apps.some((a) => a.id === focusId)) focusId = apps[0].id;
  }
  paintFocus();

  // Pairing overlay.
  const p = state.pairing;
  $('pairing').hidden = !(p && p.code);
  if (p && p.code) {
    $('code').textContent = p.code;
    const left = Math.max(0, new Date(p.expires) - Date.now());
    $('code-left').style.width = `${(left / 120000) * 100}%`;
  }

  // Screensaver.
  $('saver').hidden = !state.screensaver;

  const hint = $('remote-hint');
  hint.textContent = state.remoteURLs?.length ? `Remote: ${state.remoteURLs[0]}` : '';

  if (!state.connected) setStatus('Waiting for Umbriel');
  else if (!state.keyboard) setStatus('Remote keys unavailable');
}

function paintFocus() {
  const apps = visibleApps();
  for (const el of document.querySelectorAll('.tile')) {
    const on = el.dataset.id === focusId;
    el.classList.toggle('focused', on);
    el.setAttribute('aria-selected', on);
    if (on) el.scrollIntoView({ block: 'nearest', inline: 'center' });
  }
  const a = apps.find((x) => x.id === focusId);
  $('focus-name').textContent = a ? a.name : '';
  $('focus-detail').textContent = a
    ? opening === a.id
      ? 'Opening…'
      : a.running
        ? 'Running · press OK to show it'
        : 'Not started · press OK to open it'
    : '';
}

// Spatial navigation: pick the nearest tile in the pressed direction.
function move(dir) {
  const tiles = [...document.querySelectorAll('.tile')];
  const cur = tiles.find((t) => t.dataset.id === focusId);
  if (!cur) return;
  const c = center(cur);
  let best = null;
  let bestScore = Infinity;
  for (const t of tiles) {
    if (t === cur) continue;
    const p = center(t);
    const dx = p.x - c.x;
    const dy = p.y - c.y;
    const ok = { left: dx < -1, right: dx > 1, up: dy < -1, down: dy > 1 }[dir];
    if (!ok) continue;
    const along = dir === 'left' || dir === 'right' ? Math.abs(dx) : Math.abs(dy);
    const across = dir === 'left' || dir === 'right' ? Math.abs(dy) : Math.abs(dx);
    const score = along + across * 3;
    if (score < bestScore) {
      bestScore = score;
      best = t;
    }
  }
  if (best) {
    focusId = best.dataset.id;
    paintFocus();
  }
}

function center(el) {
  const r = el.getBoundingClientRect();
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
}

async function open(id) {
  opening = id;
  render();
  try {
    await api(`/api/apps/${encodeURIComponent(id)}/open`, {});
  } catch (err) {
    setStatus(err.message);
    setTimeout(() => setStatus(''), 6000);
  } finally {
    opening = null;
    render();
  }
}

document.addEventListener('keydown', (e) => {
  const dir = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }[e.key];
  if (dir) {
    e.preventDefault();
    move(dir);
  } else if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    if (focusId) open(focusId);
  }
});

document.addEventListener('click', (e) => {
  const tile = e.target.closest('.tile');
  if (tile) {
    focusId = tile.dataset.id;
    open(focusId);
  }
});

// Show the cursor only while the remote's touchpad moves it.
let cursorTimer;
document.addEventListener('mousemove', () => {
  document.body.classList.add('pointer');
  clearTimeout(cursorTimer);
  cursorTimer = setTimeout(() => document.body.classList.remove('pointer'), 3000);
});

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

if (!token) {
  setStatus('No token: open this page from the Oberon daemon');
} else {
  connect();
}
tick();
drift();
setInterval(tick, 1000);
setInterval(drift, 30000);

// Oberon phone remote. Plain JS, no build step.
//
// State comes in over Server-Sent Events (/api/events). Input goes out over a
// WebSocket (/api/ws), so touchpad moves don't each pay for an HTTP request;
// when the socket is down, keys and text fall back to plain POSTs.
import { iconSVG, esc } from './icons.js';

const $ = (id) => document.getElementById(id);
let token = localStorage.getItem('oberon-token') || '';
let state = null;
let ws = null;
let wsBackoff = 500;
let events = null;

// ---------- API ----------

async function api(path, body, method) {
  const res = await fetch(path, {
    method: method || (body === undefined ? 'GET' : 'POST'),
    headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    forget();
    throw new Error('This phone is no longer paired.');
  }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function toast(text) {
  const t = $('toast');
  t.textContent = text;
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), 3500);
}

function buzz() {
  if (navigator.vibrate) navigator.vibrate(8);
}

// ---------- Pairing ----------

function showPair(msg) {
  $('main').hidden = true;
  $('pair').hidden = false;
  $('pair-msg').textContent = msg || '';
}

function forget() {
  token = '';
  localStorage.removeItem('oberon-token');
  if (events) events.close();
  if (ws) ws.close();
  showPair();
}

$('pair-show').onclick = async () => {
  $('pair-msg').textContent = '';
  try {
    const res = await fetch('/api/pair/start', { method: 'POST' });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || res.statusText);
    $('pair-code').focus();
  } catch (e) {
    $('pair-msg').textContent = e.message;
  }
};

$('pair-go').onclick = async () => {
  const code = $('pair-code').value.trim();
  if (!/^\d{6}$/.test(code)) {
    $('pair-msg').textContent = 'The code has 6 digits.';
    return;
  }
  try {
    const res = await fetch('/api/pair', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code, device: deviceName() }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || res.statusText);
    token = data.token;
    localStorage.setItem('oberon-token', token);
    $('pair-code').value = '';
    start();
  } catch (e) {
    $('pair-msg').textContent = e.message;
  }
};

$('pair-code').addEventListener('input', () => {
  if (/^\d{6}$/.test($('pair-code').value)) $('pair-go').click();
});

function deviceName() {
  const ua = navigator.userAgent;
  const m = ua.match(/\(([^;)]+);?[^)]*\)/);
  return (m ? m[1] : 'phone').slice(0, 40);
}

// ---------- Connections ----------

function start() {
  $('pair').hidden = true;
  $('main').hidden = false;
  connectEvents();
  connectWS();
}

function connectEvents() {
  if (events) events.close();
  events = new EventSource('/api/events?token=' + encodeURIComponent(token));
  events.addEventListener('state', (e) => {
    state = JSON.parse(e.data);
    render();
  });
  events.onerror = async () => {
    setConn();
    // A revoked token also shows up as an error; check it.
    try {
      await api('/api/state');
    } catch (_) {
      /* api() handles 401 */
    }
  };
  events.onopen = setConn;
}

function connectWS() {
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  ws = new WebSocket(`${proto}//${location.host}/api/ws?token=${encodeURIComponent(token)}`);
  ws.onopen = () => {
    wsBackoff = 500;
    setConn();
  };
  ws.onmessage = (e) => {
    try {
      const m = JSON.parse(e.data);
      if (m.error) toast(m.error);
    } catch (_) {}
  };
  ws.onclose = () => {
    setConn();
    if (!token) return;
    setTimeout(connectWS, wsBackoff);
    wsBackoff = Math.min(wsBackoff * 2, 8000);
  };
}

function setConn() {
  const ok = ws && ws.readyState === 1 && events && events.readyState === 1;
  $('conn').classList.toggle('ok', !!ok);
}

function send(msg) {
  if (ws && ws.readyState === 1) {
    ws.send(JSON.stringify(msg));
    return;
  }
  // Fallback for discrete input; touchpad moves are dropped while offline.
  if (msg.t === 'key') api('/api/key', { key: msg.k }).catch((e) => toast(e.message));
  else if (msg.t === 'combo') api('/api/key', { combo: msg.k }).catch((e) => toast(e.message));
  else if (msg.t === 'text') api('/api/text', { text: msg.s }).catch((e) => toast(e.message));
  else if (msg.t === 'open') api(`/api/apps/${encodeURIComponent(msg.id)}/open`, {}).catch((e) => toast(e.message));
  else if (msg.t !== 'move' && msg.t !== 'scroll') api('/api/pointer', msg).catch((e) => toast(e.message));
}

const key = (k) => send({ t: 'key', k });

// ---------- Render ----------

function render() {
  if (!state) return;
  $('tv-title').textContent = state.title || 'Oberon';
  const showing = state.apps.find((a) => a.showing);
  let now = showing ? showing.name : state.view === 'home' ? 'Home' : 'Something else';
  if (state.screensaver) now = 'Screensaver';
  if (!state.screenOn) now = 'Screen off';
  $('now').textContent = now;
  $('power').style.color = state.screenOn ? 'var(--cream)' : 'var(--muted)';

  const list = $('apps');
  list.innerHTML = state.apps
    .filter((a) => !a.hidden)
    .map(
      (a) => `<li class="app" data-id="${esc(a.id)}">
        <div class="ic">${iconSVG(a.icon, a.name)}</div>
        <div><div class="nm">${esc(a.name)}</div>
          <div class="st ${a.showing ? 'showing' : ''}">${a.showing ? 'On screen' : a.running ? 'Running' : 'Stopped'}</div></div>
        <div class="acts">
          <button class="btn" data-act="open">Open</button>
          ${a.running ? '<button class="btn" data-act="restart" aria-label="Restart">↻</button><button class="btn" data-act="stop" aria-label="Stop">■</button>' : ''}
        </div></li>`,
    )
    .join('');
  if (!state.pointer) $('pad').querySelector('.pad-hint').textContent = 'Umbriel offers no virtual pointer, so the touchpad is off.';
}

$('apps').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-act]');
  if (!b) return;
  buzz();
  const id = b.closest('.app').dataset.id;
  const act = b.dataset.act;
  if (act === 'open') {
    send({ t: 'open', id });
    return;
  }
  try {
    await api(`/api/apps/${encodeURIComponent(id)}/${act}`, {});
  } catch (err) {
    toast(err.message);
  }
});

// ---------- Buttons ----------

// Arrow keys repeat while held. Buttons with data-hold send the held key
// after a second instead (Back held = Home).
document.addEventListener('pointerdown', (e) => {
  const b = e.target.closest('[data-key]');
  if (!b) return;
  e.preventDefault();
  buzz();
  b.classList.add('pressed');
  const k = b.dataset.key;
  const hold = b.dataset.hold;
  let held = false;
  let repDelay;
  let repInt;
  let holdTimer;
  if (hold) {
    holdTimer = setTimeout(() => {
      held = true;
      buzz();
      key(hold);
    }, 1000);
  } else {
    key(k);
    if (['up', 'down', 'left', 'right', 'backspace', 'voldown', 'volup'].includes(k)) {
      repDelay = setTimeout(() => (repInt = setInterval(() => key(k), 110)), 420);
    }
  }
  const end = () => {
    b.classList.remove('pressed');
    clearTimeout(holdTimer);
    clearTimeout(repDelay);
    clearInterval(repInt);
    if (hold && !held) key(k);
    if (b.closest('#kb')) input.focus();
    b.removeEventListener('pointerup', end);
    b.removeEventListener('pointercancel', end);
    b.removeEventListener('pointerleave', end);
  };
  b.addEventListener('pointerup', end);
  b.addEventListener('pointercancel', end);
  b.addEventListener('pointerleave', end);
});

$('overview').onclick = () => {
  buzz();
  api('/api/overview', {}).catch((e) => toast(e.message));
};

$('power').onclick = () => {
  buzz();
  api('/api/screen', { action: state && state.screenOn ? 'off' : 'wake' }).catch((e) => toast(e.message));
};

$('unpair').onclick = async () => {
  if (!confirm('Unpair this phone? You will need a new code from the TV.')) return;
  await api('/api/pair', undefined, 'DELETE').catch(() => {});
  forget();
};

// ---------- Tabs ----------

for (const b of document.querySelectorAll('.tabs [data-tab]')) {
  b.onclick = () => {
    for (const x of document.querySelectorAll('.tabs [data-tab]')) x.classList.toggle('on', x === b);
    for (const t of ['remote', 'pad', 'apps']) $('tab-' + t).hidden = t !== b.dataset.tab;
  };
}

// ---------- Touchpad ----------

const pad = $('pad');
const touches = new Map(); // pointerId -> {x, y, sx, sy, t}
let gesture = null; // null | 'move' | 'scroll' | 'drag'
let maxTouches = 0;
let downAt = 0;
let moved = 0;
let holdTimer = null;
let pending = { dx: 0, dy: 0, sx: 0, sy: 0 };
let frame = 0;

function speed() {
  return parseFloat($('speed').value) || 1.75;
}

function flush() {
  frame = 0;
  if (pending.dx || pending.dy) send({ t: 'move', dx: round(pending.dx), dy: round(pending.dy) });
  if (pending.sx || pending.sy) send({ t: 'scroll', dx: round(pending.sx), dy: round(pending.sy) });
  pending = { dx: 0, dy: 0, sx: 0, sy: 0 };
}
const round = (v) => Math.round(v * 100) / 100;
const queue = () => frame || (frame = requestAnimationFrame(flush));

pad.addEventListener('pointerdown', (e) => {
  pad.setPointerCapture(e.pointerId);
  touches.set(e.pointerId, { x: e.clientX, y: e.clientY, t: performance.now() });
  pad.classList.add('active');
  if (touches.size === 1) {
    downAt = performance.now();
    moved = 0;
    maxTouches = 1;
    gesture = 'move';
    // Hold still, then drag: press the left button for a drag.
    holdTimer = setTimeout(() => {
      if (moved < 6 && touches.size === 1) {
        gesture = 'drag';
        buzz();
        send({ t: 'down' });
      }
    }, 450);
  } else {
    maxTouches = Math.max(maxTouches, touches.size);
    clearTimeout(holdTimer);
    if (gesture === 'drag') send({ t: 'up' });
    gesture = 'scroll';
  }
});

pad.addEventListener('pointermove', (e) => {
  const p = touches.get(e.pointerId);
  if (!p) return;
  const dx = e.clientX - p.x;
  const dy = e.clientY - p.y;
  p.x = e.clientX;
  p.y = e.clientY;
  moved += Math.abs(dx) + Math.abs(dy);
  if (gesture === 'move' || gesture === 'drag') {
    // Faster swipes travel further, like a laptop touchpad.
    const v = Math.hypot(dx, dy);
    const accel = 1 + Math.min(v, 40) / 16;
    pending.dx += dx * speed() * accel;
    pending.dy += dy * speed() * accel;
    queue();
  } else if (gesture === 'scroll' && touches.size >= 2) {
    // Average the fingers; natural scrolling (content follows the fingers).
    pending.sx -= dx / touches.size;
    pending.sy -= dy / touches.size;
    queue();
  }
});

function padUp(e) {
  if (!touches.has(e.pointerId)) return;
  touches.delete(e.pointerId);
  if (touches.size > 0) return;
  clearTimeout(holdTimer);
  pad.classList.remove('active');
  const quick = performance.now() - downAt < 250 && moved < 10;
  if (gesture === 'drag') send({ t: 'up' });
  else if (gesture === 'scroll') {
    if (quick && maxTouches === 2) {
      buzz();
      send({ t: 'rclick' });
    } else send({ t: 'scrollend' });
  } else if (quick) {
    buzz();
    send({ t: 'click' });
  }
  gesture = null;
}
pad.addEventListener('pointerup', padUp);
pad.addEventListener('pointercancel', padUp);

$('lclick').onclick = () => {
  buzz();
  send({ t: 'click' });
};
$('rclick').onclick = () => {
  buzz();
  send({ t: 'rclick' });
};

// ---------- Keyboard ----------
//
// "Type as I go" keeps one space in the field as a sentinel. Phone keyboards
// don't reliably send key events, so each input event is diffed against the
// sentinel: anything after it is typed, anything removed is a Backspace.

const kb = $('kb');
const input = $('kb-input');
const SENTINEL = ' ';
let composing = false;

function live() {
  return $('kb-live').checked;
}

function resetInput() {
  if (live()) {
    input.value = SENTINEL;
    input.setSelectionRange(1, 1);
  }
}

$('kb-open').onclick = () => {
  kb.hidden = false;
  resetInput();
  $('kb-send').hidden = live();
  input.focus();
};
$('kb-close').onclick = () => {
  input.blur();
  kb.hidden = true;
};
$('kb-live').onchange = () => {
  input.value = live() ? SENTINEL : '';
  $('kb-send').hidden = live();
  input.focus();
};

input.addEventListener('compositionstart', () => (composing = true));
input.addEventListener('compositionend', () => {
  composing = false;
  diff();
});
input.addEventListener('input', () => {
  if (!composing) diff();
});
input.addEventListener('keydown', (e) => {
  if (!live()) return;
  if (e.key === 'Enter') {
    e.preventDefault();
    key('enter');
  }
});

function diff() {
  if (!live()) return;
  const v = input.value;
  if (v.length < SENTINEL.length || !v.startsWith(SENTINEL)) {
    // The sentinel itself was deleted: that's one Backspace.
    key('backspace');
  } else {
    const typed = v.slice(SENTINEL.length);
    const parts = typed.split('\n');
    parts.forEach((part, i) => {
      if (part) send({ t: 'text', s: part });
      if (i < parts.length - 1) key('enter');
    });
  }
  resetInput();
}

$('kb-send').onclick = () => {
  if (input.value) send({ t: 'text', s: input.value });
  input.value = '';
  input.focus();
};

// ---------- Boot ----------

if (token) start();
else showPair();

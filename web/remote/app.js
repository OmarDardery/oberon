// Oberon phone remote. Plain JS, no build step.
//
// State comes in over Server-Sent Events (/api/events). Input goes out over a
// WebSocket (/api/ws), so touchpad moves don't each pay for an HTTP request;
// when the socket is down, keys and text fall back to plain POSTs.
import { iconSVG, esc, ICON_NAMES } from './icons.js';
import { followTheme } from './theme.js';
import { initStyle, styleChanged } from './style.js';
import { appIcon } from './jobs.js';
import { ask, initStore, removeApp, storeChanged } from './store.js';
import { initSystem, systemChanged } from './system.js';

const $ = (id) => document.getElementById(id);
let token = localStorage.getItem('oberon-token') || '';
let state = null;
let ws = null;
let wsBackoff = 500;
let events = null;
let eventsBackoff = 1000;
let eventsTimer = null;
let wsTimer = null;

// ---------- Settings (kept on this phone) ----------

const settings = Object.assign(
  { speed: 1.75, natural: true, haptics: true },
  JSON.parse(localStorage.getItem('oberon-settings') || '{}'),
);
function saveSettings() {
  localStorage.setItem('oberon-settings', JSON.stringify(settings));
}

// ---------- API ----------

async function api(path, body, method) {
  const file = body instanceof Blob;
  const form = body instanceof FormData; // the browser sets its type
  const res = await fetch(path, {
    method: method || (body === undefined ? 'GET' : 'POST'),
    headers: { Authorization: 'Bearer ' + token, ...(form ? {} : { 'Content-Type': file ? body.type : 'application/json' }) },
    body: body === undefined || file || form ? body : JSON.stringify(body),
  });
  if (res.ok && res.headers.get('Content-Disposition')) return res;
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    forget();
    throw new Error('This phone is no longer paired.');
  }
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function toast(text, ms = 3500) {
  const t = $('toast');
  t.textContent = text;
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), ms);
}

function buzz() {
  if (settings.haptics && navigator.vibrate) navigator.vibrate(8);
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
  clearTimeout(eventsTimer);
  clearTimeout(wsTimer);
  clearTimeout(offlineTimer);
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

let offlineTimer;

function connectEvents() {
  clearTimeout(eventsTimer);
  if (events) events.close();
  events = new EventSource('/api/events?token=' + encodeURIComponent(token));
  events.addEventListener('state', (e) => {
    state = JSON.parse(e.data);
    render();
  });
  events.onerror = async () => {
    setConn();
    clearTimeout(offlineTimer);
    offlineTimer = setTimeout(() => {
      if (!events || events.readyState !== 1) $('offline').hidden = false;
    }, 3000);
    // The browser retries a dropped connection itself, but gives up for good
    // on an error answer, such as a proxy's 502 while Oberon restarts.
    if (events.readyState === 2) {
      clearTimeout(eventsTimer);
      eventsTimer = setTimeout(connectEvents, eventsBackoff);
      eventsBackoff = Math.min(eventsBackoff * 2, 10000);
    }
    // A revoked token also shows up as an error; check it.
    try {
      await api('/api/state');
    } catch (_) {
      /* api() handles 401 */
    }
  };
  events.onopen = () => {
    eventsBackoff = 1000;
    clearTimeout(offlineTimer);
    $('offline').hidden = true;
    setConn();
  };
}

function connectWS() {
  clearTimeout(wsTimer);
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const sock = new WebSocket(`${proto}//${location.host}/api/ws?token=${encodeURIComponent(token)}`);
  ws = sock;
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
    if (ws !== sock) return; // replaced by a newer one
    setConn();
    if (!token) return;
    wsTimer = setTimeout(connectWS, wsBackoff);
    wsBackoff = Math.min(wsBackoff * 2, 8000);
  };
}

// Phones cut connections of a page in the background. Reconnect at once when
// the person comes back to it, instead of waiting for the next retry.
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState !== 'visible' || !token || $('main').hidden) return;
  if (!events || events.readyState !== 1) connectEvents();
  if (!ws || ws.readyState > 1) {
    wsBackoff = 500;
    connectWS();
  }
});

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
  followTheme(state.style);
  styleChanged(state.style);
  storeChanged(state);
  systemChanged(state);
  $('tv-title').textContent = state.title || 'Oberon';
  const showing = state.apps.find((a) => a.showing);
  let now = showing ? showing.name : state.view === 'home' ? 'Home' : 'Something else';
  if (state.screensaver) now = 'Screensaver';
  if (!state.screenOn) now = 'Screen off';
  $('now').textContent = now;
  $('power').style.color = state.screenOn ? 'var(--text)' : 'var(--muted)';

  // State arrives many times a second while windows move. Rebuild the list
  // only when the apps change, and update each row in place otherwise, so a
  // button isn't replaced under the finger.
  const list = $('apps');
  const shown = state.apps.filter((a) => !a.hidden);
  const ids = shown.map((a) => `${a.id}:${a.name}:${a.icon}:${a.picture}`).join(',');
  if (list.dataset.ids !== ids) {
    list.dataset.ids = ids;
    list.innerHTML = shown
      .map(
        (a) => `<li class="app" data-id="${esc(a.id)}">
        <div class="ic">${appIcon(a, token)}</div>
        <div><div class="nm">${esc(a.name)}</div><div class="st"></div></div>
        <div class="acts">
          <button class="btn" data-act="open">Open</button>
          <button class="btn" data-act="restart" aria-label="Restart" hidden>↻</button>
          <button class="btn" data-act="stop" aria-label="Stop" hidden>■</button>
          ${a.shortcut ? '<button class="btn danger" data-act="remove" aria-label="Remove website">✕</button>' : ''}
          ${a.installed && state.store ? '<button class="btn danger" data-act="uninstall" aria-label="Remove app">✕</button>' : ''}
        </div></li>`,
      )
      .join('');
  }
  for (const a of shown) {
    const li = list.querySelector(`.app[data-id="${CSS.escape(a.id)}"]`);
    if (!li) continue;
    const st = li.querySelector('.st');
    st.textContent = (a.showing ? 'On screen' : a.running ? 'Running' : 'Stopped') + (a.shortcut ? ' · website' : a.installed ? ' · added on the TV' : state.store ? ' · from the config' : '');
    st.classList.toggle('showing', a.showing);
    li.querySelector('[data-act="restart"]').hidden = !a.running;
    li.querySelector('[data-act="stop"]').hidden = !a.running;
  }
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
  if (act === 'uninstall') {
    removeApp(state.apps.find((x) => x.id === id));
    return;
  }
  try {
    if (act === 'remove') {
      const a = state.apps.find((x) => x.id === id);
      if (!confirm(`Remove ${a ? a.name : 'this website'} from the TV?`)) return;
      await api(`/api/shortcuts/${encodeURIComponent(id)}`, undefined, 'DELETE');
      toast('Removed.');
      return;
    }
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
  if (b.closest('#kb')) finishTyping(k);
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
    if (b.closest('#kb') && document.activeElement !== input) input.focus();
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
  return settings.speed;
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
    // Average the fingers. Natural scrolling: content follows the fingers.
    const sign = settings.natural ? -1 : 1;
    pending.sx += (sign * dx) / touches.size;
    pending.sy += (sign * dy) / touches.size;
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
// "Type as I go" compares the field with what the TV already has and sends the
// difference: Backspaces for what went away, then the new text. That works on
// phone keyboards, which report a word while it is still being composed,
// correct it afterwards, and send no reliable key events. The field starts
// with a space, so a Backspace in an otherwise empty field still shows up.

const kb = $('kb');
const input = $('kb-input');
const SENTINEL = ' ';
let composing = false;
let sent = ''; // what the TV has of the field's text

function live() {
  return $('kb-live').checked;
}

function resetInput() {
  sent = '';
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
  sent = '';
  input.value = live() ? SENTINEL : '';
  $('kb-send').hidden = live();
  input.focus();
};

input.addEventListener('compositionstart', () => (composing = true));
input.addEventListener('compositionend', () => {
  composing = false;
  diff();
});
input.addEventListener('input', diff);
input.addEventListener('keydown', (e) => {
  if (!live() || e.isComposing) return;
  if (e.key === 'Enter') {
    e.preventDefault();
    finishTyping('enter');
    key('enter');
  }
});

function diff() {
  if (!live()) return;
  const v = input.value;
  if (!v.startsWith(SENTINEL)) {
    // The leading space was deleted. With no text left that is one
    // Backspace; otherwise the keyboard replaced the whole field.
    if (!v && !sent) key('backspace');
    else sendDiff(v);
    if (!composing) resetInput();
    return;
  }
  sendDiff(v.slice(SENTINEL.length));
  // Start afresh between words, so the field doesn't grow without end. Not
  // during a composition: the keyboard would lose track of its word.
  if (!composing && /\s$/.test(sent)) resetInput();
}

function sendDiff(text) {
  const old = Array.from(sent);
  const now = Array.from(text);
  let same = 0;
  while (same < old.length && same < now.length && old[same] === now[same]) same++;
  for (let i = same; i < old.length; i++) key('backspace');
  now
    .slice(same)
    .join('')
    .split('\n')
    .forEach((part, i) => {
      if (i > 0) key('enter');
      if (part) send({ t: 'text', s: part });
    });
  sent = text;
}

// finishTyping runs before the sheet's own keys, which act on the TV and not
// on this field: everything typed so far goes out first.
function finishTyping(k) {
  if (!live()) {
    if (k === 'enter' && input.value) {
      send({ t: 'text', s: input.value });
      input.value = '';
    }
    return;
  }
  diff();
  if (composing) {
    // Leaving the field is the only way to end the keyboard's composition.
    input.blur();
    composing = false;
    resetInput();
    input.focus();
    return;
  }
  resetInput();
}

$('kb-send').onclick = () => {
  if (input.value) send({ t: 'text', s: input.value });
  input.value = '';
  input.focus();
};

// ---------- Add a website ----------

let siteIcon = 'globe';
$('site-icons').innerHTML = ICON_NAMES.map(
  (n) => `<button type="button" role="radio" data-icon="${n}" aria-label="${n}" class="${n === siteIcon ? 'on' : ''}">${iconSVG(n)}</button>`,
).join('');
$('site-icons').onclick = (e) => {
  const b = e.target.closest('[data-icon]');
  if (!b) return;
  siteIcon = b.dataset.icon;
  for (const x of $('site-icons').children) x.classList.toggle('on', x === b);
};
$('add-site').onsubmit = async (e) => {
  e.preventDefault();
  buzz();
  try {
    await api('/api/shortcuts', { url: $('site-url').value, name: $('site-name').value, icon: siteIcon });
    $('site-url').value = '';
    $('site-name').value = '';
    toast('Added. It’s on the TV’s home screen now.');
  } catch (err) {
    toast(err.message);
  }
};

// ---------- Settings sheet ----------

$('speed').value = settings.speed;
$('natural').checked = settings.natural;
$('haptics').checked = settings.haptics;
$('speed').oninput = () => {
  settings.speed = parseFloat($('speed').value) || 1.75;
  saveSettings();
};
$('natural').onchange = () => {
  settings.natural = $('natural').checked;
  saveSettings();
};
$('haptics').onchange = () => {
  settings.haptics = $('haptics').checked;
  saveSettings();
};
$('settings-open').onclick = () => {
  $('about').textContent = `Connected to ${location.host}${window.isSecureContext ? ' over HTTPS' : ''}.`;
  $('settings').hidden = false;
  loadDevices();
};

// Paired phones, with a button to forget any of them.
async function loadDevices() {
  const ul = $('devices');
  try {
    const devs = await api('/api/devices');
    ul.innerHTML = devs
      .map(
        (d) => `<li data-id="${esc(d.id)}"><span>${esc(d.name)}${d.this ? ' <span class="muted small">(this phone)</span>' : ''}</span>
          ${d.this ? '' : '<button class="btn danger" data-forget>Forget</button>'}</li>`,
      )
      .join('');
  } catch (e) {
    ul.textContent = e.message;
  }
}
$('devices').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-forget]');
  if (!b) return;
  const li = b.closest('li');
  if (!confirm(`Forget ${li.querySelector('span').textContent}? It will need a new code to control the TV.`)) return;
  try {
    await api(`/api/devices/${encodeURIComponent(li.dataset.id)}`, undefined, 'DELETE');
    loadDevices();
  } catch (err) {
    toast(err.message);
  }
});
$('settings-close').onclick = () => ($('settings').hidden = true);

// ---------- Install as an app ----------
//
// Browsers only install web apps from HTTPS pages. Over plain HTTP the
// remote still works; "Add to Home screen" then makes a browser shortcut.

let installPrompt = null;
window.addEventListener('beforeinstallprompt', (e) => {
  e.preventDefault();
  installPrompt = e;
  $('install').hidden = false;
});
window.addEventListener('appinstalled', () => {
  $('install').hidden = true;
  $('install-hint').textContent = 'Installed.';
});
$('install').onclick = async () => {
  if (!installPrompt) return;
  installPrompt.prompt();
  await installPrompt.userChoice;
  installPrompt = null;
  $('install').hidden = true;
};
if (!window.isSecureContext) {
  $('install-hint').textContent =
    'To install the remote as an app, open it over HTTPS (programs.oberon.https). Over plain HTTP, your browser’s “Add to Home screen” makes a shortcut.';
} else if (/iPhone|iPad/.test(navigator.userAgent)) {
  $('install-hint').textContent = 'On iPhone: tap Share, then “Add to Home Screen”.';
}
if ('serviceWorker' in navigator && window.isSecureContext) {
  navigator.serviceWorker.register('/sw.js').catch(() => {});
}

// ---------- Style ----------

initStyle({ api, toast, getToken: () => token });
initStore({ api, toast, getToken: () => token, openApp: (id) => send({ t: 'open', id }) });
initSystem({ api, ask, toast });

// ---------- Boot ----------

if (token) start();
else showPair();

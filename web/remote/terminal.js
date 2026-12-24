// The terminal: a shell on the TV's machine, after a login there. xterm.js
// draws it and is only loaded when somebody opens it.
import { typing } from './typing.js';

const $ = (id) => document.getElementById(id);
const sheet = $('term');
const input = $('term-in');

let deps;
let users = '';
let ws = null;
let term = null;
let fit = null;
let ctrl = false;
let alt = false;

export function initTerminal(d) {
  deps = d;
}

export function terminalChanged(state) {
  const list = state.terminal?.users || [];
  $('term-open').hidden = !list.length;
  if (list.join() === users) return;
  users = list.join();
  $('term-user').replaceChildren(...list.map((u) => new Option(u, u)));
  $('term-user').hidden = list.length < 2;
  $('term-pass').placeholder = list.length > 1 ? 'Password' : `Password of ${list[0]}`;
}

function load(src) {
  return new Promise((ok, no) => {
    const s = document.createElement('script');
    s.src = src;
    s.onload = ok;
    s.onerror = () => no(new Error('The terminal didn’t load.'));
    document.head.append(s);
  });
}

let loaded = null;
const xterm = () =>
  (loaded ??= Promise.all([load('/xterm/xterm.js'), load('/xterm/addon-fit.js')]).catch((e) => {
    loaded = null; // try again next time
    throw e;
  }));

function message(text) {
  $('term-msg').textContent = text;
}

function showLogin(text = '') {
  $('term-login').hidden = false;
  $('term-shell').hidden = true;
  $('term-go').disabled = false;
  message(text);
}

$('term-open').onclick = () => {
  $('settings').hidden = true;
  sheet.hidden = false;
  showLogin();
  resize();
  xterm().catch((e) => message(e.message));
  $('term-pass').focus();
};

// Closing the page's side ends the shell on the machine.
export function closeTerminal() {
  if (ws) ws.close();
  ws = null;
  if (term) term.dispose();
  term = null;
  $('term-pass').value = '';
  sheet.hidden = true;
}
$('term-close').onclick = closeTerminal;
window.addEventListener('pagehide', () => {
  if (!sheet.hidden) closeTerminal();
});

$('term-login').onsubmit = async (e) => {
  e.preventDefault();
  const password = $('term-pass').value;
  $('term-pass').value = '';
  if (!password) return;
  $('term-go').disabled = true;
  message('');
  try {
    await xterm();
    if (sheet.hidden) return;
    connect($('term-user').value, password);
  } catch (err) {
    showLogin(err.message);
  }
};

const say = (m) => {
  if (ws && ws.readyState === 1) ws.send(JSON.stringify(m));
};

function connect(user, password) {
  open();
  const { rows, cols } = term;
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const sock = new WebSocket(`${proto}//${location.host}/api/terminal?token=${encodeURIComponent(deps.getToken())}`);
  sock.binaryType = 'arraybuffer';
  ws = sock;
  let inside = false;
  sock.onopen = () => say({ user, password, rows, cols });
  sock.onmessage = (e) => {
    if (ws !== sock) return;
    if (typeof e.data !== 'string') {
      term.write(new Uint8Array(e.data));
      return;
    }
    const { error } = JSON.parse(e.data);
    if (error) {
      ws = null;
      sock.close();
      showLogin(error);
      return;
    }
    inside = true;
    $('term-login').hidden = true;
    $('term-shell').hidden = false;
    arrange();
    field.reset();
    input.focus();
  };
  sock.onclose = () => {
    if (ws !== sock) return;
    ws = null;
    if (!inside) showLogin('Can’t reach the TV.');
    else term.write('\r\n\x1b[2m[The shell is closed.]\x1b[0m\r\n', () => setTimeout(() => !ws && !sheet.hidden && showLogin('The shell is closed.'), 1500));
  };
}

// open makes a new, empty terminal in the colours of the style.
function open() {
  if (term) term.dispose();
  const css = getComputedStyle(document.documentElement);
  const v = (name) => css.getPropertyValue(name).trim();
  term = new window.Terminal({
    fontFamily: v('--mono') || 'monospace',
    fontSize: 13,
    scrollback: 2000,
    cursorBlink: true,
    theme: { background: v('--background'), foreground: v('--text'), cursor: v('--accent'), selectionBackground: v('--raised') },
  });
  fit = new window.FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open($('term-screen'));
  // Text comes from our own field, which copes with phone keyboards. This one
  // still answers programs that ask the terminal something.
  term.textarea.tabIndex = -1;
  term.textarea.addEventListener('focus', () => input.focus());
  term.onData((text) => say({ text }));
  term.onResize(({ rows, cols }) => say({ rows, cols }));
}

function arrange() {
  if (term && !$('term-shell').hidden) fit.fit();
}

// The sheet fills what the phone's keyboard leaves free.
function resize() {
  if (sheet.hidden) return;
  const vv = window.visualViewport;
  sheet.style.height = vv.height + 'px';
  sheet.style.top = vv.offsetTop + 'px';
  arrange();
}
window.visualViewport.addEventListener('resize', resize);
window.visualViewport.addEventListener('scroll', resize);

// ---------- Typing ----------

function hold(name, on) {
  if (name === 'ctrl') ctrl = on;
  else alt = on;
  sheet.querySelector(`[data-mod=${name}]`).setAttribute('aria-pressed', on);
}

// text sends what was typed. Ctrl and Alt count for one character.
function text(s) {
  if (ctrl) {
    const c = s[0].toUpperCase();
    const code = c === ' ' ? 0 : c === '?' ? 127 : c.charCodeAt(0) & 31;
    if (c === ' ' || (c >= '?' && c <= '_')) s = String.fromCharCode(code) + s.slice(1);
    hold('ctrl', false);
  }
  if (alt) {
    s = '\x1b' + s;
    hold('alt', false);
  }
  term?.scrollToBottom();
  say({ text: s });
}

const ARROWS = { up: 'A', down: 'B', right: 'C', left: 'D' };
const KEYS = { esc: '\x1b', tab: '\t', enter: '\r', backspace: '\x7f' };

function press(k) {
  if (ARROWS[k]) {
    // With Ctrl or Alt, such as for going back a word.
    const mod = 1 + (alt ? 2 : 0) + (ctrl ? 4 : 0);
    const app = term?.modes.applicationCursorKeysMode;
    say({ text: mod > 1 ? `\x1b[1;${mod}${ARROWS[k]}` : (app ? '\x1bO' : '\x1b[') + ARROWS[k] });
  } else say({ text: (alt ? '\x1b' : '') + (KEYS[k] || k) });
  hold('ctrl', false);
  hold('alt', false);
  term?.scrollToBottom();
}

const field = typing(input, { text, backspace: () => press('backspace'), enter: () => press('enter') });

// A keyboard with real keys.
const REAL = { Escape: 'esc', Tab: 'tab', ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right' };
input.addEventListener('keydown', (e) => {
  if (e.isComposing || e.metaKey) return;
  if (REAL[e.key]) {
    e.preventDefault();
    field.finish();
    hold('ctrl', e.ctrlKey);
    hold('alt', e.altKey);
    press(REAL[e.key]);
  } else if (e.ctrlKey && !e.altKey && e.key.length === 1 && e.key !== 'v') {
    e.preventDefault();
    field.finish();
    hold('ctrl', true);
    text(e.key);
  }
});

// The buttons repeat while held, and leave the phone's keyboard open.
$('term-keys').addEventListener('pointerdown', (e) => {
  const b = e.target.closest('button');
  if (!b) return;
  e.preventDefault();
  deps.buzz();
  field.finish();
  if (b.dataset.mod) {
    hold(b.dataset.mod, b.getAttribute('aria-pressed') !== 'true');
    return;
  }
  const go = () => (b.dataset.k ? press(b.dataset.k) : text(b.textContent));
  go();
  let again;
  const later = setTimeout(() => (again = setInterval(go, 90)), 420);
  const end = () => {
    clearTimeout(later);
    clearInterval(again);
    for (const t of ['pointerup', 'pointercancel', 'pointerleave']) b.removeEventListener(t, end);
  };
  for (const t of ['pointerup', 'pointercancel', 'pointerleave']) b.addEventListener(t, end);
});

// A tap brings the keyboard, a drag scrolls. A program that fills the screen
// has nothing to scroll, so it gets the arrow keys.
let y = null;
let dragged = false;
const screen = $('term-screen');
screen.addEventListener('touchstart', (e) => {
  y = e.touches[0].clientY;
  dragged = false;
}, { passive: true });
screen.addEventListener('touchmove', (e) => {
  if (y === null || !term) return;
  const line = screen.clientHeight / term.rows;
  const lines = Math.trunc((y - e.touches[0].clientY) / line);
  if (!lines) return;
  dragged = true;
  y -= lines * line;
  if (term.buffer.active.type === 'alternate') for (let i = 0; i < Math.abs(lines); i++) press(lines > 0 ? 'down' : 'up');
  else term.scrollLines(lines);
}, { passive: true });
screen.addEventListener('click', () => {
  if (!dragged && !term?.hasSelection()) input.focus();
});

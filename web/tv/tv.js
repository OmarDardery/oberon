// Oberon home screen. The daemon starts a kiosk browser on this page with
// a one-time boot token in the URL fragment. Remote keys arrive as real key presses
// through Umbriel's virtual keyboard, so navigation is ordinary keydown
// handling: arrows move, Enter opens, the Menu key opens options, Escape
// (the remote's Back) closes whatever is open.
import { esc } from '../icons.js';
import { appIcon, jobText, jobWatcher, storeIcon, tileFor } from '../jobs.js';
import { qrSVG } from '../qr.js';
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

function toast(text, good = false) {
  const t = $('toast');
  t.textContent = text;
  t.classList.toggle('good', good);
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), good ? 5000 : 9000);
}

function connect() {
  const es = new EventSource('/api/events?token=' + encodeURIComponent(token));
  es.addEventListener('state', (e) => {
    const homes = state?.homes;
    state = JSON.parse(e.data);
    render();
    if (homes !== undefined && state.homes !== homes) backToTiles();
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
    ${appIcon(a, token)}<div class="name">${esc(a.name)}</div><span class="dot" hidden></span></div>`;
}

function syncRow(el, list, row) {
  const ids = list.map((a) => `${a.id}:${a.name}:${a.picture}`).join(',');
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
      state.store
        ? '<p class="empty">No apps yet. Choose “Get apps” at the top, or add a website from the phone remote’s Apps tab.</p>'
        : '<p class="empty">No apps yet. Add some to <code>programs.oberon.apps</code> in your NixOS config, or add a website from the phone remote’s Apps tab.</p>';
  } else {
    syncRow(tiles, all, 'apps');
  }
  const running = all.filter((a) => a.running);
  $('row-running').hidden = running.length === 0;
  syncRow($('running'), running, 'running');

  $('store-open').hidden = !state.store;
  // On a whole Oberon system the settings menu has the style too.
  $('settings').hidden = !state.store;
  $('style').hidden = !!state.store;
  $('restart').hidden = !state.store?.restart;
  watchJob(state.store?.job);
  if (!$('store').hidden) markInstalled();

  // Keep focus on something that still exists.
  if (!$('store').hidden) {
    // The store looks after its own.
  } else if (!focusedEl()) {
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

  paintHub(state.store?.github);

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

const focusedEl = () => document.querySelector(`[data-key="${CSS.escape(focusKey || '')}"]`);

function navEls() {
  const layer = $('store').hidden ? $('home') : $('store');
  return [...layer.querySelectorAll('.nav')].filter((el) => el.offsetParent !== null);
}

function paintFocus() {
  for (const el of navEls()) {
    const on = keyOf(el) === focusKey;
    el.classList.toggle('focused', on);
    if (on && !el.closest('.actions')) el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }
  if (focusKey === 'store:q' && !$('store').hidden) $('store-q').focus();
  else $('store-q').blur();
  const el = focusedEl();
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
  if (el.dataset.pkg) return showStoreApp(found.find((a) => a.id === el.dataset.pkg));
  if (el.dataset.cat !== undefined) return searchStore('', el.dataset.cat);
  switch (el.dataset.act) {
    case 'store':
      return openStore();
    case 'store-close':
      return closeStore();
    case 'restart':
      return power('Restart', 'restart');
    case 'settings':
      return showMenu('Settings', [
        { label: 'Style', run: openStyleMenu },
        { label: 'Wi-Fi', run: openWiFi },
        state.store.source
          ? { label: 'Sync with GitHub', run: syncNow }
          : { label: 'Look for updates', run: () => change('To update Oberon and your apps', 'update') },
        { label: 'Setup on GitHub', run: openHubMenu },
        { label: 'Restart', run: () => power('Restart', 'restart') },
        { label: 'Turn off', run: () => power('Turn off', 'poweroff') },
        { label: 'Back', run: () => {} },
      ]);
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
  if (a.installed && state.store) items.push({ label: 'Remove this app', danger: true, run: () => removeApp(a) });
  items.push({ label: 'Cancel', run: () => {} });
  const from = a.shortcut ? 'A website added here' : a.installed ? 'Added on this TV' : 'From the Nix config';
  showMenu(a.name, items, 0, state.store ? `<p>${from}</p>` : '');
}

// Choosing a repository takes some typing, so that is in the remote.
function openHubMenu() {
  const { source: s, github: hub, back, failed } = state.store;
  const items = [];
  if (s) items.push({ label: 'Sync now', run: syncNow });
  if (back) items.push({ label: 'Go back to the version before', run: () => change('To go back', 'back') });
  if (hub.canSignIn && !hub.user) items.push({ label: 'Sign in to GitHub', run: () => askPIN('To sign in to GitHub', async (pin) => { await api('/api/store/signin', { pin }); signing = pin; }) });
  items.push({ label: 'Close', run: () => {} });
  const lost = back ? '<p class="note">Going back doesn’t bring back apps, websites and looks that moved from the TV into the config with the newest change.</p>' : '';
  const from = s ? `<p>${esc(s.owner)}/${esc(s.name)}, commit ${esc(s.commit.slice(0, 7))}</p>` : '<p>This TV’s config is on its own disk. To take it from a repository on GitHub, open the remote on your phone: Settings, then Setup on GitHub.</p>';
  showMenu('Setup on GitHub', items, 0, from + lost + (hub.user ? `<p>Signed in as ${esc(hub.user)}</p>` : '') + (failed || hub.error ? `<p class="note">${esc(failed || hub.error)}</p>` : ''));
}

let signing = ''; // the PIN, while a code for GitHub is on the screen

function paintHub(hub) {
  if (signing && hub?.user) {
    signing = '';
    toast(`Signed in to GitHub as ${hub.user}.`, true);
  } else if (signing && hub?.error) {
    signing = '';
    toast(hub.error);
  }
  const on = !!signing && !!hub?.code;
  if (on && $('hub-code').textContent !== hub.code) {
    $('hub-code').textContent = hub.code;
    $('hub-url').textContent = hub.url.replace('https://', '');
    $('hub-qr').innerHTML = qrSVG(hub.url, 'QR code for GitHub');
  }
  $('hub').hidden = !on;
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

function showMenu(title, items, index = 0, text = '') {
  menu = { items, index };
  $('menu-title').textContent = title;
  $('menu-text').innerHTML = text;
  $('menu-text').hidden = !text;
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

// ---------- App store ----------

let found = []; // the apps in the list
let foundAll = 0; // how many there are in all
let search = { q: '', cat: '' };
let searchTimer;

function openStore() {
  $('store').hidden = false;
  $('store-q').value = '';
  searchStore('', '').then(() => {
    focusKey = found.length ? 'pkg:' + found[0].id : 'store:q';
    paintFocus();
  });
}

function closeStore() {
  $('store').hidden = true;
  focusKey = 'act:store';
  render();
}

// Home leaves whatever covers the tiles.
function backToTiles() {
  if (menu) closeMenu();
  if (pin) closePIN();
  if (!$('store').hidden) closeStore();
}

async function searchStore(q, cat, more = false) {
  const mine = (search = { q, cat });
  if (!q) $('store-q').value = '';
  const offset = more ? found.length : 0;
  let r;
  try {
    r = await api(`/api/store?q=${encodeURIComponent(q)}&category=${encodeURIComponent(cat)}&offset=${offset}`);
  } catch (err) {
    return toast(err.message);
  }
  if (search !== mine) return; // a newer search is on its way
  found = more ? found.concat(r.apps) : r.apps;
  foundAll = r.total;
  $('store-cats').innerHTML = [['', 'Good on a TV'], ...r.categories.map((c) => [c, c])]
    .map(([id, name]) => `<button class="act nav${!q && id === cat ? ' on' : ''}" data-cat="${esc(id)}" data-key="cat:${esc(id)}">${esc(name)}</button>`)
    .join('');
  const cards = r.apps
    .map(
      (a) => `<div class="app-card nav" role="button" data-pkg="${esc(a.id)}" data-key="pkg:${esc(a.id)}">
        <div class="ic">${storeIcon(a, token)}</div><div><b>${esc(a.name)}</b><small></small></div></div>`,
    )
    .join('');
  if (more) $('store-list').insertAdjacentHTML('beforeend', cards);
  else {
    $('store-list').innerHTML = cards;
    $('store-list').scrollTop = 0;
  }
  $('store-empty').hidden = found.length > 0;
  $('store-empty').textContent = `Nothing found for “${q}”.`;
  markInstalled();
  if (!navEls().some((el) => keyOf(el) === focusKey)) focusKey = 'store:q';
  paintFocus();
}

const tileOf = (a) => tileFor(state, a);

function markInstalled() {
  for (const el of $('store-list').children) {
    const a = found.find((f) => f.id === el.dataset.pkg);
    const small = el.querySelector('small');
    const have = !!tileOf(a);
    small.textContent = have ? 'Installed' : a.summary || '';
    small.classList.toggle('have', have);
  }
}

function showStoreApp(a) {
  if (!a) return;
  const tile = tileOf(a);
  const items = tile
    ? [
        { label: 'Open', run: () => open(tile.id) },
        ...(tile.installed ? [{ label: 'Remove this app', danger: true, run: () => removeApp(tile) }] : []),
      ]
    : a.config
      ? []
      : [{ label: a.unfree ? 'Accept its licence and install' : 'Install', run: () => installApp(a) }];
  items.push({ label: 'Back', run: () => {} });
  const note = a.config && !tile
    ? `<p class="note">This app changes the system itself, so it goes into the Nix config:</p><pre>${esc(a.config)}</pre>`
    : a.unfree
    ? '<p class="note">This app is proprietary: its maker’s licence limits what you may do with it, and nobody else can check what it does.</p>'
    : '';
  showMenu('', items, 0, `${storeIcon(a, token)}<h3>${esc(a.name)}</h3><p>${esc(a.summary || '')}</p>${note}`);
}

// change asks for the PIN and starts a change of the system or its apps.
const change = (what, action, body = {}) => askPIN(what, (pin) => api('/api/store/' + action, { ...body, pin }));
const syncNow = () => change('To sync with GitHub', 'update');
const installApp = (a) => change(`To install ${a.name}`, 'install', { package: a.id, unfree: !!a.unfree });
const removeApp = (tile) => change(`To remove ${tile.name}`, 'remove', { app: tile.id });

const watchJob = jobWatcher($('job'), (j) => {
  toast(jobText(j), j.phase === 'done');
});

function power(label, path) {
  showMenu(`${label} the TV?`, [
    { label: `${label} now`, run: () => act('That didn’t work', () => api(`/api/store/${path}`, {})) },
    { label: 'Not now', run: () => {} },
  ]);
}

// ---------- Wi-Fi ----------

async function openWiFi() {
  toast('Looking for networks…', true);
  let net;
  try {
    net = await api('/api/network');
  } catch (err) {
    return toast(err.message);
  }
  $('toast').hidden = true;
  const now = net.wired ? 'Connected by cable.' : net.wifi ? `Connected to ${net.wifi}.` : 'Not connected.';
  const items = net.networks.slice(0, 7).map((n) => ({
    label: n.ssid,
    on: n.inUse,
    run: () =>
      n.open
        ? act('Couldn’t join', () => join(n.ssid, ''))
        : ask(`Password for ${n.ssid}`, (password) => join(n.ssid, password)),
  }));
  if (!net.hasWifi) items.push({ label: 'No Wi-Fi card found', run: () => {} });
  items.push({ label: 'Search again', run: openWiFi }, { label: 'Back', run: () => {} });
  showMenu('Wi-Fi', items, 0, `<p class="note">${esc(now)}</p>`);
}

async function join(ssid, password) {
  toast(`Joining ${ssid}…`, true);
  await api('/api/network', { ssid, password });
  toast(`Connected to ${ssid}.`, true);
}

// A line of text from the person, typed on a keyboard or the phone.
let asking = null;

function ask(title, send) {
  asking = send;
  $('ask-title').textContent = title;
  $('ask-error').textContent = '';
  $('ask-in').value = '';
  $('ask').hidden = false;
  $('ask-in').focus();
}

$('ask-form').onsubmit = async (e) => {
  e.preventDefault();
  $('ask-in').disabled = true;
  try {
    await asking($('ask-in').value);
    $('ask').hidden = true;
  } catch (err) {
    $('ask-error').textContent = err.message;
  }
  $('ask-in').disabled = false;
  $('ask-in').focus();
};

// ---------- PIN ----------

let pin = null; // { digits, index, send }
const PAD = ['1', '2', '3', '4', '5', '6', '7', '8', '9', '⌫', '0', 'OK'];

function askPIN(what, send) {
  if (state?.store && !state.store.pinSet) {
    toast('No PIN is set yet. On the TV’s own command line, run: sudo oberon store set-pin');
    return;
  }
  pin = { digits: '', index: 4, send, busy: false };
  $('pin-what').textContent = what;
  $('pin-error').textContent = '';
  $('pin-pad').innerHTML = PAD.map((k, i) => `<button data-pad="${i}"${k === '⌫' ? ' aria-label="Delete"' : ''}>${k}</button>`).join('');
  $('pin').hidden = false;
  paintPIN();
}

function paintPIN() {
  $('pin-dots').innerHTML = '<i></i>'.repeat(pin.digits.length);
  [...$('pin-pad').children].forEach((b, i) => b.classList.toggle('focused', i === pin.index));
}

function closePIN() {
  pin = null;
  $('pin').hidden = true;
}

async function pressPad(k) {
  if (!pin || pin.busy) return;
  if (k === '⌫') pin.digits = pin.digits.slice(0, -1);
  else if (k !== 'OK') pin.digits = (pin.digits + k).slice(0, 8);
  else if (pin.digits.length >= 4) {
    const mine = pin;
    pin.busy = true;
    try {
      await pin.send(pin.digits);
      if (pin === mine) closePIN();
      return;
    } catch (err) {
      if (pin !== mine) return;
      pin.busy = false;
      pin.digits = '';
      $('pin-error').textContent = err.message;
    }
  } else $('pin-error').textContent = 'The PIN has 4 to 8 digits.';
  paintPIN();
}

function pinKey(e, dir) {
  e.preventDefault();
  if (/^[0-9]$/.test(e.key)) return pressPad(e.key);
  if (e.key === 'Backspace') return pressPad('⌫');
  if (e.key === 'Escape') return closePIN();
  if (e.key === 'Enter' || e.key === ' ') {
    // Someone who types the digits means OK, not the button in the middle.
    return pressPad(pin.typed ? 'OK' : PAD[pin.index]);
  }
  if (!dir) return;
  pin.typed = false;
  const [r, c] = [Math.floor(pin.index / 3), pin.index % 3];
  pin.index = { left: r * 3 + Math.max(0, c - 1), right: r * 3 + Math.min(2, c + 1), up: Math.max(0, r - 1) * 3 + c, down: Math.min(3, r + 1) * 3 + c }[dir];
  paintPIN();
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
  if (!$('hub').hidden) {
    e.preventDefault();
    if (e.key === 'Escape') {
      act('Couldn’t cancel it', () => api('/api/store/signin-stop', { pin: signing }));
      signing = '';
      $('hub').hidden = true;
    }
    return;
  }
  const dir = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }[e.key];
  if (!$('ask').hidden) {
    if (e.key === 'Escape') $('ask').hidden = true;
    return;
  }
  if (pin) {
    if (/^[0-9]$/.test(e.key)) pin.typed = true;
    return pinKey(e, dir);
  }
  if (menu) {
    e.preventDefault();
    if (dir === 'up') menu.index = (menu.index + menu.items.length - 1) % menu.items.length;
    else if (dir === 'down') menu.index = (menu.index + 1) % menu.items.length;
    else if (e.key === 'Enter' || e.key === ' ') return runMenu(menu.index);
    else if (e.key === 'Escape' || e.key === 'ContextMenu' || e.key === 'Backspace') return closeMenu();
    paintMenu();
    return;
  }
  if (!$('store').hidden && storeKey(e, dir)) return;
  const focused = focusedEl();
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

// Keys that mean something else in the store. It returns true when the key is
// dealt with, or belongs to the search field.
function storeKey(e, dir) {
  if (e.key === 'Escape') {
    e.preventDefault();
    if (search.q || search.cat) searchStore('', '');
    else closeStore();
    return true;
  }
  const typing = focusKey === 'store:q';
  if (e.ctrlKey || e.altKey || e.metaKey) return false;
  if (e.key.length === 1 && (typing || e.key !== ' ')) {
    // Typing anywhere searches; the letter goes into the field.
    focusKey = 'store:q';
    paintFocus();
    return true;
  }
  if (!typing) {
    const cards = $('store-list').children;
    const at = [...cards].findIndex((el) => keyOf(el) === focusKey);
    if (dir === 'down' && at >= cards.length - 6 && found.length < foundAll) searchStore(search.q, search.cat, true);
    return false;
  }
  const f = $('store-q');
  if (e.key === 'Enter') {
    e.preventDefault();
    if (found.length) focusKey = 'pkg:' + found[0].id;
    paintFocus();
    return true;
  }
  // Left and right move in the text first.
  if (dir === 'left') return f.selectionStart > 0;
  if (dir === 'right') return f.selectionEnd < f.value.length;
  return !dir;
}

$('store-q').addEventListener('input', () => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => searchStore($('store-q').value.trim(), ''), 200);
});

document.addEventListener('click', (e) => {
  const pad = e.target.closest('[data-pad]');
  if (pad) return pressPad(PAD[Number(pad.dataset.pad)]);
  if (!$('ask').hidden) return e.target.closest('.card') ? undefined : ($('ask').hidden = true);
  if (pin) return e.target.closest('.pin-card') ? undefined : closePIN();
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

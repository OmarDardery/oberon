// The remote's app store: search, install with the PIN, remove, update.
import { esc } from './icons.js';
import { jobText, jobWatcher, running, storeIcon, tileFor } from './jobs.js';

const $ = (id) => document.getElementById(id);

let api;
let getToken;
let toast;
let openApp;
let state = null; // the TV's state
let found = [];
let total = 0;
let search = { q: '', cat: '' };
let timer;
let watch;

export function initStore(deps) {
  ({ api, getToken, toast, openApp } = deps);
  watch = jobWatcher($('job'), (j) => {
    toast(jobText(j), j.phase === 'done' ? 3500 : 9000);
  });
}

export function storeChanged(s) {
  state = s;
  $('store-open').hidden = $('system').hidden = !s.store;
  if (!s.store) return;
  watch(s.store.job);
  const busy = running(s.store.job);
  $('update').disabled = busy;
  const repo = s.store.source;
  $('update').textContent = busy && ['update', 'sync'].includes(s.store.job.kind) ? 'Working…' : repo ? 'Sync now' : 'Look for updates';
  $('update-note').textContent = s.store.restart
    ? 'An update is ready. Restart the TV to use it.'
    : repo
      ? 'The TV’s system and its versions come from the config on GitHub.'
      : 'New versions of Oberon and your apps. The TV goes on working meanwhile.';
  $('restart').classList.toggle('primary', s.store.restart);
  if (!$('store').hidden) mark();
}

const tileOf = (a) => tileFor(state, a);

function mark() {
  const busy = running(state?.store?.job);
  for (const li of $('store-list').children) {
    const a = found.find((f) => f.id === li.dataset.pkg);
    const b = li.querySelector('button');
    const have = !!tileOf(a);
    b.textContent = have ? 'Open' : 'Install';
    b.disabled = busy && !have;
  }
}

async function load(q, cat, more = false) {
  const mine = (search = { q, cat });
  let r;
  try {
    r = await api(`/api/store?q=${encodeURIComponent(q)}&category=${encodeURIComponent(cat)}&offset=${more ? found.length : 0}`);
  } catch (e) {
    return toast(e.message);
  }
  if (search !== mine) return;
  found = more ? found.concat(r.apps) : r.apps;
  total = r.total;
  $('store-cats').innerHTML = [['', 'Good on a TV'], ...r.categories.map((c) => [c, c])]
    .map(([id, name]) => `<button class="btn" role="radio" aria-checked="${!q && id === cat}" data-cat="${esc(id)}">${esc(name)}</button>`)
    .join('');
  const rows = r.apps
    .map(
      (a) => `<li class="app" data-pkg="${esc(a.id)}"><div class="ic">${storeIcon(a, getToken())}</div>
        <div><div class="nm">${esc(a.name)}</div><div class="st">${esc(a.summary || '')}</div></div>
        <div class="acts"><button class="btn">Install</button></div></li>`,
    )
    .join('');
  if (more) $('store-list').insertAdjacentHTML('beforeend', rows);
  else $('store-list').innerHTML = rows;
  $('store-more').hidden = found.length >= total;
  $('store-none').hidden = total > 0;
  mark();
}

$('store-open').onclick = () => {
  $('store').hidden = false;
  $('store-q').value = '';
  load('', '');
};
$('store-close').onclick = () => ($('store').hidden = true);
$('store-more').onclick = () => load(search.q, search.cat, true);
$('store-cats').onclick = (e) => {
  const b = e.target.closest('[data-cat]');
  if (!b) return;
  $('store-q').value = '';
  load('', b.dataset.cat);
};
$('store-q').oninput = () => {
  clearTimeout(timer);
  timer = setTimeout(() => load($('store-q').value.trim(), ''), 250);
};
$('store-list').onclick = (e) => {
  const li = e.target.closest('.app');
  if (!li || !e.target.closest('button')) return;
  const a = found.find((f) => f.id === li.dataset.pkg);
  const tile = tileOf(a);
  if (tile) return openApp(tile.id);
  if (a.config) return alert(`${a.name} changes the system itself, so it can’t be added from here. Add this to the TV’s Nix config:\n\n${a.config}`);
  ask({
    title: `Install ${a.name}?`,
    text: a.unfree
      ? 'This app is proprietary: its maker’s licence limits what you may do with it, and nobody else can check what it does. Installing it accepts that licence.'
      : a.summary || '',
    ok: 'Install',
    send: (pin) => api('/api/store/install', { package: a.id, unfree: !!a.unfree, pin }),
  });
};

export function removeApp(a) {
  ask({ title: `Remove ${a.name}?`, text: 'What you set up in it stays on the TV, in case you install it again.', ok: 'Remove', send: (pin) => api('/api/store/remove', { app: a.id, pin }) });
}

// update fetches the newest config from GitHub, or newer versions.
export function update() {
  const q = state.store.source
    ? { title: 'Sync with GitHub?', text: 'The TV builds the newest config and switches to it. Apps that are open may close.', ok: 'Sync' }
    : { title: 'Look for updates?', text: 'The TV downloads them now and uses them after its next restart.', ok: 'Update' };
  ask({ ...q, send: (pin) => api('/api/store/update', { pin }) });
}
$('update').onclick = update;
$('restart').onclick = async () => {
  if (!confirm('Restart the TV now?')) return;
  try {
    await api('/api/store/restart', {});
    toast('Restarting…');
  } catch (e) {
    toast(e.message);
  }
};

// ---------- PIN ----------
//
// The PIN stays in this page's memory for ten minutes, so several apps in a
// row need it once.

let known = { pin: '', until: 0 };
let asking = null;

// ask shows a question with the PIN, and sends the answer. With quiet it only
// asks when the PIN isn't known, for what changes nothing on the TV.
export async function ask(q) {
  if (!state.store.pinSet) {
    toast('No PIN is set yet. On the TV’s own command line, run: sudo oberon store set-pin', 9000);
    return;
  }
  if (q.quiet && Date.now() < known.until) {
    try {
      return await q.send(known.pin);
    } catch (e) {
      return toast(e.message, 9000);
    }
  }
  asking = q;
  $('pin-title').textContent = q.title;
  $('pin-text').textContent = q.text;
  $('pin-go').textContent = q.ok;
  $('pin-go').classList.toggle('danger', q.ok === 'Remove');
  $('pin-msg').textContent = '';
  const have = Date.now() < known.until;
  $('pin-row').hidden = have;
  $('pin-in').value = have ? known.pin : '';
  $('pin').hidden = false;
  if (!have) $('pin-in').focus();
}

$('pin-cancel').onclick = () => ($('pin').hidden = true);
$('pin-form').onsubmit = async (e) => {
  e.preventDefault();
  const pin = $('pin-in').value;
  if (!/^\d{4,8}$/.test(pin)) {
    $('pin-msg').textContent = 'The PIN has 4 to 8 digits.';
    return;
  }
  $('pin-go').disabled = true;
  try {
    await asking.send(pin);
    known = { pin, until: Date.now() + 10 * 60e3 };
    $('pin').hidden = true;
  } catch (err) {
    known = { pin: '', until: 0 };
    $('pin-row').hidden = false;
    $('pin-in').value = '';
    $('pin-msg').textContent = err.message;
  }
  $('pin-go').disabled = false;
};

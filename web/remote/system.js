// The remote's settings for the TV's system: a config on GitHub,
// environment variables, and a backup.
import { esc } from './icons.js';
import { running } from './jobs.js';
import { ask, update } from './store.js';

const $ = (id) => document.getElementById(id);

let api;
let toast;
let state = null;
let view = 'start'; // of the GitHub sheet: start, choose, key, found or exported
let useKey = false; // read the repository with the TV's key
let typed = '';
let looked = null;
let made = null; // the export
let output = '';
let repos = null; // null until GitHub said which there are
let asked = false; // or somebody was asked for the PIN and gave none
let drawn = '';

export function initSystem(deps) {
  ({ api, toast } = deps);
}

const commit = (s) => `${s.commit.slice(0, 7)}, ${new Date(s.date * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })}`;

export function systemChanged(s) {
  state = s;
  if (!s.store) return;
  const src = s.store.source;
  $('repo-now').textContent = src ? `${src.owner}/${src.name}` : 'Off';
  if ($('repo').hidden) return;
  const hub = s.store.github;
  if (hub.user && view === 'choose' && !asked && !useKey) loadRepos();
  // Draw again only when something here is different, so nothing moves under a
  // finger or a cursor.
  const { job } = s.store;
  const now = JSON.stringify([src, hub, s.store.back, s.store.local, s.store.failed, job?.id, job?.phase, view]);
  if (now !== drawn) draw(now);
}

const post = (what, body = {}) => (pin) => api('/api/store/' + what, { ...body, pin });
// quiet asks for the PIN only when it isn't known yet.
const quiet = (title, text, send) => ask({ title, text, ok: 'Continue', quiet: true, send });

const appName = (id) => state.apps.find((a) => a.id === id)?.name || id;

const button = (what, text, more = '') => `<button class="btn wide${more}" data-do="${what}"${running(state.store.job) && !/^(copy|close|export|save|start)/.test(what) ? ' disabled' : ''}>${text}</button>`;
const copyBox = (text) => `<div class="copy"><code>${esc(text)}</code><button class="btn" data-copy="${esc(text)}">Copy</button></div>`;
const label = (o) => o.replace('nixosConfigurations.', '').replace(/^nixosModules\.(.*)/, 'the module “$1”');

function draw(now = '') {
  drawn = now;
  const st = state.store;
  const src = st.source;
  const failed = st.job?.phase === 'failed' && ['connect', 'sync', 'disconnect', 'back'].includes(st.job.kind) ? st.job : null;
  const why = failed?.error || st.failed;
  const parts = [why && `<div class="warn" role="alert"><p>${esc(why)}</p></div>`];
  if (view === 'choose') parts.push(...choose(st.github));
  else if (view === 'key') parts.push(...key(st.github));
  else if (view === 'found' && looked) parts.push(...found());
  else if (view === 'exported' && made) parts.push(...exported(src));
  else if (src) {
    parts.push(
      `<div class="card"><b>${esc(src.owner)}/${esc(src.name)}</b><span>${src.ref ? `branch ${esc(src.ref)}, ` : ''}${esc(label(src.output || ''))}</span><span>Commit ${esc(commit(src))}</span></div>`,
      '<p class="muted small">Push to the repository, then sync. The TV builds the new config first, and goes back by itself when it doesn’t work. With automatic updates on, it also looks every night.</p>',
      button('sync', 'Sync now', ' primary'),
      st.back && button('back', 'Go back to the version before'),
      button('choose', 'Use another repository or sign-in'),
      st.local && button('disconnect', 'Stop using GitHub'),
      '<p class="muted small">Apps, websites and the look that you add on the TV or here aren’t in the repository until you export them.</p>',
      button('export', 'Export what you added'),
    );
  } else {
    parts.push(
      '<p class="muted">You don’t need this to use the TV. It keeps the TV’s setup in a repository on GitHub, and the TV follows what is there. The repository can stay private.</p>',
      '<p class="muted small">No repository yet? The export writes one from this TV: its apps, websites, look and settings. You don’t have to know Nix.</p>',
      button('export', 'Export this TV’s setup'),
      button('choose', 'Choose a repository', ' primary'),
      st.back && button('back', 'Go back to the version before'),
    );
  }
  $('repo-body').innerHTML = parts.filter(Boolean).join('');
}

function choose(hub) {
  const field = `<form class="inline" data-form="look"><input name="repo" type="text" value="${esc(typed)}" placeholder="OWNER/NAME" aria-label="The repository, as OWNER/NAME" autocapitalize="none" autocomplete="off" autocorrect="off" spellcheck="false"><button class="btn">Look</button></form>`;
  if (hub.code) {
    return [
      '<p class="muted">Copy the code, open GitHub, and paste it there. The TV may then read the files of the repositories that you pick, and nothing else.</p>',
      `<div class="code-show">${esc(hub.code)}</div>`,
      `<div class="pair"><button class="btn" data-copy="${esc(hub.code)}">Copy the code</button><a class="btn primary" href="${esc(hub.url)}" target="_blank" rel="noopener">Open GitHub</a></div>`,
      button('signin-stop', 'Cancel'),
    ];
  }
  const signed = hub.user && !useKey;
  return [
    hub.error && `<div class="warn" role="alert"><p>${esc(hub.error)}</p></div>`,
    signed && `<p class="muted">Signed in to GitHub as <b>${esc(hub.user)}</b>.</p>`,
    signed && repos?.length > 0 && `<div class="picks">${repos.map((r) => `<button class="btn wide row-link" data-repo="${esc(r.name)}"><span>${esc(r.name)}</span><span class="val">${r.private ? 'private' : ''}</span></button>`).join('')}</div>`,
    signed && repos?.length === 0 && '<p class="muted small">No repository is picked for this app yet.</p>',
    signed && `<div class="pair">${hub.pick ? `<a class="btn" href="${esc(hub.pick)}" target="_blank" rel="noopener">Pick repositories</a>` : ''}<button class="btn" data-do="repos">Look again</button></div>`,
    `<p class="muted small">${signed ? 'Or type its name:' : 'The repository’s name, for example me/my-tv. For a branch, write me/my-tv/branch.'}</p>`,
    field,
    useKey && '<p class="muted small">The TV reads it with its key.</p>',
    !signed && !useKey && '<p class="muted small">A public repository needs nothing more. For a private one:</p>',
    !signed && !useKey && hub.canSignIn && button('signin', 'Sign in to GitHub'),
    !signed && button('key', useKey ? 'Show the key' : 'Use a key instead'),
    signed && button('signout', 'Sign out of GitHub'),
    button('start', 'Cancel'),
  ];
}

function key(hub) {
  const name = /^[\w-]+\/[\w.-]+$/.test(typed) ? typed : '';
  return [
    '<p class="muted">This is the TV’s public key, so it is no secret. On GitHub, open the repository’s Settings, then Deploy keys, then Add deploy key. Paste it and leave “Allow write access” off.</p>',
    hub.key ? copyBox(hub.key) : '<p class="muted small">Making a key…</p>',
    name && `<a class="btn wide" href="https://github.com/${esc(name)}/settings/keys/new" target="_blank" rel="noopener">Open those settings</a>`,
    button('key-done', 'Done', ' primary'),
    button('no-key', 'Sign in instead'),
  ];
}

function found() {
  const many = looked.outputs.length > 1;
  return [
    `<div class="card"><b>${esc(looked.repo)}</b>${looked.ref ? `<span>branch ${esc(looked.ref)}</span>` : ''}<span>Newest commit ${esc(commit(looked))}</span>${many ? '' : `<span>${esc(label(output))}</span>`}</div>`,
    many && `<p class="muted small">It has several configurations. Which one is for this TV?</p><div class="chips" role="radiogroup" aria-label="Configuration">${looked.outputs.map((o) => `<button class="btn" role="radio" aria-checked="${o === output}" data-output="${esc(o)}">${esc(label(o))}</button>`).join('')}</div>`,
    button('connect', 'Use it on this TV', ' primary'),
    button('choose', 'Choose another'),
  ];
}

function exported(src) {
  const name = src && `<a href="https://github.com/${esc(src.owner)}/${esc(src.name)}" target="_blank" rel="noopener">${esc(src.owner)}/${esc(src.name)}</a>`;
  const steps = made.whole
    ? ['Unzip the file.', '<a href="https://github.com/new" target="_blank" rel="noopener">Make a repository on GitHub</a>. Private is fine. Choose “uploading an existing file” there and add the files.', 'Come back here and choose the repository.']
    : ['Unzip the file.', made.adds
      ? `In ${name || 'your config'}, put ${esc(made.files.join(' and '))} in the place of the old one. What was in it is still there.`
      : `Put ${esc(made.files.join(' and '))} into ${name || 'the folder of your config'}, and name ./tv.nix where your configuration.nix is named.`, src ? 'Sync now.' : 'Rebuild.'];
  return [
    `<div class="card"><b>${esc(made.name)}</b><span>${esc(made.files.join(', '))}</span></div>`,
    ...made.notes.map((n) => `<div class="warn"><p>${esc(n)}</p></div>`),
    `<ol class="muted">${steps.map((s) => `<li>${s}</li>`).join('')}</ol>`,
    made.whole && button('choose', 'Choose the repository', ' primary'),
    src && button('sync', 'Sync now', ' primary'),
    button('save', 'Save the file again'),
    button('start', 'Back'),
  ];
}

function save(name, blob) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 60e3);
}

async function look(name) {
  typed = name;
  await quiet('Read a repository', `The TV reads ${name} and changes nothing.`, async (pin) => {
    toast(`Reading ${name}…`, 60000);
    try {
      looked = await post('look', { repo: name, key: useKey })(pin);
    } catch (e) {
      $('toast').hidden = true;
      throw e;
    }
    $('toast').hidden = true;
    output = looked.best;
    view = 'found';
    draw();
  });
}

function loadRepos() {
  asked = true;
  quiet('Your repositories', 'The TV asks GitHub which ones it may read.', async (pin) => {
    repos = await post('repos')(pin);
    draw();
  });
}

const DO = {
  start: () => show('start'),
  export: () => ask({
    title: 'Export the setup?', text: 'You get a zip with a few small files. Passwords, variables and the Wi-Fi aren’t in it.', ok: 'Export',
    send: async (pin) => {
      made = await api('/api/export', { pin });
      show('exported');
      DO.save();
    },
  }),
  save: () => save(made.name, new Blob([Uint8Array.from(atob(made.zip), (c) => c.charCodeAt(0))], { type: 'application/zip' })),
  choose() {
    show('choose');
    if (state.store.github.user && !useKey) loadRepos();
  },
  repos: loadRepos,
  sync: update,
  back: () => ask({ title: 'Go back?', text: 'The TV switches to the config and the system from before the newest change. Apps, websites and looks that moved from the TV into the config with that change don’t come back. Doing it twice undoes the change of system.', ok: 'Go back', send: post('back') }),
  disconnect: () => ask({ title: 'Stop using GitHub?', text: 'The TV goes back to the config on its own disk, the one it had before. Apps and websites that are only in the repository leave the TV. The repository stays as it is.', ok: 'Stop using it', send: post('disconnect') }),
  signin: () => quiet('Sign in to GitHub', 'You get a code to type on GitHub.', post('signin')),
  'signin-stop': () => quiet('Cancel signing in', '', post('signin-stop')),
  signout: () => ask({ title: 'Sign out of GitHub?', text: 'The TV forgets the sign-in and can’t sync a private repository any more. To take the app’s access away too, remove it on GitHub.', ok: 'Sign out', send: async (pin) => { await post('signout')(pin); repos = null; asked = false; } }),
  key() {
    show('key');
    if (!state.store.github.key) quiet('A key for GitHub', 'The TV makes a key of its own.', post('deploy-key'));
  },
  'key-done'() { useKey = true; show('choose'); },
  'no-key'() { useKey = false; show('choose'); },
  connect: () => ask({
    title: `Use ${looked.repo}?`,
    text: 'Whoever can change this repository controls this TV. Its disks, the start menu and the user for repairs stay as they are. The config on the TV is kept, so you can go back.',
    ok: 'Use it',
    send: async (pin) => {
      await post('connect', { repo: looked.repo + (looked.ref ? '/' + looked.ref : ''), key: useKey, output, commit: looked.commit })(pin);
      show('start');
    },
  }),
};

function show(v) {
  view = v;
  draw();
}

// Browsers offer the clipboard only over HTTPS.
function copy(text) {
  if (window.isSecureContext && navigator.clipboard) return navigator.clipboard.writeText(text);
  const t = document.createElement('textarea');
  t.value = text;
  t.style.cssText = 'position:fixed;opacity:0';
  document.body.append(t);
  t.select();
  const ok = document.execCommand('copy');
  t.remove();
  return ok ? Promise.resolve() : Promise.reject(new Error('Copying didn’t work. Hold the text to select it.'));
}

$('repo-open').onclick = () => {
  $('repo').hidden = false;
  view = 'start';
  repos = null;
  asked = false;
  draw();
};
$('repo-close').onclick = () => ($('repo').hidden = true);
$('repo-body').onclick = (e) => {
  const b = e.target.closest('button');
  if (!b) return;
  if (b.dataset.do) DO[b.dataset.do]();
  else if (b.dataset.repo) look(b.dataset.repo);
  else if (b.dataset.output) {
    output = b.dataset.output;
    draw();
  } else if (b.dataset.copy) copy(b.dataset.copy).then(() => toast('Copied.'), (err) => toast(err.message));
};
$('repo-body').oninput = (e) => { if (e.target.name === 'repo') typed = e.target.value.trim(); };
$('repo-body').onsubmit = (e) => {
  e.preventDefault();
  if (typed) look(typed);
};

for (const e of document.querySelectorAll('.plain-http')) e.hidden = window.isSecureContext;

// ---------- Environment variables ----------

let vars = [];

async function loadVars() {
  try {
    vars = (await api('/api/env')) || [];
  } catch (e) {
    return toast(e.message);
  }
  $('vars').innerHTML = vars.map((v, i) => `<li><span><code>${esc(v.name)}</code><br><span class="muted small">${v.app ? esc(appName(v.app)) : 'All apps'}</span></span><button class="btn danger" data-i="${i}" aria-label="Remove ${esc(v.name)}">✕</button></li>`).join('');
}

$('env-open').onclick = () => {
  $('env').hidden = false;
  $('env-app').innerHTML = '<option value="">All apps</option>' + state.apps.map((a) => `<option value="${esc(a.id)}">${esc(a.name)}</option>`).join('');
  loadVars();
};
$('env-close').onclick = () => ($('env').hidden = true);
$('env-form').onsubmit = (e) => {
  e.preventDefault();
  const v = { app: $('env-app').value, name: $('env-name').value.trim(), value: $('env-value').value };
  if (!v.name || !v.value) return toast('It needs a name and a value.');
  ask({
    title: `Set ${v.name}?`, text: 'The app gets it when it starts the next time. The remote doesn’t show the value again.', ok: 'Set',
    send: async (pin) => {
      await api('/api/env', { ...v, pin });
      $('env-name').value = $('env-value').value = '';
      loadVars();
    },
  });
};
$('vars').onclick = (e) => {
  const v = vars[e.target.closest('[data-i]')?.dataset.i];
  if (!v) return;
  ask({ title: `Remove ${v.name}?`, text: '', ok: 'Remove', send: async (pin) => { await api('/api/env', { app: v.app, name: v.name, value: '', pin }); loadVars(); } });
};

// ---------- Backup ----------

$('backup-open').onclick = () => {
  $('backup').hidden = false;
  $('import-what').innerHTML = '';
};
$('backup-close').onclick = () => {
  $('backup').hidden = true;
  $('export').reset();
  $('import').reset();
};

$('export').onsubmit = (e) => {
  e.preventDefault();
  const password = $('export-pass').value;
  if (password.length < 8) return toast('The password needs at least 8 characters.');
  if (password !== $('export-again').value) return toast('The two passwords differ.');
  ask({
    title: 'Export a backup?', text: 'It holds the variables with their values, locked with the password that you typed.', ok: 'Export',
    send: async (pin) => {
      const res = await api('/api/backup', { pin, password });
      save(res.headers.get('Content-Disposition').match(/filename="?([^";]+)/)[1], await res.blob());
      $('export').reset();
      toast('Exported. Keep the file and its password.', 6000);
    },
  });
};

function restore(what, pin) {
  const form = new FormData();
  form.append('pin', pin);
  form.append('password', $('import-pass').value);
  form.append('file', $('import-file').files[0]);
  return api('/api/backup/' + what, form);
}

$('import').onchange = () => ($('import-what').innerHTML = '');
$('import').onsubmit = (e) => {
  e.preventDefault();
  if (!$('import-file').files.length) return toast('Choose the backup file.');
  $('import-what').innerHTML = '';
  ask({ title: 'Look into the backup', text: 'Nothing on the TV changes yet.', ok: 'Continue', quiet: true, send: async (pin) => showBackup(await restore('look', pin)) });
};

function showBackup(b) {
  const list = (title, items) => items.length ? `<h4>${title}</h4><ul>${items.map((i) => `<li>${i}</li>`).join('')}</ul>` : '';
  const news = b.vars.length || b.sites.length || b.scripts.some((s) => !s.config) || b.style || b.apps.some((a) => !a.have && !a.gone);
  $('import-what').innerHTML = `<div class="card"><b>${esc(b.host)}</b><span>${esc(new Date(b.made).toLocaleString())}</span>${b.repo ? `<span>Its config came from ${esc(b.repo)}. That isn’t in the file; choose it under Setup on GitHub.</span>` : ''}</div>`
    + list('Variables', b.vars.map((v) => `<code>${esc(v.name)}</code>${v.app ? ` for ${esc(appName(v.app))}` : ''}${v.replaces ? ', <b>replaces the one here</b>' : ''}`))
    + list('Apps', b.apps.map((a) => esc(a.name) + (a.gone ? ', not in nixpkgs any more' : a.have ? ', already here' : a.unfree ? ', proprietary; importing accepts its licence' : '')))
    + list('Websites', b.sites.map(esc))
    + list('Scripts', b.scripts.map((s) => esc(s.name) + (s.config ? ', left out; the config has another one of that name' : s.replaces ? ', <b>replaces the one here</b>' : '')))
    + (b.style ? '<h4>Style</h4><p class="muted small"><b>Replaces the style and wallpaper here.</b></p>' : '')
    + (news ? '<button class="btn wide primary" id="import-go">Import this</button>' : '<p class="muted small">Everything in it is on this TV already.</p>');
  $('toast').hidden = true;
  $('import-what').scrollIntoView({ block: 'nearest' });
  if (news) $('import-go').onclick = () => ask({
    title: 'Import the backup?', text: 'What isn’t in the file stays as it is.', ok: 'Import',
    send: async (pin) => {
      const done = await restore('import', pin);
      $('import').reset();
      $('import-what').innerHTML = '';
      toast(done.apps.some((a) => !a.have && !a.gone) ? 'Imported. The apps are being installed.' : 'Imported.', 6000);
    },
  });
}

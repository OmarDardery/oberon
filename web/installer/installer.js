// The installer's page. One question a screen; the answers go to the local
// installer service, which checks them again.
const $ = (id) => document.getElementById(id);

async function api(path, body) {
  const r = await fetch('/api/' + path, body === undefined ? {} : {
    method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Oberon': 'installer' }, body: JSON.stringify(body),
  });
  const data = await r.json();
  if (!r.ok) throw new Error(data.error || r.statusText);
  return data;
}

// el('div.small', {onclick}, 'text', node)
function el(what, attrs = {}, ...inside) {
  const [tag, ...classes] = what.split('.');
  const e = document.createElement(tag);
  if (classes.length) e.className = classes.join(' ');
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (v === true) e.setAttribute(k, '');
    else if (v !== false && v != null) e.setAttribute(k, v);
  }
  e.append(...inside.filter((i) => i != null && i !== false));
  return e;
}

const size = (n) => n >= 1e12 ? (n / 1e12).toFixed(n < 1e13 ? 1 : 0) + ' TB' : n >= 1e9 ? Math.round(n / 1e9) + ' GB' : Math.max(1, Math.round(n / 1e6)) + ' MB';
const sentence = (s) => s.charAt(0).toUpperCase() + s.slice(1) + (/[.!?”]$/.test(s) ? '' : '.');

const choices = await api('choices');
const a = { locale: '', keyboard: '', timezone: '', name: 'tv', pin: '', password: '', disk: '', erase: '' };
let again = ''; // the password a second time
let disks = [];
let word = ''; // typed to confirm

// A list to choose from, with a search field once it is long.
function picker(items, { chosen, onpick, search = 'Search', cls = '', focus = true }) {
  const list = el('div.list' + cls, { role: 'radiogroup' });
  const field = el('input', { type: 'search', placeholder: search, 'aria-label': search, autocomplete: 'off', spellcheck: 'false' });
  const plain = (s) => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
  const draw = () => {
    const q = plain(field.value.trim());
    const hits = items.filter((i) => !q || plain(i.name + ' ' + (i.also || '')).includes(q));
    list.replaceChildren(...hits.map((i) => el('button', {
      type: 'button', role: 'radio', 'aria-checked': String(i.id === chosen), dir: 'auto', 'data-id': i.id,
      onclick: () => {
        chosen = i.id;
        for (const b of list.children) b.setAttribute('aria-checked', String(b.dataset.id === chosen));
        onpick(i);
        ready();
      },
    }, el('span', {}, i.name), i.end && el('span.end', {}, i.end))));
    if (!hits.length) list.append(el('p', {}, 'Nothing found.'));
    list.querySelector('[aria-checked="true"]')?.scrollIntoView({ block: 'center' });
  };
  field.addEventListener('input', draw);
  // From the field, down goes into the list.
  field.addEventListener('keydown', (e) => { if (e.key === 'ArrowDown') { e.preventDefault(); list.querySelector('button')?.focus(); } });
  requestAnimationFrame(draw);
  if (focus) field.dataset.first = '';
  return [field, list];
}

const input = (key, attrs, after) => el('input', {
  value: a[key], autocomplete: 'off', spellcheck: 'false', autocapitalize: 'off', ...attrs,
  oninput: (e) => { a[key] = e.target.value; after?.(); ready(); },
});

const steps = [
  {
    name: 'Language',
    draw() {
      return [
        el('h1', {}, 'Turn this computer into a TV'),
        el('p', {}, 'A few questions, then it copies itself over. Nothing on this computer changes until you confirm at the end.'),
        el('p', {}, el('strong', {}, 'Which language do you speak?'), ' Apps will use it where they can. The installer and Oberon’s own menus are in English.'),
        ...picker(choices.languages.map((l) => ({ id: l.locale, name: l.name, also: l.english, l })), {
          chosen: a.locale, search: 'Search languages',
          onpick: ({ l }) => {
            a.locale = l.locale;
            a.keyboard = l.keyboard;
            const zones = choices.timezones.filter((z) => z.country === l.country);
            a.timezone = zones[0]?.id || '';
          },
        }),
      ];
    },
    ok: () => a.locale,
  },
  {
    name: 'Keyboard',
    draw() {
      const use = () => api('keyboard', { keyboard: a.keyboard }).catch(show);
      use();
      return [
        el('h1', {}, 'Which keyboard is this?'),
        el('p', {}, 'You need one now and then, for example for passwords. Phones type on their own.'),
        ...picker(choices.keyboards, { chosen: a.keyboard, search: 'Search keyboards', onpick: (k) => { a.keyboard = k.id; use(); } }),
        el('input', { placeholder: 'Type here to try it, also the symbols', 'aria-label': 'Try the keyboard', autocomplete: 'off', spellcheck: 'false' }),
      ];
    },
    ok: () => a.keyboard,
  },
  {
    name: 'Internet',
    draw() {
      const box = el('div', { style: 'display:grid;gap:2vh' }, el('p', {}, 'Looking…'));
      const fill = (n) => {
        if (n.wired || n.wifi) {
          box.replaceChildren(el('p', {}, el('strong', {}, n.wifi ? `Connected to “${n.wifi}”.` : 'Connected with a cable.'), n.online === 'full' ? '' : ' The internet doesn’t answer yet, but you can go on.'),
            n.networks.length > 1 && el('button', { type: 'button', onclick: () => box.replaceChildren(...wifi(n)) }, 'Use another Wi-Fi network'));
          $('next').focus();
        } else if (n.networks.length) box.replaceChildren(...wifi(n));
        else box.replaceChildren(el('p', {}, n.hasWifi ? 'No Wi-Fi network in reach.' : 'There is no cable and no Wi-Fi that works here.', ' Plug in a network cable, or go on without.'),
          el('button', { type: 'button', onclick: load }, 'Look again'));
        box.append(el('p.small', {}, 'Oberon installs without the internet too. The TV needs it later, to get apps and updates.'));
        hint('');
        ready();
      };
      const wifi = (n) => {
        const join = el('div');
        return [
          el('p', {}, 'Choose your Wi-Fi network, or plug in a cable.'),
          picker(n.networks.map((w) => ({ id: w.ssid, name: w.ssid, end: (w.open ? 'open, ' : '') + w.signal + ' %', w })), {
            chosen: n.wifi, focus: false,
            onpick: ({ w }) => {
              const pass = el('input', { type: 'text', placeholder: `Password of “${w.ssid}”`, 'aria-label': 'Wi-Fi password', autocomplete: 'off', spellcheck: 'false' });
              const go = async () => {
                hint('Connecting…');
                for (const e of join.querySelectorAll('input,button')) e.disabled = true;
                try { fill(await api('network', { ssid: w.ssid, password: pass.value })); } catch (e) {
                  for (const e of join.querySelectorAll('input,button')) e.disabled = false;
                  show(e);
                }
              };
              pass.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); go(); } });
              join.replaceChildren(el('div', { style: 'display:grid;grid-template-columns:1fr auto;gap:2vh' }, w.open ? el('span') : pass, el('button', { type: 'button', onclick: go }, 'Connect')));
              if (!w.open) pass.focus();
            },
          })[1],
          join,
        ];
      };
      const load = () => api('network').then(fill, (e) => { box.replaceChildren(el('p', {}, 'You can go on without the internet.')); show(e); });
      load();
      return [el('h1', {}, 'Connect to the internet'), box];
    },
    ok: () => true,
  },
  {
    name: 'Time',
    draw() {
      const name = () => choices.timezones.find((z) => z.id === a.timezone)?.name;
      const now = el('p', {});
      const clock = () => {
        now.replaceChildren(a.timezone ? 'It is ' : 'Choose the nearest city.', ...(a.timezone ? [el('strong', {}, new Date().toLocaleTimeString('en-GB', { timeZone: a.timezone, hour: '2-digit', minute: '2-digit' })), ` in ${name()}.`] : []));
      };
      clock();
      return [
        el('h1', {}, 'Where is the TV?'), now,
        ...picker(choices.timezones, { chosen: a.timezone, search: 'Search cities and countries', onpick: (z) => { a.timezone = z.id; clock(); } }),
      ];
    },
    ok: () => a.timezone,
  },
  {
    name: 'Names',
    draw() {
      const address = el('strong', {});
      const upd = () => { address.textContent = `http://${a.name || '…'}.local:8095`; };
      upd();
      return [
        el('h1', {}, 'A name, a PIN and a password'),
        el('div.fields', {},
          el('label.wide', {}, 'The TV’s name', input('name', { maxlength: 32, 'data-first': '', style: 'max-width:50vh' }, upd), el('small', {}, 'Phones in your home open ', address, ' to become the remote.')),
          el('label.wide', {}, 'A PIN for installing apps', input('pin', { inputmode: 'numeric', maxlength: 8, style: 'max-width:50vh' }), el('small', {}, '4 to 8 digits. The TV asks for it before it installs or removes something, so guests can’t.')),
          el('label', {}, 'A password for the settings', input('password', { type: 'password', autocomplete: 'new-password' })),
          el('label', {}, 'The password again', el('input', { type: 'password', autocomplete: 'new-password', value: again, oninput: (e) => { again = e.target.value; ready(); } })),
          el('p.small.wide', {}, 'At least 8 characters. You only need the password to change the system’s files yourself, as the user “admin”. Write it down.'),
        ),
      ];
    },
    ok() {
      hint(!/^([a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?)?$/.test(a.name) ? 'The name may have small letters, digits and dashes.'
        : a.pin && !/^\d{0,8}$/.test(a.pin) ? 'The PIN is digits only.'
          : again && a.password && !a.password.startsWith(again) ? 'The two passwords differ.' : '');
      return a.name && /^\d{4,8}$/.test(a.pin) && a.password.length >= 8 && a.password === again;
    },
    next: () => api('check', a),
  },
  {
    name: 'Disk',
    draw() {
      const list = el('div.list.disks', { role: 'radiogroup' });
      const load = async () => {
        list.replaceChildren(el('p', {}, 'Looking…'));
        try { disks = await api('disks'); } catch (e) { show(e); disks = []; }
        if (!disks.some((d) => d.id === a.disk && !d.no)) a.disk = '';
        list.replaceChildren(...disks.map((d) => el('button', {
          type: 'button', role: 'radio', disabled: !!d.no, 'data-id': d.id, 'aria-checked': String(d.id === a.disk),
          onclick: () => {
            a.disk = d.id;
            word = '';
            for (const b of list.children) b.setAttribute('aria-checked', String(b.dataset.id === a.disk));
            ready();
          },
        }, el('span.title', {}, `${d.name}, ${size(d.size)}`), ...about(d))));
        if (!disks.length) list.append(el('p', {}, 'No disk found. Some laptops hide it behind an “Intel RST” or “RAID” setting; switch that to AHCI in the computer’s own setup.'));
        ready();
        (list.querySelector('[aria-checked="true"]') || list.querySelector('button:enabled'))?.focus();
      };
      load();
      return [
        el('h1', {}, 'Which disk should Oberon use?'),
        el('p', {}, el('strong', {}, 'It uses the whole disk and erases everything on it.'), ' Oberon can’t share a disk with Windows or another system.'),
        list,
        el('div', {}, el('button', { type: 'button', onclick: load }, 'Look again')),
      ];
    },
    ok: () => a.disk,
  },
  {
    name: 'Check',
    draw() {
      const d = disks.find((d) => d.id === a.disk);
      const of = (list, id) => list.find((x) => (x.id || x.locale) === id)?.name;
      a.erase = d.name;
      return [
        el('h1', {}, 'Last look before it starts'),
        el('dl', {},
          el('dt', {}, 'Name'), el('dd', {}, a.name),
          el('dt', {}, 'Language'), el('dd', {}, of(choices.languages, a.locale)),
          el('dt', {}, 'Keyboard'), el('dd', {}, of(choices.keyboards, a.keyboard)),
          el('dt', {}, 'Time'), el('dd', {}, of(choices.timezones, a.timezone))),
        el('div.erase', {},
          el('h2', {}, 'This disk will be erased'),
          el('span.title', {}, `${d.name}, ${size(d.size)}`),
          ...about(d),
          el('p', {}, 'Its files can’t be brought back. Every other disk stays as it is.'),
          el('label', {}, el('span', {}, 'Type ', el('strong', {}, 'erase'), ' to go on'),
            el('input', { value: word, 'data-first': '', id: 'erase', autocomplete: 'off', spellcheck: 'false', autocapitalize: 'off', oninput: (e) => { word = e.target.value; ready(); } }))),
      ];
    },
    ok: () => word.trim().toLowerCase() === 'erase',
    button: 'Erase the disk and install',
    async next() { await api('install', a); follow(); return 'stay'; },
  },
];

function about(d) {
  const holds = d.holds.map((p) => `${p.name} (${size(p.size)})`).join(', ');
  return [
    el('span.what', {}, sentence(d.kind + (d.holds.length ? ' with ' + holds : ', empty'))),
    d.windows && el('span.warn', {}, 'Windows is on this disk. It will be gone.'),
    d.no && el('span.warn', {}, d.no),
  ].filter(Boolean);
}

let at = 0;
const error = el('p.error', { role: 'alert' });
const hint = (s) => { error.textContent = s; };
const show = (e) => hint(sentence(e.message));
function ready() { $('next').disabled = !steps[at].ok(); }

function open(i) {
  at = i;
  hint('');
  $('steps').replaceChildren(...steps.map((s, n) => el('li' + (n < i ? '.past' : ''), { 'aria-current': n === i ? 'step' : null }, s.name)));
  document.title = 'Install Oberon: ' + steps[i].name;
  const section = el('section', {}, ...steps[i].draw(), error);
  $('page').replaceChildren(section);
  $('back').hidden = i === 0;
  $('next').hidden = false;
  $('next').textContent = steps[i].button || 'Continue';
  $('next').className = steps[i].button ? 'danger' : 'main';
  ready();
  (section.querySelector('[data-first]') || section.querySelector('input,button') || $('next')).focus();
}

let busy = false;
async function next() {
  if (busy || $('next').disabled || $('next').hidden) return;
  busy = true;
  $('next').disabled = true;
  try {
    if (await steps[at].next?.() !== 'stay') open(at + 1);
  } catch (e) {
    ready();
    show(e);
  }
  busy = false;
}
$('next').onclick = next;
$('back').onclick = () => open(at - 1);

addEventListener('keydown', (e) => {
  const list = e.target.closest?.('.list');
  if (list && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
    e.preventDefault();
    let to = e.target;
    do to = e.key === 'ArrowDown' ? to.nextElementSibling : to.previousElementSibling; while (to?.disabled);
    to?.focus();
  }
  // Enter on a chosen entry or in a field goes on; elsewhere it presses.
  if (e.key === 'Enter' && (e.target.tagName === 'INPUT' || e.target.getAttribute?.('aria-checked') === 'true')) {
    e.preventDefault();
    if (e.target.type === 'search' && e.target.value) {
      const only = document.querySelectorAll('.list button');
      if (only.length) only[0].click();
      e.target.value = '';
      e.target.dispatchEvent(new Event('input'));
      return;
    }
    next();
  }
});

// While it installs.
const PHASES = [['disk', 'Preparing the disk'], ['config', 'Looking at this computer’s parts'], ['copy', 'Copying the system'], ['finish', 'Setting your password and PIN']];

async function follow() {
  document.title = 'Install Oberon: Installing';
  $('steps').replaceChildren();
  $('back').hidden = $('next').hidden = $('hint').hidden = true;
  const bar = el('i', { style: 'width:0' });
  const items = PHASES.map(([, text]) => el('li', {}, text));
  $('page').replaceChildren(el('section', {}, el('h1', {}, 'Installing Oberon'),
    el('p', {}, 'This can take a while, above all from a slow stick. Leave the stick in and the computer on.'),
    el('div.bar', { role: 'progressbar' }, bar), el('ul.phases', {}, ...items)));
  for (;;) {
    let j;
    try { j = await api('job'); } catch { j = null; }
    if (j?.phase === 'done') return finished();
    if (j?.phase === 'failed') return failed(j);
    if (j) {
      const n = PHASES.findIndex(([p]) => p === j.phase);
      items.forEach((li, i) => { li.className = i < n ? 'past' : i === n ? 'now' : ''; });
      bar.style.width = (n < 2 ? n + 1 : n === 2 ? 2 + 95 * (j.progress || 0) : 98) + '%';
    }
    await new Promise((r) => setTimeout(r, 1000));
  }
}

const reboot = el('button.main', { type: 'button', onclick: async () => { reboot.disabled = true; reboot.textContent = 'Restarting…'; await api('reboot', {}).catch(() => {}); } }, 'Restart now');

function finished() {
  document.title = 'Install Oberon: Done';
  $('page').replaceChildren(el('section', {}, el('h1', {}, 'Oberon is installed'),
    el('p', {}, 'Press Restart and pull out the stick when the screen goes dark. The TV’s home screen comes up by itself.'),
    el('p', {}, 'Then make your phone the remote: connect it to the same network and open'),
    el('p.address', {}, `http://${a.name}.local:8095`),
    el('p.small', {}, 'The home screen shows this address too, under “Pair a phone”. Until then the arrow keys and Enter work.'),
    el('div', {}, reboot)));
  reboot.focus();
}

function failed(j) {
  document.title = 'Install Oberon: Failed';
  $('page').replaceChildren(el('section', {}, el('h1', {}, 'That didn’t work'),
    el('p', {}, sentence(j.error)),
    el('p', {}, j.erased ? 'The disk was already erased, so this computer has no system to start now. Try again, or pick another disk.' : 'Nothing on this computer was changed.'),
    el('details', {}, el('summary', {}, 'Details'), el('pre', {}, j.log || '')),
    el('div', { style: 'display:flex;gap:2vh' }, el('button.main', { type: 'button', onclick: () => { $('hint').hidden = false; a.disk = ''; word = ''; open(steps.findIndex((s) => s.name === 'Disk')); } }, 'Try again'), reboot)));
}

// The page may be loaded again in the middle.
if (['', 'failed', undefined].includes((await api('job')).phase)) open(0);
else follow();

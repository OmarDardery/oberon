// Buttons that run a script on the TV, and the sheet that adds or changes one.
import { iconSVG, esc } from './icons.js';
import { ask } from './store.js';

const $ = (id) => document.getElementById(id);

let api;
let toast;
let buzz;
let state = null;
let open = ''; // the script whose output is shown
let seen = ''; // and what was known of it when that was fetched
let timer = null;
let editing = null; // what the sheet started from

export function initScripts(deps) {
  ({ api, toast, buzz } = deps);
}

const find = (id) => (state.scripts || []).find((s) => s.id === id);

function when(at) {
  const t = new Date(at);
  const today = t.toDateString() === new Date().toDateString();
  return t.toLocaleString(undefined, { hour: '2-digit', minute: '2-digit', ...(today ? {} : { day: 'numeric', month: 'short' }) });
}

function status(s) {
  switch (s.last) {
    case 'running':
      return `Running since ${when(s.at)}…`;
    case 'ok':
      return `Worked, ${when(s.at)}`;
    case 'failed':
      return `Failed with code ${s.code}, ${when(s.at)}`;
    case 'stopped':
      return `Stopped, ${when(s.at)}`;
    default:
      return s.config ? 'From the config' : 'Not run yet';
  }
}

export function scriptsChanged(s) {
  state = s;
  const list = s.scripts || [];
  $('scripts').hidden = !list.length && !s.store;
  $('script-add').hidden = !s.store;
  // Build the list again only when the scripts change, see render in app.js.
  const ids = JSON.stringify([!!s.store, list.map((x) => [x.id, x.name, x.config])]);
  if ($('script-list').dataset.ids !== ids) {
    $('script-list').dataset.ids = ids;
    $('script-list').innerHTML = list.map((x) => `<li class="app" data-id="${esc(x.id)}">
      <div class="ic">${iconSVG('terminal')}</div>
      <button class="what" data-do="output" aria-expanded="false"><div class="nm">${esc(x.name)}</div><div class="st" role="status"></div></button>
      <div class="acts">
        ${x.config || !s.store ? '' : `<button class="btn" data-do="change" aria-label="Change ${esc(x.name)}">✎</button>`}
        <button class="btn" data-do="run" aria-label="Run ${esc(x.name)}">Run</button>
        <button class="btn" data-do="stop" aria-label="Stop ${esc(x.name)}" hidden>Stop</button>
      </div>
      <pre class="script-out" hidden></pre></li>`).join('');
  }
  for (const x of list) {
    const li = row(x.id);
    const st = li.querySelector('.st');
    if (st.textContent !== status(x)) st.textContent = status(x);
    st.classList.toggle('bad', x.last === 'failed');
    li.querySelector('[data-do=run]').hidden = x.last === 'running';
    li.querySelector('[data-do=stop]').hidden = x.last !== 'running';
    li.querySelector('[data-do=output]').setAttribute('aria-expanded', x.id === open);
    if (x.id !== open) li.querySelector('pre').hidden = true;
  }
  if (open && JSON.stringify(find(open)) !== seen) output();
}

const row = (id) => $('script-list').querySelector(`[data-id="${CSS.escape(id)}"]`);

// output shows the end of what the open script wrote, again every second while
// it runs.
async function output() {
  clearTimeout(timer);
  const s = find(open);
  if (!s) return;
  seen = JSON.stringify(s);
  let text;
  try {
    text = (await api(`/api/scripts/${encodeURIComponent(s.id)}/output`)).output;
  } catch (_) {
    text = null; // the next round may work
  }
  if (open !== s.id) return;
  const pre = row(s.id)?.querySelector('pre');
  if (pre && text !== null) {
    const end = pre.hidden || pre.scrollTop + pre.clientHeight > pre.scrollHeight - 8;
    pre.hidden = false;
    pre.textContent = text || (s.last === 'running' ? 'Nothing written yet.' : s.last ? 'It wrote nothing.' : 'It hasn’t run since the TV started.');
    if (end) pre.scrollTop = pre.scrollHeight;
  }
  if (find(open)?.last === 'running') {
    clearTimeout(timer);
    timer = setTimeout(output, 1000);
  }
}

function show(id) {
  open = id;
  seen = '';
  scriptsChanged(state);
}

$('script-list').onclick = async (e) => {
  const b = e.target.closest('[data-do]');
  if (!b) return;
  buzz();
  const s = find(b.closest('.app').dataset.id);
  try {
    switch (b.dataset.do) {
      case 'output':
        return show(open === s.id ? '' : s.id);
      case 'change':
        return ask({ title: `Change ${s.name}?`, text: 'The PIN is needed to see the script.', ok: 'Continue', quiet: true, send: async (pin) => edit(await api('/api/scripts/read', { id: s.id, pin })) });
      case 'run':
        if (s.ask && !confirm(`Run ${s.name}?`)) return;
        await api('/api/scripts/run', { id: s.id });
        return show(s.id);
      case 'stop':
        b.disabled = true;
        await api('/api/scripts/stop', { id: s.id });
    }
  } catch (err) {
    toast(err.message);
  } finally {
    b.disabled = false;
  }
};

const filled = () => ({ id: editing.id, name: $('script-name').value.trim(), text: $('script-text').value, ask: $('script-ask').checked });

function edit(s) {
  $('script-title').textContent = s.id ? 'Change a script' : 'Add a script';
  $('script-name').value = s.name;
  $('script-text').value = s.text;
  $('script-ask').checked = !!s.ask;
  $('script-remove').hidden = !s.id;
  $('script').hidden = false;
  editing = s;
  editing = filled();
}

const shut = () => ($('script').hidden = true);

$('script-add').onclick = () => edit({ id: '', name: '', text: '', ask: false });
$('script-close').onclick = () => {
  if (JSON.stringify(filled()) === JSON.stringify(editing) || confirm('Close without saving?')) shut();
};
$('script-form').onsubmit = (e) => {
  e.preventDefault();
  const s = filled();
  if (!s.name || !s.text.trim()) return toast('It needs a name and a script.');
  ask({ title: `Save ${s.name}?`, text: 'Every paired phone can run it.', ok: 'Save', send: async (pin) => { await api('/api/scripts/save', { ...s, pin }); shut(); } });
};
$('script-remove').onclick = () => ask({
  title: `Remove ${editing.name}?`, text: 'If it runs, it is stopped.', ok: 'Remove',
  send: async (pin) => { await api('/api/scripts/remove', { id: editing.id, pin }); shut(); },
});

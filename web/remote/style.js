// The remote's style sheet: pick a look, set the wallpaper, fine-tune, and go
// back to what the config says.
import { esc } from './icons.js';
import { wallpaperURL } from './theme.js';

const $ = (id) => document.getElementById(id);

const COLOR_NAMES = {
  background: 'Background',
  surface: 'Tiles and buttons',
  raised: 'Pressed buttons',
  line: 'Lines',
  text: 'Text',
  muted: 'Muted text',
  accent: 'Accent',
  onAccent: 'Text on the accent',
  ring: 'Ring around the selected tile',
  error: 'Errors',
};
const PAPER_NAMES = { config: 'From NixOS', oberon: 'Oberon’s', none: 'None', upload: 'Your picture' };
const FONT_NAMES = { 'system-ui': 'System' };

let api;
let getToken;
let toast;
let set = null; // the settings from /api/style
let rev = '';

export function initStyle(deps) {
  ({ api, getToken, toast } = deps);
}

// Called with every state event: reload an open sheet when someone else
// changed the style.
export function styleChanged(style) {
  $('style-now').textContent = style.label;
  if (style.rev === rev) return;
  rev = style.rev;
  if (!$('style').hidden) load();
}

async function load() {
  try {
    set = await api('/api/style');
    render();
  } catch (e) {
    toast(e.message);
  }
}

async function change(body) {
  try {
    set = await api('/api/style', body, 'PATCH');
  } catch (e) {
    toast(e.message);
  }
  render();
}

const current = () => set.styles.find((s) => s.id === set.style);

function render() {
  if (!set) return;
  const cur = current();
  $('looks').innerHTML = set.styles
    .map((s) => {
      const vars = ['background', 'text', 'muted', 'line'].map((k) => `--l-${k}:${s.colors[k]}`).join(';');
      const dots = ['surface', 'accent', 'text', 'error'].map((k) => `<i style="background:${s.colors[k]}"></i>`).join('');
      const from = s.id === set.configStyle ? '<small>Set in NixOS</small>' : '';
      return `<button class="look" role="radio" aria-checked="${s.id === set.style}" data-look="${s.id}"
        style="${vars};--l-round:${s.roundness / 100}"><span>${esc(s.label)}${from}</span><span class="dots">${dots}</span></button>`;
    })
    .join('');

  $('style-warn').hidden = !set.warnings.length;
  $('style-warn').innerHTML = set.warnings.map((w) => `<p>${esc(w)}</p>`).join('');

  const w = set.wallpaper;
  const own = set.style === 'wallpaper'; // this look always has a wallpaper
  const choices = [w.config === 'config' && 'config', w.upload && 'upload', 'oberon', !own && 'none'].filter(Boolean);
  $('papers').innerHTML =
    choices
      .map((c) => `<button class="btn" role="radio" aria-checked="${c === w.choice}" data-paper="${c}">${PAPER_NAMES[c]}</button>`)
      .join('') + '<button class="btn" data-pick>Choose a picture…</button>';
  const img = $('paper-img');
  img.hidden = w.choice === 'none';
  if (!img.hidden) img.src = wallpaperURL({ rev: `${rev}-${w.choice}` }, getToken(), true);
  $('dim').value = w.dim;
  $('dim').closest('label').hidden = w.choice === 'none';
  $('dim-note').textContent = w.dimmed > w.dim ? `Now ${w.dimmed}%, so the text stays readable` : `Now ${w.dimmed}%`;

  $('tune-title').textContent = `Fine-tune “${cur.label}”`;
  $('round').value = cur.roundness;
  undo('roundness', cur.overrides.roundness !== undefined);
  for (const [id, key] of [['font-heading', 'headingFont'], ['font-body', 'bodyFont']]) {
    $(id).innerHTML = set.fonts
      .map((f) => `<option value="${esc(f)}"${f === cur[key] ? ' selected' : ''}>${esc(FONT_NAMES[f] || f)}</option>`)
      .join('');
  }
  const changed = cur.overrides.colors || {};
  // Keep the rows: replacing one would close its open colour picker.
  if (!$('tune-colors').children.length) {
    $('tune-colors').innerHTML = set.tokens
      .map(
        (t) => `<label class="row-set">${COLOR_NAMES[t] || esc(t)}<span class="set"><input type="color" data-color="${esc(t)}">
          <button type="button" class="undo" data-undo="${esc(t)}" aria-label="Undo ${COLOR_NAMES[t] || esc(t)}">↺</button></span></label>`,
      )
      .join('');
  }
  for (const t of set.tokens) {
    const el = $('tune-colors').querySelector(`[data-color="${t}"]`);
    if (document.activeElement !== el || !changed[t]) el.value = cur.colors[t].toLowerCase();
    undo(t, !!changed[t]);
  }

  $('style-reset').hidden = !set.overridden;
  $('style-note').textContent = set.overridden
    ? 'What you change here wins over the NixOS settings and stays after a restart, until you reset it.'
    : 'These are the NixOS settings. What you change here wins over them until you reset it.';
}

const undo = (key, on) => ($('style').querySelector(`[data-undo="${key}"]`).disabled = !on);

// A tuning belongs to one look, so switching looks keeps each one's own.
const tune = (t) => change({ tune: { for: set.style, ...t } });

$('style-open').onclick = () => {
  $('settings').hidden = true;
  $('style').hidden = false;
  load();
};
$('style-close').onclick = () => ($('style').hidden = true);

$('style').addEventListener('click', (e) => {
  const b = e.target.closest('button');
  if (!b || !set) return;
  if (b.dataset.look) change({ style: b.dataset.look });
  else if (b.dataset.paper) change({ wallpaper: b.dataset.paper });
  else if ('pick' in b.dataset) $('paper-file').click();
  else if (b.dataset.undo) {
    e.preventDefault();
    tune(b.dataset.undo === 'roundness' ? { roundness: null } : { colors: { [b.dataset.undo]: null } });
  }
});
$('dim').onchange = () => change({ dim: Number($('dim').value) });
$('round').onchange = () => tune({ roundness: Number($('round').value) });
$('font-heading').onchange = () => tune({ headingFont: $('font-heading').value });
$('font-body').onchange = () => tune({ bodyFont: $('font-body').value });
$('tune-colors').addEventListener('change', (e) => {
  if (e.target.dataset.color) tune({ colors: { [e.target.dataset.color]: e.target.value } });
});
$('style-reset').onclick = async () => {
  if (!confirm('Go back to the NixOS settings? This drops every change made here, and the picture you sent.')) return;
  try {
    set = await api('/api/style', undefined, 'DELETE');
    render();
  } catch (e) {
    toast(e.message);
  }
};

$('paper-file').onchange = async () => {
  const file = $('paper-file').files[0];
  $('paper-file').value = '';
  if (!file) return;
  toast('Sending the picture…');
  try {
    set = await api('/api/wallpaper', await shrink(file), 'PUT');
    render();
    toast('It’s on the TV now.');
  } catch (e) {
    toast(e.message);
  }
};

// The phone turns the picture into a JPEG that is no larger than a 4K screen.
// That works for any format the phone can show, turns photos upright, and
// leaves out where they were taken.
async function shrink(file) {
  const img = new Image();
  const url = URL.createObjectURL(file);
  try {
    img.src = url;
    await img.decode().catch(() => {
      throw new Error('This phone can’t read that picture.');
    });
    const scale = Math.min(1, 3840 / Math.max(img.naturalWidth, img.naturalHeight));
    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round(img.naturalWidth * scale));
    canvas.height = Math.max(1, Math.round(img.naturalHeight * scale));
    canvas.getContext('2d').drawImage(img, 0, 0, canvas.width, canvas.height);
    const blob = await new Promise((done) => canvas.toBlob(done, 'image/jpeg', 0.88));
    if (!blob) throw new Error('This phone can’t read that picture.');
    return blob;
  } finally {
    URL.revokeObjectURL(url);
  }
}

// Two screens, such as a laptop's and a TV: what they show, and which one this
// remote controls.
import { esc } from './icons.js';

const $ = (id) => document.getElementById(id);
const MODES = {
  tv: ['TV only', 'The other screen is off. It comes on again when you unplug the TV.'],
  same: ['Same picture', 'The TV’s picture is on both. The remote controls the TV.'],
  each: ['An app on each', 'Choose above the arrows which screen this remote controls. The home screen is on one of them at a time.'],
};

let api;
let toast;
let buzz;

export function initScreens(deps) {
  ({ api, toast, buzz } = deps);
  for (const [id, field] of [['screen-modes', 'mode'], ['screen-tv', 'tv'], ['control', 'control']]) {
    $(id).onclick = (e) => {
      const b = e.target.closest('[data-v]');
      if (!b) return;
      buzz();
      api('/api/screens', { [field]: b.dataset.v }).catch((err) => toast(err.message));
    };
  }
}

// chips draws a choice again only when it is different, so no button is
// replaced under a finger.
function chips(id, list, on) {
  const html = list
    .map(([v, name]) => `<button type="button" class="btn" role="radio" data-v="${esc(v)}" aria-checked="${v === on}">${esc(name)}</button>`)
    .join('');
  if ($(id).dataset.now === html) return;
  $(id).dataset.now = html;
  $(id).innerHTML = html;
}

export function screensChanged(state) {
  const s = state.screens;
  $('screens').hidden = !s;
  $('control').hidden = s?.mode !== 'each';
  if (!s) return;
  const name = (o) => (o.builtIn ? 'This computer' : o.name);
  chips('screen-modes', s.modes.map((m) => [m, MODES[m][0]]), s.mode);
  $('screen-note').textContent = s.mode ? MODES[s.mode][1] : 'Oberon leaves the screens as they are until you choose.';
  // Without a built-in screen, any of them may be the TV.
  const tvs = s.list.filter((o) => !o.builtIn);
  $('screen-tvs').hidden = !s.mode || tvs.length < 2;
  chips('screen-tv', tvs.map((o) => [o.id, o.name]), s.tv);
  const shows = (o) => (o.shows === 'home' ? 'Home' : state.apps.find((a) => a.id === o.shows)?.name || 'Nothing');
  chips('control', s.list.map((o) => [o.id, `${name(o)}: ${shows(o)}`]), s.control);
}

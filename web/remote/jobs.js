// What the home screen and the remote share about installing apps.
import { iconSVG, esc } from './icons.js';

// An app's tile picture: the one that came with it, or a built-in icon.
export function appIcon(a, token) {
  if (!a.picture) return iconSVG(a.icon, a.name);
  return `<img class="pic" alt="" src="/api/apps/${encodeURIComponent(a.id)}/icon?token=${encodeURIComponent(token)}">`;
}

// The picture of an app that can be installed.
export function storeIcon(a, token) {
  if (!a.icon) return iconSVG('', a.name);
  return `<img class="pic" alt="" loading="lazy" src="/api/store/icon/${encodeURIComponent(a.id)}?token=${encodeURIComponent(token)}">`;
}

// The tile of a catalog app: added on the TV, or brought by the config.
export const tileFor = (state, a) => (state?.apps || []).find((t) => t.installed === a.id || (t.id === a.app && !t.installed));

export function jobText(j) {
  const doing = { install: `Installing ${j.name}`, remove: `Removing ${j.name}`, restore: `Restoring ${j.name}`, update: 'Updating the TV', connect: `Switching to ${j.name}`, sync: `Syncing with ${j.name}`, disconnect: 'Switching to the config on the TV', back: 'Going back' }[j.kind];
  switch (j.phase) {
    case 'checking':
      return `${doing}: getting ready…`;
    case 'downloading':
      return j.progress > 0 ? `${doing}: ${Math.round(j.progress * 100)}%` : `${doing}…`;
    case 'applying':
      return `${doing}: almost done…`;
    case 'done':
      return j.kind === 'install' ? `${j.name} is installed. ${j.note}` : j.kind === 'remove' ? `${j.name} is removed.` : j.note;
    default:
      return j.error;
  }
}

export const running = (j) => !!j && j.phase !== 'done' && j.phase !== 'failed';

// jobWatcher returns a function for every state event. It fills the bar in el
// and calls ended once for a job that ends while the page is open.
export function jobWatcher(el, ended) {
  let seen = 0;
  return (j) => {
    const on = running(j);
    el.hidden = !on;
    if (on) {
      seen = j.id;
      el.innerHTML = `<span>${esc(jobText(j))}</span><div class="job-bar${j.phase === 'downloading' ? '' : ' busy'}"><div style="width:${j.phase === 'downloading' ? Math.max(3, j.progress * 100) : 100}%"></div></div>`;
    } else if (j && j.id === seen) {
      seen = 0;
      ended(j);
    }
  };
}

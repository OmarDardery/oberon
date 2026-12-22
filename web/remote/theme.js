// Follows the TV's style. The colours are in /theme.css; the state event
// carries its revision, so a change on one screen shows on all of them.

let rev = '';

// follow loads the stylesheet again when its revision changed. The old one
// stays until the new one is there, so nothing flashes.
export function followTheme(style) {
  if (!style || style.rev === rev) return false;
  rev = style.rev;
  const link = document.createElement('link');
  link.rel = 'stylesheet';
  link.href = `/theme.css?v=${rev}`;
  link.onload = () => {
    if (rev !== style.rev) return link.remove(); // changed again meanwhile
    for (const l of document.querySelectorAll('link[href^="/theme.css"]')) if (l !== link) l.remove();
    paintBar();
  };
  link.onerror = () => {
    link.remove();
    rev = '';
  };
  document.head.append(link);
  return true;
}

// The phone's status bar takes the page's background.
function paintBar() {
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.content = getComputedStyle(document.documentElement).getPropertyValue('--background').trim();
}

// The wallpaper's address. It carries the token, because pictures can't send
// headers.
export const wallpaperURL = (style, token, small) =>
  `/api/wallpaper?${small ? 'small=1&' : ''}v=${style.rev}&token=${encodeURIComponent(token)}`;

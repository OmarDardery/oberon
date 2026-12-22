// Uses the app store on the TV page, with keys only as a remote sends them,
// and on the phone page, for store_test.go.
import { click, cmd, done, js, press, screen, shot, until } from './driver.mjs';

const [, url, token, boot] = process.argv.slice(2);
const text = (sel) => `document.querySelector(${JSON.stringify(sel)})?.textContent`;
const shown = (id) => `!document.getElementById(${JSON.stringify(id)}).hidden`;
const focused = (t) => `[...document.querySelectorAll('.focused')].some((e) => e.textContent.includes(${JSON.stringify(t)}) && e.offsetParent)`;

await screen(1366, 768, false);
await cmd('Page.enable');
await cmd('Page.navigate', { url: `${url}tv/#boot=${boot}` });
await until(shown('store-open'));
await until(`document.querySelectorAll('#tiles .tile').length === 2`);
await press('ArrowUp');
for (let i = 0; i < 6 && !(await js(focused('Get apps'))); i++) await press('ArrowLeft');
await press('Enter');
await until(`document.querySelectorAll('.app-card').length > 5`);
await until(focused('Kodi'));
await shot('tv-store');

// Typing on the grid searches.
for (const c of 'vlc') await press(c);
await until(`document.getElementById('store-q').value === 'vlc' && ${text('.app-card b')} === 'VLC'`);
await press('Enter');
await until(focused('VLC'));
await shot('tv-search');
await press('Enter');
await until(shown('menu'));
await shot('tv-app');
await press('Enter');
await until(shown('pin'));

// The d-pad starts on the 5.
await press('Enter');
await press('Enter');
await press('ArrowLeft');
await press('Enter');
await press('Enter');
await until(`document.querySelectorAll('#pin-dots i').length === 4`);
await shot('tv-pin');
await press('ArrowDown');
await press('ArrowDown');
await press('ArrowRight');
await press('ArrowRight');
await press('Enter');
await until(`${text('#pin-error')} === 'wrong PIN'`);
await done('wrong pin');

for (const c of '1234') await press(c);
await press('Enter');
await until(`document.getElementById('pin').hidden`);
await done('install');
await until(`${shown('job')} && ${text('#job span')} === 'Installing VLC: 43%'`);
await shot('tv-installing');
await done('progress');
await until(`${text('#toast')}?.startsWith('VLC is installed') && ${text('.app-card small')} === 'Installed'`);
await shot('tv-installed');
await press('Escape');
await until(`${text('#store-q')} === '' && document.querySelectorAll('.app-card').length > 5`);
await press('Escape');
await until(`document.getElementById('store').hidden && document.querySelectorAll('#tiles .tile').length === 3`);
await until(`document.querySelector('#tiles [data-id=vlc] img').naturalWidth > 0 && ${shown('restart')}`);
await shot('tv-home');
await done('installed');

// The remote's Home leaves the store at once, from any depth.
await press('Enter');
await until(`!document.getElementById('store').hidden && document.querySelectorAll('.app-card').length > 5`);
await until(focused('Kodi'));
await press('Enter');
await until(shown('menu'));
await done('press home');
await until(`document.getElementById('store').hidden && document.getElementById('menu').hidden`);

// Remove it from its tile's options.
await js(`document.querySelector('#tiles [data-id=vlc]').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))`);
await until(shown('menu'));
await js(`[...document.querySelectorAll('.menu-item')].find((b) => b.textContent === 'Remove this app').click()`);
await until(shown('pin'));
for (const c of '1234') await press(c);
await press('Enter');
await until(`document.getElementById('pin').hidden`);
await done('remove');

// The phone.
await screen(390, 760, true, 2);
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await cmd('Page.navigate', { url });
await until('document.readyState === "complete"');
await js(`localStorage.setItem('oberon-token', ${JSON.stringify(token)})`);
await cmd('Page.reload');
await until(`document.getElementById('conn')?.classList.contains('ok')`);
await click('[data-tab=apps]');
await until(shown('store-open'));
await shot('phone-apps');
await click('#store-open');
await until(`document.querySelectorAll('#store-list .app').length > 5`);
await shot('phone-store');
await js(`(() => { const q = document.getElementById('store-q'); q.value = 'spotify'; q.dispatchEvent(new Event('input')); })()`);
await until(`${text('#store-list .nm')} === 'Spotify'`);
await click('#store-list .app button');
await until(`${shown('pin')} && ${text('#pin-text')}.includes('proprietary')`);
await js(`document.getElementById('pin-in').value = '1234'`);
await shot('phone-install');
await click('#pin-go');
await until(`document.getElementById('pin').hidden`);
await click('#store-close');
await click('#settings-open');
await until(shown('system'));
await click('#update');
await until(`${shown('pin')} && document.getElementById('pin-row').hidden`); // it knows the PIN now
await click('#pin-go');
await until(`document.getElementById('pin').hidden`);
await shot('phone-settings');
await click('#settings-close');
await done('phone');
await until(`${shown('job')}`);
await shot('phone-installing');
await done('phone progress');
await until(`${text('#toast')} === 'The disk is full.' && ${shown('toast')}`);
await done('phone failed');
process.exit(0);

// Chooses what two screens show on the phone page, for TestScreensPage.
import { click, cmd, done, js, screen, shot, until } from './driver.mjs';

const [, url, token] = process.argv.slice(2);
const shown = (id) => `!document.getElementById(${JSON.stringify(id)}).hidden`;
const on = (id, v) => until(`document.querySelector('#${id} [data-v="${v}"]')?.getAttribute('aria-checked') === 'true'`);

await screen(390, 760, true, 2);
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await cmd('Page.enable');
await cmd('Page.navigate', { url });
await until('document.readyState === "complete"');
await js(`localStorage.setItem('oberon-token', ${JSON.stringify(token)})`);
await cmd('Page.reload');
await until(`document.getElementById('conn')?.classList.contains('ok')`);
await click('#settings-open');
await until(`document.getElementById('screens').hidden`);
await done('one screen');
await until(shown('screens'));
await on('screen-modes', 'tv');
await until(`document.getElementById('screen-tvs').hidden && document.getElementById('control').hidden`);
await shot('phone-screens-0-settings');
await click('#screen-modes [data-v="each"]');
await on('screen-modes', 'each');
await click('#settings-close');
await until(shown('control'));
await on('control', 'HDMI-A-1');
await until(`document.getElementById('control').textContent.includes('This computer: Home') && document.getElementById('control').textContent.includes('<b>TV</b>: Web')`);
await click('#control [data-v="eDP-1"]');
await on('control', 'eDP-1');
await until(`document.getElementById('now').textContent === 'Home'`);
await shot('phone-screens-1-each');
await done('each');

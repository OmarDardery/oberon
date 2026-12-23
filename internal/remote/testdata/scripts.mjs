// Adds, runs, changes and removes a script on the phone page, for
// TestScriptsPage.
import { click, cmd, done, js, screen, shot, until } from './driver.mjs';

const [, url, token] = process.argv.slice(2);
const shown = (id) => `!document.getElementById(${JSON.stringify(id)}).hidden`;
const fill = (id, v) => js(`document.getElementById(${JSON.stringify(id)}).value = ${JSON.stringify(v)}`);
const go = async (pin) => {
  await until(shown('pin'));
  if (pin) await fill('pin-in', pin);
  await click('#pin-go');
};
const row = (id, what) => `#script-list [data-id="${id}"] ${what}`;
const says = (id, what, text) => until(`document.querySelector(${JSON.stringify(row(id, what))})?.textContent.includes(${JSON.stringify(text)})`);

await screen(390, 760, true, 2);
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await cmd('Page.enable');
await cmd('Page.navigate', { url });
await until('document.readyState === "complete"');
await js(`localStorage.setItem('oberon-token', ${JSON.stringify(token)})`);
await cmd('Page.reload');
await until(`document.getElementById('conn')?.classList.contains('ok')`);
// The script that asks is confirmed; the last question is kept.
await js(`window.asked = ''; window.confirm = (q) => { window.asked = q; return true; }`);
await click('[data-tab="apps"]');
await until(shown('scripts'));
// One from the config can be run, not changed.
await until(`document.querySelector('${row('disk', '[data-do=run]')}') && !document.querySelector('${row('disk', '[data-do=change]')}')`);
await click('#script-add');
await fill('script-name', 'Count <b>');
await fill('script-text', 'for i in 1 2; do echo "<b>$i</b>"; done\nsleep 60');
await js(`document.getElementById('script-ask').checked = true`);
await shot('phone-script-0-add');
await click('#script-form button.primary');
await go('0000');
await until(`document.getElementById('pin-msg').textContent.includes('wrong PIN')`);
await go('1234');
await until(`document.getElementById('script').hidden && document.getElementById('pin').hidden`);
await done('added');
await until(`document.querySelector('${row('count-b', '[data-do=run]')}')`);
await click(row('count-b', '[data-do=run]'));
await until(`window.asked === 'Run Count <b>?'`);
await says('count-b', '.st', 'Running since');
await says('count-b', 'pre', '<b>1</b>\n<b>2</b>');
await until(`document.querySelector('${row('count-b', '[data-do=run]')}').hidden`);
await js(`document.getElementById('scripts').scrollIntoView()`);
await shot('phone-script-1-running');
await done('runs');
await click(row('count-b', '[data-do=stop]'));
await says('count-b', '.st', 'Stopped');
await done('stopped');
await click(row('count-b', '[data-do=change]')); // it knows the PIN now
await until(shown('script'));
await until(`document.getElementById('script-text').value.startsWith('for i')`);
await fill('script-name', 'Fails');
await fill('script-text', 'echo "The server isn’t there."; exit 4');
await js(`document.getElementById('script-ask').checked = false`);
await click('#script-form button.primary');
await go();
await until(`document.getElementById('script').hidden`);
await done('changed');
await says('count-b', '.nm', 'Fails');
await js(`window.asked = ''`);
await click(row('count-b', '[data-do=run]'));
await says('count-b', '.st', 'Failed with code 4');
await says('count-b', 'pre', 'The server isn’t there.');
if (await js('window.asked')) throw new Error('it asked');
await shot('phone-script-2-failed');
await done('failed');
await click(row('count-b', '[data-do=change]'));
await until(shown('script'));
await click('#script-remove');
await go();
await until(`!document.querySelector('${row('count-b', '.nm')}')`);
await done('removed');

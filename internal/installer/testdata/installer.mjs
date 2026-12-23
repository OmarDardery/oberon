// Goes through the installer with the keyboard only. See TestInstallerPage.
import { cmd, js, press, screen, shot, sleep, until } from '../../remote/testdata/driver.mjs';

const type = async (text) => { for (const c of text) await press(c); };
const title = (t) => until(`document.querySelector('h1')?.textContent.includes(${JSON.stringify(t)})`);
const tab = async () => {
  await cmd('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
  await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
};
const can = (yes) => until(`document.getElementById('next').disabled === ${!yes}`);

await screen(1366, 768, false);
await cmd('Page.navigate', { url: process.argv[3] });
await title('Turn this computer');
await can(false);
await type('egypt');
await press('Enter');
await until(`document.querySelector('[aria-checked="true"]')?.textContent.includes('مصر')`);
await shot('install-1-language');
await press('Enter');

await title('Which keyboard');
await until(`document.querySelector('[aria-checked="true"]')?.textContent.includes('Egypt')`);
await shot('install-2-keyboard');
await press('Enter');

await title('internet');
await until(`document.querySelectorAll('.list button').length === 3`);
await js(`document.querySelector('.list button').click()`);
await type('wrong horse');
await press('Enter');
await until(`document.querySelector('.error').textContent.includes('password isn’t right')`);
await shot('install-3-wifi');
await js(`{ const i = document.querySelector('[aria-label="Wi-Fi password"]'); i.value = ''; i.focus(); }`);
await type('correct horse');
await press('Enter');
await until(`document.querySelector('main').textContent.includes('Connected to “Home”')`);
await press('Enter');

await title('Where is the TV');
await until(`document.querySelector('[aria-checked="true"]')?.textContent.includes('Cairo')`);
await shot('install-4-time');
await press('Enter');

await title('A name, a PIN');
await tab();
await type('2468');
await tab();
await type('correct horse');
await tab();
await type('correct hose');
await can(false);
await until(`document.querySelector('.error').textContent.includes('differ')`);
await press('Backspace');
await press('Backspace');
await type('rse');
await can(true);
await shot('install-5-names');
await press('Enter');

await title('Which disk');
await until(`document.querySelectorAll('.disks button').length === 3`);
await can(false); // no disk is chosen for you
await js(`document.querySelector('.disks button').click()`);
await shot('install-6-disk');
await js(`document.querySelector('.disks button').focus()`);
await press('ArrowDown');
await press('Enter'); // chooses the second
await until(`document.querySelector('.disks [aria-checked="true"]')?.textContent.includes('CT250')`);
await press('Enter');

await title('Last look');
await can(false);
await type('eras');
await can(false);
await type('e');
await can(true);
await shot('install-7-check');
await press('Enter');

await title('Installing');
await until(`document.querySelector('.phases .now')?.textContent.includes('Copying')`);
await shot('install-8-copying');
await title('Oberon is installed');
await shot('install-9-done');
await sleep(100);
process.exit(0);

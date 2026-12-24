// Uses the terminal on the phone page, for terminal_test.go.
import { click, cmd, compose, done, js, press, screen, shot, sleep, tap, until } from './driver.mjs';

const [, url, token, password] = process.argv.slice(2);
const shown = (id) => `!document.getElementById(${JSON.stringify(id)}).hidden && document.getElementById(${JSON.stringify(id)}).offsetParent !== null || getComputedStyle(document.getElementById(${JSON.stringify(id)})).position === 'fixed' && !document.getElementById(${JSON.stringify(id)}).hidden`;
// What the terminal shows, as the person reads it.
const text = `[...document.querySelectorAll('#term-screen .xterm-rows > div')].map((r) => r.textContent.replaceAll('\\u00a0', ' ').trimEnd()).join('\\n')`;
const sees = (s) => until(`(${text}).includes(${JSON.stringify(s)})`).catch(async (e) => {
  throw new Error(`${e.message}\nthe terminal shows:\n${await js(text)}`);
});
const type = (s) => cmd('Input.insertText', { text: s });
const login = async (pass) => {
  await js(`document.getElementById('term-pass').focus()`);
  await type(pass);
  await tap('#term-go');
};

await screen(390, 760, true, process.env.OBERON_SHOTS ? 2 : 1);
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await cmd('Page.enable');
// As over plain HTTP; on this address the browser trusts it.
await cmd('Page.addScriptToEvaluateOnNewDocument', { source: `Object.defineProperty(window, 'isSecureContext', { value: false })` });
await cmd('Page.navigate', { url });
await until('document.readyState === "complete"');
await js(`localStorage.setItem('oberon-token', ${JSON.stringify(token)})`);
await cmd('Page.reload');
await sleep(300);
await until(`document.getElementById('conn')?.classList.contains('ok')`);
if (await js(`!!window.Terminal`)) throw new Error('xterm.js is loaded before anybody needs it');

// The list of phones comes late, as on slow Wi-Fi. It must not move the
// buttons above it from under a finger.
await js(`{ const get = window.fetch; window.fetch = async (url, o) => {
  if (String(url).includes('/api/devices')) await new Promise((r) => setTimeout(r, 300));
  return get(url, o);
}; }`);
await click('#settings-open');
await until(shown('term-open'));
const top = () => js(`document.getElementById('term-open').getBoundingClientRect().top`);
const first = await top();
await until(`document.querySelector('#devices li')`);
if ((await top()) !== first) throw new Error(`the button moved from ${first} to ${await top()}`);
await tap('#term-open');
await until(shown('term-login'));
await until(`document.querySelector('#term-login .plain-http').offsetParent`);
await shot('terminal-login');
await login('wrong');
await until(`document.getElementById('term-msg').textContent.startsWith('Wrong password')`);
await login(password);
await until(shown('term-shell'));
await sees('Welcome.');
if (await js(`document.getElementById('term-pass').value`)) throw new Error('the password is still in the page');
await done('shell');

// Every character of a US keyboard, one by one and at once, and others.
let all = '';
for (let c = 0x21; c < 0x7f; c++) all += String.fromCharCode(c);
await type('clear; cat > /dev/null');
await tap('#term-in');
await press('Enter');
await sleep(300);
const cols = await js(`document.querySelector('#term-screen .xterm-rows').children.length`);
for (const part of all.match(/.{1,30}/g)) {
  for (const c of part) await type(c);
  await sees(part);
  await press('Enter');
}
for (const part of all.match(/.{1,30}/g)) {
  await type(part + '§');
  await sees(part + '§');
  await press('Enter');
}
await type('é ع ñ');
await press('Enter');
// The buttons: Ctrl, then c, ends cat.
await tap('[data-mod=ctrl]');
await type('c');
await type('echo $((6*7))x');
await press('Enter');
await sees('42x');
// A word that is composed and corrected, as Android keyboards do.
await compose('ehco');
await compose('echo');
await type('echo ok');
await press('Enter');
await sees('\nok');
// This shell shows an arrow key as what it gets.
await tap('#term-keys [data-k=left]');
await sees('^[[D');
await tap('[data-mod=ctrl]');
await type('c');
await type('stty size | tr " " x');
await press('Enter');
await until(`/\\n\\d\\dx\\d\\d/.test(${text})`);
await shot('terminal');
// The phone's keyboard comes up: the terminal gets smaller and says so.
const rows = async () => js(`document.querySelectorAll('#term-screen .xterm-rows > div').length`);
const before = await rows();
await screen(390, 420, true, process.env.OBERON_SHOTS ? 2 : 1);
await sleep(300);
if (!((await rows()) < before - 5)) throw new Error(`still ${await rows()} rows of ${before}`);
const bottom = await js(`document.getElementById('term-in').getBoundingClientRect().bottom`);
if (bottom > 420) throw new Error('the text field is under the keyboard: ' + bottom);
await shot('terminal-keyboard');
await done('typed');

// Exit goes back to the login.
await type('exit');
await press('Enter');
await until(shown('term-login'));
await login(password);
await until(shown('term-shell'));
await tap('#term-close');
await until(`document.getElementById('term').hidden`);
await done('closed');
await done('again');
process.exit(0);

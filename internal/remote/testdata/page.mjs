// Drives the phone page in a headless Chromium at phone size, and at the end
// the TV page, for browser_test.go. Usage: node page.mjs CHROMIUM URL TOKEN BOOT. It prints "ready"
// when the page is up, then one line per finished step and waits for a line
// on stdin before the next, so the test can check what arrived.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';

const [chromium, url, token, boot] = process.argv.slice(2);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'oberon-page-'));
const browser = spawn(chromium, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-background-networking', '--disable-component-update', '--no-proxy-server', '--remote-debugging-port=0',
  `--user-data-dir=${profile}`, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
process.on('exit', () => browser.kill());
const endpoint = await new Promise((ok) => {
  let b = '';
  browser.stderr.on('data', (d) => {
    b += d;
    const m = b.match(/ws:\/\/\S+/);
    if (m) ok(m[0]);
  });
});
const pages = await (await fetch(`http://127.0.0.1:${new URL(endpoint).port}/json`)).json();
const ws = new WebSocket(pages.find((p) => p.type === 'page').webSocketDebuggerUrl);
await new Promise((r) => (ws.onopen = r));
let id = 0;
const waiting = new Map();
ws.onmessage = (e) => {
  const m = JSON.parse(e.data);
  waiting.get(m.id)?.(m);
  waiting.delete(m.id);
};
const cmd = (method, params = {}) =>
  new Promise((r) => {
    waiting.set(++id, (m) => r(m.result));
    ws.send(JSON.stringify({ id, method, params }));
  });
const js = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result.value;
};
const until = async (expression) => {
  for (let i = 0; i < 100; i++) {
    if (await js(expression)) return;
    await sleep(100);
  }
  throw new Error('timed out: ' + expression);
};
const compose = (text) => cmd('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
const tap = async (selector) => {
  const [x, y] = await js(`(() => { const r = document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect();
    return [r.x + r.width / 2, r.y + r.height / 2]; })()`);
  await cmd('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] });
  await cmd('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
};
const answers = readline.createInterface({ input: process.stdin })[Symbol.asyncIterator]();
const done = async (step) => {
  await sleep(200);
  console.log(step);
  await answers.next();
};

await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 760, deviceScaleFactor: 1, mobile: true });
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await cmd('Page.enable');
await cmd('Page.navigate', { url });
await until('document.readyState === "complete"');
await js(`localStorage.setItem('oberon-token', ${JSON.stringify(token)})`);
await cmd('Page.reload');
await sleep(300);
await until(`document.getElementById('conn')?.classList.contains('ok')`);
await done('ready');

// The website form takes its own example.
await js(`document.querySelector('[data-tab=apps]').click();
  document.getElementById('site-url').value = document.getElementById('site-url').placeholder;
  document.querySelector('#add-site button[type=submit]').click()`);
await done('website');

// A word composed the way Android keyboards do it, corrected, then Enter.
await js(`document.getElementById('kb-open').click()`);
await compose('helo');
await done('composing');
await compose('hello');
await done('corrected');
await tap('#kb [data-key=enter]');
await done('enter');
await compose('wor');
await cmd('Input.insertText', { text: 'world ' });
await done('next word');
await tap('#kb [data-key=backspace]');
await done('backspace');

// All at once instead of as I go: Enter sends the text first.
await js(`document.getElementById('kb-live').click()`);
await cmd('Input.insertText', { text: 'later' });
await done('not live');
await tap('#kb [data-key=enter]');
await done('sent');

// The style sheet: another look, then a picture from the phone.
const color = `getComputedStyle(document.body).backgroundColor`;
const click = (selector) => js(`document.querySelector(${JSON.stringify(selector)}).click()`);
await click('#kb-close');
await click('#settings-open');
await click('#style-open');
await until(`document.querySelector('[data-look=vercel]')`);
await click('[data-look=vercel]');
await until(`${color} === 'rgb(0, 0, 0)' && document.querySelector('[data-look=vercel]').ariaChecked === 'true'`);
await done('style');
const png = path.join(profile, 'photo.png');
fs.writeFileSync(png, Buffer.from(await js(`(() => {
  const c = document.createElement('canvas');
  c.width = 5000; c.height = 2500;
  const g = c.getContext('2d');
  g.fillStyle = '#d02020'; g.fillRect(0, 0, 5000, 2500);
  return c.toDataURL('image/png').split(',')[1];
})()`), 'base64'));
const { root } = await cmd('DOM.getDocument');
const { nodeId } = await cmd('DOM.querySelector', { nodeId: root.nodeId, selector: '#paper-file' });
await cmd('DOM.setFileInputFiles', { nodeId, files: [png] });
await until(`document.querySelector('[data-paper=upload]')?.ariaChecked === 'true' && document.getElementById('paper-img').naturalWidth === 480`);
await done('picture');

// The TV page shows both, and its own menu goes back to the config.
await cmd('Emulation.setDeviceMetricsOverride', { width: 1366, height: 768, deviceScaleFactor: 1, mobile: false });
await cmd('Page.navigate', { url: `${url}tv/#boot=${boot}` });
await until(`document.body.classList.contains('wallpapered') && ${color} === 'rgb(0, 0, 0)'`);
const menu = async (label) => {
  await click('[data-act=style]');
  await js(`[...document.querySelectorAll('.menu-item')].find((b) => b.textContent.startsWith(${JSON.stringify(label)})).click()`);
};
await menu('From wallpaper');
await until(`getComputedStyle(document.documentElement).getPropertyValue('--background') !== '#000000'`);
await done('tv');
await menu('Reset');
await until(`!document.body.classList.contains('wallpapered') && ${color} === 'rgb(21, 22, 46)'`);
await done('reset');
process.exit(0);

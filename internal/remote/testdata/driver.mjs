// Drives a page in a headless Chromium for the Go tests, over the DevTools
// protocol. done(step) prints the step and waits for a line on stdin, so the
// test can check what arrived before the page goes on.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';

const chromium = process.argv[2];
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
export const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'oberon-page-'));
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
// The browser answers before its first page is there.
let page;
for (let i = 0; i < 50 && !page; i++) {
  if (i) await sleep(100);
  const pages = await (await fetch(`http://127.0.0.1:${new URL(endpoint).port}/json`)).json();
  page = pages.find((p) => p.type === 'page');
}
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((r) => (ws.onopen = r));
let id = 0;
const waiting = new Map();
ws.onmessage = (e) => {
  const m = JSON.parse(e.data);
  waiting.get(m.id)?.(m);
  waiting.delete(m.id);
};
export const cmd = (method, params = {}) =>
  new Promise((r) => {
    waiting.set(++id, (m) => r(m.result));
    ws.send(JSON.stringify({ id, method, params }));
  });
export const js = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result.value;
};
export const until = async (expression) => {
  let why = '';
  for (let i = 0; i < 100; i++) {
    // While a page loads, its elements aren't there yet.
    try {
      if (await js(expression)) return;
    } catch (e) {
      why = '\n' + e.message;
    }
    await sleep(100);
  }
  throw new Error('timed out: ' + expression + why);
};
export const compose = (text) => cmd('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
export const tap = async (selector) => {
  const [x, y] = await js(`(() => { const r = document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect();
    return [r.x + r.width / 2, r.y + r.height / 2]; })()`);
  await cmd('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] });
  await cmd('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
};
const answers = readline.createInterface({ input: process.stdin })[Symbol.asyncIterator]();
export const done = async (step) => {
  await sleep(200);
  console.log(step);
  await answers.next();
};
export const click = (selector) => js(`document.querySelector(${JSON.stringify(selector)}).click()`);

const KEYS = { ArrowLeft: 37, ArrowUp: 38, ArrowRight: 39, ArrowDown: 40, Enter: 13, Escape: 27, Backspace: 8, ContextMenu: 93 };
// A key press the way a real keyboard sends it.
export const press = async (key) => {
  const text = key.length === 1 ? key : key === 'Enter' ? '\r' : undefined;
  const k = { key, text, windowsVirtualKeyCode: KEYS[key] ?? key.toUpperCase().charCodeAt(0) };
  await cmd('Input.dispatchKeyEvent', { type: text ? 'keyDown' : 'rawKeyDown', ...k });
  await cmd('Input.dispatchKeyEvent', { type: 'keyUp', ...k });
};
export const screen = (width, height, mobile, scale = 1) => cmd('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile });
// Saves a picture when OBERON_SHOTS names a folder.
export const shot = async (name) => {
  if (!process.env.OBERON_SHOTS) return;
  await sleep(500);
  const { data } = await cmd('Page.captureScreenshot', { format: 'png' });
  fs.writeFileSync(path.join(process.env.OBERON_SHOTS, name + '.png'), Buffer.from(data, 'base64'));
};

// A small QR code encoder: text of up to 213 bytes, error correction M.
// qrSVG(text) returns an SVG picture. Follows ISO/IEC 18004.

// Per version, from 1: error correction bytes in a block, and the blocks.
const ECC = [10, 16, 26, 18, 24, 16, 18, 22, 22, 26];
const BLOCKS = [1, 1, 1, 2, 2, 4, 4, 4, 5, 5];

const EXP = [];
const LOG = [];
for (let i = 0, x = 1; i < 255; i++) {
  EXP[i] = x;
  LOG[x] = i;
  x <<= 1;
  if (x & 256) x ^= 0x11d;
}
const mul = (a, b) => (a && b ? EXP[(LOG[a] + LOG[b]) % 255] : 0);

function correction(data, n) {
  let gen = [1];
  for (let i = 0; i < n; i++) {
    const next = [...gen, 0];
    gen.forEach((g, j) => (next[j + 1] ^= mul(g, EXP[i])));
    gen = next;
  }
  const rest = [...data, ...Array(n).fill(0)];
  for (let i = 0; i < data.length; i++) {
    const f = rest[i];
    if (f) gen.forEach((g, j) => (rest[i + j] ^= mul(g, f)));
  }
  return rest.slice(data.length);
}

// The bytes that fit into a version, with their correction.
const capacity = (v) => {
  const align = v > 1 ? Math.floor(v / 7) + 2 : 0;
  const bits = (16 * v + 128) * v + 64 - (align ? (25 * align - 10) * align - 55 : 0) - (v >= 7 ? 36 : 0);
  return bits >> 3;
};

function codewords(bytes, v) {
  const total = capacity(v);
  const blocks = BLOCKS[v - 1];
  const ecc = ECC[v - 1];
  const room = total - blocks * ecc;
  const bits = [];
  const put = (value, n) => { for (let i = n - 1; i >= 0; i--) bits.push((value >> i) & 1); };
  put(4, 4);
  put(bytes.length, v < 10 ? 8 : 16);
  bytes.forEach((b) => put(b, 8));
  put(0, Math.min(4, room * 8 - bits.length));
  while (bits.length % 8) bits.push(0);
  const data = [];
  for (let i = 0; i < bits.length; i += 8) data.push(parseInt(bits.slice(i, i + 8).join(''), 2));
  for (let pad = 0xec; data.length < room; pad ^= 0xec ^ 0x11) data.push(pad);
  // The last blocks are a byte longer when it doesn't divide evenly.
  const short = blocks - (total % blocks);
  const parts = [];
  for (let i = 0, at = 0; i < blocks; i++) {
    const n = Math.floor(total / blocks) - ecc + (i < short ? 0 : 1);
    const d = data.slice(at, (at += n));
    parts.push([d, correction(d, ecc)]);
  }
  const out = [];
  for (const k of [0, 1]) {
    const longest = Math.max(...parts.map((p) => p[k].length));
    for (let i = 0; i < longest; i++) for (const p of parts) if (i < p[k].length) out.push(p[k][i]);
  }
  return out;
}

const MASKS = [
  (x, y) => (x + y) % 2 === 0,
  (x, y) => y % 2 === 0,
  (x) => x % 3 === 0,
  (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0,
  (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
  (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0,
  (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
];

const remainder = (value, n, poly) => {
  let r = value;
  for (let i = 0; i < n; i++) r = (r << 1) ^ ((r >> (n - 1)) * poly);
  return r;
};

// qr returns the rows of the code, with 1 for dark.
export function qr(text) {
  const bytes = [...new TextEncoder().encode(text)];
  let v = 1;
  while (bytes.length + (v < 10 ? 2 : 3) > capacity(v) - BLOCKS[v - 1] * ECC[v - 1]) if (++v > 10) throw new Error('too long for a QR code');
  const size = v * 4 + 17;
  const m = Array.from({ length: size }, () => Array(size).fill(0));
  const fixed = Array.from({ length: size }, () => Array(size).fill(false));
  const set = (x, y, on) => {
    if (x < 0 || y < 0 || x >= size || y >= size) return;
    m[y][x] = on ? 1 : 0;
    fixed[y][x] = true;
  };
  for (let i = 0; i < size; i++) {
    set(6, i, i % 2 === 0);
    set(i, 6, i % 2 === 0);
  }
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]]) {
    for (let y = -4; y <= 4; y++) for (let x = -4; x <= 4; x++) {
      const d = Math.max(Math.abs(x), Math.abs(y));
      set(cx + x, cy + y, d !== 2 && d !== 4);
    }
  }
  if (v > 1) {
    const n = Math.floor(v / 7) + 2;
    const step = Math.ceil((v * 4 + 4) / (n * 2 - 2)) * 2;
    const at = [6];
    for (let p = size - 7; at.length < n; p -= step) at.splice(1, 0, p);
    at.forEach((cx, i) => at.forEach((cy, j) => {
      if ((i === 0 && (j === 0 || j === n - 1)) || (i === n - 1 && j === 0)) return;
      for (let y = -2; y <= 2; y++) for (let x = -2; x <= 2; x++) set(cx + x, cy + y, Math.max(Math.abs(x), Math.abs(y)) !== 1);
    }));
  }
  const format = (mask) => {
    const bits = ((mask << 10) | (remainder(mask, 10, 0x537) & 0x3ff)) ^ 0x5412;
    const bit = (i) => (bits >> i) & 1;
    for (let i = 0; i <= 5; i++) set(8, i, bit(i));
    set(8, 7, bit(6));
    set(8, 8, bit(7));
    set(7, 8, bit(8));
    for (let i = 9; i < 15; i++) set(14 - i, 8, bit(i));
    for (let i = 0; i < 8; i++) set(size - 1 - i, 8, bit(i));
    for (let i = 8; i < 15; i++) set(8, size - 15 + i, bit(i));
    set(8, size - 8, 1);
  };
  format(0);
  if (v >= 7) {
    const bits = (v << 12) | (remainder(v, 12, 0x1f25) & 0xfff);
    for (let i = 0; i < 18; i++) {
      const [a, b] = [size - 11 + (i % 3), Math.floor(i / 3)];
      set(a, b, (bits >> i) & 1);
      set(b, a, (bits >> i) & 1);
    }
  }
  const words = codewords(bytes, v);
  let k = 0;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let i = 0; i < size; i++) {
      for (const x of [right, right - 1]) {
        const y = ((right + 1) & 2) === 0 ? size - 1 - i : i;
        if (!fixed[y][x] && k < words.length * 8) m[y][x] = (words[k >> 3] >> (7 - (k++ & 7))) & 1;
      }
    }
  }
  const flip = (mask) => {
    for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) if (!fixed[y][x] && MASKS[mask](x, y)) m[y][x] ^= 1;
  };
  let best = 0;
  let least = Infinity;
  for (let i = 0; i < 8; i++) {
    flip(i);
    format(i);
    const p = penalty(m);
    if (p < least) [best, least] = [i, p];
    flip(i);
  }
  flip(best);
  format(best);
  return m;
}

// How hard a code is to read; the mask with the least wins.
function penalty(m) {
  const size = m.length;
  let sum = 0;
  const lines = [...m, ...m[0].map((_, x) => m.map((row) => row[x]))].map((l) => l.join(''));
  for (const l of lines) {
    for (const run of l.match(/0{5,}|1{5,}/g) || []) sum += run.length - 2;
    for (const finder of ['10111010000', '00001011101']) for (let i = l.indexOf(finder); i >= 0; i = l.indexOf(finder, i + 1)) sum += 40;
  }
  let dark = 0;
  for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) {
    dark += m[y][x];
    if (x && y && m[y][x] === m[y][x - 1] && m[y][x] === m[y - 1][x] && m[y][x] === m[y - 1][x - 1]) sum += 3;
  }
  return sum + Math.floor(Math.abs((dark * 20) / (size * size) - 10)) * 10;
}

// Black on white in every style, with the quiet zone that cameras need.
export function qrSVG(text, label = 'QR code') {
  const m = qr(text);
  const n = m.length + 8;
  const path = m.flatMap((row, y) => row.map((on, x) => (on ? `M${x + 4} ${y + 4}h1v1h-1z` : ''))).join('');
  return `<svg class="qr" role="img" aria-label="${label}" viewBox="0 0 ${n} ${n}" shape-rendering="crispEdges"><rect width="${n}" height="${n}" fill="#fff"/><path d="${path}" fill="#000"/></svg>`;
}

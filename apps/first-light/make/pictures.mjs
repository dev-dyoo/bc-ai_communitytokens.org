// Draws the pictures around the page with the page's own code: the link preview, the two icons, and the still
// picture that stands in for a device without WebGL 2.
//   node make/pictures.mjs [FOLDER]     (web/ when no folder is named)
// It needs Node 22 or later and Chrome (CHROME names another program). Chrome draws with its software driver,
// so a second run with the same Chrome gives the same bytes.
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = fileURLToPath(new URL('.', import.meta.url)), web = join(here, '../web'), out = process.argv[2] ?? web;
const work = mkdtempSync(join(tmpdir(), 'first-light-')), sleep = (ms) => new Promise((r) => { setTimeout(r, ms); });
mkdirSync(out, { recursive: true });

// A copy of the page whose camera and sun can stand elsewhere, and whose inner parts can be called.
let code = readFileSync(join(web, 'first-light.js'), 'utf8');
const swap = (old, to) => {
  if (code.split(old).length !== 2) throw new Error(`first-light.js no longer has: ${old}`);
  code = code.replace(old, () => to);
};
swap('const shot = (t) => {', 'const shot = (t) => { if (window.camera) return camera.shot;');
swap('FACE = [-Math.sin(turn)', 'FACE = window.camera ? [-Math.sin(camera.turn), 0, -Math.cos(camera.turn)] : [-Math.sin(turn)');
swap(' th = Math.asin(R / deep) + over * Math.PI / 180', ' th = Math.asin(R / deep) + (window.camera ? camera.over : over) * Math.PI / 180');
swap('size(); home();', 'Object.assign(window, { draw, title, size, ready: true }); size(); home();');
writeFileSync(join(work, 'first-light.js'), code);
writeFileSync(join(work, 'station.js'), readFileSync(join(web, 'station.js')));
writeFileSync(join(work, 'first-light.css'), readFileSync(join(web, 'first-light.css')));
writeFileSync(join(work, 'index.html'), readFileSync(join(web, 'index.html')));
const lettersFile = readFileSync(join(here, '../../../web/fonts/PixelifyCT.ttf')).toString('base64');

// These run in the page.
const inPage = `
const sheet = (w, h) => { const c = document.createElement('canvas'); c.width = w; c.height = h; const x = c.getContext('2d'); x.imageSmoothingEnabled = false; return [c, x]; };
const bytes = async (c, kind) => { const b = new Uint8Array(await (await new Promise((r) => c.toBlob(r, kind, 1))).arrayBuffer()); let s = ''; for (const v of b) s += String.fromCharCode(v); return btoa(s); };
const scene = (t) => { draw(t); const g = document.getElementById('c'), [c, x] = sheet(g.width, g.height); x.drawImage(g, 0, 0); return [c, x]; };
const line = (text) => { // a picture of a line of text in the dots of the site's pixel letters, 92 units each (internal/preview/letters.go), with a dark edge
  const on = []; let at = 0;
  for (const ch of text) {
    if (ch === ' ') { at += 3; continue; }
    const [, k] = sheet(96, 128); k.font = 8000 / 92 + 'px Pixel'; k.fillText(ch, 0, 88); const d = k.getImageData(0, 0, 96, 128).data; let wide = 0;
    for (let b = 0; b < 16; b++) for (let a = 0; a < 12; a++) if (d[((b * 8 + 5) * 96 + a * 8 + 4) * 4 + 3] > 127) { on.push([at + a, b]); wide = Math.max(wide, a + 1); }
    at += wide + 1;
  }
  const [c, x] = sheet(at + 1, 20); x.fillStyle = '#05041c'; for (const [a, b] of on) x.fillRect(a, b, 3, 4); x.fillStyle = '#fff6da'; for (const [a, b] of on) x.fillRect(a + 1, b + 1, 1, 1);
  return c;
};
window.preview = async () => { // the middle square holds the whole name and the whole line, since some apps cut the picture to it
  window.camera = { shot: [0, 0.42, 1.18, 5, 1.0], turn: 0.13, over: 0.9 };
  const [c, x] = scene(48.4); window.camera = null;
  const [name] = sheet(1, 1); title(name, ['FIRST', 'LIGHT']); x.drawImage(name, (c.width - name.width) / 2, 3);
  const [big, y] = sheet(1200, 630), says = line('Watch a sunrise, drawn live.'), w = says.width * 3; y.drawImage(c, 0, -1, c.width * 4, c.height * 4);
  const dark = y.createLinearGradient(0, 530, 0, 585); dark.addColorStop(0, '#02030a00'); dark.addColorStop(1, '#02030acc'); y.fillStyle = dark; y.fillRect(0, 530, 1200, 100);
  y.drawImage(says, Math.round((1200 - w) / 2), 572, w, says.height * 3); return bytes(big, 'image/png');
};
window.still = async () => bytes(scene(47.5)[0], 'image/webp');
window.icon = async () => {
  const N = 30, [c, x] = sheet(N, N), SUN = [19, 17], ink = [];
  const STATION = ['...........11.', '11111......22.', '33333222222222', '11111.2244221.', '.....244443222', '......3333.33.'];
  const tone = { 1: [150, 166, 205], 2: [226, 220, 206], 3: [92, 110, 158], 4: [255, 204, 128] };
  const grain = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];
  for (let b = 0; b < N; b++) for (let a = 0; a < N; a++) {
    const edge = Math.hypot(a - 13, b - 52) - 34, far = Math.hypot(a - SUN[0], b - SUN[1]), g = (grain[(b & 3) * 4 + (a & 3)] + 0.5) / 16;
    let p = edge > 0 ? [[10, 10, 38], [22, 34, 92], [66, 104, 196], [150, 200, 255]][Math.max(0, Math.min(3, Math.floor(3.4 - edge / 2.6 + g - 0.5)))] : edge > -1 ? [255, 206, 150] : [[12, 16, 44], [22, 24, 62]][g > 0.6 ? 1 : 0];
    if (edge < -2.5 && (a * a * 3 + b * 29 + a * b * 7) % 17 < 5 && a < 16 + (b % 3)) p = [255, 196, 96];
    if (far < 7.5 - g * 3) p = far < 5.2 - g * 2 ? [255, 222, 130] : [255, 160, 64];
    const dx = Math.abs(a - SUN[0]), dy = Math.abs(b - SUN[1]); if ((dx === 0 && dy < 11) || (dy === 0 && dx < 11) || (dx === dy && dx < 6)) p = [255, 240, 190];
    if (far < 3.3) p = [255, 255, 255];
    const s = STATION[b - 4]?.[a - 3]; if (s && s !== '.') p = tone[s];
    ink.push(p); x.fillStyle = 'rgb(' + p + ')'; x.fillRect(a, b, 1, 1);
  }
  const runs = {}; // one path for each colour, of pieces that are as long as the colour runs in a row
  for (let b = 0; b < N; b++) for (let a = 0; a < N;) { let n = 1; while (a + n < N && String(ink[b * N + a + n]) === String(ink[b * N + a])) n++; const c = ink[b * N + a].map((v) => v.toString(16).padStart(2, '0')).join(''); runs[c] = (runs[c] ?? '') + 'M' + a + ' ' + b + 'h' + n + 'v1h-' + n + 'z'; a += n; }
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 30" shape-rendering="crispEdges">' + Object.entries(runs).map(([c, d]) => '<path fill="#' + c + '" d="' + d + '"/>').join('');
  const [big, y] = sheet(180, 180); y.drawImage(c, 0, 0, 180, 180); return [await bytes(big, 'image/png'), svg + '</svg>\\n'];
};
new FontFace('Pixel', Uint8Array.from(atob(window.__letters), (c) => c.charCodeAt(0))).load().then((f) => { document.fonts.add(f); return true; });`;

const chrome = spawn(process.env.CHROME ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', ['--headless=new', '--use-angle=swiftshader', '--enable-unsafe-swiftshader',
  '--no-first-run', '--disable-background-networking', '--disable-extensions', '--hide-scrollbars', '--force-color-profile=srgb', '--allow-file-access-from-files', '--remote-debugging-port=0',
  `--user-data-dir=${join(work, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
try {
  const port = join(work, 'profile/DevToolsActivePort');
  for (let k = 0; k < 600 && !(existsSync(port) && readFileSync(port, 'utf8').includes('\n')); k++) await sleep(50);
  const [at, path] = readFileSync(port, 'utf8').trim().split('\n'), ws = new WebSocket(`ws://127.0.0.1:${at}${path}`);
  await new Promise((yes, no) => { ws.onopen = yes; ws.onerror = no; });
  const waits = new Map(); let id = 0, sessionId;
  ws.onmessage = ({ data }) => { const m = JSON.parse(data); if (m.id) { waits.get(m.id)(m); waits.delete(m.id); } };
  const send = (method, params = {}) => new Promise((yes, no) => {
    id += 1; waits.set(id, (m) => (m.error ? no(new Error(`${method}: ${m.error.message}`)) : yes(m.result))); ws.send(JSON.stringify({ id, method, params, sessionId }));
  });
  const run = async (expression) => {
    const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description); return r.result.value;
  };
  const open = async (width, height) => {
    await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false });
    await send('Page.navigate', { url: 'about:blank' }); await send('Page.navigate', { url: pathToFileURL(join(work, 'index.html')).href });
    for (let k = 0; !(await run('Boolean(window.ready)').catch(() => false)); k++) { if (k > 300) throw new Error('the page did not open'); await sleep(100); }
    await run(`window.__letters = '${lettersFile}'; ${inPage}`);
  };
  const { targetInfos } = await send('Target.getTargets');
  sessionId = (await send('Target.attachToTarget', { targetId: targetInfos.find((x) => x.type === 'page').targetId, flatten: true })).sessionId;
  await send('Page.enable');
  const keep = (name, data) => { writeFileSync(join(out, name), data); console.log(name, data.length, 'bytes'); };

  await open(300, 158); // each of these pixels is four by four in the preview
  keep('preview.png', Buffer.from(await run('preview()'), 'base64'));
  const [png, svg] = await run('icon()');
  keep('icon.png', Buffer.from(png, 'base64')); keep('icon.svg', Buffer.from(svg));
  await open(480, 300);
  keep('still.webp', Buffer.from(await run('still()'), 'base64'));
} finally {
  const gone = new Promise((r) => { chrome.once('exit', r); }); chrome.kill(); await Promise.race([gone, sleep(4000)]);
  rmSync(work, { recursive: true, force: true });
}

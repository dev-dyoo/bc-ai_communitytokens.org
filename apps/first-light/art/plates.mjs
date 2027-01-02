// node plates.mjs LIST OUT: takes pictures of First Light with a camera of our own, for draw.py to letter and cut.
//
// LIST is a JSON file with one object for each picture: name, w, h and t, the second of the film. These are free:
//   shot   [angle, distance, height, where it looks], as SHOTS in first-light.js has them
//   over   degrees of the sun over the edge of the Earth
//   turn   where along the edge the sun stands
//   clear  true for the cubes alone, on magenta
//   bare   true for the sky, the Earth and the sun without the cubes
//   spin   [degrees round, degrees down] for a station that turns by itself
// Chrome draws without the graphics card (SwiftShader), so that every run gives the same picture.
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const [list, out] = process.argv.slice(2), WEB = process.env.FIRST_LIGHT_WEB || join(import.meta.dirname, '../web');
const CHROME = process.env.CT_CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
mkdirSync(out, { recursive: true });

// The film's own script, with handles in place of its buttons and its clock.
let film = readFileSync(join(WEB, 'first-light.js'), 'utf8');
const swap = (from, to) => {
  const n = film.split(from).length - 1;
  if (n !== 1) throw new Error(`first-light.js has ${n} times: ${from}`);
  film = film.replace(from, () => to);
};
swap('W = Math.ceil(w / k); H = Math.ceil(h / k);', '[W, H] = [plate.w, plate.h];');
swap('[, angle, far, up, look] = shot(t)', '[, angle, far, up, look] = plate.shot ? [0, ...plate.shot] : shot(t)');
swap('turn = wide > 1 ? 0.1 : 0.34', 'turn = plate.turn ?? (wide > 1 ? 0.1 : 0.34)');
swap('over = t < 38 ?', 'over = plate.over != null ? plate.over : t < 38 ?');
swap('cam = [Math.sin(angle) * D, up, Math.cos(angle) * D]', 'cam = plate.spin ? spun(D) : [Math.sin(angle) * D, up, Math.cos(angle) * D]');
swap('gl.drawArrays(gl.TRIANGLES, 0, 3);\n  const hk', 'if (plate.clear) { gl.clearColor(1, 0, 1, 1); gl.clear(gl.COLOR_BUFFER_BIT); } else gl.drawArrays(gl.TRIANGLES, 0, 3);\n  const hk');
swap('gl.drawArraysInstanced(gl.TRIANGLES, 0, 36, MANY);', 'if (!plate.bare) gl.drawArraysInstanced(gl.TRIANGLES, 0, 36, MANY);');
swap('if (shine > 0 && ahead2 > 0)', 'if (shine > 0 && ahead2 > 0 && !plate.clear)');
const end = film.indexOf('\n}\n', film.indexOf('\nfunction draw(t) {'));
if (end < 0) throw new Error('first-light.js has no function draw');
film = film.slice(0, end + 3) + [ // what follows are the captions, the music and the buttons
  'let at = 0;',
  'const spun = (D) => { const [a, b] = plate.spin.map((v) => v * Math.PI / 180); return [Math.sin(a) * Math.cos(b) * D, Math.sin(b) * D, Math.cos(a) * Math.cos(b) * D]; };',
  'window.take = (p) => { window.plate = p; size(); draw(p.t); return canvas.toDataURL("image/png").slice(22); };',
  'window.ready = true;',
  '} finally {}\n}\n',
].join('\n');
const names = new Set([...film.matchAll(/\$\('([\w-]+)'\)/g)].map((m) => m[1]).filter((n) => n !== 'c'));
const page = ['<!DOCTYPE html><meta charset="utf-8"><canvas id="c"></canvas>', ...[...names].map((n) => `<i id="${n}"></i>`),
  '<script>window.plate = { w: 320, h: 180 };', readFileSync(join(WEB, 'station.js'), 'utf8'), '</script><script>', film, '</script>'].join('\n');

const sleep = (ms) => new Promise((r) => { setTimeout(r, ms); }), profile = mkdtempSync(join(tmpdir(), 'first-light-'));
writeFileSync(join(profile, 'page.html'), page);
const chrome = spawn(CHROME, ['--headless=new', '--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--no-first-run',
  '--disable-background-networking', '--disable-extensions', '--force-color-profile=srgb', '--remote-debugging-port=0', `--user-data-dir=${profile}`, 'about:blank'], { stdio: 'ignore' });
try {
  const port = join(profile, 'DevToolsActivePort');
  for (let k = 0; k < 400 && !(existsSync(port) && readFileSync(port, 'utf8').includes('\n')); k++) await sleep(50);
  const [p, path] = readFileSync(port, 'utf8').trim().split('\n'), ws = new WebSocket(`ws://127.0.0.1:${p}${path}`);
  await new Promise((r, no) => { ws.onopen = r; ws.onerror = no; });
  let id = 0, sessionId;
  const waits = new Map();
  ws.onmessage = ({ data }) => {
    const m = JSON.parse(data);
    if (m.id) { waits.get(m.id)(m); waits.delete(m.id); } else if (/exceptionThrown|consoleAPICalled/.test(m.method)) console.error(JSON.stringify(m.params).slice(0, 600));
  };
  const send = (method, params = {}) => new Promise((yes, no) => {
    id += 1;
    waits.set(id, (m) => (m.error ? no(new Error(`${method}: ${m.error.message}`)) : yes(m.result)));
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  });
  const run = async (expression) => {
    const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description);
    return r.result.value;
  };
  const { targetInfos } = await send('Target.getTargets');
  sessionId = (await send('Target.attachToTarget', { targetId: targetInfos.find((x) => x.type === 'page').targetId, flatten: true })).sessionId;
  await send('Page.enable');
  await send('Runtime.enable');
  await send('Page.navigate', { url: `file://${join(profile, 'page.html')}` });
  for (let k = 0; !(await run('Boolean(window.ready)').catch(() => false)); k++) {
    if (k > 300) throw new Error('the film did not start');
    await sleep(100);
  }
  for (const plate of JSON.parse(readFileSync(list, 'utf8'))) {
    writeFileSync(join(out, `${plate.name}.png`), Buffer.from(await run(`take(${JSON.stringify(plate)})`), 'base64'));
  }
} finally {
  const gone = new Promise((r) => { chrome.once('exit', r); });
  chrome.kill();
  await Promise.race([gone, sleep(4000)]);
  rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
}

// Prints the whole of First Light as one file that works from disk, without the internet.
//   node hosting/one-file.mjs > first-light.html
// The scripts and the styles go into the page. What belongs to the address on the internet stays out: the link
// preview, the icons and the link to this very file. Its own policy lets the file load nothing from elsewhere.
import { readFileSync } from 'node:fs';

const read = (name) => readFileSync(new URL(`../web/${name}`, import.meta.url), 'utf8');
let page = read('index.html');
const swap = (old, to) => {
  const parts = page.split(old);
  if (parts.length !== 2) throw new Error(`web/index.html has ${parts.length - 1} of: ${old}`);
  page = parts.join(to);
};
const script = (name) => {
  const text = read(name);
  if (/<\/script/i.test(text)) throw new Error(`${name} holds the end of a script`);
  swap(`<script src="${name}"></script>`, `<script>\n${text}</script>`);
};

swap('<link rel="stylesheet" href="first-light.css">', `<style>\n${read('first-light.css')}</style>`);
swap('<meta name="theme-color"', '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; script-src \'unsafe-inline\'; style-src \'unsafe-inline\'">\n<meta name="theme-color"');
swap('<img id="still" alt="" hidden>\n', '');
swap(/<img class="behind"[^>]*>/, '');
swap(/<a class="download".*<\/a>\n/, '');
script('station.js');
script('first-light.js');
page = page.replace(/<(?:meta property="og:|meta name="twitter:|link rel="(?:canonical|icon|apple-touch-icon)").*>\n/g, '');
process.stdout.write(page);

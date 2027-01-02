// First Light: one minute, drawn and played by the visitor's device. station.js comes first and holds the cubes.
{
// ---- what is true: a line from our trial on community computers, 1 January 2027
const SAID = { text: 'A soft stretch, like a slow sunrise.', who: 'Tara the Space Red Panda', model: 'inkling-2-mini', box: 'sev' };
const THANKS = ['runeweave-ai', 'treeislandai', 'krugpalace', 'wall-e', 'sev'];
const WIDE = ['A SOFT STRETCH,', 'LIKE A SLOW', 'SUNRISE.'], TALL = ['A SOFT', 'STRETCH,', 'LIKE A', 'SLOW', 'SUNRISE.'];
const LENGTH = 62, BAR = 2.5, COVER = 47.5; // seconds: the whole piece, one bar of its music, and the moment behind the start screen
const STILLS = [20, 37.6, 46.8, 53]; // the letters, the station at night, the sunrise, the thanks

// ---- small tools
const $ = (id) => document.getElementById(id), clamp = (x, a = 0, b = 1) => Math.min(b, Math.max(a, x));
const ease = (a, b, x) => { const t = clamp((x - a) / (b - a)); return t * t * (3 - 2 * t); }, mix = (a, b, t) => a + (b - a) * t;
let dice = 41; const chance = () => { dice = Math.imul(dice ^ (dice >>> 15), 0x2c1b3c6d) + 0x6d2b79f5 | 0; return ((dice ^ (dice >>> 13)) >>> 0) / 4294967296; };
const sub = (a, b) => a.map((x, i) => x - b[i]), dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2], unit = (a) => { const l = Math.hypot(...a); return a.map((x) => x / l); };
const cross = (a, b) => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]];

// ---- the name of the piece in the letters of its box (name() in ../art/draw.py): how wide each one is, then its rows from the top, each as how often it comes and its dots as bits
const NAME = { F: [21, 6, 0x1fffff, 3, 0x1fc000, 5, 0x1ffff0, 8, 0x1fc000], I: [8, 22, 0xff], R: [24, 1, 0xfffff0, 1, 0xfffff8, 1, 0xfffffc, 3, 0xfffffe, 3, 0xfe00fe, 3, 0xfffffe, 1, 0xfffffc, 1, 0xfffff8, 1, 0xfe3fe0, 1, 0xfe1fe0, 1, 0xfe0ff0, 1, 0xfe0ff8, 1, 0xfe07fc, 1, 0xfe03fc, 1, 0xfe03fe, 1, 0xfe01ff], S: [23, 1, 0xffff8, 1, 0x1ffffc, 1, 0x3ffffe, 3, 0x7fffff, 2, 0x7f0000, 1, 0x7ffff8, 1, 0x7ffffc, 1, 0x7ffffe, 1, 0x3fffff, 1, 0x1fffff, 1, 0xfffff, 2, 0x7f, 3, 0x7fffff, 1, 0x3ffffe, 1, 0x1ffffc, 1, 0xffff8], T: [23, 6, 0x7fffff, 16, 0x7f00], L: [21, 16, 0x1fc000, 6, 0x1fffff], G: [24, 1, 0x1ffff8, 1, 0x3ffffc, 1, 0x7ffffe, 3, 0xffffff, 5, 0xfe0000, 5, 0xfe0fff, 3, 0xffffff, 1, 0x7ffffe, 1, 0x3ffffc, 1, 0x1ffff8], H: [24, 8, 0xfe007f, 6, 0xffffff, 8, 0xfe007f] };
const DAWN = [[255, 251, 230], [255, 240, 168], [255, 216, 78], [255, 174, 46], [255, 122, 44], [240, 70, 60]], GRAIN = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];
function title(to, lines) { // the colours of a sunrise, light on the upper and left edges, a side below, and a dark line around it all
  const CAP = 22, STEP = CAP + 6, EDGE = 2, DROP = 3, wide = (line) => [...line].reduce((n, ch) => n + (ch === ' ' ? 8 : NAME[ch][0] + 4), -4), most = Math.max(...lines.map(wide));
  const dots = [], ink = to.getContext('2d'), w = to.width = most + 2 * EDGE, h = to.height = (lines.length - 1) * STEP + CAP + 2 * EDGE + DROP, full = new Uint8Array(w * h), on = (x, y) => full[y * w + x];
  lines.forEach((line, row) => { let x = EDGE + (most - wide(line) >> 1); for (const ch of line) { if (ch === ' ') { x += 8; continue; } const [across, ...runs] = NAME[ch]; let y = EDGE + row * STEP; for (let r = 0; r < runs.length; r += 2) for (let n = 0; n < runs[r]; n++, y++) for (let k = 0; k < across; k++) if (runs[r + 1] >> (across - 1 - k) & 1) { full[y * w + x + k] = 1; dots.push([x + k, y, (y - EDGE) % STEP / (CAP - 1)]); } x += across + 4; } });
  const fill = (c, x, y, a = 1, b = 1) => { ink.fillStyle = `rgb(${c.map(Math.round)})`; ink.fillRect(x, y, a, b); }, all = (f) => dots.forEach(([x, y, v]) => f(x, y, v)), toward = (c, d, k) => c.map((v, i) => v * (1 - k) + d[i] * k), WHITE = [255, 255, 255];
  all((x, y) => { fill([11, 6, 32], x - 2, y - 1, 5, 3 + DROP); fill([11, 6, 32], x - 1, y - 2, 3, 5 + DROP); });
  all((x, y) => fill([138, 31, 74], x, y + 1, 1, DROP)); all((x, y) => { if (!on(x, y + 1) && !on(x, y + 2) && !on(x, y + 3)) fill([74, 16, 56], x, y + DROP); });
  const top = (x, y) => on(x, y) && !on(x, y - 1);
  all((x, y, v) => {
    let c = DAWN[Math.min(5, Math.floor(v ** 0.92 * 5 + (GRAIN[(y & 3) * 4 + (x & 3)] + 0.5) / 16))]; const lit = top(x, y) && (top(x - 1, y) || top(x + 1, y));
    if (lit) c = WHITE; else { if (!on(x - 1, y)) c = toward(c, WHITE, 0.55); if (!on(x + 1, y)) c = toward(c, [192, 42, 60], 0.2); } if (!on(x, y + 1)) c = toward(c, [168, 32, 63], 0.38); fill(c, x, y);
  });
}

// ---- letters of 5 by 7 dots, each row a number of five bits
const FONT = { A: [14,17,17,31,17,17,17], C: [14,17,16,16,16,17,14], E: [31,16,16,30,16,16,31], F: [31,16,16,30,16,16,16], H: [17,17,17,31,17,17,17], I: [14,4,4,4,4,4,14], K: [17,18,20,24,20,18,17], L: [16,16,16,16,16,16,31], N: [17,25,21,19,17,17,17], O: [14,17,17,17,17,17,14], R: [30,17,17,30,20,18,17], S: [15,16,16,14,1,1,30], T: [31,4,4,4,4,4,4], U: [17,17,17,17,17,17,14], W: [17,17,17,21,21,27,17], ',': [0,0,0,0,4,4,8], '.': [0,0,0,0,0,4,4] };
const CUBE = 0.35, DOT = CUBE * 2;
function letters(lines) {
  const got = [], high = lines.length * 9 - 2;
  lines.forEach((text, row) => { const wide = text.length * 6 - 1; [...text].forEach((ch, n) => (FONT[ch] || []).forEach((bits, y) => { for (let x = 0; x < 5; x++) if (bits >> (4 - x) & 1) for (let k = 0; k < 16; k++) got.push([(n * 6 + x - wide / 2) * DOT + (k & 1) * CUBE, (high / 2 - row * 9 - y) * DOT + (k >> 1 & 1) * CUBE, ((k >> 2) - 1.5) * CUBE]); })); });
  return { got, wide: Math.max(...lines.map((l) => l.length)) * 6 * DOT, high: high * DOT };
}

// ---- the station from its bytes, with a little shade where many cubes meet
const bytes = Uint8Array.from(atob(STATION.data), (c) => c.charCodeAt(0)), MANY = bytes.length / 5, [SX, SY, SZ] = STATION.size, full = new Uint8Array(SX * SY * SZ), cell = (x, y, z) => x < 0 || y < 0 || z < 0 || x >= SX || y >= SY || z >= SZ ? 0 : full[(z * SY + y) * SX + x];
const cubes = Array.from({ length: MANY }, (_, i) => { const [x, y, z, a, b] = bytes.subarray(i * 5, i * 5 + 5), v = a | b << 8; full[(z * SY + y) * SX + x] = 1; return { x, y, z, c: [(v >> 10 & 31) / 31, (v >> 5 & 31) / 31, (v & 31) / 31] }; });
for (const q of cubes) { let n = 0; for (let a = -1; a < 2; a++) for (let b = -1; b < 2; b++) for (let c = -1; c < 2; c++) n += cell(q.x + a, q.y + b, q.z + c); q.shade = 1 - clamp((n - 9) / 18) * 0.5; q.home = [(q.x - SX / 2 + 0.5) * CUBE, (q.y - SY / 2 + 0.5) * CUBE, (q.z - SZ / 2 + 0.5) * CUBE]; q.lot = chance(); }
cubes.sort((a, b) => a.home[0] - b.home[0] || a.lot - b.lot);

// ---- shaders
const QUANT = `float bay(vec2 p){ivec2 q=ivec2(p)&3;int m[16]=int[16](0,8,2,10,12,4,14,6,3,11,1,9,15,7,13,5);return (float(m[q.y*4+q.x])+.5)/16.;}
vec3 ink(vec3 c,vec2 p){c=pow(clamp(c,0.,1.),vec3(.4545));return floor(c*15.+bay(p))/15.;}`;
const SKY = `#version 300 es
precision highp float;uniform vec2 uSize;uniform vec3 uCam,uX,uY,uZ,uSun,uMid;uniform float uTan,uT,uR,uStar;out vec4 o;${QUANT}
float h(vec3 p){p=fract(p*.3183+.1);p*=17.;return fract(p.x*p.y*p.z*(p.x+p.y+p.z));}
float n(vec3 x){vec3 i=floor(x),f=fract(x);f=f*f*(3.-2.*f);return mix(mix(mix(h(i),h(i+vec3(1,0,0)),f.x),mix(h(i+vec3(0,1,0)),h(i+vec3(1,1,0)),f.x),f.y),mix(mix(h(i+vec3(0,0,1)),h(i+vec3(1,0,1)),f.x),mix(h(i+vec3(0,1,1)),h(i+vec3(1,1,1)),f.x),f.y),f.z);}
float fb(vec3 p){return n(p)*.5+n(p*2.03+3.)*.26+n(p*4.1+7.)*.14+n(p*8.3+1.)*.1;}
void main(){vec2 uv=(gl_FragCoord.xy/uSize*2.-1.)*vec2(uSize.x/uSize.y,1.)*uTan;vec3 d=normalize(uX*uv.x+uY*uv.y-uZ),e=uCam-uMid;float b=dot(e,d),c=dot(e,e)-uR*uR,q=b*b-c;vec3 col=vec3(0);
 float near=sqrt(max(dot(e,e)-b*b,0.)),alt=(near-uR)/uR;
 if(q>0.&&b<0.){vec3 p=(uCam+d*(-b-sqrt(q))-uMid)/uR;float a=uT*.0045;vec3 g=vec3(p.x,p.y*cos(a)-p.z*sin(a),p.y*sin(a)+p.z*cos(a));
  float land=smoothstep(.5,.53,fb(g*5.5+2.)),cloud=smoothstep(.52,.78,fb(g*vec3(9,9,15)+11.)),day=dot(p,uSun),lit=smoothstep(-.06,.2,day);
  vec3 sea=vec3(.01,.06,.17),soil=mix(vec3(.05,.13,.05),vec3(.25,.19,.09),n(g*26.));vec3 ground=mix(sea,soil,land);ground=mix(ground,vec3(.75,.8,.88),cloud*.85);
  float dusk=smoothstep(-.1,.02,day)*(1.-smoothstep(.02,.22,day));col=ground*(lit*1.15*vec3(1.,.97,.9)+dusk*vec3(.9,.32,.1)*.35+vec3(.012,.018,.04));
  vec3 s=reflect(-uSun,p);col+=vec3(1.,.6,.25)*pow(max(dot(-d,normalize(uSun+(-d)))*.0+max(dot(s,-d),0.),0.),40.)*(1.-land)*lit*.9;
  float town=fb(g*17.+4.);vec3 w=g*760.,wi=floor(w);float lamp=step(.985-.42*smoothstep(.5,.74,town),h(wi))*smoothstep(.45,.6,town)*land;col+=vec3(1.,.66,.25)*lamp*(1.-lit)*(1.-cloud*.7)*(.5+.5*h(wi+5.))*1.1;
  float rim=pow(1.-max(dot(p,-d),0.),5.);col+=vec3(.16,.42,1.)*rim*(lit*.9+.02)+vec3(1.,.4,.1)*rim*dusk*.5;
 }else{vec3 t=normalize(e+d*max(-b,0.));float day=dot(t,uSun),lit=smoothstep(-.16,.1,day),air=exp(-alt*95.)*step(b,0.);
  vec3 blue=mix(vec3(.05,.2,.75),vec3(.5,.8,1.),exp(-alt*240.)),red=vec3(1.,.42,.1)*exp(-alt*330.);float toward=pow(max(dot(d,uSun),0.),7.);
  col=blue*air*(lit*(.25+.9*toward)+.012)+red*smoothstep(-.14,-.02,day)*toward*1.3*step(b,0.);
  vec3 k=floor(d*190.);float st=step(.9975,h(k))*h(k+9.);col+=vec3(.8,.88,1.)*st*(1.-clamp(lit*air*3.,0.,1.))*(1.-uStar*.7);
  col+=vec3(.05,.3,.16)*exp(-pow((alt-.0105)*420.,2.))*(1.-lit)*.1;
  col+=vec3(1.,.95,.8)*smoothstep(.99988,.99994,dot(d,uSun))*3.;}
 o=vec4(ink(col,gl_FragCoord.xy),1);}`;
const FULL = `#version 300 es
void main(){vec2 p=vec2(gl_VertexID==1?3.:-1.,gl_VertexID==2?3.:-1.);gl_Position=vec4(p,0,1);}`;
const CUBEV = `#version 300 es
precision highp float;layout(location=0)in vec3 aP;layout(location=1)in vec3 aN;layout(location=2)in vec3 iHome;layout(location=3)in vec4 iWord;layout(location=4)in vec4 iCol;layout(location=5)in vec2 iLot;
uniform mat4 uPV;uniform float uT,uCount;uniform vec3 uHero;out vec3 vN,vC,vW;out float vGlow;
mat3 turn(vec3 a,float t){a=normalize(a);float s=sin(t),c=cos(t),k=1.-c;return mat3(c+a.x*a.x*k,a.x*a.y*k+a.z*s,a.x*a.z*k-a.y*s,a.x*a.y*k-a.z*s,c+a.y*a.y*k,a.y*a.z*k+a.x*s,a.x*a.z*k+a.y*s,a.y*a.z*k-a.x*s,c+a.z*a.z*k);}
vec3 air(float l,float m){float w=l*6.2832+uT*.16,r=31.+7.*sin(m*40.)+4.*sin(w*3.+uT*.5);return vec3(cos(w)*r,sin(w*2.+uT*.3)*7.+6.*sin(m*71.+w)+2.,sin(w)*r*.8);}
void main(){float l=iLot.x,m=iLot.y;vec3 f=air(l,m),p=f;
 float a=iWord.w>.5?smoothstep(0.,1.,(uT-11.5-m*2.6)/2.6):0.;vec3 bend=vec3(sin(m*90.),cos(m*50.),sin(l*60.))*7.;p=mix(f,iWord.xyz,a)+bend*sin(a*3.1416)*.8;
 float spare=(1.-step(.5,iWord.w))*smoothstep(11.5,15.5,uT)*(1.-smoothstep(25.,28.,uT));p=mix(p,vec3(p.x*1.25,p.y*1.1+3.,-abs(p.z)*.7-16.),spare); float g=smoothstep(0.,1.,(uT-25.6-iLot.x*1.5-abs(iHome.x)/15.4*7.)/3.),sw=sin(g*3.1416);p=mix(p,iHome,g)+(bend*.7+vec3(0,4,0))*sw;
 float still=max(a*(1.-step(.0001,g)),step(.9999,g)),size=mix(.24,.352,still),alive=step(float(gl_InstanceID),uCount)*smoothstep(0.,1.5,uT);
 if(gl_InstanceID==0&&uT<11.){p=mix(uHero,p,smoothstep(9.,11.,uT));size=mix(1.1,size,smoothstep(8.,11.,uT));alive=1.;}
 mat3 r=turn(vec3(sin(m*9.),cos(l*7.),sin(m*5.+1.)),(1.-still)*(uT*(.6+m)+m*20.));vec3 w=p+r*aP*size*alive;vN=r*aN;vW=w;vC=mix(iCol.rgb,vec3(1.,.9,.68),a*(1.-g));vGlow=a*(1.-g)*smoothstep(13.5,16.,uT);vC*=mix(1.,iCol.a,still*step(.9999,g));gl_Position=uPV*vec4(w,1);}`;
const CUBEF = `#version 300 es
precision highp float;in vec3 vN,vC,vW;in float vGlow;uniform vec3 uSun,uCam;uniform float uDawn,uLamp;out vec4 o;${QUANT}
void main(){vec3 n=normalize(vN),v=normalize(uCam-vW),base=pow(vC,vec3(2.2))*1.25+.01;float s=max(dot(n,uSun),0.),key=max(dot(n,normalize(vec3(-.55,.6,.58))),0.),up=n.y*.5+.5,rim=pow(1.-max(dot(n,v),0.),3.);
 vec3 c=base*(vec3(.16,.22,.42)*key*(1.-uDawn*.4)+vec3(.016,.02,.045)+vec3(.05,.13,.3)*(1.-up)*uDawn*.8+vec3(1.6,1.2,.78)*s*uDawn+vec3(.13,.15,.19)*uDawn*key)+vec3(1.,.62,.28)*rim*uDawn*pow(max(dot(-v,uSun),0.),2.)*1.1;
 c=mix(c,base*(.34+.85*max(n.z,0.)),vGlow);c+=base*uLamp*vec3(1.,.75,.4)*.2;o=vec4(ink(c,gl_FragCoord.xy),1);}`;
const STAR = `#version 300 es
precision highp float;uniform vec2 uSize,uAt;uniform float uStar;out vec4 o;${QUANT}
void main(){vec2 p=(gl_FragCoord.xy-uAt)/min(uSize.x,uSize.y);float r=length(p),a=atan(p.y,p.x);float ray=0.;for(int i=0;i<4;i++){float t=.26+float(i)*.7854;vec2 k=vec2(cos(t),sin(t));float along=abs(dot(p,k)),off=abs(dot(p,vec2(-k.y,k.x))),len=i==0?.62:i==2?.4:.24;ray+=smoothstep(.011*(1.-along/len),0.,off)*max(0.,1.-along/len);}
 float c=uStar*(exp(-r*26.)*1.6+exp(-r*9.)*.26+ray*.75+smoothstep(.03,.022,r));vec3 k=mix(vec3(1.,.5,.16),vec3(1.,.96,.84),clamp(c*1.3,0.,1.));o=vec4(ink(k*clamp(c,0.,1.),gl_FragCoord.xy),1);}`;

// ---- what the page shows: one of its screens, or the piece alone
let playing = false, step = -1, sound = null; const calm = matchMedia('(prefers-reduced-motion: reduce)');
const screen = (name) => { document.body.className = name; for (const id of ['start', 'end', 'steps', 'trouble']) $(id).hidden = id !== name; $('words').hidden = $('note').hidden = !(name === 'steps' || name === 'piece'); };
function trouble(lost) { // the sentence, in place of a black or frozen page
  playing = false; if (sound) sound.stop(); sound = null; screen('trouble'); $('veil').style.opacity = 0; $('c').hidden = true; $('retry').hidden = !lost;
  const still = $('still'); if (still) { still.src = 'still.webp'; still.hidden = false; }
}

// ---- the graphics card
const canvas = $('c'), gl = canvas.getContext('webgl2', { antialias: false, alpha: false, powerPreference: 'high-performance' });
if (!gl) trouble(false); else try {
canvas.addEventListener('webglcontextlost', () => trouble(true));
const program = (v, f) => { const p = gl.createProgram(); for (const [k, s] of [[gl.VERTEX_SHADER, v], [gl.FRAGMENT_SHADER, f]]) { const x = gl.createShader(k); gl.shaderSource(x, s); gl.compileShader(x); gl.attachShader(p, x); } gl.linkProgram(p); if (!gl.getProgramParameter(p, gl.LINK_STATUS)) throw new Error(`a shader did not link: ${gl.getProgramInfoLog(p)}`); const u = {}; for (let i = 0; i < gl.getProgramParameter(p, gl.ACTIVE_UNIFORMS); i++) { const { name } = gl.getActiveUniform(p, i); u[name] = gl.getUniformLocation(p, name); } return { p, u }; };
const sky = program(FULL, SKY), box = program(CUBEV, CUBEF), star = program(FULL, STAR), none = gl.createVertexArray(), vao = gl.createVertexArray();
const corner = []; for (let d = 0; d < 3; d++) for (const s of [-0.5, 0.5]) { const u = (d + 1) % 3, v = (d + 2) % 3, at = (a, b) => { const q = [0, 0, 0], n = [0, 0, 0]; q[d] = s; q[u] = a; q[v] = b; n[d] = s * 2; return [...q, ...n]; }, [A, B, C, D] = [at(-0.5, -0.5), at(0.5, -0.5), at(0.5, 0.5), at(-0.5, 0.5)]; corner.push(...(s > 0 ? [A, B, C, A, C, D] : [A, C, B, A, D, C]).flat()); }
const buffer = (data) => { const b = gl.createBuffer(); gl.bindBuffer(gl.ARRAY_BUFFER, b); gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW); return b; };
gl.bindVertexArray(vao); buffer(new Float32Array(corner)); for (const [k, o] of [[0, 0], [1, 12]]) { gl.enableVertexAttribArray(k); gl.vertexAttribPointer(k, 3, gl.FLOAT, false, 24, o); }
const each = (k, n, data) => { const b = buffer(data); gl.enableVertexAttribArray(k); gl.vertexAttribPointer(k, n, gl.FLOAT, false, 0, 0); gl.vertexAttribDivisor(k, 1); return b; };
each(2, 3, new Float32Array(cubes.flatMap((q) => q.home))); const wordAt = each(3, 4, new Float32Array(MANY * 4)); each(4, 4, new Float32Array(cubes.flatMap((q) => [...q.c, q.shade]))); each(5, 2, new Float32Array(cubes.flatMap(() => [chance(), chance()])));

let W = 0, H = 0, words = null, shape = '';
function size() {
  const dpr = devicePixelRatio || 1, w = Math.max(1, innerWidth * dpr), h = Math.max(1, innerHeight * dpr), k = Math.max(1, Math.round(Math.min(w, h) / 330)); W = Math.ceil(w / k); H = Math.ceil(h / k); canvas.width = W; canvas.height = H;
  const tall = innerHeight >= innerWidth;
  for (const at of document.querySelectorAll('.letters')) { // one line in a wide window and two in an upright one, in whole pixels of the screen
    const words = tall && at.closest('.more'), room = tall ? Math.min(innerWidth * (words ? 0.6 : 0.86) / 120, innerHeight * (words ? 0.15 : 0.26) / 57) : Math.min(innerWidth * 0.6 / 249, innerHeight * 0.165 / 29);
    title(at, tall ? ['FIRST', 'LIGHT'] : ['FIRST LIGHT']); at.style.width = `${at.width * Math.max(1, Math.floor(Math.min(room, 7) * dpr)) / dpr}px`;
  }
  const now = W / H > 1 ? 'wide' : 'tall'; if (now === shape) return; shape = now; words = letters(now === 'wide' ? WIDE : TALL);
  const spots = words.got.sort((a, b) => a[0] - b[0]), data = new Float32Array(MANY * 4), step = MANY / spots.length; spots.forEach((q, i) => data.set([...q, 1], Math.floor(i * step) * 4)); gl.bindBuffer(gl.ARRAY_BUFFER, wordAt); gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW);
}
addEventListener('resize', () => { size(); if (!playing) draw(at); });

// ---- the score of the camera: time, angle, distance (in parts of what has to fit), height, where it looks
const SHOTS = [[0, -0.55, 1.25, 3, -7], [10, -0.3, 1.2, 4, -6], [15, -0.2, 1.12, 3, -2.5], [25, 0.16, 1.07, 2, -2.5], [32, 0.95, 1.1, 9, -3], [39, 0.62, 1.28, 6, -5], [45, 0.42, 1.34, 4.5, -6], [54, 0.3, 1.5, 4, -6.5], [LENGTH, 0.22, 1.9, 5, -8]];
const shot = (t) => { let i = 0; while (i < SHOTS.length - 2 && t > SHOTS[i + 1][0]) i++; const a = SHOTS[i], b = SHOTS[i + 1], k = ease(a[0], b[0], t); return a.map((x, d) => mix(x, b[d], k)); };
const R = 620, MID = [0, -R - 52, 0], TAN = Math.tan(27 * Math.PI / 180);

function draw(t) {
  const wide = W / H, turn = wide > 1 ? 0.1 : 0.34, FACE = [-Math.sin(turn), 0, -Math.cos(turn)], tan = wide > 1 ? TAN : TAN * 1.18, [, angle, far, up, look] = shot(t), fitW = Math.max((words.wide / 2) / (tan * wide), (words.high / 2 + (wide > 1 ? 0 : 5)) / tan) + 4, fitS = Math.max(17.5 / (tan * wide), 11 / tan) + 9, D = mix(fitW, fitS, ease(25, 31, t)) * far;
  const cam = [Math.sin(angle) * D, up, Math.cos(angle) * D], z = unit(sub(cam, [0, look, 0])), x = unit(cross([0, 1, 0], z)), y = cross(z, x), down = sub(MID, cam), deep = Math.hypot(...down), d = down.map((v) => v / deep);
  // the sun stands so many degrees over the edge of the Earth, at one place of the sky
  const over = t < 38 ? -24 + t * 0.15 : t < 45 ? mix(-18.3, -0.3, ease(37, 45, t)) : t < 46 ? mix(-0.3, 0.7, ease(45, 46, t)) : 0.7 + 10 * ease(45, LENGTH + 4, t), ahead = unit(sub(FACE, d.map((v) => v * dot(FACE, d)))), th = Math.asin(R / deep) + over * Math.PI / 180, sun = d.map((v, i) => v * Math.cos(th) + ahead[i] * Math.sin(th)), dawn = ease(-0.3, 1.1, over), shine = ease(-0.25, 0.35, over) * (1 - 0.25 * ease(50, LENGTH, t));
  const n = 0.5, f = 400, px = 1 / (tan * wide), py = 1 / tan, V = [x[0], y[0], z[0], 0, x[1], y[1], z[1], 0, x[2], y[2], z[2], 0, -dot(x, cam), -dot(y, cam), -dot(z, cam), 1], PV = new Float32Array(16); for (let c = 0; c < 4; c++) { PV[c * 4] = V[c * 4] * px; PV[c * 4 + 1] = V[c * 4 + 1] * py; PV[c * 4 + 2] = V[c * 4 + 2] * (f + n) / (n - f) + V[c * 4 + 3] * 2 * f * n / (n - f); PV[c * 4 + 3] = -V[c * 4 + 2]; }
  gl.viewport(0, 0, W, H); gl.disable(gl.BLEND); gl.disable(gl.DEPTH_TEST); gl.clear(gl.DEPTH_BUFFER_BIT); gl.bindVertexArray(none); gl.useProgram(sky.p); let u = sky.u; gl.uniform2f(u.uSize, W, H); gl.uniform3fv(u.uCam, cam); gl.uniform3fv(u.uX, x); gl.uniform3fv(u.uY, y); gl.uniform3fv(u.uZ, z); gl.uniform3fv(u.uSun, sun); gl.uniform3fv(u.uMid, MID); gl.uniform1f(u.uTan, tan); gl.uniform1f(u.uT, t); gl.uniform1f(u.uR, R); gl.uniform1f(u.uStar, shine); gl.drawArrays(gl.TRIANGLES, 0, 3);
  const hk = clamp(t / 10), hx = mix(-0.75, 0.25, hk) * tan * wide * 16, hy = mix(0.35, 0.05, hk) * tan * 16, hero = [0, 1, 2].map((i) => cam[i] - z[i] * 16 + x[i] * hx + y[i] * hy);
  gl.enable(gl.DEPTH_TEST); gl.enable(gl.CULL_FACE); gl.bindVertexArray(vao); gl.useProgram(box.p); u = box.u; gl.uniformMatrix4fv(u.uPV, false, PV); gl.uniform1f(u.uT, t); gl.uniform1f(u.uCount, t < 3.5 ? 0 : MANY * ease(3.5, 12.5, t) ** 2.2); gl.uniform3fv(u.uHero, hero); gl.uniform3fv(u.uSun, sun); gl.uniform3fv(u.uCam, cam); gl.uniform1f(u.uDawn, dawn); gl.uniform1f(u.uLamp, ease(33, 38, t) * (1 - ease(40.5, 42, t)) + ease(46, 50, t) * 0.5); gl.drawArraysInstanced(gl.TRIANGLES, 0, 36, MANY); gl.disable(gl.CULL_FACE);
  const ahead2 = -dot(sun, z); if (shine > 0 && ahead2 > 0) { gl.disable(gl.DEPTH_TEST); gl.enable(gl.BLEND); gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_COLOR); gl.bindVertexArray(none); gl.useProgram(star.p); gl.uniform2f(star.u.uSize, W, H); gl.uniform2f(star.u.uAt, (dot(sun, x) / ahead2 * px * 0.5 + 0.5) * W, (dot(sun, y) / ahead2 * py * 0.5 + 0.5) * H); gl.uniform1f(star.u.uStar, shine); gl.drawArrays(gl.TRIANGLES, 0, 3); }
  $('veil').style.opacity = 1 - ease(0, 2, t) + ease(LENGTH - 1.5, LENGTH, t) * 0.25;
}

// ---- the captions follow the clock of the piece. The cubes spell the line themselves, so the caption says whose it is.
let said = 0;
function tell(t) {
  const late = t > 40, say = late ? 2 : 1;
  if (say !== said) {
    said = say; $('words').className = late ? 'high' : 'low'; $('line').textContent = late ? '' : `“${SAID.text}” `;
    $('who').textContent = late ? 'Thank you to the computers that answered' : SAID.who;
    const more = late ? THANKS.join(', ') : `Written by the AI model ${SAID.model} on the community computer ${SAID.box}.`;
    $('by').replaceChildren(...more.split(/(\S*-\S*)/).map((part, i) => { if (i % 2 === 0) return part; const name = document.createElement('span'); name.className = 'keep'; name.textContent = part; return name; })); // a name with a hyphen stays on one line
  }
  const lit = Math.max(ease(15.5, 16.1, t) * (1 - ease(25.5, 26.1, t)), ease(47, 47.6, t) * (1 - ease(60.2, 61, t)));
  $('words').style.opacity = lit; $('words').style.visibility = lit ? 'visible' : 'hidden';
  $('note').style.opacity = 1 - ease(15.2, 15.6, t) * (1 - ease(26.1, 26.6, t)) - ease(46.3, 46.8, t);
}

// ---- the music: 96 beats a minute, all of it made here
const NOTE = (n) => 440 * 2 ** ((n - 69) / 12);
function music() {
  const A = new (window.AudioContext || window.webkitAudioContext)(), out = A.createDynamicsCompressor(), main = A.createGain(), echo = A.createDelay(1), back = A.createGain(), wet = A.createGain(); main.gain.value = 0.7; echo.delayTime.value = BAR / 4 * 0.75; back.gain.value = 0.42; wet.gain.value = 0.35; main.connect(out); out.connect(A.destination); echo.connect(back); back.connect(echo); echo.connect(wet); wet.connect(main);
  const hiss = A.createBuffer(1, A.sampleRate, A.sampleRate); { const d = hiss.getChannelData(0); for (let i = 0; i < d.length; i++) d[i] = Math.random() * 2 - 1; }
  const play = (when, n, long, loud, kind = 'triangle', cut = 2400, far = true) => { const o = A.createOscillator(), g = A.createGain(), l = A.createBiquadFilter(); o.type = kind; o.frequency.value = NOTE(n); l.type = 'lowpass'; l.frequency.setValueAtTime(cut, when); l.frequency.exponentialRampToValueAtTime(Math.max(120, cut * 0.35), when + long); g.gain.setValueAtTime(0, when); g.gain.linearRampToValueAtTime(loud, when + Math.min(0.02 + long * 0.1, 0.9)); g.gain.exponentialRampToValueAtTime(0.0005, when + long); o.connect(l); l.connect(g); g.connect(main); if (far) g.connect(echo); o.start(when); o.stop(when + long + 0.05); };
  const pad = (when, notes, long, loud, cut = 700) => notes.forEach((n) => { play(when, n, long, loud, 'sawtooth', cut, false); play(when, n + 0.09, long, loud, 'sawtooth', cut, false); });
  const kick = (when, loud = 0.8) => { const o = A.createOscillator(), g = A.createGain(); o.frequency.setValueAtTime(140, when); o.frequency.exponentialRampToValueAtTime(42, when + 0.12); g.gain.setValueAtTime(loud, when); g.gain.exponentialRampToValueAtTime(0.001, when + 0.32); o.connect(g); g.connect(main); o.start(when); o.stop(when + 0.35); };
  const tick = (when, loud, high = 7000, long = 0.05) => { const s = A.createBufferSource(), g = A.createGain(), l = A.createBiquadFilter(); s.buffer = hiss; l.type = 'highpass'; l.frequency.value = high; g.gain.setValueAtTime(loud, when); g.gain.exponentialRampToValueAtTime(0.0005, when + long); s.connect(l); l.connect(g); g.connect(main); s.start(when, Math.random() * 0.5); s.stop(when + long + 0.02); };
  const LOW = [38, 34, 41, 36], CHORD = [[50, 57, 60, 65], [46, 53, 58, 62], [53, 57, 60, 67], [48, 55, 60, 64]], TUNE = [74, 77, 81, 79], begin = A.currentTime + 0.12; let bar = 0; A.resume().catch(() => {}); // a phone may hand it over asleep
  const write = (b) => { const t = begin + b * BAR, q = BAR / 4, c = CHORD[b % 4], low = LOW[b % 4];
    if (b < 5) pad(t, [38, 45], BAR * 1.25, 0.05, 320);
    if (b < 4) play(t + 0.02, 86, 1.6, 0.16, 'sine');
    if (b >= 3 && b < 6) for (let i = 0; i < 8; i++) play(t + i * q / 2, TUNE[i % 4] + (b % 2 ? 0 : -2), 0.5, 0.05 + b * 0.008, 'triangle', 1800);
    if (b === 5) for (let i = 0; i < 16; i++) tick(t + i * q / 4, 0.01 + i * 0.007, 4000);
    if (b >= 6 && b < 10) { pad(t, c, BAR * 1.15, 0.032, 800); play(t, low, BAR, 0.16, 'triangle', 400, false); }
    if (b === 6) [74, 77, 76, 72, 69, 72, 81].forEach((n, i) => play(t + 0.3 + i * 0.62, n, 1.8, 0.13, 'triangle', 3000)); // one note for each word
    if (b >= 8 && b < 10) { kick(t, 0.45); kick(t + q * 2, 0.45); }
    if (b >= 10 && b < 16) { const more = b - 10; pad(t, c, BAR * 1.05, 0.03 + more * 0.003, 700 + more * 260); for (let i = 0; i < 4; i++) { kick(t + i * q, 0.7); tick(t + i * q + q / 2, 0.09); play(t + i * q + q / 2, low + 12, 0.24, 0.13, 'sawtooth', 500, false); play(t + i * q, low, 0.3, 0.2, 'triangle', 420, false); } for (let i = 0; i < 16; i++) if (more > 1 || i % 2 === 0) play(t + i * q / 4, c[i % 4] + 12 + (i % 8 > 3 ? 12 : 0), 0.22, 0.035 + more * 0.005, 'square', 1200 + more * 400); if (b === 15) for (let i = 0; i < 16; i++) tick(t + i * q / 4, 0.02 + i * 0.012, 2500, 0.07); }
    if (b === 16) play(t, 69, BAR * 1.6, 0.14, 'sine');
    if (b >= 18 && b < 23) { const M = [[50, 57, 62, 66, 69], [55, 59, 62, 67, 71], [47, 54, 62, 66, 71], [45, 57, 61, 64, 69], [50, 57, 62, 66, 69]][b - 18]; pad(t, M, BAR * 1.15, 0.036, 2600); if (b === 18) { tick(t, 0.5, 900, 2.4); play(t, 26, 3, 0.5, 'triangle', 300, false); } for (let i = 0; i < 4; i++) { if (b < 22) { kick(t + i * q, 0.75); tick(t + i * q + q / 2, 0.1); if (i % 2) tick(t + i * q, 0.22, 1600, 0.14); } play(t + i * q, M[0] - 12, 0.5, 0.22, 'triangle', 420, false); } [[78, 81, 86, 85], [83, 81, 79, 74], [78, 81, 86, 90], [88, 85, 81, 76], [78, 0, 74, 0]][b - 18].forEach((n, i) => n && play(t + i * q, n, 1.1, 0.13, 'triangle', 4200)); }
    if (b === 23) play(t, 86, 2.4, 0.16, 'sine'); };
  const timer = setInterval(() => { while (bar * BAR < A.currentTime - begin + 1.2 && bar < 25) write(bar++); }, 200); while (bar < 1) write(bar++);
  return { time: () => A.currentTime - begin, stop: () => { clearInterval(timer); A.close().catch(() => {}); }, rest: (off) => (off ? A.suspend() : A.resume()).catch(() => {}) };
}

// ---- playing
let at = 0, zero = 0, frames = 0, slow = 0, last = 0, hid = 0, loud = true, heard = -1, moved = 0, next = 0;
function frame(now) {
  if (!playing) return; next = requestAnimationFrame(frame); if (last) { const gone = now - last; frames++; if (gone > 34) slow++; } last = now;
  if (sound) { // the clock of the sound leads. Where it stands still, as on a phone that holds the sound back, the piece goes on without it.
    const t = sound.time(); if (t > heard || !moved) { heard = t; moved = now; } else if (now - moved > 1500) { zero = now - at * 1000; sound.stop(); sound = null; }
  }
  at = sound ? Math.max(0, sound.time()) : Math.max(0, (now - zero) / 1000); if (at < LENGTH) { draw(at); return tell(at); }
  playing = false; at = LENGTH - 0.01; draw(at); if (sound) sound.stop(); sound = null;
  const many = Math.round(frames / LENGTH); end(`This device drew ${many} picture${many === 1 ? '' : 's'} a second. ${slow} of ${frames} came late.`, 'Play again');
}
function go(aloud) {
  if (sound) sound.stop(); sound = null; loud = aloud; step = -1; if (loud) try { sound = music(); } catch (e) { console.error(e); }
  screen('piece'); tell(0); frames = slow = last = moved = 0; heard = -1; zero = performance.now(); playing = true; cancelAnimationFrame(next); next = requestAnimationFrame(frame);
}
function end(pace, again) { screen('end'); $('pace').textContent = pace; $('pace').hidden = !pace; $('again').textContent = again; $('again').focus(); }
function first() { home(); [...document.querySelectorAll('#start button')].find((b) => !b.hidden).focus(); } // back to the start, with the keyboard on its first button
function home() { playing = false; if (sound) sound.stop(); sound = null; step = -1; at = COVER; draw(at); screen('start'); }
function still(n) { // one of the still pictures, for a visitor who asked their device for less motion
  if (n < 0) return first();
  if (n >= STILLS.length) { at = LENGTH - 0.01; draw(at); return end('', 'Back to the start'); }
  step = n; at = STILLS[n]; draw(at); screen('steps'); tell(at); $('count').textContent = `${n + 1} of ${STILLS.length}`;
}
const offer = () => { $('calm').hidden = $('stills').hidden = !calm.matches; $('start').className = calm.matches ? 'more' : ''; }; offer(); calm.addEventListener('change', () => { offer(); size(); if (!playing) draw(at); });
$('loud').onclick = () => go(true); $('quiet').onclick = () => go(false); $('again').onclick = () => (step < 0 ? go(loud) : first());
$('stills').onclick = () => { still(0); $('next').focus(); }; $('next').onclick = () => still(step + 1); $('back').onclick = () => still(step - 1);
addEventListener('keydown', (e) => { if (e.key === 'Escape' && $('start').hidden && $('trouble').hidden) first(); });
document.addEventListener('visibilitychange', () => { if (!playing) return; last = moved = 0; if (document.hidden) { hid = performance.now(); if (sound) sound.rest(true); } else { zero += performance.now() - hid; if (sound) sound.rest(false); } });
size(); home();
const fixed = location.hash.match(/^#at-(\d+)$/); if (fixed) { at = +fixed[1] / 10; draw(at); screen('piece'); tell(at); } // #at-475 shows the moment at 47.5 seconds
} catch (e) { console.error(e); trouble(true); }
$('retry').onclick = () => location.reload();
}

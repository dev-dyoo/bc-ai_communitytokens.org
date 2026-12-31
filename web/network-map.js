// The dashboard's map of gateways (ADR 0060). It opens on the gateway that serves the page with its
// boxes round it, zooms out to every gateway of the constellation at the place each declares, and
// zooms in on any of them. A peer's boxes come from the peer's own public list, read while the peer
// is in view. A peer is untrusted: its texts are cleaned, cut to length and written through
// textContent, and a read of it carries no key and no cookie. dashboard.js hands over what the
// site's own API gives. Each box is a computer with a face that says how it is. The home page shows the
// same map standing alone (ADR 0071): this gateway and its boxes, with no controls, no other gateway and
// no way to move it.
// Its look is in network-map.css.
"use strict";

// createNetworkMap draws the map in #net-svg. safeGatewayURL checks a peer's address. A map that
// stands alone takes none: it draws this gateway where it opens and reads nothing.
function createNetworkMap({ safeGatewayURL, alone }) {
  // The land, one character a cell: 120 cells round the world, in Web Mercator, from 80 degrees
  // north to 60 south. Drawn for this page from coarse points placed by hand.
  const LAND = [
    "                                 ##### ##############              #",
    "                              #######################           ####",
    "                              #######################           ####",
    "                              #######################           ###",
    "                              ###### ################            ##                           #",
    "                               ####   ###############                                        ###",
    "                                       ##############                           ##         #####",
    "                                        #############                           ##        #######",
    "                   ##                    ############                          ##        ########",
    "                  ###           ##       ############                          ##       ###########",
    "                  #######     #####      ############                         ##       ###############",
    "                     ####     #####       ###########                         ##  ##  #######################",
    "        #            #####  ########      ##########                          #   ##  #########################",
    "      ############   #####  #########     ##########               ###            ## ################################",
    "     ###############        #### #####    #########               ######      ##########################################",
    "     ############################  ###    ########               ########  #############################################",
    "    ############################   ####   #######               ######### ##############################################",
    "     ###########################   ####    #####    ###         ### #### ###############################################",
    "     ##########################    ####    #####    ###        #### ###################################################",
    "     #########################       #      ###               #### #####################################################",
    "     ########################     ##         #                #### ###################################################",
    "      ###    ################     ##                          ####  ############################################ ####",
    "       #       ##############     #####                       # ##  #######################################      #",
    "      #        ###############    #####                   #    ##  #######################################      ##",
    "                ################# ######                 # #   #  ########################################      ##",
    "                 ################ #######                ###  #############################################     #",
    "                 ########################                 ##################################################",
    "                  ####################                     #################################################",
    "                   ############ #######                    ################################################",
    "                   ############  ######                    ###########   ###  ############################",
    "                   ############ #####                    #############   ###  ###########################  #",
    "                   #################                     ####   ############# #########################    #",
    "                   ################                      ###     # # ######## ###################### ##   #",
    "                   ################                       #####       ##############################  #  ##",
    "                    ##############                       #######        ############################    ##",
    "                     ############                        ############# ##############################",
    "                      #######   #                       ############################################",
    "                        ####                           ###################### ######################",
    "                        ####                           #########################   ################",
    "                         ###  #  ##                   ################## ######     #####  #####",
    "                          #####                       ################### ####      ####   #####    #",
    "                             ###                      ################### ##         ##     ####    #",
    "                               #    #                  ######################        ##      ###",
    "                                #  #####                #####################                        #",
    "                                  #######                ###################                 #    #  #",
    "                                  #########                    ############                 ###  ###",
    "                                 ###########                   ###########                   #  ### #",
    "                                 #############                 ###########                    #  ## #   ###",
    "                                 ###############                #########                                ####",
    "                                  ##############                #########                                  ###",
    "                                  ##############                #########                              ##",
    "                                   ############                 ########## ##                         ###  ##",
    "                                    ###########                 #########  ##                        ########",
    "                                     ##########                 ########  ##                       ###########",
    "                                    ##########                   #######   #                      ############",
    "                                    ########                     ######                           #############",
    "                                    ########                     ######                           #############",
    "                                    #######                       ####                            #############",
    "                                    ######                        ###                             ###    ######",
    "                                    #####                                                                 ####        #",
    "                                    ####                                                                    #         #",
    "                                    ###",
    "                                   ###                                                                               #",
    "                                   ###                                                                              #",
    "                                   ###",
    "                                   ##",
    "                                   ##",
    "                                    #",
  ];
  const LAND_COLS = 120;
  const NORTH = 80;
  const SOUTH = -60;

  const { $, num, BOX_RE, show, setText, announce, plural, poller, svgEl, place, isolated } = CT;
  const EVERY = 2000; // a peer's boxes, as often as the gateway's own
  const AFTER_FAILURE = 10000; // and after a read that failed
  const READ_TIMEOUT = 5000;
  const PEER_BYTES = 1 << 20; // the most a peer's list may weigh
  const PEER_MAX = 20; // peers on the map: as many as the page's policy lets it read (constellationMaxReadable)
  const NAME_MAX = 32; // characters in a box's name, as the gateway takes them
  const TEXT_MAX = 64; // and in a gateway's name or a declared place
  const NET_MAX = 16;
  const motion = window.matchMedia("(prefers-reduced-motion: no-preference)");

  const finite = (v) => typeof v === "number" && Number.isFinite(v);
  const DASH = "–";
  const n = (v) => (finite(v) ? num(v) : DASH);

  // What a reader cannot see: control characters, the ones that turn the direction of the text round
  // them, zero-width ones and fillers. The joiners and the variation selectors have rules of their own.
  const UNSEEN = /(?![\u200c\u200d\ufe00-\ufe0f])[\p{Cc}\p{Default_Ignorable_Code_Point}\u2028\u2029\ufff9-\ufffb]/gu;
  const JOINERS = /([\p{L}\p{M}\p{Extended_Pictographic}\u{1f3fb}-\u{1f3ff}]?)[\u200c\u200d]+(?=([\p{L}\p{M}\p{Extended_Pictographic}]?))/gu;
  const MARK = /^\p{M}$/u;
  const PILE = /(\p{M}{4})\p{M}+/gu;
  const SEEN = /[^\p{Z}\p{M}\p{Default_Ignorable_Code_Point}\u2800]/u;

  // clean cuts a peer's text to max characters and drops the ones a reader cannot see. Persian, the
  // Indic scripts and emoji need the joiners, so one stays between two characters it can join. At most
  // four accents pile on a letter. A text with no character to see is "".
  function clean(text, max) {
    if (typeof text !== "string") {
      return "";
    }
    const joined = text.slice(0, 4 * max).replace(UNSEEN, "").replace(JOINERS, (run, before, after) =>
      before + (before && after && !(MARK.test(before) && MARK.test(after)) ? run[before.length] : ""));
    const kept = Array.from(joined.replace(PILE, "$1")).slice(0, max).join("").trim();
    return SEEN.test(kept) ? kept : "";
  }

  // ---- The gateways ----

  const DEFAULT_NAME = "Community Gateway"; // until /api/site gives the setting
  const self = newGateway("self", true);
  self.name = DEFAULT_NAME;
  self.online = true;
  let gateways = [self]; // this one, then the peers in the constellation's order
  let unlisted = 0; // peers past PEER_MAX
  let cards = []; // this gateway's boxes, as /api/boxes gives them
  let given = false; // whether they came yet
  let browserNodes = []; // its vouched browser tabs

  // newGateway is a gateway on the map: what it declares, its cluster (its picture and its boxes, for
  // the view up close) and its mark (its picture and its figures, for the world).
  function newGateway(id, own) {
    return { id: id, self: own, name: id, place: "", lat: null, lon: null, online: false, boxesOnline: null, boxesTotal: null, origin: "",
      x: 0, y: 0, boxes: null, failed: false, retryAt: 0, abort: null, reader: null, reading: false, cluster: null, mark: null };
  }

  function byName(a, b) {
    return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
  }

  function countText(gw) {
    return n(gw.boxesOnline) + " of " + n(gw.boxesTotal) + " boxes online";
  }

  function setGateways(list) {
    const next = [self];
    unlisted = 0;
    for (const g of list) {
      if (!g || typeof g !== "object") {
        continue;
      }
      const own = g.self === true;
      if (!own && (typeof g.id !== "string" || g.id.length > NAME_MAX || !BOX_RE.test(g.id) || g.id === "self" || next.some((o) => o.id === g.id))) {
        continue;
      }
      if (!own && next.length > PEER_MAX) {
        unlisted++;
        continue;
      }
      const gw = own ? self : gateways.find((o) => o.id === g.id) || newGateway(g.id, false);
      const placed = finite(g.lat) && finite(g.lon) && Math.abs(g.lat) <= 90 && Math.abs(g.lon) <= 180;
      gw.place = clean(g.location, TEXT_MAX); // bidi: shown through isolated()
      gw.lat = placed ? g.lat : null;
      gw.lon = placed ? g.lon : null;
      if (!own) {
        gw.name = clean(g.name, TEXT_MAX) || g.id;
        gw.online = g.status === "online";
        gw.boxesOnline = g.online_boxes;
        gw.boxesTotal = g.total_boxes;
        gw.origin = safeGatewayURL(g.public_url);
        next.push(gw);
      }
    }
    for (const gw of gateways) {
      if (!next.includes(gw)) {
        stopReading(gw);
        for (const el of [gw.cluster && gw.cluster.g, gw.mark && gw.mark.g, gw.mark && gw.mark.under]) {
          if (el) {
            el.remove();
          }
        }
      }
    }
    gateways = next;
    if (!gateways.some((gw) => gw.id === aim)) {
      land(); // the gateway in view has left
      aim = "self";
      Object.assign(view, atGateway(self));
    }
    fillList();
    refresh();
  }

  // ---- The view ----

  // One transform moves the whole map: a point (x, y) of it is drawn at k * (x, y) + (view.x, view.y),
  // the model d3-zoom and web maps use. At k = 1 a gateway's cluster fills the drawing. The middle of
  // the view is kept as (cx, cy), so the view holds its place when the drawing changes size.
  const SPAN = 65536; // the map's width at k = 1
  const NEAR = 0.6; // clusters are drawn from here up; below it, marks
  const K_MAX = 4;
  const view = { k: 1, cx: 0, cy: 0, x: 0, y: 0 };
  const world = { key: "", W: 0, H: 0, k: 0.01, cx: 0, cy: 0, beside: null }; // the view of every gateway
  let aim = "self"; // the gateway the map is on, or was on last
  let flight = null; // the animated move under way

  function mercator(lat, lon) {
    const t = Math.min(NORTH, Math.max(SOUTH, lat)) * Math.PI / 180;
    return { x: SPAN * (lon + 180) / 360, y: SPAN * (0.5 - Math.log(Math.tan(Math.PI / 4 + t / 2)) / (2 * Math.PI)) };
  }
  const TOP = mercator(NORTH, 0).y;
  const FOOT = mercator(SOUTH, 0).y;

  const clamp = (v, lo, hi) => Math.min(Math.max(v, Math.min(lo, hi)), Math.max(lo, hi));
  const aimed = () => gateways.find((gw) => gw.id === aim) || self;
  const atGateway = (gw) => ({ k: 1, cx: gw.x, cy: gw.y });
  const atWorld = () => ({ k: world.k, cx: world.cx, cy: world.cy });

  // arrange finds each gateway's point on the map and the view that holds them all, when the
  // gateways, their places or the drawing's size changed. A gateway with no declared place stands in
  // a strip beside the map. Two closer than a drawing's size are moved apart, so that up close each
  // has room for its boxes; across the world that is a few pixels.
  function arrange(W, H) {
    const key = JSON.stringify([W, H, gateways.map((gw) => [gw.id, gw.lat, gw.lon])]);
    if (key === world.key) {
      return;
    }
    const first = world.key === "";
    const near = view.k >= NEAR;
    const all = !first && !near && view.k <= world.k * 1.001;
    const from = aimed();
    const off = { x: first ? 0 : view.cx - from.x, y: first ? 0 : view.cy - from.y };
    world.key = key;
    world.W = W;
    world.H = H;

    const placed = gateways.filter((gw) => gw.lat !== null);
    const loose = gateways.filter((gw) => gw.lat === null);
    for (const gw of placed) {
      Object.assign(gw, mercator(gw.lat, gw.lon));
    }
    const wide = W >= 600;
    const strip = !loose.length ? 0 : wide ? Math.min(300, W * 0.4) : 130;
    const across = wide ? strip : 0;
    const down = wide ? 0 : strip;
    const mx = Math.min(120, W * 0.15);
    const low = Math.min(60, H * 0.15);
    const mid = (TOP + FOOT) / 2;
    const xs = placed.length ? placed.map((gw) => gw.x) : [SPAN / 2];
    const ys = placed.length ? placed.map((gw) => gw.y) : [mid];
    const x1 = Math.min(...xs);
    const x2 = Math.max(...xs);
    const y1 = Math.min(...ys);
    const y2 = Math.max(...ys);
    const room = (v) => Math.max(10, v); // a drawing can be a sliver while the page settles
    world.k = Math.min(room(W - across) / SPAN, room(W - across - 2 * mx) / Math.max(1, x2 - x1), room(H - down - 2 * low) / Math.max(1, y2 - y1));
    // The middle of the map when every gateway fits round it, else as near to it as they allow.
    const kx = (v) => v / world.k;
    world.cx = clamp(SPAN / 2, x2 + kx(mx - (W - across) / 2), x1 - kx(mx - (W - across) / 2)) + kx(across / 2);
    world.cy = clamp(mid, y2 + kx(low - (H - down) / 2), y1 - kx(low - (H - down) / 2)) + kx(down / 2);
    world.beside = strip ? {
      x1: world.cx + kx(wide ? W / 2 - strip : -W / 2), y1: world.cy + kx(wide ? -H / 2 : H / 2 - strip),
      x2: world.cx + kx(W / 2), y2: world.cy + kx(H / 2),
    } : null;
    loose.forEach((gw, i) => {
      const b = world.beside;
      const t = (i + 0.5) / loose.length;
      gw.x = wide ? (b.x1 + b.x2) / 2 : b.x1 + (b.x2 - b.x1) * t;
      gw.y = wide ? b.y1 + (b.y2 - b.y1) * t : (b.y1 + b.y2) / 2;
    });
    const set = [];
    for (const gw of gateways) {
      const spot = nearestFree(gw.x, gw.y, 0, 0, set.map((o) => ({ x1: o.x - W, y1: o.y - H, x2: o.x + W, y2: o.y + H })), 24, null);
      gw.x = spot.x;
      gw.y = spot.y;
      set.push(gw);
    }

    if (flight) {
      land();
    } else if (all) {
      Object.assign(view, atWorld());
    } else if (near || first) {
      view.cx = from.x + off.x;
      view.cy = from.y + off.y;
    }
  }

  // nearestFree is the place nearest to (x, y) for a box w wide and h high, by its top left corner,
  // that keeps gap from every box in taken and stays inside bounds when given; null when there is
  // none. The nearest such place always lines up with (x, y) or with an edge of a taken box.
  function nearestFree(x, y, w, h, taken, gap, bounds) {
    const fitX = (v) => (bounds ? clamp(v, bounds.x1, bounds.x2 - w) : v);
    const fitY = (v) => (bounds ? clamp(v, bounds.y1, bounds.y2 - h) : v);
    if (bounds && (w > bounds.x2 - bounds.x1 || h > bounds.y2 - bounds.y1)) {
      return null;
    }
    const xs = [fitX(x)];
    const ys = [fitY(y)];
    for (const o of taken) {
      xs.push(...[o.x1 - w - gap, o.x2 + gap].filter((v) => v === fitX(v)));
      ys.push(...[o.y1 - h - gap, o.y2 + gap].filter((v) => v === fitY(v)));
    }
    let best = null;
    for (const px of xs) {
      for (const py of ys) {
        const far = Math.hypot(px - x, py - y);
        if ((!best || far < best.far) && !taken.some((o) => px < o.x2 + gap && px + w > o.x1 - gap && py < o.y2 + gap && py + h > o.y1 - gap)) {
          best = { x: px, y: py, far: far };
        }
      }
    }
    return best;
  }

  // hold keeps the view between the whole world and K_MAX, and inside the world.
  function hold() {
    view.k = clamp(view.k, world.k, K_MAX);
    const rx = world.W / 2 / world.k - world.W / 2 / view.k;
    const ry = world.H / 2 / world.k - world.H / 2 / view.k;
    view.cx = clamp(view.cx, world.cx - rx, world.cx + rx);
    view.cy = clamp(view.cy, world.cy - ry, world.cy + ry);
    view.x = world.W / 2 - view.k * view.cx;
    view.y = world.H / 2 - view.k * view.cy;
  }

  // land ends the move under way at once, where it was going.
  function land() {
    if (flight) {
      window.cancelAnimationFrame(flight.frame);
      const to = flight.to;
      flight = null;
      Object.assign(view, to());
    }
  }

  // drop ends it where the view is now, for a hand on the map.
  function drop() {
    if (flight) {
      window.cancelAnimationFrame(flight.frame);
      flight = null;
    }
  }

  // move takes the view to to(): at once, or for a person who takes motion and has not paused it along
  // the path of van Wijk and Nuij (Smooth and efficient zooming and panning, 2003), which zooms out
  // and in again over a long way.
  function move(to) {
    drop();
    if (!motion.matches || document.documentElement.classList.contains("still") || !world.W || document.hidden) {
      Object.assign(view, to());
      draw();
      return;
    }
    const path = zoomPath(view, to(), Math.max(world.W, world.H));
    const ms = Math.min(1500, 200 + 220 * path.length);
    const begun = performance.now();
    const step = (now) => {
      const t = Math.min(1, Math.max(0, (now - begun) / ms));
      if (t === 1) {
        land();
      } else {
        Object.assign(view, path.at(t * t * (3 - 2 * t)));
        flight.frame = window.requestAnimationFrame(step);
      }
      draw();
    };
    flight = { to: to, frame: window.requestAnimationFrame(step) };
  }

  function zoomPath(a, b, size) {
    const rho = Math.SQRT2;
    const w0 = size / a.k;
    const w1 = size / b.k;
    const dx = b.cx - a.cx;
    const dy = b.cy - a.cy;
    const d = Math.hypot(dx, dy);
    if (d * Math.max(a.k, b.k) < 1) {
      const s = Math.log(w1 / w0) / rho;
      return { length: Math.abs(s), at: (t) => ({ k: size / (w0 * Math.exp(rho * t * s)), cx: a.cx + t * dx, cy: a.cy + t * dy }) };
    }
    const r0 = -Math.asinh((w1 * w1 - w0 * w0 + 4 * d * d) / (4 * w0 * d));
    const r1 = -Math.asinh((w1 * w1 - w0 * w0 - 4 * d * d) / (4 * w1 * d));
    const s = (r1 - r0) / rho;
    return {
      length: Math.abs(s),
      at: (t) => {
        const r = rho * t * s + r0;
        const u = w0 / (2 * d) * (Math.cosh(r0) * Math.tanh(r) - Math.sinh(r0));
        return { k: size * Math.cosh(r) / (w0 * Math.cosh(r0)), cx: a.cx + u * dx, cy: a.cy + u * dy };
      },
    };
  }

  function goTo(gw) {
    aim = gw.id;
    move(() => atGateway(gw));
    announce("The map shows " + gw.name + ".");
  }

  function goWorld() {
    move(atWorld);
    announce("The map shows all gateways.");
  }

  // stepFrom is the size one press zooms to from k: from a gateway to the world in three presses and
  // back, with the opening view's size always on the way.
  function stepFrom(k, inward) {
    if (inward) {
      const to = k < NEAR ? 4 * k : 2 * k;
      return (k < NEAR && to >= 0.5) || (k < 0.999 && to > 1) ? 1 : Math.min(to, K_MAX);
    }
    const to = k > 1.001 ? Math.max(1, k / 2) : k / 4;
    return to < 1.6 * world.k ? world.k : to;
  }

  // zoom is a press of + or -: about the middle of the view, or in from the world towards the gateway
  // the map was on.
  function zoom(inward) {
    const from = flight ? flight.to() : view;
    const k = stepFrom(from.k, inward);
    const gw = aimed();
    if (inward && from.k < NEAR) {
      move(() => ({ k: k, cx: gw.x, cy: gw.y }));
    } else {
      const { cx, cy } = from;
      move(() => ({ k: k, cx: cx, cy: cy }));
    }
  }

  // about is the view at size k that leaves the point of the map under (px, py) where it is.
  function about(px, py, k) {
    const to = clamp(k, world.k, K_MAX);
    const dx = px - world.W / 2;
    const dy = py - world.H / 2;
    return { k: to, cx: view.cx + dx / view.k - dx / to, cy: view.cy + dy / view.k - dy / to };
  }

  // settle takes the gateway nearest the middle as the one the map is on, after a hand moved it.
  function settle() {
    let best = null;
    for (const gw of gateways) {
      const far = Math.hypot(gw.x - view.cx, gw.y - view.cy);
      if (!best || far < best.far) {
        best = { gw: gw, far: far };
      }
    }
    aim = best.gw.id;
  }

  // inView tells whether a gateway's cluster shows in the drawing.
  function inView(gw) {
    return view.k >= NEAR && Math.abs(gw.x - view.cx) * view.k < (world.W * (1 + view.k)) / 2 &&
      Math.abs(gw.y - view.cy) * view.k < (world.H * (1 + view.k)) / 2;
  }

  // ---- Drawing ----

  const svg = $("net-svg");
  const layer = {};
  let asked = 0;

  function layers() {
    if (layer.world) {
      return;
    }
    svg.setAttribute("shape-rendering", "crispEdges");
    svg.classList.add("faces");
    layer.world = svgEl("g", { display: "none" }, "world");
    layer.land = svgEl("path", { d: cells(LAND, "#") }, "land");
    layer.beside = svgEl("rect", {}, "beside");
    layer.under = svgEl("g", {}, "");
    layer.marks = svgEl("g", {}, "");
    layer.world.append(layer.land, layer.beside, layer.under, layer.marks);
    layer.clusters = svgEl("g", {}, "clusters");
    svg.replaceChildren(layer.world, layer.clusters);
  }

  // cells is one letter of a drawing in characters as a path, a rectangle to each run of it in a row.
  function cells(rows, letter) {
    let d = "";
    rows.forEach((row, y) => {
      for (const run of row.matchAll(new RegExp(letter + "+", "g"))) {
        d += "M" + run.index + " " + y + "h" + run[0].length + "v1h-" + run[0].length + "z";
      }
    });
    return d;
  }

  // soon draws at the next frame, once however many moves ask for it.
  function soon() {
    if (!asked) {
      asked = window.requestAnimationFrame(() => {
        asked = 0;
        draw();
      });
    }
  }

  // refresh draws what changed in the figures; draw alone is enough when only the view moved.
  function refresh() {
    draw();
    summarize();
    if (outgrown()) {
      draw();
      summarize();
    }
  }

  // outgrown tells whether the drawing has another size than the one it is drawn for: the line under it takes a
  // second line where the places need it.
  function outgrown() {
    return !!svg.clientHeight && svg.dataset.drawn !== svg.clientWidth + " " + svg.clientHeight;
  }

  function draw() {
    layers();
    const W = svg.clientWidth;
    const H = svg.clientHeight;
    // The window is rolled up or closed, or another map has taken the drawing over: text outside the page has
    // no size to lay out by.
    if (!W || !H || !layer.world.isConnected) {
      gateways.forEach(stopReading);
      return;
    }
    // The size it is drawn for. As a viewBox it would stretch the cells of the faces wherever the drawing is a
    // fraction of a pixel wider.
    svg.dataset.drawn = W + " " + H;
    arrange(W, H);
    hold();
    const near = view.k >= NEAR;
    if (near && !flight) {
      settle();
    }
    const gw = aimed();
    svg.dataset.view = near ? "gateway" : "world";
    controls(near, gw);
    layer.world.setAttribute("display", near ? "none" : "inline");
    layer.clusters.setAttribute("display", near ? "inline" : "none");
    for (const o of gateways) {
      if (inView(o)) {
        drawCluster(o, W, H);
      } else if (o.cluster) {
        o.cluster.g.setAttribute("display", "none");
      }
    }
    if (!near) {
      drawWorld(W, H);
    }
    underLine(near, gw);
    for (const o of gateways) {
      if (o.self || !o.online || !o.origin || !inView(o)) {
        stopReading(o);
      } else if (!flight) { // a move that passes a peer starts no read of it, and one that stays by it ends none
        startReading(o);
      }
    }
  }

  // controls sets the buttons, the list and the link to where the map is.
  function controls(near, gw) {
    if (alone) {
      return;
    }
    const visit = $("net-visit");
    const linked = near && !gw.self && gw.origin !== "" && inView(gw);
    if (linked) {
      visit.setAttribute("href", gw.origin + "/dashboard");
      visit.setAttribute("aria-label", "Visit the dashboard of " + gw.name);
    }
    show(visit, linked);
    $("net-in").setAttribute("aria-disabled", String(view.k >= K_MAX));
    $("net-out").setAttribute("aria-disabled", String(view.k <= world.k * 1.001));
    const list = $("net-go");
    if (!flight) {
      // Over an empty part it stands on its prompt: picking the entry it shows is no change to a browser.
      list.value = near ? (inView(gw) ? gw.id : "") : view.k <= world.k * 1.001 ? "world" : "";
    }
  }

  // fillList lists the gateways to go to. The list changes only with their names, so it stays open
  // under a refresh.
  function fillList() {
    if (alone) {
      return;
    }
    const list = $("net-go");
    const want = [["", "Go to"], ["world", "World"]].concat(gateways.map((gw) => [gw.id, isolated(gw.name)]));
    const key = JSON.stringify(want);
    if (list.dataset.key === key) {
      return;
    }
    list.dataset.key = key;
    list.replaceChildren(...want.map(([value, text]) => {
      const o = document.createElement("option");
      o.value = value;
      o.textContent = text;
      return o;
    }));
  }

  // ---- The world ----

  const MARK_LINES = [20, 13]; // characters a line of a mark holds before it wraps at a space: wide, and narrow
  const MARK_CUT = 26; // and the most a line shows before it is cut

  function short(text) {
    const letters = Array.from(text);
    return letters.length > MARK_CUT ? letters.slice(0, MARK_CUT - 1).join("") + "…" : text;
  }

  function makeMark(gw) {
    const g = svgEl("g", { "data-gateway": gw.id }, "gw-mark");
    const tip = svgEl("title", {}, "");
    const img = svgEl("image", { href: "/img/logo.png" });
    const label = svgEl("text", {}, "net-label");
    g.append(tip, img, label);
    const under = svgEl("g", {}, "");
    const beat = svgEl("line", {}, "beat");
    const lead = svgEl("line", {}, "lead");
    const dot = svgEl("rect", { width: 6, height: 6 }, "dot");
    under.append(...(gw.self ? [] : [beat]), lead, dot);
    layer.under.append(under);
    layer.marks.append(g);
    return { g: g, tip: tip, img: img, label: label, under: under, beat: beat, lead: lead, dot: dot, key: "", forms: [], shown: null };
  }

  // markForms lists the texts a mark can take, fullest first, each measured, in wide lines and in
  // narrow ones: name, declared place and boxes online; then without the place; then the name alone;
  // then none. The tip has them all. lost counts what a text leaves out.
  function markForms(gw, mark) {
    mark.label.setAttribute("y", "0"); // measured from its first baseline
    const forms = MARK_LINES.flatMap((max) => {
      const wrap = (text, wide, cls) => gatewayLines(text, wide).map((line) => ({ text: isolated(short(line)), cls: cls }));
      const name = wrap(gw.name, max, "");
      const small = max === MARK_LINES[0] ? MARK_CUT : max; // the place and the count keep to one wide line
      const where = wrap(gw.place || (gw.lat === null ? "Place not declared" : ""), small, "net-label place");
      const count = wrap(gw.online ? countText(gw) : "Offline", small, "net-label place");
      return [name.concat(where, count), name.concat(count), name, []].map((lines, lost) => {
        writeMark(mark, { lines: lines });
        const b = mark.label.getBBox();
        return { lines: lines, lost: lost, w: b.width, h: b.height, top: b.y };
      });
    });
    return forms.sort((a, b) => a.lost - b.lost);
  }

  function writeMark(mark, form) {
    mark.shown = form;
    mark.label.replaceChildren(...form.lines.map((line, i) => {
      const t = svgEl("tspan", { x: 0, dy: i ? "1.2em" : "0" }, line.cls);
      t.textContent = line.text;
      return t;
    }));
  }

  function drawWorld(W, H) {
    const s = (SPAN / LAND_COLS) * view.k;
    layer.land.setAttribute("transform", "translate(" + view.x.toFixed(2) + " " + (view.y + view.k * TOP).toFixed(2) + ") scale(" + s.toFixed(4) + ")");
    const b = world.beside;
    layer.beside.setAttribute("display", b ? "inline" : "none");
    const beside = b && { x1: view.x + view.k * b.x1, y1: view.y + view.k * b.y1, x2: view.x + view.k * b.x2, y2: view.y + view.k * b.y2 };
    if (b) {
      for (const [k, v] of [["x", beside.x1], ["y", beside.y1], ["width", beside.x2 - beside.x1], ["height", beside.y2 - beside.y1]]) {
        layer.beside.setAttribute(k, v.toFixed(1));
      }
    }
    const pic = W < 600 ? 40 : 48;
    const marks = [];
    for (const gw of gateways) {
      const mark = gw.mark || (gw.mark = makeMark(gw));
      const at = { x: view.x + view.k * gw.x, y: view.y + view.k * gw.y };
      const seen = at.x >= 0 && at.x <= W && at.y >= 0 && at.y <= H;
      for (const el of [mark.g, mark.lead, mark.dot]) {
        el.setAttribute("display", seen ? "inline" : "none");
      }
      mark.g.dataset.status = gw.online ? "online" : "offline";
      mark.at = at;
      mark.pic = at;
      if (!seen) {
        continue;
      }
      const key = JSON.stringify([gw.name, gw.place, gw.lat === null, gw.online, gw.boxesOnline, gw.boxesTotal]);
      if (key !== mark.key) {
        mark.key = key;
        mark.forms = markForms(gw, mark);
        mark.tip.textContent = isolated(gw.name) + (gw.place ? " · " + isolated(gw.place) : "") + " · " + (gw.online ? countText(gw) : "Offline");
      }
      marks.push({ gw: gw, mark: mark, dot: { x1: at.x - 3, y1: at.y - 3, x2: at.x + 3, y2: at.y + 3 } });
    }
    // Each mark takes its place in turn, so the turn decides who gives way. A few turns are tried and
    // the one that keeps the most text, nearest to the gateways, is drawn.
    const turns = [marks];
    if (marks.length > 1 && marks.length <= 8) {
      const by = (f) => marks.slice().sort((a, b) => f(a.mark.at) - f(b.mark.at));
      turns.push(by((p) => p.x), by((p) => -p.x), by((p) => p.y), by((p) => -p.y));
    }
    let best = null;
    for (const turn of turns) {
      const plan = placeMarks(turn, pic, beside, W, H);
      if (!best || plan.cost < best.cost) {
        best = plan;
      }
    }
    for (const { mark } of marks) {
      const spot = best.spots.get(mark);
      if (spot) {
        showMark(mark, spot, pic);
      } else {
        mark.g.setAttribute("display", "none"); // no room: its dot stays, and the list has it
      }
    }
    for (const { mark } of gateways) {
      line(mark.beat, self.mark.pic, mark.pic);
      line(mark.lead, mark.at, mark.pic);
      mark.dot.setAttribute("x", (mark.at.x - 3).toFixed(1));
      mark.dot.setAttribute("y", (mark.at.y - 3).toFixed(1));
    }
  }

  function line(el, a, b) {
    for (const [k, v] of [["x1", a.x], ["y1", a.y], ["x2", b.x], ["y2", b.y]]) {
      el.setAttribute(k, v.toFixed(1));
    }
  }

  // placeMarks gives each mark of a turn its place. A mark keeps to its own side of the strip beside
  // the map, and clear of the others' dots when it can.
  function placeMarks(turn, pic, beside, W, H) {
    const drawing = { x1: NET_PAD, y1: NET_PAD, x2: W - NET_PAD, y2: H - NET_PAD };
    const strip = beside && { x1: Math.max(drawing.x1, beside.x1 + NET_PAD), y1: Math.max(drawing.y1, beside.y1 + NET_PAD), x2: Math.min(drawing.x2, beside.x2 - NET_PAD), y2: Math.min(drawing.y2, beside.y2 - NET_PAD) };
    const taken = [];
    const spots = new Map();
    let cost = 0;
    for (const { gw, mark } of turn) {
      const loose = gw.lat === null;
      const walls = taken.concat(beside && !loose ? [beside] : []);
      const dots = turn.filter((o) => o.gw !== gw).map((o) => o.dot);
      const spot = placeMark(mark, pic, walls.concat(dots), loose ? strip : drawing) || placeMark(mark, pic, walls, loose ? strip : drawing);
      if (spot) {
        taken.push({ x1: spot.x, y1: spot.y, x2: spot.x + spot.w, y2: spot.y + spot.h });
        spots.set(mark, spot);
      }
      cost += spot ? 1000 * spot.form.lost + spot.far : 10000;
    }
    return { spots: spots, cost: cost };
  }

  // placeMark finds the place for a mark's picture on its gateway's point, or as near to it as the
  // boxes in taken leave room, with its text under, beside or over the picture. It takes the fullest
  // text that has room, down to the picture alone.
  function placeMark(mark, pic, taken, bounds) {
    let best = null;
    for (const form of mark.forms) {
      if (best && form.lost > best.form.lost) {
        break;
      }
      const w = Math.max(pic, form.w);
      const h = Math.max(pic, form.h);
      const stacked = { w: w, h: pic + 2 + form.h, px: (w - pic) / 2, anchor: "middle", tx: w / 2 };
      const level = { w: pic + 8 + form.w, h: h, py: (h - pic) / 2, ty: (h - form.h) / 2, cost: 2 };
      const shapes = !form.lines.length ? [{ w: pic, h: pic, px: 0, py: 0, anchor: "middle", tx: 0, ty: 0, cost: 0 }] : [
        { ...stacked, py: 0, ty: pic + 2, cost: 0 },
        { ...level, px: 0, anchor: "start", tx: pic + 8 },
        { ...level, px: form.w + 8, anchor: "end", tx: form.w },
        { ...stacked, py: form.h + 2, ty: 0, cost: 6 },
      ];
      for (const s of shapes) {
        const spot = nearestFree(mark.at.x - s.px - pic / 2, mark.at.y - s.py - pic / 2, s.w, s.h, taken, NET_GAP, bounds);
        if (spot && (!best || spot.far + s.cost < best.far + best.cost)) {
          best = { ...s, x: spot.x, y: spot.y, far: spot.far, form: form };
        }
      }
    }
    return best;
  }

  function showMark(mark, s, pic) {
    if (mark.shown !== s.form) {
      writeMark(mark, s.form);
    }
    mark.pic = { x: s.x + s.px + pic / 2, y: s.y + s.py + pic / 2 };
    for (const [k, v] of [["x", s.x + s.px], ["y", s.y + s.py], ["width", pic], ["height", pic]]) {
      mark.img.setAttribute(k, v.toFixed(1));
    }
    mark.label.setAttribute("text-anchor", s.anchor);
    mark.label.setAttribute("y", (s.y + s.ty - s.form.top).toFixed(1));
    for (const t of mark.label.children) {
      t.setAttribute("x", (s.x + s.tx).toFixed(1));
    }
  }

  // ---- A gateway and its boxes ----

  // The gateway in the middle, each box a pixel computer around it. A cluster is laid out again only
  // when its boxes, their locations or the window's size change, so a pulse is never restarted by a
  // refresh.

  // The computers: E the edge, L the lit side of the case, C the case, D its shaded side, H the light on
  // the glass and S the screen, with a face on it.
  const FACED = [
    "EEEEEEEEEEEEEEEEEE",
    "ELLLLLLLLLLLLLLLLE",
    "ECEEEEEEEEEEEEEECE",
    "ECEHHHHHHHHHHHHECE",
    "ECESSSSSSSSSSSSECE",
    "ECESSSSSSSSSSSSECE",
    "ECESSSSSSSSSSSSECE",
    "ECESSSSSSSSSSSSECE",
    "ECESSSSSSSSSSSSECE",
    "ECESSSSSSSSSSSSECE",
    "ECEEEEEEEEEEEEEECE",
    "EDDDDDDDDDDDDDDDDE",
    "EEEEEEEEEEEEEEEEEE",
    "     EDDDDDDE     ",
    "   ECCCCCCCCCCE   ",
    "   EEEEEEEEEEEE   ",
  ];
  const FACED_LOOK = { E: "edge", L: "lit", C: "case", D: "low", S: "screen", H: "light" };
  // The faces, on the same cells: I is ink and T a tongue. A computer that smiles can blink: U is the upper
  // half of its eyes, O the lower half and B the rest of its lids.
  const FACES = {
    smile: [
      "", "", "", "",
      "      U    U      ",
      "     BOB  BOB     ",
      "",
      "      I    I      ",
      "       IIII       ",
    ],
    open: [
      "", "", "", "",
      "      I    I      ",
      "      I    I      ",
      "",
      "      IIIIII      ",
      "       ITTI       ",
    ],
    asleep: [
      "", "", "", "", "", "",
      "     III  III     ",
    ],
  };
  const SPRITE = { w: 18, h: 16 }; // a computer, in cells
  const HIT = 24.5; // px: the least space to press a box in, as the windows' buttons have (--hit)
  const NET_PAD = 4; // computers and labels keep this far inside the drawing
  const NET_GAP = 6; // and this far from the gateway and from each other (two computers: 4)
  const WIRE = 8; // px: half the wire on the home page with its dark edge, and a little night at its side
  const NEAR_NAMES = 24; // px: two names on one line that stand closer than this read as one
  const GATEWAY_LINE = 24; // characters a line of the gateway's label holds before it wraps at a space

  // gatewayLines breaks a name into lines of at most max characters at spaces; a word longer than a
  // line stays whole (layoutNetwork squeezes it to the drawing).
  function gatewayLines(name, max) {
    const lines = [];
    for (const word of name.split(" ").filter((w) => w)) {
      const last = lines.length - 1;
      if (last >= 0 && lines[last].length + 1 + word.length <= max) {
        lines[last] += " " + word;
      } else {
        lines.push(word);
      }
    }
    return lines;
  }

  function pixelComputer() {
    const g = svgEl("g", {}, "pc");
    g.append(svgEl("rect", { x: 3, y: 3, width: 12, height: 7 }, "glass")); // what a flickering screen shows
    for (const letter of Object.keys(FACED_LOOK)) {
      g.append(svgEl("path", { d: cells(FACED, letter) }, FACED_LOOK[letter]));
    }
    g.append(svgEl("g", { "aria-hidden": "true" }, "face"));
    return g;
  }

  // guardOf is who stands beside a box's computer (CT.figure, ADR 0083), on the dashboard and for this gateway's
  // boxes: the rule goes by the name, and a box of that name on another gateway is somebody else's.
  function guardOf(gw, c) {
    return alone || !gw.self || c.isBrowserNode ? null : CT.figure(c).character;
  }

  // setGuard draws them in front of the computer on the side of the gateway, w wide and h high in all, on the
  // ground that the computer stands on.
  function setGuard(node, plan, side) {
    if (node.who && !node.guard) {
      node.guard = svgEl("svg", { viewBox: "0 0 96 84", "aria-hidden": "true" }, "guard");
      node.guard.append(svgEl("image", { href: node.who.strip, width: 768, height: 84 }), svgEl("rect", { width: 96, height: 84, fill: "transparent" }, "stand"));
      node.icon.after(node.guard);
    }
    if (!node.guard) {
      return;
    }
    const w = guardWidth(plan);
    const h = (w * 84) / 96;
    const [x, y] = node.at;
    for (const [k, v] of [["x", x + (side * plan.w) / 2 - w / 2], ["y", y + plan.h / 2 - h + 1], ["width", w], ["height", h]]) {
      node.guard.setAttribute(k, v.toFixed(1));
    }
  }
  const guardWidth = (plan) => plan.h * 1.2;

  function makeNode(cl, name) {
    const link = svgEl("line", {}, "link");
    // A link for the mouse and the finger (ADR 0072). The keyboard has the list, so Tab passes the map.
    const g = svgEl("a", { "data-box": name, tabindex: "-1" }, "node");
    const hit = svgEl("rect", {}, "hit");
    const tip = svgEl("title", {}, ""); // the label in full, on hover
    const icon = pixelComputer();
    const label = svgEl("text", { "text-anchor": "middle" }, "net-label");
    const nameT = svgEl("tspan", {}, "");
    nameT.textContent = name;
    const placeT = svgEl("tspan", {}, "net-label place");
    label.append(nameT, placeT);
    g.append(tip, hit, icon, label);
    cl.links.append(link);
    cl.boxes.append(g);
    return { g: g, link: link, hit: hit, at: [0, 0], w: 0, h: 0, free: 0, online: false, serving: false, icon: icon, label: label, nameT: nameT, placeT: placeT, tip: tip, flashTimer: 0 };
  }

  // setFace gives a computer the face for what the API says of its box: asleep offline, its mouth open
  // while it answers a call and for the moment of one that a refresh found, else a smile. To blink, the
  // eyes go, with the patch of screen that hides the lids.
  function setFace(node) {
    const face = !node.online ? "asleep" : node.serving || node.g.classList.contains("flash") ? "open" : "smile";
    if (node.g.dataset.face === face) {
      return;
    }
    node.g.dataset.face = face;
    const rows = FACES[face];
    const parts = [svgEl("path", { d: cells(rows, "I") }, "ink")];
    if (face === "smile") {
      const eyes = svgEl("g", {}, "eyes");
      eyes.append(svgEl("path", { d: cells(rows, "[OB]") }, "glass"), svgEl("path", { d: cells(rows, "[OU]") }, "ink"));
      parts.push(svgEl("path", { d: cells(rows, "[OB]") }, "ink"), eyes);
    } else if (face === "open") {
      parts.push(svgEl("path", { d: cells(rows, "T") }, "tongue"));
    }
    node.icon.querySelector(".face").replaceChildren(...parts);
  }

  // heroOf is the address of a box's Hero Profile, on the gateway it belongs to; "" for a browser tab,
  // which has none, and for a peer with no address.
  function heroOf(gw, c) {
    return c.isBrowserNode || (!gw.self && !gw.origin) ? "" : (gw.self ? "" : gw.origin) + "/hero/" + encodeURIComponent(c.name);
  }

  // linkNode points a box at its profile, and keeps the space to press at 24 px or more at any zoom,
  // up to where the next box's begins.
  function linkNode(gw, c, node) {
    const to = heroOf(gw, c);
    if (to && node.g.getAttribute("href") !== to) {
      node.g.setAttribute("href", to);
      if (!gw.self) { // another site: it opens beside this one, and hears nothing of it
        node.g.setAttribute("target", "_blank");
        node.g.setAttribute("rel", "noopener noreferrer");
      }
    }
    const least = Math.min(HIT / view.k, node.free);
    const w = Math.max(node.w, least);
    const h = Math.max(node.h, least);
    for (const [k, v] of [["x", node.at[0] - w / 2], ["y", node.at[1] - h / 2], ["width", w], ["height", h]]) {
      node.hit.setAttribute(k, v.toFixed(1));
    }
  }

  function makeCluster(gw) {
    const g = svgEl("g", { "data-gateway": gw.id }, "cluster");
    const links = svgEl("g", {}, "links");
    const middle = svgEl("g", {}, "gateway");
    const img = svgEl("image", { href: "/img/logo.png", width: 88, height: 88, x: 0, y: 0 });
    const label = svgEl("text", { "text-anchor": "middle" }, "net-label");
    const note = svgEl("text", { "text-anchor": "middle" }, "net-label place");
    middle.append(img, label, note);
    const boxes = svgEl("g", {}, "nodes");
    const more = svgEl("text", { x: 12, y: 0 }, "net-label place net-more");
    g.append(links, middle, boxes, more);
    layer.clusters.append(g);
    return { g: g, links: links, boxes: boxes, gateway: { img: img, label: label, note: note }, more: more, nodes: new Map(), key: "", title: "", moved: [] };
  }

  // writeLines puts lines into an SVG text, one tspan to a line, through textContent.
  function writeLines(text, lines) {
    text.replaceChildren(...lines.map((line, i) => {
      const t = svgEl("tspan", { dy: i ? "1.2em" : "0" }, "");
      t.textContent = line;
      return t;
    }));
  }

  // boxesOf is what a cluster draws: this gateway's boxes and its vouched browser tabs, each kind
  // clearly labelled, or a peer's boxes as it last gave them.
  function boxesOf(gw) {
    if (!gw.self) {
      return gw.online && gw.boxes ? gw.boxes : [];
    }
    return cards.concat(browserNodes.map((bn) => ({
      name: bn.id,
      location: "WASM tab",
      status: "online",
      in_flight: bn.busy ? 1 : 0,
      isBrowserNode: true,
      displayName: bn.display_name || bn.id,
      model: bn.model || "wasm",
    })));
  }

  // noteOf says why a peer's cluster holds no boxes, in lines of at most line characters; [] when it holds some.
  function noteOf(gw, line) {
    if (gw.self || (gw.online && gw.boxes && gw.boxes.length)) {
      return [];
    }
    if (!gw.online) {
      return ["Offline"];
    }
    if (gw.boxes) {
      return ["Waiting for its first box."];
    }
    if (gw.failed || !gw.origin) {
      return gatewayLines(countText(gw) + " at its last heartbeat.", line).concat("Its boxes could not be read.");
    }
    return [countText(gw), "Reading its boxes."];
  }

  // familiar picks the boxes of a map that stands alone, which is there for the names people know: as
  // many as keep their whole names. A narrow drawing has room for a few, so it leaves the offline ones out.
  function familiar(all, W) {
    const online = all.filter((c) => c.status === "online");
    if (W < 600) {
      return (online.length ? online : all).slice(0, 8);
    }
    return online.concat(all.filter((c) => c.status !== "online")).slice(0, 14);
  }

  function drawCluster(gw, W, H) {
    const cl = gw.cluster || (gw.cluster = makeCluster(gw));
    cl.g.setAttribute("display", "inline"); // first: a drawing that is hidden cannot be measured
    cl.g.setAttribute("transform", "translate(" + (view.x + view.k * gw.x - (view.k * W) / 2).toFixed(2) + " " +
      (view.y + view.k * gw.y - (view.k * H) / 2).toFixed(2) + ") scale(" + view.k.toFixed(4) + ")");
    cl.g.dataset.status = gw.online ? "online" : "offline";
    const all = boxesOf(gw);
    const shown = (alone ? familiar(all, W) : all.slice(0, NET_MAX)).sort(byName);
    const hidden = (gw.self ? cards.length : all.length) - shown.length;
    const note = noteOf(gw, W < 600 ? 28 : 50);
    const key = JSON.stringify([W, H, gw.name, note, hidden,
      shown.map((c) => [c.name, c.location || "", !!c.isBrowserNode])]); // bidi: a layout key, never shown
    if (key !== cl.key) {
      cl.key = key;
      const line = alone || (W < 600 && shown.length > 8) ? 12 : GATEWAY_LINE; // narrow, where the boxes' names need the room
      if (cl.title !== line + gw.name) {
        cl.title = line + gw.name;
        writeLines(cl.gateway.label, gatewayLines(gw.name, line));
      }
      writeLines(cl.gateway.note, note);
      if (!alone) { // the home page has a list of every box under its drawing
        cl.more.textContent = hidden > 0 ? "and " + plural(hidden, "more box", "more boxes") + (gw.self ? " in the list below" : " on its dashboard") : "";
      }
      layoutNetwork(gw, shown, W, H);
    }
    if (alone) {
      show("net-key", shown.some((c) => c.status !== "online"));
      setText($("net-key-off"), shown.some((c) => c.status === "paused") ? "Paused or offline" : "Offline"); // both are dark
    }
    for (const c of shown) {
      const node = cl.nodes.get(c.name);
      if (!node) {
        continue;
      }
      linkNode(gw, c, node);
      const online = c.status === "online";
      const serving = online && finite(c.in_flight) && c.in_flight > 0;
      const kind = c.isBrowserNode ? "wasm-tab" : "dedicated";
      for (const el of [node.g, node.link]) {
        el.setAttribute("data-status", online ? "online" : "offline");
        el.setAttribute("data-kind", kind);
        el.classList.toggle("serving", serving);
      }
      node.online = online;
      node.serving = serving;
      setFace(node);
    }
  }

  // listBoxes fills the home page's list of every box, each a link to its Hero Profile with its status.
  // A box keeps its row, so the place of someone who reads the list holds through a refresh. Online
  // boxes come first; while the list is open the rows stay where they are, and a new box goes last.
  const rows = new Map(); // box name -> { li, status }
  function listBoxes() {
    const list = $("net-boxes");
    const all = cards.map((c) => ({ name: c.name, state: CT.stateOf(c.status), online: c.status === "online" }))
      .sort((a, b) => Number(b.online) - Number(a.online) || byName(a, b));
    show("net-list", all.length > 0);
    setText($("net-list-title"), all.length === 1 ? "List the box" : "List all " + num(all.length) + " boxes");
    const names = new Set(all.map((b) => b.name));
    for (const [name, row] of rows) {
      if (!names.has(name)) {
        if (row.li.contains(document.activeElement)) {
          $("net-list-title").focus({ preventScroll: true });
        }
        row.li.remove();
        rows.delete(name);
      }
    }
    for (const b of all) {
      let row = rows.get(b.name);
      if (!row) {
        const a = document.createElement("a");
        a.href = heroOf(self, b);
        a.textContent = b.name;
        row = { li: document.createElement("li"), status: document.createElement("span") };
        row.li.append(a, " ", row.status);
        rows.set(b.name, row);
        list.append(row.li);
      }
      setText(row.status, b.state);
    }
    if (!$("net-list").open && all.some((b, i) => list.children[i] !== rows.get(b.name).li)) {
      list.append(...all.map((b) => rows.get(b.name).li));
    }
  }

  // summarize puts the map into words for a screen reader, and says when no box is online.
  function summarize() {
    const online = cards.filter((c) => c.status === "online");
    show("net-empty", online.length === 0 && browserNodes.length === 0 && (given || !alone));
    const sentence = (list) => list.map((c) => c.name + (c.location ? " (" + isolated(c.location) + ")" : "")).join(", ");
    const paused = cards.filter((c) => c.status === "paused");
    const offline = cards.filter((c) => CT.stateOf(c.status) === "offline");
    const peers = gateways.filter((gw) => !gw.self);
    const gw = aimed();
    const there = !gw.self && inView(gw) ? boxesOf(gw) : [];
    if (alone && !given) {
      setText($("net-summary"), "Waiting for the first figures.");
      return;
    }
    if (alone) {
      listBoxes();
    }
    setText($("net-summary"),
      plural(online.length, "box", "boxes") + " online" +
      (browserNodes.length ? " and " + plural(browserNodes.length, "vouched browser tab", "vouched browser tabs") + " online." : ".") +
      (online.length ? " Online: " + sentence(online) + "." : "") +
      (paused.length ? " Paused: " + sentence(paused) + "." : "") +
      (offline.length ? " Offline: " + sentence(offline) + "." : "") +
      (peers.length ? " Other gateways: " + peers.map((p) => isolated(p.name) + (p.place ? " (" + isolated(p.place) + ")" : "") + ", " +
        (p.online ? countText(p) : "offline")).join("; ") + "." : "") +
      (there.length ? " The map shows the boxes of " + isolated(gw.name) + ": " + sentence(there.slice(0, NET_MAX)) + "." : ""));
  }

  // layoutNetwork places the computers and their labels by trying layouts and checking each. A
  // layout is a ring round the gateway, or arcs or columns on its two sides, at several widths and
  // heights; with large computers, then smaller ones; with the gateway at its full size, then
  // smaller. No computer may touch the gateway, its label or another computer, or leave the
  // drawing. Each label then takes the fullest text that fits in one of its
  // places (beside its computer, over it, under it) without touching any of those or another label:
  // the place on a second line, then on the same line, then the box name alone (its place goes to
  // the line under the drawing), then the name shortened. Each thing given up has a cost: the first
  // layout that gives up nothing wins, else the cheapest.
  function layoutNetwork(owner, shown, W, H) {
    const cl = owner.cluster;
    const small = W < 600;
    const cx = W / 2;
    const gw = cl.gateway;
    const noted = gw.note.childElementCount > 0;
    let cy = H / 2 - (small ? 8 : 14);
    // A line wider than the drawing is squeezed to fit it, as the longest name a setting takes can
    // be (the page's CSP leaves no inline style, so the width goes in textLength).
    const room = small || noted ? W - 2 * NET_PAD : Math.floor(W * 0.4); // beside the label, the computers need room
    for (const t of [...gw.label.children, ...gw.note.children]) {
      t.removeAttribute("textLength");
      t.removeAttribute("lengthAdjust");
      if (t.getComputedTextLength() > room) {
        t.setAttribute("textLength", String(room));
        t.setAttribute("lengthAdjust", "spacingAndGlyphs");
      }
    }
    const under = alone ? 4 + parseFloat(getComputedStyle(gw.label).fontSize) : 20; // from the picture to the first line of the name
    const gateway = (gs) => {
      gw.img.setAttribute("x", String(cx - gs / 2));
      gw.img.setAttribute("y", String(cy - gs / 2));
      gw.img.setAttribute("width", String(gs));
      gw.img.setAttribute("height", String(gs));
      gw.label.setAttribute("x", String(cx));
      gw.label.setAttribute("y", String(cy + gs / 2 + under));
      for (const t of [...gw.label.children, ...gw.note.children]) {
        t.setAttribute("x", String(cx));
      }
      if (noted) {
        const b = gw.label.getBBox();
        const top = gw.note.getBBox().y - Number(gw.note.getAttribute("y") || "0"); // from its first baseline up
        gw.note.setAttribute("y", String(b.y + b.height - top));
      }
    };

    const names = new Set(shown.map((c) => c.name));
    for (const [name, node] of cl.nodes) {
      if (!names.has(name)) {
        node.g.remove();
        node.link.remove();
        cl.nodes.delete(name);
      }
    }
    cl.moved = [];
    if (noted) {
      // A gateway with a note holds no boxes: the picture, the name and the note, one under the other
      // in the middle of the drawing.
      for (const gs of [48, 32]) {
        gateway(gs);
        const foot = gw.note.getBBox();
        const spare = H - 2 * NET_PAD - (foot.y + foot.height - (cy - gs / 2));
        if (spare >= 0 || gs === 32) {
          cy = NET_PAD + Math.max(0, spare / 2) + gs / 2;
          gateway(gs);
          return;
        }
      }
    }
    cl.more.setAttribute("y", String(H - 10));
    const nodes = shown.map((c) => {
      let node = cl.nodes.get(c.name);
      if (!node) {
        node = makeNode(cl, c.name);
        cl.nodes.set(c.name, node);
      }
      node.name = c.name;
      node.loc = typeof c.location === "string" && !alone ? c.location : ""; // bidi: shown through isolated() and place()
      node.tip.textContent = c.isBrowserNode
        ? isolated(c.displayName || c.name) + " (Vouched browser tab · " + (c.model || "wasm") + ")"
        : c.name + (node.loc ? " · " + isolated(node.loc) : "");
      node.forms = labelForms(node);
      node.who = guardOf(owner, c);
      return node;
    });
    const inside = (b) => b.x1 >= NET_PAD && b.y1 >= NET_PAD && b.x2 <= W - NET_PAD && b.y2 <= H - NET_PAD;
    const widest = (kind) => nodes.reduce((w, node) => Math.max(w, ...node.forms.filter((f) => f.kind === kind).map((f) => f.w)), 0);
    const labelWidths = [widest("two"), widest("one"), widest("name")];
    const nameWidths = nodes.map((node) => { // on one line, and on two where the name breaks
      const width = (kind) => (node.forms.find((f) => f.kind === kind) || node.forms[0]).w;
      return { one: width("name"), two: width("split") };
    });
    const byWidth = nodes.map((_, i) => i).sort((a, b) => nameWidths[b].one - nameWidths[a].one || a - b);
    const apartBy = alone || nodes.length > 10 ? 0 : 4; // a computer has a dark edge of its own
    let best = null;
    let fallback = null;
    // The gateway at its full size, then smaller where the labels need the room.
    (small ? [64, 48] : [92, 64]).forEach((gs, k) => {
      gateway(gs);
      // What no computer or label may touch: the gateway, its label, the note on boxes not drawn.
      const fixed = [bbox(gw.img), bbox(gw.label)];
      if (cl.more.textContent) {
        fixed.push(bbox(cl.more));
      }
      if (alone) { // the way of the lime wire, which home.js draws from the gateway down to the sign
        fixed.push({ x1: cx - WIRE, y1: fixed[1].y2, x2: cx + WIRE, y2: H });
      }
      const room = { gateway: Math.max(gs, fixed[1].x2 - fixed[1].x1) / 2, labels: labelWidths, names: nameWidths, byWidth: byWidth };
      for (const plan of netPlans(nodes.length, W, H, small, room)) {
        if (best && best.score === 0) {
          return;
        }
        plan.gs = gs;
        plan.fixed = fixed;
        plan.cost += 3 * k;
        plan.icons = plan.at.map(([x, y], i) => {
          const beside = nodes[i].who ? guardWidth(plan) / 2 : 0; // whoever stands there takes room towards the gateway
          return { x1: x - plan.w / 2 - (x > cx ? beside : 0), y1: y - plan.h / 2 - (beside ? 3 : 0), x2: x + plan.w / 2 + (x > cx ? 0 : beside), y2: y + plan.h / 2 };
        });
        const bad = plan.icons.filter((b, i) => !inside(b) || fixed.some((f) => hits(b, f)) || plan.icons.some((o, j) => j !== i && hits(b, o, apartBy))).length;
        if (bad) {
          if (!fallback || bad < fallback.bad) {
            fallback = { plan: plan, bad: bad };
          }
          continue;
        }
        // A link through another computer reads as a wrong connection; one under the Gateway
        // label passes behind its letters (see .net-label), which costs a little.
        plan.at.forEach(([x, y], i) => {
          plan.cost += plan.icons.some((o, j) => j !== i && crosses(cx, cy, x, y, o)) ? 12 : crosses(cx, cy, x, y, fixed[1]) ? 1 : 0;
        });
        if (best && plan.cost >= best.score) {
          continue;
        }
        const labels = placeLabels(nodes, plan, fixed, inside, W, H, small, cx, cy, best ? best.score - plan.cost : Infinity);
        if (labels && (!best || plan.cost + labels.cost < best.score)) {
          best = { plan: plan, picks: labels.picks, score: plan.cost + labels.cost };
        }
      }
    });
    if (!best && !fallback) {
      return;
    }
    if (!best) {
      // More computers than the drawing holds apart: the layout that overlaps least, and labels
      // only where they fit.
      const plan = fallback.plan;
      best = { plan: plan, picks: placeLabels(nodes, plan, plan.fixed, inside, W, H, small, cx, cy, Infinity).picks };
    }
    gateway(best.plan.gs);
    const moved = cl.moved;
    nodes.forEach((node, i) => {
      const [x, y] = best.plan.at[i];
      const { w, h, px } = best.plan;
      node.icon.setAttribute("transform", "translate(" + (x - w / 2).toFixed(4) + " " + (y - h / 2).toFixed(4) + ") scale(" + px + ")"); // on whole pixels of the screen
      node.at = [x, y];
      node.w = w;
      node.h = h;
      setGuard(node, best.plan, x > cx ? -1 : 1);
      node.free = Math.min(...best.plan.at.map(([ox, oy], j) => (j === i ? Infinity : Math.max(Math.abs(ox - x), Math.abs(oy - y)))));
      node.link.setAttribute("x1", String(cx));
      node.link.setAttribute("y1", String(cy));
      node.link.setAttribute("x2", x.toFixed(1));
      node.link.setAttribute("y2", y.toFixed(1));
      const pick = best.picks[i];
      setLabel(node, pick ? pick.form : { kind: "none", name: "", place: "", lines: 1 }, pick ? pick.anchor : "start", pick ? pick.lx : 0, pick ? pick.ly : 0);
      if (node.loc && (!pick || pick.form.moved)) {
        moved.push(node);
      }
    });
  }


  // computerSizes lists the sizes a computer can take, a cell's width in px, largest first, each with its
  // cost. A cell with a face on it is a whole number of the screen's own pixels, so there are sizes in
  // between where the screen has the pixels for them. Under 3 px a cell a face gets hard to read, so that
  // costs more, and a phone goes on to 1.5 before it cuts a name.
  function computerSizes(W, small) {
    const dpr = window.devicePixelRatio || 1;
    const sizes = (small ? [3, 2.5, 2, 1.5] : W < 900 ? [3, 2.5, 2] : [4, 3.5, 3, 2.5, 2]).map((px) => Math.max(1, Math.round(px * dpr)) / dpr);
    return sizes.filter((px, i) => sizes.indexOf(px) === i)
      .map((px) => ({ px: px, cost: 4 * Math.max(0, sizes[0] - Math.max(3, px)) + 20 * Math.max(0, 3 - px) }));
  }

  // onPixel moves the middle of a computer with a face, size wide, so that its side stands on a whole
  // pixel of the screen.
  function onPixel(middle, size) {
    const dpr = window.devicePixelRatio || 1;
    return Math.round((middle - size / 2) * dpr) / dpr + size / 2;
  }

  // netPlans yields the layouts to try, most preferred first: for each size of computer, a ring
  // round the gateway (turned by a quarter step at a time), then arcs and columns on its two sides
  // (some boxes up the left, the rest down the right, as the ring goes round), each at several
  // widths and heights. Widths where the widest label fits beside its computer come first.
  function* netPlans(n, W, H, small, room) {
    const shapes = [];
    const turn = n % 4 === 0 ? Math.PI / n : 0; // four, eight or twelve: none on the gateway's vertical
    for (const q of [0, 0.5, 0.25, 0.75]) {
      shapes.push(Array.from({ length: n }, (_, i) => {
        const a = Math.PI + turn + (2 * Math.PI * (i + q)) / n;
        return [Math.cos(a), Math.sin(a)];
      }));
    }
    const splits = [Math.ceil(n / 2), Math.floor(n / 2)].filter((k, i, all) => all.indexOf(k) === i);
    const sides = (left, at) => {
      const out = [];
      for (let j = 0; j < left; j++) {
        out.push(at(-1, j, left));
      }
      for (let j = 0; j < n - left; j++) {
        out.push(at(1, j, n - left));
      }
      return out;
    };
    if (n > 4) {
      // Two bows round the gateway, their ends drawn in: large computers stand one above the other, and
      // the longest names go to the ends, which have the most room beside them. The two longest go to
      // opposite corners, since two at the top would meet in the middle.
      for (const inner of [0.44, 0.34, 0.6, 0.8, 1]) {
        for (const left of splits) {
          const seats = sides(left, (side, j, k) => {
            const v = k > 1 ? -side * (1 - (2 * j) / (k - 1)) : 0;
            const uy = Math.sign(v) * Math.pow(Math.abs(v), 0.85);
            return [side * (inner + (1 - inner) * (1 - uy * uy)), uy];
          }).sort((a, b) => Math.abs(b[1]) - Math.abs(a[1]) || a[1] - b[1] || a[0] - b[0]);
          const shape = [];
          room.byWidth.forEach((node, i) => {
            shape[node] = seats[[0, 3, 2, 1][i] ?? i];
          });
          shape.bow = true;
          shapes.push(shape);
        }
      }
    }
    for (const deg of [80, 60, 40]) {
      const t = (deg * Math.PI) / 180;
      for (const left of splits) {
        shapes.push(sides(left, (side, j, k) => {
          const a = side < 0 ? Math.PI - t + (2 * t * (j + 0.5)) / k : -t + (2 * t * (j + 0.5)) / k;
          return [Math.cos(a), Math.sin(a)];
        }));
      }
    }
    for (const left of splits) {
      // Up the left column, down the right one.
      shapes.push(sides(left, (side, j, k) => [side, k > 1 ? -side * (1 - (2 * j) / (k - 1)) : 0]));
      if (n > 8) {
        // Two columns a side, in turn, for more computers than one column holds.
        shapes.push(sides(left, (side, j, k) => [side * (j % 2 ? 0.55 : 1), k > 1 ? -side * (1 - (2 * j) / (k - 1)) : 0]));
      }
    }
    if (small && n > 10) {
      // A crowd on a phone: two columns, the shortest names beside the gateway, and in each other row a long
      // name opposite a short one.
      const half = Math.ceil(n / 2);
      const height = (j) => 1 - (2 * j) / (half - 1);
      const inner = Math.min(6, n);
      const middle = [0, 1, 2].map((j) => Math.floor(half / 2) - 1 + j);
      const outer = Array.from({ length: half }, (_, j) => j).filter((j) => !middle.includes(j)).sort((a, b) => Math.abs(height(b)) - Math.abs(height(a)));
      const long = room.byWidth.slice(0, n - inner);
      const shape = [];
      outer.forEach((j, i) => {
        const side = i % 2 ? 1 : -1;
        for (const [node, x] of [[long.shift(), side], [long.pop(), -side]]) {
          if (node !== undefined) {
            shape[node] = [x, -height(j)];
          }
        }
      });
      long.concat(room.byWidth.slice(n - inner)).forEach((node, i) => {
        shape[node] = [i % 2 ? 1 : -1, -height(middle[Math.floor(i / 2) % 3])];
      });
      shapes.push(shape);
    }
    for (const { px, cost } of computerSizes(W, small)) {
      const w = SPRITE.w * px;
      const h = SPRITE.h * px;
      const rxMax = Math.max(0, W / 2 - NET_PAD - w / 2);
      const rxMin = Math.min(rxMax, room.gateway + w / 2 + NET_GAP);
      const ryMax = Math.max(0, H / 2 - NET_PAD - h / 2);
      const widths = [];
      for (const rx of room.labels.map((lw) => W / 2 - NET_PAD - w / 2 - 10 - lw - 1)
        .concat([0, 1, 2, 3, 4, 5].map((k) => rxMax - ((rxMax - rxMin) * k) / 5))) {
        if (rx >= rxMin && rx <= rxMax && !widths.some((o) => Math.abs(o - rx) < 2)) {
          widths.push(rx);
        }
      }
      for (const shape of shapes) {
        // A bow is as wide as leaves each name its room, on one line or on two.
        const fits = !shape.bow ? [] : ["one", "two"].map((lines) =>
          Math.min(...shape.map(([ux], i) => (W / 2 - NET_PAD - w / 2 - 11 - room.names[i][lines]) / Math.abs(ux)))).filter((rx) => rx > 0 && rx <= rxMax);
        // Computers with faces spread over the drawing's height: a flat layout has its cost.
        const flat = (fy) => (alone && n > 4 ? 10 * (1 - fy * Math.max(...shape.map(([, uy]) => Math.abs(uy)))) : 0);
        for (const fy of [1, 0.7, 0.45]) {
          for (const rx of fits.concat(widths)) {
            yield { px: px, w: w, h: h, cost: cost + flat(fy), at: shape.map(([ux, uy]) => [onPixel(W / 2 + rx * ux, w), onPixel(H / 2 + ryMax * fy * uy, h)]) };
          }
        }
      }
    }
  }

  // labelForms lists the texts a node's label can take, fullest first, each measured: the place on
  // a second line, then on the same line; the box name alone, its place moved under the drawing;
  // then the name shortened. cost ranks them.
  function labelForms(node) {
    const name = node.name;
    const loc = node.loc; // bidi: shown through isolated()
    const forms = [];
    if (loc) {
      forms.push({ kind: "two", name: name, place: "· " + isolated(loc), lines: 2, cost: 0 });
      forms.push({ kind: "one", name: name, place: " · " + isolated(loc), lines: 1, cost: 1 });
    }
    forms.push({ kind: "name", name: name, place: "", lines: 1, cost: loc ? 10 : 0, moved: !!loc });
    const cut = name.length > 12 ? name.lastIndexOf("-", Math.ceil(name.length * 0.65)) + 1 : 0;
    if (cut) { // a long name goes on at its hyphen, on a second line
      forms.push({ kind: "split", name: name.slice(0, cut), place: name.slice(cut), lines: 2, cost: loc ? 12 : 2, moved: !!loc });
    }
    for (const k of [24, 16, 10]) {
      if (name.length > k + 1) {
        forms.push({ kind: "cut", name: name.slice(0, k) + "…", place: "", lines: 1, cost: (alone ? 20 : 400) + name.length - k, moved: !!loc });
      }
    }
    for (const f of forms) {
      setLabel(node, f, "start", 0, 0);
      const b = node.label.getBBox();
      f.w = b.width;
      f.top = b.y;
      f.bottom = b.y + b.height;
    }
    return forms;
  }

  // setLabel writes a node's label in one of its forms, the first line's baseline at (lx, ly).
  function setLabel(node, f, anchor, lx, ly) {
    node.g.dataset.label = f.kind;
    node.label.setAttribute("text-anchor", anchor);
    node.label.setAttribute("x", String(lx));
    node.label.setAttribute("y", String(ly));
    node.nameT.textContent = f.name;
    node.placeT.textContent = f.place;
    node.placeT.classList.toggle("place", f.kind !== "split");
    if (f.lines === 2) {
      node.placeT.setAttribute("x", String(lx));
      node.placeT.setAttribute("dy", "1.2em");
    } else {
      node.placeT.removeAttribute("x");
      node.placeT.removeAttribute("dy");
    }
  }

  // placeLabels gives each node's label, the one with somebody beside its computer and then widest first, its cheapest form and place that touches
  // nothing. A label over a link is hard to read, so it costs more than moving a place under the
  // drawing, and less than shortening a name; one nearer another computer than its own costs a
  // little. It returns the picks and their cost, or null once the cost passes limit.
  // In a crowd one that found no place, or only one for a part of its name, goes first in another round.
  function placeLabels(nodes, plan, fixed, inside, W, H, small, cx, cy, limit) {
    const order = nodes.map((_, i) => i).sort((a, b) => Number(!!nodes[b].who) - Number(!!nodes[a].who) || nodes[b].forms[0].w - nodes[a].forms[0].w || a - b);
    let found = null;
    for (let round = nodes.length > 10 && !alone ? 4 : 1; round > 0; round--) {
      const next = labelRound(order, nodes, plan, fixed, inside, W, H, small, cx, cy, found ? found.cost : limit);
      if (next.picks) {
        found = next;
      }
      if (next.short < 0) {
        break;
      }
      order.unshift(...order.splice(order.indexOf(next.short), 1));
    }
    return found;
  }

  // labelRound is one round of placeLabels in the order given: {picks, cost}, or no picks once the cost passes
  // limit. short is the last node that got no label or a shortened one, and -1 when there is none.
  function labelRound(order, nodes, plan, fixed, inside, W, H, small, cx, cy, limit) {
    const taken = fixed.concat(plan.icons);
    const picks = [];
    let short = -1;
    let cost = 0;
    for (const i of order) {
      const [x, y] = plan.at[i];
      let pick = null;
      for (const form of nodes[i].forms) {
        if (pick && form.cost >= pick.cost) {
          break;
        }
        for (const spot of spots(x, y, plan.w, plan.h, form, W, H, small)) {
          const b = spot.box;
          let c = form.cost + spot.cost;
          if ((pick && c >= pick.cost) || !inside(b) || taken.some((o) => hits(b, o))) {
            continue;
          }
          c += 12 * plan.at.filter(([nx, ny]) => crosses(cx, cy, nx, ny, b)).length;
          // A label nearer another computer than its own reads as that one's.
          const own = apart(b, plan.icons[i]);
          if (plan.icons.some((o, j) => j !== i && apart(b, o) < own + 4)) {
            c += 5;
          }
          if (alone && !small && picks.some((o) => hits({ ...b, x1: b.x1 - NEAR_NAMES, x2: b.x2 + NEAR_NAMES }, o.box, 0))) {
            c += 3;
          }
          if (!pick || c < pick.cost) {
            pick = { form: form, anchor: spot.anchor, lx: spot.lx, ly: spot.ly, box: b, cost: c };
          }
        }
      }
      if (pick) {
        taken.push(pick.box);
        picks[i] = pick;
        cost += pick.cost;
      } else {
        cost += 1000;
      }
      if (!pick || pick.form.kind === "cut") {
        short = i;
      }
      if (cost > limit) {
        return { picks: null, cost: cost, short: short };
      }
    }
    return { picks: picks, cost: cost, short: short };
  }

  // spots lists the places a label of form f can take round a computer at (x, y), w by h, each
  // with its baseline, its box and its cost. On a wide drawing beside the computer comes first, on
  // the far side from the gateway, centred, then level with its top or bottom; then over or under
  // it, centred and moved sideways as far as the drawing needs, or level with its edge; then
  // beside it on the gateway's side. On a narrow drawing over and under come first.
  function spots(x, y, w, h, f, W, H, small) {
    const tall = f.bottom - f.top;
    const out = [];
    const add = (anchor, lx, top, cost) => {
      const x1 = anchor === "start" ? lx : anchor === "end" ? lx - f.w : lx - f.w / 2;
      out.push({ anchor: anchor, lx: lx, ly: top - f.top, cost: cost, box: { x1: x1, y1: top, x2: x1 + f.w, y2: top + tall } });
    };
    const beside = (dir, cost) => {
      const anchor = dir > 0 ? "start" : "end";
      const lx = x + dir * (w / 2 + 10);
      add(anchor, lx, y - tall / 2, cost);
      add(anchor, lx, y - h / 2, cost + 0.25);
      add(anchor, lx, y + h / 2 - tall, cost + 0.25);
    };
    const over = (dir, cost) => {
      const top = dir < 0 ? y - h / 2 - NET_GAP - 2 - tall : y + h / 2 + NET_GAP + 2;
      add("middle", Math.min(Math.max(x, NET_PAD + f.w / 2), W - NET_PAD - f.w / 2), top, cost);
      // Level with the computer's edge, reaching towards the gateway.
      add(x < W / 2 ? "start" : "end", x < W / 2 ? x - w / 2 : x + w / 2, top, cost + 0.1);
    };
    const away = x >= W / 2 ? 1 : -1;
    const up = y < H / 2 ? -1 : 1;
    beside(away, small ? 0.5 : 0);
    over(up, small ? 0 : 0.5);
    over(-up, small ? 0.1 : 0.6);
    beside(-away, 0.75);
    return out;
  }

  // bbox is an SVG element's box in the drawing.
  function bbox(el) {
    const b = el.getBBox();
    return { x1: b.x, y1: b.y, x2: b.x + b.width, y2: b.y + b.height };
  }

  // hits tells whether boxes a and b come closer than gap (NET_GAP when not given).
  function hits(a, b, gap) {
    const g = gap === undefined ? NET_GAP : gap;
    return a.x1 < b.x2 + g && b.x1 < a.x2 + g && a.y1 < b.y2 + g && b.y1 < a.y2 + g;
  }

  // apart is how far apart boxes a and b are; 0 when they touch.
  function apart(a, b) {
    return Math.hypot(Math.max(0, a.x1 - b.x2, b.x1 - a.x2), Math.max(0, a.y1 - b.y2, b.y1 - a.y2));
  }

  // crosses tells whether the segment from (x1, y1) to (x2, y2) passes through box b.
  function crosses(x1, y1, x2, y2, b) {
    let t0 = 0;
    let t1 = 1;
    for (const [p, q] of [[x1 - x2, x1 - b.x1], [x2 - x1, b.x2 - x1], [y1 - y2, y1 - b.y1], [y2 - y1, b.y2 - y1]]) {
      if (p === 0) {
        if (q < 0) {
          return false;
        }
      } else if (p < 0) {
        t0 = Math.max(t0, q / p);
      } else {
        t1 = Math.min(t1, q / p);
      }
    }
    return t0 < t1;
  }


  // ---- The line under the drawing ----

  let underKey = "";

  // underLine says under the drawing where its places come from. On one gateway it lists the places
  // left off the labels. A move on its way to a gateway shows others first, and may pass where there is
  // none: the line is about the one in view, and stays as it was while there is none.
  function underLine(near, aimedAt) {
    if (alone) {
      return; // its labels hold no places, and its list has the boxes it leaves out
    }
    const gw = !near ? null : inView(aimedAt) ? aimedAt : gateways.find(inView);
    if (near && !gw && flight) {
      return;
    }
    const cl = gw ? gw.cluster : null;
    const key = JSON.stringify([near, cl ? gw.id + cl.key : "", gateways.length, unlisted]);
    if (key === underKey) {
      return;
    }
    underKey = key;
    if (cl) {
      placesLine(cl.moved, gw.self);
    } else if (near) {
      setText($("net-places"), "This part of the map is empty. Pick a gateway, or press Home.");
    } else {
      // One line has room for two sentences, and the count of the gateways left out matters more.
      setText($("net-places"), (unlisted ? plural(unlisted, "more gateway is", "more gateways are") + " listed below. "
        : gateways.length > 1 ? "Dashed lines are heartbeats. " : "") + "Places are as declared.");
    }
  }

  // placesLine lists under the drawing the declared places left off their labels, in the
  // drawing's order. On the projector it keeps to one line, so the drawing keeps its height: it
  // takes each place that still fits and counts the rest, each of which is in the list of boxes below,
  // or on the peer's own dashboard.
  function placesLine(moved, own) {
    const line = $("net-places");
    const rest = own ? "in the list below." : "on its dashboard.";
    if (!moved.length) {
      setText(line, "Places are as each owner declared them.");
      return;
    }
    const write = (list) => {
      if (!list.length) {
        line.replaceChildren("Declared places are " + rest);
        return;
      }
      const parts = ["Declared places: "];
      list.forEach((node, i) => {
        parts.push((i ? ", " : "") + node.name + " · ", place(node.loc));
      });
      parts.push(list.length < moved.length ? "; " + num(moved.length - list.length) + " more " + rest : ".");
      line.replaceChildren(...parts);
    };
    const over = () => line.scrollWidth > line.clientWidth + 1;
    const shown = [];
    for (const node of moved) {
      write(shown.concat(node));
      if (!over()) {
        shown.push(node);
      }
    }
    write(shown);
    while (shown.length && over()) {
      shown.pop();
      write(shown);
    }
  }

  // ---- A peer's boxes ----

  // startReading reads a peer's list every EVERY ms while its cluster is in view. The poller sleeps
  // while the tab is hidden.
  function startReading(gw) {
    if (!gw.reader) {
      gw.reader = poller(() => readPeer(gw), EVERY);
    }
    if (!gw.reading) {
      gw.reading = true;
      gw.reader.start();
    }
  }

  // stopReading stops the reads, drops the one under way and forgets the boxes: they would be old by
  // the next look.
  function stopReading(gw) {
    if (!gw.reading) {
      return;
    }
    gw.reading = false;
    gw.reader.stop();
    if (gw.abort) {
      gw.abort.abort();
      gw.abort = null;
    }
    gw.boxes = null;
    gw.failed = false;
    gw.retryAt = 0;
  }

  async function readPeer(gw) {
    if (performance.now() < gw.retryAt) {
      return;
    }
    const abort = new AbortController();
    gw.abort = abort;
    const late = window.setTimeout(() => abort.abort(), READ_TIMEOUT);
    let boxes = null;
    try {
      boxes = peerBoxes(await readList(gw.origin, abort.signal));
    } catch (e) {
      boxes = null;
    } finally {
      window.clearTimeout(late);
    }
    if (gw.abort !== abort) {
      return; // the peer left the view meanwhile
    }
    gw.abort = null;
    gw.boxes = boxes;
    gw.failed = boxes === null;
    gw.retryAt = gw.failed ? performance.now() + AFTER_FAILURE - EVERY / 2 : 0;
    refresh();
  }

  // readList reads a peer's public list with no key, cookie or referrer, follows no redirect and
  // gives up past PEER_BYTES.
  async function readList(origin, signal) {
    const res = await fetch(origin + "/api/boxes", { mode: "cors", credentials: "omit", cache: "no-store", redirect: "error", referrerPolicy: "no-referrer", signal: signal });
    if (!res.ok || !res.body) {
      throw new Error("no list");
    }
    const reader = res.body.getReader();
    const dec = new TextDecoder();
    let text = "";
    let size = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      size += value.byteLength;
      if (size > PEER_BYTES) {
        reader.cancel().catch(() => {});
        throw new Error("too long");
      }
      text += dec.decode(value, { stream: true });
    }
    return JSON.parse(text + dec.decode());
  }

  // peerBoxes keeps what the map draws of a peer's list: valid box names, each once, and their places
  // cleaned. A list of another shape is refused.
  function peerBoxes(list) {
    if (!Array.isArray(list)) {
      throw new Error("not a list");
    }
    const seen = new Set();
    const boxes = [];
    for (const c of list) {
      if (!c || typeof c.name !== "string" || c.name.length > NAME_MAX || !BOX_RE.test(c.name) || c.test || seen.has(c.name)) {
        continue;
      }
      seen.add(c.name);
      boxes.push({ name: c.name, location: clean(c.location, TEXT_MAX), status: CT.stateOf(c.status), in_flight: c.in_flight }); // bidi: shown through isolated() and place()
    }
    return boxes;
  }

  // ---- What the page hands over ----

  const map = {
    // setBoxes takes this gateway's boxes, as /api/boxes gives them.
    setBoxes(list) {
      cards = list;
      given = true;
      self.boxesOnline = list.filter((c) => c.status === "online").length;
      self.boxesTotal = list.length;
      refresh();
    },
    // still ends the look of calls under way, once nobody can say that they are.
    still() {
      cards = cards.map((c) => ({ ...c, in_flight: 0 }));
      refresh();
    },
    // setTabs takes its vouched browser tabs.
    setTabs(list) {
      browserNodes = list;
      refresh();
    },
    // setName takes its name, "" for the default.
    setName(name) {
      const next = name || DEFAULT_NAME;
      if (next !== self.name) {
        self.name = next;
        fillList();
        refresh();
      }
    },
    // name is the name in use.
    name: () => self.name,
    // setGateways takes the constellation's list, this gateway in it.
    setGateways: setGateways,
    // resize lays everything out again.
    resize() {
      for (const gw of gateways) {
        if (gw.cluster) {
          gw.cluster.key = "";
        }
        if (gw.mark) {
          gw.mark.key = "";
        }
      }
      underKey = "";
      refresh();
    },
    // flash marks a box of this gateway that finished a call, for a moment.
    flash(box) {
      const node = self.cluster && self.cluster.nodes.get(box);
      if (!node) {
        return;
      }
      node.g.classList.add("flash");
      setFace(node);
      window.clearTimeout(node.flashTimer);
      node.flashTimer = window.setTimeout(() => {
        node.g.classList.remove("flash");
        setFace(node);
      }, 1600);
    },
  };
  fillList();
  // The faces blink while the map is on the screen.
  new IntersectionObserver((seen) => svg.classList.toggle("in-sight", seen[seen.length - 1].isIntersecting)).observe($("net"));
  if (alone) {
    return map; // it stays where it opened, so the page keeps every key, wheel and finger
  }
  new ResizeObserver(() => {
    if (svg.dataset.drawn && outgrown()) {
      soon();
    }
  }).observe(svg);

  // ---- Hands on the map ----

  const net = $("net");
  const maximized = () => $("network-window").classList.contains("is-max");
  const pointIn = (x, y) => {
    const d = svg.getBoundingClientRect();
    return [x - d.left, y - d.top];
  };

  $("net-in").addEventListener("click", () => zoom(true));
  $("net-out").addEventListener("click", () => zoom(false));
  $("net-home").addEventListener("click", () => goTo(self));
  $("net-go").addEventListener("change", () => {
    const value = $("net-go").value;
    const gw = gateways.find((o) => o.id === value);
    if (gw) {
      goTo(gw);
    } else if (value === "world") {
      goWorld();
    }
  });

  // The wheel zooms with Ctrl or Command held, which is also how a trackpad's pinch arrives. Alone it
  // scrolls the page, except over the maximized window, where the page does not scroll.
  net.addEventListener("wheel", (ev) => {
    if (!world.W || (!ev.ctrlKey && !ev.metaKey && !maximized())) {
      return;
    }
    ev.preventDefault();
    drop();
    const turn = ev.deltaY * (ev.deltaMode === 1 ? 0.05 : ev.deltaMode ? 1 : 0.002) * (ev.ctrlKey ? 5 : 1);
    const [x, y] = pointIn(ev.clientX, ev.clientY);
    const to = about(x, y, view.k * Math.pow(2, clamp(-turn, -1, 1)));
    const gw = view.k < NEAR && turn < 0 ? markAt(ev.target) : null;
    if (gw) {
      // A mark can stand off its gateway's point: that point closes on the pointer as the map grows.
      const near = view.k / to.k;
      to.cx = gw.x - ((x - world.W / 2) * (1 - near) + (gw.x - view.cx) * view.k * near) / to.k;
      to.cy = gw.y - ((y - world.H / 2) * (1 - near) + (gw.y - view.cy) * view.k * near) / to.k;
    }
    Object.assign(view, to);
    if (turn < 0) {
      settle();
    }
    soon();
  }, { passive: false });

  function markAt(target) {
    const g = target instanceof Element ? target.closest(".gw-mark") : null;
    return g ? gateways.find((gw) => gw.id === g.dataset.gateway) : null;
  }

  // A mouse or a pen drags the map. A finger scrolls the page (touch-action in network-map.css).
  let drag = null;
  let dragged = false;
  svg.addEventListener("pointerdown", (ev) => {
    dragged = false;
    if (ev.pointerType !== "touch" && ev.button === 0) {
      drag = { id: ev.pointerId, x: ev.clientX, y: ev.clientY };
    }
  });
  svg.addEventListener("pointermove", (ev) => {
    if (!drag || ev.pointerId !== drag.id) {
      return;
    }
    if (!(ev.buttons & 1)) { // the button went up where the page did not hear it
      release();
      return;
    }
    const dx = ev.clientX - drag.x;
    const dy = ev.clientY - drag.y;
    if (!dragged) {
      if (Math.hypot(dx, dy) < 4) {
        return; // a click's shake
      }
      dragged = true;
      drop();
      svg.setPointerCapture(ev.pointerId);
      net.classList.add("dragging");
    }
    drag.x = ev.clientX;
    drag.y = ev.clientY;
    view.cx -= dx / view.k;
    view.cy -= dy / view.k;
    settle();
    soon();
  });
  const release = () => {
    drag = null;
    net.classList.remove("dragging");
  };
  // On the window: until a drag has the pointer, its button can go up outside the drawing.
  window.addEventListener("pointerup", release);
  window.addEventListener("pointercancel", release);

  // A click on a gateway in the world goes to it; a double-click zooms in where it lands. The second
  // click of one that went to a gateway zooms no further, and opens no box that came under it.
  let wentAt = -1000;

  // A box is a link. The browser would drag it off as one, and a drag of the map that starts on it
  // must open nothing. A press leaves the focus on the map, which has the keys.
  svg.addEventListener("dragstart", (ev) => ev.preventDefault());
  svg.addEventListener("mousedown", (ev) => {
    if (ev.button === 0 && ev.target instanceof Element && ev.target.closest(".node")) {
      ev.preventDefault();
      net.focus({ preventScroll: true });
    }
  });
  svg.addEventListener("click", (ev) => {
    if ((dragged && ev.detail > 0) || ev.timeStamp - wentAt < 500) { // a click with no press before it has detail 0
      ev.preventDefault();
    }
  }, true);

  svg.addEventListener("click", (ev) => {
    const gw = view.k < NEAR && !dragged ? markAt(ev.target) : null;
    if (gw) {
      wentAt = ev.timeStamp;
      goTo(gw);
    }
  });
  svg.addEventListener("dblclick", (ev) => {
    if (ev.timeStamp - wentAt < 500 || !world.W) {
      return;
    }
    const to = about(...pointIn(ev.clientX, ev.clientY), stepFrom(view.k, true));
    move(() => to);
  });

  // Two fingers move and zoom the map; one is the page's.
  let pinch = null;
  const fingers = (ev) => {
    const [a, b] = ev.touches;
    const [x, y] = pointIn((a.clientX + b.clientX) / 2, (a.clientY + b.clientY) / 2);
    return { x: x, y: y, apart: Math.max(1, Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY)) };
  };
  // A scroll already under way cannot be taken back from the page.
  const own = (ev) => ev.cancelable && ev.preventDefault();
  net.addEventListener("touchstart", (ev) => {
    pinch = ev.touches.length === 2 && world.W ? fingers(ev) : null;
    if (pinch) {
      own(ev);
      drop();
    }
  }, { passive: false });
  net.addEventListener("touchmove", (ev) => {
    if (!pinch || ev.touches.length !== 2) {
      return;
    }
    own(ev);
    const now = fingers(ev);
    Object.assign(view, about(pinch.x, pinch.y, view.k * now.apart / pinch.apart));
    view.cx -= (now.x - pinch.x) / view.k;
    view.cy -= (now.y - pinch.y) / view.k;
    pinch = now;
    settle();
    soon();
  }, { passive: false });
  for (const over of ["touchend", "touchcancel"]) {
    net.addEventListener(over, () => {
      pinch = null;
    });
  }

  // Keys, while the map itself has the focus. The browser keeps its own, with Ctrl, Command or Alt.
  const KEYS = new Map([
    ["ArrowLeft", () => pan(-1, 0)],
    ["ArrowRight", () => pan(1, 0)],
    ["ArrowUp", () => pan(0, -1)],
    ["ArrowDown", () => pan(0, 1)],
    ["+", () => zoom(true)],
    ["=", () => zoom(true)],
    ["-", () => zoom(false)],
    ["0", () => goTo(self)],
  ]);
  net.addEventListener("keydown", (ev) => {
    if (ev.target === net && KEYS.has(ev.key) && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
      ev.preventDefault();
      KEYS.get(ev.key)();
    }
  });

  function pan(dx, dy) {
    const from = flight ? flight.to() : view;
    const by = Math.min(world.W, world.H) / 4 / from.k;
    const to = { k: from.k, cx: from.cx + dx * by, cy: from.cy + dy * by };
    move(() => to);
    if (!flight) {
      settle();
    }
  }

  return map;
}

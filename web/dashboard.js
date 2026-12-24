// Community Compute Dashboard. Every figure on it comes from the gateway's API: /api/stats,
// /api/boxes (the cards and the badges each box holds), /api/activity, /api/ledger and
// /api/leaderboard (Top boxes, the first rows of the leaderboard's Top Contributors). Every
// value goes into the page as text (textContent); a key handed over in the address lives in this
// script's memory, and the browser's history keeps the address it came in (ledger ruling 7e).
"use strict";

(function () {
  // takeKey takes a key handed over as #k=<key> into memory and removes it from the address bar,
  // so it stays off the screen and out of a link copied from the bar. The browser recorded the
  // keyed address in its history as the page opened, and keeps it there: on a shared computer a
  // private window or a fresh profile keeps the key from the next person. "" when the fragment
  // holds none.
  function takeKey() {
    const m = /^#k=([^&]*)$/.exec(location.hash);
    if (!m) {
      return "";
    }
    let key = "";
    try {
      key = decodeURIComponent(m[1]);
    } catch (e) {
      key = "";
    }
    history.replaceState(null, "", location.pathname + location.search);
    return /^ctk_[a-z2-7]{8,64}$/.test(key) ? key : "";
  }
  // This script runs in the head, before the body exists, so the key leaves the address before
  // the page is drawn.
  const handed = takeKey();
  document.addEventListener("DOMContentLoaded", () => main(handed, takeKey));
})();

function main(handed, takeKey) {
  let consumerKey = handed;
  const { $, num, BOX_RE, show, setText, say, clock, secs, plural, errorOf, call, poller, copyText, keyOnClick } = CT;
  const EVERY = 2000; // stats, boxes and activity
  const LEDGER_EVERY = 5000;
  const TOP_EVERY = 5000; // Top boxes, as often as the leaderboard page reads /api/leaderboard
  const TOP_ROWS = 5;
  const SITE_EVERY = 10000; // the gateway's name, which an admin can change while the page is open
  const CONSOLE_MAX = 200;
  const RECENT_MAX = 6;
  const NET_MAX = 16;
  const PAGE = 50; // activity events per request
  const SAFE_ADDR = /^https?:\/\/[a-z0-9.-]+(:[0-9]{1,5})?$/;
  const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const SVG_NS = $("net-svg").namespaceURI;

  const finite = (v) => typeof v === "number" && Number.isFinite(v);
  // A figure the API did not give shows as a dash, never as 0 or a guess.
  const DASH = "–";
  const n = (v) => (finite(v) ? num(v) : DASH);

  // place returns a <bdi> holding a declared location, so right-to-left letters in it cannot
  // reorder the rest of the line.
  function place(text) {
    const b = document.createElement("bdi");
    b.textContent = text;
    return b;
  }

  // isolated wraps a declared location in first-strong isolate characters, for SVG text, which
  // has no <bdi>.
  function isolated(text) {
    return "\u2068" + text + "\u2069";
  }

  function span(cls, text) {
    const s = document.createElement("span");
    if (cls) {
      s.className = cls;
    }
    s.textContent = text;
    return s;
  }

  // ---- Health of the live figures ----

  // The status line says "Live" only once stats, boxes and activity have each answered since the
  // page opened (or the tab showed again), and while each answered within the last STALE_AFTER ms.
  // STALE_AFTER is longer than a poll's pause plus call()'s read timeout, so a slow answer that
  // arrives in time never flips the line; a read that hangs ends at the timeout and flips it then,
  // and the watchdog below flips it even when nothing returns.
  const STALE_AFTER = 8000; // 2 s between polls + 5 s read timeout + 1 s
  const LIVE_POLLS = ["stats", "boxes", "activity"];
  const failing = new Set();
  const lastOK = {}; // poll name -> time of its last success since the clock started; absent before
  let since = 0; // when the clock started: page open, or the tab shown again
  function startClock() {
    since = performance.now();
    for (const name of LIVE_POLLS) {
      delete lastOK[name];
    }
    failing.clear();
  }
  startClock();
  function health(name, ok) {
    if (ok) {
      failing.delete(name);
      lastOK[name] = performance.now();
    } else {
      failing.add(name);
    }
    showHealth();
  }
  function showHealth() {
    const now = performance.now();
    const answered = LIVE_POLLS.every((name) => name in lastOK);
    const stale = failing.size > 0 ||
      LIVE_POLLS.some((name) => now - (name in lastOK ? lastOK[name] : since) > STALE_AFTER);
    const el = $("dash-status");
    setText(el, stale ? "Cannot reach the server. The figures may be out of date."
      : answered ? "Live: the figures refresh every 2 seconds." : "Waiting for the first figures.");
    el.classList.toggle("error", stale);
  }
  showHealth();
  window.setInterval(() => {
    if (!document.hidden) {
      showHealth();
    }
  }, 1000);
  // Polls sleep while the tab is hidden; when it shows again, Live waits for fresh answers.
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      startClock();
      showHealth();
    }
  });

  // fit keeps the first items of a list that its window shows on the projector, where the window
  // has a fixed height; note(k), when given, says what the k items left out are. Elsewhere the
  // window grows with its list and nothing is left out.
  function fit(list, note) {
    const body = list.parentElement;
    const over = () => body.scrollHeight > body.clientHeight + 1;
    let hidden = 0;
    while (list.childElementCount > 1 && over()) {
      list.lastElementChild.remove();
      hidden++;
    }
    if (hidden && note) {
      const more = document.createElement("li");
      more.className = "more";
      more.textContent = note(hidden);
      list.append(more);
      while (list.childElementCount > 2 && over()) {
        more.previousElementSibling.remove();
        hidden++;
        more.textContent = note(hidden);
      }
    }
  }

  // ---- Community Stats and Network Throughput ----

  function stat(name, text) {
    for (const el of document.querySelectorAll('[data-stat="' + name + '"]')) {
      setText(el, text);
    }
  }

  let lastThroughput = [];

  async function pollStats() {
    const r = await call("GET", "/api/stats");
    health("stats", r.ok && !!r.data);
    if (!r.ok || !r.data) {
      return;
    }
    const s = r.data;
    stat("boxes_online", n(s.boxes_online));
    stat("boxes_total_text", finite(s.boxes_total) ? "of " + num(s.boxes_total) + " enrolled" : "");
    stat("browser_tabs_text", finite(s.browser_tabs_online) && finite(s.browser_tabs_all)
      ? "+ " + num(s.browser_tabs_online) + "/" + num(s.browser_tabs_all) + (s.browser_tabs_all === 1 ? " tab" : " tabs")
      : "");
    const bnSummary = $("dash-bn-summary");
    if (bnSummary && finite(s.browser_tabs_online) && finite(s.browser_tabs_all)) {
      bnSummary.textContent = "Online now: " + num(s.browser_tabs_online) + " · Tabs added all time: " + num(s.browser_tabs_all);
    }
    stat("memory_gb_shared", finite(s.memory_gb_shared) ? num(s.memory_gb_shared) + " GB" : DASH);
    stat("memory_gb_total_text", finite(s.memory_gb_total) ? "of " + num(s.memory_gb_total) + " GB total" : "");
    stat("gpus_shared", n(s.gpus_shared));
    stat("gpus_total_text", finite(s.gpus_total) ? "of " + num(s.gpus_total) + " total" : "");
    const gpuParts = [];
    if (finite(s.gpu_vram_gb_shared) && s.gpu_vram_gb_shared > 0) {
      gpuParts.push(num(s.gpu_vram_gb_shared) + " GB VRAM");
    }
    if (finite(s.gpu_cores_shared) && s.gpu_cores_shared > 0) {
      gpuParts.push(num(s.gpu_cores_shared) + " Apple cores");
    }
    stat("gpu_detail_text", gpuParts.length ? "· " + gpuParts.join(" · ") : "");
    stat("keys_today", n(s.keys_today));
    stat("keys_all_text", finite(s.keys_all) ? "of " + num(s.keys_all) + " total" : "");
    stat("calls_today", n(s.calls_today));
    stat("calls_all_text", finite(s.calls_all) ? "of " + num(s.calls_all) + " total" : "");
    stat("tokens_today", n(s.tokens_today));
    stat("tokens_all", n(s.tokens_all));
    stat("equivalent_tokens_all", n(s.equivalent_tokens_all));
    stat("images_created_all", n(s.images_created_all));
    stat("images_created_unit", s.images_created_all === 1 ? "image" : "images");
    stat("videos_created_all", n(s.videos_created_all));
    stat("videos_created_unit", s.videos_created_all === 1 ? "video" : "videos");
    stat("seconds_transcribed_all", n(s.seconds_transcribed_all));
    lastThroughput = Array.isArray(s.throughput) ? s.throughput : [];
    renderThroughput();
  }

  function svgEl(tag, attrs, cls) {
    const el = document.createElementNS(SVG_NS, tag);
    for (const k of Object.keys(attrs || {})) {
      el.setAttribute(k, String(attrs[k]));
    }
    if (cls) {
      el.setAttribute("class", cls);
    }
    return el;
  }

  // renderThroughput draws one bar per minute, oldest first; the last is the current minute,
  // still filling. Heights are relative to the hour's peak.
  function renderThroughput() {
    const list = lastThroughput;
    const svg = $("thr-svg");
    const w = svg.clientWidth;
    const h = svg.clientHeight;
    if (!w || !h) {
      return;
    }
    svg.setAttribute("viewBox", "0 0 " + w + " " + h);
    const values = list.map((x) => (x && finite(x.completion_tokens) ? x.completion_tokens : null));
    const peak = values.reduce((a, v) => (v !== null && v > a ? v : a), 0);
    const slot = list.length ? w / list.length : w;
    const gap = slot > 5 ? 2 : 0;
    const parts = [svgEl("line", { x1: 0, y1: h - 1, x2: w, y2: h - 1 }, "baseline")];
    values.forEach((v, i) => {
      const height = v && peak ? Math.max(3, Math.round(((h - 6) * v) / peak)) : 0;
      const bar = svgEl("rect", { x: (i * slot).toFixed(1), y: h - 2 - height, width: Math.max(1, slot - gap).toFixed(1), height: height },
        i === values.length - 1 ? "bar now" : "bar");
      bar.setAttribute("data-tokens", v === null ? "" : String(v));
      bar.setAttribute("data-minute", list[i] && typeof list[i].minute === "string" ? list[i].minute : "");
      parts.push(bar);
    });
    svg.replaceChildren(...parts);
    const last = values.length ? values[values.length - 1] : null;
    setText($("thr-now"), n(last));
    setText($("thr-peak"), values.some((v) => v !== null) ? num(peak) : DASH);
    setText($("thr-summary"), values.length
      ? "Bars for " + values.length + " minutes. This minute: " + n(last) + " completion tokens. Peak: " + num(peak) + "."
      : "");
  }

  // ---- Boxes: network, load, top boxes and cards ----

  let cards = [];
  let firstCards = true;
  const cardEls = new Map(); // box name -> {el, f, card, ctl, models, badges}

  async function pollBoxes() {
    const r = await call("GET", "/api/boxes");
    const err = $("cards-error");
    health("boxes", r.ok && Array.isArray(r.data));
    if (!r.ok || !Array.isArray(r.data)) {
      say(err, r.status === 0 ? "Cannot reach the server. These cards may be out of date." : r.message || "The cards did not load.", true);
      return;
    }
    setText(err, "");
    cards = r.data.filter((c) => c && typeof c.name === "string" && BOX_RE.test(c.name) && !c.test);
    // A console line for a box that came online before its card arrived names the hardware now.
    for (const hw of document.querySelectorAll("#console-lines .hw[data-pending]")) {
      const text = hardware(hw.dataset.pending);
      if (text) {
        hw.textContent = text;
        delete hw.dataset.pending;
      }
    }
    renderNetwork();
    renderLoad();
    renderCards(cards);
    if (firstCards) {
      firstCards = false;
      scrollToCard();
    }
  }

  // The network: the gateway in the middle, each box a pixel computer around it. The drawing is
  // laid out again only when the boxes, their locations or the window's size change, so a
  // pulse is never restarted by a refresh.
  const PC = [
    "OOOOOOOOOOOOOO",
    "OGGGGGGGGGGGGO",
    "OGOOOOOOOOOOGO",
    "OGOSSSSSSSSOGO",
    "OGOSSSSSSSSOGO",
    "OGOSSSSSSSSOGO",
    "OGOSSSSSSSSOGO",
    "OGOOOOOOOOOOGO",
    "OGGGGGGGGGGGGO",
    "OOOOOOOOOOOOOO",
    "     OGGGO    ",
    "   OOOOOOOOO  ",
    "   OGGGGGGGO  ",
    "   OOOOOOOOO  ",
  ];
  const PC_CELLS = 14;
  const NET_PAD = 4; // computers and labels keep this far inside the drawing
  const NET_GAP = 6; // and this far from the gateway and from each other (two computers: 4)

  const net = { nodes: new Map(), key: "", links: null, boxes: null, gateway: null, more: null };
  const GATEWAY_NAME = "Community Gateway"; // until /api/site gives the setting
  const GATEWAY_LINE = 24; // characters a line of the gateway's label holds before it wraps at a space
  let gatewayName = GATEWAY_NAME;

  // gatewayLines breaks a name into lines of at most GATEWAY_LINE characters at spaces; a word
  // longer than a line stays whole (layoutNetwork squeezes it to the drawing).
  function gatewayLines(name) {
    const lines = [];
    for (const word of name.split(" ").filter((w) => w)) {
      const last = lines.length - 1;
      if (last >= 0 && lines[last].length + 1 + word.length <= GATEWAY_LINE) {
        lines[last] += " " + word;
      } else {
        lines.push(word);
      }
    }
    return lines;
  }

  // showGatewayName puts the name under the gateway's picture, one tspan to a line, through
  // textContent. The lines are re-placed by the next layout.
  function showGatewayName() {
    const label = net.gateway.label;
    const lines = gatewayLines(gatewayName);
    label.replaceChildren(...lines.map((line, i) => {
      const t = svgEl("tspan", { dy: i ? "1.2em" : "0" }, "");
      t.textContent = line;
      return t;
    }));
  }

  // pollGatewayName reads the gateway's name from /api/site. A failed read leaves the name as it was.
  async function pollGatewayName() {
    const r = await call("GET", "/api/site");
    const n = r.ok && r.data && typeof r.data.gateway_name === "string" ? r.data.gateway_name : "";
    const name = n !== "" && n.length <= 40 ? n : GATEWAY_NAME;
    if (r.ok && name !== gatewayName) {
      gatewayName = name;
      if (net.gateway) {
        showGatewayName();
        renderNetwork();
      }
    }
  }

  function pixelComputer() {
    const g = svgEl("g", {}, "pc");
    PC.forEach((row, y) => {
      let x = 0;
      while (x < row.length) {
        const ch = row[x];
        let end = x + 1;
        while (end < row.length && row[end] === ch) {
          end++;
        }
        if (ch !== " ") {
          g.append(svgEl("rect", { x: x, y: y, width: end - x, height: 1 }, ch === "O" ? "px-o" : ch === "G" ? "px-g" : "screen"));
        }
        x = end;
      }
    });
    return g;
  }

  function netFrame() {
    if (net.links) {
      return;
    }
    const svg = $("net-svg");
    svg.setAttribute("shape-rendering", "crispEdges");
    net.links = svgEl("g", {}, "links");
    net.boxes = svgEl("g", {}, "nodes");
    const gw = svgEl("g", {}, "gateway");
    const img = svgEl("image", { href: "/img/logo.png", width: 88, height: 88, x: 0, y: 0 });
    const label = svgEl("text", { "text-anchor": "middle" }, "net-label");
    gw.append(img, label);
    net.gateway = { g: gw, img: img, label: label };
    showGatewayName();
    net.more = svgEl("text", { x: 12, y: 0 }, "net-label place");
    svg.replaceChildren(net.links, gw, net.boxes, net.more);
  }

  function makeNode(name) {
    const link = svgEl("line", {}, "link");
    const g = svgEl("g", { "data-box": name }, "node");
    const tip = svgEl("title", {}, ""); // the label in full, on hover
    const icon = pixelComputer();
    const label = svgEl("text", { "text-anchor": "middle" }, "net-label");
    const nameT = svgEl("tspan", {}, "");
    nameT.textContent = name;
    const placeT = svgEl("tspan", {}, "net-label place");
    label.append(nameT, placeT);
    g.append(tip, icon, label);
    net.links.append(link);
    net.boxes.append(g);
    return { g: g, link: link, icon: icon, label: label, nameT: nameT, placeT: placeT, tip: tip, flashTimer: 0 };
  }

  function renderNetwork() {
    netFrame();
    const svg = $("net-svg");
    const W = svg.clientWidth;
    const H = svg.clientHeight;
    // Combine dedicated boxes and online vouched browser tabs, keeping each kind clearly labeled.
    const tabEntries = browserNodes.map((bn) => ({
      name: bn.id,
      location: "WASM tab",
      status: "online",
      in_flight: bn.busy ? 1 : 0,
      isBrowserNode: true,
      displayName: bn.display_name || bn.id,
      model: bn.model || "wasm",
    }));
    const combined = cards.concat(tabEntries);
    const shown = combined.slice(0, NET_MAX).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
    const key = [W, H, gatewayName].concat(shown.map((c) => c.name + "\u0000" + (c.location || "") + "\u0000" + (c.isBrowserNode ? "w" : "d"))).join("\u0001"); // bidi: a layout key, never shown
    if (key !== net.key && W && H) {
      net.key = key;
      layoutNetwork(shown, W, H);
    }
    for (const c of shown) {
      const node = net.nodes.get(c.name);
      if (!node) {
        continue;
      }
      const online = c.status === "online";
      const serving = online && finite(c.in_flight) && c.in_flight > 0;
      const kind = c.isBrowserNode ? "wasm-tab" : "dedicated";
      for (const el of [node.g, node.link]) {
        el.setAttribute("data-status", online ? "online" : "offline");
        el.setAttribute("data-kind", kind);
        el.classList.toggle("serving", serving);
      }
    }
    const online = cards.filter((c) => c.status === "online");
    show("net-empty", online.length === 0 && browserNodes.length === 0);
    const sentence = (list) => list.map((c) => c.name + (c.location ? " (" + isolated(c.location) + ")" : "")).join(", ");
    const offline = cards.filter((c) => c.status !== "online");
    setText($("net-summary"),
      plural(online.length, "box", "boxes") + " online" +
      (browserNodes.length ? " and " + plural(browserNodes.length, "vouched browser tab", "vouched browser tabs") + " online." : ".") +
      (online.length ? " Online: " + sentence(online) + "." : "") +
      (offline.length ? " Offline: " + sentence(offline) + "." : ""));
  }

  // layoutNetwork places the computers and their labels by trying layouts and checking each. A
  // layout is a ring round the gateway, or arcs or columns on its two sides, at several widths and
  // heights; with large computers, then smaller ones; with the gateway at its full size, then
  // smaller. No computer may touch the gateway, its label or another computer, or leave the
  // drawing. Each label then takes the fullest text that fits in one of its places (beside its
  // computer, over it, under it) without touching any of those or another label: the place on a
  // second line, then on the same line, then the box name alone (its place goes to the line under
  // the drawing), then the name shortened. Each thing given up has a cost: the first layout that
  // gives up nothing wins, else the cheapest.
  function layoutNetwork(shown, W, H) {
    svgSize($("net-svg"), W, H);
    const small = W < 600;
    const cx = W / 2;
    const cy = H / 2 - (small ? 8 : 14);
    const gw = net.gateway;
    // A line wider than the drawing is squeezed to fit it, as the longest name a setting takes can
    // be (the page's CSP leaves no inline style, so the width goes in textLength).
    for (const t of gw.label.children) {
      t.removeAttribute("textLength");
      t.removeAttribute("lengthAdjust");
      const room = small ? W - 2 * NET_PAD : Math.floor(W * 0.4); // beside the label, the computers need room
      if (t.getComputedTextLength() > room) {
        t.setAttribute("textLength", String(room));
        t.setAttribute("lengthAdjust", "spacingAndGlyphs");
      }
    }
    const gateway = (gs) => {
      gw.img.setAttribute("x", String(cx - gs / 2));
      gw.img.setAttribute("y", String(cy - gs / 2));
      gw.img.setAttribute("width", String(gs));
      gw.img.setAttribute("height", String(gs));
      gw.label.setAttribute("x", String(cx));
      gw.label.setAttribute("y", String(cy + gs / 2 + 20));
      for (const t of gw.label.children) {
        t.setAttribute("x", String(cx));
      }
    };

    const names = new Set(shown.map((c) => c.name));
    for (const [name, node] of net.nodes) {
      if (!names.has(name)) {
        node.g.remove();
        node.link.remove();
        net.nodes.delete(name);
      }
    }
    const hidden = cards.length - shown.length;
    net.more.textContent = hidden > 0 ? "and " + plural(hidden, "more box", "more boxes") + " on the cards below" : "";
    net.more.setAttribute("y", String(H - 10));
    const nodes = shown.map((c) => {
      let node = net.nodes.get(c.name);
      if (!node) {
        node = makeNode(c.name);
        net.nodes.set(c.name, node);
      }
      node.name = c.name;
      node.loc = typeof c.location === "string" ? c.location : ""; // bidi: shown through isolated() and place()
      node.tip.textContent = c.isBrowserNode
        ? isolated(c.displayName || c.name) + " (Vouched browser tab · " + (c.model || "wasm") + ")"
        : c.name + (node.loc ? " · " + isolated(node.loc) : "");
      node.forms = labelForms(node);
      return node;
    });
    const inside = (b) => b.x1 >= NET_PAD && b.y1 >= NET_PAD && b.x2 <= W - NET_PAD && b.y2 <= H - NET_PAD;
    const widest = (kind) => nodes.reduce((w, node) => Math.max(w, ...node.forms.filter((f) => f.kind === kind).map((f) => f.w)), 0);
    const labelWidths = [widest("two"), widest("one"), widest("name")];
    let best = null;
    let fallback = null;
    // The gateway at its full size, then smaller where the labels need the room.
    (small ? [64, 48] : [92, 64]).forEach((gs, k) => {
      gateway(gs);
      // What no computer or label may touch: the gateway, its label, the note on boxes not drawn.
      const fixed = [bbox(gw.img), bbox(gw.label)];
      if (net.more.textContent) {
        fixed.push(bbox(net.more));
      }
      const room = { gateway: Math.max(gs, fixed[1].x2 - fixed[1].x1) / 2, labels: labelWidths };
      for (const plan of netPlans(nodes.length, W, H, small, room)) {
        if (best && best.score === 0) {
          return;
        }
        plan.gs = gs;
        plan.fixed = fixed;
        plan.cost += 3 * k;
        const half = plan.s / 2;
        plan.icons = plan.at.map(([x, y]) => ({ x1: x - half, y1: y - half, x2: x + half, y2: y + half }));
        const bad = plan.icons.filter((b, i) => !inside(b) || fixed.some((f) => hits(b, f)) || plan.icons.some((o, j) => j !== i && hits(b, o, 4))).length;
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
    const moved = [];
    nodes.forEach((node, i) => {
      const [x, y] = best.plan.at[i];
      const half = best.plan.s / 2;
      node.icon.setAttribute("transform", "translate(" + (x - half).toFixed(1) + " " + (y - half).toFixed(1) + ") scale(" + best.plan.px + ")");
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
    placesLine(moved);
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
    const sizes = small ? [3, 2] : [4, 3, 2];
    for (let size = 0; size < sizes.length; size++) {
      const px = sizes[size];
      const s = PC_CELLS * px;
      const rxMax = Math.max(0, W / 2 - NET_PAD - s / 2);
      const rxMin = Math.min(rxMax, room.gateway + s / 2 + NET_GAP);
      const ryMax = Math.max(0, H / 2 - NET_PAD - s / 2);
      const widths = [];
      for (const w of room.labels.map((lw) => W / 2 - NET_PAD - s / 2 - 10 - lw - 1)
        .concat([0, 1, 2, 3, 4, 5].map((k) => rxMax - ((rxMax - rxMin) * k) / 5))) {
        if (w >= rxMin && w <= rxMax && !widths.some((o) => Math.abs(o - w) < 2)) {
          widths.push(w);
        }
      }
      for (const shape of shapes) {
        for (const fy of [1, 0.7, 0.45]) {
          for (const rx of widths) {
            yield { px: px, s: s, cost: [0, 4, 10][size], at: shape.map(([ux, uy]) => [W / 2 + rx * ux, H / 2 + ryMax * fy * uy]) };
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
    for (const k of [24, 16, 10]) {
      if (name.length > k + 1) {
        forms.push({ kind: "cut", name: name.slice(0, k) + "…", place: "", lines: 1, cost: 20 + name.length - k, moved: !!loc });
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
    if (f.lines === 2) {
      node.placeT.setAttribute("x", String(lx));
      node.placeT.setAttribute("dy", "1.2em");
    } else {
      node.placeT.removeAttribute("x");
      node.placeT.removeAttribute("dy");
    }
  }

  // placeLabels gives each node's label, widest first, its cheapest form and place that touches
  // nothing. A label over a link is hard to read, so it costs more than moving a place under the
  // drawing, and less than shortening a name; one nearer another computer than its own costs a
  // little. It returns the picks and their cost, or null once the cost passes limit.
  function placeLabels(nodes, plan, fixed, inside, W, H, small, cx, cy, limit) {
    const taken = fixed.concat(plan.icons);
    const order = nodes.map((_, i) => i).sort((a, b) => nodes[b].forms[0].w - nodes[a].forms[0].w || a - b);
    const picks = [];
    let cost = 0;
    for (const i of order) {
      const [x, y] = plan.at[i];
      let pick = null;
      for (const form of nodes[i].forms) {
        if (pick && form.cost >= pick.cost) {
          break;
        }
        for (const spot of spots(x, y, plan.s, form, W, H, small)) {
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
      if (cost > limit) {
        return null;
      }
    }
    return { picks: picks, cost: cost };
  }

  // spots lists the places a label of form f can take round a computer at (x, y), s wide, each
  // with its baseline, its box and its cost. On a wide drawing beside the computer comes first, on
  // the far side from the gateway, centred, then level with its top or bottom; then over or under
  // it, centred and moved sideways as far as the drawing needs, or level with its edge; then
  // beside it on the gateway's side. On a narrow drawing over and under come first.
  function spots(x, y, s, f, W, H, small) {
    const half = s / 2;
    const h = f.bottom - f.top;
    const out = [];
    const add = (anchor, lx, top, cost) => {
      const x1 = anchor === "start" ? lx : anchor === "end" ? lx - f.w : lx - f.w / 2;
      out.push({ anchor: anchor, lx: lx, ly: top - f.top, cost: cost, box: { x1: x1, y1: top, x2: x1 + f.w, y2: top + h } });
    };
    const beside = (dir, cost) => {
      const anchor = dir > 0 ? "start" : "end";
      const lx = x + dir * (half + 10);
      add(anchor, lx, y - h / 2, cost);
      add(anchor, lx, y - half, cost + 0.25);
      add(anchor, lx, y + half - h, cost + 0.25);
    };
    const over = (dir, cost) => {
      const top = dir < 0 ? y - half - NET_GAP - 2 - h : y + half + NET_GAP + 2;
      add("middle", Math.min(Math.max(x, NET_PAD + f.w / 2), W - NET_PAD - f.w / 2), top, cost);
      // Level with the computer's edge, reaching towards the gateway.
      add(x < W / 2 ? "start" : "end", x < W / 2 ? x - half : x + half, top, cost + 0.1);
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

  // placesLine lists under the drawing the declared places left off their labels, in the
  // drawing's order. On the projector it keeps to one line, so the drawing keeps its height: it
  // takes each place that still fits and counts the rest, each of which is on its box's card below.
  function placesLine(moved) {
    const line = $("net-places");
    if (!moved.length) {
      setText(line, "Places are as each producer declared them.");
      return;
    }
    const write = (list) => {
      if (!list.length) {
        line.replaceChildren("Declared places are on the cards.");
        return;
      }
      const parts = ["Declared places: "];
      list.forEach((node, i) => {
        parts.push((i ? ", " : "") + node.name + " · ", place(node.loc));
      });
      parts.push(list.length < moved.length ? "; " + num(moved.length - list.length) + " more on the cards." : ".");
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

  function svgSize(svg, W, H) {
    svg.setAttribute("viewBox", "0 0 " + W + " " + H);
  }

  // flash marks a box that finished a call, for a moment.
  function flash(box) {
    const node = net.nodes.get(box);
    if (!node) {
      return;
    }
    node.g.classList.add("flash");
    window.clearTimeout(node.flashTimer);
    node.flashTimer = window.setTimeout(() => node.g.classList.remove("flash"), 1600);
  }

  function renderLoad() {
    const online = cards.filter((c) => c.status === "online");
    show("load-empty", online.length === 0);
    const items = online.map((c) => {
      const li = document.createElement("li");
      li.dataset.box = c.name;
      const row = document.createElement("div");
      row.className = "load-row";
      if (finite(c.slots) && c.slots > 0 && c.slots <= 16) {
        const meter = document.createElement("span");
        meter.className = "slots";
        meter.setAttribute("aria-hidden", "true");
        for (let i = 0; i < c.slots; i++) {
          meter.append(span(finite(c.in_flight) && i < c.in_flight ? "slot used" : "slot", ""));
        }
        row.append(meter);
      }
      const text = finite(c.slots)
        ? n(c.in_flight) + " of " + num(c.slots) + " slots in use, " + n(c.queue) + " waiting"
        : n(c.in_flight) + " running, " + n(c.queue) + " waiting";
      row.append(span("load-text", text));
      li.append(span("label", c.name), row);
      return li;
    });
    $("loads").replaceChildren(...items);
    fit($("loads"), (k) => "and " + plural(k, "more box", "more boxes") + " online");
  }

  // pollTop shows the first rows of the leaderboard's Top Contributors, in its order and with its
  // figures: the calls a box answered for consumers, then the tokens they served. Calls a producer
  // makes to their own box count on neither board. A failed read leaves the list as it was.
  let topRows = []; // the rows the last good read gave; a resize draws them again
  async function pollTop() {
    const r = await call("GET", "/api/leaderboard");
    if (!r.ok || !r.data || !Array.isArray(r.data.contributors)) {
      return;
    }
    const whole = (v) => Number.isInteger(v) && v >= 0;
    topRows = r.data.contributors
      .filter((c) => c && typeof c.box === "string" && BOX_RE.test(c.box) && whole(c.calls) && whole(c.tokens))
      .slice(0, TOP_ROWS);
    renderTop();
  }

  function renderTop() {
    show("top-empty", topRows.length === 0);
    $("tops").replaceChildren(...topRows.map((c, i) => {
      const li = document.createElement("li");
      li.dataset.box = c.box;
      const body = document.createElement("div");
      body.append(span("label", c.box), document.createElement("br"),
        span("", plural(c.calls, "call", "calls") + ", " + plural(c.tokens, "token", "tokens")));
      li.append(span("rank", String(i + 1)), body);
      return li;
    }));
    fit($("tops"));
  }

  // ---- Recent Activity and Live Console ----

  let after = null; // the activity cursor: the last event id seen
  const recent = []; // newest last

  async function pollActivity() {
    for (let round = 0; round < 10; round++) {
      const first = after === null;
      const r = await call("GET", first ? "/api/activity?limit=" + PAGE : "/api/activity?after=" + after + "&limit=" + PAGE);
      const ok = r.ok && r.data && Array.isArray(r.data.events);
      health("activity", ok);
      if (!ok) {
        return;
      }
      const events = r.data.events.filter((e) => e && Number.isInteger(e.id)).sort((a, b) => a.id - b.id);
      // A box that came online since the last card refresh: ask for its card, which holds the
      // hardware its line names, without waiting for it (see pollBoxes).
      if (events.some((e) => e.kind === "box_online" && !hardware(e.box))) {
        boxesPoller.now();
      }
      const lines = events.map((e) => consoleLine(e)).filter(Boolean);
      appendConsole(lines, first);
      for (const e of events) {
        if (!first && e.kind === "call" && served(e) && typeof e.box === "string") {
          flash(e.box);
        }
        // Only events Recent Activity has a line for join it, so others cannot push those out.
        if (recentText(e)) {
          recent.push(e);
        }
      }
      recent.splice(0, Math.max(0, recent.length - RECENT_MAX));
      if (Number.isInteger(r.data.next_after) && r.data.next_after >= 0) {
        after = r.data.next_after;
      }
      if (first || events.length < PAGE) {
        break;
      }
    }
    renderRecent();
  }

  // who is the box name, and " · <location>" when one was declared.
  function who(e) {
    const parts = [document.createTextNode(typeof e.box === "string" ? e.box : "")];
    const loc = typeof e.location === "string" ? e.location : ""; // bidi: shown below through place()
    if (loc) {
      parts.push(document.createTextNode(" · "), place(loc));
    }
    return parts;
  }

  function hardware(box) {
    const c = cards.find((x) => x.name === box);
    const h = c && c.hardware;
    if (!h) {
      return "";
    }
    const parts = [];
    if (h.chip) {
      parts.push(h.chip);
    }
    if (finite(h.memory_gb) && h.memory_gb > 0) {
      parts.push(num(h.memory_gb) + " GB");
    }
    return parts.length ? " (" + parts.join(", ") + ")" : "";
  }

  function served(e) {
    return e.status >= 200 && e.status < 300;
  }

  function tokens(e) {
    return finite(e.prompt_tokens) && finite(e.completion_tokens) ? e.prompt_tokens + e.completion_tokens : null;
  }

  // consoleLine writes one event as a terminal line, for example
  // "[11:42:17] call finished sevslaptop qwen4:35b-a3b 253 tokens 44.4 tok/s".
  function consoleLine(e) {
    const p = document.createElement("p");
    p.className = "line";
    p.dataset.kind = e.kind;
    p.dataset.id = String(e.id);
    const when = new Date(e.ts);
    p.append(span("t", "[" + (isNaN(when) ? "" : clock(when)) + "]"), " ");
    const model = typeof e.model === "string" ? e.model : "";
    switch (e.kind) {
      case "box_online": {
        // The hardware comes from the box's card; until the card arrives the line waits for it.
        const hw = span("hw", hardware(e.box));
        if (!hw.textContent && typeof e.box === "string") {
          hw.dataset.pending = e.box;
        }
        p.append(...who(e), " connected", hw);
        break;
      }
      case "box_offline":
        p.append(...who(e), " offline");
        break;
      case "call":
        if (served(e)) {
          const t = tokens(e);
          p.append(["call finished", e.box, model, t === null ? "tokens not reported" : plural(t, "token", "tokens"),
            finite(e.tokens_per_second) ? num(e.tokens_per_second) + " tok/s" : ""].filter(Boolean).join(" "));
        } else {
          p.append(span("bad", ["call ended", e.box, model, "status " + e.status].filter(Boolean).join(" ")));
        }
        break;
      default:
        return null;
    }
    return p;
  }

  function appendConsole(lines, jump) {
    const box = $("live-console");
    const list = $("console-lines");
    const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 48;
    list.append(...lines);
    while (list.childElementCount > CONSOLE_MAX) {
      list.firstElementChild.remove();
    }
    show("console-empty", list.childElementCount === 0);
    if (lines.length && (jump || atEnd)) {
      box.scrollTo({ top: box.scrollHeight, behavior: jump || reduceMotion.matches ? "auto" : "smooth" });
    }
  }

  // recentText is an event's line in Recent Activity, or null when it has none.
  function recentText(e) {
    if (typeof e.box !== "string") {
      return null;
    }
    switch (e.kind) {
      case "box_online":
        return [...who(e), " came online"];
      case "box_offline":
        return [...who(e), " went offline"];
      case "call": {
        if (!served(e)) {
          return [span("bad", "A call to " + e.box + " ended with status " + e.status)];
        }
        const t = tokens(e);
        return [e.box + (t === null ? " served a call; its engine reported no token counts" : " served " + plural(t, "token", "tokens"))];
      }
      case "badge_awarded":
        return typeof e.label === "string" && e.label ? [e.box + " received the " + e.label + " badge"] : null;
    }
    return null;
  }

  function renderRecent() {
    const items = [];
    for (const e of recent.slice().reverse()) {
      const parts = recentText(e);
      if (!parts) {
        continue;
      }
      const li = document.createElement("li");
      li.dataset.kind = e.kind;
      const when = new Date(e.ts);
      const t = document.createElement("time");
      if (!isNaN(when)) {
        t.dateTime = e.ts;
        t.textContent = clock(when);
      }
      const text = document.createElement("span");
      text.append(...parts);
      li.append(t, " ", text);
      items.push(li);
    }
    $("activity").replaceChildren(...items);
    // On the projector the list holds as many of the newest events as its window shows.
    fit($("activity"));
    show("activity-empty", items.length === 0);
  }

  // ---- Compute you can use: the cards, with Try it and Chat ----

  // scrollToCard follows #<box> (the address the agent prints) to that box's card. A page
  // section with the same id wins, so a box name cannot take over the page's own links.
  function scrollToCard() {
    let name = "";
    try {
      name = decodeURIComponent(location.hash.slice(1));
    } catch (e) {
      return;
    }
    if (document.getElementById(name)) {
      return;
    }
    const entry = BOX_RE.test(name) ? cardEls.get(name) : null;
    if (entry) {
      entry.el.scrollIntoView({ block: "start" });
    }
  }

  function makeCard(name) {
    const el = $("card-template").content.firstElementChild.cloneNode(true);
    const f = {};
    for (const node of el.querySelectorAll("[data-f]")) {
      f[node.dataset.f] = node;
    }
    // Card ids are "box-<name>", and ids inside a card "box-<name>_<part>". No page id starts with
    // "box-" and box names have no "_", so a box name can never take a page element's id or
    // another card's.
    el.id = "box-" + name;
    const id = (part) => "box-" + name + "_" + part;
    f.address.id = id("address");
    f.copy.dataset.copy = f.address.id;
    f.copy.setAttribute("aria-label", "Copy the API address of " + name);
    f.prompt.id = id("prompt");
    f["prompt-label"].htmlFor = f.prompt.id;
    f.model.id = id("model");
    f["model-label"].htmlFor = f.model.id;
    f.send.setAttribute("aria-label", "Send the prompt to " + name);
    f.answer.setAttribute("aria-label", "Answer from " + name);
    f.chat.setAttribute("aria-label", "Chat with " + name);
    f.vouch.setAttribute("aria-label", "Vouch for " + name);
    f.vouch.addEventListener("click", () => openVouch("box", name, f.vouch));
    f.invite.setAttribute("aria-label", "Copy invite link for " + name);
    f.invite.addEventListener("click", () => {
      copyText(f.invite, location.origin + "/?ref=" + encodeURIComponent(name) + "#share-your-computer");
    });
    const chatAddress = () => (entry.card && SAFE_ADDR.test(entry.card.address || "") ? entry.card.address : "");
    keyOnClick(f.chat,
      () => (consumerKey && chatAddress() ? chatAddress() + "/#k=" + encodeURIComponent(consumerKey) : ""),
      () => chatAddress() + "/");
    const entry = { el: el, f: f, card: null, ctl: null, models: "", badges: "", stickers: "" };
    f.try.addEventListener("submit", (ev) => {
      ev.preventDefault();
      if (entry.ctl) {
        entry.ctl.abort();
      } else {
        tryIt(entry);
      }
    });
    return entry;
  }

  // hoursText reads hours_online, which the gateway rounds to a hundredth of an hour. A box that
  // never connected, or a card without the figure, shows a dash.
  function hoursText(c) {
    const h = c.hours_online;
    if (!finite(h) || (c.status !== "online" && !c.last_seen)) {
      return DASH;
    }
    if (h <= 0) {
      return "Under a minute";
    }
    if (h < 1) {
      const mins = Math.max(1, Math.round(h * 60));
      return plural(mins, "minute", "minutes");
    }
    return h.toFixed(1) + " hours";
  }

  function hardwareText(h) {
    if (!h) {
      return "";
    }
    const parts = [];
    if (h.chip) {
      parts.push(h.chip);
    }
    if (h.memory_gb) {
      parts.push(num(h.memory_gb) + " GB memory");
    }
    if (h.gpu_cores) {
      parts.push(num(h.gpu_cores) + " GPU cores");
    }
    if (h.os) {
      parts.push(h.os);
    }
    return parts.join(", ");
  }

  function engineText(e) {
    return e ? [e.name, e.version].filter(Boolean).join(" ") : "";
  }

  function modelDetail(m) {
    const parts = [];
    if (m.parameters) {
      parts.push(m.parameters);
    }
    if (m.quantization) {
      parts.push(m.quantization);
    }
    if (m.context_length) { // what the figure is: "served" by the engine, or the "model maximum"
      parts.push("context " + num(m.context_length) + (m.context_label ? ", " + m.context_label : ""));
    }
    return parts.join(", ");
  }

  // A badge's id and its images as the gateway gives them; anything else is left off the card.
  const BADGE_ID = /^[a-z0-9]+(-[a-z0-9]+)*$/;
  const BADGE_IMG = /^\/img\/badges\/[a-z0-9-]+(@2x)?\.png$/;

  // awardedDay is the day a badge was awarded, as "11 December 2026", or "" when unknown.
  function awardedDay(ts) {
    const d = new Date(ts);
    return typeof ts === "string" && !isNaN(d) ? d.toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" }) : "";
  }

  // fillBadges shows a card's badges in award order at 88x31, the 2x image on dense screens, or
  // the first few and a link to the rest when the box holds many (CT.fewBadges). Each
  // is a link to its entry on /badges, which writes the box's name into the embed code, and its
  // name says the badge, its how_earned sentence and the day it was awarded.
  function fillBadges(ul, name, list) {
    const items = [];
    const few = CT.fewBadges((Array.isArray(list) ? list : []).filter((b) => b && BADGE_ID.test(b.id) && typeof b.label === "string" &&
      typeof b.how_earned === "string" && BADGE_IMG.test(b.image) && BADGE_IMG.test(b.image_2x)), CT.CARD_BADGES);
    for (const b of few.shown) {
      const day = awardedDay(b.awarded_at);
      const said = b.label + ". " + b.how_earned + (day ? " Awarded " + day + "." : "");
      const a = document.createElement("a");
      a.href = "/badges?box=" + encodeURIComponent(name) + "#" + b.id;
      a.setAttribute("aria-label", said);
      a.title = said;
      const img = document.createElement("img");
      img.src = b.image;
      img.srcset = b.image_2x + " 2x";
      img.width = 88;
      img.height = 31;
      img.alt = "";
      a.append(img);
      const li = document.createElement("li");
      li.append(a);
      items.push(li);
    }
    if (few.more > 0) {
      const li = document.createElement("li");
      li.append(CT.moreBadges(name, few.more, "+" + few.more + " more"));
      items.push(li);
    }
    ul.replaceChildren(...items);
  }

  // fillStickers shows a card's live modality stickers at 88x31, the 2x image on dense screens.
  // Each links to its entry on /badges with accessible alt text and a tooltip naming what the box can do.
  function fillStickers(ul, name, list) {
    const items = [];
    for (const s of Array.isArray(list) ? list : []) {
      if (!CT.validSticker(s)) {
        continue;
      }
      const tip = s.alt + ": " + s.description;
      const a = document.createElement("a");
      a.href = "/badges?box=" + encodeURIComponent(name) + "#" + s.id;
      a.setAttribute("aria-label", tip);
      a.title = tip;
      const img = document.createElement("img");
      img.src = s.image;
      img.srcset = s.image_2x + " 2x";
      img.width = 88;
      img.height = 31;
      img.alt = s.alt;
      a.append(img);
      const li = document.createElement("li");
      li.append(a);
      items.push(li);
    }
    ul.replaceChildren(...items);
  }

  function fillModels(ul, models) {
    const items = [];
    for (const md of models || []) {
      const li = document.createElement("li");
      li.append(span("", md.name || ""));
      const d = modelDetail(md);
      if (d) {
        li.append(span("detail", " (" + d + ")"));
      }
      items.push(li);
    }
    ul.replaceChildren(...items);
  }

  function updateCard(entry, c) {
    const f = entry.f;
    entry.card = c;
    entry.el.dataset.status = c.status === "online" ? "online" : "offline";
    setText(f.title, c.display_name || c.name);
    f.profile.href = "/hero/" + encodeURIComponent(c.name);
    setText(f.box, c.name);
    setText(f.status, c.status === "online" ? "Online" : "Offline");
    setText(f.description, c.description || "");
    if (c.status === "online") {
      setText(f.seen, "");
    } else if (c.last_seen) {
      const seen = new Date(c.last_seen);
      const today = seen.toDateString() === new Date().toDateString();
      setText(f.seen, "Last seen " + (today ? "" : seen.toLocaleDateString("en-CA") + " ") + clock(seen) + ".");
    } else {
      setText(f.seen, "Not connected yet.");
    }
    const loc = typeof c.location === "string" ? c.location : ""; // bidi: shown below through place()
    show(f["place-fact"], loc !== "");
    if (f.place.textContent !== loc) {
      f.place.replaceChildren(place(loc));
    }
    // The images are made again only when the modality stickers or badges change, so a refresh never reloads them.
    const stickers = CT.stickersOf(c);
    const stickersKey = JSON.stringify(stickers.map((s) => s.id));
    if (stickersKey !== entry.stickers) {
      entry.stickers = stickersKey;
      fillStickers(f.stickers, c.name, stickers);
      show(f["stickers-fact"], f.stickers.childElementCount > 0);
    }
    const badgesKey = JSON.stringify(c.badges || []);
    if (badgesKey !== entry.badges) {
      entry.badges = badgesKey;
      fillBadges(f.badges, c.name, c.badges);
      show(f["badges-fact"], f.badges.childElementCount > 0);
    }
    const trustParts = [];
    if (finite(c.vouches) && c.vouches > 0) {
      trustParts.push(plural(c.vouches, "vouch", "vouches"));
    }
    if (c.vouched_only) {
      trustParts.push("Vouched keys and box owners only");
    }
    show(f["trust-fact"], trustParts.length > 0);
    setText(f.trust, trustParts.join(" · "));
    setText(f.hardware, hardwareText(c.hardware) || "Not reported");
    setText(f.engine, engineText(c.engine) || "Not reported");
    const modelsKey = JSON.stringify(c.models || []);
    if (modelsKey !== entry.models) {
      entry.models = modelsKey;
      fillModels(f.models, c.models);
      const keep = f.model.value;
      const opts = (c.models || []).map((md) => {
        const o = document.createElement("option");
        o.value = md.name || "";
        o.textContent = md.name || "";
        return o;
      });
      f.model.replaceChildren(...opts);
      if (keep && (c.models || []).some((md) => md.name === keep)) {
        f.model.value = keep;
      }
    }
    setText(f.hours, hoursText(c));
    const u = c.usage || {};
    setText(f.served, servedText(u));
    setText(f.queue, finite(c.queue) && finite(c.in_flight) ? num(c.queue) + " waiting, " + num(c.in_flight) + " running" : DASH);
    setText(f.address, c.api_base || "");
    // Chat opens the box's messenger. Its plain address shows on hover; the key, when this page
    // holds one, joins the fragment only as the link is followed (see makeCard).
    if (SAFE_ADDR.test(c.address || "")) {
      if (f.chat.getAttribute("href") !== c.address + "/") {
        f.chat.setAttribute("href", c.address + "/");
      }
      show(f.chat, true);
    } else {
      show(f.chat, false);
    }
    f.note.textContent = consumerKey ? "" : "Get an API key on the home page to try this box.";
  }

  function renderCards(list) {
    const container = $("cards");
    const seen = new Set();
    for (const c of list) {
      let entry = cardEls.get(c.name);
      if (!entry) {
        entry = makeCard(c.name);
        cardEls.set(c.name, entry);
      }
      updateCard(entry, c);
      seen.add(c.name);
    }
    for (const [name, entry] of cardEls) {
      if (!seen.has(name)) {
        if (entry.ctl) {
          entry.ctl.abort();
        }
        entry.el.remove();
        cardEls.delete(name);
      }
    }
    const want = list.map((c) => cardEls.get(c.name).el);
    const have = Array.from(container.children);
    if (want.length !== have.length || want.some((el, i) => el !== have[i])) {
      // Moving a card would drop the focus and the caret of someone typing in it; put them back.
      const active = document.activeElement;
      const caret = active && "selectionStart" in active ? [active.selectionStart, active.selectionEnd] : null;
      for (const el of want) {
        container.append(el);
      }
      if (active && active !== document.activeElement && container.contains(active)) {
        active.focus({ preventScroll: true });
        if (caret) {
          try {
            active.setSelectionRange(caret[0], caret[1]);
          } catch (e) {
            // not a text field
          }
        }
      }
    }
    show("cards-empty", list.length === 0);
  }

  async function tryIt(entry) {
    const f = entry.f;
    const card = entry.card;
    if (!consumerKey) {
      say(f.meta, "Get an API key on the home page first.", true);
      return;
    }
    const prompt = f.prompt.value.trim();
    if (!prompt) {
      say(f.meta, "Type a prompt first.", true);
      f.prompt.focus();
      return;
    }
    const model = f.model.value;
    if (!model || !card || !card.api_base) {
      say(f.meta, "This box lists no model to call.", true);
      return;
    }
    const ctl = new AbortController();
    entry.ctl = ctl;
    f.send.textContent = "Stop";
    f.send.setAttribute("aria-label", "Stop the answer from " + card.name);
    const text = document.createTextNode("");
    f.answer.replaceChildren(text);
    show(f.answer, true);
    say(f.meta, "Waiting for the first token.");
    const t0 = performance.now();
    let first = 0;
    let usage = null;
    let failure = "";
    const onEvent = (obj) => {
      if (obj.error) {
        failure = errorOf(obj) || "The box reported an error.";
        return;
      }
      const ch = Array.isArray(obj.choices) ? obj.choices[0] : null;
      const delta = ch && (ch.delta || ch.message);
      if (delta) {
        const content = typeof delta.content === "string" ? delta.content : "";
        const reasoning = delta.reasoning_content || delta.reasoning;
        if ((content || reasoning) && !first) {
          first = performance.now();
          f.meta.textContent = "Streaming.";
        }
        if (content) {
          text.appendData(content);
          f.answer.scrollTop = f.answer.scrollHeight;
        }
      }
      if (obj.usage) {
        usage = obj.usage;
      }
    };
    try {
      const res = await fetch(card.api_base + "/chat/completions", {
        method: "POST",
        headers: { Authorization: "Bearer " + consumerKey, "Content-Type": "application/json" },
        body: JSON.stringify({ model: model, messages: [{ role: "user", content: prompt }], stream: true }),
        signal: ctl.signal,
        cache: "no-store",
      });
      if (!res.ok) {
        let data = null;
        try {
          data = await res.json();
        } catch (e) {
          data = null;
        }
        failure = errorOf(data) || "The box answered " + res.status + ".";
      } else if ((res.headers.get("Content-Type") || "").includes("text/event-stream")) {
        await readStream(res, onEvent);
      } else {
        onEvent(await res.json());
      }
    } catch (e) {
      failure = ctl.signal.aborted ? "Stopped." : "Could not reach the box.";
    }
    entry.ctl = null;
    f.send.textContent = "Send";
    f.send.setAttribute("aria-label", "Send the prompt to " + card.name);
    // The call is in the ledger and the activity journal now; show it without waiting.
    ledgerPoller.now();
    activityPoller.now();
    statsPoller.now();
    boxesPoller.now();
    topPoller.now();
    if (failure) {
      say(f.meta, failure, true);
      if (!text.data) {
        show(f.answer, false);
      }
      return;
    }
    const parts = [];
    if (usage && Number.isFinite(usage.prompt_tokens) && Number.isFinite(usage.completion_tokens)) {
      parts.push(num(usage.prompt_tokens) + " prompt and " + num(usage.completion_tokens) + " completion tokens");
    } else {
      parts.push("Token counts not reported");
    }
    if (first) {
      parts.push("first token in " + secs(first - t0));
    }
    parts.push(secs(performance.now() - t0) + " in all");
    say(f.meta, parts.join(", ") + ".");
  }

  // readStream reads server-sent events and hands each JSON data line to onEvent.
  async function readStream(res, onEvent) {
    const reader = res.body.getReader();
    const dec = new TextDecoder();
    let buf = "";
    const line = (l) => {
      const s = l.replace(/\r$/, "");
      if (!s.startsWith("data:")) {
        return;
      }
      const data = s.slice(5).trim();
      if (!data || data === "[DONE]") {
        return;
      }
      let obj;
      try {
        obj = JSON.parse(data);
      } catch (e) {
        return;
      }
      if (obj && typeof obj === "object") {
        onEvent(obj);
      }
    };
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        line(buf.slice(0, i));
        buf = buf.slice(i + 1);
      }
    }
    buf += dec.decode();
    if (buf) {
      line(buf);
    }
  }

  // ---- Ledger ----

  function cell(tag, text, label, cls) {
    const c = document.createElement(tag);
    c.textContent = text;
    if (label) {
      c.dataset.label = label;
    }
    if (cls) {
      c.className = cls;
    }
    return c;
  }

  function count(v) {
    return v === null || v === undefined ? "none" : num(v);
  }

  const tenths = new Intl.NumberFormat("en-CA", { minimumFractionDigits: 1, maximumFractionDigits: 1 });

  function formatAudioSecs(v) {
    return tenths.format(v) + " s";
  }

  // mediaUnits is one image, video or audio call's units, measured by the gateway or reported by
  // the engine; "" on a chat row.
  function mediaUnits(r) {
    if (!r || !finite(r.media_qty) || r.media_qty <= 0) {
      return "";
    }
    if (r.media_unit === "image") {
      return plural(Math.round(r.media_qty), "image", "images");
    }
    if (r.media_unit === "video") {
      return plural(Math.round(r.media_qty), "video", "videos");
    }
    if (r.media_unit === "second") {
      const what = { speech: " of speech", transcription: " transcribed" }[r.media_kind] || " of audio";
      return formatAudioSecs(r.media_qty) + what;
    }
    if (r.media_unit === "character") {
      return plural(Math.round(r.media_qty), "character", "characters");
    }
    return "";
  }

  function mediaParts(t) {
    const parts = [];
    if (t && finite(t.images_generated) && t.images_generated > 0) {
      parts.push(plural(t.images_generated, "image", "images"));
    }
    if (t && finite(t.videos_generated) && t.videos_generated > 0) {
      parts.push(plural(t.videos_generated, "video", "videos"));
    }
    if (t && finite(t.audio_seconds) && t.audio_seconds > 0) {
      parts.push(formatAudioSecs(t.audio_seconds) + " of audio");
    }
    if (t && finite(t.speech_characters) && t.speech_characters > 0) {
      parts.push(plural(t.speech_characters, "character", "characters"));
    }
    return parts;
  }

  // mediaText is a Media cell: the measured units, then the disclosed equivalent labelled as one.
  // Both are absent on a chat row, which leaves the cell blank.
  function mediaText(units, eq) {
    const parts = units ? [units] : [];
    if (finite(eq) && eq > 0) {
      parts.push(num(eq) + " eq. tokens");
    }
    return parts.join(" · ");
  }

  function servedText(u) {
    if (!finite(u.requests_served) || !finite(u.tokens_served)) {
      return DASH;
    }
    const parts = [plural(u.requests_served, "request", "requests")];
    const hasEq = finite(u.equivalent_tokens) && u.equivalent_tokens > 0;
    const mp = mediaParts(u);
    if (u.tokens_served > 0 || (!hasEq && !mp.length)) {
      parts.push(plural(u.tokens_served, "token", "tokens"));
    }
    parts.push(...mp);
    if (hasEq) {
      parts.push((u.tokens_served > 0 ? "+" : "") + num(u.equivalent_tokens) + " eq. tokens");
    }
    return parts.join(", ");
  }

  function totalsRow(t, name, tag) {
    const tr = document.createElement("tr");
    const head = cell(tag || "td", name, "", "lead");
    if (tag === "th") {
      head.scope = "row";
    }
    tr.append(
      head,
      cell("td", n(t.requests_served), "Requests", "num"),
      cell("td", n(t.prompt_tokens), "Prompt tokens", "num"),
      cell("td", n(t.completion_tokens), "Completion tokens", "num"),
      cell("td", n(t.tokens_served), "Tokens", "num"),
      cell("td", mediaText(mediaParts(t).join(", "), t.equivalent_tokens), "Media")
    );
    return tr;
  }

  function renderLedger(d) {
    const totals = (d.totals && d.totals.boxes) || [];
    const tb = totals.map((t) => totalsRow(t, t.box || "", "td"));
    if (!tb.length) {
      const tr = document.createElement("tr");
      const td = cell("td", "Totals appear after the first call.", "", "none");
      td.colSpan = 6;
      tr.append(td);
      tb.push(tr);
    }
    $("totals-body").replaceChildren(...tb);
    $("totals-foot").replaceChildren(totalsRow((d.totals && d.totals.all) || {}, "All boxes", "th"));

    const rows = (d.rows || []).map((r) => {
      const tr = document.createElement("tr");
      const when = new Date(r.ts);
      const time = document.createElement("time");
      time.dateTime = r.ts;
      time.textContent = clock(when);
      const tc = cell("td", "", "Time", "lead");
      tc.append(time);
      const failed = finite(r.status) && (r.status < 200 || r.status >= 300);
      const units = mediaUnits(r);
      tr.append(
        tc,
        cell("td", r.box || "", "Box"),
        cell("td", r.model || "none", "Model", r.model ? "" : "none"),
        cell("td", r.key || "", "Key"),
        cell("td", count(r.prompt_tokens), "Prompt tokens", "num" + (r.prompt_tokens == null ? " none" : "")),
        cell("td", count(r.completion_tokens), "Completion tokens", "num" + (r.completion_tokens == null ? " none" : "")),
        cell("td", units ? mediaText(units, r.equivalent_tokens) : "", "Media"),
        cell("td", r.ttft_ms_including_queue == null ? "none" : secs(r.ttft_ms_including_queue), "First token", "num" + (r.ttft_ms_including_queue == null ? " none" : "")),
        cell("td", finite(r.duration_ms) ? secs(r.duration_ms) : DASH, "Duration", "num"),
        cell("td", finite(r.status) ? String(r.status) : DASH, "Status", "num" + (failed ? " failed" : ""))
      );
      return tr;
    });
    if (!rows.length) {
      const tr = document.createElement("tr");
      const td = cell("td", "Calls appear here as they happen.", "", "none");
      td.colSpan = 10;
      tr.append(td);
      rows.push(tr);
    }
    $("rows-body").replaceChildren(...rows);
  }

  async function pollLedger() {
    const r = await call("GET", "/api/ledger?limit=50");
    const err = $("ledger-error");
    if (!r.ok || !r.data) {
      say(err, r.status === 0 ? "Cannot reach the server. The ledger may be out of date." : r.message || "The ledger did not load.", true);
      return;
    }
    setText(err, "");
    renderLedger(r.data);
    $("ledger-updated").textContent = "Updated " + clock(new Date()) + ".";
  }

  // ---- Network report export ----

  const REPORT_LEDGER_LIMIT = 500;

  function reportStamp(d) {
    const pad = (v) => String(v).padStart(2, "0");
    return d.getUTCFullYear() + pad(d.getUTCMonth() + 1) + pad(d.getUTCDate()) + "-" +
      pad(d.getUTCHours()) + pad(d.getUTCMinutes()) + pad(d.getUTCSeconds()) + "Z";
  }

  function statusCountsOf(rows) {
    const counts = {
      succeeded_2xx: 0,
      busy_429: 0,
      cancelled_499: 0,
      unavailable_503: 0,
      other_4xx: 0,
      other_5xx: 0,
      other: 0,
    };
    for (const r of rows) {
      const s = r && finite(r.status) ? r.status : 0;
      if (s >= 200 && s < 300) {
        counts.succeeded_2xx++;
      } else if (s === 429) {
        counts.busy_429++;
      } else if (s === 499) {
        counts.cancelled_499++;
      } else if (s === 503) {
        counts.unavailable_503++;
      } else if (s >= 400 && s < 500) {
        counts.other_4xx++;
      } else if (s >= 500 && s < 600) {
        counts.other_5xx++;
      } else {
        counts.other++;
      }
    }
    return counts;
  }

  // sanitizeLedgerRow keeps operational timings and counts while dropping the key label and test
  // flag so exported telemetry holds zero key fragments. Missing counts stay null.
  function sanitizeLedgerRow(r) {
    return {
      id: typeof r.id === "string" ? r.id : null,
      ts: typeof r.ts === "string" ? r.ts : null,
      box: typeof r.box === "string" ? r.box : null,
      model: typeof r.model === "string" ? r.model : null,
      prompt_tokens: finite(r.prompt_tokens) ? r.prompt_tokens : null,
      completion_tokens: finite(r.completion_tokens) ? r.completion_tokens : null,
      media_kind: typeof r.media_kind === "string" && r.media_kind ? r.media_kind : null,
      media_unit: typeof r.media_unit === "string" && r.media_unit ? r.media_unit : null,
      media_qty: finite(r.media_qty) ? r.media_qty : null,
      equivalent_tokens: finite(r.equivalent_tokens) ? r.equivalent_tokens : null,
      ttft_ms_including_queue: finite(r.ttft_ms_including_queue) ? r.ttft_ms_including_queue : null,
      duration_ms: finite(r.duration_ms) ? r.duration_ms : null,
      status: finite(r.status) ? r.status : null,
    };
  }

  async function downloadNetworkReport() {
    const btn = $("download-report");
    const note = $("report-status");
    if (!btn || btn.disabled) {
      return;
    }
    btn.disabled = true;
    setText(note, "Preparing network report...");
    try {
      const [statsR, boxesR, ledgerR, boardR] = await Promise.all([
        call("GET", "/api/stats"),
        call("GET", "/api/boxes"),
        call("GET", "/api/ledger?limit=" + REPORT_LEDGER_LIMIT),
        call("GET", "/api/leaderboard"),
      ]);
      if (!statsR.ok && !boxesR.ok && !ledgerR.ok) {
        say(note, "Could not reach the server to build the report.", true);
        return;
      }
      const now = new Date();
      const rawBoxes = boxesR.ok && Array.isArray(boxesR.data)
        ? boxesR.data.filter((c) => c && typeof c.name === "string" && BOX_RE.test(c.name) && !c.test)
        : null;
      const rawRows = ledgerR.ok && ledgerR.data && Array.isArray(ledgerR.data.rows)
        ? ledgerR.data.rows.filter((r) => r && !r.test)
        : [];
      const rows = rawRows.map(sanitizeLedgerRow);
      const report = {
        schema_version: 1,
        generated_at: now.toISOString(),
        gateway_name: gatewayName,
        public_endpoints: {
          stats: "/api/stats",
          boxes: "/api/boxes",
          ledger: "/api/ledger?limit=" + REPORT_LEDGER_LIMIT,
          leaderboard: "/api/leaderboard",
          badges: "/api/badges",
          stickers: "/api/stickers",
        },
        reporting_window: {
          stats_today_timezone: "America/Vancouver",
          stats_scope: "live hardware, today (Pacific) and all-time totals",
          ledger_limit: REPORT_LEDGER_LIMIT,
          ledger_row_count: rows.length,
          ledger_truncated: rows.length >= REPORT_LEDGER_LIMIT,
        },
        stats: statsR.ok && statsR.data ? statsR.data : null,
        boxes: rawBoxes,
        leaderboard: boardR.ok && boardR.data ? boardR.data : null,
        ledger: ledgerR.ok && ledgerR.data
          ? {
            equivalent_formula: ledgerR.data.equivalent_formula || null,
            totals: ledgerR.data.totals || null,
            status_counts: statusCountsOf(rows),
            rows: rows,
          }
          : null,
      };
      const filename = "communitytokens-report-" + reportStamp(now) + ".json";
      const blob = new Blob([JSON.stringify(report, null, 2) + "\n"], { type: "application/json;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      document.body.append(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      say(note, "Downloaded " + filename + " (" + num(rows.length) + " recent calls).", false);
    } finally {
      btn.disabled = false;
    }
  }

  const reportBtn = $("download-report");
  if (reportBtn) {
    reportBtn.addEventListener("click", downloadNetworkReport);
  }

  // ---- Start ----

  function showKey() {
    show("key-held", !!consumerKey);
    show("key-missing", !consumerKey);
  }
  showKey();

  const statsPoller = poller(pollStats, EVERY);
  const boxesPoller = poller(pollBoxes, EVERY);
  const activityPoller = poller(pollActivity, EVERY);
  const ledgerPoller = poller(pollLedger, LEDGER_EVERY);
  const gatewayNamePoller = poller(pollGatewayName, SITE_EVERY);
  const topPoller = poller(pollTop, TOP_EVERY);

  // The figures in the stats row set its height, and the windows below take the rest of the
  // screen: when it changes, the drawings and the console follow as they do on a window resize.
  if (window.ResizeObserver) {
    let statsHeight = $("stats-window").offsetHeight;
    new ResizeObserver(() => {
      if ($("stats-window").offsetHeight !== statsHeight) {
        statsHeight = $("stats-window").offsetHeight;
        window.dispatchEvent(new Event("resize"));
      }
    }).observe($("stats-window"));
  }

  let resizing = 0;
  window.addEventListener("resize", () => {
    // A console at its end stays there when its height changes: the taskbar's coming dispatches this at once.
    const consoleBox = $("live-console");
    if (consoleBox.scrollHeight - consoleBox.scrollTop - consoleBox.clientHeight < 48) {
      consoleBox.scrollTop = consoleBox.scrollHeight;
    }
    window.cancelAnimationFrame(resizing);
    resizing = window.requestAnimationFrame(() => {
      net.key = "";
      renderNetwork();
      renderThroughput();
      renderRecent();
      renderLoad();
      renderTop();
    });
  });
  // A key pasted into the address of an open dashboard arrives as a fragment change.
  window.addEventListener("hashchange", () => {
    const key = takeKey();
    if (!key) {
      if (!takeVouch()) {
        scrollToCard();
      }
      return;
    }
    consumerKey = key;
    showKey();
    for (const entry of cardEls.values()) {
      if (entry.card) {
        updateCard(entry, entry.card);
      }
    }
  });

  // The vouch window: a box owner vouches for a key or a box with the box's owner key, which stays
  // in the field, in this page's memory, and goes to the API in the Authorization header. It opens
  // from a card's Vouch button, from the Community trust line and from a vouch link.
  const vw = {
    win: $("vouch-window"), subject: $("vouch-subject"), subjectLabel: $("vouch-subject-label"), hint: $("vouch-subject-hint"),
    owner: $("vouch-owner-key"), result: $("vouch-result"), mine: $("vouch-mine"), mineNote: $("vouch-mine-note"), opener: null,
  };
  const VOUCH_KINDS = {
    key: { label: "Key label", hint: "The 6-character label the key's holder sent you. Ask for the label only: the key stays with its holder." },
    box: { label: "Box name", hint: "The name under the title on the box's card." },
  };
  const VOUCH_REFUSALS = {
    "invalid key": "That owner key was not accepted. Check it and try again.",
    "only an enrolled box owner key can vouch": "That is an API key. Vouching takes your box's owner key.",
    "box is disabled": "Your box is turned off on the network, so it cannot vouch.",
    "cannot vouch for your own box": "A box cannot vouch for itself.",
    "cannot vouch for your own key": "An owner key cannot vouch for itself.",
    "unknown key": "That label matches no key. Check the 6 characters.",
    "unknown box": "That name matches no box on the network.",
    "invalid box name": "That is not a valid box name.",
    "key is disabled": "That key is turned off.",
    "vouch not found": "Your box has not vouched for that, so there is nothing to revoke.",
  };
  const vouchKind = () => ($("vouch-kind-box").checked ? "box" : "key");
  const refusal = (r) => VOUCH_REFUSALS[r.message] || r.message || "The server refused it.";

  function setVouchKind(kind) {
    $("vouch-kind-" + kind).checked = true;
    setText(vw.subjectLabel, VOUCH_KINDS[kind].label);
    setText(vw.hint, VOUCH_KINDS[kind].hint);
  }
  for (const id of ["vouch-kind-key", "vouch-kind-box"]) {
    $(id).addEventListener("change", () => setVouchKind(vouchKind()));
  }

  function openVouch(kind, subject, opener) {
    vw.opener = opener;
    setVouchKind(kind);
    vw.subject.value = subject;
    say(vw.result, "");
    if (!vw.win.open) {
      vw.win.showModal();
    }
    const owner = vw.owner.value.trim() !== "";
    (subject ? (owner ? $("vouch-give") : vw.owner) : vw.subject).focus();
    if (owner) {
      loadMine();
    }
  }
  // The focus goes back to the button that opened the window, or to the Community trust line's.
  vw.win.addEventListener("close", () => {
    const back = vw.opener && vw.opener.isConnected ? vw.opener : $("vouch-open");
    vw.opener = null;
    back.focus();
  });
  $("vouch-close").addEventListener("click", () => vw.win.close());
  $("vouch-open").addEventListener("click", (ev) => openVouch(vouchKind(), "", ev.currentTarget));

  // whoText names the vouchers as a person reads them: alice, bob and the steward.
  function whoText(vouchers) {
    const who = vouchers.map((v) => (v === "steward" ? "the steward" : String(v)));
    return who.length < 2 ? who.join("") : who.slice(0, -1).join(", ") + " and " + who[who.length - 1];
  }

  // sendVouch vouches or revokes for the form's subject, or for rowKind and rowSubject when a row
  // of Your vouches asks, which leaves the form as it was.
  async function sendVouch(revoke, rowKind, rowSubject) {
    const kind = rowKind || vouchKind();
    const subject = rowSubject || vw.subject.value.trim();
    const ownerKey = vw.owner.value.trim();
    if (!subject) {
      say(vw.result, kind === "key" ? "Enter the key's label." : "Enter the box's name.", true);
      vw.subject.focus();
      return;
    }
    if (kind === "key" && /^ctk_/i.test(subject)) {
      say(vw.result, "That is a key, which its holder keeps private. Ask them for its 6-character label, and tell them to make a new key, since this one has been shared.", true);
      vw.subject.value = "";
      vw.subject.focus();
      return;
    }
    if (!ownerKey) {
      say(vw.result, "Enter your box's owner key.", true);
      vw.owner.focus();
      return;
    }
    say(vw.result, revoke ? "Revoking." : "Vouching.");
    const r = await call("POST", revoke ? "/api/vouches/revoke" : "/api/vouches",
      { headers: { Authorization: "Bearer " + ownerKey }, body: { subject_type: kind, subject_id: subject } });
    if (!r.ok || !r.data || !Array.isArray(r.data.vouchers)) {
      say(vw.result, refusal(r), true);
      return;
    }
    const named = (r.data.subject_type === "box" ? "box " : "key ") + String(r.data.subject_id || subject);
    const who = whoText(r.data.vouchers);
    if (revoke) {
      say(vw.result, "Revoked: " + named + (who ? " is now vouched by " + who + "." : " holds no vouches now."));
    } else {
      say(vw.result, named.charAt(0).toUpperCase() + named.slice(1) + " is now vouched by " + who + ".");
    }
    await loadMine();
  }
  $("vouch-form").addEventListener("submit", (ev) => {
    ev.preventDefault();
    sendVouch(false);
  });
  $("vouch-revoke").addEventListener("click", () => sendVouch(true));

  // loadMine lists the vouches the owner key's box has given that stand, each with Revoke. Only the
  // latest call's answer is shown, so a slow older answer cannot replace a newer list.
  let mineSeq = 0;
  async function loadMine() {
    const seq = ++mineSeq;
    const ownerKey = vw.owner.value.trim();
    if (!ownerKey) {
      vw.mine.replaceChildren();
      say(vw.mineNote, "Enter your owner key, then press Show your vouches.");
      return;
    }
    const r = await call("GET", "/api/vouches/mine", { headers: { Authorization: "Bearer " + ownerKey } });
    if (seq !== mineSeq) {
      return;
    }
    if (!r.ok || !r.data || !Array.isArray(r.data.vouches)) {
      vw.mine.replaceChildren();
      say(vw.mineNote, refusal(r), true);
      return;
    }
    const box = String(r.data.voucher || "");
    say(vw.mineNote, r.data.vouches.length > 0 ? "Your box, " + box + ", vouches for these." : "Your box, " + box + ", has given no vouches yet.");
    vw.mine.replaceChildren(...r.data.vouches.map((v) => {
      const kind = v.subject_type === "box" ? "box" : "key";
      const name = String(v.subject_id || "");
      const li = document.createElement("li");
      const span = document.createElement("span");
      span.textContent = (kind === "box" ? "Box " : "Key ") + name;
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = "Revoke";
      b.setAttribute("aria-label", "Revoke your vouch for " + kind + " " + name);
      b.addEventListener("click", async () => {
        await sendVouch(true, kind, name);
        if (!vw.win.contains(document.activeElement)) {
          $("vouch-mine-load").focus();
        }
      });
      li.append(span, " ", b);
      return li;
    }));
  }
  $("vouch-mine-load").addEventListener("click", loadMine);

  // A vouch link (#vouch=<label>) opens the window for that key; the label leaves the address,
  // as a key does.
  function takeVouch() {
    const m = /^#vouch=([^&]*)$/.exec(location.hash);
    if (!m) {
      return false;
    }
    let label = "";
    try {
      label = decodeURIComponent(m[1]).trim();
    } catch (e) {
      label = "";
    }
    history.replaceState(null, "", location.pathname + location.search);
    openVouch("key", /^[a-z2-7]{6}$/.test(label) ? label : "", null);
    return true;
  }
  takeVouch();

  // ---- Live Mascot Banter (Powered by People) ----

  const BANTER_DEFAULT_TEXT = "More compute. More inclusion. More possibilities.";
  const BANTER_DEFAULT_LINE = "Community Compute, Powered by People";
  const BANTER_SPEAKERS = new Set(["bunny", "bear", "critter", "wizard"]);
  let lastBanterTurn = 0;

  function renderBanter(data) {
    const bubble = $("mascot-bubble");
    const line = $("mascot-line");
    if (!bubble || !line) {
      return;
    }
    const text = data && typeof data.text === "string" ? data.text.trim() : "";
    const speaker = data && BANTER_SPEAKERS.has(data.speaker) ? data.speaker : "bunny";
    const turn = data && finite(data.turn) ? data.turn : 0;
    const pics = document.querySelectorAll(".mascot-row picture[data-mascot]");
    if (!text) {
      setText(bubble, BANTER_DEFAULT_TEXT);
      bubble.dataset.speaker = "bunny";
      setText(line, BANTER_DEFAULT_LINE);
      for (const pic of pics) {
        delete pic.dataset.speaking;
      }
      lastBanterTurn = 0;
      return;
    }
    setText(bubble, text);
    bubble.dataset.speaker = speaker;
    const box = typeof data.box === "string" && BOX_RE.test(data.box) ? data.box : "";
    setText(line, box ? "Live banter via " + box : BANTER_DEFAULT_LINE);
    if (turn !== lastBanterTurn) {
      for (const pic of pics) {
        delete pic.dataset.speaking;
      }
      const active = document.querySelector('.mascot-row picture[data-mascot="' + speaker + '"]');
      if (active) {
        void active.offsetWidth;
        active.dataset.speaking = "true";
      }
      lastBanterTurn = turn;
    }
  }

  async function pollBanter() {
    const r = await call("GET", "/api/banter");
    if (r.ok && r.data) {
      renderBanter(r.data);
    }
  }

  let browserNodes = [];
  const browserNodeCalls = new Map();

  function renderBrowserNodes(nodes) {
    const list = $("dash-bn-list");
    const empty = $("dash-bn-empty");
    if (!list || !empty) {
      return;
    }
    const valid = Array.isArray(nodes) ? nodes : [];
    empty.hidden = valid.length > 0;
    const items = valid.map((bn) => {
      const card = document.createElement("article");
      card.className = "bn-card";
      const head = document.createElement("div");
      head.className = "bn-card-head";
      const title = document.createElement("strong");
      title.textContent = bn.display_name || bn.id;
      const pill = document.createElement("span");
      pill.className = bn.busy ? "bn-pill busy" : "bn-pill online";
      pill.textContent = bn.busy ? "SERVING (1/1)" : "WASM TAB";
      head.append(title, pill);
      const trust = document.createElement("p");
      trust.className = "bn-card-trust";
      const vouchers = Array.isArray(bn.vouched_by) && bn.vouched_by.length ? " · Voucher: " + bn.vouched_by.join(", ") : "";
      trust.textContent = (bn.trust_label || "Vouched browser tab") + vouchers;
      const meta = document.createElement("p");
      meta.className = "bn-card-meta";
      const served = typeof bn.calls_served === "number" ? String(bn.calls_served) : "–";
      const toks = typeof bn.tokens_served === "number" ? num(bn.tokens_served) : "–";
      meta.textContent = "Model: " + (bn.model || "wasm") + " · " + (bn.engine || "WebAssembly") + " · Calls: " + served + " · Tokens: " + toks;
      const apiLine = document.createElement("p");
      apiLine.className = "bn-card-meta";
      const apiCode = document.createElement("code");
      apiCode.textContent = bn.api_base || (location.origin + "/api/browser-nodes/" + encodeURIComponent(bn.id) + "/v1");
      apiLine.append("API: ", apiCode);
      const actions = document.createElement("div");
      actions.className = "bn-card-actions";
      const chatLink = document.createElement("a");
      chatLink.className = "button go";
      chatLink.href = "/messenger?tab=" + encodeURIComponent(bn.id);
      chatLink.textContent = "Chat in Messenger";
      actions.append(chatLink);
      card.append(head, trust, meta, apiLine, actions);
      return card;
    });
    list.replaceChildren(...items);
  }

  async function pollBrowserNodes() {
    const r = await call("GET", "/api/browser-nodes");
    if (r.ok && Array.isArray(r.data)) {
      browserNodes = r.data.filter((bn) => bn && typeof bn.id === "string" && bn.id.startsWith("tab-"));
      renderBrowserNodes(browserNodes);
      renderNetwork();
      for (const bn of browserNodes) {
        const prev = browserNodeCalls.get(bn.id);
        const cur = typeof bn.calls_served === "number" ? bn.calls_served : 0;
        if (prev !== undefined && cur > prev) {
          flash(bn.id);
        }
        browserNodeCalls.set(bn.id, cur);
      }
    }
  }

  function safeGatewayURL(raw) {
    if (typeof raw !== "string" || !raw) {
      return "";
    }
    try {
      const u = new URL(raw);
      const ok = u.protocol === "https:" || (location.protocol === "http:" && u.protocol === "http:");
      if (!ok || !u.host) {
        return "";
      }
      return u.origin;
    } catch (e) {
      return "";
    }
  }

  for (const el of document.querySelectorAll("[data-site-host]")) { // where other gateways enroll with this one
    el.textContent = location.host.replace(/^www\./, "");
  }

  function renderConstellation(view) {
    const list = $("constellation-list");
    const summary = $("constellation-summary");
    if (!list || !summary || !view || !Array.isArray(view.gateways)) {
      return;
    }
    const onlineGw = typeof view.online_gateways === "number" ? view.online_gateways : 0;
    const totalGw = typeof view.total_gateways === "number" ? view.total_gateways : view.gateways.length;
    const totalBoxes = typeof view.total_online_boxes === "number" ? view.total_online_boxes : 0;
    summary.textContent = onlineGw + " of " + totalGw + (totalGw === 1 ? " gateway" : " gateways") +
      " online · " + totalBoxes + (totalBoxes === 1 ? " box" : " boxes") + " serving across the constellation";

    const items = view.gateways.map((gw) => {
      const card = document.createElement("article");
      card.className = "constellation-card";
      card.dataset.gatewayId = gw.id || "";
      card.dataset.status = gw.status || "offline";

      const head = document.createElement("div");
      head.className = "constellation-head";
      const title = document.createElement("strong");
      const nameBdi = document.createElement("bdi");
      nameBdi.textContent = gw.name || gw.id || "Community Gateway";
      title.append(nameBdi);
      const pill = document.createElement("span");
      if (gw.self) {
        pill.className = "constellation-pill self";
        pill.textContent = "THIS GATEWAY";
      } else if (gw.status === "online") {
        pill.className = "constellation-pill online";
        pill.textContent = "ONLINE";
      } else {
        pill.className = "constellation-pill offline";
        pill.textContent = "OFFLINE";
      }
      head.append(title, pill);

      const sub = document.createElement("p");
      sub.className = "constellation-meta";
      const loc = typeof gw.location === "string" ? gw.location : ""; // bidi: shown below through place()
      if (loc) {
        sub.append(place(loc), " · ");
      }
      sub.append(gw.open_to_members ? "Open to local producers" : "Steward-curated membership");

      const counts = document.createElement("p");
      counts.className = "constellation-meta";
      const ob = typeof gw.online_boxes === "number" ? String(gw.online_boxes) : "–";
      const tb = typeof gw.total_boxes === "number" ? String(gw.total_boxes) : "–";
      const c24 = typeof gw.calls_24h === "number" ? num(gw.calls_24h) : "–";
      const t24 = typeof gw.tokens_24h === "number" ? num(gw.tokens_24h) : "–";
      counts.textContent = "Boxes: " + ob + " online / " + tb + " total · 24h: " + c24 + " calls · " + t24 + " tokens";

      const caps = document.createElement("p");
      caps.className = "constellation-meta";
      const capList = Array.isArray(gw.capabilities) && gw.capabilities.length ? gw.capabilities.join(", ") : "–";
      const modelList = Array.isArray(gw.models) && gw.models.length ? gw.models.slice(0, 4) : [];
      caps.append("Capabilities: " + capList);
      if (modelList.length) {
        const modBdi = document.createElement("bdi");
        modBdi.textContent = modelList.join(", ") + (gw.models.length > 4 ? " (+" + (gw.models.length - 4) + ")" : "");
        caps.append(" · Models: ", modBdi);
      }

      card.append(head, sub, counts, caps);

      const safeOrigin = safeGatewayURL(gw.public_url);
      if (safeOrigin) {
        const actions = document.createElement("div");
        actions.className = "constellation-actions";
        const visit = document.createElement("a");
        visit.className = "button";
        visit.href = safeOrigin + "/dashboard";
        visit.textContent = gw.self ? "Current dashboard" : "Visit gateway";
        if (!gw.self) {
          visit.target = "_blank";
          visit.rel = "noopener noreferrer";
        }
        const chat = document.createElement("a");
        chat.className = "button go";
        chat.href = safeOrigin + "/messenger";
        chat.textContent = "Open Messenger";
        if (!gw.self) {
          chat.target = "_blank";
          chat.rel = "noopener noreferrer";
        }
        actions.append(visit, chat);
        card.append(actions);
      }
      return card;
    });
    list.replaceChildren(...items);
  }

  async function pollConstellation() {
    const r = await call("GET", "/api/constellation");
    if (r.ok && r.data && Array.isArray(r.data.gateways)) {
      renderConstellation(r.data);
    }
  }

  const banterPoller = poller(pollBanter, 4000);
  const browserNodesPoller = poller(pollBrowserNodes, EVERY);
  const constellationPoller = poller(pollConstellation, 15000);

  statsPoller.start();
  boxesPoller.start();
  activityPoller.start();
  ledgerPoller.start();
  gatewayNamePoller.start();
  topPoller.start();
  banterPoller.start();
  browserNodesPoller.start();
  constellationPoller.start();
  CT.siteInfo();
}

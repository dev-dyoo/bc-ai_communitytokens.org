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
  const { $, num, BOX_RE, show, setText, say, announce, clock, secs, plural, errorOf, inWords, call, poller, keyOnClick, svgEl, place, isolated, who, served, tokensOf, eventText: recentText } = CT;
  const EVERY = 2000; // stats, boxes and activity
  const LEDGER_EVERY = 5000;
  const TOP_EVERY = 5000; // Top boxes, as often as the leaderboard page reads /api/leaderboard
  const TOP_ROWS = 5;
  const SITE_EVERY = 10000; // the gateway's name, which an admin can change while the page is open
  const CONSOLE_MAX = 200;
  const RECENT_MAX = 20;
  const PAGE = 50; // activity events per request
  // rests tells whether nothing may move now: the visitor paused all motion or takes none (frame.js).
  const rests = () => !window.CTFrame || window.CTFrame.rests();

  const finite = (v) => typeof v === "number" && Number.isFinite(v);
  // A figure the API did not give shows as a dash, never as 0 or a guess.
  const DASH = "–";
  const n = (v) => (finite(v) ? num(v) : DASH);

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
  // The windows that wait with words of their own. People online writes its words itself (renderPeople).
  const WAITING = new Map(["net-empty", "console-empty", "activity-empty", "load-empty", "top-empty"].map((id) => [$(id), $(id).textContent]));
  function showHealth() {
    const now = performance.now();
    const answered = LIVE_POLLS.every((name) => name in lastOK);
    const stale = failing.size > 0 ||
      LIVE_POLLS.some((name) => now - (name in lastOK ? lastOK[name] : since) > STALE_AFTER);
    const el = $("dash-status");
    setText(el, stale ? "Cannot reach the server. The figures may be out of date."
      : answered ? "Live: the figures refresh every 2 seconds." : "Waiting for the first figures.");
    el.classList.toggle("error", stale);
    el.classList.toggle("bad", stale);
    el.classList.toggle("on", answered && !stale);
    el.classList.toggle("off", !answered && !stale);
    $("main").classList.toggle("stale", stale); // the figures below the sign say so too
    // Nothing came yet and the gateway does not answer: a window that waits says that, and no other reason.
    for (const [line, words] of WAITING) {
      setText(line, stale && !answered ? "The gateway does not answer. This page keeps trying." : words);
    }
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

  // ---- Lists that a poll writes ----

  // arrange puts nodes into parent in their order. One that stands in its place already stays there, so the
  // focus, a selection and the scroll of a list outlive a refresh.
  function arrange(parent, nodes) {
    nodes.forEach((node, i) => {
      if (parent.children[i] !== node) {
        parent.insertBefore(node, parent.children[i] || null);
      }
    });
    while (parent.children.length > nodes.length) {
      parent.lastElementChild.remove();
    }
  }

  // roll keeps the elements of a list that a poll writes: write(items) takes them in their order, each by the
  // key that keyOf gives it. make(item) builds the element of an item, once, and gives {el, fill}; fill(item)
  // writes what the item says now, and runs only when that changed.
  function roll(parent, keyOf, make) {
    const kept = new Map(); // key -> {el, fill, said}
    return (items) => {
      const now = new Map();
      for (const item of items) {
        const key = keyOf(item);
        if (now.has(key)) {
          continue;
        }
        const entry = kept.get(key) || make(item);
        const says = JSON.stringify(item);
        if (entry.said !== says) {
          entry.said = says;
          entry.fill(item);
        }
        now.set(key, entry);
      }
      kept.clear();
      for (const [key, entry] of now) {
        kept.set(key, entry);
      }
      arrange(parent, [...now.values()].map((entry) => entry.el));
    };
  }

  // el is an element of a class with children, each a node or a text.
  function el(tag, cls, ...children) {
    const e = document.createElement(tag);
    if (cls) {
      e.className = cls;
    }
    e.append(...children);
    return e;
  }

  // ---- Community Stats and Network Throughput ----

  function stat(name, text) {
    for (const el of document.querySelectorAll('[data-stat="' + name + '"]')) {
      setText(el, text);
      el.classList.toggle("long", text.length > 10 && text.length < 13); // the sheet makes such a figure smaller
      el.classList.toggle("longest", text.length > 12);
    }
  }

  let lastThroughput = [];

  async function pollStats() {
    const r = await call("GET", "/api/stats");
    health("stats", r.ok && !!r.data);
    if (!r.ok || !r.data) {
      window.CTFrame.awake(null);
      return;
    }
    const s = r.data;
    window.CTFrame.awake(s.boxes_online); // the count in the taskbar is the one on the page
    stat("boxes_online", n(s.boxes_online));
    stat("boxes_total_text", finite(s.boxes_total) ? "of " + num(s.boxes_total) + " enrolled" : "");
    stat("browser_tabs_text", finite(s.browser_tabs_online) && finite(s.browser_tabs_all)
      ? "+ " + num(s.browser_tabs_online) + "/" + num(s.browser_tabs_all) + (s.browser_tabs_all === 1 ? " tab" : " tabs")
      : "");
    const bnSummary = $("dash-bn-summary");
    if (bnSummary && finite(s.browser_tabs_online) && finite(s.browser_tabs_all)) {
      setText(bnSummary, "Online now: " + num(s.browser_tabs_online) + " · Tabs added all time: " + num(s.browser_tabs_all));
    }
    stat("memory_gb_shared", finite(s.memory_gb_shared) ? num(s.memory_gb_shared) + " GB" : DASH);
    stat("memory_gb_total_text", finite(s.memory_gb_total) ? "of " + num(s.memory_gb_total) + " GB total" : "");
    stat("gpus_shared", n(s.gpus_shared));
    stat("gpus_total_text", finite(s.gpus_total) ? "of " + num(s.gpus_total) + " total" : "");
    stat("gpu_detail_text", finite(s.gpu_vram_gb_shared) && s.gpu_vram_gb_shared > 0 ? num(s.gpu_vram_gb_shared) + " GB VRAM" : "");
    stat("gpu_cores_text", finite(s.gpu_cores_shared) && s.gpu_cores_shared > 0 ? num(s.gpu_cores_shared) + " Apple cores" : "");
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
  const cardEls = new Map(); // box name -> {el, f, card, ctl, models, badges}, and its row (makeRow)

  async function pollBoxes() {
    const r = await call("GET", "/api/boxes");
    const err = $("cards-error");
    health("boxes", r.ok && Array.isArray(r.data));
    if (!r.ok || !Array.isArray(r.data)) {
      say(err, r.status !== 0 ? r.words || "The list did not load. The page keeps trying."
        : "Cannot reach the server. " + (firstCards ? "The page keeps trying." : "This list may be out of date."), true);
      show("cards-wait", false); // the error stands in its place
      renderPeople(null);
      for (const entry of cardEls.values()) { // the cards stay, without the people: they may have left
        delete entry.card.owner_status;
        show(entry.f.owner, false);
      }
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
    map.setBoxes(cards);
    renderLoad();
    renderPeople(cards);
    renderCards(cards);
    if (firstCards) {
      firstCards = false;
      scrollToCard(true);
    }
  }

  // The map of gateways, this one and its boxes first: network-map.js.
  const map = createNetworkMap({ safeGatewayURL });

  // pollGatewayName reads the gateway's name from /api/site. A failed read leaves the name as it was.
  let named = false;
  async function pollGatewayName() {
    let site = null;
    if (named) {
      const r = await call("GET", "/api/site");
      site = r.ok ? r.data || {} : null;
    } else {
      site = await CT.siteInfo(); // the page asks for its settings once, and this is among them
    }
    if (site) {
      named = true;
      const name = typeof site.gateway_name === "string" ? site.gateway_name : "";
      map.setName(name.length <= 40 ? name : "");
    }
  }

  // renderPeople lists the owners who share that they are here, online first and then by name, each
  // linked to their Hero Profile. The gateway leaves owner_status off every other card. list is null while
  // the cards do not load: an old list would say people are here who may have left.
  const writePeople = roll($("people"), (p) => p.box, () => {
    const name = document.createElement("bdi");
    const a = el("a", "", name);
    const status = span("mark", "");
    const li = el("li", "", el("span", "", "Owner of ", a), status);
    return {
      el: li,
      fill(p) {
        li.dataset.owner = p.status;
        a.href = "/hero/" + encodeURIComponent(p.box);
        setText(name, p.name);
        status.className = "mark " + (p.status === "online" ? "on" : "away");
        setText(status, p.status === "online" ? "Online" : "Away");
      },
    };
  });
  function renderPeople(list) {
    const here = (list || []).map((c) => ({ box: c.name, name: c.display_name || c.name, status: CTPresence.statusOf(c.owner_status) }))
      .filter((p) => p.status !== "")
      .sort((a, b) => (a.status === b.status ? a.name.localeCompare(b.name, "en-CA") : a.status === "online" ? -1 : 1));
    setText($("people-empty"), !list ? "The list is waiting for the server." : here.length === 0 ? "The list is empty right now. An owner shows here once they go online." : "");
    show("people-empty", here.length === 0);
    show("people", here.length > 0);
    const held = $("people").contains(document.activeElement) ? document.activeElement : null;
    writePeople(here);
    if (held && held !== document.activeElement && held.isConnected) { // its row moved in the list, and dropped the focus
      held.focus({ preventScroll: true });
    }
  }

  const writeLoad = roll($("loads"), (c) => c.name, (c) => {
    const meter = span("slots", "");
    meter.setAttribute("aria-hidden", "true");
    const text = span("load-text", "");
    const li = el("li", "", span("label", c.name), meter, text);
    li.dataset.box = c.name;
    return {
      el: li,
      fill(c) {
        const drawn = finite(c.slots) && c.slots > 0 && c.slots <= 16;
        show(meter, drawn);
        meter.replaceChildren(...Array.from({ length: drawn ? c.slots : 0 }, (_, i) => span(finite(c.in_flight) && i < c.in_flight ? "slot used" : "slot", "")));
        setText(text, finite(c.slots)
          ? n(c.in_flight) + " of " + num(c.slots) + " slots in use, " + n(c.queue) + " waiting"
          : n(c.in_flight) + " running, " + n(c.queue) + " waiting");
      },
    };
  });
  function renderLoad() {
    const online = cards.filter((c) => c.status === "online");
    show("load-empty", online.length === 0);
    show("loads", online.length > 0);
    writeLoad(online.map((c) => ({ name: c.name, slots: c.slots, in_flight: c.in_flight, queue: c.queue })));
  }

  // pollTop shows the first rows of the leaderboard's Top Contributors, in its order and with its
  // figures: the calls a box answered for consumers, then the tokens they served. Calls a producer
  // makes to their own box count on neither board. A failed read leaves the list as it was.
  const writeTop = roll($("tops"), (c) => c.box, (c) => {
    const rank = span("rank", "");
    const calls = span("", "");
    const li = el("li", "", rank, el("div", "", span("label", c.box), document.createElement("br"), calls));
    li.dataset.box = c.box;
    return {
      el: li,
      fill(c) {
        setText(rank, String(c.rank));
        setText(calls, plural(c.calls, "call", "calls") + ", " + plural(c.tokens, "token", "tokens"));
      },
    };
  });
  async function pollTop() {
    const r = await call("GET", "/api/leaderboard");
    if (!r.ok || !r.data || !Array.isArray(r.data.contributors)) {
      return;
    }
    const whole = (v) => Number.isInteger(v) && v >= 0;
    const rows = r.data.contributors
      .filter((c) => c && typeof c.box === "string" && BOX_RE.test(c.box) && whole(c.calls) && whole(c.tokens))
      .slice(0, TOP_ROWS);
    show("top-empty", rows.length === 0);
    show("tops", rows.length > 0);
    writeTop(rows.map((c, i) => ({ box: c.box, rank: i + 1, calls: c.calls, tokens: c.tokens })));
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
          map.flash(e.box);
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
          const t = tokensOf(e);
          p.append(["call finished", e.box, model, t === null ? "tokens not reported" : plural(t, "token", "tokens"),
            finite(e.tokens_per_second) ? num(e.tokens_per_second) + " tok/s" : ""].filter(Boolean).join(" "));
        } else if (e.status === CT.LEFT) {
          p.append(["caller stopped waiting", e.box, model].filter(Boolean).join(" "));
        } else {
          p.append(span("bad", ["call ended", e.box, model, "status " + e.status].filter(Boolean).join(" ")));
        }
        break;
      default:
        return null;
    }
    return p;
  }

  // The console follows new lines while its reader is at its end. A console behind another tab has no size and
  // some browsers forget where it stood, so the page keeps the place, and puts it back when its tab opens.
  const consoleBox = $("live-console");
  const NEAR_END = 48; // px, as in window-buttons.js
  const stood = { top: 0, end: true, shown: true };
  const nearEnd = () => consoleBox.scrollHeight - consoleBox.scrollTop - consoleBox.clientHeight < NEAR_END;
  function noteConsole() {
    if (consoleBox.clientHeight > 0) {
      stood.top = consoleBox.scrollTop;
      stood.end = nearEnd();
    }
  }
  consoleBox.addEventListener("scroll", noteConsole, { passive: true });
  document.addEventListener("click", noteConsole, true); // ahead of the button that hides it
  function standConsole() {
    const shown = consoleBox.clientHeight > 0;
    if (shown && !stood.shown) {
      consoleBox.scrollTop = stood.end ? consoleBox.scrollHeight : stood.top;
    } else if (shown && (stood.end || nearEnd())) {
      consoleBox.scrollTop = consoleBox.scrollHeight; // at its end it stays there, however much lower it became
    }
    stood.shown = shown;
  }

  function appendConsole(lines, jump) {
    const list = $("console-lines");
    const atEnd = consoleBox.clientHeight > 0 ? nearEnd() : stood.end;
    list.append(...lines);
    while (list.childElementCount > CONSOLE_MAX) {
      list.firstElementChild.remove();
    }
    show("console-empty", list.childElementCount === 0);
    if (lines.length && (jump || atEnd)) {
      consoleBox.scrollTo({ top: consoleBox.scrollHeight, behavior: jump || rests() ? "auto" : "smooth" });
    }
  }

  const writeRecent = roll($("activity"), (e) => e.id, (e) => {
    const li = document.createElement("li");
    li.dataset.kind = e.kind;
    const when = new Date(e.ts);
    const t = document.createElement("time");
    if (!isNaN(when)) {
      t.dateTime = e.ts;
      t.textContent = clock(when);
    }
    li.append(t, " ", el("span", "", ...recentText(e)));
    return { el: li, fill() {} }; // an event stays as it was
  });
  function renderRecent() {
    show("activity-empty", recent.length === 0);
    show("activity", recent.length > 0);
    writeRecent(recent.slice().reverse());
  }

  // ---- Compute you can use: the cards, with Try it and Chat ----

  // openPart brings the part of the page with this id in sight when it lies behind a tab, such as
  // #activity-window, where the home page leads, or in a window that is rolled up or closed. A link on this page
  // opens such a window by itself (window-buttons.js); an address that somebody opens does not.
  function openPart(id) {
    const part = id ? document.getElementById(id) : null;
    const leaf = part && part.closest("[data-leaf]");
    if (!leaf || !leaf.hidden) {
      return;
    }
    const [tabs, word] = leaf.dataset.leaf.split(":");
    document.querySelector('[data-tabs="' + tabs + '"] [data-show="' + word + '"]').click();
  }

  // bringBack shows the window that holds an element which has no size now.
  function bringBack(node) {
    const win = node.closest(".window");
    if (win && node.getClientRects().length === 0) {
      win.dispatchEvent(new CustomEvent("ct-window", { detail: "open" }));
    }
  }

  const fragment = () => {
    try {
      return decodeURIComponent(location.hash.slice(1));
    } catch (e) {
      return "";
    }
  };

  function goToPart() {
    const id = fragment();
    const part = id ? document.getElementById(id) : null;
    if (part && part.closest("[data-leaf]")) {
      openPart(id);
      bringBack(part);
      part.closest(".window").scrollIntoView({ block: "start", behavior: "instant" });
    }
  }

  // scrollToCard follows #<box> (the address the agent prints) to that box's card. A section of the
  // page with the same id wins, so a box name cannot take over the page's own links; an id inside a section,
  // which leads nowhere, gives way to the box of that name.
  let touched = false; // whether the visitor has moved on the page by hand
  for (const type of ["wheel", "touchstart", "pointerdown", "keydown"]) {
    window.addEventListener(type, () => {
      touched = true;
    }, { once: true, passive: true });
  }
  function scrollToCard(first) {
    const name = fragment();
    const own = document.getElementById(name);
    if (own && own.matches("section, main")) {
      if (first && !touched) { // the cards came in above the part that the address names, and moved it down
        own.scrollIntoView({ block: "start", behavior: "instant" });
      }
      return;
    }
    if (BOX_RE.test(name) && cardEls.has(name)) {
      goToBox(name);
    }
  }

  // The computer of a box on its card (ADR 0083): awake while it is online, and whoever stands beside it.
  function drawStage(entry, c) {
    const f = CT.figure(c);
    const strips = [c.status === "online" ? f.awake : f.asleep];
    if (f.character) {
      strips.push(f.character.strip);
    }
    const key = strips.join();
    if (key === entry.strips) {
      return;
    }
    entry.strips = key;
    entry.f.stage.replaceChildren(...strips.map((src) => {
      const img = el("img", "pet");
      img.loading = "lazy"; // and so are its badges: a card that is out of view loads none
      img.width = 96;
      img.height = 84;
      img.alt = "";
      img.src = src;
      return img;
    }));
  }

  function makeCard(name) {
    const el = $("card-template").content.firstElementChild.cloneNode(true);
    const f = {};
    window.CTFrame.rest([el]); // its computer stands still while nobody sees it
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
    f.invite.setAttribute("aria-label", "Invite a friend, as the owner of " + name);
    f.invite.href = "/hero/" + encodeURIComponent(name) + "#invite-a-friend";
    // Chat opens the site's messenger with this box chosen, where a visitor starts without a key. Its plain address
    // shows on hover; the key, when this page holds one, joins the fragment only as the link is followed.
    f.chat.href = "/messenger?box=" + encodeURIComponent(name);
    keyOnClick(f.chat, () => (consumerKey ? "/messenger?box=" + encodeURIComponent(name) + "#k=" + encodeURIComponent(consumerKey) : ""));
    const entry = { el: el, f: f, card: null, ctl: null, models: "", badges: "", stickers: "", strips: "" };
    el.hidden = true; // until it is the one in view
    makeRow(entry, name);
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

  // gpuOf is a GPU that stands beside the chip; "" for a Mac, whose chip has it, and for a card that reports none.
  const gpuOf = (h) => (typeof h.gpu === "string" && h.gpu !== h.chip && !CT.noGPU(h.gpu) ? h.gpu : "");

  // hardwareText begins with the GPU, which is what most calls run on. A Mac names its chip once.
  function hardwareText(h) {
    if (!h) {
      return "";
    }
    const parts = [];
    if (gpuOf(h)) {
      parts.push(gpuOf(h));
    }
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
    return parts;
  }

  // apart puts parts into an element, each in a <bdi> of its own: a name from somebody's computer can hold
  // letters that turn a line round, and then they turn nothing but themselves.
  function apart(node, parts, between) {
    if (node.textContent !== parts.join(between)) {
      node.replaceChildren(...parts.flatMap((p, i) => (i ? [between, place(p)] : [place(p)])));
    }
  }

  function engineText(e) {
    return e ? [e.name, e.version].filter(Boolean).map(String) : [];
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
    return parts;
  }

  // A badge's id and its images as the gateway gives them; anything else is left off the card.
  const BADGE_ID = /^[a-z0-9]+(-[a-z0-9]+)*$/;
  const BADGE_IMG = /^\/img\/badges\/[a-z0-9-]+(@2x)?\.png$/;

  // fillBadges shows a card's badges in award order at 88x31, the 2x image on dense screens, or
  // the first few and a link to the rest when the box holds many (CT.fewBadges). Each
  // is a link to its entry on /badges, which writes the box's name into the embed code, and its
  // name says the badge, its how_earned sentence and the day it was awarded.
  function fillBadges(ul, name, list) {
    const items = [];
    const few = CT.fewBadges((Array.isArray(list) ? list : []).filter((b) => b && BADGE_ID.test(b.id) && typeof b.label === "string" &&
      typeof b.how_earned === "string" && BADGE_IMG.test(b.image) && BADGE_IMG.test(b.image_2x)), CT.CARD_BADGES);
    for (const b of few.shown) {
      const day = CT.dayOf(b.awarded_at);
      const said = b.label + ". " + b.how_earned + (day ? " Awarded " + day + "." : "");
      const a = document.createElement("a");
      a.href = "/badges?box=" + encodeURIComponent(name) + "#" + b.id;
      a.setAttribute("aria-label", said);
      a.title = said;
      const img = document.createElement("img");
      img.loading = "lazy";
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
      img.loading = "lazy";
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
      li.append(place(md.name || ""));
      const d = modelDetail(md);
      if (d.length) {
        const detail = span("detail", "");
        apart(detail, d, ", ");
        li.append(" (", detail, ")");
      }
      items.push(li);
    }
    ul.replaceChildren(...items);
  }

  const orNone = (parts) => (parts.length ? parts : ["Not reported"]);

  function updateCard(entry, c) {
    const f = entry.f;
    entry.card = c;
    const state = CT.stateOf(c.status);
    entry.el.dataset.status = state;
    f.chat.classList.toggle("go", state === "online"); // lime while somebody would answer
    drawStage(entry, c);
    setText(f.title, c.display_name || c.name);
    f.profile.href = "/hero/" + encodeURIComponent(c.name);
    setText(f.box, c.name);
    setText(f.status, "Box: " + state);
    const owner = CTPresence.statusOf(c.owner_status);
    show(f.owner, owner !== "");
    f.owner.dataset.owner = owner;
    setText(f["owner-status"], owner ? "Owner: " + owner : "");
    setText(f.description, c.description || "");
    if (state === "online") {
      setText(f.seen, "");
    } else if (state === "paused") {
      const back = CT.backText(c.next_change);
      setText(f.seen, back && back + ".");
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
    apart(f.hardware, orNone(hardwareText(c.hardware)), ", ");
    apart(f.engine, orNone(engineText(c.engine)), " ");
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
    show(f["no-key"], !consumerKey); // one way to a key, or the form that uses it
    show(f.try, !!consumerKey);
    updateRow(entry, c);
  }

  // ---- One list of all computers, and one of them in view (ADR 0084) ----

  // On a wide screen the card of the picked box stands beside the list. On a narrow one it opens under its row,
  // and the page opens with the list alone, so that whoever looks for a box has the others at hand. Each card is
  // made once and stays in the page while it is out of view: a draft, a running answer and its Stop with it.
  const narrow = window.matchMedia("(max-width: 960px)");
  const rowList = $("cards-rows");
  const finder = { kind: "all", words: [], sort: "" };
  let inView = ""; // the box whose card is in view
  let byHand = false; // whether somebody picked it

  // The picture of each thing that a box can do. Text has a speech bubble of its own, drawn here.
  const KIND_ICONS = { "modality-images": "/img/icons/picture-24.png", "modality-audio": "/img/icons/sound-wave-24.png", "modality-video": "/img/icons/film-frame-24.png" };
  function kindIcon(s) {
    if (s.id === "modality-text") {
      const svg = svgEl("svg", { viewBox: "0 0 24 24", "aria-hidden": "true" }, "kind");
      svg.append(svgEl("path", { d: "M4 3h16v1h1v1h1v10h-1v1h-1v1h-9v1h-1v1H9v1H8v1H4v-1h1v-1h1v-2H4v-1H3v-1H2V5h1V4h1z", fill: "#000" }, ""),
        svgEl("path", { d: "M4 5h16v10H9v1H8v1H7v-2H4z", fill: "#fff" }, ""), svgEl("path", { d: "M6 9h2v2H6zM11 9h2v2h-2zM16 9h2v2h-2z", fill: "#000080" }, ""));
      return svg;
    }
    if (!KIND_ICONS[s.id]) {
      return "";
    }
    const img = el("img", "kind");
    img.width = 24;
    img.height = 24;
    img.alt = "";
    img.src = KIND_ICONS[s.id];
    return img;
  }

  const hidden = (text) => span("visually-hidden", text);

  function makeRow(entry, name) {
    const parts = { fig: span("row-fig", ""), title: document.createElement("bdi"), under: document.createElement("small"), can: span("row-can", ""), hardware: span("row-hw", ""), busy: span("row-busy", "") };
    parts.fig.setAttribute("aria-hidden", "true");
    const row = el("button", "row", parts.fig, el("span", "row-who", el("b", "", parts.title), hidden(", "), parts.under), parts.can, parts.hardware, parts.busy);
    row.type = "button";
    row.addEventListener("click", () => press(name));
    entry.row = row;
    entry.li = el("li", "", row);
    entry.li.dataset.box = name;
    entry.parts = parts;
    entry.said = "";
  }

  // shortHardware is the part that most calls run on, by the name people know it by.
  function shortHardware(h) {
    return String(gpuOf(h) || h.chip || "").replace(/NVIDIA (GeForce )?/g, "").replace(/ \(\d+ GB\)/g, "")
      .replace(/\((R|TM)\)/g, "").replace(/^\d+th Gen /, "").replace(/ CPU @ .*$/, "");
  }

  // memoryText is the memory that the models have there: a graphics card's own, added up as the gateway does for
  // the figure in Community Stats, or a Mac's. "" when the graphics card does not say how much it has: the memory
  // of the computer beside it would read as the card's.
  function memoryText(h) {
    const gpu = gpuOf(h);
    if (!gpu) {
      return h.memory_gb ? num(h.memory_gb) + " GB memory" : "";
    }
    let gb = 0;
    for (const entry of gpu.split(",")) {
      const [, many, each] = /^\s*(?:(\d+)\s*[\u00d7x]\s+)?.*\((\d+)\s*GB\)\s*$/i.exec(entry) || [];
      gb += each ? Number(many || 1) * Number(each) : 0;
    }
    return gb ? num(gb) + " GB VRAM" : "";
  }

  function updateRow(entry, c) {
    const stickers = CT.stickersOf(c);
    const h = c.hardware || {};
    const loc = typeof c.location === "string" ? c.location : ""; // bidi: shown below through place()
    const says = JSON.stringify([c.display_name, loc, c.status, stickers.map((s) => s.id), shortHardware(h), memoryText(h), c.in_flight, c.queue, entry.strips]);
    if (says === entry.said) {
      return;
    }
    entry.said = says;
    const p = entry.parts;
    p.fig.replaceChildren(...[...entry.f.stage.children].map((img) => {
      const small = img.cloneNode();
      small.className = "mini";
      return small;
    }));
    setText(p.title, c.display_name || c.name);
    const under = (c.display_name || c.name) === c.name ? [] : [c.name];
    p.under.replaceChildren(...under.concat(under.length && loc ? " · " : [], loc ? place(loc) : []));
    p.can.replaceChildren(hidden(", can do: "), ...stickers.flatMap((s, i) => {
      const kind = el("span", "", kindIcon(s), hidden((i ? ", " : "") + s.label));
      kind.title = s.alt;
      return [kind];
    }));
    p.hardware.replaceChildren(hidden(", "), place(shortHardware(h) || "Not reported"), ...(memoryText(h) ? [hidden(", "), el("small", "", memoryText(h))] : []));
    p.busy.replaceChildren(...(c.status === "online"
      ? [hidden(", online, "), span("mark on", n(c.in_flight) + " running"), hidden(", "), el("small", "", n(c.queue) + " waiting")]
      : [hidden(", "), span("mark " + CT.MARKS[CT.stateOf(c.status)], CT.STATES[CT.stateOf(c.status)])]));
  }

  const shownName = (c) => c.display_name || c.name;
  const busyness = (c) => (c.status === "online" ? (finite(c.in_flight) ? c.in_flight : 0) + (finite(c.queue) ? c.queue : 0) : -1);
  const SORTS = {
    name: (a, b) => shownName(a).localeCompare(shownName(b), "en-CA", { numeric: true }),
    can: (a, b) => CT.stickersOf(b).length - CT.stickersOf(a).length,
    hardware: (a, b) => {
      const [x, y] = [a, b].map((c) => shortHardware(c.hardware || {}));
      return Number(!x) - Number(!y) || x.localeCompare(y, "en-CA", { numeric: true }); // unknown ones last
    },
    busy: (a, b) => busyness(b) - busyness(a),
  };

  // fits tells whether a box belongs in the list now: by its tab, and by the words that somebody looks for.
  function fits(c) {
    if (finder.kind !== "all" && CT.stateOf(c.status) !== finder.kind) { // a paused box is under All alone
      return false;
    }
    const h = c.hardware || {};
    const text = [c.name, c.display_name, c.location, h.gpu, h.chip, ...(c.models || []).map((m) => m && m.name), ...CT.stickersOf(c).map((s) => s.label)].join(" ").toLowerCase(); // bidi: searched, never shown
    return finder.words.every((w) => text.includes(w));
  }

  // layRows puts the rows in their order, and hides those that do not fit. While a hand or the focus is in the
  // list, or a card is open under its row, a refresh leaves the rows where they stand, so that none moves away
  // under a press or a reader; a box that joins then goes last. asked: somebody sorted or searched, and the rows
  // follow at once.
  function layRows(asked) {
    const held = !asked && (rowList.contains(document.activeElement) || rowList.matches(":hover") || (narrow.matches && inView !== ""));
    let list = finder.sort ? cards.slice().sort(SORTS[finder.sort]) : cards;
    if (held) {
      const now = new Map(cards.map((c) => [c.name, c]));
      const stood = [...rowList.children].map((li) => now.get(li.dataset.box)).filter(Boolean);
      list = stood.concat(list.filter((c) => !stood.includes(c)));
    }
    for (const c of list) {
      const li = cardEls.get(c.name).li;
      if (!held || !li.isConnected) {
        li.hidden = !fits(c);
      }
    }
    const answer = inView ? cardEls.get(inView).f.answer : null;
    const read = answer ? answer.scrollTop : 0;
    arrange(rowList, list.map((c) => cardEls.get(c.name).li));
    if (answer && answer.scrollTop !== read) { // an element that moves in the page forgets where it stood
      answer.scrollTop = read;
    }
    const some = list.filter((c) => !cardEls.get(c.name).li.hidden).length;
    show("cards-none", some === 0);
    show(rowList, some > 0);
    const counted = (kind) => cards.filter((c) => CT.stateOf(c.status) === kind).length;
    for (const [kind, count] of [["all", cards.length], ["online", counted("online")], ["offline", counted("offline")]]) {
      setText($("cards-tabs").querySelector('[data-show="' + kind + '"] span'), num(count));
    }
    rove();
    return some;
  }

  // The list is one stop of Tab: the row that has the focus, else the one in view, else the first.
  function rove() {
    const rows = [...cardEls.values()].filter((e) => !e.li.hidden);
    const lead = rows.find((e) => e.row === document.activeElement) || rows.find((e) => e.li.dataset.box === inView) || cardEls.get(rowList.querySelector("li:not([hidden])")?.dataset.box);
    for (const e of cardEls.values()) {
      e.row.tabIndex = e === lead ? 0 : -1;
    }
  }

  // move puts a card into its row or beside the list, with the focus, the caret and the scroll it had.
  function move(entry, home) {
    if (entry.el.parentElement === home) {
      return;
    }
    const active = entry.el.contains(document.activeElement) ? document.activeElement : null;
    const caret = active && active === entry.f.prompt ? [active.selectionStart, active.selectionEnd] : null;
    const read = entry.f.answer.scrollTop;
    home.append(entry.el);
    entry.f.answer.scrollTop = read;
    if (active) {
      active.focus({ preventScroll: true });
      if (caret) {
        active.setSelectionRange(caret[0], caret[1]);
      }
    }
  }

  // tellLeft says that the box in view has left, where its card stood: beside the list, and over it on a narrow
  // screen. announce() says it to whoever hears the page.
  function tellLeft(text) {
    const note = $("cards-left");
    setText(note, text);
    if (text) {
      if (narrow.matches) {
        rowList.before(note);
      } else {
        $("cards-view").prepend(note);
      }
    }
  }

  // showOne brings the card of a box in view and takes the one before out of it; "" shows none.
  function showOne(name) {
    inView = name;
    for (const [key, entry] of cardEls) {
      const on = key === name;
      entry.el.hidden = !on;
      move(entry, on && narrow.matches ? entry.li : $("cards-view"));
      entry.row.toggleAttribute("aria-expanded", false);
      entry.row.toggleAttribute("aria-current", false);
      if (narrow.matches) {
        entry.row.setAttribute("aria-expanded", String(on));
      } else if (on) {
        entry.row.setAttribute("aria-current", "true");
      }
    }
    show("cards-view", !narrow.matches);
    rove();
  }

  // press is a press on a row: it brings its card in view, and on a narrow screen a second one puts it away. There
  // the card of a row above closes at the same time, so the page scrolls by as much and the row stays in place. A
  // row at the foot of the screen comes up, so that its card is in sight.
  function press(name) {
    const { row, el: card } = cardEls.get(name);
    byHand = true;
    tellLeft("");
    if (!narrow.matches) {
      showOne(name);
      if (card.getBoundingClientRect().top < 0) {
        $("cards").scrollIntoView({ block: "start", behavior: "instant" });
      }
      announce(isolated(shownName(cardEls.get(name).card)) + " is in view.");
      return;
    }
    const stood = row.getBoundingClientRect().top;
    showOne(inView === name ? "" : name);
    const box = row.closest(".window.is-max > .window-body") || document.scrollingElement;
    box.scrollBy({ top: row.parentElement.getBoundingClientRect().top - Math.max(0, stood), behavior: "instant" });
    if (inView && row.getBoundingClientRect().bottom > window.innerHeight * 0.4) {
      row.parentElement.scrollIntoView({ block: "start", behavior: rests() ? "instant" : "smooth" });
    }
  }

  // goToBox follows the address of a box, which wins over a tab or a search that hides its row.
  function goToBox(name) {
    const { li } = cardEls.get(name);
    if (li.hidden) {
      seek("all", "");
    }
    byHand = true;
    tellLeft("");
    showOne(name);
    bringBack($("cards"));
    if (narrow.matches) {
      li.scrollIntoView({ block: "start", behavior: "instant" });
    } else {
      $("compute-you-can-use").scrollIntoView({ block: "start", behavior: "instant" });
      rowList.scrollTop = li.offsetTop - (rowList.clientHeight - li.offsetHeight) / 2;
    }
  }

  // seek shows the boxes of a tab that hold each of the words, and says how many they are.
  let telling = 0;
  function seek(kind, words) {
    finder.kind = kind;
    finder.words = words.toLowerCase().split(/\s+/).filter(Boolean);
    if ($("cards-find").value !== words) {
      $("cards-find").value = words;
    }
    for (const b of $("cards-tabs").children) {
      b.setAttribute("aria-pressed", String(b.dataset.show === kind));
    }
    const some = layRows(true);
    window.clearTimeout(telling);
    telling = window.setTimeout(() => {
      setText($("cards-found"), finder.words.length || kind !== "all" ? "Showing " + num(some) + " of " + plural(cards.length, "box", "boxes") + "." : "");
    }, 500);
  }
  $("cards-find").addEventListener("input", (e) => seek(finder.kind, e.target.value));
  $("cards-tabs").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (b) {
      seek(b.dataset.show, $("cards-find").value);
    }
  });
  $("cards-none").querySelector("button").addEventListener("click", () => {
    seek("all", "");
    $("cards-find").focus({ preventScroll: true });
  });
  // A second press on a head goes back to the order of the gateway, online boxes first.
  $("cards-heads").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b) {
      return;
    }
    finder.sort = finder.sort === b.dataset.sort ? "" : b.dataset.sort;
    for (const other of $("cards-heads").children) {
      other.setAttribute("aria-pressed", String(other.dataset.sort === finder.sort));
    }
    layRows(true);
    rowList.scrollTop = 0;
  });
  rowList.addEventListener("keydown", (e) => {
    const rows = [...rowList.querySelectorAll(":scope > li:not([hidden]) > .row")];
    const at = rows.indexOf(e.target);
    const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: rows.length - 1 }[e.key];
    if (at < 0 || to === undefined || e.ctrlKey || e.metaKey || e.altKey) {
      return;
    }
    e.preventDefault();
    if (rows[to]) {
      rows[to].focus();
      rove();
    }
  });
  narrow.addEventListener("change", () => {
    if (narrow.matches && !byHand) {
      inView = "";
    }
    showOne(inView || (narrow.matches || !cards.length ? "" : cards[0].name));
  });

  function renderCards(list) {
    let changed = false;
    for (const c of list) {
      let entry = cardEls.get(c.name);
      if (!entry) {
        entry = makeCard(c.name);
        cardEls.set(c.name, entry);
        changed = true;
      }
      updateCard(entry, c);
    }
    const names = new Set(list.map((c) => c.name));
    let lost = false; // whether the focus was in what goes now
    let gone = ""; // the words for it when the one in view goes
    for (const [name, entry] of cardEls) {
      if (!names.has(name)) {
        if (entry.ctl) {
          entry.ctl.abort();
        }
        lost = lost || entry.li.contains(document.activeElement) || entry.el.contains(document.activeElement);
        if (name === inView) {
          gone = isolated(shownName(entry.card)) + " has left the list.";
          inView = "";
          byHand = false;
        }
        entry.el.remove();
        entry.li.remove();
        cardEls.delete(name);
        changed = true;
      }
    }
    if (!inView && !narrow.matches && list.length) {
      inView = list[0].name;
      changed = true;
    }
    if (changed) {
      showOne(inView);
    }
    if (gone) {
      tellLeft(gone);
      announce(gone + (inView ? " " + isolated(shownName(list[0])) + " is in view." : ""));
    }
    show("cards-wait", false);
    show("cards-empty", list.length === 0);
    show("cards-tools", list.length > 0);
    show("cards", list.length > 0);
    layRows();
    if (lost) {
      (rowList.querySelector('.row[tabindex="0"]') || $("cards-find")).focus({ preventScroll: true });
    }
  }

  async function tryIt(entry) {
    const f = entry.f;
    const card = entry.card;
    const prompt = f.prompt.value.trim();
    if (!prompt) {
      say(f.meta, "Type a prompt first.", true);
      f.prompt.focus();
      return;
    }
    const model = f.model.value;
    if (!model || !card || !card.api_base) {
      say(f.meta, "This box lists no model yet. Pick another one.", true);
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
        failure = inWords(errorOf(obj)) || "Something went wrong on this box. Try again, or pick another one.";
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
        failure = inWords(errorOf(data)) || "This box had a problem (" + res.status + "). Try again, or pick another one.";
      } else if ((res.headers.get("Content-Type") || "").includes("text/event-stream")) {
        await readStream(res, onEvent);
      } else {
        onEvent(await res.json());
      }
    } catch (e) {
      failure = ctl.signal.aborted ? "Stopped." : "This box did not answer. Try again, or pick another one.";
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

  // rowOf is an element for roll whose cells are made again only when its row changed.
  function rowOf(make) {
    const tr = document.createElement("tr");
    return { el: tr, fill: (item) => tr.replaceChildren(...make(item).children) };
  }

  // emptyRow stands for a table without rows.
  function emptyRow(text, columns) {
    const td = cell("td", text, "", "none");
    td.colSpan = columns;
    return el("tr", "", td);
  }

  function callRow(r) {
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
  }

  const writeTotals = roll($("totals-body"), (t) => t.box || "", () => rowOf((t) => (t.none ? emptyRow(t.none, 6) : totalsRow(t, t.box || "", "td"))));
  const writeAll = roll($("totals-foot"), () => "all", () => rowOf((t) => totalsRow(t, "All boxes", "th")));
  const writeCalls = roll($("rows-body"), (r) => (r.none ? "" : r.id || JSON.stringify(r)), () => rowOf((r) => (r.none ? emptyRow(r.none, 10) : callRow(r))));

  function renderLedger(d) {
    const totals = (d.totals && d.totals.boxes) || [];
    writeTotals(totals.length ? totals : [{ none: "Totals appear after the first call." }]);
    writeAll([(d.totals && d.totals.all) || {}]);
    const rows = d.rows || [];
    writeCalls(rows.length ? rows : [{ none: "Calls appear here as they happen." }]);
  }

  async function pollLedger() {
    const r = await call("GET", "/api/ledger?limit=50");
    const err = $("ledger-error");
    if (!r.ok || !r.data) {
      say(err, r.status === 0 ? "Cannot reach the server. The ledger may be out of date." : r.words || "The ledger did not load. The page keeps trying.", true);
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
        say(note, "Cannot reach the server, so the report is not ready. Try again in a minute.", true);
        return;
      }
      const now = new Date();
      const rawBoxes = boxesR.ok && Array.isArray(boxesR.data)
        ? boxesR.data.filter((c) => c && typeof c.name === "string" && BOX_RE.test(c.name) && !c.test)
        : null;
      for (const box of rawBoxes || []) {
        delete box.owner_status; // a person's status is for now alone, so no saved file holds it
      }
      const rawRows = ledgerR.ok && ledgerR.data && Array.isArray(ledgerR.data.rows)
        ? ledgerR.data.rows.filter((r) => r && !r.test)
        : [];
      const rows = rawRows.map(sanitizeLedgerRow);
      const report = {
        schema_version: 1,
        generated_at: now.toISOString(),
        gateway_name: map.name(),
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
  window.addEventListener("resize", () => { // the frame sends one when a tab opens or a window changes, too
    standConsole();
    window.cancelAnimationFrame(resizing);
    resizing = window.requestAnimationFrame(() => {
      map.resize();
      renderThroughput();
    });
  });
  // A link to a part behind a tab opens the tab before the browser goes there.
  document.addEventListener("click", (e) => {
    const a = e.target instanceof Element ? e.target.closest('a[href^="#"]') : null;
    if (a) {
      openPart(a.hash.slice(1));
    }
  });
  // A key pasted into the address of an open dashboard arrives as a fragment change.
  window.addEventListener("hashchange", () => {
    const key = takeKey();
    if (!key) {
      if (!takeVouch()) {
        goToPart();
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
    "unknown box": "That name matches no box on the network. Check it on the card of the box.",
    "invalid box name": "A box name has 3 to 32 lowercase letters, digits and hyphens. Check it and try again.",
    "key is disabled": "That key is turned off. Ask its holder for the label of a new one.",
    "vouch not found": "Your box has not vouched for that, so there is nothing to revoke.",
  };
  const vouchKind = () => ($("vouch-kind-box").checked ? "box" : "key");
  const refusal = (r) => VOUCH_REFUSALS[r.message] || r.words || "That did not go through. Try again in a minute.";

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
    const back = vw.opener && vw.opener.getClientRects().length > 0 ? vw.opener : $("vouch-open"); // its card may be out of view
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
      const b = el("button", "btn sm");
      b.type = "button";
      b.textContent = "Revoke";
      b.setAttribute("aria-label", "Revoke your vouch for " + kind + " " + name);
      b.addEventListener("click", async () => {
        await sendVouch(true, kind, name);
        if (!vw.win.contains(document.activeElement)) {
          $("vouch-mine-load").focus();
        }
      });
      return el("li", "", span("", (kind === "box" ? "Box " : "Key ") + name), " ", b);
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
  if (!takeVouch()) {
    goToPart();
  }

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

  const browserNodeCalls = new Map();

  const writeTabs = roll($("dash-bn-list"), (bn) => bn.id, (bn) => {
    const name = document.createElement("bdi");
    const title = el("strong", "", name);
    const pill = span("mark", "");
    const trust = el("p", "bn-card-trust");
    const meta = el("p", "bn-card-meta");
    const apiCode = document.createElement("code");
    const chat = el("a", "btn sm", "Chat in Messenger");
    chat.href = "/messenger?tab=" + encodeURIComponent(bn.id);
    const card = el("article", "bn-card sunk", el("div", "bn-card-head", title, pill), trust, meta, el("p", "bn-card-meta", "API: ", apiCode), el("div", "acts", chat));
    return {
      el: card,
      fill(bn) {
        setText(name, bn.display_name || bn.id);
        pill.className = "mark " + (bn.busy ? "away" : "tab");
        setText(pill, bn.busy ? "SERVING (1/1)" : "WASM TAB");
        const vouchers = Array.isArray(bn.vouched_by) && bn.vouched_by.length ? [" · Voucher: ", place(bn.vouched_by.join(", "))] : [];
        trust.replaceChildren(place(bn.trust_label || "Vouched browser tab"), ...vouchers);
        meta.replaceChildren("Model: ", place(bn.model || "wasm"), " · ", place(bn.engine || "WebAssembly"), " · Calls: " + n(bn.calls_served) + " · Tokens: " + n(bn.tokens_served));
        setText(apiCode, bn.api_base || (location.origin + "/api/browser-nodes/" + encodeURIComponent(bn.id) + "/v1"));
      },
    };
  });
  function renderBrowserNodes(nodes) {
    show("dash-bn-empty", nodes.length === 0);
    show("dash-bn-list", nodes.length > 0);
    writeTabs(nodes);
  }

  async function pollBrowserNodes() {
    const r = await call("GET", "/api/browser-nodes");
    if (r.ok && Array.isArray(r.data)) {
      const browserNodes = r.data.filter((bn) => bn && typeof bn.id === "string" && bn.id.startsWith("tab-"));
      renderBrowserNodes(browserNodes);
      map.setTabs(browserNodes);
      for (const bn of browserNodes) {
        const prev = browserNodeCalls.get(bn.id);
        const cur = typeof bn.calls_served === "number" ? bn.calls_served : 0;
        if (prev !== undefined && cur > prev) {
          map.flash(bn.id);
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

  const writeGateways = roll($("constellation-list"), (gw) => gw.id || gw.public_url || gw.name || "", (gw) => {
    const name = document.createElement("bdi");
    const pill = span("mark", "");
    const sub = el("p", "constellation-meta");
    const boxes = el("p", "constellation-meta");
    const day = el("p", "constellation-meta");
    const caps = el("p", "constellation-meta");
    const modelNames = document.createElement("bdi");
    const models = el("p", "constellation-meta", "Models: ", modelNames);
    const visit = el("a", "btn sm", gw.self ? "Current dashboard" : "Visit gateway");
    const chat = el("a", "btn sm", "Open Messenger");
    if (!gw.self) {
      for (const a of [visit, chat]) {
        a.target = "_blank";
        a.rel = "noopener noreferrer";
      }
    }
    const actions = el("div", "constellation-actions", visit, chat);
    const card = el("article", "constellation-card sunk", el("div", "constellation-head", el("h3", "", name), pill), sub, boxes, day, caps, models, actions);
    card.dataset.gatewayId = gw.id || "";
    return {
      el: card,
      fill(gw) {
        const online = gw.self || gw.status === "online";
        card.dataset.status = gw.status || "offline";
        setText(name, gw.name || gw.id || "Community Gateway");
        pill.className = "constellation-pill mark " + (online ? "on" : "off");
        setText(pill, gw.self ? "This gateway" : online ? "ONLINE" : "OFFLINE");
        const loc = typeof gw.location === "string" ? gw.location : ""; // bidi: shown below through place()
        sub.replaceChildren(...(loc ? [place(loc), " · "] : []), gw.open_to_members ? "Open to new computers" : "Members chosen by its steward");
        setText(boxes, "Boxes: " + n(gw.online_boxes) + " online / " + n(gw.total_boxes) + " total");
        setText(day, "24h: " + n(gw.calls_24h) + " calls · " + n(gw.tokens_24h) + " tokens");
        setText(caps, "Capabilities: " + (Array.isArray(gw.capabilities) && gw.capabilities.length ? gw.capabilities.join(", ") : "–"));
        const list = Array.isArray(gw.models) ? gw.models : [];
        show(models, list.length > 0);
        setText(modelNames, list.slice(0, 4).join(", ") + (list.length > 4 ? " (+" + (list.length - 4) + ")" : ""));
        const origin = safeGatewayURL(gw.public_url);
        show(actions, origin !== "");
        visit.href = origin + "/dashboard";
        chat.href = origin + "/messenger";
      },
    };
  });

  let gatewaysCame = false; // a failed read after the first leaves the list as it was
  function renderConstellation(view) {
    gatewaysCame = true;
    const online = finite(view.online_gateways) ? num(view.online_gateways) : DASH;
    const total = finite(view.total_gateways) ? view.total_gateways : view.gateways.length;
    setText($("constellation-summary"), online + " of " + plural(total, "gateway", "gateways") + " online · " +
      (finite(view.total_online_boxes) ? plural(view.total_online_boxes, "box", "boxes") : DASH + " boxes") + " serving across the constellation");
    show("constellation-empty", view.gateways.length === 0);
    writeGateways(view.gateways.filter((gw) => gw && typeof gw === "object"));
  }

  async function pollConstellation() {
    const r = await call("GET", "/api/constellation");
    if (r.ok && r.data && Array.isArray(r.data.gateways)) {
      renderConstellation(r.data);
      map.setGateways(r.data.gateways);
    } else if (!gatewaysCame) {
      setText($("constellation-summary"), "The gateways did not load. The page keeps trying.");
      setText($("constellation-empty").querySelector("span"), "The gateway does not answer. This page keeps trying.");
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
}

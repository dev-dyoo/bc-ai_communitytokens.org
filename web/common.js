// Community Tokens: helpers both pages share. Every value from the API goes into the page as
// text (textContent); secrets live in script memory and leave it in API headers, and a consumer
// key also in the fragment of a link the person follows (keyOnClick).
"use strict";

window.CT = (function () {
  const $ = (id) => document.getElementById(id);
  const numFmt = new Intl.NumberFormat("en-CA");
  const num = (n) => numFmt.format(n);
  const BOX_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;
  // A Stripe payment link, as the gateway's --donate-url accepts it.
  const DONATE_RE = /^https:\/\/(buy|donate)\.stripe\.com\/[A-Za-z0-9_\/-]+$/;

  function show(el, on) {
    (typeof el === "string" ? $(el) : el).hidden = !on;
  }

  // setText writes text only when it changed, so a refresh keeps a selection someone is copying.
  function setText(el, text) {
    if (el.textContent !== text) {
      el.textContent = text;
    }
  }

  // say writes a message, only when it changed; an error shows in the error colour.
  function say(el, text, isError) {
    setText(el, text);
    el.classList.toggle("error", !!isError);
  }

  function announce(msg) {
    const a = $("announce");
    a.textContent = "";
    window.setTimeout(() => {
      a.textContent = msg;
    }, 60);
  }

  function clock(d) {
    return d.toLocaleTimeString("en-CA", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
  }

  // stateOf is a box's status as the pages show it: online, paused (connected, and it takes no new work), or
  // offline for anything else. STATES has the word for each, and MARKS the look of its mark.
  const STATES = { online: "Online", paused: "Paused", offline: "Offline" };
  const MARKS = { online: "on", paused: "away", offline: "off" };
  const stateOf = (status) => (Object.hasOwn(STATES, String(status)) ? status : "offline");

  // backText is when a paused box is back, from its next_change: "Back at 18:00" in the reader's own
  // time, "Back on 2026-12-28 at 08:00" when that is another day, "" when the box gave no time.
  // messenger.js, which loads without this file, words it the same way.
  function backText(next) {
    const at = new Date(next || "");
    if (Number.isNaN(at.getTime())) {
      return "";
    }
    const day = at.toDateString() === new Date().toDateString() ? "" : "on " + at.toLocaleDateString("en-CA") + " ";
    return "Back " + day + "at " + at.toLocaleTimeString("en-CA", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  }

  // dayOf is a moment as the day it was in Vancouver, "" for none. The rules of the badges count those days (ADR
  // 0098). British Columbia keeps UTC-7 all year since 2026, which an older browser does not know of its zone.
  function dayOf(ts) {
    const d = new Date(ts);
    return typeof ts === "string" && !isNaN(d) ? d.toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric", timeZone: "Etc/GMT+7" }) : "";
  }

  function secs(ms) {
    return (ms / 1000).toFixed(2) + " s";
  }

  function plural(n, one, many) {
    return num(n) + " " + (n === 1 ? one : many);
  }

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

  // svgEl makes an element of a drawing. Each page that draws has an <svg> to take the namespace from.
  function svgEl(tag, attrs, cls) {
    const el = document.createElementNS(document.querySelector("svg").namespaceURI, tag);
    for (const k of Object.keys(attrs || {})) {
      el.setAttribute(k, String(attrs[k]));
    }
    if (cls) {
      el.setAttribute("class", cls);
    }
    return el;
  }

  function errorOf(data) {
    return data && data.error && typeof data.error.message === "string" ? data.error.message : "";
  }

  // SAID has the gateway's short answers, which programs read as they are (docs/web-apps.md), and what a page says
  // to somebody instead: what happened, and what to do next (docs/voice.md). The first that fits counts.
  const SAID = [
    ["internal error", "Something went wrong on our side. Try again in a minute."],
    ["rate limit exceeded", "That was a lot of tries in a short time. Wait a minute and try again."],
    ["rate limit", "This key has used its calls for this minute or for today. Wait a minute and try again, or come back tomorrow."],
    ["invalid key", "We do not know this key. Check that you copied all of it, and try again."],
    ["invalid owner key", "This owner key does not fit the box. Check the key and the name of the box, and try again."],
    ["invalid invite: an invite code is required for a new box", "This name is new here, so it takes an invite code. To bring back a box of yours, check its name."],
    ["invalid invite", "This gateway does not know this invite code. A code works only on the gateway that made it: check the code, and which gateway sent it."],
    ["invite already used", "This invite code has already let a computer in. Each works once, so ask for a new one."],
    ["this takes the owner key of the box it names", "This owner key does not fit the box. Check the key and the name of the box, and try again."],
    ["box name is taken", "This name is taken. If the box is yours, check its owner key. Otherwise choose another name."],
    ["box name is reserved", "The site keeps this name for itself. Choose another one."],
    ["this name is kept for the site's own team", "We keep this name for our own team. Choose another one."],
    ["box is disabled", "This box is switched off on the network. Message the Sysop to find out why."],
    ["owner key is disabled", "This owner key is switched off. Message the Sysop to find out why."],
    ["location must be at most 40 characters of letters, spaces, hyphens, apostrophes and periods", "A place takes letters, spaces, hyphens, apostrophes and periods, 40 at most."],
    ["too many re-enrollment starts for this owner key", "That was a lot of starts with this owner key. Try again later."],
    ["confirmation code does not match", "This code differs from the one in your terminal. Check it there, and type it again."],
    ["enrollment code expired", "This code has expired. Press Start again for a new one."],
    ["unknown enrollment code", "This code has expired. Press Start again for a new one."],
    ["enrollment code expired or already confirmed", "This code has expired or was used. Press Start again for a new one."],
    ["this owner key can only edit ", "This owner key belongs to another box. Paste the owner key of this one."],
    ["box offline", "This computer is offline now. Try again later, or pick another one."],
    ["box paused", "This computer is paused and takes no new questions now. Try again later, or pick another one."],
    ["box busy", "This computer is busy with other questions. Try again in a minute, or pick another one."],
    ["box went offline", "This computer went offline before the answer was done. Try again, or pick another one."],
    ["box timed out", "This computer took too long to answer. Try again, or pick another one."],
    ["browser node is not online", "This shared tab has closed. Pick another computer."],
    ["browser node is no longer vouched", "This shared tab has left the network. Pick another computer."],
    ["browser node is busy (1 slot)", "This shared tab is busy with another question. Try again in a minute, or pick another computer."],
    ["no online browser node available", "Every shared tab is closed or busy now. Try again in a minute, or pick another computer."],
    ["no online box available", "The computers online now cannot do this. Try again later."],
    ["unknown box", "We found no computer with this name. Check the name and try again."],
    ["no online box available for ", "The computers online now cannot do this. Try again later."],
    ["no online box currently supports ", "The computers online now cannot do this. Try again later."],
    ["no online box serving model", "The computers online now do not have this model. Pick another model, or auto."],
    ["request too large", "This is too much for one message. Make it shorter, or send a smaller file."],
    ["room not found or expired", "This room has closed, or its code has a typo. Check the code, or start a new room."],
    ["slow down between room messages", "That was quick. Wait a moment, and send it again."],
    ["sharing a browser tab requires a peer-vouched key or a box owner key", "This key has no vouch yet. Ask somebody who shares a box to vouch for it, or use a box's owner key."],
    ["browser node pool is full", "Every place for a shared tab is taken now. Try again later."],
    ["too many pending browser node sessions", "Many tabs are joining right now. Try again in a minute."],
  ];

  // said is a message of the gateway in the words of the site, "" for one that is not on the list.
  function said(message) {
    if (message.startsWith("confirmation code does not match:")) { // the fifth ends the command
      return "That was the fifth code that did not match, so this command has ended. Press Start again for a new one.";
    }
    const known = SAID.find(([short]) => message === short || message.startsWith(short.endsWith(" ") ? short : short + ":"));
    return known ? known[1] : "";
  }

  // inWords is what a page shows of any message: the words of the site, or the message itself as sentences.
  function inWords(message) {
    if (!message || said(message)) {
      return message && said(message);
    }
    const s = message.replace(/^([^:.]*): (\S)/, (_, a, b) => a + ". " + b.toUpperCase());
    return s.charAt(0).toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? "" : ".");
  }

  // A read that has not finished by then counts as failed, so a stalled connection cannot leave a
  // page showing old figures as current. Writes (enrollment, keys) are never cut short.
  const GET_TIMEOUT = 5000;
  const late = (e) => !!e && (e.name === "TimeoutError" || e.name === "AbortError");
  const LATE = "The server did not answer in time. Check the connection and try again.";
  const AWAY = "Cannot reach the server. Check the connection and try again.";

  // What the page asked for ahead of its scripts (Early in frame.go), each for the first call to that address. Safari's
  // engine hands such an answer only to a call without CORS and without a cache mode; the gateway forbids keeping any
  // answer, so none is an old one. When a tab that waited in the background shows, what is left is out of date.
  const early = new Set(Array.from(document.querySelectorAll('link[rel="preload"][as="fetch"]'), (l) => l.getAttribute("href")));
  document.addEventListener("visibilitychange", () => early.clear());

  // call sends one request to the site's own API and returns {ok, status, data, message, words}: words is the message for
  // whoever reads the page. A status
  // of 0 means the server could not be reached or did not answer in time. date is the server's clock
  // when it answered, in ms, NaN when the answer lacks one.
  async function call(method, path, opts) {
    const o = opts || {};
    const init = { method: method, headers: Object.assign({}, o.headers), cache: "no-store" };
    if (o.body !== undefined) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(o.body);
    }
    if (method === "GET" && !o.headers && early.delete(path)) {
      Object.assign(init, { mode: "no-cors", credentials: "include", cache: "default" });
    }
    if (method === "GET" && typeof AbortSignal.timeout === "function") {
      init.signal = AbortSignal.timeout(GET_TIMEOUT);
    }
    let res;
    try {
      res = await fetch(path, init);
    } catch (e) {
      return { ok: false, status: 0, data: null, message: late(e) ? LATE : AWAY, words: late(e) ? LATE : AWAY, retryAfter: "", date: NaN };
    }
    const date = Date.parse((res.headers && res.headers.get("Date")) || "");
    const retryAfter = res.headers ? res.headers.get("Retry-After") || "" : "";
    let data = null;
    try {
      data = await res.json(); // the same signal bounds the body
    } catch (e) {
      if (late(e)) {
        return { ok: false, status: 0, data: null, message: LATE, words: LATE, retryAfter: "", date: date };
      }
      data = null;
    }
    let message = errorOf(data);
    if (!res.ok && !message) {
      message = "The server had a problem (" + res.status + "). Try again in a minute.";
    }
    return { ok: res.ok, status: res.status, data: data, message: message, words: inWords(message), retryAfter: retryAfter, date: date };
  }

  // visit counts that something happened on the page, by a name from the list in visits.js. It goes nowhere
  // on a gateway that counts no visits.
  function visit(name) {
    document.dispatchEvent(new CustomEvent("ct-visit", { detail: name }));
  }

  // poller runs fn every `every` ms, one call at a time, and sleeps while the tab is hidden.
  const pollers = [];
  function poller(fn, every) {
    let timer = 0;
    let running = false;
    let active = false;
    async function tick() {
      timer = 0;
      if (!active || document.hidden) {
        return;
      }
      running = true;
      try {
        await fn();
      } catch (e) {
        // a failed refresh shows on the next one; the loop keeps going
      } finally {
        running = false;
      }
      if (active && !document.hidden && !timer) {
        timer = window.setTimeout(tick, every);
      }
    }
    const p = {
      start() {
        active = true;
        if (!timer && !running) {
          tick();
        }
      },
      stop() {
        active = false;
        window.clearTimeout(timer);
        timer = 0;
      },
      sleep() {
        window.clearTimeout(timer);
        timer = 0;
      },
      wake() {
        if (active && !timer && !running) {
          tick();
        }
      },
      now() {
        if (active && !running) {
          window.clearTimeout(timer);
          tick();
        }
      },
    };
    pollers.push(p);
    return p;
  }

  document.addEventListener("visibilitychange", () => {
    for (const p of pollers) {
      if (document.hidden) {
        p.sleep();
      } else {
        p.wake();
      }
    }
  });

  // ---- The activity journal's events in words, for the dashboard and the home page (ADR 0075) ----

  const finite = (v) => typeof v === "number" && Number.isFinite(v);

  // who is the box name, and " · <location>" when one was declared.
  function who(e) {
    const parts = [document.createTextNode(typeof e.box === "string" ? e.box : "")];
    const loc = typeof e.location === "string" ? e.location : ""; // bidi: shown below through place()
    if (loc) {
      parts.push(document.createTextNode(" · "), place(loc));
    }
    return parts;
  }

  // served tells whether a call's event is of one a box answered.
  function served(e) {
    return e.status >= 200 && e.status < 300;
  }

  // tokensOf is a call's tokens as the engine reported them, null without its report.
  function tokensOf(e) {
    return finite(e.prompt_tokens) && finite(e.completion_tokens) ? e.prompt_tokens + e.completion_tokens : null;
  }

  // LEFT is the status of a call whose caller stopped waiting before the answer. The computer did
  // nothing wrong: a program that asks a second one, say, leaves the first.
  const LEFT = 499;

  // eventText is an event's words, as nodes and texts, or null for an event that has none.
  function eventText(e) {
    if (typeof e.box !== "string") {
      return null;
    }
    switch (e.kind) {
      case "box_online":
        return [...who(e), " came online"];
      case "box_offline":
        return [...who(e), " went offline"];
      case "call": {
        if (e.status === LEFT) {
          return ["A caller stopped waiting for " + e.box];
        }
        if (!served(e)) {
          const bad = document.createElement("span");
          bad.className = "bad";
          bad.textContent = "A call to " + e.box + " ended with status " + e.status;
          return [bad];
        }
        const t = tokensOf(e);
        return [e.box + (t === null ? " served a call; its engine reported no token counts" : " served " + plural(t, "token", "tokens"))];
      }
      case "badge_awarded":
        return typeof e.label === "string" && e.label ? [e.box + " received the " + e.label + " badge"] : null;
    }
    return null;
  }

  // callsText is the words for the calls one box answered, taken together, in five parts of which the
  // first, the third and the fifth are who, how many and how much. The tokens are the sum of the engine's
  // reports, and the words say when some calls had none.
  function callsText(calls) {
    const reports = calls.map(tokensOf).filter((t) => t !== null);
    let tokens = "tokens not reported";
    if (reports.length > 0) {
      tokens = plural(reports.reduce((a, b) => a + b), "token", "tokens") +
        (reports.length < calls.length ? " reported for " + num(reports.length) + " of them" : "");
    }
    return [calls[0].box, " answered ", plural(calls.length, "call", "calls"), ", ", tokens];
  }

  // secrets holds values shown masked, by the id of the element that shows them. Copy reads
  // the value from here, so copying never reveals it on the screen.
  const secrets = new Map();

  // A masked secret shows its prefix and a dot for each character after it.
  function masked(value) {
    const cut = value.indexOf("_") + 1;
    return value.slice(0, cut) + "•".repeat(value.length - cut);
  }

  function setSecret(id, value) {
    secrets.set(id, value);
    revealSecret(id, false);
  }

  // setSecretText stores secretText for Copy while displaying displayText on screen.
  function setSecretText(id, secretText, displayText) {
    secrets.set(id, secretText);
    setText($(id), displayText);
  }

  function forgetSecret(id) {
    secrets.delete(id);
    revealSecret(id, false);
    for (const b of document.querySelectorAll("button.copy")) {
      if (b.dataset.copy === id) {
        copyLabel(b, "Copy", "", true);
      }
    }
  }

  function revealSecret(id, on) {
    const value = secrets.get(id) || "";
    $(id).textContent = on ? value : masked(value);
    const btn = document.querySelector('[aria-controls="' + id + '"]');
    if (btn) {
      btn.setAttribute("aria-pressed", on ? "true" : "false");
      btn.textContent = on ? "Hide" : "Show";
    }
  }

  // copyLabel sets a Copy button's label and says msg to a screen reader. The label goes back to
  // the button's data-idle text, or Copy, after 2 seconds unless keep is set.
  const copyTimers = new WeakMap();
  function copyLabel(btn, label, msg, keep) {
    window.clearTimeout(copyTimers.get(btn));
    btn.textContent = label;
    if (msg) {
      announce(msg);
    }
    if (!keep) {
      copyTimers.set(btn, window.setTimeout(() => {
        btn.textContent = btn.dataset.idle || "Copy";
      }, 2000));
    }
  }

  // Copy buttons copy the text of the element their data-copy names. A masked secret goes only
  // to the clipboard: when the browser refuses the write (the page lost focus, a permission was
  // denied), the secret stays masked and unselected, and the button says "Not copied" until it is
  // pressed again, since a projector may be showing the page. Show stays the person's own choice.
  document.addEventListener("click", (ev) => {
    const btn = ev.target instanceof Element ? ev.target.closest("button.copy") : null;
    if (!btn || !btn.dataset.copy) {
      return;
    }
    const src = $(btn.dataset.copy);
    if (!src) {
      return;
    }
    const secret = secrets.has(src.id);
    const text = secret ? secrets.get(src.id) : src.textContent;
    const done = (ok) => {
      copyLabel(btn, ok ? "Copied" : "Selected", ok ? "Copied." : "Selected. Copy it with your keyboard.", false);
    };
    const select = () => {
      if (secret) {
        copyLabel(btn, "Not copied", "Not copied: the browser refused the clipboard. To copy it by hand, press Show first.", true);
        return;
      }
      const range = document.createRange();
      range.selectNodeContents(src);
      const sel = window.getSelection();
      sel.removeAllRanges();
      sel.addRange(range);
      done(false);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(() => done(true), select);
    } else {
      select();
    }
  });

  // keyOnClick gives a link its key only while it is followed (click, middle click, Enter): the
  // link shows its plain address on hover and in the status bar, and the page it opens takes the
  // key from the fragment and removes it from the address bar. The browser's history keeps the
  // keyed address it opened. keyed() returns the address with the key, or "". The
  // plain address is plain() when given, else the link's address as it stands now, taken once; it
  // is never read back from the link, which may hold the keyed address for that moment.
  function keyOnClick(a, keyed, plain) {
    const first = a.getAttribute("href");
    const plainHref = typeof plain === "function" ? plain : () => first;
    const follow = () => {
      const href = keyed();
      if (!href) {
        return;
      }
      a.setAttribute("href", href);
      window.setTimeout(() => a.setAttribute("href", plainHref()), 0);
    };
    a.addEventListener("click", follow);
    a.addEventListener("auxclick", follow);
  }

  // siteInfo asks once for the site's settings and shows the Stripe links only when a payment link
  // is set. Without one, or when the settings do not load, the donation page shows its email line.
  // It also fills the key form's rate line with the limits the gateway enforces, and leaves the line
  // hidden when the settings do not load or lack them. It returns the settings, or null.
  // The frame asks for them on every page, and some pages do too, so whoever asks gets the one answer. After a
  // read that failed the next caller asks again.
  let settings = null;
  function siteInfo() {
    settings = settings || readSiteInfo().then((s) => {
      if (!s) {
        settings = null;
      }
      return s;
    });
    return settings;
  }

  async function readSiteInfo() {
    const r = await call("GET", "/api/site");
    rateLine(r.ok && r.data ? r.data.rate_per_minute : undefined, r.ok && r.data ? r.data.rate_per_day : undefined);
    const link = r.ok && r.data && typeof r.data.donate_url === "string" ? r.data.donate_url : "";
    if (!DONATE_RE.test(link)) {
      for (const p of document.querySelectorAll("[data-donate-fallback]")) {
        p.hidden = false;
      }
      return r.ok ? r.data : null;
    }
    for (const a of document.querySelectorAll("a[data-donate]")) {
      a.href = link;
      a.hidden = false;
    }
    // Every Donate button opens Stripe directly in a new tab when a payment link is set; the nav
    // Support link leads to /donate (and the head Donate button falls back there with no link).
    for (const a of document.querySelectorAll("header a.donate-head")) {
      a.href = link;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
    }
    for (const p of document.querySelectorAll("[data-donate-line]")) {
      p.hidden = false;
    }
    return r.data;
  }

  // rateLine shows each [data-rate-line] with the per-key limits /api/site gave, when both are whole
  // numbers above zero. Otherwise the line stays hidden, since the page states no figure of its own.
  function rateLine(perMinute, perDay) {
    if (!Number.isInteger(perMinute) || !Number.isInteger(perDay) || perMinute < 1 || perDay < 1) {
      return;
    }
    for (const p of document.querySelectorAll("[data-rate-line]")) {
      for (const s of p.querySelectorAll("[data-rate-minute]")) {
        s.textContent = perMinute.toLocaleString("en-CA");
      }
      for (const s of p.querySelectorAll("[data-rate-day]")) {
        s.textContent = perDay.toLocaleString("en-CA");
      }
      p.hidden = false;
    }
  }

  // The pictures of the Foundation badges' artwork, as /api/badges and /api/leaderboard give them:
  // a PNG and a WebP at 1x and 2x, a size and the words the picture shows. Every address is checked
  // against the site's own art folder before it reaches the page.
  const ART_IMG = /^\/img\/badges\/art\/[a-z0-9-]+(@2x)?\.(png|webp)$/;

  function validPicture(p) {
    return !!p && [p.png, p.png_2x, p.webp, p.webp_2x].every((u) => typeof u === "string" && ART_IMG.test(u)) &&
      Number.isInteger(p.width) && p.width > 0 && Number.isInteger(p.height) && p.height > 0 &&
      typeof p.alt === "string" && p.alt !== "";
  }

  // picture is a <picture> of the artwork: the WebP when the browser reads it, else the PNG, each at
  // the screen's density, in an <img> of class cls whose alt text is the words the picture shows.
  function picture(p, cls) {
    const wrap = document.createElement("picture");
    const source = document.createElement("source");
    source.type = "image/webp";
    source.srcset = p.webp + " 1x, " + p.webp_2x + " 2x";
    const img = document.createElement("img");
    img.className = cls;
    img.src = p.png;
    img.srcset = p.png + " 1x, " + p.png_2x + " 2x";
    img.width = p.width;
    img.height = p.height;
    img.alt = p.alt;
    wrap.append(source, img);
    return wrap;
  }

  // Modality stickers derived from a box's advertised capabilities (chat, images, speech,
  // transcriptions, videos). An older agent with no reported capabilities defaults to chat.
  const STICKER_ID = /^modality-[a-z0-9-]+$/;
  const STICKER_IMG = /^\/img\/badges\/modality-[a-z0-9-]+(@[24]x)?\.png$/;
  const MODALITY_STICKERS = [
    {
      id: "modality-text",
      modality: "text",
      label: "Text",
      alt: "Text chat",
      description: "Answers text prompts and chat conversations.",
      capabilities: ["chat"],
      image: "/img/badges/modality-text.png",
      image_2x: "/img/badges/modality-text@2x.png",
      image_4x: "/img/badges/modality-text@4x.png",
    },
    {
      id: "modality-images",
      modality: "images",
      label: "Images",
      alt: "Image generation",
      description: "Generates pictures from text prompts.",
      capabilities: ["images"],
      image: "/img/badges/modality-images.png",
      image_2x: "/img/badges/modality-images@2x.png",
      image_4x: "/img/badges/modality-images@4x.png",
    },
    {
      id: "modality-audio",
      modality: "audio",
      label: "Audio",
      alt: "Audio speech and transcription",
      description: "Transcribes recordings and speaks text aloud.",
      capabilities: ["speech", "transcriptions"],
      image: "/img/badges/modality-audio.png",
      image_2x: "/img/badges/modality-audio@2x.png",
      image_4x: "/img/badges/modality-audio@4x.png",
    },
    {
      id: "modality-video",
      modality: "video",
      label: "Video",
      alt: "Video generation",
      description: "Generates short video clips when a box runs a video engine.",
      capabilities: ["videos"],
      image: "/img/badges/modality-video.png",
      image_2x: "/img/badges/modality-video@2x.png",
      image_4x: "/img/badges/modality-video@4x.png",
    },
  ];
  const KNOWN_CAPS = new Set(["chat", "images", "speech", "transcriptions", "videos"]);

  function validSticker(s) {
    return !!s && STICKER_ID.test(s.id) && typeof s.label === "string" && typeof s.alt === "string" &&
      typeof s.description === "string" && STICKER_IMG.test(s.image) && STICKER_IMG.test(s.image_2x) &&
      (s.image_4x === undefined || STICKER_IMG.test(s.image_4x));
  }

  function stickersOf(card) {
    if (card && Array.isArray(card.modality_stickers)) {
      const fromAPI = card.modality_stickers.filter(validSticker);
      if (fromAPI.length > 0) {
        return fromAPI;
      }
    }
    const raw = card && Array.isArray(card.capabilities) ? card.capabilities : [];
    const have = new Set(raw.map((c) => String(c || "").trim().toLowerCase()).filter((c) => KNOWN_CAPS.has(c)));
    if (have.size === 0) {
      have.add("chat");
    }
    return MODALITY_STICKERS.filter((s) => s.capabilities.some((c) => have.has(c)));
  }

  // A card, a leaderboard row and a card of the hero directory have room for a few badges: 8 on a
  // card, three to a phone's line with the link to the rest, and 6 icons on a row. A box that holds
  // more shows the first room of them by show_order, still in the order they were awarded, then how
  // many more it holds; its hero profile shows every one.
  const CARD_BADGES = 8;
  const ROW_BADGES = 6;

  function fewBadges(list, room) {
    if (list.length <= room) {
      return { shown: list, more: 0 };
    }
    const place = (b) => (Number.isInteger(b.show_order) && b.show_order > 0 ? b.show_order : Infinity);
    const first = new Set(list.map((b, i) => [place(b), i, b]).sort((x, y) => (x[0] === y[0] ? x[1] - y[1] : x[0] - y[0]))
      .slice(0, room).map((e) => e[2]));
    return { shown: list.filter((b) => first.has(b)), more: list.length - room };
  }

  // moreBadges is the link from a box's few badges to all of them, on its hero profile.
  function moreBadges(box, more, text) {
    const a = document.createElement("a");
    a.className = "badge-more";
    a.href = "/hero/" + encodeURIComponent(box) + "#hero-badges-window";
    a.textContent = text;
    const said = more + (more === 1 ? " more badge" : " more badges") + " on the hero profile of " + box;
    a.setAttribute("aria-label", text + ": " + said);
    a.title = said;
    return a;
  }

  // liveFrame is Box Fighters at its address, in a frame. The gateway's policy lets the showcase
  // show that one address (ADR 0066).
  function liveFrame(address) {
    const frame = document.createElement("iframe");
    frame.title = "Box Fighters";
    frame.setAttribute("sandbox", "allow-scripts allow-same-origin");
    frame.setAttribute("allow", "autoplay");
    frame.src = address;
    return frame;
  }

  // ---- The figure of a computer (ADR 0083) ----

  // Each strip is eight steps of 96 by 84 pixels side by side, of which a page shows one. In its cape a
  // computer has steps of 144 by 84 and stands 48 pixels in.
  const FIGURES = {
    mac: { words: "Mac", awake: "/img/figures/computer-mac.webp", asleep: "/img/figures/computer-mac-asleep.webp",
      caped: "/img/figures/hero-mac.webp", capedAsleep: "/img/figures/hero-mac-asleep.webp" },
    pc: { words: "PC", awake: "/img/figures/computer-pc.webp", asleep: "/img/figures/computer-pc-asleep.webp",
      caped: "/img/figures/hero-pc.webp", capedAsleep: "/img/figures/hero-pc-asleep.webp" },
    station: { words: "workstation", awake: "/img/figures/computer-station.webp", asleep: "/img/figures/computer-station-asleep.webp",
      caped: "/img/figures/hero-station.webp", capedAsleep: "/img/figures/hero-station-asleep.webp" },
  };
  // Who stands beside a computer, by the name of its box.
  const CHARACTERS = new Map([["warden", { words: "a horned knight", strip: "/img/figures/character-warden.webp" }]]);
  // What nvidia-smi printed in place of a GPU on cards of agents up to 0.1.21, as internal/proto has it.
  const NVIDIA_ERRORS = ["no devices were found", "nvidia-smi has failed", "failed to initialize nvml", "nvml library version", "unable to determine the device handle"];

  // noGPU tells whether a text on a card is what nvidia-smi said in place of a GPU.
  function noGPU(text) {
    const said = typeof text === "string" ? text.trim().toLowerCase() : "";
    return NVIDIA_ERRORS.some((e) => said.startsWith(e));
  }

  // kindOf is the gateway's own rule: a Mac, a station with more than one GPU that works, else a PC.
  function kindOf(hardware) {
    const h = hardware && typeof hardware === "object" ? hardware : {};
    const text = (v) => (typeof v === "string" ? v.trim().toLowerCase() : "");
    if (/^(macos|darwin)/.test(text(h.os))) {
      return "mac";
    }
    let gpus = 0;
    for (const entry of text(h.gpu).split(",")) {
      const [, many, name] = /^(?:(\d+)\s*[\u00d7x]\s+)?(.*)$/.exec(entry.trim());
      if (name && !noGPU(name)) {
        gpus += many ? Number(many) : 1;
      }
    }
    return gpus > 1 ? "station" : "pc";
  }

  // figure is how a page draws a box: its kind, the kind in words, its strips awake and asleep, plain and in
  // the hero's cape, and the character beside it or null. It takes the box's card, or an entry of
  // /api/heroes, which names the kind itself.
  function figure(card) {
    const c = card || {};
    const kind = Object.hasOwn(FIGURES, c.kind) ? c.kind : kindOf(c.hardware);
    return { kind: kind, ...FIGURES[kind], character: CHARACTERS.get(c.name) || null };
  }

  // A badge for the day a computer joined has a picture on the wall of its room.
  const WALL = new Map([["genesis-member", "/img/figures/laurel.webp"], ["first-light", "/img/figures/first-light.webp"]]);

  // joinedOf is that badge of a card, null when it holds none, and the address of its picture, "" for none.
  function joinedOf(card) {
    const badge = (Array.isArray(card.badges) ? card.badges : []).find((b) => b && WALL.has(b.id)) || null;
    return { badge: badge, sign: badge ? WALL.get(badge.id) : "" };
  }

  return {
    $, num, BOX_RE, validPicture, picture, validSticker, stickersOf, CARD_BADGES, ROW_BADGES, fewBadges, moreBadges, show, setText, say, announce, clock, STATES, MARKS, stateOf, backText, dayOf, secs, plural, place, isolated, svgEl, errorOf, said, inWords, call, poller,
    who, served, tokensOf, LEFT, eventText, callsText,
    setSecret, setSecretText, forgetSecret, revealSecret, keyOnClick, siteInfo, visit, liveFrame, noGPU, figure, joinedOf,
  };
})();

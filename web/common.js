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

  // reveal scrolls a step's panel to the top of the screen and moves the focus into it.
  function reveal(panel, focusEl) {
    panel.scrollIntoView({ block: "start" });
    focusEl.focus({ preventScroll: true });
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

  function secs(ms) {
    return (ms / 1000).toFixed(2) + " s";
  }

  function plural(n, one, many) {
    return num(n) + " " + (n === 1 ? one : many);
  }

  function errorOf(data) {
    return data && data.error && typeof data.error.message === "string" ? data.error.message : "";
  }

  // A read that has not finished by then counts as failed, so a stalled connection cannot leave a
  // page showing old figures as current. Writes (enrollment, keys) are never cut short.
  const GET_TIMEOUT = 5000;
  const late = (e) => !!e && (e.name === "TimeoutError" || e.name === "AbortError");
  const LATE = "The server did not answer in time. Check the connection and try again.";

  // call sends one request to the site's own API and returns {ok, status, data, message}. A status
  // of 0 means the server could not be reached or did not answer in time.
  async function call(method, path, opts) {
    const o = opts || {};
    const init = { method: method, headers: Object.assign({}, o.headers), cache: "no-store" };
    if (o.body !== undefined) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(o.body);
    }
    if (method === "GET" && typeof AbortSignal.timeout === "function") {
      init.signal = AbortSignal.timeout(GET_TIMEOUT);
    }
    let res;
    try {
      res = await fetch(path, init);
    } catch (e) {
      return { ok: false, status: 0, data: null, message: late(e) ? LATE : "Cannot reach the server. Check the connection and try again.", retryAfter: "" };
    }
    const retryAfter = res.headers ? res.headers.get("Retry-After") || "" : "";
    let data = null;
    try {
      data = await res.json(); // the same signal bounds the body
    } catch (e) {
      if (late(e)) {
        return { ok: false, status: 0, data: null, message: LATE, retryAfter: "" };
      }
      data = null;
    }
    let message = errorOf(data);
    if (!res.ok && !message) {
      message = "The server answered " + res.status + ".";
    }
    return { ok: res.ok, status: res.status, data: data, message: message, retryAfter: retryAfter };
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

  // copyText copies plain text to the clipboard and updates btn's label briefly.
  function copyText(btn, text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(
        () => copyLabel(btn, "Copied", "Copied.", false),
        () => copyLabel(btn, "Not copied", "Could not copy the link.", false)
      );
    } else {
      copyLabel(btn, "Not copied", "Could not copy the link.", false);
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
  // hidden when the settings do not load or lack them.
  async function siteInfo() {
    const r = await call("GET", "/api/site");
    rateLine(r.ok && r.data ? r.data.rate_per_minute : undefined, r.ok && r.data ? r.data.rate_per_day : undefined);
    const link = r.ok && r.data && typeof r.data.donate_url === "string" ? r.data.donate_url : "";
    if (!DONATE_RE.test(link)) {
      for (const p of document.querySelectorAll("[data-donate-fallback]")) {
        p.hidden = false;
      }
      return;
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

  // playLive makes each Play here button swap its picture for the game that the card links to. The
  // gateway's policy lets these pages show that one address in a frame (ADR 0066).
  function playLive() {
    for (const button of document.querySelectorAll("[data-play-live]")) {
      button.addEventListener("click", () => {
        const frame = document.createElement("iframe");
        frame.title = "Box Fighters";
        frame.setAttribute("sandbox", "allow-scripts allow-same-origin");
        frame.setAttribute("allow", "autoplay");
        frame.src = button.closest(".play-live").querySelector("a").href;
        button.closest(".play-live-screen").replaceChildren(frame);
        frame.focus();
      });
    }
  }

  return {
    $, num, BOX_RE, validPicture, picture, validSticker, stickersOf, CARD_BADGES, ROW_BADGES, fewBadges, moreBadges, show, setText, say, reveal, announce, clock, backText, secs, plural, errorOf, call, poller,
    setSecret, setSecretText, forgetSecret, revealSecret, copyText, keyOnClick, siteInfo, playLive,
  };
})();

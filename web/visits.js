// Counts the visit to this page (ADR 0087). The gateway names this script in every page while its steward
// counts visits, and in none otherwise. What a page tells of itself goes to one hidden frame, which has an
// origin of its own and holds Google's script: from there nobody reaches this page, the keys in it or its
// address. The frame hears the page's public address, its title, the site that led here, the campaign in
// the link, whether an invite link led here, and the names in EVENTS. It hears of no field, no fragment
// and no other part of the query.
//
// The script runs in the head and before the page's other deferred ones, so that it hears what they count.
"use strict";

(function () {
  // What a page may count beside itself. A name that is not here goes nowhere.
  const EVENTS = new Set([
    "came_by_invite",
    "share_opened", "share_step_2", "share_step_3", "share_step_4", "share_command_shown", "share_command_ran", "share_computer_confirmed",
    "key_opened", "key_made", "chat_key_made",
    "try_public_ai", "game_opened",
  ]);

  // The presses that count by themselves. The pages' scripts tell of the rest, by CT.visit in common.js.
  const PRESSES = [
    ["try_public_ai", '#try-public-ai, #get-an-api-key a[href="/messenger"]:not(#key-messenger)'],
    ["game_opened", ".slot[data-entry] a[target], .plate .acts a[target], .premiere .go, [data-play-here]"],
  ];

  // A browser that asks sites to leave its owner alone gets no frame.
  if (navigator.globalPrivacyControl === true || navigator.doNotTrack === "1") {
    return;
  }

  const waiting = window.CTInvite && window.CTInvite.brought() ? ["came_by_invite"] : []; // invite-link.js
  let frame = null; // once it listens

  const tag = (name) => {
    const el = document.querySelector('meta[property="' + name + '"]');
    return el ? el.content : "";
  };

  // title is the page's, except on a box's Hero Profile: that one has the name that its owner typed for the
  // box, which may be a person's, and Google's terms take no such names.
  const title = () => (/\/hero\/./.test(tag("og:url")) ? "Hero Profile" : tag("og:title"));

  // campaign is one of the link's utm words, or "" for one that is no plain short name: whoever made the
  // link may have put anything there, a key included.
  const query = new URLSearchParams(location.search);
  function campaign(name) {
    const word = query.get(name) || "";
    return /^[a-z0-9][a-z0-9 ._-]{0,39}$/i.test(word) && !/ct[a-z]_|[a-z0-9]{20}/i.test(word) ? word : "";
  }

  // cameFrom is the site that led here, without the page there.
  function cameFrom() {
    try {
      const from = new URL(document.referrer);
      return /^https?:$/.test(from.protocol) && from.origin !== location.origin ? from.origin + "/" : "";
    } catch (e) {
      return ""; // the browser names none
    }
  }

  // ---- One visit over several pages ----
  // A visit has a random number, which this script keeps in its memory. When the tab moves from here to
  // another page of this site, the number crosses in the tab's own name, and that page takes it out at
  // once. A move to any other site, a new tab and a closed one end the visit.
  const HANDED = "ct-visit:";

  function visit() {
    const handed = window.name.startsWith(HANDED) ? window.name.slice(HANDED.length) : "";
    if (handed) {
      window.name = "";
    }
    return /^\d{1,10}\.\d{10}$/.test(handed) ? handed :
      crypto.getRandomValues(new Uint32Array(1))[0] + "." + Math.floor(Date.now() / 1000);
  }
  const number = visit();

  if (window.navigation) {
    window.navigation.addEventListener("navigate", (ev) => {
      if (ev.destination.sameDocument || ev.downloadRequest !== null) {
        return; // the page stays
      }
      if (new URL(ev.destination.url).origin === location.origin) {
        if (window.name === "") {
          window.name = HANDED + number;
        }
      } else if (window.name.startsWith(HANDED)) {
        window.name = "";
      }
    });
  }

  // ---- What the frame hears ----

  function count(name) {
    if (!EVENTS.has(name)) {
      return;
    }
    if (frame) {
      frame.postMessage({ event: name }, "*"); // its origin has no name to give here
    } else {
      waiting.push(name);
    }
  }

  document.addEventListener("ct-visit", (ev) => count(ev.detail));
  for (const press of ["click", "auxclick"]) {
    document.addEventListener(press, (ev) => {
      const hit = ev.target instanceof Element && ev.button < 2 ? PRESSES.find((p) => ev.target.closest(p[1])) : null;
      if (hit) {
        count(hit[0]);
      }
    });
  }

  function open() {
    const el = document.createElement("iframe");
    el.setAttribute("sandbox", "allow-scripts");
    el.credentialless = true; // the browser holds back the cookies that it has from Google's own sites
    el.setAttribute("aria-hidden", "true");
    el.title = "Visit count";
    el.tabIndex = -1;
    el.hidden = true;
    el.addEventListener("load", () => {
      if (frame) {
        return;
      }
      frame = el.contentWindow;
      frame.postMessage({
        page: tag("og:url"), title: title(), from: cameFrom(), visit: number,
        source: campaign("utm_source"), medium: campaign("utm_medium"), campaign: campaign("utm_campaign"),
      }, "*");
      waiting.splice(0).forEach(count);
    });
    // A frame that takes the focus hears the keys that are pressed. Chrome refuses it to a sandboxed frame,
    // and in any browser the frame goes away as soon as it has it.
    window.addEventListener("blur", () => window.setTimeout(() => {
      if (document.activeElement === el) {
        el.remove();
      }
    }, 0));
    el.src = "/_/visit";
    document.body.append(el);
  }

  // The frame waits until the page has loaded and the browser has time to spare. A page that the browser
  // prepares ahead counts once somebody sees it.
  const idle = () => (window.requestIdleCallback ? window.requestIdleCallback(open, { timeout: 4000 }) : window.setTimeout(open, 200));
  const loaded = () => (document.readyState === "complete" ? idle() : window.addEventListener("load", idle, { once: true }));
  if (document.prerendering) {
    document.addEventListener("prerenderingchange", loaded, { once: true });
  } else {
    loaded();
  }
})();

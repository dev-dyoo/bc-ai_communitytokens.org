// What every page in the frame shares (frame.go): the pause of all motion, which is remembered, the rest of what
// nobody sees, the tabs of a window, the boxes that lean towards the pointer, and the taskbar with its Start
// menu, its marks, its clock and the count of computers that are awake.
"use strict";

(function () {
  const root = document.documentElement;
  const all = (sel) => [...document.querySelectorAll(sel)];
  root.classList.add("js"); // shows what works with a script alone

  // ---- Pause motion ----

  const PAUSED = "ct.showcase.paused.v1";

  // kept tells whether the pause was on when this browser last showed the showcase.
  function kept() {
    try {
      return window.localStorage.getItem(PAUSED) === "1";
    } catch (e) {
      return false; // the browser keeps nothing, so a pause lasts for this page
    }
  }

  function keep(on) {
    try {
      if (on) {
        window.localStorage.setItem(PAUSED, "1");
      } else {
        window.localStorage.removeItem(PAUSED);
      }
    } catch (e) {
      // as above
    }
  }

  // The name of the switch stays the same, and pressed means that motion is paused.
  function pause(on) {
    root.classList.toggle("still", on);
    for (const b of all(".calm")) {
      b.setAttribute("aria-pressed", String(on));
    }
  }

  pause(kept());
  for (const b of all(".calm")) {
    b.addEventListener("click", () => {
      const on = !root.classList.contains("still");
      pause(on);
      keep(on);
    });
  }

  const calm = window.matchMedia("(prefers-reduced-motion: reduce)");
  // rests tells whether everything stands still now: the visitor paused it, takes no motion, or is away.
  const rests = () => calm.matches || root.classList.contains("still") || document.hidden;

  // What nobody sees stands still.
  const seen = new IntersectionObserver((list) => {
    for (const e of list) {
      e.target.classList.toggle("away", !e.isIntersecting);
    }
  }, { rootMargin: "40px" });

  function rest(els) {
    for (const el of els) {
      seen.observe(el);
    }
  }

  rest(all(".floor, .hero, .roof, .slot, .bulbs, .pane, .ground, .stage, .plate, .cast, .way, .shots figure"));

  // ---- Tabs ----

  // <div class="tabs" role="group" data-tabs="log"> holds a button with data-show for each leaf of the window,
  // and the leaf is an element with data-leaf="log:" and the same word. The page is written with one of them
  // pressed and the other leaves hidden. A drawing in a leaf that was hidden takes its size on the resize.
  document.addEventListener("click", (e) => {
    const b = e.target.closest("[data-tabs] button[data-show]");
    if (!b) {
      return;
    }
    const tabs = b.closest("[data-tabs]");
    for (const other of tabs.querySelectorAll("button[data-show]")) {
      other.setAttribute("aria-pressed", String(other === b));
    }
    for (const leaf of all('[data-leaf^="' + tabs.dataset.tabs + ':"]')) {
      leaf.hidden = leaf.dataset.leaf !== tabs.dataset.tabs + ":" + b.dataset.show;
    }
    window.dispatchEvent(new Event("resize"));
  });

  // ---- Boxes ----

  // lean turns each box a little towards the pointer, and marks the box that somebody opens, so that it
  // moves to its place on the next page. The lift is in the style sheet, on an outer part.
  function lean(slots) {
    const moves = window.matchMedia("(hover: hover)").matches;
    for (const slot of slots) {
      const part = slot.querySelector(".lean");
      if (!part) {
        continue;
      }
      const link = slot.querySelector("h3 a");
      link.addEventListener("click", () => slot.querySelector(".cover").classList.toggle("is-picked", !link.hash)); // the empty box stays on this page
      if (!moves) {
        continue;
      }
      const turn = (y, x) => part.animate({ transform: "rotateY(" + y.toFixed(1) + "deg) rotateX(" + x.toFixed(1) + "deg)" },
        { duration: 200, easing: "ease-out", fill: "forwards" });
      slot.addEventListener("pointermove", (e) => {
        if (rests()) {
          return;
        }
        const r = slot.getBoundingClientRect();
        turn((0.5 - (e.clientX - r.left) / r.width) * 18, (0.5 - (e.clientY - r.top) / r.height) * 8);
      });
      slot.addEventListener("pointerleave", () => turn(0, 0));
    }
  }

  if (!document.body.classList.contains("entry")) {
    window.addEventListener("pageshow", () => { // back from a box's page, no box is picked
      for (const c of all(".is-picked")) {
        c.classList.remove("is-picked");
      }
    });
  }
  lean(all(".slot"));

  // ---- The taskbar ----

  // One menu has two doors, Start and the Menu button in the head, and opens beside the one pressed.
  const menu = document.getElementById("menu");
  for (const door of all('[popovertarget="menu"]')) {
    door.addEventListener("click", () => menu.classList.toggle("from-top", door.classList.contains("menu-door")));
  }
  // The arrows go from line to line and round, Home and End to the first and the last. A link closes the menu, since it
  // may lead to a part of this page.
  menu.addEventListener("keydown", (e) => {
    const lines = [...menu.querySelectorAll("a, button")].filter((l) => l.checkVisibility());
    const at = lines.indexOf(document.activeElement);
    const to = { ArrowDown: at + 1, ArrowUp: at < 0 ? -1 : at - 1, Home: 0, End: -1 }[e.key];
    if (to !== undefined) {
      e.preventDefault();
      lines.at(to % lines.length).focus();
    }
  });
  menu.addEventListener("click", (e) => {
    if (e.target.closest("a")) {
      menu.hidePopover();
    }
  });

  // front is the element of list that somebody reads now: the last that has begun above the middle of the
  // screen, and where nothing more scrolls the last in sight. Before the first of them it is the first, and
  // after the end of the last it is null.
  function front(list) {
    const line = window.innerHeight * 0.45;
    const there = list.map((el) => ({ el: el, r: el.getBoundingClientRect() })).filter((p) => p.r.height > 0);
    const begun = there.filter((p) => p.r.top <= line);
    const best = begun.reduce((b, p) => (b && b.r.top >= p.r.top ? b : p), null);
    if (!best) {
      return list[0] || null;
    }
    if (begun.length === there.length && best.r.bottom <= line) {
      return null;
    }
    const box = best.el.closest(".window.is-max > .window-body") || document.scrollingElement;
    const end = box.scrollTop + box.clientHeight >= box.scrollHeight - 2;
    return end ? there.reduce((b, p) => (p.r.top < window.innerHeight && p.r.top > b.r.top ? p : b), best).el : best.el;
  }

  // follow runs fn now and whenever something scrolls, a window that fills the screen too, or changes size.
  const followers = [];
  function follow(fn) {
    followers.push(fn);
    fn();
  }
  const mark = () => followers.forEach((fn) => fn());
  window.addEventListener("scroll", mark, { passive: true, capture: true });
  window.addEventListener("resize", mark);

  // The button of the part that is in front is pressed in. A page of one screen, with no street, marks its own.
  const parts = all('.task .parts a[href^="#"]').map((a) => ({ a: a, part: document.getElementById(a.hash.slice(1)) })).filter((p) => p.part);
  follow(() => {
    if (!document.querySelector(".ground")) {
      return;
    }
    // A window that fills the screen has the others behind it: its own part is in front, or the one it lies in.
    const big = document.querySelector(".window.is-max");
    const near = big ? parts.filter((p) => big.contains(p.part)) : parts;
    const around = big && parts.find((p) => p.part.contains(big));
    const now = near.length > 0 ? front(near.map((p) => p.part)) : around ? around.part : null;
    for (const p of parts) {
      p.a.setAttribute("aria-current", String(p.part === now));
    }
  });

  const clock = document.getElementById("clock");
  const tick = () => window.CT.setText(clock, new Date().toLocaleTimeString("en-CA", { hour: "numeric", minute: "2-digit" }));
  tick();
  window.setInterval(tick, 10000);

  // The little computers light up in turn. They are a drawing; the count beside them is the gateway's.
  const small = all(".tray .pc");
  let lit = 0;
  function wink() {
    lit = (lit + 1 + Math.floor(Math.random() * (small.length - 1))) % small.length;
    small.forEach((c, n) => c.classList.toggle("lit", n === lit || n === (lit + 2) % small.length));
  }
  wink();
  window.setInterval(() => {
    if (!rests()) {
      wink();
    }
  }, 3500);

  // awake shows the gateway's count of boxes online, and hides one that it did not give.
  function awake(n) {
    const el = document.getElementById("awake");
    el.hidden = !Number.isInteger(n) || n < 0;
    if (!el.hidden) {
      window.CT.setText(el, window.CT.plural(n, "computer", "computers") + " awake");
    }
  }

  // counted runs fn with what the gateway counted, the answer of /api/stats or null without one: now, if it has come, and
  // each time that this page reads it.
  const onCount = [];
  let count;
  function counted(fn) {
    onCount.push(fn);
    if (count !== undefined) {
      fn(count);
    }
  }

  // A page with a map reads the count for it, and the site's settings too, and hands the count on. The messenger on a
  // box's own address reaches that box alone.
  if (!document.querySelector("[data-net-figure]") && !document.body.hasAttribute("data-box")) {
    window.CT.poller(async () => {
      const r = await window.CT.call("GET", "/api/stats");
      count = r.ok && r.data ? r.data : null;
      awake(count ? count.boxes_online : null);
      onCount.forEach((fn) => fn(count));
    }, 60000).start();
    window.CT.siteInfo();
  }

  window.CTFrame = { rests: rests, rest: rest, lean: lean, awake: awake, counted: counted, mark: mark, front: front, follow: follow };
  window.CTShowcase = window.CTFrame; // the name that app.js has for it
})();

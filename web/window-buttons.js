// Window buttons: Minimize, Maximize and Close on the title bar of every window, and a way back for
// each window that was put away. A page without a taskbar gets one along the bottom of the screen,
// with a button for each window minimized or closed. Each page
// writes the three buttons in its HTML and this script wires them, so without it they are plain
// buttons and the page reads as before. The state lives in the page only: a reload shows every
// window normal. The site's pages load this file from /window-buttons.js, the messenger from
// /_/window-buttons.js.
//
// A window is an element of class "window" whose title bar (its ".titlebar" child) holds its
// title (h1, h2 or .title) and the buttons .tb-min, .tb-max and .tb-close, and whose
// ".window-body" child holds the rest. Minimize rolls the window up to its title bar where it
// stands; Maximize fixes it over the screen, with the page behind it out of reach; Close takes it
// off the page. The stylesheets draw each state from the classes set here: is-min and is-max on
// the window, has-max and has-taskbar on the root.
//
// A page in the frame (frame.go) has a taskbar of its own, a nav.task, and no second one. Rolled up, a window
// still stands on such a page. Closed, it comes back from the taskbar: from a button of class "reopen" that is
// there as long as it is closed, or from a place that the page keeps for it, a link to the window or a button
// with the window's id in data-window. The class "gone" on that place says that the window is closed. Where the
// screen has no room for the button, the link that its data-beside names does its work. A window that fills the
// screen leaves the taskbar and its menu in reach.
//
// A page can open or put away a window of its own with an event on it: ct-window with the detail
// "open" shows it, out of the taskbar too, and puts the focus on its title; "away" hides it and
// takes its taskbar button off.
"use strict";

(function () {
  const root = document.documentElement;
  const all = []; // every wired window, in page order
  let maxed = null; // the maximized window, or null
  let behind = []; // what was made inert behind it
  let held = null; // the page's scroll when the window was maximized
  const parts = document.querySelector("nav.task .parts"); // the page's own taskbar, or null
  let bar = null; // the taskbar of a page without one, made when first needed
  let first = null; // the window or taskbar button the latest series of clicks began on, or null
  const NEAR_END = 48; // px: a scroll box this close to its end is at its end (see keepScrolls)

  // control reports whether a press on el belongs to a control, which a double-click on the
  // title bar leaves alone.
  const control = (el) => !!el.closest("button, a[href], input, select, textarea");

  for (const win of document.querySelectorAll(".window")) {
    const head = win.querySelector(":scope > .titlebar");
    const body = win.querySelector(":scope > .window-body");
    const title = head && head.querySelector("h1, h2, .title");
    const min = head && head.querySelector("button.tb-min");
    const max = head && head.querySelector("button.tb-max");
    const close = head && head.querySelector("button.tb-close");
    if (!body || !title || !min || !max || !close) {
      continue;
    }
    if (!body.id) {
      body.id = freeId((win.id || "window-" + (all.length + 1)) + "-body");
    }
    const w = { win: win, head: head, body: body, title: title, min: min, max: max, name: title.textContent.trim(),
      state: "normal", task: null, scrolls: [], place: placeOf(win) };
    min.setAttribute("aria-controls", body.id);
    min.setAttribute("aria-expanded", "true");
    min.addEventListener("click", () => set(w, w.state === "min" ? "normal" : "min"));
    max.addEventListener("click", () => set(w, w.state === "max" ? "normal" : "max"));
    close.addEventListener("click", () => {
      set(w, "closed");
      const door = w.place ? doorOf(w.place) : w.task;
      door.focus();
      if (parts) {
        door.scrollIntoView({ block: "nearest", inline: "nearest" }); // whole, where the parts slide on a phone
      }
    });
    head.addEventListener("mousedown", (e) => {
      if (e.detail > 1 && !control(e.target)) {
        e.preventDefault(); // a double-click on the title bar selects no text
      }
    });
    head.addEventListener("dblclick", (e) => {
      if (!control(e.target)) {
        set(w, w.state === "max" ? "normal" : "max");
      }
    });
    win.addEventListener("ct-window", (e) => {
      if (e.detail === "open") {
        win.hidden = false;
        reopen(w);
      } else if (e.detail === "away") {
        set(w, "normal");
        win.hidden = true;
      }
    });
    if (w.place && w.place.matches("button")) {
      w.place.addEventListener("click", () => reopen(w));
    }
    all.push(w);
  }

  // placeOf is a window's place in the page's own taskbar, or null.
  function placeOf(win) {
    return win.id ? document.querySelector('nav.task [data-window="' + win.id + '"]') : null;
  }

  // doorOf is what a visitor presses to bring a window back from its place.
  function doorOf(place) {
    return place.getClientRects().length > 0 || !place.dataset.beside ? place : document.querySelector('nav.task a[href="#' + place.dataset.beside + '"]');
  }

  // A double-click on a window or taskbar button acts once. After the first click the window may
  // stand somewhere else, and the next window's button may have moved under the pointer, so the
  // rest of the series does nothing: its presses move neither the focus nor the selection, and its
  // clicks reach nothing. A press of Enter or Space makes a click of detail 0.
  document.addEventListener("mousedown", (e) => {
    if (e.detail <= 1) {
      first = e.target instanceof Element ? e.target.closest(".titlebar button, .taskbar button, nav.task [data-window], nav.task .reopen") : null;
    } else if (first) {
      e.preventDefault();
    }
  }, true);
  for (const type of ["click", "dblclick"]) {
    document.addEventListener(type, (e) => {
      if (e.detail > 1 && first) {
        e.preventDefault();
        e.stopPropagation();
      }
    }, true);
  }

  // over tells whether a menu or a dialog is open over the page, which Escape closes first.
  function over() {
    try {
      return !!document.querySelector("dialog[open], :popover-open");
    } catch (err) {
      return false; // a browser without popovers opens none
    }
  }

  // Escape restores the maximized window, wherever the focus is.
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && maxed && !e.defaultPrevented && !over()) {
      set(maxed, "normal");
    }
  });

  // A link to a part of the page that is rolled up, closed or behind the maximized window brings
  // it back before the browser goes there.
  document.addEventListener("click", (e) => {
    const a = e.target instanceof Element ? e.target.closest('a[href*="#"]') : null;
    if (!a || a.hash.length < 2 || a.href.split("#")[0] !== window.location.href.split("#")[0]) {
      return; // it leads to another page
    }
    let to = null;
    try {
      to = document.getElementById(decodeURIComponent(a.hash.slice(1)));
    } catch (err) {
      to = null;
    }
    if (!to) {
      return;
    }
    const w = all.find((x) => x.win.contains(to));
    if (maxed && maxed !== w) {
      set(maxed, "normal");
    }
    const back = all.filter((x) => x.place && (x.state === "closed" ? doorOf(x.place) : x.state === "min" ? x.place : null) === a);
    if (w && (w.state === "min" || w.state === "closed")) {
      set(w, "normal");
    }
    if (back.length > 0) {
      back.forEach((x) => set(x, "normal"));
      const own = back.find((x) => x.place === a);
      if (own) {
        window.setTimeout(() => { // the browser goes to the part first, and drops the focus
          if (document.activeElement === document.body || document.activeElement === a) {
            focusTitle(own);
          }
        });
      }
    }
  });

  // set puts a window in a state: "normal", "min" (rolled up to its title bar), "max" or
  // "closed". One window at most is maximized.
  function set(w, s) {
    if (w.state === s) {
      return;
    }
    if (s === "max" && maxed && maxed !== w) {
      set(maxed, "normal");
    }
    const wasHidden = w.state === "min" || w.state === "closed";
    const hide = s === "min" || s === "closed";
    // Every change keeps the scroll boxes' places while the window still shows at its old size,
    // and puts them back once it shows at its new one.
    if (!wasHidden) {
      keepScrolls(w);
    }
    if (w.state === "max") {
      unmax(w);
    }
    w.state = s;
    w.body.hidden = s === "min";
    w.win.hidden = s === "closed";
    w.win.classList.toggle("is-min", s === "min");
    w.min.setAttribute("aria-expanded", String(s !== "min"));
    if (s === "max") {
      maximize(w);
    }
    // The taskbar comes or goes first: the dashboard's first screen changes size with it.
    task(w, hide);
    if (!hide) {
      putScrolls(w);
    }
    // A drawing sized to its window (the dashboard's map and charts) redraws on resize; a window
    // that changes size while the screen does not says so the same way.
    window.dispatchEvent(new Event("resize"));
  }

  function maximize(w) {
    maxed = w;
    // A maximized window leaves the page's flow, so a page scrolled near its end gets shorter and
    // the browser scrolls it up to its new end, out of sight behind the window. unmax puts the
    // page's scroll back.
    held = { x: scrollX, y: scrollY };
    w.win.classList.add("is-max");
    root.classList.add("has-max");
    w.max.setAttribute("aria-label", "Restore " + w.name);
    // The page behind the window is out of reach of Tab and of a screen reader until the window
    // is restored. The taskbar, what opens from it, the page's announcements and its dialogs stay: one may open over the window.
    for (let el = w.win; el.parentElement && el !== document.body; el = el.parentElement) {
      for (const sib of el.parentElement.children) {
        if (sib !== el && sib !== bar && !sib.inert && !sib.matches("dialog, nav.task, [popover], script, template, [aria-live], [role=status], [role=alert]")) {
          sib.inert = true;
          behind.push(sib);
        }
      }
    }
  }

  function unmax(w) {
    maxed = null;
    w.win.classList.remove("is-max");
    root.classList.remove("has-max");
    w.max.setAttribute("aria-label", "Maximize " + w.name);
    for (const el of behind) {
      el.inert = false;
    }
    behind = [];
    if (scrollX !== held.x || scrollY !== held.y) {
      window.scrollTo({ left: held.x, top: held.y, behavior: "instant" });
    }
    held = null;
  }

  // A scroll box loses its place while its window is hidden, and its end moves when the window is
  // maximized or restored. Each comes back where it was, or at its end if it was near its end, so
  // a console or a transcript that follows new lines goes on following them. A box too short to
  // scroll is at its end. NEAR_END is the Live Console's own follow distance (appendConsole in
  // dashboard.js; the messenger's is 80 px). It also covers the console part-way through its
  // smooth scroll to a new call, one line (32 px on the projector) short of its end.
  function keepScrolls(w) {
    w.scrolls = [];
    for (const el of [w.body, ...w.body.querySelectorAll("*")]) {
      const y = getComputedStyle(el).overflowY;
      if (y === "auto" || y === "scroll") {
        w.scrolls.push({ el: el, top: el.scrollTop, end: el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_END });
      }
    }
  }

  function putScrolls(w) {
    for (const s of w.scrolls) {
      s.el.scrollTop = s.end ? s.el.scrollHeight : s.top;
    }
    w.scrolls = [];
  }

  // task shows or takes away a window's taskbar button, keeping the buttons in page order, and
  // shows the taskbar while it holds any. In the page's own taskbar a rolled-up window has none.
  function task(w, hidden) {
    if (w.place) {
      w.place.classList.toggle("gone", w.state === "closed");
      return;
    }
    const on = parts ? w.state === "closed" : hidden;
    if (on && !w.task) {
      w.task = document.createElement("button");
      w.task.type = "button";
      const label = document.createElement("span"); // a long title ends in an ellipsis
      label.textContent = w.name;
      w.task.append(label);
      if (parts) {
        w.task.className = "btn reopen";
        w.task.title = w.name;
      }
      w.task.addEventListener("click", () => reopen(w));
    }
    if (on && !w.task.isConnected) {
      const next = all.slice(all.indexOf(w) + 1).find((x) => x.task && x.task.isConnected);
      (parts || taskbar()).insertBefore(w.task, next ? next.task : null);
    } else if (!on && w.task && w.task.isConnected) {
      w.task.remove();
    }
    if (parts) {
      parts.classList.toggle("more", all.some((x) => x.task && x.task.isConnected));
      return;
    }
    const any = !!bar && bar.childElementCount > 0;
    if (bar) {
      bar.hidden = !any;
    }
    root.classList.toggle("has-taskbar", any);
  }

  function taskbar() {
    if (!bar) {
      bar = document.createElement("div");
      bar.className = "taskbar";
      bar.setAttribute("role", "region");
      bar.setAttribute("aria-label", "Taskbar");
      document.body.append(bar);
    }
    return bar;
  }

  // reopen brings a window back from the taskbar where it was, restoring a maximized window in
  // front of it, and puts the focus on its title.
  function reopen(w) {
    if (maxed && maxed !== w) {
      set(maxed, "normal");
    }
    set(w, "normal");
    w.head.scrollIntoView({ block: "nearest" });
    focusTitle(w);
  }

  function focusTitle(w) {
    const t = w.title;
    if (!t.hasAttribute("tabindex")) {
      t.setAttribute("tabindex", "-1");
      t.addEventListener("blur", () => t.removeAttribute("tabindex"), { once: true });
    }
    t.focus({ preventScroll: true });
  }

  function freeId(id) {
    let out = id;
    for (let n = 2; document.getElementById(out); n++) {
      out = id + "-" + n;
    }
    return out;
  }
})();

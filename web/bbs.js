// BBS.EXE (ADR 0105): the count, the newest thing that the gateway counted, and the line for typing. The seven lines are
// links in the page and work without this file.
"use strict";

(function () {
  const { $, call, setText, siteInfo } = window.CT;
  const glass = $("glass");
  const typed = $("typed");
  const lines = [...document.querySelectorAll(".menu-lines a")];
  const thumbs = window.matchMedia("not all and (hover: hover) and (pointer: fine)"); // as in bbs.css
  const MORE = { H: "/hero", HEROES: "/hero", D: "/dashboard", DASHBOARD: "/dashboard" }; // letters of pages that the menu leaves out
  // What the page says to a word that opens no line: a sentence, the line that leads on, and how to get there with a
  // keyboard, where the words in brackets are a link. A thumb gets the line's name to tap, or the last words.
  const SAYS = {
    question: ["That looks like a question.", "A", "To [ask the AI], press A."],
    unknown: ["That is not on the menu.", "?", "Try A, or ? for help."],
    B: ["We have no boards yet.", "S", "To [write to a person], press S."],
    M: ["We have no private messages.", "S", "To [write to a person], press S."],
    C: ["Chat rooms open with a code, in the Messenger.", "A", "Press A.", "Open the Messenger"],
  };
  const SAME = { BOARDS: "B", "BULLETIN BOARDS": "B", "PRIVATE MAIL": "M", "PRIVATE MESSAGES": "M", ROOMS: "C", "CHAT ROOMS": "C", NEWS: "N" }; // words for those letters

  // ---- What the gateway counted ----

  const answers = lines[0].querySelector(".about");
  const ANSWERS = answers.textContent;

  // The frame reads /api/stats for the taskbar each minute, and hands the same answer on.
  window.CTFrame.counted((s) => {
    let words = "The gateway gives no answer. The lines below still work.";
    if (s) {
      const n = (v) => (Number.isInteger(v) ? String(v) : "–");
      words = s.boxes_total === 0 ? "This gateway waits for its first computer." :
        n(s.boxes_online) + " of " + n(s.boxes_total) + " shared computers " + (s.boxes_online === 1 ? "is" : "are") + " awake.";
    }
    setText($("count"), words);
    setText(answers, s && s.boxes_online === 0 ? "It answers when a computer is awake." : ANSWERS);
  });

  siteInfo().then((s) => {
    const name = s && typeof s.gateway_name === "string" ? s.gateway_name : "";
    $("gateway").textContent = name;
    $("gateway").hidden = name === "";
    glass.classList.toggle("vancouver", /^Vancouver\b/.test(name)); // the picture shows that city
  });

  // The newest day on which a computer joined or got a badge, from the public list. The front page says which computers
  // the site shows (/api/heroes, ADR 0083), and this row names no other.
  Promise.all([call("GET", "/api/boxes"), call("GET", "/api/heroes")]).then(([list, heroes]) => {
    const shown = new Set(heroes.ok && heroes.data && Array.isArray(heroes.data.boxes) ? heroes.data.boxes.map((b) => b.name) : []);
    let last = null;
    for (const b of list.ok && Array.isArray(list.data) ? list.data.filter((c) => shown.has(c.name)) : []) {
      for (const did of [{ at: b.enrolled_at, what: " joined." }, ...(b.badges || []).map((g) => ({ at: g.awarded_at, what: " earned the " + g.label + " badge." }))]) {
        const at = Date.parse(did.at);
        if (at && (!last || at > last.at)) {
          last = { at: at, what: "the computer " + b.name + did.what };
        }
      }
    }
    if (last) { // the day in Vancouver, as the badges count it (dayOf in common.js)
      const day = new Date(last.at).toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "Etc/GMT+7" });
      $("lately").textContent = "Lately, " + day + ": " + last.what;
      $("lately").hidden = false;
    }
  });

  // ---- The line for typing ----

  // "[a]", "A." and "/a" mean A, and "exit bbs" means exit.
  const clean = () => typed.value.trim().toUpperCase().replace(/^[\s/[(]+|[\s\])}.,:;!]+$/g, "").replace(/ BBS$/, "");
  const meant = (t) => lines.find((a) => a.dataset.key === t || a.dataset.words.split(" ").includes(t) || a.querySelector(".name").textContent.toUpperCase() === t);

  // place moves the block of light, and marks the line that the typed letter means.
  function place() {
    const p = typed.parentElement;
    $("so-far").textContent = typed.value;
    p.classList.toggle("long", typed.value.length > (window.innerWidth <= 700 ? 18 : 60) || typed.selectionStart !== typed.value.length);
    const near = clean() ? meant(clean()) : null;
    for (const a of lines) {
      a.classList.toggle("is-near", a === near);
    }
  }
  for (const type of ["input", "keyup", "click", "focus"]) {
    typed.addEventListener(type, place);
  }

  // say answers a word that opens no line, in sight above the taskbar.
  function say(t) {
    const answer = $("answer");
    const key = SAME[t] || t;
    if (key === "N") {
      answer.textContent = $("lately").hidden ? "We have no news to show right now." : "The newest thing stands in the line that begins with Lately.";
    } else {
      const [first, on, then, name] = Object.hasOwn(SAYS, key) ? SAYS[key] : /\s|.\?$/.test(t) ? SAYS.question : SAYS.unknown;
      const line = lines.find((a) => a.dataset.key === on);
      const way = (words) => {
        const a = document.createElement("a");
        a.href = line.href;
        a.textContent = words;
        return a;
      };
      const keys = document.createElement("span");
      keys.className = "by-mouse";
      keys.append(...then.split(/[[\]]/).map((words, i) => i === 1 ? way(words) : words));
      const thumb = way(name || line.querySelector(".name").textContent);
      thumb.className = "by-thumb";
      answer.replaceChildren(first + " ", keys, thumb);
    }
    typed.select();
    if (thumbs.matches) {
      typed.blur(); // the keyboard would lie over the answer
    }
    answer.scrollIntoView({ block: "nearest" });
  }

  $("line").addEventListener("submit", (e) => {
    e.preventDefault();
    const t = clean();
    if (!t) {
      return;
    }
    const line = meant(t);
    if (line) {
      window.location.href = line.href;
    } else if (Object.hasOwn(MORE, t)) {
      window.location.href = MORE[t];
    } else {
      say(t);
    }
  });

  // menuOpen tells whether the Start menu is open, where letters and arrows belong to it.
  function menuOpen() {
    try {
      return !!document.querySelector(":popover-open");
    } catch (e) {
      return false; // a browser without popovers opens none
    }
  }

  // Nothing takes the focus when the page opens, so a screen reader starts at the top. A letter typed then lands in the
  // line, and opens nothing before Enter.
  document.addEventListener("keydown", (e) => {
    glass.classList.remove("arrives"); // whoever types has no wish to wait
    const on = document.activeElement;
    if (e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented || menuOpen()) {
      return;
    }
    if (on === document.body && /^[a-z?]$/i.test(e.key)) {
      typed.focus({ preventScroll: true });
      return;
    }
    // The arrows go from line to line, once the focus is in the glass.
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (step && glass.contains(on)) {
      const stops = [...lines.filter((a) => a.checkVisibility()), typed];
      e.preventDefault();
      stops.at((stops.indexOf(on) + step) % stops.length).focus();
    }
  });

  // Closing the window is leaving: an empty wall would puzzle people.
  document.addEventListener("click", (e) => {
    if (e.target instanceof Element && e.target.closest("#bbs .tb-close")) {
      e.stopImmediatePropagation();
      window.location.href = $("foot-exit").href;
    }
  }, true);

  window.addEventListener("pageshow", () => { // Back brings an empty line
    typed.value = "";
    $("answer").textContent = "";
    place();
  });
})();

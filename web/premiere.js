// The opening of a premiere (ADR 0101). The page is written as it looks at the end, and stands so without this
// script. The script runs in the head, ahead of the sheets: it sets the class play before anything is painted, so the
// end never flashes up first. The sheet moves everything by that class, and the opening is over when the class goes.
"use strict";

(function () {
  const root = document.documentElement;
  const calm = window.matchMedia("(prefers-reduced-motion: reduce)");

  // paused tells whether the visitor paused all motion on the site, as frame.js remembers it.
  function paused() {
    try {
      return window.localStorage.getItem("ct.showcase.paused.v1") === "1";
    } catch (e) {
      return false; // the browser keeps nothing
    }
  }

  const playing = () => root.classList.contains("play");

  // name writes what the button in the head does now. Whoever takes no motion has no such button (premiere.css).
  function name() {
    const b = document.querySelector(".skips");
    if (b) {
      b.textContent = playing() ? "Skip" : "Again";
      b.setAttribute("aria-label", playing() ? "Skip the opening" : "Again: play the opening");
    }
  }

  function end() {
    root.classList.remove("play");
    name();
  }

  function play() {
    window.scrollTo({ top: 0, behavior: "instant" });
    root.classList.add("play");
    name();
  }

  // ---- The wait before the opening ----
  // Its first picture stands still, by the class held, until the doors, the parade and the cover are there. On a slow
  // line it goes on without them after WAIT, counted from the first picture that the visitor sees. So a tab that
  // opens behind another one waits for the first look at it. Skip ends the wait too.
  const WAIT = 3000; // milliseconds

  function hold() {
    const go = () => root.classList.remove("held");
    const there = (img) => new Promise((done) => {
      if (img.complete) {
        done();
      } else {
        img.addEventListener("load", done);
        img.addEventListener("error", done);
      }
    });
    const seen = new Promise((done) => {
      const look = () => document.visibilityState === "visible" && done();
      document.addEventListener("visibilitychange", look);
      look();
    });
    const doors = new Image(); // the sheet would ask for them last
    doors.src = "/img/showcase/premiere-doors.webp";

    root.classList.add("held");
    seen.then(() => window.requestAnimationFrame(() => window.setTimeout(go, WAIT)));
    document.addEventListener("DOMContentLoaded", () => {
      Promise.all([seen, ...[doors, ...document.querySelectorAll(".cover, .over img")].map(there)]).then(go);
    });
  }

  root.classList.add("js");
  root.classList.toggle("still", paused());
  if (!calm.matches && !paused()) {
    root.classList.add("play");
    hold();
  }

  // These listen from the first moment, also for a button that is still on its way.
  document.addEventListener("click", (e) => {
    if (e.target.closest(".skips")) {
      if (playing()) {
        end();
      } else {
        play();
      }
    } else if (playing() && e.target.closest(".skip")) {
      end();
    }
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && playing()) {
      end();
    }
  });
  document.addEventListener("focusin", (e) => {
    if (playing() && e.target instanceof Element && e.target.closest(".bill")) {
      end();
    }
  });
  calm.addEventListener("change", end);

  // The neon sign flickers once in the time of the whole opening, so its end is the end.
  document.addEventListener("animationend", (e) => {
    if (e.animationName === "tube" && playing()) {
      end();
    }
  });

  document.addEventListener("DOMContentLoaded", () => {
    name();
    document.querySelector(".task .parts a").setAttribute("aria-current", "true"); // the page has this one part
    // frame.js has turned the pause on or off by the time this one hears of the press.
    for (const b of document.querySelectorAll(".calm")) {
      b.addEventListener("click", () => {
        if (root.classList.contains("still")) {
          end();
        }
      });
    }
    window.CTFrame.rest([document.querySelector(".marquee")]);

    const copy = document.querySelector("[data-link]");
    copy.addEventListener("click", async () => {
      let said = "Link copied";
      try {
        await navigator.clipboard.writeText(copy.dataset.link);
      } catch (e) {
        said = "Copy it from the address bar"; // the browser keeps its clipboard to itself
      }
      copy.textContent = said;
      window.CT.announce(said + ".");
      window.setTimeout(() => {
        copy.textContent = "Copy the link";
      }, 4000);
    });
  });
})();

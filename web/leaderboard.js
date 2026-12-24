// The leaderboard: the Hall of Fame of founding players and the Top Contributors board, both from
// /api/leaderboard, refreshed every 5 seconds while the page is in view. Every value goes into the
// page as text (textContent), every image address is checked against the site's own paths first, and
// a refresh that fails leaves the boards as they were.
"use strict";

document.addEventListener("DOMContentLoaded", () => {
  const { $, BOX_RE, num, say, call } = CT;
  const REFRESH = 5000;
  const ID_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/;
  const ICON_IMG = /^\/img\/icons\/[a-z0-9-]+-24\.png$/;
  // The marks on the first three rows, in the order they are drawn.
  const PLACES = [["gold", "First place, gold"], ["silver", "Second place, silver"], ["bronze", "Third place, bronze"]];

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) {
      e.className = cls;
    }
    if (text !== undefined) {
      e.textContent = text;
    }
    return e;
  }

  const count = (n) => Number.isInteger(n) && n >= 0;
  const text = (s) => typeof s === "string";

  function validBadge(b) {
    return !!b && ID_RE.test(b.id) && text(b.label) && ICON_IMG.test(b.icon) && (b.shield === undefined || CT.validPicture(b.shield));
  }

  function validFounding(r) {
    return !!r && count(r.rank) && r.rank >= 1 && text(r.box) && r.box.length <= 63 && BOX_RE.test(r.box) &&
      text(r.display_name) && text(r.class) && Array.isArray(r.badges) && r.badges.every(validBadge);
  }

  function validContributor(r) {
    return !!r && count(r.rank) && r.rank >= 1 && text(r.box) && r.box.length <= 63 && BOX_RE.test(r.box) &&
      text(r.display_name) && count(r.calls) && count(r.tokens) && typeof r.hours_online === "number" && r.hours_online >= 0;
  }

  const two = (n) => String(n).padStart(2, "0");

  // hallRow is one place in the Hall of Fame: a founding player, or "Awaiting player" when no box
  // holds the place yet. The first three carry a gold, silver or bronze mark drawn by the stylesheet.
  function hallRow(place, r) {
    const li = el("li", "lb-row");
    li.append(el("span", "lb-rank", two(place)));
    const who = el("span", "lb-who");
    if (place <= PLACES.length) {
      li.classList.add("place-" + PLACES[place - 1][0]);
      const mark = el("span", "lb-mark " + PLACES[place - 1][0]);
      mark.setAttribute("role", "img");
      mark.setAttribute("aria-label", PLACES[place - 1][1]);
      who.append(mark);
    }
    if (!r) {
      li.classList.add("lb-open");
      who.append(el("span", "lb-name", "---"));
      li.append(who, el("span", "lb-class", "Awaiting player"), el("span", "lb-badges"));
      return li;
    }
    const nameLink = el("a", "lb-name hero-link", r.display_name || r.box);
    nameLink.href = "/hero/" + encodeURIComponent(r.box);
    who.append(nameLink);
    // A badge with a small picture of its artwork, EoW Founder's gold shield, shows it beside the name.
    for (const b of r.badges) {
      if (b.shield) {
        who.append(CT.picture(b.shield, "lb-shield"));
      }
    }
    const badges = el("span", "lb-badges");
    const few = CT.fewBadges(r.badges, CT.ROW_BADGES);
    for (const b of few.shown) {
      const img = el("img");
      img.src = b.icon;
      img.width = 24;
      img.height = 24;
      img.alt = b.label;
      img.title = b.label;
      badges.append(img);
    }
    if (few.more > 0) {
      badges.append(CT.moreBadges(r.box, few.more, "+" + few.more));
    }
    li.append(who, el("span", "lb-class", r.class), badges);
    return li;
  }

  function contributorRow(r) {
    const li = el("li", "lb-row");
    const who = el("span", "lb-who");
    const link = el("a", "hero-link", r.display_name || r.box);
    link.href = "/hero/" + encodeURIComponent(r.box);
    who.append(link);
    li.append(el("span", "lb-rank", two(r.rank)), who,
      figure(num(r.calls), r.calls === 1 ? "call" : "calls"),
      figure(num(r.tokens), r.tokens === 1 ? "token" : "tokens"),
      figure(r.hours_online.toFixed(1) + " h", "online"));
    return li;
  }

  // A figure carries its unit as text: shown on narrow screens, where the column header is
  // hidden, and read by screen readers everywhere, since the header row is aria-hidden.
  function figure(value, unit) {
    const span = el("span", "lb-figure", value);
    span.append(el("span", "lb-unit", " " + unit));
    return span;
  }

  function show(v) {
    const founding = v.founding.filter(validFounding);
    const slots = Math.max(count(v.slots) ? v.slots : 0, founding.length, 7);
    const rows = [];
    for (let i = 0; i < slots; i++) {
      rows.push(hallRow(i + 1, founding[i]));
    }
    $("hall-rows").replaceChildren(...rows);
    $("lb-status").textContent = "Founding players: " + (count(v.founding_count) ? v.founding_count : founding.length) +
      " | Recruitment: " + (v.recruitment_open ? "OPEN" : "CLOSED");
    const top = v.contributors.filter(validContributor);
    $("contrib-rows").replaceChildren(...top.map(contributorRow));
    $("contrib-empty").hidden = top.length > 0;
    document.querySelector(".lb-top-cols").hidden = top.length === 0;
  }

  async function load() {
    const r = await call("GET", "/api/leaderboard");
    if (!r.ok || !r.data || !Array.isArray(r.data.founding) || !Array.isArray(r.data.contributors)) {
      say($("board-error"), r.message || "The leaderboard did not load.", true);
      return;
    }
    say($("board-error"), "", false);
    show(r.data);
  }

  load();
  setInterval(() => {
    if (!document.hidden) {
      load();
    }
  }, REFRESH);
  CT.siteInfo();
});

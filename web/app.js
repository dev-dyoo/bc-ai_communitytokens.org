// Community Tokens landing page: share a computer, get a key. Every value from the API goes into
// the page as text (textContent); secrets live in this script's memory and leave it only in API
// headers, or in the fragment of a link the person follows, which the browser's history keeps.
"use strict";

(function () {
  const { $, num, plural, BOX_RE, show, setText, say, announce, clock, call, poller, served, eventText, callsText, setSecret, setSecretText, forgetSecret, revealSecret, keyOnClick } = CT;
  // Card values are the producer's to set. Only these shapes go into a shell or Python example.
  const SAFE_MODEL = /^[A-Za-z0-9._:\/@+-]{1,128}$/;
  const SAFE_BASE = /^https?:\/\/[a-z0-9.-]+(:[0-9]{1,5})?\/v1$/;
  const STATUS_EVERY = 2000;
  const NETWORK_EVERY = 10000; // the map, its figures and the key's examples: the home page has more visitors than the dashboard

  // The agent prints the site's address with #<box>. Cards live on the dashboard, so a fragment that could
  // be a box's name goes there, but for the parts of this page that links lead to. Any other id on the page
  // is one that a box may have for a name.
  const PARTS = ["main", "network-window", "games-title", "community-showcase", "the-heroes", "how-it-works", "share-your-computer", "get-an-api-key",
    "update-agent", "request-an-invite", "join-the-community", "compute-community-centre"];
  function followBox() {
    let name = "";
    try {
      name = decodeURIComponent(location.hash.slice(1));
    } catch (e) {
      return;
    }
    if (BOX_RE.test(name) && !PARTS.includes(name)) {
      location.replace("/dashboard#" + name);
    }
  }
  followBox();
  window.addEventListener("hashchange", followBox);

  // showCommand writes the install command with its code in a span of its own, so a wide screen
  // breaks the line before the code and never inside "--". Copy reads the text unchanged.
  function showCommand(command) {
    const el = $("command");
    const i = command.lastIndexOf(" ");
    const code = document.createElement("span");
    code.className = "cmd-code";
    code.textContent = command.slice(i + 1);
    el.replaceChildren(document.createTextNode(command.slice(0, i + 1)), code);
    $("command-windows").textContent = WINDOWS.replace("SERVER", location.origin).replace("CODE", command.slice(i + 1));
  }

  // The steps for Windows, as docs/windows.md has them. showCommand puts the gateway's address and the code in.
  const WINDOWS = String.raw`$server = 'SERVER'
$ProgressPreference = 'SilentlyContinue'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$file = "ct-agent-windows-$arch.exe"
$dir = Join-Path $HOME '.communitytokens\bin'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
Invoke-WebRequest "$server/dl/SHA256SUMS" -OutFile "$dir\SHA256SUMS"
Invoke-WebRequest "$server/dl/$file" -OutFile "$dir\$file.download"
$want = (Get-Content "$dir\SHA256SUMS" | Where-Object { $_ -match "^([0-9a-f]{64})  $([regex]::Escape($file))$" } | ForEach-Object { $Matches[1] })
$got = (Get-FileHash "$dir\$file.download" -Algorithm SHA256).Hash.ToLower()
if (-not $want -or $got -ne $want) { Remove-Item "$dir\$file.download"; throw "$file does not match SHA256SUMS; nothing was installed" }
Move-Item -Force "$dir\$file.download" "$dir\ct-agent.exe"
& "$dir\ct-agent.exe" enroll CODE --server $server
& "$dir\ct-agent.exe" run`;
  if (/Windows/.test(navigator.userAgent)) {
    document.addEventListener("DOMContentLoaded", () => $("on-windows").click()); // frame.js wires the tabs
  }

  $("owner-key-show").addEventListener("click", () => {
    revealSecret("owner-key-value", $("owner-key-show").getAttribute("aria-pressed") !== "true");
  });

  $("key-show").addEventListener("click", () => {
    revealSecret("key-value", $("key-show").getAttribute("aria-pressed") !== "true");
    renderExamples();
  });

  const siteHost = location.host.replace(/^www\./, "");
  for (const el of document.querySelectorAll("[data-site-host]")) {
    el.textContent = siteHost;
  }
  const updateCmd = $("update-command");
  if (updateCmd) {
    // install.sh works with communitytokens.org unless CT_SERVER names another gateway.
    const server = location.host === "communitytokens.org" ? "" : "CT_SERVER=" + location.origin + " ";
    updateCmd.textContent = "curl -fsSL " + location.origin + "/install.sh | " + server + "sh -s -- --update";
  }

  // ---- The live network ----

  // The dashboard's map, standing alone, and three figures of /api/stats. A figure the API did not
  // give shows as a dash. When a read fails, what it gave before stays, and a line says which part is
  // old and when it is from.
  let cards = [];
  let named = false; // whether the gateway's name came
  const readAt = { boxes: null, figures: null, activity: null }; // when each last came
  const map = createNetworkMap({ alone: true });
  const networkPoller = poller(pollNetwork, NETWORK_EVERY);

  async function pollBoxes() {
    const r = await call("GET", "/api/boxes");
    if (!r.ok || !Array.isArray(r.data)) {
      map.still();
      window.dispatchEvent(new CustomEvent("ct-boxes", { detail: null })); // for home-heroes.js, as below
      return false;
    }
    cards = r.data.filter((c) => c && typeof c.name === "string" && BOX_RE.test(c.name) && !c.test);
    readAt.boxes = new Date();
    map.setBoxes(cards);
    window.dispatchEvent(new CustomEvent("ct-boxes", { detail: cards }));
    window.dispatchEvent(new Event("ct-map"));
    renderExamples();
    return true;
  }

  async function pollFigures() {
    const r = await call("GET", "/api/stats");
    if (!r.ok || !r.data) {
      return false;
    }
    readAt.figures = new Date();
    for (const el of document.querySelectorAll("[data-net-figure]")) {
      const v = r.data[el.dataset.netFigure];
      setText(el, typeof v === "number" && Number.isFinite(v) ? num(v) : "–");
    }
    CTShowcase.awake(r.data.boxes_online);
    return true;
  }

  // readName reads the site's settings, the gateway's name among them, until they come once.
  async function readName() {
    const site = await CT.siteInfo();
    if (site) {
      named = true;
      const name = typeof site.gateway_name === "string" ? site.gateway_name : "";
      map.setName(name.length <= 40 ? name : "");
      window.dispatchEvent(new Event("ct-map"));
    }
  }

  const old = (what, at) => what + " did not load." + (at ? " What you see is from " + clock(at) + "." : " Trying again.");

  // One poll reads the boxes, the figures, the activity and the gateway's name. The activity has a line of its own
  // for a read that failed, and the name shows on the map as it comes, so the map's line waits for the first two alone.
  async function pollNetwork() {
    const others = [pollActivity(), named ? null : readName()];
    const [boxes, figures] = await Promise.all([pollBoxes(), pollFigures()]);
    let line = "";
    if (!boxes && !figures) {
      const at = readAt.boxes && readAt.figures ? new Date(Math.min(readAt.boxes, readAt.figures)) : null;
      line = "Cannot reach the server." + (at ? " The map and the figures are from " + clock(at) + "." : " Trying again.");
    } else if (!boxes) {
      line = old("The map", readAt.boxes);
    } else if (!figures) {
      line = old("The figures", readAt.figures);
    }
    say($("net-status"), line, line !== "");
    await Promise.all(others);
  }

  // ---- Recent activity ----

  // What the boxes did in the last hour, a few lines beside the map (ADR 0075): one came online, one went
  // offline and stayed so, one answered calls, which share a line a box. The rest of the journal is on the
  // dashboard. Every time on it runs by the gateway's clock, so a wrong clock here misleads nobody.
  const MINUTE = 60000;
  const COVERS = 60; // minutes
  const SETTLED = 2 * MINUTE; // a drop shorter than this is left out; an agent tries again within 30 s
  const LIGHTS = MINUTE; // a call older than this, read late, lights no box
  const EVENTS_READ = 200; // events a read asks for, the most the gateway gives
  const EVENTS_KEPT = 500;
  const EVENT_LINES = 5;
  let after = null; // the place in the journal the next read goes on from
  let kept = []; // events with a line here, oldest first
  let since = 0; // from when on the page has every event

  // readEvents reads the newest events, or those after a place in the journal; null when it failed.
  async function readEvents(cursor) {
    const r = await call("GET", "/api/activity?" + (cursor === null ? "" : "after=" + cursor + "&") + "limit=" + EVENTS_READ);
    if (!r.ok || !r.data || !Array.isArray(r.data.events) || !Number.isInteger(r.data.next_after)) {
      return null;
    }
    const events = r.data.events.filter((e) => e && Number.isInteger(e.id) && typeof e.ts === "string" && !Number.isNaN(Date.parse(e.ts)))
      .sort((a, b) => a.id - b.id).map((e) => ({ e: e, at: Date.parse(e.ts) }));
    return { events: events, full: r.data.events.length >= EVENTS_READ, next: r.data.next_after, now: Number.isNaN(r.date) ? Date.now() : r.date };
  }

  // pollActivity reads what is new. When the journal ends before the page's place in it (a database put
  // back from a backup), or a full page says that more waits than one read holds, the page takes the
  // newest events afresh and drops what it had: two reads at most.
  async function pollActivity() {
    let read = await readEvents(after);
    const afresh = after === null || (read !== null && (read.next < after || read.full));
    if (afresh && after !== null) {
      read = await readEvents(null);
    }
    if (!read) {
      say($("home-events-status"), old("The activity", readAt.activity), true);
      show("home-events-span", false); // the hour ran up to the time that line gives
      return;
    }
    if (afresh) {
      kept = [];
      since = read.full && read.events.length > 0 ? read.events[0].at : 0;
    }
    for (const ev of read.events) {
      keep(ev);
      if (!afresh && ev.e.kind === "call" && served(ev.e) && read.now - ev.at < LIGHTS) {
        map.flash(ev.e.box);
      }
    }
    after = read.next;
    readAt.activity = new Date();
    showActivity(read.now);
    say($("home-events-status"), "");
  }

  // keep takes an event the panel has a line for. A box back within SETTLED takes its drop away and adds
  // nothing, so a restart of the gateway leaves no trace. A box back after longer came online. Where the
  // read began in the middle of a restart, the drop itself is out of sight.
  function keep(ev) {
    const { box, kind } = ev.e;
    if (typeof box !== "string" || !BOX_RE.test(box) || !(kind === "box_online" || kind === "box_offline" || (kind === "call" && served(ev.e)))) {
      return;
    }
    if (kind === "box_online") {
      const drop = kept.findLast((k) => k.e.box === box && k.e.kind === "box_offline");
      kept = kept.filter((k) => k !== drop);
      if (ev.at - (drop ? drop.at : since) < SETTLED) {
        return;
      }
    }
    kept.push(ev);
    if (kept.length > EVENTS_KEPT) {
      since = kept.shift().at;
    }
  }

  function ago(ms) {
    const minutes = Math.floor(ms / MINUTE);
    const hours = Math.floor(minutes / 60);
    if (minutes < 1) {
      return "under 1 min ago";
    }
    return minutes < 60 ? minutes + " min ago" : hours < 48 ? hours + " h ago" : num(Math.floor(hours / 24)) + " days ago";
  }

  // showActivity writes the lines as of now, newest first, or the plain line of a quiet network. The hour
  // is shorter while the page has fewer events than that.
  function showActivity(now) {
    const minutes = Math.min(COVERS, Math.floor((now - since) / MINUTE));
    const from = minutes < 1 ? since : now - minutes * MINUTE;
    const settledAt = (k) => k.e.kind !== "box_offline" || now - k.at >= SETTLED;
    // The newest settled event stays past the hour, for the quiet line: a drop beside it may yet end.
    const newest = kept.findLast(settledAt);
    kept = kept.filter((k) => k === newest || k.at >= now - COVERS * MINUTE);
    const words = (events) => (events[0].kind === "call" ? callsText(events) : eventText(events[events.length - 1]));
    const settled = kept.filter(settledAt);
    const lines = new Map(); // box and kind -> its line, the latest last
    for (const k of settled) {
      if (k.at >= from) {
        const key = k.e.box + " " + k.e.kind;
        const events = lines.has(key) ? lines.get(key).events : [];
        events.push(k.e);
        lines.delete(key);
        lines.set(key, { key: key, events: events, at: k.at });
      }
    }
    const shown = [...lines.values()].reverse().slice(0, EVENT_LINES).map((l) => ({ key: l.key, did: did(l.events), at: l.at, ago: ago(now - l.at) }));
    writeLines(shown);
    const period = "In the last " + (minutes === COVERS ? "hour" : minutes > 0 ? minutes + " min" : Math.max(1, Math.ceil((now - since) / 1000)) + " s");
    setText($("home-events-span"), period);
    show("home-events-span", shown.length > 0);
    show("home-quiet", shown.length === 0);
    if (shown.length === 0) {
      const last = settled[settled.length - 1];
      const text = document.createElement("span");
      text.append("The network is quiet: no box came online or answered a call " + period.replace("In", "in") + ".",
        ...(last ? [" Before that: ", ...words([last.e]), ", " + ago(now - last.at) + "."] : []));
      if ($("home-quiet").textContent !== text.textContent) {
        $("home-quiet").replaceChildren(text);
      }
    }
  }

  // did is what a box did, in a line. Its calls stand in columns: who, how many, how much. The words
  // between them are for a screen reader.
  function did(events) {
    const line = document.createElement("span");
    line.className = "did";
    if (events[0].kind !== "call") {
      line.append(...eventText(events[events.length - 1]));
      return line;
    }
    line.classList.add("calls");
    callsText(events).forEach((text, i) => {
      const part = document.createElement(i === 0 ? "b" : "span");
      part.className = i === 0 ? "" : i % 2 === 0 ? "n" : "visually-hidden";
      part.textContent = text;
      if (i === 4 && /reported/.test(text)) { // words that take more room than a figure, and a short form for a narrow column
        const whole = document.createElement("span");
        const brief = document.createElement("i");
        whole.className = "whole";
        whole.textContent = text;
        brief.className = "brief";
        brief.setAttribute("aria-hidden", "true"); // the words are read out
        brief.title = text;
        brief.dataset.brief = /^\d/.test(text) ? text.replace(/ tokens? .*/, "+ tokens") : "– tokens";
        part.classList.add("some");
        part.replaceChildren(whole, brief);
      }
      line.append(part);
    });
    return line;
  }

  // writeLines puts the lines in the list. A line that is there already keeps its row, and a text that
  // has not changed is left alone, so a selection in it holds.
  const rows = new Map(); // key -> its row
  function writeLines(lines) {
    const list = $("home-events");
    const keys = new Set(lines.map((l) => l.key));
    for (const [key, li] of rows) {
      if (!keys.has(key)) {
        li.remove();
        rows.delete(key);
      }
    }
    lines.forEach((l, i) => {
      let li = rows.get(l.key);
      if (!li) {
        li = document.createElement("li");
        li.append(document.createElement("span"), " ", document.createElement("time"));
        rows.set(l.key, li);
      }
      if (li.firstElementChild.textContent !== l.did.textContent) {
        li.firstElementChild.replaceWith(l.did);
      }
      li.lastElementChild.dateTime = new Date(l.at).toISOString();
      setText(li.lastElementChild, l.ago);
      if (list.children[i] !== li) {
        list.insertBefore(li, list.children[i] || null);
      }
    });
    show(list, lines.length > 0);
  }

  // The map is laid out for the drawing's size and the page's font. Beside it the activity grows and
  // under it the list opens, so its size also changes while the screen's stays. A phone also tells of a
  // resize when its address bar comes or goes, and then the drawing keeps its size and its layout.
  let laidOut = "";
  function layOut() {
    const size = [$("net").clientWidth, $("net").clientHeight, window.devicePixelRatio].join(" ");
    if (size !== laidOut) {
      laidOut = size;
      map.resize();
      window.dispatchEvent(new Event("ct-map"));
    }
  }
  window.addEventListener("resize", layOut);
  new ResizeObserver(layOut).observe($("net"));
  document.fonts.ready.then(() => {
    laidOut = "";
    layOut();
  });

  // ---- The two doors ----

  // Each form stands behind a door and shows one step at a time, and one door is open at a time. A door that
  // closes keeps its step and what was typed. The steps stay out of the browser's history, so its Back
  // button goes where it goes on any page.
  const doors = [...document.querySelectorAll("[data-door]")];
  const share = $("share-your-computer");
  const user = $("get-an-api-key");
  const begin = new Map(doors.map((d) => [d, d.querySelector("[data-open]")]));
  const begins = new Map(doors.map((d) => [d, begin.get(d).textContent]));
  const stepOf = (d) => Number(d.dataset.now);

  // mask hides again what Show made readable, since a step that was left may come back on a projector.
  function mask() {
    showInvite(false);
    showStartOwnerKey(false);
    revealSecret("owner-key-value", false);
    revealSecret("key-value", false);
    renderExamples();
  }

  // reached counts a step of the two doors by its name alone (ADR 0087), once for each page view. The first
  // name of a door is its opening.
  const COUNTS = { share: ["share_opened", "share_step_2", "share_step_3", "share_step_4"], key: ["key_opened"] };
  const steps = new Set();
  function reached(step) {
    if (!steps.has(step)) {
      steps.add(step);
      CT.visit(step);
    }
  }

  // turn shows step n of a door. The last one stands outside the form, and pollStatus and the answers of the
  // server decide what it holds.
  function turn(d, n) {
    if (d === share && n > 1) {
      reached(COUNTS.share[n - 1]);
    }
    const last = d.querySelectorAll("[data-step]").length;
    mask();
    d.dataset.now = n;
    setText(d.querySelector("[data-at]"), String(n));
    show(d.querySelector(".steps > form"), n < last);
    d.querySelector("form [data-back]").disabled = n === 1;
    show(d.querySelector("[data-next]"), d === share ? n < last - 1 : consumerKey !== "");
    show(d.querySelector(".steps > form .walk [type=submit]"), n === last - 1);
    setText(begin.get(d), n === 1 ? begins.get(d) : "Continue, step " + n + " of " + last);
  }

  // seen tells whether an element is laid out. Safari has checkVisibility from 17.4 on alone.
  const seen = (el) => el.getClientRects().length > 0;

  // head is what a step begins with: its question, the latest of its panels, or Start again under neither.
  const head = (d) => [...d.querySelectorAll('.steps [tabindex="-1"]')].filter(seen).pop() || $("start-again");

  // bring scrolls to the start of a part that is not whole on the screen above the taskbar.
  function bring(part) {
    const r = part.getBoundingClientRect();
    if (r.top < 0 || r.bottom > document.querySelector("nav.task").getBoundingClientRect().top) {
      part.scrollIntoView({ block: "start" });
    }
  }

  // land brings a part into sight and takes the focus into it. Behind a closed door it does neither.
  function land(part, el) {
    if (seen(el)) {
      bring(part);
      el.scrollIntoView({ block: "nearest" }); // a part may be taller than the screen
      el.focus({ preventScroll: true });
    }
  }

  function goTo(d, n) {
    turn(d, n);
    land(d, head(d));
  }

  function openDoor(name) {
    if (name) {
      reached(COUNTS[name][0]);
    }
    if (doors.some((d) => d.classList.contains("open") && d.dataset.door !== name)) {
      mask();
    }
    for (const d of doors) {
      d.classList.toggle("open", d.dataset.door === name);
    }
    $("doors").classList.toggle("has-open", name !== "");
    // The open door stands first, on the screen and for the Tab key alike.
    const order = [...doors].sort((a, b) => Number(b.dataset.door === name) - Number(a.dataset.door === name));
    if ($("doors").firstElementChild !== order[0]) {
      $("doors").prepend(order[0]);
    }
    if (name === "share") {
      news("");
    }
    CTShowcase.mark(); // one door may take the other's place on the screen without a scroll
  }

  // news tells what happened to an enrollment while its door was closed: on the door, on its button in the
  // taskbar, which lights up, and to a screen reader. Opening the door takes it away.
  const sharePart = document.querySelector('nav.task a[href="#share-your-computer"]');
  function news(text) {
    if (text && share.classList.contains("open")) {
      return;
    }
    setText($("share-news"), text);
    show("share-news", text !== "");
    sharePart.classList.toggle("calls", text !== "");
    if (text) {
      sharePart.title = text;
      announce(text);
    } else {
      sharePart.removeAttribute("title");
    }
  }

  // openAt opens the door that a fragment names, or that holds what it names, and returns the first kind.
  function openAt(hash) {
    const el = document.getElementById(hash.slice(1));
    const d = el && el.closest("[data-door]");
    if (d) {
      openDoor(d.dataset.door);
    }
    return el === d ? d : null;
  }

  document.addEventListener("click", (ev) => {
    const el = ev.target instanceof Element ? ev.target.closest('a[href^="#"], [data-open], [data-shut], [data-back], [data-next]') : null;
    if (!el) {
      return;
    }
    const d = el.closest("[data-door]");
    if (el.matches("a")) {
      const to = openAt(el.hash);
      if (to) {
        window.setTimeout(() => land(to, head(to))); // the browser goes there first, and drops the focus
      }
    } else if (el.matches("[data-open]")) {
      openDoor(el.dataset.open);
      land(d, head(d));
    } else if (el.matches("[data-shut]")) {
      openDoor("");
      land(d, begin.get(d));
    } else if (el.matches("[data-back]")) {
      goTo(d, stepOf(d) - 1);
    } else {
      next(d);
    }
  });
  window.addEventListener("hashchange", () => {
    const to = openAt(location.hash);
    if (takeInvite()) { // a link opened in this tab once more
      land(to, head(to));
    }
  });

  function next(d) {
    if (d !== share || stepOf(d) !== 2 || invited()) {
      goTo(d, stepOf(d) + 1);
    }
  }

  // ---- Share your computer ----

  const rawRef = (new URLSearchParams(location.search).get("ref") || "").trim().toLowerCase();
  const referredBy = rawRef.length >= 3 && rawRef.length <= 32 && BOX_RE.test(rawRef) ? rawRef : "";
  if (referredBy) {
    const note = $("referral-note");
    const who = document.createElement("strong");
    who.textContent = referredBy;
    note.replaceChildren(
      document.createTextNode("Invited by "),
      who,
      document.createTextNode(": once your computer answers its first call for another key, they receive the Friend Bringer badge.")
    );
    show(note, true);
    for (const a of share.querySelectorAll('a[href^="mailto:"]')) { // the body stands last in it
      a.href += encodeURIComponent("\r\nInvited by: " + referredBy + "\r\n");
    }
  }

  // An invite's link brings its code into the field (invite-link.js). While that is in place the first two
  // steps leave out what is about getting one or choosing a gateway, since it works on this gateway alone.
  const INVITE = /^cti_[a-z2-7]{52}$/;
  setText($("invite-placed").firstElementChild, referredBy ? referredBy + " invited you: your invite is in place." : "Your invite is in place.");
  const overThere = $("invite-there").textContent;
  function invitePlaced(on) {
    share.classList.toggle("placed", on);
    setText($("invite-there"), on ? "Open " + (referredBy ? referredBy + "'s" : "your") + " link on the computer you want to share: the last step is a command to paste there." : overThere);
  }

  // Whoever begins on a phone sends the page on to the computer: by the phone's own way to share, or as a link to
  // paste. Whoever invited them goes along, for the badge. An invite stays in the message that it came in, since the
  // page keeps it out of its address.
  $("send-page").addEventListener("click", async () => {
    const link = location.origin + "/" + (referredBy ? "?ref=" + referredBy : "") + "#share-your-computer";
    try {
      if (typeof navigator.share === "function") {
        await navigator.share({ title: "Share your computer", url: link });
      } else {
        await navigator.clipboard.writeText(link);
        setText($("send-page"), "Link copied: paste it into a message");
      }
    } catch (e) {
      if (!e || e.name !== "AbortError") { // the visitor closed the phone's list
        setText($("send-page"), "On your computer, open " + location.host);
      }
    }
  });

  function takeInvite() {
    const code = window.CTInvite.take();
    if (code === null) {
      return false;
    }
    if (INVITE.test(code)) {
      $("invite").value = code;
      forgive("invite");
      invitePlaced(true);
    } else {
      say($("invite-lost"), "A part of the invite code is missing from this link. Ask " + (referredBy || "whoever sent it") + " to send it again.", true);
    }
    return true;
  }

  $("invite-change").addEventListener("click", () => {
    invitePlaced(false);
    $("invite").focus();
  });

  // A page loaded anew has no code any more, neither in the address nor in the field.
  const [visit] = performance.getEntriesByType("navigation");
  if (referredBy && !$("invite").value && visit && (visit.type === "reload" || visit.type === "back_forward")) {
    say($("invite-lost"), "If " + referredBy + "'s link brought an invite code, open the link again: a reload clears the code.");
  }

  // Choose your gateway: the hub's list of community gateways. This page's own is chosen, and each
  // other online one is a plain link to its own page, so no code, key, invite or referral goes along.
  // Names, places and addresses are the gateways' to set: they go in as isolated text, and a link
  // takes an origin alone.
  const MAX_GATEWAYS = 24;
  const gatewayPoller = poller(loadGateways, 15000);

  function gatewayOrigin(raw) {
    let u;
    try {
      u = new URL(raw);
    } catch (e) {
      return "";
    }
    const secure = u.protocol === "https:" || (u.protocol === "http:" && location.protocol === "http:");
    const bare = !u.username && !u.password && u.pathname === "/" && !u.search && !u.hash;
    return secure && bare && u.host ? u.origin : "";
  }

  function enrollsOn(name) {
    const line = $("enroll-gateway");
    if (!name) {
      line.textContent = "Your computer will join " + siteHost + ".";
      return;
    }
    const who = document.createElement("bdi");
    who.textContent = name;
    line.replaceChildren("Your computer will join ", who, ", " + siteHost + ".");
  }

  function gatewayItem(gw, origin) {
    const open = !gw.self && gw.status === "online";
    const li = document.createElement("li");
    const card = document.createElement(open ? "a" : "div");
    card.className = "gateway-option";
    if (open) {
      card.href = origin + "/#share-your-computer";
      card.rel = "noopener noreferrer";
    } else if (gw.self) {
      card.setAttribute("aria-current", "true");
    }
    const part = (tag, cls, text) => {
      const el = document.createElement(tag);
      el.className = cls;
      el.textContent = text;
      card.append(el);
    };
    part("bdi", "gateway-name", gw.name || gw.id || siteHost);
    // A gateway sets its own name. Its id is fixed at the hub from enrollment on.
    if (!gw.self && typeof gw.id === "string" && gw.id) {
      part("span", "gateway-id", "ID: " + gw.id);
    }
    if (typeof gw.location === "string" && gw.location) {
      part("bdi", "gateway-place", gw.location);
    }
    const count = (n) => (Number.isInteger(n) && n >= 0 ? num(n) : "\u2013");
    part("span", "gateway-state", (gw.status === "online" ? "Online" : "Offline") + ", " + count(gw.online_boxes) + " of " +
      count(gw.total_boxes) + " boxes online");
    part("span", "gateway-host", gw.self ? siteHost : new URL(origin).host);
    if (gw.self) {
      part("span", "gateway-chosen", "Chosen: this page");
    } else if (open && gw.open_to_members === false) {
      part("span", "gateway-members", "Members chosen by its steward");
    }
    li.append(card);
    return li;
  }

  async function loadGateways() {
    const r = await call("GET", "/api/constellation");
    const list = r.ok && r.data && Array.isArray(r.data.gateways) ? r.data.gateways.filter((g) => g && typeof g === "object") : [];
    const self = list.find((g) => g.self === true);
    if (!self) {
      say($("gateway-status"), "The list of gateways did not load. Trying again; the form below works meanwhile.");
      return;
    }
    gatewayPoller.stop();
    const usable = list.map((g) => [g, g.self === true ? location.origin : gatewayOrigin(g.public_url)]).filter((e) => e[1]);
    const shown = usable.slice(0, MAX_GATEWAYS);
    $("gateway-list").replaceChildren(...shown.map((e) => gatewayItem(e[0], e[1])));
    const missing = list.length - shown.length;
    say($("gateway-status"), missing > 0 ? plural(missing, "more gateway is", "more gateways are") + " listed on the dashboard." : "");
    enrollsOn(typeof self.name === "string" ? self.name : "");
  }
  enrollsOn("");
  gatewayPoller.start();

  const en = { code: "", secret: "", state: "", invite: "", box: "", display: "", lastMessage: "", ownerKey: "" };
  const statusPoller = poller(pollStatus, STATUS_EVERY);

  const boxInput = $("box");

  // The card beside the steps fills in as somebody types, as the box's own card will show it.
  function fillCard() {
    const name = boxInput.value.trim().toLowerCase();
    const card = share.querySelector(".who");
    setText($("boxname-preview"), name || "yourbox");
    setText(card.querySelector("[data-name]"), $("display-name").value.trim() || name);
    card.querySelector("[data-host]").replaceChildren(name + ".", document.createElement("wbr"), siteHost);
    setText(card.querySelector("[data-place]"), $("location").value.trim());
    show(card, name !== "");
  }

  // An answer about one of these fields shows beside it, until somebody types in it or sends the form again.
  const FIELDS = ["invite", "start-owner-key", "box", "location"];

  const answerOf = (field) => $(field.getAttribute("aria-describedby").split(" ")[0]); // the ids "box-..." belong to the cards

  function forgive(id) {
    $(id).removeAttribute("aria-invalid");
    say(answerOf($(id)), "");
    if (id === "invite") {
      say($("invite-lost"), "");
    }
  }

  for (const id of FIELDS) {
    $(id).addEventListener("input", () => forgive(id));
  }
  for (const id of ["box", "display-name", "location"]) {
    $(id).addEventListener("input", fillCard);
  }

  // refuse opens the step that holds a field and says beside it what is wrong.
  function refuse(id, text) {
    const field = $(id);
    const step = Number(field.closest("[data-step]").dataset.step);
    if (step === 2) {
      invitePlaced(false); // the field shows with what is wrong
    }
    if (stepOf(share) !== step) {
      turn(share, step);
      bring(share);
    }
    const fold = field.closest("details");
    if (fold) {
      fold.open = true;
    }
    field.setAttribute("aria-invalid", "true");
    say(answerOf(field), text, true);
    field.closest(".field").scrollIntoView({ block: "nearest" });
    field.focus({ preventScroll: true });
  }

  // fieldOf is the field that a refusal of /api/enroll is about, by how enroll.go and invites.go word it, or
  // null.
  function fieldOf(r) {
    if (r.status === 429 && /^too many tries with this invite/.test(r.message)) {
      return "invite";
    }
    const about = [[/^invalid invite|^invite already used|^this invite has ended|^invites from owners /, "invite"], [/^invalid owner key|^box name is taken/, "start-owner-key"],
      [/^box name|^box is disabled/, "box"], [/^location/, "location"]];
    const found = r.status === 400 || r.status === 403 || r.status === 409 ? about.find((a) => a[0].test(r.message)) : null;
    return found ? found[1] : null;
  }

  // busy disables buttons while a request runs, and returns what ends that. A browser takes the focus from a
  // button that is disabled, so the end gives it back.
  function busy(...buttons) {
    const at = document.activeElement;
    buttons.forEach((b) => (b.disabled = true));
    return () => {
      buttons.forEach((b) => (b.disabled = false));
      if (document.activeElement === document.body) {
        at.focus({ preventScroll: true });
      }
    };
  }

  // invited tells whether the second step holds what an enrollment needs, and asks for it when it does not.
  function invited() {
    if ($("invite").value.trim() || $("start-owner-key").value.trim()) {
      return true;
    }
    refuse("invite", "Enter an invite code. To bring back a box of yours, enter its owner key.");
    return false;
  }

  // The invite and recovery owner key are masked like passwords, since the form may be on a
  // projector and anyone who reads them can start enrollment. Show reveals them while typed, and
  // each turn to another step masks them.
  function showInvite(on) {
    $("invite").type = on ? "text" : "password";
    $("invite-show").setAttribute("aria-pressed", on ? "true" : "false");
    $("invite-show").textContent = on ? "Hide" : "Show";
  }
  $("invite-show").addEventListener("click", () => showInvite($("invite-show").getAttribute("aria-pressed") !== "true"));

  function showStartOwnerKey(on) {
    $("start-owner-key").type = on ? "text" : "password";
    $("start-owner-key-show").setAttribute("aria-pressed", on ? "true" : "false");
    $("start-owner-key-show").textContent = on ? "Hide" : "Show";
  }
  $("start-owner-key-show").addEventListener("click", () =>
    showStartOwnerKey($("start-owner-key-show").getAttribute("aria-pressed") !== "true")
  );

  function clearEnrollment() {
    statusPoller.stop();
    en.code = "";
    en.secret = "";
    en.state = "";
    en.lastMessage = "";
    en.ownerKey = "";
    askWhy("", "");
    offerOnline("", "");
    for (const id of ["enroll-command", "enroll-machine", "enroll-expired", "enroll-live", "taken", "owner-place", "proved", "owner-key-once", "owner-key-kept"]) {
      show(id, false);
    }
    for (const id of ["command", "command-windows", "waiting-status", "confirm-message", "owner-message", "expired-message", "owner-key-value", "live-address", "live-api"]) {
      $(id).textContent = "";
    }
    $("machine-facts").replaceChildren();
    forgetSecret("owner-key-value");
    $("confirm-code").value = "";
    $("owner-key").value = "";
    $("start-owner-key").value = "";
    $("confirm-button").disabled = false;
    show("start-again", true);
    $("start-again").classList.remove("go");
  }

  $("enroll-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (stepOf(share) < 3) { // Enter in a field of the second step
      next(share);
      return;
    }
    const box = boxInput.value.trim().toLowerCase();
    if (!invited()) {
      return;
    }
    if (box.length < 3 || box.length > 32 || !BOX_RE.test(box)) {
      refuse("box", "A box name has 3 to 32 lowercase letters, digits and hyphens, and starts and ends with a letter or digit.");
      return;
    }
    boxInput.value = box;
    await start({ invite: $("invite").value.trim(), box: box, display: $("display-name").value.trim() }, $("start-owner-key").value.trim(), false);
  });

  $("owner-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const key = $("owner-key").value.trim();
    if (!key) {
      say($("owner-message"), "Enter the box's owner key.", true);
      $("owner-key").focus();
      return;
    }
    await start({ invite: en.invite, box: en.box, display: en.display }, key, true);
  });

  $("owner-location").addEventListener("input", () => {
    $("location").value = $("owner-location").value;
    fillCard();
  });

  // start begins an enrollment. A declared location goes with it when the field holds one. From the
  // taken-name form it always goes once that form shows the box's own: left alone it keeps the box's
  // location, emptied it clears it. Without one the gateway keeps a re-enrolled box's existing location.
  async function start(f, ownerKey, fromTaken) {
    const msg = fromTaken ? $("owner-message") : $("start-message");
    const done = busy($("start-button"), $("owner-button"));
    FIELDS.forEach(forgive);
    say(msg, "Starting.");
    const body = { invite: f.invite, box: f.box, display_name: f.display };
    const place = $("location").value.trim();
    if (place || (fromTaken && !$("owner-place").hidden)) {
      body.location = place;
    }
    if (ownerKey) {
      body.owner_key = ownerKey;
    }
    if (referredBy && referredBy !== f.box) {
      body.referred_by = referredBy;
    }
    const r = await call("POST", "/api/enroll/start", { body: body });
    done();
    if (!r.ok || !r.data || !r.data.code || !r.data.browser_secret) {
      const field = fieldOf(r);
      if (field && (!fromTaken || field === "invite")) {
        say(msg, "");
        if (fromTaken) {
          clearEnrollment(); // the command that waits is of that invite
        }
        refuse(field, r.words);
        return;
      }
      say(msg, r.words || "The command did not arrive. Press the button again.", true);
      if (field) {
        $(field === "location" ? "owner-location" : "owner-key").focus();
      }
      return;
    }
    clearEnrollment();
    say($("start-message"), "");
    en.invite = f.invite;
    en.box = f.box;
    en.display = f.display;
    en.code = r.data.code;
    en.secret = r.data.browser_secret;
    en.state = "waiting";
    en.ownerKey = r.data.proved ? ownerKey : "";
    showCommand(r.data.command);
    const taken = r.data.taken && !r.data.proved;
    show("taken", taken);
    show("proved", !!r.data.proved);
    $("waiting-status").textContent = "Checking every 2 seconds.";
    show("enroll-command", true);
    CT.visit("share_command_shown");
    statusPoller.start(); // first, so that no fault in what the page shows can stop an enrollment
    goTo(share, 4);
    if (taken && place) {
      showPlace(place);
    } else if (taken) {
      prefillLocation(f.box);
    }
  }

  // showPlace puts a location in the taken-name form, where the third step's field is out of sight.
  function showPlace(place) {
    $("location").value = place;
    $("owner-location").value = place;
    show("owner-place", true);
    fillCard();
  }

  // prefillLocation shows a taken box's declared location, so the owner key keeps it unless the
  // producer changes the field.
  async function prefillLocation(box) {
    const r = await call("GET", "/api/boxes/" + encodeURIComponent(box));
    if (r.ok && r.data && typeof r.data.location === "string" && !$("location").value.trim() && en.box === box && en.state === "waiting") {
      showPlace(r.data.location);
    }
  }

  async function pollStatus() {
    const code = en.code;
    if (!code) {
      return;
    }
    // The code goes in a header, which Caddy keeps out of its logs, never in the URL.
    const r = await call("GET", "/api/enroll/status", {
      headers: { "X-Enroll-Code": code, "X-Browser-Secret": en.secret },
    });
    if (code !== en.code) {
      return; // a new enrollment started meanwhile
    }
    const waiting = $("waiting-status");
    if (!r.ok) {
      if (r.status === 404 || r.status === 410) {
        expire(r.words);
      } else {
        say(waiting, r.status === 0 ? "Cannot reach the server. Trying again." : r.words, true);
      }
      return;
    }
    const s = r.data || {};
    if (s.state === "waiting") {
      const until = s.expires_at ? new Date(s.expires_at) : null;
      say(waiting, "Checking every 2 seconds." + (until ? " The code works until " + clock(until) + "." : ""));
    } else if (s.state === "redeemed") {
      say(waiting, "Your computer ran the command.");
      if (en.state !== "redeemed") {
        en.state = "redeemed";
        renderMachine(s.machine || {});
        show("enroll-machine", true);
        CT.visit("share_command_ran");
        land($("enroll-machine"), $("confirm-code"));
        news("Your computer ran the command. Continue here to confirm it.");
      }
    } else if (s.state === "expired") {
      expire(en.lastMessage || EXPIRED);
    } else if (s.state === "confirmed") {
      statusPoller.stop();
    }
  }

  function fact(dl, label, value) {
    if (value === "" || value === undefined || value === null) {
      return;
    }
    const div = document.createElement("div");
    const dt = document.createElement("dt");
    const dd = document.createElement("dd");
    dt.textContent = label;
    if (value instanceof Node) {
      dd.append(value);
    } else {
      dd.textContent = String(value);
    }
    div.append(dt, dd);
    dl.append(div);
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

  function modelList(models) {
    const ul = document.createElement("ul");
    ul.className = "models";
    for (const m of models || []) {
      const li = document.createElement("li");
      const name = document.createElement("span");
      name.textContent = m.name || "";
      li.append(name);
      const d = modelDetail(m);
      if (d) {
        const detail = document.createElement("span");
        detail.textContent = " (" + d + ")";
        li.append(detail);
      }
      ul.append(li);
    }
    return ul;
  }

  function renderMachine(m) {
    $("live-figure").src = CT.figure({ hardware: m.hardware }).awake; // it stands in its window at the end
    const dl = $("machine-facts");
    dl.replaceChildren();
    const h = m.hardware || {};
    const e = m.engine;
    fact(dl, "Computer", m.hostname);
    fact(dl, "Chip", h.chip);
    fact(dl, "Memory", h.memory_gb ? num(h.memory_gb) + " GB" : "");
    fact(dl, "GPU cores", h.gpu_cores ? num(h.gpu_cores) : "");
    fact(dl, "System", [h.os, h.arch].filter(Boolean).join(", "));
    fact(dl, "Engine", e ? [e.name, e.version].filter(Boolean).join(" ") : "");
    if (m.models && m.models.length) {
      fact(dl, m.models.length === 1 ? "Model shared" : "Models shared", modelList(m.models));
    }
  }

  $("confirm-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const msg = $("confirm-message");
    const input = $("confirm-code");
    const typed = input.value.trim();
    if (!typed) {
      say(msg, "Type the confirmation code from your terminal first.", true);
      input.focus();
      return;
    }
    const code = en.code;
    if (!code) {
      return;
    }
    const done = busy($("confirm-button"));
    say(msg, "Checking the code.");
    const r = await call("POST", "/api/enroll/confirm", {
      body: { code: code, confirm_code: typed },
      headers: { "X-Browser-Secret": en.secret },
    });
    done();
    if (code !== en.code) {
      return; // the producer started again meanwhile; this answer is for the old code
    }
    if (r.ok && r.data) {
      live(r.data);
      return;
    }
    if (r.status === 410) {
      expire(r.words);
      return;
    }
    if (fieldOf(r) === "invite") { // it ended since the start, and the command with it
      clearEnrollment();
      refuse("invite", r.words);
      return;
    }
    say(msg, r.words, true);
    en.lastMessage = r.words;
    input.select();
    statusPoller.now(); // the fifth wrong code expires the enrollment; the status shows it
  });

  function live(d) {
    statusPoller.stop();
    en.code = "";
    en.secret = "";
    en.state = "confirmed";
    if ($("invite").value.trim() === en.invite) { // used up; a link opened since the start has brought another
      $("invite").value = "";
      invitePlaced(false);
    }
    en.invite = "";
    show("enroll-command", false);
    show("enroll-machine", false);
    $("live-address").textContent = d.address || "";
    $("live-api").textContent = d.address ? d.address + "/v1" : "";
    if (d.owner_key) {
      setSecret("owner-key-value", d.owner_key);
      show("owner-key-once", true);
      show("owner-key-kept", false);
    } else {
      $("owner-key-kept").textContent = d.message || "";
      show("owner-key-kept", !!d.message);
      show("owner-key-once", false);
    }
    if (typeof d.box === "string" && BOX_RE.test(d.box)) {
      $("live-card-link").setAttribute("href", "/dashboard#" + d.box);
      $("live-hero-link").setAttribute("href", "/hero/" + d.box);
      $("live-friend-link").setAttribute("href", "/hero/" + d.box + "#invite-a-friend");
      $("live-name").textContent = d.box;
      offerWhy(d.box, d.owner_key || "", en.ownerKey);
    }
    en.ownerKey = "";
    show("enroll-live", true);
    CT.visit("share_computer_confirmed");
    show("start-again", false);
    land(share, $("live-title"));
    news("Your computer has joined." + (d.owner_key ? " Continue here to save its owner key: the page shows it once." : ""));
  }

  // ---- Why do you share it? (ADR 0100) ----

  let why = null; // {box, key} while the last step asks

  function askWhy(box, key) {
    why = box && key ? { box: box, key: key } : null;
    $("why").value = "";
    $("why").disabled = $("why-save").disabled = $("why-leave").disabled = false;
    say($("why-message"), "");
    show("why-form", !!why);
  }

  // offerWhy asks the owner of a new computer. One that came back is asked with the key that its owner typed, once its
  // public card says that it has no sentence.
  async function offerWhy(box, newKey, typedKey) {
    askWhy(box, newKey);
    if (newKey || !typedKey) {
      return;
    }
    const r = await call("GET", "/api/boxes/" + encodeURIComponent(box));
    if (en.state !== "confirmed" || $("live-name").textContent !== box) {
      return;
    }
    if (r.ok && r.data && r.data.description === "") {
      askWhy(box, typedKey);
    } else {
      offerOnline(box, typedKey);
    }
  }

  // ---- Go online (ADR 0104) ----

  // The question comes first. Once it is answered or left out, one line in its place offers the owner to show that they
  // are here too, with the key that the page holds anyway. Whoever is signed in for this box on this browser needs none.
  let mine = { box: "", key: "" };

  function offerOnline(box, key) {
    const wanted = !!key && !CTPresence.boxes().has(box);
    mine = wanted ? { box: box, key: key } : { box: "", key: "" };
    say($("live-online-result"), "");
    show("live-online", wanted);
    drawOnline();
  }

  CTPresence.onChange(() => {
    if (CTPresence.boxes().has(mine.box)) {
      mine.key = "";
    }
  });
  const drawOnline = CTPresence.offer($("live-online"), () => Object.assign({ say: (words, bad) => say($("live-online-result"), words, bad) }, mine));

  // whySays ends each answer with the way to "Edit profile", in a tab of its own: this one shows the owner key.
  function whySays(box, isError, ...text) {
    const a = document.createElement("a");
    a.href = "/hero/" + box + "#edit-profile";
    a.target = "_blank";
    a.rel = "noopener";
    a.textContent = "Edit profile";
    say($("why-message"), "", isError);
    $("why-message").append(...text, " ", a, ".");
  }

  // whyAnswered moves the focus on, unless the owner has turned to something else, such as the owner key.
  function whyAnswered(...text) {
    const at = document.activeElement;
    whySays(why.box, false, ...text, "have your owner key ready and press");
    offerOnline(why.box, why.key);
    why = null;
    if (at === document.body || $("why-form").contains(at)) {
      $("live-hero-link").focus({ preventScroll: true });
    }
    show("why-form", false);
  }

  $("why-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const asked = why;
    const words = $("why").value.trim();
    if (!asked || $("why-save").disabled) {
      return;
    }
    if (!words || /ctk_/i.test(words)) { // "Save it now" above speaks of the owner key, so it may land here
      say($("why-message"), words ? "This looks like your owner key. Keep it to yourself, and write your sentence here." : "Write your sentence first, or press Leave it out.", true);
      $("why").focus();
      return;
    }
    const done = busy($("why-save"), $("why-leave"), $("why"));
    say($("why-message"), "Saving your sentence.");
    const r = await call("PATCH", "/api/boxes/" + encodeURIComponent(asked.box), { headers: { Authorization: "Bearer " + asked.key }, body: { description: words } });
    if (why !== asked) {
      return; // its owner has gone on to the next computer
    }
    done();
    if (!r.ok || !r.data) {
      whySays(asked.box, true, "Your sentence is not saved yet. " + (r.words || "Try again in a minute.") + " You can also add it later:");
      return;
    }
    whyAnswered("Your sentence is saved. Everyone can read it now: “", CT.place(r.data.description || words), "” To change it later, ");
  });

  $("why-leave").addEventListener("click", () => whyAnswered("Left out. If a sentence comes to you later, "));

  const EXPIRED = "This code has expired. Press Start again for a new one.";
  function expire(message) {
    statusPoller.stop();
    en.code = "";
    en.secret = "";
    en.state = "expired";
    en.ownerKey = "";
    show("enroll-command", false);
    show("enroll-machine", false);
    say($("expired-message"), message || EXPIRED, true);
    show("enroll-expired", true);
    $("start-again").classList.add("go");
    land(share, $("start-again"));
    news($("expired-message").textContent);
  }

  $("start-again").addEventListener("click", () => {
    clearEnrollment();
    goTo(share, $("invite").value.trim() ? 3 : 2); // an owner key left the page with the command it began
  });

  $("share-another").addEventListener("click", () => {
    clearEnrollment();
    goTo(share, 1);
  });

  // ---- Get an API key ----

  let consumerKey = "";

  $("accept").addEventListener("change", () => {
    if ($("accept").checked) {
      say($("key-message"), "");
    }
  });

  // The two links carry the key in the fragment, which never reaches a server, and only while
  // they are followed; each page takes the key from it and removes it from the address bar. The
  // browser's history keeps the keyed address (ledger ruling 7e), which the panel says.
  keyOnClick($("key-dashboard"), () => (consumerKey ? "/dashboard#k=" + encodeURIComponent(consumerKey) : ""));
  keyOnClick($("key-messenger"), () => (consumerKey ? "/messenger#k=" + encodeURIComponent(consumerKey) : ""));

  function retryDate(r) {
    if (r.data && typeof r.data.retry_at === "string") {
      const d = new Date(r.data.retry_at);
      if (!Number.isNaN(d.getTime())) {
        return d;
      }
    }
    const wait = Number.parseInt(r.retryAfter || "", 10);
    if (Number.isFinite(wait) && wait > 0) {
      return new Date(Date.now() + wait * 1000);
    }
    return null;
  }

  function localHHMM(d) {
    return d.toLocaleTimeString("en-CA", { hour: "2-digit", minute: "2-digit", hour12: false });
  }

  function showKeyRefusal(msg, text) {
    const link = document.createElement("a");
    link.href = "/messenger";
    link.textContent = "Open the messenger";
    msg.replaceChildren(document.createTextNode(text + " "), link, document.createTextNode("."));
    msg.classList.add("error");
  }

  $("key-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const msg = $("key-message");
    if (!$("accept").checked) {
      say(msg, "Tick the box to accept the notice first.", true);
      $("accept").focus();
      return;
    }
    const btn = $("key-button");
    const done = busy(btn);
    say(msg, "Getting a key.");
    const r = await call("POST", "/api/keys", { body: { accept: true, label: $("key-label").value.trim() } });
    if (!r.ok || !r.data || !r.data.key) {
      done();
      if (r.status === 429) {
        const at = retryDate(r);
        const text = at
          ? "Your network has used its new keys for this hour. Try again at " + localHHMM(at) + ", or paste a key you saved."
          : "Your network has used its new keys for this hour. Try again later, or paste a key you saved.";
        showKeyRefusal(msg, text);
      } else if (r.status === 503) {
        showKeyRefusal(msg, "New keys are paused for now. A key that you have already still works.");
      } else {
        say(msg, r.words || "The key did not arrive. Press the button again.", true);
      }
      return;
    }
    consumerKey = r.data.key;
    setSecret("key-value", consumerKey);
    showVouch(typeof r.data.label === "string" && /^[a-z2-7]{6}$/.test(r.data.label) ? r.data.label : "");
    btn.textContent = "Get another key";
    await pollBoxes(); // the examples name the first online box
    renderExamples();
    say(msg, "");
    done();
    show("key-result", true);
    CT.visit("key_made");
    goTo(user, 2);
  });

  // The vouch part names the key by its public label, which the ledger shows too, and links to the
  // dashboard's vouch window with the label in the fragment. The key itself stays out of both.
  let keyLabel = "";
  function showVouch(label) {
    keyLabel = label;
    show("key-vouch", label !== "");
    if (!label) {
      return;
    }
    setText($("key-public-label"), label);
    setText($("key-vouch-link"), location.origin + "/dashboard#vouch=" + label);
    checkVouches();
  }

  // checkVouches reads the key's public vouchers: box names, and steward for the network's steward.
  async function checkVouches() {
    const label = keyLabel;
    const status = $("key-vouch-status");
    say(status, "Checking.");
    const r = await call("GET", "/api/vouches?subject_type=key&subject_id=" + encodeURIComponent(label));
    if (label !== keyLabel) {
      return;
    }
    if (!r.ok || !r.data || !Array.isArray(r.data.vouchers)) {
      say(status, r.words || "The vouches did not load. Press Check again.", true);
      return;
    }
    const steward = r.data.vouchers.includes("steward");
    const boxes = r.data.vouchers.filter((v) => v !== "steward").length;
    const boxText = num(boxes) + (boxes === 1 ? " box" : " boxes");
    let text = "Not vouched yet.";
    if (steward && boxes > 0) {
      text = "Vouched by the steward and " + boxText + ".";
    } else if (steward) {
      text = "Vouched by the steward.";
    } else if (boxes > 0) {
      text = "Vouched by " + boxText + ".";
    }
    say(status, text);
  }
  $("key-vouch-refresh").addEventListener("click", checkVouches);

  // The examples call the first online box.
  function renderExamples() {
    if (!consumerKey) {
      return;
    }
    // An open box first, so a new key's first call is not refused; a vouched-only box only when
    // no open box is online.
    const online = cards.filter((c) => c.status === "online");
    const card = online.find((c) => !c.vouched_only) || online[0] || cards[0];
    let base = location.protocol + "//BOX." + siteHost + "/v1";
    let model = "MODEL";
    if (card && SAFE_BASE.test(card.api_base || "")) {
      base = card.api_base;
      const m = (card.models || []).find((x) => SAFE_MODEL.test(x.name || ""));
      if (m) {
        model = m.name;
      }
    }
    setText(
      $("example-note"),
      card
        ? "The examples call " + card.name + (card.status === "online" ? ", which is online." : ", which is " + (card.status === "paused" ? "paused" : "offline") + " right now.")
        : "Replace BOX and MODEL with a box and model from a card on the dashboard."
    );
    const shown = $("key-show").getAttribute("aria-pressed") === "true";
    const displayedKey = shown ? consumerKey : "ctk_your_key";
    const curlWith = (k) =>
      "curl " + base + "/chat/completions \\\n" +
      '  -H "Authorization: Bearer ' + k + '" \\\n' +
      '  -H "Content-Type: application/json" \\\n' +
      "  -d '{\n" +
      '    "model": "' + model + '",\n' +
      '    "messages": [{"role": "user", "content": "Hello"}],\n' +
      '    "stream": true\n' +
      "  }'";
    const pythonWith = (k) =>
      "from openai import OpenAI\n\n" +
      "client = OpenAI(\n" +
      '    base_url="' + base + '",\n' +
      '    api_key="' + k + '",\n' +
      ")\n" +
      "stream = client.chat.completions.create(\n" +
      '    model="' + model + '",\n' +
      '    messages=[{"role": "user", "content": "Hello"}],\n' +
      "    stream=True,\n" +
      ")\n" +
      "for chunk in stream:\n" +
      "    if chunk.choices and chunk.choices[0].delta.content:\n" +
      '        print(chunk.choices[0].delta.content, end="", flush=True)\n' +
      "print()";
    setSecretText("example-curl", curlWith(consumerKey), curlWith(displayedKey));
    setSecretText("example-python", pythonWith(consumerKey), pythonWith(displayedKey));
  }

  networkPoller.start();

  for (const d of doors) {
    for (const legend of d.querySelectorAll("legend")) { // it takes the focus, and is read with the count
      legend.tabIndex = -1;
      legend.setAttribute("aria-describedby", d.querySelector(".count").id);
    }
    turn(d, 1);
  }
  fillCard();
  takeInvite();
  const asked = openAt(location.hash);
  if (asked) {
    asked.scrollIntoView({ block: "start", behavior: "instant" });
    window.addEventListener("load", () => window.setTimeout(() => { // the browser goes to the fragment once more, and drops the focus
      if (document.activeElement === document.body) {
        land(asked, head(asked));
      }
    }));
  }
})();

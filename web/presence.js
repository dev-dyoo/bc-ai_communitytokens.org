// An owner's own status, beside their box's (ADR 0070), and the light in the taskbar that shows it (ADR 0104). A box's
// owner goes online once with the box's name and its owner key. While any page of the site is open its script then says
// "online" or "away" once a minute. The gateway forgets a status it has not heard for three minutes, so a closed
// laptop, a lost connection and a browser that froze the page all end it.
//
// What the browser keeps is a pass, which sets this owner's status and opens nothing else, and when
// the last input came. The owner key goes out once, in a header, and we keep it nowhere: the browser's own password
// manager may offer to. The pages of one browser share both, so input in any of them counts for all. On a box's own
// address the store is another site's and empty, so the messenger there says nothing.
//
// Every page loads this file from /presence.js, the messenger from /_/presence.js.
"use strict";

window.CTPresence = (function () {
  const PASSES = "ct.presence.v1"; // while this browser shares: {"away": bool, "boxes": {name: {"pass", "ends_at", "at", "again"}}}
  // While their owner is offline here the passes wait under this name. An older release does not read it, so after a
  // rollback it shares nothing. {"boxes": as above, "ended": [boxes that ask to sign in again], "late": until when an
  // Offline that the server did not confirm may still show, in ms, "coming": their owner is online again and these
  // boxes wait for a fresh pass, "away"}. A page of an older release still open beside this one shares whatever it finds
  // under the first name, and signs the owner out when the gateway refuses it, so a pass that ended stays here.
  const KEPT = "ct.presence.kept.v1";
  const INPUT = "ct.presence.input.v1"; // the last input, in ms since 1970 by this computer's clock
  const RENEW = 60 * 1000; // the gateway holds a page's word for three times this
  const AWAY_AFTER = 10 * 60 * 1000;
  const PAUSE_AFTER = 60 * 60 * 1000;
  const NOTE_EVERY = 5 * 1000; // how often input is written down
  const GONE_AFTER = 12 * 1000; // the gateway lets a closed page's word stand for ten seconds
  const DAY = 24 * 60 * 60 * 1000; // a pass older than this is traded for a fresh one, so 90 days count from the last visit
  const LINGER = 3 * RENEW; // how long a status stands that nobody ended
  const PASS_RE = /^cts_[a-z2-7]{80,200}$/;
  const BOX_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

  // The statuses a person can share. Anything else, and a card without the field, reads as blank.
  const statusOf = (v) => (v === "online" || v === "away" ? v : "");

  // ---- What the browser keeps ----

  const memory = new Map(); // in place of a store the browser refuses: this page alone then shares
  let refused = false;

  function read(key) {
    try {
      return refused ? memory.get(key) || null : window.localStorage.getItem(key);
    } catch (e) {
      refused = true;
      return memory.get(key) || null;
    }
  }

  function write(key, value) {
    memory.set(key, value);
    try {
      window.localStorage.setItem(key, value);
    } catch (e) {
      refused = true;
    }
  }

  function drop(key) {
    memory.delete(key);
    try {
      window.localStorage.removeItem(key);
    } catch (e) {
      refused = true;
    }
  }

  function parsed(key) {
    try {
      return JSON.parse(read(key) || "null") || {};
    } catch (e) {
      return {};
    }
  }

  // passesIn is the passes of a stored list, with anything misshapen left out. "at" is when this browser got a pass, by
  // its own clock, and "again" marks one whose owner went offline: the gateway wants a fresh one before it counts again.
  function passesIn(kept) {
    const boxes = new Map();
    for (const [name, v] of Object.entries(kept.boxes || {})) {
      if (BOX_RE.test(name) && v && typeof v.pass === "string" && PASS_RE.test(v.pass)) {
        boxes.set(name, { pass: v.pass, ends_at: typeof v.ends_at === "string" ? v.ends_at : "", at: Number(v.at) || 0, again: v.again === true });
      }
    }
    return boxes;
  }

  // load is what this browser holds: the boxes whose owner is signed in here, whether they are offline or away by
  // choice, and the boxes that ask to sign in again. A page of an older release that goes online leaves the other list
  // as it was. Its boxes stay out then, since their owner chose Offline there.
  function load() {
    const now = parsed(PASSES);
    const kept = parsed(KEPT);
    const on = passesIn(now);
    const coming = kept.coming === true;
    const boxes = new Map([...(on.size > 0 && !coming ? [] : passesIn(kept)), ...on].sort((a, b) => (a[0] < b[0] ? -1 : 1))); // the names keep their order
    const ended = new Set((Array.isArray(kept.ended) ? kept.ended : []).filter((name) => typeof name === "string" && BOX_RE.test(name) && !boxes.has(name)));
    return { offline: on.size === 0 && !coming && boxes.size > 0, away: (coming ? kept : now).away === true, late: Number(kept.late) || 0, boxes: boxes, ended: ended };
  }

  // save writes the list that gains a box before the one that loses it, so another page never sees neither.
  function save(s) {
    const on = s.boxes.size > 0 && !s.offline;
    const all = [...s.boxes];
    const ready = on ? all.filter(([, v]) => !v.again) : [];
    const waiting = on ? all.filter(([, v]) => v.again) : all;
    if (ready.length > 0) {
      write(PASSES, JSON.stringify({ away: s.away, boxes: Object.fromEntries(ready) }));
    }
    if (s.ended.size > 0 || waiting.length > 0) {
      write(KEPT, JSON.stringify({ boxes: Object.fromEntries(waiting), ended: [...s.ended], late: s.late, coming: on && waiting.length > 0, away: s.away }));
    } else {
      drop(KEPT);
    }
    if (ready.length === 0) {
      drop(PASSES);
    }
    if (!on) {
      drop(INPUT);
    }
  }

  // quiet is how long ago the last input came, in ms. A clock set back would make it negative, and
  // the count then starts again from now.
  function quiet() {
    const now = Date.now();
    const at = Number(read(INPUT));
    if (!Number.isFinite(at) || at <= 0) {
      return PAUSE_AFTER; // nobody has touched a page since the store was cleared
    }
    if (at > now) {
      write(INPUT, String(now));
      return 0;
    }
    return now - at;
  }

  // ---- What the pages say to the gateway ----

  const newPage = () => Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, "0")).join("");
  let page = newPage(); // this page's name for itself; a new one each time it says goodbye
  let status = "off"; // off, offline, online, away or paused
  let reached = true; // the gateway took this page's last word
  const seen = new Map(); // box name -> what everyone sees of its owner, "" for blank, while that is known
  const tried = new Set(); // passes that the gateway gave no fresh one for
  let leaving = false; // the owner pressed Offline or Sign out, and the answers are on their way
  let parting = ""; // what is left to say after Sign out, until its window closes
  let idle = false; // the last look found no input for ten minutes
  let timer = 0;
  let turn = Promise.resolve(); // one renewal at a time, so an older word never lands last
  const watchers = [];

  const inTime = () => (typeof AbortSignal.timeout === "function" ? AbortSignal.timeout(10 * 1000) : undefined);

  // send makes one request and returns {ok, status, data, message}; status 0 is no answer. With
  // keepalive the request goes on when its page closes.
  async function send(method, query, secret, body, keepalive) {
    const init = { method: method, headers: { Authorization: "Bearer " + secret }, cache: "no-store", keepalive: !!keepalive,
      signal: inTime() };
    if (body) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    try {
      const res = await fetch("/api/presence" + query, init);
      const data = await res.json().catch(() => null);
      const message = data && data.error && typeof data.error.message === "string" ? data.error.message : "";
      return { ok: res.ok, status: res.status, data: data, message: message };
    } catch (e) {
      return { ok: false, status: 0, data: null, message: "" };
    }
  }

  // goodbye tells the gateway that this page is closing, or its owner has gone quiet. The browser
  // may cut it short, and then the gateway forgets the page by itself.
  let left = 0; // when this page last said goodbye: its word stands a little longer
  function goodbye() {
    left = Date.now();
    const gone = page;
    page = newPage();
    for (const v of load().boxes.values()) {
      send("DELETE", "?page=" + gone, v.pass, null, true);
    }
  }

  // entry is what the browser keeps of a pass that the gateway gave.
  const entry = (data) => ({ pass: data.pass, ends_at: String(data.ends_at || ""), at: Date.now(), again: false });
  const gave = (r) => r.ok && !!r.data && typeof r.data.pass === "string" && PASS_RE.test(r.data.pass);

  const aged = (v) => !tried.has(v.pass) && !(Math.abs(Date.now() - v.at) < DAY);
  const due = (v) => aged(v) || (v.again && !tried.has(v.pass));

  // fresh trades the pass of a box for a new one, good for 90 days from now, and returns what the store then holds: the
  // same one when the gateway gave none, null when the owner signed out meanwhile. One page of the browser asks at a
  // time, and the others find its answer.
  async function fresh(name, was) {
    const trade = async () => {
      const before = load().boxes.get(name);
      if (!before || before.pass !== was.pass) {
        return before || null;
      }
      const r = await send("POST", "", was.pass, { box: name });
      const s = load();
      const now = s.boxes.get(name);
      if (!now || now.pass !== was.pass) {
        return now || null;
      }
      if (!gave(r)) {
        if (r.status >= 400 && r.status < 500 && r.status !== 429) {
          tried.add(was.pass);
        }
        return now;
      }
      s.boxes.set(name, entry(r.data));
      save(s);
      return s.boxes.get(name);
    };
    return navigator.locks ? navigator.locks.request("ct.presence", trade) : trade();
  }

  // ask reads what everyone sees of this owner, for a page that sends no word: another browser of theirs can still share.
  async function ask() {
    const when = status;
    for (const [name, v] of load().boxes) {
      let card = null;
      try {
        const res = await fetch("/api/boxes/" + name, { cache: "no-store", signal: inTime() });
        card = res.ok ? await res.json() : null;
      } catch (e) {
        card = null;
      }
      if (status !== when || leaving) {
        return;
      }
      if (card) {
        seen.set(name, statusOf(card.owner_status));
      } else {
        seen.delete(name);
      }
      if (when === "offline" && aged(v)) { // a visit counts, whatever its status
        await fresh(name, v);
      }
    }
    const s = load();
    if (when === "offline" && s.late > 0 && [...s.boxes.keys()].every((name) => seen.get(name) === "")) {
      s.late = 0; // the Offline of a page that has closed since landed after all
      save(s);
    }
    draw();
  }

  // tell renews every box's status once. A box whose pass the gateway no longer takes, and trades for no other, waits
  // until its owner signs in again.
  async function tell(word) {
    const holds = () => status === word && !load().offline; // otherwise a newer look is waiting its turn
    const put = (v) => send("PUT", "", v.pass, { page: page, status: word });
    let all = true;
    for (const name of load().boxes.keys()) {
      let v = load().boxes.get(name);
      if (v && holds() && due(v)) {
        v = await fresh(name, v);
      }
      if (!holds()) {
        return;
      }
      if (!v) {
        continue;
      }
      let r = await put(v);
      if (r.status === 401 && !tried.has(v.pass)) {
        const next = await fresh(name, v);
        if (next && next.pass !== v.pass && holds()) {
          v = next;
          r = await put(v);
        }
      }
      if (r.status === 401 && !holds()) {
        return;
      }
      if (!load().boxes.has(name)) {
        continue; // left out meanwhile
      }
      if (r.status === 401 && tried.has(v.pass)) {
        const s = load();
        if (s.boxes.has(name) && s.boxes.get(name).pass === v.pass) {
          s.boxes.delete(name);
          s.ended.add(name);
          save(s);
        }
      } else if (!r.ok) {
        all = false;
      } else if (status === word) {
        seen.set(name, statusOf(r.data && r.data.owner_status));
      }
    }
    reached = all;
    if (load().boxes.size === 0) {
      status = "off";
    }
    draw();
  }

  // look works out what to say from the last input in any page and says it. It runs once a minute, at
  // the moment a quiet stretch reaches ten minutes or an hour, and when something changes. After a
  // sleep the clock has moved on, so the first look finds the quiet hours and says nothing.
  function look() {
    window.clearTimeout(timer);
    timer = 0;
    const s = load();
    if (s.boxes.size === 0 || s.offline) {
      const now = s.offline ? "offline" : "off";
      if (status !== now) {
        status = now;
        seen.clear();
      }
      if (s.offline) {
        timer = window.setTimeout(look, RENEW);
        if (!document.hidden && !leaving) {
          ask();
        }
      }
      draw();
      return turn;
    }
    const q = quiet();
    idle = q >= AWAY_AFTER;
    const next = q < AWAY_AFTER ? AWAY_AFTER - q : q < PAUSE_AFTER ? PAUSE_AFTER - q : Date.now() - left > GONE_AFTER ? RENEW : GONE_AFTER + 500;
    timer = window.setTimeout(look, Math.min(RENEW, next));
    leaving = false;
    if (q >= PAUSE_AFTER) {
      if (status !== "paused") {
        status = "paused";
        seen.clear();
        goodbye();
      } else if (!document.hidden && Date.now() - left > GONE_AFTER) {
        ask();
      }
      draw(); // each time: a page back from the browser's cache still shows the words it left with
      return turn;
    }
    const word = s.away || q >= AWAY_AFTER ? "away" : "online";
    if (status !== word) {
      status = word;
      seen.clear(); // until the gateway answers this word
    }
    draw();
    turn = turn.then(() => (status === word ? tell(word) : undefined));
    return turn;
  }

  // touched notes input. A person who comes back after a quiet stretch shows as here at once, unless
  // they had chosen away.
  let notedAt = 0;
  function touched() {
    if (status === "off" || status === "offline") {
      return; // most visitors share nothing, so their input costs no read of the store
    }
    const now = Date.now();
    const was = quiet();
    if (Math.abs(now - notedAt) < NOTE_EVERY && was < AWAY_AFTER) {
      return;
    }
    const s = load();
    if (s.boxes.size === 0 || s.offline) {
      return; // sharing ended in another page, whose word of it is on its way here
    }
    notedAt = now;
    write(INPUT, String(now));
    if (was >= AWAY_AFTER) {
      look();
    }
  }

  // ---- What its owner does ----

  const UNKNOWN = "Something went wrong on our side. Try again in a minute.";

  // start signs the owner of box in on this browser with its owner key and shows them as online, beside every box they
  // signed in for. With keep, a status that stands already stays as it is, for one more box. It returns {ok, words},
  // words for whoever pressed. The gateway's answer is the pass alone: the status starts with the first renewal, in a
  // browser that can also end it.
  async function start(box, ownerKey, keep) {
    if (!/^[!-~]+$/.test(ownerKey)) { // a header takes no other letters, such as the dots that hide a key on the page
      return { ok: false, words: "We do not know this key. Check that you copied all of it, and try again." };
    }
    const r = await send("POST", "", ownerKey, { box: box });
    if (!gave(r)) {
      return { ok: false, words: r.status === 0 ? "Cannot reach the server. Check the connection and try again." : window.CT.said(r.message) || UNKNOWN };
    }
    const s = load();
    const old = s.boxes.get(box);
    if (!keep || s.boxes.size === 0) {
      s.offline = false;
      s.away = false;
      s.late = 0;
    }
    s.boxes.set(box, entry(r.data));
    s.ended.delete(box);
    parting = "";
    write(INPUT, String(Date.now()));
    save(s);
    if (old && !old.again) {
      send("DELETE", "", old.pass);
    }
    remember(box, ownerKey);
    await look();
    return { ok: true, words: "" };
  }

  // remember offers the key to the browser's own password manager, which fills it into the form below next time. The
  // browser asks its user first. One without this call may offer it by itself after the form.
  function remember(box, ownerKey) {
    if (typeof window.PasswordCredential !== "function" || !navigator.credentials) {
      return;
    }
    try {
      navigator.credentials.store(new window.PasswordCredential({ id: box, name: box, password: ownerKey })).catch(() => {});
    } catch (e) {
      // it keeps no passwords on this page
    }
  }

  const unsure = (r) => !r.ok && (r.status === 0 || r.status === 429 || r.status >= 500); // 429: this address has spent its calls
  const LATE = "The server has not confirmed it yet, so your status may show for up to 3 more minutes.";
  const others = (word, names) => "Everyone still sees you as " + word + names + ", from another browser of yours.";

  // choose is a press on Online, Away or Offline. Offline takes the passes out of use before the gateway hears of it, so
  // no page renews again, whatever the gateway answers. An Online right after it waits for those answers.
  let press = 0; // the latest press; what an older one still waits for is dropped
  async function choose(word) {
    const s = load();
    if (s.boxes.size === 0 || (word === "offline" && s.offline)) {
      return;
    }
    const mine = ++press;
    if (word !== "offline") {
      s.offline = false;
      s.away = word === "away";
      s.late = 0;
      write(INPUT, String(Date.now()));
      save(s);
      await look();
      return;
    }
    const gone = [...s.boxes];
    s.boxes = new Map(gone.map(([name, v]) => [name, Object.assign({}, v, { again: true })]));
    s.offline = true;
    s.late = Date.now() + LINGER; // until the answers are in, for a page that opens before them
    save(s);
    leaving = true;
    status = "offline";
    seen.clear();
    draw();
    const goodbyes = Promise.all(gone.map(([, v]) => send("DELETE", "", v.pass, null, true)));
    turn = turn.then(() => goodbyes);
    const answers = await goodbyes;
    if (mine !== press || status !== "offline") {
      return; // online again meanwhile, or signed out
    }
    leaving = false;
    gone.forEach(([name], i) => {
      if (answers[i].ok) {
        seen.set(name, statusOf(answers[i].data && answers[i].data.owner_status));
      }
    });
    const now = load();
    now.late = answers.some(unsure) ? Date.now() + LINGER : 0;
    save(now);
    draw();
    window.clearTimeout(timer);
    timer = window.setTimeout(look, RENEW);
  }

  // signOut makes this browser forget its owner. The light goes with the answers, and stays while one of them is bad news.
  // An owner who is offline here says so once more: the first word may not have arrived, and another browser of theirs
  // may still share.
  async function signOut() {
    press++;
    const s = load();
    const known = s.offline && Date.now() >= s.late; // the server confirmed the Offline
    const before = new Map(seen);
    const gone = [...s.boxes];
    s.boxes.clear();
    s.ended.clear();
    save(s);
    status = "off";
    seen.clear();
    leaving = gone.length > 0;
    draw();
    const answers = await Promise.all(gone.map(([, v]) => send("DELETE", "", v.pass, null, true)));
    leaving = false;
    if (load().boxes.size > 0) {
      return; // signed in again meanwhile
    }
    const still = answers.map((r, i) => (r.ok ? statusOf(r.data && r.data.owner_status) : known ? before.get(gone[i][0]) || "" : "")).filter(Boolean);
    parting = !known && answers.some(unsure) ? LATE : still.length > 0 ? others(still.includes("online") ? "online" : "away", "") + " Go offline there too." : "";
    draw();
    if (parting) {
      open();
    } else {
      window.CT.announce("You are signed out.");
    }
  }

  // leaveOut makes this browser forget one box of several, and the status of the others stands. It returns the words for
  // whoever pressed.
  async function leaveOut(box) {
    const s = load();
    const v = s.boxes.get(box);
    const known = s.offline && Date.now() >= s.late;
    s.boxes.delete(box);
    s.ended.delete(box);
    save(s);
    seen.delete(box);
    look();
    const r = v ? await send("DELETE", "", v.pass, null, true) : { ok: true };
    const still = statusOf(r.data && r.data.owner_status);
    return still ? others(still, " beside " + box) : unsure(r) && !known ? LATE : "You no longer show beside " + box + ".";
  }

  // ---- What it says ----

  const listed = (names) => names.map((name, i) => [i === 0 ? "" : i === names.length - 1 ? " and " : ", ", { box: name }]).flat();
  const spelled = (names) => listed(names).map((p) => p.box || p).join("");

  // view is what the light and its window say now: a picture, a title, a line on how things are, one on what is off, and
  // the choice that stands. It is null for whoever is signed in nowhere here. Between browsers online stands over away,
  // and away over a quiet one, so another browser's word can stand where this one's does not.
  function view() {
    const s = load();
    const boxes = [...s.boxes.keys()];
    if (parting) {
      return { look: "trouble", title: "You are signed out", off: [parting] };
    }
    if (boxes.length === 0 && s.ended.size === 0) {
      return leaving ? { look: "offline", title: "Signing out", say: ["Telling the server."] } : null;
    }
    const v = boxes.length > 0 ? stands(s, boxes) : {};
    v.names = boxes.length > 0 ? boxes : [...s.ended];
    v.choice = boxes.length === 0 ? "" : s.offline ? "offline" : s.away ? "away" : "online";
    if (s.ended.size > 0) {
      const ended = [...s.ended];
      v.say = v.off || v.say;
      v.look = "trouble";
      v.title = "Please sign in again";
      v.owner = false;
      v.leave = boxes.length + ended.length > 1 ? ended[0] : ""; // with one box alone, Sign out does it
      v.off = ["This browser can no longer show you beside " + spelled(ended) + ". " +
        (ended.length > 1 ? "Each box takes its own owner key: start with " + ended[0] : "Sign in once more with the owner key") + (v.leave ? ", or leave it out." : ".")];
      v.again = ended[0];
    }
    return v;
  }

  function stands(s, boxes) {
    const beside = [", beside your " + (boxes.length > 1 ? "boxes " : "box "), ...listed(boxes), "."];
    const mine = status === "online" || status === "away" ? status : "";
    if (leaving) {
      return { look: "offline", title: "Going offline", say: ["Telling the server."] };
    }
    if (mine && !reached) {
      return { look: "trouble", title: "Your status is on its way", off: ["The server has not taken it yet, so you may show as offline. This page tries again every minute."] };
    }
    if (s.offline && Date.now() < s.late) {
      return { look: "trouble", title: "You are offline here", off: [LATE] };
    }
    const word = ["online", "away"].find((w) => w !== mine && mine !== "online" && boxes.some((name) => seen.get(name) === w));
    if (word) {
      const at = boxes.filter((name) => seen.get(name) === word);
      return { look: "trouble", title: "You are " + (mine || "offline") + " here", off: [(status === "paused" ? "An hour went by without a touch. " : "") +
        others(word, at.length < boxes.length ? " beside " + spelled(at) : "") + (s.offline ? " Go offline there too." : "")] };
    }
    const back = s.away ? "You show as away again as soon as you use a page." : "You are back online as soon as you use a page.";
    if (status === "paused") {
      return { look: "offline", title: "You are offline for now", say: ["An hour went by without a touch. " + back] };
    }
    if (mine === "away" && !s.away) {
      return { look: "away", title: "You are away for now", owner: true, say: ["Ten minutes went by without a touch. " + back] };
    }
    if (mine && boxes.some((name) => !seen.has(name))) {
      return { look: mine, title: "You are " + mine, owner: true, say: ["Telling the server."] };
    }
    if (mine) {
      return { look: mine, title: "You are " + mine, owner: true, say: ["Everyone can see that you are " + (mine === "away" ? "away" : "here"), ...beside] };
    }
    return { look: "offline", title: "You are offline", say: [...(boxes.every((name) => seen.get(name) === "") ?
      ["Others see your " + (boxes.length > 1 ? "boxes " : "box "), ...listed(boxes), " and nothing of you."] : ["This browser shares nothing now."]),
      " On a shared computer, sign out when you leave."] };
  }

  // ---- The light in the taskbar and its window ----

  const PICTURES = {
    online: "/img/icons/owner-online-24.png",
    away: "/img/icons/owner-away-24.png",
    offline: "/img/icons/owner-offline-24.png",
    trouble: "/img/icons/owner-trouble-24.png",
  };

  function el(tag, cls, ...kids) {
    const e = document.createElement(tag);
    if (cls) {
      e.className = cls;
    }
    e.append(...kids);
    return e;
  }

  function picture(look, size) {
    const i = new Image(size, size);
    i.src = PICTURES[look];
    i.alt = "";
    return i;
  }

  function button(cls, words, onClick) {
    const b = el("button", cls, words);
    b.type = "button";
    b.addEventListener("click", onClick);
    return b;
  }

  function paint(img, look) {
    if (img.getAttribute("src") !== PICTURES[look]) {
      img.src = PICTURES[look];
    }
  }

  function setText(node, text) {
    if (node.textContent !== text) {
      node.textContent = text;
    }
  }

  // line writes a line whose boxes are links to their Hero Profiles, and hides one that has nothing to say.
  function line(node, parts) {
    node.hidden = !parts;
    const now = JSON.stringify(parts || []);
    if (node.said === now) {
      return; // a refresh leaves the focus and a selection alone
    }
    node.said = now;
    node.replaceChildren(...(parts || []).map((p) => {
      if (!p.box) {
        return p;
      }
      const a = el("a", "", p.box);
      a.href = "/hero/" + p.box;
      return a;
    }));
  }

  // titled is the title bar of a window that opens over the page, with Close alone.
  function titled(id, onClose) {
    const name = el("h2");
    name.id = id;
    const close = button("tb-close", el("span"), onClose);
    const bar = el("div", "bar", picture("online", 24), name, el("span", "title-buttons", close));
    return { bar: bar, img: bar.firstChild, call: (title) => {
      setText(name, title);
      close.setAttribute("aria-label", "Close " + title);
    } };
  }

  let ui = null; // the light, its tip and its window, made for whoever is signed in

  function makeLight() {
    const clock = document.getElementById("clock");
    const light = button("own-light", picture("online", 24), () => {});
    light.setAttribute("popovertarget", "own-status");
    light.setAttribute("aria-haspopup", "dialog");
    clock.before(light);

    const tip = el("div", "own-tip");
    tip.setAttribute("role", "tooltip");
    tip.hidden = true;
    const win = el("div", "win");
    win.id = "own-status";
    win.setAttribute("popover", "");
    win.setAttribute("role", "dialog");
    win.setAttribute("aria-labelledby", "own-status-title");
    win.setAttribute("aria-describedby", "own-status-say own-status-off");
    const head = titled("own-status-title", () => win.hidePopover());
    const say = el("p");
    say.id = "own-status-say";
    const off = el("p", "own-off");
    off.id = "own-status-off";
    const said = el("p", "visually-hidden"); // speaks after a press in this window, and at no other time
    said.setAttribute("role", "status");
    const rows = el("ul", "rows");
    rows.setAttribute("role", "list");
    rows.setAttribute("aria-label", "Your status");
    for (const [word, name] of [["online", "Online"], ["away", "Away"], ["offline", "Offline"]]) {
      const row = button("row", picture(word, 24), async () => {
        setText(said, "");
        await choose(word);
        setText(said, [head.bar.textContent, say.hidden ? "" : say.textContent, off.hidden ? "" : off.textContent].filter(Boolean).join(". "));
      });
      row.append(el("span", "", name));
      row.dataset.status = word;
      rows.append(el("li", "", row));
    }
    const again = button("btn default", "Sign in again", () => signIn({ box: (view() || {}).again, again: true }));
    const more = button("btn sm", "Add a box", () => signIn({ more: true }));
    const leave = button("btn sm", "", async () => {
      const { leave: box } = view() || {};
      if (!box) {
        return;
      }
      setText(said, "");
      setText(said, await leaveOut(box));
      if (leave.hidden) { // the focus goes to what stands in the window now
        (win.querySelector('.row[aria-pressed="true"]') || head.bar.querySelector("button")).focus();
      }
    });
    const out = button("btn sm", "Sign out", () => {
      win.hidePopover();
      signOut();
    });
    const foot = el("div", "own-foot", again, more, leave, out);
    win.append(head.bar, el("div", "own-in", say, off, rows, foot, said));
    document.body.append(tip, win);

    // The tip says what the picture means, to a pointer and to the Tab key, and Escape puts it away.
    const hide = () => {
      tip.hidden = true;
    };
    const show = () => {
      tip.hidden = win.matches(":popover-open");
    };
    light.addEventListener("pointerenter", (ev) => {
      if (ev.pointerType !== "touch") {
        show();
      }
    });
    light.addEventListener("focus", () => {
      if (light.matches(":focus-visible")) {
        show();
      }
    });
    light.addEventListener("pointerleave", hide);
    light.addEventListener("blur", hide);
    light.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") {
        hide();
      }
    });
    document.addEventListener("focusin", (ev) => { // Tab past its last button leaves it, and it shuts
      if (win.matches(":popover-open") && !win.contains(ev.target) && ev.target !== light) {
        win.hidePopover();
      }
    });
    win.addEventListener("beforetoggle", (ev) => {
      if (ev.newState === "open") {
        hide();
        setText(said, "");
      }
    });
    win.addEventListener("toggle", (ev) => {
      if (ev.newState === "closed" && parting) {
        parting = "";
        draw();
      }
    });
    return { light: light, tip: tip, win: win, head: head, say: say, off: off, rows: rows, foot: foot, again: again, more: more, leave: leave };
  }

  function draw() {
    const v = view();
    if (v && !ui && document.getElementById("clock")) {
      ui = makeLight();
    }
    if (ui) {
      const task = ui.light.closest(".task");
      const held = v ? null : [ui.light, ui.win].find((e) => e.contains(document.activeElement));
      ui.light.hidden = !v;
      task.classList.toggle("with-light", !!v);
      if (v) {
        const name = v.title + (v.owner ? ", as the owner of " + spelled(v.names) : "");
        ui.light.setAttribute("aria-label", "Your status: " + name);
        paint(ui.light.firstChild, v.look);
        setText(ui.tip, name);
        paint(ui.head.img, v.look);
        ui.head.call(v.title);
        line(ui.say, v.say);
        line(ui.off, v.off);
        ui.rows.hidden = !v.choice;
        for (const row of ui.rows.querySelectorAll(".row")) {
          row.setAttribute("aria-pressed", String(row.dataset.status === v.choice));
          row.autofocus = row.dataset.status === v.choice; // where the focus goes as the window opens
        }
        ui.foot.hidden = !v.names;
        ui.again.hidden = !v.again;
        ui.again.autofocus = !v.choice;
        ui.more.hidden = !v.choice || !!v.again;
        ui.leave.hidden = !v.leave;
        setText(ui.leave, v.leave ? "Leave " + v.leave + " out" : "");
      } else {
        ui.tip.hidden = true;
        if (ui.win.matches(":popover-open")) {
          ui.win.hidePopover();
        }
        if (held) {
          task.querySelector(".start").focus({ preventScroll: true });
        }
      }
    }
    drawWayIn(v);
    for (const fn of watchers) {
      fn();
    }
  }

  function open() {
    if (ui && !ui.light.hidden && !ui.win.matches(":popover-open")) {
      ui.win.showPopover();
    }
  }

  // offer wires a line of a page, class here-line, that holds words and one button to go online. how() is the box in
  // question, its owner key when the page has it, say, which writes what went wrong, and opens when the window of the
  // light is to show itself. With a key one press is enough; without one the form opens. Once the owner is signed in for
  // that box the line says where the status changes: the picture, and the words for a taskbar with a clock and for one
  // without. Where leaves is set, an owner of several boxes finds a button there that takes this one away again. It
  // returns the function that draws it.
  function offer(row, how) {
    const first = [...row.childNodes];
    const go = row.querySelector("button");
    const leave = button("btn", "", async () => {
      const { box, say } = how();
      say("Telling the server.");
      hold();
      const words = await leaveOut(box);
      if (how().box === box) {
        say(words);
      }
    });
    let drawn = "";
    const hold = () => { // the line takes the focus from a button that waits or goes, and gives it up for good
      row.tabIndex = -1;
      row.focus({ preventScroll: true });
      row.addEventListener("blur", () => row.removeAttribute("tabindex"), { once: true });
    };
    const drawRow = () => {
      const { box, leaves } = how();
      const s = load();
      const v = box && s.boxes.has(box) ? view() : null;
      const several = !!leaves && s.boxes.size > 1;
      const now = v ? [v.look, v.title, several ? box : ""].join(" ") : "";
      if (now === drawn) {
        return;
      }
      drawn = now;
      const held = row.contains(document.activeElement);
      setText(leave, "Leave " + box + " out");
      row.replaceChildren(...(v ? [picture(v.look, 24), el("span", "", v.title + ". To change it, press this picture ",
        el("span", "by-clock", "beside the clock."), el("span", "by-foot", "at the foot of the screen.")), ...(several ? [leave] : [])] : first));
      if (held) {
        hold();
      }
    };
    go.addEventListener("click", async () => {
      const { box, key, say, opens } = how();
      if (!key) {
        signIn({ box: box });
        return;
      }
      go.disabled = true;
      say("Going online.");
      hold();
      const r = await start(box, key);
      go.disabled = false;
      say(r.words, !r.ok);
      if (r.ok && opens) {
        open();
      } else if (!r.ok && document.activeElement === row) {
        go.focus({ preventScroll: true });
      }
    });
    watchers.push(drawRow);
    return drawRow;
  }

  // ---- The way in ----

  // The last line of the Start menu goes online, and once somebody is it says so and opens the window of the light. A
  // box's own address has no such line.
  const wayIn = document.getElementById("way-in");
  function drawWayIn(v) {
    if (wayIn) {
      paint(wayIn.querySelector("img"), v ? v.look : "online");
      setText(wayIn.querySelector("b"), v ? v.title : "Go online yourself");
      setText(wayIn.querySelector("small"), v && v.names ? "Owner of " + (v.names.length > 1 ? v.names.length + " boxes" : v.names[0]) : "For owners of a box");
    }
  }
  if (wayIn) {
    wayIn.addEventListener("click", () => {
      document.getElementById("menu").hidePopover();
      if (view()) {
        open();
      } else {
        signIn({});
      }
    });
  }

  // boxOf is the name of a box in what somebody typed: the name, the address that joining gave them, or that of the box's
  // Hero Profile. The address of the site itself stays whole, and is the name of no box.
  function boxOf(typed) {
    const at = typed.trim().toLowerCase().replace(/^https?:\/\//, "");
    const hero = at.match(/^[^/]*\/hero\/([^/?#]+)/);
    const host = at.split(/[/:?#]/)[0];
    return hero ? hero[1] : ("." + location.hostname).endsWith("." + host) && host.includes(".") ? host : host.split(".")[0];
  }

  // The form is one that a browser's password manager knows: the box is the user's name and the owner key the password.
  let form = null;
  let keep = false; // it adds a box to a browser that is signed in, whose status stands
  function makeForm() {
    const dialog = el("dialog", "win on-top");
    dialog.id = "go-online";
    dialog.setAttribute("aria-labelledby", "go-online-title");
    const head = titled("go-online-title", () => dialog.close());
    const field = (id, label, type, name, fills, hint) => {
      const input = el("input");
      Object.assign(input, { id: id, type: type, name: name, autocomplete: fills, autocapitalize: "none", spellcheck: false });
      const words = el("label", "", label);
      words.htmlFor = id;
      const wrap = el("div", "field", words, input);
      if (hint) {
        const p = el("p", "hint", hint);
        p.id = id + "-hint";
        input.setAttribute("aria-describedby", p.id);
        wrap.append(p);
      }
      return { wrap: wrap, input: input };
    };
    const box = field("go-online-box", "Name of your box", "text", "username", "username", "The short one, as in alice." + location.hostname);
    const key = field("go-online-key", "Owner key", "password", "password", "current-password", "You received it when your computer joined.");
    const go = el("button", "btn default", "Go online");
    go.type = "submit";
    const lost = el("a", "", "Lost the key? Message the Sysop");
    lost.href = "/sysop";
    lost.target = "_blank"; // this page may show an owner key once
    lost.rel = "noopener";
    const result = el("p", "message");
    result.setAttribute("role", "status");
    const what = el("p");
    const body = el("form", "own-in", what, box.wrap, key.wrap, result, el("div", "acts", go, lost),
      el("details", "", el("summary", "", "When does it end?"), el("p", "", "By itself. You show as away after ten quiet minutes, and as offline after an hour or once you close the last page. " +
        "We keep no history of it. This browser remembers you for 90 days after your last visit. On a shared computer, sign out when you leave.")));
    body.noValidate = true;
    body.method = "dialog"; // a form that something sends past the listener below shuts, and the key stays out of the address
    body.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      if (go.disabled) {
        return;
      }
      const name = boxOf(box.input.value);
      const secret = key.input.value.trim();
      if (!BOX_RE.test(name)) {
        say(name ? "We found no computer with this name. Check the name and try again." : "Type the name of your box first.", box.input);
        return;
      }
      if (!secret) {
        say("Paste the owner key first.", key.input);
        return;
      }
      go.disabled = true;
      say("Checking the key.");
      const r = await start(name, secret, keep);
      go.disabled = false;
      if (r.ok) {
        dialog.close();
        open();
        return;
      }
      say(r.words, key.input);
    });
    function say(words, at) {
      window.CT.say(result, words, !!at);
      if (at) {
        at.focus();
      }
    }
    dialog.addEventListener("close", () => {
      key.input.value = "";
    });
    dialog.append(head.bar, body);
    document.body.append(dialog);
    return { dialog: dialog, call: (title) => {
      head.call(title);
      setText(go, title);
    }, what: what, box: box.input, key: key.input, say: say };
  }

  // signIn opens the form: for the box named, again for one whose sign-in ended, for one more, or for whoever types its
  // name.
  function signIn(how) {
    form = form || makeForm();
    if (ui && ui.win.matches(":popover-open")) {
      ui.win.hidePopover();
    }
    keep = !!(how.more || how.again);
    form.call(how.more ? "Add a box" : how.again ? "Sign in again" : "Go online");
    if (how.more) {
      form.what.replaceChildren("Your status then shows beside another box of yours too.");
    } else {
      form.what.replaceChildren("Show that you are here, beside your box. ", el("strong", "", "Everyone can see it."));
    }
    form.box.value = how.box || "";
    form.key.value = "";
    form.say("");
    form.dialog.showModal();
    (how.box ? form.key : form.box).focus();
  }

  // ---- Start ----

  for (const type of ["pointerdown", "pointermove", "keydown", "wheel", "touchstart", "touchmove"]) {
    window.addEventListener(type, touched, { passive: true, capture: true });
  }
  let heard = 0;
  window.addEventListener("storage", (ev) => {
    // Something changed in another page (a null key is a cleared store), or someone came back in one.
    if (ev.key === PASSES || ev.key === KEPT || ev.key === null || (ev.key === INPUT && (idle || quiet() >= AWAY_AFTER))) {
      window.clearTimeout(heard);
      heard = window.setTimeout(look, 30); // one press there writes more than one thing
    }
  });
  window.addEventListener("pagehide", () => {
    if (status === "online" || status === "away") {
      goodbye();
      status = "paused"; // a renewal still in line stays unsent
      seen.clear();
    }
  });
  window.addEventListener("pageshow", (ev) => {
    if (ev.persisted) { // back from the browser's cache of pages
      look();
    }
  });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && status !== "off") {
      look();
    }
  });
  look();

  return {
    statusOf: statusOf,
    start: start,
    boxes: () => load().boxes,
    status: () => status,
    onChange: (fn) => watchers.push(fn),
    offer: offer,
  };
})();

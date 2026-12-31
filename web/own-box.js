// YourBox.exe on a box's hero profile: the box's owner key opens PerformanceRanking.exe, the box's
// own rank and figures, and HardwareProfiler.exe, its detected hardware and what suits it. The same key
// invites a friend. The key stays in its field, in this page's memory, and goes to the API in the
// Authorization header. Forget key, closing both windows and leaving the page each clear the key and
// everything it opened. Every value goes into the page via textContent, and a figure the API lacks
// shows a dash.
"use strict";

(function () {
  const { $, num, setText, say, call, secs, plural } = CT;
  const DASH = "–";
  const KINDS = {
    multimodal: "Text and images", chat: "Chat", coding: "Coding", images: "Image generation",
    speech: "Speech", transcriptions: "Transcription", videos: "Video",
  };
  // The runners a command is taken from when no recommended engine for that kind of work has one,
  // in the order ct-agent's own report uses.
  // Each kind of work as the ranking names it, its standard job, and what a model of that kind does.
  const WORK = {
    chat: { name: "chat", job: "300 answer tokens", does: "chats" },
    images: { name: "images", job: "one image", does: "makes images" },
    speech: { name: "speech", job: "300 characters of speech", does: "speaks" },
    transcriptions: { name: "transcription", job: "10 s of audio", does: "transcribes" },
    videos: { name: "video", job: "", does: "makes video" },
  };
  const RUNNERS = ["ollama", "llama-server", "mlx", "vllm", "bridge"];

  const isNum = (v) => typeof v === "number" && isFinite(v);
  const text = (v) => (typeof v === "string" ? v.trim() : "");
  const count = (v) => (isNum(v) ? num(v) : DASH);
  const above0 = (v, unit) => (isNum(v) && v > 0 ? num(v) + unit : DASH);
  const unbroken = (s) => s.replace(/ /g, "\u00a0"); // a figure stays on one line with its unit
  const time = (ms) => (isNum(ms) ? unbroken(secs(ms)) : DASH);
  const pct = (v) => (isNum(v) ? v.toFixed(1) + "%" : DASH);

  function el(tag, cls, content) {
    const e = document.createElement(tag);
    if (cls) {
      e.className = cls;
    }
    if (content !== undefined) {
      e.textContent = String(content);
    }
    return e;
  }

  function ordinal(n) {
    const tens = n % 100;
    const end = tens > 10 && tens < 14 ? "th" : { 1: "st", 2: "nd", 3: "rd" }[n % 10] || "th";
    return num(n) + end;
  }

  function day(ts) {
    const d = new Date(ts);
    return typeof ts === "string" && !isNaN(d) ? d.toLocaleDateString("en-GB", { year: "numeric", month: "long", day: "numeric" }) : "";
  }

  // tiles is a row of labelled values: [label, value, what is under it].
  function tiles(rows) {
    const dl = el("dl", "hero-stats");
    for (const [label, value, sub] of rows) {
      const box = el("div", "hero-stat");
      box.append(el("dt", "", label), el("dd", "hero-stat-val", value));
      if (sub) {
        box.append(el("dd", "hero-stat-sub", sub));
      }
      dl.append(box);
    }
    return dl;
  }

  // table is a table that turns into one block a row on a phone, named by its heading. The first
  // cell of a row is its header. A cell is a text, or a node.
  function table(id, title, heads, rows) {
    const h = el("h3", "", title);
    h.id = id;
    const wrap = el("div", "table-wrap");
    wrap.setAttribute("role", "region");
    wrap.setAttribute("aria-labelledby", id);
    wrap.tabIndex = 0;
    const t = el("table", "grid stack");
    const head = el("tr");
    for (const name of heads) {
      const th = el("th", "", name);
      th.scope = "col";
      head.append(th);
    }
    const thead = el("thead");
    thead.append(head);
    const body = el("tbody");
    for (const cells of rows) {
      const tr = el("tr");
      cells.forEach((cell, i) => {
        const c = el(i === 0 ? "th" : "td", i === 0 ? "lead" : "");
        if (i === 0) {
          c.scope = "row";
        } else {
          c.dataset.label = heads[i];
        }
        c.append(cell);
        tr.append(c);
      });
      body.append(tr);
    }
    t.append(thead, body);
    wrap.append(t);
    return [h, wrap];
  }

  // two is a cell with the all-time value over the last 7 days'.
  function two(all, week) {
    const s = el("span", "own-two");
    s.append(el("span", "", all), el("span", "own-week", "7 days: " + week));
    return s;
  }

  function hardwareTiles(hw) {
    return [
      ["Chip", text(hw.chip) || DASH, text(hw.os)],
      ["GPU", text(hw.gpu) || DASH, isNum(hw.gpu_cores) && hw.gpu_cores > 0 ? plural(hw.gpu_cores, "core", "cores") : ""],
      ["Memory", above0(hw.memory_gb, " GB"), ""],
    ];
  }

  // span is a length of time in words a person reads at a glance.
  function span(seconds) {
    if (!isNum(seconds) || seconds < 0) {
      return DASH;
    }
    if (seconds < 90) {
      return unbroken(num(Math.round(seconds)) + " s");
    }
    return unbroken(seconds < 5400 ? num(Math.round(seconds / 60)) + " min" : (seconds / 3600).toFixed(1) + " h");
  }

  // positionTile is where a model stands among those that do the same work, or what it lacks.
  function positionTile(s, work, r) {
    if (s.rank) {
      return ["Position", ordinal(s.rank.position) + " of " + num(s.rank.of), "for " + work.name];
    }
    if (s.calls_needed > 0) {
      return ["Position", DASH, "New: " + num(s.counted_calls) + " of " + plural(r.lines.calls, "call", "calls") + ". " +
        num(s.calls_needed) + (s.calls_needed === 1 ? " more shows" : " more show") + " its position."];
    }
    return ["Position", DASH, "It shows once " + num(r.lines.boxes) + " boxes rank for " + work.name + "."];
  }

  // outsideWords says why the pool sends a model no call of its kind, and what its owner can do.
  function outsideWords(m, work) {
    if (m.score.outside_pool === "blank_card") {
      return "Outside the pool: the box's card lists no kind of work, and " + text(m.model) + " " + work.does +
        ". Calls to the box's own address still reach it. Update ct-agent and restart it, so the card lists what the box serves.";
    }
    return "Outside the pool for " + work.name + ": the box's card does not list it. Calls to the box's own address still reach this model. " +
      "Check that the engine serves " + work.name + ", then restart ct-agent.";
  }

  function modelScore(m, r) {
    const s = m.score;
    const work = WORK[m.kind] || { name: text(m.kind), job: "", does: "" };
    const nodes = [el("h3", "", text(m.model) + ": " + work.name)];
    if (s.outside_pool) {
      nodes.push(el("p", "", outsideWords(m, work)));
      return nodes;
    }
    const rows = [
      positionTile(s, work, r),
      ["Score", isNum(s.score) ? s.score.toFixed(1) + " of 100" : DASH, s.counted_calls > 0 ? "from " + plural(s.counted_calls, "call", "calls") : "the starting score"],
      ["Calls answered", s.counted_calls > 0 ? num(s.answered) + " of " + num(s.counted_calls) : DASH, s.failed > 0 ? num(s.failed) + " failed" : ""],
    ];
    if (work.job) {
      const known = isNum(s.standard_s);
      rows.push(["A standard answer", known ? unbroken(s.standard_s.toFixed(1) + " s") : DASH, work.job + (known ? "" : ": it shows once " + num(r.lines.share) + " calls are timed")]);
    }
    if (m.kind === "chat") {
      rows.push(["Lost to long waits", s.abandoned > 0 ? span(s.waited_s) : unbroken("0 s"), s.abandoned > 0 ? plural(s.abandoned, "chat", "chats") + " callers gave up on" : ""]);
      rows.push(["Model size", isNum(s.size_pct) ? num(s.size_pct) + "%" : DASH, isNum(s.auto_score) ? "makes the score " + s.auto_score.toFixed(1) + " for auto" : ""]);
    }
    nodes.push(tiles(rows));
    return nodes;
  }

  const line = (r) => "First word within " + unbroken(num(r.lines.word_ms / 1000) + " s");
  const share = (f) => (isNum(f.quick_chats) ? num(f.quick_chats) + " of " + num(f.timed_chats) + " (" + pct(f.quick_pct) + ")" : DASH);

  function renderPerformance(r) {
    const all = r.all_time;
    const week = r.last_7_days;
    const models = Array.isArray(r.models) ? r.models : [];
    const scored = models.filter((m) => m.score);
    const chats = scored.some((m) => m.kind === "chat");
    const nodes = [tiles(hardwareTiles(r.hardware || {}))];
    if (r.health_order === false) {
      nodes.push(el("p", "", "For now the operator has the pool order its boxes by load alone, so the score decides nothing."));
    }
    for (const m of scored) {
      nodes.push(...modelScore(m, r));
    }
    for (const m of models.filter((x) => x.shared && !x.kind)) {
      nodes.push(el("h3", "", text(m.model)), el("p", "", "The pool does not score this kind of model, so it has no position."));
    }

    const notes = [
      "The score joins the share of calls your box answers with the time it takes for a standard answer. A new box starts at 45, as if it had served 5 calls at a middling pace. Those 5 count in the score and in no other figure here.",
      "The pool tries better scores first more often. A box far below the best free one gets the calls the others have no room for.",
      "With few new calls any score drifts back toward 45: a low one climbs and a high one sinks. A call counts half as much after 2 days.",
    ];
    if (chats) {
      notes.push("The time runs from when your box takes a call to its last word. In the score, a chat its caller left after a long wait with no answer adds that wait.");
      notes.push("When a caller lets the pool choose the model (auto), a larger chat model counts for more. The position for chat includes that.");
    }
    notes.push("Test calls and calls with your own key do not count. A failed call counts too, also one that another box took over.");
    notes.push("After a repair, the operator can put your box back on the starting score. The history below stays as it is.");
    if (scored.length > 0) {
      const fold = el("details", "fold");
      fold.append(el("summary", "", "How the score works"), notesList(notes));
      nodes.push(fold);
    }

    for (const top of Array.isArray(r.top_boxes) ? r.top_boxes : []) {
      nodes.push(...topBoxes(top));
    }

    // The first-word figures are for streamed chats: a box that never served one goes without them.
    const words = isNum(all.timed_chats) || chats;
    const row = (name, f) => [name, f(all), f(week)];
    const rows = [
      row("Reliability", (f) => pct(f.reliability_pct)),
      row("Calls answered", (f) => count(f.answered)),
      row("Calls that failed through the box", (f) => count(f.failed)),
      row("Chats callers abandoned", (f) => count(f.abandoned)),
    ];
    const heads = ["Model", "Reliability"];
    if (words) {
      rows.push(row(line(r), share), row("Half of first words came within", (f) => time(f.p50_ms)), row("9 in 10 first words came within", (f) => time(f.p90_ms)));
      heads.push(line(r), "Half came within", "9 in 10 came within");
    }
    nodes.push(...table("own-figures-title", "History", ["Figure", "All time", "Last 7 days"], rows));
    if (models.length > 1) {
      nodes.push(...table("own-models-title", "History by model", heads, models.map((m) => {
        const a = m.all_time;
        const w = m.last_7_days;
        const kinds = models.filter((x) => x.model === m.model).length > 1; // the model's name alone would stand twice
        const cells = [text(m.model) + (kinds ? ", " + (WORK[m.kind] || { name: text(m.kind) }).name : ""), two(pct(a.reliability_pct), pct(w.reliability_pct))];
        if (words) {
          cells.push(two(share(a), share(w)), two(time(a.p50_ms), time(w.p50_ms)), two(time(a.p90_ms), time(w.p90_ms)));
        }
        return cells;
      })));
    }

    const facts = ["Reliability is the calls answered, out of those answered, failed and abandoned. An abandoned chat is one its caller left after a long wait with no answer."];
    const from = day(r.recorded_from);
    if (from) {
      let s = "Failed calls and abandoned chats are on record for this box from " + from + ".";
      if (r.answered_before > 0) {
        s += " It answered " + plural(r.answered_before, "call", "calls") + " with no such record, which the reliability leaves out.";
      }
      facts.push(s);
    } else if (r.answered_before > 0) {
      facts.push("The box answered " + plural(r.answered_before, "call", "calls") + " before failed calls were on record. The reliability leaves them out.");
    }
    const timed = day(r.timed_from);
    if (timed) {
      facts.push("Times to the first word are on record from " + timed + ". Each runs from when your box takes a streamed chat.");
    }
    facts.push("A dash means there is no record, or too few calls for a share: it takes " + num(r.lines.share) + ".");
    nodes.push(notesList(facts));
    $("own-perf").replaceChildren(...nodes);
  }

  // topBoxes is who holds the first places for one kind of work: a position and a name each.
  function topBoxes(top) {
    const work = WORK[top.kind] || { name: text(top.kind) };
    const h = el("h3", "", "Top boxes for " + work.name);
    h.id = "own-top-title-" + top.kind;
    const ul = el("ul", "own-top");
    ul.id = "own-top-" + top.kind;
    ul.setAttribute("aria-labelledby", h.id);
    ul.append(...top.boxes.map((b) => {
      const li = el("li", b.yours ? "yours" : "");
      li.append(el("span", "own-place", ordinal(b.position)), " ", el("bdi", "", text(b.name)), b.yours ? " (your box) " : " ");
      return li;
    }));
    return [h, ul];
  }

  function notesList(notes) {
    const ul = el("ul", "own-notes");
    ul.append(...notes.map((s) => el("li", "", s)));
    return ul;
  }

  // commandFor picks a model's runner and command as ct-agent's report does: the first recommended engine for
  // the kind of work that has one, then RUNNERS, then the first by name.
  function commandFor(engines, kind, cmds) {
    const keys = engines.filter((b) => Array.isArray(b.modalities) && b.modalities.includes(kind)).map((b) => b.runner_key);
    const key = keys.concat(RUNNERS, Object.keys(cmds).sort()).find((k) => k && Object.hasOwn(cmds, k) && text(cmds[k]));
    return key ? { runner: key, cmd: text(cmds[key]) } : null;
  }

  // A media bridge's entry in the catalog says what to run in words, so it shows as text.
  function commandCell(found, i) {
    if (!found) {
      return DASH;
    }
    if (found.runner === "bridge") {
      return found.cmd;
    }
    const box = el("div", "copyable");
    const code = el("code", "code cmd-code", found.cmd);
    code.id = "own-cmd-" + i;
    const copy = el("button", "btn sm copy", "Copy");
    copy.type = "button";
    copy.dataset.copy = code.id;
    copy.setAttribute("aria-label", "Copy the command");
    box.append(code, copy);
    return box;
  }

  function modelCell(top) {
    const s = el("span", "own-two");
    s.append(el("span", "", text(top.name)));
    s.append(el("span", "own-week", [text(top.quantization), text(top.licence)].filter(Boolean).join(", ")));
    if (isNum(top.score)) {
      s.append(el("span", "own-week", "Score " + num(top.score) + (text(top.score_metric) ? ", " + text(top.score_metric) : "")));
    }
    return s;
  }

  function renderHardware(r) {
    const c = r.classification || {};
    const basis = { estimated: "estimated from the memory", detected: "from the limit detected" }[c.usable_gpu_memory_basis] || "";
    const cores = isNum(c.gpu_cores) && c.gpu_cores > 0 ? plural(c.gpu_cores, "core", "cores") : "";
    const cards = isNum(c.gpu_count) && c.gpu_count > 1 ? plural(c.gpu_count, "GPU", "GPUs") : "";
    const own = isNum(c.discrete_vram_gb) && c.discrete_vram_gb > 0 ? num(c.discrete_vram_gb) + " GB of its own memory" : "";
    const nodes = [
      tiles([
        ["Chip", text(c.chip) || DASH, text(r.hardware && r.hardware.OS)],
        ["GPU", text(c.gpu) || DASH, [cards, cores, own].filter(Boolean).join(", ")],
        ["Memory", above0(c.system_memory_gb, " GB"), c.memory_architecture === "unified" ? "shared by the chip and the GPU" : ""],
        ["Usable for models", above0(c.usable_gpu_memory_gb, " GB"), basis],
      ]),
      el("p", "hint", "ct-agent reads the hardware each time it starts. After a change to the computer, restart it."),
    ];

    const engines = Array.isArray(r.backends) ? r.backends : [];
    const best = engines.find((b) => b.role === "primary") || engines[0];
    if (best) {
      nodes.push(el("h3", "", "Recommended engine"));
      const p = el("p");
      p.append(el("strong", "", text(best.name)));
      if (/^https:\/\//.test(text(best.install_url))) {
        const a = el("a", "", "Get " + text(best.name));
        a.href = best.install_url;
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        p.append(" ", a);
      }
      nodes.push(p);
    }

    const picks = (Array.isArray(r.modalities) ? r.modalities : []).filter((m) => m && m.top);
    if (picks.length > 0) {
      nodes.push(...table("own-picks-title", "Top model for each kind of work", ["Kind", "Model", "Fit", "How to run it"], picks.map((m, i) => [
        KINDS[m.modality] || text(m.modality),
        modelCell(m.top),
        (m.top.headroom === "comfortable" ? "Fits with room to spare" : "Fits, with little room") + ": needs " + above0(m.top.min_memory_gb, " GB"),
        commandCell(commandFor(engines, m.modality, m.top.runner_commands || {}), i),
      ])));
    }
    const without = Array.isArray(r.modalities_without_fit) ? r.modalities_without_fit : [];
    if (without.length > 0) {
      nodes.push(el("p", "", "The catalog has no model that fits this box for: " + without.map((m) => KINDS[m] || text(m)).join(", ") + "."));
    }
    if (text(r.catalog_warning)) { // the server's words are for the operator
      nodes.push(el("p", "", "This model list is more than 30 days old, so newer models may be missing."));
    }
    // ADR 0053: the attribution and the notice go wherever the picks and scores show.
    const credit = r.attribution || {};
    const lines = [text(credit.source), text(credit.notice), text(r.catalog_fetched_at) ? "Model catalog of " + text(r.catalog_fetched_at) + "." : ""];
    nodes.push(...lines.filter(Boolean).map((s) => el("p", "own-credit", s)));
    $("own-hw").replaceChildren(...nodes);
  }

  const WENT_WRONG = "That did not go through. Try again in a minute.";
  const REFUSALS = {
    "invalid key": "That key was not accepted. Check it and try again.",
    "box is disabled": "This box is turned off on the network, so its windows stay shut.",
  };

  const windows = () => [$("own-perf-window"), $("own-hw-window")];
  const put = (win, how) => win.dispatchEvent(new CustomEvent("ct-window", { detail: how }));
  let seq = 0; // the latest request; an older one's answer is dropped, as is any after Forget key

  function clear() {
    seq++;
    for (const win of windows()) {
      put(win, "away");
    }
    $("own-perf").replaceChildren();
    $("own-hw").replaceChildren();
    $("own-open").disabled = false;
  }

  function forget(message) {
    $("own-key").value = "";
    clear();
    clearInvites();
    say($("own-result"), message);
  }

  // refusal is what a failed answer means to the owner of box.
  function refusal(r, box) {
    return REFUSALS[r.message] || (r.status === 403 ? "That key does not open this box. Enter the owner key of " + box + "." : r.words) || WENT_WRONG;
  }

  async function open(box) {
    const field = $("own-key");
    const key = field.value.trim();
    const result = $("own-result");
    if (!key) {
      say(result, "Enter the owner key of " + box + ".", true);
      field.focus();
      return;
    }
    const mine = ++seq;
    $("own-open").disabled = true;
    say(result, "Opening.");
    const path = "/api/boxes/" + encodeURIComponent(box);
    const auth = { headers: { Authorization: "Bearer " + key } };
    const perf = await call("GET", path + "/performance", auth);
    const hw = perf.ok && perf.data && mine === seq ? await call("GET", path + "/recommendations", auth) : null;
    if (mine !== seq) {
      return;
    }
    if (!perf.ok || !perf.data) {
      clear();
      if (perf.status === 401 || perf.status === 403) { // a server that is away takes no link off the page
        clearInvites();
      }
      say(result, refusal(perf, box), true);
      field.focus();
      return;
    }
    $("own-open").disabled = false;
    renderPerformance(perf.data);
    if (hw.ok && hw.data) {
      renderHardware(hw.data);
    } else {
      $("own-hw").replaceChildren(el("p", "message error", hw.words || "The hardware profile did not arrive. Press Open to try again."));
    }
    say(result, "Open below. The gateway reads new calls every 15 seconds: press Open to see the latest.");
    put($("own-hw-window"), "open");
    put($("own-perf-window"), "open"); // last, so the focus rests on its title
    const stay = toInvite;
    toInvite = false;
    if (stay) {
      showInvite($("own-invite-title"));
    }
    inviteJob("", readInvites, stay ? makeButton : null);
  }

  let current = "";

  // ---- Invite a friend (ADR 0086) ----

  // The gateway gives an invite's link once, in the answer that made it. The page holds it in `made` and
  // in its field, and it leaves with the key.
  const INVITE_WORDS = "My computer answers people's questions on Community Tokens. Would yours like to join? This link lets one computer in:";
  const LINK_GONE = "The link that stood here is used up or was taken back.";
  let invites = null; // the gateway's latest list; null before the first
  let made = null; // the invite whose link the page shows: {id, link}
  let inviteTurn = 0; // the latest reading; an older one's answer is dropped, as is any after the key went
  let inviteBusy = false; // a press is under way, and the buttons wait
  let inviteRows = ""; // what the two lists show
  let toInvite = false; // the owner came by Invite a friend, so Open leaves them there


  function minute(ts) {
    const d = new Date(ts);
    return isNaN(d) ? DASH : d.toLocaleString("en-GB", { year: "numeric", month: "long", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  }

  const listOf = (v) => (Array.isArray(v) ? v : []);
  const makeButton = () => $("own-invite-make");
  const copyButton = () => $("own-invite-ready").querySelector(".copy");

  function clearInvites() {
    inviteTurn++;
    inviteBusy = false;
    invites = null;
    made = null;
    say($("own-invite-result"), "");
    drawInvites();
  }

  // drawInvites shows what the gateway said last. When it takes no more invites, its own words stand in
  // the button's place.
  function drawInvites() {
    const free = invites ? invites.can_make : 0;
    const none = !!invites && !(free > 0);
    const make = $("own-invite-make");
    setText($("own-invite-line"), "Bring a friend's computer. Your link lets one computer in" +
      (invites && isNum(invites.days) ? " and works for " + plural(invites.days, "day", "days") : "") + ".");
    $("own-invite-ready").hidden = !made;
    if ($("own-invite-link").textContent !== (made ? made.link : "")) {
      setText($("own-invite-link"), made ? made.link : "");
      setText(copyButton(), "Copy"); // Copied was said of the link before
    }
    $("own-invite-share").hidden = typeof navigator.share !== "function";
    $("own-invite-none").hidden = !none;
    setText($("own-invite-none"), none ? window.CT.inWords(text(invites.message)) || "This box can make no more invites for now." : "");
    make.hidden = none;
    make.parentElement.hidden = none;
    make.disabled = inviteBusy;
    setText(make, made ? "Make another link" : "Make an invite link");
    setText($("own-invite-places"), invites && !none && isNum(invites.places) ? num(free) + " of " + plural(invites.places, "place", "places") + " free." : "");

    const open = invites ? listOf(invites.open) : [];
    const friends = invites ? listOf(invites.brought) : [];
    const rows = JSON.stringify([open, friends, made && made.id]);
    if (rows !== inviteRows) { // a reading that changed nothing leaves the focus and a selection alone
      inviteRows = rows;
      const at = document.activeElement && document.activeElement.dataset.invite;
      $("own-invite-open").replaceChildren(...open.map(openRow).reverse()); // the newest first
      $("own-invite-friends").replaceChildren(...friends.map(friendRow).reverse());
      const back = at && [...$("own-invite-open").querySelectorAll("button")].find((b) => b.dataset.invite === at);
      if (back) {
        back.focus({ preventScroll: true });
      }
    }
    $("own-invite-open-part").hidden = open.length === 0;
    $("own-invite-friends-part").hidden = friends.length === 0;
    for (const b of $("own-invite-open").querySelectorAll("button")) {
      b.disabled = inviteBusy;
    }
  }

  function openRow(i) {
    const li = el("li");
    const words = el("span", "", "Made " + minute(i.made_at) + ". Ends " + (day(i.ends_at) || DASH) + ".");
    if (made && made.id === i.id) {
      words.append(" ", el("strong", "", "This is the link above."));
    }
    const back = el("button", "btn sm", "Take back");
    back.type = "button";
    back.dataset.invite = i.id;
    back.setAttribute("aria-label", "Take back the invite made " + minute(i.made_at));
    li.append(words, " ", back);
    return li;
  }

  // friendRow is a box that joined through the owner's. One that left is no link: its name may be
  // another box's by now.
  function friendRow(f) {
    const li = el("li");
    const name = el(f.left ? "span" : "a", "own-friend", text(f.box));
    if (!f.left) {
      name.href = "/hero/" + encodeURIComponent(text(f.box));
    }
    li.append(name, " ", el("span", "", "Joined " + (day(f.joined_at) || DASH) + ". " + (f.left ? "Has left the network since." :
      f.first_call_at ? "First question answered " + (day(f.first_call_at) || DASH) + "." : "Waiting for its first question.")));
    return li;
  }

  // asker sends requests about the invites of the box on the page, with the key as it stands now. Its
  // answer is null once the key went or a later reading began.
  function asker() {
    const turn = ++inviteTurn;
    const headers = { Authorization: "Bearer " + $("own-key").value.trim() };
    const path = "/api/boxes/" + encodeURIComponent(current) + "/invites";
    return async (method, id, body) => {
      const r = await call(method, path + (id ? "/" + encodeURIComponent(id) : ""), { headers: headers, body: body });
      return turn === inviteTurn ? r : null;
    };
  }

  // came is the box that joined with the link on the page, or "" when the two readings leave it open:
  // another invite may have been used or taken back between them.
  function came(before, now) {
    const left = listOf(before.open).filter((i) => !listOf(now.open).some((j) => j.id === i.id));
    const joined = listOf(now.brought).filter((f) => f.with_invite && !listOf(before.brought).some((g) => g.box === f.box && g.joined_at === f.joined_at));
    return left.length === 1 && joined.length === 1 ? text(joined[0].box) : "";
  }

  // Each job below returns what to say after it: {words, bad, refused}, or null when the key went
  // meanwhile. bad marks an error, and refused a key that opens this box no more.
  async function readInvites(ask) {
    const r = await ask("GET");
    if (!r) {
      return null;
    }
    if (!r.ok || !r.data) {
      const refused = r.status === 401 || r.status === 403;
      if (refused) {
        invites = null;
        made = null;
      }
      return { words: refusal(r, current), bad: true, refused: refused };
    }
    const before = invites;
    invites = r.data;
    if (made && !listOf(invites.open).some((i) => i.id === made.id)) {
      made = null;
      const who = came(before, invites);
      return { words: who ? who + " joined with your link." : LINK_GONE };
    }
    return { words: "" };
  }

  async function makeInvite(ask) {
    if (!invites) { // the list says whether this box may, so a refused key is refused once
      const list = await readInvites(ask);
      if (!list || list.bad || !(invites.can_make > 0)) {
        return list;
      }
    }
    const r = await ask("POST", "", {});
    if (!r) {
      return null;
    }
    const done = r.ok && !!r.data && !!text(r.data.link);
    if (done) {
      made = { id: r.data.id, link: r.data.link };
      invites = Object.assign({}, invites, { can_make: r.data.can_make, open: (invites.open || []).concat({ id: r.data.id, made_at: r.data.made_at, ends_at: r.data.ends_at }) });
    }
    const list = await readInvites(ask); // after a refusal too: another tab may have taken the last place
    if (!list || list.refused) {
      return list;
    }
    if (done) {
      return { words: made ? "Your link is ready." : LINK_GONE };
    }
    return !list.bad && !(invites.can_make > 0) ? list : { words: r.words || WENT_WRONG, bad: true };
  }

  async function takeBack(ask, id) {
    const r = await ask("DELETE", id);
    if (!r) {
      return null;
    }
    const over = r.ok || r.status === 404; // 404: used, past its days, or taken back in another tab
    if (over) {
      invites = Object.assign({}, invites, { open: invites.open.filter((i) => i.id !== id) });
      if (made && made.id === id) {
        made = null;
      }
    }
    const list = await readInvites(ask);
    if (!list || list.refused) {
      return list;
    }
    if (!over) {
      return { words: r.words || WENT_WRONG, bad: true };
    }
    const words = r.ok ? "Taken back. That link lets nobody in now." : "That invite was no longer open.";
    return { words: list.words && !list.bad ? words + " " + list.words : words }; // the link shown went meanwhile
  }

  // inviteJob runs one press. The button pressed waits meanwhile and drops the focus, which goes to next().
  async function inviteJob(words, job, next) {
    const field = $("own-key");
    const result = $("own-invite-result");
    if (inviteBusy) {
      return;
    }
    if (!field.value.trim()) {
      say(result, "Enter the owner key of " + current + " in the field Owner key first.", true);
      field.focus();
      return;
    }
    const from = document.activeElement;
    const ask = asker();
    inviteBusy = true;
    drawInvites();
    say(result, words);
    const end = await job(ask);
    if (!end) {
      return;
    }
    inviteBusy = false;
    drawInvites();
    say(result, end.words, end.bad);
    if (!end.bad) {
      say($("own-result"), ""); // it asked for the key and the press that made this
    }
    if (next && (document.activeElement === document.body || document.activeElement === from)) {
      const to = end.refused ? field : next();
      const at = to.closest("[hidden]") ? $("own-invite-title") : to;
      at.focus({ preventScroll: true });
      (at === copyButton() ? result : at).scrollIntoView({ block: "nearest" }); // the link comes in above the button pressed
    }
  }

  // Back in this tab, the lists follow what happened meanwhile: a friend who joined, or an invite made
  // or taken back in another tab. A reading that fails keeps what is there.
  document.addEventListener("visibilitychange", async () => {
    if (document.hidden || !invites || inviteBusy) {
      return;
    }
    const end = await readInvites(asker());
    if (end && (!end.bad || end.refused)) {
      drawInvites();
      if (end.words) {
        say($("own-invite-result"), end.words, end.bad);
      }
    }
  });

  function showInvite(focus) {
    $("invite-a-friend").scrollIntoView({ block: "start" });
    focus.focus({ preventScroll: true });
  }

  // inviteFriend takes the owner to the invite: to the key first, while its field is empty.
  CT.inviteFriend = function () {
    put($("own-window"), "open"); // it may be closed or rolled up
    toInvite = true;
    if ($("own-key").value.trim()) {
      showInvite(makeButton().hidden ? $("own-invite-title") : makeButton());
      return;
    }
    say($("own-result"), "Enter the owner key of " + current + ", then press Make an invite link.");
    $("own-window").scrollIntoView({ block: "start" });
    $("own-key").focus({ preventScroll: true });
  };

  $("own-invite-make").addEventListener("click", () => {
    toInvite = false;
    inviteJob("Making your link.", makeInvite, () => (made ? copyButton() : makeButton()));
  });
  $("own-invite-open").addEventListener("click", (ev) => {
    const btn = ev.target instanceof Element ? ev.target.closest("button[data-invite]") : null;
    if (btn) {
      inviteJob("Taking it back.", (ask) => takeBack(ask, btn.dataset.invite), makeButton);
    }
  });
  $("own-invite-share").addEventListener("click", async () => {
    if (!made) {
      return;
    }
    try {
      await navigator.share({ text: INVITE_WORDS + " " + made.link });
    } catch (e) {
      if (!e || e.name !== "AbortError") { // AbortError: the person closed the sheet
        say($("own-invite-result"), "The share sheet did not open. Press Copy to take the link.", true);
      }
    }
  });
  // A change in the field is another key, so what the last one showed goes.
  $("own-key").addEventListener("input", () => {
    if (invites || inviteBusy) {
      clearInvites();
    }
  });

  // ---- The owner's own status (presence.js, ADR 0104) ----

  // With the owner key in its field one press goes online. Without it the form opens, with this box named. An owner who
  // shows beside several boxes can leave this one out here.
  const drawShare = CTPresence.offer($("own-share-row"), () => ({
    box: current, key: $("own-key").value.trim(), opens: true, leaves: true, say: (words, bad) => say($("own-share-result"), words, bad),
  }));

  // ownBox shows YourBox.exe for box. The hero profile calls it each time it draws a box.
  CT.ownBox = function (box) {
    if (current !== box) {
      current = box;
      say($("own-share-result"), "");
      forget("");
    }
    setText($("own-key-of"), box);
    drawShare();
    $("own-window").hidden = false;
  };

  $("own-form").addEventListener("submit", (ev) => {
    ev.preventDefault();
    open(current);
  });
  $("own-forget").addEventListener("click", () => {
    forget("The key and the figures are gone from this page.");
    $("own-key").focus();
  });
  for (const win of windows()) {
    // window-buttons.js listens to the same click. This runs after it, once the window is closed.
    win.querySelector(".tb-close").addEventListener("click", () => window.setTimeout(() => {
      if (windows().every((w) => w.hidden) && ($("own-key").value || $("own-perf").firstChild)) {
        forget("Both windows are closed, so the key and the figures are gone from this page.");
        put($("own-window"), "open"); // it may be closed too, and it holds the message
        $("own-key").focus();
      }
    }, 0));
  }
  window.addEventListener("pagehide", () => forget(""));
})();

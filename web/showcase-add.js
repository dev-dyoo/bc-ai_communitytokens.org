// The window for makers on /showcase, which showcase.js loads once somebody comes near it: the form in
// three steps, the box beside it that shows what is typed, and what became of the entries that a key
// sent. The gateway decides what it takes, and what it refuses leads back to the field it is about.
//
// The key stays in a field and in one variable. It leaves them in the Authorization header of a call
// to this gateway, and is forgotten when the page goes away.
"use strict";

(function () {
  const { $, num, call, announce, setText, setSecret, forgetSecret, revealSecret } = window.CT;
  const form = $("add-form");
  const yours = $("yours");
  const ENTRIES = "/api/showcase/entries";

  let key = ""; // the maker's key
  let step = 1;
  let busy = false; // a call that changes something is on its way
  let changing = null; // the version that the maker changes, or null for a new entry
  let picture = null; // the chosen picture in base64, once it was read and found good
  let reading = Promise.resolve(); // the picture that is being read

  const next = $("add-next");
  const back = $("add-back");
  const sets = [...form.querySelectorAll("fieldset")];
  const kinds = [...form.querySelectorAll('[name="kind"]')];
  const front = $("add-box").querySelector(".cover");
  const canvas = front.querySelector("canvas");

  // ---- Fields and their faults ----

  // One field for each word that the gateway's refusals start with: its step, its element, and what the
  // form calls it in a sentence. The words fit every category.
  const FIELDS = {
    kind: { step: 1, el: kinds[0], wrong: $("add-kinds"), bad: $("add-kind-bad"), called: "The category" },
    address: { step: 1, el: $("add-link"), bad: $("add-link-bad"), called: "The link" },
    title: { step: 2, el: $("add-name"), bad: $("add-name-bad"), called: "The title" },
    name: { step: 2, el: $("add-slug"), bad: $("add-slug-bad"), called: "The name in the address" },
    line: { step: 2, el: $("add-line"), bad: $("add-line-bad"), called: "This line" },
    cover: { step: 2, el: $("add-picture"), bad: $("add-picture-bad"), called: "The picture" },
    by: { step: 2, el: $("add-by"), bad: $("add-by-bad"), called: "This name" },
    created_with: { step: 2, el: $("add-created"), bad: $("add-created-bad"), called: "This line" },
    made: { step: 2, el: $("add-made"), bad: $("add-made-bad"), called: "This text" },
    trailer: { step: 2, el: $("add-trailer"), bad: $("add-trailer-bad"), called: "This link" },
    shop: { step: 2, el: $("add-shop"), bad: $("add-shop-bad"), called: "This link" },
    key: { step: 3, el: $("add-key"), bad: $("add-key-bad"), called: "The key" },
    accept: { step: 3, el: $("add-accept"), bad: $("add-accept-bad"), called: "The tick" },
  };
  const NAME_RE = /^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$/;
  const KEY_RE = /^ctk_[!-~]+$/;
  const NEED_KEY = "Type your key. It starts with ctk_";

  const value = (field) => FIELDS[field].el.value.trim();
  // chosen is the button of the category, or null before the maker chose one. Its data has the words for it.
  const chosen = () => kinds.find((k) => k.checked) || null;
  const LINKS = ["trailer", "shop"]; // two more links, which some categories have
  const most = (field) => Number(FIELDS[field].el.dataset.most);
  // length counts a text as the gateway does: in characters, with one space for each run of them.
  const length = (text) => [...text.trim().replace(/\s+/g, " ")].length;

  // mark shows a fault under a field, or takes it away when words is "".
  function mark(el, bad, words) {
    setText(bad, words);
    bad.hidden = !words;
    if (words) {
      el.setAttribute("aria-invalid", "true");
    } else {
      el.removeAttribute("aria-invalid");
    }
  }

  const fault = (field, words) => mark(FIELDS[field].wrong || FIELDS[field].el, FIELDS[field].bad, words);

  // siteOf is the name of the site that a link opens, or "" when it names none that the public can reach.
  const siteOf = (link) => (link.match(/^https:\/\/([^\s/?#]+\.[^\s/?#.]+)(?=[/?#]|$)/i) || ["", ""])[1].toLowerCase();

  // faultOf is what is wrong with a field as it stands, or "".
  function faultOf(field) {
    const text = field === "accept" || field === "cover" || field === "kind" ? "" : value(field);
    const long = most(field) && length(text) > most(field);
    if (long) {
      const shorter = (field === "address" || LINKS.includes(field)) && text.includes("?") ? " A link often works without the ? and what follows it." : "";
      return FIELDS[field].called + " must be " + num(most(field)) + " characters or fewer. This has " + num(length(text)) + "." + shorter;
    }
    const seen = /[\p{L}\p{N}\p{P}\p{S}]/u.test(text);
    switch (field) {
      case "kind":
        return chosen() ? "" : "Choose what you made.";
      case "trailer":
      case "shop":
        if (!text || $("add-" + field + "-field").hidden) {
          return "";
        }
        // falls through
      case "address":
        if (/[^!-~]/.test(text)) { // a browser copies other letters, and spaces, in a form of ASCII signs
          return "Open the page and copy the link from the address bar.";
        }
        if (!/^https:\/\//i.test(text)) {
          return FIELDS.address.el.dataset.need;
        }
        return siteOf(text) ? "" : FIELDS.address.el.dataset.full;
      case "title":
        return seen ? "" : "Give it a title.";
      case "name":
        return $("add-slug-field").hidden || NAME_RE.test(text) ? "" : "Use 3 to 40 small letters, digits or hyphens, with a letter or a digit at each end.";
      case "line":
        return seen ? "" : "Say in a few words what it is.";
      case "cover":
        return picture ? "" : FIELDS.cover.bad.textContent || "Choose a picture for the front.";
      case "by":
        return seen ? "" : "Give a name.";
      case "key":
        return KEY_RE.test(text) ? "" : text ? NEED_KEY : "Press Make me a key. Or type the key that you have: it starts with ctk_";
      case "accept":
        return FIELDS.accept.el.checked ? "" : "Tick this to send it.";
      default:
        return "";
    }
  }

  // check marks each fault in a step and takes the focus to the first. It reports whether the step is good.
  function check(n) {
    let first = null;
    for (const [field, f] of Object.entries(FIELDS)) {
      if (f.step === n) {
        const words = faultOf(field);
        fault(field, words);
        first = first || (words ? f.el : null);
      }
    }
    if (first) {
      first.focus();
    }
    return !first;
  }

  // The key at the foot of a phone's keyboard says Next in the fields of the second step, so Enter leads to
  // the next field there. The button goes on to the next step, and so does Enter in the other two.
  form.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.isComposing && step === 2 && ["text", "url"].includes(e.target.type)) {
      const fields = [...sets[1].querySelectorAll("input, textarea")].filter((f) => !f.closest(".field[hidden]"));
      e.preventDefault();
      fields[fields.indexOf(e.target) + 1].focus();
    }
  });

  // The browser brings the line with the cursor into sight, and the rest of a tall field may stay under the box.
  FIELDS.made.el.addEventListener("focus", () => FIELDS.made.el.scrollIntoView({ block: "nearest" }));

  // needsName reports whether the gateway can make no name for the address out of the title, such as
  // "Go" or one in Russian letters.
  const needsName = () => value("title").toLowerCase().replace(/[^\p{Script=Latin}0-9]+/gu, "-").replace(/^-|-$/g, "").length < 3;

  // ---- The steps ----

  // begin brings the start of the step into sight. Whoever comes to change an entry first reads what the form
  // does with it. The reason for the change stands under the bar of the steps, so it is there in each one.
  function begin() {
    (changing && step === 1 ? $("add-lede") : form.querySelector(".steps")).scrollIntoView({ block: "start" });
  }

  function turn(n, focus) {
    step = n;
    sets.forEach((s, i) => {
      s.hidden = i + 1 !== n;
    });
    form.querySelectorAll(".meter i").forEach((m, i) => m.classList.toggle("full", i < n));
    setText($("add-step"), "Step " + n + " of 3");
    setText(next, n === 3 ? "Send it" : "Next");
    setText($("add-bad"), "");
    back.disabled = n === 1;
    form.classList.toggle("further", n > 1);
    if (focus) {
      // The step's name takes the focus, so a phone keeps its keyboard down until a field is pressed.
      begin();
      sets[n - 1].querySelector("legend").focus({ preventScroll: true });
    }
  }

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (busy) {
      return;
    }
    if (step === 2) {
      busy = true;
      await reading;
      busy = false;
    }
    if (step === 2 && !changing && $("add-slug-field").hidden && value("title") && needsName()) {
      $("add-slug-field").hidden = false;
    }
    if (!check(step)) {
      return;
    }
    if (step < 3) {
      turn(step + 1, true);
    } else {
      send();
    }
  });
  back.addEventListener("click", () => {
    if (!busy) {
      turn(step - 1, true);
    }
  });

  for (const [field, f] of Object.entries(FIELDS)) {
    f.el.addEventListener("input", () => {
      if (field !== "cover") { // the picture has faults of its own, which reading it finds
        fault(field, "");
      }
    });
  }
  form.addEventListener("input", paint);
  // Somebody who types example.org/play, or the same with http, means its https address.
  for (const field of ["address", ...LINKS]) {
    FIELDS[field].el.addEventListener("change", () => {
      const typed = value(field).replace(/^http:\/\//i, "");
      if (/^[^\s:/]+\.[^\s:]+$/.test(typed)) {
        FIELDS[field].el.value = "https:" + "//" + typed;
        paint();
      }
    });
  }
  for (const k of kinds) {
    k.addEventListener("change", () => {
      fault("kind", "");
      if (shown) { // another category may show more of the picture, or less
        draw(shown);
        setText($("add-picture-hint"), noteOn(shown) || HINT);
      }
    });
  }
  FIELDS.name.el.addEventListener("change", () => {
    FIELDS.name.el.value = value("name").toLowerCase().replace(/[\s_]+/g, "-");
  });

  // ---- The box, as one types ----

  // spine is as many whole words of a title as the side of the box has room for.
  function spine(title) {
    let out = "";
    for (const w of title.split(/\s+/)) {
      if ([...(out + " " + w).trim()].length > 17) {
        break;
      }
      out = (out + " " + w).trim();
    }
    return out || [...title].slice(0, 16).join("");
  }

  // short is a site's name as its card has room for: a long one loses its beginning, as Site in entry_page.go
  // has it.
  function short(site) {
    const parts = site.split(".");
    let from = Math.max(0, parts.length - 2);
    while (from > 0 && parts.slice(from - 1).join(".").length <= 40) {
      from--;
    }
    return (from > 0 ? "..." : "") + parts.slice(from).join(".");
  }

  // speak gives the form the words of the chosen category. Before there is one it keeps those that fit all.
  const PLAIN = Object.fromEntries([...form.querySelectorAll("[data-says]")].map((el) => [el.dataset.says, el.textContent]));
  const WHERE = $("add-link-hint").textContent;
  const BUTTONS = { play: "/img/showcase/icon-play-lime.svg", read: "/img/showcase/icon-read-lime.svg", look: "/img/showcase/icon-look-lime.svg" };

  function speak() {
    const words = chosen() ? chosen().dataset : {};
    for (const el of form.querySelectorAll("[data-says]")) {
      setText(el, words[el.dataset.says] || PLAIN[el.dataset.says]);
    }
    for (const field of LINKS) {
      $("add-" + field + "-field").hidden = !words[field];
    }
    setText($("add-link-hint"), words.where || WHERE);
    const box = $("add-box");
    for (const object of ["book", "record", "tape", "frame"]) {
      box.classList.toggle("as-" + object, words.object === object);
    }
    setText(front.querySelector(".blank span"), (words.yours || "Your creation") + " here");
    setText(front.querySelector("[data-strip]"), words.strip || "Made with");
    return words;
  }

  function paint() {
    const tag = $("add-tag");
    const title = value("title");
    const pool = $("add-pool").checked;
    const words = speak();
    setText($("add-box").querySelector(".spine b"), spine(title));
    setText(front.querySelector(".titled bdi"), title);
    front.querySelector(".blank").hidden = !!(title || picture);
    front.querySelector(".titled").hidden = !title || !!picture;
    canvas.hidden = !picture;
    $("add-box").classList.toggle("printed", !!(title || picture));
    $("add-box").classList.toggle("lit", pool);
    for (const strip of $("add-box").querySelectorAll(".lime, .halo")) {
      strip.hidden = !pool;
    }
    setText(tag.querySelector(".nm bdi"), title || words.yours || "Your creation");
    setText(tag.querySelector(".ln bdi"), value("line") || "A few words about it.");
    setText(tag.querySelector(".btn span"), words.verb || "Open");
    const sign = tag.querySelector(".btn img");
    if (sign.getAttribute("src") !== BUTTONS[words.sign || "play"]) {
      sign.src = BUTTONS[words.sign || "play"];
    }
    tag.querySelector(".btn").classList.toggle("off", !title || !!faultOf("address"));
    const site = faultOf("address") ? "" : siteOf(value("address"));
    setText(tag.querySelector(".site"), short(site));
    tag.querySelector(".site").hidden = !site;
    tag.querySelector(".costs").hidden = !$("add-paid").checked;
    for (const field of ["title", "line", "by", "created_with", "made"]) {
      const n = length(value(field));
      const count = FIELDS[field].el.closest(".field").querySelector(".count");
      setText(count, n > most(field) * 0.66 ? num(n) + " of " + num(most(field)) : "");
      count.classList.toggle("over", n > most(field));
    }
  }

  // ---- The picture ----

  const MIB = 1 << 20;

  const SMALL = "This picture is smaller than the front, so a soft copy of it fills the rest. One of 720 by 960 pixels or more fills the front.";
  const WHOLE = "All of it shows, and a soft copy of it fills the rest.";
  const HINT = $("add-picture-hint").textContent;
  let shown = null; // the picture on the front

  // sizeOf is the size at which a picture stands on the front, as the gateway has it. It fills the front, and a
  // smaller one keeps its size. With a category that shows all of a picture, it is scaled down until all of it
  // stands there, unless it is almost of the front's shape (wholeSize in entry_cover.go).
  function sizeOf(img) {
    const [W, H] = [canvas.width, canvas.height];
    const [w, h] = [img.naturalWidth, img.naturalHeight];
    const large = w >= W && h >= H;
    const [wide, tall] = [w * H, h * W];
    let scale = large ? Math.max(W / w, H / h) : 1;
    if (chosen() && chosen().dataset.whole && !(large && 30 * Math.abs(wide - tall) <= Math.max(wide, tall))) {
      scale = Math.min(1, W / w, H / h);
    }
    return [Math.max(1, Math.round(w * scale)), Math.max(1, Math.round(h * scale))];
  }

  // noteOn is what the maker reads about a picture that leaves a part of the front free, or "".
  function noteOn(img) {
    const [w, h] = sizeOf(img);
    if (w >= canvas.width && h >= canvas.height) {
      return "";
    }
    return w < img.naturalWidth ? WHOLE : SMALL;
  }

  // draw puts a picture on the front as the gateway does. Where it leaves a part free, its own middle stands
  // behind it, enlarged over the front, soft and darker (coverGround in entry_cover.go).
  function draw(img) {
    const [W, H] = [canvas.width, canvas.height];
    const [w, h] = [img.naturalWidth, img.naturalHeight];
    const [wide, tall] = sizeOf(img);
    const pen = canvas.getContext("2d");
    pen.imageSmoothingQuality = "high";
    if (wide < W || tall < H) {
      const [seenW, seenH] = [Math.min(w, W * w / wide), Math.min(h, H * h / tall)];
      const [cutW, cutH] = [Math.min(seenW, Math.max(1, seenH * W / H)), Math.min(seenH, Math.max(1, seenW * H / W))];
      const few = document.createElement("canvas");
      [few.width, few.height] = [9, 12];
      const soft = few.getContext("2d");
      soft.fillStyle = "#000080";
      soft.fillRect(0, 0, 9, 12);
      soft.imageSmoothingQuality = "high";
      soft.drawImage(img, (w - cutW) / 2, (h - cutH) / 2, cutW, cutH, 0, 0, 9, 12);
      pen.drawImage(few, 0, 0, W, H);
      pen.fillStyle = "rgb(0 0 0 / 0.45)";
      pen.fillRect(0, 0, W, H);
    }
    pen.fillStyle = "#000080"; // under the clear parts of a picture
    pen.fillRect((W - wide) / 2, (H - tall) / 2, wide, tall);
    pen.drawImage(img, (W - wide) / 2, (H - tall) / 2, wide, tall);
  }

  // lighter is a picture as a JPEG that the gateway takes, in base64: large enough for the front at twice its
  // size, or at its size where that is too heavy. It is "" when none is light enough.
  function lighter(img) {
    const { bytes, pixels } = FIELDS.cover.el.dataset;
    const fit = Math.min(1, Math.max(canvas.width / img.naturalWidth, canvas.height / img.naturalHeight));
    for (const [scale, quality] of [[Math.min(1, 2 * fit), 0.9], [fit, 0.9], [fit, 0.6], [fit, 0.3]]) {
      const copy = document.createElement("canvas");
      [copy.width, copy.height] = [img.naturalWidth, img.naturalHeight].map((side) => Math.max(1, Math.round(side * scale)));
      if (copy.width * copy.height > Number(pixels)) {
        continue;
      }
      const pen = copy.getContext("2d");
      pen.imageSmoothingQuality = "high";
      pen.fillStyle = "#000080";
      pen.fillRect(0, 0, copy.width, copy.height);
      pen.drawImage(img, 0, 0, copy.width, copy.height);
      const [type, code] = copy.toDataURL("image/jpeg", quality).split(",");
      if (type.startsWith("data:image/jpeg") && code.length * 0.75 <= Number(bytes)) {
        return code;
      }
    }
    return "";
  }

  const dataOf = (file) => new Promise((done, fail) => {
    const r = new FileReader();
    r.onload = () => done(r.result);
    r.onerror = () => fail(r.error);
    r.readAsDataURL(file);
  });

  const HUGE = 50; // the most MB of a file that this page opens, so that a phone does not run out of memory

  // read opens a chosen file. It returns the picture and what to send of it in base64: the file itself where the
  // gateway takes it, and a lighter copy of one that is too heavy, too large or of another type. Otherwise it
  // throws what is wrong, for the maker. A file is judged by how it begins, since its name can say anything.
  async function read(file) {
    const { bytes, pixels } = FIELDS.cover.el.dataset;
    let head = "";
    let data = "";
    if (file.size > HUGE * MIB) {
      throw new Error("The picture is over " + HUGE + " MB. Save a smaller one.");
    }
    try {
      head = [...new Uint8Array(await file.slice(0, 8).arrayBuffer())].map((b) => b.toString(16).padStart(2, "0")).join("");
      data = await dataOf(file);
    } catch (e) {
      throw new Error("The picture could not be read. Choose it again.", { cause: e });
    }
    const type = head === "89504e470d0a1a0a" ? "png" : head.startsWith("ffd8ff") ? "jpeg" : "";
    const code = data.slice(data.indexOf(",") + 1);
    const img = new Image();
    img.src = type ? "data:image/" + type + ";base64," + code : data;
    try {
      await img.decode();
    } catch (e) {
      throw new Error(type ? "The picture is damaged. Save it again as a PNG or a JPEG." : "This file does not open as a picture. Choose a PNG or a JPEG.", { cause: e });
    }
    const fine = type && file.size <= Number(bytes) && img.naturalWidth * img.naturalHeight <= Number(pixels);
    const sent = fine ? code : lighter(img);
    if (!sent) {
      throw new Error("The picture is too large for this page. Save a smaller one.");
    }
    return { code: sent, img: img };
  }

  async function choose(file) {
    let got = null;
    let words = "";
    try {
      got = file ? await read(file) : null;
    } catch (e) {
      words = e.message;
    }
    if (FIELDS.cover.el.files[0] !== file) {
      return; // another one was chosen meanwhile
    }
    picture = got && got.code;
    shown = got && got.img;
    if (got) {
      draw(got.img);
      announce(("The picture is in its place. " + noteOn(got.img)).trim());
    } else if (words) {
      FIELDS.cover.el.value = "";
      announce(words);
    }
    setText($("add-picture-hint"), (got && noteOn(got.img)) || HINT);
    fault("cover", words);
    paint();
  }
  FIELDS.cover.el.addEventListener("change", () => {
    reading = choose(FIELDS.cover.el.files[0]);
  });

  // ---- Sending ----

  // sentence writes a message of the gateway as a sentence.
  const sentence = (words) => words.charAt(0).toUpperCase() + words.slice(1) + (/[.!?]$/.test(words) ? "" : ".");
  // ofKey is a refusal of the key in words for its owner.
  const ofKey = (r) => (r.message === "invalid key" ? "This gateway does not know this key. Look at it again." : r.words);
  const badKey = (r) => r.status === 401 || r.status === 403;

  // refused shows why the gateway took no entry, at the field that it is about or over the buttons.
  function refused(r) {
    let field = "";
    let words = "";
    const own = r.message.match(/^(kind|address|title|name|line|cover|by|created_with|made|trailer|shop|accept)\b/);
    if (badKey(r)) {
      [field, words] = ["key", ofKey(r)];
    } else if (own) {
      [field, words] = [own[1], FIELDS[own[1]].called + sentence(r.message).slice(own[1].length)];
    } else if (/^the (picture|entry is over)/.test(r.message)) {
      [field, words] = ["cover", sentence(r.message)];
    } else if (/^(this name is|you have an entry with|an approved entry keeps)/.test(r.message)) {
      [field, words] = ["name", sentence(r.message)];
    }
    if (!field) {
      const lost = r.data ? "" : " What you typed is still here. It may have arrived, and Sent one already? shows whether it did.";
      setText($("add-bad"), r.words + lost);
      $("add-bad").scrollIntoView({ block: "nearest" }); // it pushed the button down, on a phone off the screen
      return;
    }
    if (field === "name") {
      $("add-slug-field").hidden = false;
    }
    if (FIELDS[field].step !== step) {
      turn(FIELDS[field].step, false);
    }
    fault(field, words);
    FIELDS[field].el.focus();
  }

  // wait marks a button while its call is on its way. A second press does nothing meanwhile.
  function wait(button, words) {
    const was = button.textContent;
    busy = true;
    button.setAttribute("aria-disabled", "true");
    setText(button, words);
    return () => {
      busy = false;
      button.removeAttribute("aria-disabled");
      setText(button, was);
    };
  }

  const ask = (method, path, body) => call(method, path, { headers: { Authorization: "Bearer " + key }, body: body });

  async function send() {
    const entry = {
      kind: chosen().value, address: value("address"), title: value("title"), line: value("line"), by: value("by"),
      created_with: value("created_with"), made: value("made"), pool: $("add-pool").checked, paid: $("add-paid").checked, accept: $("add-accept").checked, cover: picture,
    };
    if (!$("add-slug-field").hidden) {
      entry.name = value("name");
    }
    for (const field of LINKS) {
      if (!$("add-" + field + "-field").hidden) {
        entry[field] = value(field);
      }
    }
    key = value("key");
    next.focus({ preventScroll: true }); // the fields rest while the entry is on its way
    sets[2].inert = true;
    form.classList.add("sending");
    setText($("add-bad"), "");
    announce("Sending.");
    const done = wait(next, "Sending");
    const r = changing ? await ask("PUT", ENTRIES + "/" + encodeURIComponent(changing.name), entry) : await ask("POST", ENTRIES, entry);
    done();
    sets[2].inert = false;
    form.classList.remove("sending");
    if (!r.ok || !r.data) {
      refused(r);
      return;
    }
    empty(); // the box beside it stays until the maker starts another
    await list(r.data);
  }

  // empty makes the form ready for a new entry.
  function empty() {
    form.reset();
    changing = null;
    picture = null;
    shown = null;
    for (const field of Object.keys(FIELDS)) {
      fault(field, "");
    }
    $("add-slug-field").hidden = true;
    $("add-asked").hidden = true;
    setText($("add-picture-hint"), HINT);
    setText($("add-title"), "Showcase your creation");
    setText($("add-lede"), LEDE);
    turn(1, false);
  }
  const LEDE = $("add-lede").textContent;

  // change opens the form with a version filled in. The gateway keeps no picture that could be sent
  // again, so the form asks for it. An entry that is gone is sent again under its name.
  function change(e, live, gone) {
    empty();
    changing = e;
    (kinds.find((k) => k.value === e.kind) || kinds[kinds.length - 1]).checked = true; // a word this page has never heard is another project
    for (const [field, text] of [["address", e.address], ["trailer", e.trailer || ""], ["shop", e.shop || ""], ["title", e.title], ["line", e.line], ["by", e.by], ["created_with", e.created_with || ""], ["made", e.made], ["name", e.name], ["key", key]]) {
      FIELDS[field].el.value = text;
    }
    $("add-pool").checked = e.claims_pool;
    $("add-paid").checked = e.paid;
    $("add-slug-field").hidden = live; // an approved entry keeps its name
    setText($("add-title"), gone ? "Send it again" : "Change what you sent");
    setText($("add-lede"), (live ? "What is on the shelf stays as it is until we approve the change. " : "") + "The form asks for the picture again.");
    const answered = e.state === "ask" || e.state === "declined";
    setText($("add-asked").querySelector("b"), e.state === "declined" ? "Why we declined it" : "What to change");
    setText($("add-asked").querySelector("bdi"), answered ? e.reason : "");
    $("add-asked").hidden = !answered || !e.reason;
    paint();
    look(false);
  }

  // ---- What became of an entry ----

  // look shows what became of the entries, or the form again.
  function look(yes) {
    form.hidden = yes;
    yours.hidden = !yes;
    $("add").querySelector(".add-side").classList.toggle("idle", yes);
    if (yes) {
      const typed = changing || ["address", "title", "line", "by", "created_with", "made", ...LINKS].some(value) || picture;
      $("yours-back").hidden = !typed && !!key;
      $("yours-new").hidden = !key || (!!typed && !changing);
      setText($("yours-back"), changing ? "Back to the change" : "Back to the form");
    }
    if (yes) {
      $("yours-title").scrollIntoView({ block: "start" });
    } else {
      begin();
    }
    (yes ? $("yours-title") : sets[step - 1].querySelector("legend")).focus({ preventScroll: true });
  }

  // askKey shows the field for the key in place of the list.
  function askKey(words) {
    key = "";
    $("yours-key").value = "";
    $("yours-ask").hidden = false;
    $("yours-list").replaceChildren();
    for (const id of ["yours-list", "yours-says", "yours-other", "yours-new"]) {
      $(id).hidden = true;
    }
    $("yours-back").hidden = false;
    setText($("yours-title"), "How yours is doing");
    setText($("yours-bad"), "");
    mark($("yours-key"), $("yours-key-bad"), words);
  }

  const day = (at) => {
    const d = new Date(at || "");
    return Number.isNaN(d.getTime()) ? "" : d.toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });
  };

  // SAYS is what each state means, by the class of its picture.
  const SAYS = {
    waiting: ["wait", "Waiting", () => "We have your link and will open it."],
    live: ["up", "On the shelf", (e) => "We looked at it, and it is up." + (e.premiere ? " It opens with a premiere, a small show with a link to share." : "") + (e.claims_pool && !e.pool ? " The lime strip comes once we have seen the calls." : "")],
    ask: ["fix", "To change", (e) => e.reason],
    declined: ["off", "Declined", (e) => e.reason],
    removed: ["off", "Taken down", () => "It is gone, and you can send it again."],
  };

  // standing picks what a maker needs to know of one entry from all its versions, the newest first: the
  // answer to the last one sent, and the one on the shelf.
  function standing(versions) {
    const live = versions.find((e) => e.state === "live");
    const last = versions[0];
    if (last.state === "waiting" || last.state === "ask" || (last.state === "declined" && last.title)) {
      return live ? [last, live] : [last];
    }
    return live ? [live] : last.state === "removed" && last.title ? [last] : [];
  }

  // byName groups the versions by entry. One that was given another name before its approval counts under
  // the new name alone: its old one went in the moment the new one came.
  function byName(all) {
    const entries = new Map();
    for (const e of all) {
      if (e.state !== "removed" || !all.some((o) => o.name !== e.name && o.sent_at === e.decided_at)) {
        entries.set(e.name, [...(entries.get(e.name) || []), e]);
      }
    }
    return [...entries.values()].map(standing).filter((s) => s.length > 0);
  }

  function stateOf(e, change) {
    const [picture, name, says] = SAYS[e.state];
    const li = document.createElement("li");
    li.className = picture;
    const parts = ["i", "b", "bdi", "small"].map((tag) => document.createElement(tag));
    parts[1].textContent = name;
    parts[2].textContent = change && e.state === "waiting" ? "We have your change. What is on the shelf stays as it is until we approve it." : says(e);
    const [verb, at] = e.state === "waiting" ? ["Sent ", e.sent_at] : [{ live: "Since ", removed: "" }[e.state] ?? "Answered ", e.decided_at];
    parts[3].textContent = day(at) && verb + day(at);
    li.append(...parts);
    return li;
  }

  function card(shown) {
    const li = $("yours-entry").content.cloneNode(true).querySelector("li");
    const live = shown.find((e) => e.state === "live");
    const last = shown[0];
    const part = (what) => li.querySelector('[data-do="' + what + '"]');
    li.querySelector("h3 bdi").textContent = last.title;
    li.querySelector(".states").append(...shown.map((e) => stateOf(e, !!live && e !== live)));
    const gone = last.state === "removed" || (last.state === "declined" && !live);
    part("change").textContent = gone ? "Send it again" : "Change it";
    part("remove").hidden = gone;
    part("look").hidden = !live;
    if (live) {
      part("look").href = "/showcase/" + encodeURIComponent(live.name);
    }
    if (live && live.premiere) {
      part("premiere").href = live.premiere;
      part("premiere").hidden = false;
    }
    for (const what of ["change", "remove", "look", "premiere", "yes", "keep"]) {
      part(what).append(quiet(" " + last.title));
    }
    li.querySelector(".sure p").textContent = live ? "Take it down? It leaves the shelf at once." : "Take it down? We then stop looking at it.";

    const sure = (yes) => {
      li.querySelector(".acts").hidden = yes;
      li.querySelector(".sure").hidden = !yes;
      part(yes ? "keep" : "remove").focus();
    };
    part("change").addEventListener("click", () => change(last, !!live, gone));
    part("remove").addEventListener("click", () => {
      sure(true);
      announce(li.querySelector(".sure p").textContent);
    });
    part("keep").addEventListener("click", () => sure(false));
    part("yes").addEventListener("click", async (e) => {
      if (busy || e.detail > 1) { // the second half of a double press on the button that stood here
        return;
      }
      const done = wait(part("yes"), "Taking it down");
      const r = await ask("DELETE", ENTRIES + "/" + encodeURIComponent(last.name));
      done();
      if (badKey(r)) {
        askKey(ofKey(r));
        $("yours-key").focus();
      } else if (!r.ok && r.status !== 404) { // with 404 it was gone already
        setText($("yours-bad"), r.words + " It still stands.");
      } else {
        if (changing && changing.name === last.name) {
          empty();
        }
        await list(null, live ? "The shelf on this page shows it until you reload." : "");
      }
    });
    return li;
  }

  function quiet(words) {
    const s = document.createElement("span");
    s.className = "visually-hidden";
    s.textContent = words;
    return s;
  }

  // list reads the entries of the key and shows them. After a send, sent is the version that arrived. After
  // an entry was taken down, gone is what is left to say about it, or "".
  async function list(sent, gone) {
    const r = await ask("GET", "/api/showcase/mine");
    if (badKey(r)) {
      askKey(ofKey(r));
      if (!yours.hidden) {
        $("yours-key").focus();
      }
      return;
    }
    const all = r.ok && Array.isArray(r.data) ? r.data.filter((e) => e && e.name) : sent ? [sent] : null;
    setText($("yours-bad"), all ? "" : r.words);
    if (!all) {
      return;
    }
    const cards = byName(all).map(card);
    let says = cards.length === 0 ? "This key has sent nothing that stands or waits." : "";
    if (sent) {
      says = "A person looks at it before it goes on the shelf. To see our answer, come back here, press Sent one already? and give the same key.";
      $("yours-new-key").append($("add-new")); // a key that was made here can still be saved
    } else if (gone !== undefined) {
      says = gone;
    }
    setText($("yours-title"), sent ? "Thank you, it is here" : gone !== undefined ? "Taken down" : "How yours is doing");
    setText($("yours-says"), says);
    $("yours-says").hidden = !says;
    $("yours-ask").hidden = true;
    $("yours-other").hidden = false;
    $("yours-list").replaceChildren(...cards);
    $("yours-list").hidden = cards.length === 0;
    look(true);
  }

  $("add-sent").addEventListener("click", async () => {
    if (busy) {
      return;
    }
    if (!key) {
      askKey("");
      look(true);
      return;
    }
    const done = wait($("add-sent"), "Looking");
    await list(null);
    done();
    if (yours.hidden) { // the list did not load, or the key is no good now
      $("yours-ask").hidden = false;
      look(true);
    }
  });
  $("yours-ask").addEventListener("submit", async (e) => {
    e.preventDefault();
    const typed = $("yours-key").value.trim();
    const good = KEY_RE.test(typed);
    if (busy) {
      return;
    }
    mark($("yours-key"), $("yours-key-bad"), good ? "" : NEED_KEY);
    if (!good) {
      $("yours-key").focus();
      return;
    }
    key = typed;
    const done = wait($("yours-show"), "Looking");
    await list(null);
    done();
  });
  $("yours-key").addEventListener("input", () => mark($("yours-key"), $("yours-key-bad"), ""));
  // ---- A key for whoever has none ----

  let own = ""; // the key that was made here

  // forget takes it off the page.
  function forget() {
    own = "";
    $("add-new").hidden = true;
    forgetSecret("add-new-code");
    $("add-first").after($("add-new"));
    $("add-first").hidden = false;
  }

  // whyNoKey is what the gateway answered in place of a key, for somebody who has never had one.
  function whyNoKey(r) {
    if (r.status === 429) {
      const at = new Date(r.data && r.data.retry_at);
      const when = Number.isNaN(at.getTime()) ? "later" : "at " + at.toLocaleTimeString("en-CA", { hour: "numeric", minute: "2-digit" });
      return "Your network has used its new keys for this hour. Try again " + when + ". What you typed stays here while this page is open.";
    }
    return r.status === 503 ? "New keys are paused for now. A key that you have already still works." : r.words || "The key did not arrive. Press the button again.";
  }

  $("add-first-open").addEventListener("click", () => {
    const open = $("add-first-in").hidden;
    $("add-first-in").hidden = !open;
    $("add-first-open").setAttribute("aria-expanded", String(open));
  });
  $("add-notice").addEventListener("input", () => mark($("add-notice"), $("add-notice-bad"), ""));
  $("add-first-make").addEventListener("click", async () => {
    if (busy) {
      return;
    }
    if (!$("add-notice").checked) {
      mark($("add-notice"), $("add-notice-bad"), "Tick this to get a key.");
      $("add-notice").focus();
      return;
    }
    mark($("add-notice"), $("add-notice-bad"), "");
    const done = wait($("add-first-make"), "Making it");
    const r = await call("POST", "/api/keys", { body: { accept: true, label: "Showcase" } });
    done();
    if (!r.ok || !r.data || !KEY_RE.test(r.data.key || "")) {
      setText($("add-notice-bad"), whyNoKey(r));
      $("add-notice-bad").hidden = false;
      return;
    }
    own = r.data.key;
    FIELDS.key.el.value = own;
    fault("key", "");
    setSecret("add-new-code", own);
    $("add-first").hidden = true;
    $("add-new").hidden = false;
    $("add-new-says").focus({ preventScroll: true });
    $("add-new").scrollIntoView({ block: "nearest" });
  });
  $("add-new-show").addEventListener("click", () => revealSecret("add-new-code", $("add-new-show").getAttribute("aria-pressed") !== "true"));
  $("add-new-save").addEventListener("click", () => {
    const text = "Your Community Tokens key\n\n" + own + "\n\nWith it you see our answer, change what you sent or take it down:\n" + window.location.origin + "/showcase#add\n\nKeep it to yourself. Whoever has it can do the same.\n";
    const link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    link.download = "community-tokens-key.txt";
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(link.href), 60000);
    announce("The file with your key is among your downloads.");
  });

  $("yours-other").addEventListener("click", () => {
    FIELDS.key.el.value = "";
    forget();
    askKey("");
    $("yours-key").focus();
  });
  $("yours-back").addEventListener("click", () => look(false));
  $("yours-new").addEventListener("click", () => {
    const same = key;
    empty();
    paint();
    FIELDS.key.el.value = same;
    look(false);
  });

  // The key goes with the page, also when the browser keeps the page for the Back button.
  window.addEventListener("pagehide", () => {
    FIELDS.key.el.value = "";
    forget();
    askKey("");
  });

  paint();
  form.hidden = false;
  window.CTFrame.rest([$("add").querySelector(".add-side")]);
})();

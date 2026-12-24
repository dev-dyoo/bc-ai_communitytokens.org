// Verified Hero Profile (/hero and /hero/<box>) and CommunityBadges.exe footer embed generator.
// Every value goes into the page via textContent, and every image path is validated against the
// site's own static assets before use.
"use strict";

document.addEventListener("DOMContentLoaded", () => {
  const { $, BOX_RE, num, setText, say, call } = CT;
  const ID_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/;
  const BADGE_IMG = /^\/img\/badges\/[a-z0-9-]+(@[24]x)?\.png$/;
  const KINDS = { rule: "Rule badge", admin: "Foundation badge" };

  // statusOf is a card's status as the page shows it: online, paused, or offline for anything else.
  function statusOf(card) {
    return card.status === "online" || card.status === "paused" ? card.status : "offline";
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) {
      e.className = cls;
    }
    if (text !== undefined && text !== null) {
      e.textContent = String(text);
    }
    return e;
  }

  function attr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
  }

  function awardedDay(ts) {
    const d = new Date(ts);
    return typeof ts === "string" && !isNaN(d)
      ? d.toLocaleDateString("en-CA", { year: "numeric", month: "short", day: "numeric" })
      : "";
  }

  function requestedBox() {
    const m = /^\/hero\/([a-z0-9][a-z0-9-]{1,30}[a-z0-9])$/.exec(location.pathname);
    if (m && BOX_RE.test(m[1])) {
      return m[1];
    }
    const q = new URLSearchParams(location.search).get("box") || "";
    if (q.length >= 3 && q.length <= 32 && BOX_RE.test(q)) {
      return q;
    }
    return "";
  }

  function safeBoxAddress(name) {
    const host = location.hostname.replace(/^www\./, "");
    if (!host || host === "localhost" || /^[0-9.]+$/.test(host) || host.includes(":")) {
      return "";
    }
    const port = location.port ? ":" + location.port : "";
    return location.protocol + "//" + name + "." + host + port + "/";
  }

  function addStatTile(dl, label, value, detail) {
    const wrap = el("div", "hero-stat");
    wrap.append(el("dt", "", label), el("dd", "hero-stat-val", value));
    if (detail) {
      wrap.append(el("dd", "hero-stat-sub", detail));
    }
    dl.append(wrap);
  }

  function formatHours(h) {
    if (typeof h !== "number" || !isFinite(h) || h < 0) {
      return "0.0 h";
    }
    if (h > 0 && h < 1) {
      return Math.max(1, Math.round(h * 60)) + " min";
    }
    return h.toFixed(1) + " h";
  }

  function hardwareSummary(hw) {
    if (!hw) {
      return { main: "Community node", sub: "" };
    }
    const main = hw.memory_gb ? num(hw.memory_gb) + " GB memory" : (hw.chip || "Community node");
    const parts = [];
    if (hw.chip && hw.memory_gb) parts.push(hw.chip);
    if (hw.gpu_cores) parts.push(num(hw.gpu_cores) + " GPU cores");
    if (hw.os) parts.push(hw.os);
    return { main: main, sub: parts.join(" · ") };
  }

  function validBadge(b) {
    return !!b && ID_RE.test(b.id) && typeof b.label === "string" && typeof b.how_earned === "string" &&
      BADGE_IMG.test(b.image) && BADGE_IMG.test(b.image_2x);
  }

  function renderAwardedBadge(b, libEntry) {
    const entry = el("article", "badge-entry");
    entry.id = "held-" + b.id;

    const link = el("a", "hero-badge-link");
    link.href = "/badges#" + b.id;
    link.setAttribute("aria-label", b.label + " details");
    const img = el("img", "badge-big");
    img.src = b.image_2x;
    const img4 = libEntry && BADGE_IMG.test(libEntry.image_4x) ? libEntry.image_4x : b.image_2x;
    img.srcset = b.image_2x + " 1x, " + img4 + " 2x";
    img.width = 176;
    img.height = 62;
    img.alt = b.label;
    link.append(img);

    const text = el("div", "badge-text");
    const meta = el("p", "badge-kind");
    const kindLabel = libEntry && KINDS[libEntry.kind] ? KINDS[libEntry.kind] : "Verified badge";
    meta.append(el("span", "src", kindLabel));
    const day = awardedDay(b.awarded_at);
    if (day) {
      meta.append(document.createTextNode(" · Awarded " + day));
    }
    text.append(el("h3", "", b.label), meta, el("p", "badge-how", b.how_earned));
    entry.append(link, text);

    const pic = libEntry && libEntry.picture && CT.validPicture(libEntry.picture) ? libEntry.picture : null;
    if (pic) {
      entry.classList.add("has-art");
      const cell = el("div", "badge-art-cell");
      cell.append(CT.picture(pic, "badge-art"));
      entry.append(cell);
    }
    return entry;
  }

  function wireEmbedGenerator(boxName, displayName, held) {
    const checksEl = $("embed-checks");
    const singleEl = $("embed-single-link");
    const previewEl = $("embed-preview");
    const codeEl = $("embed-bundle");
    const win = $("hero-embed-window");

    if (!held.length) {
      win.hidden = true;
      return;
    }
    win.hidden = false;

    const selected = new Set(held.map((b) => b.id));

    function updateEmbed() {
      const picked = held.filter((b) => selected.has(b.id));
      const site = location.origin;
      const profileURL = site + "/hero/" + encodeURIComponent(boxName);
      const labelName = displayName || boxName;

      // Render live preview safely via DOM nodes.
      if (!picked.length) {
        previewEl.replaceChildren(el("p", "empty", "Select at least one badge above."));
        codeEl.textContent = "";
        return;
      }
      const strip = el("div", "embed-strip");
      for (const b of picked) {
        const img = el("img");
        img.src = b.image;
        img.srcset = b.image_2x + " 2x";
        img.width = 88;
        img.height = 31;
        img.alt = b.label;
        strip.append(img);
      }
      previewEl.replaceChildren(strip);

      if (singleEl.checked) {
        const imgs = picked.map((b) =>
          '<img src="' + attr(site + b.image) + '" width="88" height="31" alt="' + attr(b.label) + '">'
        ).join("");
        const aria = labelName + " on Community Tokens (" + picked.length + (picked.length === 1 ? " badge" : " badges") + ")";
        codeEl.textContent = '<a href="' + attr(profileURL) + '" aria-label="' + attr(aria) + '">' + imgs + "</a>";
      } else {
        codeEl.textContent = picked.map((b) =>
          '<a href="' + attr(profileURL) + '"><img src="' + attr(site + b.image) + '" width="88" height="31" alt="' + attr(b.label) + '"></a>'
        ).join("\n");
      }
    }

    const boxes = held.map((b) => {
      const lbl = el("label", "embed-check");
      const cb = el("input");
      cb.type = "checkbox";
      cb.checked = true;
      cb.value = b.id;
      cb.addEventListener("change", () => {
        if (cb.checked) {
          selected.add(b.id);
        } else {
          selected.delete(b.id);
        }
        updateEmbed();
      });
      lbl.append(cb, el("span", "", b.label));
      return lbl;
    });
    checksEl.replaceChildren(...boxes);
    singleEl.addEventListener("change", updateEmbed);
    updateEmbed();
  }

  async function loadDirectory() {
    $("hero-directory").hidden = false;
    $("hero-profile").hidden = true;
    $("hero-badges-window").hidden = true;
    $("hero-embed-window").hidden = true;

    const r = await call("GET", "/api/boxes");
    if (!r.ok || !Array.isArray(r.data)) {
      say($("hero-error"), r.message || "Could not load community heroes.", true);
      return;
    }
    say($("hero-error"), "", false);
    const items = r.data.filter((c) => c && BOX_RE.test(c.name || "")).map((c) => {
      const li = el("li", "hero-dir-item");
      const a = el("a", "hero-dir-card");
      a.href = "/hero/" + encodeURIComponent(c.name);
      const top = el("div", "hero-dir-top");
      top.append(el("strong", "", c.display_name || c.name));
      const status = statusOf(c);
      top.append(el("span", "hero-pill " + status, status.toUpperCase()));
      const sub = el("p", "hero-dir-sub", "@" + c.name + (c.location ? " · " + c.location : ""));
      const strip = el("div", "hero-dir-badges");
      for (const s of CT.stickersOf(c)) {
        const img = el("img");
        img.src = s.image;
        img.srcset = s.image_2x + " 2x";
        img.width = 88;
        img.height = 31;
        img.alt = s.alt;
        img.title = s.alt + ": " + s.description;
        strip.append(img);
      }
      const few = CT.fewBadges((Array.isArray(c.badges) ? c.badges : []).filter(validBadge), CT.CARD_BADGES);
      for (const b of few.shown) {
        const img = el("img");
        img.src = b.image;
        img.srcset = b.image_2x + " 2x";
        img.width = 88;
        img.height = 31;
        img.alt = b.label;
        strip.append(img);
      }
      if (few.more > 0) { // the whole card links to the profile, which shows them all
        strip.append(el("span", "badge-more", "+" + few.more + " more"));
      }
      a.append(top, sub, strip);
      li.append(a);
      return li;
    });
    if (!items.length) {
      $("hero-dir-list").replaceChildren(el("li", "empty", "Enrolled community heroes will appear here once their boxes join."));
      return;
    }
    $("hero-dir-list").replaceChildren(...items);
  }

  async function loadHero(boxName) {
    const [cardRes, lbRes, badgeRes, vouchRes] = await Promise.all([
      call("GET", "/api/boxes/" + encodeURIComponent(boxName)),
      call("GET", "/api/leaderboard"),
      call("GET", "/api/badges"),
      call("GET", "/api/vouches?subject_type=box&subject_id=" + encodeURIComponent(boxName)),
    ]);

    if (!cardRes.ok || !cardRes.data) {
      say($("hero-error"), "Hero profile not found for " + boxName + ".", true);
      await loadDirectory();
      return;
    }
    say($("hero-error"), "", false);

    const card = cardRes.data;
    const label = card.display_name || card.name;
    document.title = label + " · Hero Profile · Community Tokens";
    setText($("hero-wordmark"), label);
    setText($("hero-title"), "HeroProfile.exe - " + card.name);

    $("hero-directory").hidden = true;
    $("hero-profile").hidden = false;

    setText($("hero-name"), label);
    const statusEl = $("hero-status");
    const status = statusOf(card);
    statusEl.textContent = status.toUpperCase();
    statusEl.className = "hero-status " + status;

    // Look up founding rank, class, and shields from /api/leaderboard.
    const shields = [];
    const metaParts = ["@" + card.name];
    if (lbRes.ok && lbRes.data && Array.isArray(lbRes.data.founding)) {
      const f = lbRes.data.founding.find((row) => row && row.box === card.name);
      if (f) {
        metaParts.push("Founding Hero #" + f.rank);
        if (f.class) {
          metaParts.push(f.class);
        }
        for (const b of Array.isArray(f.badges) ? f.badges : []) {
          if (b && b.shield && CT.validPicture(b.shield)) {
            shields.push(CT.picture(b.shield, "lb-shield"));
          }
        }
      }
    }
    if (card.location) {
      metaParts.push(card.location);
    }
    const back = status === "paused" ? CT.backText(card.next_change) : "";
    if (back) {
      metaParts.push(back);
    }
    $("hero-shields").replaceChildren(...shields);
    setText($("hero-meta"), metaParts.join(" · "));

    const descEl = $("hero-desc");
    if (card.description) {
      descEl.textContent = card.description;
      descEl.hidden = false;
    } else {
      descEl.hidden = true;
    }

    // Peer vouches line.
    const vouchers = vouchRes.ok && vouchRes.data && Array.isArray(vouchRes.data.vouchers)
      ? vouchRes.data.vouchers.filter((v) => typeof v === "string" && v)
      : [];
    if (vouchers.length > 0) {
      setText($("hero-vouch-line"), "Peer vouched by: " + vouchers.join(", "));
    } else if (card.vouches > 0) {
      setText($("hero-vouch-line"), "Peer vouched by " + card.vouches + (card.vouches === 1 ? " box" : " boxes"));
    } else {
      setText($("hero-vouch-line"), "Community compute node enrolled on CommunityTokens.org.");
    }

    // Live modality stickers (what this box can handle right now).
    const stickersEl = $("hero-stickers");
    if (stickersEl) {
      const stickers = CT.stickersOf(card);
      const stickerItems = stickers.map((s) => {
        const li = el("li", "");
        const a = el("a", "");
        a.href = "/badges?box=" + encodeURIComponent(card.name) + "#" + s.id;
        a.title = s.alt + ": " + s.description;
        const img = el("img", "");
        img.src = s.image;
        img.srcset = s.image_2x + " 2x";
        img.width = 88;
        img.height = 31;
        img.alt = s.alt;
        a.append(img);
        li.append(a);
        return li;
      });
      stickersEl.replaceChildren(...stickerItems);
      stickersEl.hidden = stickerItems.length === 0;
    }

    // Action links.
    const dashLink = $("hero-dash-link");
    dashLink.href = "/dashboard#" + encodeURIComponent(card.name);
    const chatLink = $("hero-chat-link");
    const boxAddr = safeBoxAddress(card.name);
    if (card.status === "online" && boxAddr) {
      chatLink.href = boxAddr;
      chatLink.hidden = false;
    } else {
      chatLink.hidden = true;
    }

    const copyBtn = $("hero-copy-link");
    copyBtn.onclick = () => {
      const shareURL = location.origin + "/hero/" + encodeURIComponent(card.name);
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(shareURL).then(() => {
          copyBtn.textContent = "Copied!";
          setTimeout(() => { copyBtn.textContent = "Copy hero link"; }, 1800);
        }).catch(() => {});
      }
    };

    const inviteBtn = $("hero-copy-invite");
    if (inviteBtn) {
      inviteBtn.onclick = () => {
        CT.copyText(inviteBtn, location.origin + "/?ref=" + encodeURIComponent(card.name) + "#share-your-computer");
      };
    }

    // Self-service owner profile editing (PATCH /api/boxes/{name}).
    const editToggle = $("hero-edit-toggle");
    const editPanel = $("hero-edit-panel");
    const editKey = $("edit-owner-key");
    const editDisp = $("edit-display-name");
    const editLoc = $("edit-location");
    const editDesc = $("edit-description");
    const editSave = $("edit-save");
    const editCancel = $("edit-cancel");
    const editStatus = $("edit-status");
    if (editToggle && editPanel) {
      editDisp.value = card.display_name || "";
      editLoc.value = card.location || "";
      editDesc.value = card.description || "";
      editToggle.onclick = () => {
        editPanel.hidden = !editPanel.hidden;
        say(editStatus, "", false);
        if (!editPanel.hidden) {
          editDisp.value = card.display_name || "";
          editLoc.value = card.location || "";
          editDesc.value = card.description || "";
          editKey.focus();
        }
      };
      editCancel.onclick = () => {
        editKey.value = "";
        editPanel.hidden = true;
        say(editStatus, "", false);
      };
      editSave.onclick = async () => {
        const key = editKey.value.trim();
        if (!key) {
          say(editStatus, "Paste this box's owner key first.", true);
          editKey.focus();
          return;
        }
        editSave.disabled = true;
        say(editStatus, "Saving...", false);
        try {
          const res = await fetch("/api/boxes/" + encodeURIComponent(card.name), {
            method: "PATCH",
            headers: {
              "Content-Type": "application/json",
              Authorization: "Bearer " + key,
            },
            body: JSON.stringify({
              display_name: editDisp.value.trim(),
              location: editLoc.value.trim(),
              description: editDesc.value.trim(),
            }),
          });
          const data = await res.json().catch(() => null);
          if (!res.ok) {
            const msg = data && data.error && data.error.message ? data.error.message : "Could not update profile.";
            say(editStatus, msg, true);
            return;
          }
          editKey.value = "";
          editPanel.hidden = true;
          say(editStatus, "", false);
          await loadHero(card.name);
        } catch (e) {
          say(editStatus, "Could not reach the gateway.", true);
        } finally {
          editSave.disabled = false;
        }
      };
    }

    // Verified contribution stats.
    const statsEl = $("hero-stats");
    statsEl.replaceChildren();
    const u = card.usage || {};
    const totalTokens = (u.prompt_tokens || 0) + (u.completion_tokens || 0);
    const eqTokens = u.equivalent_tokens || 0;
    addStatTile(statsEl, "Calls served", num(u.requests_served || u.requests || 0), "");
    addStatTile(statsEl, "Tokens served", num(totalTokens), eqTokens > 0 ? "+ " + num(eqTokens) + " eq. media tokens" : "");
    addStatTile(statsEl, "Hours online", formatHours(card.hours_online), card.vouched_only ? "Vouched keys only" : "Open community box");
    const hw = hardwareSummary(card.hardware);
    addStatTile(statsEl, "Hardware", hw.main, hw.sub);
    const models = Array.isArray(card.models) ? card.models.map((m) => m.name).filter(Boolean) : [];
    const caps = Array.isArray(card.capabilities) ? card.capabilities.slice() : [];
    if (card.allow_tools) caps.push("tools");
    addStatTile(statsEl, "Shared models", models.length ? models.join(", ") : "Configured on agent", caps.length ? "Capabilities: " + caps.join(", ") : "");
    addStatTile(statsEl, "Peer vouches", num(vouchers.length || card.vouches || 0), vouchers.length ? vouchers.join(", ") : "Community trust");

    // Awarded badges showcase.
    const libById = new Map();
    if (badgeRes.ok && Array.isArray(badgeRes.data)) {
      for (const item of badgeRes.data) {
        if (item && ID_RE.test(item.id)) {
          libById.set(item.id, item);
        }
      }
    }
    const held = (Array.isArray(card.badges) ? card.badges : []).filter(validBadge);
    $("hero-badges-window").hidden = false;
    setText(
      $("hero-badges-intro"),
      held.length
        ? label + " holds " + held.length + (held.length === 1 ? " verified Community Tokens badge." : " verified Community Tokens badges.")
        : label + " is enrolled and ready for its first Community Tokens badge."
    );
    if (held.length) {
      $("hero-badges-list").replaceChildren(...held.map((b) => renderAwardedBadge(b, libById.get(b.id))));
    } else {
      $("hero-badges-list").replaceChildren(el("p", "empty", "Badges appear automatically once the gateway records qualifying compute or Foundation awards."));
    }

    wireEmbedGenerator(card.name, card.display_name, held);
    CT.ownBox(card.name);
    // A link to the badges finds their window hidden until now. The fonts set the heights above it.
    if (location.hash === "#hero-badges-window") {
      document.fonts.ready.then(() => $("hero-badges-window").scrollIntoView({ block: "start" }));
    }
  }

  const boxName = requestedBox();
  if (boxName) {
    loadHero(boxName);
  } else {
    loadDirectory();
  }
  CT.siteInfo();
});

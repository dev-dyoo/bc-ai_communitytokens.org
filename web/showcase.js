"use strict";

(function () {
  var listEl = document.getElementById("showcase-list");
  var statsEl = document.getElementById("showcase-stats");
  var statusEl = document.getElementById("showcase-status");
  var refreshBtn = document.getElementById("showcase-refresh");
  var lastKey = "";

  function el(tag, cls, text) {
    var node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function formatNum(n) {
    if (window.CT && typeof window.CT.num === "function") {
      return window.CT.num(n);
    }
    return Number(n).toLocaleString("en-CA");
  }

  function plural(n, one, many) {
    return formatNum(n) + " " + (n === 1 ? one : many);
  }

  function safePath(path) {
    return typeof path === "string" && path.startsWith("/api/showcase/") ? path : "";
  }

  function formatTime(iso) {
    if (!iso) return "";
    var d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    return d.toLocaleString("en-CA", {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    });
  }

  // Clean stray unclosed parentheticals or trailing punctuation left by truncated role labels.
  function normalizeRole(role) {
    var r = String(role || "").trim();
    if (!r) return "";
    var openIdx = r.lastIndexOf("(");
    if (openIdx !== -1 && r.indexOf(")", openIdx) === -1) {
      r = r.slice(0, openIdx).trim();
    }
    return r.replace(/[\s(,:;\-]+$/, "").trim();
  }

  function extractNodes(item) {
    var out = [];
    if (Array.isArray(item.nodes) && item.nodes.length > 0) {
      for (var i = 0; i < item.nodes.length; i++) {
        var n = item.nodes[i];
        if (n && typeof n.box === "string" && n.box.trim()) {
          out.push({
            box: n.box.trim(),
            model: typeof n.model === "string" ? n.model.trim() : "",
            role: normalizeRole(n.role),
          });
        }
      }
      return out;
    }
    if (typeof item.code_box === "string" && item.code_box.trim()) {
      out.push({
        box: item.code_box.trim(),
        model: typeof item.code_model === "string" ? item.code_model.trim() : "",
        role: "code",
      });
    }
    if (typeof item.image_box === "string" && item.image_box.trim()) {
      out.push({
        box: item.image_box.trim(),
        model: typeof item.image_model === "string" ? item.image_model.trim() : "",
        role: "images",
      });
    }
    return out;
  }

  function collectBoxes(item, nodes, target) {
    var set = target || new Set();
    for (var i = 0; i < nodes.length; i++) {
      set.add(nodes[i].box.toLowerCase());
    }
    if (typeof item.code_box === "string" && item.code_box.trim()) {
      set.add(item.code_box.trim().toLowerCase());
    }
    if (typeof item.image_box === "string" && item.image_box.trim()) {
      set.add(item.image_box.trim().toLowerCase());
    }
    return set;
  }

  function distinctRolesOf(nodes) {
    var seen = new Set();
    var out = [];
    for (var i = 0; i < nodes.length; i++) {
      var role = nodes[i].role;
      if (!role) continue;
      var key = role.toLowerCase();
      if (!seen.has(key)) {
        seen.add(key);
        out.push(role);
      }
    }
    return out;
  }

  function makeStatTile(key, value, label) {
    var tile = el("div", "showcase-stat");
    tile.dataset.stat = key;
    tile.append(
      el("strong", "showcase-stat-value", formatNum(value)),
      document.createTextNode(" "),
      el("span", "showcase-stat-label", label)
    );
    return tile;
  }

  function renderStats(items) {
    if (!statsEl) return;
    if (!Array.isArray(items) || items.length === 0) {
      statsEl.hidden = true;
      statsEl.replaceChildren();
      return;
    }
    var totalItems = 0;
    var allBoxes = new Set();
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      if (typeof it.item_count === "number" && it.item_count > 0) {
        totalItems += it.item_count;
      }
      collectBoxes(it, extractNodes(it), allBoxes);
    }
    var tiles = [
      makeStatTile("builds", items.length, items.length === 1 ? "community build" : "community builds"),
    ];
    if (totalItems > 0) {
      tiles.push(makeStatTile("items", totalItems, totalItems === 1 ? "item produced" : "items produced"));
    }
    if (allBoxes.size > 0) {
      tiles.push(makeStatTile("boxes", allBoxes.size, allBoxes.size === 1 ? "volunteer box credited" : "volunteer boxes credited"));
    }
    statsEl.replaceChildren.apply(statsEl, tiles);
    statsEl.hidden = false;
  }

  function renderImpactChip(label, value) {
    var span = el("span", "showcase-impact-chip");
    if (label) {
      span.append(el("strong", "", label + ": "), document.createTextNode(value));
    } else {
      span.textContent = value;
    }
    return span;
  }

  function renderNodeChip(n) {
    var span = el("span", "showcase-chip");
    if (n.role) {
      var roleLabel = n.role.charAt(0).toUpperCase() + n.role.slice(1);
      span.append(el("strong", "", roleLabel + ": "));
    }
    var link = document.createElement("a");
    link.href = "/hero/" + encodeURIComponent(n.box);
    link.textContent = n.box;
    span.append(link);
    if (n.model) {
      span.append(document.createTextNode(" (" + n.model + ")"));
    }
    return span;
  }

  function renderProvenanceDrawer(nodes, boxCount) {
    if (nodes.length === 0 || boxCount === 0) return null;
    var details = el("details", "showcase-provenance-drawer");
    details.append(el("summary", "", "Built by " + plural(boxCount, "community box", "community boxes")));
    var wrap = el("div", "showcase-provenance");
    for (var i = 0; i < nodes.length; i++) {
      wrap.append(renderNodeChip(nodes[i]));
    }
    details.append(wrap);
    return details;
  }

  function renderActions(item, previewLabel) {
    var actions = el("div", "showcase-actions");
    var previewPath = safePath(item.preview_url);
    var downloadPath = safePath(item.download_url);
    if (previewPath) {
      var openLink = el("a", "button", previewLabel);
      openLink.href = previewPath;
      openLink.target = "_blank";
      openLink.rel = "noopener noreferrer";
      actions.append(openLink);
    }
    if (downloadPath) {
      var dlLink = el("a", "button go", "Download HTML");
      dlLink.href = downloadPath;
      actions.append(dlLink);
    }
    return actions;
  }

  function renderFrame(item) {
    var previewPath = safePath(item.preview_url);
    if (!previewPath) return null;
    var frame = document.createElement("iframe");
    frame.className = "showcase-frame";
    frame.setAttribute("sandbox", "");
    frame.loading = "lazy";
    frame.title = (item.title || item.id) + " sandboxed preview";
    frame.src = previewPath + "?t=" + encodeURIComponent(item.updated_at || "");
    return frame;
  }

  function renderFeaturedCard(item) {
    var card = el("article", "showcase-card is-featured");
    var nodes = extractNodes(item);
    var boxCount = collectBoxes(item, nodes).size;
    var roles = distinctRolesOf(nodes);

    var head = el("div", "showcase-card-head");
    var titleWrap = el("div", "showcase-card-title");
    titleWrap.append(el("span", "showcase-featured-badge", "Featured build"));
    titleWrap.append(el("h3", "", item.title || item.id));
    if (item.summary) {
      titleWrap.append(el("p", "showcase-summary", item.summary));
    }
    head.append(titleWrap);

    var actions = renderActions(item, "Open full preview");
    if (actions.childNodes.length > 0) {
      head.append(actions);
    }
    card.append(head);

    var impact = el("div", "showcase-impact");
    if (boxCount > 0) {
      impact.append(renderImpactChip("", plural(boxCount, "volunteer box", "volunteer boxes")));
    }
    if (typeof item.item_count === "number" && item.item_count > 0) {
      impact.append(renderImpactChip("", plural(item.item_count, "item", "items")));
    }
    if (roles.length > 0) {
      var roleSummary = roles.slice(0, 4).join(", ");
      if (roles.length > 4) {
        roleSummary += " +" + (roles.length - 4) + " more";
      }
      impact.append(renderImpactChip("Roles", roleSummary));
    }
    var ts = formatTime(item.updated_at);
    if (ts) {
      impact.append(renderImpactChip("Updated", ts));
    }
    if (impact.childNodes.length > 0) {
      card.append(impact);
    }

    var frame = renderFrame(item);
    if (frame) {
      card.append(frame);
    }

    var drawer = renderProvenanceDrawer(nodes, boxCount);
    if (drawer) {
      card.append(drawer);
    }

    return card;
  }

  function renderGalleryCard(item) {
    var card = el("article", "showcase-card");
    var nodes = extractNodes(item);
    var boxCount = collectBoxes(item, nodes).size;

    var titleWrap = el("div", "showcase-card-title");
    titleWrap.append(el("h3", "", item.title || item.id));
    if (item.summary) {
      titleWrap.append(el("p", "showcase-summary", item.summary));
    }
    card.append(titleWrap);

    var parts = [];
    if (boxCount > 0) {
      parts.push(plural(boxCount, "box", "boxes"));
    }
    if (typeof item.item_count === "number" && item.item_count > 0) {
      parts.push(plural(item.item_count, "item", "items"));
    }
    var ts = formatTime(item.updated_at);
    if (ts) {
      parts.push("Updated " + ts);
    }
    if (parts.length > 0) {
      card.append(el("p", "showcase-meta-strip", parts.join(" \u00b7 ")));
    }

    var frame = renderFrame(item);
    if (frame) {
      card.append(frame);
    }

    var drawer = renderProvenanceDrawer(nodes, boxCount);
    if (drawer) {
      card.append(drawer);
    }

    var actions = renderActions(item, "Open preview");
    if (actions.childNodes.length > 0) {
      card.append(actions);
    }

    return card;
  }

  function loadShowcase(force) {
    if (!listEl || !statusEl) return;
    fetch("/api/showcase", { headers: { Accept: "application/json" } })
      .then(function (r) {
        if (!r.ok) throw new Error("HTTP " + r.status);
        return r.json();
      })
      .then(function (items) {
        if (!Array.isArray(items) || items.length === 0) {
          lastKey = "";
          renderStats([]);
          statusEl.textContent = "Ready for community builds. Publish a self-contained HTML build via POST /api/showcase.";
          listEl.replaceChildren();
          return;
        }
        var key = items
          .map(function (it) {
            return it.id + "@" + it.updated_at + ":" + it.item_count + ":" + (Array.isArray(it.nodes) ? it.nodes.length : 0);
          })
          .join("|");
        statusEl.textContent = items.length === 1
          ? "Showing 1 live community build"
          : "Showing " + formatNum(items.length) + " live community builds";
        renderStats(items);
        if (!force && key === lastKey) return;
        lastKey = key;

        var children = [renderFeaturedCard(items[0])];
        if (items.length > 1) {
          var grid = el("div", "showcase-grid");
          for (var i = 1; i < items.length; i++) {
            grid.append(renderGalleryCard(items[i]));
          }
          children.push(grid);
        }
        listEl.replaceChildren.apply(listEl, children);
      })
      .catch(function () {
        renderStats([]);
        statusEl.textContent = "Could not load the community showcase right now.";
      });
  }

  if (window.CT && typeof window.CT.siteInfo === "function") {
    window.CT.siteInfo();
    window.CT.playLive();
  }
  if (refreshBtn) {
    refreshBtn.addEventListener("click", function () { loadShowcase(true); });
  }
  loadShowcase(true);
  setInterval(function () { loadShowcase(false); }, 15000);
})();

# Zoomable map of gateways: design and plan

**Goal:** The dashboard's Global Compute Network becomes a map to drag and zoom. It opens over the gateway that serves the page (Vancouver), zooms out to every gateway in the constellation, and zooms in on any gateway to show its boxes. Advances #386 and #58. Approved by Sev on 23 December 2026.

**Architecture:** Today's drawing becomes one gateway's cluster, laid out by the same `layoutNetwork`. A world layer holds the gateways at their declared places. One transform `{k, x, y}`, the model d3-zoom and web maps use, moves both. Each gateway keeps its own SQLite file; the page reads a peer's boxes from that peer.

## Decisions

- **Opening view:** the serving gateway's cluster at full size, drawn as today. With no peers the drawing and its tests stay as they are, and the controls still work.
- **Zooming out:** below a threshold a cluster becomes its gateway's picture, name, declared place and "3 of 4 boxes online". Peers are joined to the hub by a still, dashed line: it stands for the heartbeat, and calls do not travel on it.
- **Zooming in on a peer:** the page reads `GET <peer>/api/boxes` every 2 seconds while that peer is in view at cluster size and the tab is visible, and stops when it leaves. A failed read shows the peer's totals from its heartbeat and says its boxes could not be read. An offline peer is drawn grey with no boxes.
- **Controls:** drag to pan; pinch, or Ctrl or Command with the wheel, to zoom; a plain wheel scrolls the page unless the window is maximized; double-click zooms in; arrow keys, plus, minus and 0 when the map has focus. Buttons for zoom in, zoom out and home, and a list of gateways to go to, stand under the drawing (the review of 24 December moved them there: over it, they cost the opening view labels and places). At 1700 pixels and wider they share the row of the keys, so the window takes no more height; on a narrower screen they add one row. One finger on a phone scrolls the page and two move the map.
- **Motion:** moves are animated only under `prefers-reduced-motion: no-preference`.
- **Places:** a gateway declares latitude and longitude. The beacon takes `--lat` and `--lon`; the signed heartbeat carries them as optional numbers, so an older beacon and an older hub go on working. The hub's own place is a setting, `admin gateway-place "PLACE" LAT LON`. Out-of-range values are refused. A gateway that declares none is drawn in a row beside the map and its place is never guessed from its text.
- **World:** Web Mercator, with a coarse pixel land mask drawn for this page and kept in the repository. No map service and no download.
- **Reading a peer:** `GET /api/boxes` answers any origin (`Access-Control-Allow-Origin: *`, no credentials): the list is already public. The dashboard's `connect-src` gains the origins of enabled, opted-in peers, at most 20, each validated by `validConstellationURL`; other pages keep their policy.
- **A peer is untrusted:** its names, places and models go through `textContent` with the isolation the page uses today. The page caps the boxes it draws and the size of what it reads, sends no key or cookie to a peer, and gives a peer's boxes no Try it control.
- **What stays:** the stats, console, cards and activity describe the serving gateway. A selected peer has a link to its own dashboard. A peer's own dashboard says "This gateway" where it now says "THIS HUB". The browser stores nothing.

## Tasks

- [x] **1. API.** `internal/gateway/constellation.go`, `beacon.go`, `api.go`, `admin.go`, `internal/store`, `cmd/ct-gateway/beacon.go`, MCP golden files, `deploy/admin.sh` usage. Tests first: places in and out of range, absent, old payloads both ways; the open read; the policy with 0, 1 and 21 peers, a disabled peer, an opted-out peer.
- [x] **2. Map.** `web/dashboard.js` (move the map into its own script if the page's script list allows it), `dashboard.html`, `style.css`. Tests first: existing geometry cases unchanged with no peers; with 2 and 3 gateways, no overlap of peer pictures, labels and controls; drag, wheel, pinch, keys, buttons and list; home returns to the opening view; a peer's boxes appear on zoom and its reads stop on leaving; a peer that fails, is offline, answers junk or sends hostile names; reduced motion; 1920x1080 on one screen; 390x844.
- [x] **3. Docs.** ADR 0060 (amends ADR 0052: the page reads a peer's public list, and heartbeats may carry a place), and `docs/architecture/3-components-gateway.md`, whose text that the gateway host serves only `/v1/` is wrong today.
- [x] **4. Join with the choice of gateway.** `feat/gateway-choice` is merged in. Tests: the gateway's own place on the enrollment form and in `ct-agent gateways`; the page's policy and the list hold a peer's approved address through a refused heartbeat and a steward's move; the commands of the runbook "Adding a region" set the places of Vancouver, Frankfurt and Singapore.

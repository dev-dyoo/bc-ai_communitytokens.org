# 0065. Any web app may call the shared API with a key

## Status

Proposed. Sev chose any site over a list on 24 December 2026.

## Context

A browser lets a page on one site read another site's answer only when that
answer allows it. The pool's `/v1` allowed the gateway's own site alone, so a
web app elsewhere could not use the network, while any program outside a browser
could (#430). Fire Moss, a peer-to-peer board, is the first web app that may
build on it.

A box's own address (`<box>.<domain>/v1`) has the same rule for the messenger
and the landing page.

## Decision

- **The pool answers any origin.** `/v1` on `gateway.<domain>` and on the apex
  sends `Access-Control-Allow-Origin: *`, on preflights, answers and refusals.
- **The key is the only credential.** The answer never sends
  `Access-Control-Allow-Credentials`. A call is known by the key in its
  `Authorization` header, which a page has to be given. The gateway sets no
  cookie, so another site has nothing of a visitor's to use.
- **Credit is readable.** `X-CT-Box`, `X-CT-Model` and `X-CT-Node-Kind` stay
  exposed, so an app can name the computer that did the work. `Retry-After` joins
  them, so an app knows how long to wait.
- **The rest stays as it was.** Making a key, enrolling, publishing and the
  other `/api/*` writes grant no other site. A box's own address allows the
  gateway's site alone: an app calls the pool, which picks the box.
- `docs/web-apps.md` shows an app how to call the pool, what to tell people and
  how to credit a box.

## Consequences

- A project can use the network without asking the steward first. The limits of
  the key hold as for any other caller.
- A person who pastes a key into a web app trusts that app with it. The gateway
  cannot tell such an app from any other caller, and the remedy for a misused key
  is `disable-key`.
- An app that ships its own key in its page gives it to every visitor. The guide
  says so.
- More apps share the same volunteer computers. The limits per key bound each
  caller, and a box's slots and queue bound what one computer takes (ADR 0039). A
  limit shared across keys waits for #241.

## Options turned down

- **A list of allowed sites.** The steward would have to approve each project
  and redeploy or keep a setting, and the list protects little: a program outside
  a browser ignores it.
- **Echoing the caller's origin.** It does the same as `*` here and needs
  `Vary: Origin` to be safe with caches.
- **Opening `POST /api/keys` as well.** Any page could then make keys from its
  visitors' addresses without their knowledge.

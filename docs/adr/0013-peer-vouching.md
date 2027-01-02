# 0013. Add zero-PII community peer vouching and vouched-only boxes

## Status

Proposed. Amended by ADR 0108: for an incident, the operator can have every box and browser tab take vouched keys and box owners only.

## Context

Issue #90, "trust: design community-level peer KYC (peer vouching without storing IDs)", asks for community trust that stores no identity. Community compute needs mutual trust without a surveillance identity database. Consumers want to know that a shared box belongs to an established community member. Producers who share specialized rigs want an optional control that serves only callers the community knows. Collecting government IDs, legal names or email addresses would break the project's privacy principles and create a liability the project does not need.

## Decision

- **Zero-PII vouches table (`vouches`):**
  - SQLite stores only `(subject_type, subject_id, voucher, vouched_at, revoked_at)`. `subject_type` is `box` or `key`; `subject_id` is an enrolled box name or an opaque key id (`key_...`); `voucher` is an enrolled box name or `steward`. One row holds each subject and voucher pair, with the time of its latest vouch, and a revoke time only while that vouch stays revoked: a new vouch clears the revoke time.
  - Legal names, emails, addresses and identity documents stay out of storage and out of every API response.
- **Who can vouch:**
  - The holder of an enabled box's owner key, sent as `Authorization: Bearer <owner key>`, may vouch for another enabled box (`POST /api/vouches`) or for a consumer key named by its key id or its unique 6-character ledger label, and may revoke their own vouch (`POST /api/vouches/revoke`). The answer names the subject as the caller sent it: a caller who sent a label gets the label back, and the key id stays with the operator and the key holder.
  - Self-vouching is refused in two cases: an owner key vouching for its own box, and an owner key vouching for itself. `ct-gateway admin vouch` refuses the same two when BY names a box.
  - Gateway operators record or revoke vouches with `ct-gateway admin vouch` and `ct-gateway admin revoke-vouch`, as `steward` unless BY names a box.
  - A vouch counts while its voucher is `steward`, or a box that exists, is enabled, and has no owner key or an enabled one. Disabling the voucher box (`admin disable-box`) or its owner key (`admin disable-key`) stops its vouches counting, and enabling the key again restores them. Releasing a box name (`admin release-name`) revokes the vouches given to that box and by it.
- **Producer `--vouched-only` access control:**
  - ct-agent 0.1.9 is the first agent with `--vouched-only`. `run --vouched-only` applies to that run; `enroll --vouched-only` and `configure --vouched-only` save the setting in `config.json`. The agent sends it on `Card.VouchedOnly`. Agents before 0.1.9 send no setting, and their boxes stay open.
  - `enroll` keeps each producer control saved in `config.json` (`vouched_only`, `allow_tools`, `allow_endpoints`) unless the command passes that control's flag, so enrolling again without `--vouched-only` leaves a vouched-only box vouched-only. `--vouched-only=false` turns it off. From ct-agent 0.1.25 a `run` that is open while the box enrolls again takes the saved controls with the new token, on or off, and sends them in its next hello; a control passed to that `run` as a flag keeps the flag's value until the run ends. A `config.json` that exists but cannot be read stops `enroll` before it redeems the code.
  - The gateway enforces the setting in `Proxy.ServeHTTP` before it queues or relays a call. A call passes with the box's own owner key, with the owner key of any other enabled box, or with a consumer key that holds at least one vouch that counts. Other callers get HTTP 403 with a message that names their own key label and says how to get vouched: `This box takes vouched keys and box owners only. Share your key's label, abc123, with someone who runs a box and ask them to vouch for it.` The agent makes no check of its own, so a gateway older than this release ignores the setting and serves the box open, for example after `deploy.sh --rollback`.
  - Boxes stay open by default (`vouched_only: false`).
- **Public visibility:**
  - `/api/boxes` and `/api/boxes/{name}` show `vouches` (the box's active vouches, the steward's included) and `vouched_only`; `/_/status` shows `vouched_only`; and `GET /api/vouches` answers anyone with the vouchers of a box or a key, as box names and `steward`.
  - Dashboard box cards show a Community trust line only when a box has vouches or sets `vouched_only`.
  - `GET /api/vouches/mine` answers only a box's owner key, with the vouches that box gave that stand: each subject as a box name or a key's label, never a key id.
- **On the site, with no command line:**
  - After Get a key, the key page shows the key's public label with Copy, a Copy vouch link button for `<origin>/dashboard#vouch=<label>`, and the key's vouch status from `GET /api/vouches` with Check again. The key holder shares the label or the link and keeps the key.
  - The dashboard's vouch window opens from the vouch link, from each card's Vouch button and from the Community trust line. A box owner enters their box's owner key there to vouch, revoke and see Your vouches (`GET /api/vouches/mine`). The key stays in the page's memory and goes only in the `Authorization` header; the label leaves the address, as a `#k=` key does. The steward vouches the same way with their own box's owner key, so the site has no steward login.
  - The messenger, picking a box itself, picks an open box before a vouched-only one.

## Consequences

- Communities gain peer-to-peer trust ("community KYC without ID collection") while SQLite and the logs hold no personal data.
- Producers gain optional caller gating (`--vouched-only`) from their own `ct-agent` configuration.
- Costs:
  - The owner key of any enabled box passes every vouched-only box without a vouch.
  - One active vouch from any box owner opens every vouched-only box to a consumer key, and an owner can vouch for consumer keys they hold themselves.
  - `GET /api/vouches` is public. Anyone who reads a key's label in the ledger can ask which boxes vouched for that key, which links the label to those boxes.
  - Each call to a vouched-only box adds store reads: the caller's owner box and, for a consumer key, its count of vouches that count.
  - `admin disable-key` on an owner key now also stops that box's vouches counting.
  - `admin rotate-owner-key <box>` recovers a lost owner key without disturbing badges, box token or active vouches; a box token in `config.json` alone cannot mint an owner key (self-service rotation waits for hardware-backed Secure Enclave / TPM 2.0 proof, #117).
  - The gate lives in the gateway: a gateway rolled back to a release before this one serves every vouched-only box open.
- Peer vouching lays the ground for cross-gateway trust and peer introductions (#18, #58, #59).

## Options turned down

- **Government ID or email-based KYC.** Storing personal documents or email addresses brings privacy risk and regulatory liability, and conflicts with Community Tokens' minimal-data model.
- **Operator-only allowlists.** A central steward who approves every caller becomes a bottleneck, and the list would leave out peer-to-peer community trust.

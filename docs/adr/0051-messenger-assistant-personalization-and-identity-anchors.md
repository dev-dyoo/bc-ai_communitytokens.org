# 0051. Decouple Messenger assistant display name, speech voice, and opt-in identity anchors

## Status

Accepted

## Context

Public AI Messenger previously coupled the voice stage display label to the Kokoro speech synthesis voice identifier (for example, showing `"Speaking with George..."` whenever `bm_george` was selected). During conversational identity testing on CommunityTokens.org (#43, #383), researchers needed to separate four layers:

1. **Assistant display name**: what the person sees in the chat header, transcript replies, and voice stage (for example, `Harrison`).
2. **Speech synthesis voice**: the underlying Kokoro voice identifier (for example, `George · Kokoro`), without renaming or altering the TTS model.
3. **Conversational identity anchor**: an explicit prompt framing the assistant persona, human collaborator, and honesty guardrails across models and boxes.
4. **Underlying language model**: the inference model serving the turn.

They also asked for built-in starter examples (Harrison v1.0 and a welcoming plain-language companion for people experiencing digital exclusion) and opt-in local persistence so preferences survive reloads on a personal device without changing the zero-storage default for fresh visitors established by ledger ruling 7e and ADR 0041.

## Decision

- `web/chat/messenger.html` and `web/chat/messenger.js` add an **Assistant Personalization** section inside Advanced Options (`#options-panel`) with fields for Assistant display name, Your name, built-in Identity Anchor examples (`Harrison v1.0` and `Welcoming Companion`), an editable Identity Anchor prompt, an opt-in prompt toggle (`Use display name and anchor in system prompt`), and an opt-in device storage toggle (`Remember on this device`, unchecked by default).
- The voice stage (`#voice-stage`) separates the conversational name (`Speaking with Harrison...`) from the speech synthesis engine (`Underlying voice: George · Kokoro`). When custom personalization is blank, existing contact names and voice labels stay unchanged and `buildSystemPrompt` sends the unmodified contact system prompt.
- Extending ADR 0041, `web/chat/messenger.js` adds a second isolated `window.localStorage` helper (`readStoredIdentity`, `saveStoredIdentity`, `clearStoredIdentity`) keyed by `ct.messenger.identity.v1`. It writes to browser storage only when the visitor explicitly checks `Remember on this device` and applies settings. Clicking Reset or unchecking Remember removes `ct.messenger.identity.v1` immediately.
- `TestChatKeepsToCSP` (`web/messenger_test.go`) pins `messenger.js` to the six scoped `window.localStorage` calls (`SESSION_STORAGE_KEY` and `IDENTITY_STORAGE_KEY`) while banning `localStorage` in all other chat files and all non-messenger pages, and banning `sessionStorage`, `indexedDB`, and `document.cookie` everywhere.
- `web/img/wizard.png`, `web/img/wizard.webp`, and `web/chat/img/wizard-128.png` adopt the transparent pixel Wizard Lizard artwork across the site mascots and the `Research Assistant` contact.

## Consequences

- Fresh visitors continue to leave zero extra keys in `localStorage`, preserving ADR 0041 and `mobile_onboarding_test.go` invariants.
- People conducting identity continuity research or seeking a welcoming, accessible voice companion can customize display names, voices, and identity anchors independently of the underlying compute box or language model.
- Built-in templates give first-time users working examples without requiring prompt engineering from scratch.

## Options turned down

- Renaming Kokoro voice IDs to match personas: conflates speech synthesis with conversational identity and breaks compatibility with standard Kokoro voice names.
- Persisting identity preferences by default on page load: would write to `localStorage` before explicit consent and weaken ledger ruling 7e on shared computers.
- Storing identity anchors on the gateway database: keeps prompt text out of server storage and logs (Definition of Done item 5) by holding preferences strictly in the visitor's browser.


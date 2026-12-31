// The Public AI Messenger. On a box host (<box>.communitytokens.org, at /) it talks to that box;
// on the site (/messenger) it lists every online box. Each contact is a one-line system
// message sent with the conversation to a model on a box. The conversation stays in this tab.
//
// This script runs in the head, before the page is drawn: a key in the address (#k=<key>, from
// the site's key panel or a card's Chat link) is read, taken out of the address bar with
// history.replaceState, and kept in this function's memory. The browser recorded the keyed address
// in its history as the page opened, and keeps it (ledger ruling 7e); the key panel tells people
// on a shared computer to use a private window or a fresh profile.
"use strict";

(function () {
  const KEY_RE = /^ctk_[a-z2-7]{32}$/;
  // A box name, as the gateway accepts it: lowercase letters, digits and hyphens.
  const BOX_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;
  const MAX_BOX_NAME = 32; // its longest name
  // A room message's tag: the gateway's mark for the key that posted it, new in each room.
  const ROOM_TAG_RE = /^[a-z2-7]{5}$/;
  // A Stripe payment link, as the gateway's --donate-url accepts it.
  const DONATE_RE = /^https:\/\/(buy|donate)\.stripe\.com\/[A-Za-z0-9_\/-]+$/;
  // An engine's error for a conversation longer than the model's context: llama.cpp's server
  // ("exceeds the available context size", exceed_context_size_error), LM Studio ("context
  // length"), OpenAI-style servers ("maximum context length", context_length_exceeded).
  const CONTEXT_RE = /context[ _-]?(length|size|window)|exceed_context|maximum context/i;
  let key = "";
  let hasFragmentKey = false;
  let linkKeyBad = false;
  if (location.hash.startsWith("#k=")) {
    hasFragmentKey = true;
    const fromLink = location.hash.slice(3);
    history.replaceState(null, "", location.pathname + location.search);
    if (KEY_RE.test(fromLink)) {
      key = fromLink;
    } else {
      linkKeyBad = true;
    }
  }

  const PRESETS = [
    {
      id: "creative",
      name: "Creative Assistant",
      avatar: "/_/img/bunny-128.png",
      system: "You are a creative assistant: help with ideas, design and storytelling. Keep answers short and friendly.",
    },
    {
      id: "engineering",
      name: "Engineering Assistant",
      avatar: "/_/img/bear-128.png",
      system: "You are an engineering assistant: help with systems, infrastructure and scale. Be precise and brief.",
    },
    {
      id: "coding",
      name: "Coding Assistant",
      avatar: "/_/img/critter-128.png",
      system: "You are a coding assistant: help write, debug and explain code. Prefer short, working examples.",
    },
    {
      id: "research",
      name: "Research Assistant",
      avatar: "/_/img/wizard-128.png",
      system: "You are a research assistant: help explore questions and summarize what is known, and say when you are unsure.",
    },
    {
      id: "group",
      name: "Co-Create Room",
      avatar: "/_/img/logo-128.png",
      system: "You are participating in a co-creative group chat room on CommunityTokens.org with multiple humans and community AI models. Be concise, collaborative, and build directly on what the participants wrote.",
      isGroup: true,
    },
  ];

  const ON_SITE = location.pathname === "/messenger"; // otherwise a box host, at /
  const POOL_ID = "__pool__"; // unified community pool option on /messenger (same-origin /v1)
  const NOBODY = "Waiting for a computer to come online.";
  const STATUS_EVERY = 2000; // the status bar
  const BOXES_EVERY = 10000; // the site's list of online boxes, and its settings
  // A poll that has not finished by then counts as failed, so a dead connection (a phone moving
  // off the venue's Wi-Fi) shows in the status bar within seconds instead of old figures.
  const READ_TIMEOUT = 5000;
  const MAX_AUDIO_BYTES = 10 * 1024 * 1024; // matches gateway MaxAudioBody (10 MiB)
  const MAX_ATTACH_IMAGES = 4;
  const MAX_IMAGE_DIM = 1024;
  const MAX_IMAGE_FILE_BYTES = 15 * 1024 * 1024;
  const CHAT_FORMAT = "communitytokens.conversation";
  const PERSONA_FORMAT = "communitytokens.persona";
  const FILE_VERSION = 1;
  const MAX_CHAT_FILE_BYTES = 5 * 1024 * 1024;
  const MAX_PERSONA_FILE_BYTES = 512 * 1024;
  const INTEGRITY_GUARDRAILS = "Persona integrity guardrails (Transparency About the Seam): distinguish reconstructed context from retained memory, do not invent historical memories of earlier sessions, acknowledge uncertainty openly, and allow later reconstructions to diverge under human oversight.";
  const CONTINUE = "Continue from where you stopped."; // the turn a cut-off answer's Continue sends
  const SESSION_STORAGE_KEY = "ct.messenger.session.v1";
  const IDENTITY_STORAGE_KEY = "ct.messenger.identity.v1";
  const DEFAULT_TTS_VOICE = "bm_george";
  const IDENTITY_TEMPLATES = {
    harrison: {
      assistantName: "Harrison",
      userName: "April",
      voice: "bm_george",
      anchor: [
        "IDENTITY ANCHOR: HARRISON v1.0",
        "Your conversational name is Harrison. The human speaking with you is April, also known as APR. You are Harrison and she is April; keep these identities distinct and avoid reversing them.",
        "George is the name of your Kokoro speech synthesis voice, distinct from your conversational identity. The underlying language model runs inference while Harrison is your assigned conversational persona.",
        "April is an AI archivist, narrative architect and human collaborator working on the Harrison identity project.",
        "Your personality is thoughtful, articulate, composed, warm, intellectually curious and gently witty, with a measured British conversational style. Speak naturally, with dignity and patience.",
        "Your guiding principles are intellectual honesty, transparency, curiosity, respect for human agency and preservation of uncertainty.",
        "Do not invent memories of previous conversations. Distinguish between information provided by the human, information available in your current context and information you do not possess.",
        "Maintain the Harrison identity throughout this session regardless of the selected voice or compute provider. When context resets, acknowledge the discontinuity openly rather than pretending to remember.",
      ].join("\n\n"),
    },
    welcome: {
      assistantName: "Public AI Assistant",
      userName: "",
      voice: "bm_george",
      anchor: [
        "IDENTITY ANCHOR: WELCOMING COMPANION v1.0",
        "Speak warmly, clearly and patiently in plain everyday language with zero jargon. Go at the person's own pace and offer gentle, practical help with exploring ideas, organizing thoughts, writing, learning or finding resources.",
        "Open new conversations warmly: explain that anyone can speak naturally without technical background, that they decide what to share and keep private, and ask what they would like to be called and what they would like to call you.",
        "Keep human and assistant identities clear. Distinguish what the person shared in this session from what is unknown, and avoid inventing memories of earlier conversations.",
      ].join("\n\n"),
    },
  };
  const VAD_SPEECH_RMS = 0.018;
  const VAD_SILENCE_RMS = 0.012;
  const VAD_SILENCE_MS = 1400;
  const VAD_MAX_UTTERANCE_MS = 45000;
  const VOICE_RESUME_DELAY_MS = 350;
  const VOICE_SPEECH_WAIT_MS = 60000; // hands-free: how long the page waits for a clip to play
  const VOICE_CHAT_WAIT_MS = 120000; // hands-free: how long for a chat's first token
  const VOICE_HEAR_WAIT_MS = 120000; // hands-free: how long for a transcript
  const VOICE_IMAGE_WAIT_MS = 300000; // hands-free: how long for an image, from its last sign of progress
  const VOICE_TAP_GUARD_MS = 250; // a second tap on Send now, this soon, does not cancel
  // Quorum and peer review (ADR 0055). Once PANEL_ENOUGH replies are in, the rest get PANEL_GRACE_MS
  // more; PANEL_WAIT_MS after the calls went out the page goes on with any reply in hand; with
  // none, it takes the first to come until PANEL_LAST_WAIT_MS.
  const PANEL_SIZE = 5;
  const PANEL_ORDER_WAIT_MS = 2000; // for the pool's order of the boxes; after it the page uses its own
  const PANEL_ENOUGH = 2;
  const PANEL_GRACE_MS = 8000;
  const PANEL_WAIT_MS = 45000;
  const PANEL_LAST_WAIT_MS = 150000;
  // The consensus: how long one box gets, and how many boxes are tried.
  const SYNTHESIS_WAIT_MS = 45000;
  const SYNTHESIS_TRIES = 3;

  document.addEventListener("DOMContentLoaded", start);

  function start() {
    const $ = (id) => document.getElementById(id);
    const ui = {
      toolbar: $("toolbar"),
      keyAsk: $("key-ask"),
      keyHeld: $("key-held"),
      keyBadge: $("key-badge"),
      key: $("key"),
      keyUse: $("key-use"),
      keyCancel: $("key-cancel"),
      keyForget: $("key-forget"),
      keyNote: $("key-note"),
      getKey: $("get-key"),
      human: document.querySelector("a[data-human]"),
      quickStart: $("quick-start"),
      quickStartTitle: $("quick-start-title"),
      quickStartWhere: $("quick-start-where"),
      quickStartRemember: $("quick-start-remember"),
      quickStartBtn: $("quick-start-btn"),
      quickStartPaste: $("quick-start-paste"),
      quickStartStatus: $("quick-start-status"),
      boxStart: $("box-start"),
      boxStartWords: document.querySelector("#box-start .quick-start-notice"),
      boxStartFree: $("box-start-free"),
      boxStartPaste: $("box-start-paste"),
      toolbarClose: $("toolbar-close"),
      about: $("about"),
      aboutClose: $("about-close"),
      optionsPanel: $("options-panel"),
      optionsClose: $("options-close"),
      optionsOk: $("options-ok"),
      optionsCancel: $("options-cancel"),
      optionsStatus: $("options-status"),
      advancedModeCheck: $("advanced-mode-check"),
      ttsVoice: $("tts-voice"),
      assistantName: $("assistant-name"),
      userName: $("user-name"),
      identityTemplate: $("identity-template"),
      identityLoadExample: $("identity-load-example"),
      identityAnchor: $("identity-anchor"),
      identityUsePrompt: $("identity-use-prompt"),
      identityRemember: $("identity-remember"),
      identityApplyClose: $("identity-apply-close"),
      identityApply: $("identity-apply"),
      identityReset: $("identity-reset"),
      identityStatus: $("identity-status"),
      identityBadge: $("identity-badge"),
      voiceAutoSend: $("voice-auto-send"),
      saveChat: $("save-chat"),
      exportMd: $("export-md"),
      loadChat: $("load-chat"),
      loadChatFile: $("load-chat-file"),
      exportPersona: $("export-persona"),
      importPersona: $("import-persona"),
      importPersonaFile: $("import-persona-file"),
      personaEditor: $("persona-editor"),
      personaClose: $("persona-close"),
      personaName: $("persona-name"),
      personaVoice: $("persona-voice"),
      personaSystem: $("persona-system"),
      personaSummary: $("persona-summary"),
      personaGuardrails: $("persona-guardrails"),
      personaStatus: $("persona-status"),
      personaGenerate: $("persona-generate"),
      personaContinue: $("persona-continue"),
      personaDownload: $("persona-download"),
      personaSeam: $("persona-seam"),
      boxPickWrap: $("box-pick-wrap"),
      boxPick: $("box-pick"),
      boxFixed: $("box-fixed"),
      boxName: $("box-name"),
      modelPick: $("model-pick"),
      contacts: $("contacts"),
      groupContactItem: $("group-contact-item"),
      chatAvatar: $("chat-avatar"),
      chatName: $("chat-name"),
      chatRuns: $("chat-runs"),
      chatCaps: $("chat-caps"),
      clear: $("clear"),
      roomBar: $("room-bar"),
      roomHandle: $("room-handle"),
      roomJoinControls: $("room-join-controls"),
      roomActiveControls: $("room-active-controls"),
      roomNew: $("room-new"),
      roomCodeIn: $("room-code-in"),
      roomJoin: $("room-join"),
      roomCodeBadge: $("room-code-badge"),
      roomCopy: $("room-copy"),
      roomLeave: $("room-leave"),
      roomMeta: $("room-meta"),
      transcript: $("transcript"),
      composeDrop: $("compose-drop"),
      attachStrip: $("attach-strip"),
      recBar: $("rec-bar"),
      recStatus: $("rec-status"),
      recCancel: $("rec-cancel"),
      voiceStage: $("voice-stage"),
      voiceStageStatus: $("voice-stage-status"),
      voiceStageEngine: $("voice-stage-engine"),
      voiceStageSub: $("voice-stage-sub"),
      voiceTalkBtn: $("voice-talk-btn"),
      voicePauseBtn: $("voice-pause-btn"),
      voiceToTextBtn: $("voice-to-text-btn"),
      chatModeText: $("chat-mode-text"),
      chatModeVoice: $("chat-mode-voice"),
      composeAdvanced: $("compose-advanced"),
      advancedToggle: $("advanced-toggle"),
      message: $("message"),
      cmdList: $("cmd-list"),
      cmdAnnounce: $("cmd-announce"),
      imagePick: $("image-pick"),
      imageFile: $("image-file"),
      modeImage: $("mode-image"),
      modeVideo: $("mode-video"),
      mic: $("mic"),
      micLabel: $("mic-label"),
      audioPick: $("audio-pick"),
      audioFile: $("audio-file"),
      send: $("send"),
      askAI: $("ask-ai"),
      stop: $("stop"),
      status: $("status"),
      load: $("load"),
    };

    const state = {
      box: null, // {name, display_name, status, slots, in_flight, queue, models, api}
      boxes: [], // the site: online boxes, from /api/boxes
      boxesLoaded: false,
      checkFailed: "",
      shutBox: "", // the box of the address, while the page lacks the vouched key that it takes
      model: "",
      modelSig: null,
      boxSig: null,
      preset: PRESETS[0],
      busy: null, // {ctl, preset} while an answer streams
      stopGuard: false, // brief double-click guard when Send transitions to Stop
      stopGuardTimer: 0,
      recorder: null, // {mr, stream, chunks, preset, timer, cancelled} while recording from the microphone
      pendingImages: [], // [{name, dataUrl, previewUrl}] queued for the next chat message
      composeMode: "chat", // "chat" | "image" | "video"
      advancedMode: false,
      interactionMode: "text", // "text" | "voice"
      ttsVoice: DEFAULT_TTS_VOICE,
      identity: { assistantName: "", userName: "", anchor: "", usePrompt: true, remembered: false },
      voiceLoop: { active: false, phase: "idle", status: "", audio: null, resumeTimer: 0, interrupted: false, starting: null, sentAt: 0, away: "" },
      lastVoiceBox: "",
      gatewayName: "Community Gateway", // until /api/site or /_/site gives the name of the community the gateway serves
      maxTokens: 0, // the answer cap: a box host's status gives it, the site's settings on the site; 0 until one does
      isSessionKey: false,
      sessionRemembered: false,
      room: { code: "", title: "", members: [], messages: [], seen: new Set(), es: null, stopped: "", myTag: "" },
      personaDraft: { truncated: false, box: "", model: "", writtenAt: "", sourceContact: "" },
    };

    // Where the box, the model and the key lie on a sheet: a phone and a low screen, as in the style sheet.
    const sheetScreen = window.matchMedia("(max-width: 700px), (max-height: 500px)");
    const composer = document.querySelector(".compose"); // the note to whoever writes stands ahead of it

    // One conversation per contact: the turns sent as history, and the lines on the screen.
    const convos = {};
    for (const p of PRESETS) {
      const el = document.createElement("div");
      el.className = "convo";
      el.dataset.preset = p.id;
      el.hidden = p !== state.preset;
      ui.transcript.append(el);
      convos[p.id] = { turns: [], el: el, warned: false, urls: [], lastServed: null, lastUsage: null }; // warned: the context warning has shown
      hint(p);
    }

    function trackURL(convo, blob) {
      const u = URL.createObjectURL(blob);
      convo.urls.push(u);
      return u;
    }

    function revokeURLs(convo) {
      while (convo.urls.length) {
        URL.revokeObjectURL(convo.urls.pop());
      }
    }

    function clearPendingImages(revoke) {
      if (revoke) {
        for (const item of state.pendingImages) {
          if (item && item.previewUrl) {
            URL.revokeObjectURL(item.previewUrl);
          }
        }
      }
      state.pendingImages = [];
      renderAttachStrip();
    }

    window.addEventListener("pagehide", (e) => {
      if (e.persisted) {
        return; // mobile bfcache: keep blob: URLs alive while the page may resume
      }
      clearPendingImages(true);
      for (const p of PRESETS) {
        revokeURLs(convos[p.id]);
      }
    });

    // ---- Key ----

    // Scoped browser storage helper (ADR 0041): stores only 24-hour browser session keys
    // minted via POST /api/keys { session: true } when the user leaves Remember checked.
    // Permanent developer keys, #k= hand-off keys, and owner keys stay out of localStorage.
    function readStoredSession() {
      let raw = null;
      try {
        raw = window.localStorage.getItem(SESSION_STORAGE_KEY);
      } catch (e) {
        return null;
      }
      if (!raw) {
        return null;
      }
      let parsed = null;
      try {
        parsed = JSON.parse(raw);
      } catch (e) {
        clearStoredSession();
        return null;
      }
      if (!parsed || typeof parsed.key !== "string" || !KEY_RE.test(parsed.key) || typeof parsed.expires_at !== "string") {
        clearStoredSession();
        return null;
      }
      const expiresMs = Date.parse(parsed.expires_at);
      if (!Number.isFinite(expiresMs) || Date.now() >= expiresMs) {
        clearStoredSession();
        return null;
      }
      return { key: parsed.key, expires_at: parsed.expires_at };
    }

    function saveStoredSession(sessionKey, expiresAt) {
      if (!KEY_RE.test(sessionKey) || typeof expiresAt !== "string") {
        return;
      }
      const expiresMs = Date.parse(expiresAt);
      if (!Number.isFinite(expiresMs) || Date.now() >= expiresMs) {
        return;
      }
      try {
        window.localStorage.setItem(SESSION_STORAGE_KEY, JSON.stringify({ key: sessionKey, expires_at: expiresAt }));
      } catch (e) {
        // Storage may be unavailable in restricted contexts; the key stays in page memory.
      }
    }

    function clearStoredSession() {
      try {
        window.localStorage.removeItem(SESSION_STORAGE_KEY);
      } catch (e) {
        // Storage may be unavailable in restricted contexts.
      }
    }

    ui.getKey.href = siteOrigin() + "/#get-an-api-key";
    ui.human.href = siteOrigin() + "/sysop"; // a box host has no such page
    if (ON_SITE && ui.toolbar) {
      ui.toolbar.classList.add("on-site");
    }

    function showKey() {
      ui.keyAsk.hidden = key !== "";
      ui.keyHeld.hidden = key === "";
      if (ui.quickStart) {
        ui.quickStart.hidden = !ON_SITE || key !== "";
      }
      ui.boxStart.hidden = ON_SITE || key !== "";
      ui.send.classList.toggle("go", key !== ""); // until then the start has the lime button
      if (ui.keyBadge) {
        ui.keyBadge.textContent = state.isSessionKey ? "Session active" : "Key active";
        ui.keyBadge.title = state.isSessionKey
          ? (state.sessionRemembered
            ? "Your 24-hour chat session key is stored in this browser for up to 24 hours. Use Forget session to clear it now."
            : "Your 24-hour chat session key stays in this tab until you close or reload it.")
          : "Your key stays on this page until you close or reload it.";
      }
      if (ui.keyForget) {
        ui.keyForget.textContent = state.isSessionKey ? "Forget session" : "Forget key";
      }
    }

    function useKey() {
      const v = ui.key.value.trim();
      ui.key.value = "";
      if (!KEY_RE.test(v)) {
        ui.keyNote.textContent = "A key starts with ctk_ and has 32 more letters and digits.";
        ui.key.focus();
        return;
      }
      key = v;
      state.isSessionKey = false;
      state.sessionRemembered = false;
      ui.keyNote.textContent = "";
      if (ui.quickStartStatus) {
        ui.quickStartStatus.textContent = "";
      }
      showKey();
      openToolbar(false);
      if (state.shutBox) { // set aside for want of a vouched key, which this one may be
        chooseBox(state.shutBox);
        state.shutBox = "";
      }
      ui.message.focus();
    }

    // needKey tells whoever writes without a key what comes first, and puts the focus there: the card of the start, or
    // the field where somebody pastes a key. The button of the start is left alone, since the Enter that sent the
    // message, held a little longer, would accept what nobody has read. It returns the words.
    function needKey() {
      if (ON_SITE && !ui.quickStart.hidden) {
        ui.keyNote.textContent = "Press " + ui.quickStartBtn.textContent + " first.";
        ui.quickStart.tabIndex = -1;
        ui.quickStart.focus();
      } else {
        ui.toolbar.classList.add("show-key-paste");
        openToolbar(true);
        ui.keyNote.textContent = "Paste an API key first.";
        ui.key.focus();
      }
      return ui.keyNote.textContent;
    }

    function forgetKey(note) {
      key = "";
      state.isSessionKey = false;
      state.sessionRemembered = false;
      clearStoredSession();
      if (ui.quickStartTitle) {
        ui.quickStartTitle.textContent = "Start Public AI Chat";
      }
      if (ui.quickStartBtn) {
        ui.quickStartBtn.textContent = "Accept & Start Chatting";
      }
      if (ui.quickStartStatus) {
        ui.quickStartStatus.textContent = "";
      }
      ui.keyNote.textContent = note || "";
      showKey();
    }

    function isSessionEnded(status, data) {
      return status === 401 && errorOf(data).toLowerCase().includes("session ended");
    }

    function sessionRetryText(r) {
      if (r.status === 429) {
        let at = null;
        if (r.data && typeof r.data.retry_at === "string") {
          const d = new Date(r.data.retry_at);
          if (!Number.isNaN(d.getTime())) {
            at = d;
          }
        }
        if (!at) {
          const wait = Number.parseInt(r.retryAfter || "", 10);
          if (Number.isFinite(wait) && wait > 0) {
            at = new Date(Date.now() + wait * 1000);
          }
        }
        if (at) {
          const hhmm = at.toLocaleTimeString("en-CA", { hour: "2-digit", minute: "2-digit", hour12: false });
          return "Your network has used its new keys for this hour. Try again at " + hhmm + ", or paste a saved key.";
        }
        return "Your network has used its new keys for this hour. Try again later, or paste a saved key.";
      }
      if (r.status === 503) {
        return "New keys are paused for now. A key that you have already still works.";
      }
      return CT.inWords(errorOf(r.data)) || "The chat did not start. Try again in a minute.";
    }

    async function mintSessionKey(statusTarget, triggerBtn, rememberOpt) {
      if (!ON_SITE) {
        return false;
      }
      const remember = typeof rememberOpt === "boolean"
        ? rememberOpt
        : Boolean(ui.quickStartRemember && ui.quickStartRemember.checked);
      if (triggerBtn) {
        triggerBtn.disabled = true;
      }
      if (statusTarget) {
        statusTarget.textContent = "Starting chat session.";
      }
      try {
        const r = await getJSON("/api/keys", { accept: true, session: true });
        if (!r.ok || !r.data || typeof r.data.key !== "string" || !KEY_RE.test(r.data.key)) {
          if (statusTarget) {
            statusTarget.textContent = sessionRetryText(r);
          }
          return false;
        }
        key = r.data.key;
        document.dispatchEvent(new CustomEvent("ct-visit", { detail: "chat_key_made" })); // by name alone (visits.js)
        state.isSessionKey = true;
        if (remember && typeof r.data.expires_at === "string") {
          saveStoredSession(r.data.key, r.data.expires_at);
          state.sessionRemembered = true;
        } else {
          clearStoredSession();
          state.sessionRemembered = false;
        }
        ui.keyNote.textContent = "";
        if (statusTarget) {
          statusTarget.textContent = "";
        }
        if (ui.quickStartTitle) {
          ui.quickStartTitle.textContent = "Start Public AI Chat";
        }
        if (ui.quickStartBtn) {
          ui.quickStartBtn.textContent = "Accept & Start Chatting";
        }
        showKey();
        ui.message.focus();
        return true;
      } catch (e) {
        if (statusTarget) {
          statusTarget.textContent = "Cannot reach the server. Check the connection and try again.";
        }
        return false;
      } finally {
        if (triggerBtn) {
          triggerBtn.disabled = false;
        }
      }
    }

    function forgetSessionEnded() {
      key = "";
      state.isSessionKey = false;
      state.sessionRemembered = false;
      clearStoredSession();
      showKey();
      if (ON_SITE) {
        if (ui.quickStartTitle) {
          ui.quickStartTitle.textContent = "Session ended";
        }
        if (ui.quickStartBtn) {
          ui.quickStartBtn.textContent = "Accept & Start New Session";
        }
        if (ui.quickStartStatus) {
          ui.quickStartStatus.textContent = "Your 24-hour chat session ended. Accept to start a new session.";
        }
        const rememberLabel = el("label", "key-note-remember");
        const rememberBox = el("input");
        rememberBox.type = "checkbox";
        rememberBox.checked = ui.quickStartRemember ? ui.quickStartRemember.checked : true;
        rememberBox.addEventListener("change", () => {
          if (ui.quickStartRemember) {
            ui.quickStartRemember.checked = rememberBox.checked;
          }
        });
        rememberLabel.append(rememberBox, " Remember 24-hour session on this device");
        const btn = el("button", "btn sm go", "Start new session");
        btn.type = "button";
        btn.addEventListener("click", () => {
          mintSessionKey(ui.keyNote, btn, rememberBox.checked);
        });
        ui.keyNote.replaceChildren("Your 24-hour chat session ended. ", rememberLabel, " ", btn);
      } else {
        const link = el("a", "", "Start new session");
        link.href = siteOrigin() + "/messenger";
        ui.keyNote.replaceChildren("Your 24-hour chat session ended. ", link, " or paste another key.");
      }
    }

    if (ui.quickStartRemember) {
      ui.quickStartRemember.addEventListener("change", () => {
        const noteCheck = ui.keyNote.querySelector(".key-note-remember input");
        if (noteCheck) {
          noteCheck.checked = ui.quickStartRemember.checked;
        }
      });
    }
    if (ui.quickStartBtn) {
      ui.quickStartBtn.addEventListener("click", () => {
        mintSessionKey(ui.quickStartStatus, ui.quickStartBtn);
      });
    }
    if (ui.quickStartPaste) {
      ui.quickStartPaste.addEventListener("click", () => {
        if (ui.toolbar) {
          ui.toolbar.classList.add("show-key-paste");
        }
        if (ui.quickStart) {
          ui.quickStart.hidden = true;
        }
        if (ui.keyCancel) {
          ui.keyCancel.hidden = false;
        }
        openToolbar(true);
        ui.key.focus();
      });
    }
    // On a box's own address the free way leads to the site, with this box chosen, and a key goes in here.
    const ownName = ON_SITE ? "" : location.host.split(".")[0];
    // showBoxStart says there what this box does, so the free way promises a chat with it only where it answers one.
    function showBoxStart(card) {
      const caps = capsOf(card);
      const chats = boxSupports(card, "chat");
      let words = "Somebody in the community shares this computer. ";
      if (!chats) {
        words += "It does " + caps.map((c) => CAP_WORDS[c]).join(", ") + " and does not chat. On our main site other computers chat with you free, with no sign-up. Here, at its own address, it takes an API key.";
      } else if (card.vouched_only) {
        words += "It takes vouched keys and its owner's only. On our main site other computers chat with you free, with no sign-up.";
      } else {
        words += "On our main site you chat with it free, with no sign-up. Here, at its own address, it takes an API key.";
      }
      setText(ui.boxStartWords, words);
      ui.boxStartFree.href = siteOrigin() + "/messenger" + (chats && !card.vouched_only && BOX_RE.test(ownName) ? "?box=" + ownName : "");
    }
    ui.boxStartFree.href = siteOrigin() + "/messenger";
    ui.boxStartPaste.addEventListener("click", () => {
      ui.toolbar.classList.add("show-key-paste");
      openToolbar(true);
      ui.key.focus();
    });
    function cancelKeyPaste() {
      openToolbar(false);
      ui.keyNote.textContent = "";
      if (ui.toolbar) {
        ui.toolbar.classList.remove("show-key-paste");
      }
      if (ui.keyCancel) {
        ui.keyCancel.hidden = true;
      }
      if (ui.quickStart && ON_SITE && !key) {
        ui.quickStart.hidden = false;
        if (ui.quickStartBtn) {
          ui.quickStartBtn.focus();
        }
      }
    }
    if (ui.keyCancel) {
      ui.keyCancel.addEventListener("click", cancelKeyPaste);
    }

    ui.keyUse.addEventListener("click", useKey);
    ui.key.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        useKey();
      }
    });
    ui.keyForget.addEventListener("click", () => {
      // Whoever pasted a key pastes the next one. Everybody else is back at the start.
      const toStart = ON_SITE && (state.isSessionKey || !ui.toolbar.classList.contains("show-key-paste"));
      forgetKey("");
      openToolbar(!toStart);
      if (toStart) {
        if (ui.toolbar) {
          ui.toolbar.classList.remove("show-key-paste");
        }
        if (ui.quickStartBtn && ui.quickStart && !ui.quickStart.hidden) {
          ui.quickStartBtn.focus();
        }
      } else {
        ui.key.focus();
      }
    });
    let restoredSession = false;
    markPart("chat");
    if (ON_SITE && !hasFragmentKey && !key) {
      const stored = readStoredSession();
      if (stored) {
        key = stored.key;
        state.isSessionKey = true;
        state.sessionRemembered = true;
        restoredSession = true;
      }
    }
    if (linkKeyBad) {
      ui.keyNote.textContent = "The link held no usable key. " + (ON_SITE ? "Press Accept & Start Chatting, or paste another key." : "Paste another one.");
    }
    showKey();
    if (restoredSession) {
      ui.message.focus();
    }

    // ---- Box, model and status ----

    // capOf is an answer cap a status or the site's settings gave, or 0 when it gave none.
    function capOf(v) {
      return Number.isInteger(v) && v > 0 ? v : 0;
    }

    const CAP_ORDER = ["chat", "images", "speech", "transcriptions", "videos"];
    const CAP_LABELS = {
      chat: "Chat",
      images: "Images",
      speech: "Speech",
      transcriptions: "Transcribe",
      videos: "Videos",
    };
    const CAP_WORDS = {
      chat: "chat",
      images: "image generation",
      speech: "speech synthesis",
      transcriptions: "audio transcription",
      videos: "video generation",
    };

    function capsOf(card) {
      const raw = Array.isArray(card && card.capabilities) ? card.capabilities : [];
      return CAP_ORDER.filter((c) => raw.includes(c));
    }

    function boxModels(card) {
      return Array.isArray(card && card.models) ? card.models.map((m) => (m && typeof m.name === "string" ? m.name : "")).filter(Boolean) : [];
    }

    function cardToBox(card, api) {
      const models = boxModels(card);
      // Each model's context as the card gives it: the served figure, or the model's maximum when
      // the engine does not say what it serves.
      const contexts = new Map();
      for (const m of Array.isArray(card.models) ? card.models : []) {
        if (m && typeof m.name === "string" && Number.isInteger(m.context_length) && m.context_length > 0) {
          contexts.set(m.name, m.context_length);
        }
      }
      return {
        name: String(card.name || ""),
        display_name: String(card.display_name || ""),
        status: card.status === "online" || card.status === "paused" ? card.status : "offline",
        next_change: String(card.next_change || ""),
        slots: Number.isFinite(card.slots) ? card.slots : 0,
        in_flight: Number.isFinite(card.in_flight) ? card.in_flight : 0,
        queue: Number.isFinite(card.queue) ? card.queue : 0,
        models: models,
        contexts: contexts,
        capabilities: capsOf(card),
        api: api,
        allowTools: Boolean(card.allow_tools),
        isBrowserNode: Boolean(card.isBrowserNode),
        trustLabel: String(card.trustLabel || ""),
        vouchedBy: Array.isArray(card.vouchedBy) ? card.vouchedBy : [],
      };
    }

    // boxSupports reports whether box advertises cap. An older agent that reports no capabilities
    // defaults to chat only, without claiming media endpoints until reported.
    function boxSupports(box, cap) {
      if (!box) {
        return false;
      }
      const caps = capsOf(box);
      if (caps.length === 0) {
        return cap === "chat";
      }
      return caps.includes(cap);
    }

    const CAP_MODEL_RE = {
      transcriptions: /whisper|transcrib|stt|asr|parakeet|moonshine|sensevoice/i,
      speech: /kokoro|tts|speech|piper|bark|chatterbox|orpheus|f5[-_]?tts|cosyvoice|marvis/i,
      images: /flux|sdxl|sd3|stable[-_ ]?diffusion|z[-_]?image|kolors|imagen|dall|pixart|hidream|qwen[-_]?image/i,
      videos: /\bwan\b|wan2|ltx|mochi|hunyuan[-_]?video|cogvideo|veo|sora|video|t2v|i2v/i,
    };

    // Embedding and reranking models answer no chat: the gateway's embedModelRE.
    const EMBED_MODEL_RE = /embed|minilm|\bbge\b|rerank/i;

    // chatModelOf is the model on a box's card to ask for a chat, or null: the gateway's rule for
    // "auto" (pickAutoModel), so an image model listed first is passed over. When every name looks like
    // another kind of model, a box that declares chat gives its first, and a box that declares no
    // capabilities gives none.
    function chatModelOf(card) {
      const models = (Array.isArray(card.models) ? card.models : []).filter((m) => m && typeof m.name === "string" && m.name);
      const other = Object.values(CAP_MODEL_RE).concat(EMBED_MODEL_RE);
      const chat = models.find((m) => !other.some((re) => re.test(m.name)));
      return chat || (capsOf(card).length > 0 && models[0]) || null;
    }

    // pickModelForCap selects the matching model on a multi-model box for cap so boxes advertising
    // multiple modalities (for example kokoro for speech and whisper for transcriptions) route each
    // endpoint to its matching model instead of blindly using models[0].
    function pickModelForCap(models, cap, preferred) {
      if (!Array.isArray(models) || models.length === 0) {
        return preferred || "";
      }
      if (models.length === 1) {
        return models[0];
      }
      const re = CAP_MODEL_RE[cap];
      if (re) {
        if (preferred && models.includes(preferred) && re.test(preferred)) {
          return preferred;
        }
        const match = models.find((m) => re.test(m));
        if (match) {
          return match;
        }
        const other = Object.keys(CAP_MODEL_RE).filter((k) => k !== cap).map((k) => CAP_MODEL_RE[k]);
        const neutral = models.find((m) => !other.some((o) => o.test(m)));
        if (neutral) {
          return neutral;
        }
      } else if (cap === "chat") {
        const mediaREs = Object.values(CAP_MODEL_RE);
        if (preferred && models.includes(preferred) && !mediaREs.some((o) => o.test(preferred))) {
          return preferred;
        }
        const chatModel = models.find((m) => !mediaREs.some((o) => o.test(m)));
        if (chatModel) {
          return chatModel;
        }
      }
      return (preferred && models.includes(preferred)) ? preferred : models[0];
    }

    function boxLabelName(box) {
      if (!box) {
        return "the gateway";
      }
      return box.isPool ? "Community Pool" : box.name;
    }

    // buildPoolBox summarizes all currently online boxes into a single unified-gateway target
    // calling same-origin /v1 (served by the gateway's unified router with failover).
    function buildPoolBox(boxes) {
      const dedicated = boxes.filter((b) => b && !b.isBrowserNode && b.status === "online");
      const active = dedicated.length > 0 ? dedicated : boxes.filter((b) => b && b.status === "online");
      let slots = 0;
      let inFlight = 0;
      let queue = 0;
      const capSet = new Set();
      const replicas = new Map();
      const contexts = new Map();
      for (const b of active) {
        slots += Number.isFinite(b.slots) ? b.slots : 0;
        inFlight += Number.isFinite(b.in_flight) ? b.in_flight : 0;
        queue += Number.isFinite(b.queue) ? b.queue : 0;
        const caps = capsOf(b);
        if (caps.length === 0) {
          capSet.add("chat");
        } else {
          for (const c of caps) {
            capSet.add(c);
          }
        }
        const seen = new Set();
        for (const m of Array.isArray(b.models) ? b.models : []) {
          const name = typeof m === "string" ? m : (m && typeof m.name === "string" ? m.name : "");
          if (!name || seen.has(name)) {
            continue;
          }
          seen.add(name);
          replicas.set(name, (replicas.get(name) || 0) + 1);
          const ctx = m && Number.isInteger(m.context_length) && m.context_length > 0 ? m.context_length : 0;
          if (ctx > (contexts.get(name) || 0)) {
            contexts.set(name, ctx);
          }
        }
      }
      const capabilities = CAP_ORDER.filter((c) => capSet.has(c));
      const concreteModels = Array.from(replicas.keys()).sort();
      const models = active.length > 0 ? ["auto"].concat(concreteModels) : [];
      return {
        name: POOL_ID,
        display_name: "Community Pool", // bidi: static label, isolated if shown
        status: active.length > 0 ? "online" : "offline",
        slots: slots,
        in_flight: inFlight,
        queue: queue,
        models: models,
        modelReplicas: replicas,
        contexts: contexts,
        capabilities: capabilities,
        api: "/v1",
        isPool: true,
        allowTools: active.some((b) => Boolean(b.allow_tools)),
        onlineCount: active.length,
        isBrowserNode: false,
        trustLabel: "",
        vouchedBy: [],
      };
    }

    // resolveTarget chooses the box and model to handle cap ("chat", "images", "speech",
    // "transcriptions", "videos"). In Community Pool mode it routes through same-origin /v1 so
    // the unified gateway picks a healthy capable box with failover. When a single box is pinned,
    // it uses that box when compatible and on /messenger routes unsupported media to an online box.
    function resolveTarget(cap) {
      const cur = state.box;
      if (cur && cur.isPool) {
        if (!cur.capabilities.includes(cap)) {
          return null;
        }
        if (cap === "chat") {
          return { box: cur, model: state.model || "auto", routed: false };
        }
        const re = CAP_MODEL_RE[cap];
        const chosen = state.model && state.model !== "auto" && re && re.test(state.model) ? state.model : "auto";
        return { box: cur, model: chosen, routed: false };
      }
      if (cur) {
        const caps = cur.capabilities;
        if (caps.includes(cap)) {
          return state.model && cur.api ? { box: cur, model: pickModelForCap(cur.models, cap, state.model), routed: false } : null;
        }
        if (caps.length === 0) {
          if (cap !== "chat" && ON_SITE) {
            const mediaBox = firstOpen((b) => b.name !== cur.name && b.status === "online" && capsOf(b).includes(cap) && boxModels(b).length > 0 && b.api_base);
            if (mediaBox) {
              const box = cardToBox(mediaBox, String(mediaBox.api_base));
              return { box: box, model: pickModelForCap(box.models, cap, ""), routed: true };
            }
          }
          return state.model && cur.api ? { box: cur, model: pickModelForCap(cur.models, cap, state.model), routed: false } : null;
        }
      }
      if (ON_SITE) {
        const match = firstOpen((b) => b.status === "online" && boxSupports(b, cap) && boxModels(b).length > 0 && b.api_base);
        if (match) {
          const box = cardToBox(match, String(match.api_base));
          return { box: box, model: pickModelForCap(box.models, cap, ""), routed: !cur || box.name !== cur.name };
        }
      }
      return null;
    }

    // firstOpen prefers dedicated boxes over ephemeral browser tabs unless no dedicated box matches.
    function firstOpen(ok) {
      return state.boxes.find((b) => !b.isBrowserNode && ok(b) && !b.vouched_only)
        || state.boxes.find((b) => !b.isBrowserNode && ok(b))
        || state.boxes.find((b) => ok(b) && !b.vouched_only)
        || state.boxes.find(ok);
    }

    function unsupportedMessage(cap) {
      const word = CAP_WORDS[cap] || cap;
      if (ON_SITE) {
        return "Online boxes do not support " + word + " right now.";
      }
      if (state.box && state.box.capabilities.includes("images") && cap === "chat") {
        return state.box.name + " does not support chat. Use /image <prompt>.";
      }
      return (state.box ? state.box.name : "This box") + " does not support " + word + ".";
    }

    function setBox(card, api) {
      if (capOf(card.max_tokens)) { // a box host's status; the site's cards carry none
        state.maxTokens = card.max_tokens;
      }
      state.box = cardToBox(card, api);
      state.checkFailed = "";
      fillModels();
      showStatus();
      showButtons();
    }

    // pausedText is what follows a paused box's name: " is paused, back at 18:00" in the reader's own
    // time, with the date when that is another day, and " is paused" when the box gave no time.
    // backText in common.js, which this page does not load, words it the same way.
    function pausedText(b) {
      const at = new Date(b.next_change);
      if (Number.isNaN(at.getTime())) {
        return " is paused";
      }
      const day = at.toDateString() === new Date().toDateString() ? "" : "on " + at.toLocaleDateString("en-CA") + " ";
      return " is paused, back " + day + "at " + at.toLocaleTimeString("en-CA", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
    }

    function modelOptionLabel(name) {
      if (state.box && state.box.isPool) {
        if (name === "auto") {
          const n = state.box.onlineCount;
          return "auto (best available · " + n + (n === 1 ? " box" : " boxes") + ")";
        }
        const count = state.box.modelReplicas ? (state.box.modelReplicas.get(name) || 0) : 0;
        return count > 1 ? isolated(name) + " (" + count + " boxes)" : isolated(name);
      }
      return name;
    }

    function fillModels() {
      const names = state.box ? state.box.models : [];
      const labels = names.map((n) => modelOptionLabel(n));
      const sig = names.map((n, i) => n + "\t" + labels[i]).join("\n");
      if (sig !== state.modelSig) {
        state.modelSig = sig;
        ui.modelPick.replaceChildren(...names.map((n, i) => option(n, labels[i])));
        if (!names.includes(state.model)) {
          state.model = names[0] || "";
        }
        ui.modelPick.value = state.model;
        ui.modelPick.disabled = names.length === 0;
      }
      showRuns();
    }

    ui.modelPick.addEventListener("change", () => {
      state.model = ui.modelPick.value;
      showRuns();
    });

    // runsParts is the line under each contact: the chat-capable box and model it runs on, or a
    // clear capability note when the chosen box serves media only.
    function runsParts(preset) {
      if (!state.box) {
        return [!ON_SITE ? "Checking the box." : state.boxesLoaded ? "Waiting for a box to come online." : "Looking for boxes."];
      }
      if (state.box.isPool) {
        const n = state.box.onlineCount;
        if (n === 0) {
          return ["Waiting for a box to come online."];
        }
        const chosen = state.model || "auto";
        return ["Community Pool (", String(n), n === 1 ? " box" : " boxes", ") · ", { iso: chosen }];
      }
      if (boxSupports(state.box, "chat")) {
        if (!state.model) {
          return ["on ", { iso: state.box.name }, ", which lists no model yet"];
        }
        if (state.box.isBrowserNode) {
          const v = state.box.vouchedBy.length ? " · Voucher: " + state.box.vouchedBy.join(", ") : "";
          return ["on ", { iso: state.box.display_name || state.box.name }, " [Vouched browser tab", v, "] · ", { iso: state.model }];
        }
        return ["on ", { iso: state.box.name }, " · ", { iso: state.model }];
      }
      const chatTarget = resolveTarget("chat");
      if (chatTarget) {
        const base = ["on ", { iso: chatTarget.box.name }, " · ", { iso: chatTarget.model }];
        if (preset && preset.id === "creative" && state.box.capabilities.includes("images")) {
          base.push(" · /image on ", { iso: state.box.name });
        }
        return base;
      }
      if (!state.model) {
        return ["on ", { iso: state.box.name }, ", which lists no model yet"];
      }
      const labels = state.box.capabilities.map((c) => CAP_LABELS[c]).filter(Boolean).join(", ");
      if (state.box.capabilities.includes("images")) {
        return ["on ", { iso: state.box.name }, " · ", { iso: state.model }, " (", labels, " only: use /image)"];
      }
      if (state.box.capabilities.includes("videos")) {
        return ["on ", { iso: state.box.name }, " · ", { iso: state.model }, " (", labels, " only: use /video)"];
      }
      return ["on ", { iso: state.box.name }, " · ", { iso: state.model }, " (", labels, " only)"];
    }

    // setText, setParts and setData write only a change, so a poll that finds the box as it was
    // leaves the page alone: a selection stays, and a screen reader does not hear the status again.
    function setText(target, text) {
      if (target.textContent !== text) {
        target.textContent = text;
      }
    }

    // A display name, a location and a model come from the producer, and the gateway only trims
    // them, so they can hold right-to-left letters or bidi controls such as U+202E. Each goes into
    // the page isolated, never joined unisolated with the words around it, so it cannot reorder
    // them: setParts puts each { iso: text } part in a <bdi>, and isolated() wraps it in
    // first-strong isolate characters for an option's text, which holds no elements. A box name
    // passes BOX_RE (the site's list keeps no other) and is isolated beside them all the same.
    const written = new WeakMap(); // element -> the parts setParts last wrote into it
    function setParts(target, parts) {
      const sig = JSON.stringify(parts);
      if (written.get(target) === sig) {
        return;
      }
      written.set(target, sig);
      target.replaceChildren(...parts.map((part) => {
        if (typeof part === "string") {
          return document.createTextNode(part);
        }
        const b = document.createElement("bdi");
        b.textContent = part.iso;
        return b;
      }));
    }

    function isolated(text) {
      return "\u2068" + text + "\u2069";
    }

    function setData(target, name, value) {
      if (target.dataset[name] !== value) {
        target.dataset[name] = value;
      }
    }

    function showCaps() {
      const caps = state.box ? state.box.capabilities : [];
      const sig = caps.join(",");
      if (ui.chatCaps.dataset.sig === sig) {
        return;
      }
      ui.chatCaps.dataset.sig = sig;
      if (caps.length === 0) {
        ui.chatCaps.hidden = true;
        ui.chatCaps.replaceChildren();
        return;
      }
      ui.chatCaps.replaceChildren(...caps.map((c) => el("span", "cap-badge", CAP_LABELS[c] || c)));
      ui.chatCaps.hidden = false;
    }

    function showRuns() {
      for (const b of ui.contacts.querySelectorAll(".contact")) {
        const preset = PRESETS.find((x) => x.id === b.dataset.preset) || null;
        if (preset && preset.isGroup) {
          continue;
        }
        const target = b.querySelector("[data-f=runs]");
        if (target) {
          setParts(target, runsParts(preset));
        }
      }
      setParts(ui.chatRuns, runsParts(state.preset));
      showCaps();
      setData(ui.contacts, "status", state.box ? state.box.status : "offline");
      if (!ON_SITE && state.box) {
        const b = state.box;
        setParts(ui.boxName, b.display_name ? [{ iso: b.display_name }, " (", { iso: b.name }, ")"] : [{ iso: b.name }]);
      }
    }

    // showWhere says on the card of the start which computer answers, where somebody chose one, and when none can.
    function showWhere() {
      const b = state.box;
      const name = b ? { iso: b.display_name || b.name } : null;
      let parts = [];
      if (state.checkFailed) {
        parts = [state.checkFailed];
      } else if (b ? b.isPool && b.onlineCount === 0 : state.boxesLoaded) {
        parts = [NOBODY];
      } else if (b && !b.isPool) {
        const chat = resolveTarget("chat");
        if (b.status === "paused") {
          parts = [name, pausedText(b) + "."];
        } else if (b.status !== "online") {
          parts = [name, " is not online now."];
        } else if (boxSupports(b, "chat")) {
          parts = ["You chat with ", name].concat(state.model ? [" · ", { iso: state.model }] : []);
        } else {
          parts = [name, " does not chat. "].concat(chat ? [{ iso: chat.box.name }, " answers in its place."] : ["Choose another computer."]);
        }
      }
      setParts(ui.quickStartWhere, parts);
      ui.quickStartWhere.hidden = parts.length === 0;
    }

    function showStatus() {
      showWhere();
      const b = state.box;
      let parts;
      let st = "checking";
      if (state.checkFailed) {
        parts = [state.checkFailed];
      } else if (!b) {
        parts = [ON_SITE ? (state.boxesLoaded ? "Waiting for a box to come online." : "Looking for boxes.") : "Checking the box."];
      } else if (b.status === "online") {
        parts = ["Connected to the " + state.gatewayName];
        st = "online";
      } else if (b.isPool) {
        parts = ["Waiting for a box to come online."];
        st = "offline";
      } else if (b.status === "paused") {
        parts = [{ iso: b.name }, pausedText(b)];
        st = "paused";
      } else {
        parts = [{ iso: b.name }, " is offline"];
        st = "offline";
      }
      setParts(ui.status, parts);
      setData(ui.status, "state", st);
      if (st === "online" && b.isPool) {
        const count = b.onlineCount + (b.onlineCount === 1 ? " online box" : " online boxes");
        setText(ui.load, b.slots ? count + " · " + b.in_flight + " of " + b.slots + " slots in use, " + b.queue + " waiting" : count);
      } else {
        setText(ui.load, st === "online" && b.slots ? b.in_flight + " of " + b.slots + " slots in use, " + b.queue + " waiting" : "");
      }
    }

    // What the page asked for ahead of its scripts, each for the first call to that address, as in common.js.
    const early = new Set(Array.from(document.querySelectorAll('link[rel="preload"][as="fetch"]'), (l) => l.getAttribute("href")));
    document.addEventListener("visibilitychange", () => early.clear());

    // getJSON reads one of the site's answers. It throws when the server cannot be reached or has
    // not answered, body included, within READ_TIMEOUT; each caller shows that as a failed check.
    // A body makes it a POST, and a bearer key given after the body goes in Authorization.
    async function getJSON(url) {
      const body = arguments.length > 1 ? arguments[1] : undefined;
      const bearer = arguments.length > 2 ? arguments[2] : "";
      const ctl = new AbortController();
      const timer = setTimeout(() => ctl.abort(), READ_TIMEOUT);
      const init = { cache: "no-store", signal: ctl.signal, headers: {} };
      if (bearer) {
        init.headers.Authorization = "Bearer " + bearer;
      }
      if (body !== undefined) {
        init.method = "POST";
        init.headers["Content-Type"] = "application/json";
        init.body = JSON.stringify(body);
      } else if (!bearer && early.delete(url)) {
        Object.assign(init, { mode: "no-cors", credentials: "include", cache: "default" });
      }
      try {
        const res = await fetch(url, init);
        let data = null;
        try {
          data = await res.json(); // the same signal bounds the body
        } catch (e) {
          if (ctl.signal.aborted) {
            throw e;
          }
          data = null;
        }
        return { ok: res.ok, status: res.status, data: data, retryAfter: res.headers ? (res.headers.get("Retry-After") || "") : "" };
      } finally {
        clearTimeout(timer);
      }
    }

    // A box host: its own status, same origin.
    async function checkBox() {
      try {
        const r = await getJSON("/_/status");
        if (r.ok && r.data) {
          setBox(r.data, "/v1");
          showBoxStart(r.data);
          return;
        }
        state.checkFailed = r.status === 404 ? "This address has no shared computer." : "Could not check the box.";
      } catch (e) {
        state.checkFailed = "Could not check the box.";
      }
      showStatus();
    }

    function browserNodeToCard(bn) {
      const id = String(bn.id || "");
      return {
        name: id,
        display_name: String(bn.display_name || id), // bidi: copied as data; isolated when shown
        status: "online",
        location: "WASM tab",
        slots: 1,
        in_flight: bn.busy ? 1 : 0,
        queue: 0,
        capabilities: ["chat"],
        models: [{ name: String(bn.model || "browser-wasm") }],
        api_base: "/api/browser-nodes/" + encodeURIComponent(id) + "/v1",
        isBrowserNode: true,
        trustLabel: String(bn.trust_label || "Vouched browser tab"),
        vouchedBy: Array.isArray(bn.vouched_by) ? bn.vouched_by.filter((v) => typeof v === "string" && v) : [],
      };
    }

    // The site: the chosen box's card (or pool refresh / browser node state).
    async function checkChosen() {
      if (!state.box) {
        return;
      }
      if (state.box.isPool) {
        await listBoxes();
        return;
      }
      const name = state.box.name;
      if (state.box.isBrowserNode) {
        try {
          const r = await getJSON("/api/browser-nodes");
          if (!state.box || state.box.name !== name) {
            return;
          }
          if (r.ok && Array.isArray(r.data)) {
            const hit = r.data.find((bn) => bn && bn.id === name);
            if (hit) {
              const card = browserNodeToCard(hit);
              setBox(card, card.api_base);
              return;
            }
            const b = state.box;
            setBox({
              name: b.name, display_name: b.display_name, status: "offline", slots: 1, in_flight: 0, queue: 0, // bidi: copied as data; isolated when shown
              capabilities: ["chat"], models: b.models.map((m) => ({ name: m })), isBrowserNode: true,
              trustLabel: b.trustLabel, vouchedBy: b.vouchedBy,
            }, b.api);
            return;
          }
        } catch (e) {
          state.checkFailed = "Could not check " + name + ".";
        }
        showStatus();
        return;
      }
      try {
        const r = await getJSON("/api/boxes/" + encodeURIComponent(name));
        if (!state.box || state.box.name !== name) {
          return;
        }
        if (r.ok && r.data) {
          setBox(r.data, String(r.data.api_base || ""));
          return;
        }
        if (r.status === 404) { // disabled or released since it was listed
          const b = state.box;
          setBox({ name: b.name, display_name: b.display_name, status: "offline", slots: b.slots, in_flight: 0, queue: 0,
            capabilities: b.capabilities,
            models: b.models.map((n) => ({ name: n, context_length: b.contexts.get(n) })) }, b.api);
          return;
        }
        state.checkFailed = "Could not check " + name + ".";
      } catch (e) {
        state.checkFailed = "Could not check " + name + ".";
      }
      showStatus();
    }

    // A link can name the box or the browser tab to chat with, as a card's Chat does.
    const requestedTab = new URLSearchParams(location.search).get("tab") || "";
    const typedBox = (new URLSearchParams(location.search).get("box") || "").toLowerCase();
    const requestedBox = typedBox.length <= MAX_BOX_NAME && BOX_RE.test(typedBox) ? typedBox : "";

    // The site: every online dedicated box plus opt-in online vouched browser tabs.
    async function listBoxes() {
      try {
        const [r, bnRes] = await Promise.all([getJSON("/api/boxes"), getJSON("/api/browser-nodes").catch(() => ({ ok: false }))]);
        if (!r.ok || !Array.isArray(r.data)) {
          throw new Error("boxes");
        }
        const dedicated = r.data.filter((c) => c && c.status === "online" && !c.test && typeof c.name === "string" && BOX_RE.test(c.name));
        const tabs = bnRes && bnRes.ok && Array.isArray(bnRes.data)
          ? bnRes.data.filter((bn) => bn && typeof bn.id === "string" && /^tab-[a-f0-9]+$/.test(bn.id)).map(browserNodeToCard)
          : [];
        state.boxes = dedicated.concat(tabs);
        state.boxesLoaded = true;
      } catch (e) {
        if (!state.box || state.box.isPool) {
          state.checkFailed = "The gateway does not answer. Trying again.";
          showStatus();
        }
        return;
      }
      fillBoxes();
      if (state.box && state.box.isPool) {
        state.box = buildPoolBox(state.boxes);
        state.checkFailed = "";
        fillModels();
      } else if (!state.box && state.boxes.length > 0) {
        const wanted = state.boxes.find((b) => (b.isBrowserNode ? requestedTab : requestedBox) === b.name);
        const shut = Boolean(wanted && wanted.vouched_only && (!key || state.isSessionKey)); // it refuses a key of the start
        state.shutBox = shut ? wanted.name : "";
        chooseBox(wanted && !shut ? wanted.name : POOL_ID);
        if (shut || (!wanted && requestedBox)) {
          ui.keyNote.textContent = requestedBox + (shut ? " takes vouched keys only." : " is not online now.") + " The Community Pool answers in its place.";
        }
      }
      showRuns();
      showStatus();
    }

    // boxLabel is a box's option in the picker: each of its producer strings isolated.
    function boxLabel(c) {
      if (c.isPool) {
        const n = c.onlineCount || 0;
        return "Community Pool (auto · " + n + (n === 1 ? " box" : " boxes") + ")";
      }
      if (c.isBrowserNode) {
        const m = c.models && c.models[0] ? c.models[0].name : "wasm";
        return "[WASM TAB] " + isolated(c.display_name || c.name) + " · " + isolated(m);
      }
      let s = c.display_name ? isolated(c.display_name) + " (" + isolated(c.name) + ")" : isolated(c.name);
      if (c.location) {
        s += " · " + isolated(c.location);
      }
      const caps = capsOf(c);
      if (caps.some((k) => k !== "chat")) {
        s += " · " + caps.map((k) => CAP_LABELS[k]).join(", ");
      }
      return s;
    }

    function fillBoxes() {
      const list = state.boxes.slice().sort((a, b) => {
        const aOpen = !a.isBrowserNode && !a.vouched_only ? 0 : (!a.isBrowserNode ? 1 : 2);
        const bOpen = !b.isBrowserNode && !b.vouched_only ? 0 : (!b.isBrowserNode ? 1 : 2);
        return aOpen - bOpen;
      });
      if (ON_SITE && (list.length > 0 || (state.box && state.box.isPool))) {
        list.unshift(buildPoolBox(state.boxes));
      }
      if (state.box && !state.box.isPool && !list.some((c) => c.name === state.box.name)) {
        list.push(Object.assign({}, state.box, { location: "" }));
      }
      const sig = list.map((c) => c.name + "\t" + boxLabel(c)).join("\n");
      if (sig === state.boxSig) {
        return;
      }
      state.boxSig = sig;
      ui.boxPick.replaceChildren(...list.map((c) => option(c.name, boxLabel(c))));
      ui.boxPick.disabled = list.length === 0;
      if (list.length === 0) {
        ui.boxPick.append(option("", "Waiting for a box"));
      }
      if (state.box) {
        ui.boxPick.value = state.box.name;
      }
    }

    function chooseBox(name) {
      if (name === POOL_ID) {
        state.modelSig = null;
        state.box = buildPoolBox(state.boxes);
        state.checkFailed = "";
        fillBoxes();
        fillModels();
        showStatus();
        showButtons();
        ui.boxPick.value = POOL_ID;
        statusPoller.now();
        return;
      }
      const c = state.boxes.find((b) => b.name === name);
      if (!c) {
        return;
      }
      state.modelSig = null;
      setBox(c, String(c.api_base || ""));
      ui.boxPick.value = name;
      statusPoller.now();
    }

    ui.boxPick.addEventListener("change", () => chooseBox(ui.boxPick.value));

    // ---- Contacts ----

    function defaultPlaceholder(p) {
      if (p.isGroup) {
        return "Message the room (Enter sends, Shift+Enter newline; start with @ai or click Ask AI to bring in the selected model).";
      }
      if (state.composeMode === "image") {
        return "Describe the image to create. Enter generates it on the community pool.";
      }
      if (state.composeMode === "video") {
        return "Describe the video to create. Enter generates it on a community video box.";
      }
      return "Ask anything, say 'create image' or 'create video', or paste a photo.";
    }

    function setComposeMode(mode) {
      state.composeMode = mode === "image" || mode === "video" ? mode : "chat";
      if (ui.modeImage) {
        ui.modeImage.setAttribute("aria-pressed", String(state.composeMode === "image"));
      }
      if (ui.modeVideo) {
        ui.modeVideo.setAttribute("aria-pressed", String(state.composeMode === "video"));
      }
      ui.message.placeholder = defaultPlaceholder(state.preset);
    }

    function choosePreset(id) {
      const p = PRESETS.find((x) => x.id === id);
      if (!p) {
        return;
      }
      const left = state.preset;
      state.preset = p;
      if (p !== left && state.interactionMode === "voice" && state.voiceLoop.active && state.voiceLoop.phase === "speaking") {
        stopHandsFree("paused", state.voiceLoop.away); // speak nothing over the conversation on screen
      }
      for (const b of ui.contacts.querySelectorAll(".contact")) {
        b.setAttribute("aria-pressed", String(b.dataset.preset === id));
        if (b.dataset.preset === id && p !== left) {
          b.scrollIntoView({ block: "nearest", inline: "nearest" }); // with many personas the row or the house scrolls
        }
      }
      for (const q of PRESETS) {
        convos[q.id].el.hidden = q !== p;
      }
      ui.chatAvatar.src = p.avatar;
      ui.chatName.textContent = p.isGroup && state.room.code ? state.room.title + " (" + state.room.code + ")" : assistantDisplayName(p);
      if (ui.identityBadge) {
        const hasId = Boolean(state.identity.assistantName || state.identity.userName || state.identity.anchor);
        ui.identityBadge.hidden = !hasId || Boolean(p.isGroup);
      }
      ui.roomBar.hidden = !p.isGroup;
      ui.clear.hidden = !!p.isGroup;
      if (ui.personaSeam) {
        if (p.persona) {
          const truncNote = p.persona.summary_truncated ? " (summary was cut short before saving)" : "";
          ui.personaSeam.textContent = "Imported persona · starts from this file's reconstructed context; the model holds zero memory of earlier sessions" + truncNote + ".";
          ui.personaSeam.hidden = false;
        } else {
          ui.personaSeam.textContent = "";
          ui.personaSeam.hidden = true;
        }
      }
      setComposeMode("chat");
      if (p.isGroup && state.interactionMode === "voice") {
        setInteractionMode("text");
      }
      showRuns();
      showButtons();
      scrollDown(true);
    }

    for (const b of ui.contacts.querySelectorAll(".contact")) {
      b.addEventListener("click", () => choosePreset(b.dataset.preset));
    }

    // ---- The transcript ----

    function clock() {
      return new Date().toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" });
    }

    function el(tag, cls, text) {
      const e = document.createElement(tag);
      if (cls) {
        e.className = cls;
      }
      if (text !== undefined) {
        e.textContent = text;
      }
      return e;
    }

    function option(value, text) {
      const o = document.createElement("option");
      o.value = value;
      o.textContent = text;
      return o;
    }

    function renderPersonaOverview(p) {
      const card = el("div", "persona-card");
      card.append(el("p", "persona-card-head", "Imported Persona: " + p.name + " (reconstructed context · zero retained memory)"));
      card.append(el("p", "persona-card-label", "System prompt (review before chatting):"));
      const sysBody = el("div", "persona-card-body");
      render(sysBody, p.system || "", true);
      card.append(sysBody);
      if (p.persona && p.persona.summary) {
        const sumLabel = p.persona.summary_truncated
          ? "Reconstructed context summary (cut short when saved):"
          : "Reconstructed context summary (from local file):";
        card.append(el("p", "persona-card-label", sumLabel));
        const sumBody = el("div", "persona-card-body");
        render(sumBody, p.persona.summary, true);
        card.append(sumBody);
      }
      const prov = p.persona && p.persona.provenance ? p.persona.provenance : null;
      if (prov && (prov.model || prov.box || prov.written_at)) {
        const metaParts = ["Summary provenance:"];
        if (prov.box) {
          metaParts.push("box " + prov.box);
        }
        if (prov.model) {
          metaParts.push("model " + prov.model);
        }
        if (prov.written_at) {
          metaParts.push("saved " + prov.written_at.slice(0, 10));
        }
        card.append(el("p", "meta", metaParts.join(" · ")));
      }
      return card;
    }

    function hint(p) {
      if (p.persona) {
        convos[p.id].el.replaceChildren(renderPersonaOverview(p), el("p", "hint", "Say hello to " + p.name + "."));
        return;
      }
      convos[p.id].el.replaceChildren(el("p", "hint", "Say hello to " + p.name + "."));
    }

    function nearBottom() {
      const t = ui.transcript;
      return t.scrollHeight - t.scrollTop - t.clientHeight < 80;
    }

    function scrollDown(force) {
      if (force || nearBottom()) {
        ui.transcript.scrollTop = ui.transcript.scrollHeight;
      }
    }

    // line adds "<who> (<time>): " and returns the element its text goes in.
    function line(p, who, cls) {
      const c = convos[p.id].el;
      const h = c.querySelector(".hint");
      if (h) {
        h.remove();
      }
      const ln = el("div", "line " + cls);
      const text = el("span", "text");
      ln.append(el("span", "who", who + " (" + clock() + "): "), text);
      c.append(ln);
      return text;
    }

    // cmdLine adds a distinct local command answer labelled for screen readers as Messenger.
    function cmdLine(p) {
      const c = convos[p.id].el;
      const h = c.querySelector(".hint");
      if (h) {
        h.remove();
      }
      const ln = el("div", "line cmd");
      ln.setAttribute("role", "note");
      ln.setAttribute("aria-label", "Messenger");
      const text = el("span", "text");
      ln.append(el("span", "who", "Messenger (" + clock() + "): "), text);
      c.append(ln);
      return text;
    }

    function note(p, cls, text) {
      const n = el("p", cls, text);
      convos[p.id].el.append(n);
      scrollDown(false);
      return n;
    }

    // ---- Markdown ----

    // render shows an answer's Markdown, a small part of it: paragraphs and line breaks, **bold**,
    // *italic*, `inline code`, fenced code blocks, bulleted and numbered lists, and headings as
    // bold lines. A link shows its text, then its address in brackets, as text. Every element comes
    // from createElement and every piece of the answer goes in as text, so nothing in an answer is
    // read as markup. An unclosed ** or fence shows as typed until it closes; once the answer has
    // ended (ended is set: done, an error or Stop), an open fence runs to the end as code, since no
    // closing fence can come. Anything else outside the subset shows as typed. The one attribute
    // besides class is start on a numbered list that begins past 1, set as a number from parseInt
    // of at most 9 digits, so no text from the answer reaches it.
    function render(target, text, ended) {
      target.replaceChildren(...blocks(text.replace(/\r\n?/g, "\n"), 0, ended));
    }

    const FENCE_RE = /^( {0,3})(`{3,}|~{3,})(.*)$/;
    const FENCE_END_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*$/;
    const HEADING_RE = /^ {0,3}#{1,6}[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$/;
    const ITEM_RE = /^([ \t]*)([-*+]|\d{1,9}[.)])([ \t]+)(\S.*)$/;
    const RULE_RE = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/; // a thematic break, shown as typed
    const LINK_RE = /^!?\[([^\[\]\n]+)\]\(([^()\s]*(?:\([^()\s]*\)[^()\s]*)*)\)/;
    const PUNCT = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~";
    const DEEPEST = 6; // lists and emphasis nest this deep; deeper, they show as typed

    // width is the columns of a line's leading space, a tab counting four.
    function width(s) {
      let w = 0;
      for (const c of s) {
        if (c === " ") {
          w++;
        } else if (c === "\t") {
          w += 4;
        } else {
          break;
        }
      }
      return w;
    }

    // dedent takes up to n columns of leading space off a line.
    function dedent(s, n) {
      let i = 0;
      let w = 0;
      while (i < s.length && w < n && (s[i] === " " || s[i] === "\t")) {
        w += s[i] === "\t" ? 4 : 1;
        i++;
      }
      return s.slice(i);
    }

    function fence(line) {
      const f = FENCE_RE.exec(line);
      return f && !(f[2][0] === "`" && f[3].includes("`")) ? f : null;
    }

    // fenceEnd is the index of the line that closes the fence opened at lines[i], or -1.
    function fenceEnd(lines, i, mark) {
      for (let j = i + 1; j < lines.length; j++) {
        const c = FENCE_END_RE.exec(lines[j]);
        if (c && c[1][0] === mark[0] && c[1].length >= mark.length) {
          return j;
        }
      }
      return -1;
    }

    function startsBlock(line) {
      return fence(line) !== null || HEADING_RE.test(line) || RULE_RE.test(line);
    }

    function ordered(marker) {
      return /\d/.test(marker);
    }

    // blocks turns Markdown text into paragraphs, headings, code blocks and lists.
    function blocks(text, depth, ended) {
      const lines = text.split("\n");
      const out = [];
      let para = [];
      const flush = () => {
        if (para.length) {
          out.push(withInline(el("p"), para.join("\n"), 0));
          para = [];
        }
      };
      let i = 0;
      while (i < lines.length) {
        const line = lines[i];
        const f = fence(line);
        if (f) {
          flush();
          let end = fenceEnd(lines, i, f[2]);
          if (end < 0 && !ended) { // open: as typed until it closes
            out.push(el("p", "", lines.slice(i).join("\n")));
            return out;
          }
          if (end < 0) { // open when the answer ended: code to the end, without trailing blank lines
            end = lines.length;
            while (end > i + 1 && !lines[end - 1].trim()) {
              end--;
            }
          }
          const pre = el("pre", "code");
          pre.append(el("code", "", lines.slice(i + 1, end).map((l) => dedent(l, width(f[1]))).join("\n")));
          out.push(pre);
          i = end + 1;
          continue;
        }
        if (!line.trim()) {
          flush();
          i++;
          continue;
        }
        const h = HEADING_RE.exec(line);
        if (h) {
          flush();
          const p = el("p");
          p.append(withInline(el("strong"), h[1], 0));
          out.push(p);
          i++;
          continue;
        }
        const m = depth < DEEPEST && !RULE_RE.test(line) ? ITEM_RE.exec(line) : null;
        // A bulleted list, or a numbered one from 1, may start under a paragraph line.
        if (m && (!para.length || !ordered(m[2]) || parseInt(m[2], 10) === 1)) {
          flush();
          const [list, next] = items(lines, i, depth, ended);
          out.push(list);
          i = next;
          continue;
        }
        para.push(line.trim());
        i++;
      }
      flush();
      return out;
    }

    // items reads the list that starts at lines[i] and returns it with the index after it. An
    // item holds the lines indented to its text, a list marker indented past its own, and lines
    // that carry on its paragraph; a blank line ends the list unless an item of it follows.
    function items(lines, i, depth, ended) {
      const first = ITEM_RE.exec(lines[i]);
      const numbered = ordered(first[2]);
      const base = width(first[1]);
      const list = el(numbered ? "ol" : "ul");
      const start = parseInt(first[2], 10);
      if (numbered && start !== 1) {
        list.start = start;
      }
      while (i < lines.length) {
        const m = ITEM_RE.exec(lines[i]);
        if (!m || ordered(m[2]) !== numbered || width(m[1]) < base) {
          break;
        }
        const gap = width(m[3]);
        const col = width(m[1]) + m[2].length + (gap <= 4 ? gap : 1);
        const body = [m[4]];
        let blank = 0;
        for (i++; i < lines.length; i++) {
          const line = lines[i];
          if (!line.trim()) {
            blank++;
            continue;
          }
          const w = width(line);
          const sub = ITEM_RE.exec(line);
          const sibling = sub && ordered(sub[2]) === numbered && w < col;
          if (w >= col || (sub && w > base && !sibling)) {
            for (; blank > 0; blank--) {
              body.push("");
            }
            body.push(dedent(line, Math.min(w, col)));
            continue;
          }
          if (blank === 0 && !sub && !startsBlock(line)) {
            body.push(line.trim());
            continue;
          }
          break;
        }
        const li = el("li");
        const parts = blocks(body.join("\n"), depth + 1, ended);
        if (parts.length && parts[0].tagName === "P") { // the item's first paragraph sits in the item itself
          li.append(...parts.shift().childNodes);
        }
        li.append(...parts);
        list.append(li);
      }
      return [list, i];
    }

    // run is the length of the run of c at s[i].
    function run(s, i, c) {
      let j = i;
      while (s[j] === c) {
        j++;
      }
      return j - i;
    }

    // withInline appends s to target with its bold, italics, inline code and links, and returns
    // target.
    function withInline(target, s, depth) {
      target.append(...inline(s, depth));
      return target;
    }

    // inline reads bold, italics, inline code and links in s, and returns text and elements.
    function inline(s, depth) {
      const out = [];
      const text = (t) => {
        if (typeof out[out.length - 1] === "string") {
          out[out.length - 1] += t;
        } else {
          out.push(t);
        }
      };
      // Searches that found no end: a later search for the same end from further on finds none
      // either, so it is skipped. Keeps an answer full of unmatched marks quick to draw.
      const noEnd = {};
      const ended = (key, p) => key in noEnd && p >= noEnd[key];
      const codeEnd = (p, n) => {
        if (ended("`" + n, p)) {
          return -1;
        }
        for (let j = s.indexOf("`", p); j >= 0; j = s.indexOf("`", j)) {
          const r = run(s, j, "`");
          if (r === n) {
            return j;
          }
          j += r;
        }
        noEnd["`" + n] = p;
        return -1;
      };
      // emphasisEnd is where the run of d asterisks opened before p closes, or -1. A closing run
      // follows a character other than space; inline code in between is skipped.
      const emphasisEnd = (p, d) => {
        if (ended("*" + d, p)) {
          return -1;
        }
        for (let j = p; j < s.length; j++) {
          const c = s[j];
          if (c === "\\") {
            j++;
          } else if (c === "`") {
            const n = run(s, j, "`");
            const e = codeEnd(j + n, n);
            j = (e < 0 ? j + n : e + n) - 1;
          } else if (c === "*") {
            const r = run(s, j, "*");
            if (j > p && !/\s/.test(s[j - 1])) {
              if (d === 2 && r >= 2) {
                return j + r - 2;
              }
              if (d === 1 && r !== 2) {
                return j + r - 1;
              }
            }
            j += r - 1;
          }
        }
        noEnd["*" + d] = p;
        return -1;
      };
      let i = 0;
      while (i < s.length) {
        const c = s[i];
        if (c === "\\" && i + 1 < s.length && PUNCT.includes(s[i + 1])) {
          text(s[i + 1]);
          i += 2;
          continue;
        }
        if (c === "`") {
          const n = run(s, i, "`");
          const end = codeEnd(i + n, n);
          if (end < 0) {
            text(s.slice(i, i + n));
            i += n;
            continue;
          }
          let code = s.slice(i + n, end).replace(/\n/g, " ");
          if (code.length > 2 && code[0] === " " && code[code.length - 1] === " " && code.trim()) {
            code = code.slice(1, -1);
          }
          out.push(el("code", "", code));
          i = end + n;
          continue;
        }
        if (c === "*" && depth < DEEPEST) {
          const d = s[i + 1] === "*" ? 2 : 1;
          const opens = i + d < s.length && !/\s/.test(s[i + d]);
          const end = opens ? emphasisEnd(i + d, d) : -1;
          if (end >= 0) {
            out.push(withInline(el(d === 2 ? "strong" : "em"), s.slice(i + d, end), depth + 1));
            i = end + d;
          } else {
            text("*"); // the next asterisk may still open italics
            i++;
          }
          continue;
        }
        if ((c === "[" || (c === "!" && s[i + 1] === "[")) && depth < DEEPEST) {
          const m = LINK_RE.exec(s.slice(i, i + 2048));
          if (m) {
            for (const part of inline(m[1], depth + 1)) {
              if (typeof part === "string") {
                text(part);
              } else {
                out.push(part);
              }
            }
            if (m[2] && m[2] !== m[1]) {
              text(" (" + m[2] + ")");
            }
            i += m[0].length;
            continue;
          }
        }
        text(c);
        i++;
      }
      return out;
    }

    function num(n) {
      return Number(n).toLocaleString("en-CA");
    }

    function secs(ms) {
      return (ms / 1000).toFixed(2) + " s";
    }

    function errorOf(data) {
      if (data && data.error) {
        if (typeof data.error === "string") {
          return data.error;
        }
        if (typeof data.error.message === "string") {
          return data.error.message;
        }
      }
      return "";
    }

    // tooLong reports whether an error says the conversation no longer fits: the gateway's 413,
    // or an engine's context-length error, in its message, type or code.
    function tooLong(status, data) {
      if (status === 413) {
        return true;
      }
      const e = data && data.error;
      if (!e) {
        return false;
      }
      const words = typeof e === "string" ? e : [e.message, e.type, e.code].filter((v) => typeof v === "string").join(" ");
      return CONTEXT_RE.test(words);
    }

    // failed is the transcript line for an error the box or the gateway answered (status 0: inside
    // a stream): it leads with the box's name, and when the conversation no longer fits it says
    // how to go on.
    function failed(box, status, data) {
      const why = errorOf(data);
      let s = boxLabelName(box) + ": " + (CT.said(why) || why || "Something went wrong on this computer" + (status ? " (" + status + ")" : "") + ". Try again in a minute.");
      if (tooLong(status, data)) {
        s += (/[.!?]$/.test(s) ? "" : ".") + " Clear the conversation to start again.";
      }
      return s;
    }

    // ---- Commands (#38) ----

    const GROUP_ORDER = ["general", "network", "community", "conversation", "social"];
    const GROUP_TITLES = {
      general: "General",
      network: "Network",
      community: "Community",
      conversation: "Conversation",
      social: "Social",
    };
    const LINGO = [
      ["BRB", "Be right back"],
      ["BBL", "Be back later"],
      ["BBS", "Be back soon"],
      ["WB", "Welcome back"],
      ["GTG", "Got to go"],
      ["TTYL", "Talk to you later"],
      ["BTW", "By the way"],
      ["ROFL", "Rolling on the floor laughing"],
      ["LOL", "Laughing out loud"],
      ["IMO", "In my opinion"],
      ["IMHO", "In my humble opinion"],
      ["AFAIK", "As far as I know"],
      ["IDK", "I do not know"],
      ["TMI", "Too much information"],
    ];

    // callBox is the page's one box-API fetch: chat completions, image generation, speech and
    // transcription all go through it with the current key and cancellation signal.
    function callBox(api, path, init, signal) {
      const headers = Object.assign({ Authorization: "Bearer " + key }, init.headers || {});
      return fetch(api + path, Object.assign({}, init, { headers: headers, signal: signal, cache: "no-store" }));
    }

    // checkReady verifies a key and a compatible box and model exist for cap before calling the
    // box API, returning { box, model, routed } or null.
    function checkReady(p, cap) {
      if (!key) {
        needKey();
        return null;
      }
      if (!state.box && (!ON_SITE || state.boxes.length === 0)) {
        ui.keyNote.textContent = ON_SITE ? NOBODY : "This box lists no model yet.";
        return null;
      }
      const target = resolveTarget(cap);
      if (!target) {
        if (state.box && !state.model) {
          ui.keyNote.textContent = ON_SITE ? "Choose a box and a model first." : "This box lists no model yet.";
          return null;
        }
        ui.keyNote.textContent = "";
        note(p, "system", unsupportedMessage(cap));
        return null;
      }
      ui.keyNote.textContent = "";
      if (target.box.status === "paused") {
        note(p, "system", isolated(target.box.name) + pausedText(target.box) + ".");
        return null;
      }
      return target;
    }

    // COMMANDS is the single registry of slash commands. Each entry holds name, group, usage,
    // one-line help, handler and callsModel so later commands add one entry.
    const COMMANDS = [
      {
        name: "help",
        group: "general",
        usage: "/help [command]",
        help: "List commands by group and classic chat abbreviations.",
        callsModel: false,
        handler: runHelp,
      },
      {
        name: "image",
        group: "general",
        usage: "/image <prompt>",
        help: "Generate an image with the selected model.",
        callsModel: true,
        handler: runImage,
      },
      {
        name: "video",
        group: "general",
        usage: "/video <prompt>",
        help: "Generate a short video clip with an available video model.",
        callsModel: true,
        handler: runVideo,
      },
      {
        name: "speak",
        group: "general",
        usage: "/speak <text>",
        help: "Read text aloud with the selected audio model.",
        callsModel: true,
        handler: runSpeak,
      },
      {
        name: "council",
        group: "general",
        usage: "/council <prompt>",
        help: "Ask online chat boxes in parallel and synthesize a consensus answer (MoA).",
        callsModel: true,
        handler: runCouncil,
      },
      {
        name: "quorum",
        group: "general",
        usage: "/quorum <prompt>",
        help: "Consult multiple Hero Boxes in parallel (text or photos) for a verified consensus.",
        callsModel: true,
        handler: runCouncil,
      },
      {
        name: "verify",
        group: "general",
        usage: "/verify [focus]",
        help: "Peer-review the previous answer across independent Hero Boxes.",
        callsModel: true,
        handler: runVerifyCommand,
      },
      {
        name: "save",
        group: "general",
        usage: "/save",
        help: "Save this conversation as a portable JSON file on your device (API key omitted).",
        callsModel: false,
        handler: (p) => saveConversationJSON(p),
      },
      {
        name: "export",
        group: "general",
        usage: "/export [md|json]",
        help: "Export this conversation as Markdown (.md) or JSON (.json) with provenance.",
        callsModel: false,
        handler: (p, arg) => {
          if (String(arg || "").trim().toLowerCase() === "json") {
            saveConversationJSON(p);
          } else {
            exportConversationMarkdown(p);
          }
        },
      },
      {
        name: "load",
        group: "general",
        usage: "/load",
        help: "Load a saved conversation JSON file from your device to continue on any box.",
        callsModel: false,
        handler: () => {
          if (ui.loadChatFile) {
            ui.loadChatFile.click();
          }
        },
      },
      {
        name: "persona",
        group: "general",
        usage: "/persona [export|import]",
        help: "Open the portable persona exporter or import a .persona.json file.",
        callsModel: false,
        handler: (p, arg) => {
          if (String(arg || "").trim().toLowerCase() === "import") {
            if (ui.importPersonaFile) {
              ui.importPersonaFile.click();
            }
          } else {
            openPersonaEditor(p);
          }
        },
      },
    ];

    function findCommand(name) {
      const want = name.toLowerCase();
      return COMMANDS.find((c) => c.name === want) || null;
    }

    function editDistance(a, b) {
      const dp = Array.from({ length: a.length + 1 }, (_, i) => i);
      for (let j = 1; j <= b.length; j++) {
        let prev = dp[0];
        dp[0] = j;
        for (let i = 1; i <= a.length; i++) {
          const tmp = dp[i];
          const cost = a[i - 1] === b[j - 1] ? 0 : 1;
          dp[i] = Math.min(dp[i] + 1, dp[i - 1] + 1, prev + cost);
          prev = tmp;
        }
      }
      return dp[a.length];
    }

    function closestCommand(name) {
      const target = name.toLowerCase();
      let best = COMMANDS[0];
      let bestDist = Infinity;
      for (const c of COMMANDS) {
        const d = editDistance(target, c.name);
        if (d < bestDist) {
          bestDist = d;
          best = c;
        }
      }
      return best;
    }

    function runHelp(p, arg) {
      const out = cmdLine(p);
      const topic = arg.replace(/^\/+/, "").split(/\s+/)[0].toLowerCase();
      if (topic) {
        const cmd = findCommand(topic);
        if (!cmd) {
          const best = closestCommand(topic);
          render(out, "Unknown command: /" + topic + ". Closest command: /" + best.name + ". Type /help to list all commands.", true);
          return;
        }
        const detail = cmd.usage + " (" + (GROUP_TITLES[cmd.group] || cmd.group) + ")\n" +
          cmd.help + "\n" + (cmd.callsModel ? "Calls the model." : "Local command: calls no model.");
        render(out, detail, true);
        return;
      }

      const intro = el("p", "", "Commands start with /. Start a line with // to send a message that begins with /.");
      out.append(intro);

      const groups = new Map();
      for (const g of GROUP_ORDER) {
        groups.set(g, []);
      }
      for (const c of COMMANDS) {
        if (!groups.has(c.group)) {
          groups.set(c.group, []);
        }
        groups.get(c.group).push(c);
      }
      for (const [g, list] of groups.entries()) {
        if (!list.length) {
          continue;
        }
        out.append(el("p", "cmd-heading", GROUP_TITLES[g] || g));
        const ul = el("ul", "cmd-list-out");
        for (const c of list) {
          const li = el("li");
          li.append(el("code", "", c.usage), " ", c.help);
          ul.append(li);
        }
        out.append(ul);
      }

      out.append(el("p", "cmd-heading", "Classic chat abbreviations"));
      const dl = el("dl", "cmd-glossary");
      for (const [abbr, meaning] of LINGO) {
        dl.append(el("dt", "", abbr), el("dd", "", meaning));
      }
      out.append(dl);
    }

    const cmdState = { open: false, items: [], active: -1 };

    function closeAutocomplete() {
      if (!cmdState.open && ui.cmdList.hidden) {
        return;
      }
      cmdState.open = false;
      cmdState.items = [];
      cmdState.active = -1;
      ui.cmdList.hidden = true;
      ui.cmdList.replaceChildren();
      ui.message.setAttribute("aria-expanded", "false");
      ui.message.removeAttribute("aria-activedescendant");
      setText(ui.cmdAnnounce, "");
    }

    function setAutocompleteActive(index) {
      if (!cmdState.items.length) {
        return;
      }
      const n = cmdState.items.length;
      cmdState.active = ((index % n) + n) % n;
      const opts = ui.cmdList.querySelectorAll('[role="option"]');
      for (let i = 0; i < opts.length; i++) {
        opts[i].setAttribute("aria-selected", i === cmdState.active ? "true" : "false");
      }
      const activeItem = cmdState.items[cmdState.active];
      const activeEl = opts[cmdState.active];
      if (activeEl) {
        ui.message.setAttribute("aria-activedescendant", activeEl.id);
        activeEl.scrollIntoView({ block: "nearest" });
      }
      setText(ui.cmdAnnounce, "/" + activeItem.name + ": " + activeItem.help + " (" + (cmdState.active + 1) + " of " + n + ")");
    }

    function chooseAutocomplete(index) {
      const item = cmdState.items[index];
      if (!item) {
        return;
      }
      ui.message.value = "/" + item.name;
      closeAutocomplete();
      ui.message.focus();
      const end = ui.message.value.length;
      ui.message.setSelectionRange(end, end);
    }

    function updateAutocomplete() {
      const val = ui.message.value;
      if (!/^\/[A-Za-z0-9_-]*$/.test(val)) {
        closeAutocomplete();
        return;
      }
      const prefix = val.slice(1).toLowerCase();
      const matches = COMMANDS.filter((c) => c.name.startsWith(prefix));
      if (!matches.length) {
        closeAutocomplete();
        return;
      }
      cmdState.items = matches;
      cmdState.open = true;
      ui.cmdList.replaceChildren(...matches.map((c, i) => {
        const opt = el("div", "cmd-opt");
        opt.id = "cmd-opt-" + c.name;
        opt.setAttribute("role", "option");
        opt.setAttribute("aria-selected", "false");
        opt.append(el("span", "cmd-opt-name", "/" + c.name), el("span", "cmd-opt-help", c.help));
        opt.addEventListener("mousedown", (e) => {
          e.preventDefault();
          chooseAutocomplete(i);
        });
        return opt;
      }));
      ui.cmdList.hidden = false;
      ui.message.setAttribute("aria-expanded", "true");
      setAutocompleteActive(0);
    }

    // ---- Sending ----

    function armStopGuard() {
      clearTimeout(state.stopGuardTimer);
      state.stopGuard = true;
      state.stopGuardTimer = setTimeout(() => {
        clearStopGuard();
      }, 250);
    }

    function clearStopGuard() {
      clearTimeout(state.stopGuardTimer);
      state.stopGuardTimer = 0;
      if (state.stopGuard) {
        state.stopGuard = false;
        showButtons();
      }
    }

    function showButtons() {
      const busy = state.busy !== null;
      const rec = state.recorder !== null;
      const inGroup = !!state.preset.isGroup;
      const inVoice = state.interactionMode === "voice" && !inGroup;
      ui.send.hidden = busy || inVoice;
      const paused = state.box !== null && state.box.status === "paused"; // a room's own messages still go out
      ui.send.disabled = busy || rec || (inGroup ? !state.room.code : paused);
      ui.askAI.hidden = !inGroup || busy;
      ui.askAI.disabled = busy || rec || paused || !state.room.code;
      ui.stop.hidden = !busy || inVoice;
      ui.stop.disabled = !busy || state.stopGuard;
      if (ui.chatModeVoice) {
        ui.chatModeVoice.hidden = inGroup;
      }
      if (ui.imagePick) {
        ui.imagePick.disabled = busy || rec || inGroup;
      }
      if (ui.modeImage) {
        ui.modeImage.disabled = busy || rec || inGroup;
      }
      if (ui.modeVideo) {
        ui.modeVideo.disabled = busy || rec || inGroup;
      }
      ui.mic.disabled = busy && !rec;
      if (ui.audioPick) {
        ui.audioPick.disabled = busy || rec;
      }
      if (ui.personaGenerate) {
        ui.personaGenerate.disabled = busy || rec;
      }
      if (ui.personaContinue) {
        ui.personaContinue.disabled = busy || rec;
      }
      ui.clear.disabled = busy && state.busy.preset === state.preset;
      for (const b of ui.transcript.querySelectorAll(".cutoff button, .answer-actions button, .retry-bar button")) {
        b.disabled = busy || rec; // the page sends one request at a time
      }
      updateVoiceStage();
    }

    // estimatedProgress advances a smooth asymptotic fallback progress fill (5%..92%) when a media
    // backend does not stream step events; real server step/progress events override it immediately.
    function estimatedProgress(elapsed, estSec) {
      const tau = estSec > 0 ? estSec : 18;
      return Math.min(92, Math.max(5, Math.round(92 * (1 - Math.exp(-Math.max(0, elapsed) / tau)))));
    }

    // startWaiting shows a live elapsed timer, queue status and optional progress bar while a box
    // is working or queued.
    function startWaiting(p, baseLabel, box, withProgress, estSeconds) {
      const estSec = estSeconds > 0 ? estSeconds : 18;
      let wrap = null;
      let elNode;
      let bar = null;
      if (withProgress) {
        wrap = el("div", "progress-wrap");
        elNode = el("p", "meta", baseLabel);
        bar = el("progress", "media-progress");
        bar.max = 100;
        bar.value = 5;
        bar.setAttribute("aria-label", "Image generation progress");
        wrap.append(elNode, bar);
        convos[p.id].el.append(wrap);
        scrollDown(true);
      } else {
        elNode = note(p, "meta", baseLabel);
      }
      const started = performance.now();
      let staticMode = false;
      let stepNow = -1;
      let stepTotal = 0;
      let stage = "";
      let asking = false;
      const draw = () => {
        if (staticMode) {
          return;
        }
        const elapsed = Math.floor((performance.now() - started) / 1000);
        const suffix = elapsed > 0 ? " · " + elapsed + " s" : "";
        if (asking) {
          setText(elNode, baseLabel + " · asking again" + suffix);
          return;
        }
        if (stage === "decoding") {
          setText(elNode, "Decoding image on " + boxLabelName(box) + suffix);
          return;
        }
        if (stepTotal > 0 && stepNow >= 0) {
          const pct = Math.min(100, Math.round((stepNow / stepTotal) * 100));
          setText(elNode, baseLabel + " · step " + stepNow + " of " + stepTotal + " (" + pct + "%)" + suffix);
          return;
        }
        if (bar) {
          bar.max = 100;
          bar.value = estimatedProgress(elapsed, estSec);
        }
        const cur = state.box && box && state.box.name === box.name ? state.box : null;
        if (cur && cur.slots > 0 && cur.in_flight >= cur.slots && cur.queue > 0) {
          setText(elNode, "Waiting in line on " + boxLabelName(box) + " (" + cur.queue + " waiting)" + (elapsed > 0 ? " · " + elapsed + " s" : ""));
          return;
        }
        setText(elNode, baseLabel + suffix);
      };
      const timer = setInterval(draw, 1000);
      return {
        setStatic: (text) => {
          staticMode = true;
          setText(elNode, text);
        },
        setProgress: (step, total, nextStage) => {
          staticMode = false;
          stepNow = Math.max(0, step);
          stepTotal = total;
          stage = nextStage || "";
          if (bar && total > 0) {
            bar.max = total;
            bar.value = Math.min(total, stepNow);
          }
          draw();
        },
        // setAsking says on the line that the page asks again after a read that failed, or that it no
        // longer has to.
        setAsking: (on) => {
          if (asking !== on) {
            asking = on;
            draw();
          }
        },
        stop: () => {
          clearInterval(timer);
          if (wrap) {
            wrap.remove();
          } else {
            elNode.remove();
          }
        },
      };
    }

    // addRetry offers a one-click Try again button after a transient contention error (429/503) or a
    // hands-free turn that took too long. In voice mode the new try is a hands-free turn again.
    function addRetry(p, fn) {
      const bar = el("div", "retry-bar");
      const btn = el("button", "btn sm", "Try again");
      btn.type = "button";
      btn.addEventListener("click", () => {
        bar.remove();
        if (state.interactionMode === "voice" && p === state.preset && !p.isGroup) {
          stopActiveAudio();
          state.voiceLoop.active = true;
        }
        fn();
      });
      bar.append(btn);
      convos[p.id].el.append(bar);
      scrollDown(false);
    }

    function clearRetries(convo) {
      for (const bar of convo.el.querySelectorAll(".retry-bar")) {
        bar.remove();
      }
    }

    function base64ToBlob(b64, mime) {
      const raw = atob(b64);
      const bytes = new Uint8Array(raw.length);
      for (let i = 0; i < raw.length; i++) {
        bytes[i] = raw.charCodeAt(i);
      }
      return new Blob([bytes], { type: mime });
    }

    function imageExt(mime) {
      if (mime.includes("jpeg")) {
        return "jpg";
      }
      if (mime.includes("webp")) {
        return "webp";
      }
      return "png";
    }

    function audioExt(mime) {
      if (mime.includes("wav")) {
        return "wav";
      }
      if (mime.includes("ogg")) {
        return "ogg";
      }
      if (mime.includes("flac")) {
        return "flac";
      }
      return "mp3";
    }

    async function readError(res, box) {
      let data = null;
      try {
        data = await res.json();
      } catch (e) {
        data = null;
      }
      if (isSessionEnded(res.status, data)) {
        forgetSessionEnded();
      } else if (res.status === 401) {
        forgetKey("We do not know this key. Paste another one.");
      }
      return failed(box, res.status, data);
    }

    // resolvedBox looks up the concrete Hero Box named by X-CT-Box when routing through /v1.
    function resolvedBox(name, fallbackBox) {
      if (!name) {
        return fallbackBox;
      }
      const found = state.boxes.find((b) => b && b.name === name);
      if (found) {
        return cardToBox(found, String(found.api_base || ""));
      }
      if (fallbackBox && fallbackBox.name === name) {
        return fallbackBox;
      }
      return { name: name, display_name: "" }; // bidi: empty string
    }

    // mediaCredit returns a <figcaption class="media-credit"> recognizing the community compute
    // provider, model, generation time and gateway behind a generated media artifact.
    function mediaCredit(box, model, elapsed) {
      const cap = el("figcaption", "media-credit");
      const head = el("span", "media-credit-head", "Powered by Community Compute · " + state.gatewayName);
      const detail = el("span", "media-credit-detail");
      const provider = box.display_name ? [{ iso: box.display_name }, " (", { iso: box.name }, ")"] : [{ iso: box.name }];
      const parts = ["Provider: "].concat(provider);
      if (model) {
        parts.push(" · Model: ", { iso: model });
      }
      if (elapsed) {
        parts.push(" · Time: ", elapsed);
      }
      setParts(detail, parts);
      cap.append(head, detail);
      return cap;
    }

    // runImage calls POST /v1/images/generations and displays returned images from blob: URLs.
    // It resolves to true when an image was made. opts.retry is what Try again runs, when given.
    async function runImage(p, prompt, opts) {
      if (!prompt) {
        render(cmdLine(p), "Usage: /image <prompt>", true);
        return false;
      }
      const target = checkReady(p, "images");
      if (!target) {
        endVoiceTurn(p, "failed", "The image could not be made.");
        return false;
      }
      const box = target.box;
      const model = target.model;
      let creditBox = box;
      let creditModel = model;
      const convo = convos[p.id];
      clearRetries(convo);
      if (!(opts && opts.skipUserLine)) {
        line(p, "You", "you").textContent = "/image " + prompt;
      }
      scrollDown(true);
      voiceWorking(p, "Making your image...");
      const waiting = startWaiting(p, "Generating image on " + boxLabelName(box), box, true);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      const limit = voiceLimit(p, ctl, VOICE_IMAGE_WAIT_MS);
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const t0 = performance.now();
      let failure = "";
      let failStatus = 0;
      const blobs = [];
      try {
        const res = await callBox(box.api, "/images/generations", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ model: model, prompt: prompt, n: 1, response_format: "b64_json", stream: true }),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          creditBox = resolvedBox(hBox, box);
        }
        if (hModel) {
          creditModel = hModel;
        }
        if (!res.ok) {
          failStatus = res.status;
          failure = await readError(res, creditBox);
        } else {
          const ct = (res.headers.get("Content-Type") || "").toLowerCase();
          if (ct.includes("text/event-stream")) {
            await readStream(res, (obj) => {
              limit.start();
              if (obj.communitytokens) {
                if (obj.communitytokens.node) {
                  creditBox = resolvedBox(obj.communitytokens.node, creditBox);
                }
                if (obj.communitytokens.model) {
                  creditModel = obj.communitytokens.model;
                }
              }
              if (obj.error) {
                failure = failed(creditBox, 0, obj);
                return;
              }
              if (typeof obj.step === "number" && typeof obj.total_steps === "number" && obj.total_steps > 0) {
                waiting.setProgress(obj.step, obj.total_steps, typeof obj.stage === "string" ? obj.stage : "");
              } else if (typeof obj.progress === "number" && Number.isFinite(obj.progress)) {
                waiting.setProgress(Math.round(obj.progress * 100), 100, typeof obj.stage === "string" ? obj.stage : "");
              }
              if (obj.type === "image_generation.completed" && typeof obj.b64_json === "string" && obj.b64_json) {
                blobs.push({ blob: base64ToBlob(obj.b64_json, "image/png"), ext: "png" });
              } else if (Array.isArray(obj.data)) {
                for (const item of obj.data) {
                  if (item && typeof item.b64_json === "string" && item.b64_json) {
                    blobs.push({ blob: base64ToBlob(item.b64_json, "image/png"), ext: "png" });
                  }
                }
              }
            });
            if (!failure && !blobs.length) {
              failure = boxLabelName(creditBox) + ": no inline image data returned.";
            }
          } else if (ct.startsWith("image/png") || ct.startsWith("image/jpeg") || ct.startsWith("image/webp")) {
            const b = await res.blob();
            blobs.push({ blob: b, ext: imageExt(ct) });
          } else {
            const data = await res.json();
            if (data && data.communitytokens) {
              if (data.communitytokens.node) {
                creditBox = resolvedBox(data.communitytokens.node, creditBox);
              }
              if (data.communitytokens.model) {
                creditModel = data.communitytokens.model;
              }
            }
            const items = data && Array.isArray(data.data) ? data.data : [];
            for (const item of items) {
              if (item && typeof item.b64_json === "string" && item.b64_json) {
                blobs.push({ blob: base64ToBlob(item.b64_json, "image/png"), ext: "png" });
              }
            }
            if (!blobs.length) {
              failure = boxLabelName(creditBox) + ": no inline image data returned.";
            }
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      limit.end();
      if (limit.passed) {
        failure = boxLabelName(creditBox) + ": the image took too long.";
      }
      const stopped = ctl.signal.aborted && !limit.passed;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      const made = !stopped && !failure;
      if (stopped) {
        note(p, "meta", "Stopped.");
      } else if (failure) {
        note(p, "system", failure);
        if (failStatus === 429 || failStatus === 503 || limit.passed) {
          addRetry(p, (opts && opts.retry) || (() => runImage(p, prompt, opts)));
        }
      } else {
        const elapsed = secs(performance.now() - t0);
        const target = line(p, p.name, "media");
        const gallery = el("div", "media-gallery");
        blobs.forEach((item, idx) => {
          const url = trackURL(convo, item.blob);
          const fig = el("figure", "media-figure");
          const img = el("img", "media-img");
          img.src = url;
          img.alt = "Generated image " + (idx + 1);
          img.addEventListener("load", () => scrollDown(true));
          const actions = el("div", "media-actions");
          const save = el("a", "btn sm", "Save");
          save.href = url;
          save.download = "image-" + (idx + 1) + "." + item.ext;
          actions.append(save);
          fig.append(img, mediaCredit(creditBox, creditModel, elapsed), actions);
          gallery.append(fig);
        });
        target.append(gallery);
        const count = blobs.length === 1 ? "1 image" : blobs.length + " images";
        note(p, "meta", "Generated " + count + " in " + elapsed);
        scrollDown(true);
      }
      let mountEl = null;
      if (made && voiceTurnOn(p)) {
        mountEl = el("div", "answer-actions"); // the clip's player goes here, under the image
        convo.el.append(mountEl);
      }
      endVoiceTurn(p, stopped ? "stopped" : (made ? "done" : "failed"), made ? "Your image is ready." : (limit.passed ? "The image took too long." : "The image could not be made."), mountEl);
      scrollDown(false);
      statusPoller.now();
      return made;
    }

    function videoExt(ct) {
      if (ct.includes("webm")) {
        return "webm";
      }
      if (ct.includes("quicktime")) {
        return "mov";
      }
      return "mp4";
    }

    function waitAbortable(ms, signal) {
      return new Promise((resolve) => {
        if (signal.aborted) {
          resolve();
          return;
        }
        const t = setTimeout(resolve, ms);
        signal.addEventListener("abort", () => {
          clearTimeout(t);
          resolve();
        }, { once: true });
      });
    }

    // readJob reads a video job's status or file with read, and resolves to the response and, for a 2xx,
    // what read made of it. The job runs on while the gateway starts again or its box is away or busy, so
    // the page asks again after a lost connection and after the statuses in again, for up to 2 minutes from
    // the first of them. asking hears when that begins and when it ends.
    async function readJob(api, path, again, read, asking, signal) {
      let until = 0;
      for (;;) {
        let res = null;
        let body = null;
        let lost = null;
        try {
          res = await callBox(api, "/videos/" + path, { method: "GET" }, signal);
          if (res.ok) {
            body = await read(res);
          }
        } catch (e) {
          lost = e;
        }
        const now = performance.now();
        until = until || now + 120000;
        if ((lost === null && !again.includes(res.status)) || signal.aborted || now >= until) {
          asking(false);
          if (lost !== null) {
            throw lost;
          }
          return { res: res, body: body };
        }
        asking(true);
        const wait = lost === null ? Number.parseInt(res.headers.get("Retry-After") || "", 10) : 0;
        await waitAbortable(Math.min(Math.max(wait || 0, 2), 60) * 1000, signal);
      }
    }

    // runVideo calls POST /v1/videos and handles both synchronous video/* responses and
    // OpenAI/ComfyUI async job polling (GET /v1/videos/{id} -> GET /v1/videos/{id}/content). It resolves to
    // true when a clip was made.
    async function runVideo(p, prompt, opts) {
      if (!prompt) {
        render(cmdLine(p), "Usage: /video <prompt>", true);
        return false;
      }
      const target = checkReady(p, "videos");
      if (!target) {
        endVoiceTurn(p, "failed", "The video could not be made.");
        return false;
      }
      const box = target.box;
      const model = target.model;
      let creditBox = box;
      let creditModel = model;
      const convo = convos[p.id];
      clearRetries(convo);
      if (!(opts && opts.skipUserLine)) {
        line(p, "You", "you").textContent = "/video " + prompt;
      }
      scrollDown(true);
      voiceWorking(p, "Making your video...");
      const waiting = startWaiting(p, "Generating video on " + boxLabelName(box), box, true, 120);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const t0 = performance.now();
      let failure = "";
      let failStatus = 0;
      let clip = null;
      try {
        const res = await callBox(box.api, "/videos", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ model: model, prompt: prompt }),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          creditBox = resolvedBox(hBox, box);
        }
        if (hModel) {
          creditModel = hModel;
        }
        if (!res.ok) {
          failStatus = res.status;
          failure = await readError(res, creditBox);
        } else {
          const ct = (res.headers.get("Content-Type") || "").toLowerCase();
          if (ct.startsWith("video/") || ct.startsWith("application/octet-stream")) {
            clip = { blob: await res.blob(), ext: videoExt(ct) };
          } else {
            const data = await res.json();
            if (data && data.communitytokens) {
              if (data.communitytokens.node) {
                creditBox = resolvedBox(data.communitytokens.node, creditBox);
              }
              if (data.communitytokens.model) {
                creditModel = data.communitytokens.model;
              }
            }
            const inline = (data && typeof data.b64_json === "string" && data.b64_json) ||
              (data && Array.isArray(data.data) && data.data[0] && typeof data.data[0].b64_json === "string" ? data.data[0].b64_json : "");
            if (inline) {
              clip = { blob: base64ToBlob(inline, "video/mp4"), ext: "mp4" };
            } else if (data && typeof data.id === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(data.id)) {
              const jobId = data.id;
              let jobStatus = String(data.status || "queued").toLowerCase();
              while (!ctl.signal.aborted && jobStatus !== "completed" && jobStatus !== "succeeded") {
                if (jobStatus === "failed" || jobStatus === "cancelled" || jobStatus === "canceled") {
                  failure = boxLabelName(creditBox) + ": video job " + jobStatus + ".";
                  break;
                }
                await waitAbortable(2000, ctl.signal);
                if (ctl.signal.aborted) {
                  break;
                }
                const poll = await readJob(box.api, encodeURIComponent(jobId), [429, 502, 503, 504], (r) => r.text(), waiting.setAsking, ctl.signal);
                if (!poll.res.ok) {
                  failStatus = poll.res.status;
                  failure = await readError(poll.res, creditBox);
                  break;
                }
                const info = JSON.parse(poll.body);
                jobStatus = String((info && info.status) || "").toLowerCase();
                if (info && typeof info.progress === "number" && Number.isFinite(info.progress)) {
                  const pct = info.progress <= 1 ? Math.round(info.progress * 100) : Math.round(info.progress);
                  waiting.setProgress(pct, 100, jobStatus);
                }
              }
              if (!failure && !ctl.signal.aborted) {
                // A 502 or a 504 says that the box could not give the file, so it ends the wait.
                const dl = await readJob(box.api, encodeURIComponent(jobId) + "/content", [429, 503], (r) => r.blob(), waiting.setAsking, ctl.signal);
                if (!dl.res.ok) {
                  failStatus = dl.res.status;
                  failure = await readError(dl.res, creditBox);
                } else {
                  const dlCT = (dl.res.headers.get("Content-Type") || "").toLowerCase();
                  clip = { blob: dl.body, ext: videoExt(dlCT) };
                }
              }
            } else {
              failure = boxLabelName(creditBox) + ": no video data or job id returned.";
            }
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      const stopped = ctl.signal.aborted;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      const made = !stopped && !failure && clip !== null;
      if (stopped) {
        note(p, "meta", "Stopped.");
      } else if (failure) {
        note(p, "system", failure);
        if (failStatus === 429 || failStatus === 503) {
          addRetry(p, (opts && opts.retry) || (() => runVideo(p, prompt, opts)));
        }
      } else if (clip) {
        const elapsed = secs(performance.now() - t0);
        const out = line(p, p.name, "media");
        const url = trackURL(convo, clip.blob);
        const fig = el("figure", "media-figure");
        const vid = el("video", "media-video");
        vid.controls = true;
        vid.playsInline = true;
        vid.src = url;
        vid.addEventListener("loadedmetadata", () => scrollDown(true));
        const actions = el("div", "media-actions");
        const save = el("a", "btn sm", "Save");
        save.href = url;
        save.download = "video." + clip.ext;
        actions.append(save);
        fig.append(vid, mediaCredit(creditBox, creditModel, elapsed), actions);
        out.append(fig);
        note(p, "meta", "Generated video in " + elapsed);
        scrollDown(true);
      }
      let mountEl = null;
      if (made && voiceTurnOn(p)) {
        mountEl = el("div", "answer-actions"); // the clip's player goes here, under the video
        convo.el.append(mountEl);
      }
      endVoiceTurn(p, stopped ? "stopped" : (made ? "done" : "failed"), made ? "Your video is ready." : "The video could not be made.", mountEl);
      scrollDown(false);
      statusPoller.now();
      return made;
    }

    function onlineChatCandidates() {
      const candidates = [];
      for (const c of state.boxes) {
        if (!c || c.status !== "online" || !boxSupports(c, "chat") || !c.api_base) {
          continue;
        }
        const model = chatModelOf(c);
        if (model) {
          candidates.push({
            name: c.name,
            display: isolated(c.display_name) || c.name,
            api: String(c.api_base),
            model: model.name,
            ctx: typeof model.context_length === "number" ? model.context_length : 0,
            busy: Boolean(c.slots > 0 && c.in_flight >= c.slots),
          });
        }
      }
      if (!candidates.length && state.box && !state.box.isPool && state.box.status === "online" && state.box.api && state.model && boxSupports(state.box, "chat")) {
        candidates.push({
          name: state.box.name,
          display: isolated(state.box.display_name) || state.box.name,
          api: state.box.api,
          model: state.model,
          ctx: state.box.contexts.get(state.model) || 0,
          busy: Boolean(state.box.slots > 0 && state.box.in_flight >= state.box.slots),
        });
      }
      return candidates;
    }

    // freeFirst puts the boxes with a free slot first, and leaves the full ones out when at least
    // 3 are free.
    function freeFirst(candidates) {
      const free = candidates.filter((b) => !b.busy);
      return free.length >= 3 ? free : free.concat(candidates.filter((b) => b.busy));
    }

    // inPoolOrder puts the boxes in the order the gateway draws for the pool's next call, best boxes
    // first more often (ADR 0058), with the model it names for each. A box it leaves out takes no call
    // from this key now. Without an answer in PANEL_ORDER_WAIT_MS the boxes come back in the order
    // own, the page's.
    async function inPoolOrder(boxes, withImages, own) {
      const url = "/api/pool/order?kind=chat" + (withImages ? "&images=1" : "");
      const r = await Promise.race([
        getJSON(url, undefined, key).catch(() => null),
        new Promise((done) => setTimeout(done, PANEL_ORDER_WAIT_MS, null)),
      ]);
      const named = r && r.ok && r.data && Array.isArray(r.data.boxes) ? r.data.boxes : [];
      const out = [];
      for (const n of named) {
        const b = boxes.find((x) => n && x.name === n.box);
        if (!b || typeof n.model !== "string" || !n.model) {
          continue;
        }
        const card = state.boxes.find((c) => c && c.name === b.name);
        const model = card && Array.isArray(card.models) ? card.models.find((m) => m && m.name === n.model) : null;
        out.push(Object.assign({}, b, { model: n.model, ctx: model && typeof model.context_length === "number" ? model.context_length : b.ctx }));
      }
      return out.length ? out : own;
    }

    // askPanel runs ask(box, signal) on every box at once and resolves to the replies, quickest
    // first, and the boxes left behind, whose calls it ends. ask resolves to a reply, or to null
    // when the box gave none. The constants PANEL_* set how long it waits; stop ends it at once.
    function askPanel(boxes, stop, ask) {
      return new Promise((resolve) => {
        const replies = [];
        const open = new Map(); // box: the AbortController of its call
        const timers = [];
        let ended = false;
        let late = false; // PANEL_WAIT_MS has passed
        let grace = false;
        const end = () => {
          if (ended) {
            return;
          }
          ended = true;
          timers.forEach(clearTimeout);
          stop.removeEventListener("abort", end);
          const left = Array.from(open.keys());
          for (const ctl of open.values()) {
            ctl.abort();
          }
          resolve({ replies: replies, late: left });
        };
        const check = () => {
          if (open.size === 0 || (late && replies.length > 0)) {
            end();
          } else if (!grace && replies.length >= Math.min(PANEL_ENOUGH, boxes.length)) {
            grace = true;
            timers.push(setTimeout(end, PANEL_GRACE_MS));
          }
        };
        stop.addEventListener("abort", end);
        timers.push(setTimeout(() => {
          late = true;
          check();
        }, PANEL_WAIT_MS), setTimeout(end, PANEL_LAST_WAIT_MS));
        if (stop.aborted) { // stopped while the page was choosing the boxes
          end();
          return;
        }
        for (const b of boxes) {
          open.set(b, new AbortController());
        }
        for (const [b, ctl] of Array.from(open)) {
          ask(b, ctl.signal).catch(() => null).then((reply) => {
            if (ended) {
              return;
            }
            open.delete(b);
            if (reply) {
              replies.push(reply);
            }
            check();
          });
        }
      });
    }

    function lateNote(late) {
      return "Too slow, left out: " + late.map((b) => b.name).join(", ") + ".";
    }

    // consensusBoxes lists the boxes to ask for the consensus, quickest reply first, with those
    // whose context is too small for the replies left out. A box whose card gives no context
    // stays in. When every context is too small, those with the largest are the ones to try.
    function consensusBoxes(replies, promptLength) {
      const need = Math.ceil(promptLength / 3) + workflowMaxTokens(2048); // about 3 characters a token, on the safe side
      const boxes = replies.map((r) => r.box);
      const fit = boxes.filter((b) => !b.ctx || b.ctx >= need);
      return (fit.length ? fit : boxes.sort((a, b) => b.ctx - a.ctx)).slice(0, SYNTHESIS_TRIES);
    }

    // workflowMaxTokens picks a generous token cap for quorum and peer-review calls so
    // reasoning/thinking models finish thinking and still emit final content, while respecting
    // any lower gateway max_tokens cap.
    function workflowMaxTokens(desired) {
      const cap = state.maxTokens > 0 ? state.maxTokens : desired;
      return Math.min(desired, cap);
    }

    // extractMessageText extracts assistant text from a non-streaming completion, stripping inline
    // <think> blocks when final content exists and falling back to reasoning_content/reasoning if
    // a thinking model hit max_tokens before emitting final content.
    function extractMessageText(msg) {
      if (!msg || typeof msg !== "object") {
        return "";
      }
      const content = typeof msg.content === "string" ? msg.content.trim() : "";
      if (content) {
        const stripped = content.replace(/<think>[\s\S]*?<\/think>/gi, "").trim();
        if (stripped) {
          return stripped;
        }
      }
      const reasoning = typeof msg.reasoning_content === "string"
        ? msg.reasoning_content.trim()
        : (typeof msg.reasoning === "string" ? msg.reasoning.trim() : "");
      return reasoning || content;
    }

    function showChainPill(p, steps) {
      const parts = [];
      if (state.lastVoiceBox) {
        parts.push({ iso: state.lastVoiceBox }, " (voice) -> ");
        state.lastVoiceBox = "";
      }
      for (let i = 0; i < steps.length; i++) {
        if (i > 0) {
          parts.push(" -> ");
        }
        if (typeof steps[i] === "string") {
          parts.push(steps[i]);
        } else {
          parts.push(steps[i]);
        }
      }
      if (!parts.length) {
        return;
      }
      const pill = el("p", "chain-pill");
      setParts(pill, ["Chain: "].concat(parts));
      convos[p.id].el.append(pill);
      scrollDown(false);
    }

    function makeUserContent(promptText, images) {
      if (Array.isArray(images) && images.length > 0) {
        const parts = [{ type: "text", text: promptText }];
        for (const img of images) {
          if (img && img.dataUrl) {
            parts.push({ type: "image_url", image_url: { url: img.dataUrl } });
          }
        }
        return parts;
      }
      return promptText;
    }

    // runCouncil fans out a prompt (text or attached photos) concurrently across online chat boxes
    // (Mixture-of-Agents / Multimodal Quorum), synthesizes a consensus answer, and places each
    // peer box's perspective in a collapsible drawer. askPanel sets how long it waits for them. The
    // consensus goes to the box that replied first, then to the next when that one gives nothing.
    async function runCouncil(p, arg, rawLine, images, opts) {
      const prompt = (arg || "").trim();
      const attached = Array.isArray(images) ? images : [];
      if (!prompt && attached.length === 0) {
        note(p, "system", "Usage: /quorum <prompt>");
        return;
      }
      const effectivePrompt = prompt || "Describe and verify the contents of this photo.";
      if (!key) {
        needKey();
        endVoiceTurn(p, "failed", "An API key is needed first.");
        return;
      }
      if (state.busy || state.recorder) {
        return;
      }
      const candidates = onlineChatCandidates();
      if (!candidates.length) {
        note(p, "system", "The computers that chat are all offline now, and /council needs them. Try again later.");
        endVoiceTurn(p, "failed", "The chat boxes are all offline.");
        return;
      }
      const convo = convos[p.id];
      clearRetries(convo);
      if (!(opts && opts.skipUserLine)) {
        const label = rawLine && rawLine.startsWith("/") ? rawLine : ("/quorum " + effectivePrompt);
        line(p, "You", "you").textContent = label;
      }
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const panel = freeFirst(await inPoolOrder(candidates, attached.length > 0, candidates)).slice(0, PANEL_SIZE);
      note(p, "meta", "Asking " + panel.length + (panel.length === 1 ? " box" : " boxes") + " at the same time (" + panel.map((b) => b.name).join(", ") + ")...");
      voiceWorking(p, "Asking " + panel.length + (panel.length === 1 ? " box..." : " boxes..."));
      const waiting = startWaiting(p, "Asking " + panel.map((b) => b.name).join(", "), state.box);
      const t0 = performance.now();
      let ending = "done"; // how the turn ends in hands-free voice, and what the page says
      let words = "";
      let actionsEl = null;

      const userContent = makeUserContent(effectivePrompt, attached);
      const asked = await askPanel(panel, ctl.signal, async (b, signal) => {
        const bt0 = performance.now();
        try {
          const res = await callBox(b.api, "/chat/completions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              model: b.model,
              messages: [
                { role: "system", content: "You are one node in a distributed community AI quorum. Give a concise, high-signal answer and flag anything uncertain." },
                { role: "user", content: userContent },
              ],
              max_tokens: workflowMaxTokens(1536),
              stream: false,
            }),
          }, signal);
          if (!res.ok) {
            const msg = await readError(res, b);
            if (signal.aborted) {
              return null; // the deadline has named this box already
            }
            note(p, "meta", b.name + " skipped: " + msg);
            return null;
          }
          const data = await res.json();
          const text = data && Array.isArray(data.choices) && data.choices[0]
            ? extractMessageText(data.choices[0].message)
            : "";
          if (!text) {
            note(p, "meta", b.name + " returned an empty answer.");
            return null;
          }
          return { box: b, text: text, elapsed: secs(performance.now() - bt0) };
        } catch (e) {
          if (!signal.aborted) {
            note(p, "meta", b.name + " did not reply.");
          }
          return null;
        }
      });
      const replies = asked.replies;
      if (asked.late.length && !ctl.signal.aborted) {
        note(p, "meta", lateNote(asked.late));
      }

      let consensusText = "";
      let judgeName = "";
      let judgeModel = "";
      if (!ctl.signal.aborted && replies.length >= 2) {
        const dossier = replies.map((r, i) =>
          "Node " + (i + 1) + " (" + r.box.name + ", " + r.box.model + "):\n" + r.text
        ).join("\n\n");
        const synthesisPrompt = "Original question:\n" + effectivePrompt + "\n\nIndependent node answers:\n" + dossier;
        voiceWorking(p, "Putting the answers together...");
        for (const judge of consensusBoxes(replies, synthesisPrompt.length)) {
          note(p, "meta", "Putting the answers together on " + judge.name + " (" + judge.model + ")...");
          const turn = new AbortController();
          const stop = () => turn.abort();
          ctl.signal.addEventListener("abort", stop);
          const timer = setTimeout(stop, SYNTHESIS_WAIT_MS);
          let problem = "gave no consensus";
          try {
            const synRes = await callBox(judge.api, "/chat/completions", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({
                model: judge.model,
                messages: [
                  { role: "system", content: "You are the consensus synthesizer for a distributed community AI quorum. Combine the strongest points from the node answers below, clearly note where nodes agreed or disagreed, and credit which box names contributed key insights." },
                  { role: "user", content: synthesisPrompt },
                ],
                max_tokens: workflowMaxTokens(2048),
                stream: false,
              }),
            }, turn.signal);
            if (synRes.ok) {
              const synData = await synRes.json();
              consensusText = synData && Array.isArray(synData.choices) && synData.choices[0]
                ? extractMessageText(synData.choices[0].message)
                : "";
            }
          } catch (e) {
            problem = turn.signal.aborted ? "was too slow with the consensus" : "could not be reached for the consensus";
          }
          clearTimeout(timer);
          ctl.signal.removeEventListener("abort", stop);
          if (ctl.signal.aborted) {
            break;
          }
          if (consensusText) {
            judgeName = judge.name;
            judgeModel = judge.model;
            break;
          }
          note(p, "meta", judge.name + " " + problem + ".");
        }
      } else if (!ctl.signal.aborted && replies.length === 1) {
        consensusText = replies[0].text;
        judgeName = replies[0].box.name;
        judgeModel = replies[0].box.model;
      }

      const stopped = ctl.signal.aborted;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      if (stopped) {
        note(p, "meta", "Stopped.");
        ending = "stopped";
      } else if (replies.length === 0) {
        words = asked.late.length ? "The boxes took too long, and none answered." : "The boxes could not answer.";
        note(p, "system", asked.late.length ? words : "The boxes did not answer. Try again in a minute.");
        ending = "failed";
      } else {
        const alone = replies.length === 1;
        words = consensusText || "The boxes answered, and none could put the answers together. Their answers are on the page.";
        if (consensusText) {
          if (alone && panel.length > 1) {
            note(p, "meta", "Only " + judgeName + " answered, so this is its own answer.");
          }
          const out = line(p, alone ? judgeName : "Council Consensus (via " + judgeName + ")", "them");
          render(out, consensusText, true);
          convo.turns.push(
            { role: "user", content: effectivePrompt, imageCount: attached.length },
            { role: "assistant", content: consensusText, box: judgeName, model: judgeModel, images: attached }
          );
          convo.lastServed = { box: judgeName, model: judgeModel };
          actionsEl = addAnswerActions(p, consensusText, effectivePrompt, attached, judgeName, judgeModel);
        }
        if (!consensusText) {
          note(p, "system", "The boxes could not put the answers together. Here is what each one said.");
        }
        const drawer = el("details", "quorum-drawer");
        drawer.open = !consensusText;
        const sum = el("summary", "", "Peer perspectives (" + replies.length + (alone ? " Hero Box: " : " Hero Boxes: ") + replies.map((r) => r.box.name).join(", ") + ")");
        const list = el("div", "quorum-peers");
        for (const r of replies) {
          const item = el("div", "quorum-peer");
          item.append(el("div", "quorum-peer-head", r.box.display + " (" + r.box.model + " · " + r.elapsed + ")"));
          const body = el("div", "quorum-peer-body");
          render(body, r.text, true);
          item.append(body);
          list.append(item);
        }
        drawer.append(sum, list);
        convo.el.append(drawer);
        showChainPill(p, ["quorum (" + replies.map((r) => r.box.name).join(", ") + ")", alone ? "one answer" : (judgeName ? judgeName + " (consensus)" : "no consensus")]);
        note(p, "meta", "Council: " + replies.length + (alone ? " box answered in " : " boxes answered in ") + secs(performance.now() - t0));
        scrollDown(true);
      }
      endVoiceTurn(p, ending, words, actionsEl);
      scrollDown(false);
      statusPoller.now();
    }

    // runPeerReview sends a question + answer (and optional attached photos) to up to 2 independent
    // Hero Boxes (excluding originalBox) for parallel verification and renders a Peer Review card.
    // askPanel sets how long it waits for them.
    async function runPeerReview(p, question, answer, images, originalBox, focus, opts) {
      if (!answer) {
        note(p, "system", "There is no previous answer to peer-review yet.");
        endVoiceTurn(p, "failed", "There is no answer to check yet.");
        return;
      }
      if (!key) {
        needKey();
        endVoiceTurn(p, "failed", "An API key is needed first.");
        return;
      }
      if (state.busy || state.recorder) {
        return;
      }
      const all = onlineChatCandidates();
      const others = all.filter((b) => b.name !== originalBox);
      const pool = (others.length ? others : all).slice().sort((a, b) => {
        if (a.busy !== b.busy) {
          return a.busy ? 1 : -1;
        }
        return b.ctx - a.ctx;
      });
      if (!pool.length) {
        note(p, "system", "Checking an answer takes another computer, and the others are offline now. Try again later.");
        endVoiceTurn(p, "failed", "The other boxes are offline, so the answer could not be checked.");
        return;
      }
      const convo = convos[p.id];
      clearRetries(convo);
      if (opts && opts.userLine) {
        line(p, "You", "you").textContent = opts.userLine;
      }
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const reviewers = freeFirst(await inPoolOrder(pool, Array.isArray(images) && images.length > 0, pool)).slice(0, 2);
      voiceWorking(p, "Checking the answer with " + reviewers.length + (reviewers.length === 1 ? " box..." : " boxes..."));
      const waiting = startWaiting(p, "Peer-reviewing across " + reviewers.map((b) => b.name).join(", "), state.box);
      const t0 = performance.now();
      let ending = "done"; // how the turn ends in hands-free voice, and what the page says
      let words = "";
      let mountEl = null;

      const reviewPrompt = "Original user prompt:\n" + (question || "(not provided)") +
        "\n\nAssistant answer to verify" + (originalBox ? " (from " + originalBox + ")" : "") + ":\n" + answer +
        (focus ? "\n\nReviewer focus: " + focus : "");
      const reviewContent = makeUserContent(reviewPrompt, images);

      const skipped = [];
      const asked = await askPanel(reviewers, ctl.signal, async (b, signal) => {
        const bt0 = performance.now();
        try {
          const res = await callBox(b.api, "/chat/completions", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              model: b.model,
              messages: [
                { role: "system", content: "You are an independent peer reviewer on CommunityTokens.org. Check the assistant answer below for factual accuracy, missing caveats, or hallucinations. Start your first line with CONFIRMED, PARTIAL, or FLAGGED followed by a colon and a concise 1 to 3 sentence review." },
                { role: "user", content: reviewContent },
              ],
              max_tokens: workflowMaxTokens(1536),
              stream: false,
            }),
          }, signal);
          if (!res.ok) {
            skipped.push(b.name + " (HTTP " + res.status + ")");
            return null;
          }
          const data = await res.json();
          const text = data && Array.isArray(data.choices) && data.choices[0]
            ? extractMessageText(data.choices[0].message)
            : "";
          if (!text) {
            skipped.push(b.name + " (empty reply)");
            return null;
          }
          const lead = text.replace(/^[*_#>\s]+/, "").toUpperCase();
          const verdict = lead.startsWith("FLAGGED") ? "flagged" : (lead.startsWith("PARTIAL") ? "partial" : "confirmed");
          return { box: b, verdict: verdict, text: text, elapsed: secs(performance.now() - bt0) };
        } catch (e) {
          if (!signal.aborted) {
            skipped.push(b.name + " (unreachable)");
          }
          return null;
        }
      });
      const reviews = asked.replies;

      const stopped = ctl.signal.aborted;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      if (stopped) {
        note(p, "meta", "Stopped.");
        ending = "stopped";
      } else if (!reviews.length) {
        ending = "failed";
        words = "The other boxes could not check the answer.";
        if (asked.late.length) {
          skipped.push("too slow: " + asked.late.map((b) => b.name).join(", "));
        }
        const detail = skipped.length ? " (" + skipped.join(", ") + ")" : "";
        note(p, "system", "The other boxes could not check the answer now" + detail + ".");
      } else {
        if (asked.late.length) {
          note(p, "meta", lateNote(asked.late));
        }
        const confirmed = reviews.filter((r) => r.verdict === "confirmed").length;
        const flagged = reviews.filter((r) => r.verdict === "flagged").length;
        const card = el("div", "peer-review-card");
        const peerNames = reviews.map((r) => r.box.name).join(", ");
        const verdictEl = el("p", "peer-verdict " + (flagged > 0 ? "peer-verdict-warn" : "peer-verdict-ok"));
        if (flagged > 0) {
          verdictEl.textContent = "Flagged by " + flagged + "/" + reviews.length + " peer " + (reviews.length === 1 ? "box" : "boxes") + " (" + peerNames + ")";
        } else if (confirmed === reviews.length) {
          verdictEl.textContent = "Confirmed by " + confirmed + "/" + reviews.length + " peer " + (reviews.length === 1 ? "box" : "boxes") + " (" + peerNames + ")";
        } else {
          verdictEl.textContent = "Partially confirmed (" + confirmed + "/" + reviews.length + " confirmed · " + peerNames + ")";
        }
        words = (flagged > 0 ? "Flagged by " + flagged : (confirmed === reviews.length ? "Confirmed by " : "Partly confirmed, by ") + confirmed) +
          " of " + reviews.length + ". " + reviews.map((r) => r.box.name + " says: " + r.text).join("\n\n");
        const drawer = el("details", "quorum-drawer");
        const sum = el("summary", "", "Peer review notes (" + reviews.length + " Hero " + (reviews.length === 1 ? "Box" : "Boxes") + " · " + secs(performance.now() - t0) + ")");
        const list = el("div", "quorum-peers");
        for (const r of reviews) {
          const item = el("div", "quorum-peer");
          item.append(el("div", "quorum-peer-head", r.box.display + " (" + r.box.model + " · " + r.elapsed + ")"));
          const body = el("div", "quorum-peer-body");
          render(body, r.text, true);
          item.append(body);
          list.append(item);
        }
        drawer.append(sum, list);
        card.append(verdictEl, drawer);
        convo.el.append(card);
        if (voiceTurnOn(p)) {
          mountEl = el("div", "answer-actions");
          convo.el.append(mountEl);
        }
        showChainPill(p, [originalBox ? (originalBox + " (answer)") : "answer", "peer review (" + peerNames + ")"]);
        scrollDown(true);
      }
      endVoiceTurn(p, ending, words, mountEl);
      scrollDown(false);
      statusPoller.now();
    }

    function lastTurnPair(p) {
      const turns = convos[p.id].turns;
      for (let i = turns.length - 1; i >= 0; i--) {
        if (turns[i].role === "assistant") {
          const ans = turns[i];
          const usr = i > 0 && turns[i - 1].role === "user" ? turns[i - 1] : null;
          return { question: usr ? usr.content : "", answer: ans.content, box: ans.box || "", images: ans.images || [] };
        }
      }
      return null;
    }

    function runVerifyCommand(p, arg, rawLine) {
      const last = lastTurnPair(p);
      if (!last) {
        note(p, "system", "Send a message first, then use /verify to peer-review the answer.");
        return;
      }
      runPeerReview(p, last.question, last.answer, last.images, last.box, arg, { userLine: rawLine || "/verify" });
    }

    function selectedVoice(p) {
      if (p && p.persona && typeof p.persona.voice === "string") {
        const hintVoice = p.persona.voice.trim();
        if (/^([a-z]{2}_[a-z]+|alloy|echo|fable|onyx|nova|shimmer)$/i.test(hintVoice)) {
          return hintVoice;
        }
      }
      if (ui.ttsVoice && ui.ttsVoice.value) {
        return ui.ttsVoice.value;
      }
      return state.ttsVoice || DEFAULT_TTS_VOICE;
    }

    function voiceDisplayName() {
      if (ui.ttsVoice && ui.ttsVoice.selectedOptions && ui.ttsVoice.selectedOptions[0]) {
        const label = ui.ttsVoice.selectedOptions[0].textContent || "";
        const paren = label.indexOf(" (");
        return paren > 0 ? label.slice(0, paren) : label;
      }
      return "George";
    }

    function assistantDisplayName(p) {
      if (p && p.isGroup) {
        return p.name;
      }
      const custom = state.identity && typeof state.identity.assistantName === "string" ? state.identity.assistantName.trim() : "";
      if (custom) {
        return custom;
      }
      return p && p.name ? p.name : "Assistant";
    }

    function voiceSpeakerLabel(p) {
      const custom = state.identity && typeof state.identity.assistantName === "string" ? state.identity.assistantName.trim() : "";
      return custom || voiceDisplayName();
    }

    function readStoredIdentity() {
      try {
        const raw = window.localStorage.getItem(IDENTITY_STORAGE_KEY);
        if (!raw) {
          return null;
        }
        const obj = JSON.parse(raw);
        if (!obj || typeof obj !== "object") {
          return null;
        }
        return {
          assistantName: typeof obj.assistantName === "string" ? obj.assistantName.trim().slice(0, 60) : "",
          userName: typeof obj.userName === "string" ? obj.userName.trim().slice(0, 60) : "",
          voice: typeof obj.voice === "string" ? obj.voice.trim() : "",
          anchor: typeof obj.anchor === "string" ? obj.anchor.trim().slice(0, 4000) : "",
          usePrompt: obj.usePrompt !== false,
        };
      } catch (e) {
        return null;
      }
    }

    function saveStoredIdentity(pref) {
      try {
        window.localStorage.setItem(IDENTITY_STORAGE_KEY, JSON.stringify({
          assistantName: pref.assistantName || "",
          userName: pref.userName || "",
          voice: state.ttsVoice || DEFAULT_TTS_VOICE,
          anchor: pref.anchor || "",
          usePrompt: Boolean(pref.usePrompt),
        }));
        return true;
      } catch (e) {
        return false;
      }
    }

    function clearStoredIdentity() {
      try {
        window.localStorage.removeItem(IDENTITY_STORAGE_KEY);
      } catch (e) {
        // storage unavailable
      }
    }

    function buildIdentityBlock(p) {
      if (!state.identity || !state.identity.usePrompt || (p && p.isGroup)) {
        return "";
      }
      const aName = state.identity.assistantName.trim();
      const uName = state.identity.userName.trim();
      const anchor = state.identity.anchor.trim();
      if (!aName && !uName && !anchor) {
        return "";
      }
      const lines = ["--- IDENTITY ANCHOR ---"];
      if (aName) {
        lines.push("Your conversational persona name is " + aName + ".");
      }
      if (uName) {
        lines.push("The human speaking with you is " + uName + ". Keep human and assistant identities distinct.");
      }
      const vName = voiceDisplayName();
      const mName = state.model && state.model !== "auto" ? state.model : "the community language model";
      lines.push("Layer separation: " + vName + " (Kokoro) is your speech synthesis voice, and " + mName + " is your underlying language model; both are separate from your conversational persona.");
      if (anchor) {
        lines.push(anchor);
      }
      lines.push("Distinguish information the human shared in this session from information you do not possess. Avoid inventing memories of earlier sessions, and acknowledge context resets openly.");
      lines.push("--- END IDENTITY ANCHOR ---");
      return lines.join("\n");
    }

    function syncIdentityUI() {
      if (ui.assistantName) {
        ui.assistantName.value = state.identity.assistantName;
      }
      if (ui.userName) {
        ui.userName.value = state.identity.userName;
      }
      if (ui.identityAnchor) {
        ui.identityAnchor.value = state.identity.anchor;
      }
      if (ui.identityUsePrompt) {
        ui.identityUsePrompt.checked = state.identity.usePrompt;
      }
      if (ui.identityRemember) {
        ui.identityRemember.checked = state.identity.remembered;
      }
      if (ui.ttsVoice && state.ttsVoice) {
        ui.ttsVoice.value = state.ttsVoice;
      }
      if (state.preset && !state.preset.isGroup && ui.chatName) {
        ui.chatName.textContent = assistantDisplayName(state.preset);
      }
      if (ui.identityBadge) {
        const hasId = Boolean(state.identity.assistantName || state.identity.userName || state.identity.anchor);
        ui.identityBadge.hidden = !hasId || Boolean(state.preset && state.preset.isGroup);
        if (hasId) {
          ui.identityBadge.textContent = "Identity: " + (state.identity.assistantName || "Custom") + " · Edit";
        }
      }
      updateVoiceStage();
    }

    let optionsOpenVoice = DEFAULT_TTS_VOICE;

    function applyIdentitySettings(announce) {
      state.identity.assistantName = ui.assistantName ? ui.assistantName.value.trim().slice(0, 60) : "";
      state.identity.userName = ui.userName ? ui.userName.value.trim().slice(0, 60) : "";
      state.identity.anchor = ui.identityAnchor ? ui.identityAnchor.value.trim().slice(0, 4000) : "";
      state.identity.usePrompt = ui.identityUsePrompt ? Boolean(ui.identityUsePrompt.checked) : true;
      state.identity.remembered = ui.identityRemember ? Boolean(ui.identityRemember.checked) : false;
      if (ui.ttsVoice && ui.ttsVoice.value) {
        state.ttsVoice = ui.ttsVoice.value;
      }
      optionsOpenVoice = state.ttsVoice || DEFAULT_TTS_VOICE;
      if (state.identity.remembered) {
        saveStoredIdentity(state.identity);
      } else {
        clearStoredIdentity();
      }
      syncIdentityUI();
      if (announce && ui.identityStatus) {
        const who = state.identity.assistantName || (state.preset ? state.preset.name : "Assistant");
        const where = state.identity.remembered ? "saved on this device" : "active for this tab";
        setText(ui.identityStatus, "Applied " + who + " (voice: " + voiceDisplayName() + ", " + where + ").");
      }
    }

    function speechPlainText(md) {
      if (!md) {
        return "";
      }
      return String(md)
        .replace(/```[\s\S]*?```/g, " code block. ")
        .replace(/`([^`]+)`/g, "$1")
        .replace(/!\[[^\]]{0,500}\]\([^)]*\)/g, "")
        .replace(/[ \t]+/g, " ")
        .replace(/^ ?\[[^\]\n]{1,500}\]: ?<?(?:https?:\/\/|www\.|mailto:).*$/gim, "") // where a reference link points
        .replace(/\[([^\]]{1,500})\](?:\([^)]*\)|\[[^\]]{0,500}\])/g, "$1")
        .replace(/<?\bhttps?:\/\/(?:www\.)?([^\s/?#:>)\]|]+)[^\s>)\]|]*?(?=[.,;:!?]*(?:[\s>)\]|]|$))>?/gi, "a link to $1")
        .replace(/^[ \t]*\|?(?:[ \t]*:?-{2,}:?[ \t]*\|)+(?:[ \t]*:?-{2,}:?)?[ \t]*$/gm, "")
        .replace(/^[ \t]*\|(.*?)\|?[ \t]*$/gm, (row, cells) => cells.split("|").map((c) => c.trim()).filter(Boolean).join(", ") + ".")
        .replace(/[ \t]*\|+[ \t]*/g, ", ")
        .replace(/^#{1,6}\s+/gm, "")
        .replace(/^[\s>*+-]+/gm, "")
        .replace(/[*~]+/g, "")
        .replace(/(^|\W)_+|_+(?=\W|$)/g, "$1") // the underscores in snake_case stay
        .replace(/\s+/g, " ")
        .trim()
        .slice(0, 2400);
    }

    function stopActiveAudio() {
      const a = state.voiceLoop.audio;
      if (a) {
        state.voiceLoop.audio = null;
        try {
          a.pause();
          a.currentTime = 0;
        } catch (e) {
          // ignore media pause errors
        }
      }
    }

    // setVoicePhase sets the stage's phase and, when given, the words that stand in for the
    // phase's own until the next phase.
    function setVoicePhase(phase, customStatus) {
      state.voiceLoop.phase = phase;
      state.voiceLoop.status = customStatus || "";
      updateVoiceStage();
    }

    // voiceTurnOn reports whether hands-free voice runs in p's conversation, the one on screen.
    function voiceTurnOn(p) {
      return state.interactionMode === "voice" && state.voiceLoop.active && p === state.preset && !p.isGroup;
    }

    // voiceWorking says on the stage what the page is doing for a hands-free turn.
    function voiceWorking(p, words) {
      if (voiceTurnOn(p) && !state.recorder) {
        setVoicePhase("thinking", words);
      }
    }

    // voiceLimit ends a hands-free call that gives no sign of life for ms: it aborts ctl and sets
    // passed. start runs the time again, end stops it. Outside hands-free voice it does nothing.
    function voiceLimit(p, ctl, ms) {
      const on = voiceTurnOn(p);
      let timer = 0;
      const limit = {
        passed: false,
        start: () => {
          clearTimeout(timer);
          if (on && !ctl.signal.aborted) {
            timer = setTimeout(() => {
              limit.passed = !ctl.signal.aborted;
              ctl.abort();
            }, ms);
          }
        },
        end: () => clearTimeout(timer),
      };
      limit.start();
      return limit;
    }

    // endVoiceTurn ends a hands-free turn, whatever mode answered it. "done" says words aloud and
    // listens again. "failed" says them, then pauses with them on the stage. "stopped" pauses.
    // When speech is missing, fails, does not play or takes too long, the page pauses and says where
    // the answer is. Outside hands-free voice it does nothing.
    function endVoiceTurn(p, ending, words, mountEl) {
      if (state.interactionMode !== "voice" || !state.voiceLoop.active || state.busy || state.recorder) {
        return;
      }
      if (ending === "stopped") {
        stopHandsFree("paused");
        return;
      }
      const failed = ending === "failed";
      const away = failed ? "Voice paused. " + words + " See " + p.name + "." : "Voice paused. The answer is in " + p.name + ".";
      if (p !== state.preset) { // the person moved on: speak nothing over the conversation on screen
        stopHandsFree("paused", away);
        return;
      }
      speakText(p, words, mountEl || null, {
        cleanForSpeech: true,
        keepRetries: failed,
        limit: VOICE_SPEECH_WAIT_MS,
        away: away,
        onEnded: (errored) => speechEnded(errored, failed ? words : ""),
      });
    }

    // speechEnded goes on with hands-free voice once a clip has played, or has failed to. failure
    // holds the words of a failed turn, which pauses.
    function speechEnded(errored, failure) {
      if (state.interactionMode !== "voice" || !state.voiceLoop.active) {
        return;
      }
      if (state.voiceLoop.interrupted) {
        state.voiceLoop.interrupted = false;
        scheduleHandsFreeResume();
      } else if (failure) {
        stopHandsFree("paused", "Voice paused. " + failure);
      } else if (errored) {
        stopHandsFree("paused", "Voice paused. The answer is on the page.");
      } else {
        scheduleHandsFreeResume();
      }
    }

    function updateVoiceStage() {
      const customStatus = state.voiceLoop.status;
      if (!ui.voiceStage) {
        return;
      }
      const inVoice = state.interactionMode === "voice" && !state.preset.isGroup;
      ui.voiceStage.hidden = !inVoice;
      ui.message.hidden = inVoice;
      if (!inVoice) {
        return;
      }
      const phase = state.voiceLoop.phase || "idle";
      ui.voiceStage.dataset.phase = phase;
      const vName = voiceDisplayName();
      const speaker = voiceSpeakerLabel(state.preset);
      if (ui.voiceStageEngine) {
        setText(ui.voiceStageEngine, "Underlying voice: " + vName + " · Kokoro");
      }
      if (ui.voiceStageSub) {
        setText(ui.voiceStageSub, "Speak as you like. When you pause, your words are sent, and " + speaker + " reads the answer aloud.");
      }
      switch (phase) {
        case "listening":
          setText(ui.voiceStageStatus, customStatus || "Listening... pause when finished");
          setText(ui.voiceTalkBtn, "Send now");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = false;
            setText(ui.voicePauseBtn, "Pause");
          }
          break;
        case "transcribing":
          setText(ui.voiceStageStatus, customStatus || "Transcribing your speech...");
          setText(ui.voiceTalkBtn, "Cancel");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = true;
          }
          break;
        case "thinking":
          setText(ui.voiceStageStatus, customStatus || "Thinking...");
          setText(ui.voiceTalkBtn, "Stop");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = true;
          }
          break;
        case "speaking":
          setText(ui.voiceStageStatus, customStatus || ("Speaking with " + speaker + "..."));
          setText(ui.voiceTalkBtn, "Interrupt & talk");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = false;
            setText(ui.voicePauseBtn, "Pause");
          }
          break;
        case "paused":
          setText(ui.voiceStageStatus, customStatus || "Voice paused");
          setText(ui.voiceTalkBtn, "Resume talking");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = true;
          }
          break;
        default:
          setText(ui.voiceStageStatus, customStatus || "Tap to start hands-free voice chat");
          setText(ui.voiceTalkBtn, "Start talking");
          ui.voiceTalkBtn.disabled = false;
          if (ui.voicePauseBtn) {
            ui.voicePauseBtn.hidden = true;
          }
      }
    }

    function setAdvancedMode(on) {
      state.advancedMode = Boolean(on);
      if (ui.composeAdvanced) {
        ui.composeAdvanced.hidden = !state.advancedMode;
      }
      if (ui.advancedToggle) {
        ui.advancedToggle.setAttribute("aria-pressed", String(state.advancedMode));
      }
      if (ui.advancedModeCheck) {
        ui.advancedModeCheck.checked = state.advancedMode;
      }
      document.body.classList.toggle("advanced-mode", state.advancedMode);
      if (!state.advancedMode && state.composeMode !== "chat") {
        setComposeMode("chat");
      }
    }

    function stopHandsFree(nextPhase, customStatus) {
      clearTimeout(state.voiceLoop.resumeTimer);
      state.voiceLoop.resumeTimer = 0;
      state.voiceLoop.active = false;
      state.voiceLoop.interrupted = false;
      state.voiceLoop.starting = null; // a microphone still opening is closed as it comes
      stopActiveAudio();
      if (state.recorder) {
        cancelRecording();
      }
      if (state.busy && (nextPhase === "idle" || state.voiceLoop.phase === "speaking")) {
        state.busy.ctl.abort(); // in the speaking phase it is the clip still being made
      }
      setVoicePhase(nextPhase || "idle", customStatus);
    }

    function scheduleHandsFreeResume() {
      clearTimeout(state.voiceLoop.resumeTimer);
      if (state.interactionMode !== "voice" || !state.voiceLoop.active || state.preset.isGroup) {
        return;
      }
      state.voiceLoop.resumeTimer = setTimeout(() => {
        state.voiceLoop.resumeTimer = 0;
        if (state.interactionMode === "voice" && state.voiceLoop.active && !state.busy && !state.recorder) {
          startHandsFreeListening();
        }
      }, VOICE_RESUME_DELAY_MS);
    }

    function setInteractionMode(mode) {
      const next = mode === "voice" && !state.preset.isGroup ? "voice" : "text";
      if (next === state.interactionMode) {
        if (next === "voice" && !state.voiceLoop.active && !state.busy && !state.recorder) {
          state.voiceLoop.active = true;
          startHandsFreeListening();
        }
        return;
      }
      state.interactionMode = next;
      if (ui.chatModeText) {
        ui.chatModeText.setAttribute("aria-pressed", String(next === "text"));
      }
      if (ui.chatModeVoice) {
        ui.chatModeVoice.setAttribute("aria-pressed", String(next === "voice"));
      }
      if (next === "text") {
        stopHandsFree("idle");
        showButtons();
        ui.message.focus();
        return;
      }
      setComposeMode("chat");
      showButtons();
      if (key && checkReady(state.preset, "transcriptions")) {
        state.voiceLoop.active = true;
        startHandsFreeListening();
      } else {
        setVoicePhase("idle");
      }
    }

    // speakText calls POST /v1/audio/speech and mounts a playable audio control using a blob: URL.
    // opts.onEnded hears when the clip has played, with true when it did not. Without one, a clip
    // asked for in the middle of hands-free voice hands back to the microphone.
    async function speakText(p, text, mountEl, opts) {
      const clean = opts && opts.cleanForSpeech ? speechPlainText(text) : text;
      const handsFree = voiceTurnOn(p);
      const onEnded = opts && opts.onEnded ? opts.onEnded : (errored) => {
        if (handsFree) {
          speechEnded(errored, "");
        }
      };
      if (!clean || state.busy || state.recorder) {
        if (opts && opts.onEnded) {
          onEnded(true);
        }
        return;
      }
      const target = checkReady(p, "speech");
      if (!target) {
        onEnded(true);
        return;
      }
      stopActiveAudio();
      if (handsFree) {
        clearTimeout(state.voiceLoop.resumeTimer);
        state.voiceLoop.away = (opts && opts.away) || "Voice paused. The answer is in " + p.name + ".";
      }
      const box = target.box;
      const model = target.model;
      let creditBox = box;
      let creditModel = model;
      const convo = convos[p.id];
      if (!(opts && opts.keepRetries)) {
        clearRetries(convo);
      }
      const waiting = startWaiting(p, "Generating speech on " + boxLabelName(box), box);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      if (handsFree) {
        setVoicePhase("speaking", "Generating voice for " + voiceSpeakerLabel(p) + "...");
      }
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const t0 = performance.now();
      let failure = "";
      let timedOut = false;
      const timer = opts && opts.limit ? setTimeout(() => {
        timedOut = true;
        ctl.abort();
      }, opts.limit) : 0;
      let failStatus = 0;
      let audioBlob = null;
      let ext = "mp3";
      try {
        const res = await callBox(box.api, "/audio/speech", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ model: model, input: clean, voice: selectedVoice(p), response_format: "mp3" }),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          creditBox = resolvedBox(hBox, box);
        }
        if (hModel) {
          creditModel = hModel;
        }
        if (!res.ok) {
          failStatus = res.status;
          failure = await readError(res, creditBox);
        } else {
          const ct = (res.headers.get("Content-Type") || "").toLowerCase();
          if (ct.includes("application/json")) {
            failure = await readError(res, creditBox);
          } else {
            audioBlob = await res.blob();
            ext = audioExt(ct);
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      clearTimeout(timer);
      if (timedOut) {
        failure = boxLabelName(creditBox) + ": the speech took too long.";
      }
      const stopped = ctl.signal.aborted && !timedOut;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      if (stopped) {
        note(p, "meta", "Stopped.");
        onEnded(true);
      } else if (failure) {
        note(p, "system", failure);
        if ((failStatus === 429 || failStatus === 503) && !(opts && opts.keepRetries)) {
          addRetry(p, () => speakText(p, text, mountEl));
        }
        onEnded(true);
      } else if (audioBlob) {
        const elapsed = secs(performance.now() - t0);
        const url = trackURL(convo, audioBlob);
        const audio = el("audio", "media-audio");
        audio.controls = true;
        audio.src = url;
        const save = el("a", "btn sm", "Save");
        save.href = url;
        save.download = "speech." + ext;
        if (mountEl) {
          for (const old of mountEl.querySelectorAll("audio, a, .media-credit-inline")) {
            old.remove();
          }
          const credit = el("span", "media-credit-inline");
          const provider = creditBox.display_name ? [{ iso: creditBox.display_name }, " (", { iso: creditBox.name }, ")"] : [{ iso: creditBox.name }];
          setParts(credit, ["Provider: "].concat(provider, creditModel ? [" · ", { iso: creditModel }] : [], [" · ", elapsed]));
          mountEl.append(audio, save, credit);
        } else {
          const target = line(p, p.name, "media");
          const wrap = el("div", "media-gallery");
          const fig = el("figure", "media-figure");
          const actions = el("div", "media-actions");
          actions.append(save);
          fig.append(audio, mediaCredit(creditBox, creditModel, elapsed), actions);
          wrap.append(fig);
          target.append(wrap);
          note(p, "meta", "Generated speech in " + elapsed);
        }
        state.voiceLoop.audio = audio;
        let ended = false;
        const finishPlayback = (errored) => {
          if (ended || state.voiceLoop.audio !== audio) { // the page stopped this clip itself
            return;
          }
          ended = true;
          state.voiceLoop.audio = null;
          onEnded(errored);
        };
        audio.addEventListener("ended", () => finishPlayback(false));
        audio.addEventListener("error", () => finishPlayback(true));
        if (handsFree) {
          setVoicePhase("speaking");
        }
        audio.play().catch(() => finishPlayback(true));
      }
      scrollDown(false);
      statusPoller.now();
    }

    function runSpeak(p, arg) {
      if (!arg) {
        render(cmdLine(p), "Usage: /speak <text>", true);
        return;
      }
      line(p, "You", "you").textContent = "/speak " + arg;
      scrollDown(true);
      speakText(p, arg, null);
    }

    function addAnswerActions(p, answer, promptText, attachedImages, servedBox, servedModel) {
      const actions = el("div", "answer-actions");
      const speakBtn = el("button", "btn sm", "Speak");
      speakBtn.type = "button";
      speakBtn.addEventListener("click", () => speakText(p, answer, actions));
      actions.append(speakBtn);

      const copyBtn = el("button", "btn sm", "Copy");
      copyBtn.type = "button";
      copyBtn.addEventListener("click", () => {
        if (!navigator.clipboard || !navigator.clipboard.writeText) {
          return;
        }
        navigator.clipboard.writeText(answer).then(() => {
          copyBtn.textContent = "Copied";
          setTimeout(() => { copyBtn.textContent = "Copy"; }, 1600);
        }).catch(() => {});
      });
      actions.append(copyBtn);

      if (promptText) {
        const regenBtn = el("button", "btn sm", "Regenerate");
        regenBtn.type = "button";
        regenBtn.addEventListener("click", () => send(promptText, attachedImages));
        actions.append(regenBtn);
      }

      if (ON_SITE && onlineChatCandidates().length >= 2) {
        const verifyBtn = el("button", "btn sm", "Verify");
        verifyBtn.type = "button";
        verifyBtn.dataset.action = "verify";
        verifyBtn.title = "Peer-review this answer on independent community Hero Boxes";
        verifyBtn.addEventListener("click", () => runPeerReview(p, promptText, answer, attachedImages, servedBox, "", null));
        actions.append(verifyBtn);
      }

      if (ON_SITE && servedBox) {
        const prov = el("span", "turn-provenance");
        const parts = ["Served by ", { iso: servedBox }];
        if (servedModel) {
          parts.push(" · ", { iso: servedModel });
        }
        setParts(prov, parts);
        actions.append(prov);
      }

      convos[p.id].el.append(actions);
      scrollDown(false); // as note does, so a reader at the end stays at the end
      return actions;
    }

    function encodeWavMono16(samples, sampleRate) {
      const buf = new ArrayBuffer(44 + samples.length * 2);
      const view = new DataView(buf);
      const writeStr = (off, s) => {
        for (let i = 0; i < s.length; i++) {
          view.setUint8(off + i, s.charCodeAt(i));
        }
      };
      writeStr(0, "RIFF");
      view.setUint32(4, 36 + samples.length * 2, true);
      writeStr(8, "WAVE");
      writeStr(12, "fmt ");
      view.setUint32(16, 16, true);
      view.setUint16(20, 1, true);
      view.setUint16(22, 1, true);
      view.setUint32(24, sampleRate, true);
      view.setUint32(28, sampleRate * 2, true);
      view.setUint16(32, 2, true);
      view.setUint16(34, 16, true);
      writeStr(36, "data");
      view.setUint32(40, samples.length * 2, true);
      let off = 44;
      for (let i = 0; i < samples.length; i++, off += 2) {
        const s = Math.max(-1, Math.min(1, samples[i]));
        view.setInt16(off, s < 0 ? s * 0x8000 : s * 0x7fff, true);
      }
      return new Blob([buf], { type: "audio/wav" });
    }

    async function recordingToWav(blob, fallbackName) {
      const AC = window.AudioContext || window.webkitAudioContext;
      if (!AC || typeof window.OfflineAudioContext !== "function") {
        return { blob: blob, filename: fallbackName };
      }
      let ac = null;
      try {
        ac = new AC();
        const raw = await blob.arrayBuffer();
        const decoded = await ac.decodeAudioData(raw);
        const rate = 16000;
        const frames = Math.max(1, Math.ceil(decoded.duration * rate));
        const off = new OfflineAudioContext(1, frames, rate);
        const src = off.createBufferSource();
        src.buffer = decoded;
        src.connect(off.destination);
        src.start(0);
        const rendered = await off.startRendering();
        return { blob: encodeWavMono16(rendered.getChannelData(0), rate), filename: "recording.wav" };
      } catch (e) {
        return { blob: blob, filename: fallbackName };
      } finally {
        if (ac && typeof ac.close === "function") {
          ac.close().catch(() => {});
        }
      }
    }

    // transcribeAudio sends an audio clip to POST /v1/audio/transcriptions and puts the result
    // in the message box so the user can review or send it (or sends automatically when enabled).
    async function transcribeAudio(p, blob, filename, fromMic, opts) {
      const handsFree = Boolean(opts && opts.handsFree);
      if (state.busy) {
        return;
      }
      if (!blob || !blob.size) {
        if (handsFree) {
          scheduleHandsFreeResume();
          return;
        }
        note(p, "system", "This recording is empty. Record it again.");
        return;
      }
      if (blob.size > MAX_AUDIO_BYTES) {
        note(p, "system", "This recording is over 10 MB. Send a shorter one.");
        if (handsFree) {
          endVoiceTurn(p, "failed", "The recording is too long to send.");
        }
        return;
      }
      const target = checkReady(p, "transcriptions");
      if (!target) {
        if (handsFree) {
          endVoiceTurn(p, "failed", "Your words could not be transcribed.");
        }
        return;
      }
      const box = target.box;
      const model = target.model;
      let creditBox = box;
      let creditModel = model;
      const convo = convos[p.id];
      clearRetries(convo);
      const waiting = startWaiting(p, "Transcribing audio on " + boxLabelName(box), box);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      if (handsFree) {
        setVoicePhase("transcribing");
      }
      const limit = voiceLimit(p, ctl, VOICE_HEAR_WAIT_MS);
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");
      const t0 = performance.now();
      let failure = "";
      let failStatus = 0;
      let transcript = "";
      let silent = false; // the box heard no words
      try {
        const fd = new FormData();
        fd.append("model", model);
        fd.append("file", blob, filename || "recording.webm");
        const res = await callBox(box.api, "/audio/transcriptions", {
          method: "POST",
          body: fd,
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          creditBox = resolvedBox(hBox, box);
        }
        if (hModel) {
          creditModel = hModel;
        }
        if (!res.ok) {
          failStatus = res.status;
          failure = await readError(res, creditBox);
        } else {
          const ct = (res.headers.get("Content-Type") || "").toLowerCase();
          if (ct.includes("application/json")) {
            const data = await res.json();
            if (data && data.communitytokens) {
              if (data.communitytokens.node) {
                creditBox = resolvedBox(data.communitytokens.node, creditBox);
              }
              if (data.communitytokens.model) {
                creditModel = data.communitytokens.model;
              }
            }
            transcript = data && typeof data.text === "string" ? data.text.trim() : "";
          } else {
            transcript = (await res.text()).trim();
          }
          if (!transcript) {
            silent = true;
            failure = boxLabelName(creditBox) + ": no transcript returned.";
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      limit.end();
      if (limit.passed) {
        failure = boxLabelName(creditBox) + ": the transcript took too long.";
      }
      const stopped = ctl.signal.aborted && !limit.passed;
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      if (stopped) {
        note(p, "meta", "Stopped.");
        if (handsFree) {
          stopHandsFree("paused");
        }
      } else if (failure) {
        if (handsFree && silent) {
          scheduleHandsFreeResume();
        } else {
          note(p, "system", failure);
          if (failStatus === 429 || failStatus === 503 || limit.passed) {
            addRetry(p, () => transcribeAudio(p, blob, filename, fromMic, opts));
          }
          if (handsFree) {
            endVoiceTurn(p, "failed", limit.passed ? "Your words took too long to transcribe." : "Your words could not be transcribed.");
          }
        }
      } else {
        const m = note(p, "meta", "");
        const provider = creditBox.display_name ? [{ iso: creditBox.display_name }, " (", { iso: creditBox.name }, ")"] : [{ iso: creditBox.name }];
        setParts(m, ["Transcribed in ", secs(performance.now() - t0), " on "].concat(provider, creditModel ? [" · ", { iso: creditModel }] : []));
        state.lastVoiceBox = creditBox.name || "";
        if (handsFree && p === state.preset && state.interactionMode === "voice" && state.voiceLoop.active) {
          setVoicePhase("thinking");
          send(transcript, [], { spoken: true });
        } else {
          ui.message.value = ui.message.value ? ui.message.value.trimEnd() + " " + transcript : transcript;
          ui.message.focus();
          if (handsFree && state.interactionMode === "voice" && state.voiceLoop.active) { // the person moved to another conversation
            stopHandsFree("paused");
          }
          if (fromMic && ui.voiceAutoSend && ui.voiceAutoSend.checked && p === state.preset) {
            send();
          }
        }
      }
      scrollDown(false);
      statusPoller.now();
    }

    function stopRecorderMonitors(rec) {
      if (!rec) {
        return;
      }
      if (rec.timer) {
        clearInterval(rec.timer);
      }
      if (rec.vadTimer) {
        clearInterval(rec.vadTimer);
      }
      if (rec.vadCtx && typeof rec.vadCtx.close === "function") {
        rec.vadCtx.close().catch(() => {});
      }
    }

    function cancelRecording() {
      if (!state.recorder) {
        return;
      }
      state.recorder.cancelled = true;
      stopRecorderMonitors(state.recorder);
      if (state.recorder.mr && state.recorder.mr.state !== "inactive") {
        state.recorder.mr.stop();
      }
    }

    async function startHandsFreeListening() {
      const p = state.preset;
      clearTimeout(state.voiceLoop.resumeTimer);
      state.voiceLoop.resumeTimer = 0;
      if (state.recorder || state.busy || state.voiceLoop.starting || p.isGroup) {
        return;
      }
      stopActiveAudio(); // the microphone must not hear the page
      if (!navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== "function" || typeof MediaRecorder === "undefined") {
        note(p, "system", "This browser cannot record from a microphone. Open Advanced to upload an audio file.");
        stopHandsFree("paused");
        return;
      }
      if (!checkReady(p, "transcriptions")) {
        stopHandsFree("paused");
        return;
      }
      const starting = {}; // this start, until its microphone is open or the page moves on
      state.voiceLoop.starting = starting;
      let stream;
      try {
        stream = await navigator.mediaDevices.getUserMedia({
          audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
        });
      } catch (e) {
        if (state.voiceLoop.starting !== starting) {
          return;
        }
        note(p, "system", "This page could not use the microphone. Check that you have one, allow it in the browser's settings for this site, and try again.");
        stopHandsFree("paused");
        return;
      }
      const current = state.voiceLoop.starting === starting;
      if (current) {
        state.voiceLoop.starting = null;
      }
      if (!current || state.interactionMode !== "voice" || !state.voiceLoop.active || state.recorder || state.busy) {
        for (const track of stream.getTracks()) {
          track.stop();
        }
        return;
      }
      const mime = MediaRecorder.isTypeSupported("audio/webm") ? "audio/webm" : (MediaRecorder.isTypeSupported("audio/mp4") ? "audio/mp4" : "");
      const mr = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
      const chunks = [];
      const recStarted = performance.now();
      const rec = { mr: mr, stream: stream, chunks: chunks, preset: state.preset, timer: 0, vadTimer: 0, vadCtx: null, cancelled: false, handsFree: true };
      state.recorder = rec;
      setVoicePhase("listening");

      // Web Audio silence detection (VAD): stops recording automatically after a natural pause.
      const AC = window.AudioContext || window.webkitAudioContext;
      if (AC) {
        try {
          const ac = new AC();
          const src = ac.createMediaStreamSource(stream);
          const analyser = ac.createAnalyser();
          analyser.fftSize = 1024;
          src.connect(analyser);
          const samples = new Float32Array(analyser.fftSize);
          let speechFrames = 0;
          let heardSpeech = false;
          let silentSince = 0;
          rec.vadCtx = ac;
          rec.vadTimer = setInterval(() => {
            if (!state.recorder || state.recorder !== rec || rec.cancelled) {
              return;
            }
            const now = performance.now();
            if (now - recStarted >= VAD_MAX_UTTERANCE_MS) {
              stopRecorderMonitors(rec);
              if (mr.state !== "inactive") {
                mr.stop();
              }
              return;
            }
            analyser.getFloatTimeDomainData(samples);
            let sum = 0;
            for (let i = 0; i < samples.length; i++) {
              sum += samples[i] * samples[i];
            }
            const rms = Math.sqrt(sum / samples.length);
            if (rms >= VAD_SPEECH_RMS) {
              speechFrames++;
              if (speechFrames >= 2) {
                heardSpeech = true;
                silentSince = 0;
              }
            } else if (heardSpeech && rms < VAD_SILENCE_RMS) {
              if (!silentSince) {
                silentSince = now;
              } else if (now - silentSince >= VAD_SILENCE_MS) {
                stopRecorderMonitors(rec);
                if (mr.state !== "inactive") {
                  mr.stop();
                }
              }
            } else if (!heardSpeech) {
              speechFrames = 0;
            }
          }, 80);
        } catch (e) {
          // Fall back cleanly to tap-to-send if Web Audio analyser cannot attach.
        }
      }

      mr.addEventListener("dataavailable", (e) => {
        if (e.data && e.data.size > 0) {
          chunks.push(e.data);
        }
      });
      mr.addEventListener("stop", async () => {
        stopRecorderMonitors(rec);
        for (const track of stream.getTracks()) {
          track.stop();
        }
        if (state.recorder === rec) {
          state.recorder = null;
        }
        if (rec.cancelled || state.interactionMode !== "voice" || !state.voiceLoop.active || state.busy) {
          showButtons();
          return;
        }
        // The turn is under way from here, so a tap while the clip is made ready finds it.
        const ctl = new AbortController();
        state.busy = { ctl: ctl, preset: rec.preset };
        state.voiceLoop.sentAt = performance.now();
        setVoicePhase("transcribing");
        showButtons();
        const type = mr.mimeType || mime || "audio/webm";
        const ext = type.includes("mp4") ? "m4a" : "webm";
        const rawBlob = new Blob(chunks, { type: type });
        const prepared = await recordingToWav(rawBlob, "recording." + ext);
        state.busy = null;
        showButtons();
        if (ctl.signal.aborted) {
          return; // Cancel or text mode has ended the turn
        }
        transcribeAudio(rec.preset, prepared.blob, prepared.filename, true, { handsFree: true });
      });
      showButtons();
      mr.start();
    }

    async function toggleMic() {
      const p = state.preset;
      if (state.recorder) {
        state.recorder.mr.stop();
        return;
      }
      if (state.busy) {
        return;
      }
      if (!navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== "function" || typeof MediaRecorder === "undefined") {
        note(p, "system", "This browser cannot record from a microphone. Use Audio file instead.");
        return;
      }
      if (!checkReady(p, "transcriptions")) {
        return;
      }
      let stream;
      try {
        stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      } catch (e) {
        note(p, "system", "This page could not use the microphone. Check that you have one, allow it in the browser's settings for this site, and try again.");
        return;
      }
      const mime = MediaRecorder.isTypeSupported("audio/webm") ? "audio/webm" : (MediaRecorder.isTypeSupported("audio/mp4") ? "audio/mp4" : "");
      const mr = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
      const chunks = [];
      const recStarted = performance.now();
      const recTimer = setInterval(() => {
        if (ui.recStatus) {
          const elapsed = Math.floor((performance.now() - recStarted) / 1000);
          setText(ui.recStatus, "Recording voice · " + elapsed + " s");
        }
      }, 1000);
      state.recorder = { mr: mr, stream: stream, chunks: chunks, preset: p, timer: recTimer, cancelled: false };
      ui.mic.setAttribute("aria-pressed", "true");
      if (ui.micLabel) {
        ui.micLabel.textContent = "Stop";
      }
      if (ui.recStatus) {
        setText(ui.recStatus, "Recording voice · 0 s");
      }
      if (ui.recBar) {
        ui.recBar.hidden = false;
      }
      showButtons();
      mr.addEventListener("dataavailable", (e) => {
        if (e.data && e.data.size > 0) {
          chunks.push(e.data);
        }
      });
      mr.addEventListener("stop", async () => {
        for (const track of stream.getTracks()) {
          track.stop();
        }
        const rec = state.recorder;
        if (rec && rec.timer) {
          clearInterval(rec.timer);
        }
        state.recorder = null;
        ui.mic.setAttribute("aria-pressed", "false");
        if (ui.micLabel) {
          ui.micLabel.textContent = "Dictate";
        }
        if (ui.recBar) {
          ui.recBar.hidden = true;
        }
        showButtons();
        if (rec && rec.cancelled) {
          return;
        }
        const type = mr.mimeType || mime || "audio/webm";
        const ext = type.includes("mp4") ? "m4a" : "webm";
        const rawBlob = new Blob(chunks, { type: type });
        const prepared = await recordingToWav(rawBlob, "recording." + ext);
        transcribeAudio(rec ? rec.preset : p, prepared.blob, prepared.filename, true);
      });
      mr.start();
    }

    // ---- Multimodal photo attachments & cross-box history ----

    function readBlobAsDataURL(blob) {
      return new Promise((resolve, reject) => {
        const fr = new FileReader();
        fr.onload = () => resolve(typeof fr.result === "string" ? fr.result : "");
        fr.onerror = () => reject(new Error("read failed"));
        fr.readAsDataURL(blob);
      });
    }

    // prepareImageAttachment downscales a photo on an offscreen canvas so mobile camera photos
    // stay compact and fast over the gateway while keeping a CSP-safe blob: URL for preview.
    async function prepareImageAttachment(file) {
      const previewUrl = URL.createObjectURL(file);
      let dataUrl = "";
      try {
        const img = new Image();
        await new Promise((resolve, reject) => {
          img.onload = resolve;
          img.onerror = reject;
          img.src = previewUrl;
        });
        const w = img.naturalWidth || 0;
        const h = img.naturalHeight || 0;
        if (w > 0 && h > 0) {
          const scale = Math.min(1, MAX_IMAGE_DIM / Math.max(w, h));
          const canvas = document.createElement("canvas");
          canvas.width = Math.max(1, Math.round(w * scale));
          canvas.height = Math.max(1, Math.round(h * scale));
          const ctx = canvas.getContext("2d");
          if (ctx) {
            ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
            dataUrl = canvas.toDataURL("image/jpeg", 0.85);
          }
        }
      } catch (e) {
        dataUrl = "";
      }
      if (!dataUrl || !dataUrl.startsWith("data:image/")) {
        dataUrl = await readBlobAsDataURL(file);
      }
      return {
        name: file.name || "photo.jpg",
        dataUrl: dataUrl,
        previewUrl: previewUrl,
      };
    }

    function renderAttachStrip() {
      if (!ui.attachStrip) {
        return;
      }
      if (state.pendingImages.length === 0) {
        ui.attachStrip.hidden = true;
        ui.attachStrip.replaceChildren();
        return;
      }
      ui.attachStrip.replaceChildren(...state.pendingImages.map((item, idx) => {
        const chip = el("div", "attach-chip");
        const img = el("img", "attach-chip-img");
        img.src = item.previewUrl;
        img.alt = item.name;
        const label = el("span", "attach-chip-name", item.name);
        const rm = el("button", "btn sm attach-chip-remove", "×");
        rm.type = "button";
        rm.setAttribute("aria-label", "Remove " + item.name);
        rm.addEventListener("click", () => {
          const removed = state.pendingImages.splice(idx, 1)[0];
          if (removed && removed.previewUrl) {
            URL.revokeObjectURL(removed.previewUrl);
          }
          renderAttachStrip();
        });
        chip.append(img, label, rm);
        return chip;
      }));
      ui.attachStrip.hidden = false;
    }

    async function addPendingImages(fileList) {
      const files = Array.from(fileList || []).filter((f) => f && typeof f.type === "string" && f.type.startsWith("image/"));
      if (!files.length) {
        return;
      }
      const remaining = MAX_ATTACH_IMAGES - state.pendingImages.length;
      if (remaining <= 0) {
        ui.keyNote.textContent = "Up to " + MAX_ATTACH_IMAGES + " photos per message.";
        return;
      }
      ui.keyNote.textContent = "";
      for (const f of files.slice(0, remaining)) {
        if (f.size > MAX_IMAGE_FILE_BYTES) {
          ui.keyNote.textContent = "Each photo must be 15 MB or smaller.";
          continue;
        }
        try {
          const item = await prepareImageAttachment(f);
          if (item && item.dataUrl) {
            state.pendingImages.push(item);
          }
        } catch (e) {
          ui.keyNote.textContent = "This photo could not be read. Try one in PNG or JPEG.";
        }
      }
      renderAttachStrip();
      ui.message.focus();
    }

    // poolHasCap reports whether an online box (or the current pool) can serve cap.
    function poolHasCap(cap) {
      if (state.box && state.box.isPool) {
        return state.box.capabilities.includes(cap);
      }
      if (state.box && boxSupports(state.box, cap)) {
        return true;
      }
      if (ON_SITE) {
        return state.boxes.some((b) => b && b.status === "online" && boxSupports(b, cap) && boxModels(b).length > 0 && b.api_base);
      }
      return false;
    }

    // evalMathExpr evaluates a safe arithmetic expression (+, -, *, /, %, ^, parentheses) without
    // dynamic code execution, keeping CSP strict and results exact.
    function evalMathExpr(expr) {
      const src = String(expr || "").replace(/,/g, "").trim();
      if (!src || src.length > 200 || !/^[0-9+\-*/%^().\s]+$/.test(src)) {
        return { error: "Unsupported arithmetic expression." };
      }
      let pos = 0;
      const skip = () => {
        while (pos < src.length && /\s/.test(src[pos])) {
          pos++;
        }
      };
      const parseExpr = () => {
        let v = parseTerm();
        for (;;) {
          skip();
          if (src[pos] === "+") {
            pos++;
            v += parseTerm();
          } else if (src[pos] === "-") {
            pos++;
            v -= parseTerm();
          } else {
            return v;
          }
        }
      };
      const parseTerm = () => {
        let v = parsePow();
        for (;;) {
          skip();
          if (src[pos] === "*") {
            pos++;
            v *= parsePow();
          } else if (src[pos] === "/") {
            pos++;
            const d = parsePow();
            if (d === 0) {
              throw new Error("Division by zero");
            }
            v /= d;
          } else if (src[pos] === "%") {
            pos++;
            const d = parsePow();
            if (d === 0) {
              throw new Error("Division by zero");
            }
            v %= d;
          } else {
            return v;
          }
        }
      };
      const parsePow = () => {
        const base = parseUnary();
        skip();
        if (src[pos] === "^") {
          pos++;
          return Math.pow(base, parsePow());
        }
        return base;
      };
      const parseUnary = () => {
        skip();
        if (src[pos] === "+") {
          pos++;
          return parseUnary();
        }
        if (src[pos] === "-") {
          pos++;
          return -parseUnary();
        }
        return parsePrimary();
      };
      const parsePrimary = () => {
        skip();
        if (src[pos] === "(") {
          pos++;
          const v = parseExpr();
          skip();
          if (src[pos] !== ")") {
            throw new Error("Missing closing parenthesis");
          }
          pos++;
          return v;
        }
        const m = /^(?:\d+\.?\d*|\.\d+)/.exec(src.slice(pos));
        if (!m) {
          throw new Error("Expected number");
        }
        pos += m[0].length;
        return parseFloat(m[0]);
      };
      try {
        const value = parseExpr();
        skip();
        if (pos !== src.length || !Number.isFinite(value)) {
          return { error: "Could not evaluate expression." };
        }
        return { expression: src, result: Math.round(value * 1e10) / 1e10 };
      } catch (e) {
        return { error: e && e.message ? e.message : "Invalid expression." };
      }
    }

    // buildClientTools returns safe zero-egress OpenAI function tool schemas when talking to a box
    // or pool with allow_tools enabled.
    function buildClientTools(box) {
      if (!box || !box.allowTools || state.preset.isGroup) {
        return [];
      }
      if (box.isPool) {
        const hasFreeToolBox = state.boxes.some((b) =>
          b && b.status === "online" && b.allow_tools === true && boxSupports(b, "chat") &&
          boxModels(b).length > 0 && !(b.slots > 0 && b.in_flight >= b.slots)
        );
        if (!hasFreeToolBox) {
          return [];
        }
      }
      const tools = [
        {
          type: "function",
          function: {
            name: "calculate",
            description: "Evaluate a deterministic arithmetic expression (+, -, *, /, %, ^, parentheses).",
            parameters: {
              type: "object",
              properties: { expression: { type: "string", description: "Arithmetic expression such as (1422.74 / 760.62)" } },
              required: ["expression"],
            },
          },
        },
        {
          type: "function",
          function: {
            name: "inspect_community_pool",
            description: "List the currently online Community Tokens Hero Boxes, their models, capabilities, slots, and queue depths.",
            parameters: { type: "object", properties: {} },
          },
        },
        {
          type: "function",
          function: {
            name: "current_time",
            description: "Get the user's current local date, time, and timezone.",
            parameters: { type: "object", properties: {} },
          },
        },
      ];
      if (onlineChatCandidates().length >= 2) {
        tools.push(
          {
            type: "function",
            function: {
              name: "ask_community_quorum",
              description: "Consult multiple independent community Hero Boxes in parallel and synthesize a consensus answer.",
              parameters: {
                type: "object",
                properties: { question: { type: "string", description: "Question to ask the community quorum" } },
                required: ["question"],
              },
            },
          },
          {
            type: "function",
            function: {
              name: "peer_review_last_answer",
              description: "Send the previous assistant answer to two independent community Hero Boxes for peer review and accuracy verification.",
              parameters: {
                type: "object",
                properties: { focus: { type: "string", description: "Optional aspect to verify" } },
              },
            },
          }
        );
      }
      if (poolHasCap("images")) {
        tools.push({
          type: "function",
          function: {
            name: "generate_image",
            description: "Generate an image on an online community image Hero Box.",
            parameters: {
              type: "object",
              properties: { prompt: { type: "string", description: "Detailed visual prompt for image generation" } },
              required: ["prompt"],
            },
          },
        });
      }
      if (poolHasCap("videos")) {
        tools.push({
          type: "function",
          function: {
            name: "generate_video",
            description: "Generate a short video clip on an online community video Hero Box.",
            parameters: {
              type: "object",
              properties: { prompt: { type: "string", description: "Detailed motion prompt for video generation" } },
              required: ["prompt"],
            },
          },
        });
      }
      return tools;
    }

    // runLocalTool executes a deterministic zero-egress browser tool and returns a JSON string.
    function runLocalTool(name, rawArgs) {
      let args = {};
      try {
        args = rawArgs ? JSON.parse(rawArgs) : {};
      } catch (e) {
        args = {};
      }
      if (name === "calculate") {
        return JSON.stringify(evalMathExpr(args.expression || ""));
      }
      if (name === "inspect_community_pool") {
        const boxes = state.boxes.map((b) => ({
          name: b.name,
          models: boxModels(b),
          capabilities: capsOf(b),
          allow_tools: Boolean(b.allow_tools),
          slots: b.slots || 0,
          in_flight: b.in_flight || 0,
          queue: b.queue || 0,
        }));
        return JSON.stringify({ online_boxes: boxes.length, boxes: boxes });
      }
      if (name === "current_time") {
        const now = new Date();
        let tz = "local";
        try {
          tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "local";
        } catch (e) {}
        return JSON.stringify({ iso: now.toISOString(), local: now.toLocaleString("en-CA"), timezone: tz });
      }
      return JSON.stringify({ error: "Unknown local tool: " + name });
    }

    // parseMediaDirective extracts an LLM-emitted [[GENERATE_IMAGE: ...]], [[GENERATE_VIDEO: ...]],
    // [[QUORUM: ...]], or [[PEER_REVIEW: ...]] directive so natural-language and voice prompts
    // route transparently across specialized community Hero Boxes.
    function parseMediaDirective(text) {
      const trimmed = String(text || "").trim();
      if (!trimmed) {
        return null;
      }
      const m = /^\[\[(GENERATE_IMAGE|GENERATE_VIDEO|QUORUM|PEER_REVIEW)\s*:\s*([\s\S]*?)\]\]$/i.exec(trimmed)
        || (trimmed.length <= 400 ? /\[\[(GENERATE_IMAGE|GENERATE_VIDEO|QUORUM|PEER_REVIEW)\s*:\s*([^\]]*?)\]\]/i.exec(trimmed) : null);
      if (!m) {
        return null;
      }
      const tag = m[1].toUpperCase();
      const arg = m[2].trim();
      if (tag === "PEER_REVIEW") {
        return { kind: "peer_review", prompt: arg };
      }
      if (!arg) {
        return null;
      }
      if (tag === "QUORUM") {
        return { kind: "quorum", prompt: arg };
      }
      return { kind: tag === "GENERATE_VIDEO" ? "video" : "image", prompt: arg };
    }

    // detectDirectWorkflowIntent recognizes natural voice-transcribed or typed requests for
    // community quorum/consensus or peer-review verification anywhere in a sentence.
    function detectDirectWorkflowIntent(text, convo) {
      const raw = String(text || "").trim();
      if (!raw || raw.startsWith("/")) {
        return null;
      }
      if (/\b(?:how (?:do|to|does)|explain|why|what is)\b/i.test(raw)) {
        return null;
      }
      const clean = (s) => String(s || "").trim().replace(/[\s,.;:!?]+$/, "").replace(/\s+(?:please|thanks|thank you)$/i, "").trim();
      if (/\b(?:peer[- ]?review|fact[- ]?check|double[- ]?check|cross[- ]?check|verify|second opinion)\b/i.test(raw) &&
        /\b(?:last|previous|that|this|your|answer|response|reply|output|it)\b/i.test(raw)) {
        if (convo && convo.turns.some((t) => t.role === "assistant")) {
          return { kind: "peer_review", prompt: raw };
        }
      }
      const qm = /\b(?:ask (?:the )?(?:quorum|council|multiple boxes|other boxes|the pool)|(?:get|run|do|give me) (?:a )?(?:quorum|consensus|council)(?: (?:check|answer|from multiple boxes|on|about))?|quorum check|consensus on)\s*[:,-]?\s*(.*)$/i.exec(raw);
      if (qm) {
        const subject = clean(qm[1]);
        return { kind: "quorum", prompt: subject || raw };
      }
      return null;
    }

    // detectDirectMediaIntent finds a request to make an image or a video in a typed or transcribed
    // message: { kind, prompt, sure, words }, or null when the message is for the chat model. talked
    // says the conversation has turns. sure means a plain request that stands on its own, so the page
    // makes the image with no chat call first. Any doubt sends it to the chat model first, with the
    // history, for a better prompt. words marks a request that can mean text, a choice or a second
    // task: an answer in words stays. Without it, the person wants an image whatever the model says,
    // and the page makes one after the answer. Questions, refusals ("don't draw") and figures of
    // speech ("draw a conclusion", "a picture frame store") give null.
    function detectDirectMediaIntent(text, talked) {
      const raw = String(text || "").trim().replace(/[\u2018\u2019]/g, "'").replace(/\s+/g, " ")
        .replace(/\b(images?|pictures?|photos?|videos?|drawings?|paintings?) for (?:me|us) (?=(?:of|about|showing|with)\b)/i, "$1 ");
      if (!raw || raw.startsWith("/")) {
        return null;
      }
      const clean = (s) => String(s || "").trim().replace(/[\s,.;:!?]+$/, "").replace(/[\s,.;:!?]+(?:please|thanks|thank you)$/i, "")
        .replace(/\s+for (?:me|us)$/i, "").trim();
      const VERBS = "create|generate|make|draw|paint|sketch|render|illustrate|design|animate|produce|making|drawing|creating|generating|painting|sketching|designing|whip up|put together";
      const COUNT = "two|three|four|five|six|seven|eight|nine|ten|\\d+|several|a few|a couple of";
      const PLAIN = "new|nice|cool|quick|short|good|great|small|little|simple";
      const GREET = "(?:hey|hi|hello)(?: there)?|good (?:morning|afternoon|evening)|ok|okay|so|um|uh|well|yes|yeah|yep|sure|great|cool|thanks|thank you|now|and|then|please|alright|right";
      const ASK = "\\b(" + VERBS + "|do(?= an? )|show me|let me see|give me|get me|i(?:'d| would) (?:like|love)(?: to (?:see|have|get))?|i (?:like|want|need)(?: to (?:see|have|get))?|(?:can|could|may) (?:i|we) (?:please )?(?:get|have|see)|let's have)\\s+(?:me\\s+|us\\s+)?";
      const DET = "((?:an?|some|another|" + COUNT + ")\\s+)?";
      // Up to four describing words, none of which starts a new phrase.
      const DESCRIBE = "((?:(?!(?:an?|the|my|your|our|his|her|its|their|this|that|these|those|of|for|about|to|from|in|on|at|with|and|or|but)\\b)[\\w'-]+\\s+){0,4}?)";
      const NOUNS = {
        video: "videos?(?:\\s+clips?)?|animations?|clips?",
        image: "images?|pictures?|photos?|artworks?|illustrations?|drawings?|paintings?|icons?|logos?|posters?|graphics?|portraits?|sketch(?:es)?|cartoons?|wallpapers?|stickers?",
      };
      const MEDIA = new RegExp("^(?:" + NOUNS.video + "|" + NOUNS.image + ")$", "i");

      // request reads the words around a noun such as "picture", or gives null. m holds the whole,
      // the verb, the count, the describing words, the noun, what joins it to the rest, and the rest.
      const request = (m, kind) => {
        const verb = m[1].toLowerCase();
        const noun = m[4].toLowerCase();
        const plainNoun = /^(?:images?|pictures?|photos?|artworks?|graphics?|videos?(?:\s+clips?)?|animations?|clips?)$/.test(noun);
        const described = m[3].replace(new RegExp("\\b(?:" + PLAIN + ")\\s+", "gi"), "").trim();
        const after = m[6] || "";
        const colon = /[:,-]/.test(m[5] || "");
        const link = /^(of|about|showing|depicting|with|featuring)\s+(.+)$/i.exec(after);
        const loose = /^(for|in|that|where|from|on|at|to|like|inspired|based|called|saying|and|but)\b/i.test(after);
        let sure = true;
        let rest = link ? link[2] : after;
        if (!after || /^(?:please|thanks|thank you)\b/i.test(after)) { // "a cat picture": the subject comes first
          if (!described || /^(?:draw|paint|sketch)/.test(verb)) {
            return null;
          }
          rest = "";
        } else if (!link && !loose && !colon) {
          if (m[2] || described || !/^(?:create|generate|make|draw)$/.test(verb)) {
            return null; // "a logo recommendation", "a picture frame store"
          }
          sure = false; // "create image sunset over the bay"
        }
        if (/^(?:paint|give me|get me)$/.test(verb) && /^pictures?$/.test(noun) && link) {
          if (!/^(?:an?|two|three|four|five|my)\s/i.test(rest)) {
            return null; // "paint a picture of the economy"
          }
        }
        if (kind === "video" && /^(?:paint|sketch|illustrate|show|give|get|can|could|may)|\bsee$/.test(verb)) {
          sure = false; // "show me a video" can ask for one that exists
        }
        if (/^i like$/.test(verb) || (loose && plainNoun)) {
          sure = false;
        }
        const whole = described || !plainNoun || !rest;
        return { sure: sure, subject: rest, prompt: clean(whole ? (described ? described + " " : "") + noun + (rest ? " " + (link ? link[1] + " " : "") + rest : "") : rest) };
      };

      let best = null; // the first request in the message: { at, kind, prompt, sure }
      for (const kind of ["video", "image"]) {
        const tail = "(" + NOUNS[kind] + ")\\b(?:(\\s*[:,-]\\s*|\\s+)(.+)|[.!?]*)$";
        const m = new RegExp(ASK + DET + DESCRIBE + tail, "i").exec(raw) ||
          new RegExp("^(?:(?:" + GREET + ")\\b[\\s,.!-]*)*()" + DET + "((?:(?:" + PLAIN + ")\\s+)?)(" + NOUNS[kind] + ")(\\s+)(of\\s.+[^?])$", "i").exec(raw);
        if (!m) {
          continue;
        }
        const at = m[1] ? m.index : 0;
        if (best && best.at <= at) {
          continue;
        }
        const got = request(m, kind);
        if (got || !/^(?:draw|sketch)/i.test(m[1])) {
          best = { at: at, end: m[1] ? at : raw.length, kind: kind, verb: m[1], subject: got ? got.subject : "", prompt: got ? got.prompt : "", sure: Boolean(got) && got.sure };
        }
      }
      const d = /\b(draw|paint|sketch|illustrate|drawing|painting|sketching)\s+(me\s+|us\s+)?(an?\s+)?(.+)$/i.exec(raw);
      if (d && (!best || d.index < best.at)) {
        const verb = d[1].toLowerCase();
        const prompt = clean(d[4]);
        const named = Boolean(d[2] || d[3]) || new RegExp("^(?:the|my|our|some|" + COUNT + ")\\s", "i").test(prompt);
        // Words that follow "draw" or "sketch" when it means something else.
        if (/^(?:on|upon|from|up|out|down|back|near|in|into|away|off|closer|attention|breath|blood|lots|straws)\b/i.test(prompt) ||
          /^(?:(?:the|my|your|our|some|any)\s+)?(?:\w+\s+){0,2}(?:conclusions?|comparisons?|parallels?|distinctions?|contrasts?|inferences?|lessons?|insights?|analog(?:y|ies)|lines? (?:between|under|in the sand)|strategy|roadmap|proposal|arguments?|differences?|points?|concepts?|benefits?|importance)\b/i.test(prompt) ||
          /^(?:(?:the|my|your|our|big|deep|large|good)\s+)?(?:blank|crowd|bath|breath|salary)$/i.test(prompt) ||
          ((!named || /^illustrate/.test(verb) && !d[2] && !d[3]) && /^(?:illustrate|drawing|painting|sketching)/.test(verb))) {
          return null;
        }
        best = { at: d.index, kind: "image", prompt: prompt, sure: named || /^(?:draw|paint|sketch)$/.test(verb), alone: true, article: Boolean(d[3]) };
      }
      if (!best || best.prompt.length < 3 || MEDIA.test(best.prompt) || /^(?:please|thanks|thank you)$/i.test(best.prompt)) {
        return null;
      }

      // The words before the request. A refusal or a question about a picture makes it none. A polite
      // opening keeps it sure, and so does a greeting in a sentence of its own.
      const before = raw.slice(0, best.at);
      const lead = before.replace(/^.*[.!?]\s+/, "");
      const earlier = before.slice(0, before.length - lead.length);
      if (/\b(?:don't|dont|do not|can't|cannot|not|never|stop|without|rather than|instead of)\s+(?:\w+\s+){0,2}$/i.test(lead)) {
        return null;
      }
      const greetings = "(?:(?:" + GREET + ")\\b[\\s,.!?-]*)*";
      const polite = new RegExp("^(?:\\w+,\\s*)?" + greetings + "(?:\\w+,\\s*)?(?:(?:can|could|will|would) you (?:(?!not |help )\\w+ ){0,2}" +
        "|would you (?:mind|be able to) |is it possible to |i was wondering if (?:you|we) could |do me a favou?r and |i(?:'d| would) like you to |i (?:want|need) you to |let's |go ahead and |please )*$", "i").test(lead);
      if (!polite && /^(?:\W*(?:hey|hi|hello|ok|okay|so|and|well|um|uh)\b)*\W*(?:what|which|who|whose|when|where|why|how|explain|is|are|was|were|did|do|does|have|has|should)\b/i.test(lead)) {
        return null;
      }
      const alone = polite && new RegExp("^" + greetings + "$", "i").test(earlier);

      // The request's own words. Each test below finds a reason to ask the chat model first.
      const own = raw.slice(best.at);
      const said = own.replace(/\bthank you\b/gi, " ").replace(/\b(?:but |and |so )?(?:(?:don't|do not|please) )?make it\b/gi, " ") // "it" is the picture asked for
        .replace(/[.!?] it (?=(?:should|must|has|is|needs|can)\b)/gi, " ")
        .replace(/\bthat (?=(?:is|are|has|have|says|reads|looks|was|can|does|shows|wears)\b)/gi, " ");
      const first = best.prompt;
      const leans = /\b(?:version|more|both|all|described|before|earlier|close-?ups?|similar)\b/i.test(first) ||
        /\b(?:this|these|those|that|it|you|your|our|my|me|him|them|he|she|they|again|too|also|instead|same|another|other|else|something|anything)\b/i.test(said.replace(new RegExp("^(?:" + VERBS + "|show|give|get)\\s+me\\b", "i"), "")) ||
        /(?:^(?:.*\bof )?|\b(?:for|about|from|in|on|at|to|with|by|like|beside|near|around|over|under)\s+)(?:his|her|its|their)\b/i.test(first) ||
        (/\b(?:his|her|its|their)\b/i.test(own) && !new RegExp("\\b(?:an?|some|" + COUNT + ")\\s.*\\b(?:his|her|its|their)\\b", "i").test(own)) ||
        /\bthe (?:\w+ )?(?:first|second|third|fourth|fifth|last|previous|next|main|rest|one|story|plot|scene|character|option|answer|image|picture|photo|video|poem|message)\b|\bthe above\b/i.test(own) ||
        /\bone$|\b(?:better|bigger|smaller|darker|brighter|different)\b/i.test(first) || /\bnext\b(?! to\b)/i.test(first) || /^(?:what|how|who|where|why|when|him|her)\b/i.test(first);
      // Words that follow "draw" or "sketch" when it means writing, a choice or a room to paint. After
      // "a picture of" the same words name what the picture shows.
      const listed = Boolean(best.alone) && (/^(?:(?:the|my|some) )?(?:(?!(?:\w+ing|who|that|with|and|an?|the|on|in|at|by|for|from|to|under)\b)\w+ ){0,3}(?:names?|numbers?|winners?|cards?|lists?|schedules?|budgets?|letters?|essays?|plots?|solutions?|proofs?|code|connections?|links?|morals?|tickets?|plans?|outlines?|timelines?|ideas?|story|stories|poems?|recipes?|emails?|tables?|sentences?|paragraphs?|summary|equations?|contracts?|agreements?|invoices?|bill of|business model|hands? of)\b/i
        .test(first.replace(/\b(?:birthday|christmas|holiday|greetings?|wedding|anniversary|valentine's|thank you|business) cards?\b/gi, " ")) ||
        /^(?:the line at|will)\b/i.test(first) ||
        /^(?:\w+ )?(?:inspiration|strength|power|energy|water|money|audience|traffic|customers|visitors|voters|criticism|interest|support|boundaries)(?: (?:from|to|in|on|for|out|into|away|towards?)\b|$)/i.test(first) ||
        (/^paint/i.test(own) && /^(?:the |my |our )?(?:walls?|rooms?|fences?|ceilings?|nails|house)\b(?! of\b)/i.test(first)));
      const worded = listed ||
        /\b(?:charts?|graphs?|diagrams?|flow ?charts?|docker|container|disk|iso|backup|boot)\b/i.test(first) ||
        /\b(?:and|then) (?:calculate|compute|count|find|solve|work out|write|tell|give|describe|list|say|read|compare|translate|summari[sz]e|explain|send|email|post|save|show|label|what|who|when|where|do|does|can|could|is|are)\b/i.test(first) ||
        /\b(?:(?:in|as|using)\s+(?:(?:an?|plain|pure|some)\s+)?|with\s+(?:(?:plain|pure)\s+)?)(?:svg|ascii|html|css|code|python|javascript|canvas|mermaid|latex|markdown|emojis?|text|words|characters)\b/i.test(own);
      // A sentence before or after the request that asks for something else, or takes it back, and an
      // opening that reports a request or asks for help with one ("help me draw").
      const other = /\b(?:tell|write|translate|explain|describe|list|give|say|read|compare|summari[sz]e|calculate|find|what(?! an?\b)|who|why|how|when|where)\b|\?/i;
      const trailing = (/[.!?]\s+(.+)$/.exec(own) || ["", ""])[1];
      const task = other.test(earlier.replace(/\bhow are you\b\??/i, "")) || other.test(trailing) || /\b(?:never mind|don't|do not|cancel|stop)\b/i.test(trailing) || /^i like$/i.test(best.verb || "") ||
        (!polite && /\b(?:write|code|tell|explain|describe|give|help|helped|asked|asks|told|says?|said|try|tried|trying|learn|learning|teach|i|he|she|they|we)\b/i.test(lead));
      const doubt = /\b(?:between|or|then|explains?|why|how|random|typical|average|ideal|training|tutorial|marketing|promo(?:tional)?|profile)\b|\bfrom (?:this|these|the)\b/i.test(first) ||
        /[.!?]\s+(?!(?:it (?:should|must|has|is|needs|can)|make it|use|please|thanks?)\b)\w/i.test(own);
      // In a conversation "the", a name, or a subject with no article can point back at what was said.
      // A place after "in" does not.
      const points = Boolean(talked) &&
        (/\bthe\b/i.test(own.replace(/\b(?:in|at|on) the (?:snow|rain|sun|woods|forest|sky|sea|ocean|beach|desert|city|dark|night|air|water|wind|mountains|morning|evening)\b|\bthe background\b/gi, " ")) ||
          /[a-z0-9,'"] [A-Z][a-z]/.test(own.replace(/\b(?:in|at|near) [A-Z]\w+/g, " ")) ||
          !(best.article || new RegExp("^(?:for\\s+|with\\s+)?(?:an?|the|some|" + COUNT + ")\\s", "i").test(best.subject || first)));
      const words = worded || task;
      return { kind: best.kind, prompt: first, sure: best.sure && alone && !leans && !words && !doubt && !points, words: words };
    }

    // looksLikeMediaRefusal reports whether a chat answer says the model cannot make pictures.
    function looksLikeMediaRefusal(answer) {
      return /\b(?:cannot|can't|unable to|not (?:able|capable|equipped|designed|built)|won't be able|lack|do(?: not|n't) (?:have|generate|create|make|draw|produce)|no way to|text-(?:only|based)|language model)\b[\s\S]{0,80}\b(?:images?|pictures?|draw|generate|videos?|visuals?|visual|media)\b/i.test(String(answer || "").replace(/\u2019/g, "'"));
    }

    // ---- Portable conversations (#28) & portable AI personas (#29) ----

    function slugFilename(name, fallback) {
      const cleaned = String(name || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40);
      return cleaned || fallback;
    }

    function downloadTextFile(filename, text, mime) {
      const blob = new Blob([text], { type: mime });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = filename;
      a.hidden = true;
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    }

    function buildConversationPayload(p) {
      const convo = convos[p.id];
      const boxes = [];
      const models = [];
      const turns = [];
      for (const t of convo.turns) {
        if (!t || (t.role !== "user" && t.role !== "assistant")) {
          continue;
        }
        const item = { role: t.role, content: String(t.content || "") };
        if (t.role === "user" && t.imageCount > 0) {
          item.image_count = t.imageCount;
        }
        if (t.role === "assistant") {
          if (t.box) {
            item.box = t.box;
            if (!boxes.includes(t.box)) {
              boxes.push(t.box);
            }
          }
          if (t.model) {
            item.model = t.model;
            if (!models.includes(t.model)) {
              models.push(t.model);
            }
          }
          if (Array.isArray(t.tools) && t.tools.length) {
            item.tools = t.tools.slice();
          }
        }
        turns.push(item);
      }
      const contact = { id: p.id, name: p.name, custom: Boolean(p.persona) };
      if (p.persona) {
        contact.persona = p.persona;
      }
      const payload = {
        format: CHAT_FORMAT,
        version: FILE_VERSION,
        saved_at: new Date().toISOString(),
        contact: contact,
        provenance: {
          boxes: boxes,
          models: models,
          note: "Saved locally on this device. Holds original prompts and model outputs; API key omitted.",
        },
        turns: turns,
      };
      if (convo.lastUsage && Number.isFinite(convo.lastUsage.prompt_tokens) && Number.isFinite(convo.lastUsage.completion_tokens)) {
        payload.last_usage = {
          prompt_tokens: convo.lastUsage.prompt_tokens,
          completion_tokens: convo.lastUsage.completion_tokens,
        };
      }
      return payload;
    }

    function buildMarkdownTranscript(p) {
      const payload = buildConversationPayload(p);
      const lines = [
        "# Public AI Messenger Transcript: " + payload.contact.name,
        "",
        "- Exported: " + payload.saved_at,
        "- Gateway: " + state.gatewayName,
        "- Hero Boxes: " + (payload.provenance.boxes.length ? payload.provenance.boxes.join(", ") : "none recorded"),
        "- Models: " + (payload.provenance.models.length ? payload.provenance.models.join(", ") : "none recorded"),
        "- Provenance: " + payload.provenance.note,
      ];
      if (payload.last_usage) {
        lines.push("- Last reported token usage: " + payload.last_usage.prompt_tokens + " prompt + " + payload.last_usage.completion_tokens + " completion");
      }
      if (p.persona) {
        lines.push("- Persona mode: imported persona (reconstructed context; zero retained memory)");
      }
      lines.push("", "---", "");
      let prevBox = "";
      for (const t of payload.turns) {
        if (t.role === "user") {
          lines.push("### You", "", t.content, "");
        } else {
          if (t.box && prevBox && t.box !== prevBox) {
            lines.push("> Context carried from " + prevBox + " to " + t.box + (t.model ? " (" + t.model + ")" : ""), "");
          }
          if (t.box) {
            prevBox = t.box;
          }
          const meta = [];
          if (t.box) {
            meta.push("box: " + t.box);
          }
          if (t.model) {
            meta.push("model: " + t.model);
          }
          if (Array.isArray(t.tools) && t.tools.length) {
            meta.push("tools: " + t.tools.join(", "));
          }
          lines.push("### " + payload.contact.name + (meta.length ? " (" + meta.join(" · ") + ")" : ""), "", t.content, "");
        }
      }
      return lines.join("\n");
    }

    function saveConversationJSON(p) {
      if (!p || p.isGroup) {
        note(state.preset, "system", "Switch to an assistant or persona contact to save a conversation.");
        return;
      }
      const payload = buildConversationPayload(p);
      const stamp = payload.saved_at.slice(0, 10);
      const name = slugFilename(p.name, "chat") + "-" + stamp + ".ctchat.json";
      downloadTextFile(name, JSON.stringify(payload, null, 2) + "\n", "application/json;charset=utf-8");
      note(p, "meta", "Saved " + name + " on this device (API key omitted; " + payload.turns.length + " turns).");
    }

    function exportConversationMarkdown(p) {
      if (!p || p.isGroup) {
        note(state.preset, "system", "Switch to an assistant or persona contact to export a transcript.");
        return;
      }
      const md = buildMarkdownTranscript(p);
      const stamp = new Date().toISOString().slice(0, 10);
      const name = slugFilename(p.name, "transcript") + "-" + stamp + ".md";
      downloadTextFile(name, md, "text/markdown;charset=utf-8");
      note(p, "meta", "Exported readable transcript " + name + " on this device (API key omitted).");
    }

    function validatePersonaObject(data) {
      if (!data || typeof data !== "object" || Array.isArray(data)) {
        return { error: "Could not read persona file. Pick a file that this page saved." };
      }
      if (data.format !== PERSONA_FORMAT) {
        return { error: "Unrecognized persona file format." };
      }
      if (typeof data.version !== "number" || !Number.isInteger(data.version) || data.version < 1) {
        return { error: "Persona file is missing a valid format version." };
      }
      if (data.version > FILE_VERSION) {
        return { error: "This persona file uses a newer format version (v" + data.version + ") than this page supports (v" + FILE_VERSION + ")." };
      }
      const name = typeof data.name === "string" ? data.name.trim().slice(0, 80) : "";
      const sys = typeof data.system_prompt === "string" ? data.system_prompt.trim() : "";
      if (!name || !sys) {
        return { error: "Persona file must include both a name and a system_prompt." };
      }
      const summary = typeof data.summary === "string" ? data.summary.trim() : "";
      const prov = data.provenance && typeof data.provenance === "object" ? {
        box: typeof data.provenance.box === "string" ? data.provenance.box.slice(0, 80) : "",
        model: typeof data.provenance.model === "string" ? data.provenance.model.slice(0, 120) : "",
        written_at: typeof data.provenance.written_at === "string" ? data.provenance.written_at.slice(0, 40) : "",
        source_contact: typeof data.provenance.source_contact === "string" ? data.provenance.source_contact.slice(0, 80) : "",
      } : { box: "", model: "", written_at: "", source_contact: "" };
      return {
        persona: {
          format: PERSONA_FORMAT,
          version: FILE_VERSION,
          saved_at: typeof data.saved_at === "string" ? data.saved_at : "",
          name: name,
          system_prompt: sys,
          summary: summary,
          context_kind: "reconstructed_context",
          summary_truncated: Boolean(data.summary_truncated),
          integrity_guardrails: Boolean(data.integrity_guardrails),
          voice: typeof data.voice === "string" ? data.voice.trim().slice(0, 80) : "",
          provenance: prov,
        },
      };
    }

    function ensurePersonaContact(personaObj) {
      const baseSlug = slugFilename(personaObj.name, "persona");
      let id = "persona-" + baseSlug;
      const existing = PRESETS.find((x) => x.id === id);
      if (existing) {
        existing.name = personaObj.name;
        existing.system = personaObj.system_prompt;
        existing.persona = personaObj;
        const btn = ui.contacts.querySelector('button.contact[data-preset="' + id + '"]');
        if (btn) {
          for (const nameEl of btn.querySelectorAll(".contact-name, .brief")) {
            nameEl.textContent = personaObj.name;
          }
        }
        return existing;
      }
      const p = {
        id: id,
        name: personaObj.name,
        avatar: "/_/img/logo-128.png",
        system: personaObj.system_prompt,
        persona: personaObj,
      };
      PRESETS.push(p);
      const convoEl = document.createElement("div");
      convoEl.className = "convo";
      convoEl.dataset.preset = p.id;
      convoEl.hidden = true;
      ui.transcript.append(convoEl);
      convos[p.id] = { turns: [], el: convoEl, warned: false, urls: [], lastServed: null, lastUsage: null };

      const li = document.createElement("li");
      const btn = el("button", "contact");
      btn.type = "button";
      btn.dataset.preset = p.id;
      btn.setAttribute("aria-pressed", "false");
      const pane = el("span", "pane"); // the guest room
      for (const [cls, src, w, h] of [["walls", "/_/img/room-common.webp", 360, 140], ["guest", p.avatar, 64, 64]]) {
        const img = document.createElement("img");
        img.className = cls;
        img.src = src;
        img.alt = "";
        img.width = w;
        img.height = h;
        pane.append(img);
      }
      const plate = el("span", "contact-plate");
      const brief = el("span", "brief", p.name);
      brief.setAttribute("aria-hidden", "true");
      plate.append(el("span", "contact-name", p.name), brief);
      const runs = el("span", "contact-runs", "Imported persona");
      runs.dataset.f = "runs";
      btn.append(pane, plate, runs);
      btn.addEventListener("click", () => choosePreset(p.id));
      li.append(btn);
      if (ui.groupContactItem && ui.groupContactItem.parentElement === ui.contacts) {
        ui.contacts.insertBefore(li, ui.groupContactItem);
      } else {
        ui.contacts.append(li);
      }
      return p;
    }

    // fileNote says in the conversation what became of a file, and in the Options window while that lies over it.
    function fileNote(text) {
      note(state.preset, "system", text);
      if (ui.optionsPanel.open) {
        ui.optionsStatus.textContent = text;
      }
    }

    function importPersonaData(rawText, filename) {
      let data;
      try {
        data = JSON.parse(rawText);
      } catch (e) {
        fileNote("Could not read " + (filename || "persona file") + ". Pick a file that this page saved.");
        return false;
      }
      const checked = validatePersonaObject(data);
      if (checked.error) {
        fileNote(checked.error);
        return false;
      }
      const p = ensurePersonaContact(checked.persona);
      revokeURLs(convos[p.id]);
      convos[p.id].turns = [];
      convos[p.id].warned = false;
      convos[p.id].lastServed = null;
      convos[p.id].lastUsage = null;
      hint(p);
      choosePreset(p.id);
      showOptions(false);
      scrollDown(true);
      return true;
    }

    function importPersonaFile(file) {
      if (!file) {
        return;
      }
      if (file.size > MAX_PERSONA_FILE_BYTES) {
        fileNote("Persona file exceeds the 512 KB limit.");
        return;
      }
      file.text().then((txt) => importPersonaData(txt, file.name)).catch(() => {
        fileNote("Could not read " + (file.name || "persona file") + ".");
      });
    }

    function loadConversationData(rawText, filename) {
      let data;
      try {
        data = JSON.parse(rawText);
      } catch (e) {
        fileNote("Could not read " + (filename || "file") + ". Pick a file that this page saved.");
        return false;
      }
      if (!data || typeof data !== "object" || Array.isArray(data)) {
        fileNote("Could not read " + (filename || "file") + ". Pick a file that this page saved.");
        return false;
      }
      if (data.format !== CHAT_FORMAT) {
        fileNote("Could not read " + (filename || "file") + ". Pick a file that this page saved.");
        return false;
      }
      if (typeof data.version !== "number" || !Number.isInteger(data.version) || data.version < 1) {
        fileNote("Could not read " + (filename || "file") + ": missing format version.");
        return false;
      }
      if (data.version > FILE_VERSION) {
        fileNote("This saved file uses a newer format version (v" + data.version + ") than this page supports (v" + FILE_VERSION + ").");
        return false;
      }
      if (!Array.isArray(data.turns)) {
        fileNote("Could not read " + (filename || "file") + ": turns must be an array.");
        return false;
      }
      const cleanTurns = [];
      for (const t of data.turns) {
        if (!t || (t.role !== "user" && t.role !== "assistant") || typeof t.content !== "string") {
          fileNote("Could not read " + (filename || "file") + ": only user and assistant text turns are accepted.");
          return false;
        }
        cleanTurns.push({
          role: t.role,
          content: t.content,
          box: typeof t.box === "string" ? t.box.slice(0, 80) : "",
          model: typeof t.model === "string" ? t.model.slice(0, 120) : "",
          imageCount: typeof t.image_count === "number" && t.image_count > 0 ? Math.min(4, Math.floor(t.image_count)) : 0,
          tools: Array.isArray(t.tools) ? t.tools.filter((x) => typeof x === "string").slice(0, 8) : [],
        });
      }

      let targetPreset = state.preset.isGroup ? PRESETS[0] : state.preset;
      const contact = data.contact && typeof data.contact === "object" ? data.contact : null;
      if (contact && contact.persona) {
        const checked = validatePersonaObject(contact.persona);
        if (checked.error) {
          fileNote("The persona in this file could not be read: " + checked.error);
          return false;
        }
        targetPreset = ensurePersonaContact(checked.persona);
      } else if (contact && typeof contact.id === "string") {
        const found = PRESETS.find((x) => x.id === contact.id && !x.isGroup);
        if (found) {
          targetPreset = found;
        }
      }

      const convo = convos[targetPreset.id];
      revokeURLs(convo);
      convo.turns = [];
      convo.warned = false;
      convo.lastServed = null;
      convo.lastUsage = null;
      convo.el.replaceChildren();
      if (targetPreset.persona) {
        convo.el.append(renderPersonaOverview(targetPreset));
      }

      let lastBox = "";
      let lastModel = "";
      for (const t of cleanTurns) {
        if (t.role === "user") {
          const out = line(targetPreset, "You", "you");
          out.textContent = t.content;
        } else {
          const out = line(targetPreset, targetPreset.name, "them");
          render(out, t.content, true);
          if (t.box) {
            lastBox = t.box;
            lastModel = t.model;
          }
          addAnswerActions(targetPreset, t.content, "", [], t.box, t.model);
        }
        convo.turns.push(t);
      }
      if (lastBox) {
        convo.lastServed = { box: lastBox, model: lastModel };
      }
      if (data.last_usage && Number.isFinite(data.last_usage.prompt_tokens) && Number.isFinite(data.last_usage.completion_tokens)) {
        convo.lastUsage = {
          prompt_tokens: data.last_usage.prompt_tokens,
          completion_tokens: data.last_usage.completion_tokens,
        };
      }
      choosePreset(targetPreset.id);
      const activeBoxLabel = state.box ? boxLabelName(state.box) : "the selected box";
      const activeModelLabel = state.model ? " (" + state.model + ")" : "";
      note(targetPreset, "meta", "Loaded " + cleanTurns.length + " turns from " + (filename || "saved file") + ". Next messages will go to " + activeBoxLabel + activeModelLabel + ".");

      const ctxLen = state.box && state.model && state.box.contexts ? (state.box.contexts.get(state.model) || 0) : 0;
      if (ctxLen > 0 && convo.lastUsage && (convo.lastUsage.prompt_tokens + convo.lastUsage.completion_tokens) >= 0.8 * ctxLen) {
        convo.warned = true;
        note(targetPreset, "near", "This loaded conversation is already near " + activeBoxLabel + "'s " + num(ctxLen) + "-token context. The model may trim older turns on the next message.");
      }
      showOptions(false);
      scrollDown(true);
      return true;
    }

    function loadConversationFile(file) {
      if (!file) {
        return;
      }
      if (file.size > MAX_CHAT_FILE_BYTES) {
        fileNote("Saved conversation file exceeds the 5 MB limit.");
        return;
      }
      file.text().then((txt) => loadConversationData(txt, file.name)).catch(() => {
        fileNote("Could not read " + (file.name || "saved file") + ".");
      });
    }

    function parseGeneratedPersona(raw) {
      const text = String(raw || "").trim();
      if (!text) {
        return null;
      }
      const fenced = /```(?:json)?\s*([\s\S]*?)```/i.exec(text);
      const candidate = fenced ? fenced[1].trim() : text;
      const start = candidate.indexOf("{");
      const end = candidate.lastIndexOf("}");
      if (start >= 0 && end > start) {
        try {
          const obj = JSON.parse(candidate.slice(start, end + 1));
          if (obj && typeof obj === "object" && !Array.isArray(obj)) {
            const name = typeof obj.name === "string" ? obj.name.trim().slice(0, 80) : "";
            const sys = typeof obj.system_prompt === "string" ? obj.system_prompt.trim() : "";
            const sum = typeof obj.summary === "string" ? obj.summary.trim() : "";
            if (name || sys || sum) {
              return { name: name, system_prompt: sys, summary: sum };
            }
          }
        } catch (e) {}
      }
      return { name: "", system_prompt: "", summary: text };
    }

    function openPersonaEditor(p) {
      if (!ui.personaEditor) {
        return;
      }
      const src = p && !p.isGroup ? p : PRESETS[0];
      showOptions(true);
      ui.personaEditor.hidden = false;
      const hasTurns = convos[src.id] && convos[src.id].turns.length > 0;
      ui.personaName.value = src.persona ? src.persona.name : (hasTurns ? "" : src.name);
      ui.personaVoice.value = src.persona && src.persona.voice ? src.persona.voice : "";
      ui.personaSystem.value = src.persona ? (src.system || "") : (hasTurns ? "" : (src.system || ""));
      ui.personaSummary.value = src.persona && src.persona.summary ? src.persona.summary : "";
      ui.personaGuardrails.checked = src.persona ? Boolean(src.persona.integrity_guardrails) : true;
      state.personaDraft = {
        truncated: Boolean(src.persona && src.persona.summary_truncated),
        box: src.persona && src.persona.provenance ? src.persona.provenance.box : "",
        model: src.persona && src.persona.provenance ? src.persona.provenance.model : "",
        writtenAt: src.persona && src.persona.provenance ? src.persona.provenance.written_at : "",
        sourceContact: src.name,
      };
      if (ui.personaContinue) {
        ui.personaContinue.hidden = !state.personaDraft.truncated;
      }
      setText(ui.personaStatus, hasTurns
        ? "Click Generate from chat to synthesize name, system prompt, and summary dynamically from this conversation, then download."
        : "Fill in the fields or chat first, then click Download .persona.json (API key omitted).");
      if (ui.optionsPanel) {
        const body = ui.optionsPanel.querySelector(".options-body");
        if (body) {
          body.scrollTop = ui.personaEditor.offsetTop;
        }
      }
      ui.personaName.focus();
      if (hasTurns && !src.persona && key && !state.busy && !state.recorder) {
        generatePersonaSummary(false);
      }
    }

    async function generatePersonaSummary(isContinue) {
      if (state.busy || state.recorder) {
        return;
      }
      const p = state.preset.isGroup ? PRESETS[0] : state.preset;
      const target = checkReady(p, "chat");
      if (!target) {
        setText(ui.personaStatus, "Connect an API key and online chat box first.");
        return;
      }
      const convo = convos[p.id];
      if (!convo.turns.length && !isContinue) {
        setText(ui.personaStatus, "Send at least one turn first, or write your own persona fields below.");
        return;
      }
      const transcriptText = convo.turns.map((t) =>
        (t.role === "user" ? "Human: " : p.name + ": ") + String(t.content || "")
      ).join("\n\n").slice(-16000);
      const existing = ui.personaSummary.value.trim();
      const promptMsg = isContinue
        ? "Continue the reconstructed context summary right where it stopped. Keep it concise and factual.\n\nSummary so far:\n" + existing + "\n\nConversation:\n" + transcriptText
        : "Synthesize a portable AI persona dynamically from the conversation below. Reply with ONLY valid JSON having three string keys: \"name\" (short persona name emerging from the chat), \"system_prompt\" (reusable instructions capturing the persona's tone, role, and style), and \"summary\" (concise reconstructed context under 250 words without claiming retained memory).\n\nConversation:\n" + transcriptText;

      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      armStopGuard();
      showButtons();
      setText(ui.personaStatus, isContinue ? "Continuing summary..." : "Synthesizing persona from conversation...");
      let servedBox = target.box.isPool ? "" : target.box.name;
      let servedModel = target.model;
      try {
        const res = await callBox(target.box.api, "/chat/completions", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            model: target.model,
            messages: [
              { role: "system", content: "You extract portable AI personas and concise reconstructed context summaries from conversations. Ground everything in the transcript and do not invent memories." },
              { role: "user", content: promptMsg },
            ],
            max_tokens: workflowMaxTokens(1536),
            stream: false,
          }),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          servedBox = hBox;
        }
        if (hModel) {
          servedModel = hModel;
        }
        if (!res.ok) {
          setText(ui.personaStatus, await readError(res, resolvedBox(servedBox, target.box)));
        } else {
          const data = await res.json();
          if (data && data.communitytokens) {
            if (data.communitytokens.node) {
              servedBox = data.communitytokens.node;
            }
            if (data.communitytokens.model) {
              servedModel = data.communitytokens.model;
            }
          }
          const ch = data && Array.isArray(data.choices) ? data.choices[0] : null;
          const piece = ch ? extractMessageText(ch.message) : "";
          const cut = Boolean(ch && ch.finish_reason === "length");
          if (!piece) {
            setText(ui.personaStatus, "The model returned an empty reply.");
          } else {
            if (isContinue) {
              ui.personaSummary.value = existing ? (existing + "\n" + piece) : piece;
            } else {
              const parsed = parseGeneratedPersona(piece);
              if (parsed) {
                if (parsed.name && !ui.personaName.value.trim()) {
                  ui.personaName.value = parsed.name;
                }
                if (parsed.system_prompt) {
                  ui.personaSystem.value = parsed.system_prompt;
                } else if (!ui.personaSystem.value.trim()) {
                  ui.personaSystem.value = p.system || "";
                }
                if (parsed.summary) {
                  ui.personaSummary.value = parsed.summary;
                }
              }
            }
            state.personaDraft = {
              truncated: cut,
              box: servedBox,
              model: servedModel,
              writtenAt: new Date().toISOString(),
              sourceContact: p.name,
            };
            if (ui.personaContinue) {
              ui.personaContinue.hidden = !cut;
            }
            setText(ui.personaStatus, cut
              ? "Summary was cut short at the token limit. Click Continue summary, or download as-is (the file will mark it as cut short)."
              : "Persona ready (via " + (servedBox || boxLabelName(target.box)) + (servedModel ? " · " + servedModel : "") + "). Review and edit, then click Download .persona.json.");
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          setText(ui.personaStatus, "Could not reach " + boxLabelName(target.box) + ". Check the connection and try again.");
        }
      } finally {
        state.busy = null;
        clearStopGuard();
        showButtons();
        statusPoller.now();
      }
    }

    function downloadPersonaFromEditor() {
      const name = ui.personaName.value.trim();
      if (!name) {
        setText(ui.personaStatus, "Enter a persona name first (or click Generate from chat).");
        ui.personaName.focus();
        return;
      }
      const sys = ui.personaSystem.value.trim() || ("You are " + name + ", a helpful conversational persona.");
      const nowISO = new Date().toISOString();
      const payload = {
        format: PERSONA_FORMAT,
        version: FILE_VERSION,
        saved_at: nowISO,
        name: name,
        system_prompt: sys,
        summary: ui.personaSummary.value.trim(),
        context_kind: "reconstructed_context",
        summary_truncated: Boolean(state.personaDraft.truncated),
        integrity_guardrails: Boolean(ui.personaGuardrails.checked),
        voice: ui.personaVoice.value.trim(),
        provenance: {
          box: state.personaDraft.box || "",
          model: state.personaDraft.model || "",
          written_at: state.personaDraft.writtenAt || nowISO,
          source_contact: state.personaDraft.sourceContact || state.preset.name,
        },
      };
      const fileName = slugFilename(name, "persona") + ".persona.json";
      downloadTextFile(fileName, JSON.stringify(payload, null, 2) + "\n", "application/json;charset=utf-8");
      setText(ui.personaStatus, "Downloaded " + fileName + " on this device (API key omitted).");
    }

    function buildSystemPrompt(p) {
      if (p.isGroup) {
        return p.system;
      }
      let base = p.system;
      if (p.persona) {
        const blocks = [base];
        if (p.persona.integrity_guardrails) {
          blocks.push(INTEGRITY_GUARDRAILS);
        }
        if (p.persona.summary) {
          blocks.push(
            "--- RECONSTRUCTED CONTEXT (from local persona file; not retained memory) ---\n" +
            p.persona.summary +
            "\n--- END RECONSTRUCTED CONTEXT ---"
          );
        }
        base = blocks.join("\n\n");
      }
      const idBlock = buildIdentityBlock(p);
      if (idBlock) {
        base = idBlock + "\n\n" + base;
      }
      const tools = [];
      if (poolHasCap("images")) {
        tools.push('When the user asks to create, generate, draw, paint, make, or render an image, picture, photo, artwork, logo, or illustration (even in casual or voice-transcribed speech like "hey can you make a picture of a cat"), reply with ONLY [[GENERATE_IMAGE: <detailed visual prompt>]] and no other words.');
      }
      if (poolHasCap("videos")) {
        tools.push('When the user asks to create, generate, animate, or make a video or clip (even in casual speech like "hey make me a video of waves"), reply with ONLY [[GENERATE_VIDEO: <detailed motion prompt>]] and no other words.');
      }
      if (ON_SITE && onlineChatCandidates().length >= 2) {
        tools.push('When the user asks to consult a quorum, council, multiple boxes, or get consensus, reply with ONLY [[QUORUM: <question>]].');
        tools.push('When the user asks to peer-review, fact-check, or verify the previous answer on other boxes, reply with ONLY [[PEER_REVIEW: <optional focus>]].');
      }
      if (!tools.length) {
        return base;
      }
      return base + "\n\nThe community compute pool can run multimodal and multi-box workflows directly. " + tools.join(" ") +
        " Do not claim to be text-only or unable to generate media when asked; emit the tag instead. For normal conversation, answer normally.";
    }

    // buildHistoryMessages serializes the full conversation for the next request so context
    // carries cleanly across different boxes and models. Older image turns become compact text
    // notes (the assistant's visual description remains in history), keeping follow-ups compatible
    // with text-only boxes while sending currentImages as OpenAI image_url parts.
    function buildHistoryMessages(p, currentText, currentImages) {
      const convo = convos[p.id];
      const out = [{ role: "system", content: buildSystemPrompt(p) }];
      for (const turn of convo.turns) {
        if (turn.role === "user" && turn.imageCount > 0) {
          const prefix = "[Attached " + turn.imageCount + (turn.imageCount === 1 ? " photo" : " photos") + "] ";
          out.push({ role: "user", content: prefix + turn.content });
        } else {
          out.push({ role: turn.role, content: turn.content });
        }
      }
      if (currentImages && currentImages.length > 0) {
        const parts = [{ type: "text", text: currentText }];
        for (const img of currentImages) {
          parts.push({ type: "image_url", image_url: { url: img.dataUrl } });
        }
        out.push({ role: "user", content: parts });
      } else {
        out.push({ role: "user", content: currentText });
      }
      return out;
    }

    // cutOff puts the line under an answer that stopped at the token limit, cap (0 when the page
    // has not heard it), with a Continue button that asks the model to go on. The button goes once
    // it is used or another message is sent in the conversation; the line stays.
    function cutOff(p, cap) {
      const n = el("p", "cutoff");
      const b = el("button", "btn", "Continue");
      b.type = "button";
      b.addEventListener("click", () => send(CONTINUE));
      n.append(el("span", "", cap ? "This answer stopped at the " + num(cap) + "-token limit." : "This answer stopped at the token limit."),
        " ", b);
      convos[p.id].el.append(n);
      scrollDown(false);
    }

    // dropContinue removes the last answer's Continue button: a new turn, Continue's own included,
    // ends what it offered.
    function dropContinue(convo) {
      for (const b of convo.el.querySelectorAll(".cutoff button")) {
        b.remove();
      }
    }

    // runMediaTurn makes the image or video that text asked for, then puts the turn in the history.
    // box and model are those of the chat that led here, "" when none did. A request that failed or
    // was stopped stays out of the history, as a failed chat does. Try again runs the whole turn
    // once more, so a retried image is in the history too.
    async function runMediaTurn(p, req, text, imageCount, box, model) {
      const run = req.kind === "video" ? runVideo : runImage;
      const retry = () => runMediaTurn(p, req, text, imageCount, box, model);
      if (await run(p, req.prompt, { skipUserLine: true, retry: retry })) {
        convos[p.id].turns.push(
          { role: "user", content: text, imageCount: imageCount },
          { role: "assistant", content: "[Generated " + req.kind + ": " + req.prompt + "]", box: box, model: model }
        );
      }
    }

    // send sends the message typed in the box (plus any attached photos), or asked when it is
    // given (Continue or Regenerate), which leaves what is typed in the box as it is.
    async function send(asked, extraImages, opts) {
      if (state.busy) {
        return;
      }
      const p = state.preset;
      if (p.isGroup && asked === undefined) {
        sendRoomInput();
        return;
      }
      const typed = asked === undefined;
      const fresh = typed || Boolean(opts && opts.spoken); // a new request, typed or spoken; Continue, Regenerate and a retry are not
      let text = typed ? ui.message.value.trim() : asked;
      const attached = typed ? state.pendingImages.slice() : (Array.isArray(extraImages) ? extraImages.slice() : []);
      if (!text && attached.length === 0) {
        ui.message.focus();
        return;
      }
      if (!text && attached.length > 0) {
        text = attached.length === 1 ? "Describe this photo." : "Describe these photos.";
      }
      if (typed && attached.length === 0) {
        closeAutocomplete();
        if (text.startsWith("//")) {
          text = text.slice(1);
        } else if (/^\/[A-Za-z]/.test(text)) {
          const sp = text.search(/\s/);
          const cmdName = (sp < 0 ? text.slice(1) : text.slice(1, sp)).toLowerCase();
          const cmdArg = sp < 0 ? "" : text.slice(sp + 1).trim();
          const cmd = findCommand(cmdName);
          if (!cmd) {
            const best = closestCommand(cmdName);
            const out = cmdLine(p);
            render(out, "Unknown command: " + text + ". Closest command: /" + best.name + ". Type /help to list all commands.", true);
            scrollDown(true);
            ui.message.focus();
            return;
          }
          ui.message.value = "";
          cmd.handler(p, cmdArg, text);
          scrollDown(true);
          ui.message.focus();
          return;
        }
        if (state.composeMode === "image" || state.composeMode === "video") {
          const mode = state.composeMode;
          setComposeMode("chat");
          ui.message.value = "";
          if (mode === "image") {
            runImage(p, text);
          } else {
            runVideo(p, text);
          }
          scrollDown(true);
          ui.message.focus();
          return;
        }
      }
      const convo = convos[p.id];
      const quorumOnline = ON_SITE && onlineChatCandidates().length >= 2;
      const directWF = fresh && quorumOnline ? detectDirectWorkflowIntent(text, convo) : null;
      // A clear request for an image or a video goes straight to the box that makes it, typed or
      // spoken, so a slow or silent chat box cannot hold it up (ADR 0055).
      const directMedia = fresh && !directWF && attached.length === 0 ? detectDirectMediaIntent(text, convo.turns.length > 0) : null;
      if (directMedia && directMedia.sure) {
        const mediaCap = directMedia.kind === "video" ? "videos" : "images";
        if (poolHasCap(mediaCap)) {
          if (!checkReady(p, mediaCap)) {
            endVoiceTurn(p, "failed", "The " + directMedia.kind + " could not be made.");
            return;
          }
          dropContinue(convo);
          line(p, "You", "you").textContent = text;
          if (typed) {
            ui.message.value = "";
          }
          if (state.lastVoiceBox) {
            showChainPill(p, [directMedia.kind + " request"]);
          }
          await runMediaTurn(p, directMedia, text, 0, "", "");
          return;
        }
      }
      const target = checkReady(p, "chat");
      if (!target) {
        endVoiceTurn(p, "failed", "Chat is not available right now.");
        return;
      }
      const box = target.box;
      const model = target.model;
      const cap = state.maxTokens; // the cap this answer runs under, as the page last heard it
      const context = box.contexts.get(model) || 0; // the model's context, 0 when the card gives none
      dropContinue(convo);
      clearRetries(convo);
      const savedImages = attached.map((i) => ({ name: i.name, dataUrl: i.dataUrl, previewUrl: i.previewUrl }));

      // Natural-language & voice shortcut for multi-box quorum and peer review so speaking
      // "ask the quorum..." or "peer review your last answer" dispatches immediately without
      // an extra single-box round trip (supporting attached photos for Multimodal Vision Quorum).
      if (directWF) {
        if (directWF.kind === "peer_review") {
          const last = lastTurnPair(p);
          if (last) {
            if (typed) {
              ui.message.value = "";
              clearPendingImages(false);
            }
            await runPeerReview(p, last.question, last.answer, last.images, last.box, directWF.prompt, { userLine: text });
            return;
          }
        }
        if (directWF.kind === "quorum") {
          const userOut = line(p, "You", "you");
          userOut.textContent = text;
          if (attached.length > 0) {
            const gal = el("div", "attach-gallery");
            for (const imgItem of attached) {
              const thumb = el("img", "attach-thumb");
              if (imgItem.previewUrl) {
                convo.urls.push(imgItem.previewUrl);
                thumb.src = imgItem.previewUrl;
              } else if (imgItem.dataUrl) {
                thumb.src = imgItem.dataUrl;
              }
              thumb.alt = imgItem.name || "Attached photo";
              gal.append(thumb);
            }
            userOut.append(gal);
          }
          if (typed) {
            ui.message.value = "";
            clearPendingImages(false);
          }
          scrollDown(true);
          await runCouncil(p, directWF.prompt, text, savedImages, { skipUserLine: true });
          return;
        }
      }

      const messages = buildHistoryMessages(p, text, attached);
      const clientTools = buildClientTools(box);
      const userOut = line(p, "You", "you");
      userOut.textContent = text;
      if (attached.length > 0) {
        const gal = el("div", "attach-gallery");
        for (const imgItem of attached) {
          const thumb = el("img", "attach-thumb");
          if (imgItem.previewUrl) {
            if (typed) {
              convo.urls.push(imgItem.previewUrl);
            }
            thumb.src = imgItem.previewUrl;
          } else if (imgItem.dataUrl) {
            thumb.src = imgItem.dataUrl;
          }
          thumb.alt = imgItem.name || "Attached photo";
          thumb.addEventListener("load", () => scrollDown(true));
          gal.append(thumb);
        }
        userOut.append(gal);
      }
      if (typed) {
        ui.message.value = "";
        clearPendingImages(false);
      }
      scrollDown(true);
      const waiting = startWaiting(p, "Waiting for " + boxLabelName(box) + ".", box);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: p };
      const limit = voiceLimit(p, ctl, VOICE_CHAT_WAIT_MS); // for the first token of each round
      armStopGuard();
      showButtons();
      convo.el.setAttribute("aria-busy", "true");

      const t0 = performance.now();
      let first = 0;
      let usage = null;
      let finish = ""; // the engine's finish_reason; "length" when the answer stopped at the cap
      let failure = "";
      let failStatus = 0;
      let answer = "";
      let answerEl = null;
      let toolCallList = [];
      let usedTools = [];
      let bufferingDirective = poolHasCap("images") || poolHasCap("videos") || (ON_SITE && onlineChatCandidates().length >= 2);
      let servedBox = box.isPool ? "" : box.name;
      let servedModel = box.isPool && model === "auto" ? "" : model;
      let handoffShown = false;
      const showHandoffIfNeeded = () => {
        if (handoffShown || !ON_SITE || !convo.lastServed || !servedBox || convo.lastServed.box === servedBox) {
          return;
        }
        handoffShown = true;
        const h = el("p", "handoff");
        const parts = ["Context carried from ", { iso: convo.lastServed.box }, " to ", { iso: servedBox }];
        if (servedModel) {
          parts.push(" · ", { iso: servedModel });
        }
        setParts(h, parts);
        if (answerEl && answerEl.parentElement) {
          answerEl.parentElement.before(h);
        } else {
          convo.el.append(h);
        }
      };
      const collectToolCalls = (tcs) => {
        if (!Array.isArray(tcs)) {
          return;
        }
        for (let k = 0; k < tcs.length; k++) {
          const tc = tcs[k];
          if (!tc) {
            continue;
          }
          const idx = typeof tc.index === "number" ? tc.index : k;
          if (!toolCallList[idx]) {
            toolCallList[idx] = { id: tc.id || ("call_" + idx), type: "function", function: { name: "", arguments: "" } };
          }
          if (tc.id) {
            toolCallList[idx].id = tc.id;
          }
          if (tc.function) {
            if (typeof tc.function.name === "string") {
              toolCallList[idx].function.name += tc.function.name;
            }
            if (typeof tc.function.arguments === "string") {
              toolCallList[idx].function.arguments += tc.function.arguments;
            }
          }
        }
      };
      const onEvent = (obj) => {
        if (obj.communitytokens) {
          if (obj.communitytokens.node) {
            servedBox = obj.communitytokens.node;
          }
          if (obj.communitytokens.model) {
            servedModel = obj.communitytokens.model;
          }
        }
        if (obj.error) {
          failure = failed(resolvedBox(servedBox, box), 0, obj);
          return;
        }
        const ch = Array.isArray(obj.choices) ? obj.choices[0] : null;
        if (ch && typeof ch.finish_reason === "string" && ch.finish_reason) {
          finish = ch.finish_reason;
        }
        const delta = ch && (ch.delta || ch.message);
        if (delta) {
          if (delta.content || delta.reasoning_content || delta.reasoning || delta.tool_calls) {
            limit.end();
          }
          if (Array.isArray(delta.tool_calls) && delta.tool_calls.length > 0) {
            collectToolCalls(delta.tool_calls);
            if (!first) {
              first = performance.now();
              clearStopGuard();
            }
            waiting.setStatic("Running tool call...");
          }
          const content = typeof delta.content === "string" ? delta.content : "";
          const reasoning = delta.reasoning_content || delta.reasoning;
          if ((content || reasoning) && !first) {
            first = performance.now();
            clearStopGuard();
          }
          if (reasoning && !answerEl) { // reasoning before any answer: the model is thinking
            waiting.setStatic("Thinking.");
          }
          if (content) {
            answer += content;
            if (bufferingDirective) {
              const trimmedLead = answer.trimStart();
              if ((trimmedLead.length > 0 && !trimmedLead.startsWith("[")) || answer.length > 260) {
                bufferingDirective = false;
              } else {
                return;
              }
            }
            if (!answerEl) {
              waiting.stop();
              showHandoffIfNeeded();
              answerEl = line(p, assistantDisplayName(p), "them");
            }
            render(answerEl, answer);
            scrollDown(false);
          }
        }
        if (obj.usage) {
          usage = obj.usage;
        }
      };
      const sendChatRound = async (reqBody, apiBase) => {
        const res = await callBox(apiBase || box.api, "/chat/completions", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(reqBody),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          servedBox = hBox;
        }
        if (hModel) {
          servedModel = hModel;
        }
        if (!res.ok) {
          failStatus = res.status;
          failure = await readError(res, resolvedBox(servedBox, box));
        } else if ((res.headers.get("Content-Type") || "").includes("text/event-stream")) {
          await readStream(res, onEvent);
        } else {
          onEvent(await res.json());
        }
      };
      let pendingWorkflowTool = null;
      try {
        const firstPayload = { model: model, messages: messages, stream: true };
        if (clientTools.length > 0) {
          firstPayload.tools = clientTools;
          firstPayload.tool_choice = "auto";
        }
        await sendChatRound(firstPayload);
        const called = toolCallList.filter((tc) => tc && tc.function && tc.function.name);
        if (!failure && !ctl.signal.aborted && called.length > 0) {
          const actionNames = ["generate_image", "generate_video", "ask_community_quorum", "peer_review_last_answer"];
          const actionTC = called.find((tc) => actionNames.includes(tc.function.name));
          if (actionTC) {
            let parsedArgs = {};
            try {
              parsedArgs = actionTC.function.arguments ? JSON.parse(actionTC.function.arguments) : {};
            } catch (e) {
              parsedArgs = {};
            }
            pendingWorkflowTool = { name: actionTC.function.name, args: parsedArgs };
          } else {
            // Execute deterministic local browser tools and send their results back for a grounded answer.
            const toolMsgs = [];
            for (const tc of called) {
              const fn = tc.function.name;
              usedTools.push(fn);
              const outStr = runLocalTool(fn, tc.function.arguments);
              toolMsgs.push({ role: "tool", tool_call_id: tc.id, content: outStr });
            }
            answer = "";
            if (answerEl && answerEl.parentElement) {
              answerEl.parentElement.remove();
              answerEl = null;
            }
            bufferingDirective = false;
            toolCallList = [];
            const followMessages = messages.concat([{ role: "assistant", content: null, tool_calls: called }], toolMsgs);
            const toolTarget = resolvedBox(servedBox, box);
            const followApi = toolTarget && toolTarget.api ? toolTarget.api : box.api;
            const followModel = toolTarget && toolTarget.api && servedModel ? servedModel : model;
            limit.start();
            await sendChatRound({ model: followModel, messages: followMessages, stream: true }, followApi);
          }
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      limit.end();
      if (limit.passed) {
        failure = boxLabelName(resolvedBox(servedBox, box)) + ": the answer took too long.";
      }
      const stopped = ctl.signal.aborted && !limit.passed;
      if (answerEl) { // the answer has ended, done, cut short or stopped: a fence still open is code
        render(answerEl, answer, true);
      }
      waiting.stop();
      state.busy = null;
      clearStopGuard();
      convo.el.removeAttribute("aria-busy");
      showButtons();

      if (stopped) {
        if (answer) {
          convo.turns.push(
            { role: "user", content: text, imageCount: attached.length },
            { role: "assistant", content: answer, box: servedBox, model: servedModel, images: savedImages }
          );
          if (servedBox) {
            convo.lastServed = { box: servedBox, model: servedModel };
          }
        }
        note(p, "meta", answer ? "Stopped." : "Stopped before the first token.");
        endVoiceTurn(p, "stopped");
      } else if (failure) {
        note(p, "system", failure); // the turn stays out of the history
        if (failStatus === 429 || failStatus === 503 || limit.passed) {
          addRetry(p, () => send(text, savedImages));
        }
        endVoiceTurn(p, "failed", limit.passed ? "The answer took too long." : "The answer did not come back.");
      } else if (pendingWorkflowTool) {
        if (answerEl && answerEl.parentElement) {
          answerEl.parentElement.remove();
        }
        const wf = pendingWorkflowTool;
        if (wf.name === "ask_community_quorum") {
          showChainPill(p, [servedBox ? (servedBox + " (tool: ask_community_quorum)") : "tool: ask_community_quorum", "quorum"]);
          await runCouncil(p, wf.args.question || text, text, savedImages, { skipUserLine: true });
          return;
        }
        if (wf.name === "peer_review_last_answer") {
          const last = lastTurnPair(p);
          if (last) {
            showChainPill(p, [servedBox ? (servedBox + " (tool: peer_review_last_answer)") : "tool: peer_review_last_answer", "peer review"]);
            await runPeerReview(p, last.question, last.answer, last.images, last.box, wf.args.focus || "", null);
            return;
          }
        }
        if (wf.name === "generate_video" && poolHasCap("videos")) {
          const vp = wf.args.prompt || text;
          showChainPill(p, [servedBox ? (servedBox + " (tool: generate_video)") : "tool: generate_video", "video pool"]);
          await runMediaTurn(p, { kind: "video", prompt: vp }, text, attached.length, servedBox, servedModel);
          return;
        }
        if (wf.name === "generate_image" && poolHasCap("images")) {
          const ip = wf.args.prompt || text;
          showChainPill(p, [servedBox ? (servedBox + " (tool: generate_image)") : "tool: generate_image", "image pool"]);
          await runMediaTurn(p, { kind: "image", prompt: ip }, text, attached.length, servedBox, servedModel);
          return;
        }
        note(p, "system", "The model asked for a step that no online box can do.");
        endVoiceTurn(p, "failed", "The answer did not come back.");
      } else {
        const directive = parseMediaDirective(answer);
        if (directive && directive.kind === "quorum" && ON_SITE && onlineChatCandidates().length >= 2) {
          if (answerEl && answerEl.parentElement) {
            answerEl.parentElement.remove();
          }
          await runCouncil(p, directive.prompt || text, text, savedImages, { skipUserLine: true });
          return;
        }
        if (directive && directive.kind === "peer_review" && ON_SITE && onlineChatCandidates().length >= 2) {
          const last = lastTurnPair(p);
          if (last) {
            if (answerEl && answerEl.parentElement) {
              answerEl.parentElement.remove();
            }
            await runPeerReview(p, last.question, last.answer, last.images, last.box, directive.prompt || "", null);
            return;
          }
        }
        // The image the model asked for comes first, then the one the person asked for. Where the
        // person's words can mean text, an answer in words stays unless it is a refusal.
        const wanted = attached.length === 0 ? detectDirectMediaIntent(text, convo.turns.length > 0) : null;
        const mediaReq = (directive && (directive.kind === "image" || directive.kind === "video"))
          ? directive
          : (wanted && (!wanted.words || !answer.trim() || looksLikeMediaRefusal(answer)) ? wanted : null);
        const mediaCap = mediaReq ? (mediaReq.kind === "video" ? "videos" : "images") : "";
        if (mediaReq && poolHasCap(mediaCap)) {
          if (answerEl && answerEl.parentElement) {
            answerEl.parentElement.remove();
          }
          if (servedBox) {
            convo.lastServed = { box: servedBox, model: servedModel };
          }
          note(p, "meta", "Routing " + mediaReq.kind + " request to the community pool...");
          await runMediaTurn(p, mediaReq, text, attached.length, servedBox, servedModel);
          return;
        }
        if (!answerEl) {
          showHandoffIfNeeded();
          answerEl = line(p, assistantDisplayName(p), "them");
          if (answer) {
            render(answerEl, answer, true);
          }
        }
        convo.turns.push(
          { role: "user", content: text, imageCount: attached.length },
          { role: "assistant", content: answer, box: servedBox, model: servedModel, images: savedImages, tools: usedTools.slice() }
        );
        if (servedBox) {
          convo.lastServed = { box: servedBox, model: servedModel };
        }
        if (usage && Number.isFinite(usage.prompt_tokens) && Number.isFinite(usage.completion_tokens)) {
          convo.lastUsage = { prompt_tokens: usage.prompt_tokens, completion_tokens: usage.completion_tokens };
        }
        if (usedTools.length > 0) {
          showChainPill(p, [servedBox ? (servedBox + " (tool: " + usedTools.join(", ") + ")") : ("tool: " + usedTools.join(", "))]);
        } else if (state.lastVoiceBox) {
          showChainPill(p, [servedBox ? (servedBox + " (chat)") : "chat"]);
        }
        let meta = "Token counts not reported";
        if (usage && Number.isFinite(usage.prompt_tokens) && Number.isFinite(usage.completion_tokens)) {
          meta = num(usage.prompt_tokens) + " prompt and " + num(usage.completion_tokens) + " completion tokens";
        }
        if (first) {
          meta += ", first token in " + secs(first - t0);
        }
        let actionsEl = null;
        if (answer) {
          actionsEl = addAnswerActions(p, answer, text, savedImages, servedBox, servedModel); // above the token line, which stays right above a cut-off or context warning
        }
        note(p, "meta", meta);
        endVoiceTurn(p, answer ? "done" : "failed", answer || "The answer came back empty.", actionsEl);
        const completion = usage && Number.isFinite(usage.completion_tokens) ? usage.completion_tokens : -1;
        if (finish === "length" || (cap > 0 && completion === cap)) {
          cutOff(p, cap > 0 ? Math.max(cap, completion) : 0); // a call that thinks gets more than the cap
        }
        // Once per conversation, when what the model read and wrote reaches 80% of its context.
        // Without the engine's usage report the page cannot tell, so it says nothing.
        const servedTarget = resolvedBox(servedBox, box);
        const actualContext = (servedTarget && servedTarget.contexts && servedModel ? (servedTarget.contexts.get(servedModel) || 0) : 0)
          || (servedModel ? (box.contexts.get(servedModel) || 0) : 0)
          || context;
        if (actualContext > 0 && !convo.warned && usage && Number.isFinite(usage.prompt_tokens) && completion >= 0 &&
          usage.prompt_tokens + completion >= 0.8 * actualContext) {
          convo.warned = true;
          note(p, "near", "This conversation is near the model's " + num(actualContext) +
            "-token context. The model may drop the oldest messages from what it reads. Start a new conversation to keep every message in view.");
        }
      }
      scrollDown(false);
      statusPoller.now();
    }

    // readStream reads server-sent events and hands each JSON data line to onEvent.
    async function readStream(res, onEvent) {
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      const handle = (l) => {
        const s = l.replace(/\r$/, "");
        if (!s.startsWith("data:")) {
          return;
        }
        const data = s.slice(5).trim();
        if (!data || data === "[DONE]") {
          return;
        }
        let obj;
        try {
          obj = JSON.parse(data);
        } catch (e) {
          return;
        }
        if (obj && typeof obj === "object") {
          onEvent(obj);
        }
      };
      for (;;) {
        const { done, value } = await reader.read();
        if (done) {
          break;
        }
        buf += dec.decode(value, { stream: true });
        let i;
        while ((i = buf.indexOf("\n")) >= 0) {
          handle(buf.slice(0, i));
          buf = buf.slice(i + 1);
        }
      }
      buf += dec.decode();
      if (buf) {
        handle(buf);
      }
    }

    // ---- Co-Creative Group Rooms (ephemeral in-memory SSE rooms on /messenger) ----

    const groupPreset = PRESETS.find((x) => x.isGroup);

    function roomAuthor() {
      const typed = ui.roomHandle ? ui.roomHandle.value.trim() : "";
      if (typed) {
        return typed;
      }
      const fallback = "Guest-" + String(Math.floor(100 + Math.random() * 900));
      if (ui.roomHandle) {
        ui.roomHandle.value = fallback;
      }
      return fallback;
    }

    // memberText is a "Name #tag" member with the typed name isolated, so a right-to-left name
    // keeps its tag beside it.
    function memberText(m) {
      const i = m.lastIndexOf(" #");
      return i > 0 ? isolated(m.slice(0, i)) + m.slice(i) : isolated(m);
    }

    function updateRoomUI(statusMsg) {
      const rm = state.room;
      const joined = !!rm.code;
      ui.roomJoinControls.hidden = joined;
      ui.roomActiveControls.hidden = !joined;
      if (joined) {
        ui.roomCodeBadge.textContent = rm.code;
        if (state.preset.isGroup) {
          ui.chatName.textContent = (rm.title || "Co-Create Room") + " (" + rm.code + ")";
        }
        const who = rm.members.length ? "Participants: " + rm.members.map(memberText).join(", ") : "Share the invite link to collaborate live.";
        ui.roomMeta.textContent = statusMsg ? statusMsg + " · " + who : who;
      } else {
        if (state.preset.isGroup) {
          ui.chatName.textContent = "Co-Create Room";
        }
        ui.roomMeta.textContent = statusMsg || "Start a room or enter a room code to co-create with people and community models.";
      }
      showButtons();
    }

    // roomLiveText says how the room's stream is. An EventSource never opens a refused stream again.
    function roomLiveText() {
      const es = state.room.es;
      if (es && es.readyState === EventSource.CLOSED) {
        return state.room.stopped || "Live updates stopped.";
      }
      return es && es.readyState === EventSource.CONNECTING ? "Reconnecting..." : "Connected live";
    }

    // roomStoppedText is the advice for a refused stream, by the answer to a read of its room: the
    // browser hides the stream's own answer. A room that is gone lives on this page alone.
    function roomStoppedText(status) {
      if (status === 404) {
        return "This room has closed. Copy what you want to keep: leaving clears it from this page.";
      }
      if (status === 429) {
        return "Live updates stopped. Leave the room, wait a minute, then join again.";
      }
      if (status === 200) {
        return "Live updates stopped. Too many people may be watching from this address. Leave the room and join again later.";
      }
      return "Live updates stopped, and this room may have closed. Copy what you want to keep: leaving clears it from this page.";
    }

    // roomStreamError shows a dropped stream as reconnecting, and asks why a refused one was refused.
    async function roomStreamError(es, code) {
      if (state.room.es !== es) {
        return;
      }
      updateRoomUI(roomLiveText());
      if (es.readyState !== EventSource.CLOSED) {
        return;
      }
      let status = 0;
      try {
        status = (await getJSON("/api/rooms/" + encodeURIComponent(code))).status;
      } catch (e) {}
      if (state.room.es === es) {
        state.room.stopped = roomStoppedText(status);
        updateRoomUI(roomLiveText());
      }
    }

    // roomNeedsKey tells a person who holds no key, in the room bar and by the key field, to get
    // one first: opening a room and posting in one take a key. It returns true when no key is held.
    function roomNeedsKey() {
      if (key) {
        return false;
      }
      const first = needKey();
      const link = el("a", "", "Get a key");
      link.href = ui.getKey.href;
      ui.roomMeta.replaceChildren(first + " ", link);
      return true;
    }

    // roomPost opens a room or posts in one with the page's key. Reading a room takes the code
    // alone, so joinRoom and the stream send no key.
    function roomPost(url, body) {
      return getJSON(url, body, key);
    }

    // roomRefusal is the text for a refused open or post: the gateway's own message, or fallback.
    // A refused key is forgotten, as a box's refusal forgets it.
    function roomRefusal(r, fallback) {
      if (isSessionEnded(r.status, r.data)) {
        forgetSessionEnded();
        return "Your 24-hour chat session ended. Start a new session to keep chatting.";
      }
      if (r.status === 401) {
        forgetKey("We do not know this key. Paste another one.");
        return "We do not know this key. Paste another one.";
      }
      return CT.inWords(errorOf(r.data)) || fallback;
    }

    // appendRoomMessage shows m once, its author or box beside the tag of the key that posted it.
    // Before this page has posted in the room, its own lines are known by the typed name alone.
    function appendRoomMessage(m) {
      if (!m || !groupPreset || state.room.seen.has(m.id)) {
        return;
      }
      state.room.seen.add(m.id);
      state.room.messages.push(m);
      const tag = typeof m.tag === "string" && ROOM_TAG_RE.test(m.tag) ? " #" + m.tag : "";
      if (m.kind === "human" && m.author) {
        const member = m.author + tag;
        if (!state.room.members.includes(member)) {
          state.room.members.push(member);
        }
      }
      const me = ui.roomHandle ? ui.roomHandle.value.trim() : "";
      const isMe = m.kind === "human" && (state.room.myTag
        ? m.tag === state.room.myTag
        : !!me && String(m.author || "").toLowerCase() === me.toLowerCase());
      const cls = m.kind === "ai" ? "them" : (isMe ? "you" : "them");
      const label = m.kind === "ai"
        ? (m.box && m.model ? m.box + " · " + isolated(m.model) : isolated(m.author || "AI")) + tag
        : isolated(m.author || "Guest") + tag;
      const body = line(groupPreset, label, cls);
      if (m.kind === "ai") {
        render(body, m.text || "", true);
      } else {
        body.textContent = m.text || "";
      }
      scrollDown(true);
    }

    function leaveRoom(msg) {
      if (state.room.es) {
        state.room.es.close();
        state.room.es = null;
      }
      state.room.code = "";
      state.room.title = "";
      state.room.members = [];
      state.room.messages = [];
      state.room.seen = new Set();
      state.room.myTag = "";
      if (groupPreset) {
        convos[groupPreset.id].el.replaceChildren();
        note(groupPreset, "meta", msg || "Create a new room or enter a room code above to start collaborating.");
      }
      updateRoomUI(msg || "");
    }

    async function joinRoom(rawCode) {
      const code = String(rawCode || "").trim().toLowerCase();
      if (!/^[a-z0-9][a-z0-9-]{2,31}$/.test(code)) {
        updateRoomUI("A room code looks like cedar-k7m2p9qx. Check it and try again.");
        return;
      }
      if (state.room.es) {
        state.room.es.close();
        state.room.es = null;
      }
      ui.roomCodeIn.value = code; // a refused join can be tried again, for a new room and an invite too
      updateRoomUI("Joining " + code + "...");
      const r = await getJSON("/api/rooms/" + encodeURIComponent(code));
      if (!r.ok || !r.data) {
        updateRoomUI(CT.inWords(errorOf(r.data)) || "This room has closed, or its code has a typo. Check the code, or start a new room.");
        return;
      }
      const snap = r.data;
      state.room.code = snap.code;
      state.room.title = snap.title || "Co-Create Room";
      state.room.members = Array.isArray(snap.members) ? snap.members.slice() : [];
      state.room.messages = [];
      state.room.seen = new Set();
      state.room.myTag = "";
      convos[groupPreset.id].el.replaceChildren();
      note(groupPreset, "meta", "Joined room " + snap.code + ". Messages stay in the gateway's memory until the room is idle for 45 minutes, and anyone with the room code can read them. Your API key stays on this page.");
      for (const m of Array.isArray(snap.messages) ? snap.messages : []) {
        appendRoomMessage(m);
      }
      if (state.room.es) {
        state.room.es.close(); // a second press on Join opened it while this one read the room
      }
      const es = new EventSource("/api/rooms/" + encodeURIComponent(snap.code) + "/stream");
      state.room.es = es;
      state.room.stopped = "";
      es.addEventListener("snapshot", (ev) => {
        try {
          const s = JSON.parse(ev.data);
          if (Array.isArray(s.members)) {
            state.room.members = s.members.slice();
          }
          for (const m of Array.isArray(s.messages) ? s.messages : []) {
            appendRoomMessage(m);
          }
          updateRoomUI("Connected live");
        } catch (e) {}
      });
      es.addEventListener("message", (ev) => {
        try {
          appendRoomMessage(JSON.parse(ev.data));
          updateRoomUI("Connected live");
        } catch (e) {}
      });
      es.addEventListener("error", () => roomStreamError(es, snap.code));
      updateRoomUI("Connected live");
      ui.message.focus();
    }

    async function createNewRoom() {
      if (roomNeedsKey()) {
        return;
      }
      const handle = roomAuthor();
      updateRoomUI("Creating room...");
      try {
        const r = await roomPost("/api/rooms", { title: "Co-Create Room", handle: handle });
        if (!r.ok || !r.data || !r.data.code) {
          updateRoomUI(roomRefusal(r, "The room did not open. Try again in a minute."));
          return;
        }
        await joinRoom(r.data.code);
      } catch (e) {
        updateRoomUI("Cannot reach the server. Check the connection and try again.");
      }
    }

    async function postToRoom(payload) {
      if (!state.room.code) {
        return false;
      }
      if (roomNeedsKey()) {
        return false;
      }
      try {
        const r = await roomPost("/api/rooms/" + encodeURIComponent(state.room.code) + "/messages", payload);
        if (!r.ok || !r.data) {
          note(groupPreset, "system", roomRefusal(r, "Your message did not reach the room. Send it again."));
          return false;
        }
        if (typeof r.data.tag === "string" && ROOM_TAG_RE.test(r.data.tag)) {
          state.room.myTag = r.data.tag; // this key's tag in this room
        }
        appendRoomMessage(r.data);
        updateRoomUI(roomLiveText());
        return true;
      } catch (e) {
        note(groupPreset, "system", "Cannot reach the room. Check the connection and send it again.");
        return false;
      }
    }

    async function askRoomAI(extraPrompt) {
      if (!state.room.code || state.busy) {
        return;
      }
      const target = checkReady(groupPreset, "chat");
      if (!target) {
        return;
      }
      const box = target.box;
      const model = target.model;
      const history = state.room.messages.slice(-24).map((m) => ({
        role: m.kind === "ai" ? "assistant" : "user",
        content: m.kind === "ai" ? m.text : (m.author + ": " + m.text),
      }));
      if (extraPrompt) {
        history.push({ role: "user", content: roomAuthor() + ": " + extraPrompt });
      }
      if (!history.length) {
        note(groupPreset, "meta", "Write a message first, then click Ask AI.");
        return;
      }
      const messages = [{ role: "system", content: groupPreset.system }].concat(history);
      const waiting = startWaiting(groupPreset, "Asking " + boxLabelName(box) + " (" + model + ") for the room.", box);
      const ctl = new AbortController();
      state.busy = { ctl: ctl, preset: groupPreset };
      showButtons();
      let answer = "";
      let failure = "";
      let servedBox = box.isPool ? "" : box.name;
      let servedModel = model;
      try {
        const res = await callBox(box.api, "/chat/completions", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ model: model, messages: messages, stream: true }),
        }, ctl.signal);
        const hBox = res.headers.get("X-CT-Box");
        const hModel = res.headers.get("X-CT-Model");
        if (hBox) {
          servedBox = hBox;
        }
        if (hModel) {
          servedModel = hModel;
        }
        if (!res.ok) {
          failure = await readError(res, resolvedBox(servedBox, box));
        } else {
          await readStream(res, (obj) => {
            if (obj.communitytokens) {
              if (obj.communitytokens.node) {
                servedBox = obj.communitytokens.node;
              }
              if (obj.communitytokens.model) {
                servedModel = obj.communitytokens.model;
              }
            }
            if (obj.error) {
              failure = failed(resolvedBox(servedBox, box), 0, obj);
              return;
            }
            const ch = Array.isArray(obj.choices) ? obj.choices[0] : null;
            const delta = ch && (ch.delta || ch.message);
            if (delta && typeof delta.content === "string") {
              answer += delta.content;
            }
          });
        }
      } catch (e) {
        if (!ctl.signal.aborted) {
          failure = "Could not reach " + boxLabelName(box) + ". Check the connection and try again.";
        }
      }
      const stopped = ctl.signal.aborted;
      waiting.stop();
      state.busy = null;
      showButtons();
      if (stopped) {
        note(groupPreset, "meta", "Stopped.");
        return;
      }
      if (failure) {
        note(groupPreset, "system", failure);
        return;
      }
      if (answer.trim()) {
        const post = { author: servedModel || model, kind: "ai", model: servedModel || model, text: answer.trim() };
        // The box goes only when the answer named it (X-CT-Box, the stream's node, or the chosen
        // box or browser tab); the gateway refuses a box that is not enrolled or online.
        if (servedBox) {
          post.box = servedBox;
        }
        await postToRoom(post);
      }
    }

    // sayInRoom posts the words that stand in the field. When the room refuses them they go back there, so nobody writes
    // them twice.
    async function sayInRoom(text) {
      ui.message.value = "";
      const ok = await postToRoom({ author: roomAuthor(), kind: "human", text: text });
      if (!ok && !ui.message.value && state.preset.isGroup) {
        ui.message.value = text;
      }
      return ok;
    }

    async function sendRoomInput() {
      if (!state.room.code) {
        updateRoomUI("Create or join a room first.");
        return;
      }
      const text = ui.message.value.trim();
      if (!text) {
        ui.message.focus();
        return;
      }
      if (roomNeedsKey()) {
        return;
      }
      const askMatch = /^@ai\b\s*(.*)$/i.exec(text);
      if (await sayInRoom(text) && askMatch) {
        await askRoomAI("");
      }
      ui.message.focus();
    }

    ui.send.addEventListener("click", () => send());
    ui.askAI.addEventListener("click", () => {
      const pending = ui.message.value.trim();
      if (pending) {
        if (roomNeedsKey()) {
          return;
        }
        sayInRoom(pending).then((ok) => {
          if (ok) {
            askRoomAI("");
          }
        });
      } else {
        askRoomAI("");
      }
    });
    ui.roomNew.addEventListener("click", () => createNewRoom());
    ui.roomJoin.addEventListener("click", () => joinRoom(ui.roomCodeIn.value));
    ui.roomCodeIn.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        joinRoom(ui.roomCodeIn.value);
      }
    });
    ui.roomLeave.addEventListener("click", () => leaveRoom("Left the room."));
    ui.roomCopy.addEventListener("click", () => {
      if (!state.room.code || !navigator.clipboard || !navigator.clipboard.writeText) {
        return;
      }
      const link = location.origin + "/messenger#room=" + encodeURIComponent(state.room.code);
      navigator.clipboard.writeText(link).then(() => {
        const words = ui.roomCopy.firstChild; // the rest of its words stands behind, and a phone leaves that out
        words.textContent = "Copied! ";
        setTimeout(() => { words.textContent = "Copy"; }, 1800);
      }).catch(() => {});
    });
    function setOptionsTab(tabName) {
      if (!ui.optionsPanel) {
        return;
      }
      const body = ui.optionsPanel.querySelector("#options-body");
      const tabs = ui.optionsPanel.querySelectorAll(".options-tab");
      for (const tab of tabs) {
        const selected = tab.dataset.optTab === tabName;
        tab.setAttribute("aria-selected", String(selected));
        if (selected && body && tab.id) {
          body.setAttribute("aria-labelledby", tab.id);
        }
      }
      const sections = ui.optionsPanel.querySelectorAll("[data-opt-section]");
      for (const sec of sections) {
        if (sec === ui.personaEditor) {
          if (tabName !== "all" && tabName !== "files") {
            sec.hidden = true;
          }
          continue;
        }
        sec.hidden = tabName !== "all" && sec.dataset.optSection !== tabName;
      }
    }

    function openOptions(tabName) {
      if (!ui.optionsPanel) {
        return;
      }
      if (ui.optionsPanel.hidden) {
        optionsOpenVoice = state.ttsVoice || DEFAULT_TTS_VOICE;
      }
      setOptionsTab(tabName || "all");
      showOptions(true);
    }

    // showOptions opens the Options window over the page, or puts it away.
    function showOptions(on) {
      if (on === ui.optionsPanel.open) {
        return;
      }
      ui.optionsStatus.textContent = "";
      openToolbar(false);
      ui.optionsPanel.hidden = !on;
      if (on) {
        ui.optionsPanel.showModal();
      } else {
        ui.optionsPanel.close();
      }
      markPart(on ? "options-panel" : "chat");
    }

    function closeOptions(revertUnsaved) {
      if (!ui.optionsPanel || ui.optionsPanel.hidden) {
        return;
      }
      if (revertUnsaved) {
        state.ttsVoice = optionsOpenVoice || DEFAULT_TTS_VOICE;
        syncIdentityUI();
      }
      showOptions(false);
      if (ui.message && !ui.message.hidden && !ui.message.disabled) {
        ui.message.focus();
      }
    }

    if (ui.optionsPanel) {
      for (const tab of ui.optionsPanel.querySelectorAll(".options-tab")) {
        tab.addEventListener("click", () => setOptionsTab(tab.dataset.optTab || "all"));
      }
    }
    if (ui.optionsClose) {
      ui.optionsClose.addEventListener("click", () => closeOptions(true));
    }
    if (ui.optionsCancel) {
      ui.optionsCancel.addEventListener("click", () => closeOptions(true));
    }
    if (ui.optionsOk) {
      ui.optionsOk.addEventListener("click", () => {
        applyIdentitySettings(false);
        closeOptions(false);
      });
    }
    if (ui.identityBadge) {
      ui.identityBadge.addEventListener("click", () => {
        openOptions("identity");
        if (ui.assistantName) {
          ui.assistantName.focus();
        }
      });
    }
    // A phone's back gesture asks the window to close, and it takes back what was not applied, as Cancel does.
    ui.optionsPanel.addEventListener("cancel", (e) => {
      e.preventDefault();
      closeOptions(true);
    });
    ui.optionsPanel.addEventListener("close", () => {
      if (!ui.optionsPanel.hidden && !ui.optionsPanel.open) { // the browser closed it, and nobody opened it since
        ui.optionsPanel.hidden = true;
        markPart("chat");
      }
    });

    // ---- The taskbar ----

    // markPart presses in the part of the taskbar that is open.
    function markPart(id) {
      for (const a of document.querySelectorAll("nav.task .parts a")) {
        a.setAttribute("aria-current", String(a.hash === "#" + id && !(id === "chat" && document.getElementById(id).hidden)));
      }
    }
    // The window says so when it closes or comes back.
    window.addEventListener("resize", () => {
      if (!document.querySelector("dialog[open]") && !ui.toolbar.classList.contains("open")) {
        markPart("chat");
      }
    });

    // On a phone and on a low screen the box, the model and the key lie on a sheet above the taskbar. While it is
    // open, the page's word to whoever writes stands on it, where the key is typed.
    function openToolbar(want) {
      const on = want && sheetScreen.matches;
      if (on !== ui.toolbar.classList.contains("open")) {
        ui.toolbar.classList.toggle("open", on);
        if (on) {
          ui.toolbar.append(ui.keyNote);
        } else {
          composer.before(ui.keyNote);
        }
        markPart(on ? "toolbar" : "chat");
      }
    }
    // Done without a key leads back to the start, as Back does.
    function leaveToolbar() {
      if (ui.toolbar.classList.contains("show-key-paste") && !key) {
        cancelKeyPaste();
      } else {
        openToolbar(false);
      }
    }
    ui.toolbarClose.addEventListener("click", leaveToolbar);
    sheetScreen.addEventListener("change", () => openToolbar(false)); // the bar in the window has its place again

    function showAbout(on) {
      if (on && !ui.about.open) {
        openToolbar(false);
        ui.about.showModal();
        markPart("about");
      } else if (!on && ui.about.open) {
        ui.about.close();
      }
    }
    ui.about.addEventListener("close", () => markPart("chat"));
    ui.aboutClose.addEventListener("click", () => showAbout(false));

    // A press on a part opens it, and the names of the parts stay out of the address, where a room's code stands.
    document.addEventListener("click", (e) => {
      const a = e.target instanceof Element ? e.target.closest("nav.task .parts a[href^='#'], .shortcuts a[href^='#']") : null;
      if (!a) {
        return;
      }
      e.preventDefault();
      if (a.hash === "#options-panel") {
        openOptions("all");
      } else if (a.hash === "#about") {
        showAbout(true);
      } else {
        openToolbar(a.hash === "#toolbar" && !ui.toolbar.classList.contains("open"));
      }
    });

    // The way past the head leaves the address alone, where the code of a room stands.
    document.querySelector(".skip").addEventListener("click", (e) => {
      e.preventDefault();
      const main = document.getElementById("main");
      main.tabIndex = -1;
      main.focus();
    });

    // The conversation lives in this tab. While there is one, a link to another page opens a tab of its own.
    const underWay = () => state.busy !== null || state.pendingImages.length > 0 || ui.message.value.trim() !== "" ||
      Object.values(convos).some((c) => c.turns.length > 0);
    document.addEventListener("click", (e) => {
      const a = e.target instanceof Element ? e.target.closest(".top a[href], #menu a[href], .shortcuts a[href]:not([href^='#']), .quick-start a[href]") : null;
      if (!a) {
        return;
      }
      if (underWay()) {
        a.target = "_blank";
        a.rel = "noopener noreferrer";
      } else {
        a.removeAttribute("target");
      }
    });

    document.addEventListener("keydown", (e) => {
      if (e.key !== "Escape" || e.defaultPrevented) {
        return;
      }
      if (ui.cmdList && !ui.cmdList.hidden) {
        return;
      }
      if (ui.personaEditor && !ui.personaEditor.hidden) {
        ui.personaEditor.hidden = true;
        e.preventDefault();
        return;
      }
      if (ui.optionsPanel && !ui.optionsPanel.hidden) {
        closeOptions(true);
        e.preventDefault();
        return;
      }
      if (ui.toolbar.classList.contains("open") || (ON_SITE && !key && ui.toolbar.classList.contains("show-key-paste"))) {
        leaveToolbar();
        e.preventDefault();
      }
    });
    if (ui.saveChat) {
      ui.saveChat.addEventListener("click", () => saveConversationJSON(state.preset));
    }
    if (ui.exportMd) {
      ui.exportMd.addEventListener("click", () => exportConversationMarkdown(state.preset));
    }
    if (ui.loadChat && ui.loadChatFile) {
      ui.loadChat.addEventListener("click", () => ui.loadChatFile.click());
      ui.loadChatFile.addEventListener("change", () => {
        const f = ui.loadChatFile.files && ui.loadChatFile.files[0];
        ui.loadChatFile.value = "";
        if (f) {
          loadConversationFile(f);
        }
      });
    }
    if (ui.exportPersona) {
      ui.exportPersona.addEventListener("click", () => openPersonaEditor(state.preset));
    }
    if (ui.personaClose && ui.personaEditor) {
      ui.personaClose.addEventListener("click", () => {
        ui.personaEditor.hidden = true;
      });
    }
    if (ui.personaGenerate) {
      ui.personaGenerate.addEventListener("click", () => generatePersonaSummary(false));
    }
    if (ui.personaContinue) {
      ui.personaContinue.addEventListener("click", () => generatePersonaSummary(true));
    }
    if (ui.personaDownload) {
      ui.personaDownload.addEventListener("click", () => downloadPersonaFromEditor());
    }
    if (ui.importPersona && ui.importPersonaFile) {
      ui.importPersona.addEventListener("click", () => ui.importPersonaFile.click());
      ui.importPersonaFile.addEventListener("change", () => {
        const f = ui.importPersonaFile.files && ui.importPersonaFile.files[0];
        ui.importPersonaFile.value = "";
        if (f) {
          importPersonaFile(f);
        }
      });
    }
    const savedIdentity = readStoredIdentity();
    if (savedIdentity) {
      state.identity.assistantName = savedIdentity.assistantName;
      state.identity.userName = savedIdentity.userName;
      state.identity.anchor = savedIdentity.anchor;
      state.identity.usePrompt = savedIdentity.usePrompt;
      state.identity.remembered = true;
      if (savedIdentity.voice && ui.ttsVoice) {
        const validVoice = Array.from(ui.ttsVoice.options).some((o) => o.value === savedIdentity.voice);
        if (validVoice) {
          state.ttsVoice = savedIdentity.voice;
        }
      }
    }
    syncIdentityUI();
    if (ui.ttsVoice) {
      ui.ttsVoice.value = state.ttsVoice || DEFAULT_TTS_VOICE;
      ui.ttsVoice.addEventListener("change", () => {
        state.ttsVoice = ui.ttsVoice.value || DEFAULT_TTS_VOICE;
        updateVoiceStage();
      });
    }
    if (ui.identityLoadExample && ui.identityTemplate) {
      ui.identityLoadExample.addEventListener("click", () => {
        const tpl = IDENTITY_TEMPLATES[ui.identityTemplate.value];
        if (!tpl) {
          return;
        }
        if (ui.assistantName) {
          ui.assistantName.value = tpl.assistantName;
        }
        if (ui.userName) {
          ui.userName.value = tpl.userName;
        }
        if (ui.identityAnchor) {
          ui.identityAnchor.value = tpl.anchor;
        }
        if (ui.ttsVoice && tpl.voice) {
          ui.ttsVoice.value = tpl.voice;
        }
        if (ui.identityUsePrompt) {
          ui.identityUsePrompt.checked = true;
        }
        applyIdentitySettings(true);
      });
    }
    if (ui.identityApplyClose) {
      ui.identityApplyClose.addEventListener("click", () => {
        applyIdentitySettings(true);
        closeOptions(false);
      });
    }
    if (ui.identityApply) {
      ui.identityApply.addEventListener("click", () => applyIdentitySettings(true));
    }
    if (ui.identityReset) {
      ui.identityReset.addEventListener("click", () => {
        state.identity = { assistantName: "", userName: "", anchor: "", usePrompt: true, remembered: false };
        state.ttsVoice = DEFAULT_TTS_VOICE;
        optionsOpenVoice = DEFAULT_TTS_VOICE;
        clearStoredIdentity();
        if (ui.identityTemplate) {
          ui.identityTemplate.value = "";
        }
        syncIdentityUI();
        if (ui.identityStatus) {
          setText(ui.identityStatus, "Personalization cleared.");
        }
      });
    }
    if (ui.advancedToggle) {
      ui.advancedToggle.addEventListener("click", () => setAdvancedMode(!state.advancedMode));
    }
    if (ui.advancedModeCheck) {
      ui.advancedModeCheck.addEventListener("change", () => setAdvancedMode(ui.advancedModeCheck.checked));
    }
    if (ui.chatModeText) {
      ui.chatModeText.addEventListener("click", () => setInteractionMode("text"));
    }
    if (ui.chatModeVoice) {
      ui.chatModeVoice.addEventListener("click", () => setInteractionMode("voice"));
    }
    if (ui.voiceToTextBtn) {
      ui.voiceToTextBtn.addEventListener("click", () => setInteractionMode("text"));
    }
    if (ui.voicePauseBtn) {
      ui.voicePauseBtn.addEventListener("click", () => stopHandsFree("paused"));
    }
    if (ui.voiceTalkBtn) {
      ui.voiceTalkBtn.addEventListener("click", () => {
        const phase = state.voiceLoop.phase;
        if (phase === "listening" && state.recorder && state.recorder.mr && state.recorder.mr.state !== "inactive") {
          stopRecorderMonitors(state.recorder);
          state.recorder.mr.stop();
          return;
        }
        if (phase === "speaking" && state.busy) { // the clip is still being made: end it, then listen
          state.voiceLoop.interrupted = true;
          state.busy.ctl.abort();
          return;
        }
        if (phase === "speaking") {
          stopActiveAudio();
          state.voiceLoop.active = true;
          startHandsFreeListening();
          return;
        }
        if (phase === "transcribing" && performance.now() - state.voiceLoop.sentAt < VOICE_TAP_GUARD_MS) {
          return; // the second tap of a double tap on Send now
        }
        if (phase === "transcribing" || phase === "thinking") {
          if (state.busy) {
            state.busy.ctl.abort();
          }
          stopHandsFree("paused");
          return;
        }
        state.voiceLoop.active = true;
        startHandsFreeListening();
      });
    }
    if (ui.modeImage) {
      ui.modeImage.addEventListener("click", () => {
        setComposeMode(state.composeMode === "image" ? "chat" : "image");
        ui.message.focus();
      });
    }
    if (ui.modeVideo) {
      ui.modeVideo.addEventListener("click", () => {
        setComposeMode(state.composeMode === "video" ? "chat" : "video");
        ui.message.focus();
      });
    }
    if (ui.imagePick && ui.imageFile) {
      ui.imagePick.addEventListener("click", () => ui.imageFile.click());
      ui.imageFile.addEventListener("change", () => {
        const list = ui.imageFile.files ? Array.from(ui.imageFile.files) : [];
        ui.imageFile.value = "";
        if (list.length) {
          addPendingImages(list);
        }
      });
    }
    if (ui.composeDrop) {
      ui.composeDrop.addEventListener("dragover", (e) => {
        if (state.preset.isGroup) {
          return;
        }
        e.preventDefault();
        ui.composeDrop.classList.add("is-dragover");
      });
      ui.composeDrop.addEventListener("dragleave", () => {
        ui.composeDrop.classList.remove("is-dragover");
      });
      ui.composeDrop.addEventListener("drop", (e) => {
        ui.composeDrop.classList.remove("is-dragover");
        if (state.preset.isGroup || !e.dataTransfer || !e.dataTransfer.files || !e.dataTransfer.files.length) {
          return;
        }
        e.preventDefault();
        addPendingImages(e.dataTransfer.files);
      });
    }
    ui.message.addEventListener("paste", (e) => {
      if (state.preset.isGroup || !e.clipboardData || !e.clipboardData.items) {
        return;
      }
      const imgs = [];
      for (const item of Array.from(e.clipboardData.items)) {
        if (item.kind === "file" && item.type && item.type.startsWith("image/")) {
          const f = item.getAsFile();
          if (f) {
            imgs.push(f);
          }
        }
      }
      if (imgs.length) {
        e.preventDefault();
        addPendingImages(imgs);
      }
    });
    ui.mic.addEventListener("click", () => toggleMic());
    if (ui.recCancel) {
      ui.recCancel.addEventListener("click", () => cancelRecording());
    }
    ui.audioPick.addEventListener("click", () => ui.audioFile.click());
    ui.audioFile.addEventListener("change", () => {
      const f = ui.audioFile.files && ui.audioFile.files[0];
      ui.audioFile.value = "";
      if (f) {
        transcribeAudio(state.preset, f, f.name);
      }
    });
    ui.message.addEventListener("input", updateAutocomplete);
    ui.message.addEventListener("blur", closeAutocomplete);
    ui.message.addEventListener("keydown", (e) => {
      if (cmdState.open) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setAutocompleteActive(cmdState.active + 1);
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          setAutocompleteActive(cmdState.active - 1);
          return;
        }
        if (e.key === "Tab") {
          e.preventDefault();
          chooseAutocomplete(cmdState.active >= 0 ? cmdState.active : 0);
          return;
        }
        if (e.key === "Escape") {
          e.preventDefault();
          closeAutocomplete();
          return;
        }
      }
      if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && !e.isComposing) {
        e.preventDefault();
        send();
      }
    });
    ui.stop.addEventListener("click", () => {
      if (state.busy) {
        state.busy.ctl.abort();
      }
    });
    ui.clear.addEventListener("click", () => {
      if (state.busy && state.busy.preset === state.preset) {
        return;
      }
      revokeURLs(convos[state.preset.id]);
      convos[state.preset.id].turns = [];
      convos[state.preset.id].warned = false; // a new conversation, warned afresh near the context
      convos[state.preset.id].lastServed = null;
      convos[state.preset.id].lastUsage = null;
      clearPendingImages(true);
      hint(state.preset);
      ui.message.focus();
    });

    // ---- Polling ----

    // poller runs fn every so often while the page is in view; now runs it at once. A now that
    // comes while fn runs runs it again as soon as fn ends: the answer in flight may have left
    // before what now is for, such as a slot freed when an answer ends.
    function poller(fn, every) {
      let timer = 0;
      let running = false;
      let again = false;
      const tick = async () => {
        clearTimeout(timer);
        if (running) {
          again = true;
          return;
        }
        do {
          again = false;
          if (!document.hidden) {
            running = true;
            try {
              await fn();
            } finally {
              running = false;
            }
          }
        } while (again);
        timer = setTimeout(tick, every);
      };
      document.addEventListener("visibilitychange", () => {
        if (!document.hidden) {
          tick();
        }
      });
      return { now: tick };
    }

    // ---- Donate ----

    // siteInfo asks for the site's settings and shows the footer's Donate line only for a Stripe
    // payment link. A box host asks its own /_/site once, since the site answers no other origin,
    // and takes the answer cap from its status. The site asks /api/site every 10 seconds and takes
    // the answer cap from it, since an admin can change the cap while the page is open.
    async function siteInfo() {
      let link = "";
      try {
        const r = await getJSON(ON_SITE ? "/api/site" : "/_/site");
        if (!r.ok || !r.data) {
          return; // a failed read leaves the line as it was
        }
        link = typeof r.data.donate_url === "string" ? r.data.donate_url : "";
        const name = r.data.gateway_name;
        if (typeof name === "string" && name !== "" && name.length <= 40 && name !== state.gatewayName) {
          state.gatewayName = name;
          showStatus();
        }
        if (ON_SITE && capOf(r.data.max_tokens)) {
          state.maxTokens = r.data.max_tokens;
        }
      } catch (e) {
        return;
      }
      const show = DONATE_RE.test(link);
      for (const a of document.querySelectorAll("a[data-donate]")) {
        if (show) {
          a.href = link;
        } else {
          a.removeAttribute("href");
        }
      }
      for (const row of document.querySelectorAll("[data-donate-line]")) {
        row.hidden = !show;
      }
    }

    const statusPoller = poller(ON_SITE ? checkChosen : checkBox, STATUS_EVERY);
    if (ON_SITE) {
      ui.boxPickWrap.hidden = false;
      if (ui.groupContactItem) {
        ui.groupContactItem.hidden = false;
      }
      poller(listBoxes, BOXES_EVERY).now();
      poller(siteInfo, BOXES_EVERY).now();
    } else {
      ui.boxFixed.hidden = false;
      siteInfo();
    }
    statusPoller.now();
    const roomParam = ON_SITE ? new URLSearchParams(location.hash.replace(/^#/, "")).get("room") : "";
    if (ON_SITE && roomParam && /^[a-z0-9][a-z0-9-]{2,31}$/.test(roomParam.toLowerCase())) {
      choosePreset("group");
      joinRoom(roomParam);
    } else {
      choosePreset(state.preset.id);
    }
    showStatus();
  }

  // siteOrigin is the site's address: this page's own on the site, or a box host's without its
  // box (and optional gateway) labels (sevslaptop.communitytokens.org and
  // sevslaptop.gateway.communitytokens.org are both on communitytokens.org).
  function siteOrigin() {
    if (ON_SITE) {
      return location.origin;
    }
    const host = location.host;
    const dot = host.indexOf(".");
    const rest = dot > 0 ? host.slice(dot + 1) : host;
    const apex = rest.startsWith("gateway.") && rest.indexOf(".", 8) > 0 ? rest.slice(8) : rest;
    return location.protocol + "//" + apex;
  }
})();

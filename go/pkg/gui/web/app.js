
function reRenderAllUI() {
  if (window.i18n && window.i18n.applyTranslations) {
    window.i18n.applyTranslations();
  }
  // 1. Re-render selected message reader
  if (state.selectedMessage) {
    renderReader(state.selectedMessage);
  } else {
    renderReader(null);
  }
  // 2. Re-render tree items (BBS messages / thread list)
  if (state.rawTreeItems && state.rawTreeItems.length > 0) {
    renderTreeItems(state.rawTreeItems, state.totalMessages, state.totalThreads);
  }
  // 3. Re-render area list
  if (state.areas && state.areas.length > 0) {
    renderAreas(state.areas, state.currentArea, state.currentAreaDisp);
  }
  // 4. Re-render contacts if available
  if (state.contacts && state.contacts.length > 0) {
    renderContacts(state.contacts);
  }
  // 5. Update stats and counts
  if (typeof updateStats === "function") {
    updateStats();
  }
  // 6. Refresh modal lists if present
  if (typeof renderSavedNetworks === "function") {
    renderSavedNetworks();
  }
  if (typeof renderAccountsList === "function" && typeof cachedAccounts !== "undefined" && cachedAccounts.length > 0) {
    renderAccountsList();
  }
  // 7. Refresh open live chat if active
  if (typeof chatState !== "undefined" && chatState && chatState.active && typeof loadChatHistory === "function") {
    chatState.lastSig = "";
    loadChatHistory(false);
  }
  // 8. Refresh open secret group chat if active
  if (typeof sgState !== "undefined" && sgState && sgState.activeGroupId) {
    const titleEl = document.getElementById("sg-chat-title");
    const subEl = document.getElementById("sg-chat-subtitle");
    const g = sgState.activeGroup;
    if (g) {
      if (titleEl) titleEl.innerText = "🔒 " + (g.title || t("sg_default_title"));
      const memberCount = g.members ? Object.keys(g.members).length : 0;
      if (subEl) subEl.innerText = `${t("sg_members_count_format", memberCount)} • Ephemeral Zero-Knowledge`;
    }
    if (sgState.messages) {
      renderSecretGroupMessages(sgState.messages);
    }
  }
}
const renderCurrentView = reRenderAllUI;
window.renderCurrentView = reRenderAllUI;
window.reRenderAllUI = reRenderAllUI;

// VOQ - Modern Dark GUI Controller

// Forward any unhandled JS error or promise rejection to Go logger
window.addEventListener("error", (e) => {
  if (window.goLogJS) {
    window.goLogJS(`[JS_ERR] ${e.message} at ${e.filename}:${e.lineno}:${e.colno}`);
  }
});
window.addEventListener("unhandledrejection", (e) => {
  if (window.goLogJS) {
    window.goLogJS(`[JS_REJECT] ${e.reason}`);
  }
});

// Disable browser context menu (right click) and reload functions for native app feel
['contextmenu', 'dragstart', 'drop'].forEach(evt => {
  window.addEventListener(evt, (e) => {
    if (evt === 'contextmenu' && typeof window.voqOpenInputContextMenu === 'function') {
      window.voqOpenInputContextMenu(e);
    }
    e.preventDefault();
    e.stopPropagation();
    return false;
  }, true);
  document.addEventListener(evt, (e) => {
    e.preventDefault();
    e.stopPropagation();
    return false;
  }, true);
});

window.addEventListener("keydown", (e) => {
  const isCmdOrCtrl = e.ctrlKey || e.metaKey;
  const key = e.key ? e.key.toLowerCase() : "";
  const target = document.activeElement;
  const isInput = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable);

  // Prevent full-screen select-all (Cmd+A / Ctrl+A) outside inputs
  if (isCmdOrCtrl && (key === "a" || e.code === "KeyA")) {
    if (!isInput) {
      e.preventDefault();
      e.stopPropagation();
      return false;
    }
  }

  // Block browser page reload, devtools, view source, save page, print
  if (
    e.key === "F5" ||
    (isCmdOrCtrl && (key === "r" || key === "u" || key === "s" || key === "p" || key === "j"))
  ) {
    e.preventDefault();
    e.stopPropagation();
    return false;
  }

  // Block browser zoom shortcuts (Cmd/Ctrl + plus/minus/0)
  if (isCmdOrCtrl && (key === "+" || key === "-" || key === "=" || key === "0" || e.code === "NumpadAdd" || e.code === "NumpadSubtract")) {
    e.preventDefault();
    e.stopPropagation();
    return false;
  }
}, true);

let defaultNetProfile = {
  buildChannel: "test",
  isTest: true,
  networkKey: "nostr_bbs_network_v1",
  networkName: "NOSTR.BBS",
  defaultArea: "NOSTR.GENERAL",
  isEncrypted: false,
  defaultAreas: []
};

function isDefaultNetworkKey(k) {
  if (!k || k === "default") return true;
  const lower = String(k).trim().toLowerCase();
  return lower === String(defaultNetProfile.networkKey || "").toLowerCase() ||
    lower === String(defaultNetProfile.networkName || "").toLowerCase() ||
    lower === "nostr_bbs_network_v1" ||
    lower === "public nostr bbs" ||
    lower === "nostr bbs global" ||
    lower === "nostr bbs";
}

let state = {
  currentArea: defaultNetProfile.defaultArea,
  networkKey: defaultNetProfile.networkKey,
  availableNetworks: [],
  myPubKey: "",
  myNpub: "",
  selectedThreadKey: null,
  selectedMessage: null,
  areas: [],
  threads: [],
  contacts: [],
  activeCall: null,
  callTimerInterval: null,
  callSeconds: 0,
  isMuted: false,
  expandedThreadKeys: new Set(),
  selectedRowId: null,
  selectedMessageId: null,
  blockedUsers: [],
  blockedPKs: {},
  torEnabled: false,
  torRunning: false,
  applyModeratorBans: true,
  giftWrap: true,
  burnOnRead: false,
  ephemeralP2P: false,
  searchQuery: "",
  contactSearchQuery: "",
  timeFilter: "all", // "all", "1d", "2d", "7d", "30d"
  filterUnread: false,
  filterUnreadSessionIds: new Set(),
  filterOwn: false,
  sortMode: (function() {
    try {
      return localStorage.getItem("nostr_bbs_sort_mode") || "date";
    } catch (_) {
      return "date";
    }
  })(), // "date", "activity", "unread_first", "flat"
  rawTreeItems: [],
  totalMessages: 0,
  totalThreads: 0
};


let activeIncomingDM = null;
let lastNotifiedDMId = null;
let activeIncomingOffer = null;
let hasOpenedStartupFlow = false;
const CyberSoundFX = {
  ctx: null,
  callTimer: null,

  init() {
    try {
      if (!this.ctx) {
        const AudioCtx = window.AudioContext || window.webkitAudioContext;
        if (AudioCtx) this.ctx = new AudioCtx();
      }
      if (this.ctx && this.ctx.state === "suspended") {
        this.ctx.resume();
      }
    } catch (_) {}
    return this.ctx;
  },

  // Mysterious Cyberpunk DM Chime (Quantum Encrypted Packet Arrival)
  playDM() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;

      // FM Synthesis: Carrier D5 (587.33Hz), Modulator A5 (880Hz), Sub D3 (146.83Hz)
      const carrier = ctx.createOscillator();
      const carrierGain = ctx.createGain();
      const mod = ctx.createOscillator();
      const modGain = ctx.createGain();
      const sub = ctx.createOscillator();
      const subGain = ctx.createGain();
      const filter = ctx.createBiquadFilter();

      filter.type = "lowpass";
      filter.frequency.setValueAtTime(2800, now);
      filter.frequency.exponentialRampToValueAtTime(450, now + 0.55);

      mod.frequency.setValueAtTime(880, now);
      modGain.gain.setValueAtTime(140, now);
      modGain.gain.exponentialRampToValueAtTime(1, now + 0.5);
      mod.connect(carrier.frequency);

      carrier.type = "sine";
      carrier.frequency.setValueAtTime(587.33, now);

      sub.type = "triangle";
      sub.frequency.setValueAtTime(146.83, now);

      carrierGain.gain.setValueAtTime(0, now);
      carrierGain.gain.linearRampToValueAtTime(0.28, now + 0.015);
      carrierGain.gain.exponentialRampToValueAtTime(0.001, now + 0.55);

      subGain.gain.setValueAtTime(0, now);
      subGain.gain.linearRampToValueAtTime(0.18, now + 0.02);
      subGain.gain.exponentialRampToValueAtTime(0.001, now + 0.45);

      carrier.connect(carrierGain);
      sub.connect(subGain);
      carrierGain.connect(filter);
      subGain.connect(filter);
      filter.connect(ctx.destination);

      carrier.start(now);
      mod.start(now);
      sub.start(now);
      carrier.stop(now + 0.56);
      mod.stop(now + 0.56);
      sub.stop(now + 0.56);
    } catch (_) {}
  },

  // Swift Cybernetic Confirmation Click (Message Sent / Relay Acknowledged)
  playSent() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;

      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      const filter = ctx.createBiquadFilter();

      filter.type = "bandpass";
      filter.frequency.setValueAtTime(1600, now);
      filter.Q.setValueAtTime(3.0, now);

      osc.type = "sine";
      osc.frequency.setValueAtTime(750, now);
      osc.frequency.exponentialRampToValueAtTime(2200, now + 0.045);

      gain.gain.setValueAtTime(0, now);
      gain.gain.linearRampToValueAtTime(0.25, now + 0.005);
      gain.gain.exponentialRampToValueAtTime(0.001, now + 0.05);

      osc.connect(gain);
      gain.connect(filter);
      filter.connect(ctx.destination);

      osc.start(now);
      osc.stop(now + 0.055);
    } catch (_) {}
  },

  // P2P File Offer (Ascending Cyber-Triad Handshake)
  playFileOffer() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;
      const notes = [739.99, 932.33, 1108.73]; // F#5, A#5, C#6
      notes.forEach((freq, idx) => {
        const start = now + idx * 0.1;
        const osc = ctx.createOscillator();
        const gain = ctx.createGain();
        osc.type = "sine";
        osc.frequency.setValueAtTime(freq, start);
        gain.gain.setValueAtTime(0, start);
        gain.gain.linearRampToValueAtTime(0.22, start + 0.015);
        gain.gain.exponentialRampToValueAtTime(0.001, start + 0.35);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(start);
        osc.stop(start + 0.36);
      });
    } catch (_) {}
  },

  // P2P File Transfer Complete (Cyber-Burst Acknowledgment)
  playFileComplete() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;
      [880, 1318.51, 1760].forEach((freq) => {
        const osc = ctx.createOscillator();
        const gain = ctx.createGain();
        osc.type = "sine";
        osc.frequency.setValueAtTime(freq, now);
        gain.gain.setValueAtTime(0, now);
        gain.gain.linearRampToValueAtTime(0.2, now + 0.02);
        gain.gain.exponentialRampToValueAtTime(0.001, now + 0.45);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(now);
        osc.stop(now + 0.46);
      });
    } catch (_) {}
  },

  // Burn-on-Read / Message Self-Destruct (Decaying Cyber Glitch Fizzle)
  playBurn() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      const filter = ctx.createBiquadFilter();

      filter.type = "lowpass";
      filter.frequency.setValueAtTime(1800, now);
      filter.frequency.exponentialRampToValueAtTime(100, now + 0.38);

      osc.type = "sawtooth";
      osc.frequency.setValueAtTime(1200, now);
      osc.frequency.exponentialRampToValueAtTime(80, now + 0.38);

      gain.gain.setValueAtTime(0, now);
      gain.gain.linearRampToValueAtTime(0.2, now + 0.01);
      gain.gain.exponentialRampToValueAtTime(0.001, now + 0.38);

      osc.connect(gain);
      gain.connect(filter);
      filter.connect(ctx.destination);

      osc.start(now);
      osc.stop(now + 0.4);
    } catch (_) {}
  },

  isIncomingRinging: false,
  isOutgoingDialing: false,
  audioRingtoneEl: null,
  cachedRingtoneURI: null,

  async getRingtoneURI() {
    if (this.cachedRingtoneURI) return this.cachedRingtoneURI;
    try {
      if (typeof callGo === "function") {
        const uri = await callGo("goGetRingtoneDataURI");
        if (uri && typeof uri === "string" && uri.length > 50) {
          this.cachedRingtoneURI = uri;
          return uri;
        }
      }
    } catch (_) {}
    return null;
  },

  async playCustomRingtone() {
    try {
      const uri = await this.getRingtoneURI();
      if (uri) {
        if (this.audioRingtoneEl) {
          try { this.audioRingtoneEl.pause(); } catch (_) {}
        }
        this.audioRingtoneEl = new Audio(uri);
        this.audioRingtoneEl.loop = true;
        this.audioRingtoneEl.volume = 0.85;
        await this.audioRingtoneEl.play();
        return true;
      }
    } catch (e) {
      console.warn("Could not play custom MP3 ringtone:", e);
    }
    return false;
  },

  // Incoming Voice Call ringtone (Plays custom MP3 as one continuous piece)
  async startCallLoop() {
    if (this.isIncomingRinging) return; // Already ringing smoothly, do NOT restart
    this.isIncomingRinging = true;

    // 1. Primary: Native OS background ringtone (afplay / system player)
    try {
      if (typeof callGo === "function") {
        await callGo("goStartRingtone");
        return;
      }
    } catch (_) {}

    // 2. Fallback for pure browser mode without native Go bridge
    await this.playCustomRingtone();
  },

  stopCallLoop() {
    this.isIncomingRinging = false;

    // Only stop backend sound if dialing is not active
    if (!this.isOutgoingDialing) {
      try {
        if (typeof callGo === "function") {
          callGo("goStopRingtone");
        }
      } catch (_) {}

      if (this.audioRingtoneEl) {
        try {
          this.audioRingtoneEl.pause();
          this.audioRingtoneEl.currentTime = 0;
        } catch (_) {}
        this.audioRingtoneEl = null;
      }
    }
  },

  dialingTimer: null,
  dialingAudioNodes: [],

  // Classic friendly telephone dialing tone for Outgoing calls (425Hz + subtle 850Hz harmonic, 4.5s cycle)
  async startDialingLoop() {
    if (this.isOutgoingDialing) return;
    this.isOutgoingDialing = true;

    // Optional native background tone if supported
    try {
      if (typeof callGo === "function") {
        callGo("goStartDialingTone");
      }
    } catch (_) {}

    const playOnePulse = () => {
      if (!this.isOutgoingDialing) return;
      try {
        const ctx = this.init();
        if (!ctx) return;
        const now = ctx.currentTime;
        const toneSec = 1.00;

        // Friendly 425 Hz standard telephone tone + subtle 850 Hz harmonic
        const primary = ctx.createOscillator();
        const harmonic = ctx.createOscillator();
        const masterGain = ctx.createGain();

        primary.type = "sine";
        primary.frequency.setValueAtTime(425.0, now);
        harmonic.type = "sine";
        harmonic.frequency.setValueAtTime(850.0, now);

        const primGain = ctx.createGain();
        primGain.gain.setValueAtTime(0.40, now);
        const harmGain = ctx.createGain();
        harmGain.gain.setValueAtTime(0.04, now);

        primary.connect(primGain);
        harmonic.connect(harmGain);
        primGain.connect(masterGain);
        harmGain.connect(masterGain);

        // Smooth raised-cosine / soft envelope (25ms attack, 25ms release)
        masterGain.gain.setValueAtTime(0.0001, now);
        masterGain.gain.linearRampToValueAtTime(0.35, now + 0.025);
        masterGain.gain.setValueAtTime(0.35, now + toneSec - 0.025);
        masterGain.gain.linearRampToValueAtTime(0.0001, now + toneSec);

        masterGain.connect(ctx.destination);

        primary.start(now);
        harmonic.start(now);

        primary.stop(now + toneSec + 0.05);
        harmonic.stop(now + toneSec + 0.05);

        this.dialingAudioNodes = [primary, harmonic, masterGain];
      } catch (_) {}
    };

    playOnePulse();
    this.dialingTimer = setInterval(() => {
      if (!this.isOutgoingDialing) {
        clearInterval(this.dialingTimer);
        this.dialingTimer = null;
        return;
      }
      playOnePulse();
    }, 4500); // 1.0s tone + 3.5s pause (standard 4.5s cadence)
  },

  stopDialingLoop() {
    this.isOutgoingDialing = false;
    if (this.dialingTimer) {
      clearInterval(this.dialingTimer);
      this.dialingTimer = null;
    }
    if (this.dialingAudioNodes && this.dialingAudioNodes.length > 0) {
      try {
        for (const node of this.dialingAudioNodes) {
          if (node.stop) {
            try { node.stop(); } catch (_) {}
          }
          if (node.disconnect) {
            try { node.disconnect(); } catch (_) {}
          }
        }
      } catch (_) {}
      this.dialingAudioNodes = [];
    }
    try {
      if (typeof callGo === "function") {
        callGo("goStopDialingTone");
      }
    } catch (_) {}
  },

  // Single Cyber Waiting Pulse (used when cycling relays or reconnecting)
  playWaitingPulse() {
    try {
      const ctx = this.init();
      if (!ctx) return;
      const now = ctx.currentTime;
      const dur = 0.42;

      const root = ctx.createOscillator();
      const fifth = ctx.createOscillator();
      const gain = ctx.createGain();

      root.type = "sine";
      root.frequency.setValueAtTime(432.0, now);
      fifth.type = "sine";
      fifth.frequency.setValueAtTime(648.0, now);

      gain.gain.setValueAtTime(0.0001, now);
      gain.gain.linearRampToValueAtTime(0.28, now + 0.05);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + dur);

      root.connect(gain);
      fifth.connect(gain);
      gain.connect(ctx.destination);

      root.start(now);
      fifth.start(now);
      root.stop(now + dur + 0.05);
      fifth.stop(now + dur + 0.05);
    } catch (_) {}
  },

  stopAllCallSounds() {
    this.isIncomingRinging = false;
    this.stopDialingLoop();
    try {
      if (typeof callGo === "function") {
        callGo("goStopRingtone");
      }
    } catch (_) {}
    if (this.audioRingtoneEl) {
      try {
        this.audioRingtoneEl.pause();
        this.audioRingtoneEl.currentTime = 0;
      } catch (_) {}
      this.audioRingtoneEl = null;
    }
  }
};

function playNotificationChime() {
  CyberSoundFX.playDM();
}

function requestDesktopNotificationPermission() {}

function showDesktopNotification(title, body, onClick) {}

document.addEventListener("click", () => {
  if (typeof CyberSoundFX !== "undefined" && CyberSoundFX && CyberSoundFX.init) {
    CyberSoundFX.init();
  }
}, { once: true });


// DOM Elements
const el = {
  globalSearchBar: document.getElementById("global-search-bar"),
  globalSearchInput: document.getElementById("global-search-input"),
  searchCountPill: document.getElementById("search-count-pill"),
  btnSearchClear: document.getElementById("btn-search-clear"),

  voiceCallBar: document.getElementById("voice-call-bar"),
  callModeBadge: document.getElementById("call-mode-badge"),
  callRouteSchema: document.getElementById("call-route-schema"),
  callDuration: document.getElementById("call-duration"),
  speakerMe: document.getElementById("speaker-me"),
  speakerMeNick: document.getElementById("speaker-me-nick"),
  speakerMeStatus: document.getElementById("speaker-me-status"),
  speakerMeBars: document.querySelectorAll("#speaker-me-bars .vbar"),
  speakerMeMic: document.getElementById("speaker-me-mic"),
  speakerPeer: document.getElementById("speaker-peer"),
  speakerPeerNick: document.getElementById("speaker-peer-nick"),
  speakerPeerStatus: document.getElementById("speaker-peer-status"),
  speakerPeerBars: document.querySelectorAll("#speaker-peer-bars .vbar"),
  speakerPeerSound: document.getElementById("speaker-peer-sound"),
  callAudioBridge: document.getElementById("call-audio-bridge"),
  bridgeBars: document.querySelectorAll(".bwave-bar"),
  btnMute: document.getElementById("btn-mute"),
  muteIcon: document.getElementById("mute-icon"),
  muteText: document.getElementById("mute-text"),
  btnScrambler: document.getElementById("btn-scrambler"),
  btnCycleRelay: document.getElementById("btn-cycle-relay"),
  btnToggleCodec: document.getElementById("btn-toggle-codec"),
  callCodecBadge: document.getElementById("call-codec-badge"),
  scramblerIcon: document.getElementById("scrambler-icon"),
  scramblerText: document.getElementById("scrambler-text"),
  btnHangup: document.getElementById("btn-hangup"),
  
  currentUserPill: document.getElementById("current-user-pill"),
  btnMyQr: document.getElementById("btn-my-qr"),
  modalQrCode: document.getElementById("modal-qr-code"),
  qrModalTitle: document.getElementById("qr-modal-title"),
  qrUserNick: document.getElementById("qr-user-nick"),
  qrCodeCanvasContainer: document.getElementById("qr-code-canvas-container"),
  qrModalUri: document.getElementById("qr-modal-uri"),
  btnCopyQrUri: document.getElementById("btn-copy-qr-uri"),
  myNickname: document.getElementById("my-nickname"),
  relaysStatus: document.getElementById("relays-status"),
  torStatus: document.getElementById("tor-status"),
  btnSwitchNetwork: document.getElementById("btn-switch-network"),
  valNetworkKey: document.getElementById("val-network-key"),
  modalNetwork: document.getElementById("modal-network"),
  netNameInput: document.getElementById("net-name-input"),
  netKeyInput: document.getElementById("net-key-input"),
  btnToggleNetKeyVisibility: document.getElementById("btn-toggle-net-key-visibility"),
  btnGenNetKey: document.getElementById("btn-gen-net-key"),
  btnScanNetQr: document.getElementById("btn-scan-net-qr"),
  networksSavedContainer: document.getElementById("networks-saved-container"),
  networksSavedList: document.getElementById("networks-saved-list"),
  btnNetResetDefault: document.getElementById("btn-net-reset-default"),
  btnNetApply: document.getElementById("btn-net-apply"),

  modalAccounts: document.getElementById("modal-accounts"),
  accountsModalTitle: document.getElementById("accounts-modal-title"),
  accountsModalIcon: document.getElementById("accounts-modal-icon"),
  stepNetworkSelection: document.getElementById("step-network-selection"),
  stepAccountSelection: document.getElementById("step-account-selection"),
  startupNetworksList: document.getElementById("startup-networks-list"),
  startupNetNameInput: document.getElementById("startup-net-name-input"),
  startupNetKeyInput: document.getElementById("startup-net-key-input"),
  btnToggleStartupNetKey: document.getElementById("btn-toggle-startup-net-key"),
  btnGenStartupNetKey: document.getElementById("btn-gen-startup-net-key"),
  btnScanStartupNetQr: document.getElementById("btn-scan-startup-net-qr"),
  btnStartupNetConnect: document.getElementById("btn-startup-net-connect"),
  btnAccBackToNets: document.getElementById("btn-acc-back-to-nets"),
  accChosenNetBadge: document.getElementById("acc-chosen-net-badge"),
  tabBtnMyAccounts: document.getElementById("tab-btn-my-accounts"),
  tabBtnCreateAccount: document.getElementById("tab-btn-create-account"),
  tabContentAccounts: document.getElementById("tab-content-accounts"),
  tabContentCreateAccount: document.getElementById("tab-content-create-account"),
  accountsListContainer: document.getElementById("accounts-list-container"),
  accNickInput: document.getElementById("acc-nick-input"),
  accNickValidationMsg: document.getElementById("acc-nick-validation-msg"),
  accDiscoveredSection: document.getElementById("acc-discovered-users-section"),
  accDiscoveredCount: document.getElementById("acc-discovered-count"),
  accDiscoveredList: document.getElementById("acc-discovered-users-list"),
  btnCreateAccountConfirm: document.getElementById("btn-create-account-confirm"),
  
  areasList: document.getElementById("areas-list"),
  areasCount: document.getElementById("areas-count"),
  sectionAreas: document.getElementById("section-areas"),
  headerAreas: document.getElementById("header-areas"),
  btnCreateArea: document.getElementById("btn-create-area"),
  modalCreateArea: document.getElementById("modal-create-area"),
  createAreaName: document.getElementById("create-area-name"),
  createAreaDesc: document.getElementById("create-area-desc"),
  btnSubmitCreateArea: document.getElementById("btn-submit-create-area"),
  contactsList: document.getElementById("contacts-list"),
  contactsCount: document.getElementById("contacts-count"),
  sectionContacts: document.getElementById("section-contacts"),
  headerContacts: document.getElementById("header-contacts"),
  
  currentAreaTitle: document.getElementById("current-area-title"),
  threadsCountBadge: document.getElementById("threads-count-badge"),
  threadsContainer: document.getElementById("threads-container"),
  btnRefresh: document.getElementById("btn-refresh"),
  btnOpenPurge: document.getElementById("btn-open-purge"),
  modalPurgeMessages: document.getElementById("modal-purge-messages"),
  btnSubmitPurge: document.getElementById("btn-submit-purge"),
  purgeKeepOwn: document.getElementById("purge-keep-own"),
  purgeOnlyCurrentArea: document.getElementById("purge-only-current-area"),
  purgeCurrentAreaLabel: document.getElementById("purge-current-area-label"),
  filterChipsTime: document.querySelectorAll(".filter-chip[data-time]"),
  filterChipUnread: document.getElementById("filter-chip-unread"),
  unreadFilterCount: document.getElementById("unread-filter-count"),
  filterChipOwn: document.getElementById("filter-chip-own"),
  btnSortMode: document.getElementById("btn-sort-mode"),
  sortModeLabel: document.getElementById("sort-mode-label"),
  sortDropdownMenu: document.getElementById("sort-dropdown-menu"),
  sortDropdownItems: document.querySelectorAll("#sort-dropdown-menu .dropdown-item"),

  
  readerTitle: document.getElementById("reader-subject"),
  readerPrivacyBadge: document.getElementById("reader-privacy-badge"),
  readerMeta: document.getElementById("reader-meta"),
  readerFrom: document.getElementById("reader-from"),
  readerTo: document.getElementById("reader-to"),
  readerDate: document.getElementById("reader-date"),
  readerBody: document.getElementById("reader-body"),
  readerActions: document.getElementById("reader-actions"),

  // Bottom Status Bar
  sbUser: document.getElementById("sb-user"),
  sbUserNick: document.getElementById("sb-user-nick"),
  sbRelays: document.getElementById("sb-relays"),
  sbTor: document.getElementById("sb-tor"),
  sbNetwork: document.getElementById("sb-network"),
  sbArea: document.getElementById("sb-area"),
  sbThreads: document.getElementById("sb-threads"),
  imgThumbnailContainer: document.getElementById("image-thumbnail-container"),
  imgThumbnailImg: document.getElementById("image-thumbnail-img"),
  imgThumbnailCaption: document.getElementById("image-thumbnail-caption"),
  attachmentCard: document.getElementById("attachment-card"),
  attFilename: document.getElementById("att-filename"),
  attFilesize: document.getElementById("att-filesize"),
  btnSaveAttachment: document.getElementById("btn-save-attachment"),
  btnRevealAttachment: document.getElementById("btn-reveal-attachment"),
  btnRevealTorMedia: document.getElementById("btn-reveal-tor-media"),
  
  btnReply: document.getElementById("btn-reply"),
  btnDirectCall: document.getElementById("btn-direct-call"),
  btnPinMsg: document.getElementById("btn-pin-msg"),
  btnBlockAuthor: document.getElementById("btn-block-author"),
  btnModBan: document.getElementById("btn-mod-ban"),
  btnDeleteMsg: document.getElementById("btn-delete-msg"),
  btnDeleteBranch: document.getElementById("btn-delete-branch"),
  btnCompose: document.getElementById("btn-compose"),
  btnNetworkDirectory: document.getElementById("btn-network-directory"),
  sidebarDirectoryBadge: document.getElementById("sidebar-directory-badge"),
  modalNetworkDirectory: document.getElementById("modal-network-directory"),
  directoryNetworkSubtitle: document.getElementById("directory-network-subtitle"),
  directorySelfCard: document.getElementById("directory-self-card"),
  directorySelfStatusIcon: document.getElementById("directory-self-status-icon"),
  directorySelfStatusText: document.getElementById("directory-self-status-text"),
  btnDirectoryToggleForm: document.getElementById("btn-directory-toggle-form"),
  btnDirectoryRemoveSelf: document.getElementById("btn-directory-remove-self"),
  directoryPublishForm: document.getElementById("directory-publish-form"),
  inputDirectoryAbout: document.getElementById("input-directory-about"),
  btnDirectoryPublishCancel: document.getElementById("btn-directory-publish-cancel"),
  btnDirectoryPublishConfirm: document.getElementById("btn-directory-publish-confirm"),
  inputDirectorySearch: document.getElementById("input-directory-search"),
  btnDirectoryRefresh: document.getElementById("btn-directory-refresh"),
  directoryListContainer: document.getElementById("directory-list-container"),
  directoryFooterCount: document.getElementById("directory-footer-count"),
  btnAddContact: document.getElementById("btn-add-contact"),
  contactsSearchInput: document.getElementById("contacts-search-input"),

  modalSettings: document.getElementById("modal-settings"),
  btnOpenSettings: document.getElementById("btn-open-settings"),
  btnOpenSettingsTop: document.getElementById("btn-open-settings-top"),
  btnSettingsCleanupContacts: document.getElementById("btn-settings-cleanup-contacts"),
  btnSettingsOpenPurgeMsgs: document.getElementById("btn-settings-open-purge-msgs"),
  btnSettingsSwitchNet: document.getElementById("btn-settings-switch-net"),
  btnSettingsSwitchAcc: document.getElementById("btn-settings-switch-acc"),
  btnSettingsKilllist: document.getElementById("btn-settings-killlist"),

  btnOpenKillList: document.getElementById("btn-open-killlist"),

  killListCount: document.getElementById("killlist-count"),
  btnOpenFileTransfers: document.getElementById("btn-open-file-transfers"),
  sbTransfers: document.getElementById("sb-transfers"),
  transfersCountBadge: document.getElementById("transfers-count-badge"),
  modalFileTransfers: document.getElementById("modal-file-transfers"),
  tabTransfersInbox: document.getElementById("tab-transfers-inbox"),
  tabTransfersOutbox: document.getElementById("tab-transfers-outbox"),
  transfersTabInboxCount: document.getElementById("transfers-tab-inbox-count"),
  transfersTabOutboxCount: document.getElementById("transfers-tab-outbox-count"),
  btnRefreshTransfers: document.getElementById("btn-refresh-transfers"),
  transfersListContainer: document.getElementById("transfers-list-container"),
  
  // Modals
  modalKillList: document.getElementById("modal-kill-list"),
  chkApplyModBans: document.getElementById("chk-apply-mod-bans"),
  killListContainer: document.getElementById("killlist-container"),
  killlistInputPK: document.getElementById("killlist-input-pk"),
  killlistBtnAdd: document.getElementById("killlist-btn-add"),
  modalCompose: document.getElementById("modal-compose"),
  composeTarget: document.getElementById("compose-target"),
  btnComposePickContact: document.getElementById("btn-compose-pick-contact"),
  composeContactSuggestions: document.getElementById("compose-contact-suggestions"),
  composeSubject: document.getElementById("compose-subject"),
  composeBody: document.getElementById("compose-body"),
  composeIsE2E: document.getElementById("compose-is-e2e"),
  composePrivacyOptions: document.getElementById("compose-privacy-options"),
  btnComposeGiftwrap: document.getElementById("btn-compose-giftwrap"),
  composeValGiftwrap: document.getElementById("compose-val-giftwrap"),
  btnComposeEphemeral: document.getElementById("btn-compose-ephemeral"),
  composeValEphemeral: document.getElementById("compose-val-ephemeral"),
  btnComposeBurn: document.getElementById("btn-compose-burn"),
  composeValBurn: document.getElementById("compose-val-burn"),
  composeAttach: document.getElementById("compose-attach"),
  btnSendMessage: document.getElementById("btn-send-message"),
  
  modalAddContact: document.getElementById("modal-add-contact"),
  contactNick: document.getElementById("contact-nick"),
  contactAddr: document.getElementById("contact-addr"),
  btnSaveContact: document.getElementById("btn-save-contact"),
  
  modalIncomingCall: document.getElementById("modal-incoming-call"),
  incomingCallerDesc: document.getElementById("incoming-caller-desc"),
  btnAcceptCall: document.getElementById("btn-accept-call"),
  btnRejectCall: document.getElementById("btn-reject-call"),

  modalIncomingDM: document.getElementById("modal-incoming-dm"),
  incomingDMFrom: document.getElementById("incoming-dm-from"),
  incomingDMTime: document.getElementById("incoming-dm-time"),
  incomingDMSubject: document.getElementById("incoming-dm-subject"),
  incomingDMBody: document.getElementById("incoming-dm-body"),
  btnIncomingDMChat: document.getElementById("btn-incoming-dm-chat"),
  btnIncomingDMRead: document.getElementById("btn-incoming-dm-read"),
  btnIncomingDMLater: document.getElementById("btn-incoming-dm-later"),
  btnCloseIncomingDM: document.getElementById("btn-close-incoming-dm"),

  // Incoming File Offer
  modalIncomingFileOffer: document.getElementById("modal-incoming-file-offer"),
  incomingFileFrom: document.getElementById("incoming-file-from"),
  incomingFileName: document.getElementById("incoming-file-name"),
  incomingFileSize: document.getElementById("incoming-file-size"),
  incomingFileText: document.getElementById("incoming-file-text"),
  btnAcceptIncomingFile: document.getElementById("btn-accept-incoming-file"),
  btnRejectIncomingFile: document.getElementById("btn-reject-incoming-file"),
  btnCloseIncomingFile: document.getElementById("btn-close-incoming-file"),
  
  modalCallPeer: document.getElementById("modal-call-peer"),
  callTargetNick: document.getElementById("call-target-nick"),
  callP2pTorWarning: document.getElementById("call-p2p-tor-warning"),
  btnStartCallConfirm: document.getElementById("btn-start-call-confirm"),

  // File Manager
  btnOpenFileManager: document.getElementById("btn-open-file-manager"),
  attachPreviewBadge: document.getElementById("attach-preview-badge"),
  attachBadgeIcon: document.getElementById("attach-badge-icon"),
  attachBadgeName: document.getElementById("attach-badge-name"),
  attachBadgeSize: document.getElementById("attach-badge-size"),
  btnClearAttach: document.getElementById("btn-clear-attach"),
  modalFileManager: document.getElementById("modal-file-manager"),
  fmQuickBar: document.getElementById("fm-quick-bar"),
  fmBtnUp: document.getElementById("fm-btn-up"),
  fmPathInput: document.getElementById("fm-path-input"),
  fmBtnGo: document.getElementById("fm-btn-go"),
  fmItemsList: document.getElementById("fm-items-list"),
  fmPreviewEmpty: document.getElementById("fm-preview-empty"),
  fmPreviewBox: document.getElementById("fm-preview-box"),
  fmPreviewVisual: document.getElementById("fm-preview-visual"),
  fmPreviewImg: document.getElementById("fm-preview-img"),
  fmPreviewIcon: document.getElementById("fm-preview-icon"),
  fmPreviewName: document.getElementById("fm-preview-name"),
  fmPreviewType: document.getElementById("fm-preview-type"),
  fmPreviewSize: document.getElementById("fm-preview-size"),
  fmBtnClear: document.getElementById("fm-btn-clear"),
  fmBtnSelect: document.getElementById("fm-btn-select"),

  // Live Chat
  btnGroupChat: document.getElementById("btn-group-chat"),
  btnOpenGroupChat: document.getElementById("btn-open-group-chat"),
  btnChatWithAuthor: document.getElementById("btn-chat-with-author"),
  modalChat: document.getElementById("stage-dm-view"),
  chatTitle: document.getElementById("chat-title"),
  chatSubtitle: document.getElementById("chat-subtitle"),
  chatBtnClear: document.getElementById("chat-btn-clear"),
  chatBtnResetRatchet: document.getElementById("chat-btn-reset-ratchet"),
  chatBtnCall: document.getElementById("chat-btn-call"),
  chatMessagesContainer: document.getElementById("chat-messages-container"),
  chatAttachBadge: document.getElementById("chat-attach-badge"),
  chatAttachThumb: document.getElementById("chat-attach-thumb"),
  chatAttachIcon: document.getElementById("chat-attach-icon"),
  chatAttachName: document.getElementById("chat-attach-name"),
  chatAttachSize: document.getElementById("chat-attach-size"),
  chatBtnClearAttach: document.getElementById("chat-btn-clear-attach"),
  chatBtnOpenAttach: document.getElementById("chat-btn-open-attach"),
  chatPrivacyToggles: document.getElementById("chat-privacy-toggles"),
  chatToggleGiftwrap: document.getElementById("chat-toggle-giftwrap"),
  chatValGiftwrap: document.getElementById("chat-val-giftwrap"),
  chatToggleBurn: document.getElementById("chat-toggle-burn"),
  chatValBurn: document.getElementById("chat-val-burn"),
  chatToggleEphemeral: document.getElementById("chat-toggle-ephemeral"),
  chatValEphemeral: document.getElementById("chat-val-ephemeral"),
  chatPrivacyBarBottom: document.getElementById("chat-privacy-bar-bottom"),
  chatActiveTransferBar: document.getElementById("chat-active-transfer-bar"),
  chatTransferFilename: document.getElementById("chat-transfer-filename"),
  chatTransferSpeed: document.getElementById("chat-transfer-speed"),
  chatTransferPercent: document.getElementById("chat-transfer-percent"),
  chatTransferProgressFill: document.getElementById("chat-transfer-progress-fill"),
  chatBtnCancelTransfer: document.getElementById("chat-btn-cancel-transfer"),

  globalActiveTransferBar: document.getElementById("global-active-transfer-bar"),
  globalTransferFilename: document.getElementById("global-transfer-filename"),
  globalTransferSpeed: document.getElementById("global-transfer-speed"),
  globalTransferPercent: document.getElementById("global-transfer-percent"),
  globalTransferProgressFill: document.getElementById("global-transfer-progress-fill"),
  globalBtnCancelTransfer: document.getElementById("global-btn-cancel-transfer"),

  chatInputText: document.getElementById("chat-input-text"),
  chatBtnSend: document.getElementById("chat-btn-send"),
  chatBtnSecretInvite: document.getElementById("chat-btn-secret-invite"),
  modalDmSecretInvite: document.getElementById("modal-dm-secret-invite"),
  dmSecretInviteList: document.getElementById("dm-secret-invite-list"),

  // Camera & Video Recorder
  btnOpenCameraRecorder: document.getElementById("btn-open-camera-recorder"),
  chatBtnOpenCamera: document.getElementById("chat-btn-open-camera"),
  modalCameraRecorder: document.getElementById("modal-camera-recorder"),
  camModeVideo: document.getElementById("cam-mode-video"),
  camModePhoto: document.getElementById("cam-mode-photo"),
  camStreamVideo: document.getElementById("cam-stream-video"),
  camPlaybackVideo: document.getElementById("cam-playback-video"),
  camPhotoPreview: document.getElementById("cam-photo-preview"),
  camRecordingBadge: document.getElementById("cam-recording-badge"),
  camRecordingTimer: document.getElementById("cam-recording-timer"),
  camStatusTip: document.getElementById("cam-status-tip"),
  camLiveControls: document.getElementById("cam-live-controls"),
  btnCamRecordStart: document.getElementById("btn-cam-record-start"),
  btnCamRecordStop: document.getElementById("btn-cam-record-stop"),
  btnCamTakePhoto: document.getElementById("btn-cam-take-photo"),
  camResultControls: document.getElementById("cam-result-controls"),
  btnCamRetake: document.getElementById("btn-cam-retake"),
  btnCamAccept: document.getElementById("btn-cam-accept"),

  // QR Code Scanner
  btnOpenQrScanner: document.getElementById("btn-open-qr-scanner"),
  modalQrScanner: document.getElementById("modal-qr-scanner"),
  qrScannerViewport: document.getElementById("qr-scanner-viewport"),
  qrScannerVideo: document.getElementById("qr-scanner-video"),
  qrScannerCanvas: document.getElementById("qr-scanner-canvas"),
  qrScannerStatus: document.getElementById("qr-scanner-status"),
  qrFileInput: document.getElementById("qr-file-input"),
  btnQrPaste: document.getElementById("btn-qr-paste")
};

// Safe Go API wrapper
async function callGo(funcName, ...args) {
  if (window[funcName]) {
    try {
      const res = await window[funcName](...args);
      return typeof res === "string" ? JSON.parse(res) : res;
    } catch (e) {
      const errStr = (e && e.message) ? e.message : String(e);
      if (window.goLogJS) window.goLogJS(`[JS_CALL_ERR] ${funcName}: ${errStr}`);
      console.error(`Error calling ${funcName}:`, e);
      return { ok: false, error: errStr };
    }
  }
  if (window.goLogJS) window.goLogJS(`[JS_CALL_MISSING] ${funcName}`);
  return { ok: false, error: `Function ${funcName} not found` };
}

// Direct WebKit Voice Call Notification Handlers (Bypasses backend sync latency/throttle)
window._directIncomingCallActive = false;

window.showIncomingCallDirect = function(callerNick, callerPK, mode, isPQC) {
  window._directIncomingCallActive = true;
  let modeText = "⚡ P2P Direct";
  if (mode === "relay") modeText = "🌐 Nostr Relay";
  else if (mode === "tor") modeText = "🧅 Tor Onion";
  let callerName = callerNick || "Peer";
  if (callerPK && (!callerNick || callerNick === "Unknown" || callerNick === "Peer" || callerNick.length === 64 || callerNick.startsWith("npub1"))) {
    callerName = resolveNick(callerPK, callerNick);
  }
  if (el.incomingCallerDesc) {
    el.incomingCallerDesc.innerText = `Incoming call from ${callerName} (${modeText})...`;
  }
  const pqcEl = document.getElementById("incoming-call-pqc");
  if (pqcEl) {
    if (isPQC) {
      pqcEl.classList.remove("hidden");
      pqcEl.style.display = "inline-flex";
    } else {
      pqcEl.classList.add("hidden");
      pqcEl.style.display = "none";
    }
  }
  if (el.modalIncomingCall) {
    el.modalIncomingCall.classList.remove("hidden");
  }
  if (window.CyberSoundFX && typeof CyberSoundFX.startCallLoop === "function") {
    CyberSoundFX.startCallLoop();
  }
};

window.hideIncomingCallDirect = function() {
  window._directIncomingCallActive = false;
  if (el.modalIncomingCall) {
    el.modalIncomingCall.classList.add("hidden");
  }
  if (window.CyberSoundFX && typeof CyberSoundFX.stopCallLoop === "function") {
    CyberSoundFX.stopCallLoop();
  }
};

window.onCallAnsweredDirect = async function() {
  if (window.CyberSoundFX && typeof CyberSoundFX.stopAllCallSounds === "function") {
    CyberSoundFX.stopAllCallSounds();
  }
  try {
    if (typeof callGo === "function") {
      const status = await callGo("goGetCallStatus");
      if (status && status.is_active && typeof showCallBar === "function") {
        showCallBar(status);
      }
    }
  } catch (_) {}
  if (typeof syncStateWithBackend === "function") {
    syncStateWithBackend();
  }
};

window.showIncomingDMDirect = function(fromNick, fromPK, subject, body, snippet, id, dateStr) {
  let dmItem;
  if (typeof fromNick === "object" && fromNick !== null) {
    const o = fromNick;
    fromNick = o.from_nick || o.FromNick || "";
    fromPK = o.from_pk || o.FromPK || "";
    subject = o.subject || o.Subject || "";
    body = o.body || o.Body || "";
    snippet = o.snippet || o.Snippet || "";
    id = o.id || o.ID || "";
    dateStr = o.date_str || o.DateStr || "";
  }

  const incFromPK = (fromPK || "").toLowerCase();
  const incFromNick = (fromNick || "").toLowerCase();
  const curTarget = (chatState.target || "").toLowerCase();
  const curTargetPK = (chatState.targetPK || "").toLowerCase();

  const isChatOpenWithSender = chatState.active && chatState.chatType === "e2e" && (
    (incFromPK && (incFromPK === curTargetPK || incFromPK === curTarget)) ||
    (incFromNick && (incFromNick === curTarget || incFromNick === curTargetPK))
  );

  if (isChatOpenWithSender) {
    if (typeof loadChatHistory === "function") {
      loadChatHistory(false);
    }
    return;
  }

  dmItem = {
    id: id,
    from_nick: fromNick || "Peer",
    from_pk: fromPK,
    subject: subject || "Direct Message (E2E)",
    body: body || "",
    snippet: snippet || body || "",
    date_str: dateStr || "Just now"
  };

  activeIncomingDM = dmItem;
  if (lastNotifiedDMId !== id) {
    lastNotifiedDMId = id;
    if (typeof playNotificationChime === "function") {
      playNotificationChime();
    }
    if (typeof showDesktopNotification === "function") {
      showDesktopNotification(
        `💬 Message from ${dmItem.from_nick}`,
        dmItem.snippet || dmItem.body || "New direct message",
        () => {
          openChatModal("e2e", dmItem.from_pk || dmItem.from_nick);
        }
      );
    }
  }

  const incomingDMFrom = (el && el.incomingDMFrom) || document.getElementById("incoming-dm-from");
  const incomingDMTime = (el && el.incomingDMTime) || document.getElementById("incoming-dm-time");
  const incomingDMSubject = (el && el.incomingDMSubject) || document.getElementById("incoming-dm-subject");
  const incomingDMBody = (el && el.incomingDMBody) || document.getElementById("incoming-dm-body");
  const modalIncomingDM = (el && el.modalIncomingDM) || document.getElementById("modal-incoming-dm");

  if (incomingDMFrom) incomingDMFrom.innerText = dmItem.from_nick;
  if (incomingDMTime) incomingDMTime.innerText = dmItem.date_str;
  if (incomingDMSubject) incomingDMSubject.innerText = "Subject: " + dmItem.subject;
  if (incomingDMBody) incomingDMBody.innerText = dmItem.body || dmItem.snippet;
  if (modalIncomingDM) modalIncomingDM.classList.remove("hidden");
};
showIncomingDMDirect = window.showIncomingDMDirect;

// In-App Universal Modal Confirm Dialog (WebKit Safe)
function showAppConfirm(title, message, confirmText = "Delete", isDanger = true) {
  if (window.i18n && typeof window.i18n.t === "function") {
    title = window.i18n.t(title);
    message = window.i18n.t(message);
    confirmText = window.i18n.t(confirmText);
  }
  return new Promise((resolve) => {
    const modal = document.getElementById("modal-confirm");
    const titleEl = document.getElementById("confirm-title");
    const msgEl = document.getElementById("confirm-message");
    const btnOk = document.getElementById("confirm-btn-ok");
    const btnCancel = document.getElementById("confirm-btn-cancel");
    const btnClose = document.getElementById("confirm-btn-close");

    if (!modal || !btnOk || !btnCancel) {
      resolve(true);
      return;
    }

    if (titleEl) titleEl.innerText = title;
    if (msgEl) msgEl.innerText = message;
    btnOk.innerText = confirmText;
    btnOk.className = isDanger ? "btn btn-danger" : "btn btn-primary";

    modal.classList.remove("hidden");

    const cleanup = () => {
      modal.classList.add("hidden");
      btnOk.onclick = null;
      btnCancel.onclick = null;
      if (btnClose) btnClose.onclick = null;
    };

    btnOk.onclick = (e) => {
      e.stopPropagation();
      cleanup();
      resolve(true);
    };

    btnCancel.onclick = (e) => {
      e.stopPropagation();
      cleanup();
      resolve(false);
    };

    if (btnClose) {
      btnClose.onclick = (e) => {
        e.stopPropagation();
        cleanup();
        resolve(false);
      };
    }
  });
}

// In-App Universal Alert Dialog (WebKit Safe)
function showAppAlert(title, message) {
  if (window.i18n && typeof window.i18n.t === "function") {
    title = window.i18n.t(title);
    message = window.i18n.t(message);
  }
  return new Promise((resolve) => {
    const modal = document.getElementById("modal-alert");
    const titleEl = document.getElementById("alert-title");
    const msgEl = document.getElementById("alert-message");
    const btnOk = document.getElementById("alert-btn-ok");
    const btnClose = document.getElementById("alert-btn-close");

    if (!modal || !btnOk) {
      resolve();
      return;
    }

    if (titleEl) titleEl.innerText = title;
    if (msgEl) msgEl.innerText = message;

    modal.classList.remove("hidden");

    const cleanup = () => {
      modal.classList.add("hidden");
      btnOk.onclick = null;
      if (btnClose) btnClose.onclick = null;
    };

    btnOk.onclick = (e) => {
      e.stopPropagation();
      cleanup();
      resolve();
    };

    if (btnClose) {
      btnClose.onclick = (e) => {
        e.stopPropagation();
        cleanup();
        resolve();
      };
    }
  });
}

// Database Encryption Key Mismatch Modal: Ask user to recreate or generate new key
function promptDatabaseKeyMismatch(errorText, profileName, networkKey) {
  return new Promise((resolve) => {
    const modal = document.getElementById("modal-db-key-mismatch");
    const detailsEl = document.getElementById("db-mismatch-details");
    const btnRecreate = document.getElementById("db-mismatch-btn-recreate");
    const btnGenKey = document.getElementById("db-mismatch-btn-genkey");
    const btnCancel = document.getElementById("db-mismatch-btn-cancel");
    const btnClose = document.getElementById("db-mismatch-btn-close");

    if (!modal) {
      resolve(null);
      return;
    }

    if (detailsEl) detailsEl.innerText = errorText || "Unknown key mismatch error";
    modal.classList.remove("hidden");

    const cleanup = () => {
      modal.classList.add("hidden");
      if (btnRecreate) btnRecreate.onclick = null;
      if (btnGenKey) btnGenKey.onclick = null;
      if (btnCancel) btnCancel.onclick = null;
      if (btnClose) btnClose.onclick = null;
    };

    if (btnRecreate) {
      btnRecreate.onclick = async () => {
        cleanup();
        updateProfileLoadingStatus("Recreating database...");
        const res = await callGo("goRecreateDatabase", profileName, networkKey);
        if (res && !res.ok) {
          await showAppAlert("Recreate failed", res.error || "Failed to recreate database");
        }
        resolve("recreated");
      };
    }

    if (btnGenKey) {
      btnGenKey.onclick = async () => {
        cleanup();
        updateProfileLoadingStatus("Generating new master key and re-initializing database...");
        const res = await callGo("goResetDatabaseMasterKey", profileName, networkKey);
        if (res && !res.ok) {
          await showAppAlert("Key generation failed", res.error || "Failed to generate key");
        }
        resolve("new_key");
      };
    }

    if (btnCancel) {
      btnCancel.onclick = () => {
        cleanup();
        resolve(null);
      };
    }
    if (btnClose) {
      btnClose.onclick = () => {
        cleanup();
        resolve(null);
      };
    }
  });
}


// External Link Confirmation Modal
let linkConfirmState = {
  activeUrl: "",
  domain: "",
  isBlocked: false
};

function getBlockedLinkDomains() {
  try {
    const raw = localStorage.getItem("nostr_blocked_link_domains");
    return raw ? JSON.parse(raw) : [];
  } catch (_) {
    return [];
  }
}

function setBlockedLinkDomains(domains) {
  try {
    localStorage.setItem("nostr_blocked_link_domains", JSON.stringify(domains));
  } catch (_) {}
}

function isLinkDomainBlocked(domainOrUrl) {
  if (!domainOrUrl) return false;
  const blocked = getBlockedLinkDomains();
  let domain = domainOrUrl.toLowerCase();
  try {
    if (domain.startsWith("http://") || domain.startsWith("https://")) {
      domain = new URL(domain).hostname.toLowerCase();
    }
  } catch (_) {}
  return blocked.includes(domain);
}

function toggleBlockLinkDomain(domain) {
  if (!domain) return false;
  let blocked = getBlockedLinkDomains();
  const d = domain.toLowerCase();
  let nowBlocked = false;
  if (blocked.includes(d)) {
    blocked = blocked.filter(x => x !== d);
    nowBlocked = false;
  } else {
    blocked.push(d);
    nowBlocked = true;
  }
  setBlockedLinkDomains(blocked);
  return nowBlocked;
}

function showLinkConfirmModal(url) {
  if (!url) return;
  let domain = "";
  try {
    domain = new URL(url).hostname;
  } catch (_) {
    domain = url.split("/")[2] || url;
  }
  const isBlocked = isLinkDomainBlocked(domain);

  linkConfirmState = {
    activeUrl: url,
    domain: domain,
    isBlocked: isBlocked
  };

  const modal = document.getElementById("modal-link-confirm");
  const urlEl = document.getElementById("link-confirm-url");
  const bannerEl = document.getElementById("link-confirm-warning-banner");
  const bannerText = document.getElementById("link-confirm-warning-text");
  const btnBlock = document.getElementById("btn-block-external-link");
  const btnProceed = document.getElementById("btn-proceed-external-link");
  const btnCancel = document.getElementById("btn-cancel-external-link");
  const btnClose = document.getElementById("btn-close-link-confirm");
  const btnCopy = document.getElementById("btn-copy-external-url");

  if (!modal) return;

  if (urlEl) urlEl.innerText = url;
  if (bannerEl) {
    if (isBlocked) {
      bannerEl.classList.remove("hidden");
      if (bannerText) bannerText.innerText = `Domain "${domain}" is on the blocklist!`;
    } else {
      bannerEl.classList.add("hidden");
    }
  }
  if (btnBlock) {
    btnBlock.innerHTML = isBlocked ? "✓ Unblock" : "🚫 Block";
    btnBlock.className = isBlocked ? "btn btn-secondary" : "btn btn-danger";
  }
  if (btnProceed) {
    btnProceed.innerHTML = isBlocked ? "⚠️ Open Anyway" : "🌐 Open";
  }

  const cleanup = () => {
    modal.classList.add("hidden");
    linkConfirmState.activeUrl = "";
    if (btnProceed) btnProceed.onclick = null;
    if (btnBlock) btnBlock.onclick = null;
    if (btnCopy) btnCopy.onclick = null;
    if (btnCancel) btnCancel.onclick = null;
    if (btnClose) btnClose.onclick = null;
  };

  if (btnProceed) {
    btnProceed.onclick = (e) => {
      e.stopPropagation();
      const targetUrl = linkConfirmState.activeUrl;
      cleanup();
      if (targetUrl) {
        if (/^https?:\/\//i.test(targetUrl)) {
          callGo("goOpenURL", targetUrl);
        } else {
          if (typeof showToast === "function") showToast(window.i18n ? window.i18n.t("toast_unsafe_proto") : "⚠️ Blocked unsafe link protocol!");
        }
      }
    };
  }

  if (btnBlock) {
    btnBlock.onclick = (e) => {
      e.stopPropagation();
      const dom = linkConfirmState.domain;
      const nowBlocked = toggleBlockLinkDomain(dom);
      cleanup();
      if (nowBlocked) {
        if (typeof showToast === "function") showToast(window.i18n ? window.i18n.t("toast_domain_blocked", dom) : `🚫 Domain "${dom}" added to blocklist`);
      } else {
        if (typeof showToast === "function") showToast(`✓ Domain "${dom}" unblocked`);
      }
    };
  }

  if (btnCopy) {
    btnCopy.onclick = (e) => {
      e.stopPropagation();
      if (typeof copyToClipboard === "function") {
        copyToClipboard(linkConfirmState.activeUrl, "Link copied to clipboard");
      }
    };
  }

  if (btnCancel) {
    btnCancel.onclick = (e) => {
      e.stopPropagation();
      cleanup();
    };
  }

  if (btnClose) {
    btnClose.onclick = (e) => {
      e.stopPropagation();
      cleanup();
    };
  }

  modal.classList.remove("hidden");
}

let profileLoadingStartTime = 0;

async function showProfileLoading(statusText = "Loading profile...", titleText = "Sign in") {
  profileLoadingStartTime = Date.now();
  const modal = document.getElementById("modal-profile-loading");
  const txt = document.getElementById("profile-loading-status");
  const titleEl = document.getElementById("profile-loading-title");

  if (txt && statusText) txt.innerText = statusText;
  if (titleEl && titleText) titleEl.innerText = titleText;

  if (modal) {
    modal.style.transition = "none";
    modal.style.opacity = "1";
    modal.style.display = "flex";
    modal.classList.remove("hidden");
    // Force layout reflow so WebKit commits the style change
    void modal.offsetHeight;
  }

  // Double requestAnimationFrame + 40ms timeout ensures WebKit paints
  // the overlay and starts the CSS spinner animation before any IPC calls begin
  await new Promise((resolve) => {
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        setTimeout(resolve, 40);
      });
    });
  });
}

function updateProfileLoadingStatus(statusText) {
  const txt = document.getElementById("profile-loading-status");
  if (txt && statusText) txt.innerText = statusText;
}

async function hideProfileLoading() {
  const modal = document.getElementById("modal-profile-loading");
  if (!modal) return;

  // Ensure minimum display time of 250ms so the user sees a smooth visual confirmation
  // and the spinner doesn't flash violently for a few milliseconds
  const elapsed = Date.now() - profileLoadingStartTime;
  if (elapsed < 250) {
    await new Promise((r) => setTimeout(r, 250 - elapsed));
  }

  return new Promise((resolve) => {
    modal.style.transition = "opacity 0.25s cubic-bezier(0.4, 0, 0.2, 1)";
    modal.style.opacity = "0";
    setTimeout(() => {
      modal.classList.add("hidden");
      modal.style.display = "";
      modal.style.transition = "";
      resolve();
    }, 260);
  });
}

// Safe local storage helpers for WebKit / webview opaque origin compatibility
const memoryStore = {};
function safeStorageGet(key, def = null) {
  try {
    if (typeof window !== "undefined" && window.localStorage) {
      const val = window.localStorage.getItem(key);
      return val !== null ? val : def;
    }
  } catch (_) {}
  return (key in memoryStore) ? memoryStore[key] : def;
}

function safeStorageSet(key, val) {
  try {
    if (typeof window !== "undefined" && window.localStorage) {
      window.localStorage.setItem(key, val);
    }
  } catch (_) {}
  memoryStore[key] = val;
}

// Safe helper to wait until Go bindings are injected by webview
async function waitForGoBindings(maxWaitMs = 3000) {
  const start = Date.now();
  while (!window.goGetAppInfo && (Date.now() - start < maxWaitMs)) {
    await new Promise(r => setTimeout(r, 20));
  }
}


function t(key, ...args) {
  if (window.i18n && window.i18n.t) {
    return window.i18n.t(key, ...args);
  }
  return key;
}

// Bootstrap
async function startApp() {
  if (window.goLogJS) window.goLogJS("[JS] startApp booting up...");
  try {
    setupEventListeners();
  } catch (err) {
    if (window.goLogJS) window.goLogJS(`[JS_ERR] setupEventListeners: ${err.message}`);
    console.error("Error during setupEventListeners:", err);
  }
  try {
    await waitForGoBindings();
  } catch (err) {
    if (window.goLogJS) window.goLogJS(`[JS_ERR] waitForGoBindings: ${err.message}`);
    console.error("Error during waitForGoBindings:", err);
  }
  try {
    if (window.i18n && window.i18n.applyTranslations) {
      window.i18n.applyTranslations();
    }
    window.addEventListener("languageChanged", () => {
      reRenderAllUI();
    });
    await initApp();
    if (window.goLogJS) window.goLogJS("[JS] initApp completed successfully");
  } catch (err) {
    if (window.goLogJS) window.goLogJS(`[JS_ERR] initApp: ${err.message}`);
    console.error("Error during initApp:", err);
  }
  // Poll background state with chained setTimeout to prevent thundering herd / overlapping calls
  const scheduleNextSync = () => {
    setTimeout(async () => {
      try {
        await syncStateWithBackend();
      } catch (err) {
        if (window.goLogJS) window.goLogJS(`[JS_ERR] syncStateWithBackend: ${err.message}`);
        console.error("Error syncing state with backend:", err);
      } finally {
        scheduleNextSync();
      }
    }, 1000);
  };
  scheduleNextSync();
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", startApp);
} else {
  startApp();
}

function setupSidebarFolding() {
  try {
    const secAreas = el.sectionAreas || document.getElementById("section-areas");
    const secContacts = el.sectionContacts || document.getElementById("section-contacts");
    const headerAreas = el.headerAreas || document.getElementById("header-areas");
    const headerContacts = el.headerContacts || document.getElementById("header-contacts");

    // Restore saved collapse states safely
    const areasFolded = safeStorageGet("nostr_golded_fold_areas", "0") === "1";
    const contactsFolded = safeStorageGet("nostr_golded_fold_contacts", "0") === "1";

    if (secAreas && areasFolded) {
      secAreas.classList.add("collapsed");
    }
    if (secContacts && contactsFolded) {
      secContacts.classList.add("collapsed");
    }

    if (headerAreas && secAreas) {
      headerAreas.addEventListener("click", (e) => {
        if (e.target.closest("#btn-create-area")) return;
        secAreas.classList.toggle("collapsed");
        const isCollapsed = secAreas.classList.contains("collapsed");
        safeStorageSet("nostr_golded_fold_areas", isCollapsed ? "1" : "0");
      });
    }

    if (headerContacts && secContacts) {
      headerContacts.addEventListener("click", (e) => {
        if (e.target.closest("#btn-add-contact") || e.target.closest("#btn-cleanup-contacts-no-chat")) return;
        secContacts.classList.toggle("collapsed");
        const isCollapsed = secContacts.classList.contains("collapsed");
        safeStorageSet("nostr_golded_fold_contacts", isCollapsed ? "1" : "0");
      });
    }


    // If user clicks "+" on a collapsed section, auto-unfold it
    if (el.btnCreateArea && secAreas) {
      el.btnCreateArea.addEventListener("click", (e) => {
        e.stopPropagation();
        if (secAreas.classList.contains("collapsed")) {
          secAreas.classList.remove("collapsed");
          safeStorageSet("nostr_golded_fold_areas", "0");
        }
      });
    }

    if (el.btnAddContact && secContacts) {
      el.btnAddContact.addEventListener("click", (e) => {
        e.stopPropagation();
        if (secContacts.classList.contains("collapsed")) {
          secContacts.classList.remove("collapsed");
          safeStorageSet("nostr_fold_contacts", "0");
        }
      });
    }
  } catch (err) {
    console.error("setupSidebarFolding failed safely:", err);
  }
}

function setupMessageToolbarListeners() {
  // Time filter chips: [All] [1d] [2d] [7d] [30d]
  if (el.filterChipsTime) {
    el.filterChipsTime.forEach(chip => {
      chip.addEventListener("click", () => {
        el.filterChipsTime.forEach(c => c.classList.remove("active"));
        chip.classList.add("active");
        state.timeFilter = chip.dataset.time || "all";
        lastTreeKey = "";
        renderTreeItems(state.rawTreeItems, state.totalMessages, state.totalThreads);
      });
    });
  }

  // Unread filter toggle: [🔴 New]
  if (el.filterChipUnread) {
    el.filterChipUnread.addEventListener("click", () => {
      state.filterUnread = !state.filterUnread;
      state.filterUnreadSessionIds.clear();
      el.filterChipUnread.classList.toggle("active", state.filterUnread);
      lastTreeKey = "";
      renderTreeItems(state.rawTreeItems, state.totalMessages, state.totalThreads);
    });
  }

  // Own filter toggle: [👤 Mine]
  if (el.filterChipOwn) {
    el.filterChipOwn.addEventListener("click", () => {
      state.filterOwn = !state.filterOwn;
      el.filterChipOwn.classList.toggle("active", state.filterOwn);
      lastTreeKey = "";
      renderTreeItems(state.rawTreeItems, state.totalMessages, state.totalThreads);
    });
  }

  // Sort dropdown toggle
  if (el.btnSortMode && el.sortDropdownMenu) {
    el.btnSortMode.addEventListener("click", (e) => {
      e.stopPropagation();
      el.sortDropdownMenu.classList.toggle("hidden");
    });

    document.addEventListener("click", (e) => {
      if (!e.target.closest(".sort-dropdown-wrap") && el.sortDropdownMenu) {
        el.sortDropdownMenu.classList.add("hidden");
      }
    });

    if (el.sortDropdownItems) {
      // Sync initial active state and button label with state.sortMode
      el.sortDropdownItems.forEach(item => {
        if (item.dataset.sort === state.sortMode) {
          el.sortDropdownItems.forEach(i => i.classList.remove("active"));
          item.classList.add("active");
          if (el.sortModeLabel) {
            el.sortModeLabel.innerText = item.innerText;
          }
        }
      });

      el.sortDropdownItems.forEach(item => {
        item.addEventListener("click", () => {
          const mode = item.dataset.sort;
          if (mode) {
            state.sortMode = mode;
            try {
              localStorage.setItem("nostr_bbs_sort_mode", mode);
            } catch (_) {}
            el.sortDropdownItems.forEach(i => i.classList.remove("active"));
            item.classList.add("active");
            if (el.sortModeLabel) {
              el.sortModeLabel.innerText = item.innerText;
            }
            if (el.sortDropdownMenu) {
              el.sortDropdownMenu.classList.add("hidden");
            }
            lastTreeKey = "";
            renderTreeItems(state.rawTreeItems, state.totalMessages, state.totalThreads);
          }
        });
      });
    }
  }

  // Purge modal open
  if (el.btnOpenPurge) {
    el.btnOpenPurge.addEventListener("click", () => {
      if (el.purgeCurrentAreaLabel) {
        el.purgeCurrentAreaLabel.innerText = state.currentArea || defaultNetProfile.defaultArea;
      }
      if (el.modalPurgeMessages) {
        el.modalPurgeMessages.classList.remove("hidden");
      }
    });
    document.querySelectorAll('input[name="purge-days"]').forEach(radio => {
      radio.addEventListener("change", () => {
        if (radio.value === "0" && radio.checked && el.purgeKeepOwn) {
          el.purgeKeepOwn.checked = false;
        }
      });
    });
  }

  // Submit Purge
  if (el.btnSubmitPurge) {
    el.btnSubmitPurge.addEventListener("click", async () => {
      const selectedRadio = document.querySelector('input[name="purge-days"]:checked');
      const days = selectedRadio ? parseInt(selectedRadio.value, 10) : 7;
      const keepOwn = el.purgeKeepOwn ? el.purgeKeepOwn.checked : true;
      const onlyCurrent = el.purgeOnlyCurrentArea ? el.purgeOnlyCurrentArea.checked : true;
      const targetArea = onlyCurrent ? (state.currentArea || defaultNetProfile.defaultArea) : "";

      el.btnSubmitPurge.disabled = true;
      el.btnSubmitPurge.innerText = "⏳ Purging...";

      try {
        const resp = await callGo("goPurgeMessages", targetArea, days, keepOwn);
        let resObj = resp;
        if (typeof resObj === "string") {
          try { resObj = JSON.parse(resObj); } catch (_) {}
        }

        if (resObj && (resObj.ok || resObj.success)) {
          showToast(t("cleanup_done_format", resObj.count || 0), "success");
          if (el.modalPurgeMessages) el.modalPurgeMessages.classList.add("hidden");
          lastTreeKey = "";
          lastAreasKey = "";
          syncStateWithBackend();
        } else {
          showToast(`Purge error: ${(resObj && resObj.error) || "Unknown error"}`, "error");
        }
      } catch (err) {
        showToast(`Purge error: ${err.message || err}`, "error");
      } finally {
        el.btnSubmitPurge.disabled = false;
        el.btnSubmitPurge.innerText = "🧹 Purge Now";
      }
    });
  }
}

function setupEventListeners() {
  setupSidebarFolding();
  setupSecretGroupsEvents();
  setupMessageToolbarListeners();
  setupReaderScrollNavigation();

  // Modal Close buttons
  document.querySelectorAll("[data-close]").forEach(btn => {
    btn.addEventListener("click", () => {
      const targetId = btn.getAttribute("data-close");
      if (targetId === "modal-accounts" && (currentStartupStep === 1 || isStartupFlowActive || !state.profileName || state.profileName.toLowerCase() === "default")) {
        return; // Network and user selection are mandatory on startup!
      }
      const targetEl = document.getElementById(targetId);
      if (targetEl) targetEl.classList.add("hidden");
      if (targetId === "modal-chat") {
        closeChatModal();
      }
      if (targetId === "modal-qr-scanner") {
        closeQrScanner();
      }
      if (targetId === "modal-accounts") {
        callGo("goDismissStartupPicker");
        lastAreasKey = "";
        lastTreeKey = "";
        lastContactsKey = "";
        syncStateWithBackend();
      }
      if (targetId === "modal-file-manager") {
        if (chatState && chatState.active && el.chatInputText) {
          el.chatInputText.focus();
        }
      }
      if (targetId === "modal-camera-recorder") {
        closeCameraRecorder();
      }
    });
  });

  // Global Search & Filter Input Listeners (Conferences, Contacts, Messages)
  const triggerSearchFilter = () => {
    lastTreeKey = "";
    lastAreasKey = "";
    lastContactsKey = "";
    renderTreeItems(state.rawTreeItems || state.treeItems || [], state.totalMessages, state.totalThreads);
    if (state.rawAreas) renderAreas(state.rawAreas, state.currentArea, state.currentAreaDisp);
    if (state.rawContacts) renderContacts(state.rawContacts);
  };

  if (el.globalSearchInput) {
    el.globalSearchInput.addEventListener("input", () => {
      state.searchQuery = el.globalSearchInput.value.trim();
      triggerSearchFilter();
    });

    el.globalSearchInput.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        el.globalSearchInput.value = "";
        state.searchQuery = "";
        el.globalSearchInput.blur();
        triggerSearchFilter();
        e.preventDefault();
      }
    });
  }

  if (el.btnSearchClear) {
    el.btnSearchClear.addEventListener("click", () => {
      if (el.globalSearchInput) el.globalSearchInput.value = "";
      state.searchQuery = "";
      triggerSearchFilter();
      if (el.globalSearchInput) el.globalSearchInput.focus();
    });
  }

  // Global delegation for user profile menu & account switcher
  document.addEventListener("click", (e) => {
    const openAccBtn = e.target.closest("#btn-open-accounts");
    if (openAccBtn) {
      e.preventDefault();
      e.stopPropagation();
      const menu = document.getElementById("profile-dropdown-menu");
      if (menu) menu.classList.add("hidden");
      openAccountsModal(false);
      return;
    }
    const userBtn = e.target.closest("#current-user-pill");
    if (userBtn) {
      e.preventDefault();
      e.stopPropagation();
      const menu = document.getElementById("profile-dropdown-menu");
      if (menu) {
        menu.classList.toggle("hidden");
      } else {
        openAccountsModal(false);
      }
    }
  });

  // QR Code profile modal listener
  document.addEventListener("click", (e) => {
    const qrBtn = e.target.closest("#btn-my-qr, .btn-show-my-qr");
    if (qrBtn) {
      e.preventDefault();
      e.stopPropagation();
      const menu = document.getElementById("profile-dropdown-menu");
      if (menu) menu.classList.add("hidden");
      openQrCodeModal(state.myNpub || state.myPubKey, state.currentProfile || (el.myNickname ? el.myNickname.innerText : "You"));
    }
  });

  // Soundtest & Echo Mode Toggle Listener
  document.addEventListener("click", async (e) => {
    const echoBtn = e.target.closest("#btn-toggle-echo, #sb-soundtest");
    if (echoBtn) {
      e.preventDefault();
      e.stopPropagation();
      const res = await callGo("goToggleEchoMode");
      if (res && res.ok) {
        if (typeof showToast === "function") {
          showToast(res.echo_mode ? "🎧 Echo auto-answer ON!" : "🎧 Echo auto-answer OFF", res.echo_mode ? "success" : "info");
        }
        await syncStateWithBackend();
      }
    }
  });

  // Global click delegation for clickable external links in messages
  document.addEventListener("click", (e) => {
    const linkEl = e.target.closest("a.msg-link, a[data-url]");
    if (linkEl) {
      e.preventDefault();
      e.stopPropagation();
      const rawUrl = linkEl.getAttribute("data-url") || linkEl.getAttribute("href");
      if (rawUrl && rawUrl !== "javascript:void(0)") {
        showLinkConfirmModal(rawUrl);
      }
    }
  });

  if (el.btnRefresh) {
    el.btnRefresh.addEventListener("click", async () => {
      el.btnRefresh.classList.add("spinning");
      lastTreeKey = "";
      lastAreasKey = "";
      lastContactsKey = "";
      const info = await callGo("goRefreshArea");
      if (info) {
        if (info.tree_items) {
          renderTreeItems(info.tree_items, info.total_messages, info.total_threads);
        }
        if (info.areas) {
          renderAreas(info.areas, info.current_area, info.current_area_display_name);
        }
        if (info.contacts) {
          renderContacts(info.contacts);
        }
      }
      if (chatState && chatState.active) {
        loadChatHistory(true);
      }
      setTimeout(() => {
        if (el.btnRefresh) el.btnRefresh.classList.remove("spinning");
      }, 500);
    });
  }

  // Tor Toggle Handler
  async function handleToggleTor() {
    try {
      const resRaw = await callGo("goToggleTor");
      await syncStateWithBackend();
      if (state.torEnabled) {
        showToast(`🧅 Tor routing ENABLED (${state.torProxyAddr || "127.0.0.1:9050"})`);
      } else if (state.torRunning) {
        showToast("🧅 Tor routing DISABLED (direct connection)");
      } else {
        showToast("⚠️ Tor daemon not found on ports 9050/9150");
      }
    } catch (err) {
      console.error("Failed to toggle Tor:", err);
    }
  }

  if (el.torStatus) {
    el.torStatus.addEventListener("click", handleToggleTor);
  }
  if (el.sbTor) {
    el.sbTor.addEventListener("click", handleToggleTor);
  }

  // Operating Privacy Mode (Secret vs Normal)
  function updatePrivacyModeBadge(mode) {
    state.privacyMode = mode === "secret" ? "secret" : "normal";
    const badge = document.getElementById("settings-privacy-mode-badge");
    const btnSec = document.getElementById("btn-settings-mode-secret");
    const btnNorm = document.getElementById("btn-settings-mode-normal");
    if (badge) {
      if (state.privacyMode === "secret") {
        badge.textContent = "SECRET (TOR-ONLY)";
        badge.style.background = "rgba(16, 185, 129, 0.18)";
        badge.style.color = "#10b981";
      } else {
        badge.textContent = "NORMAL";
        badge.style.background = "rgba(234, 179, 8, 0.15)";
        badge.style.color = "#eab308";
      }
    }
    if (btnSec) {
      btnSec.style.borderColor = state.privacyMode === "secret" ? "#10b981" : "";
      btnSec.style.color = state.privacyMode === "secret" ? "#10b981" : "";
    }
    if (btnNorm) {
      btnNorm.style.borderColor = state.privacyMode !== "secret" ? "#eab308" : "";
      btnNorm.style.color = state.privacyMode !== "secret" ? "#eab308" : "";
    }
  }

  async function applyDesktopPrivacyMode(mode) {
    try {
      const res = await callGo("goSetPrivacyMode", mode);
      if (res && res.ok) {
        updatePrivacyModeBadge(res.mode);
        const onboardModal = document.getElementById("modal-privacy-mode-onboarding");
        if (onboardModal) onboardModal.classList.add("hidden");
        await syncStateWithBackend();
        showToast(res.mode === "secret"
          ? "🧅 Secret Mode active (Tor-Only)"
          : "🌐 Normal Mode active (Clearnet + Tor)");
      }
    } catch (e) {
      console.error("Failed to set privacy mode:", e);
    }
  }

  async function initPrivacyModeUI() {
    try {
      const st = await callGo("goGetPrivacyModeState");
      if (st && st.mode) {
        updatePrivacyModeBadge(st.mode);
        if (!st.configured) {
          const onboardModal = document.getElementById("modal-privacy-mode-onboarding");
          if (onboardModal) onboardModal.classList.remove("hidden");
        }
      }
    } catch (e) {
      console.error("Failed to load privacy mode state:", e);
    }
    initMediaTransportUI();
  }

  function updateMediaTransportBadge(mode) {
    state.mediaTransportMode = mode === "relay_only" ? "relay_only" : "auto";
    const btnAuto = document.getElementById("btn-settings-media-auto");
    const btnRelay = document.getElementById("btn-settings-media-relay-only");
    if (btnAuto) {
      btnAuto.style.borderColor = state.mediaTransportMode === "auto" ? "#eab308" : "";
      btnAuto.style.color = state.mediaTransportMode === "auto" ? "#eab308" : "";
    }
    if (btnRelay) {
      btnRelay.style.borderColor = state.mediaTransportMode === "relay_only" ? "#10b981" : "";
      btnRelay.style.color = state.mediaTransportMode === "relay_only" ? "#10b981" : "";
    }
  }

  async function initMediaTransportUI() {
    try {
      const res = await callGo("goGetMediaTransportMode");
      if (res && res.mode) {
        updateMediaTransportBadge(res.mode);
      }
    } catch (e) {
      console.error("Failed to load media transport mode:", e);
    }
  }

  async function checkBlossomAvailabilityUI() {
    const badge = document.getElementById("settings-blossom-status-badge");
    const advice = document.getElementById("settings-blossom-advice");
    const btn = document.getElementById("btn-settings-blossom-check");
    if (btn) btn.disabled = true;
    if (badge) {
      badge.textContent = t("blossom_status_checking");
      badge.style.color = "#eab308";
      badge.style.background = "rgba(234, 179, 8, 0.15)";
    }
    try {
      const res = await callGo("goCheckBlossomAvailability");
      const status = (res && res.status) || "blocked";
      const reach = (res && typeof res.reachable_count === "number") ? res.reachable_count : 0;
      const total = (res && typeof res.total_count === "number") ? res.total_count : 0;
      if (badge) {
        if (status === "reachable") {
          badge.textContent = t("blossom_status_reachable", reach, total);
          badge.style.color = "#10b981";
          badge.style.background = "rgba(16, 185, 129, 0.18)";
        } else if (status === "degraded") {
          badge.textContent = t("blossom_status_degraded", reach, total);
          badge.style.color = "#eab308";
          badge.style.background = "rgba(234, 179, 8, 0.15)";
        } else {
          badge.textContent = t("blossom_status_blocked", reach, total);
          badge.style.color = "#ef4444";
          badge.style.background = "rgba(239, 68, 68, 0.18)";
        }
      }
      if (advice) {
        advice.textContent = status === "reachable"
          ? t("blossom_status_advice_reachable")
          : t("blossom_status_advice_blocked");
      }
    } catch (e) {
      console.error("Failed to check Blossom availability:", e);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleBlockedBlossomResponse(res, msgId) {
    if (!res || !res.blossom_blocked) return false;
    if (res.can_request_relay && msgId) {
      const ok = window.confirm(`${t("blossom_blocked_dialog_title")}\n\n${t("blossom_blocked_dialog_desc_relay")}\n\n${t("blossom_request_via_relays_btn")}?`);
      if (ok) {
        const reqRes = await callGo("goRequestMediaViaRelays", msgId);
        if (reqRes && reqRes.ok) {
          if (typeof showToast === "function") showToast(t("blossom_request_via_relays_btn"));
        } else {
          showAppAlert(t("blossom_blocked_dialog_title"), (reqRes && reqRes.error) || t("media_download_failed"));
        }
      }
    } else {
      showAppAlert(t("blossom_blocked_dialog_title"), t("blossom_blocked_dialog_desc_large"));
    }
    return true;
  }

  const btnSettingsSecret = document.getElementById("btn-settings-mode-secret");
  const btnSettingsNormal = document.getElementById("btn-settings-mode-normal");
  const btnOnboardSecret = document.getElementById("btn-onboard-mode-secret");
  const btnOnboardNormal = document.getElementById("btn-onboard-mode-normal");
  const cardOnboardSecret = document.getElementById("onboard-card-secret");
  const cardOnboardNormal = document.getElementById("onboard-card-normal");
  const btnSettingsBlossomCheck = document.getElementById("btn-settings-blossom-check");
  const btnSettingsMediaAuto = document.getElementById("btn-settings-media-auto");
  const btnSettingsMediaRelayOnly = document.getElementById("btn-settings-media-relay-only");

  if (btnSettingsSecret) btnSettingsSecret.addEventListener("click", () => applyDesktopPrivacyMode("secret"));
  if (btnSettingsBlossomCheck) btnSettingsBlossomCheck.addEventListener("click", () => checkBlossomAvailabilityUI());
  if (btnSettingsMediaAuto) {
    btnSettingsMediaAuto.addEventListener("click", async () => {
      const res = await callGo("goSetMediaTransportMode", "auto");
      if (res && res.ok) updateMediaTransportBadge(res.mode);
    });
  }
  if (btnSettingsMediaRelayOnly) {
    btnSettingsMediaRelayOnly.addEventListener("click", async () => {
      const res = await callGo("goSetMediaTransportMode", "relay_only");
      if (res && res.ok) updateMediaTransportBadge(res.mode);
    });
  }

  async function initEchoSignatureUI() {
    try {
      const cfg = await callGo("goGetEchoSignatureSettings");
      if (cfg) {
        const chk = document.getElementById("settings-echo-sig-random");
        const inp = document.getElementById("settings-echo-sig-custom");
        if (chk) chk.checked = !!cfg.echo_sig_random_enabled;
        if (inp) inp.value = cfg.echo_sig_custom_text || "";
      }
    } catch (e) {
      console.error("Failed to load echo signature settings:", e);
    }
  }

  async function saveEchoSignatureUI() {
    try {
      const chk = document.getElementById("settings-echo-sig-random");
      const inp = document.getElementById("settings-echo-sig-custom");
      const randomEnabled = chk ? !!chk.checked : true;
      const customText = inp ? inp.value.trim() : "";
      const res = await callGo("goSetEchoSignatureSettings", randomEnabled, customText);
      if (res && res.ok) {
        if (inp) inp.value = res.echo_sig_custom_text || "";
        showToast(t("settings_echo_sig_saved"));
      }
    } catch (e) {
      console.error("Failed to save echo signature settings:", e);
    }
  }

  const btnEchoSigSave = document.getElementById("btn-settings-echo-sig-save");
  const chkEchoSigRandom = document.getElementById("settings-echo-sig-random");
  if (btnEchoSigSave) btnEchoSigSave.addEventListener("click", saveEchoSignatureUI);
  if (chkEchoSigRandom) chkEchoSigRandom.addEventListener("change", saveEchoSignatureUI);
  initEchoSignatureUI();

  let currentContentSecurityCfg = null;
  function renderContentSecurityUI(cfg) {
    if (!cfg) return;
    currentContentSecurityCfg = cfg;
    const setVal = (id, val) => { const el = document.getElementById(id); if (el) el.value = val; };
    const setChk = (id, val) => { const el = document.getElementById(id); if (el) el.checked = !!val; };
    setVal("settings-cs-preset", cfg.preset || "balanced");
    const csDetails = document.getElementById("settings-cs-advanced");
    if (csDetails && (cfg.preset || "balanced") === "custom") {
      csDetails.open = true;
    }
    setChk("cs-image-cdr", cfg.image_cdr);
    setChk("cs-keep-safe-exif", cfg.keep_safe_exif);
    setChk("cs-strip-outbound", cfg.strip_outbound_metadata);
    setChk("cs-video-remux", cfg.video_remux);
    setChk("cs-sanitize-pdf", cfg.sanitize_pdf);
    setChk("cs-sanitize-office", cfg.sanitize_office);
    setChk("cs-block-unverified-pdf", cfg.block_unverified_pdf);
    setChk("cs-stranger-video", cfg.strangers && cfg.strangers.inline_video_playback);
    setChk("cs-trusted-autodl", cfg.trusted && cfg.trusted.auto_download);
    setChk("cs-stranger-exec", cfg.strangers && cfg.strangers.allow_executables);
  }

  async function initContentSecurityUI() {
    try {
      const cfg = await callGo("goGetContentSecuritySettings");
      if (cfg) renderContentSecurityUI(cfg);
    } catch (e) {
      console.error("Failed to load content security settings:", e);
    }
  }

  async function saveContentSecurityUI() {
    try {
      const getChk = (id) => { const el = document.getElementById(id); return el ? !!el.checked : false; };
      const base = currentContentSecurityCfg || { trusted: {}, groups: {}, strangers: {} };
      const next = Object.assign({}, base, {
        preset: "custom",
        image_cdr: getChk("cs-image-cdr"),
        keep_safe_exif: getChk("cs-keep-safe-exif"),
        strip_outbound_metadata: getChk("cs-strip-outbound"),
        video_remux: getChk("cs-video-remux"),
        sanitize_pdf: getChk("cs-sanitize-pdf"),
        sanitize_office: getChk("cs-sanitize-office"),
        block_unverified_pdf: getChk("cs-block-unverified-pdf"),
        trusted: Object.assign({}, base.trusted, { auto_download: getChk("cs-trusted-autodl") }),
        strangers: Object.assign({}, base.strangers, {
          inline_video_playback: getChk("cs-stranger-video"),
          allow_executables: getChk("cs-stranger-exec")
        })
      });
      const res = await callGo("goSetContentSecuritySettings", JSON.stringify(next));
      if (res && res.ok && res.config) {
        renderContentSecurityUI(res.config);
        showToast(t("settings_cs_saved"));
      }
    } catch (e) {
      console.error("Failed to save content security settings:", e);
    }
  }

  const selCsPreset = document.getElementById("settings-cs-preset");
  if (selCsPreset) {
    selCsPreset.addEventListener("change", async () => {
      const p = selCsPreset.value;
      const csDetails = document.getElementById("settings-cs-advanced");
      if (p === "custom") {
        if (csDetails) csDetails.open = true;
        return;
      }
      if (csDetails) csDetails.open = false;
      try {
        const res = await callGo("goApplyContentSecurityPreset", p);
        if (res && res.ok && res.config) {
          renderContentSecurityUI(res.config);
          showToast(t("settings_cs_saved"));
        }
      } catch (e) {
        console.error("Failed to apply preset:", e);
      }
    });
  }
  [
    "cs-image-cdr", "cs-keep-safe-exif", "cs-strip-outbound", "cs-video-remux",
    "cs-sanitize-pdf", "cs-sanitize-office", "cs-block-unverified-pdf",
    "cs-stranger-video", "cs-trusted-autodl", "cs-stranger-exec"
  ].forEach((id) => {
    const el = document.getElementById(id);
    if (el) el.addEventListener("change", saveContentSecurityUI);
  });
  initContentSecurityUI();

  let currentProfileSecurityPolicy = null;

  async function initProfileSecurityUI() {
    try {
      const pol = await callGo("goGetProfileSecurityPolicy");
      if (pol) {
        currentProfileSecurityPolicy = pol;
        const chkCover = document.getElementById("settings-cover-traffic");
        if (chkCover) chkCover.checked = !!pol.cover_traffic_enabled;
      }
    } catch (e) {
      console.error("Failed to load profile security policy:", e);
    }
  }

  async function saveProfileSecurityUI() {
    try {
      const pol = Object.assign({}, currentProfileSecurityPolicy || {});
      const chkCover = document.getElementById("settings-cover-traffic");
      if (chkCover) pol.cover_traffic_enabled = !!chkCover.checked;
      pol.lock_mode = "none";
      pol.auto_lock_timeout_sec = -1;
      const res = await callGo("goSetProfileSecurityPolicy", JSON.stringify(pol));
      if (res && res.ok && res.policy) {
        currentProfileSecurityPolicy = res.policy;
        if (typeof showToast === "function") showToast(t("settings_cs_saved"));
      }
    } catch (e) {
      console.error("Failed to save profile security policy:", e);
    }
  }

  function openProfileSecuritySetupModal(profileName, netKey, netName, configJSON, initialPolicy) {
    const modal = document.getElementById("modal-profile-security-setup");
    const selMode = document.getElementById("sec-setup-privacy-mode");
    const selCS = document.getElementById("sec-setup-cs-preset");
    const chkCover = document.getElementById("sec-setup-cover-traffic");
    const errEl = document.getElementById("sec-setup-error");
    const btnConfirm = document.getElementById("btn-sec-setup-confirm");

    if (!modal || !btnConfirm) return;
    if (errEl) {
      errEl.innerText = "";
      errEl.classList.add("hidden");
    }
    if (initialPolicy) {
      if (selMode && initialPolicy.privacy_mode) selMode.value = initialPolicy.privacy_mode;
      if (selCS && initialPolicy.content_security && initialPolicy.content_security.preset && initialPolicy.content_security.preset !== "custom") {
        selCS.value = initialPolicy.content_security.preset;
      }
      if (chkCover && initialPolicy.cover_traffic_enabled !== undefined) {
        chkCover.checked = !!initialPolicy.cover_traffic_enabled;
      }
    }
    modal.classList.remove("hidden");

    btnConfirm.onclick = async () => {
      const privacyMode = selMode ? selMode.value : "secret";
      const csPreset = selCS ? selCS.value : "balanced";
      const coverTraffic = chkCover ? !!chkCover.checked : true;

      btnConfirm.disabled = true;
      const policy = {
        privacy_mode: privacyMode,
        privacy_mode_configured: true,
        security_configured: true,
        content_security: { preset: csPreset },
        cover_traffic_enabled: coverTraffic,
        lock_mode: "none",
        auto_lock_timeout_sec: -1
      };
      const fin = await callGo(
        "goFinalizeProfileSecuritySetup",
        profileName,
        netKey,
        JSON.stringify(policy),
        "",
        ""
      );
      btnConfirm.disabled = false;
      if (!fin || !fin.ok) {
        if (errEl) {
          errEl.innerText = (fin && fin.error) || "Failed to finalize security setup";
          errEl.classList.remove("hidden");
        }
        return;
      }

      modal.classList.add("hidden");
      state.networkKey = netKey;
      state.networkName = netName;
      if (configJSON) await applyFrontendConfig(configJSON);
      isStartupFlowActive = false;
      await callGo("goDismissStartupPicker");
      showProfileLoading(profileName);
      lastAreasKey = "";
      lastTreeKey = "";
      lastContactsKey = "";
      state.selectedMessageId = null;
      try {
        await syncStateWithBackend();
        await initPrivacyModeUI();
        await initContentSecurityUI();
        await initProfileSecurityUI();
      } finally {
        await hideProfileLoading();
      }
    };
  }

  const chkSettingsCover = document.getElementById("settings-cover-traffic");
  if (chkSettingsCover) chkSettingsCover.addEventListener("change", saveProfileSecurityUI);

  initProfileSecurityUI();
  if (btnSettingsNormal) btnSettingsNormal.addEventListener("click", () => applyDesktopPrivacyMode("normal"));
  if (btnOnboardSecret) btnOnboardSecret.addEventListener("click", () => applyDesktopPrivacyMode("secret"));
  if (btnOnboardNormal) btnOnboardNormal.addEventListener("click", () => applyDesktopPrivacyMode("normal"));
  if (cardOnboardSecret) cardOnboardSecret.addEventListener("click", () => applyDesktopPrivacyMode("secret"));
  if (cardOnboardNormal) cardOnboardNormal.addEventListener("click", () => applyDesktopPrivacyMode("normal"));

  initPrivacyModeUI();

  // Network Switcher Listeners
  if (el.btnSwitchNetwork) {
    el.btnSwitchNetwork.addEventListener("click", () => {
      openNetworkModal();
    });
  }


  function generateRandom64HexKey() {
    const arr = new Uint8Array(32);
    if (window.crypto && window.crypto.getRandomValues) {
      window.crypto.getRandomValues(arr);
    } else {
      for (let i = 0; i < 32; i++) arr[i] = Math.floor(Math.random() * 256);
    }
    return Array.from(arr, b => b.toString(16).padStart(2, '0')).join('');
  }

  if (el.btnGenNetKey && el.netKeyInput) {
    el.btnGenNetKey.addEventListener("click", () => {
      const generated = generateRandom64HexKey();
      el.netKeyInput.value = generated;
      el.netKeyInput.type = "text";
      if (el.btnToggleNetKeyVisibility) el.btnToggleNetKeyVisibility.innerText = "🔒";
      if (typeof showToast === "function") {
        showToast("Generated 64-char network key 🎲", "success");
      }
    });
  }

  if (el.btnScanNetQr) {
    el.btnScanNetQr.addEventListener("click", () => {
      openQrScanner((result) => {
        const netInfo = parseNetworkUri(result);
        if (netInfo && netInfo.key) {
          if (el.netKeyInput) {
            el.netKeyInput.value = netInfo.key;
            el.netKeyInput.type = "text";
            if (el.btnToggleNetKeyVisibility) el.btnToggleNetKeyVisibility.innerText = "🔒";
          }
          if (el.netNameInput && netInfo.name) {
            el.netNameInput.value = netInfo.name;
          }
          if (typeof showToast === "function") {
            showToast("Network key scanned from QR code! 🔐", "success");
          }
        } else if (result) {
          if (el.netKeyInput) {
            el.netKeyInput.value = result.trim();
            el.netKeyInput.type = "text";
          }
        }
      });
    });
  }

  if (el.btnToggleNetKeyVisibility && el.netKeyInput) {
    el.btnToggleNetKeyVisibility.addEventListener("click", () => {
      if (el.netKeyInput.type === "password") {
        el.netKeyInput.type = "text";
        el.btnToggleNetKeyVisibility.innerText = "🔒";
      } else {
        el.netKeyInput.type = "password";
        el.btnToggleNetKeyVisibility.innerText = "👁";
      }
    });
  }

  if (el.netKeyInput) {
    el.netKeyInput.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        if (el.btnNetApply) el.btnNetApply.click();
      }
    });
  }

  // #current-user-pill is handled via #profile-dropdown-menu delegation above

  if (el.sbUser) {
    el.sbUser.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      openAccountsModal(false);
    });
  }

  if (el.tabBtnMyAccounts) {
    el.tabBtnMyAccounts.addEventListener("click", () => {
      switchAccountTab("accounts");
    });
  }

  if (el.tabBtnCreateAccount) {
    el.tabBtnCreateAccount.addEventListener("click", () => {
      switchAccountTab("create");
    });
  }

  document.querySelectorAll('input[name="acc-net-choice"]').forEach(radio => {
    radio.addEventListener("change", (e) => {
      if (el.accSecretNetFields) {
        if (e.target.value === "secret") {
          el.accSecretNetFields.classList.remove("hidden");
          if (el.accNetNameInput) el.accNetNameInput.focus();
        } else {
          el.accSecretNetFields.classList.add("hidden");
        }
      }
    });
  });

  let nickCheckTimer = null;
  let currentCheckNick = "";
  window.validateAccountNickname = function(nick) {
    const cleanNick = (nick || "").trim();
    if (!cleanNick) {
      if (el.accNickValidationMsg) {
        el.accNickValidationMsg.className = "validation-msg hidden";
        el.accNickValidationMsg.innerText = "";
      }
      if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = true;
      return;
    }

    // 1. Immediate 0ms check against local accounts and known discovered users in memory
    const lower = cleanNick.toLowerCase();
    const localMatch = (cachedAccounts || []).find(a => (a.nickname || "").toLowerCase() === lower || (a.profile_name || "").toLowerCase() === lower);
    if (localMatch) {
      if (el.accNickValidationMsg) {
        el.accNickValidationMsg.className = "validation-msg error";
        el.accNickValidationMsg.innerText = t("accounts_nick_taken_local", cleanNick);
      }
      if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = true;
      return;
    }

    const discMatch = (state.discoveredUsers || []).find(u => (u.nickname || "").toLowerCase() === lower);
    if (discMatch) {
      if (el.accNickValidationMsg) {
        el.accNickValidationMsg.className = "validation-msg error";
        const src = discMatch.source || "Nostr BBS";
        el.accNickValidationMsg.innerText = t("accounts_nick_taken", cleanNick, src);
      }
      if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = true;
      return;
    }

    // 2. Fast background engine check
    clearTimeout(nickCheckTimer);
    currentCheckNick = cleanNick;
    if (el.accNickValidationMsg) {
      el.accNickValidationMsg.className = "validation-msg";
      el.accNickValidationMsg.style.color = "var(--text-muted)";
      el.accNickValidationMsg.innerText = t("accounts_checking_nick");
    }
    if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = true;

    nickCheckTimer = setTimeout(async () => {
      if (cleanNick !== currentCheckNick) return;
      const res = await callGo("goValidateNickname", cleanNick);
      if (cleanNick !== (el.accNickInput ? el.accNickInput.value.trim() : "")) return;
      if (el.accNickValidationMsg) {
        if (res && res.valid) {
          el.accNickValidationMsg.className = "validation-msg success";
          el.accNickValidationMsg.style.color = "";
          el.accNickValidationMsg.innerText = t("accounts_nick_free", cleanNick);
          if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = false;
        } else {
          el.accNickValidationMsg.className = "validation-msg error";
          el.accNickValidationMsg.style.color = "";
          const owner = res && res.owner ? res.owner : "";
          el.accNickValidationMsg.innerText = t("accounts_nick_taken", cleanNick, owner);
          if (el.btnCreateAccountConfirm) el.btnCreateAccountConfirm.disabled = true;
        }
      }
    }, 150);
  };

  if (el.accNickInput) {
    el.accNickInput.addEventListener("input", () => {
      window.validateAccountNickname(el.accNickInput.value);
    });
  }

  if (el.btnGenStartupNetKey && el.startupNetKeyInput) {
    el.btnGenStartupNetKey.addEventListener("click", () => {
      const generated = generateRandom64HexKey();
      el.startupNetKeyInput.value = generated;
      el.startupNetKeyInput.type = "text";
      if (el.btnToggleStartupNetKey) el.btnToggleStartupNetKey.innerText = "🙈";
      if (typeof showToast === "function") {
        showToast(t("accounts_gen_key_toast"), "success");
      }
    });
  }

  if (el.btnScanStartupNetQr) {
    el.btnScanStartupNetQr.addEventListener("click", () => {
      openQrScanner((result) => {
        const netInfo = parseNetworkUri(result);
        if (netInfo && netInfo.key) {
          if (el.startupNetKeyInput) {
            el.startupNetKeyInput.value = netInfo.key;
            el.startupNetKeyInput.type = "text";
            if (el.btnToggleStartupNetKey) el.btnToggleStartupNetKey.innerText = "🙈";
          }
          if (el.startupNetNameInput && netInfo.name) {
            el.startupNetNameInput.value = netInfo.name;
          }
          if (typeof showToast === "function") {
            showToast(t("accounts_qr_read_toast"), "success");
          }
        } else if (result) {
          if (el.startupNetKeyInput) {
            el.startupNetKeyInput.value = result.trim();
            el.startupNetKeyInput.type = "text";
          }
        }
      });
    });
  }

  if (el.btnToggleStartupNetKey && el.startupNetKeyInput) {
    el.btnToggleStartupNetKey.addEventListener("click", () => {
      const isPass = el.startupNetKeyInput.type === "password";
      el.startupNetKeyInput.type = isPass ? "text" : "password";
      el.btnToggleStartupNetKey.innerText = isPass ? "🙈" : "👁";
    });
  }

  if (el.btnStartupNetConnect) {
    el.btnStartupNetConnect.addEventListener("click", async () => {
      const name = (el.startupNetNameInput ? el.startupNetNameInput.value : "").trim();
      const key = (el.startupNetKeyInput ? el.startupNetKeyInput.value : "").trim();
      if (!key) {
        alert(t("startup_enter_key_prompt"));
        return;
      }
      const cleanName = name || key;
      const res = await callGo("goSaveNetworkGlobal", cleanName, key);
      const effectiveKey = (res && res.san_key) ? res.san_key : key;
      const effectiveName = (res && res.name) ? res.name : cleanName;
      selectedStartupNetKey = effectiveKey;
      selectedStartupNetName = effectiveName;
      state.networkKey = effectiveKey;
      state.networkName = effectiveName;
      if (res && res.networks) {
        state.availableNetworks = res.networks;
      }
      if (el.startupNetNameInput) el.startupNetNameInput.value = "";
      if (el.startupNetKeyInput) el.startupNetKeyInput.value = "";
      showStartupStep(2);
    });
  }

  if (el.btnAccBackToNets) {
    el.btnAccBackToNets.addEventListener("click", () => {
      showStartupStep(1);
    });
  }

  if (el.btnCreateAccountConfirm) {
    el.btnCreateAccountConfirm.addEventListener("click", async () => {
      const nick = (el.accNickInput ? el.accNickInput.value : "").trim();
      if (!nick) {
        alert(t("accounts_enter_nick_prompt"));
        return;
      }
      const netKey = selectedStartupNetKey || state.networkKey || defaultNetProfile.networkKey;
      const netName = selectedStartupNetName || state.networkName || "Nostr BBS";

      el.btnCreateAccountConfirm.disabled = true;
      el.btnCreateAccountConfirm.innerText = t("accounts_creating_profile");

      const res = await callGo("goCreateAccountDeferred", nick, "", netKey, netName);
      el.btnCreateAccountConfirm.disabled = false;
      el.btnCreateAccountConfirm.innerText = t("accounts_create_and_enter");

      if (!res || !res.ok) {
        if (el.accNickValidationMsg) {
          el.accNickValidationMsg.className = "validation-msg error";
          el.accNickValidationMsg.innerText = "❌ " + ((res && res.error) || t("accounts_load_error"));
        } else {
          alert("Error: " + ((res && res.error) || "unknown"));
        }
        return;
      }

      if (el.accNickInput) el.accNickInput.value = "";
      if (el.modalAccounts) el.modalAccounts.classList.add("hidden");
      openProfileSecuritySetupModal(
        res.profile_name || nick,
        res.network_key || netKey,
        netName,
        res.config_json || ""
      );
    });
  }

  if (el.btnNetResetDefault) {
    el.btnNetResetDefault.addEventListener("click", async () => {
      await callGo("goSwitchNetwork", defaultNetProfile.networkKey);
      state.networkKey = defaultNetProfile.networkKey;
      state.networkName = "Nostr BBS";
      selectedStartupNetKey = defaultNetProfile.networkKey;
      selectedStartupNetName = "Nostr BBS";
      if (el.modalNetwork) el.modalNetwork.classList.add("hidden");
      lastAreasKey = "";
      lastTreeKey = "";
      lastContactsKey = "";
      state.selectedMessageId = null;
      await syncStateWithBackend();
      if (typeof showToast === "function") {
        showToast("Switched to Nostr BBS Global 🌐", "info");
      }
    });
  }

  if (el.btnNetApply) {
    el.btnNetApply.addEventListener("click", async () => {
      const netName = (el.netNameInput ? el.netNameInput.value : "").trim();
      const netKey = (el.netKeyInput ? el.netKeyInput.value : "").trim();
      if (!netKey) {
        alert("Enter the secret network key!");
        return;
      }
      el.btnNetApply.disabled = true;
      el.btnNetApply.innerText = "Connecting...";
      const res = await callGo("goAddNetwork", netName || netKey, netKey);
      el.btnNetApply.disabled = false;
      el.btnNetApply.innerText = "🔐 Connect";
      if (res && res.error) {
        alert("Network connection error: " + res.error);
        return;
      }
      if (res && res.key) {
        state.networkKey = res.key;
        state.networkName = res.name || res.key;
        selectedStartupNetKey = res.key;
        selectedStartupNetName = res.name || res.key;
        if (res.networks) state.availableNetworks = res.networks;
      }
      if (el.netNameInput) el.netNameInput.value = "";
      if (el.netKeyInput) el.netKeyInput.value = "";
      if (el.modalNetwork) el.modalNetwork.classList.add("hidden");
      lastAreasKey = "";
      lastTreeKey = "";
      lastContactsKey = "";
      state.selectedMessageId = null;
      await syncStateWithBackend();
      if (typeof showToast === "function") {
        showToast("Network \"" + (state.networkName || state.networkKey) + "\" connected 🔐", "success");
      }
    });
  }

  const openCreateAreaModal = () => {
    const isPublicNet = !state.networkKey || state.networkKey === defaultNetProfile.networkKey || state.networkKey === "default";
    if (isPublicNet) {
      if (typeof showToast === "function") {
        showToast("⚠️ Creating new conferences in the default network is disabled.", 4000);
      } else {
        alert("Creating new conferences in the default network is disabled.");
      }
      return;
    }
    if (state.networkCreatorPK && state.myPubKey && state.networkCreatorPK.toLowerCase() !== state.myPubKey.toLowerCase()) {
      const creatorShort = state.networkCreatorPK.substring(0, 8) + "...";
      if (typeof showToast === "function") {
        showToast("🔒 Only the creator (" + creatorShort + ") can create conferences in this secret network.", 4500);
      } else {
        alert("Only the creator (" + creatorShort + ") can create conferences in this secret network.");
      }
      return;
    }
    if (state.canCreateArea === false) {
      if (typeof showToast === "function") {
        showToast("🔒 Only the creator can create conferences in this network.", 4000);
      } else {
        alert("Only the creator can create conferences in this network.");
      }
      return;
    }
    if (el.createAreaName) el.createAreaName.value = "";
    if (el.createAreaDesc) el.createAreaDesc.value = "";
    const modal = document.getElementById("modal-create-area");
    if (modal) modal.classList.remove("hidden");
    setTimeout(() => {
      const input = document.getElementById("create-area-name");
      if (input) input.focus();
    }, 50);
  };

  if (el.btnCreateArea) {
    el.btnCreateArea.addEventListener("click", openCreateAreaModal);
  }

  document.addEventListener("click", (e) => {
    const btn = e.target.closest("#btn-create-area");
    if (btn) {
      openCreateAreaModal();
    }
  });

  if (el.btnSubmitCreateArea) {
    el.btnSubmitCreateArea.addEventListener("click", async () => {
      const name = el.createAreaName ? el.createAreaName.value.trim().toUpperCase() : "";
      const desc = el.createAreaDesc ? el.createAreaDesc.value.trim() : "";
      if (!name) {
        if (typeof showToast === "function") {
          showToast("⚠️ Enter an echo conference name!", 3000);
        } else {
          alert("Enter an echo conference name!");
        }
        return;
      }
      const cleanName = formatDisplayArea(name);
      el.btnSubmitCreateArea.disabled = true;
      el.btnSubmitCreateArea.innerText = "Creating...";
      try {
        const res = await callGo("goCreateArea", cleanName, desc);
        if (res && res.error) {
          if (typeof showToast === "function") {
            showToast("❌ Failed to create conference: " + res.error, 4500);
          } else {
            alert("Failed to create conference: " + res.error);
          }
          return;
        }
        if (el.modalCreateArea) el.modalCreateArea.classList.add("hidden");
        lastAreasKey = "";
        lastTreeKey = "";
        state.currentArea = cleanName;
        if (typeof showToast === "function") {
          showToast("⚡ Conference " + cleanName + " created!", 3000);
        }
        await syncStateWithBackend();
      } finally {
        el.btnSubmitCreateArea.disabled = false;
        el.btnSubmitCreateArea.innerText = "⚡ Create in Network";
      }
    });
  }

  if (el.createAreaName) {
    el.createAreaName.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        if (el.btnSubmitCreateArea) el.btnSubmitCreateArea.click();
      }
    });
  }

  // Call actions
  if (el.btnHangup) {
    el.btnHangup.addEventListener("click", async () => {
      CyberSoundFX.stopAllCallSounds();
      await callGo("goStopRingtone");
      await callGo("goHangupCall");
      hideCallBar();
      if (typeof syncStateWithBackend === "function") {
        syncStateWithBackend();
      }
    });
  }

  if (el.btnMute) {
    el.btnMute.addEventListener("click", async () => {
      state.isMuted = !state.isMuted;
      await callGo("goToggleMute");
      if (el.muteText) el.muteText.innerText = state.isMuted ? "Unmute" : "Mute";
    });
  }

  const btnScrambler = el.btnScrambler || document.getElementById("btn-scrambler");
  if (btnScrambler) {
    btnScrambler.addEventListener("click", async () => {
      try {
        const res = await callGo("goCycleVoiceScrambler");
        if (res && res.mode) {
          state.scramblerMode = res.mode;
          if (state.activeCall) {
            state.activeCall.scrambler_mode = res.mode;
            showCallBar(state.activeCall);
          }
        }
      } catch (err) {
        console.error("Failed to cycle voice scrambler:", err);
      }
    });
  }

  const btnCycleRelay = el.btnCycleRelay || document.getElementById("btn-cycle-relay");
  if (btnCycleRelay) {
    btnCycleRelay.addEventListener("click", async () => {
      try {
        if (typeof CyberSoundFX !== "undefined" && typeof CyberSoundFX.playWaitingPulse === "function") {
          CyberSoundFX.playWaitingPulse();
        }
        const resStr = await callGo("goCycleVoiceRelay");
        const res = typeof resStr === "string" ? JSON.parse(resStr) : resStr;
        if (res && res.ok && res.relay) {
          if (typeof CyberSoundFX !== "undefined" && typeof CyberSoundFX.playSent === "function") {
            CyberSoundFX.playSent();
          }
          showNotification(`Route switched to: ${res.relay}`, "info");
        } else if (res && res.error) {
          showNotification(res.error, "warning");
        }
      } catch (err) {
        console.error("Failed to cycle voice relay:", err);
      }
    });
  }

  const btnToggleCodec = el.btnToggleCodec || document.getElementById("btn-toggle-codec");
  const callCodecBadge = el.callCodecBadge || document.getElementById("call-codec-badge");
  const handleToggleCodec = async () => {
    try {
      const resStr = await callGo("goCallToggleForcedCodec");
      const res = typeof resStr === "string" ? JSON.parse(resStr) : resStr;
      if (res && res.ok) {
        showNotification(res.forced_codec ? "Codec2 enabled (Radio 1.2k)" : "Opus HD codec enabled", "info");
      } else if (res && res.error) {
        showNotification(res.error, "warning");
      }
    } catch (err) {
      console.error("Failed to toggle forced codec:", err);
    }
  };
  if (btnToggleCodec) {
    btnToggleCodec.addEventListener("click", handleToggleCodec);
  }
  if (callCodecBadge) {
    callCodecBadge.addEventListener("click", handleToggleCodec);
  }

  const btnASCIIVideo = document.getElementById("btn-ascii-video");
  if (btnASCIIVideo && typeof ASCIIVideo !== "undefined") {
    btnASCIIVideo.addEventListener("click", () => ASCIIVideo.toggle());
  }

  if (el.btnAcceptCall) {
    el.btnAcceptCall.addEventListener("click", async () => {
      window._directIncomingCallActive = false;
      CyberSoundFX.stopAllCallSounds();
      if (el.modalIncomingCall) el.modalIncomingCall.classList.add("hidden");
      await callGo("goStopRingtone");
      await callGo("goAcceptCall");
      try {
        const status = await callGo("goGetCallStatus");
        if (status && status.is_active && typeof showCallBar === "function") {
          showCallBar(status);
        }
      } catch (_) {}
      if (typeof syncStateWithBackend === "function") {
        syncStateWithBackend();
      }
    });
  }

  if (el.btnRejectCall) {
    el.btnRejectCall.addEventListener("click", async () => {
      window._directIncomingCallActive = false;
      CyberSoundFX.stopAllCallSounds();
      if (el.modalIncomingCall) el.modalIncomingCall.classList.add("hidden");
      await callGo("goStopRingtone");
      await callGo("goHangupCall");
      hideCallBar();
      if (typeof syncStateWithBackend === "function") {
        syncStateWithBackend();
      }
    });
  }

  // Incoming Direct Message (E2E DM) Overlay Handlers
  const dismissIncomingDM = async () => {
    if (el.modalIncomingDM) el.modalIncomingDM.classList.add("hidden");
    activeIncomingDM = null;
    await callGo("goDismissIncomingDM");
  };

  if (el.btnIncomingDMLater) el.btnIncomingDMLater.addEventListener("click", dismissIncomingDM);
  if (el.btnCloseIncomingDM) el.btnCloseIncomingDM.addEventListener("click", dismissIncomingDM);

  if (el.btnIncomingDMChat) {
    el.btnIncomingDMChat.addEventListener("click", async () => {
      const dm = activeIncomingDM;
      await dismissIncomingDM();
      if (dm) {
        const target = dm.from_pk || dm.from_nick;
        openChatModal("e2e", target);
      }
    });
  }

  if (el.btnIncomingDMRead) {
    el.btnIncomingDMRead.addEventListener("click", async () => {
      const dm = activeIncomingDM;
      await dismissIncomingDM();
      if (dm) {
        if (state.currentArea !== "NETMAIL") {
          await selectArea("NETMAIL");
        }
        if (dm.id) {
          await loadMessage(dm.id);
        }
      }
    });
  }

  // Incoming File Offer Handlers
  const dismissIncomingFile = async () => {
    if (el.modalIncomingFileOffer) el.modalIncomingFileOffer.classList.add("hidden");
    const offer = activeIncomingOffer;
    activeIncomingOffer = null;
    if (offer && offer.session_id) {
      await callGo("goRejectFileOffer", offer.session_id);
    }
  };

  if (el.btnRejectIncomingFile) el.btnRejectIncomingFile.addEventListener("click", dismissIncomingFile);
  if (el.btnCloseIncomingFile) el.btnCloseIncomingFile.addEventListener("click", dismissIncomingFile);

  if (el.btnAcceptIncomingFile) {
    el.btnAcceptIncomingFile.addEventListener("click", async () => {
      const offer = activeIncomingOffer;
      if (el.modalIncomingFileOffer) el.modalIncomingFileOffer.classList.add("hidden");
      activeIncomingOffer = null;
      if (offer && offer.session_id) {
        showToast(t("file_downloading_format", offer.file_name));
        await callGo("goAcceptFileOffer", offer.session_id);
      }
    });
  }

  // Compose
  if (el.btnCompose) {
    el.btnCompose.addEventListener("click", async () => {
      const disp = formatDisplayArea(state.currentArea);
      if (el.composeTarget) {
        el.composeTarget.value = state.currentArea === "NETMAIL" ? "" : disp;
        el.composeTarget.placeholder = state.currentArea === "NETMAIL" ? t("compose_target_dm_placeholder") : t("compose_target_area_placeholder");
      }
      if (el.composeSubject) el.composeSubject.value = "";
      if (el.composeBody) el.composeBody.value = "";
      if (el.composeIsE2E) {
        el.composeIsE2E.checked = (state.currentArea === "NETMAIL");
        el.composeIsE2E.disabled = (state.currentArea === "NETMAIL");
      }
      if (el.composePrivacyOptions && el.composeIsE2E) {
        el.composePrivacyOptions.classList.toggle("hidden", !el.composeIsE2E.checked);
      }
      const pOpts = await callGo("goGetPrivacyOptions");
      if (pOpts && pOpts.ok) {
        updateChatPrivacyButtonsUI(pOpts.gift_wrap, pOpts.burn_on_read, pOpts.ephemeral_p2p);
      } else {
        const info = await callGo("goGetAppInfo");
        if (info) {
          updateChatPrivacyButtonsUI(!!info.gift_wrap, !!info.burn_on_read, !!info.ephemeral_p2p);
        }
      }
      clearAttach();
      fmState.target = "compose";
      cameraState.target = "compose";
      if (el.modalCompose) el.modalCompose.classList.remove("hidden");
    });
  }

  // Network Directory button under Compose
  if (el.btnNetworkDirectory) {
    el.btnNetworkDirectory.addEventListener("click", () => {
      openDirectoryModal();
    });
  }

  if (el.composeIsE2E) {
    el.composeIsE2E.addEventListener("change", async () => {
      if (el.composePrivacyOptions) {
        el.composePrivacyOptions.classList.toggle("hidden", !el.composeIsE2E.checked);
      }
      if (el.composeIsE2E.checked) {
        if (el.composeTarget) {
          el.composeTarget.value = "";
          el.composeTarget.placeholder = "Contact nickname or PubKey";
        }
        const pOpts = await callGo("goGetPrivacyOptions");
        if (pOpts && pOpts.ok) {
          updateChatPrivacyButtonsUI(pOpts.gift_wrap, pOpts.burn_on_read, pOpts.ephemeral_p2p);
        } else {
          const info = await callGo("goGetAppInfo");
          if (info) {
            updateChatPrivacyButtonsUI(!!info.gift_wrap, !!info.burn_on_read, !!info.ephemeral_p2p);
          }
        }
      } else {
        if (el.composeTarget && !el.composeTarget.value) {
          el.composeTarget.value = formatDisplayArea(state.currentArea);
          el.composeTarget.placeholder = "Conference name";
        }
      }
    });
  }

  // Compose Target: Contact autocomplete and picker
  function renderComposeSuggestions(filterText = "") {
    if (!el.composeContactSuggestions) return;
    const contacts = state.rawContacts || [];
    if (!contacts.length) {
      el.composeContactSuggestions.innerHTML = `<div class="compose-suggestion-item" style="opacity: 0.6; cursor: default;">No contacts found</div>`;
      el.composeContactSuggestions.classList.remove("hidden");
      return;
    }

    const ft = filterText.trim().toLowerCase();
    const matching = ft
      ? contacts.filter(c => {
          const nick = (c.nick || "").toLowerCase();
          const pk = (c.pubkey || "").toLowerCase();
          const npub = (c.npub || "").toLowerCase();
          return nick.includes(ft) || pk.includes(ft) || npub.includes(ft);
        })
      : contacts;

    if (!matching.length) {
      el.composeContactSuggestions.innerHTML = `<div class="compose-suggestion-item" style="opacity: 0.6; cursor: default;">No matches for "${escapeHtml(filterText)}"</div>`;
      el.composeContactSuggestions.classList.remove("hidden");
      return;
    }

    el.composeContactSuggestions.innerHTML = "";
    matching.slice(0, 10).forEach(c => {
      const item = document.createElement("div");
      item.className = "compose-suggestion-item";
      const pkFull = c.npub || c.pubkey || "";
      const pkShort = pkFull ? (pkFull.length > 12 ? pkFull.slice(0, 8) + "…" + pkFull.slice(-4) : pkFull) : "";
      item.innerHTML = `
        <div class="compose-suggestion-left">
          <span>👤</span>
          <strong>${escapeHtml(c.nick || "Unnamed")}</strong>
        </div>
        <span class="compose-suggestion-pk">${escapeHtml(pkShort)}</span>
      `;
      item.addEventListener("click", () => {
        if (el.composeTarget) {
          el.composeTarget.value = c.nick || c.pubkey;
        }
        if (el.composeIsE2E) {
          el.composeIsE2E.checked = true;
          if (el.composePrivacyOptions) {
            el.composePrivacyOptions.classList.remove("hidden");
          }
        }
        el.composeContactSuggestions.classList.add("hidden");
        if (el.composeSubject) el.composeSubject.focus();
      });
      el.composeContactSuggestions.appendChild(item);
    });
    el.composeContactSuggestions.classList.remove("hidden");
  }

  if (el.composeTarget && el.composeContactSuggestions) {
    el.composeTarget.addEventListener("input", (e) => {
      const val = e.target.value.trim();
      if (val && !val.includes(".")) {
        renderComposeSuggestions(val);
      } else {
        el.composeContactSuggestions.classList.add("hidden");
      }
    });

    el.composeTarget.addEventListener("focus", () => {
      const val = (el.composeTarget.value || "").trim();
      if (val && !val.includes(".")) {
        renderComposeSuggestions(val);
      }
    });
  }

  if (el.btnComposePickContact && el.composeContactSuggestions) {
    el.btnComposePickContact.addEventListener("click", (e) => {
      e.stopPropagation();
      if (el.composeContactSuggestions.classList.contains("hidden")) {
        renderComposeSuggestions("");
      } else {
        el.composeContactSuggestions.classList.add("hidden");
      }
    });
  }

  document.addEventListener("click", (e) => {
    if (el.composeContactSuggestions && !e.target.closest(".compose-target-wrap") && !e.target.closest("#compose-contact-suggestions")) {
      el.composeContactSuggestions.classList.add("hidden");
    }
  });

  if (el.btnSendMessage) {
    el.btnSendMessage.addEventListener("click", async () => {
      const target = (el.composeTarget ? el.composeTarget.value : "").trim();
      const subject = (el.composeSubject ? el.composeSubject.value : "").trim();
      const body = normalizeNewlines(el.composeBody ? el.composeBody.value : "");
      const isE2E = el.composeIsE2E ? el.composeIsE2E.checked : false;
      const attach = (el.composeAttach ? el.composeAttach.value : "").trim();

      if (!target || !body.trim()) {
        await showAppAlert("⚠️ Notice", "Specify a recipient/conference and message text!");
        return;
      }

      // Helper: show/hide the upload progress bar inside the compose modal
      const uploadBar = document.getElementById("compose-upload-progress");
      const uploadText = document.getElementById("compose-upload-status-text");
      const uploadPercent = document.getElementById("compose-upload-percent");
      const uploadFill = document.getElementById("compose-upload-bar-fill");

      const setProgressPercent = (pct) => {
        const p = Math.min(100, Math.max(0, pct));
        if (uploadPercent) uploadPercent.innerText = `${Math.round(p)}%`;
        if (uploadFill) uploadFill.style.width = `${p}%`;
      };

      const showUpload = (msg) => {
        if (uploadBar) {
          uploadBar.classList.remove("hidden");
          try { uploadBar.scrollIntoView({ behavior: "smooth", block: "nearest" }); } catch (_) {}
        }
        if (uploadText) uploadText.innerText = msg;
        setProgressPercent(0);
      };

      const hideUpload = () => {
        setProgressPercent(100);
        setTimeout(() => {
          if (uploadBar) uploadBar.classList.add("hidden");
          setProgressPercent(0);
        }, 400);
      };

      // Check if attachment is a small image (<= 500 KB) which is embedded inline without Blossom/Tor
      let isSmallImage = false;
      if (attach) {
        const attachExt = attach.slice((attach.lastIndexOf(".") - 1 >>> 0) + 2).toLowerCase();
        const isImgExt = ["jpg", "jpeg", "png", "gif", "webp", "bmp", "ico", "svg"].includes(attachExt);
        if (isImgExt) {
          if (fmState.selectedItem && fmState.selectedItem.path === attach && fmState.selectedItem.size > 0) {
            isSmallImage = fmState.selectedItem.size <= 500 * 1024;
          } else {
            const prev = await callGo("goGetFilePreview", attach);
            if (prev && prev.ok && prev.is_image && prev.size_bytes > 0) {
              isSmallImage = prev.size_bytes <= 500 * 1024;
            }
          }
        }
      }

      // If user attaches a large file / non-image and Tor is not running, warn and confirm direct HTTPS fallback
      let allowDirect = false;
      if (attach && !isSmallImage) {
        const isTorLive = Boolean(state.torRunning);
        if (!isTorLive) {
          const confirmed = await showAppConfirm(
            "🧅 Tor not detected",
            "Upload encrypted file over direct HTTPS?\n" +
            "(Your real IP will be visible to the Blossom server, while the file stays encrypted with AES-256-GCM).", 
            "Upload Directly",
            false
          );
          if (!confirmed) return;
          allowDirect = true;
        }
      }

      const pmCheck = await callGo("goGetPrivacyModeState");
      if (pmCheck && pmCheck.mode === "secret" && !pmCheck.canSend) {
        const torReqModal = document.getElementById("modal-tor-required");
        if (torReqModal) torReqModal.classList.remove("hidden");
        return;
      }

      const connLabel = allowDirect ? "direct HTTPS" : "Tor";
      await callGo("goSetTorAllowDirectFallback", allowDirect);

      // Instantly close the modal and reset form so UI is never blocked!
      if (el.modalCompose) el.modalCompose.classList.add("hidden");
      if (el.composeSubject) el.composeSubject.value = "";
      if (el.composeBody) el.composeBody.value = "";
      if (el.composeAttach) el.composeAttach.value = "";
      const attachPrev = document.getElementById("compose-attach-preview");
      if (attachPrev) attachPrev.classList.add("hidden");
      hideUpload();

      CyberSoundFX.playSent();
      if (attach) {
        showToast(t("msg_sending_transfer_bg_format", connLabel));
      } else {
        showToast(t("msg_sending"));
      }

      // Asynchronous non-blocking post keeping WebKit UI thread completely responsive
      (async () => {
        try {
          const startRes = await callGo("goPostMessageAsync", target, subject, body, isE2E, "", attach);
          if (!startRes || !startRes.ok) {
            showToast("❌ Send error: " + (startRes ? startRes.error : "Failed to start upload"));
            loadFileTransfersData();
            return;
          }

          const jobId = startRes.job_id;
          loadFileTransfersData();

          // Background poller for completion
          const interval = setInterval(async () => {
            const status = await callGo("goGetPostJobStatus", jobId);
            if (!status || !status.ok || status.done) {
              clearInterval(interval);
              loadFileTransfersData();
              if (status && status.done) {
                if (status.status_ok) {
                  const isQueued = status.error && (status.error.includes("Outbox") || status.error.includes("waiting") || status.error.includes("queued"));
                  if (isQueued) {
                    showToast("⏳ Attachment saved to Outbox (waiting for network)");
                  } else if (isE2E) {
                    showToast(t("msg_direct_sent"));
                    setTimeout(() => openChatModal("e2e", target), 300);
                  } else {
                    showToast(t("msg_sent_success"));
                  }
                  lastTreeKey = "";
                  syncStateWithBackend();
                } else {
                  showToast("❌ Send error: " + (status.error || "Unknown error"));
                }
              }
            }
          }, 300);
        } catch (err) {
          console.error("Background send error:", err);
        }
      })();
    });
  }

  // Contacts Search
  if (el.contactsSearchInput) {
    el.contactsSearchInput.addEventListener("input", (e) => {
      state.contactSearchQuery = e.target.value.trim();
      lastContactsKey = "";
      renderContacts(state.rawContacts);
    });
  }

  // Add Contact
  if (el.btnAddContact) {
    el.btnAddContact.addEventListener("click", () => {
      if (el.contactNick) el.contactNick.value = "";
      if (el.contactAddr) el.contactAddr.value = "";
      if (el.modalAddContact) el.modalAddContact.classList.remove("hidden");
    });
  }

  // Cleanup Contacts Without Chat
  const handleCleanupContacts = async () => {
    const confirmed = await showAppConfirm(
      t("cleanup_contacts_confirm_title"),
      t("cleanup_contacts_confirm_desc"),
      t("cleanup_contacts_confirm_btn"),
      true
    );
    if (!confirmed) return;

    try {
      const resRaw = await callGo("goCleanupContactsWithoutChat");
      let res = resRaw;
      if (typeof res === "string") {
        try { res = JSON.parse(res); } catch (_) {}
      }
      const count = (res && typeof res.deleted_count === "number") ? res.deleted_count : 0;
      showToast(`📇 Address book cleanup complete: removed ${count} contacts without chats`, "success");
      lastContactsKey = "";
      syncStateWithBackend();
    } catch (err) {
      showToast(`Contact cleanup error: ${err.message || err}`, "error");
    }
  };

  if (el.btnSettingsCleanupContacts) {
    el.btnSettingsCleanupContacts.addEventListener("click", (e) => {
      e.stopPropagation();
      handleCleanupContacts();
    });
  }

  // Settings Tabs Controller
  const switchSettingsTab = (tabName) => {
    const tabsBar = document.getElementById("settings-tabs-bar");
    const modal = el.modalSettings || document.getElementById("modal-settings");
    if (!modal) return;
    if (tabsBar) {
      tabsBar.querySelectorAll(".settings-tab-btn").forEach((btn) => {
        const isActive = btn.getAttribute("data-settings-tab") === tabName;
        btn.classList.toggle("active", isActive);
        btn.setAttribute("aria-selected", isActive ? "true" : "false");
      });
    }
    modal.querySelectorAll(".settings-tab-panel").forEach((panel) => {
      const isMatch = panel.getAttribute("data-settings-panel") === tabName;
      panel.classList.toggle("hidden", !isMatch);
    });
    const body = modal.querySelector(".settings-modal-body");
    if (body) body.scrollTop = 0;
  };

  const settingsTabsBar = document.getElementById("settings-tabs-bar");
  if (settingsTabsBar) {
    settingsTabsBar.addEventListener("click", (e) => {
      const btn = e.target.closest(".settings-tab-btn");
      if (!btn) return;
      const tabName = btn.getAttribute("data-settings-tab");
      if (tabName) switchSettingsTab(tabName);
    });
  }

  // Diagnostics (Nostr application clock sync status)
  const runSettingsClockDiagnostics = async () => {
    const statusEl = document.getElementById("settings-diag-clock-status");
    const btnEl = document.getElementById("btn-settings-check-clock");
    if (!statusEl) return;
    statusEl.style.color = "";
    statusEl.innerHTML = `<span class="text-muted">${escapeHtml(t("settings_diag_clock_checking") || "Checking system clock...")}</span>`;
    if (btnEl) btnEl.disabled = true;
    try {
      const res = await callGo("goCheckClockSkew");
      const stateLabelMap = {
        synced: "Synced (Nostr)",
        syncing: "Syncing...",
        offline_cached: "Offline (cached)",
        local: "Local clock"
      };
      const stateLabel = stateLabelMap[res && res.state] || "Local clock";
      const relayCount = (res && typeof res.relay_count === "number") ? res.relay_count : 0;
      const lastSync = (res && res.last_sync_ts > 0)
        ? new Date(res.last_sync_ts * 1000).toLocaleTimeString()
        : "";
      const metaParts = [stateLabel];
      if (relayCount > 0) metaParts.push(`${relayCount} relay${relayCount === 1 ? "" : "s"} (median)`);
      if (lastSync) metaParts.push(`synced ${lastSync}`);
      const metaLine = `<div class="text-muted" style="font-size: 11px; margin-top: 3px;">${escapeHtml(metaParts.join(" · "))}</div>`;

      if (!res || res.status === "unknown") {
        statusEl.innerHTML = `<span class="text-muted">⏳ ${escapeHtml(t("settings_diag_clock_unknown") || "Could not verify clock against relays yet.")}</span>${metaLine}`;
      } else if (res.status === "skew") {
        const dir = res.skew_seconds > 0
          ? (t("settings_diag_clock_behind") || "behind")
          : (t("settings_diag_clock_ahead") || "ahead");
        const detail = res.detail || "";
        const autoTag = res.auto_corrected ? " · auto-corrected" : "";
        const hint = t("settings_diag_clock_hint") || "Device clock differs from Nostr relays; VOQ automatically adjusts timestamps internally.";
        statusEl.innerHTML = `<div style="color: #f59e0b; font-weight: 600;">⚠️ ${escapeHtml(t("settings_diag_clock_skew") || "System clock skew")}: ${escapeHtml(detail)} (${escapeHtml(dir)}${escapeHtml(autoTag)})</div>${metaLine}<div class="text-muted" style="font-size: 11px; margin-top: 3px;">${escapeHtml(hint)}</div>`;
      } else {
        statusEl.innerHTML = `<span style="color: #10b981;">✓ ${escapeHtml(t("settings_diag_clock_ok") || "System clock is synchronized (UTC)")}</span>${metaLine}`;
      }
    } catch (_) {
      statusEl.innerHTML = `<span class="text-muted">⏳ ${escapeHtml(t("settings_diag_clock_unknown") || "Could not verify clock against relays yet.")}</span>`;
    } finally {
      if (btnEl) btnEl.disabled = false;
    }
  };

  const btnCheckClock = document.getElementById("btn-settings-check-clock");
  if (btnCheckClock) {
    btnCheckClock.addEventListener("click", runSettingsClockDiagnostics);
  }

  // Open Settings Modal
  const openSettingsModal = () => {
    if (el.modalSettings) {
      switchSettingsTab("mode");
      el.modalSettings.classList.remove("hidden");
      runSettingsClockDiagnostics();
    }
  };

  if (el.btnOpenSettings) {
    el.btnOpenSettings.addEventListener("click", openSettingsModal);
  }
  if (el.btnOpenSettingsTop) {
    el.btnOpenSettingsTop.addEventListener("click", openSettingsModal);
  }

  if (el.btnSettingsOpenPurgeMsgs) {
    el.btnSettingsOpenPurgeMsgs.addEventListener("click", () => {
      if (el.modalSettings) el.modalSettings.classList.add("hidden");
      if (el.modalPurgeMessages) el.modalPurgeMessages.classList.remove("hidden");
    });
  }

  if (el.btnSettingsSwitchNet) {
    el.btnSettingsSwitchNet.addEventListener("click", () => {
      if (el.modalSettings) el.modalSettings.classList.add("hidden");
      const btn = document.getElementById("btn-switch-network");
      if (btn) btn.click();
    });
  }

  if (el.btnSettingsSwitchAcc) {
    el.btnSettingsSwitchAcc.addEventListener("click", () => {
      if (el.modalSettings) el.modalSettings.classList.add("hidden");
      const btn = document.getElementById("current-user-pill");
      if (btn) btn.click();
    });
  }

  if (el.btnSettingsKilllist) {
    el.btnSettingsKilllist.addEventListener("click", () => {
      if (el.modalSettings) el.modalSettings.classList.add("hidden");
      if (el.btnOpenKillList) el.btnOpenKillList.click();
    });
  }



  const triggerQrScannerForContact = () => {
    openQrScanner((scannedAddr) => {
      if (el.contactAddr) {
        el.contactAddr.value = scannedAddr;
      }
      if (el.contactNick && !el.contactNick.value.trim()) {
        el.contactNick.focus();
      }
    });
  };

  if (el.btnOpenQrScanner) {
    el.btnOpenQrScanner.addEventListener("click", triggerQrScannerForContact);
  }

  if (el.btnSaveContact) {
    el.btnSaveContact.addEventListener("click", async () => {
      const nick = (el.contactNick ? el.contactNick.value : "").trim();
      let addr = (el.contactAddr ? el.contactAddr.value : "").trim();
      if (!nick || !addr) {
        alert("Enter contact nickname and address!");
        return;
      }
      const lower = addr.toLowerCase();
      for (const pfx of ["voq://", "voq:", "ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"]) {
        if (lower.startsWith(pfx)) {
          addr = addr.substring(pfx.length).trim();
          break;
        }
      }
      const res = await callGo("goAddContact", nick, addr);
      if (res && res.ok) {
        if (el.modalAddContact) el.modalAddContact.classList.add("hidden");
        syncStateWithBackend();
      } else {
        alert("Error: " + (res ? res.error : "Unknown"));
      }
    });
  }

  // Start Call Modal & Mode Cards
  document.querySelectorAll(".call-mode-card").forEach(card => {
    card.addEventListener("click", () => {
      const mode = card.getAttribute("data-mode") || "relay";
      if (currentCallMatrix && currentCallMatrix.modes && currentCallMatrix.modes[mode]) {
        const mInfo = currentCallMatrix.modes[mode];
        if (!mInfo.available) {
          if (typeof showToast === "function") {
            showToast("⚠️ " + mInfo.reason, "warning");
          } else {
            alert("⚠️ " + mInfo.reason);
          }
          return;
        }
      }
      document.querySelectorAll(".call-mode-card").forEach(c => c.classList.remove("selected"));
      card.classList.add("selected");
      selectedCallMode = mode;
    });
  });

  if (el.btnStartCallConfirm) {
    el.btnStartCallConfirm.addEventListener("click", async () => {
      const targetPK = (el.callTargetNick && el.callTargetNick.dataset.pk) ? el.callTargetNick.dataset.pk : "";
      const nick = el.callTargetNick ? el.callTargetNick.innerText : "";
      const dialTarget = targetPK || nick;
      const pmCallCheck = await callGo("goGetPrivacyModeState");
      if (pmCallCheck && pmCallCheck.mode === "secret" && !pmCallCheck.canSend) {
        if (el.modalCallPeer) el.modalCallPeer.classList.add("hidden");
        const torReqModal = document.getElementById("modal-tor-required");
        if (torReqModal) torReqModal.classList.remove("hidden");
        return;
      }
      if (el.modalCallPeer) el.modalCallPeer.classList.add("hidden");
      const res = await callGo("goStartCall", dialTarget, selectedCallMode);
      if (!res || !res.ok) {
        alert("Call start error: " + (res ? res.error : "Failed to start the call"));
      } else {
        try {
          const status = await callGo("goGetCallStatus");
          if (status && status.is_active && typeof showCallBar === "function") {
            showCallBar(status);
          }
        } catch (_) {}
        if (typeof syncStateWithBackend === "function") {
          syncStateWithBackend();
        }
      }
    });
  }

  if (el.btnReply) {
    el.btnReply.addEventListener("click", async () => {
      if (!state.selectedMessage) return;
      const m = state.selectedMessage;
      const isNetmail = !!m.is_e2e || state.currentArea === "NETMAIL";
      if (isNetmail) {
        if (el.composeTarget) el.composeTarget.value = m.from_pk || m.from;
        if (el.composeIsE2E) {
          el.composeIsE2E.checked = true;
          el.composeIsE2E.disabled = true; // STRICT SECURITY: Replying in NETMAIL MUST be private E2E!
        }
      } else {
        if (el.composeTarget) el.composeTarget.value = state.currentArea;
        if (el.composeIsE2E) {
          el.composeIsE2E.checked = false;
          el.composeIsE2E.disabled = false;
        }
      }
      if (el.composePrivacyOptions && el.composeIsE2E) {
        el.composePrivacyOptions.classList.toggle("hidden", !el.composeIsE2E.checked);
      }
      const pOpts = await callGo("goGetPrivacyOptions");
      if (pOpts && pOpts.ok) {
        updateChatPrivacyButtonsUI(pOpts.gift_wrap, pOpts.burn_on_read, pOpts.ephemeral_p2p);
      } else {
        const info = await callGo("goGetAppInfo");
        if (info) {
          updateChatPrivacyButtonsUI(!!info.gift_wrap, !!info.burn_on_read, !!info.ephemeral_p2p);
        }
      }
      let subj = m.subject || "";
      if (!subj.startsWith("Re:")) {
        subj = "Re: " + subj;
      }
      if (el.composeSubject) el.composeSubject.value = subj;
      
      // Format Fidonet-style quote (quotes selected text if highlighted by user!)
      let quoteSource = "";
      const sel = window.getSelection();
      if (sel && sel.toString() && sel.toString().trim()) {
        quoteSource = sel.toString().trim();
      } else {
        quoteSource = (m.body || "").split("\n").slice(0, 10).join("\n");
      }
      const quoteLines = quoteSource.split("\n").map(l => {
        const trimmed = l.trimStart();
        if (trimmed.startsWith(">>>")) return ">>>> " + l;
        if (trimmed.startsWith(">>")) return ">>> " + l;
        if (trimmed.startsWith(">")) return ">> " + l;
        return "> " + l;
      }).join("\n");
      if (el.composeBody) el.composeBody.value = `Hi ${m.from}!\n\n${quoteLines}\n\n`;
      fmState.target = "compose";
      cameraState.target = "compose";
      if (el.modalCompose) el.modalCompose.classList.remove("hidden");
      if (el.composeBody) el.composeBody.focus();
    });
  }

  if (el.btnDirectCall) {
    el.btnDirectCall.addEventListener("click", () => {
      if (!state.selectedMessage) return;
      const m = state.selectedMessage;
      const isOwn = (state.myPubKey && m.from_pk && state.myPubKey.toLowerCase() === m.from_pk.toLowerCase()) ||
                    (state.myNickname && m.from && state.myNickname.toLowerCase() === m.from.toLowerCase()) ||
                    !!m.is_own;
      const targetNick = isOwn ? (m.to || m.to_pk) : (m.from || m.from_pk);
      const targetPK = isOwn ? (m.to_pk || "") : (m.from_pk || "");
      if (!targetNick || targetNick.toLowerCase() === "all" || false) return;
      openCallDialog(targetNick, targetPK);
    });
  }

  if (el.btnSaveAttachment) {
    el.btnSaveAttachment.addEventListener("click", async () => {
      if (!state.selectedMessage || !state.selectedMessage.id) return;
      el.btnSaveAttachment.disabled = true;
      el.btnSaveAttachment.innerText = "Saving...";
      const res = await callGo("goSaveAttachment", state.selectedMessage.id);
      el.btnSaveAttachment.disabled = false;
      if (res && res.ok) {
        if (res.in_progress) {
          el.btnSaveAttachment.innerText = "⏳ Downloading...";
          if (typeof showToast === "function") {
            showToast(res.message || "File download started in background");
          }
        } else {
          el.btnSaveAttachment.innerText = "✅ Saved!";
          alert(res.message || `File saved: ${res.path}`);
          setTimeout(() => {
            el.btnSaveAttachment.innerText = "Save";
          }, 2000);
        }
      } else {
        el.btnSaveAttachment.innerText = "Save";
        if (!(await handleBlockedBlossomResponse(res, state.selectedMessage.id))) {
          alert("Error: " + (res ? res.error : "Failed to save file"));
        }
      }
    });
  }

  if (el.btnOpenKillList) {
    el.btnOpenKillList.addEventListener("click", () => {
      openKillListModal();
    });
  }

  if (el.btnOpenFileTransfers) {
    el.btnOpenFileTransfers.addEventListener("click", () => {
      openFileTransfersModal();
    });
  }
  if (el.sbTransfers) {
    el.sbTransfers.addEventListener("click", () => {
      openFileTransfersModal();
    });
  }
  if (el.tabTransfersInbox) {
    el.tabTransfersInbox.addEventListener("click", () => {
      switchTransfersTab("inbox");
    });
  }
  if (el.tabTransfersOutbox) {
    el.tabTransfersOutbox.addEventListener("click", () => {
      switchTransfersTab("outbox");
    });
  }
  if (el.btnRefreshTransfers) {
    el.btnRefreshTransfers.addEventListener("click", async () => {
      await loadFileTransfersData();
      renderFileTransfers();
    });
  }

  if (el.chkApplyModBans) {
    el.chkApplyModBans.addEventListener("change", async () => {
      await callGo("goToggleModeratorBans");
      await syncStateWithBackend();
    });
  }

  if (el.btnBlockAuthor) {
    el.btnBlockAuthor.addEventListener("click", async () => {
      let fromPK = "";
      let fromNick = "author";

      if (state.selectedMessage) {
        fromPK = state.selectedMessage.from_pk || "";
        fromNick = state.selectedMessage.from || "author";
      }

      if (!fromPK && state.treeItems) {
        const item = state.treeItems.find(x => (state.selectedRowId && x.id === state.selectedRowId) || (state.selectedMessageId && (x.id === state.selectedMessageId || x.message_id === state.selectedMessageId)));
        if (item) {
          fromPK = item.from_pk || "";
          fromNick = item.from || "author";
        }
      }

      if (!fromPK) {
        console.warn("No author pubkey found to block");
        return;
      }

      const isBlocked = state.blockedPKs && state.blockedPKs[fromPK.toLowerCase()];
      if (isBlocked) {
        // Unblock
        el.btnBlockAuthor.disabled = true;
        const res = await callGo("goUnblockAuthor", fromPK);
        el.btnBlockAuthor.disabled = false;
        if (res && res.ok) {
          await loadKillListData();
          lastTreeKey = "";
          await syncStateWithBackend();
          if (state.selectedMessage) {
            renderReader(state.selectedMessage);
          }
        }
      } else {
        // Block directly WITHOUT window.confirm (WebKit blocks window.confirm!)
        el.btnBlockAuthor.disabled = true;
        const res = await callGo("goBlockAuthor", fromPK, fromNick, "Personal ban", "", false);
        el.btnBlockAuthor.disabled = false;
        if (res && res.ok) {
          await loadKillListData();
          lastTreeKey = "";
          await syncStateWithBackend();
          if (state.treeItems && state.treeItems.length > 0) {
            selectTreeItemById(state.treeItems[0].id, true);
          }
        } else if (res && res.error) {
          console.error("BlockAuthor error:", res.error);
        }
      }
    });
  }

  if (el.btnModBan) {
    el.btnModBan.addEventListener("click", async () => {
      let fromPK = "";
      let fromNick = "author";

      if (state.selectedMessage) {
        fromPK = state.selectedMessage.from_pk || "";
        fromNick = state.selectedMessage.from || "author";
      }

      if (!fromPK && state.treeItems) {
        const item = state.treeItems.find(x => (state.selectedRowId && x.id === state.selectedRowId) || (state.selectedMessageId && (x.id === state.selectedMessageId || x.message_id === state.selectedMessageId)));
        if (item) {
          fromPK = item.from_pk || "";
          fromNick = item.from || "author";
        }
      }

      if (!fromPK) return;

      el.btnModBan.disabled = true;
      const res = await callGo("goBlockAuthor", fromPK, fromNick, "Echo moderator ban", state.currentArea, true);
      el.btnModBan.disabled = false;
      if (res && res.ok) {
        await loadKillListData();
        lastTreeKey = "";
        await syncStateWithBackend();
        if (state.treeItems && state.treeItems.length > 0) {
          selectTreeItemById(state.treeItems[0].id, true);
        }
      }
    });
  }

  if (el.btnPinMsg) {
    el.btnPinMsg.addEventListener("click", async () => {
      const msg = state.selectedMessage;
      if (!msg || !msg.id || !state.currentArea) return;
      const isPinned = !!msg.is_pinned;
      el.btnPinMsg.disabled = true;
      try {
        if (isPinned) {
          const res = await callGo("goUnpinMessage", state.currentArea);
          let resObj = (typeof res === "string") ? JSON.parse(res) : (res || {});
          if (resObj && (resObj.ok || resObj.success)) {
            showToast(t("msg_unpinned"), "success");
            msg.is_pinned = false;
            lastTreeKey = "";
            await syncStateWithBackend();
          } else {
            showToast(`❌ Error: ${(resObj && resObj.error) || "Failed to unpin"}`, "error");
          }
        } else {
          const res = await callGo("goPinMessage", state.currentArea, msg.id);
          let resObj = (typeof res === "string") ? JSON.parse(res) : (res || {});
          if (resObj && (resObj.ok || resObj.success)) {
            showToast(t("msg_pinned"), "success");
            msg.is_pinned = true;
            lastTreeKey = "";
            await syncStateWithBackend();
          } else {
            showToast(`❌ Error: ${(resObj && resObj.error) || "Failed to pin"}`, "error");
          }
        }
      } catch (err) {
        showToast(`❌ Error: ${err.message || err}`, "error");
      } finally {
        el.btnPinMsg.disabled = false;
      }
    });
  }

  if (el.btnDeleteMsg) {
    el.btnDeleteMsg.addEventListener("click", async () => {
      if (!state.selectedMessage || !state.selectedMessage.id) return;
      const msg = state.selectedMessage;
      const ok = await showAppConfirm(t("delete_msg_confirm_title"), t("delete_msg_confirm_desc", msg.from), t("delete_btn"), true);
      if (!ok) return;
      el.btnDeleteMsg.disabled = true;
      const res = await callGo("goDeleteMessage", msg.id);
      el.btnDeleteMsg.disabled = false;
      if (res && res.ok) {
        CyberSoundFX.playBurn();
        lastTreeKey = "";
        await syncStateWithBackend();
        if (state.treeItems && state.treeItems.length > 0) {
          selectTreeItemById(state.treeItems[0].id, true);
        }
      } else if (res && res.error) {
        await showAppAlert("Delete error", res.error);
      }
    });
  }

  if (el.btnDeleteBranch) {
    el.btnDeleteBranch.addEventListener("click", async () => {
      if (!state.selectedMessage || !state.selectedMessage.id) return;
      const msg = state.selectedMessage;
      const ok = await showAppConfirm(t("delete_thread_confirm_title"), t("delete_thread_confirm_desc", msg.from), t("delete_thread_btn"), true);
      if (!ok) return;
      el.btnDeleteBranch.disabled = true;
      const res = await callGo("goDeleteMessageBranch", msg.id);
      el.btnDeleteBranch.disabled = false;
      if (res && res.ok) {
        CyberSoundFX.playBurn();
        lastTreeKey = "";
        await syncStateWithBackend();
        if (state.treeItems && state.treeItems.length > 0) {
          selectTreeItemById(state.treeItems[0].id, true);
        }
      } else if (res && res.error) {
        await showAppAlert("Thread delete error", res.error);
      }
    });
  }

  if (el.chatBtnClear) {
    el.chatBtnClear.addEventListener("click", async () => {
      if (!chatState.target) return;
      const target = chatState.target;
      const targetPK = chatState.targetPK || target;
      const ok = await showAppConfirm("🗑️ Clear Chat", `Clear all chat history with <${target}>?`, "Clear", true);
      if (!ok) return;
      el.chatBtnClear.disabled = true;
      const res = await callGo("goDeleteChatHistory", targetPK);
      el.chatBtnClear.disabled = false;
      if (res && res.ok) {
        chatState.lastSig = "";
        await refreshChatStream(true);
        lastTreeKey = "";
        await syncStateWithBackend();
      } else if (res && res.error) {
        await showAppAlert("Chat clear error", res.error);
      }
    });
  }

  if (el.chatBtnResetRatchet) {
    el.chatBtnResetRatchet.addEventListener("click", async () => {
      if (!chatState.target) return;
      const target = chatState.target;
      const targetPK = chatState.targetPK || target;
      const ok = await showAppConfirm("🔄 Reset E2E Session", `Reset Double Ratchet E2E session for <${target}>? This restores delivery if decryption fails.`, "Reset", false);
      if (!ok) return;
      el.chatBtnResetRatchet.disabled = true;
      const res = await callGo("goResetRatchetSession", targetPK);
      el.chatBtnResetRatchet.disabled = false;
      if (res && res.ok) {
        await refreshChatStream(true);
      } else if (res && res.error) {
        await showAppAlert("E2E reset error", res.error);
      }
    });
  }

  if (el.killlistBtnAdd && el.killlistInputPK) {
    el.killlistBtnAdd.addEventListener("click", async () => {
      const val = el.killlistInputPK.value.trim();
      if (!val) return;
      el.killlistBtnAdd.disabled = true;
      const res = await callGo("goBlockAuthor", val, val.substring(0, 10), "Manual ban", "", false);
      el.killlistBtnAdd.disabled = false;
      if (res && res.ok) {
        el.killlistInputPK.value = "";
        await openKillListModal();
        lastTreeKey = "";
        await syncStateWithBackend();
      }
    });
    el.killlistInputPK.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        el.killlistBtnAdd.click();
      }
    });
  }

  if (el.imgThumbnailImg) {
    el.imgThumbnailImg.addEventListener("click", () => {
      el.imgThumbnailImg.classList.toggle("expanded");
    });
  }

  // Compose Attachment File Manager Listeners
  if (el.btnOpenFileManager) {
    el.btnOpenFileManager.addEventListener("click", () => {
      openFileManager(null, "compose");
    });
  }
  if (el.btnClearAttach) {
    el.btnClearAttach.addEventListener("click", () => {
      clearAttach();
    });
  }
  if (el.fmBtnClear) {
    el.fmBtnClear.addEventListener("click", () => {
      clearAttach();
    });
  }
  if (el.fmBtnSelect) {
    el.fmBtnSelect.addEventListener("click", () => {
      if (fmState.selectedItem && !fmState.selectedItem.is_dir) {
        chooseAttachFile(fmState.selectedItem);
      }
    });
  }
  if (el.fmBtnUp) {
    el.fmBtnUp.addEventListener("click", () => {
      if (fmState.parentDir) {
        loadDirectory(fmState.parentDir);
      }
    });
  }
  if (el.fmBtnGo) {
    el.fmBtnGo.addEventListener("click", () => {
      const p = el.fmPathInput.value.trim();
      if (p) loadDirectory(p);
    });
  }
  if (el.fmPathInput) {
    el.fmPathInput.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        const p = el.fmPathInput.value.trim();
        if (p) loadDirectory(p);
      }
    });
  }

  // Camera & Video Recorder Listeners
  if (el.btnOpenCameraRecorder) {
    el.btnOpenCameraRecorder.addEventListener("click", () => openCameraRecorder("compose"));
  }
  if (el.chatBtnOpenCamera) {
    el.chatBtnOpenCamera.addEventListener("click", () => openCameraRecorder("chat"));
  }
  if (el.camModeVideo) {
    el.camModeVideo.addEventListener("click", () => setCameraMode("video"));
  }
  if (el.camModePhoto) {
    el.camModePhoto.addEventListener("click", () => setCameraMode("photo"));
  }
  if (el.btnCamRecordStart) {
    el.btnCamRecordStart.addEventListener("click", startVideoRecording);
  }
  if (el.btnCamRecordStop) {
    el.btnCamRecordStop.addEventListener("click", stopVideoRecording);
  }
  if (el.btnCamTakePhoto) {
    el.btnCamTakePhoto.addEventListener("click", takePhotoSnapshot);
  }
  if (el.btnCamRetake) {
    el.btnCamRetake.addEventListener("click", retakeCameraMedia);
  }
  if (el.btnCamAccept) {
    el.btnCamAccept.addEventListener("click", acceptCameraMedia);
  }

  // Live Chat Listeners
  if (el.btnGroupChat) {
    el.btnGroupChat.addEventListener("click", () => {
      const topic = (state.selectedMessage && state.selectedMessage.subj && state.selectedMessage.subj !== "No subject")
        ? state.selectedMessage.subj
        : (state.currentArea || defaultNetProfile.defaultArea);
      openChatModal("group", topic);
    });
  }
  if (el.btnOpenGroupChat) {
    el.btnOpenGroupChat.addEventListener("click", () => {
      openChatModal("group", state.currentArea || defaultNetProfile.defaultArea);
    });
  }
  if (el.btnChatWithAuthor) {
    el.btnChatWithAuthor.addEventListener("click", () => {
      if (!state.selectedMessage) return;
      const m = state.selectedMessage;
      const isOwn = (state.myPubKey && m.from_pk && state.myPubKey.toLowerCase() === m.from_pk.toLowerCase()) ||
                    (state.myNickname && m.from && state.myNickname.toLowerCase() === m.from.toLowerCase()) ||
                    !!m.is_own;
      const target = isOwn ? (m.to_pk || m.to) : (m.from_pk || m.from);
      if (!target || target.toLowerCase() === "all" || false) return;
      openChatModal("e2e", target);
    });
  }
  if (el.chatBtnSend) {
    el.chatBtnSend.addEventListener("click", () => {
      sendChatMessage();
    });
  }
  if (el.chatInputText) {
    el.chatInputText.addEventListener("input", adjustChatInputHeight);
    el.chatInputText.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        if (el.modalFileManager && !el.modalFileManager.classList.contains("hidden")) {
          el.modalFileManager.classList.add("hidden");
          return;
        }
        closeChatModal();
        return;
      }
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        sendChatMessage();
      }
    });
  }
  if (el.chatBtnOpenAttach) {
    el.chatBtnOpenAttach.addEventListener("click", () => {
      openFileManager(null, "chat");
    });
  }
  if (el.chatBtnSecretInvite) {
    el.chatBtnSecretInvite.addEventListener("click", () => {
      openDmSecretInviteModal();
    });
  }
  if (el.chatBtnClearAttach) {
    el.chatBtnClearAttach.addEventListener("click", () => {
      chatState.attachPath = "";
      if (el.chatAttachBadge) el.chatAttachBadge.classList.add("hidden");
    });
  }
  if (el.chatBtnCancelTransfer) {
    el.chatBtnCancelTransfer.addEventListener("click", async (e) => {
      e.stopPropagation();
      await callGo("goCancelTransfer", state.activeTransferSessionId || "");
      await callGo("goClearActiveTransferProgress");
      if (el.chatActiveTransferBar) el.chatActiveTransferBar.classList.add("hidden");
      if (el.globalActiveTransferBar) el.globalActiveTransferBar.classList.add("hidden");
      showToast(t("file_transfer_aborted"), "warning");
    });
  }
  if (el.globalBtnCancelTransfer) {
    el.globalBtnCancelTransfer.addEventListener("click", async (e) => {
      e.stopPropagation();
      await callGo("goCancelTransfer", state.activeTransferSessionId || "");
      await callGo("goClearActiveTransferProgress");
      if (el.chatActiveTransferBar) el.chatActiveTransferBar.classList.add("hidden");
      if (el.globalActiveTransferBar) el.globalActiveTransferBar.classList.add("hidden");
      showToast(t("file_transfer_aborted"), "warning");
    });
  }

  // Privacy Toggles in Chat Modal
  if (el.chatToggleEphemeral) {
    el.chatToggleEphemeral.addEventListener("click", async () => {
      const res = await callGo("goToggleEphemeral");
      if (res && res.ok) {
        updateChatPrivacyButtonsUI(res.gift_wrap, res.burn_on_read, res.ephemeral_p2p);
      } else {
        const next = !state.ephemeralP2P;
        const nextBurn = next ? false : state.burnOnRead;
        await setPrivacyOptions(true, nextBurn, next);
      }
    });
  }
  if (el.chatToggleBurn) {
    el.chatToggleBurn.addEventListener("click", async () => {
      const res = await callGo("goToggleBurnOnRead");
      if (res && res.ok) {
        updateChatPrivacyButtonsUI(res.gift_wrap, res.burn_on_read, res.ephemeral_p2p);
      } else {
        const next = !state.burnOnRead;
        const nextEph = next ? false : state.ephemeralP2P;
        await setPrivacyOptions(true, next, nextEph);
      }
    });
  }

  // Privacy Toggles in Compose Modal
  if (el.btnComposeEphemeral) {
    el.btnComposeEphemeral.addEventListener("click", async () => {
      const res = await callGo("goToggleEphemeral");
      if (res && res.ok) {
        updateChatPrivacyButtonsUI(res.gift_wrap, res.burn_on_read, res.ephemeral_p2p);
      } else {
        const next = !state.ephemeralP2P;
        const nextBurn = next ? false : state.burnOnRead;
        await setPrivacyOptions(state.giftWrap, nextBurn, next);
      }
    });
  }
  if (el.btnComposeBurn) {
    el.btnComposeBurn.addEventListener("click", async () => {
      const res = await callGo("goToggleBurnOnRead");
      if (res && res.ok) {
        updateChatPrivacyButtonsUI(res.gift_wrap, res.burn_on_read, res.ephemeral_p2p);
      } else {
        const next = !state.burnOnRead;
        const nextEph = next ? false : state.ephemeralP2P;
        await setPrivacyOptions(state.giftWrap, next, nextEph);
      }
    });
  }
}

// ---------------- File Manager Logic (TUI Style) ----------------
let fmState = {
  target: "compose", // 'compose' or 'chat'
  currentDir: "",
  parentDir: "",
  selectedItem: null,
  items: []
};

async function openFileManager(startDir, target = "") {
  if (!el.modalFileManager) return;
  if (target) {
    fmState.target = target;
  } else if (chatState.active && (!el.modalCompose || el.modalCompose.classList.contains("hidden"))) {
    fmState.target = "chat";
  } else {
    fmState.target = "compose";
  }
  el.modalFileManager.classList.remove("hidden");
  await loadDirectory(typeof startDir === "string" ? startDir : (fmState.currentDir || ""));
}

async function loadDirectory(dirPath) {
  if (!el.fmItemsList) return;
  el.fmItemsList.innerHTML = `<div class="empty-state">${t("fm_loading_files")}</div>`;
  selectFileItem(null);
  
  const res = await callGo("goListDirectory", dirPath);
  if (!res || !res.ok) {
    el.fmItemsList.innerHTML = `<div class="empty-state">Error: ${escapeHtml(res ? res.error : "Failed to read folder")}</div>`;
    return;
  }

  fmState.currentDir = res.current_dir;
  fmState.parentDir = res.parent_dir;
  fmState.items = res.items || [];
  
  if (el.fmPathInput) el.fmPathInput.value = res.current_dir;
  if (el.fmBtnUp) el.fmBtnUp.disabled = !res.parent_dir;

  // Render quick paths
  if (el.fmQuickBar) {
    el.fmQuickBar.innerHTML = "";
    (res.quick_paths || []).forEach(qp => {
      const qBtn = document.createElement("button");
      qBtn.type = "button";
      qBtn.className = "fm-quick-btn";
      qBtn.innerHTML = `<span>${qp.icon}</span> <span>${escapeHtml(qp.name)}</span>`;
      qBtn.addEventListener("click", () => loadDirectory(qp.path));
      el.fmQuickBar.appendChild(qBtn);
    });
  }

  // Render items list
  el.fmItemsList.innerHTML = "";
  if (fmState.items.length === 0) {
    el.fmItemsList.innerHTML = '<div class="empty-state">Folder is empty</div>';
    return;
  }

  fmState.items.forEach(it => {
    const row = document.createElement("div");
    row.className = `fm-item-row ${it.is_dir ? "is-dir" : ""}`;
    row.innerHTML = `
      <span class="fm-col-icon">${it.icon}</span>
      <span class="fm-col-name" title="${escapeHtml(it.name)}">${escapeHtml(it.is_dir ? "[" + it.name + "]" : it.name)}</span>
      <span class="fm-col-size text-muted">${it.is_dir ? "Folder" : it.size_formatted}</span>
      <span class="fm-col-date text-muted">${it.mod_time || ""}</span>
    `;

    // Click: select item
    row.addEventListener("click", () => {
      document.querySelectorAll(".fm-item-row").forEach(r => r.classList.remove("selected"));
      row.classList.add("selected");
      selectFileItem(it);
    });

    // Double click: open folder or choose file immediately
    row.addEventListener("dblclick", () => {
      if (it.is_dir) {
        loadDirectory(it.path);
      } else {
        chooseAttachFile(it);
      }
    });

    el.fmItemsList.appendChild(row);
  });
}

async function selectFileItem(it) {
  fmState.selectedItem = it;
  if (!it || it.is_dir) {
    if (el.fmBtnSelect) el.fmBtnSelect.disabled = true;
    if (el.fmPreviewEmpty) el.fmPreviewEmpty.classList.remove("hidden");
    if (el.fmPreviewBox) el.fmPreviewBox.classList.add("hidden");
    return;
  }

  if (el.fmBtnSelect) el.fmBtnSelect.disabled = false;
  if (el.fmPreviewEmpty) el.fmPreviewEmpty.classList.add("hidden");
  if (el.fmPreviewBox) el.fmPreviewBox.classList.remove("hidden");

  if (el.fmPreviewName) el.fmPreviewName.innerText = it.name;
  if (el.fmPreviewType) el.fmPreviewType.innerText = it.type_name || "File";
  if (el.fmPreviewSize) el.fmPreviewSize.innerText = it.size_formatted;
  if (el.fmPreviewIcon) el.fmPreviewIcon.innerText = it.icon;

  if (it.is_image) {
    if (el.fmPreviewImg) el.fmPreviewImg.classList.add("hidden");
    if (el.fmPreviewIcon) el.fmPreviewIcon.classList.remove("hidden");
    const preview = await callGo("goGetFilePreview", it.path);
    if (preview && preview.ok && preview.data_uri) {
      if (el.fmPreviewImg) {
        el.fmPreviewImg.src = preview.data_uri;
        el.fmPreviewImg.classList.remove("hidden");
      }
      if (el.fmPreviewIcon) el.fmPreviewIcon.classList.add("hidden");
    }
  } else {
    if (el.fmPreviewImg) {
      el.fmPreviewImg.classList.add("hidden");
      el.fmPreviewImg.src = "";
    }
    if (el.fmPreviewIcon) el.fmPreviewIcon.classList.remove("hidden");
  }
}

async function chooseAttachFile(it) {
  if (!it || it.is_dir) return;

  if (fmState.target === "secret-group") {
    await setSecretGroupAttach(it.path, it.name, it.size_formatted, it.icon, it.is_image);
    if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
    const input = document.getElementById("sg-chat-input-text");
    if (input) input.focus();
    return;
  }

  const isChat = fmState.target === "chat" || (chatState.active && (!el.modalCompose || el.modalCompose.classList.contains("hidden")));
  if (isChat) {
    chatState.attachPath = it.path;
    if (el.chatAttachIcon) el.chatAttachIcon.innerText = it.icon || "📎";
    if (el.chatAttachName) el.chatAttachName.innerText = it.name;
    if (el.chatAttachSize) el.chatAttachSize.innerText = `(${it.size_formatted})`;
    if (it.is_image) {
      const prev = await callGo("goGetFilePreview", it.path);
      if (prev && prev.ok && prev.data_uri && el.chatAttachThumb) {
        el.chatAttachThumb.src = prev.data_uri;
        el.chatAttachThumb.classList.remove("hidden");
        if (el.chatAttachIcon) el.chatAttachIcon.classList.add("hidden");
      } else {
        if (el.chatAttachThumb) {
          el.chatAttachThumb.classList.add("hidden");
          el.chatAttachThumb.src = "";
        }
        if (el.chatAttachIcon) el.chatAttachIcon.classList.remove("hidden");
      }
    } else {
      if (el.chatAttachThumb) {
        el.chatAttachThumb.classList.add("hidden");
        el.chatAttachThumb.src = "";
      }
      if (el.chatAttachIcon) el.chatAttachIcon.classList.remove("hidden");
    }
    if (el.chatAttachBadge) el.chatAttachBadge.classList.remove("hidden");
    if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
    if (el.chatInputText) el.chatInputText.focus();
    return;
  }

  if (el.composeAttach) el.composeAttach.value = it.path;
  if (el.attachBadgeIcon) el.attachBadgeIcon.innerText = it.icon || "📎";
  if (el.attachBadgeName) el.attachBadgeName.innerText = it.name;
  if (el.attachBadgeSize) el.attachBadgeSize.innerText = `(${it.size_formatted})`;
  if (el.attachPreviewBadge) el.attachPreviewBadge.classList.remove("hidden");
  if (el.btnOpenFileManager) el.btnOpenFileManager.innerText = "📁 Replace...";
  if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
}

function clearAttach() {
  if (fmState.target === "secret-group") {
    clearSecretGroupAttach();
    if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
    const input = document.getElementById("sg-chat-input-text");
    if (input) input.focus();
    return;
  }
  const isChat = fmState.target === "chat" || (chatState.active && (!el.modalCompose || el.modalCompose.classList.contains("hidden")));
  if (isChat) {
    chatState.attachPath = "";
    if (el.chatAttachBadge) el.chatAttachBadge.classList.add("hidden");
    if (el.chatAttachThumb) {
      el.chatAttachThumb.classList.add("hidden");
      el.chatAttachThumb.src = "";
    }
    if (el.chatAttachIcon) el.chatAttachIcon.classList.remove("hidden");
    if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
    if (el.chatInputText) el.chatInputText.focus();
    return;
  }
  if (el.composeAttach) el.composeAttach.value = "";
  if (el.attachPreviewBadge) el.attachPreviewBadge.classList.add("hidden");
  if (el.attachBadgeName) el.attachBadgeName.innerText = "";
  if (el.btnOpenFileManager) el.btnOpenFileManager.innerText = "📁 Choose file...";
  if (el.modalFileManager) el.modalFileManager.classList.add("hidden");
}

// ================= Camera & Video Recording Subsystem =================
let cameraState = {
  active: false,
  target: "compose", // 'compose' or 'chat'
  mode: "video", // 'video' or 'photo'
  stream: null,
  mediaRecorder: null,
  recordedChunks: [],
  recordingInterval: null,
  recordingSeconds: 0,
  recordedBlob: null,
  recordedBase64: null,
  recordedExt: "webm"
};

async function openCameraRecorder(target = "compose") {
  cameraState.target = target;
  cameraState.active = true;
  cameraState.recordedChunks = [];
  cameraState.recordedBlob = null;
  cameraState.recordedBase64 = null;
  cameraState.recordingSeconds = 0;

  if (el.modalCameraRecorder) el.modalCameraRecorder.classList.remove("hidden");

  try {
    cameraState.stream = await navigator.mediaDevices.getUserMedia({
      video: { width: { ideal: 1280 }, height: { ideal: 720 } },
      audio: true
    });
  } catch (e) {
    try {
      cameraState.stream = await navigator.mediaDevices.getUserMedia({ video: true });
    } catch (err) {
      alert("Failed to access camera: " + (err.message || err));
      closeCameraRecorder();
      return;
    }
  }

  if (el.camStreamVideo) {
    el.camStreamVideo.srcObject = cameraState.stream;
    el.camStreamVideo.style.display = "block";
  }
  if (el.camPlaybackVideo) {
    el.camPlaybackVideo.style.display = "none";
    el.camPlaybackVideo.src = "";
  }
  if (el.camPhotoPreview) {
    el.camPhotoPreview.style.display = "none";
    el.camPhotoPreview.src = "";
  }

  setCameraMode("video");
  resetCameraControls();
}

function closeCameraRecorder() {
  cameraState.active = false;
  if (cameraState.recordingInterval) {
    clearInterval(cameraState.recordingInterval);
    cameraState.recordingInterval = null;
  }
  if (cameraState.mediaRecorder && cameraState.mediaRecorder.state !== "inactive") {
    try { cameraState.mediaRecorder.stop(); } catch (_) {}
  }
  if (cameraState.stream) {
    cameraState.stream.getTracks().forEach(t => {
      try { t.stop(); } catch (_) {}
    });
    cameraState.stream = null;
  }
  if (el.camStreamVideo) el.camStreamVideo.srcObject = null;
  if (el.camPlaybackVideo) el.camPlaybackVideo.src = "";
  if (el.camPhotoPreview) el.camPhotoPreview.src = "";
  if (el.modalCameraRecorder) el.modalCameraRecorder.classList.add("hidden");
}

function setCameraMode(mode) {
  cameraState.mode = mode;
  if (mode === "video") {
    if (el.camModeVideo) { el.camModeVideo.className = "btn btn-sm btn-primary"; }
    if (el.camModePhoto) { el.camModePhoto.className = "btn btn-sm btn-secondary"; }
    if (el.btnCamRecordStart) el.btnCamRecordStart.classList.remove("hidden");
    if (el.btnCamRecordStop) el.btnCamRecordStop.classList.add("hidden");
    if (el.btnCamTakePhoto) el.btnCamTakePhoto.classList.add("hidden");
    if (el.camStatusTip) el.camStatusTip.innerText = "Mode: Video recording with audio (mic + camera)";
  } else {
    if (el.camModeVideo) { el.camModeVideo.className = "btn btn-sm btn-secondary"; }
    if (el.camModePhoto) { el.camModePhoto.className = "btn btn-sm btn-primary"; }
    if (el.btnCamRecordStart) el.btnCamRecordStart.classList.add("hidden");
    if (el.btnCamRecordStop) el.btnCamRecordStop.classList.add("hidden");
    if (el.btnCamTakePhoto) el.btnCamTakePhoto.classList.remove("hidden");
    if (el.camStatusTip) el.camStatusTip.innerText = "Mode: Webcam snapshot";
  }
  resetCameraControls();
}

function resetCameraControls() {
  if (el.camRecordingBadge) el.camRecordingBadge.classList.add("hidden");
  if (el.camLiveControls) el.camLiveControls.classList.remove("hidden");
  if (el.camResultControls) el.camResultControls.classList.add("hidden");
  if (el.camStreamVideo) el.camStreamVideo.style.display = "block";
  if (el.camPlaybackVideo) { el.camPlaybackVideo.style.display = "none"; el.camPlaybackVideo.src = ""; }
  if (el.camPhotoPreview) { el.camPhotoPreview.style.display = "none"; el.camPhotoPreview.src = ""; }
}

function startVideoRecording() {
  if (!cameraState.stream) return;
  cameraState.recordedChunks = [];
  let mimeType = "video/webm";
  if (typeof MediaRecorder.isTypeSupported === "function") {
    if (MediaRecorder.isTypeSupported("video/webm;codecs=vp8,opus")) {
      mimeType = "video/webm;codecs=vp8,opus";
    } else if (MediaRecorder.isTypeSupported("video/mp4")) {
      mimeType = "video/mp4";
    }
  }
  cameraState.recordedExt = mimeType.includes("mp4") ? "mp4" : "webm";

  try {
    cameraState.mediaRecorder = new MediaRecorder(cameraState.stream, { mimeType });
  } catch (e) {
    cameraState.mediaRecorder = new MediaRecorder(cameraState.stream);
  }

  cameraState.mediaRecorder.ondataavailable = (e) => {
    if (e.data && e.data.size > 0) {
      cameraState.recordedChunks.push(e.data);
    }
  };

  cameraState.mediaRecorder.onstop = () => {
    cameraState.recordedBlob = new Blob(cameraState.recordedChunks, {
      type: cameraState.recordedExt === "mp4" ? "video/mp4" : "video/webm"
    });
    const url = URL.createObjectURL(cameraState.recordedBlob);
    if (el.camPlaybackVideo) {
      el.camPlaybackVideo.src = url;
      el.camPlaybackVideo.style.display = "block";
    }
    if (el.camStreamVideo) el.camStreamVideo.style.display = "none";

    const reader = new FileReader();
    reader.onloadend = () => {
      cameraState.recordedBase64 = reader.result;
    };
    reader.readAsDataURL(cameraState.recordedBlob);

    if (el.camLiveControls) el.camLiveControls.classList.add("hidden");
    if (el.camResultControls) el.camResultControls.classList.remove("hidden");
    if (el.camRecordingBadge) el.camRecordingBadge.classList.add("hidden");
    if (el.camStatusTip) el.camStatusTip.innerText = `Video recorded (${formatFileSize(cameraState.recordedBlob.size)}). Click Attach or Retake.`;
  };

  cameraState.mediaRecorder.start(200);
  cameraState.recordingSeconds = 0;
  if (el.btnCamRecordStart) el.btnCamRecordStart.classList.add("hidden");
  if (el.btnCamRecordStop) el.btnCamRecordStop.classList.remove("hidden");
  if (el.camRecordingBadge) el.camRecordingBadge.classList.remove("hidden");
  if (el.camRecordingTimer) el.camRecordingTimer.innerText = "REC 00:00";

  cameraState.recordingInterval = setInterval(() => {
    cameraState.recordingSeconds++;
    const m = Math.floor(cameraState.recordingSeconds / 60).toString().padStart(2, "0");
    const s = (cameraState.recordingSeconds % 60).toString().padStart(2, "0");
    if (el.camRecordingTimer) el.camRecordingTimer.innerText = `REC ${m}:${s}`;
  }, 1000);
}

function stopVideoRecording() {
  if (cameraState.recordingInterval) {
    clearInterval(cameraState.recordingInterval);
    cameraState.recordingInterval = null;
  }
  if (cameraState.mediaRecorder && cameraState.mediaRecorder.state !== "inactive") {
    cameraState.mediaRecorder.stop();
  }
  if (el.btnCamRecordStop) el.btnCamRecordStop.classList.add("hidden");
  if (el.btnCamRecordStart) el.btnCamRecordStart.classList.remove("hidden");
}

function takePhotoSnapshot() {
  if (!el.camStreamVideo) return;
  const vw = el.camStreamVideo.videoWidth || 640;
  const vh = el.camStreamVideo.videoHeight || 480;
  const canvas = document.createElement("canvas");
  canvas.width = vw;
  canvas.height = vh;
  const ctx = canvas.getContext("2d");
  ctx.drawImage(el.camStreamVideo, 0, 0, vw, vh);

  cameraState.recordedBase64 = canvas.toDataURL("image/jpeg", 0.92);
  cameraState.recordedExt = "jpg";

  if (el.camPhotoPreview) {
    el.camPhotoPreview.src = cameraState.recordedBase64;
    el.camPhotoPreview.style.display = "block";
  }
  if (el.camStreamVideo) el.camStreamVideo.style.display = "none";
  if (el.camLiveControls) el.camLiveControls.classList.add("hidden");
  if (el.camResultControls) el.camResultControls.classList.remove("hidden");
  if (el.camStatusTip) el.camStatusTip.innerText = "Snapshot ready. Click Attach or Retake.";
}

function retakeCameraMedia() {
  cameraState.recordedBlob = null;
  cameraState.recordedBase64 = null;
  cameraState.recordedChunks = [];
  resetCameraControls();
  setCameraMode(cameraState.mode);
}

async function acceptCameraMedia() {
  if (!cameraState.recordedBase64) return;
  const isVid = cameraState.mode === "video";
  const ext = cameraState.recordedExt || (isVid ? "webm" : "jpg");
  const fileName = `${isVid ? "video" : "photo"}_${Date.now()}.${ext}`;

  if (el.camStatusTip) el.camStatusTip.innerText = "Saving media file...";
  const res = await callGo("goSaveRecordedMedia", fileName, cameraState.recordedBase64);
  if (res && res.ok) {
    await chooseAttachFile({
      path: res.path,
      name: res.file_name,
      size_formatted: formatFileSize(res.size),
      icon: isVid ? "🎬" : "🖼️",
      is_image: !isVid
    });
    closeCameraRecorder();
  } else {
    alert("Save error: " + ((res && res.error) || "Failed to save file"));
  }
}

function formatFileSize(bytes) {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  let val = bytes;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val.toFixed(1)} ${units[i]}`;
}

async function initApp() {
  try {
    const lang = (window.i18n && window.i18n.getLang) ? window.i18n.getLang() : (safeStorageGet("nostr_bbs_lang", "") || "");
    const netCfg = await callGo("goGetDefaultNetworkConfig", lang);
    if (netCfg && netCfg.networkKey) {
      defaultNetProfile = Object.assign(defaultNetProfile, netCfg);
      if (isDefaultNetworkKey(state.networkKey)) {
        state.networkKey = defaultNetProfile.networkKey;
      }
      if (!state.currentArea || state.currentArea === defaultNetProfile.defaultArea || state.currentArea === "GENERAL") {
        state.currentArea = defaultNetProfile.defaultArea;
      }
      if (typeof selectedStartupNetKey !== "undefined" && isDefaultNetworkKey(selectedStartupNetKey)) {
        selectedStartupNetKey = defaultNetProfile.networkKey;
      }
    }
  } catch (e) {}
  await loadKillListData();
  const info = await callGo("goGetAppInfo");
  if (info && info.startup_account_picker) {
    openStartupFlow();
  }
  await syncStateWithBackend();
}

let isSyncingBackend = false;

async function syncStateWithBackend() {
  if (isSyncingBackend) return;
  isSyncingBackend = true;
  try {
    const info = await callGo("goGetAppInfo", state.treeVersion || 0);
    syncSecretGroups();
    if (!info) return;

    if (info.security_migration_notice) {
      setTimeout(() => {
        showAppAlert("🛡️ Security Upgrade Notice", info.security_migration_notice);
      }, 300);
    }
    if (info.database_reset_notice) {
      setTimeout(() => {
        showAppAlert("⚠️ Database Notice", info.database_reset_notice);
      }, 500);
    }

  // Header info
  if (el.myNickname) {
    el.myNickname.innerText = info.nickname || info.profile_name || "User";
  }
  if (el.sbUserNick) {
    el.sbUserNick.innerText = info.nickname || info.profile_name || "User";
  }
  if (info.my_pubkey) {
    state.myPubKey = info.my_pubkey;
  }
  if (info.my_npub) {
    state.myNpub = info.my_npub;
  }
  {
    const conn = Number(info.connected_relays || 0);
    const tot = Number(info.total_relays || 0);
    const relayText = conn === 0
      ? `0/${tot} relays`
      : (conn > 5 || (tot > 0 && conn > tot) ? `${conn} relays` : `${conn}/${tot} relays`);
    const dotClass = conn === 0 ? "offline" : (tot > 0 && conn < Math.ceil(tot / 2) ? "away" : "online");
    if (el.relaysStatus) {
      el.relaysStatus.innerText = relayText;
    }
    const relayDot = document.getElementById("relay-status-dot");
    if (relayDot) {
      relayDot.className = `status-dot ${dotClass}`;
      relayDot.title = relayText;
    }
    const netBtn = document.getElementById("btn-switch-network");
    if (netBtn) {
      netBtn.title = `${t("network_switch") || "Switch Network"} (${relayText})`;
    }
    const modalRelayDot = document.getElementById("network-modal-relay-dot");
    if (modalRelayDot) modalRelayDot.className = `status-dot ${dotClass}`;
    const modalRelayText = document.getElementById("network-modal-relay-text");
    if (modalRelayText) modalRelayText.innerText = relayText;
  }
  state.torEnabled = Boolean(info.tor_enabled);
  state.torRunning = Boolean(info.tor_running);
  state.torProxyAddr = info.tor_proxy_addr || "127.0.0.1:9050";

  if (el.torStatus) {
    el.torStatus.classList.remove("tor-active", "tor-ready", "tor-off");
    if (info.tor_enabled) {
      el.torStatus.innerText = "🧅 Tor ON";
      el.torStatus.title = `Tor routing ENABLED (${state.torProxyAddr})\nClick to disable`;
      el.torStatus.style.color = "var(--accent-emerald)";
      el.torStatus.classList.add("tor-active");
    } else if (info.tor_running) {
      el.torStatus.innerText = "🧅 Tor OFF (Ready)";
      el.torStatus.title = `Tor daemon detected (${state.torProxyAddr})\nClick to enable Tor routing`;
      el.torStatus.style.color = "var(--accent-blue, #60a5fa)";
      el.torStatus.classList.add("tor-ready");
    } else {
      el.torStatus.innerText = "🧅 Tor OFF";
      el.torStatus.title = "Tor daemon not found on ports 9050/9150\nClick to re-check";
      el.torStatus.style.color = "var(--text-muted)";
      el.torStatus.classList.add("tor-off");
    }
  }
  if (info.network_key) {
    state.networkKey = info.network_key;
    if (el.valNetworkKey) {
      if (!info.network_key || info.network_key === defaultNetProfile.networkKey) {
        el.valNetworkKey.innerText = "Public Network (BBS)";
      } else {
        const netDisplayName = info.network_display_name || info.network_key.split(":")[0];
        el.valNetworkKey.innerText = `🔒 ${netDisplayName}`;
      }
    }
  }
  if (info.network_creator_pk !== undefined) {
    state.networkCreatorPK = info.network_creator_pk;
  }
  if (info.can_create_area !== undefined) {
    state.canCreateArea = info.can_create_area;
  }
  if (el.btnCreateArea) {
    const isPublic = !state.networkKey || state.networkKey === defaultNetProfile.networkKey || state.networkKey === "default";
    if (isPublic) {
      el.btnCreateArea.title = "Creating new conferences in the default network is disabled";
      el.btnCreateArea.style.opacity = "0.6";
    } else if (state.canCreateArea === false) {
      el.btnCreateArea.title = "Only the secret network creator can create conferences";
      el.btnCreateArea.style.opacity = "0.6";
    } else {
      el.btnCreateArea.title = "Create new echo conference";
      el.btnCreateArea.style.opacity = "1";
    }
  }
  // Soundtest & Echo Mode sync
  const soundtestBar = document.getElementById("soundtest-bar");
  const sbSoundtest = document.getElementById("sb-soundtest");
  const sbSoundtestDiv = document.getElementById("sb-soundtest-div");
  const valEchoText = document.getElementById("val-echo-text");
  const btnToggleEcho = document.getElementById("btn-toggle-echo");
  const sbEchoVal = document.getElementById("sb-echo-val");
  const callEchoBadge = document.getElementById("call-echo-badge");

  if (info.sound_test_allowed) {
    if (soundtestBar) soundtestBar.classList.remove("hidden");
    if (sbSoundtest) sbSoundtest.classList.remove("hidden");
    if (sbSoundtestDiv) sbSoundtestDiv.classList.remove("hidden");

    if (info.echo_mode) {
      if (valEchoText) valEchoText.innerText = "ON";
      if (sbEchoVal) sbEchoVal.innerText = "ON";
      if (btnToggleEcho) {
        btnToggleEcho.style.background = "linear-gradient(135deg, #10b981, #059669)";
        btnToggleEcho.style.color = "#ffffff";
        btnToggleEcho.style.borderColor = "#10b981";
      }
      if (sbSoundtest) sbSoundtest.style.color = "#10b981";
      if (callEchoBadge) callEchoBadge.classList.remove("hidden");
    } else {
      if (valEchoText) valEchoText.innerText = "OFF";
      if (sbEchoVal) sbEchoVal.innerText = "OFF";
      if (btnToggleEcho) {
        btnToggleEcho.style.background = "rgba(0,0,0,0.4)";
        btnToggleEcho.style.color = "#94a3b8";
        btnToggleEcho.style.borderColor = "rgba(255,255,255,0.2)";
      }
      if (sbSoundtest) sbSoundtest.style.color = "#f59e0b";
      if (callEchoBadge) callEchoBadge.classList.add("hidden");
    }
  } else {
    if (soundtestBar) soundtestBar.classList.add("hidden");
    if (sbSoundtest) sbSoundtest.classList.add("hidden");
    if (sbSoundtestDiv) sbSoundtestDiv.classList.add("hidden");
    if (callEchoBadge) callEchoBadge.classList.add("hidden");
  }

  // Active Voice Call sync
  if (info.active_call && info.active_call.is_active) {
    showCallBar(info.active_call);
  } else if (!state.activeCall) {
    hideCallBar();
  } else {
    // If state.activeCall was already active, verify with goGetCallStatus before hiding
    try {
      const st = await callGo("goGetCallStatus");
      if (st && st.is_active) {
        showCallBar(st);
      } else {
        hideCallBar();
      }
    } catch (_) {}
  }

  // Check if startup account selection is in progress
  const isStartupAccountPickerActive = Boolean(info.startup_account_picker);

  // Ensure startup account picker is shown if required and not already open
  if (info.startup_account_picker && !hasOpenedStartupFlow && (!el.modalAccounts || el.modalAccounts.classList.contains("hidden"))) {
    hasOpenedStartupFlow = true;
    openStartupFlow();
  }

  // Incoming call modal
  if (info.incoming_call && !state.activeCall) {
    window._directIncomingCallActive = true;
    let modeText = "⚡ P2P Direct";
    if (info.incoming_call.mode === "relay") modeText = "🌐 Nostr Relay";
    else if (info.incoming_call.mode === "tor") modeText = "🧅 Tor Onion";
    let callerName = info.incoming_call.caller_nick || info.incoming_call.caller || "Peer";
    if (info.incoming_call.caller_pk && (!callerName || callerName === "Unknown" || callerName === "Peer" || callerName.length === 64 || callerName.startsWith("npub1"))) {
      callerName = resolveNick(info.incoming_call.caller_pk, callerName);
    }
    if (el.incomingCallerDesc) {
      el.incomingCallerDesc.innerText = `Incoming call from ${callerName} (${modeText})...`;
      if (info.incoming_call.caller_pk) {
        el.incomingCallerDesc.classList.add("clickable-nick");
        el.incomingCallerDesc.onclick = () => handleUserNickClick(info.incoming_call.caller_pk, callerName, "public");
      } else {
        el.incomingCallerDesc.classList.remove("clickable-nick");
        el.incomingCallerDesc.onclick = null;
      }
    }
    const pqcEl = document.getElementById("incoming-call-pqc");
    if (pqcEl) {
      if (info.incoming_call.is_pqc) {
        pqcEl.classList.remove("hidden");
        pqcEl.style.display = "inline-flex";
      } else {
        pqcEl.classList.add("hidden");
        pqcEl.style.display = "none";
      }
    }
    if (el.modalIncomingCall) {
      el.modalIncomingCall.classList.remove("hidden");
    }
    CyberSoundFX.startCallLoop();
  } else if (!window._directIncomingCallActive) {
    window._lastNotifiedCallNick = null;
    if (el.modalIncomingCall) {
      el.modalIncomingCall.classList.add("hidden");
    }
    CyberSoundFX.stopCallLoop();
  }

  // Incoming Direct Message (E2E DM) Overlay Popup
  if (info.incoming_dm && !isStartupAccountPickerActive && (!activeIncomingDM || activeIncomingDM.id !== info.incoming_dm.id)) {
    const incFromPK = (info.incoming_dm.from_pk || "").toLowerCase();
    const incFromNick = (info.incoming_dm.from_nick || "").toLowerCase();
    const curTarget = (chatState.target || "").toLowerCase();
    const curTargetPK = (chatState.targetPK || "").toLowerCase();

    const isChatOpenWithSender = chatState.active && chatState.chatType === "e2e" && (
      (incFromPK && (incFromPK === curTargetPK || incFromPK === curTarget)) ||
      (incFromNick && (incFromNick === curTarget || incFromNick === curTargetPK))
    );

    if (lastNotifiedDMId !== info.incoming_dm.id) {
      lastNotifiedDMId = info.incoming_dm.id;
      playNotificationChime();
      showDesktopNotification(
        `💬 Message from ${info.incoming_dm.from_nick || "Peer"}`,
        info.incoming_dm.snippet || info.incoming_dm.body || info.incoming_dm.subject || "New direct message",
        () => {
          openChatModal("e2e", info.incoming_dm.from_pk || info.incoming_dm.from_nick);
        }
      );
    }

    if (!isChatOpenWithSender) {
      activeIncomingDM = info.incoming_dm;
      if (el.incomingDMFrom) el.incomingDMFrom.innerText = info.incoming_dm.from_nick || "Peer";
      if (el.incomingDMTime) el.incomingDMTime.innerText = info.incoming_dm.date_str || "Just now";
      if (el.incomingDMSubject) el.incomingDMSubject.innerText = "Subject: " + (info.incoming_dm.subject || "Direct Message (E2E)");
      if (el.incomingDMBody) el.incomingDMBody.innerText = info.incoming_dm.body || info.incoming_dm.snippet || "";
      if (el.modalIncomingDM) el.modalIncomingDM.classList.remove("hidden");
    }
  } else if (!info.incoming_dm && activeIncomingDM) {
    activeIncomingDM = null;
    if (el.modalIncomingDM && !el.modalIncomingDM.classList.contains("hidden")) {
      el.modalIncomingDM.classList.add("hidden");
    }
  }

  // Incoming File Offer Modal (>10 MB manual confirmation)
  if (info.incoming_file_offer && !isStartupAccountPickerActive && (!activeIncomingOffer || activeIncomingOffer.session_id !== info.incoming_file_offer.session_id)) {
    activeIncomingOffer = info.incoming_file_offer;
    if (el.incomingFileFrom) {
      const offerNick = info.incoming_file_offer.sender_nick || "Peer";
      const offerPK = info.incoming_file_offer.sender_npub || info.incoming_file_offer.sender_pk || "";
      el.incomingFileFrom.innerText = offerNick;
      if (offerPK) {
        el.incomingFileFrom.classList.add("clickable-nick");
        el.incomingFileFrom.onclick = () => handleUserNickClick(offerPK, offerNick, "public");
      } else {
        el.incomingFileFrom.classList.remove("clickable-nick");
        el.incomingFileFrom.onclick = null;
      }
    }
    if (el.incomingFileName) el.incomingFileName.innerText = info.incoming_file_offer.file_name || "file";
    if (el.incomingFileSize) el.incomingFileSize.innerText = formatFileSize(info.incoming_file_offer.file_size);
    if (el.incomingFileText) {
      if (info.incoming_file_offer.text) {
        el.incomingFileText.innerText = `"${info.incoming_file_offer.text}"`;
        el.incomingFileText.style.display = "block";
      } else {
        el.incomingFileText.style.display = "none";
      }
    }
    if (el.modalIncomingFileOffer) el.modalIncomingFileOffer.classList.remove("hidden");
    CyberSoundFX.playFileOffer();
    showDesktopNotification(
      `📁 Incoming file from ${info.incoming_file_offer.sender_nick || "Peer"}`,
      `${info.incoming_file_offer.file_name} (${formatFileSize(info.incoming_file_offer.file_size)})`
    );
  } else if (!info.incoming_file_offer && activeIncomingOffer) {
    activeIncomingOffer = null;
    if (el.modalIncomingFileOffer && !el.modalIncomingFileOffer.classList.contains("hidden")) {
      el.modalIncomingFileOffer.classList.add("hidden");
    }
  }

  // Active File Transfer Progress Tracking
  if (info.active_transfer && (info.active_transfer.bytes_done > 0 || info.active_transfer.percent > 0 || info.active_transfer.is_complete || info.active_transfer.is_error)) {
    const tr = info.active_transfer;
    const speedStr = tr.speed_bytes_sec > 0 ? (formatFileSize(tr.speed_bytes_sec) + "/s") : "";
    const pctStr = `${tr.percent}%`;
    const fname = tr.file_name || "File";

    // Update Chat Bar
    if (el.chatActiveTransferBar) {
      el.chatActiveTransferBar.classList.remove("hidden");
      if (el.chatTransferFilename) el.chatTransferFilename.innerText = fname;
      if (el.chatTransferSpeed) el.chatTransferSpeed.innerText = speedStr;
      if (el.chatTransferPercent) el.chatTransferPercent.innerText = pctStr;
      if (el.chatTransferProgressFill) el.chatTransferProgressFill.style.width = pctStr;
    }

    // Update Global Floating Bar
    if (el.globalActiveTransferBar) {
      el.globalActiveTransferBar.classList.remove("hidden");
      if (el.globalTransferFilename) el.globalTransferFilename.innerText = fname;
      if (el.globalTransferSpeed) el.globalTransferSpeed.innerText = speedStr;
      if (el.globalTransferPercent) el.globalTransferPercent.innerText = pctStr;
      if (el.globalTransferProgressFill) el.globalTransferProgressFill.style.width = pctStr;
    }

    // Update Message Reader Media Card Progress Bar
    const mediaContainer = document.getElementById("media-player-container");
    const dlProgressWrap = document.getElementById("media-download-progress-wrap");
    const dlStatusLabel = document.getElementById("media-download-status-label");
    const dlPercentLabel = document.getElementById("media-download-percent");
    const dlBarFill = document.getElementById("media-download-bar-fill");
    const mediaStatus = document.getElementById("media-player-status");
    const btnDownloadTorMedia = document.getElementById("btn-download-tor-media");
    const mediaVideo = document.getElementById("media-video-player");
    const mediaAudio = document.getElementById("media-audio-player");

    if (mediaContainer && !mediaContainer.classList.contains("hidden")) {
      if (dlProgressWrap) {
        dlProgressWrap.classList.remove("hidden");
        if (dlStatusLabel) dlStatusLabel.innerText = speedStr ? `Downloading: ${speedStr}...` : "Downloading...";
        if (dlPercentLabel) dlPercentLabel.innerText = pctStr;
        if (dlBarFill) dlBarFill.style.width = pctStr;
      }
      if (btnDownloadTorMedia && !btnDownloadTorMedia.disabled && btnDownloadTorMedia.innerText.includes("Download")) {
        btnDownloadTorMedia.disabled = true;
        btnDownloadTorMedia.innerText = t("media_downloading_progress");
      }
      if (mediaStatus && !tr.is_complete && !tr.is_error) {
        mediaStatus.innerText = `Downloading file (${pctStr}${speedStr ? " · " + speedStr : ""})...`;
      }
    }

    state.activeTransferSessionId = tr.session_id || "";

    if (tr.is_complete || tr.percent >= 100) {
      const savedPath = tr.saved_path;
      if (state.selectedMessage && savedPath) {
        state.selectedMessage.attachment_path = savedPath;
      }

      if (mediaContainer && !mediaContainer.classList.contains("hidden")) {
        if (dlPercentLabel) dlPercentLabel.innerText = "100%";
        if (dlBarFill) dlBarFill.style.width = "100%";
        setTimeout(() => {
          if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
        }, 800);
        const med = state.selectedMessage && state.selectedMessage.media_attachment;
        const isVid = (med && med.is_video) || (state.selectedMessage && state.selectedMessage.attachment_name && /\.(mp4|webm|mov|mkv)$/i.test(state.selectedMessage.attachment_name)) || (fname && /\.(mp4|webm|mov|mkv)$/i.test(fname));
        const isAud = (med && med.is_audio) || (state.selectedMessage && state.selectedMessage.attachment_name && /\.(mp3|ogg|opus|wav)$/i.test(state.selectedMessage.attachment_name)) || (fname && /\.(mp3|ogg|opus|wav)$/i.test(fname));

        if (btnDownloadTorMedia) {
          btnDownloadTorMedia.disabled = false;
          btnDownloadTorMedia.innerText = isVid ? t("media_play") : t("media_open_file");
          btnDownloadTorMedia.onclick = () => {
            callGo("goOpenFile", savedPath || (state.selectedMessage && state.selectedMessage.attachment_path));
          };
        }
        if (mediaStatus && savedPath) {
          mediaStatus.innerText = isVid ? t("media_ready_video", savedPath) : t("media_ready_file", savedPath);
        }
        if (savedPath) {
          loadAndPlayMedia(savedPath, isVid, isAud, mediaVideo, mediaAudio);
        }
      }

      if (!state._transferCompletedToastShown) {
        state._transferCompletedToastShown = true;
        CyberSoundFX.playFileComplete();
        showToast(t("media_file_complete_toast", fname));
      }
      setTimeout(() => {
        if (el.chatActiveTransferBar) el.chatActiveTransferBar.classList.add("hidden");
        if (el.globalActiveTransferBar) el.globalActiveTransferBar.classList.add("hidden");
        callGo("goClearActiveTransferProgress");
      }, 800);
    } else if (tr.is_error) {
      if (mediaContainer && !mediaContainer.classList.contains("hidden")) {
        if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
        if (btnDownloadTorMedia) {
          btnDownloadTorMedia.disabled = false;
          btnDownloadTorMedia.innerText = t("media_download");
        }
        if (mediaStatus) {
          mediaStatus.innerText = t("media_download_error", tr.error_msg || "Failed");
        }
      }
      if (!state._transferErrorToastShown) {
        state._transferErrorToastShown = true;
        showToast(t("media_download_error", tr.error_msg || "Failed"));
      }
      setTimeout(() => {
        if (el.chatActiveTransferBar) el.chatActiveTransferBar.classList.add("hidden");
        if (el.globalActiveTransferBar) el.globalActiveTransferBar.classList.add("hidden");
        callGo("goClearActiveTransferProgress");
      }, 2000);
    } else {
      state._transferCompletedToastShown = false;
      state._transferErrorToastShown = false;
    }
  } else {
    state._transferCompletedToastShown = false;
    state._transferErrorToastShown = false;
    if (el.chatActiveTransferBar && !el.chatActiveTransferBar.classList.contains("hidden")) {
      el.chatActiveTransferBar.classList.add("hidden");
    }
    if (el.globalActiveTransferBar && !el.globalActiveTransferBar.classList.contains("hidden")) {
      el.globalActiveTransferBar.classList.add("hidden");
    }
  }

  // Update transfers modal & badge
  if (el.modalFileTransfers && !el.modalFileTransfers.classList.contains("hidden")) {
    loadFileTransfersData().then(() => renderFileTransfers());
  } else {
    loadFileTransfersData();
  }

  // Areas
  if (info.areas) {
    renderAreas(info.areas, info.current_area, info.current_area_display_name);
  }

  // Contacts
  if (info.contacts) {
    state.contacts = info.contacts;
    renderContacts(info.contacts);
  }

  // Tree items in panel 2 (TUI style)
  if (info.tree_version !== undefined) {
    if (!info.tree_unchanged && info.tree_items) {
      state.treeVersion = info.tree_version;
      renderTreeItems(info.tree_items, info.total_messages, info.total_threads);
    } else if (info.tree_unchanged) {
      state.treeVersion = info.tree_version;
    }
  } else if (info.tree_items) {
    renderTreeItems(info.tree_items, info.total_messages, info.total_threads);
  }

  // Software Update status sync
  if (info.update_status) {
    renderUpdateStatus(info.update_status);
    if (info.update_status.has_update && info.update_status.update_version_code !== state._lastToastedUpdateCode) {
      state._lastToastedUpdateCode = info.update_status.update_version_code;
      showUpdateNotificationToast(info.update_status);
    }
  }

  // Bottom System Status Bar sync
  if (el.sbRelays) {
    const conn = Number(info.connected_relays || 0);
    const tot = Number(info.total_relays || 0);
    if (conn === 0) {
      el.sbRelays.innerText = `🔴 0 relays`;
      el.sbRelays.style.color = "#ef4444";
      el.sbRelays.style.fontWeight = "700";
    } else if (conn > 5 || (tot > 0 && conn > tot)) {
      el.sbRelays.innerText = `🟢 ${conn} relays`;
      el.sbRelays.style.color = "";
      el.sbRelays.style.fontWeight = "";
    } else {
      el.sbRelays.innerText = `🟢 ${conn}/${tot} relays`;
      el.sbRelays.style.color = "";
      el.sbRelays.style.fontWeight = "";
    }
  }
  if (el.sbTor) {
    if (info.tor_enabled) {
      el.sbTor.innerText = "🧅 Tor ON";
      el.sbTor.style.color = "var(--accent-emerald)";
      el.sbTor.title = `Tor routing ENABLED (${state.torProxyAddr})\nClick to disable`;
    } else if (info.tor_running) {
      el.sbTor.innerText = "🧅 Tor OFF (Ready)";
      el.sbTor.style.color = "var(--accent-blue, #60a5fa)";
      el.sbTor.title = `Tor daemon detected (${state.torProxyAddr})\nClick to enable Tor routing`;
    } else {
      el.sbTor.innerText = "🧅 Tor OFF";
      el.sbTor.style.color = "";
      el.sbTor.title = "Tor daemon not found on ports 9050/9150\nClick to re-check";
    }
  }
  if (el.sbNetwork) {
    if (!info.network_key || info.network_key === defaultNetProfile.networkKey) {
      el.sbNetwork.innerText = "🌐 BBS";
    } else {
      const netDisplayName = info.network_display_name || info.network_key.split(":")[0];
      el.sbNetwork.innerText = `🔒 ${netDisplayName}`;
    }
  }
  if (el.sbArea) {
    const dispArea = info.current_area_display_name || formatDisplayArea(info.current_area);
    el.sbArea.innerText = `📟 ${dispArea}`;
  }
  if (el.sbThreads) {
    const threadCount = state.treeItems ? state.treeItems.length : (info.tree_items ? info.tree_items.length : 0);
    el.sbThreads.innerText = t("sb_threads_count", threadCount);
  }

  if (info.blocked_count !== undefined) {
    if (el.killListCount) {
      el.killListCount.innerText = info.blocked_count;
    }
    if (!state.blockedUsers || state.blockedUsers.length !== info.blocked_count) {
      loadKillListData();
    }
  }
  if (info.is_area_moderator !== undefined) {
    state.isAreaModerator = info.is_area_moderator;
  }
  if (info.apply_moderator_bans !== undefined) {
    state.applyModeratorBans = info.apply_moderator_bans;
    if (el.chkApplyModBans && document.activeElement !== el.chkApplyModBans) {
      el.chkApplyModBans.checked = info.apply_moderator_bans;
    }
  }

  if (info.gift_wrap !== undefined) {
    state.giftWrap = Boolean(info.gift_wrap);
    state.burnOnRead = Boolean(info.burn_on_read);
    state.ephemeralP2P = Boolean(info.ephemeral_p2p);
    if (el.composeOptGiftwrap) el.composeOptGiftwrap.checked = state.giftWrap;
    if (el.composeOptBurn) el.composeOptBurn.checked = state.burnOnRead;
    if (el.composeOptEphemeral) el.composeOptEphemeral.checked = state.ephemeralP2P;
    updateChatPrivacyButtonsUI(state.giftWrap, state.burnOnRead, state.ephemeralP2P);
  }

  // Live Chat sync if open
  if (chatState.active) {
    loadChatHistory(false);
  }
  } finally {
    isSyncingBackend = false;
  }
}

function showCallBar(call) {
  if (!call || !call.is_active) {
    hideCallBar();
    return;
  }
  state.activeCall = call;
  if (typeof ASCIIVideo !== "undefined") {
    ASCIIVideo.onCallBarShown();
  }

  const callBar = el.voiceCallBar || document.getElementById("voice-call-bar");
  const voiceModal = document.getElementById("modal-voice-call");
  const miniBar = document.getElementById("minimized-call-bar");
  if (!state.callUiMode || state.callUiMode === "hidden") {
    state.callUiMode = "modal";
  }
  if (callBar) {
    callBar.classList.remove("hidden");
    callBar.style.display = "flex";
  }
  if (state.callUiMode === "minimized") {
    if (voiceModal) voiceModal.classList.add("hidden");
    if (miniBar) miniBar.classList.remove("hidden");
  } else {
    if (voiceModal) voiceModal.classList.remove("hidden");
    if (miniBar) miniBar.classList.add("hidden");
  }

  const isDialing = !!call.is_caller && !call.call_answered;

  if (isDialing) {
    CyberSoundFX.startDialingLoop();
  } else {
    CyberSoundFX.stopDialingLoop();
  }

  // 1. Participant Nicknames
  const meNickEl = el.speakerMeNick || document.getElementById("speaker-me-nick");
  const peerNickEl = el.speakerPeerNick || document.getElementById("speaker-peer-nick");
  if (meNickEl) meNickEl.innerText = call.my_nick || state.myNickname || "You";
  let dispPeerNick = call.peer_nick || "Peer";
  if (call.peer_pk && (!dispPeerNick || dispPeerNick === "Peer" || dispPeerNick === "Unknown" || dispPeerNick.length === 64 || dispPeerNick.startsWith("npub1"))) {
    dispPeerNick = resolveNick(call.peer_pk, dispPeerNick);
  }
  if (peerNickEl) peerNickEl.innerText = dispPeerNick;
  const miniPeerEl = document.getElementById("minimized-call-peer");
  if (miniPeerEl) miniPeerEl.innerText = `${t("call_live_short") || "Call"}: ${dispPeerNick}`;

  // 2. Mode Badge
  let modeBadge = "⚡ P2P Direct";
  if (call.mode === "relay") {
    if (call.relay && typeof call.relay === "string") {
      modeBadge = `🌐 ${call.relay.replace(/^wss:\/\//, "").replace(/\/$/, "")}`;
    } else {
      modeBadge = "🌐 Relay (Broadcast)";
    }
  } else if (call.mode === "tor") {
    modeBadge = "🧅 Tor Onion";
  }
  const modeBadgeEl = el.callModeBadge || document.getElementById("call-mode-badge");
  if (modeBadgeEl) modeBadgeEl.innerText = modeBadge;

  // Codec badge and toggle button in active call bar
  const codecBadgeEl = el.callCodecBadge || document.getElementById("call-codec-badge");
  const btnToggleCodecEl = el.btnToggleCodec || document.getElementById("btn-toggle-codec");
  if (codecBadgeEl) {
    const tx = (call.tx_codec || "opus").toUpperCase();
    const rx = (call.rx_codec || "opus").toUpperCase();
    const isCodec2 = (tx === "CODEC2" || rx === "CODEC2");
    const isADPCM = (tx === "ADPCM" || rx === "ADPCM");
    if (call.forced_codec) {
      codecBadgeEl.innerText = "📻 Codec2 1.2k (Forced)";
      codecBadgeEl.style.background = "rgba(234, 88, 12, 0.3)";
      codecBadgeEl.style.color = "#fb923c";
      codecBadgeEl.style.borderColor = "rgba(234, 88, 12, 0.6)";
    } else if (isCodec2) {
      codecBadgeEl.innerText = `📻 Codec2 1.2k (${tx}/${rx})`;
      codecBadgeEl.style.background = "rgba(16, 185, 129, 0.25)";
      codecBadgeEl.style.color = "#34d399";
      codecBadgeEl.style.borderColor = "rgba(16, 185, 129, 0.5)";
    } else if (isADPCM) {
      codecBadgeEl.innerText = "🎙️ ADPCM 64k";
      codecBadgeEl.style.background = "rgba(59, 130, 246, 0.2)";
      codecBadgeEl.style.color = "#93c5fd";
      codecBadgeEl.style.borderColor = "rgba(59, 130, 246, 0.4)";
    } else {
      codecBadgeEl.innerText = "🎙️ Opus 32k (FEC)";
      codecBadgeEl.style.background = "rgba(16, 185, 129, 0.25)";
      codecBadgeEl.style.color = "#34d399";
      codecBadgeEl.style.borderColor = "rgba(16, 185, 129, 0.5)";
    }
    codecBadgeEl.classList.remove("hidden");
    codecBadgeEl.style.display = "inline-flex";
  }
  if (btnToggleCodecEl) {
    if (call.forced_codec) {
      btnToggleCodecEl.style.background = "rgba(234, 88, 12, 0.7)";
      btnToggleCodecEl.style.color = "#fff";
      btnToggleCodecEl.innerText = "📻 1.2k ON";
    } else {
      btnToggleCodecEl.style.background = "rgba(30, 41, 59, 0.8)";
      btnToggleCodecEl.style.color = "#e2e8f0";
      btnToggleCodecEl.innerText = "📻 Codec2";
    }
    btnToggleCodecEl.classList.remove("hidden");
    btnToggleCodecEl.style.display = "inline-block";
  }

  // Post-quantum indicator badge in active call bar (Always active in VOQ hybrid calls)
  const pqcBadgeEl = el.callPqcBadge || document.getElementById("call-pqc-badge");
  if (pqcBadgeEl) {
    pqcBadgeEl.classList.remove("hidden");
    pqcBadgeEl.style.display = "inline-flex";
  }

  // Route schema: ALWAYS visible during call
  const routeSchemaEl = el.callRouteSchema || document.getElementById("call-route-schema");
  if (routeSchemaEl) {
    routeSchemaEl.innerText = call.route_schema || (isDialing ? "Connecting..." : "⚡ P2P · Secure channel");
    routeSchemaEl.classList.remove("hidden");
    routeSchemaEl.style.display = "inline-block";
  }

  const btnCycleRelayEl = el.btnCycleRelay || document.getElementById("btn-cycle-relay");
  if (btnCycleRelayEl) {
    if (call.mode === "relay" && !isDialing) {
      btnCycleRelayEl.classList.remove("hidden");
    } else {
      btnCycleRelayEl.classList.add("hidden");
    }
  }

  const liveTextEl = callBar ? callBar.querySelector(".call-live-text") : null;
  if (liveTextEl) {
    liveTextEl.innerText = isDialing ? "CALLING PEER..." : "VOICE CALL";
  }

  // 3. Local Speaker (Me) State
  const isMeSpeaking = !isDialing && !!call.is_me_speaking;
  const myLevel = isDialing ? 0 : (Number(call.my_level) || 0);
  const isMuted = !!call.is_muted;

  const speakerMeEl = el.speakerMe || document.getElementById("speaker-me");
  const speakerMeStatusEl = el.speakerMeStatus || document.getElementById("speaker-me-status");
  const speakerMeMicEl = el.speakerMeMic || document.getElementById("speaker-me-mic");

  if (speakerMeEl) {
    if (isMuted) {
      speakerMeEl.classList.remove("speaking");
      speakerMeEl.classList.add("muted");
      if (speakerMeStatusEl) speakerMeStatusEl.innerText = "🔇 Muted";
      if (speakerMeMicEl) speakerMeMicEl.innerText = "🔇";
    } else if (isDialing) {
      speakerMeEl.classList.remove("speaking", "muted");
      if (speakerMeStatusEl) speakerMeStatusEl.innerText = "Calling...";
      if (speakerMeMicEl) speakerMeMicEl.innerText = "📞";
    } else if (isMeSpeaking) {
      speakerMeEl.classList.add("speaking");
      speakerMeEl.classList.remove("muted");
      if (speakerMeStatusEl) speakerMeStatusEl.innerText = "🟢 Speaking...";
      if (speakerMeMicEl) speakerMeMicEl.innerText = "🎙️";
    } else {
      speakerMeEl.classList.remove("speaking", "muted");
      if (speakerMeStatusEl) speakerMeStatusEl.innerText = "Listening";
      if (speakerMeMicEl) speakerMeMicEl.innerText = "🎙️";
    }
  }

  // Animate My Voice Bars
  const myBars = document.querySelectorAll("#speaker-me-bars .vbar");
  myBars.forEach((bar, idx) => {
    if (isMeSpeaking && !isMuted) {
      const h = Math.min(18, Math.max(4, myLevel * 3 + (idx % 2) * 4));
      bar.style.height = `${h}px`;
    } else {
      bar.style.height = "3px";
    }
  });

  // 4. Remote Speaker (Peer) State
  const isPeerSpeaking = !isDialing && !!call.is_peer_speaking;
  const peerLevel = isDialing ? 0 : (Number(call.peer_level) || 0);

  const speakerPeerEl = el.speakerPeer || document.getElementById("speaker-peer");
  const speakerPeerStatusEl = el.speakerPeerStatus || document.getElementById("speaker-peer-status");
  const speakerPeerSoundEl = el.speakerPeerSound || document.getElementById("speaker-peer-sound");

  if (speakerPeerEl) {
    if (isDialing) {
      speakerPeerEl.classList.remove("speaking");
      if (speakerPeerStatusEl) speakerPeerStatusEl.innerText = "Waiting for answer...";
      if (speakerPeerSoundEl) speakerPeerSoundEl.innerText = "⏳";
    } else if (isPeerSpeaking) {
      speakerPeerEl.classList.add("speaking");
      if (speakerPeerStatusEl) speakerPeerStatusEl.innerText = "🔊 Speaking...";
      if (speakerPeerSoundEl) speakerPeerSoundEl.innerText = "🔊";
    } else {
      speakerPeerEl.classList.remove("speaking");
      if (speakerPeerStatusEl) speakerPeerStatusEl.innerText = "Listening";
      if (speakerPeerSoundEl) speakerPeerSoundEl.innerText = "🎧";
    }
  }

  // Animate Peer Voice Bars
  const peerBars = document.querySelectorAll("#speaker-peer-bars .vbar");
  peerBars.forEach((bar, idx) => {
    if (isPeerSpeaking) {
      const h = Math.min(18, Math.max(4, peerLevel * 3 + ((idx + 1) % 2) * 4));
      bar.style.height = `${h}px`;
    } else {
      bar.style.height = "3px";
    }
  });

  // 5. Audio Bridge Link between participants
  const bridgeEl = el.callAudioBridge || document.getElementById("call-audio-bridge");
  if (bridgeEl) {
    if (isDialing) {
      bridgeEl.className = "call-audio-bridge dialing-pulse";
    } else if (isMeSpeaking && isPeerSpeaking) {
      bridgeEl.className = "call-audio-bridge both-speaking active-traffic";
    } else if (isMeSpeaking || isPeerSpeaking) {
      bridgeEl.className = "call-audio-bridge active-traffic";
    } else {
      bridgeEl.className = "call-audio-bridge";
    }
  }

  // Animate bridge wave bars
  const bBars = document.querySelectorAll(".bwave-bar");
  bBars.forEach((b, idx) => {
    if (isDialing) {
      b.style.height = `${(idx % 2 === 0) ? 7 : 3}px`;
    } else if (isMeSpeaking || isPeerSpeaking) {
      const h = Math.min(14, Math.max(4, Math.max(myLevel, peerLevel) * 2 + (idx % 3) * 3));
      b.style.height = `${h}px`;
    } else {
      b.style.height = "3px";
    }
  });

  // 6. Mute button state
  const btnMuteEl = el.btnMute || document.getElementById("btn-mute");
  const muteTextEl = el.muteText || document.getElementById("mute-text");
  const muteIconEl = el.muteIcon || document.getElementById("mute-icon");
  if (btnMuteEl) {
    if (isMuted) {
      btnMuteEl.classList.add("active-muted");
      if (muteTextEl) muteTextEl.innerText = "Unmute";
      if (muteIconEl) muteIconEl.innerText = "🔇";
    } else {
      btnMuteEl.classList.remove("active-muted");
      if (muteTextEl) muteTextEl.innerText = "Mute";
      if (muteIconEl) muteIconEl.innerText = "🎙️";
    }
  }

  // 6b. Voice Scrambler button state
  const btnScramblerEl = el.btnScrambler || document.getElementById("btn-scrambler");
  const scramblerTextEl = el.scramblerText || document.getElementById("scrambler-text");
  const scramblerIconEl = el.scramblerIcon || document.getElementById("scrambler-icon");
  if (btnScramblerEl) {
    const scMode = call.scrambler_mode || state.scramblerMode || "off";
    btnScramblerEl.classList.remove("scrambler-deep", "scrambler-female");
    if (scMode === "deep") {
      btnScramblerEl.classList.add("scrambler-deep");
      if (scramblerIconEl) scramblerIconEl.innerText = "🎭";
      if (scramblerTextEl) scramblerTextEl.innerText = "Deep Bass";
      btnScramblerEl.title = "Voice pitch: Deep Bass (-25%)";
    } else if (scMode === "female") {
      btnScramblerEl.classList.add("scrambler-female");
      if (scramblerIconEl) scramblerIconEl.innerText = "👩";
      if (scramblerTextEl) scramblerTextEl.innerText = "High Pitch";
      btnScramblerEl.title = "Voice pitch: High (+5 semitones)";
    } else {
      if (scramblerIconEl) scramblerIconEl.innerText = "🎭";
      if (scramblerTextEl) scramblerTextEl.innerText = "Voice: Normal";
      btnScramblerEl.title = "Voice: Normal (Off)";
    }
  }

  // 7. Hangup button text
  const btnHangupEl = el.btnHangup || document.getElementById("btn-hangup");
  if (btnHangupEl) {
    const hangupLabel = btnHangupEl.querySelector(".btn-label");
    if (hangupLabel) {
      hangupLabel.innerText = isDialing ? "Cancel" : "Hang Up";
    } else {
      btnHangupEl.innerHTML = `<span>🔴</span> <span class="btn-label">${isDialing ? "Cancel" : "Hang Up"}</span>`;
    }
  }

  // Timer: duration display
  const durationEl = el.callDuration || document.getElementById("call-duration");
  const miniTimerEl = document.getElementById("minimized-call-timer");
  if (isDialing) {
    if (state.callTimerInterval) {
      clearInterval(state.callTimerInterval);
      state.callTimerInterval = null;
    }
    state.callSeconds = 0;
    if (durationEl) durationEl.innerText = "Ringing...";
    if (miniTimerEl) miniTimerEl.innerText = "Ringing...";
  } else {
    if (typeof call.duration === "number" && call.duration > 0) {
      if (!state.callSeconds || Math.abs(state.callSeconds - call.duration) > 2) {
        state.callSeconds = call.duration;
      }
    }
    const mins = String(Math.floor((state.callSeconds || 0) / 60)).padStart(2, '0');
    const secs = String((state.callSeconds || 0) % 60).padStart(2, '0');
    if (durationEl) durationEl.innerText = `${mins}:${secs}`;
    if (miniTimerEl) miniTimerEl.innerText = `${mins}:${secs}`;

    if (!state.callTimerInterval) {
      state.callTimerInterval = setInterval(() => {
        state.callSeconds = (state.callSeconds || 0) + 1;
        const m = String(Math.floor(state.callSeconds / 60)).padStart(2, '0');
        const s = String(state.callSeconds % 60).padStart(2, '0');
        if (durationEl) durationEl.innerText = `${m}:${s}`;
        const mt = document.getElementById("minimized-call-timer");
        if (mt) mt.innerText = `${m}:${s}`;
      }, 1000);
    }
  }

  // Fast Real-Time Poller (every 120ms for ultra-responsive voice visualization)
  if (!state.callPollInterval) {
    state.callPollInterval = setInterval(async () => {
      if (!state.activeCall) return;
      try {
        const status = await callGo("goGetCallStatus");
        if (status && status.is_active) {
          showCallBar(status);
        } else if (status && !status.is_active) {
          hideCallBar();
        }
      } catch (_) {}
    }, 120);
  }
}

function hideCallBar() {
  if (CyberSoundFX.isOutgoingDialing) {
    CyberSoundFX.stopDialingLoop();
  }
  if (typeof ASCIIVideo !== "undefined") {
    ASCIIVideo.stop();
  }
  state.activeCall = null;
  state.callUiMode = "hidden";
  const callBar = el.voiceCallBar || document.getElementById("voice-call-bar");
  if (callBar) {
    callBar.classList.add("hidden");
    callBar.style.display = "none";
  }
  const voiceModal = document.getElementById("modal-voice-call");
  if (voiceModal) voiceModal.classList.add("hidden");
  const miniBar = document.getElementById("minimized-call-bar");
  if (miniBar) miniBar.classList.add("hidden");
  if (state.callTimerInterval) {
    clearInterval(state.callTimerInterval);
    state.callTimerInterval = null;
    state.callSeconds = 0;
  }
  if (state.callPollInterval) {
    clearInterval(state.callPollInterval);
    state.callPollInterval = null;
  }
}

window.showCallBar = showCallBar;
window.hideCallBar = hideCallBar;

let selectedCallMode = "relay";
let currentCallMatrix = null;

async function updateCallDialogMatrix(nick) {
  try {
    const raw = await callGo("goGetCallCompatibilityMatrix", nick);
    if (!raw) return;
    const matrix = typeof raw === "string" ? JSON.parse(raw) : raw;
    currentCallMatrix = matrix;

    const relayCard = document.getElementById("call-card-relay");
    const torCard = document.getElementById("call-card-tor");
    const directCard = document.getElementById("call-card-direct");
    const torDesc = document.getElementById("tor-mode-desc");
    const torTag = document.getElementById("tor-mode-tag");
    const relayTag = document.getElementById("relay-mode-tag");
    const relayDesc = document.querySelector("#call-card-relay .call-mode-desc");
    const directDesc = document.querySelector("#call-card-direct .call-mode-desc");

    if (matrix.modes && matrix.modes.relay) {
      if (relayDesc) relayDesc.innerText = matrix.modes.relay.reason;
      if (relayTag) {
        relayTag.innerText = matrix.modes.relay.recommended ? "Recommended" : "Compatible";
        relayTag.classList.remove("hidden");
      }
    }

    if (matrix.modes && matrix.modes.tor) {
      const tm = matrix.modes.tor;
      if (torCard) {
        if (!tm.available) {
          torCard.classList.add("disabled");
          torCard.style.opacity = "0.55";
        } else {
          torCard.classList.remove("disabled");
          torCard.style.opacity = "1";
        }
      }
      if (torDesc) torDesc.innerText = tm.reason;
      if (torTag) {
        torTag.innerText = tm.status_text;
        torTag.classList.remove("hidden");
      }
    }

    if (matrix.modes && matrix.modes.direct) {
      const dm = matrix.modes.direct;
      if (directCard) {
        if (!dm.available) {
          directCard.classList.add("disabled");
          directCard.style.opacity = "0.55";
        } else {
          directCard.classList.remove("disabled");
          directCard.style.opacity = "1";
        }
      }
      if (directDesc) directDesc.innerText = dm.reason;
      if (el.callP2pTorWarning) {
        if (!dm.available) {
          el.callP2pTorWarning.innerText = "⚠️ " + dm.reason;
          el.callP2pTorWarning.classList.remove("hidden");
        } else {
          el.callP2pTorWarning.classList.add("hidden");
        }
      }
    }

    // Auto-select recommended mode if current is unavailable
    if (matrix.modes && matrix.modes[selectedCallMode] && !matrix.modes[selectedCallMode].available) {
      selectedCallMode = matrix.recommended_mode || "relay";
    }

    document.querySelectorAll(".call-mode-card").forEach(card => {
      if (card.getAttribute("data-mode") === selectedCallMode) {
        card.classList.add("selected");
      } else {
        card.classList.remove("selected");
      }
    });
  } catch (err) {
    console.error("Error updating call matrix:", err);
  }
}

async function openCallDialog(nick, pubkey) {
  let pk = pubkey || "";
  let resolvedName = nick || "";

  if (!pk && (nick && (nick.length === 64 || nick.startsWith("npub1")))) {
    pk = nick;
  }

  if (pk) {
    const resolved = resolveNick(pk, "");
    if (resolved && resolved !== pk && resolved !== pk.substring(0, 8)) {
      resolvedName = resolved;
    } else if (!resolvedName || resolvedName === pk || resolvedName.length === 64 || resolvedName.startsWith("npub1")) {
      resolvedName = (resolved && resolved !== pk) ? resolved : (pk.startsWith("npub1") ? pk.substring(0, 10) + "…" : pk.substring(0, 8));
    }
  }

  if (el.callTargetNick) {
    el.callTargetNick.innerText = resolvedName;
    if (pk) el.callTargetNick.dataset.pk = pk;
    else if (pubkey) el.callTargetNick.dataset.pk = pubkey;
    else delete el.callTargetNick.dataset.pk;
  }

  selectedCallMode = "relay"; // Universal reliable baseline

  const targetForProbe = pubkey || nick;
  // 1. Send instant encrypted pre-flight capability probe
  callGo("goProbePeerCaps", targetForProbe).catch(() => {});

  // 2. Initial matrix render with cached/immediate network state
  await updateCallDialogMatrix(targetForProbe);

  if (el.modalCallPeer) el.modalCallPeer.classList.remove("hidden");

  // 3. Re-evaluate matrix after 350ms to catch instant probe reply
  setTimeout(() => {
    if (el.modalCallPeer && !el.modalCallPeer.classList.contains("hidden")) {
      updateCallDialogMatrix(targetForProbe);
    }
  }, 350);
}

function formatDisplayArea(areaName) {
  if (!areaName || areaName === "NETMAIL") return areaName;
  if (!state.networkKey || state.networkKey === defaultNetProfile.networkKey) return areaName;
  let netName = state.networkKey.split(":")[0].toUpperCase();
  if (areaName.toUpperCase().startsWith(netName + ".")) {
    return areaName.substring(netName.length + 1);
  }
  if (areaName.toUpperCase().startsWith(netName + "_")) {
    return areaName.substring(netName.length + 1);
  }
  return areaName;
}

const SUPPORTED_AREA_LANGS = ["ru", "en", "de", "es", "zh", "pt", "fa"];

function areaLanguagePriority(areaName, lang) {
  const upper = String(areaName || "").trim().toUpperCase();
  if (upper === "NETMAIL") return [0, 0];
  const rawCode = String(lang || "en").trim().toLowerCase().split(/[-_]/)[0];
  const target = (SUPPORTED_AREA_LANGS.includes(rawCode) ? rawCode : "en").toUpperCase();
  if (upper.startsWith(target + ".")) {
    if (upper === target + ".VOQ.GENERAL" || upper === target + ".V33X.GENERAL") return [1, 0];
    if (upper === target + ".VOQ.MEET" || upper === target + ".V33X.MEET") return [1, 1];
    if (upper === target + ".VOQ.ANNOUNCE" || upper === target + ".V33X.ANNOUNCE") return [1, 2];
    return [1, 3];
  }
  for (const code of SUPPORTED_AREA_LANGS) {
    if (upper.startsWith(code.toUpperCase() + ".")) {
      return [3, 0];
    }
  }
  return [2, 0];
}

function sortAreasByLanguage(areas, lang) {
  if (!Array.isArray(areas) || areas.length <= 1) return areas || [];
  return areas
    .map((area, idx) => ({ area, idx, prio: areaLanguagePriority(area && area.name, lang) }))
    .sort((a, b) => {
      if (a.prio[0] !== b.prio[0]) return a.prio[0] - b.prio[0];
      if (a.prio[1] !== b.prio[1]) return a.prio[1] - b.prio[1];
      return a.idx - b.idx;
    })
    .map(item => item.area);
}

let lastAreasKey = "";

function renderAreas(areas, currentArea, currentAreaDisp) {
  if (areas) state.rawAreas = areas;
  if (currentArea) {
    if (currentArea !== state.currentArea) {
      state.filterUnreadSessionIds.clear();
    }
    state.currentArea = currentArea;
  }
  if (currentAreaDisp) state.currentAreaDisp = currentAreaDisp;

  const activeLang = (window.i18n && window.i18n.getLanguage ? window.i18n.getLanguage() : "en") || "en";
  const allAreas = sortAreasByLanguage(areas || state.rawAreas || [], activeLang);
  let filteredAreas = allAreas;
  if (state.searchQuery) {
    const q = state.searchQuery.toLowerCase();
    filteredAreas = allAreas.filter(a => {
      const name = (a.name || "").toLowerCase();
      const disp = (a.display_name || formatDisplayArea(a.name) || "").toLowerCase();
      const desc = (a.description || "").toLowerCase();
      return name.includes(q) || disp.includes(q) || desc.includes(q);
    });
  }

  el.areasCount.innerText = filteredAreas.length;
  const dispCur = currentAreaDisp || formatDisplayArea(currentArea || state.currentArea);
  el.currentAreaTitle.innerText = (currentArea || state.currentArea) === "NETMAIL" ? t("netmail_title") : dispCur;
  const btnShareEchoEl = document.getElementById("btn-share-echo");
  if (el.btnOpenGroupChat) {
    el.btnOpenGroupChat.style.display = (currentArea || state.currentArea) === "NETMAIL" ? "none" : "";
  }
  if (btnShareEchoEl) {
    btnShareEchoEl.style.display = (currentArea || state.currentArea) === "NETMAIL" ? "none" : "";
  }

  const currentKey = `${activeLang}|${state.networkKey}|${state.currentArea}|${state.searchQuery}|` + filteredAreas.map(a => `${a.name}:${a.unread_count}`).join("|");
  if (currentKey === lastAreasKey && el.areasList.children.length === filteredAreas.length) {
    return;
  }
  lastAreasKey = currentKey;

  el.areasList.innerHTML = "";
  if (filteredAreas.length === 0 && state.searchQuery) {
    const emptyDiv = document.createElement("div");
    emptyDiv.className = "nav-item";
    emptyDiv.style.opacity = "0.5";
    emptyDiv.style.fontSize = "12px";
    emptyDiv.innerText = t("areas_no_matches");
    el.areasList.appendChild(emptyDiv);
    return;
  }

  filteredAreas.forEach(a => {
    const div = document.createElement("div");
    div.className = `nav-item ${a.name === state.currentArea ? "active" : ""}`;
    const disp = a.display_name || formatDisplayArea(a.name);
    const displayName = a.name === "NETMAIL" ? t("area_netmail_display") : disp;
    div.innerHTML = `
      <span>${escapeHtml(displayName)}</span>
      ${a.unread_count > 0 ? `<span class="badge badge-unread" title="${t("unread_count_title_format", a.unread_count)}">${a.unread_count}</span>` : (a.total_count > 0 ? `<span class="badge" title="${t("total_count_title_format", a.total_count)}">${a.total_count}</span>` : "")}
    `;
    div.addEventListener("click", async () => {
      if (typeof setStageMode === "function") setStageMode("conference");
      const confModal = document.getElementById("modal-conferences-directory");
      if (confModal) confModal.classList.add("hidden");
      await callGo("goSelectArea", a.name);
      lastTreeKey = "";
      state.selectedMessageId = null;
      state.currentArea = a.name;
      const clickedDisp = a.display_name || formatDisplayArea(a.name);
      el.currentAreaTitle.innerText = a.name === "NETMAIL" ? t("netmail_title") : clickedDisp;
      if (el.btnOpenGroupChat) {
        el.btnOpenGroupChat.style.display = a.name === "NETMAIL" ? "none" : "";
      }
      const shareEchoBtn = document.getElementById("btn-share-echo");
      if (shareEchoBtn) {
        shareEchoBtn.style.display = a.name === "NETMAIL" ? "none" : "";
      }
      el.threadsContainer.innerHTML = `<div class="empty-state">${t("feed_loading")}</div>`;
      if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
      syncStateWithBackend();
    });
    el.areasList.appendChild(div);
  });
  if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
}

let lastContactsKey = "";

function renderContacts(contacts) {
  if (contacts) state.rawContacts = contacts;
  const allContacts = contacts || state.rawContacts || [];
  let filteredContacts = allContacts;
  const contactQ = (el.contactsSearchInput ? el.contactsSearchInput.value.trim() : (state.contactSearchQuery || "")).toLowerCase();
  const globalQ = (state.searchQuery || "").toLowerCase();
  const q = contactQ || globalQ;
  if (q) {
    filteredContacts = allContacts.filter(c => {
      const nick = (c.nick || "").toLowerCase();
      const pk = (c.pubkey || "").toLowerCase();
      const npub = (c.npub || "").toLowerCase();
      const label = (c.label || "").toLowerCase();
      return nick.includes(q) || pk.includes(q) || npub.includes(q) || label.includes(q);
    });
  }

  if (el.contactsCount) {
    el.contactsCount.innerText = filteredContacts.length;
  }
  const currentKey = `${q}|` + filteredContacts.map(c => `${c.pubkey}:${c.nick}:${c.status}:${c.label}`).join("|");
  if (currentKey === lastContactsKey && el.contactsList.children.length === filteredContacts.length) {
    return;
  }
  lastContactsKey = currentKey;

  el.contactsList.innerHTML = "";
  if (filteredContacts.length === 0 && q) {
    const emptyDiv = document.createElement("div");
    emptyDiv.className = "contact-item";
    emptyDiv.style.opacity = "0.6";
    emptyDiv.style.fontSize = "12px";
    emptyDiv.style.padding = "8px 12px";
    emptyDiv.style.color = "var(--text-muted)";
    emptyDiv.innerText = "No contacts found";
    el.contactsList.appendChild(emptyDiv);
    return;
  }

  filteredContacts.forEach(c => {
    const div = document.createElement("div");
    div.className = "contact-item";
    
    let dotClass = "offline";
    let statusTitle = "Offline";
    if (c.status === "ONLINE") {
      dotClass = "online";
      statusTitle = "Online now";
    } else if (c.status === "AWAY") {
      dotClass = "away";
      statusTitle = `Last seen ${c.label}`;
    }

    const contactPKFull = c.npub || c.pubkey || "";
    const pkShort = contactPKFull ? (contactPKFull.startsWith("npub1") ? contactPKFull.substring(0, 8) + "…" : contactPKFull.substring(0, 8) + "…") : "";
    const copyPkTitle = (window.i18n && window.i18n.t("reader_copy_pk_title")) || "Click to copy public key";
    const pkPill = pkShort ? `<button type="button" class="pubkey-pill contact-pk-pill" title="${copyPkTitle}:\n${contactPKFull}">📋 ${escapeHtml(pkShort)}</button>` : "";
    const keyLabel = (window.i18n && window.i18n.t("key_label")) || "Key";
    const callTitle = (window.i18n && window.i18n.t("action_call_title")) || "Voice call";
    const dmTitle = (window.i18n && window.i18n.t("action_dm_title")) || "Direct Chat";
    const delContactTitle = (window.i18n && window.i18n.t("del_contact_title")) || "Delete contact";

    div.innerHTML = `
      <div class="contact-info" title="${statusTitle}\n${keyLabel}: ${contactPKFull}">
        <span class="status-dot ${dotClass}"></span>
        <span>${escapeHtml(c.nick)}</span>
        ${pkPill}
      </div>
      <div class="contact-actions">
        <button class="btn-icon btn-call" title="${callTitle}">📞</button>
        <button class="btn-icon btn-dm" title="${dmTitle}">💬</button>
        <button class="btn-icon btn-del-contact" title="${delContactTitle}">✕</button>
      </div>
    `;

    const copyBtn = div.querySelector(".contact-pk-pill");
    if (copyBtn && contactPKFull) {
      copyBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        copyToClipboard(contactPKFull, `Contact key (${c.nick}) copied!`);
      });
    }

    // Clicking contact row opens inline encrypted DM chat
    div.addEventListener("click", () => {
      const abModal = document.getElementById("modal-address-book");
      if (abModal) abModal.classList.add("hidden");
      openChatModal("e2e", c.nick || c.pubkey || c.pk);
    });

    div.querySelector(".btn-call").addEventListener("click", (e) => {
      e.stopPropagation();
      openCallDialog(c.nick, c.pubkey || c.pk);
    });

    div.querySelector(".btn-dm").addEventListener("click", (e) => {
      e.stopPropagation();
      openChatModal("e2e", c.pubkey || c.nick);
    });

    div.querySelector(".btn-del-contact").addEventListener("click", async (e) => {
      e.stopPropagation();
      await callGo("goDeleteContact", c.pubkey);
      lastContactsKey = "";
      syncStateWithBackend();
    });

    el.contactsList.appendChild(div);
  });
  if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
}

let lastTreeKey = "";

function selectTreeItemById(rowId, scrollIntoView = true) {
  if (!state.treeItems || state.treeItems.length === 0) return;
  const it = state.treeItems.find(x => x.id === rowId || x.message_id === rowId);
  if (!it) return;

  state.selectedRowId = it.id;
  state.selectedMessageId = it.message_id || it.id;
  const msg = it.message || {
    id: it.message_id || it.id,
    from: it.from,
    from_pk: it.from_pk,
    subject: it.subject,
    body: it.display_text,
    formatted_date: it.formatted_date,
    security_badge: it.security_badge,
    status: it.status,
    image_url: it.image_url,
    has_attachment: it.has_attachment,
    attachment_name: it.attachment_name,
    attachment_path: it.attachment_path,
    media_attachment: it.media_attachment
  };
  if (!msg.status && it.status) {
    msg.status = it.status;
  }
  if (!msg.from_pk && it.from_pk) {
    msg.from_pk = it.from_pk;
  }
  if (!msg.from && it.from) {
    msg.from = it.from;
  }
  if (!msg.security_badge && it.security_badge) {
    msg.security_badge = it.security_badge;
  }
  if (!msg.image_url && it.image_url) {
    msg.image_url = it.image_url;
  }
  if (!msg.attachment_name && it.attachment_name) {
    msg.attachment_name = it.attachment_name;
  }
  if (it.has_attachment) {
    msg.has_attachment = true;
  }
  if (it.media_attachment && !msg.media_attachment) {
    msg.media_attachment = it.media_attachment;
  }
  if (it.attachment_path && !msg.attachment_path) {
    msg.attachment_path = it.attachment_path;
  }
  if (it.is_video) {
    msg.is_video = true;
    if (msg.media_attachment) msg.media_attachment.is_video = true;
  }
  if (it.is_audio) {
    msg.is_audio = true;
    if (msg.media_attachment) msg.media_attachment.is_audio = true;
  }
  state.selectedMessage = msg;
  renderReader(msg);

  if (state.filterUnread) {
    state.filterUnreadSessionIds.add(it.id);
    if (it.message_id) state.filterUnreadSessionIds.add(it.message_id);
    if (it.thread_key) state.filterUnreadSessionIds.add(it.thread_key);
  }

  if (it.is_unread) {
    it.is_unread = false;
    const dot = el.threadsContainer?.querySelector(`.tree-row[data-row-id="${it.id}"] .unread-dot`);
    if (dot) dot.remove();
    const rowEl = el.threadsContainer?.querySelector(`.tree-row[data-row-id="${it.id}"]`);
    if (rowEl) rowEl.classList.remove("unread");
    if (it.thread_key) {
      callGo("goMarkThreadRead", state.currentArea || "", it.thread_key);
    } else if (it.message_id || it.id) {
      callGo("goMarkMessageRead", it.message_id || it.id);
    }
  }

  const prevActive = el.threadsContainer.querySelector(".tree-row.active");
  if (prevActive && prevActive.dataset.rowId !== it.id) {
    prevActive.classList.remove("active");
  }
  const targetRow = el.threadsContainer.querySelector(`.tree-row[data-row-id="${it.id}"]`);
  if (targetRow) {
    targetRow.classList.add("active");
    if (scrollIntoView) {
      targetRow.scrollIntoView({ block: "nearest", behavior: "auto" });
    }
  }
}

function getSelectedTreeItemIndex() {
  if (!state.treeItems || state.treeItems.length === 0) return -1;
  if (state.selectedRowId) {
    const idx = state.treeItems.findIndex(it => it.id === state.selectedRowId);
    if (idx !== -1) return idx;
  }
  if (state.selectedMessageId) {
    const idx = state.treeItems.findIndex(it => it.id === state.selectedMessageId || it.message_id === state.selectedMessageId);
    if (idx !== -1) return idx;
  }
  return -1;
}

function goToNextMessageInTree() {
  if (!state.treeItems || state.treeItems.length === 0) return false;
  const curIdx = getSelectedTreeItemIndex();
  if (curIdx === -1) {
    selectTreeItemById(state.treeItems[0].id, true);
    return true;
  }
  if (curIdx >= state.treeItems.length - 1) return false;

  const curItem = state.treeItems[curIdx];
  const nextIdx = curIdx + 1;
  const nextItem = state.treeItems[nextIdx];

  let targetIdx = nextIdx;
  if (nextItem.thread_key !== curItem.thread_key) {
    // Leaving current thread into neighboring thread:
    // Ensure we select the FIRST message (root) of that neighboring thread
    const nextThreadKey = nextItem.thread_key;
    for (let i = 0; i < state.treeItems.length; i++) {
      if (state.treeItems[i].thread_key === nextThreadKey) {
        targetIdx = i;
        break;
      }
    }
  }

  selectTreeItemById(state.treeItems[targetIdx].id, true);
  return true;
}

function goToPrevMessageInTree() {
  if (!state.treeItems || state.treeItems.length === 0) return false;
  const curIdx = getSelectedTreeItemIndex();
  if (curIdx === -1) {
    selectTreeItemById(state.treeItems[0].id, true);
    return true;
  }
  if (curIdx <= 0) return false;

  const curItem = state.treeItems[curIdx];
  const prevIdx = curIdx - 1;
  const prevItem = state.treeItems[prevIdx];

  // If we are on a reply (depth > 0) and previous item is in the same thread:
  if (curItem.depth > 0 && prevItem.thread_key === curItem.thread_key) {
    selectTreeItemById(prevItem.id, true);
    return true;
  }

  // Otherwise, we are leaving the current thread to the previous neighboring thread!
  // Move focus to first message in adjacent thread when leaving expanded thread
  // Find the FIRST message (root) of the PREVIOUS neighboring thread:
  const prevThreadKey = prevItem.thread_key;
  let targetIdx = prevIdx;
  while (targetIdx > 0 && state.treeItems[targetIdx - 1].thread_key === prevThreadKey) {
    targetIdx--;
  }

  selectTreeItemById(state.treeItems[targetIdx].id, true);
  return true;
}

let readerScrollCooldown = false;
let readerAccumDeltaY = 0;
let readerAccumResetTimer = null;

function setupReaderScrollNavigation() {
  const readerCol = document.querySelector(".reader-column");
  if (!readerCol) return;

  readerCol.addEventListener("wheel", (e) => {
    // If a modal or lightbox is open, do nothing
    if (document.querySelector(".modal-overlay:not(.hidden)")) return;
    if (document.querySelector(".chat-image-preview-overlay, .image-lightbox-overlay")) return;
    if (chatState && chatState.active) return;
    if (sgState && sgState.activeGroupId) return;
    if (document.querySelector("#stage-sg-view:not(.hidden), #stage-chat-view:not(.hidden)")) return;

    if (readerScrollCooldown) {
      e.preventDefault();
      return;
    }

    const deltaY = e.deltaY;
    if (Math.abs(deltaY) < 1.5) return;

    const scrollTop = readerCol.scrollTop;
    const scrollHeight = readerCol.scrollHeight;
    const clientHeight = readerCol.clientHeight;
    const maxScroll = Math.max(0, scrollHeight - clientHeight);

    const isAtTop = (scrollTop <= 4);
    const isAtBottom = (scrollTop >= maxScroll - 4);

    // If scrolling DOWN and already at bottom (or content fits without scrolling)
    if (deltaY > 0 && isAtBottom) {
      clearTimeout(readerAccumResetTimer);
      readerAccumDeltaY += deltaY;

      if (readerAccumDeltaY >= 25) {
        e.preventDefault();
        readerScrollCooldown = true;
        readerAccumDeltaY = 0;

        const switched = goToNextMessageInTree();
        if (switched) {
          readerCol.scrollTop = 0;
        }

        setTimeout(() => {
          readerScrollCooldown = false;
        }, 350);
        return;
      }

      readerAccumResetTimer = setTimeout(() => {
        readerAccumDeltaY = 0;
      }, 200);
      return;
    }

    // If scrolling UP and already at top (or content fits without scrolling)
    if (deltaY < 0 && isAtTop) {
      clearTimeout(readerAccumResetTimer);
      readerAccumDeltaY += deltaY;

      if (readerAccumDeltaY <= -25) {
        e.preventDefault();
        readerScrollCooldown = true;
        readerAccumDeltaY = 0;

        const switched = goToPrevMessageInTree();
        if (switched) {
          readerCol.scrollTop = 0;
        }

        setTimeout(() => {
          readerScrollCooldown = false;
        }, 350);
        return;
      }

      readerAccumResetTimer = setTimeout(() => {
        readerAccumDeltaY = 0;
      }, 200);
      return;
    }

    readerAccumDeltaY = 0;
  }, { passive: false });

  // Touch swipe support for boundaries
  let touchStartY = 0;
  readerCol.addEventListener("touchstart", (e) => {
    if (e.touches && e.touches.length === 1) {
      touchStartY = e.touches[0].clientY;
    }
  }, { passive: true });

  readerCol.addEventListener("touchend", (e) => {
    if (readerScrollCooldown) return;
    if (!touchStartY || !e.changedTouches || e.changedTouches.length === 0) return;
    const touchEndY = e.changedTouches[0].clientY;
    const diffY = touchStartY - touchEndY;
    touchStartY = 0;

    if (Math.abs(diffY) < 40) return;

    const scrollTop = readerCol.scrollTop;
    const scrollHeight = readerCol.scrollHeight;
    const clientHeight = readerCol.clientHeight;
    const maxScroll = Math.max(0, scrollHeight - clientHeight);

    if (diffY > 0 && scrollTop >= maxScroll - 6) {
      readerScrollCooldown = true;
      const switched = goToNextMessageInTree();
      if (switched) readerCol.scrollTop = 0;
      setTimeout(() => { readerScrollCooldown = false; }, 350);
    } else if (diffY < 0 && scrollTop <= 6) {
      readerScrollCooldown = true;
      const switched = goToPrevMessageInTree();
      if (switched) readerCol.scrollTop = 0;
      setTimeout(() => { readerScrollCooldown = false; }, 350);
    }
  }, { passive: true });
}

function matchesSearch(it, query) {
  if (!query) return true;
  const q = query.toLowerCase().trim();
  if (!q) return true;

  // 1. Sender: author nickname, hex pubkey, npub, or resolved contact name
  const fromNick = (it.from || it.message?.from || "").toLowerCase();
  const fromPK = (it.from_pk || it.message?.from_pk || "").toLowerCase();
  const fromNpub = (it.from_npub || it.message?.from_npub || "").toLowerCase();
  const resolvedAuthor = (resolveNick(it.from_pk || it.message?.from_pk, it.from || it.message?.from) || "").toLowerCase();
  if (fromNick.includes(q) || fromPK.includes(q) || fromNpub.includes(q) || resolvedAuthor.includes(q)) {
    return true;
  }

  // 2. Recipient: to, to_pk, to_npub, or resolved recipient
  const toNick = (it.message?.to || it.to || "").toLowerCase();
  const toPK = (it.message?.to_pk || it.to_pk || "").toLowerCase();
  const toNpub = (it.message?.to_npub || it.to_npub || "").toLowerCase();
  const resolvedTo = (resolveNick(it.message?.to_pk || it.to_pk, it.message?.to || it.to) || "").toLowerCase();
  if (toNick.includes(q) || toPK.includes(q) || toNpub.includes(q) || resolvedTo.includes(q)) {
    return true;
  }

  // 3. Message text: body, subject, display_text, first_line, attachment_name
  const subject = (it.subject || it.message?.subject || "").toLowerCase();
  const firstLine = (it.first_line || "").toLowerCase();
  const displayText = (it.display_text || "").toLowerCase();
  const body = (it.message?.body || it.body || "").toLowerCase();
  const attName = (it.attachment_name || it.message?.attachment_name || "").toLowerCase();
  if (subject.includes(q) || firstLine.includes(q) || displayText.includes(q) || body.includes(q) || attName.includes(q)) {
    return true;
  }

  // 4. Date & time formatted string
  const dateStr = (it.formatted_date || it.message?.formatted_date || "").toLowerCase();
  if (dateStr.includes(q)) {
    return true;
  }

  return false;
}

function renderTreeItems(treeItems, totalMessages, totalThreads) {
  state.rawTreeItems = treeItems || [];
  if (totalMessages !== undefined && totalMessages !== null) state.totalMessages = totalMessages;
  if (totalThreads !== undefined && totalThreads !== null) state.totalThreads = totalThreads;

  // Update total unread count badge in toolbar
  const totalUnreadInArea = (treeItems || []).reduce((acc, it) => acc + (it.is_unread ? 1 : 0), 0);
  if (el.unreadFilterCount) {
    el.unreadFilterCount.innerText = totalUnreadInArea;
  }

  const now = Math.floor(Date.now() / 1000);
  const isSearchFiltering = !!(state.searchQuery && state.searchQuery.trim());
  const isCustomFiltering = isSearchFiltering || state.timeFilter !== "all" || state.filterUnread || state.filterOwn || state.sortMode !== "activity";

  let displayItems = treeItems || [];

  // 1. Search Query filter
  if (isSearchFiltering) {
    displayItems = displayItems.filter(it => matchesSearch(it, state.searchQuery));
    if (el.searchCountPill) {
      el.searchCountPill.innerText = `Found: ${displayItems.length}`;
      el.searchCountPill.classList.remove("hidden");
    }
    if (el.btnSearchClear) {
      el.btnSearchClear.classList.remove("hidden");
    }
  } else {
    if (el.searchCountPill) el.searchCountPill.classList.add("hidden");
    if (el.btnSearchClear) el.btnSearchClear.classList.add("hidden");
  }

  // 2. Time filter
  if (state.timeFilter === "1d") {
    const cutoff = now - 86400;
    displayItems = displayItems.filter(it => (it.ts || 0) >= cutoff);
  } else if (state.timeFilter === "2d") {
    const cutoff = now - 2 * 86400;
    displayItems = displayItems.filter(it => (it.ts || 0) >= cutoff);
  } else if (state.timeFilter === "7d") {
    const cutoff = now - 7 * 86400;
    displayItems = displayItems.filter(it => (it.ts || 0) >= cutoff);
  } else if (state.timeFilter === "30d") {
    const cutoff = now - 30 * 86400;
    displayItems = displayItems.filter(it => (it.ts || 0) >= cutoff);
  }

  // 3. Unread filter: keep unread items, plus the currently focused item and items read during this session
  if (state.filterUnread) {
    displayItems = displayItems.filter(it => 
      it.is_unread || 
      (it.unread_count && it.unread_count > 0) || 
      it.id === state.selectedRowId || 
      it.id === state.selectedMessageId ||
      state.filterUnreadSessionIds.has(it.id) ||
      (it.message_id && state.filterUnreadSessionIds.has(it.message_id)) ||
      (it.thread_key && state.filterUnreadSessionIds.has(it.thread_key))
    );
  }

  // 4. Own / To Me filter
  if (state.filterOwn) {
    displayItems = displayItems.filter(it => 
      it.is_own || 
      it.is_reply_to_me || 
      it.has_own_messages || 
      (it.unread_reply_to_me_count && it.unread_reply_to_me_count > 0) ||
      (state.myPubKey && it.from_pk && state.myPubKey.toLowerCase() === it.from_pk.toLowerCase())
    );
  }

  // 5. Sorting: thread-aware sorting (sort threads + sort inside threads, preserving tree integrity)
  if (state.sortMode === "flat") {
    // Flat stream: flatten hierarchy, sort by timestamp descending (pinned first)
    displayItems = [...displayItems].sort((a, b) => {
      const aPin = a.is_pinned ? 1 : 0;
      const bPin = b.is_pinned ? 1 : 0;
      if (aPin !== bPin) return bPin - aPin;
      return (b.ts || 0) - (a.ts || 0);
    });
  } else {
    // Tree modes ("date", "activity", "unread_first"): group items into cohesive threads
    const threadMap = new Map();
    const threadList = [];

    for (const it of displayItems) {
      const tKey = it.thread_key || (it.depth === 0 ? it.id : "orphan_" + it.id);
      let th = threadMap.get(tKey);
      if (!th) {
        th = {
          key: tKey,
          root: null,
          replies: [],
          items: []
        };
        threadMap.set(tKey, th);
        threadList.push(th);
      }
      th.items.push(it);
      const isRoot = (it.depth === 0 || it.item_type === "thread_root" || it.item_type === "peer_root");
      if (isRoot && !th.root) {
        th.root = it;
      } else {
        th.replies.push(it);
      }
    }

    // Sort replies inside each thread chronologically (oldest to newest)
    for (const th of threadList) {
      if (!th.root && th.items.length > 0) {
        // Fallback: earliest item is root
        th.items.sort((a, b) => (a.ts || 0) - (b.ts || 0));
        th.root = th.items[0];
        th.replies = th.items.slice(1);
      }

      th.rootTs = th.root ? (th.root.root_ts || th.root.ts || 0) : (th.items[0]?.ts || 0);
      th.maxTs = th.items.reduce((max, it) => Math.max(max, it.ts || 0), th.rootTs);
      th.hasUnreadToMe = (th.root && (th.root.unread_reply_to_me_count > 0 || (th.root.is_unread && th.root.is_reply_to_me))) ||
                         th.replies.some(it => (it.unread_reply_to_me_count > 0) || (it.is_unread && it.is_reply_to_me));
      th.hasUnread = th.hasUnreadToMe || 
                     (th.root && ((th.root.unread_count && th.root.unread_count > 0) || th.root.is_unread)) ||
                     th.replies.some(it => it.is_unread || (it.unread_count && it.unread_count > 0));

      th.replies.sort((a, b) => {
        const diff = (a.ts || 0) - (b.ts || 0);
        if (diff !== 0) return diff;
        return (a.id || "").localeCompare(b.id || "");
      });

      if (th.replies.length > 0) {
        th.replies.forEach((rep, idx) => {
          rep.is_last_reply = (idx === th.replies.length - 1);
        });
      }
    }

    // Sort the threads themselves (pinned first)
    if (state.sortMode === "date" || state.sortMode === "new_topics") {
      // Strictly by topic creation time (newest topics first)
      threadList.sort((a, b) => {
        const aPin = (a.root && a.root.is_pinned) ? 1 : 0;
        const bPin = (b.root && b.root.is_pinned) ? 1 : 0;
        if (aPin !== bPin) return bPin - aPin;
        return b.rootTs - a.rootTs;
      });
    } else if (state.sortMode === "unread_first") {
      threadList.sort((a, b) => {
        const aPin = (a.root && a.root.is_pinned) ? 1 : 0;
        const bPin = (b.root && b.root.is_pinned) ? 1 : 0;
        if (aPin !== bPin) return bPin - aPin;
        const aToMe = a.hasUnreadToMe ? 1 : 0;
        const bToMe = b.hasUnreadToMe ? 1 : 0;
        if (aToMe !== bToMe) return bToMe - aToMe;
        const aUnr = a.hasUnread ? 1 : 0;
        const bUnr = b.hasUnread ? 1 : 0;
        if (aUnr !== bUnr) return bUnr - aUnr;
        if (b.maxTs !== a.maxTs) return b.maxTs - a.maxTs;
        return b.rootTs - a.rootTs;
      });
    } else {
      // "activity" (default): float unread replies to me, then bump by activity
      threadList.sort((a, b) => {
        const aPin = (a.root && a.root.is_pinned) ? 1 : 0;
        const bPin = (b.root && b.root.is_pinned) ? 1 : 0;
        if (aPin !== bPin) return bPin - aPin;
        const aToMe = a.hasUnreadToMe ? 1 : 0;
        const bToMe = b.hasUnreadToMe ? 1 : 0;
        if (aToMe !== bToMe) return bToMe - aToMe;
        if (b.maxTs !== a.maxTs) return b.maxTs - a.maxTs;
        return b.rootTs - a.rootTs;
      });
    }

    // Flatten back into displayItems keeping threads and their replies together
    const sortedItems = [];
    for (const th of threadList) {
      if (th.root) sortedItems.push(th.root);
      for (const rep of th.replies) sortedItems.push(rep);
    }
    displayItems = sortedItems;
  }

  state.treeItems = displayItems;
  const rootCount = state.totalThreads || displayItems.filter(it => it.depth === 0).length;
  const msgCount = (state.totalMessages !== undefined && state.totalMessages !== null && state.totalMessages > 0 && !isCustomFiltering)
    ? state.totalMessages
    : displayItems.length;

  if (state.currentArea === "NETMAIL") {
    el.threadsCountBadge.innerText = isCustomFiltering 
      ? t("threads_shown_count_format", displayItems.length) 
      : t("netmail_threads_count_format", rootCount, msgCount);
  } else {
    el.threadsCountBadge.innerText = isCustomFiltering 
      ? t("threads_shown_count_format", displayItems.length) 
      : t("bbs_threads_count_format", rootCount, msgCount);
  }

  const currentKey = `${state.currentArea}|${state.searchQuery}|${state.timeFilter}|${state.filterUnread}|${state.filterOwn}|${state.sortMode}|` + 
    displayItems.map(it => `${it.id}:${it.is_folded}:${it.count}:${it.unread_count}:${it.is_unread}:${it.is_own}:${it.is_pinned}:${it.status}`).join("|");

  if (currentKey === lastTreeKey && el.threadsContainer.children.length === displayItems.length) {
    const selId = state.selectedRowId || state.selectedMessageId;
    if (selId) {
      const prevActive = el.threadsContainer.querySelector(".tree-row.active");
      if (!prevActive || prevActive.dataset.rowId !== selId) {
        if (prevActive) prevActive.classList.remove("active");
        const targetRow = el.threadsContainer.querySelector(`.tree-row[data-row-id="${selId}"]`);
        if (targetRow) targetRow.classList.add("active");
      }
    }
    return;
  }
  lastTreeKey = currentKey;

  el.threadsContainer.innerHTML = "";

  if (displayItems.length === 0) {
    if (isCustomFiltering) {
      el.threadsContainer.innerHTML = `<div class="empty-state">${t("feed_empty_filtered")}<br><span style="font-size:11px;opacity:0.7;">${t("feed_empty_filtered_hint")}</span></div>`;
    } else {
      el.threadsContainer.innerHTML = `<div class="empty-state">${t("feed_empty_area")}</div>`;
    }
    renderReader(null);
    return;
  }

  displayItems.forEach(it => {
    const isFlat = state.sortMode === "flat";
    const isRoot = isFlat ? false : (it.depth === 0);
    const isReply = isFlat ? false : (it.depth > 0);
    const isOwn = it.is_own || (state.myPubKey && it.from_pk && state.myPubKey.toLowerCase() === it.from_pk.toLowerCase());
    const isRowActive = (state.selectedRowId === it.id) || (!state.selectedRowId && state.selectedMessageId === (it.message_id || it.id));

    const div = document.createElement("div");
    div.className = `tree-row ${isReply ? "is-reply" : ""} ${isRowActive ? "active" : ""} ${it.is_unread ? "unread" : ""} ${isOwn ? "is-own" : ""} ${it.is_pinned ? "is-pinned" : ""}`;
    div.dataset.rowId = it.id;
    div.dataset.messageId = it.message_id || it.id;
    div.dataset.threadKey = it.thread_key;
    div.dataset.depth = isFlat ? 0 : it.depth;

    let prefixHtml = "";
    if (isFlat) {
      prefixHtml = `<span class="tree-dot-symbol">•</span>`;
    } else if (isRoot) {
      if (it.has_children) {
        const hasUnread = it.unread_count > 0;
        const toggleClass = `tree-toggle-btn ${it.is_folded ? 'folded' : 'expanded'} ${hasUnread ? 'has-unread' : ''}`;
        const countText = (it.is_folded && hasUnread)
          ? `${it.count} [● ${it.unread_count} ${t("short_unread")}]`
          : `${it.is_folded ? "+" : "−"} ${it.count}`;
        const toggleTitle = hasUnread 
          ? t("thread_title_format", it.count, it.unread_count, it.is_folded ? t("thread_expand") : t("thread_collapse"))
          : (it.is_folded ? t("thread_expand") : t("thread_collapse"));
        prefixHtml = `<button class="${toggleClass}" data-thread-key="${it.thread_key}" title="${toggleTitle}">${countText}</button>`;
      } else {
        prefixHtml = `<span class="tree-dot-symbol">•</span>`;
      }
    } else {
      let guides = "";
      for (let d = 1; d < it.depth; d++) {
        guides += `<span class="tree-guide-line"></span>`;
      }
      const connectorClass = it.is_last_reply ? "last-child" : "mid-child";
      prefixHtml = `${guides}<span class="tree-connector ${connectorClass}"></span>`;
    }

    const isToMe = it.is_reply_to_me || (it.unread_reply_to_me_count && it.unread_reply_to_me_count > 0);
    const pinBadge = it.is_pinned ? `<span class="tree-badge-pinned" title="${t("pinned_message_title")}">📌</span>` : '';
    const unreadDot = it.is_unread ? `<span class="unread-dot ${isToMe ? 'tome-dot' : ''}" style="${isToMe ? 'background:#00ffff;box-shadow:0 0 5px #00ffff;' : ''}" title="${t("unread_message_title")}"></span>` : '';

    let snippet = it.first_line || it.display_text || it.subject || "";
    if (it.is_folded && it.count > 1 && it.last_reply_text) {
      const lrTo = (it.last_reply_to && it.last_reply_to.toLowerCase() !== "all" && it.last_reply_to !== "All") ? ` → ${it.last_reply_to}` : "";
      snippet = `↳ ${it.last_reply_from || 'reply'}${lrTo}: ${it.last_reply_text}`;
    }

    const statusPendingTitle = (window.i18n && window.i18n.t("status_pending_title")) || "Waiting to send to relays";
    const statusSentTitle = (window.i18n && window.i18n.t("status_sent_title")) || "Delivered to relay";
    const statusTag = it.status === "pending"
      ? `<span class="msg-status-badge pending" title="${statusPendingTitle}">⏳ pending</span>`
      : (it.status === "sent" ? `<span class="msg-status-badge sent" title="${statusSentTitle}">✓ sent</span>` : '');

    const authorNick = resolveNick(it.from_pk, it.from);
    const authorPKFull = it.from_npub || it.from_pk || "";
    const authorPrefix = (window.i18n && window.i18n.t("author_prefix")) || "Author";
    const keyPrefix = (window.i18n && window.i18n.t("key_label")) || "Key";
    const clickAuthorCopy = (window.i18n && window.i18n.t("click_to_copy_author_key")) || "(Click author to view profile & copy key)";
    const authorTitle = authorPKFull
      ? `${authorPrefix}: ${authorNick}\n${keyPrefix}: ${authorPKFull}\n${clickAuthorCopy}`
      : `${authorPrefix}: ${authorNick}`;

    const isVid = it.is_video || (it.message?.media_attachment?.is_video) || /\.(mp4|webm|mov|mkv|avi|m4v)$/i.test(it.attachment_name || "") || /\.(mp4|webm|mov|mkv|avi|m4v)$/i.test(snippet);
    const isAud = it.is_audio || (it.message?.media_attachment?.is_audio) || /\.(mp3|ogg|opus|wav|m4a|flac)$/i.test(it.attachment_name || "") || /\.(mp3|ogg|opus|wav|m4a|flac)$/i.test(snippet);
    const mediaBadge = isVid
      ? `<span class="tree-badge-media video" title="${t("attached_video_title")}">${t("attached_video_badge")}</span>`
      : (isAud
        ? `<span class="tree-badge-media audio" title="${t("attached_audio_title")}">${t("attached_audio_badge")}</span>`
        : (it.has_attachment ? `<span class="tree-badge-media file" title="${t("attached_file_title_format", escapeHtml(it.attachment_name || t("file_label")))}">${t("attached_file_badge")}</span>` : ''));

    div.innerHTML = `
      <div class="tree-row-line">
        ${prefixHtml}
        ${pinBadge}
        ${unreadDot}
        <span class="tree-row-author ${isOwn ? 'is-own-author' : ''}" title="${escapeHtml(authorTitle)}" data-pk="${escapeHtml(authorPKFull)}">${escapeHtml(authorNick)}</span>
        ${mediaBadge}
        <span class="tree-row-snippet ${it.last_reply_is_to_me ? 'snippet-tome' : ''}" style="${it.last_reply_is_to_me ? 'color:#00ffff;' : ''}" title="${escapeHtml(snippet)}">${escapeHtml(snippet)}</span>
        ${statusTag}
        <span class="tree-row-time">${it.formatted_date}</span>
      </div>
    `;


    div.addEventListener("click", async (e) => {
      // If click was on [+] / [-] toggle button
      if (e.target.closest(".tree-toggle-btn")) {
        e.stopPropagation();
        await callGo("goToggleThreadFold", it.thread_key);
        lastTreeKey = "";
        syncStateWithBackend();
        return;
      }

      // If click was directly on author, open DM chat if known or show User Info modal
      const authorEl = e.target.closest(".tree-row-author");
      if (authorEl && authorPKFull && !isSelfOrBroadcastNick(authorPKFull, authorNick)) {
        handleUserNickClick(authorPKFull, authorNick, "public");
      }

      // Selecting message
      selectTreeItemById(it.id, false);
    });

    div.addEventListener("dblclick", async (e) => {
      if (e.target.closest(".tree-toggle-btn")) return;
      if (state.currentArea === "NETMAIL" || it.depth === 0 && state.currentArea === "NETMAIL") {
        const isOwn = it.is_own || (state.myPubKey && it.from_pk && state.myPubKey.toLowerCase() === it.from_pk.toLowerCase()) ||
                      (state.myNickname && it.from && state.myNickname.toLowerCase() === it.from.toLowerCase());
        let peerTarget = it.peer_pk;
        if (!peerTarget && it.thread_key && it.thread_key.startsWith("peer_")) {
          peerTarget = it.thread_key.substring(5);
        }
        if (!peerTarget) {
          peerTarget = isOwn ? (it.message?.to_pk || it.to_pk || it.message?.to || it.to) : (it.from_pk || it.from);
        }
        if (peerTarget && peerTarget.toLowerCase() !== "all" && peerTarget !== "All") {
          openChatModal("e2e", peerTarget);
        }
      } else if (it.has_children) {
        await callGo("goToggleThreadFold", it.thread_key);
        lastTreeKey = "";
        syncStateWithBackend();
      }
    });

    el.threadsContainer.appendChild(div);
  });

  // Auto-select first item if none selected or current selection is not visible in filtered list
  const currentSelId = state.selectedRowId || state.selectedMessageId;
  const isSelInDisplay = displayItems.some(it => it.id === currentSelId || (it.message_id && it.message_id === currentSelId));
  if ((!currentSelId || !isSelInDisplay) && displayItems.length > 0) {
    selectTreeItemById(displayItems[0].id, false);
  }
}

async function loadAndPlayMedia(targetPath, isVideo, isAudio, videoEl, audioEl) {
  if (!targetPath) return;

  try {
    const rawMediaRes = await callGo("goGetMediaURL", targetPath);
    let mediaUrl = "";
    if (typeof rawMediaRes === "string") {
      mediaUrl = rawMediaRes;
    } else if (rawMediaRes && rawMediaRes.ok && typeof rawMediaRes.url === "string") {
      mediaUrl = rawMediaRes.url;
    }
    const mediaStatus = document.getElementById("media-player-status");

    if (isVideo && videoEl) {
      if (mediaUrl) {
        videoEl.style.display = "block";
        videoEl.removeAttribute("crossorigin");
        if (mediaStatus) mediaStatus.innerText = "";

        if (videoEl._currentBlobUrl) {
          URL.revokeObjectURL(videoEl._currentBlobUrl);
          videoEl._currentBlobUrl = null;
        }
        videoEl._triedBlobFallback = false;

        // Attempt 1: Direct loopback HTTP Range streaming (required by macOS WKWebView AVFoundation for MP4)
        videoEl.onerror = async () => {
          if (videoEl._triedBlobFallback) {
            console.warn("Video playback error after fallback:", videoEl.error);
            if (mediaStatus) mediaStatus.innerText = t("media_playback_unsupported");
            return;
          }
          videoEl._triedBlobFallback = true;
          try {
            const resp = await fetch(mediaUrl);
            if (resp.ok) {
              const blob = await resp.blob();
              const blobUrl = URL.createObjectURL(blob);
              videoEl._currentBlobUrl = blobUrl;
              videoEl.src = blobUrl;
              try { videoEl.load(); } catch (_) {}
              return;
            }
          } catch (fetchErr) {
            console.warn("Media blob fallback failed:", fetchErr);
          }
          if (mediaStatus) mediaStatus.innerText = t("media_playback_unsupported");
        };
        videoEl.src = mediaUrl;
        try { videoEl.load(); } catch (_) {}
      } else {
        videoEl.style.display = "none";
      }
      return;
    }

    if (isAudio && audioEl) {
      if (mediaUrl) {
        audioEl.style.display = "block";
        audioEl.removeAttribute("crossorigin");
        if (audioEl._currentBlobUrl) {
          URL.revokeObjectURL(audioEl._currentBlobUrl);
          audioEl._currentBlobUrl = null;
        }
        audioEl._triedBlobFallback = false;
        audioEl.onerror = async () => {
          if (audioEl._triedBlobFallback) return;
          audioEl._triedBlobFallback = true;
          try {
            const resp = await fetch(mediaUrl);
            if (resp.ok) {
              const blob = await resp.blob();
              const blobUrl = URL.createObjectURL(blob);
              audioEl._currentBlobUrl = blobUrl;
              audioEl.src = blobUrl;
              try { audioEl.load(); } catch (_) {}
            }
          } catch (fetchErr) {
            console.warn("Audio blob fallback failed:", fetchErr);
          }
        };
        audioEl.src = mediaUrl;
        try { audioEl.load(); } catch (_) {}
        return;
      }
      // Fallback to data URI if streamer not ready
      const res = await callGo("goGetMediaDataURI", targetPath);
      if (res && res.ok && res.data_uri) {
        audioEl.style.display = "block";
        audioEl.src = res.data_uri;
        audioEl.load();
        return;
      }
      audioEl.style.display = "none";
    }
  } catch (err) {
    console.warn("loadAndPlayMedia error:", err);
  }
}

function updateMediaAttachmentUI() {
  const mediaContainer = document.getElementById("media-player-container");
  const mediaTitle = document.getElementById("media-player-title");
  const mediaStatus = document.getElementById("media-player-status");
  const btnDownloadTorMedia = document.getElementById("btn-download-tor-media");
  if (!mediaContainer || mediaContainer.classList.contains("hidden") || !state.selectedMessage) return;

  const msg = state.selectedMessage;
  const med = msg.media_attachment;
  const isVideo = (med && med.is_video) || msg.is_video || (msg.attachment_name && /\.(mp4|webm|mov|mkv|avi|m4v)$/i.test(msg.attachment_name));
  const isAudio = (med && med.is_audio) || msg.is_audio || (msg.attachment_name && /\.(mp3|ogg|opus|wav|m4a|flac)$/i.test(msg.attachment_name));
  const fName = (med && med.file_name) || msg.attachment_name || (isVideo ? "video.mp4" : isAudio ? "audio.mp3" : t("media_file_generic"));
  const fSize = (med && med.size) ? formatFileSize(med.size) : (msg.attachment_size || "");

  if (mediaTitle) {
    const mediaTypeLabel = isVideo ? t("media_type_video") : isAudio ? t("media_type_audio") : t("media_type_file");
    mediaTitle.innerText = `${mediaTypeLabel}: ${fName} ${fSize ? "· " + fSize : ""}`;
  }

  // Update button and status if not currently in active downloading or opened state
  if (btnDownloadTorMedia && !btnDownloadTorMedia.disabled && (btnDownloadTorMedia.innerText.includes("Download") || btnDownloadTorMedia.innerText.includes("attachment"))) {
    btnDownloadTorMedia.innerText = isVideo ? `${t("media_download_video")} ${fSize ? '(' + fSize + ')' : ''}` : `${t("media_download_file")} ${fSize ? '(' + fSize + ')' : ''}`;
    if (mediaStatus) {
      mediaStatus.innerText = t("media_status_encrypted");
    }
  }
}

function renderReader(message) {
  if (!message) {
    if (el.readerTitle) {
      el.readerTitle.innerText = t("no_message_selected");
      el.readerTitle.setAttribute("data-i18n", "no_message_selected");
    }
    if (el.readerFrom) el.readerFrom.innerText = "—";
    if (el.readerTo) el.readerTo.innerText = "—";
    if (el.readerDate) el.readerDate.innerText = "—";
    if (el.readerBody) {
      el.readerBody.innerText = t("no_messages_found");
      el.readerBody.setAttribute("data-i18n", "no_messages_found");
    }
    if (el.readerPrivacyBadge) el.readerPrivacyBadge.classList.add("hidden");
    if (el.readerStatus) el.readerStatus.innerText = "";
    if (el.readerAttach) el.readerAttach.classList.add("hidden");
    const mediaContainer = document.getElementById("media-player-container");
    if (mediaContainer) mediaContainer.classList.add("hidden");
    return;
  }

  state.selectedMessage = message;
  state.selectedMessageId = message.id;

  el.readerTitle.innerText = message.subject || "(No subject)";
  if (el.readerPrivacyBadge) {
    const secBadge = message.security_badge || (message.is_e2e ? "🔒 E2E" : "");
    const readerPqcBadge = document.getElementById("reader-pqc-badge");
    if (secBadge) {
      el.readerPrivacyBadge.classList.remove("hidden");
      el.readerPrivacyBadge.innerText = secBadge;
      if (secBadge.includes("Wrap")) {
        el.readerPrivacyBadge.className = "badge badge-privacy badge-wrap";
      } else if (secBadge.includes("Eph")) {
        el.readerPrivacyBadge.className = "badge badge-privacy badge-eph";
      } else if (secBadge.includes("Burn")) {
        el.readerPrivacyBadge.className = "badge badge-privacy badge-burn";
      } else {
        el.readerPrivacyBadge.className = "badge badge-privacy badge-e2e";
      }
      if (readerPqcBadge) {
        readerPqcBadge.classList.remove("hidden");
        readerPqcBadge.style.display = "inline-flex";
      }
    } else {
      el.readerPrivacyBadge.classList.add("hidden");
      if (readerPqcBadge) {
        readerPqcBadge.classList.add("hidden");
        readerPqcBadge.style.display = "none";
      }
    }
  }

  const authorNick = resolveNick(message.from_pk, message.from);
  el.readerFrom.innerText = authorNick || message.from || "Anonymous";
  const authorPKFull = message.from_npub || message.from_pk || "";
  if (authorPKFull && !isSelfOrBroadcastNick(authorPKFull, authorNick)) {
    el.readerFrom.classList.add("copyable-author", "clickable-nick");
    el.readerFrom.title = `${authorNick}`;
    el.readerFrom.onclick = () => {
      handleUserNickClick(authorPKFull, authorNick, "public");
    };
  } else {
    el.readerFrom.classList.remove("copyable-author", "clickable-nick");
    el.readerFrom.onclick = null;
    el.readerFrom.title = "";
  }

  if (message.is_e2e || state.currentArea === "NETMAIL") {
    const toPK = message.to_pk || message.to;
    const toNick = resolveNick(toPK, message.to) || "Direct (E2E)";
    el.readerTo.innerText = toNick;
    const toPKFull = message.to_npub || toPK;
    if (toPKFull && (toPKFull.length === 64 || toPKFull.startsWith("npub1")) && !isSelfOrBroadcastNick(toPKFull, toNick)) {
      el.readerTo.classList.add("copyable-author", "clickable-nick");
      el.readerTo.title = `${toNick}`;
      el.readerTo.onclick = () => {
        handleUserNickClick(toPKFull, toNick, "public");
      };
    } else {
      el.readerTo.classList.remove("copyable-author");
      el.readerTo.onclick = null;
      el.readerTo.title = "";
    }
  } else {
    el.readerTo.innerText = formatDisplayArea(message.to || state.currentArea);
    el.readerTo.classList.remove("copyable-author");
    el.readerTo.onclick = null;
    el.readerTo.title = "";
  }
  let dateHtml = message.formatted_date || "";
  if (message.status === "pending") {
    dateHtml += ` <span class="msg-status-badge pending" data-i18n-title="status_pending_title" title="${t("status_pending_title")}" data-i18n="status_pending">${t("status_pending")}</span>`;
  } else if (message.status === "sent") {
    dateHtml += ` <span class="msg-status-badge sent" data-i18n-title="status_sent_title" title="${t("status_sent_title")}" data-i18n="status_sent">${t("status_sent")}</span>`;
  }
  el.readerDate.innerHTML = dateHtml;

  el.readerMeta.style.display = "flex";
  el.readerActions.style.display = "flex";

  const isNetmail = !!message.is_e2e || state.currentArea === "NETMAIL";
  if (el.btnReply) {
    const replyKey = isNetmail ? "action_reply_personal" : "action_reply_topic";
    const replyTitleKey = isNetmail ? "action_reply_personal_title" : "action_reply_topic_title";
    const icon = isNetmail ? "✉️" : "💬";
    el.btnReply.innerHTML = `<span class="btn-action-icon">${icon}</span><span class="btn-action-label" data-i18n="${replyKey}">${t(replyKey)}</span>`;
    el.btnReply.title = t(replyTitleKey);
    el.btnReply.setAttribute("data-i18n-title", replyTitleKey);
  }

  // Hide Group Chat & Share Post buttons when reading private E2E message or in NETMAIL
  if (el.btnGroupChat) {
    el.btnGroupChat.style.display = isNetmail ? "none" : "";
  }
  const btnSharePostReader = document.getElementById("btn-share-post");
  if (btnSharePostReader) {
    btnSharePostReader.style.display = isNetmail ? "none" : "";
  }

  const isOwnMsg = (state.myPubKey && message.from_pk && state.myPubKey.toLowerCase() === message.from_pk.toLowerCase()) ||
                   (state.myNickname && message.from && state.myNickname.toLowerCase() === message.from.toLowerCase()) ||
                   !!message.is_own;
  const directTarget = isOwnMsg ? (message.to_pk || message.to) : (message.from_pk || message.from);
  const isBroadcast = !directTarget || directTarget.toLowerCase() === "all" || false;

  if (el.btnChatWithAuthor) {
    if (isOwnMsg && isBroadcast) {
      el.btnChatWithAuthor.style.display = "none";
    } else {
      el.btnChatWithAuthor.style.display = "";
      const targetDispNick = isOwnMsg ? resolveNick(message.to_pk || message.to, message.to) : authorNick;
      const chatLabel = isOwnMsg ? t("action_chat_with_format", targetDispNick) : t("action_chat_personal");
      const chatTitle = isOwnMsg ? t("action_chat_with_recipient_title", targetDispNick) : t("action_chat_with_author_title", authorNick);
      el.btnChatWithAuthor.innerHTML = `<span class="btn-action-icon">💬</span><span class="btn-action-label">${chatLabel}</span>`;
      el.btnChatWithAuthor.title = chatTitle;
    }
  }

  if (el.btnDirectCall) {
    if (isOwnMsg && isBroadcast) {
      el.btnDirectCall.style.display = "none";
    } else {
      el.btnDirectCall.style.display = "";
      const targetDispNick = isOwnMsg ? resolveNick(message.to_pk || message.to, message.to) : authorNick;
      const callLabel = isOwnMsg ? t("action_call_with_format", targetDispNick) : t("action_call_author");
      const callTitle = isOwnMsg ? t("action_call_recipient_title", targetDispNick) : t("action_call_author_title", authorNick);
      el.btnDirectCall.innerHTML = `<span class="btn-action-icon">📞</span><span class="btn-action-label">${callLabel}</span>`;
      el.btnDirectCall.title = callTitle;
    }
  }

  // Pin/Unpin message in area
  if (el.btnPinMsg) {
    if (state.isAreaModerator && !isNetmail && state.currentArea !== "NETMAIL") {
      el.btnPinMsg.classList.remove("hidden");
      const isPinned = !!message.is_pinned;
      const pinKey = isPinned ? "action_unpin" : "action_pin";
      const pinTitleKey = isPinned ? "action_unpin_title" : "action_pin_title";
      const icon = isPinned ? "📍" : "📌";
      el.btnPinMsg.innerHTML = `<span class="btn-action-icon">${icon}</span><span class="btn-action-label" data-i18n="${pinKey}">${t(pinKey)}</span>`;
      el.btnPinMsg.title = t(pinTitleKey);
      el.btnPinMsg.setAttribute("data-i18n-title", pinTitleKey);
      if (isPinned) {
        el.btnPinMsg.classList.add("btn-action-pinned");
      } else {
        el.btnPinMsg.classList.remove("btn-action-pinned");
      }
    } else {
      el.btnPinMsg.classList.add("hidden");
    }
  }

  // Update Kill-list & Moderation buttons
  if (el.btnBlockAuthor) {
    const isBlocked = state.blockedPKs && message.from_pk && state.blockedPKs[message.from_pk.toLowerCase()];
    const blockKey = isBlocked ? "action_unblock" : "action_block";
    const blockTitleKey = isBlocked ? "action_unblock_title" : "action_block_title";
    const icon = isBlocked ? "✓" : "🚫";
    el.btnBlockAuthor.innerHTML = `<span class="btn-action-icon">${icon}</span><span class="btn-action-label" data-i18n="${blockKey}">${t(blockKey)}</span>`;
    el.btnBlockAuthor.title = t(blockTitleKey);
    el.btnBlockAuthor.setAttribute("data-i18n-title", blockTitleKey);
    if (isBlocked) {
      el.btnBlockAuthor.classList.add("btn-action-unblock");
    } else {
      el.btnBlockAuthor.classList.remove("btn-action-unblock");
    }
  }

  if (el.btnModBan) {
    if (state.isAreaModerator && !message.is_e2e) {
      el.btnModBan.classList.remove("hidden");
    } else {
      el.btnModBan.classList.add("hidden");
    }
  }

  const isAuthor = (state.myPubKey && message.from_pk && state.myPubKey.toLowerCase() === message.from_pk.toLowerCase());
  const canDelete = message.can_delete || isAuthor || state.isAreaModerator || isNetmail;

  if (el.btnDeleteMsg) {
    if (canDelete) {
      el.btnDeleteMsg.classList.remove("hidden");
    } else {
      el.btnDeleteMsg.classList.add("hidden");
    }
  }

  if (el.btnDeleteBranch) {
    if (canDelete) {
      el.btnDeleteBranch.classList.remove("hidden");
    } else {
      el.btnDeleteBranch.classList.add("hidden");
    }
  }

  // Body with quote styling and raw newline preservation
  const allowSecretInviteInReader = Boolean(isNetmail || message.is_e2e);
  el.readerBody.innerHTML = formatMessageBody(message.body, allowSecretInviteInReader);
  if (allowSecretInviteInReader) {
    bindSecretNetworkJoinButtons(el.readerBody);
  }

  function isImageAttachment(name, url) {
    if (url && (/^data:image\/(png|jpeg|jpg|gif|webp);base64,/i.test(url) || /\.(png|jpe?g|gif|webp)$/i.test(url.split("?")[0]))) {
      return true;
    }
    if (name && /\.(png|jpe?g|gif|webp)$/i.test(name)) {
      return true;
    }
    return false;
  }

  const isImg = isImageAttachment(message.attachment_name, message.image_url);

  // Image Thumbnail Preview (ONLY for actual images)
  if (message.image_url && isImg) {
    el.imgThumbnailContainer.classList.remove("hidden");
    el.imgThumbnailImg.src = message.image_url;
    el.imgThumbnailCaption.innerText = message.attachment_name || t("image_thumbnail_caption");
  } else {
    el.imgThumbnailContainer.classList.add("hidden");
    el.imgThumbnailImg.src = "";
  }

  // Auto-detect attached file/media from message body if not explicitly set
  if (!message.attachment_name && message.body) {
    let mMatch = message.body.match(/🎬 Video:\s*([^\n\(]+)(?:\s*\(([^\)]+)\))?/);
    if (mMatch) {
      message.attachment_name = mMatch[1].trim();
      if (mMatch[2]) message.attachment_size = mMatch[2].trim();
      message.has_attachment = true;
      message.is_video = true;
    } else if ((mMatch = message.body.match(/🎵 Audio:\s*([^\n\(]+)(?:\s*\(([^\)]+)\))?/))) {
      message.attachment_name = mMatch[1].trim();
      if (mMatch[2]) message.attachment_size = mMatch[2].trim();
      message.has_attachment = true;
      message.is_audio = true;
    } else if ((mMatch = message.body.match(/📁 File:\s*([^\n\(]+)(?:\s*\(([^\)]+)\))?/))) {
      message.attachment_name = mMatch[1].trim();
      if (mMatch[2]) message.attachment_size = mMatch[2].trim();
      message.has_attachment = true;
    }
  }

  // Media Player (NIP-94 Tor E2E Encrypted Video/Audio/Doc & P2P Files)
  const mediaContainer = document.getElementById("media-player-container");
  const mediaTitle = document.getElementById("media-player-title");
  const mediaVideo = document.getElementById("media-video-player");
  const mediaAudio = document.getElementById("media-audio-player");
  const mediaStatus = document.getElementById("media-player-status");
  const btnDownloadTorMedia = document.getElementById("btn-download-tor-media");
  const btnRevealTorMedia = document.getElementById("btn-reveal-tor-media");
  const dlProgressWrap = document.getElementById("media-download-progress-wrap");
  const dlStatusLabel = document.getElementById("media-download-status-label");
  const dlPercentLabel = document.getElementById("media-download-percent");
  const dlBarFill = document.getElementById("media-download-bar-fill");

  if (mediaContainer) {
    const med = message.media_attachment;
    const isVideo = (med && med.is_video) || message.is_video || (message.attachment_name && /\.(mp4|webm|mov|mkv|avi|m4v)$/i.test(message.attachment_name));
    const isAudio = (med && med.is_audio) || message.is_audio || (message.attachment_name && /\.(mp3|ogg|opus|wav|m4a|flac)$/i.test(message.attachment_name));
    const hasMedia = Boolean(med || isVideo || isAudio || (message.has_attachment && !isImg) || (message.attachment_name && !isImg));

    if (hasMedia) {
      mediaContainer.classList.remove("hidden");
      if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
      updateMediaAttachmentUI();

      if (message.attachment_path) {
        if (btnDownloadTorMedia) {
          btnDownloadTorMedia.disabled = false;
          btnDownloadTorMedia.innerText = isVideo ? t("media_play") : t("media_open_file");
          btnDownloadTorMedia.onclick = async () => {
            const orig = btnDownloadTorMedia.innerText;
            btnDownloadTorMedia.innerText = isVideo ? t("media_opening_player") : t("media_opening_file");
            await callGo("goOpenFile", message.attachment_path);
            setTimeout(() => { btnDownloadTorMedia.innerText = orig; }, 1200);
          };
        }
        if (btnRevealTorMedia) {
          btnRevealTorMedia.classList.remove("hidden");
          btnRevealTorMedia.onclick = () => {
            callGo("goShowInFolder", message.attachment_path);
          };
        }
        if (mediaStatus) mediaStatus.innerText = isVideo
          ? t("media_ready_video", message.attachment_path)
          : t("media_ready_file", message.attachment_path);
        loadAndPlayMedia(message.attachment_path, isVideo, isAudio, mediaVideo, mediaAudio);
      } else {
        if (btnRevealTorMedia) btnRevealTorMedia.classList.add("hidden");
        if (btnDownloadTorMedia) {
          btnDownloadTorMedia.disabled = false;
          btnDownloadTorMedia.innerText = isVideo ? t("media_download_video") : t("media_download_file");
          btnDownloadTorMedia.onclick = async () => {
            btnDownloadTorMedia.disabled = true;
            btnDownloadTorMedia.innerText = t("media_downloading_progress");
            if (mediaStatus) mediaStatus.innerText = t("media_downloading_status", "0%");
            if (dlProgressWrap) {
              dlProgressWrap.classList.remove("hidden");
              if (dlStatusLabel) dlStatusLabel.innerText = t("media_loading");
              if (dlPercentLabel) dlPercentLabel.innerText = "0%";
              if (dlBarFill) dlBarFill.style.width = "0%";
            }

            // Start polling transfer progress
            let progressTimer = setInterval(async () => {
              try {
                const info = await callGo("goGetAppInfo");
                if (info && info.active_transfer) {
                  const tr = info.active_transfer;
                  const pct = Math.min(100, Math.max(0, Math.round(tr.percent || 0)));
                  const speedStr = tr.speed_bytes_sec > 0 ? (formatFileSize(tr.speed_bytes_sec) + "/s") : "";
                  if (dlPercentLabel) dlPercentLabel.innerText = `${pct}%`;
                  if (dlBarFill) dlBarFill.style.width = `${pct}%`;
                  if (dlStatusLabel) {
                    dlStatusLabel.innerText = speedStr ? `${t("media_loading")} ${speedStr}...` : t("media_loading");
                  }
                  if (mediaStatus) {
                    mediaStatus.innerText = t("media_downloading_status", `${pct}%${speedStr ? " · " + speedStr : ""}`);
                  }

                  if (tr.is_complete || tr.percent >= 100) {
                    clearInterval(progressTimer);
                    const savedPath = tr.saved_path;
                    if (savedPath) {
                      message.attachment_path = savedPath;
                    }
                    if (dlPercentLabel) dlPercentLabel.innerText = "100%";
                    if (dlBarFill) dlBarFill.style.width = "100%";
                    setTimeout(() => { if (dlProgressWrap) dlProgressWrap.classList.add("hidden"); }, 600);
                    btnDownloadTorMedia.disabled = false;
                    btnDownloadTorMedia.innerText = isVideo ? t("media_play") : t("media_open_file");
                    btnDownloadTorMedia.onclick = async () => {
                      const orig = btnDownloadTorMedia.innerText;
                      btnDownloadTorMedia.innerText = isVideo ? t("media_opening_player") : t("media_opening_file");
                      await callGo("goOpenFile", savedPath || message.attachment_path);
                      setTimeout(() => { btnDownloadTorMedia.innerText = orig; }, 1200);
                    };
                    if (btnRevealTorMedia) {
                      btnRevealTorMedia.classList.remove("hidden");
                      btnRevealTorMedia.onclick = () => {
                        callGo("goShowInFolder", savedPath || message.attachment_path);
                      };
                    }
                    if (mediaStatus) mediaStatus.innerText = isVideo
                      ? t("media_ready_video", savedPath || message.attachment_path)
                      : t("media_ready_file", savedPath || message.attachment_path);
                    loadAndPlayMedia(savedPath || message.attachment_path, isVideo, isAudio, mediaVideo, mediaAudio);
                  } else if (tr.is_error) {
                    clearInterval(progressTimer);
                    if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
                    btnDownloadTorMedia.disabled = false;
                    btnDownloadTorMedia.innerText = isVideo ? t("media_download_video") : t("media_download_file");
                    const errText = tr.error_msg || "Failed";
                    const mediaURL = (med && med.url) || message.image_url;
                    if (mediaURL && errText.indexOf("MEDIA_SIZE_CONFIRMATION_REQUIRED") !== -1) {
                      if (window.confirm("This encrypted file exceeds the default whole-file decryption limit and may use significant memory. Download and decrypt anyway?")) {
                        btnDownloadTorMedia.disabled = true;
                        if (mediaStatus) mediaStatus.innerText = t("media_downloading_progress");
                        callGo("goDownloadAndDecryptMediaConfirmed", mediaURL, true, true);
                        return;
                      }
                    }
                    if (mediaStatus) mediaStatus.innerText = t("media_download_error", errText);
                  }
                }
              } catch (_) {}
            }, 150);

            try {
              let res = await callGo("goSaveAttachment", message.id);
              if (!res || !res.ok) {
                const mediaURL = (med && med.url) || message.image_url;
                if (mediaURL) {
                  res = await callGo("goDownloadAndDecryptMedia", mediaURL, true);
                }
              }

              if (res && res.ok) {
                if (res.in_progress) {
                  if (mediaStatus) mediaStatus.innerText = res.message || t("media_downloading_progress");
                } else if (res.path) {
                  clearInterval(progressTimer);
                  message.attachment_path = res.path;
                  if (dlPercentLabel) dlPercentLabel.innerText = "100%";
                  if (dlBarFill) dlBarFill.style.width = "100%";
                  setTimeout(() => { if (dlProgressWrap) dlProgressWrap.classList.add("hidden"); }, 600);
                  btnDownloadTorMedia.disabled = false;
                  btnDownloadTorMedia.innerText = isVideo ? t("media_play") : t("media_open_file");
                  btnDownloadTorMedia.onclick = async () => {
                    const orig = btnDownloadTorMedia.innerText;
                    btnDownloadTorMedia.innerText = isVideo ? t("media_opening_player") : t("media_opening_file");
                    await callGo("goOpenFile", res.path);
                    setTimeout(() => { btnDownloadTorMedia.innerText = orig; }, 1200);
                  };
                  if (btnRevealTorMedia) {
                    btnRevealTorMedia.classList.remove("hidden");
                    btnRevealTorMedia.onclick = () => {
                      callGo("goShowInFolder", res.path);
                    };
                  }
                  if (mediaStatus) mediaStatus.innerText = isVideo
                    ? t("media_ready_video", res.path)
                    : t("media_ready_file", res.path);
                  loadAndPlayMedia(res.path, isVideo, isAudio, mediaVideo, mediaAudio);
                }
              } else {
                clearInterval(progressTimer);
                if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
                btnDownloadTorMedia.disabled = false;
                btnDownloadTorMedia.innerText = isVideo ? t("media_download_video") : t("media_download_file");
                if (mediaStatus) mediaStatus.innerText = t("media_download_error", (res && res.error) || (res && res.message) || "Failed");
              }
            } catch (e) {
              clearInterval(progressTimer);
              if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
              btnDownloadTorMedia.disabled = false;
              btnDownloadTorMedia.innerText = isVideo ? t("media_download_video") : t("media_download_file");
              if (mediaStatus) mediaStatus.innerText = t("media_download_error", e.message);
            }
          };
        }
      }
    } else {
      mediaContainer.classList.add("hidden");
      if (dlProgressWrap) dlProgressWrap.classList.add("hidden");
      if (btnRevealTorMedia) btnRevealTorMedia.classList.add("hidden");
      if (mediaVideo) {
        mediaVideo.pause();
        mediaVideo.style.display = "none";
        if (mediaVideo._currentBlobUrl) {
          URL.revokeObjectURL(mediaVideo._currentBlobUrl);
          mediaVideo._currentBlobUrl = null;
        }
        mediaVideo.src = "";
      }
      if (mediaAudio) {
        mediaAudio.pause();
        mediaAudio.style.display = "none";
        if (mediaAudio._currentBlobUrl) {
          URL.revokeObjectURL(mediaAudio._currentBlobUrl);
          mediaAudio._currentBlobUrl = null;
        }
        mediaAudio.src = "";
      }
    }
  }

  // Hide duplicate attachment card (all attachments are cleanly rendered via mediaContainer)
  if (el.attachmentCard) {
    el.attachmentCard.classList.add("hidden");
  }
}

function normalizeNewlines(text) {
  if (!text) return "";
  return text
    .replace(/\r\n/g, "\n")
    .replace(/\r/g, "\n")
    .replace(/\u00a0/g, " ");
}

function linkifyText(text) {
  if (!text) return "";
  const safe = escapeHtml(text);
  const urlRegex = /(https?:\/\/[^\s<>"'\)]+)/gi;
  return safe.replace(urlRegex, (matched) => {
    let url = matched;
    let suffix = "";
    while (url.length > 0 && [".", ",", ";", ":", "!", "?", ")"].includes(url.slice(-1))) {
      suffix = url.slice(-1) + suffix;
      url = url.slice(0, -1);
    }
    if (url.endsWith("&gt;")) {
      suffix = "&gt;" + suffix;
      url = url.slice(0, -4);
    }
    if (url.endsWith("&quot;")) {
      suffix = "&quot;" + suffix;
      url = url.slice(0, -6);
    }
    const targetUrl = url.replace(/&amp;/g, "&");
    return `<a href="javascript:void(0)" class="msg-link" data-url="${escapeHtml(targetUrl)}" title="${(window.i18n && window.i18n.t('ext_link_title')) || 'External link'}: ${escapeHtml(targetUrl)}">${url}</a>${suffix}`;
  });
}

function formatSecretNetworkCards(text, allowSecretInvite) {
  if (!text) return "";
  const secretRegex = /(?:voq|ngold):\/\/secret-net(?:\?[^\s<>"'\)\]]*)?/gi;
  const groupRegex = /(?:voq|ngold):\/\/secret-group(?:\?[^\s<>"'\)\]]*)?/gi;
  if (!allowSecretInvite) {
    return text
      .replace(secretRegex, () => "[secret-net invite hidden in public feed]")
      .replace(groupRegex, () => "[secret-group invite hidden in public feed]");
  }
  const cards = [];
  let cleaned = text.replace(secretRegex, (rawUri) => {
    try {
      const qIdx = rawUri.indexOf("?");
      const params = new URLSearchParams(qIdx >= 0 ? rawUri.slice(qIdx + 1) : "");
      const name = (params.get("name") || "Secret Network").trim();
      const key = (params.get("key") || "").trim();
      if (!key) return rawUri;
      cards.push(
        `<div class="secret-net-invite-card" style="margin-top:6px;padding:8px 10px;border:1px solid rgba(245,158,11,0.4);border-radius:8px;background:rgba(245,158,11,0.08);display:flex;align-items:center;justify-content:space-between;gap:8px;">` +
        `<div style="min-width:0;"><div style="font-weight:600;color:var(--gold-primary);">🔒 ${escapeHtml(name)}</div><div style="font-size:11px;color:var(--text-muted);overflow:hidden;text-overflow:ellipsis;">${escapeHtml(key.slice(0, 12))}…</div></div>` +
        `<button type="button" class="btn btn-primary btn-xs btn-join-secret-net" data-secret-uri="${escapeHtml(rawUri)}">Join</button>` +
        `</div>`
      );
      return "";
    } catch (e) {
      return rawUri;
    }
  });
  cleaned = cleaned.replace(groupRegex, (rawUri) => {
    try {
      const qIdx = rawUri.indexOf("?");
      const params = new URLSearchParams(qIdx >= 0 ? rawUri.slice(qIdx + 1) : "");
      const groupId = (params.get("id") || "").trim();
      const title = (params.get("title") || "Secret Group").trim();
      if (!groupId) return rawUri;
      const openLabel = (typeof t === "function" && t("btn_open") !== "btn_open") ? t("btn_open") : "Open";
      cards.push(
        `<div class="secret-group-invite-card" style="margin-top:6px;padding:8px 10px;border:1px solid rgba(56,189,248,0.45);border-radius:8px;background:rgba(56,189,248,0.08);display:flex;align-items:center;justify-content:space-between;gap:8px;">` +
        `<div style="min-width:0;"><div style="font-weight:600;color:var(--gold-primary);">👥 ${escapeHtml(title)}</div><div style="font-size:11px;color:var(--text-muted);overflow:hidden;text-overflow:ellipsis;">🔐 Secret Group</div></div>` +
        `<button type="button" class="btn btn-primary btn-xs btn-open-secret-group" data-group-id="${escapeHtml(groupId)}">${escapeHtml(openLabel)}</button>` +
        `</div>`
      );
      return "";
    } catch (e) {
      return rawUri;
    }
  });
  return { cleaned, cardsHtml: cards.join("") };
}

function bindSecretNetworkJoinButtons(container) {
  if (!container) return;
  container.querySelectorAll(".btn-join-secret-net").forEach(btn => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const secretUri = btn.getAttribute("data-secret-uri");
      if (!secretUri) return;
      btn.disabled = true;
      const res = await callGo("goJoinSecretNetworkFromLink", secretUri);
      btn.disabled = false;
      if (res && res.ok) {
        state.networkKey = res.key;
        if (typeof syncStateWithBackend === "function") await syncStateWithBackend();
        if (typeof showToast === "function") showToast(`🔒 Joined ${res.name}`, "success");
      } else {
        alert("Connection error: " + (res ? res.error : "Unknown"));
      }
    });
  });
  container.querySelectorAll(".btn-open-secret-group").forEach(btn => {
    btn.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      const groupId = btn.getAttribute("data-group-id");
      if (!groupId) return;
      btn.disabled = true;
      try {
        if (typeof syncSecretGroups === "function") {
          await syncSecretGroups();
        }
        if (typeof openSecretGroupChat === "function") {
          await openSecretGroupChat(groupId);
        }
      } finally {
        btn.disabled = false;
      }
    });
  });
}

async function openDmSecretInviteModal() {
  if (!el.modalDmSecretInvite || !el.dmSecretInviteList || chatState.chatType !== "e2e" || !chatState.target) {
    return;
  }
  el.dmSecretInviteList.innerHTML = `<div class="text-muted" style="font-size:12px;">Loading networks...</div>`;
  el.modalDmSecretInvite.classList.remove("hidden");

  const nets = await callGo("goGetNetworks");
  const secretNets = (Array.isArray(nets) ? nets : []).filter(n => {
    const key = (typeof n === "string" ? n : (n && n.key ? n.key : "")).trim();
    if (!key) return false;
    const upper = key.toUpperCase();
    return upper !== "BBS" && upper !== "V33RLEVOX" && upper !== "VOQ";
  });

  if (secretNets.length === 0) {
    el.dmSecretInviteList.innerHTML = `<div class="text-muted" style="font-size:13px;">No saved secret networks. Create or join a secret network in Network Settings first.</div>`;
    return;
  }

  el.dmSecretInviteList.innerHTML = "";
  secretNets.forEach(n => {
    const netName = (typeof n === "string" ? n : (n.name || "Secret Network")).trim() || "Secret Network";
    const netKey = (typeof n === "string" ? n : (n.key || "")).trim();
    const item = document.createElement("button");
    item.type = "button";
    item.className = "btn btn-secondary";
    item.style.cssText = "display:flex;align-items:center;justify-content:space-between;width:100%;text-align:left;padding:10px 12px;";
    item.innerHTML = `<span style="font-weight:600;color:var(--gold-primary);">🔒 ${escapeHtml(netName)}</span><span style="font-size:11px;color:var(--text-muted);">${escapeHtml(netKey.slice(0, 12))}…</span>`;
    item.addEventListener("click", async () => {
      item.disabled = true;
      const res = await callGo("goBuildSecretNetworkInvite", netName, netKey);
      item.disabled = false;
      if (!res || !res.ok || !res.uri) {
        alert("Error: " + (res ? res.error : "Failed to create invitation"));
        return;
      }
      el.modalDmSecretInvite.classList.add("hidden");
      const sendRes = await callGo("goSendChatMessage", "e2e", chatState.target, res.uri, "");
      if (sendRes && sendRes.ok) {
        CyberSoundFX.playSent();
        showToast(`🔒 Invitation to \"${netName}\" sent`, "success");
        await loadChatHistory(true);
      } else {
        showToast("❌ Failed to send invitation: " + (sendRes ? sendRes.error : "Unknown"));
      }
    });
    el.dmSecretInviteList.appendChild(item);
  });
}

function formatMessageBody(body, allowSecretInvite = false) {
  if (!body) return "";
  let text = body;
  if (typeof text === "string" && text.trim().startsWith("{") && text.includes('"p2p_chat"')) {
    try {
      const parsed = JSON.parse(text.trim());
      if (parsed && typeof parsed.text === "string" && parsed.text) {
        text = parsed.text;
      }
    } catch (e) {}
  }
  let cardsHtml = "";
  const secretRes = formatSecretNetworkCards(text, allowSecretInvite);
  if (typeof secretRes === "string") {
    text = secretRes;
  } else {
    text = secretRes.cleaned;
    cardsHtml = secretRes.cardsHtml;
  }
  const clean = normalizeNewlines(text);
  const lines = clean.split("\n");
  const parts = lines.map(line => {
    const trimmed = line.trim();
    if (trimmed.startsWith(">>>")) {
      return `<span class="quote-line quote-level-3">${linkifyText(line)}</span>`;
    } else if (trimmed.startsWith(">>")) {
      return `<span class="quote-line quote-level-2">${linkifyText(line)}</span>`;
    } else if (trimmed.startsWith(">")) {
      return `<span class="quote-line quote-level-1">${linkifyText(line)}</span>`;
    } else if (trimmed.startsWith("---") || trimmed.startsWith(" * Origin") || trimmed.startsWith("... ")) {
      return `<span class="tagline-line">${linkifyText(line)}</span>`;
    }
    return linkifyText(line);
  });
  return parts.join("\n") + cardsHtml;
}

function escapeHtml(text) {
  if (text == null) return "";
  const map = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#039;', '`': '&#96;' };
  return String(text).replace(/[&<>"'`]/g, m => map[m]);
}

function isSelfOrBroadcastNick(pk, nick) {
  const cleanPK = (pk || "").trim().toLowerCase();
  const myPK = (state.myPubKey || "").trim().toLowerCase();
  const myNpub = (state.myNpub || "").trim().toLowerCase();
  if (cleanPK && ((myPK && cleanPK === myPK) || (myNpub && cleanPK === myNpub))) return true;
  const cleanNick = (nick || "").trim().toLowerCase();
  if (cleanNick === "all" ||  cleanNick === "you") return true;
  if (!cleanPK && state.myNickname && cleanNick && cleanNick === state.myNickname.trim().toLowerCase()) return true;
  return false;
}

async function isKnownPeerAsync(pk) {
  const cleanPK = (pk || "").trim().toLowerCase();
  if (!cleanPK) return false;
  if (state.contacts && Array.isArray(state.contacts)) {
    const inContacts = state.contacts.some(c => {
      const cpk = (c.pubkey || "").trim().toLowerCase();
      const cnpub = (c.npub || "").trim().toLowerCase();
      return cpk === cleanPK || (cnpub && cnpub === cleanPK);
    });
    if (inContacts) return true;
  }
  try {
    if (typeof window.goIsContactOrHasChat === "function") {
      return (await callGo("goIsContactOrHasChat", cleanPK)) === true;
    }
  } catch (_) {}
  return false;
}

function openUserInfoModal(pk, nick) {
  const modal = document.getElementById("modal-user-info");
  const titleEl = document.getElementById("user-info-title");
  const btnChat = document.getElementById("user-info-btn-chat");
  const btnAdd = document.getElementById("user-info-btn-add");
  const btnShare = document.getElementById("user-info-btn-share");
  const btnClose = document.getElementById("user-info-btn-close");
  if (!modal) return;

  const dispNick = nick || pk || "User";
  if (titleEl) titleEl.innerText = `👤 ${dispNick}`;

  const close = () => modal.classList.add("hidden");
  if (btnClose) btnClose.onclick = close;
  modal.onclick = (ev) => { if (ev.target === modal) close(); };

  if (btnChat) {
    btnChat.onclick = () => {
      close();
      openChatModal("e2e", pk || dispNick);
    };
  }
  if (btnAdd) {
    btnAdd.onclick = async () => {
      try {
        await callGo("goAddContact", dispNick, pk || "");
        if (typeof showToast === "function") showToast(t("contact_added_toast") || "Contact added", "success");
        close();
      } catch (e) {
        if (typeof showToast === "function") showToast(String(e), "error");
      }
    };
  }
  if (btnShare) {
    btnShare.onclick = (e) => {
      const cleanUserTarget = (pk || "")
        .replace(/^(voq|ngold|nostr):(\/\/)?/i, "")
        .replace(/^user\//i, "")
        .split("?")[0]
        .trim();
      if (cleanUserTarget && typeof window.voqShareDeepLink === "function") {
        window.voqShareDeepLink("user", cleanUserTarget, dispNick, !(e && e.altKey));
      }
    };
  }
  modal.classList.remove("hidden");
}

async function handleUserNickClick(pk, nick, context = "public") {
  if (isSelfOrBroadcastNick(pk, nick)) return;
  const targetPK = (pk || "").trim();
  if (!targetPK) return;
  const known = await isKnownPeerAsync(targetPK);
  if (known) {
    openChatModal("e2e", targetPK);
    return;
  }
  if (context === "secret_group") {
    return; // Never expose link or pubkey for unknown participants in secret groups
  }
  openUserInfoModal(targetPK, nick);
}

function copyToClipboard(text, successMsg) {
  if (!text) return;
  let copied = false;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).catch(() => {
        fallbackCopyTextToClipboard(text);
      });
      copied = true;
    } else {
      copied = fallbackCopyTextToClipboard(text);
    }
  } catch (e) {
    copied = fallbackCopyTextToClipboard(text);
  }
  showToast(successMsg || "Key copied to clipboard");
}

function fallbackCopyTextToClipboard(text) {
  const textArea = document.createElement("textarea");
  textArea.value = text;
  textArea.style.position = "fixed";
  textArea.style.top = "-9999px";
  textArea.style.left = "-9999px";
  textArea.setAttribute("readonly", "");
  document.body.appendChild(textArea);
  textArea.focus();
  textArea.select();
  let successful = false;
  try {
    successful = document.execCommand('copy');
  } catch (err) {
    successful = false;
  }
  document.body.removeChild(textArea);
  return successful;
}

function showToast(text, duration = 2200) {
  if (window.i18n && typeof window.i18n.t === "function") {
    const translated = window.i18n.t(text);
    if (translated) text = translated;
  }
  let toastContainer = document.getElementById("toast-container");
  if (!toastContainer) {
    toastContainer = document.createElement("div");
    toastContainer.id = "toast-container";
    toastContainer.className = "toast-container";
    document.body.appendChild(toastContainer);
  }
  const toast = document.createElement("div");
  toast.className = "toast-notification";
  toast.innerHTML = `<span>📋</span> <span>${escapeHtml(text)}</span>`;
  toastContainer.appendChild(toast);
  setTimeout(() => {
    toast.classList.add("show");
  }, 10);
  setTimeout(() => {
    toast.classList.remove("show");
    setTimeout(() => {
      if (toast.parentNode) toast.parentNode.removeChild(toast);
    }, 300);
  }, duration);
}

function isHexSnippet(s, pk) {
  if (!s) return false;
  const clean = s.trim().toLowerCase();
  if (clean.length === 64 && /^[0-9a-f]{64}$/i.test(clean)) return true;
  if (clean.startsWith("npub1")) return true;
  if (pk && pk.toLowerCase().startsWith(clean) && clean.length <= 16) return true;
  if (/^[0-9a-f]{8,16}$/i.test(clean)) return true;
  return false;
}

function resolveNick(pk, fallback) {
  if (!pk) return fallback || "";
  const cleanPK = pk.toLowerCase().trim();
  if (state.myPubKey && cleanPK === state.myPubKey.toLowerCase()) {
    return state.myNick || "You";
  }
  if (state.contacts && Array.isArray(state.contacts)) {
    const found = state.contacts.find(c => c.pubkey && c.pubkey.toLowerCase() === cleanPK);
    if (found && found.nick && !isHexSnippet(found.nick, cleanPK)) {
      let n = found.nick.trim();
      const idx = n.indexOf(" (");
      let base = (idx > 0 && n.endsWith(")")) ? n.substring(0, idx).trim() : n;

      // Check if another contact shares the same base nick
      const hasCollision = state.contacts.some(c => {
        if (!c.pubkey || c.pubkey.toLowerCase() === cleanPK) return false;
        let otherNick = (c.nick || "").trim();
        const otherIdx = otherNick.indexOf(" (");
        let otherBase = (otherIdx > 0 && otherNick.endsWith(")")) ? otherNick.substring(0, otherIdx).trim() : otherNick;
        return otherBase.toLowerCase() === base.toLowerCase();
      });

      if (hasCollision) {
        if (idx > 0 && n.endsWith(")")) {
          return n;
        }
        return `${base} (${cleanPK.substring(0, 6)})`;
      }
      return base;
    }
  }
  if (fallback && !isHexSnippet(fallback, cleanPK)) {
    return fallback;
  }
  if (cleanPK.startsWith("npub1")) {
    return cleanPK.substring(0, 10) + "…";
  }
  if (cleanPK.length >= 8) {
    return cleanPK.substring(0, 8);
  }
  return cleanPK;
}

function updateChatPrivacyButtonsUI(giftWrap, burnOnRead, ephemeral) {
  state.giftWrap = true;
  if (burnOnRead !== undefined) state.burnOnRead = Boolean(burnOnRead);
  if (ephemeral !== undefined) state.ephemeralP2P = Boolean(ephemeral);

  const eph = Boolean(state.ephemeralP2P);
  const burn = Boolean(state.burnOnRead);

  // 1. Chat Modal privacy pills
  if (el.chatValEphemeral) el.chatValEphemeral.innerText = eph ? "ON" : "OFF";
  if (el.chatValBurn) el.chatValBurn.innerText = burn ? "ON" : "OFF";

  if (el.chatToggleEphemeral) el.chatToggleEphemeral.classList.toggle("active-eph", eph);
  if (el.chatToggleBurn) el.chatToggleBurn.classList.toggle("active-burn", burn);

  // 2. Compose Modal privacy pills
  if (el.composeValEphemeral) el.composeValEphemeral.innerText = eph ? "ON" : "OFF";
  if (el.composeValBurn) el.composeValBurn.innerText = burn ? "ON" : "OFF";

  if (el.btnComposeEphemeral) el.btnComposeEphemeral.classList.toggle("active-eph", eph);
  if (el.btnComposeBurn) el.btnComposeBurn.classList.toggle("active-burn", burn);
}

async function setPrivacyOptions(giftWrap, burnOnRead, ephemeral) {
  const res = await callGo("goSetPrivacyOptions", giftWrap, burnOnRead, ephemeral);
  if (res && res.ok) {
    updateChatPrivacyButtonsUI(res.gift_wrap, res.burn_on_read, res.ephemeral_p2p);
  } else {
    updateChatPrivacyButtonsUI(giftWrap, burnOnRead, ephemeral);
  }
}

// ================= Live Chat Logic (E2E & Group Chat) =================
let chatState = {
  active: false,
  chatType: "group", // "group" or "e2e"
  target: "",
  targetPK: "",
  attachPath: "",
  pollTimer: null,
  lastMsgCount: 0,
  lastSig: "",
  returnTo: null
};

async function openChatModal(chatType, target) {
  if (!el.modalChat) return;
  if (state.stageMode === "sg" && typeof sgState !== "undefined" && sgState.activeGroupId) {
    chatState.returnTo = { mode: "sg", groupId: sgState.activeGroupId };
  } else if (state.stageMode && state.stageMode !== "dm") {
    chatState.returnTo = { mode: state.stageMode };
  } else if (!chatState.returnTo) {
    chatState.returnTo = { mode: "conference" };
  }

  chatState.active = true;
  chatState.chatType = chatType;
  chatState.target = target;
  chatState.attachPath = "";
  chatState.lastMsgCount = 0;
  chatState.lastSig = "";
  fmState.target = "chat";
  cameraState.target = "chat";

  const chatBackBtn = document.getElementById("chat-btn-back");
  if (chatBackBtn) {
    chatBackBtn.onclick = () => {
      const ret = chatState.returnTo;
      chatState.returnTo = null;
      closeChatModal();
      if (ret && ret.mode === "sg" && ret.groupId) {
        openSecretGroupChat(ret.groupId);
      } else if (typeof setStageMode === "function") {
        setStageMode("conference");
      }
    };
  }

  if (typeof setStageMode === "function") setStageMode("dm");
  document.querySelectorAll(".modal-overlay:not(.hidden)").forEach((m) => {
    m.classList.add("hidden");
  });

  if (el.chatAttachBadge) el.chatAttachBadge.classList.add("hidden");
  if (el.chatInputText) {
    el.chatInputText.value = "";
    adjustChatInputHeight();
  }
  if (el.chatMessagesContainer) {
    el.chatMessagesContainer.innerHTML = `<div class="empty-state">${t("chat_loading_messages")}</div>`;
  }

  el.modalChat.classList.remove("hidden");
  if (el.chatPrivacyBarBottom) el.chatPrivacyBarBottom.classList.add("hidden");
  const privWrap = document.getElementById("chat-privacy-popover-wrap");

  if (chatType === "e2e") {
    if (privWrap) privWrap.classList.remove("hidden");
    const pOpts = await callGo("goGetPrivacyOptions");
    if (pOpts && pOpts.ok) {
      updateChatPrivacyButtonsUI(pOpts.gift_wrap, pOpts.burn_on_read, pOpts.ephemeral_p2p);
    } else {
      const info = await callGo("goGetAppInfo");
      if (info) {
        updateChatPrivacyButtonsUI(!!info.gift_wrap, !!info.burn_on_read, !!info.ephemeral_p2p);
      }
    }
    if (el.chatBtnCall) {
      el.chatBtnCall.classList.remove("hidden");
      el.chatBtnCall.onclick = () => openCallDialog(chatState.target, chatState.targetPK);
    }
    if (el.chatBtnResetRatchet) el.chatBtnResetRatchet.classList.remove("hidden");
    if (el.chatBtnClear) el.chatBtnClear.classList.remove("hidden");
    if (el.chatBtnSecretInvite) el.chatBtnSecretInvite.classList.remove("hidden");
  } else {
    if (privWrap) privWrap.classList.add("hidden");
    if (el.chatBtnCall) el.chatBtnCall.classList.add("hidden");
    if (el.chatBtnResetRatchet) el.chatBtnResetRatchet.classList.add("hidden");
    if (el.chatBtnClear) el.chatBtnClear.classList.add("hidden");
    if (el.chatBtnSecretInvite) el.chatBtnSecretInvite.classList.add("hidden");
  }

  if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
  await loadChatHistory(true);

  if (chatState.pollTimer) clearInterval(chatState.pollTimer);
  chatState.pollTimer = setInterval(() => {
    if (chatState.active) {
      loadChatHistory(false);
    }
  }, 800);

  if (el.chatInputText) el.chatInputText.focus();
}

function closeChatModal() {
  chatState.active = false;
  chatState.target = "";
  chatState.targetPK = "";
  chatState.isLoading = false;
  fmState.target = "compose";
  cameraState.target = "compose";
  if (chatState.pollTimer) {
    clearInterval(chatState.pollTimer);
    chatState.pollTimer = null;
  }
  if (el.modalChat) el.modalChat.classList.add("hidden");
  callGo("goCloseChat");
}

async function loadChatHistory(forceScroll) {
  if (!chatState.active || chatState.isLoading) return;
  chatState.isLoading = true;
  try {
    const res = await callGo("goGetChatHistory", chatState.chatType, chatState.target);
  if (!res || !res.ok) {
    const errText = (res && (res.subtitle || res.error)) || "Failed to load chat";
    if (el.chatMessagesContainer) {
      el.chatMessagesContainer.innerHTML = `<div class="empty-state">Error: ${escapeHtml(res && res.error ? res.error : errText)}</div>`;
    }
    // Never leave the header on the initial "Loading..." placeholder.
    if (el.chatSubtitle) el.chatSubtitle.textContent = errText;
    if (el.chatTitle && res && res.title) el.chatTitle.innerText = res.title;
    return;
  }

  if (res.target_pk && chatState.chatType === "e2e") {
    chatState.targetPK = res.target_pk;
    chatState.target = res.target_pk;
    const targetNick = (res.target_nick && !isHexSnippet(res.target_nick, res.target_pk))
      ? res.target_nick
      : resolveNick(res.target_pk, res.target);
    if (el.chatTitle) el.chatTitle.innerText = `🔒 ${t("chat_e2e_private_title", targetNick)}`;
    const targetPKFull = res.target_npub || res.target_pk;
    const shortTgt = targetPKFull.startsWith("npub1")
      ? targetPKFull.substring(0, 10) + "…" + targetPKFull.substring(targetPKFull.length - 4)
      : targetPKFull.substring(0, 10) + "…";
    let onlineBadge = res.peer_online === "ONLINE"
      ? '🟢 <span style="color:#48bb78;font-weight:600;">ONLINE</span> • '
      : '';
    if (el.chatSubtitle) {
      const copyKeyTitle = t("chat_hdr_copy_key_title");
      el.chatSubtitle.innerHTML = `${onlineBadge}E2E NIP-04 • <button type="button" class="pubkey-pill" id="chat-hdr-pk-pill" title="${escapeHtml(copyKeyTitle)}\n${escapeHtml(targetPKFull)}">📋 ${escapeHtml(shortTgt)}</button>`;
      const hdrPill = document.getElementById("chat-hdr-pk-pill");
      if (hdrPill) {
        hdrPill.onclick = () => copyToClipboard(targetPKFull, t("chat_peer_key_copied", targetNick));
      }
    }
  } else {
    // Conference / Group / Topic chat
    const count = (res.messages || []).length;
    let titleStr = res.title || "";
    let subStr = res.subtitle || "";

    if (titleStr.includes("Conference chat:")) {
      const areaName = titleStr.replace(/^👥\s*Conference chat:\s*/, "").trim();
      titleStr = t("chat_conf_title_format", areaName);
    } else if (titleStr.includes("Topic chat:")) {
      const topicName = titleStr.replace(/^👥\s*Topic chat:\s*/, "").trim();
      titleStr = t("chat_topic_title_format", topicName);
    } else if (chatState.target) {
      titleStr = t("chat_conf_title_format", chatState.target);
    }

    if (subStr.includes("Public channel")) {
      subStr = t("chat_public_channel_subtitle", count);
    } else if (subStr.includes("Topic:") && subStr.includes("Total messages:")) {
      const m = subStr.match(/Topic:\s*(.+?)\s*•\s*Total messages:/);
      const topName = m ? m[1].trim() : (chatState.target || "");
      subStr = t("chat_topic_fallback_subtitle", topName, count);
    } else if (subStr.includes("Conference:") && subStr.includes("Messages in topic:")) {
      const m = subStr.match(/Conference:\s*(.+?)\s*•\s*Messages in topic:/);
      const confName = m ? m[1].trim() : (state.currentArea || "");
      subStr = t("chat_topic_msg_subtitle", confName, count);
    }

    if (el.chatTitle) el.chatTitle.innerText = titleStr;
    if (el.chatSubtitle) el.chatSubtitle.innerText = subStr;
  }

  const msgs = res.messages || [];
  const chatSig = msgs.map(m => (m.id || "") + ":" + (m.ts || 0) + ":" + (m.status || "") + ":" + (m.body || "") + ":" + (m.image_url ? "img" : "") + ":" + (m.attachment_path ? "local" : "")).join("|");
  if (chatSig === chatState.lastSig && !forceScroll) {
    return;
  }
  chatState.lastSig = chatSig;
  chatState.lastMsgCount = msgs.length;

  if (msgs.length === 0) {
    el.chatMessagesContainer.innerHTML = `<div class="empty-state">${t("chat_empty_no_messages")}</div>`;
    return;
  }

  const isAtBottom = (el.chatMessagesContainer.scrollHeight - el.chatMessagesContainer.scrollTop) <= (el.chatMessagesContainer.clientHeight + 60);

  el.chatMessagesContainer.innerHTML = "";
  msgs.forEach(m => {
    const row = document.createElement("div");
    row.className = `chat-msg-row ${m.is_mine ? "mine" : ""}`;

    const isVideo = (m.attachment_name && /\.(mp4|webm|mov|mkv)$/i.test(m.attachment_name)) ||
                    (m.image_url && /\.(mp4|webm|mov|mkv)($|\?)/i.test(m.image_url)) ||
                    (m.image_url && m.image_url.startsWith("data:video/"));
    const isImage = !isVideo && (
      (m.attachment_name && /\.(png|jpe?g|gif|webp)$/i.test(m.attachment_name)) ||
      (m.image_url && (/^data:image\/(png|jpeg|jpg|gif|webp);base64,/i.test(m.image_url) || /\.(png|jpe?g|gif|webp)($|\?)/i.test(m.image_url)))
    );

    let mediaHtml = "";
    const hasLocalPath = Boolean(m.attachment_path);
    if (isVideo) {
      const isRawPlayableUrl = m.image_url && !hasLocalPath &&
        (m.image_url.startsWith("data:video/") ||
          ((m.image_url.startsWith("http://127.0.0.1:") || m.image_url.startsWith("http://localhost:")) && !m.image_url.includes("#")));
      const playableSrc = isRawPlayableUrl ? m.image_url : "";
      const videoPlayerHtml = `
        <video controls playsinline preload="metadata" class="chat-inline-video" style="max-width: 100%; max-height: 240px; border-radius: 6px; background: #000; margin-bottom: 6px; ${playableSrc || hasLocalPath ? '' : 'display: none;'}" ${playableSrc ? `src="${playableSrc}"` : ''} ${hasLocalPath ? `data-path="${escapeHtml(m.attachment_path)}"` : ''}></video>
      `;
      mediaHtml = `
        <div class="chat-msg-att-card chat-video-card" style="display: flex; flex-direction: column; gap: 6px; background: rgba(0,0,0,0.25); border: 1px solid rgba(245,158,11,0.2); border-radius: 8px; padding: 8px 10px; margin-top: 6px;">
          ${videoPlayerHtml}
          <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
            <span class="chat-att-name" style="font-weight: 500; font-size: 13px; color: var(--gold-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">🎬 ${escapeHtml(m.attachment_name || "video.webm")}</span>
            <div style="display: flex; gap: 6px;">
              <button type="button" class="btn btn-secondary btn-xs btn-chat-save ${hasLocalPath ? 'hidden' : ''}" data-msg-id="${m.id}" title="${t("btn_download_save_video")}">📥 ${t("media_download_btn")}</button>
              <button type="button" class="btn btn-primary btn-xs btn-chat-open ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}" title="${t("btn_video_open_title")}">🎬 ${t("btn_video_open")}</button>
              <button type="button" class="btn btn-secondary btn-xs btn-chat-reveal ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}" title="${t("btn_in_folder_title")}">📁 ${t("btn_in_folder")}</button>
            </div>
          </div>
        </div>
      `;
    } else if (isImage && ((m.image_url && m.image_url.startsWith("data:image/")) || hasLocalPath)) {
      const inlineDataSrc = (m.image_url && m.image_url.startsWith("data:image/")) ? m.image_url : "";
      mediaHtml = `
        <div class="chat-img-wrap" style="margin-top: 6px;">
          <img class="chat-msg-img" src="${escapeHtml(inlineDataSrc)}" data-local-path="${escapeHtml(m.attachment_path || "")}" alt="${escapeHtml(m.attachment_name || ((window.i18n && window.i18n.t('file_type_image')) || 'Image'))}" title="${escapeHtml((window.i18n && window.i18n.t('click_to_expand')) || 'Click to enlarge')}" style="${inlineDataSrc ? '' : 'display: none;'}" />
          <div class="chat-img-footer" style="display: flex; justify-content: space-between; align-items: center; margin-top: 4px;">
            <span class="chat-img-name" style="font-size: 12px; color: var(--text-muted);">🖼️ ${escapeHtml(m.attachment_name || "image.jpg")}</span>
            <div style="display: flex; gap: 6px;">
              <button type="button" class="btn btn-secondary btn-xs btn-chat-save ${hasLocalPath ? 'hidden' : ''}" data-msg-id="${m.id}" title="${t("btn_save_image_title")}">💾 ${t("btn_save_image")}</button>
              <button type="button" class="btn btn-primary btn-xs btn-chat-open ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}">📂 ${t("btn_open")}</button>
              <button type="button" class="btn btn-secondary btn-xs btn-chat-reveal ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}" title="${t("btn_in_folder_title")}">📁 ${t("btn_in_folder")}</button>
            </div>
          </div>
        </div>
      `;
    } else if (isImage) {
      mediaHtml = `
        <div class="chat-msg-att-card chat-image-card" style="display: flex; justify-content: space-between; align-items: center; gap: 8px; background: rgba(0,0,0,0.25); border: 1px solid rgba(245,158,11,0.25); border-radius: 8px; padding: 8px 10px; margin-top: 6px;">
          <div style="display: flex; align-items: center; gap: 6px; overflow: hidden;">
            <span class="chat-att-icon">🖼️</span>
            <span class="chat-att-name" style="font-size: 13px; color: var(--gold-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">${escapeHtml(m.attachment_name || "image.jpg")}</span>
          </div>
          <div style="display: flex; gap: 6px;">
            <button type="button" class="btn btn-secondary btn-xs btn-chat-save ${hasLocalPath ? 'hidden' : ''}" data-msg-id="${m.id}" title="${t("btn_download_save_photo")}">📥 ${t("btn_load_photo")}</button>
            <button type="button" class="btn btn-primary btn-xs btn-chat-open ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}">📂 ${t("btn_open")}</button>
            <button type="button" class="btn btn-secondary btn-xs btn-chat-reveal ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}" title="${t("btn_in_folder_title")}">📁 ${t("btn_in_folder")}</button>
          </div>
        </div>
      `;
    } else if (m.has_attachment || m.attachment_name) {
      mediaHtml = `
        <div class="chat-msg-att-card" style="display: flex; justify-content: space-between; align-items: center; gap: 8px; background: rgba(0,0,0,0.25); border: 1px solid var(--border-color); border-radius: 8px; padding: 8px 10px; margin-top: 6px;">
          <div style="display: flex; align-items: center; gap: 6px; overflow: hidden;">
            <span class="chat-att-icon">📎</span>
            <span class="chat-att-name" style="font-size: 13px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">${escapeHtml(m.attachment_name || ((window.i18n && window.i18n.t('attachment')) || 'Attachment'))}</span>
          </div>
          <div style="display: flex; gap: 6px;">
            <button type="button" class="btn btn-secondary btn-xs btn-chat-save ${hasLocalPath ? 'hidden' : ''}" data-msg-id="${m.id}" title="${t("media_download_save_title")}">📥 ${t("media_download_btn")}</button>
            <button type="button" class="btn btn-primary btn-xs btn-chat-open ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}">📂 ${t("btn_open")}</button>
            <button type="button" class="btn btn-secondary btn-xs btn-chat-reveal ${hasLocalPath ? '' : 'hidden'}" data-msg-id="${m.id}" title="${t("btn_in_folder_title")}">📁 ${t("btn_in_folder")}</button>
          </div>
        </div>
      `;
    }

    const authorNick = m.is_mine ? (state.myNick || "You") : (
      (m.from && !isHexSnippet(m.from, m.from_pk)) ? m.from : resolveNick(m.from_pk, m.from)
    );
    const authorPKFull = m.from_npub || m.from_pk || "";
    let pkPillHtml = "";
    if (authorPKFull) {
      const shortPK = authorPKFull.startsWith("npub1")
        ? authorPKFull.substring(0, 8) + "…" + authorPKFull.substring(authorPKFull.length - 3)
        : authorPKFull.substring(0, 8) + "…";
      pkPillHtml = `<button type="button" class="pubkey-pill chat-msg-pk-pill" title="${(window.i18n && window.i18n.t('reader_copy_pk_title')) || 'Click to copy public key'}:\n${authorPKFull}">📋 ${escapeHtml(shortPK)}</button>`;
    }

    const badgeHtml = m.security_badge ? `<span class="chat-badge-pill">${escapeHtml(m.security_badge)}</span>` : "";
    const chatPendingTitle = (window.i18n && window.i18n.t("status_pending_title")) || "Waiting to send to relays";
    const chatSentTitle = (window.i18n && window.i18n.t("status_sent_title")) || "Delivered to relay";
    const statusHtml = m.status === "pending"
      ? `<span class="msg-status-badge pending" title="${chatPendingTitle}">⏳ pending</span>`
      : (m.status === "sent" ? `<span class="msg-status-badge sent" title="${chatSentTitle}">✓ sent</span>` : '');

    const isImagePlaceholder = isImage && m.body && (
      m.body.trim().startsWith("📎") ||
      m.body.trim().toLowerCase() === (m.attachment_name || "").trim().toLowerCase() ||
      m.body.trim().toLowerCase() === ("📎 " + (m.attachment_name || "")).trim().toLowerCase()
    );
    const isOneOnOneDM = chatState.chatType === "e2e";
    const bodyHtml = (!m.body || isImagePlaceholder) ? "" : `<div class="chat-msg-text">${formatMessageBody(m.body, isOneOnOneDM)}</div>`;
    const chatMetaHtml = isOneOnOneDM
      ? `
      <div class="chat-msg-meta">
        <span class="chat-msg-time text-muted">${m.formatted_date}</span>
        ${statusHtml}
      </div>`
      : `
      <div class="chat-msg-meta">
        <span class="chat-msg-author" title="${authorPKFull ? ((window.i18n && window.i18n.t('click_to_copy_title')) || 'Click to copy') : ''}">${escapeHtml(authorNick)}</span>
        ${pkPillHtml}
        ${badgeHtml}
        <span class="chat-msg-time text-muted">${m.formatted_date}</span>
        ${statusHtml}
      </div>`;

    row.innerHTML = `
      ${chatMetaHtml}
      <div class="chat-bubble">
        ${bodyHtml}
        ${mediaHtml}
      </div>
    `;

    bindSecretNetworkJoinButtons(row);
    if (window.voqEnhancements && typeof window.voqEnhancements.decorateDMMessage === "function") {
      window.voqEnhancements.decorateDMMessage(row, m);
    }

    if (authorPKFull) {
      const authorEl = row.querySelector(".chat-msg-author");
      if (authorEl && !isSelfOrBroadcastNick(authorPKFull, authorNick)) {
        authorEl.classList.add("clickable-nick");
        authorEl.onclick = () => handleUserNickClick(authorPKFull, authorNick, "public");
      }
      const pkPill = row.querySelector(".chat-msg-pk-pill");
      if (pkPill) {
        pkPill.onclick = () => copyToClipboard(authorPKFull, `Author key (${authorNick}) copied!`);
      }
    }

    const inlineVid = row.querySelector(".chat-inline-video");
    if (inlineVid && inlineVid.dataset.path) {
      loadAndPlayMedia(inlineVid.dataset.path, true, false, inlineVid);
    }

    const inlineImg = row.querySelector("img.chat-msg-img");
    if (inlineImg && inlineImg.dataset.localPath) {
      const localImgPath = inlineImg.dataset.localPath;
      callGo("goGetFilePreview", localImgPath).then(prev => {
        if (prev && prev.ok && prev.data_uri) {
          inlineImg.src = prev.data_uri;
          inlineImg.style.display = "block";
        }
      }).catch(() => {});
    }

    const openBtn = row.querySelector(".btn-chat-open");
    const revealBtn = row.querySelector(".btn-chat-reveal");
    let savedFilePath = m.attachment_path || "";
    if (openBtn && savedFilePath) {
      openBtn.onclick = (ev) => {
        ev.stopPropagation();
        callGo("goOpenFile", savedFilePath);
      };
    }
    if (revealBtn && savedFilePath) {
      revealBtn.onclick = (ev) => {
        ev.stopPropagation();
        callGo("goShowInFolder", savedFilePath);
      };
    }

    row.querySelectorAll(".btn-chat-save").forEach(btn => {
      btn.addEventListener("click", async (e) => {
        e.stopPropagation();
        const msgId = btn.getAttribute("data-msg-id");
        if (!msgId) return;
        const downloadLabel = `📥 ${t("media_download_btn")}`;
        btn.disabled = true;
        btn.innerText = `⏳ ${t("media_loading_btn")}`;
        const res = await callGo("goSaveAttachment", msgId);
        btn.disabled = false;
        if (res && res.ok) {
          if (res.in_progress) {
            btn.innerText = `⏳ ${t("media_downloading_btn")}`;
            btn.disabled = true;
            let attempts = 0;
            const pollTimer = setInterval(async () => {
              attempts++;
              const check = await callGo("goSaveAttachment", msgId);
              if (check && check.ok && check.path && !check.in_progress) {
                clearInterval(pollTimer);
                btn.disabled = false;
                btn.classList.add("hidden");
                savedFilePath = check.path;
                if (openBtn) {
                  openBtn.classList.remove("hidden");
                  openBtn.onclick = (ev) => {
                    ev.stopPropagation();
                    callGo("goOpenFile", savedFilePath);
                  };
                }
                if (revealBtn) {
                  revealBtn.classList.remove("hidden");
                  revealBtn.onclick = (ev) => {
                    ev.stopPropagation();
                    callGo("goShowInFolder", savedFilePath);
                  };
                }
                loadChatHistory(false);
              } else if (check && !check.ok) {
                clearInterval(pollTimer);
                btn.disabled = false;
                btn.innerText = downloadLabel;
                const errText = check.error || "";
                if (errText.indexOf("MEDIA_SIZE_CONFIRMATION_REQUIRED") !== -1) {
                  if (window.confirm("This encrypted file exceeds the default download limit. Download and decrypt anyway?")) {
                    btn.disabled = true;
                    btn.innerText = `⏳ ${t("media_downloading_btn")}`;
                    await callGo("goSaveAttachmentConfirmed", msgId, true);
                    loadChatHistory(false);
                    return;
                  }
                }
                if (await handleBlockedBlossomResponse(check, msgId)) {
                  return;
                }
                showAppAlert(t("media_download_error_title"), errText || t("media_download_failed"));
              } else if (attempts >= 45) {
                clearInterval(pollTimer);
                btn.disabled = false;
                btn.innerText = downloadLabel;
              }
            }, 1000);
            return;
          }
          btn.classList.add("hidden");
          savedFilePath = res.path;
          if (openBtn) {
            openBtn.classList.remove("hidden");
            openBtn.onclick = (ev) => {
              ev.stopPropagation();
              callGo("goOpenFile", savedFilePath);
            };
          }
          if (revealBtn) {
            revealBtn.classList.remove("hidden");
            revealBtn.onclick = (ev) => {
              ev.stopPropagation();
              callGo("goShowInFolder", savedFilePath);
            };
          }
          if (inlineVid && savedFilePath) {
            loadAndPlayMedia(savedFilePath, true, false, inlineVid);
          }
        } else {
          btn.innerText = downloadLabel;
          showAppAlert(t("media_download_error_title"), (res && res.error) ? res.error : t("media_download_failed"));
        }
      });
    });

    el.chatMessagesContainer.appendChild(row);
  });

  if (forceScroll || isAtBottom) {
    el.chatMessagesContainer.scrollTop = el.chatMessagesContainer.scrollHeight;
    requestAnimationFrame(() => {
      if (el.chatMessagesContainer) {
        el.chatMessagesContainer.scrollTop = el.chatMessagesContainer.scrollHeight;
      }
    });
  }
  } finally {
    chatState.isLoading = false;
  }
}

async function sendChatMessage() {
  if (!el.chatInputText) return;
  const text = normalizeNewlines(el.chatInputText.value.trim());
  const attach = chatState.attachPath;
  const enhCtx = (window.voqEnhancements && typeof window.voqEnhancements.getDMForward === "function")
    ? { forward: window.voqEnhancements.getDMForward(), reply: window.voqEnhancements.getDMReply() }
    : { forward: null, reply: null };

  if (!text && !attach && !enhCtx.forward) return;

  const pmChatCheck = await callGo("goGetPrivacyModeState");
  if (pmChatCheck && pmChatCheck.mode === "secret" && !pmChatCheck.canSend) {
    const torReqModal = document.getElementById("modal-tor-required");
    if (torReqModal) torReqModal.classList.remove("hidden");
    return;
  }

  let allowDirect = !state.torRunning;
  await callGo("goSetTorAllowDirectFallback", allowDirect);

  const consumedCtx = (window.voqEnhancements && typeof window.voqEnhancements.consumeDMContext === "function")
    ? window.voqEnhancements.consumeDMContext()
    : { forward: null, reply: null };
  const dmBurn = (window.voqEnhancements && typeof window.voqEnhancements.consumeDMBurn === "function")
    ? window.voqEnhancements.consumeDMBurn()
    : null;

  // Instantly clear chat input and attachment preview so user is never blocked
  el.chatInputText.value = "";
  adjustChatInputHeight();
  chatState.attachPath = "";
  if (el.chatAttachBadge) el.chatAttachBadge.classList.add("hidden");
  if (el.chatAttachThumb) {
    el.chatAttachThumb.classList.add("hidden");
    el.chatAttachThumb.src = "";
  }
  if (el.chatAttachIcon) el.chatAttachIcon.classList.remove("hidden");
  CyberSoundFX.playSent();

  if (dmBurn && dmBurn.enabled && attach && chatState.chatType === "e2e") {
    const targetSnap = chatState.target;
    (async () => {
      try {
        const res = await callGo("goSendBurnImageDM", targetSnap, attach, dmBurn.ttl || 10);
        if (!res || !res.ok) {
          showToast("❌ Burn photo error: " + (res ? res.error : "Failed"));
          return;
        }
        if (text) {
          await callGo("goSendChatMessage", "e2e", targetSnap, text, "");
        }
        await loadChatHistory(true);
      } catch (err) {
        console.error("Burn photo DM send error:", err);
      }
    })();
    return;
  }

  if (consumedCtx.forward && chatState.chatType === "e2e") {
    const f = consumedCtx.forward;
    (async () => {
      try {
        const res = await callGo("goForwardEchoToDM", chatState.target, f.area || "", f.event_id || "", f.author || "", f.subject || "", f.body || "", text, f.attach_ref || attach || "");
        if (!res || !res.ok) {
          showToast("❌ Forward error: " + (res ? res.error : "Failed"));
          return;
        }
        await loadChatHistory(true);
      } catch (err) {
        console.error("Forward send error:", err);
      }
    })();
    return;
  }

  if (consumedCtx.reply && chatState.chatType === "e2e") {
    const r = consumedCtx.reply;
    (async () => {
      try {
        const res = await callGo("goSendChatMessageWithReply", chatState.chatType, chatState.target, text, attach, r.mid || "", r.nick || "", r.snippet || "", Boolean(r.partial));
        if (!res || !res.ok) {
          showToast("❌ Send error: " + (res ? res.error : "Failed"));
          return;
        }
        await loadChatHistory(true);
      } catch (err) {
        console.error("Reply send error:", err);
      }
    })();
    return;
  }

  if (attach) {
    showToast(t("file_sending_bg"));
  }

  (async () => {
    try {
      const startRes = await callGo("goSendChatMessageAsync", chatState.chatType, chatState.target, text, attach);
      if (!startRes || !startRes.ok) {
        showToast("❌ Failed to send message: " + (startRes ? startRes.error : "Failed to start sending"));
        loadFileTransfersData();
        return;
      }

      const jobId = startRes.job_id;
      loadFileTransfersData();

      const interval = setInterval(async () => {
        const status = await callGo("goGetPostJobStatus", jobId);
        if (!status || !status.ok || status.done) {
          clearInterval(interval);
          loadFileTransfersData();
          if (status && status.done) {
            if (status.status_ok) {
              const isQueued = status.error && (status.error.includes("Outbox") || status.error.includes("waiting") || status.error.includes("queued"));
              if (isQueued) {
                showToast("⏳ Attachment saved to Outbox (waiting for network)");
              }
              await loadChatHistory(true);
            } else {
              showToast("❌ Send error: " + (status.error || "Unknown error"));
            }
          }
        }
      }, 300);
    } catch (err) {
      console.error("Background chat send error:", err);
    }
  })();
}

function adjustChatInputHeight() {
  if (!el.chatInputText) return;
  el.chatInputText.style.height = "auto";
  const singleLineHeight = 36;
  const maxHeight = 96; // ~3-4 lines
  const scrollH = el.chatInputText.scrollHeight;
  if (scrollH <= singleLineHeight) {
    el.chatInputText.style.height = singleLineHeight + "px";
  } else {
    el.chatInputText.style.height = Math.min(scrollH, maxHeight) + "px";
  }
}

let lastPasteTimestamp = 0;

function insertPastedText(target, text) {
  if (!target || text === undefined || text === null) return;
  text = normalizeNewlines(String(text));
  if (!text) return;

  if (target.isContentEditable) {
    document.execCommand("insertText", false, text);
    target.dispatchEvent(new Event("input", { bubbles: true }));
    lastPasteTimestamp = Date.now();
    return;
  }

  const start = target.selectionStart ?? target.value.length;
  const end = target.selectionEnd ?? target.value.length;
  const before = target.value.substring(0, start);
  const after = target.value.substring(end);

  target.value = before + text + after;
  target.selectionStart = target.selectionEnd = start + text.length;

  target.dispatchEvent(new Event("input", { bubbles: true }));
  if (target === el.chatInputText) {
    adjustChatInputHeight();
  }
  lastPasteTimestamp = Date.now();
}

// Native Paste Event Handler (Handles Cmd+V, Windows/Linux Ctrl+V, Right Click -> Paste, Image Clipboard)
document.addEventListener("paste", async (e) => {
  if (e.defaultPrevented) {
    lastPasteTimestamp = Date.now();
    return;
  }
  lastPasteTimestamp = Date.now();
  const target = document.activeElement;
  const isInput = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable);

  // Check if clipboard contains an image (e.g. screenshot or copied image)
  if (e.clipboardData && e.clipboardData.items) {
    for (let i = 0; i < e.clipboardData.items.length; i++) {
      const item = e.clipboardData.items[i];
      if (item.type && item.type.startsWith("image/")) {
        const file = item.getAsFile();
        if (file) {
          e.preventDefault();
          if (window.voqEnhancements && typeof window.voqEnhancements.activeDropScope === "function") {
            const scope = window.voqEnhancements.activeDropScope();
            if (scope && typeof window.voqEnhancements.stageFileObject === "function") {
              window.voqEnhancements.stageFileObject(file, scope);
              return;
            }
          }
          const reader = new FileReader();
          reader.onload = async () => {
            const b64 = reader.result;
            const ext = item.type.includes("png") ? "png" : (item.type.includes("webp") ? "webp" : "jpg");
            const fileName = `screenshot_${Date.now()}.${ext}`;
            const res = await callGo("goSaveRecordedMedia", fileName, b64);
            if (res && res.ok) {
              await chooseAttachFile({
                path: res.path,
                name: res.file_name,
                size_formatted: formatFileSize(res.size),
                icon: "🖼️",
                is_image: true
              });
            }
          };
          reader.readAsDataURL(file);
          return;
        }
      }
    }
  }

  let pastedText = "";
  if (e.clipboardData && e.clipboardData.getData) {
    pastedText = e.clipboardData.getData("text/plain");
  }

  if (pastedText && isInput) {
    e.preventDefault(); // SYNCHRONOUSLY prevent native double paste
    insertPastedText(target, pastedText);
  } else if (!pastedText) {
    // Try native OS clipboard image first when a DM/SG/Compose scope is active
    if (window.voqEnhancements && typeof window.voqEnhancements.tryPasteImageForActiveScope === "function") {
      const pastedImg = await window.voqEnhancements.tryPasteImageForActiveScope();
      if (pastedImg) {
        e.preventDefault();
        return;
      }
    }
    if (isInput) {
      // If clipboardData was blocked by sandbox, fetch via Go native clipboard
      callGo("goClipboardGet").then(res => {
        if (res && res.text) {
          insertPastedText(target, res.text);
        }
      });
    }
  }
});

// Native Copy Event Handler (Normalizes newlines in clipboard when copying from GUI)
document.addEventListener("copy", (e) => {
  const target = document.activeElement;
  const isInput = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA");

  let selectedText = "";
  if (isInput) {
    selectedText = target.value.substring(target.selectionStart, target.selectionEnd);
  } else {
    const sel = window.getSelection();
    selectedText = sel ? sel.toString() : "";
  }

  if (selectedText) {
    selectedText = normalizeNewlines(selectedText);
    if (e.clipboardData && e.clipboardData.setData) {
      e.preventDefault();
      e.clipboardData.setData("text/plain", selectedText);
    }
    callGo("goClipboardSet", selectedText);
  }
});

// Keyboard Shortcut Management for Cross-Platform (Cmd/Ctrl+C, Cmd/Ctrl+V, Cmd/Ctrl+A, Cmd/Ctrl+X)
document.addEventListener("keydown", (e) => {
  const isCmdOrCtrl = e.ctrlKey || e.metaKey;
  if (!isCmdOrCtrl) return;

  const key = e.key.toLowerCase();
  const target = document.activeElement;
  const isInput = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable);

  if (key === "a" || e.code === "KeyA") {
    if (!isInput) {
      // Prevent selecting the whole screen / DOM
      e.preventDefault();
      e.stopPropagation();
      return false;
    } else {
      // In input, select all text cleanly
      e.preventDefault();
      target.select();
    }
  } else if ((key === "v" || e.code === "KeyV") && (isInput || (window.voqEnhancements && window.voqEnhancements.activeDropScope && window.voqEnhancements.activeDropScope()))) {
    // Fallback for both macOS (Cmd+V) and Linux/Windows (Ctrl+V) if native paste did not trigger
    const currentTarget = target;
    const wasInput = isInput;
    setTimeout(async () => {
      if (Date.now() - lastPasteTimestamp > 60) {
        if (window.voqEnhancements && typeof window.voqEnhancements.tryPasteImageForActiveScope === "function") {
          const pastedImg = await window.voqEnhancements.tryPasteImageForActiveScope();
          if (pastedImg) return;
        }
        if (wasInput) {
          callGo("goClipboardGet").then(res => {
            if (res && res.text) {
              insertPastedText(currentTarget, res.text);
            }
          });
        }
      }
    }, 40);
  } else if (key === "c" || e.code === "KeyC") {
    let selectedText = "";
    if (isInput) {
      selectedText = target.value.substring(target.selectionStart, target.selectionEnd);
    } else {
      const sel = window.getSelection();
      selectedText = sel ? sel.toString() : "";
    }
    if (selectedText) {
      selectedText = normalizeNewlines(selectedText);
      callGo("goClipboardSet", selectedText);
      try {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(selectedText);
        }
      } catch (_) {}
    }
  }
});

// Custom Right-Click Context Menu for Text Inputs (Cut, Copy, Paste, Select All) & Selected Text
(function initInputContextMenu() {
  let menuEl = null;
  const TEXT_INPUT_TYPES = new Set(["", "text", "search", "url", "tel", "email", "password", "number"]);

  function ctxTr(key, fallback) {
    if (window.i18n && typeof window.i18n.t === "function") {
      const v = window.i18n.t(key);
      if (v && v !== key) return v;
    }
    return fallback;
  }

  function isTextInputEl(node) {
    if (!node || node.nodeType !== 1) return false;
    if (node.tagName === "TEXTAREA") return true;
    if (node.tagName === "INPUT") {
      const typ = (node.getAttribute("type") || "text").toLowerCase();
      return TEXT_INPUT_TYPES.has(typ);
    }
    return !!node.isContentEditable;
  }

  function findTextInputTarget(rawTarget) {
    if (!rawTarget || rawTarget.nodeType !== 1) return null;
    if (isTextInputEl(rawTarget)) return rawTarget;
    return rawTarget.closest ? rawTarget.closest("textarea, input, [contenteditable='true']") : null;
  }

  function getComposerPasteScope(target) {
    if (!target || !target.id) return null;
    if (target.id === "chat-input-text") return "dm";
    if (target.id === "sg-chat-input-text") return "sg";
    if (target.id === "compose-body") return "compose";
    return null;
  }

  function writeTextToClipboard(text) {
    const clean = normalizeNewlines(text);
    if (!clean) return;
    callGo("goClipboardSet", clean);
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(clean);
      }
    } catch (_) {}
  }

  function hideMenu() {
    if (menuEl) {
      menuEl.classList.add("hidden");
      menuEl.textContent = "";
    }
  }

  function ensureMenuEl() {
    if (!menuEl) {
      menuEl = document.createElement("div");
      menuEl.id = "voq-input-context-menu";
      menuEl.className = "input-context-menu hidden";
      menuEl.setAttribute("role", "menu");
      document.body.appendChild(menuEl);
    }
    return menuEl;
  }

  function addItem(container, label, disabled, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "input-context-menu-item";
    btn.setAttribute("role", "menuitem");
    btn.textContent = label;
    btn.disabled = !!disabled;
    btn.addEventListener("mousedown", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
    });
    btn.addEventListener("click", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      hideMenu();
      if (!disabled && typeof onClick === "function") {
        onClick();
      }
    });
    container.appendChild(btn);
  }

  function addSeparator(container) {
    const sep = document.createElement("div");
    sep.className = "input-context-menu-sep";
    container.appendChild(sep);
  }

  window.voqOpenInputContextMenu = function (e) {
    hideMenu();
    if (!e || !e.target) return;
    if (e.target.closest && (e.target.closest(".burn-media-card") || e.target.closest("#modal-burn-viewer"))) {
      return;
    }

    const inputTarget = findTextInputTarget(e.target);
    const menu = ensureMenuEl();
    menu.textContent = "";

    if (inputTarget && isTextInputEl(inputTarget)) {
      const isPassword = inputTarget.tagName === "INPUT" && (inputTarget.type || "").toLowerCase() === "password";
      const isEditable = !inputTarget.readOnly && !inputTarget.disabled;
      const isCE = !!inputTarget.isContentEditable;

      if (document.activeElement !== inputTarget && typeof inputTarget.focus === "function") {
        inputTarget.focus();
      }

      let selectedText = "";
      let selStart = 0;
      let selEnd = 0;
      let hasValue = false;
      let canSelectRange = false;

      if (isCE) {
        const sel = window.getSelection();
        selectedText = sel ? sel.toString() : "";
        hasValue = (inputTarget.textContent || "").length > 0;
      } else {
        const val = inputTarget.value || "";
        hasValue = val.length > 0;
        try {
          if (typeof inputTarget.selectionStart === "number" && typeof inputTarget.selectionEnd === "number") {
            canSelectRange = true;
            selStart = inputTarget.selectionStart;
            selEnd = inputTarget.selectionEnd;
            selectedText = val.substring(selStart, selEnd);
          } else {
            selStart = val.length;
            selEnd = val.length;
          }
        } catch (_) {
          selStart = val.length;
          selEnd = val.length;
        }
      }

      const hasSelection = selectedText.length > 0;

      if (isEditable && !isPassword) {
        addItem(menu, ctxTr("ctx_cut", "Cut"), !hasSelection, () => {
          writeTextToClipboard(selectedText);
          if (isCE) {
            document.execCommand("delete");
            inputTarget.dispatchEvent(new Event("input", { bubbles: true }));
          } else if (canSelectRange) {
            const before = inputTarget.value.substring(0, selStart);
            const after = inputTarget.value.substring(selEnd);
            inputTarget.value = before + after;
            try {
              inputTarget.selectionStart = inputTarget.selectionEnd = selStart;
            } catch (_) {}
            inputTarget.dispatchEvent(new Event("input", { bubbles: true }));
            if (inputTarget === el.chatInputText) {
              adjustChatInputHeight();
            }
          }
        });
      }

      if (!isPassword) {
        addItem(menu, ctxTr("ctx_copy", "Copy"), !hasSelection, () => {
          writeTextToClipboard(selectedText);
        });
      }

      if (isEditable) {
        addItem(menu, ctxTr("ctx_paste", "Paste"), false, async () => {
          try {
            if (document.activeElement !== inputTarget && typeof inputTarget.focus === "function") {
              inputTarget.focus();
            }
            if (!isCE && canSelectRange) {
              try {
                inputTarget.selectionStart = selStart;
                inputTarget.selectionEnd = selEnd;
              } catch (_) {}
            }
            const scope = getComposerPasteScope(inputTarget);
            if (scope && window.voqEnhancements && typeof window.voqEnhancements.tryPasteImageForScope === "function") {
              const pastedImg = await window.voqEnhancements.tryPasteImageForScope(scope);
              if (pastedImg) return;
            }
            const res = await callGo("goClipboardGet");
            if (res && res.text) {
              insertPastedText(inputTarget, res.text);
            }
          } catch (err) {
            console.warn("Context menu paste failed:", err);
          }
        });
      }

      addSeparator(menu);
      addItem(menu, ctxTr("ctx_select_all", "Select All"), !hasValue, () => {
        if (typeof inputTarget.focus === "function") inputTarget.focus();
        if (isCE) {
          const range = document.createRange();
          range.selectNodeContents(inputTarget);
          const sel = window.getSelection();
          if (sel) {
            sel.removeAllRanges();
            sel.addRange(range);
          }
        } else if (typeof inputTarget.select === "function") {
          inputTarget.select();
        }
      });
    } else {
      const sel = window.getSelection();
      const selectedText = sel ? sel.toString() : "";
      if (!selectedText) return;
      addItem(menu, ctxTr("ctx_copy", "Copy"), false, () => {
        writeTextToClipboard(selectedText);
      });
    }

    menu.style.left = "0px";
    menu.style.top = "0px";
    menu.classList.remove("hidden");

    const rect = menu.getBoundingClientRect();
    const pad = 8;
    let x = e.clientX;
    let y = e.clientY;
    if (x + rect.width + pad > window.innerWidth) {
      x = Math.max(pad, window.innerWidth - rect.width - pad);
    }
    if (y + rect.height + pad > window.innerHeight) {
      y = Math.max(pad, e.clientY - rect.height);
    }
    menu.style.left = Math.max(pad, x) + "px";
    menu.style.top = Math.max(pad, y) + "px";
  };

  document.addEventListener("mousedown", (ev) => {
    if (menuEl && !menuEl.classList.contains("hidden") && !menuEl.contains(ev.target)) {
      hideMenu();
    }
  }, true);
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") hideMenu();
  }, true);
  window.addEventListener("blur", hideMenu);
  window.addEventListener("resize", hideMenu);
  window.addEventListener("scroll", hideMenu, true);
})();

// BBS Message Navigation Shortcuts & Global Hotkeys:
// 1) Ctrl+F / Cmd+F / '/': open search filter
// 2) Escape: close modals / clear search
// 3) Arrow Up/Down: move between topics/messages
// 4) Arrow Left/Right: collapse/expand thread
// 5) Enter: open current message in reader
document.addEventListener("keydown", async (e) => {
  // Global Ctrl+J / Cmd+J or F7 to open File Transfers (Inbox/Outbox)
  if (e.key === "F7" || ((e.ctrlKey || e.metaKey) && (e.key === "j" || e.key === "J" || e.code === "KeyJ"))) {
    e.preventDefault();
    openFileTransfersModal();
    return;
  }

  // Global Ctrl+F / Cmd+F to focus top search bar
  if ((e.ctrlKey || e.metaKey) && (e.key === "f" || e.key === "F" || e.code === "KeyF")) {
    e.preventDefault();
    if (el.globalSearchInput) {
      el.globalSearchInput.focus();
      el.globalSearchInput.select();
    }
    return;
  }

  // Global Escape key handling (closes topmost visible overlay/modal first, then inline chat)
  if (e.key === "Escape") {
    // 0. If Global Search input is focused or has text, clear search filter
    if (el.globalSearchInput && (document.activeElement === el.globalSearchInput || state.searchQuery)) {
      el.globalSearchInput.value = "";
      state.searchQuery = "";
      el.globalSearchInput.blur();
      lastTreeKey = "";
      renderTreeItems(state.rawTreeItems || state.treeItems || [], state.totalMessages, state.totalThreads);
      e.preventDefault();
      return;
    }

    // 1. If Lightbox image preview is open, close it
    const lightboxes = document.querySelectorAll(".chat-image-preview-overlay, .image-lightbox-overlay");
    if (lightboxes.length > 0) {
      lightboxes[lightboxes.length - 1].remove();
      e.preventDefault();
      return;
    }

    // 2. Find the topmost visible .modal-overlay (highest z-index, breaking ties by last in DOM)
    let topModal = null;
    let topZ = -Infinity;
    document.querySelectorAll(".modal-overlay:not(.hidden)").forEach((m) => {
      const st = window.getComputedStyle(m);
      if (st.display === "none" || st.visibility === "hidden") return;
      const z = parseInt(st.zIndex, 10);
      const effectiveZ = Number.isNaN(z) ? 0 : z;
      if (effectiveZ >= topZ) {
        topZ = effectiveZ;
        topModal = m;
      }
    });

    if (topModal) {
      topModal.classList.add("hidden");
      if (topModal === el.modalFileManager && chatState && chatState.active && el.chatInputText) {
        el.chatInputText.focus();
      }
      e.preventDefault();
      return;
    }

    // 3. If inline DM Chat stage is open (no overlay above it), close it and clear chat state
    if ((chatState && chatState.active) || (el.modalChat && !el.modalChat.classList.contains("hidden"))) {
      closeChatModal();
      e.preventDefault();
      return;
    }
  }

  const target = document.activeElement;
  const isInput = target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable);
  if (isInput) return;

  // '/' to start searching when not in an input
  if (e.key === "/") {
    e.preventDefault();
    if (el.globalSearchInput) {
      el.globalSearchInput.focus();
      el.globalSearchInput.select();
    }
    return;
  }

  // If any modal dialog is currently open, don't navigate the background BBS tree
  const openModal = document.querySelector(".modal-overlay:not(.hidden)");
  if (openModal) return;

  if (!state.treeItems || state.treeItems.length === 0) return;

  const key = e.key;

  if (key === "ArrowDown") {
    e.preventDefault();
    let idx = getSelectedTreeItemIndex();
    if (idx === -1) idx = 0;
    else idx = Math.min(state.treeItems.length - 1, idx + 1);
    selectTreeItemById(state.treeItems[idx].id, true);
  } else if (key === "ArrowUp") {
    e.preventDefault();
    let idx = getSelectedTreeItemIndex();
    if (idx === -1) idx = 0;
    else idx = Math.max(0, idx - 1);
    selectTreeItemById(state.treeItems[idx].id, true);
  } else if (key === "ArrowRight") {
    e.preventDefault();
    const curIdx = getSelectedTreeItemIndex();
    if (curIdx >= 0) {
      const curItem = state.treeItems[curIdx];
      if (curItem.is_folded) {
        // Expand/unfold topic
        await callGo("goSetThreadFold", curItem.thread_key, false);
        lastTreeKey = "";
        await syncStateWithBackend();
      } else if (curItem.has_children && curIdx + 1 < state.treeItems.length && state.treeItems[curIdx + 1].depth > 0) {
        // Already unfolded: move into first reply
        selectTreeItemById(state.treeItems[curIdx + 1].id, true);
      }
    }
  } else if (key === "ArrowLeft") {
    e.preventDefault();
    const curIdx = getSelectedTreeItemIndex();
    if (curIdx >= 0) {
      const curItem = state.treeItems[curIdx];
      if (curItem.depth > 0) {
        // On a child reply: jump up to parent root topic
        for (let i = curIdx - 1; i >= 0; i--) {
          if (state.treeItems[i].thread_key === curItem.thread_key && state.treeItems[i].depth === 0) {
            selectTreeItemById(state.treeItems[i].id, true);
            break;
          }
        }
      } else if (!curItem.is_folded && curItem.has_children) {
        // On root topic: collapse/fold it
        await callGo("goSetThreadFold", curItem.thread_key, true);
        lastTreeKey = "";
        await syncStateWithBackend();
      }
    }
  } else if (key === " ") {
    const curIdx = getSelectedTreeItemIndex();
    const curItem = curIdx >= 0 ? state.treeItems[curIdx] : null;
    if (curItem && curItem.has_children) {
      e.preventDefault();
      await callGo("goToggleThreadFold", curItem.thread_key);
      lastTreeKey = "";
      await syncStateWithBackend();
    }
  } else if (key === "Enter") {
    const curIdx = getSelectedTreeItemIndex();
    const curItem = curIdx >= 0 ? state.treeItems[curIdx] : null;
    if (curItem) {
      e.preventDefault();
      if (state.currentArea === "NETMAIL") {
        const isOwn = curItem.is_own || (state.myPubKey && curItem.from_pk && state.myPubKey.toLowerCase() === curItem.from_pk.toLowerCase()) ||
                      (state.myNickname && curItem.from && state.myNickname.toLowerCase() === curItem.from.toLowerCase());
        let peerTarget = curItem.peer_pk;
        if (!peerTarget && curItem.thread_key && curItem.thread_key.startsWith("peer_")) {
          peerTarget = curItem.thread_key.substring(5);
        }
        if (!peerTarget) {
          peerTarget = isOwn ? (curItem.message?.to_pk || curItem.to_pk || curItem.message?.to || curItem.to) : (curItem.from_pk || curItem.from);
        }
        if (peerTarget && peerTarget.toLowerCase() !== "all" && peerTarget !== "All") {
          openChatModal("e2e", peerTarget);
          return;
        }
      }
      selectTreeItemById(curItem.id, true);
      if (curItem.has_children && curItem.is_folded) {
        await callGo("goSetThreadFold", curItem.thread_key, false);
        lastTreeKey = "";
        await syncStateWithBackend();
      }
      if (el.readerBody) el.readerBody.scrollTop = 0;
      const activeRow = document.querySelector(`.tree-row[data-row-id="${curItem.id}"]`);
      if (activeRow) {
        activeRow.classList.add("open-pulse");
        setTimeout(() => activeRow.classList.remove("open-pulse"), 350);
      }
    }
  } else if (key === "PageDown") {
    e.preventDefault();
    let idx = getSelectedTreeItemIndex();
    if (idx === -1) idx = 0;
    else idx = Math.min(state.treeItems.length - 1, idx + 8);
    selectTreeItemById(state.treeItems[idx].id, true);
  } else if (key === "PageUp") {
    e.preventDefault();
    let idx = getSelectedTreeItemIndex();
    if (idx === -1) idx = 0;
    else idx = Math.max(0, idx - 8);
    selectTreeItemById(state.treeItems[idx].id, true);
  } else if (key === "Home") {
    e.preventDefault();
    if (state.treeItems.length > 0) {
      selectTreeItemById(state.treeItems[0].id, true);
    }
  } else if (key === "End") {
    e.preventDefault();
    if (state.treeItems.length > 0) {
      selectTreeItemById(state.treeItems[state.treeItems.length - 1].id, true);
    }
  }
});

async function openNetworkModal() {
  if (!el.modalNetwork) return;
  const nets = await callGo("goGetNetworks");
  if (nets && Array.isArray(nets)) {
    state.availableNetworks = nets;
  }
  if (el.netNameInput) {
    el.netNameInput.value = "";
  }
  if (el.netKeyInput) {
    el.netKeyInput.value = "";
    el.netKeyInput.type = "password";
    if (el.btnToggleNetKeyVisibility) el.btnToggleNetKeyVisibility.innerText = "👁";
  }
  renderSavedNetworks();
  el.modalNetwork.classList.remove("hidden");
  if (el.netNameInput) {
    el.netNameInput.focus();
  }
}

function renderSavedNetworks() {
  if (!el.networksSavedList) return;
  el.networksSavedList.innerHTML = "";
  const nets = state.availableNetworks && state.availableNetworks.length > 0 
    ? state.availableNetworks 
    : [{ name: defaultNetProfile.networkName, key: defaultNetProfile.networkKey }];

  nets.forEach(netItem => {
    let key = typeof netItem === "string" ? netItem : (netItem.key || defaultNetProfile.networkKey);
    let name = typeof netItem === "string" ? (key === defaultNetProfile.networkKey ? defaultNetProfile.networkName : key) : (netItem.name || key);

    const isDefault = (key === defaultNetProfile.networkKey);
    const isActive = (key === state.networkKey);
    const item = document.createElement("div");
    item.className = "network-saved-item" + (isActive ? " active" : "");

    const left = document.createElement("div");
    left.style.display = "flex";
    left.style.alignItems = "center";
    left.style.gap = "8px";
    left.style.overflow = "hidden";
    left.style.textOverflow = "ellipsis";
    left.style.whiteSpace = "nowrap";

    const icon = isDefault ? "🌐" : "🔒";
    left.innerHTML = `<span>${icon}</span><span style="font-weight:600;">${escapeHtml(name)}</span> <span style="font-family:monospace; font-size:10px; color:var(--text-muted); opacity:0.8;">(${escapeHtml(key)})</span>`;
    if (isActive) {
      const badge = document.createElement("span");
      badge.className = "text-muted";
      badge.style.fontSize = "10px";
      badge.style.marginLeft = "6px";
      badge.innerText = "[Active]";
      left.appendChild(badge);
    }
    item.appendChild(left);

    const right = document.createElement("div");
    right.style.display = "flex";
    right.style.alignItems = "center";
    right.style.gap = "4px";

    const connectToThisNet = async (e) => {
      if (e) e.stopPropagation();
      document.querySelectorAll(".network-saved-item").forEach(i => i.classList.remove("active"));
      item.classList.add("active");

      if (isActive) {
        if (el.modalNetwork) el.modalNetwork.classList.add("hidden");
        return;
      }

      if (btnSelect) {
        btnSelect.disabled = true;
        btnSelect.innerText = "⏳...";
      }
      if (el.btnNetApply) {
        el.btnNetApply.disabled = true;
        el.btnNetApply.innerText = "Connecting...";
      }

      const res = await callGo("goAddNetwork", name || key, key);

      if (btnSelect) {
        btnSelect.disabled = false;
        btnSelect.innerText = "Select ▶";
      }
      if (el.btnNetApply) {
        el.btnNetApply.disabled = false;
        el.btnNetApply.innerText = "🔐 Connect";
      }

      if (res && res.error) {
        alert("Network connection error: " + res.error);
        return;
      }
      if (res && res.key) {
        state.networkKey = res.key;
        state.networkName = res.name || name;
        selectedStartupNetKey = res.key;
        selectedStartupNetName = res.name || name;
        if (res.networks) state.availableNetworks = res.networks;
      }
      if (el.netNameInput) el.netNameInput.value = "";
      if (el.netKeyInput) el.netKeyInput.value = "";
      if (el.modalNetwork) el.modalNetwork.classList.add("hidden");
      lastAreasKey = "";
      lastTreeKey = "";
      lastContactsKey = "";
      state.selectedMessageId = null;
      await syncStateWithBackend();
      if (typeof showToast === "function") {
        showToast("Network \"" + (state.networkName || state.networkKey) + "\" connected 🔐", "success");
      }
    };

    const btnSelect = document.createElement("button");
    btnSelect.type = "button";
    btnSelect.className = isActive ? "btn btn-secondary btn-xs" : "btn btn-primary btn-xs";
    btnSelect.style.fontSize = "11px";
    btnSelect.style.padding = "3px 8px";
    btnSelect.style.marginRight = "4px";
    btnSelect.innerText = isActive ? "✓ Active" : "Select ▶";
    if (isActive) {
      btnSelect.style.opacity = "0.7";
    }
    btnSelect.addEventListener("click", connectToThisNet);
    right.insertBefore(btnSelect, right.firstChild);

    if (!isDefault) {
      const btnQr = document.createElement("button");
      btnQr.type = "button";
      btnQr.className = "network-saved-btn-remove";
      btnQr.style.fontSize = "13px";
      btnQr.style.marginRight = "2px";
      btnQr.title = "Show network QR code (for phone or another PC)";
      btnQr.innerHTML = "📱";
      btnQr.addEventListener("click", (e) => {
        e.stopPropagation();
        openNetworkQrModal(key, name);
      });
      right.appendChild(btnQr);

      const btnRemove = document.createElement("button");
      btnRemove.type = "button";
      btnRemove.className = "network-saved-btn-remove";
      btnRemove.title = "Forget this network";
      btnRemove.innerHTML = "✕";
      btnRemove.addEventListener("click", async (e) => {
        e.stopPropagation();
        const ok = await showAppConfirm("🗑️ Remove Network", `Forget network "${name || key}" from saved networks?`, "Forget", true);
        if (!ok) return;
        const res = await callGo("goRemoveSavedNetwork", key);
        if (res && Array.isArray(res)) {
          state.availableNetworks = res;
          if (state.networkKey === key) {
            state.networkKey = defaultNetProfile.networkKey;
            state.networkName = "Nostr BBS";
            selectedStartupNetKey = defaultNetProfile.networkKey;
            selectedStartupNetName = "Nostr BBS";
            lastAreasKey = "";
            lastTreeKey = "";
            lastContactsKey = "";
            state.selectedMessageId = null;
            await syncStateWithBackend();
          } else {
            renderSavedNetworks();
          }
          if (typeof showToast === "function") {
            showToast("Network removed from saved", "info");
          }
        }
      });
      right.appendChild(btnRemove);
    }

    item.appendChild(right);
    item.addEventListener("click", connectToThisNet);

    el.networksSavedList.appendChild(item);
  });
}

// Startup & Account Manager Functions
let selectedStartupNetKey = defaultNetProfile.networkKey;
let selectedStartupNetName = "Nostr BBS";

let isStartupFlowActive = false;

async function openStartupFlow() {
  isStartupFlowActive = true;
  selectedStartupNetKey = state.networkKey || defaultNetProfile.networkKey;
  selectedStartupNetName = state.networkName || "Nostr BBS";
  showStartupStep(1);
  const modal = el.modalAccounts || document.getElementById("modal-accounts");
  if (modal) modal.classList.remove("hidden");
}

let currentStartupStep = 1;

function showStartupStep(step) {
  currentStartupStep = step;
  const step1 = el.stepNetworkSelection || document.getElementById("step-network-selection");
  const step2 = el.stepAccountSelection || document.getElementById("step-account-selection");
  const title = el.accountsModalTitle || document.getElementById("accounts-modal-title");
  const icon = el.accountsModalIcon || document.getElementById("accounts-modal-icon");
  const badge = el.accChosenNetBadge || document.getElementById("acc-chosen-net-badge");
  const closeBtn = document.getElementById("btn-close-modal-accounts");
  const footerEl = document.getElementById("modal-accounts-footer");

  if (step === 1) {
    if (step1) step1.classList.remove("hidden");
    if (step2) step2.classList.add("hidden");
    const step1Title = t("startup_step1_title");
    if (title) title.innerText = step1Title;
    if (icon) icon.innerText = step1Title.startsWith("🌐") ? "" : "🌐";
    if (closeBtn) closeBtn.style.display = "none";
    if (footerEl) footerEl.style.display = "none";
    loadAndRenderStartupNetworks();
  } else {
    if (step1) step1.classList.add("hidden");
    if (step2) step2.classList.remove("hidden");
    if (title) title.innerText = t("startup_step2_title");
    if (icon) icon.innerText = "👤";
    const mustSelectOrCreate = isStartupFlowActive || !state.profileName || state.profileName.toLowerCase() === "default";
    if (closeBtn) closeBtn.style.display = mustSelectOrCreate ? "none" : "";
    if (footerEl) footerEl.style.display = mustSelectOrCreate ? "none" : "";
    if (badge) {
      const isBBS = (selectedStartupNetKey === defaultNetProfile.networkKey);
      badge.innerText = isBBS ? `🌐 ${defaultNetProfile.networkName}` : `🔒 ${selectedStartupNetName}`;
    }
    switchAccountTab("accounts", true);
    loadAndRenderAccounts().then(() => {
      const hasAny = Array.isArray(cachedAccounts) && cachedAccounts.length > 0;
      if (mustSelectOrCreate && !hasAny) {
        switchAccountTab("create");
      }
    }).catch(() => {});
  }
}

async function loadAndRenderStartupNetworks() {
  const container = el.startupNetworksList || document.getElementById("startup-networks-list");
  if (!container) return;
  container.innerHTML = `<div class="empty-state">${t("startup_networks_loading")}</div>`;

  const res = await callGo("goGetSavedNetworksGlobal");
  let list = [];
  try {
    list = (typeof res === "string") ? JSON.parse(res) : (res || []);
  } catch (e) {
    list = [];
  }
  if (!list || list.length === 0) {
    list = [{ name: defaultNetProfile.networkName, key: defaultNetProfile.networkKey }];
  }

  container.innerHTML = "";
  list.forEach(net => {
    const isBBS = (net.key === defaultNetProfile.networkKey);
    const isLegacyPublic = (!isBBS && net.key === "nostr_bbs_network_v1");
    const isSelected = (net.key === selectedStartupNetKey);

    const card = document.createElement("div");
    card.className = "network-saved-item" + (isSelected ? " active" : "");
    card.style.cssText = "display: flex; justify-content: space-between; align-items: center; padding: 10px 12px; border-radius: 8px; border: 1px solid var(--border-color); background: rgba(255, 255, 255, 0.03); cursor: pointer; margin-bottom: 8px; transition: all 0.15s ease;";
    if (isSelected) {
      card.style.borderColor = "var(--color-gold)";
      card.style.background = "rgba(234, 179, 8, 0.08)";
    }

    const left = document.createElement("div");
    left.style.cssText = "display: flex; align-items: center; gap: 10px; min-width: 0;";

    const iconBox = document.createElement("div");
    iconBox.style.fontSize = "20px";
    iconBox.innerText = (isBBS || isLegacyPublic) ? "🌐" : "🔒";

    const infoBox = document.createElement("div");
    infoBox.style.cssText = "min-width: 0;";

    const rawNetName = isBBS ? defaultNetProfile.networkName : (isLegacyPublic ? "NOSTR.BBS" : (net.name || net.key));
    const shortNetName = (rawNetName.length > 24) ? (rawNetName.substring(0, 22) + "…") : rawNetName;

    const titleRow = document.createElement("div");
    titleRow.style.cssText = "font-weight: 600; font-size: 13px; color: var(--text-primary); display: flex; align-items: center; gap: 6px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 240px;";
    titleRow.title = rawNetName;
    titleRow.innerText = shortNetName;
    if (isBBS) {
      titleRow.innerHTML += `<span class="badge" style="background: rgba(34, 197, 94, 0.15); color: #86efac; font-size: 10px;">${t("startup_main_net_badge")}</span>`;
    }

    const keyRow = document.createElement("div");
    keyRow.style.cssText = "font-family: monospace; font-size: 11px; color: var(--text-dim); display: flex; align-items: center; gap: 6px; margin-top: 2px;";
    if (isBBS || isLegacyPublic) {
      keyRow.innerText = t("startup_bbs_space_desc");
    } else {
      const shortKey = (net.key && net.key.length > 18) ? (net.key.substring(0, 8) + "..." + net.key.substring(net.key.length - 6)) : (net.key || "");
      const keySpan = document.createElement("span");
      keySpan.innerHTML = `${t("startup_net_key_prefix")} <code style="background: rgba(255,255,255,0.06); padding: 1px 5px; border-radius: 4px; color: var(--color-gold); font-size: 11px;">${escapeHtml(shortKey)}</code>`;
      keyRow.appendChild(keySpan);

      const btnCopyKey = document.createElement("button");
      btnCopyKey.type = "button";
      btnCopyKey.className = "btn-icon-copy";
      btnCopyKey.style.cssText = "background: rgba(255,255,255,0.05); border: 1px solid var(--border-color); border-radius: 4px; cursor: pointer; font-size: 11px; padding: 2px 5px; color: var(--text-dim); line-height: 1; transition: all 0.15s ease;";
      btnCopyKey.title = t("startup_copy_key_title");
      btnCopyKey.innerText = "📋";
      btnCopyKey.addEventListener("click", (e) => {
        e.stopPropagation();
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(net.key);
        }
        btnCopyKey.innerText = "✓";
        btnCopyKey.style.color = "var(--color-green)";
        if (typeof showToast === "function") {
          showToast(t("startup_key_copied"), "success");
        }
        setTimeout(() => {
          btnCopyKey.innerText = "📋";
          btnCopyKey.style.color = "var(--text-dim)";
        }, 1500);
      });
      keyRow.appendChild(btnCopyKey);

      const btnQrKey = document.createElement("button");
      btnQrKey.type = "button";
      btnQrKey.className = "btn-icon-copy";
      btnQrKey.style.cssText = "background: rgba(255,255,255,0.05); border: 1px solid var(--border-color); border-radius: 4px; cursor: pointer; font-size: 11px; padding: 2px 6px; color: var(--color-gold); line-height: 1; transition: all 0.15s ease; margin-left: 4px;";
      btnQrKey.title = t("startup_show_qr_title");
      btnQrKey.innerText = "📱 QR";
      btnQrKey.addEventListener("click", (e) => {
        e.stopPropagation();
        openNetworkQrModal(net.key, net.name);
      });
      keyRow.appendChild(btnQrKey);
    }

    infoBox.appendChild(titleRow);
    infoBox.appendChild(keyRow);
    left.appendChild(iconBox);
    left.appendChild(infoBox);
    card.appendChild(left);

    const right = document.createElement("div");
    right.style.cssText = "display: flex; align-items: center; gap: 8px;";

    const btnSelect = document.createElement("button");
    btnSelect.type = "button";
    btnSelect.className = "btn btn-primary btn-sm";
    btnSelect.innerText = t("startup_btn_select");
    btnSelect.addEventListener("click", (e) => {
      e.stopPropagation();
      selectedStartupNetKey = net.key;
      selectedStartupNetName = rawNetName;
      showStartupStep(2);
    });
    right.appendChild(btnSelect);

    if (!isBBS) {
      const btnRemove = document.createElement("button");
      btnRemove.type = "button";
      btnRemove.className = "network-saved-btn-remove";
      btnRemove.title = t("startup_forget_net_title");
      btnRemove.innerText = "✕";
      btnRemove.addEventListener("click", async (e) => {
        e.stopPropagation();
        const ok = await showAppConfirm(t("startup_delete_net_title"), t("startup_delete_net_confirm", net.name || net.key), t("btn_delete"), true);
        if (ok) {
          await callGo("goRemoveSavedNetwork", net.key);
          if (selectedStartupNetKey === net.key) {
            selectedStartupNetKey = defaultNetProfile.networkKey;
            selectedStartupNetName = "Nostr BBS";
          }
          if (state.networkKey === net.key) {
            state.networkKey = defaultNetProfile.networkKey;
            state.networkName = "Nostr BBS";
            lastAreasKey = "";
            lastTreeKey = "";
            lastContactsKey = "";
            state.selectedMessageId = null;
            await syncStateWithBackend();
          }
          await loadAndRenderStartupNetworks();
          if (typeof showToast === "function") {
            showToast(t("startup_net_deleted"), "info");
          }
        }
      });
      right.appendChild(btnRemove);
    }

    card.appendChild(right);

    card.addEventListener("click", () => {
      selectedStartupNetKey = net.key;
      selectedStartupNetName = isBBS ? "Nostr BBS" : (net.name || net.key);
      showStartupStep(2);
    });

    container.appendChild(card);
  });
}

// Network URI & QR Helpers
function formatNetworkUri(key, name) {
  let cleanKey = (key || "").trim();
  cleanKey = cleanKey.replace(/^voq:\/\/net:/i, "")
                     .replace(/^voq:net:/i, "")
                     .replace(/^ngold:\/\/net:/i, "")
                     .replace(/^ngold:net:/i, "")
                     .replace(/^nostr:\/\/net:/i, "")
                     .replace(/^nostr:net:/i, "")
                     .replace(/^net:/i, "")
                     .replace(/^voq:\/\//i, "")
                     .replace(/^voq:/i, "")
                     .replace(/^ngold:\/\//i, "")
                     .replace(/^ngold:/i, "")
                     .trim();
  let uri = `voq:net:${cleanKey}`;
  if (name && name.trim()) {
    uri += `?name=${encodeURIComponent(name.trim())}`;
  }
  return uri;
}

function parseNetworkUri(raw) {
  if (!raw) return null;
  let str = raw.trim();
  const prefixes = ["voq://", "voq:", "ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"];
  for (const p of prefixes) {
    if (str.toLowerCase().startsWith(p)) {
      str = str.substring(p.length).trim();
      break;
    }
  }
  if (str.toLowerCase().startsWith("net:")) {
    str = str.substring(4).trim();
    const qIdx = str.indexOf("?");
    if (qIdx !== -1) {
      const key = str.substring(0, qIdx).trim();
      const query = str.substring(qIdx + 1);
      const params = new URLSearchParams(query);
      const name = params.get("name") || "";
      return { key, name };
    }
    return { key: str, name: "" };
  }
  return { key: str, name: "" };
}

function openNetworkQrModal(key, name) {
  const modal = el.modalQrCode || document.getElementById("modal-qr-code");
  if (!modal) return;

  const netName = (name || key || "Secret Network").trim();
  const uri = formatNetworkUri(key, name);

  const titleEl = document.getElementById("qr-modal-title");
  if (titleEl) titleEl.innerHTML = t("qr_net_title");

  const badgeEl = modal.querySelector(".qr-scheme-badge");
  if (badgeEl) badgeEl.style.display = "none";

  const hintEl = modal.querySelector(".qr-modal-body > div:last-child");
  if (hintEl) hintEl.innerText = t("qr_net_hint");

  if (el.qrUserNick) el.qrUserNick.innerText = netName;
  if (el.qrModalUri) {
    el.qrModalUri.innerText = uri;
    el.qrModalUri.style.display = "block";
    el.qrModalUri.onclick = () => {
      copyToClipboard(uri, t("qr_uri_copied"));
    };
  }

  const container = el.qrCodeCanvasContainer || document.getElementById("qr-code-canvas-container");
  if (container) {
    if (typeof window.generateQRCodeSVG === "function") {
      container.innerHTML = window.generateQRCodeSVG(uri, {
        cellSize: 6,
        margin: 3,
        darkColor: "#000000",
        lightColor: "#ffffff"
      });
    } else {
      container.innerHTML = `<p style="color: #ef4444; font-size: 12px;">QR module not loaded</p>`;
    }
  }

  if (el.btnCopyQrUri) {
    el.btnCopyQrUri.style.display = "inline-flex";
    el.btnCopyQrUri.onclick = () => {
      copyToClipboard(uri, t("qr_uri_copied"));
    };
  }
  const btnShareNetQr = document.getElementById("btn-share-qr-uri");
  if (btnShareNetQr) {
    btnShareNetQr.style.display = "none";
  }

  modal.classList.remove("hidden");
}

// QR Code Profile Modal Functions
function openQrCodeModal(pubkeyOrNpub, nickname) {
  const modal = el.modalQrCode || document.getElementById("modal-qr-code");
  if (!modal) return;

  const titleEl = document.getElementById("qr-modal-title");
  if (titleEl) titleEl.innerHTML = t("qr_profile_title");

  const badgeEl = modal.querySelector(".qr-scheme-badge");
  if (badgeEl) badgeEl.style.display = "none";

  const hintEl = modal.querySelector(".qr-modal-body > div:last-child");
  if (hintEl) hintEl.innerText = t("qr_profile_hint");

  const targetAddr = (pubkeyOrNpub || state.myNpub || state.myPubKey || "").trim();
  const nick = nickname || state.currentProfile || (el.myNickname ? el.myNickname.innerText : t("user_default"));

  const uri = targetAddr.startsWith("voq:") ? targetAddr : `voq:${targetAddr.replace(/^ngold:/i, "")}`;

  if (el.qrUserNick) el.qrUserNick.innerText = nick;
  if (el.qrModalUri) {
    el.qrModalUri.innerText = "";
    el.qrModalUri.style.display = "none";
    el.qrModalUri.onclick = null;
  }

  const container = el.qrCodeCanvasContainer || document.getElementById("qr-code-canvas-container");
  if (container) {
    if (typeof window.generateQRCodeSVG === "function") {
      container.innerHTML = window.generateQRCodeSVG(uri, {
        cellSize: 6,
        margin: 3,
        darkColor: "#000000",
        lightColor: "#ffffff"
      });
    } else {
      container.innerHTML = `<p style="color: #ef4444; font-size: 12px;">QR module not loaded</p>`;
    }
  }

  if (el.btnCopyQrUri) {
    el.btnCopyQrUri.style.display = "none";
    el.btnCopyQrUri.onclick = null;
  }
  const btnShareProfileQr = document.getElementById("btn-share-qr-uri");
  if (btnShareProfileQr) {
    btnShareProfileQr.style.display = "inline-flex";
    btnShareProfileQr.onclick = (e) => {
      const cleanUserTarget = targetAddr
        .replace(/^(voq|ngold|nostr):(\/\/)?/i, "")
        .replace(/^user\//i, "")
        .split("?")[0]
        .trim();
      if (cleanUserTarget && typeof window.voqShareDeepLink === "function") {
        window.voqShareDeepLink("user", cleanUserTarget, nick, !(e && e.altKey));
      }
    };
  }

  modal.classList.remove("hidden");
}

// QR Code Scanner State & Functions
let qrScannerState = {
  active: false,
  stream: null,
  animId: null,
  onSuccess: null
};

async function openQrScanner(onSuccess) {
  const modal = el.modalQrScanner || document.getElementById("modal-qr-scanner");
  if (!modal) return;

  qrScannerState.active = true;
  qrScannerState.onSuccess = onSuccess;
  modal.classList.remove("hidden");

  const statusEl = el.qrScannerStatus || document.getElementById("qr-scanner-status");
  if (statusEl) statusEl.innerText = "Connecting to camera...";

  const video = el.qrScannerVideo || document.getElementById("qr-scanner-video");

  try {
    if (navigator.mediaDevices && navigator.mediaDevices.getUserMedia) {
      let stream = null;
      try {
        stream = await navigator.mediaDevices.getUserMedia({
          video: { facingMode: "user", width: { ideal: 1280 }, height: { ideal: 720 } }
        });
      } catch (_) {
        try {
          stream = await navigator.mediaDevices.getUserMedia({ video: true });
        } catch (_) {
          stream = await navigator.mediaDevices.getUserMedia({
            video: { facingMode: "environment" }
          });
        }
      }

      if (stream && qrScannerState.active) {
        qrScannerState.stream = stream;
        if (video) {
          video.srcObject = stream;
          video.muted = true;
          video.playsInline = true;
          video.setAttribute("playsinline", "true");
          video.setAttribute("muted", "true");
          video.setAttribute("autoplay", "true");

          let started = false;
          const startScanning = () => {
            if (started) return;
            started = true;
            if (statusEl) statusEl.innerText = "Point QR code at camera";
            startQrScanningLoop();
          };

          video.onloadedmetadata = async () => {
            try { await video.play(); } catch (_) {}
            startScanning();
          };

          await video.play().catch(() => {});
          startScanning();
        }
      }
    } else {
      if (statusEl) statusEl.innerText = "Camera unavailable (getUserMedia not supported)";
    }
  } catch (err) {
    console.warn("Camera unavailable for QR scanning:", err);
    if (statusEl) {
      statusEl.innerHTML = `⚠️ Camera access: ${escapeHtml(err.message || err.name || "denied")}<br><span style="font-size: 10px; color: #94a3b8;">Allow camera access in macOS Settings or choose a file below</span>`;
    }
  }
}

function closeQrScanner() {
  qrScannerState.active = false;
  if (qrScannerState.animId) {
    cancelAnimationFrame(qrScannerState.animId);
    qrScannerState.animId = null;
  }
  if (qrScannerState.stream) {
    try {
      qrScannerState.stream.getTracks().forEach(track => track.stop());
    } catch (_) {}
    qrScannerState.stream = null;
  }
  const video = el.qrScannerVideo || document.getElementById("qr-scanner-video");
  if (video) {
    video.srcObject = null;
  }
  const modal = el.modalQrScanner || document.getElementById("modal-qr-scanner");
  if (modal) modal.classList.add("hidden");
}

function startQrScanningLoop() {
  if (!qrScannerState.active) return;

  const video = el.qrScannerVideo || document.getElementById("qr-scanner-video");
  const canvas = el.qrScannerCanvas || document.getElementById("qr-scanner-canvas");
  if (!video || !canvas) return;

  if (video.videoWidth > 0 && video.videoHeight > 0) {
    canvas.width = video.videoWidth;
    canvas.height = video.videoHeight;
    const ctx = canvas.getContext("2d", { willReadFrequently: true });
    ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
    const imageData = ctx.getImageData(0, 0, canvas.width, canvas.height);

    if (typeof window.jsQR === "function") {
      const code = window.jsQR(imageData.data, imageData.width, imageData.height, {
        inversionAttempts: "attemptBoth"
      });
      if (code && code.data) {
        if (processDecodedQrString(code.data)) {
          return; // Successfully processed and closed!
        }
      }
    }
  }

  qrScannerState.animId = requestAnimationFrame(startQrScanningLoop);
}

function processDecodedQrString(rawStr) {
  if (!rawStr || typeof rawStr !== "string") return false;
  let text = rawStr.trim();

  // Strip known scheme prefixes
  const lower = text.toLowerCase();
  for (const pfx of ["voq://", "voq:", "ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"]) {
    if (lower.startsWith(pfx)) {
      text = text.substring(pfx.length).trim();
      break;
    }
  }

  // Validate Nostr key / npub / hex pubkey
  const isNpub = /^npub1[0-9a-z]{58,}$/i.test(text);
  const isHex = /^[0-9a-fA-F]{64}$/.test(text);
  const isNprofile = /^nprofile1[0-9a-z]+$/i.test(text);

  if (isNpub || isHex || isNprofile || text.length >= 32) {
    const callback = qrScannerState.onSuccess;
    closeQrScanner();
    if (typeof callback === "function") {
      callback(text);
    }
    if (typeof showToast === "function") {
      showToast(`✅ QR code recognized: ${text.substring(0, 16)}...`, "success");
    }
    return true;
  }

  const statusEl = el.qrScannerStatus || document.getElementById("qr-scanner-status");
  if (statusEl) {
    statusEl.innerText = `Not a Nostr key: ${text.substring(0, 20)}...`;
  }
  return false;
}

function decodeQrFromImage(imgElement) {
  const canvas = el.qrScannerCanvas || document.getElementById("qr-scanner-canvas") || document.createElement("canvas");
  canvas.width = imgElement.naturalWidth || imgElement.width;
  canvas.height = imgElement.naturalHeight || imgElement.height;
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  ctx.drawImage(imgElement, 0, 0, canvas.width, canvas.height);
  const imageData = ctx.getImageData(0, 0, canvas.width, canvas.height);

  if (typeof window.jsQR === "function") {
    const code = window.jsQR(imageData.data, imageData.width, imageData.height, {
      inversionAttempts: "attemptBoth"
    });
    if (code && code.data) {
      return processDecodedQrString(code.data);
    }
  }
  return false;
}

function handleQrImageFile(file) {
  if (!file || !file.type.startsWith("image/")) {
    if (typeof showToast === "function") showToast(t("please_select_image_file"), "warning");
    return;
  }
  const reader = new FileReader();
  reader.onload = (e) => {
    const img = new Image();
    img.onload = () => {
      const ok = decodeQrFromImage(img);
      if (!ok) {
        if (typeof showToast === "function") {
          showToast("❌ QR code not found in image", "error");
        } else {
          alert("QR code not found in image");
        }
      }
    };
    img.src = e.target.result;
  };
  reader.readAsDataURL(file);
}

// Setup QR Scanner fallback inputs & drag/paste
function setupQrScannerFallbacks() {
  const qrFileInput = document.getElementById("qr-file-input");
  if (qrFileInput) {
    qrFileInput.addEventListener("change", (e) => {
      if (e.target.files && e.target.files[0]) {
        handleQrImageFile(e.target.files[0]);
        e.target.value = "";
      }
    });
  }

  const btnQrPaste = document.getElementById("btn-qr-paste");
  if (btnQrPaste) {
    btnQrPaste.addEventListener("click", async () => {
      try {
        if (navigator.clipboard && navigator.clipboard.read) {
          const items = await navigator.clipboard.read();
          for (const item of items) {
            for (const type of item.types) {
              if (type.startsWith("image/")) {
                const blob = await item.getType(type);
                handleQrImageFile(blob);
                return;
              }
            }
          }
        }
        if (navigator.clipboard && navigator.clipboard.readText) {
          const text = await navigator.clipboard.readText();
          if (text && (text.includes("npub1") || text.includes("voq:") || text.includes("ngold:") || text.includes("nostr:"))) {
            if (processDecodedQrString(text)) return;
          }
        }
        if (typeof showToast === "function") showToast("Clipboard does not contain a QR image or voq/ngold/npub address", "warning");
      } catch (err) {
        if (typeof showToast === "function") showToast("Use ⌘+V / Ctrl+V to paste a screenshot", "info");
      }
    });
  }

  const qrViewport = document.getElementById("qr-scanner-viewport");
  if (qrViewport) {
    qrViewport.addEventListener("dragover", (e) => {
      e.preventDefault();
      qrViewport.classList.add("drag-over");
    });
    qrViewport.addEventListener("dragleave", () => {
      qrViewport.classList.remove("drag-over");
    });
    qrViewport.addEventListener("drop", (e) => {
      e.preventDefault();
      qrViewport.classList.remove("drag-over");
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0]) {
        handleQrImageFile(e.dataTransfer.files[0]);
      }
    });
  }

  window.addEventListener("paste", (e) => {
    if (!qrScannerState.active) return;
    if (e.clipboardData && e.clipboardData.items) {
      for (const item of e.clipboardData.items) {
        if (item.type.indexOf("image") !== -1) {
          const file = item.getAsFile();
          handleQrImageFile(file);
          return;
        }
      }
      const text = e.clipboardData.getData("text");
      if (text && (text.includes("npub1") || text.includes("voq:") || text.includes("ngold:") || text.includes("nostr:"))) {
        processDecodedQrString(text);
      }
    }
  });
}
setupQrScannerFallbacks();

// Account Manager Functions
async function openAccountsModal(startWithCreate = false) {
  isStartupFlowActive = false;
  const modal = el.modalAccounts || document.getElementById("modal-accounts");
  if (!modal) return;
  selectedStartupNetKey = state.networkKey || defaultNetProfile.networkKey;
  selectedStartupNetName = state.networkName || "Nostr BBS";
  showStartupStep(2);
  if (startWithCreate) {
    switchAccountTab("create");
  } else {
    switchAccountTab("accounts");
    await loadAndRenderAccounts();
  }
  modal.classList.remove("hidden");
}

function switchAccountTab(tab, skipLoad = false) {
  if (tab === "create") {
    if (el.tabBtnCreateAccount) el.tabBtnCreateAccount.classList.add("active");
    if (el.tabBtnMyAccounts) el.tabBtnMyAccounts.classList.remove("active");
    if (el.tabContentCreateAccount) el.tabContentCreateAccount.classList.remove("hidden");
    if (el.tabContentAccounts) el.tabContentAccounts.classList.add("hidden");
    if (el.accNickInput) {
      el.accNickInput.value = "";
      el.accNickInput.focus();
    }
    if (el.accNickValidationMsg) {
      el.accNickValidationMsg.className = "validation-msg hidden";
      el.accNickValidationMsg.innerText = "";
    }
    loadAndRenderDiscoveredUsers();
  } else {
    if (el.tabBtnMyAccounts) el.tabBtnMyAccounts.classList.add("active");
    if (el.tabBtnCreateAccount) el.tabBtnCreateAccount.classList.remove("active");
    if (el.tabContentAccounts) el.tabContentAccounts.classList.remove("hidden");
    if (el.tabContentCreateAccount) el.tabContentCreateAccount.classList.add("hidden");
    if (!skipLoad) {
      loadAndRenderAccounts();
    }
  }
}

async function loadAndRenderDiscoveredUsers() {
  const section = el.accDiscoveredSection || document.getElementById("acc-discovered-users-section");
  const listEl = el.accDiscoveredList || document.getElementById("acc-discovered-users-list");
  const countEl = el.accDiscoveredCount || document.getElementById("acc-discovered-count");
  if (!section || !listEl) return;

  const res = await callGo("goGetDiscoveredUsers");
  if (!res || !res.ok || !res.users || res.users.length === 0) {
    section.classList.add("hidden");
    return;
  }

  const users = res.users;
  if (countEl) countEl.innerText = users.length;
  section.classList.remove("hidden");

  listEl.innerHTML = "";
  users.forEach(u => {
    const row = document.createElement("div");
    row.style.cssText = "display: flex; justify-content: space-between; align-items: center; padding: 4px 8px; border-radius: 4px; background: rgba(255, 255, 255, 0.04); font-size: 11px; font-family: monospace; cursor: pointer;";
    row.title = "Click to insert nickname";

    const left = document.createElement("div");
    left.style.cssText = "display: flex; align-items: center; gap: 6px;";
    left.innerHTML = `<span style="color: var(--color-gold); font-weight: bold;">👤 ${escapeHtml(u.nickname)}</span><span class="text-muted" style="font-size: 10px;">(${escapeHtml(u.source || "BBS")})</span>`;

    const right = document.createElement("div");
    right.innerHTML = `<span class="badge" style="background: rgba(239, 68, 68, 0.2); color: #fca5a5; font-size: 9px; padding: 2px 5px; border-radius: 3px;">Busy</span>`;

    row.appendChild(left);
    row.appendChild(right);

    row.addEventListener("click", () => {
      if (el.accNickInput) {
        el.accNickInput.value = u.nickname;
        el.accNickInput.focus();
        validateAccountNickname(u.nickname);
      }
    });

    listEl.appendChild(row);
  });
}

let cachedAccounts = [];
let cachedCurrentProfile = "";
let cachedCurrentNet = "";

function setupAccountsFilterListeners() {
  const searchInput = document.getElementById("acc-search-input");
  const netFilter = document.getElementById("acc-net-filter");

  if (searchInput && !searchInput.dataset.hasListener) {
    searchInput.dataset.hasListener = "1";
    searchInput.addEventListener("input", () => renderAccountsList());
  }
  if (netFilter && !netFilter.dataset.hasListener) {
    netFilter.dataset.hasListener = "1";
    netFilter.addEventListener("change", () => renderAccountsList());
  }
}

async function loadAndRenderAccounts() {
  const container = el.accountsListContainer || document.getElementById("accounts-list-container");
  if (!container) return;
  container.innerHTML = `<div class="empty-state">${t("accounts_loading")}</div>`;

  const res = await callGo("goGetAccounts");
  if (!res || !res.ok) {
    container.innerHTML = `<div class="empty-state">${t("accounts_load_error")}</div>`;
    return;
  }

  cachedAccounts = res.accounts || [];
  cachedCurrentProfile = res.current_profile || "";
  cachedCurrentNet = res.current_net || state.networkKey || defaultNetProfile.networkKey;

  setupAccountsFilterListeners();
  renderAccountsList();
}

function renderAccountsList() {
  const container = el.accountsListContainer || document.getElementById("accounts-list-container");
  if (!container) return;

  const searchInput = document.getElementById("acc-search-input");
  const netFilter = document.getElementById("acc-net-filter");

  const query = (searchInput ? searchInput.value : "").trim().toLowerCase();
  const netChoice = netFilter ? netFilter.value : "active";

  if (cachedAccounts.length === 0) {
    container.innerHTML = `
      <div class="empty-state">
        <p style="margin-bottom: 8px;">${t("accounts_none_found_hint")}</p>
        <button type="button" class="btn btn-primary btn-sm" id="btn-create-first-acc">
          ${t("accounts_create_first")}
        </button>
      </div>
    `;
    const btnFirst = document.getElementById("btn-create-first-acc");
    if (btnFirst) btnFirst.addEventListener("click", () => switchAccountTab("create"));
    return;
  }

  const isDefaultBbs = (k) => {
    return !k || k === defaultNetProfile.networkKey || k === "Public Nostr BBS" || k === "Nostr BBS";
  };

  const filtered = cachedAccounts.filter(acc => {
    // 1. Network filter
    if (netChoice === "active") {
      const targetNet = selectedStartupNetKey || cachedCurrentNet || defaultNetProfile.networkKey;
      if (isDefaultBbs(targetNet)) {
        if (!isDefaultBbs(acc.network_key)) return false;
      } else {
        if ((acc.network_key || "").toLowerCase() !== targetNet.toLowerCase()) return false;
      }
    }
    // 2. Search query filter
    if (query) {
      const nick = (acc.nickname || "").toLowerCase();
      const prof = (acc.profile_name || "").toLowerCase();
      const npub = (acc.npub || "").toLowerCase();
      const net = (acc.network_name || acc.network_key || "").toLowerCase();
      if (!nick.includes(query) && !prof.includes(query) && !npub.includes(query) && !net.includes(query)) {
        return false;
      }
    }
    return true;
  });

  if (filtered.length === 0) {
    container.innerHTML = `
      <div class="empty-state">
        <p style="margin-bottom: 8px;">${t("accounts_none_found")}</p>
        ${netChoice === "active" ? `<button type="button" class="btn btn-secondary btn-sm" id="btn-show-all-nets">${t("accounts_show_all_nets")}</button>` : ''}
      </div>
    `;
    const btnShowAll = document.getElementById("btn-show-all-nets");
    if (btnShowAll && netFilter) {
      btnShowAll.addEventListener("click", () => {
        netFilter.value = "all";
        renderAccountsList();
      });
    }
    return;
  }

  container.innerHTML = "";
  filtered.forEach(acc => {
    const targetNetKey = selectedStartupNetKey || acc.network_key || defaultNetProfile.networkKey;
    const isSameProfile = (acc.profile_name.toLowerCase() === (cachedCurrentProfile || "").toLowerCase());
    const isSameNet = isDefaultBbs(targetNetKey) ? isDefaultBbs(cachedCurrentNet) : ((targetNetKey || "").toLowerCase() === (cachedCurrentNet || "").toLowerCase());
    const isCurrent = isSameProfile && isSameNet;

    const card = document.createElement("div");
    card.className = "account-card" + (isCurrent ? " active" : "");

    const left = document.createElement("div");
    left.className = "account-card-left";

    const avatar = document.createElement("div");
    avatar.className = "account-card-avatar";
    avatar.innerText = "👤";

    const info = document.createElement("div");
    info.className = "account-card-info";

    const nickRow = document.createElement("div");
    nickRow.className = "account-card-nick";
    nickRow.innerHTML = `<span>${escapeHtml(acc.nickname)}</span>`;
    if (isCurrent) {
      nickRow.innerHTML += `<span class="badge" style="background: rgba(34, 197, 94, 0.2); color: #86efac; font-size: 10px;">${t("accounts_current_badge")}</span>`;
    }

    const npubShort = acc.npub ? (acc.npub.substring(0, 10) + "..." + acc.npub.substring(acc.npub.length - 4)) : "";
    const npubRow = document.createElement("div");
    npubRow.className = "account-card-npub";
    npubRow.innerText = npubShort;
    if (acc.npub) {
      npubRow.style.cursor = "pointer";
      npubRow.title = t("accounts_copy_npub_title", acc.npub);
      npubRow.onclick = (e) => {
        e.stopPropagation();
        copyToClipboard(acc.npub, t("accounts_npub_copied"));
      };
    }

    const netRow = document.createElement("div");
    netRow.className = "account-card-net";
    const netIcon = (acc.network_key === defaultNetProfile.networkKey) ? "🌐" : "🔒";
    const netName = acc.network_name || acc.network_key || "Nostr BBS Global";
    netRow.innerHTML = `<span>${netIcon} ${escapeHtml(netName)}</span>`;

    info.appendChild(nickRow);
    info.appendChild(npubRow);
    info.appendChild(netRow);

    left.appendChild(avatar);
    left.appendChild(info);
    card.appendChild(left);

    let isAccountSelecting = false;
    const handleAccountSelect = async () => {
      if (isAccountSelecting) return;
      isAccountSelecting = true;

      card.classList.add("loading-active");
      btnLogin.disabled = true;
      btnLogin.innerHTML = `<span class="inline-spinner"></span> ${t("accounts_btn_logging_in")}`;

      const modal = el.modalAccounts || document.getElementById("modal-accounts");
      const effectiveNetKey = selectedStartupNetKey || acc.network_key || defaultNetProfile.networkKey;
      const needsSwitch = !isSameProfile || !isSameNet;
      const nickName = acc.nickname || acc.profile_name || t("user_default");

      await showProfileLoading(
        t("accounts_loading_profile", nickName),
        t("accounts_login_title", nickName)
      );

      isStartupFlowActive = false;
      if (modal) modal.classList.add("hidden");
      await callGo("goDismissStartupPicker");
      lastAreasKey = "";
      lastTreeKey = "";
      lastContactsKey = "";

      state.currentProfile = acc.nickname || acc.profile_name;
      state.networkKey = effectiveNetKey;
      selectedStartupNetKey = effectiveNetKey;
      state.selectedMessageId = null;
      if (el.currentProfileNick) el.currentProfileNick.innerText = state.currentProfile;

      try {
        if (needsSwitch) {
          updateProfileLoadingStatus(t("accounts_switching_db"));
          let swRes = await callGo("goSwitchProfileAsync", acc.profile_name, effectiveNetKey);
          if (swRes && swRes.ok && swRes.job_id) {
            const jobId = swRes.job_id;
            let done = false;
            let attempts = 0;
            while (!done && attempts < 120) {
              await new Promise((r) => setTimeout(r, 40));
              attempts++;
              const st = await callGo("goGetSwitchProfileStatus", jobId);
              if (st && st.ok) {
                if (st.status) updateProfileLoadingStatus(st.status);
                if (st.done) {
                  done = true;
                  if (!st.success) {
                    const errStr = st.error || "Failed";
                    if (errStr.includes("database encryption key mismatch") || errStr.includes("verification failed") || errStr.includes("locked with an unknown key")) {
                      await hideProfileLoading();
                      const choice = await promptDatabaseKeyMismatch(errStr, acc.profile_name, effectiveNetKey);
                      if (choice) {
                        await syncStateWithBackend();
                        await initPrivacyModeUI();
                        await initContentSecurityUI();
                        await initProfileSecurityUI();
                      }
                      return;
                    }
                    await showAppAlert("❌ " + t("accounts_load_error"), errStr);
                    return;
                  }
                }
              }
            }
            if (!done) {
              await showAppAlert("❌ " + t("accounts_load_error"), "Timeout switching profile");
              return;
            }
          } else {
            swRes = await callGo("goSwitchProfile", acc.profile_name, effectiveNetKey);
            if (swRes && !swRes.ok) {
              const errStr = (swRes && swRes.error) || "Failed";
              if (errStr.includes("database encryption key mismatch") || errStr.includes("verification failed") || errStr.includes("locked with an unknown key")) {
                await hideProfileLoading();
                const choice = await promptDatabaseKeyMismatch(errStr, acc.profile_name, effectiveNetKey);
                if (choice) {
                  await syncStateWithBackend();
                  await initPrivacyModeUI();
                  await initContentSecurityUI();
                  await initProfileSecurityUI();
                }
                return;
              }
              await showAppAlert("❌ " + t("accounts_load_error"), errStr);
              return;
            }
          }
        }
        updateProfileLoadingStatus(t("accounts_syncing"));
        await syncStateWithBackend();
        await initPrivacyModeUI();
        await initContentSecurityUI();
        await initProfileSecurityUI();
      } catch (err) {
        console.error("Profile switch failed:", err);
      } finally {
        await hideProfileLoading();
        isAccountSelecting = false;
        card.classList.remove("loading-active");
        btnLogin.disabled = false;
        btnLogin.innerText = isCurrent ? t("accounts_btn_select") : t("accounts_btn_login");
      }
    };

    const actions = document.createElement("div");
    actions.className = "account-card-actions";

    const btnLogin = document.createElement("button");
    btnLogin.type = "button";
    btnLogin.className = "btn btn-primary btn-sm";
    btnLogin.innerText = isCurrent ? t("accounts_btn_select") : t("accounts_btn_login");
    btnLogin.addEventListener("click", async (e) => {
      e.stopPropagation();
      await handleAccountSelect();
    });
    actions.appendChild(btnLogin);

    if (acc.npub || acc.pubkey) {
      const btnQr = document.createElement("button");
      btnQr.type = "button";
      btnQr.className = "btn btn-secondary btn-sm";
      btnQr.title = "Show profile QR code (voq:)";
      btnQr.innerText = "📱 QR";
      btnQr.addEventListener("click", (e) => {
        e.stopPropagation();
        openQrCodeModal(acc.npub || acc.pubkey, acc.nickname || acc.profile_name);
      });
      actions.appendChild(btnQr);
    }

    if (!isCurrent) {
      const btnDelete = document.createElement("button");
      btnDelete.type = "button";
      btnDelete.className = "network-saved-btn-remove";
      btnDelete.title = "Delete profile from this PC";
      btnDelete.innerText = "🗑";
      btnDelete.addEventListener("click", async (e) => {
        e.stopPropagation();
        const ok = await showAppConfirm("🗑️ Delete Profile", `Delete profile "${acc.nickname}" from this computer?`, "Delete", true);
        if (ok) {
          await callGo("goDeleteAccount", acc.profile_name);
          await loadAndRenderAccounts();
        }
      });
      actions.appendChild(btnDelete);
    }

    card.appendChild(actions);

    card.addEventListener("click", async () => {
      await handleAccountSelect();
    });

    container.appendChild(card);
  });
}

// Kill-list & Moderation Functions
async function loadKillListData() {
  const res = await callGo("goGetBlockedUsers");
  if (res && res.ok) {
    state.blockedUsers = res.users || [];
    state.blockedPKs = {};
    state.blockedUsers.forEach(u => {
      if (u.pubkey) state.blockedPKs[u.pubkey.toLowerCase()] = u;
    });
    if (el.killListCount) {
      el.killListCount.innerText = state.blockedUsers.length;
    }
  }
}

async function openKillListModal() {
  await loadKillListData();
  renderKillList();
  if (el.modalKillList) {
    el.modalKillList.classList.remove("hidden");
  }
}

function renderKillList() {
  if (!el.killListContainer) return;
  if (!state.blockedUsers || state.blockedUsers.length === 0) {
    el.killListContainer.innerHTML = '<div class="empty-state">Blacklist is empty</div>';
    return;
  }

  el.killListContainer.innerHTML = "";
  state.blockedUsers.forEach(u => {
    const row = document.createElement("div");
    row.style.cssText = "display: flex; justify-content: space-between; align-items: center; background: var(--bg-surface); padding: 10px 14px; border-radius: 6px; border: 1px solid var(--border-color); gap: 10px;";

    const typeBadge = u.is_moderator_ban 
      ? `<span class="badge" style="background: rgba(239, 68, 68, 0.2); color: #fca5a5; border: 1px solid var(--accent-danger);">⚖️ Moderator ${escapeHtml(u.area || "")}</span>` 
      : `<span class="badge" style="background: rgba(59, 130, 246, 0.15); color: #93c5fd;">🚫 Personal ban</span>`;

    const dateStr = u.blocked_at ? new Date(u.blocked_at * 1000).toLocaleString() : "";
    const shortPK = u.pubkey ? (u.pubkey.substring(0, 12) + "…") : "";

    row.innerHTML = `
      <div style="min-width: 0; flex: 1;">
        <div style="display: flex; align-items: center; gap: 8px; margin-bottom: 3px;">
          <span style="font-weight: 600; font-size: 13px;">${escapeHtml(u.nick || "Unnamed")}</span>
          ${typeBadge}
        </div>
        <div style="font-family: var(--font-mono); font-size: 11px; color: var(--text-dim); margin-bottom: 2px;">${shortPK}</div>
        ${u.reason ? `<div style="font-size: 11px; color: var(--text-muted); font-style: italic;">«${escapeHtml(u.reason)}»</div>` : ""}
        ${dateStr ? `<div style="font-size: 10px; color: var(--text-dim);">${dateStr}</div>` : ""}
      </div>
      <button type="button" class="btn btn-secondary btn-sm btn-unblock-user" data-pk="${escapeHtml(u.pubkey)}" title="${(window.i18n && window.i18n.t('unblock_author_title')) || 'Unblock author and restore messages'}">
        ✓ ${(window.i18n && window.i18n.t('btn_unblock')) || 'Unblock'}
      </button>
    `;

    row.querySelector(".btn-unblock-user").addEventListener("click", async (e) => {
      const pk = e.currentTarget.dataset.pk;
      const res = await callGo("goUnblockAuthor", pk);
      if (res && res.ok) {
        await loadKillListData();
        renderKillList();
        lastTreeKey = "";
        await syncStateWithBackend();
        if (state.selectedMessage) {
          renderReader(state.selectedMessage);
        }
      }
    });

    el.killListContainer.appendChild(row);
  });
}

/* ========================================================
   Secret Groups & Zero-Knowledge Ephemeral Conference
   ======================================================== */
const sgState = {
  groups: [],
  activeGroupId: null,
  activeGroup: null,
  messages: [],
  voiceState: { is_connected: false, speakers: [] },
  pendingAttachPath: null,
  pendingAttachName: null,
  isVoiceMuted: false,
  isPTTActive: false,
};

window.onSecretGroupMessage = async function() {
  if (sgState.activeGroupId) {
    await loadSecretGroupMessages(sgState.activeGroupId);
  }
};

window.onSecretGroupsUpdated = async function() {
  await syncSecretGroups();
};

window.onSecretGroupVoiceState = function(state) {
  if (!state) return;
  sgState.voiceState = state;
  renderSecretGroupVoiceBar(state);
  renderSecretGroupsList();
};

let lastSecretGroupsRenderKey = "";

window.syncSecretGroups = async function() {
  try {
    const res = await callGo("goSecretGroupsList");
    if (res && res.ok && Array.isArray(res.groups)) {
      // Deterministic sort on client side as well:
      // 1. Active voice calls at the top
      // 2. Unread messages
      // 3. Last message timestamp or creation timestamp (descending)
      // 4. Stable tie-breaker by Title, then ID
      res.groups.sort((a, b) => {
        const vA = (a.is_active_voice || (sgState.voiceState.is_connected && sgState.voiceState.group_id === a.id)) ? 1 : 0;
        const vB = (b.is_active_voice || (sgState.voiceState.is_connected && sgState.voiceState.group_id === b.id)) ? 1 : 0;
        if (vA !== vB) return vB - vA;
        const uA = (a.unread_count > 0) ? 1 : 0;
        const uB = (b.unread_count > 0) ? 1 : 0;
        if (uA !== uB) return uB - uA;
        const tA = a.last_message_ts || (a.messages && a.messages.length > 0 ? a.messages[a.messages.length - 1].timestamp : (a.created_at || 0));
        const tB = b.last_message_ts || (b.messages && b.messages.length > 0 ? b.messages[b.messages.length - 1].timestamp : (b.created_at || 0));
        if (tA !== tB) return tB - tA;
        const cmp = (a.title || "").localeCompare(b.title || "");
        if (cmp !== 0) return cmp;
        return (a.id || "").localeCompare(b.id || "");
      });

      sgState.groups = res.groups;
      renderSecretGroupsList();
      const countEl = document.getElementById("secret-groups-count");
      if (countEl) countEl.innerText = res.groups.length;

      if (sgState.activeGroupId) {
        sgState.activeGroup = res.groups.find(g => g.id === sgState.activeGroupId) || null;
        if (sgState.activeGroup) {
          updateSecretGroupHeaderMeta(sgState.activeGroup);
        }
      }
    }
  } catch (e) {
    console.error("syncSecretGroups error:", e);
  }
};

function getSecretGroupRulesVersion(g) {
  return (g && Number(g.rules_version) >= 2) ? Number(g.rules_version) : 1;
}

function getLocalPubkeyLower() {
  return ((state && (state.myPubKey || state.myPubkey || state.pubHex || (state.account && state.account.pub_hex))) || "").trim().toLowerCase();
}

function isLocalSecretGroupAdmin(g) {
  if (!g || !g.members) return false;
  const myPK = getLocalPubkeyLower();
  if (!myPK) return false;
  for (const [k, mem] of Object.entries(g.members)) {
    if (!mem) continue;
    const pk = ((mem.pubkey || k) || "").trim().toLowerCase();
    if (pk === myPK) {
      return (mem.role || "").trim().toLowerCase() === "admin";
    }
  }
  return false;
}

function updateSecretGroupHeaderMeta(g) {
  if (!g) return;
  const rulesVer = getSecretGroupRulesVersion(g);
  const strictSig = Boolean(g.require_env_sig);
  const badgeEl = document.getElementById("sg-rules-badge");
  if (badgeEl) {
    badgeEl.innerText = strictSig ? `v${rulesVer} 🔐` : `v${rulesVer}`;
    badgeEl.title = rulesVer >= 2
      ? (strictSig ? "Rules v2 (Admin-governed, Strict Author Signatures)" : "Rules v2 (Admin-governed)")
      : "Rules v1 (Legacy)";
    badgeEl.style.background = rulesVer >= 2 ? "rgba(16, 185, 129, 0.2)" : "rgba(148, 163, 184, 0.2)";
    badgeEl.style.color = rulesVer >= 2 ? "#34d399" : "#94a3b8";
    badgeEl.style.border = rulesVer >= 2 ? "1px solid rgba(16, 185, 129, 0.45)" : "1px solid rgba(148, 163, 184, 0.35)";
  }
  const isAdmin = isLocalSecretGroupAdmin(g);
  const btnUpgrade = document.getElementById("sg-btn-upgrade-v2");
  if (btnUpgrade) {
    if (rulesVer < 2 && isAdmin) {
      btnUpgrade.classList.remove("hidden");
    } else {
      btnUpgrade.classList.add("hidden");
    }
  }
  const btnEnableEnvSig = document.getElementById("sg-btn-enable-env-sig");
  if (btnEnableEnvSig) {
    if (rulesVer >= 2 && isAdmin && !strictSig) {
      btnEnableEnvSig.classList.remove("hidden");
    } else {
      btnEnableEnvSig.classList.add("hidden");
    }
  }
  const btnInvite = document.getElementById("sg-btn-invite");
  if (btnInvite) {
    if (rulesVer >= 2 && !isAdmin) {
      btnInvite.classList.add("hidden");
    } else {
      btnInvite.classList.remove("hidden");
    }
  }
  const subEl = document.getElementById("sg-chat-subtitle");
  const memberCount = g.members ? Object.keys(g.members).length : 0;
  if (subEl) subEl.innerText = t("sg_members_count_format", memberCount);
}

function renderSecretGroupsList(force = false) {
  const listEl = document.getElementById("secret-groups-list");
  if (!listEl) return;

  const currentKey = (sgState.groups || []).map(g => {
    const isVoiceActive = g.is_active_voice || (sgState.voiceState.is_connected && sgState.voiceState.group_id === g.id);
    const memberCount = g.members ? Object.keys(g.members).length : 0;
    const rv = getSecretGroupRulesVersion(g);
    const strictSig = g.require_env_sig ? 1 : 0;
    return `${g.id}:${g.title}:${g.unread_count}:${memberCount}:${isVoiceActive ? 1 : 0}:v${rv}:sig${strictSig}`;
  }).join("|") + "|" + (sgState.activeGroupId || "") + "|" + (sgState.voiceState.is_connected ? sgState.voiceState.group_id : "");

  if (!force && currentKey === lastSecretGroupsRenderKey) {
    return; // Don't wipe DOM and redraw every 1s if nothing changed
  }
  lastSecretGroupsRenderKey = currentKey;

  listEl.innerHTML = "";

  if (sgState.groups.length === 0) {
    listEl.innerHTML = `<div style="padding: 8px 12px; font-size: 11px; color: var(--text-muted); font-style: italic;">${t("sg_empty_groups")}</div>`;
    return;
  }

  sgState.groups.forEach(g => {
    const item = document.createElement("div");
    item.className = "sg-item" + (sgState.activeGroupId === g.id ? " active" : "");
    const memberCount = g.members ? Object.keys(g.members).length : 0;
    const isVoiceActive = g.is_active_voice || (sgState.voiceState.is_connected && sgState.voiceState.group_id === g.id);
    const rv = getSecretGroupRulesVersion(g);
    const rvColor = rv >= 2 ? "#34d399" : "#94a3b8";
    const rvLabel = g.require_env_sig ? `v${rv} 🔐` : `v${rv}`;

    item.innerHTML = `
      <div class="sg-item-left">
        <span class="sg-item-icon">${isVoiceActive ? "🎙️" : "🔒"}</span>
        <div style="min-width: 0;">
          <div class="sg-item-title">${escapeHtml(g.title || t("sg_default_title"))} <span style="font-size: 9px; font-weight: 700; color: ${rvColor}; margin-left: 4px;">${rvLabel}</span></div>
          <div style="font-size: 10px; color: var(--text-muted); font-family: var(--font-mono);">${t("sg_members_short_format", memberCount)}</div>
        </div>
      </div>
      <div class="sg-item-meta">
        ${isVoiceActive ? `<span class="sg-voice-pill">${t("sg_on_air_badge")}</span>` : ""}
        ${g.unread_count > 0 ? `<span class="badge" style="background: var(--gold-primary, #eab308); color: #000; font-weight: 700;">+${g.unread_count}</span>` : ""}
      </div>
    `;

    item.addEventListener("click", () => {
      openSecretGroupChat(g.id);
    });

    listEl.appendChild(item);
  });
  if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
}

async function openSecretGroupChat(groupId) {
  const g = sgState.groups.find(x => x.id === groupId);
  if (!g) return;
  sgState.activeGroupId = groupId;
  sgState.activeGroup = g;

  if (typeof setStageMode === "function") setStageMode("sg");
  const groupsModal = document.getElementById("modal-groups-directory");
  if (groupsModal) groupsModal.classList.add("hidden");

  const stage = document.getElementById("stage-sg-view");
  const titleEl = document.getElementById("sg-chat-title");
  const sgBackBtn = document.getElementById("sg-btn-back");
  if (sgBackBtn) {
    sgBackBtn.onclick = () => {
      sgState.activeGroupId = null;
      sgState.activeGroup = null;
      if (typeof setStageMode === "function") setStageMode("conference");
    };
  }

  if (titleEl) titleEl.innerText = "🔒 " + (g.title || t("sg_default_title"));
  updateSecretGroupHeaderMeta(g);

  clearSecretGroupAttach();
  if (stage) stage.classList.remove("hidden");

  try {
    const vRes = await callGo("goSecretGroupVoiceState");
    if (vRes && vRes.ok && vRes.state) {
      sgState.voiceState = vRes.state;
      renderSecretGroupVoiceBar(vRes.state);
    }
  } catch (_) {}

  await loadSecretGroupMessages(groupId);
  renderSecretGroupsList(true);
  if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
}

async function loadSecretGroupMessages(groupId) {
  if (sgState.activeGroupId !== groupId) return;
  const res = await callGo("goSecretGroupMessages", groupId);
  if (res && res.ok && Array.isArray(res.messages)) {
    sgState.messages = res.messages;
    renderSecretGroupMessages(res.messages);
  }
}

function renderSecretGroupMessages(messages) {
  const container = document.getElementById("sg-chat-messages-container");
  if (!container) return;
  container.innerHTML = "";

  if (messages.length === 0) {
    container.innerHTML = `
      <div style="display: flex; flex-direction: column; align-items: center; justify-content: center; height: 100%; color: var(--text-muted); text-align: center; padding: 20px;">
        <div style="font-size: 32px; margin-bottom: 8px;">🔒</div>
        <div style="font-weight: 600; font-size: 13px; margin-bottom: 4px;">${t("sg_group_protected")}</div>
        <div style="font-size: 11px; max-width: 260px;">${t("sg_group_protected_desc")}</div>
      </div>
    `;
    return;
  }

  messages.forEach(msg => {
    const isSelf = msg.is_self;
    const bubble = document.createElement("div");
    bubble.className = "chat-msg-row " + (isSelf ? "self" : "peer");

    const timeStr = msg.timestamp ? new Date(msg.timestamp * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : "";
    const senderNick = msg.sender_nick || t("sg_participant");

    let attachHTML = "";
    if (msg.attachment) {
      const att = msg.attachment;
      const sizeStr = formatBytesJS(att.file_size);
      const ext = (att.file_name || "").split('.').pop().toLowerCase();
      const isImg = ["jpg", "jpeg", "png", "gif", "webp", "bmp", "svg"].includes(ext);
      const hasLocal = Boolean(att.local_path);
      const hasThumb = Boolean(att.thumb_b64);

      if (isImg && (hasLocal || hasThumb)) {
        const thumbSrc = hasThumb ? `data:image/jpeg;base64,${att.thumb_b64}` : "";
        attachHTML = `
          <div class="sg-img-card" style="margin-top: 6px;">
            <div class="sg-img-preview-container" data-local-path="${escapeHtml(att.local_path || "")}" style="border-radius: 8px; overflow: hidden; max-width: 320px; max-height: 240px; background: rgba(0,0,0,0.3); border: 1px solid var(--border-color); display: flex; align-items: center; justify-content: center;">
              <img class="sg-chat-img" src="${escapeHtml(thumbSrc)}" style="${thumbSrc ? 'display: block;' : 'display: none;'} width: 100%; height: auto; object-fit: contain; cursor: pointer;" alt="${escapeHtml(att.file_name)}" title="${escapeHtml((window.i18n && window.i18n.t('click_to_expand')) || 'Click to enlarge')}" />
              ${thumbSrc ? '' : `<div class="sg-img-placeholder" style="padding: 16px; font-size: 12px; color: var(--text-muted);">${(window.i18n && window.i18n.t('loading_preview')) || 'Loading preview...'}</div>`}
            </div>
            <div style="display: flex; justify-content: space-between; align-items: center; margin-top: 4px; font-size: 11px;">
              <span style="color: var(--text-muted); text-overflow: ellipsis; overflow: hidden; white-space: nowrap; max-width: 190px;" title="${escapeHtml(att.file_name)}">🖼️ ${escapeHtml(att.file_name)} (${sizeStr})</span>
              ${hasLocal ? `
                <button type="button" class="btn btn-xs btn-secondary sg-btn-open-file" data-path="${escapeHtml(att.local_path)}">📂 ${t("btn_open")}</button>
              ` : `
                <button type="button" class="btn btn-xs btn-primary sg-btn-dl" data-stream-id="${escapeHtml(att.stream_id)}" data-group-id="${escapeHtml(msg.group_id)}">⬇ ${t("media_download_btn")}</button>
              `}
            </div>
          </div>
        `;
      } else {
        attachHTML = `
          <div class="sg-file-card">
            <div class="sg-file-info">
              <span style="font-size: 18px;">${isImg ? "🖼️" : "📎"}</span>
              <div>
                <div class="sg-file-name" title="${escapeHtml(att.file_name)}">${escapeHtml(att.file_name)}</div>
                <div class="sg-file-size">${sizeStr} • ${t("encrypted_file_badge")}</div>
              </div>
            </div>
            <div style="display: flex; gap: 6px;">
              ${hasLocal ? `
                <button type="button" class="btn btn-sm btn-secondary sg-btn-open-file" data-path="${escapeHtml(att.local_path)}">
                  📂 ${t("btn_open")}
                </button>
              ` : `
                <button type="button" class="btn btn-sm btn-primary sg-btn-dl" data-stream-id="${escapeHtml(att.stream_id)}" data-group-id="${escapeHtml(msg.group_id)}">
                  ⬇ ${t("media_download_btn")}
                </button>
              `}
            </div>
          </div>
        `;
      }
    }

    const canChatSG = !isSelf && Boolean(msg.can_open_chat) && Boolean(msg.sender_pk);
    bubble.innerHTML = `
      <div class="chat-msg-bubble">
        <div class="chat-msg-header" style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 4px; font-size: 11px;">
          <span class="sg-msg-author${canChatSG ? ' clickable-nick' : ''}" style="font-weight: 700; color: ${isSelf ? 'var(--gold-primary, #eab308)' : '#60a5fa'};">${escapeHtml(senderNick)}</span>
          <span style="font-size: 10px; color: var(--text-muted); margin-left: 8px;">${timeStr}</span>
        </div>
        <div class="chat-msg-text" style="font-size: 13px; line-height: 1.4; word-break: break-word;">${(() => {
          let raw = msg.text || "";
          const m = raw.match(/^([📎📁]\s*)(?:File sent):\s*(.+)$/i);
          if (m) {
            return escapeHtml(`${m[1]}${t("chat_file_sent")}: ${m[2]}`);
          }
          return formatMessageBody(raw);
        })()}</div>
        ${attachHTML}
      </div>
    `;
    if (window.voqEnhancements && typeof window.voqEnhancements.decorateSGMessage === "function") {
      window.voqEnhancements.decorateSGMessage(bubble, msg);
    }
    if (canChatSG) {
      const sgAuthorEl = bubble.querySelector(".sg-msg-author");
      if (sgAuthorEl) {
        sgAuthorEl.onclick = () => openChatModal("e2e", msg.sender_pk);
      }
    }

    const dlBtn = bubble.querySelector(".sg-btn-dl");
    if (dlBtn) {
      dlBtn.addEventListener("click", async () => {
        const streamId = dlBtn.dataset.streamId;
        const gid = dlBtn.dataset.groupId;
        const defaultLabel = `⬇ ${t("media_download_btn")}`;
        dlBtn.innerText = `⏳ ${t("media_downloading_btn")}`;
        dlBtn.disabled = true;
        try {
          const dlRes = await callGo("goSecretGroupDownloadFile", gid, streamId);
          if (dlRes && dlRes.ok) {
            dlBtn.innerText = `✓ ${t("media_saved_btn")}`;
            showAppAlert(t("media_saved_btn"), `${dlRes.path}`);
            await loadSecretGroupMessages(gid);
          } else {
            dlBtn.innerText = defaultLabel;
            dlBtn.disabled = false;
            showAppAlert(t("media_download_error_title"), (dlRes && dlRes.error) ? dlRes.error : t("media_download_failed"));
          }
        } catch (err) {
          dlBtn.innerText = defaultLabel;
          dlBtn.disabled = false;
          showAppAlert(t("media_download_error_title"), (err && err.message) ? err.message : t("media_download_failed"));
        }
      });
    }

    container.appendChild(bubble);
  });

  // Asynchronously upgrade Secret Group image previews from <= 5.5 KiB thumbnails to full-res local files once downloaded
  container.querySelectorAll(".sg-img-preview-container").forEach(async (wrap) => {
    const p = wrap.dataset.localPath;
    if (!p) return;
    const img = wrap.querySelector("img.sg-chat-img");
    const prev = await callGo("goGetFilePreview", p);
    if (prev && prev.ok && prev.data_uri) {
      const placeholder = wrap.querySelector(".sg-img-placeholder");
      if (img) {
        img.src = prev.data_uri;
        img.style.display = "block";
      }
      if (placeholder) placeholder.style.display = "none";
    }
  });

  // Open local files with system viewer
  container.querySelectorAll(".sg-btn-open-file").forEach(btn => {
    btn.addEventListener("click", async (e) => {
      const p = e.currentTarget.dataset.path;
      if (p) {
        const res = await callGo("goOpenFile", p);
        if (res && res.error) {
          showAppAlert("Failed to open file", res.error);
        }
      }
    });
  });

  container.scrollTop = container.scrollHeight;
  requestAnimationFrame(() => {
    container.scrollTop = container.scrollHeight;
  });
}

function renderSecretGroupVoiceBar(state) {
  const bar = document.getElementById("sg-voice-bar");
  const countEl = document.getElementById("sg-voice-speaker-count");
  const listEl = document.getElementById("sg-voice-speakers-list");
  const muteBtn = document.getElementById("sg-btn-mute-toggle");
  const toggleCallBtn = document.getElementById("sg-btn-voice-toggle");

  if (!bar) return;

  const isConnected = state && state.is_connected && state.group_id === sgState.activeGroupId;
  if (!isConnected) {
    bar.classList.add("hidden");
    if (toggleCallBtn) {
      toggleCallBtn.innerText = t("sg_btn_voice_toggle");
      toggleCallBtn.className = "sg-btn-action sg-btn-voice";
    }
    return;
  }

  bar.classList.remove("hidden");
  if (toggleCallBtn) {
    toggleCallBtn.innerText = t("sg_on_air_badge");
    toggleCallBtn.className = "sg-btn-action sg-btn-voice in-call";
  }

  const speakers = (state && Array.isArray(state.speakers)) ? state.speakers : [];
  if (countEl) countEl.innerText = t("sg_speakers_count_format", speakers.length);

  const activeSpeaker = (state && state.active_speaker) ? state.active_speaker.trim() : "";
  const activeSpeakerEl = document.getElementById("sg-voice-active-speaker");
  if (activeSpeaker) {
    if (activeSpeakerEl) {
      activeSpeakerEl.innerText = `🗣️ ${t("sg_speaking_label")}: ${activeSpeaker}`;
      activeSpeakerEl.classList.remove("hidden");
    }
  } else {
    if (activeSpeakerEl) {
      activeSpeakerEl.innerText = "";
      activeSpeakerEl.classList.add("hidden");
    }
  }

  const relayEl = document.getElementById("sg-voice-relay-badge");
  if (relayEl) {
    if (state && state.primary_relay) {
      const cleanRelay = state.primary_relay.replace(/^wss?:\/\//i, '').replace(/\/+$/, '');
      relayEl.innerText = `🌐 ${cleanRelay}`;
      relayEl.title = `Active relay: ${cleanRelay}` + (state.backup_relay ? `\nBackup: ${state.backup_relay.replace(/^wss?:\/\//i, '').replace(/\/+$/, '')}` : '');
      relayEl.classList.remove("hidden");
    } else {
      relayEl.classList.add("hidden");
    }
  }

  const codecEl = document.getElementById("sg-voice-codec-badge");
  if (codecEl) {
    const isCodec2 = state && (state.codec_mode === "codec2" || state.forced_codec || state.rx_codec === "codec2");
    if (isCodec2) {
      let modeLabel = "📻 Radio (1.2k)";
      if (state.initial_forced_codec) {
        modeLabel = "📻 Special-Comms (1.2k)";
      } else if (state.forced_codec) {
        modeLabel = "📻 Radio ON (1.2k)";
      } else if (state.rx_codec === "codec2") {
        if (state.active_speaker) {
          modeLabel = `📻 Radio: ${state.active_speaker} (1.2k)`;
        } else {
          modeLabel = "📻 Radio (RX 1.2k)";
        }
      } else if (state.is_constrained) {
        modeLabel = "📻 Radio (Adaptive)";
      }
      codecEl.innerText = modeLabel;
      codecEl.className = "sg-voice-codec-badge";
      const txInfo = (state.tx_codec === "codec2" || state.forced_codec) ? "Codec2 1200 bps" : "HD 64 kbps";
      const rxInfo = (state.rx_codec === "codec2") ? "Codec2 1200 bps" : (state.rx_codec ? "HD 64 kbps" : "Waiting");
      codecEl.title = `Mode: 1200 bps Codec2\nTX: ${txInfo}\nRX: ${rxInfo}\nUltra-low bandwidth, resilient to interference and Tor`;
    } else {
      codecEl.innerText = "⚡ HD Sound (64k)";
      codecEl.className = "sg-voice-codec-badge hd";
      codecEl.title = "Bitrate: 64 kbps (IMA-ADPCM 16kHz) - wideband HD sound";
    }
    codecEl.classList.remove("hidden");
  }

  const scramblerBtn = document.getElementById("sg-btn-toggle-scrambler");
  if (scramblerBtn) {
    const scMode = (state && state.scrambler_mode) ? state.scrambler_mode : "off";
    scramblerBtn.classList.remove("scrambler-deep", "scrambler-female");
    if (scMode === "deep") {
      scramblerBtn.classList.add("scrambler-deep");
      scramblerBtn.innerText = "🎭 Cyber-bass";
      scramblerBtn.title = "Voice changer: Cyber-bass (Pitch-down -25%)";
    } else if (scMode === "female") {
      scramblerBtn.classList.add("scrambler-female");
      scramblerBtn.innerText = "👩 Female";
      scramblerBtn.title = "Voice changer: Female (+5 semitones)";
    } else {
      scramblerBtn.innerText = "🎭 Voice: Normal";
      scramblerBtn.title = "Voice changer: Normal (Off)";
    }
  }

  const toggleCodecBtn = document.getElementById("sg-btn-toggle-forced-codec");
  if (toggleCodecBtn) {
    if (state && state.initial_forced_codec) {
      toggleCodecBtn.innerText = "📻 Special-Comms";
      toggleCodecBtn.className = "sg-ctrl-btn sg-ctrl-codec active";
      toggleCodecBtn.title = "Special-comms is set: switching to high-quality sound and testing are disabled.";
      toggleCodecBtn.style.opacity = "0.85";
      toggleCodecBtn.style.cursor = "default";
    } else if (state && state.forced_codec) {
      toggleCodecBtn.innerText = "📻 Radio ON";
      toggleCodecBtn.className = "sg-ctrl-btn sg-ctrl-codec active";
      toggleCodecBtn.title = "Forced Codec2 enabled. Click to return to auto/HD.";
      toggleCodecBtn.style.opacity = "";
      toggleCodecBtn.style.cursor = "pointer";
    } else {
      toggleCodecBtn.innerText = "📻 Radio";
      toggleCodecBtn.className = "sg-ctrl-btn sg-ctrl-codec";
      toggleCodecBtn.title = "Enable forced Radio mode (Codec2 1.2 kbps).";
      toggleCodecBtn.style.opacity = "";
      toggleCodecBtn.style.cursor = "pointer";
    }
  }

  if (muteBtn) {
    muteBtn.innerText = state.is_muted ? "🔇 Muted" : "🎙️ Mic ON";
    muteBtn.className = "sg-ctrl-btn sg-ctrl-mute" + (state.is_muted ? " muted" : "");
  }

  if (listEl) {
    listEl.innerHTML = "";
    if (speakers.length === 0) {
      listEl.innerHTML = `<span style="font-size: 10px; color: var(--text-muted); font-style: italic;">${t("sg_waiting_for_voice")}</span>`;
    } else {
      speakers.forEach(spk => {
        const chip = document.createElement("span");
        const canChatSpk = Boolean(spk.can_open_chat) && Boolean(spk.pubkey);
        chip.className = "sg-speaker-chip" + (spk.is_speaking ? " speaking" : "") + (canChatSpk ? " clickable-nick" : "");
        const spkCodecBadge = spk.codec_mode === "codec2" ? `<span style="font-size:9px; color:#f59e0b; margin-left:3px;" title="Codec2 1.2k">📻</span>` : "";
        chip.innerHTML = `${spk.is_speaking ? "🗣️" : "👤"} ${escapeHtml(spk.nick || t("sg_participant"))}${spkCodecBadge}`;
        if (canChatSpk) {
          chip.onclick = () => openChatModal("e2e", spk.pubkey);
        }
        listEl.appendChild(chip);
      });
    }
  }
}

function clearSecretGroupAttach() {
  sgState.pendingAttachPath = null;
  sgState.pendingAttachName = null;
  const badge = document.getElementById("sg-chat-attach-badge");
  if (badge) badge.classList.add("hidden");
  const thumb = document.getElementById("sg-chat-attach-thumb");
  if (thumb) {
    thumb.classList.add("hidden");
    thumb.src = "";
  }
  const icon = document.getElementById("sg-chat-attach-icon");
  if (icon) icon.classList.remove("hidden");
  const nameEl = document.getElementById("sg-chat-attach-name");
  if (nameEl) nameEl.innerText = "";
  const sizeEl = document.getElementById("sg-chat-attach-size");
  if (sizeEl) sizeEl.innerText = "";
}

async function setSecretGroupAttach(filePath, fileName, sizeFormatted = "", iconChar = "📎", isImage = false) {
  sgState.pendingAttachPath = filePath;
  sgState.pendingAttachName = fileName;
  const badge = document.getElementById("sg-chat-attach-badge");
  const nameEl = document.getElementById("sg-chat-attach-name");
  const sizeEl = document.getElementById("sg-chat-attach-size");
  const iconEl = document.getElementById("sg-chat-attach-icon");
  const thumbEl = document.getElementById("sg-chat-attach-thumb");

  if (nameEl) nameEl.innerText = fileName || "";
  if (sizeEl) sizeEl.innerText = sizeFormatted ? `(${sizeFormatted})` : "";
  if (iconEl) iconEl.innerText = iconChar || "📎";

  const ext = (fileName || "").split('.').pop().toLowerCase();
  const imgExts = ["jpg", "jpeg", "png", "gif", "webp", "bmp", "svg"];
  const isImg = isImage || imgExts.includes(ext);

  if (isImg && thumbEl) {
    const prev = await callGo("goGetFilePreview", filePath);
    if (prev && prev.ok && prev.data_uri) {
      thumbEl.src = prev.data_uri;
      thumbEl.classList.remove("hidden");
      if (iconEl) iconEl.classList.add("hidden");
    } else {
      thumbEl.classList.add("hidden");
      thumbEl.src = "";
      if (iconEl) iconEl.classList.remove("hidden");
    }
  } else {
    if (thumbEl) {
      thumbEl.classList.add("hidden");
      thumbEl.src = "";
    }
    if (iconEl) iconEl.classList.remove("hidden");
  }

  if (badge) badge.classList.remove("hidden");
}

function formatBytesJS(bytes) {
  if (!bytes || bytes <= 0) return "0 B";
  const k = 1024;
  const sizes = ["B", "KB", "MB", "GB"];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + " " + sizes[i];
}

function setupSecretGroupsEvents() {
  const secSg = document.getElementById("section-secret-groups");
  const headerSg = document.getElementById("header-secret-groups");
  const btnCreateSg = document.getElementById("btn-create-secret-group");

  if (secSg && safeStorageGet("nostr_golded_fold_secret_groups", "0") === "1") {
    secSg.classList.add("collapsed");
  }

  if (headerSg && secSg) {
    headerSg.addEventListener("click", (e) => {
      if (e.target.closest("#btn-create-secret-group")) return;
      secSg.classList.toggle("collapsed");
      safeStorageSet("nostr_golded_fold_secret_groups", secSg.classList.contains("collapsed") ? "1" : "0");
    });
  }

  if (btnCreateSg) {
    btnCreateSg.addEventListener("click", (e) => {
      e.stopPropagation();
      const modal = document.getElementById("modal-create-secret-group");
      const titleInput = document.getElementById("create-sg-title");
      if (titleInput) titleInput.value = "";
      if (modal) modal.classList.remove("hidden");
    });
  }

  const btnSubmitCreate = document.getElementById("btn-submit-create-sg");
  if (btnSubmitCreate) {
    btnSubmitCreate.addEventListener("click", async () => {
      const titleInput = document.getElementById("create-sg-title");
      const title = (titleInput && titleInput.value.trim()) || "Secret Group";
      const res = await callGo("goSecretGroupCreate", title);
      const modal = document.getElementById("modal-create-secret-group");
      if (modal) modal.classList.add("hidden");
      if (res && res.ok && res.group) {
        await syncSecretGroups();
        openSecretGroupChat(res.group.id);
      } else {
        showAppAlert("Error", (res && res.error) ? res.error : "Failed to create group");
      }
    });
  }

  const btnSend = document.getElementById("sg-chat-btn-send");
  const inputText = document.getElementById("sg-chat-input-text");

  const doSendMsg = async () => {
    if (!sgState.activeGroupId) return;
    const txt = inputText ? inputText.value.trim() : "";
    const attachPath = sgState.pendingAttachPath;

    if (attachPath) {
      const sgBurn = (window.voqEnhancements && typeof window.voqEnhancements.consumeSGBurn === "function")
        ? window.voqEnhancements.consumeSGBurn()
        : null;
      clearSecretGroupAttach();
      if (inputText) inputText.value = "";
      if (sgBurn && sgBurn.enabled) {
        const res = await callGo("goSecretGroupSendBurnImage", sgState.activeGroupId, attachPath, sgBurn.ttl || 10);
        if (!res || res.error) {
          showAppAlert("Burn photo error", (res && res.error) ? res.error : "Failed to send burn photo");
          return;
        }
        if (txt) {
          await callGo("goSecretGroupSendMessage", sgState.activeGroupId, txt);
        }
        await loadSecretGroupMessages(sgState.activeGroupId);
        return;
      }
      const res = await callGo("goSecretGroupSendFile", sgState.activeGroupId, attachPath);
      if (!res || !res.ok) {
        showAppAlert("File send error", (res && res.error) ? res.error : "Failed to send file");
        return;
      }
      if (txt) {
        await callGo("goSecretGroupSendMessage", sgState.activeGroupId, txt);
      }
      await loadSecretGroupMessages(sgState.activeGroupId);
      return;
    }

    if (!txt) return;
    if (inputText) inputText.value = "";
    const sgReply = (window.voqEnhancements && typeof window.voqEnhancements.consumeSGReply === "function")
      ? window.voqEnhancements.consumeSGReply()
      : null;
    const res = sgReply
      ? await callGo("goSecretGroupSendMessageWithReply", sgState.activeGroupId, txt, sgReply.mid || "", sgReply.nick || "", sgReply.snippet || "", Boolean(sgReply.partial))
      : await callGo("goSecretGroupSendMessage", sgState.activeGroupId, txt);
    if (res && !res.error) {
      await loadSecretGroupMessages(sgState.activeGroupId);
    } else {
      showAppAlert("Send error", (res && res.error) ? res.error : "Failed to send message");
    }
  };

  if (btnSend) btnSend.addEventListener("click", doSendMsg);
  if (inputText) {
    inputText.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        doSendMsg();
      }
    });
  }

  const btnAttach = document.getElementById("sg-chat-btn-open-attach");
  if (btnAttach) {
    btnAttach.addEventListener("click", () => {
      openFileManager(null, "secret-group");
    });
  }

  const btnClearAttach = document.getElementById("sg-chat-btn-clear-attach");
  if (btnClearAttach) {
    btnClearAttach.addEventListener("click", clearSecretGroupAttach);
  }

  const btnVoiceToggle = document.getElementById("sg-btn-voice-toggle");
  if (btnVoiceToggle) {
    btnVoiceToggle.addEventListener("click", async () => {
      if (!sgState.activeGroupId) return;
      if (sgState.voiceState.is_connected && sgState.voiceState.group_id === sgState.activeGroupId) {
        await callGo("goSecretGroupLeaveVoice");
      } else {
        const res = await callGo("goSecretGroupJoinVoiceWithOptions", sgState.activeGroupId, false);
        if (res && res.ok) {
          sgState.voiceState = res.state;
          renderSecretGroupVoiceBar(res.state);
        } else {
          showAppAlert("Audio error", (res && res.error) ? res.error : "Failed to join voice chat");
        }
      }
    });
  }

  const btnVoiceCodec2Toggle = document.getElementById("sg-btn-voice-codec2-toggle");
  if (btnVoiceCodec2Toggle) {
    btnVoiceCodec2Toggle.addEventListener("click", async () => {
      if (!sgState.activeGroupId) return;
      if (sgState.voiceState.is_connected && sgState.voiceState.group_id === sgState.activeGroupId) {
        await callGo("goSecretGroupLeaveVoice");
      } else {
        const res = await callGo("goSecretGroupJoinVoiceWithOptions", sgState.activeGroupId, true);
        if (res && res.ok) {
          sgState.voiceState = res.state;
          renderSecretGroupVoiceBar(res.state);
        } else {
          showAppAlert("Codec2 error", (res && res.error) ? res.error : "Failed to connect Codec2");
        }
      }
    });
  }

  const btnToggleForcedCodec = document.getElementById("sg-btn-toggle-forced-codec");
  if (btnToggleForcedCodec) {
    btnToggleForcedCodec.addEventListener("click", async () => {
      if (sgState.voiceState && sgState.voiceState.initial_forced_codec) {
        showAppAlert("Special-comms locked", "This voice chat has special-comms enabled: switching to high-quality sound and testing are disabled.");
        return;
      }
      const res = await callGo("goSecretGroupToggleForcedCodec");
      if (res && res.ok) {
        sgState.voiceState = res.state;
        renderSecretGroupVoiceBar(res.state);
      }
    });
  }

  const btnRefresh = document.getElementById("sg-btn-refresh");
  if (btnRefresh) {
    btnRefresh.addEventListener("click", async () => {
      if (!sgState.activeGroupId) return;
      btnRefresh.style.transform = "rotate(180deg)";
      setTimeout(() => { btnRefresh.style.transform = ""; }, 300);
      await loadSecretGroupMessages(sgState.activeGroupId);
      await syncSecretGroups();
    });
  }

  const btnSgScrambler = document.getElementById("sg-btn-toggle-scrambler");
  if (btnSgScrambler) {
    btnSgScrambler.addEventListener("click", async () => {
      try {
        const res = await callGo("goCycleVoiceScrambler");
        if (res && res.mode) {
          if (sgState.voiceState) {
            sgState.voiceState.scrambler_mode = res.mode;
            renderSecretGroupVoiceBar(sgState.voiceState);
          }
        }
      } catch (err) {
        console.error("Failed to cycle secret group voice scrambler:", err);
      }
    });
  }

  const btnMuteToggle = document.getElementById("sg-btn-mute-toggle");
  if (btnMuteToggle) {
    btnMuteToggle.addEventListener("click", async () => {
      const res = await callGo("goSecretGroupToggleVoiceMute");
      if (res && res.ok) {
        sgState.isVoiceMuted = res.is_muted;
        btnMuteToggle.innerText = res.is_muted ? "🔇 Muted" : "🎙️ Mic ON";
        btnMuteToggle.className = "sg-ctrl-btn sg-ctrl-mute" + (res.is_muted ? " muted" : "");
      }
    });
  }

  const btnVoiceLeave = document.getElementById("sg-btn-voice-leave");
  if (btnVoiceLeave) {
    btnVoiceLeave.addEventListener("click", async () => {
      await callGo("goSecretGroupLeaveVoice");
    });
  }

  const btnPtt = document.getElementById("sg-btn-ptt");
  if (btnPtt) {
    const activatePTT = async () => {
      btnPtt.classList.add("active");
      await callGo("goSecretGroupSetVoicePTT", true);
    };
    const deactivatePTT = async () => {
      btnPtt.classList.remove("active");
      await callGo("goSecretGroupSetVoicePTT", false);
    };
    btnPtt.addEventListener("mousedown", activatePTT);
    btnPtt.addEventListener("mouseup", deactivatePTT);
    btnPtt.addEventListener("touchstart", (e) => { e.preventDefault(); activatePTT(); });
    btnPtt.addEventListener("touchend", (e) => { e.preventDefault(); deactivatePTT(); });
  }

  let sgInviteSelectedRecipient = null; // { pk: string, nick: string, npub: string }

  function renderSecretGroupInviteList(query = "") {
    const container = document.getElementById("invite-sg-list-container");
    const countEl = document.getElementById("invite-sg-count");
    const submitBtn = document.getElementById("btn-submit-invite-sg");
    if (!container) return;

    container.innerHTML = "";
    const baseContacts = state.rawContacts || state.contacts || [];
    const contacts = [...baseContacts];
    const seenPKs = new Set(contacts.map(c => (c.pubkey || "").toLowerCase()));
    const seenNicks = new Set(contacts.map(c => (c.nick || "").toLowerCase()));

    if (state.discoveredUsers && Array.isArray(state.discoveredUsers)) {
      state.discoveredUsers.forEach(u => {
        const uPK = (u.pubkey || "").toLowerCase();
        const uNick = (u.nickname || u.nick || "").toLowerCase();
        if ((!uPK || !seenPKs.has(uPK)) && (!uNick || !seenNicks.has(uNick)) && (u.nickname || u.nick)) {
          contacts.push({
            nick: u.nickname || u.nick,
            pubkey: u.pubkey || "",
            npub: u.npub || "",
            status: "OFFLINE",
            label: u.source || "BBS",
            isDiscovered: true
          });
          if (uPK) seenPKs.add(uPK);
          if (uNick) seenNicks.add(uNick);
        }
      });
    }
    const q = (query || "").trim().toLowerCase();

    const filtered = contacts.filter(c => {
      if (!q) return true;
      const nick = (c.nick || "").toLowerCase();
      const npub = (c.npub || "").toLowerCase();
      const pk = (c.pubkey || "").toLowerCase();
      const label = (c.label || "").toLowerCase();
      return nick.includes(q) || npub.includes(q) || pk.includes(q) || label.includes(q);
    });

    const isDirectKey = q.length >= 8 && (
      q.startsWith("npub1") ||
      q.startsWith("voq:") ||
      q.startsWith("ngold:") ||
      q.startsWith("nostr:") ||
      /^[0-9a-f]{8,}$/i.test(q)
    );

    const exactMatch = contacts.some(c => 
      (c.pubkey || "").toLowerCase() === q || 
      (c.npub || "").toLowerCase() === q
    );

    let totalCount = filtered.length;
    if (isDirectKey && !exactMatch) totalCount++;
    if (countEl) {
      countEl.innerText = `${totalCount} ${totalCount === 1 ? "contact" : "contacts"}`;
    }

    const selectRecipient = (recipient) => {
      sgInviteSelectedRecipient = recipient;
      const previewBox = document.getElementById("invite-sg-selected-preview");
      const nickEl = document.getElementById("invite-sg-selected-nick");
      const keyEl = document.getElementById("invite-sg-selected-key");

      if (recipient) {
        if (nickEl) nickEl.innerText = recipient.nick || "Unnamed";
        if (keyEl) keyEl.innerText = recipient.npub || recipient.pk;
        if (previewBox) previewBox.classList.remove("hidden");
        if (submitBtn) submitBtn.disabled = false;
      } else {
        if (previewBox) previewBox.classList.add("hidden");
        if (submitBtn) submitBtn.disabled = true;
      }

      container.querySelectorAll(".invite-sg-item").forEach(item => {
        const itemKey = item.getAttribute("data-pk");
        if (recipient && itemKey === recipient.pk) {
          item.classList.add("selected");
        } else {
          item.classList.remove("selected");
        }
      });
    };

    // If direct key typed and doesn't exactly match a contact, show direct invite option at top
    if (isDirectKey && !exactMatch) {
      const cleanKey = query.trim();
      const directItem = document.createElement("div");
      directItem.className = "invite-sg-item custom-key" + (sgInviteSelectedRecipient && sgInviteSelectedRecipient.pk === cleanKey ? " selected" : "");
      directItem.setAttribute("data-pk", cleanKey);
      
      const shortKey = cleanKey.length > 24 ? cleanKey.substring(0, 14) + "…" + cleanKey.substring(cleanKey.length - 6) : cleanKey;
      directItem.innerHTML = `
        <div class="invite-sg-item-avatar">🔑</div>
        <div class="invite-sg-item-content">
          <div class="invite-sg-item-nick-row">
            <span class="invite-sg-item-nick" style="color: #38bdf8;">Invite by key / npub</span>
          </div>
          <div class="invite-sg-item-npub" style="color: #93c5fd;">${escapeHtml(shortKey)}</div>
        </div>
        <div class="invite-sg-item-action">✉️</div>
      `;
      directItem.addEventListener("click", () => {
        selectRecipient({ pk: cleanKey, nick: "Nostr User", npub: cleanKey });
      });
      directItem.addEventListener("dblclick", () => {
        selectRecipient({ pk: cleanKey, nick: "Nostr User", npub: cleanKey });
        if (submitBtn) submitBtn.click();
      });
      container.appendChild(directItem);
    }

    if (filtered.length === 0 && (!isDirectKey || exactMatch)) {
      const emptyDiv = document.createElement("div");
      emptyDiv.style.cssText = "text-align: center; padding: 24px 12px; color: var(--text-muted); font-size: 12px;";
      if (q) {
        emptyDiv.innerHTML = `
          <div style="font-size: 20px; margin-bottom: 4px;">🔍</div>
          <div>No contacts found for "<strong>${escapeHtml(query)}</strong>"</div>
          <div style="font-size: 11px; margin-top: 4px; opacity: 0.8;">You can enter a public key (npub1... or hex) directly</div>
        `;
      } else {
        emptyDiv.innerHTML = `
          <div style="font-size: 20px; margin-bottom: 4px;">👤</div>
          <div>No saved contacts in address book yet</div>
          <div style="font-size: 11px; margin-top: 4px; opacity: 0.8;">Enter recipient npub1... key above to send an invitation</div>
        `;
      }
      container.appendChild(emptyDiv);
      return;
    }

    filtered.forEach(c => {
      const item = document.createElement("div");
      const isSelected = sgInviteSelectedRecipient && (sgInviteSelectedRecipient.pk === c.pubkey || sgInviteSelectedRecipient.pk === c.npub);
      item.className = "invite-sg-item" + (isSelected ? " selected" : "");
      item.setAttribute("data-pk", c.pubkey || c.npub || "");

      let statusDot = "";
      if (c.status === "ONLINE") {
        statusDot = `<span class="status-dot online" title="${(window.i18n && window.i18n.t('status_online')) || 'Online'}" style="display:inline-block; width:7px; height:7px; border-radius:50%; background:#10b981;"></span>`;
      } else if (c.status === "AWAY") {
        statusDot = `<span class="status-dot away" title="${(window.i18n && window.i18n.t('status_away')) || 'Away'}" style="display:inline-block; width:7px; height:7px; border-radius:50%; background:#eab308;"></span>`;
      }

      const initialChar = (c.nick || c.pubkey || "👤").substring(0, 1).toUpperCase();
      const displayNick = c.nick || c.pubkey.substring(0, 8);
      const displayKey = c.npub ? (c.npub.substring(0, 12) + "…" + c.npub.substring(c.npub.length - 6)) : (c.pubkey.substring(0, 10) + "…");
      const fullKey = c.npub || c.pubkey;

      item.innerHTML = `
        <div class="invite-sg-item-avatar">${escapeHtml(initialChar)}</div>
        <div class="invite-sg-item-content">
          <div class="invite-sg-item-nick-row">
            <span class="invite-sg-item-nick">${escapeHtml(displayNick)}</span>
            ${statusDot}
          </div>
          <div class="invite-sg-item-npub" title="${escapeHtml(fullKey)}">${escapeHtml(displayKey)}</div>
        </div>
        <div class="invite-sg-item-action">✉️</div>
      `;

      item.addEventListener("click", () => {
        selectRecipient({ pk: c.pubkey || c.npub, nick: c.nick, npub: c.npub || c.pubkey });
      });

      item.addEventListener("dblclick", () => {
        selectRecipient({ pk: c.pubkey || c.npub, nick: c.nick, npub: c.npub || c.pubkey });
        if (submitBtn) submitBtn.click();
      });

      container.appendChild(item);
    });
  }

  const btnInvite = document.getElementById("sg-btn-invite");
  const inviteSearchInput = document.getElementById("invite-sg-search-input");
  const inviteClearSearchBtn = document.getElementById("invite-sg-clear-search");
  const inviteClearSelectionBtn = document.getElementById("invite-sg-btn-clear-selection");

  if (inviteSearchInput) {
    inviteSearchInput.addEventListener("input", () => {
      const val = inviteSearchInput.value;
      if (inviteClearSearchBtn) {
        if (val) inviteClearSearchBtn.classList.remove("hidden");
        else inviteClearSearchBtn.classList.add("hidden");
      }
      renderSecretGroupInviteList(val);
    });

    inviteSearchInput.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        const submitBtn = document.getElementById("btn-submit-invite-sg");
        if (submitBtn && !submitBtn.disabled) {
          submitBtn.click();
        }
      }
    });
  }

  if (inviteClearSearchBtn && inviteSearchInput) {
    inviteClearSearchBtn.addEventListener("click", () => {
      inviteSearchInput.value = "";
      inviteClearSearchBtn.classList.add("hidden");
      renderSecretGroupInviteList("");
      inviteSearchInput.focus();
    });
  }

  if (inviteClearSelectionBtn) {
    inviteClearSelectionBtn.addEventListener("click", () => {
      sgInviteSelectedRecipient = null;
      const previewBox = document.getElementById("invite-sg-selected-preview");
      const submitBtn = document.getElementById("btn-submit-invite-sg");
      if (previewBox) previewBox.classList.add("hidden");
      if (submitBtn) submitBtn.disabled = true;
      const container = document.getElementById("invite-sg-list-container");
      if (container) {
        container.querySelectorAll(".invite-sg-item").forEach(item => item.classList.remove("selected"));
      }
    });
  }

  function openSecretGroupInviteModal() {
    if (!sgState.activeGroupId) return;
    const modal = document.getElementById("modal-invite-secret-group");
    sgInviteSelectedRecipient = null;
    const previewBox = document.getElementById("invite-sg-selected-preview");
    const submitBtn = document.getElementById("btn-submit-invite-sg");
    if (previewBox) previewBox.classList.add("hidden");
    if (submitBtn) submitBtn.disabled = true;

    if (inviteSearchInput) {
      inviteSearchInput.value = "";
    }
    if (inviteClearSearchBtn) {
      inviteClearSearchBtn.classList.add("hidden");
    }

    renderSecretGroupInviteList("");
    // Fetch latest discovered users in background to ensure all network peers appear
    callGo("goGetDiscoveredUsers").then(res => {
      if (res && res.ok && Array.isArray(res.users)) {
        state.discoveredUsers = res.users;
        renderSecretGroupInviteList(inviteSearchInput ? inviteSearchInput.value : "");
      }
    }).catch(() => {});

    if (modal) {
      modal.classList.remove("hidden");
      setTimeout(() => {
        if (inviteSearchInput) inviteSearchInput.focus();
      }, 100);
    }
  }

  if (btnInvite) {
    btnInvite.addEventListener("click", () => {
      openSecretGroupInviteModal();
    });
  }

  const btnMembersInvite = document.getElementById("sg-members-btn-invite");
  if (btnMembersInvite) {
    btnMembersInvite.addEventListener("click", () => {
      const membersModal = document.getElementById("modal-sg-members");
      if (membersModal) membersModal.classList.add("hidden");
      openSecretGroupInviteModal();
    });
  }

  const btnSubmitInvite = document.getElementById("btn-submit-invite-sg");
  if (btnSubmitInvite) {
    btnSubmitInvite.addEventListener("click", async () => {
      let pk = sgInviteSelectedRecipient ? sgInviteSelectedRecipient.pk : "";
      if (!pk && inviteSearchInput) {
        const raw = inviteSearchInput.value.trim();
        if (raw.startsWith("npub1") || raw.startsWith("voq:") || raw.startsWith("ngold:") || raw.startsWith("nostr:") || (raw.length === 64 && /^[0-9a-f]+$/i.test(raw))) {
          pk = raw;
        }
      }
      if (!pk) {
        showAppAlert("Error", "Select a contact or enter a public key (npub) to send an invitation");
        return;
      }
      const modal = document.getElementById("modal-invite-secret-group");
      if (modal) modal.classList.add("hidden");
      const res = await callGo("goSecretGroupInvite", sgState.activeGroupId, pk);
      if (res && res.ok) {
        const isV2 = sgState.activeGroup && getSecretGroupRulesVersion(sgState.activeGroup) >= 2;
        const strictSig = Boolean(sgState.activeGroup && sgState.activeGroup.require_env_sig);
        const notice = isV2
          ? (strictSig
              ? "Encrypted Rules v2 invitation sent via NIP-59 Gift Wrap. Note: the peer must run v1.0.81+ (Strict Signatures) for their messages to be accepted."
              : "Encrypted Rules v2 invitation sent via NIP-59 Gift Wrap. Note: the peer must run v1.0.80+ (R2.1+) to join a Rules v2 group.")
          : "Encrypted invitation sent to contact via NIP-59 Gift Wrap.";
        showAppAlert("Invitation Sent", notice);
      } else {
        showAppAlert("Send error", (res && res.error) ? res.error : "Failed to send invitation");
      }
    });
  }

  const btnUpgradeV2 = document.getElementById("sg-btn-upgrade-v2");
  if (btnUpgradeV2) {
    btnUpgradeV2.addEventListener("click", async () => {
      if (!sgState.activeGroupId || !sgState.activeGroup) return;
      if (getSecretGroupRulesVersion(sgState.activeGroup) >= 2 || !isLocalSecretGroupAdmin(sgState.activeGroup)) {
        return;
      }
      const moreMenu = document.getElementById("sg-more-menu");
      if (moreMenu) moreMenu.classList.add("hidden");
      const confirmed = await showAppConfirm(
        "Upgrade to Rules v2?",
        "This irreversible upgrade restricts member invites, removals, and role changes to admins. All active group members must run R2.1+ to stay in sync. Continue?",
        "Upgrade to v2",
        true
      );
      if (!confirmed) return;
      const res = await callGo("goSecretGroupUpgradeToV2", sgState.activeGroupId);
      if (res && res.ok) {
        await syncSecretGroups();
        if (sgState.activeGroup) updateSecretGroupHeaderMeta(sgState.activeGroup);
        showAppAlert("Upgraded to Rules v2", "This group now enforces Rules v2 admin governance.");
      } else {
        showAppAlert("Upgrade error", (res && res.error) ? res.error : "Failed to upgrade group to Rules v2");
      }
    });
  }

  const btnEnableEnvSig = document.getElementById("sg-btn-enable-env-sig");
  if (btnEnableEnvSig) {
    btnEnableEnvSig.addEventListener("click", async () => {
      if (!sgState.activeGroupId || !sgState.activeGroup) return;
      if (getSecretGroupRulesVersion(sgState.activeGroup) < 2 || !isLocalSecretGroupAdmin(sgState.activeGroup) || sgState.activeGroup.require_env_sig) {
        return;
      }
      const moreMenu = document.getElementById("sg-more-menu");
      if (moreMenu) moreMenu.classList.add("hidden");
      const confirmed = await showAppConfirm(
        "Enable Strict Signatures?",
        "This irreversible security upgrade requires every group message to carry a cryptographic author signature, blocking insider impersonation. Ensure all active group members have updated to v1.0.81+ before enabling. Continue?",
        "Enable Strict Signatures",
        true
      );
      if (!confirmed) return;
      const res = await callGo("goSecretGroupEnableEnvSig", sgState.activeGroupId);
      if (res && res.ok) {
        await syncSecretGroups();
        if (sgState.activeGroup) updateSecretGroupHeaderMeta(sgState.activeGroup);
        showAppAlert("Strict Signatures Enabled", "All messages in this group now require verified inner author signatures.");
      } else {
        showAppAlert("Enable Strict Signatures Error", (res && res.error) ? res.error : "Failed to enable strict signatures");
      }
    });
  }

  function renderSecretGroupMembersModal() {
    const g = sgState.activeGroup;
    const listEl = document.getElementById("sg-members-list-container");
    const infoEl = document.getElementById("sg-members-rules-info");
    if (!g || !listEl) return;

    const rulesVer = getSecretGroupRulesVersion(g);
    const isAdmin = isLocalSecretGroupAdmin(g);
    const myPK = getLocalPubkeyLower();
    const membersEntries = Object.entries(g.members || {}).filter(([, m]) => m != null);
    const adminCount = membersEntries.filter(([, m]) => (m.role || "").toLowerCase() === "admin").length;

    if (infoEl) {
      const sigText = g.require_env_sig ? " • Strict Signatures 🔐" : "";
      infoEl.innerText = rulesVer >= 2
        ? `Rules v2 (Admin-governed)${sigText} • ${membersEntries.length} members • ${adminCount} admin(s)`
        : `Rules v1 (Legacy) • ${membersEntries.length} members`;
    }
    const membersInviteBtn = document.getElementById("sg-members-btn-invite");
    if (membersInviteBtn) {
      if (isAdmin) {
        membersInviteBtn.classList.remove("hidden");
      } else {
        membersInviteBtn.classList.add("hidden");
      }
    }

    listEl.innerHTML = "";
    membersEntries.forEach(([k, mem]) => {
      const pk = ((mem.pubkey || k) || "").trim().toLowerCase();
      const isSelf = pk !== "" && pk === myPK;
      const role = (mem.role || "member").toLowerCase();
      const isMemAdmin = role === "admin";
      const nick = mem.nick || (pk ? pk.substring(0, 8) : "Member");

      const row = document.createElement("div");
      row.style.cssText = "display:flex; align-items:center; justify-content:space-between; padding:8px 10px; border-radius:8px; background:rgba(255,255,255,0.03); border:1px solid var(--border-color); gap:8px;";

      let actionsHtml = "";
      if (isAdmin && pk && !pk.startsWith("anon_")) {
        if (rulesVer >= 2) {
          if (!isMemAdmin) {
            actionsHtml += `<button type="button" class="btn btn-xs btn-secondary sg-mem-promote" data-pk="${escapeHtml(pk)}">Promote Admin</button>`;
          } else if (adminCount > 1) {
            actionsHtml += `<button type="button" class="btn btn-xs btn-secondary sg-mem-demote" data-pk="${escapeHtml(pk)}">Demote</button>`;
          }
        }
        if (!isSelf && (rulesVer < 2 || !isMemAdmin || adminCount > 1)) {
          actionsHtml += `<button type="button" class="btn btn-xs btn-danger sg-mem-remove" data-pk="${escapeHtml(pk)}">− Remove</button>`;
        }
      }

      row.innerHTML = `
        <div style="min-width:0;">
          <div style="font-size:13px; font-weight:600;">${escapeHtml(nick)}${isSelf ? " (You)" : ""}</div>
          <div style="font-size:11px; color:${isMemAdmin ? "#34d399" : "var(--text-muted)"};">${isMemAdmin ? "🛡️ Admin" : "Member"}</div>
        </div>
        <div style="display:flex; gap:6px; flex-shrink:0;">${actionsHtml}</div>
      `;
      listEl.appendChild(row);
    });

    listEl.querySelectorAll(".sg-mem-promote").forEach(btn => {
      btn.addEventListener("click", async () => {
        const res = await callGo("goSecretGroupPromoteAdmin", g.id, btn.dataset.pk);
        if (res && res.ok) {
          await syncSecretGroups();
          renderSecretGroupMembersModal();
        } else {
          showAppAlert("Error", (res && res.error) ? res.error : "Failed to promote admin");
        }
      });
    });
    listEl.querySelectorAll(".sg-mem-demote").forEach(btn => {
      btn.addEventListener("click", async () => {
        const res = await callGo("goSecretGroupDemoteAdmin", g.id, btn.dataset.pk);
        if (res && res.ok) {
          await syncSecretGroups();
          renderSecretGroupMembersModal();
        } else {
          showAppAlert("Error", (res && res.error) ? res.error : "Failed to demote admin");
        }
      });
    });
    listEl.querySelectorAll(".sg-mem-remove").forEach(btn => {
      btn.addEventListener("click", async () => {
        const ok = await showAppConfirm("Remove member?", "The member will be excluded and group keys will rotate.", "Remove", true);
        if (!ok) return;
        const res = await callGo("goSecretGroupRemoveMember", g.id, btn.dataset.pk);
        if (res && res.ok) {
          await syncSecretGroups();
          renderSecretGroupMembersModal();
        } else {
          showAppAlert("Error", (res && res.error) ? res.error : "Failed to remove member");
        }
      });
    });
  }

  const btnMembers = document.getElementById("sg-btn-members");
  if (btnMembers) {
    btnMembers.addEventListener("click", () => {
      if (!sgState.activeGroupId || !sgState.activeGroup) return;
      const moreMenu = document.getElementById("sg-more-menu");
      if (moreMenu) moreMenu.classList.add("hidden");
      renderSecretGroupMembersModal();
      const modal = document.getElementById("modal-sg-members");
      if (modal) modal.classList.remove("hidden");
    });
  }

  const btnLeave = document.getElementById("sg-btn-leave");
  if (btnLeave) {
    btnLeave.addEventListener("click", async () => {
      if (!sgState.activeGroupId) return;
      const gid = sgState.activeGroupId;
      let isLastAdmin = false;
      try {
        const laRes = await callGo("goSecretGroupIsLastAdmin", gid);
        isLastAdmin = Boolean(laRes && laRes.last_admin);
      } catch (_) {}

      let forceLeave = false;
      if (isLastAdmin) {
        const confirmLast = await showAppConfirm(
          "You are the last admin",
          "Promote another admin in Members & Roles before leaving, or the group will be left without active admin governance. Leave anyway?",
          "Leave anyway",
          true
        );
        if (!confirmLast) return;
        forceLeave = true;
      } else {
        const confirmed = await showAppConfirm("Leave group?", "You will leave the secret group and its keys will be removed from this device.", "Leave", true);
        if (!confirmed) return;
      }

      const res = await callGo(forceLeave ? "goSecretGroupForceLeave" : "goSecretGroupLeave", gid);
      if (res && !res.ok && res.last_admin) {
        const confirmForce = await showAppConfirm(
          "You are the last admin",
          res.error || "Promote another admin before leaving. Leave anyway?",
          "Leave anyway",
          true
        );
        if (!confirmForce) return;
        await callGo("goSecretGroupForceLeave", gid);
      }

      const stage = document.getElementById("stage-sg-view");
      if (stage) stage.classList.add("hidden");
      if (typeof setStageMode === "function") setStageMode("conference");
      if (typeof renderUnifiedConversations === "function") renderUnifiedConversations();
      sgState.activeGroupId = null;
      sgState.activeGroup = null;
      await syncSecretGroups();
    });
  }
}

// ==========================================
// File Transfers Manager (Inbox / Outbox)
// ==========================================

const fileTransfersState = {
  currentTab: "inbox",
  inbox: [],
  outbox: [],
  isLoading: false,
};

async function openFileTransfersModal(initialTab = "inbox") {
  fileTransfersState.currentTab = initialTab;
  updateTransfersTabButtonsUI();
  await loadFileTransfersData();
  renderFileTransfers();
  if (el.modalFileTransfers) {
    el.modalFileTransfers.classList.remove("hidden");
  }
}

function switchTransfersTab(tab) {
  fileTransfersState.currentTab = tab;
  updateTransfersTabButtonsUI();
  renderFileTransfers();
}

function updateTransfersTabButtonsUI() {
  if (el.tabTransfersInbox && el.tabTransfersOutbox) {
    if (fileTransfersState.currentTab === "inbox") {
      el.tabTransfersInbox.className = "btn btn-sm btn-primary";
      el.tabTransfersOutbox.className = "btn btn-sm btn-secondary";
    } else {
      el.tabTransfersInbox.className = "btn btn-sm btn-secondary";
      el.tabTransfersOutbox.className = "btn btn-sm btn-primary";
    }
  }
}

async function loadFileTransfersData() {
  try {
    const raw = await callGo("goGetFileTransfers", "all");
    let list = [];
    if (raw) {
      if (typeof raw === "string") {
        try { list = JSON.parse(raw); } catch (e) { list = []; }
      } else if (Array.isArray(raw)) {
        list = raw;
      }
    }
    if (!Array.isArray(list)) list = [];

    fileTransfersState.inbox = list.filter(t => (t.direction || "").toUpperCase() === "INBOX" || (t.direction || "").toUpperCase() === "INCOMING");
    fileTransfersState.outbox = list.filter(t => (t.direction || "").toUpperCase() === "OUTBOX" || (t.direction || "").toUpperCase() === "OUTGOING");

    if (el.transfersTabInboxCount) {
      el.transfersTabInboxCount.innerText = fileTransfersState.inbox.length;
    }
    if (el.transfersTabOutboxCount) {
      el.transfersTabOutboxCount.innerText = fileTransfersState.outbox.length;
    }

    const pendingOutboxCount = fileTransfersState.outbox.filter(t => (t.status || "").toUpperCase() === "PENDING" || (t.status || "").toUpperCase() === "TRANSFERRING").length;
    if (el.transfersCountBadge) {
      if (pendingOutboxCount > 0) {
        el.transfersCountBadge.innerText = pendingOutboxCount;
        el.transfersCountBadge.classList.remove("hidden");
      } else {
        el.transfersCountBadge.classList.add("hidden");
      }
    }
  } catch (err) {
    console.error("loadFileTransfersData error:", err);
  }
}

function renderFileTransfers() {
  if (!el.transfersListContainer) return;
  const isInbox = fileTransfersState.currentTab === "inbox";
  const items = isInbox ? fileTransfersState.inbox : fileTransfersState.outbox;

  if (items.length === 0) {
    el.transfersListContainer.innerHTML = `
      <div class="empty-state" style="padding: 30px 20px; text-align: center; color: var(--text-muted); background: var(--bg-surface); border-radius: 8px; border: 1px dashed var(--border-color);">
        <div style="font-size: 32px; margin-bottom: 8px;">${isInbox ? "📥" : "📤"}</div>
        <div style="font-weight: 600; font-size: 14px; color: var(--text-main); margin-bottom: 4px;">
          ${isInbox ? t("transfers_empty_inbox") : t("transfers_empty_outbox")}
        </div>
        <div style="font-size: 12px;">
          ${isInbox ? t("transfers_empty_inbox_hint") : t("transfers_empty_outbox_hint")}
        </div>
      </div>
    `;
    return;
  }

  el.transfersListContainer.innerHTML = "";

  items.forEach(item => {
    const card = document.createElement("div");
    card.style.cssText = "display: flex; flex-direction: column; background: var(--bg-surface); border: 1px solid var(--border-color); border-radius: 8px; padding: 12px 14px; gap: 8px;";

    const statusUpper = (item.status || "").toUpperCase();
    const isPending = statusUpper === "PENDING";
    const isTransferring = statusUpper === "TRANSFERRING" || statusUpper === "UPLOADING" || statusUpper === "DOWNLOADING";
    const isCompleted = statusUpper === "COMPLETED";
    const isError = statusUpper === "ERROR" || statusUpper === "FAILED";
    const isOffered = statusUpper === "OFFERED" || statusUpper === "OFFER";

    let badgeText = statusUpper;
    let badgeColor = "#94a3b8";
    let badgeBg = "rgba(148, 163, 184, 0.15)";
    let badgeBorder = "rgba(148, 163, 184, 0.3)";

    if (isCompleted) {
      badgeText = "✓ Complete";
      badgeColor = "#10b981";
      badgeBg = "rgba(16, 185, 129, 0.15)";
      badgeBorder = "rgba(16, 185, 129, 0.4)";
    } else if (isTransferring) {
      badgeText = `⏳ Transferring (${item.percent || 0}%)`;
      badgeColor = "var(--gold-primary, #eab308)";
      badgeBg = "rgba(234, 179, 8, 0.15)";
      badgeBorder = "rgba(234, 179, 8, 0.4)";
    } else if (isPending) {
      badgeText = "⏳ Queued (offline)";
      badgeColor = "#f59e0b";
      badgeBg = "rgba(245, 158, 11, 0.15)";
      badgeBorder = "rgba(245, 158, 11, 0.4)";
    } else if (isError) {
      badgeText = "⚠ Error";
      badgeColor = "#ef4444";
      badgeBg = "rgba(239, 68, 68, 0.15)";
      badgeBorder = "rgba(239, 68, 68, 0.4)";
    } else if (isOffered) {
      badgeText = "📩 Offer";
      badgeColor = "var(--gold-primary, #eab308)";
      badgeBg = "rgba(234, 179, 8, 0.15)";
      badgeBorder = "rgba(234, 179, 8, 0.4)";
    }

    const fileName = escapeHtml(item.file_name || t("unnamed_file"));
    const peerDisplay = escapeHtml(item.peer_nick || (item.peer_pk ? item.peer_pk.substring(0, 12) + "…" : ""));
    const sizeStr = item.file_size > 0 ? formatFileSize(item.file_size) : "";
    const peerMeta = peerDisplay ? ` · ${isInbox ? "From: " : "To: "}${peerDisplay}` : "";

    const topRow = `
      <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px;">
        <div style="display: flex; align-items: center; gap: 10px; min-width: 0; flex: 1;">
          <div style="width: 34px; height: 34px; border-radius: 50%; background: ${isInbox ? "rgba(16, 185, 129, 0.15)" : "rgba(234, 179, 8, 0.15)"}; display: flex; align-items: center; justify-content: center; font-size: 16px; flex-shrink: 0;">
            ${isInbox ? "📥" : "📤"}
          </div>
          <div style="min-width: 0; flex: 1;">
            <div style="font-weight: 700; font-size: 13px; color: var(--text-main); white-space: nowrap; overflow: hidden; text-overflow: ellipsis;">
              ${fileName}
            </div>
            <div style="font-size: 11px; color: var(--text-muted); font-family: monospace; margin-top: 2px;">
              ${sizeStr}${peerMeta}
            </div>
          </div>
        </div>
        <div style="flex-shrink: 0;">
          <span style="font-size: 10px; font-weight: bold; padding: 2px 8px; border-radius: 4px; background: ${badgeBg}; color: ${badgeColor}; border: 1px solid ${badgeBorder};">
            ${badgeText}
          </span>
        </div>
      </div>
    `;

    let progressHtml = "";
    if (isTransferring) {
      const pct = Math.min(100, Math.max(0, item.percent || 0));
      progressHtml = `
        <div style="width: 100%; height: 5px; background: rgba(255, 255, 255, 0.1); border-radius: 3px; overflow: hidden; margin-top: 4px;">
          <div style="width: ${pct}%; height: 100%; background: linear-gradient(90deg, #3b82f6, #10b981); transition: width 0.2s linear;"></div>
        </div>
      `;
    }

    let errorHtml = "";
    if (isError && item.error_msg) {
      errorHtml = `
        <div style="font-size: 11px; color: #ef4444; background: rgba(239, 68, 68, 0.1); padding: 4px 8px; border-radius: 4px; border: 1px solid rgba(239, 68, 68, 0.25); word-break: break-all;">
          ${escapeHtml(item.error_msg)}
        </div>
      `;
    }

    let actionsHtml = `<div style="display: flex; gap: 6px; justify-content: flex-end; align-items: center; margin-top: 4px;">`;
    if (isOffered) {
      actionsHtml += `
        <button type="button" class="btn btn-sm btn-primary btn-accept-transfer" data-id="${item.id}" style="padding: 4px 10px; font-size: 11px;">📥 Accept</button>
        <button type="button" class="btn btn-sm btn-secondary btn-cancel-transfer" data-id="${item.id}" style="padding: 4px 10px; font-size: 11px;">✕ Decline</button>
      `;
    } else if (isPending || isError) {
      actionsHtml += `
        <button type="button" class="btn btn-sm btn-primary btn-retry-transfer" data-id="${item.id}" style="padding: 4px 10px; font-size: 11px;">🔄 ${t("btn_retry")}</button>
        <button type="button" class="btn btn-sm btn-danger btn-delete-transfer" data-id="${item.id}" style="padding: 4px 10px; font-size: 11px;">🗑️ ${t("delete_btn")}</button>
      `;
    } else if (isTransferring) {
      actionsHtml += `
        <button type="button" class="btn btn-sm btn-danger btn-cancel-transfer" data-id="${item.id}" style="padding: 4px 10px; font-size: 11px;">✕ ${t("btn_cancel")}</button>
      `;
    } else if (isCompleted) {
      const targetPath = item.saved_path || item.file_path || "";
      if (targetPath) {
        actionsHtml += `
          <button type="button" class="btn btn-sm btn-secondary btn-open-transfer" data-path="${escapeHtml(targetPath)}" style="padding: 4px 10px; font-size: 11px;">📂 ${t("btn_open")}</button>
          <button type="button" class="btn btn-sm btn-secondary btn-reveal-transfer" data-path="${escapeHtml(targetPath)}" style="padding: 4px 10px; font-size: 11px;">📁 ${t("btn_in_folder")}</button>
        `;
      }
      actionsHtml += `
        <button type="button" class="btn btn-sm btn-secondary btn-delete-transfer" data-id="${item.id}" style="padding: 4px 8px; font-size: 11px;" title="${t("btn_delete_from_list_title")}">🗑️</button>
      `;
    } else {
      actionsHtml += `
        <button type="button" class="btn btn-sm btn-secondary btn-delete-transfer" data-id="${item.id}" style="padding: 4px 8px; font-size: 11px;">🗑️</button>
      `;
    }
    actionsHtml += `</div>`;

    card.innerHTML = topRow + progressHtml + errorHtml + actionsHtml;

    // Attach event listeners for card action buttons
    card.querySelectorAll(".btn-accept-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const sid = btn.getAttribute("data-id");
        btn.disabled = true;
        await callGo("goAcceptFileOffer", sid);
        await loadFileTransfersData();
        renderFileTransfers();
      });
    });
    card.querySelectorAll(".btn-cancel-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const sid = btn.getAttribute("data-id");
        btn.disabled = true;
        await callGo("goCancelTransfer", sid);
        await loadFileTransfersData();
        renderFileTransfers();
      });
    });
    card.querySelectorAll(".btn-retry-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const sid = btn.getAttribute("data-id");
        btn.disabled = true;
        await callGo("goRetryTransfer", sid);
        await loadFileTransfersData();
        renderFileTransfers();
      });
    });
    card.querySelectorAll(".btn-delete-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const sid = btn.getAttribute("data-id");
        btn.disabled = true;
        await callGo("goDeleteTransfer", sid);
        await loadFileTransfersData();
        renderFileTransfers();
      });
    });
    card.querySelectorAll(".btn-open-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const fPath = btn.getAttribute("data-path");
        if (fPath) await callGo("goOpenFile", fPath);
      });
    });
    card.querySelectorAll(".btn-reveal-transfer").forEach(btn => {
      btn.addEventListener("click", async () => {
        const fPath = btn.getAttribute("data-path");
        if (fPath) await callGo("goShowInFolder", fPath);
      });
    });

    el.transfersListContainer.appendChild(card);
  });
}

// ==========================================
// Network Directory Module
// ==========================================

let directoryState = {
  entries: [],
  isSelf: false,
  searchQuery: "",
  isLoading: false,
};

async function openDirectoryModal() {
  if (el.modalNetworkDirectory) {
    el.modalNetworkDirectory.classList.remove("hidden");
  }
  if (el.directoryPublishForm) {
    el.directoryPublishForm.classList.add("hidden");
  }
  if (el.inputDirectoryAbout) {
    el.inputDirectoryAbout.value = "";
  }
  if (el.inputDirectorySearch) {
    el.inputDirectorySearch.value = directoryState.searchQuery || "";
  }
  try { callGo("goFetchDirectory"); } catch (_) {}
  await refreshDirectoryModal();
}

async function syncDirectoryBadge() {
  try {
    const raw = await callGo("goGetDirectoryEntries");
    let entries = [];
    if (typeof raw === "string") {
      try { entries = JSON.parse(raw); } catch (e) { entries = []; }
    } else if (Array.isArray(raw)) {
      entries = raw;
    }
    updateDirectoryBadge(entries.length);
  } catch (e) {
    // ignore
  }
}

function updateDirectoryBadge(count) {
  if (el.sidebarDirectoryBadge) {
    if (count > 0) {
      el.sidebarDirectoryBadge.innerText = count;
      el.sidebarDirectoryBadge.classList.remove("hidden");
    } else {
      el.sidebarDirectoryBadge.classList.add("hidden");
    }
  }
}

async function refreshDirectoryModal() {
  if (directoryState.isLoading) {
    directoryState.pendingRefresh = true;
    return;
  }
  directoryState.isLoading = true;
  directoryState.pendingRefresh = false;
  try {
    const info = state.appInfo || await callGo("goGetAppInfo");
    if (el.directoryNetworkSubtitle && info) {
      const net = info.current_network_name || info.network_name || "Secret Network";
      el.directoryNetworkSubtitle.textContent = `Network: ${net}`;
    }

    const [entriesRaw, selfRes] = await Promise.all([
      callGo("goGetDirectoryEntries"),
      callGo("goIsSelfInDirectory")
    ]);

    let entries = [];
    if (typeof entriesRaw === "string") {
      try { entries = JSON.parse(entriesRaw); } catch (e) { entries = []; }
    } else if (Array.isArray(entriesRaw)) {
      entries = entriesRaw;
    }
    directoryState.entries = entries;
    directoryState.isSelf = !!(selfRes && selfRes.is_self);

    updateDirectoryBadge(entries.length);
    renderDirectoryUI();
  } catch (err) {
    console.error("Directory refresh error:", err);
  } finally {
    directoryState.isLoading = false;
    if (directoryState.pendingRefresh) {
      directoryState.pendingRefresh = false;
      refreshDirectoryModal();
    }
  }
}

function renderDirectoryUI() {
  // Self publication card status
  if (el.directorySelfStatusIcon && el.directorySelfStatusText) {
    if (directoryState.isSelf) {
      el.directorySelfStatusIcon.textContent = "🟢";
      el.directorySelfStatusText.textContent = "You are listed in this network directory";
      el.directorySelfStatusText.style.color = "var(--neon-emerald, #00ffcc)";
      if (el.btnDirectoryToggleForm) el.btnDirectoryToggleForm.textContent = "Update Status";
      if (el.btnDirectoryRemoveSelf) el.btnDirectoryRemoveSelf.classList.remove("hidden");
    } else {
      el.directorySelfStatusIcon.textContent = "⚪";
      el.directorySelfStatusText.textContent = "You are not listed in this network directory";
      el.directorySelfStatusText.style.color = "#cbd5e1";
      if (el.btnDirectoryToggleForm) el.btnDirectoryToggleForm.textContent = "Publish Profile";
      if (el.btnDirectoryRemoveSelf) el.btnDirectoryRemoveSelf.classList.add("hidden");
    }
  }

  // Filter entries
  const q = (directoryState.searchQuery || "").trim().toLowerCase();
  const contactsList = state.contacts || [];
  const contactsSet = new Set(contactsList.map(c => (c.pubkey || "").toLowerCase()));

  const filtered = directoryState.entries.filter(e => {
    if (!q) return true;
    const nick = (e.nick || "").toLowerCase();
    const npub = (e.npub || "").toLowerCase();
    const pk = (e.pubkey || "").toLowerCase();
    const about = (e.about || "").toLowerCase();
    return nick.includes(q) || npub.includes(q) || pk.includes(q) || about.includes(q);
  });

  if (el.directoryFooterCount) {
    el.directoryFooterCount.textContent = t("directory_footer_count_format", directoryState.entries.length, filtered.length);
  }

  if (!el.directoryListContainer) return;
  el.directoryListContainer.innerHTML = "";

  if (filtered.length === 0) {
    el.directoryListContainer.innerHTML = `
      <div style="text-align: center; color: #64748b; padding: 36px 12px; font-size: 13px;">
        ${q ? "No matches found." : "Directory is empty. Be the first to publish your key!"}
      </div>
    `;
    return;
  }

  filtered.forEach(item => {
    const isContact = contactsSet.has((item.pubkey || "").toLowerCase());
    const isSelf = !!item.is_self;

    const card = document.createElement("div");
    card.style.cssText = `
      background: rgba(15, 23, 42, 0.65);
      border: 1px solid ${isSelf ? "rgba(0, 255, 204, 0.45)" : "rgba(255, 255, 255, 0.08)"};
      border-radius: 8px;
      padding: 10px 14px;
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
    `;

    const left = document.createElement("div");
    left.style.cssText = "display: flex; align-items: center; gap: 12px; min-width: 0; flex: 1;";

    const avatar = document.createElement("div");
    avatar.style.cssText = `
      width: 36px;
      height: 36px;
      border-radius: 50%;
      background: ${isSelf ? "rgba(0, 255, 204, 0.15)" : "rgba(234, 179, 8, 0.15)"};
      border: 1px solid ${isSelf ? "var(--neon-emerald, #00ffcc)" : "var(--gold-primary, #eab308)"};
      display: flex;
      align-items: center;
      justify-content: center;
      font-weight: 700;
      font-size: 14px;
      color: ${isSelf ? "var(--neon-emerald, #00ffcc)" : "var(--gold-primary, #eab308)"};
      flex-shrink: 0;
    `;
    avatar.textContent = (item.nick || "U").slice(0, 1).toUpperCase();

    const info = document.createElement("div");
    info.style.cssText = "min-width: 0; flex: 1;";

    const nickRow = document.createElement("div");
    nickRow.style.cssText = "display: flex; align-items: center; gap: 8px; flex-wrap: wrap;";
    nickRow.innerHTML = `
      <span style="font-weight: 700; font-size: 13.5px; color: #fff;">${escapeHtml(item.nick || "Unknown")}</span>
      ${isSelf ? '<span class="badge" style="background: rgba(0, 255, 204, 0.2); color: var(--neon-emerald, #00ffcc); font-size: 10px; border: 1px solid rgba(0,255,204,0.3);">YOU</span>' : ''}
      ${isContact && !isSelf ? '<span class="badge" style="background: rgba(59, 130, 246, 0.2); color: #60a5fa; font-size: 10px;">In Contacts</span>' : ''}
    `;

    const keyRow = document.createElement("div");
    keyRow.style.cssText = "font-size: 11px; color: #94a3b8; font-family: monospace; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; cursor: pointer; margin-top: 2px;";
    const shortKey = item.npub ? (item.npub.slice(0, 14) + "..." + item.npub.slice(-8)) : ((item.pubkey || "").slice(0, 16) + "...");
    keyRow.textContent = shortKey;
    keyRow.title = "Click to copy public key";
    keyRow.addEventListener("click", () => {
      callGo("goClipboardSet", item.npub || item.pubkey);
      showToast(`📋 Key copied: ${item.nick}`);
    });

    info.appendChild(nickRow);
    info.appendChild(keyRow);

    if (item.about) {
      const aboutEl = document.createElement("div");
      aboutEl.style.cssText = "font-size: 11.5px; color: #cbd5e1; margin-top: 3px; line-height: 1.3;";
      aboutEl.textContent = item.about;
      info.appendChild(aboutEl);
    }

    left.appendChild(avatar);
    left.appendChild(info);

    const right = document.createElement("div");
    right.style.cssText = "display: flex; gap: 6px; flex-shrink: 0; align-items: center;";

    if (!isSelf) {
      if (!isContact) {
        const btnAdd = document.createElement("button");
        btnAdd.className = "btn btn-secondary btn-sm";
        btnAdd.style.fontSize = "11.5px";
        btnAdd.textContent = "👤 Add Contact";
        btnAdd.title = "Add to contacts";
        btnAdd.addEventListener("click", async () => {
          const res = await callGo("goAddContact", item.nick, item.npub || item.pubkey);
          if (res && res.ok) {
            showToast(`✅ ${item.nick} added to contacts`);
            await syncStateWithBackend();
            await refreshDirectoryModal();
          } else {
            showToast(`❌ Add error: ${(res && res.error) || "failed"}`);
          }
        });
        right.appendChild(btnAdd);
      }

      const btnChat = document.createElement("button");
      btnChat.className = "btn btn-primary btn-sm";
      btnChat.style.cssText = "font-size: 11.5px; background: var(--gold-primary, #eab308); color: #000; font-weight: 700;";
      btnChat.textContent = "💬 Chat";
      btnChat.title = "Start direct chat";
      btnChat.addEventListener("click", async () => {
        if (!isContact) {
          await callGo("goAddContact", item.nick, item.npub || item.pubkey);
        }
        if (el.modalNetworkDirectory) el.modalNetworkDirectory.classList.add("hidden");
        openChatModal("e2e", item.pubkey || item.nick);
      });
      right.appendChild(btnChat);
    }

    card.appendChild(left);
    card.appendChild(right);
    el.directoryListContainer.appendChild(card);
  });
}

function initDirectoryListeners() {
  if (el.btnDirectoryToggleForm) {
    el.btnDirectoryToggleForm.addEventListener("click", () => {
      if (el.directoryPublishForm) {
        el.directoryPublishForm.classList.toggle("hidden");
        if (!el.directoryPublishForm.classList.contains("hidden") && el.inputDirectoryAbout) {
          el.inputDirectoryAbout.focus();
        }
      }
    });
  }

  if (el.btnDirectoryPublishCancel) {
    el.btnDirectoryPublishCancel.addEventListener("click", () => {
      if (el.directoryPublishForm) el.directoryPublishForm.classList.add("hidden");
    });
  }

  if (el.btnDirectoryPublishConfirm) {
    el.btnDirectoryPublishConfirm.addEventListener("click", async () => {
      const about = el.inputDirectoryAbout ? el.inputDirectoryAbout.value.trim() : "";
      const nick = (state.appInfo && state.appInfo.nickname) || "";
      el.btnDirectoryPublishConfirm.disabled = true;
      try {
        const res = await callGo("goPublishToDirectory", nick, about);
        if (res && res.ok) {
          showToast("✅ Published to network directory!");
          if (el.directoryPublishForm) el.directoryPublishForm.classList.add("hidden");
          await refreshDirectoryModal();
        } else {
          showToast(`❌ Publish error: ${(res && res.error) || "failed"}`);
        }
      } catch (err) {
        showToast(`❌ Error: ${err}`);
      } finally {
        el.btnDirectoryPublishConfirm.disabled = false;
      }
    });
  }

  if (el.btnDirectoryRemoveSelf) {
    el.btnDirectoryRemoveSelf.addEventListener("click", async () => {
      const confirmed = await showAppConfirm(
        "🗑️ Remove from Directory",
        "Remove your public key and nickname from this network directory?",
        "Remove",
        true
      );
      if (!confirmed) return;
      el.btnDirectoryRemoveSelf.disabled = true;
      try {
        const res = await callGo("goRemoveFromDirectory");
        if (res && res.ok) {
          showToast("🗑️ Removed from network directory");
          await refreshDirectoryModal();
        } else {
          showToast(`❌ Remove error: ${(res && res.error) || "failed"}`);
        }
      } catch (err) {
        showToast(`❌ Error: ${err}`);
      } finally {
        el.btnDirectoryRemoveSelf.disabled = false;
      }
    });
  }

  if (el.inputDirectorySearch) {
    el.inputDirectorySearch.addEventListener("input", (e) => {
      directoryState.searchQuery = e.target.value;
      renderDirectoryUI();
    });
  }

  if (el.btnDirectoryRefresh) {
    el.btnDirectoryRefresh.addEventListener("click", () => {
      try { callGo("goFetchDirectory"); } catch (_) {}
      refreshDirectoryModal();
    });
  }

}

// Global live-update callback from Go backend
window.onDirectoryUpdated = function() {
  if (el.modalNetworkDirectory && !el.modalNetworkDirectory.classList.contains("hidden")) {
    refreshDirectoryModal();
  } else {
    syncDirectoryBadge();
  }
};

// Initialize Directory handlers on page load
initDirectoryListeners();
setTimeout(() => {
  try { callGo("goFetchDirectory"); } catch (_) {}
  syncDirectoryBadge();
}, 1500);

// --- Software Update Logic & UI Handlers ---
let currentUpdateManifest = null;

function isSameOrOlderVersion(st) {
  if (!st) return true;
  if (!st.update_version_code && !st.update_version_name) return true;

  const clean = (v) => (v || "").toString().trim().toLowerCase().replace(/^v/, "");

  // Compare version codes
  if (st.update_version_code && st.current_version_code) {
    if (st.update_version_code <= st.current_version_code) {
      return true;
    }
  }

  // Compare version names
  if (st.update_version_name && st.current_version_name) {
    const cleanUpd = clean(st.update_version_name);
    const cleanCur = clean(st.current_version_name);
    if (cleanUpd && cleanCur && cleanUpd === cleanCur) {
      return true;
    }
  }

  return false;
}

function renderUpdateStatus(st) {
  if (!st) return;
  if (isSameOrOlderVersion(st)) {
    st.has_update = false;
  }
  const lblCur = document.getElementById("lbl-current-version");
  if (lblCur && st.current_version_name) {
    lblCur.textContent = `${st.current_version_name} (build ${st.current_version_code || '?'})`;
  }

  const detailsDiv = document.getElementById("settings-update-details");
  const upToDateDiv = document.getElementById("settings-update-uptodate");
  const topBanner = document.getElementById("top-update-banner");
  const toast = document.getElementById("update-notification-toast");

  if (st.has_update && !isSameOrOlderVersion(st)) {
    currentUpdateManifest = st;
    if (upToDateDiv) upToDateDiv.classList.add("hidden");

    // Persistent Top Banner update
    if (topBanner) {
      if (st.dismissed_version && st.update_version_code <= st.dismissed_version) {
        topBanner.classList.add("hidden");
      } else {
        topBanner.classList.remove("hidden");
      }
      const topVerEl = document.getElementById("top-banner-update-version");
      if (topVerEl) {
        topVerEl.textContent = `v${st.update_version_name || ''} (${st.update_version_code || ''})`;
      }
      const topPqcEl = document.getElementById("top-banner-pqc-pill");
      if (topPqcEl) {
        const count = st.valid_signer_count || (st.signer_ids ? st.signer_ids.length : 1);
        topPqcEl.textContent = `⚛️ ${count}/10 PQC (FIPS-204)`;
      }
    }

    if (detailsDiv) {
      detailsDiv.classList.remove("hidden");
      const verLbl = document.getElementById("lbl-update-ver");
      if (verLbl) verLbl.textContent = `v${st.update_version_name || ''} (build ${st.update_version_code || ''})`;

      const dateLbl = document.getElementById("lbl-update-date");
      if (dateLbl && st.released_at) {
        dateLbl.textContent = new Date(st.released_at * 1000).toLocaleString();
      }

      const sizeLbl = document.getElementById("lbl-update-size");
      if (sizeLbl && st.artifact_size) {
        const mb = (st.artifact_size / (1024 * 1024)).toFixed(2);
        sizeLbl.textContent = `${mb} MB (${st.artifact_file_name || ''})`;
      }

      const signersLbl = document.getElementById("lbl-update-signers");
      if (signersLbl && st.signer_ids) {
        signersLbl.textContent = `${st.valid_signer_count || st.signer_ids.length}/10: ${st.signer_ids.join(", ")}`;
      }

      const shaLbl = document.getElementById("lbl-update-sha");
      if (shaLbl && st.artifact_sha256) {
        shaLbl.textContent = st.artifact_sha256;
      }

      const notesLbl = document.getElementById("lbl-update-notes");
      if (notesLbl) {
        notesLbl.textContent = st.release_notes || "No release notes provided.";
      }
    }
  } else {
    currentUpdateManifest = null;
    if (topBanner) topBanner.classList.add("hidden");
    if (toast) {
      toast.classList.remove("show");
      toast.classList.add("hidden");
    }
    if (detailsDiv) detailsDiv.classList.add("hidden");
    if (upToDateDiv) {
      if (st.last_error) {
        upToDateDiv.classList.remove("hidden");
        upToDateDiv.style.color = "#ef4444";
        upToDateDiv.textContent = `⚠️ ${st.last_error}`;
      } else {
        upToDateDiv.classList.remove("hidden");
        upToDateDiv.style.color = "#10b981";
        upToDateDiv.textContent = (window.i18n && window.i18n.t) ? window.i18n.t("app_up_to_date") : "✓ Your app is up to date!";
      }
    }
  }
}

function showUpdateNotificationToast(st) {
  if (!st || !st.has_update || isSameOrOlderVersion(st)) {
    const toast = document.getElementById("update-notification-toast");
    if (toast) {
      toast.classList.remove("show");
      toast.classList.add("hidden");
    }
    return;
  }
  // If user previously dismissed this version or already at/above it, don't show toast
  if (st.dismissed_version && st.update_version_code <= st.dismissed_version) {
    return;
  }
  if (st.current_version_code && st.update_version_code <= st.current_version_code) {
    return;
  }
  const toast = document.getElementById("update-notification-toast");
  if (!toast) return;

  const verEl = document.getElementById("toast-update-version");
  if (verEl) verEl.textContent = `v${st.update_version_name}`;

  const descEl = document.getElementById("toast-update-desc");
  if (descEl) {
    const mb = st.artifact_size ? ` (${(st.artifact_size / (1024 * 1024)).toFixed(1)} MB)` : "";
    const signersList = (st.signer_ids && st.signer_ids.length > 0) ? st.signer_ids.join(", ") : `${st.valid_signer_count || 1}/10`;
    let relDateStr = "";
    if (st.released_at) {
      try {
        const d = new Date(st.released_at * 1000);
        relDateStr = d.toLocaleDateString() + " " + d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
      } catch (_) {}
    }
    const dateFormatted = relDateStr ? ` • ${relDateStr}` : "";
    const signersInfo = `${signersList} (${st.valid_signer_count || 1}/10 PQC)`;
    descEl.textContent = (window.i18n && window.i18n.t)
      ? window.i18n.t("update_toast_desc", `${st.update_version_name}${mb}${dateFormatted}`, signersInfo)
      : `Version ${st.update_version_name}${mb}${dateFormatted} signed by ${signersInfo} is ready.`;
  }

  toast.classList.remove("hidden");
  toast.classList.add("show");
}

function initSoftwareUpdater() {
  const btnCheck = document.getElementById("btn-check-updates");
  if (btnCheck) {
    btnCheck.addEventListener("click", async () => {
      btnCheck.disabled = true;
      btnCheck.textContent = (window.i18n && window.i18n.t) ? window.i18n.t("update_status_checking") : "⏳ Checking...";
      try {
        await callGo("goCheckForUpdates");
        for (let attempt = 0; attempt < 6; attempt++) {
          await new Promise((r) => setTimeout(r, 500));
          const res = await callGo("goGetUpdateStatus");
          if (res) {
            renderUpdateStatus(res);
            if (res.has_update) break;
          }
        }
      } catch (err) {
      } finally {
        btnCheck.disabled = false;
        btnCheck.textContent = (window.i18n && window.i18n.t) ? window.i18n.t("btn_check_updates") : "🔄 Check";
      }
    });
  }

  function setInstallButtonsVisible(visible) {
    const btnInstall = document.getElementById("btn-settings-install-update");
    const btnTop = document.getElementById("btn-top-banner-install");
    if (btnInstall) {
      btnInstall.disabled = !visible;
      btnInstall.classList.toggle("hidden", !visible);
    }
    if (btnTop) {
      btnTop.disabled = !visible;
      btnTop.classList.toggle("hidden", !visible);
    }
  }

  async function startUpdateInstallation() {
    if (window.goLogJS) window.goLogJS("[JS] Starting software update installation...");
    const toast = document.getElementById("update-notification-toast");
    if (toast) {
      toast.classList.remove("show");
      toast.classList.add("hidden");
    }

    // Immediately hide Install buttons and show progress in both banner and Settings
    setInstallButtonsVisible(false);

    const progressWrap = document.getElementById("settings-update-progress-wrap");
    if (progressWrap) progressWrap.classList.remove("hidden");
    const pctLbl = document.getElementById("lbl-settings-update-pct");
    if (pctLbl) pctLbl.textContent = "0%";
    const bar = document.getElementById("bar-settings-update-progress");
    if (bar) bar.style.width = "0%";
    const statusLbl = document.getElementById("lbl-settings-update-status");
    if (statusLbl) statusLbl.textContent = "⏳ Starting download...";
    const bannerProg = document.getElementById("top-banner-progress-text");
    if (bannerProg) {
      bannerProg.classList.remove("hidden");
      bannerProg.textContent = "⏳ 0%";
    }

    try {
      const res = await callGo("goInstallUpdate");
      if (res && res.ok === false) {
        setInstallButtonsVisible(true);
        if (bar) bar.style.width = "0%";
        if (pctLbl) pctLbl.textContent = "—";
        if (statusLbl) statusLbl.textContent = `⚠️ ${res.error || "Update failed"}`;
        if (bannerProg) bannerProg.textContent = `⚠️ ${res.error || "Error"}`;
      }
    } catch (err) {
      setInstallButtonsVisible(true);
      if (bar) bar.style.width = "0%";
      if (pctLbl) pctLbl.textContent = "—";
      if (statusLbl) statusLbl.textContent = `Error: ${err}`;
      if (bannerProg) bannerProg.textContent = "⚠️ Error";
    }
  }

  // Top persistent banner install button: hide button & show inline progress immediately
  const btnTopBannerInstall = document.getElementById("btn-top-banner-install");
  if (btnTopBannerInstall) {
    btnTopBannerInstall.addEventListener("click", () => {
      startUpdateInstallation();
    });
  }

  const btnInstall = document.getElementById("btn-settings-install-update");
  if (btnInstall) {
    btnInstall.addEventListener("click", () => {
      startUpdateInstallation();
    });
  }
}

// Global update callbacks dispatched by Go WebView
window.onUpdateAvailableDirect = function(status) {
  if (!status || isSameOrOlderVersion(status)) {
    if (status) status.has_update = false;
    renderUpdateStatus(status);
    const toast = document.getElementById("update-notification-toast");
    if (toast) {
      toast.classList.remove("show");
      toast.classList.add("hidden");
    }
    const topBanner = document.getElementById("top-update-banner");
    if (topBanner) {
      topBanner.classList.add("hidden");
    }
    return;
  }
  renderUpdateStatus(status);
  if (status && status.has_update && !isSameOrOlderVersion(status)) {
    state._lastToastedUpdateCode = status.update_version_code;
    showUpdateNotificationToast(status);
  }
};

window.onUpdateProgressDirect = function(done, total, pct, statusText) {
  const progressWrap = document.getElementById("settings-update-progress-wrap");
  if (progressWrap) progressWrap.classList.remove("hidden");

  const pctLbl = document.getElementById("lbl-settings-update-pct");
  const bar = document.getElementById("bar-settings-update-progress");
  const statusLbl = document.getElementById("lbl-settings-update-status");
  const bannerProg = document.getElementById("top-banner-progress-text");
  const btnInstall = document.getElementById("btn-settings-install-update");
  const btnTop = document.getElementById("btn-top-banner-install");

  if (pct >= 0) {
    if (btnInstall) {
      btnInstall.disabled = true;
      btnInstall.classList.add("hidden");
    }
    if (btnTop) {
      btnTop.disabled = true;
      btnTop.classList.add("hidden");
    }
    if (pctLbl) pctLbl.textContent = `${pct}%`;
    if (bar) bar.style.width = `${pct}%`;
    if (bannerProg) {
      bannerProg.classList.remove("hidden");
      bannerProg.textContent = `⏳ ${pct}%`;
    }
  } else {
    if (btnInstall) {
      btnInstall.disabled = false;
      btnInstall.classList.remove("hidden");
    }
    if (btnTop) {
      btnTop.disabled = false;
      btnTop.classList.remove("hidden");
    }
    if (pctLbl) pctLbl.textContent = "—";
    if (bar) bar.style.width = "0%";
    if (bannerProg) {
      bannerProg.classList.remove("hidden");
      bannerProg.textContent = statusText ? `⚠️ ${statusText}` : "⚠️ Error";
    }
  }
  if (statusText) {
    if (statusText.startsWith("Downloading")) {
      const match = statusText.match(/Downloading\s+(.+?)\s+\((\d+)%\)/);
      if (match && window.i18n && window.i18n.t) {
        statusText = window.i18n.t("update_status_downloading", match[1], parseInt(match[2], 10));
      }
    } else if (statusText.includes("Applying") && window.i18n && window.i18n.t) {
      statusText = window.i18n.t("update_status_applying");
    } else if (statusText.includes("Restarting") && window.i18n && window.i18n.t) {
      statusText = window.i18n.t("update_status_restarting");
    }
  }
  if (statusLbl) statusLbl.textContent = statusText;
};

// Hook updater initialization
initSoftwareUpdater();
setTimeout(async () => {
  try {
    await callGo("goCheckForUpdates");
    setTimeout(async () => {
      const res = await callGo("goGetUpdateStatus");
      if (res) {
        if (isSameOrOlderVersion(res)) {
          res.has_update = false;
        }
        renderUpdateStatus(res);
        if (res.has_update && !isSameOrOlderVersion(res)) {
          showUpdateNotificationToast(res);
        }
      }
    }, 1200);
  } catch (_) {}
}, 1500);

// ============================================================================
// Desktop GUI Redesign Controller (Unified Sidebar, Adaptive Stage, Popovers)
// ============================================================================
state.stageMode = "conference"; // "conference" | "dm" | "sg"
state.sidebarFilterTab = "all"; // "all" | "chats" | "echo"
state.callUiMode = "hidden";    // "hidden" | "modal" | "minimized"

function setStageMode(mode) {
  if (window.voqEnhancements && typeof window.voqEnhancements.closeBurnViewerIfOpen === "function") {
    window.voqEnhancements.closeBurnViewerIfOpen();
  }
  const container = document.getElementById("app-container");
  if (!container) return;
  if (state.stageMode === "dm" && mode !== "dm" && chatState && chatState.active) {
    closeChatModal();
  }
  state.stageMode = mode;
  container.classList.remove("stage-mode-conference", "stage-mode-dm", "stage-mode-sg", "narrow-reader-open");
  container.classList.add(`stage-mode-${mode}`);
  if (document.body) {
    document.body.classList.remove("stage-mode-conference", "stage-mode-dm", "stage-mode-sg");
    document.body.classList.add(`stage-mode-${mode}`);
  }
  const dmView = document.getElementById("stage-dm-view");
  const sgView = document.getElementById("stage-sg-view");
  if (dmView) dmView.classList.toggle("hidden", mode !== "dm");
  if (sgView) sgView.classList.toggle("hidden", mode !== "sg");
  if (typeof window.closeSidebarDrawer === "function") window.closeSidebarDrawer();
  if (typeof window.applyResponsiveColumnWidths === "function") window.applyResponsiveColumnWidths();
  renderUnifiedConversations();
}
window.setStageMode = setStageMode;

function closeAllPopovers(exceptId) {
  const ids = [
    "profile-dropdown-menu",
    "new-action-menu",
    "reader-overflow-menu",
    "chat-security-popover",
    "chat-more-menu",
    "chat-privacy-bar-bottom",
    "sg-security-popover",
    "sg-more-menu"
  ];
  ids.forEach((id) => {
    if (id === exceptId) return;
    const node = document.getElementById(id);
    if (node) node.classList.add("hidden");
  });
}

function togglePopover(popoverId) {
  const node = document.getElementById(popoverId);
  if (!node) return;
  const willOpen = node.classList.contains("hidden");
  closeAllPopovers(popoverId);
  node.classList.toggle("hidden", !willOpen);
}

let lastUnifiedConvKey = "";

function renderUnifiedConversations(force = false) {
  const listEl = document.getElementById("unified-conversations-list");
  if (!listEl) return;

  const tab = state.sidebarFilterTab || "all";
  const q = (state.searchQuery || "").trim().toLowerCase();
  const items = [];

  const formatConvTime = (ts) => {
    if (!ts || ts <= 0) return "";
    const d = new Date(ts * 1000);
    const now = new Date();
    const pad = (n) => String(n).padStart(2, "0");
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) {
      return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
    }
    if (d.getFullYear() === now.getFullYear()) {
      return `${pad(d.getDate())}.${pad(d.getMonth() + 1)} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
    }
    return `${pad(d.getDate())}.${pad(d.getMonth() + 1)}.${String(d.getFullYear()).slice(-2)}`;
  };

  if (tab === "all" || tab === "chats") {
    const groups = (typeof sgState !== "undefined" && Array.isArray(sgState.groups)) ? sgState.groups : [];
    groups.forEach((g) => {
      const title = g.title || t("sg_default_title") || "Secret Group";
      if (q && !title.toLowerCase().includes(q)) return;
      const memberCount = g.members ? Object.keys(g.members).length : 0;
      const isVoice = !!(g.is_active_voice || (sgState.voiceState && sgState.voiceState.is_connected && sgState.voiceState.group_id === g.id));
      const fallbackSub = isVoice ? (t("sg_on_air_badge") || "On Air") : (t("sg_members_short_format", memberCount) || `${memberCount} mbrs`);
      const lastTs = Number(g.last_ts || 0);
      items.push({
        type: "sg",
        id: g.id,
        title,
        subtitle: g.last_message || fallbackSub,
        lastTime: g.last_time || formatConvTime(lastTs),
        lastTS: lastTs,
        unread: Number(g.unread_count || 0),
        total: 0,
        icon: isVoice ? "🎙️" : "🔒",
        active: state.stageMode === "sg" && sgState.activeGroupId === g.id,
        priority: isVoice ? 3 : (g.unread_count > 0 ? 2 : 1)
      });
    });
  }

  if (tab === "all" || tab === "chats") {
    const contacts = Array.isArray(state.rawContacts) ? state.rawContacts : [];
    contacts.forEach((c) => {
      const title = c.nick || (c.npub ? c.npub.substring(0, 12) : "Contact");
      if (q && !title.toLowerCase().includes(q) && !(c.npub || "").toLowerCase().includes(q)) return;
      const dotClass = c.status === "ONLINE" ? "online" : (c.status === "AWAY" ? "away" : "offline");
      const targetKey = c.nick || c.pubkey || c.pk;
      const fallbackSub = c.status === "ONLINE" ? (t("status_online") || "online") : (c.label || "");
      const lastTs = Number(c.last_ts || 0);
      items.push({
        type: "dm",
        id: targetKey,
        title,
        subtitle: c.last_message || fallbackSub,
        lastTime: c.last_time || formatConvTime(lastTs),
        lastTS: lastTs,
        unread: Number(c.unread_count || 0),
        total: 0,
        icon: "@",
        dotClass,
        active: state.stageMode === "dm" && chatState && chatState.active && chatState.chatType === "e2e" && (chatState.target === c.nick || chatState.targetPK === c.pubkey),
        priority: c.status === "ONLINE" ? 2 : 0
      });
    });
  }

  if (tab === "all" || tab === "echo") {
    const areas = Array.isArray(state.rawAreas) ? state.rawAreas : [];
    areas.forEach((a) => {
      const disp = a.display_name || formatDisplayArea(a.name);
      const title = a.name === "NETMAIL" ? (t("area_netmail_display") || "NETMAIL") : disp;
      if (q && !title.toLowerCase().includes(q) && !(a.name || "").toLowerCase().includes(q)) return;
      const fallbackSub = a.name === "NETMAIL" ? (t("netmail_title") || "Private mail") : (a.description || "");
      const lastTs = Number(a.last_ts || 0);
      items.push({
        type: "echo",
        id: a.name,
        disp,
        title,
        subtitle: a.last_message || fallbackSub,
        lastTime: a.last_time || formatConvTime(lastTs),
        lastTS: lastTs,
        unread: Number(a.unread_count || 0),
        total: Number(a.total_count || 0),
        icon: a.name === "NETMAIL" ? "✉️" : "#",
        active: state.stageMode === "conference" && state.currentArea === a.name,
        priority: a.unread_count > 0 ? 2 : 0
      });
    });
  }

  items.sort((a, b) => (b.unread - a.unread) || (b.priority - a.priority) || (b.lastTS - a.lastTS));

  const renderKey = `${tab}|${q}|${state.stageMode}|` + items.map((it) => `${it.type}:${it.id}:${it.title}:${it.subtitle}:${it.lastTime}:${it.unread}:${it.total}:${it.dotClass || ""}:${it.active ? 1 : 0}`).join("|");
  if (!force && renderKey === lastUnifiedConvKey && listEl.children.length > 0) {
    return;
  }
  lastUnifiedConvKey = renderKey;

  if (items.length === 0) {
    listEl.innerHTML = `<div class="empty-state" style="padding: 20px 10px; font-size: 12px;">${escapeHtml(t("areas_no_matches") || "No conversations")}</div>`;
    return;
  }

  const html = items.map((item) => {
    const badgeHtml = item.unread > 0
      ? `<span class="unified-conv-badge unread">${item.unread}</span>`
      : (item.total > 0 ? `<span class="unified-conv-badge">${item.total}</span>` : "");
    const timeHtml = item.lastTime ? `<span class="unified-conv-time">${escapeHtml(item.lastTime)}</span>` : "";
    const metaHtml = (timeHtml || badgeHtml) ? `<span class="unified-conv-meta">${timeHtml}${badgeHtml}</span>` : "";
    const dotHtml = item.dotClass ? `<span class="conv-dot status-dot ${item.dotClass}"></span>` : "";
    return `
      <div class="unified-conv-item${item.active ? " active" : ""}" data-conv-type="${escapeHtml(item.type)}" data-conv-id="${escapeHtml(item.id)}" data-conv-disp="${escapeHtml(item.disp || item.title)}">
        <div class="unified-conv-avatar">
          <span>${item.icon}</span>
          ${dotHtml}
        </div>
        <div class="unified-conv-main">
          <div class="unified-conv-top">
            <span class="unified-conv-title">${escapeHtml(item.title)}</span>
            ${metaHtml}
          </div>
          ${item.subtitle ? `<div class="unified-conv-sub">${escapeHtml(item.subtitle)}</div>` : ""}
        </div>
      </div>`;
  }).join("");
  listEl.innerHTML = html;
}
window.renderUnifiedConversations = renderUnifiedConversations;

(function initDesktopRedesignWiring() {
  // Single delegated click listener on the unified conversation list (never lost across re-renders)
  const unifiedList = document.getElementById("unified-conversations-list");
  if (unifiedList) {
    unifiedList.addEventListener("click", async (e) => {
      const row = e.target.closest(".unified-conv-item");
      if (!row) return;
      const type = row.dataset.convType;
      const id = row.dataset.convId;
      const disp = row.dataset.convDisp || id;
      if (type === "sg") {
        openSecretGroupChat(id);
      } else if (type === "dm") {
        openChatModal("e2e", id);
      } else if (type === "echo") {
        setStageMode("conference");
        await callGo("goSelectArea", id);
        lastTreeKey = "";
        state.selectedMessageId = null;
        state.currentArea = id;
        if (el.currentAreaTitle) {
          el.currentAreaTitle.innerText = id === "NETMAIL" ? t("netmail_title") : disp;
        }
        if (el.btnOpenGroupChat) {
          el.btnOpenGroupChat.style.display = id === "NETMAIL" ? "none" : "";
        }
        const shareEchoUnifiedBtn = document.getElementById("btn-share-echo");
        if (shareEchoUnifiedBtn) {
          shareEchoUnifiedBtn.style.display = id === "NETMAIL" ? "none" : "";
        }
        if (el.threadsContainer) {
          el.threadsContainer.innerHTML = `<div class="empty-state">${t("feed_loading")}</div>`;
        }
        renderUnifiedConversations(true);
        syncStateWithBackend();
      }
    });
  }

  const tabsWrap = document.getElementById("sidebar-filter-tabs");
  if (tabsWrap) {
    tabsWrap.addEventListener("click", (e) => {
      const btn = e.target.closest(".sidebar-tab");
      if (!btn) return;
      const tab = btn.dataset.tab || "all";
      state.sidebarFilterTab = tab;
      tabsWrap.querySelectorAll(".sidebar-tab").forEach((b) => {
        const isActive = b === btn;
        b.classList.toggle("active", isActive);
        b.setAttribute("aria-selected", isActive ? "true" : "false");
      });
      renderUnifiedConversations(true);
    });
  }

  const btnNew = document.getElementById("btn-new-menu");
  if (btnNew) {
    btnNew.addEventListener("click", (e) => {
      e.stopPropagation();
      togglePopover("new-action-menu");
    });
  }
  const btnNewDm = document.getElementById("btn-new-dm-pick");
  if (btnNewDm) {
    btnNewDm.addEventListener("click", () => {
      closeAllPopovers();
      const m = document.getElementById("modal-add-contact");
      if (m) m.classList.remove("hidden");
    });
  }
  const btnNewGroup = document.getElementById("btn-new-group-pick");
  if (btnNewGroup) {
    btnNewGroup.addEventListener("click", () => {
      closeAllPopovers();
      const m = document.getElementById("modal-create-secret-group");
      if (m) m.classList.remove("hidden");
    });
  }
  const btnNewConf = document.getElementById("btn-new-conf-pick");
  if (btnNewConf) {
    btnNewConf.addEventListener("click", () => {
      closeAllPopovers();
      const m = document.getElementById("modal-create-area");
      if (m) m.classList.remove("hidden");
    });
  }

  const dockPairs = [
    ["btn-open-address-book", "modal-address-book"],
    ["btn-open-groups-dir", "modal-groups-directory"],
    ["btn-open-conferences-dir", "modal-conferences-directory"]
  ];
  dockPairs.forEach(([btnId, modalId]) => {
    const btn = document.getElementById(btnId);
    if (btn) {
      btn.addEventListener("click", () => {
        closeAllPopovers();
        const modal = document.getElementById(modalId);
        if (modal) modal.classList.remove("hidden");
      });
    }
  });

  const popoverTriggers = [
    ["btn-reader-more", "reader-overflow-menu"],
    ["btn-chat-security-info", "chat-security-popover"],
    ["btn-chat-more", "chat-more-menu"],
    ["btn-chat-privacy-toggle", "chat-privacy-bar-bottom"],
    ["btn-sg-security-info", "sg-security-popover"],
    ["btn-sg-more", "sg-more-menu"]
  ];
  popoverTriggers.forEach(([btnId, popId]) => {
    const btn = document.getElementById(btnId);
    if (btn) {
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        togglePopover(popId);
      });
    }
  });

  document.addEventListener("click", (e) => {
    if (e.target.closest(".popover-item")) {
      closeAllPopovers();
      return;
    }
    if (!e.target.closest(".popover-menu, .popover-anchor, .profile-menu-wrap, .new-menu-wrap, .overflow-menu-wrap")) {
      closeAllPopovers();
    }
  });

  const btnMinimizeCall = document.getElementById("btn-minimize-call");
  if (btnMinimizeCall) {
    btnMinimizeCall.addEventListener("click", () => {
      state.callUiMode = "minimized";
      const voiceModal = document.getElementById("modal-voice-call");
      const miniBar = document.getElementById("minimized-call-bar");
      if (voiceModal) voiceModal.classList.add("hidden");
      if (miniBar && state.activeCall) miniBar.classList.remove("hidden");
    });
  }
  const expandCall = () => {
    if (!state.activeCall) return;
    state.callUiMode = "modal";
    const voiceModal = document.getElementById("modal-voice-call");
    const miniBar = document.getElementById("minimized-call-bar");
    if (miniBar) miniBar.classList.add("hidden");
    if (voiceModal) voiceModal.classList.remove("hidden");
  };
  const btnExpandCall = document.getElementById("btn-expand-call");
  if (btnExpandCall) btnExpandCall.addEventListener("click", expandCall);
  const miniLeft = document.querySelector(".minimized-call-left");
  if (miniLeft) miniLeft.addEventListener("click", expandCall);

  const btnMiniMute = document.getElementById("btn-minimized-mute");
  if (btnMiniMute) {
    btnMiniMute.addEventListener("click", () => {
      const mainMute = document.getElementById("btn-mute");
      if (mainMute) mainMute.click();
    });
  }
  const btnMiniHangup = document.getElementById("btn-minimized-hangup");
  if (btnMiniHangup) {
    btnMiniHangup.addEventListener("click", () => {
      const mainHangup = document.getElementById("btn-hangup");
      if (mainHangup) mainHangup.click();
    });
  }

  document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      const input = document.getElementById("global-search-input");
      if (input) {
        input.focus();
        input.select();
      }
    }
  });
})();

// ============================================================================
// Responsive Layout, Collapsible Sidebar Drawer & Resizable Column Splitters
// (Cross-platform: Windows WebView2, Linux WebKitGTK, macOS WKWebView)
// ============================================================================
(function initResponsiveDesktopLayout() {
  const STORAGE_SIDEBAR_W = "l33_col_sidebar_w";
  const STORAGE_MESSAGES_W = "l33_col_messages_w";
  const DEFAULT_SIDEBAR_W = 260;
  const DEFAULT_MESSAGES_W_WIDE = 380;
  const DEFAULT_MESSAGES_W_COMPACT = 300;
  const MIN_SIDEBAR_W = 180;
  const MAX_SIDEBAR_W = 440;
  const MIN_MESSAGES_W = 220;
  const MAX_MESSAGES_W = 600;
  const MIN_READER_W = 220;
  const MIN_CHAT_W = 260;
  const SIDEBAR_COMPACT_THRESHOLD = 220;
  const CONF_DRAWER_BP = 1080;
  const CHAT_DRAWER_BP = 820;
  const NARROW_DETAIL_BP = 700;

  const container = document.getElementById("app-container");
  const sidebarEl = document.getElementById("app-sidebar") || document.querySelector(".sidebar");
  const backdropEl = document.getElementById("sidebar-drawer-backdrop");
  const drawerBtn = document.getElementById("btn-sidebar-drawer");
  const splitterSidebar = document.getElementById("splitter-sidebar");
  const splitterMessages = document.getElementById("splitter-messages");
  const readerBackBtn = document.getElementById("btn-reader-back");
  const threadsContainer = document.getElementById("threads-container");
  const unifiedList = document.getElementById("unified-conversations-list");

  if (!container) return;

  if (document.body) {
    document.body.classList.add(`stage-mode-${state.stageMode || "conference"}`);
  }

  function isDrawerModeActive() {
    const w = window.innerWidth || 1200;
    const mode = state.stageMode || "conference";
    if (mode === "dm" || mode === "sg") {
      return w < CHAT_DRAWER_BP;
    }
    return w < CONF_DRAWER_BP;
  }

  function isNarrowDetailMode() {
    return (window.innerWidth || 1200) < NARROW_DETAIL_BP && (state.stageMode || "conference") === "conference";
  }

  function openSidebarDrawer() {
    if (!isDrawerModeActive()) return;
    container.classList.add("drawer-open");
    if (backdropEl) backdropEl.classList.remove("hidden");
    if (drawerBtn) drawerBtn.setAttribute("aria-expanded", "true");
  }

  function closeSidebarDrawer() {
    container.classList.remove("drawer-open");
    if (backdropEl) backdropEl.classList.add("hidden");
    if (drawerBtn) drawerBtn.setAttribute("aria-expanded", "false");
  }

  function toggleSidebarDrawer() {
    if (container.classList.contains("drawer-open")) {
      closeSidebarDrawer();
    } else {
      openSidebarDrawer();
    }
  }

  window.openSidebarDrawer = openSidebarDrawer;
  window.closeSidebarDrawer = closeSidebarDrawer;
  window.toggleSidebarDrawer = toggleSidebarDrawer;

  function parseStoredWidth(key) {
    const raw = typeof safeStorageGet === "function" ? safeStorageGet(key, null) : null;
    if (raw === null || raw === "") return null;
    const n = parseInt(raw, 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }

  function syncSidebarCompactClass(effectiveWidth) {
    if (!sidebarEl) return;
    if (isDrawerModeActive()) {
      sidebarEl.classList.remove("sidebar-compact");
      return;
    }
    sidebarEl.classList.toggle("sidebar-compact", effectiveWidth < SIDEBAR_COMPACT_THRESHOLD);
  }

  function applyResponsiveColumnWidths() {
    const vw = window.innerWidth || 1200;
    const mode = state.stageMode || "conference";
    const drawerMode = isDrawerModeActive();

    if (!drawerMode) {
      closeSidebarDrawer();
    }
    if (vw >= NARROW_DETAIL_BP) {
      container.classList.remove("narrow-reader-open");
    }

    const savedSidebar = parseStoredWidth(STORAGE_SIDEBAR_W);
    const savedMessages = parseStoredWidth(STORAGE_MESSAGES_W);

    let sidebarW = savedSidebar !== null ? savedSidebar : DEFAULT_SIDEBAR_W;
    if (!drawerMode) {
      const maxAllowedSidebar = (mode === "dm" || mode === "sg")
        ? Math.max(MIN_SIDEBAR_W, Math.min(MAX_SIDEBAR_W, vw - MIN_CHAT_W - 10))
        : Math.max(MIN_SIDEBAR_W, Math.min(MAX_SIDEBAR_W, vw - MIN_MESSAGES_W - MIN_READER_W - 14));
      sidebarW = Math.max(MIN_SIDEBAR_W, Math.min(sidebarW, maxAllowedSidebar));
      container.style.setProperty("--sidebar-width", `${Math.round(sidebarW)}px`);
      syncSidebarCompactClass(sidebarW);
    } else {
      container.style.removeProperty("--sidebar-width");
      syncSidebarCompactClass(DEFAULT_SIDEBAR_W);
    }

    if (mode === "conference" && vw >= NARROW_DETAIL_BP) {
      const defaultMsgW = drawerMode ? DEFAULT_MESSAGES_W_COMPACT : DEFAULT_MESSAGES_W_WIDE;
      const desiredMsgW = savedMessages !== null ? savedMessages : defaultMsgW;
      const availableForMsgAndReader = drawerMode ? (vw - 8) : (vw - sidebarW - 14);
      const maxAllowedMsg = Math.max(MIN_MESSAGES_W, Math.min(MAX_MESSAGES_W, availableForMsgAndReader - MIN_READER_W));
      const clampedMsgW = Math.max(MIN_MESSAGES_W, Math.min(desiredMsgW, maxAllowedMsg));
      container.style.setProperty("--messages-width", `${Math.round(clampedMsgW)}px`);
    } else {
      container.style.removeProperty("--messages-width");
    }
  }
  window.applyResponsiveColumnWidths = applyResponsiveColumnWidths;

  // Wire drawer controls
  if (drawerBtn) {
    drawerBtn.addEventListener("click", (e) => {
      e.stopPropagation();
      toggleSidebarDrawer();
    });
  }
  if (backdropEl) {
    backdropEl.addEventListener("click", () => closeSidebarDrawer());
  }
  if (unifiedList) {
    unifiedList.addEventListener("click", (e) => {
      if (e.target.closest(".unified-conv-item")) {
        closeSidebarDrawer();
        container.classList.remove("narrow-reader-open");
      }
    });
  }
  document.querySelectorAll(".cyber-dock.five-dock .cyber-dock-btn").forEach((btn) => {
    btn.addEventListener("click", () => closeSidebarDrawer());
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && container.classList.contains("drawer-open")) {
      closeSidebarDrawer();
    }
  });

  // Wire narrow master-detail (< 700px)
  if (threadsContainer) {
    threadsContainer.addEventListener("click", (e) => {
      if (!isNarrowDetailMode()) return;
      if (e.target.closest(".thread-toggle-btn, .fold-toggle, button")) return;
      if (e.target.closest(".thread-item, .tree-msg-row, .msg-item, .thread-card, [data-msg-id]")) {
        container.classList.add("narrow-reader-open");
      }
    });
  }
  if (readerBackBtn) {
    readerBackBtn.addEventListener("click", () => {
      container.classList.remove("narrow-reader-open");
    });
  }

  // Wire cross-platform drag splitters (Mouse + Touch)
  function attachSplitter(handleEl, kind) {
    if (!handleEl) return;

    function startDrag(clientX) {
      if (kind === "sidebar" && isDrawerModeActive()) return;
      if (kind === "messages" && (window.innerWidth || 1200) < NARROW_DETAIL_BP) return;

      const startX = clientX;
      const startSidebarW = sidebarEl ? sidebarEl.getBoundingClientRect().width : DEFAULT_SIDEBAR_W;
      const messagesEl = document.querySelector(".messages-column");
      const startMessagesW = messagesEl ? messagesEl.getBoundingClientRect().width : DEFAULT_MESSAGES_W_WIDE;

      handleEl.classList.add("active");
      document.body.classList.add("col-resizing");

      function onMove(moveX) {
        const dx = moveX - startX;
        const vw = window.innerWidth || 1200;
        const mode = state.stageMode || "conference";

        if (kind === "sidebar") {
          const maxW = (mode === "dm" || mode === "sg")
            ? Math.max(MIN_SIDEBAR_W, Math.min(MAX_SIDEBAR_W, vw - MIN_CHAT_W - 10))
            : Math.max(MIN_SIDEBAR_W, Math.min(MAX_SIDEBAR_W, vw - MIN_MESSAGES_W - MIN_READER_W - 14));
          const nextW = Math.max(MIN_SIDEBAR_W, Math.min(maxW, Math.round(startSidebarW + dx)));
          container.style.setProperty("--sidebar-width", `${nextW}px`);
          syncSidebarCompactClass(nextW);
          if (typeof safeStorageSet === "function") safeStorageSet(STORAGE_SIDEBAR_W, String(nextW));
        } else if (kind === "messages") {
          const drawerMode = isDrawerModeActive();
          const curSidebarW = drawerMode ? 0 : (sidebarEl ? sidebarEl.getBoundingClientRect().width : DEFAULT_SIDEBAR_W);
          const maxW = Math.max(MIN_MESSAGES_W, Math.min(MAX_MESSAGES_W, vw - curSidebarW - MIN_READER_W - 14));
          const nextW = Math.max(MIN_MESSAGES_W, Math.min(maxW, Math.round(startMessagesW + dx)));
          container.style.setProperty("--messages-width", `${nextW}px`);
          if (typeof safeStorageSet === "function") safeStorageSet(STORAGE_MESSAGES_W, String(nextW));
        }
      }

      function onMouseMove(ev) {
        onMove(ev.clientX);
      }
      function onTouchMove(ev) {
        if (ev.touches && ev.touches.length > 0) {
          ev.preventDefault();
          onMove(ev.touches[0].clientX);
        }
      }
      function cleanup() {
        handleEl.classList.remove("active");
        document.body.classList.remove("col-resizing");
        window.removeEventListener("mousemove", onMouseMove);
        window.removeEventListener("mouseup", cleanup);
        window.removeEventListener("touchmove", onTouchMove);
        window.removeEventListener("touchend", cleanup);
        window.removeEventListener("touchcancel", cleanup);
      }

      window.addEventListener("mousemove", onMouseMove);
      window.addEventListener("mouseup", cleanup);
      window.addEventListener("touchmove", onTouchMove, { passive: false });
      window.addEventListener("touchend", cleanup);
      window.addEventListener("touchcancel", cleanup);
    }

    handleEl.addEventListener("mousedown", (e) => {
      if (e.button !== 0) return;
      e.preventDefault();
      startDrag(e.clientX);
    });
    handleEl.addEventListener("touchstart", (e) => {
      if (e.touches && e.touches.length === 1) {
        startDrag(e.touches[0].clientX);
      }
    }, { passive: true });
    handleEl.addEventListener("dblclick", () => {
      if (kind === "sidebar") {
        if (typeof safeStorageSet === "function") safeStorageSet(STORAGE_SIDEBAR_W, "");
      } else {
        if (typeof safeStorageSet === "function") safeStorageSet(STORAGE_MESSAGES_W, "");
      }
      applyResponsiveColumnWidths();
    });
  }

  attachSplitter(splitterSidebar, "sidebar");
  attachSplitter(splitterMessages, "messages");

  let resizeRaf = 0;
  window.addEventListener("resize", () => {
    if (resizeRaf) cancelAnimationFrame(resizeRaf);
    resizeRaf = requestAnimationFrame(() => {
      resizeRaf = 0;
      applyResponsiveColumnWidths();
    });
  });

  applyResponsiveColumnWidths();
})();

// ============================================================================
// VOQ Deep-Link Router & Share-Link Helpers (voq:// + Nostr/Nsite Web Bridge)
// ============================================================================
(function initVOQDeepLinks() {
  let queuedIncomingURI = "";

  function isAppUnlockedAndReady() {
    const picker = document.getElementById("modal-account-picker");
    if (picker && !picker.classList.contains("hidden")) return false;
    const lockModal = document.getElementById("modal-pin-lock");
    if (lockModal && !lockModal.classList.contains("hidden")) return false;
    return typeof window.goResolveDeepLink === "function";
  }

  function showDeepLinkAlert(msg) {
    if (typeof showAlertModal === "function") {
      showAlertModal(msg);
    } else if (typeof showToast === "function") {
      showToast(msg, "error");
    } else {
      alert(msg);
    }
  }

  async function executeDeepLink(rawURI) {
    const uri = String(rawURI || "").trim();
    if (!uri) return;
    if (!isAppUnlockedAndReady()) {
      queuedIncomingURI = uri;
      return;
    }

    try {
      const resp = await callGo("goResolveDeepLink", uri);
      if (!resp || !resp.ok) {
        if (resp && resp.access_denied) {
          showDeepLinkAlert(t("deeplink_secret_access_denied"));
        } else {
          showDeepLinkAlert((resp && resp.error) || t("deeplink_invalid"));
        }
        return;
      }

      const res = resp.resolution || {};
      const dl = res.deeplink || {};

      if (dl.type === "user") {
        const pk = dl.pubkey_hex || dl.npub;
        if (res.is_known_peer && typeof openChatModal === "function") {
          await openChatModal("e2e", pk);
        } else if (typeof openUnknownUserModal === "function") {
          openUnknownUserModal(pk, dl.name_hint || "");
        } else if (typeof openChatModal === "function") {
          await openChatModal("e2e", pk);
        }
        return;
      }

      if (dl.type === "echo" || dl.type === "post") {
        if (res.needs_network_switch && res.target_network_key && typeof callGo === "function") {
          if (typeof window.goSwitchNetwork === "function") {
            await callGo("goSwitchNetwork", res.target_network_key, res.target_network_name || "");
          }
        }
        if (dl.area && typeof selectArea === "function") {
          await selectArea(dl.area);
        }
        if (dl.type === "post" && dl.event_id) {
          if (!res.post_found_locally && typeof window.goFetchPostByID === "function") {
            await callGo("goFetchPostByID", dl.event_id);
            if (typeof showToast === "function") showToast(t("deeplink_post_fetching"), "info");
          }
          if (typeof selectMessageById === "function") {
            selectMessageById(dl.event_id);
          }
        }
      }
    } catch (e) {
      console.error("Deep-link execution error:", e);
      showDeepLinkAlert(t("deeplink_invalid"));
    }
  }

  window.voqHandleIncomingDeepLink = function (uri) {
    if (!uri) return;
    if (!isAppUnlockedAndReady()) {
      queuedIncomingURI = String(uri);
      return;
    }
    executeDeepLink(uri);
  };

  window.voqDrainPendingDeepLink = async function () {
    if (!isAppUnlockedAndReady()) return;
    if (queuedIncomingURI) {
      const next = queuedIncomingURI;
      queuedIncomingURI = "";
      await executeDeepLink(next);
      return;
    }
    if (typeof window.goConsumePendingDeepLink === "function") {
      try {
        const pending = await window.goConsumePendingDeepLink();
        if (pending && String(pending).trim()) {
          await executeDeepLink(String(pending).trim());
        }
      } catch (_) {}
    }
  };

  window.voqShareDeepLink = async function (kind, targetID, areaOrHint, asWeb) {
    if (typeof window.goBuildShareDeepLink !== "function") return null;
    try {
      const resp = await callGo("goBuildShareDeepLink", kind, targetID || "", areaOrHint || "");
      if (!resp || !resp.ok) {
        showDeepLinkAlert((resp && resp.error) || t("deeplink_invalid"));
        return null;
      }
      const chosen = asWeb && resp.web_url ? resp.web_url : resp.voq_uri;
      if (chosen && typeof copyToClipboard === "function") {
        await copyToClipboard(chosen);
      } else if (chosen && navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(chosen);
      }
      if (typeof showToast === "function") {
        showToast(asWeb ? t("deeplink_copied_web") : t("deeplink_copied_voq"), "success");
      }
      return resp;
    } catch (e) {
      console.error("voqShareDeepLink error:", e);
      return null;
    }
  };

  // Header & menu Share icon buttons (normal click -> web link; Alt+click -> voq:// link)
  const btnShareMyProfile = document.getElementById("btn-share-my-profile");
  if (btnShareMyProfile) {
    btnShareMyProfile.addEventListener("click", (e) => {
      const menu = document.getElementById("profile-dropdown-menu");
      if (menu) menu.classList.add("hidden");
      const myNpub = (typeof state !== "undefined" && (state.myNpub || state.myPubKey)) || "";
      const myNickEl = document.getElementById("my-nickname");
      const myNick = myNickEl ? myNickEl.textContent.trim() : "";
      if (myNpub) {
        window.voqShareDeepLink("user", myNpub, myNick, !e.altKey);
      }
    });
  }

  const btnShareEcho = document.getElementById("btn-share-echo");
  if (btnShareEcho) {
    btnShareEcho.addEventListener("click", (e) => {
      const area = (typeof state !== "undefined" && state.currentArea) ? state.currentArea : "";
      if (area && area !== "NETMAIL") {
        window.voqShareDeepLink("echo", area, "", !e.altKey);
      }
    });
  }

  const btnSharePost = document.getElementById("btn-share-post");
  if (btnSharePost) {
    btnSharePost.addEventListener("click", (e) => {
      const msg = (typeof state !== "undefined" && state.currentMessage) ? state.currentMessage : null;
      const area = (typeof state !== "undefined" && state.currentArea) ? state.currentArea : "";
      if (msg && msg.id && area !== "NETMAIL") {
        window.voqShareDeepLink("post", msg.id, area, !e.altKey);
      } else if (area && area !== "NETMAIL") {
        window.voqShareDeepLink("echo", area, "", !e.altKey);
      }
    });
  }

  // Periodically drain pending cold-start deep link once profile/unlock completes
  setInterval(() => {
    if (isAppUnlockedAndReady()) {
      window.voqDrainPendingDeepLink();
    }
  }, 800);

  // CSP-safe event listeners (replacing inline HTML event attributes)
  document.addEventListener("contextmenu", (e) => e.preventDefault());
  document.addEventListener("click", (e) => {
    const img = e.target && e.target.closest ? e.target.closest(".chat-msg-img, .sg-chat-img") : null;
    if (img) img.classList.toggle("expanded");
  });
  const langModalSelect = document.getElementById("select-lang-modal");
  if (langModalSelect) {
    langModalSelect.addEventListener("change", (e) => {
      if (window.i18n && typeof window.i18n.setLanguage === "function") {
        window.i18n.setLanguage(e.target.value);
      }
    });
  }

  // Idle temporary-file cleanup: user-activity heartbeat (throttled to 60s) & blocking overlay
  let lastActivityTouchMs = 0;
  const touchUserActivity = () => {
    const now = Date.now();
    if (now - lastActivityTouchMs < 60000) return;
    lastActivityTouchMs = now;
    if (typeof window.goTouchUserActivity === "function") {
      try {
        window.goTouchUserActivity();
      } catch (_) {}
    }
  };
  ["pointerdown", "keydown", "wheel"].forEach((evt) => {
    document.addEventListener(evt, touchUserActivity, { passive: true });
  });

  window.onMaintenanceState = (active, message) => {
    let overlay = document.getElementById("voq-maintenance-overlay");
    if (!active) {
      if (overlay) overlay.remove();
      return;
    }
    if (!overlay) {
      overlay = document.createElement("div");
      overlay.id = "voq-maintenance-overlay";
      overlay.style.cssText =
        "position:fixed;inset:0;z-index:999999;background:rgba(10,12,18,0.82);" +
        "display:flex;align-items:center;justify-content:center;pointer-events:all;" +
        "backdrop-filter:blur(3px);color:#f59e0b;font-family:monospace;font-size:15px;";
      const box = document.createElement("div");
      box.id = "voq-maintenance-overlay-text";
      box.style.cssText =
        "padding:18px 26px;border:1px solid #f59e0b;border-radius:10px;" +
        "background:#111827;box-shadow:0 8px 32px rgba(0,0,0,0.6);";
      overlay.appendChild(box);
      document.body.appendChild(overlay);
    }
    const textEl = document.getElementById("voq-maintenance-overlay-text");
    if (textEl) {
      textEl.textContent = message || "🧹 Cleaning temporary files...";
    }
  };
})();

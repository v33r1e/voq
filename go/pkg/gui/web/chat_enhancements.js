// chat_enhancements.js — Echo-to-DM Forwarding, DM & Secret Group Reply Quoting
// (full + partial text selection + jump/highlight), OS Image Clipboard Copy/Paste, and Desktop DnD.
// All dynamic DOM nodes are constructed with textContent (never innerHTML) to preserve WebView XSS hardening.

(function () {
  "use strict";

  function tr(key, fallback) {
    if (window.i18n && typeof window.i18n.t === "function") {
      const v = window.i18n.t(key);
      if (v && v !== key) return v;
    }
    return fallback;
  }

  function toast(msg) {
    if (typeof showToast === "function") {
      showToast(msg);
    } else if (typeof window.showToast === "function") {
      window.showToast(msg);
    }
  }

  function invokeGo(name, ...args) {
    if (typeof callGo === "function") return callGo(name, ...args);
    if (typeof window.callGo === "function") return window.callGo(name, ...args);
    return Promise.resolve(null);
  }

  function getAppState() {
    if (typeof state !== "undefined" && state) return state;
    return window.state || null;
  }

  function getChatState() {
    if (typeof chatState !== "undefined" && chatState) return chatState;
    return window.chatState || null;
  }

  function getSGState() {
    if (typeof sgState !== "undefined" && sgState) return sgState;
    return window.sgState || null;
  }

  const MAX_SNIPPET = 240;
  function sanitizeSnippet(raw) {
    if (!raw) return "";
    const cleaned = String(raw)
      .replace(/[\u202A-\u202E\u2066-\u2069\u200E\u200F\u061C\x00-\x08\x0B\x0C\x0E-\x1F\x7F]/g, "")
      .replace(/\s+/g, " ")
      .trim();
    if (cleaned.length > MAX_SNIPPET) {
      return cleaned.slice(0, MAX_SNIPPET - 1).trim() + "…";
    }
    return cleaned;
  }

  function isBurnMedia(textOrSrc) {
    const s = String(textOrSrc || "").toLowerCase();
    return s.includes("/burn-media") || s.includes('"burn_image"') || s.includes("burn_after_unblur") || s.includes('"burn_ttl"');
  }

  const enhState = {
    dmReply: null,     // { mid, nick, snippet, partial }
    dmForward: null,   // { area, event_id, author, subject, body, attach_ref }
    sgReply: null,     // { mid, nick, snippet, partial }
    pendingSelection: null, // { scope: "dm"|"sg", mid, nick, snippet }
    forwardCandidates: [],
    forwardDraft: null,
  };

  // =========================================================================
  // 1. Unified Composer Context Banners (DM & Secret Group)
  // =========================================================================
  function renderDMBanner() {
    const banner = document.getElementById("chat-composer-banner");
    const titleEl = document.getElementById("chat-composer-banner-title");
    const snipEl = document.getElementById("chat-composer-banner-snippet");
    if (!banner || !titleEl || !snipEl) return;

    if (enhState.dmForward) {
      const f = enhState.dmForward;
      titleEl.textContent = "↪ " + tr("forward_from_label", "Forwarded from") + " " + (f.area || "") + (f.author ? " · " + f.author : "");
      snipEl.textContent = sanitizeSnippet(f.subject ? (f.subject + " — " + f.body) : f.body);
      banner.classList.remove("hidden");
      return;
    }
    if (enhState.dmReply) {
      const r = enhState.dmReply;
      titleEl.textContent = "↩ " + tr("reply_to_label", "Reply to") + " " + (r.nick || "");
      snipEl.textContent = r.partial ? ("«" + r.snippet + "»") : r.snippet;
      banner.classList.remove("hidden");
      return;
    }
    banner.classList.add("hidden");
  }

  function renderSGBanner() {
    const banner = document.getElementById("sg-composer-banner");
    const titleEl = document.getElementById("sg-composer-banner-title");
    const snipEl = document.getElementById("sg-composer-banner-snippet");
    if (!banner || !titleEl || !snipEl) return;

    if (enhState.sgReply) {
      const r = enhState.sgReply;
      titleEl.textContent = "↩ " + tr("reply_to_label", "Reply to") + " " + (r.nick || "");
      snipEl.textContent = r.partial ? ("«" + r.snippet + "»") : r.snippet;
      banner.classList.remove("hidden");
      return;
    }
    banner.classList.add("hidden");
  }

  function clearDMContext() {
    enhState.dmReply = null;
    enhState.dmForward = null;
    renderDMBanner();
  }

  function clearSGContext() {
    enhState.sgReply = null;
    renderSGBanner();
  }

  function setDMReply(mid, nick, snippet, isPartial) {
    if (!mid) return;
    enhState.dmForward = null;
    const clean = isBurnMedia(snippet) ? "🔥 Burn-after-unblur media" : sanitizeSnippet(snippet);
    enhState.dmReply = { mid, nick: sanitizeSnippet(nick), snippet: clean, partial: Boolean(isPartial) && !isBurnMedia(snippet) };
    renderDMBanner();
    const input = document.getElementById("chat-input-text");
    if (input) input.focus();
  }

  function setSGReply(mid, nick, snippet, isPartial) {
    if (!mid) return;
    const clean = isBurnMedia(snippet) ? "🔥 Burn-after-unblur media" : sanitizeSnippet(snippet);
    enhState.sgReply = { mid, nick: sanitizeSnippet(nick), snippet: clean, partial: Boolean(isPartial) && !isBurnMedia(snippet) };
    renderSGBanner();
    const input = document.getElementById("sg-chat-input-text");
    if (input) input.focus();
  }

  // =========================================================================
  // 2. Echo-to-DM Forwarding (Variant A: Pick Contact -> Open DM with Banner)
  // =========================================================================
  function getActiveEchoMessage() {
    const st = getAppState();
    if (!st) return null;
    return st.selectedMessage || null;
  }

  async function openForwardRecipientModal() {
    const msg = getActiveEchoMessage();
    if (!msg) return;

    const st = getAppState();
    let attachRef = "";
    if (msg.media_attachment && msg.media_attachment.url) {
      attachRef = msg.media_attachment.url;
    } else if (msg.image_attachment && msg.image_attachment.url) {
      attachRef = msg.image_attachment.url;
    } else if (msg.image_url) {
      attachRef = msg.image_url;
    }

    enhState.forwardDraft = {
      area: (st && st.currentArea) || msg.area || "",
      event_id: msg.id || "",
      author: msg.from || "",
      subject: msg.subject || msg.subj || "",
      body: msg.body || "",
      attach_ref: attachRef,
    };

    const modal = document.getElementById("modal-forward-recipient");
    const searchInput = document.getElementById("forward-recipient-search");
    if (!modal) return;

    // Collect candidates from state.rawContacts/contacts and goGetAppInfo (recent dialogs + contacts)
    const byKey = new Map();
    const addCandidate = (pk, nick, badge) => {
      if (!pk) return;
      const k = String(pk).toLowerCase();
      if (!byKey.has(k)) {
        byKey.set(k, { pk: String(pk), nick: nick || String(pk).slice(0, 8), badge });
      }
    };
    try {
      const appInfo = await invokeGo("goGetAppInfo");
      if (appInfo && Array.isArray(appInfo.chat_dialogs)) {
        appInfo.chat_dialogs.forEach((d) => addCandidate(d.peer_pk, d.peer_nick, tr("filter_chats", "Chat")));
      }
      if (appInfo && Array.isArray(appInfo.contacts)) {
        appInfo.contacts.forEach((c) => addCandidate(c.pubkey || c.pk || c.hex, c.nick || c.name, tr("dock_contacts", "Contact")));
      }
    } catch (e) {
      console.error("Failed loading forward recipients:", e);
    }
    const localContacts = (st && (st.rawContacts || st.contacts)) || [];
    if (Array.isArray(localContacts)) {
      localContacts.forEach((c) => addCandidate(c.pubkey || c.pk || c.hex, c.nick || c.name, tr("dock_contacts", "Contact")));
    }

    enhState.forwardCandidates = Array.from(byKey.values());
    if (searchInput) searchInput.value = "";
    renderForwardRecipientList("");
    modal.classList.remove("hidden");
    if (searchInput) searchInput.focus();
  }

  function renderForwardRecipientList(query) {
    const listEl = document.getElementById("forward-recipient-list");
    if (!listEl) return;
    while (listEl.firstChild) listEl.removeChild(listEl.firstChild);

    const q = String(query || "").trim().toLowerCase();
    const filtered = enhState.forwardCandidates.filter((c) => !q || c.nick.toLowerCase().includes(q) || c.pk.toLowerCase().includes(q));
    if (filtered.length === 0) {
      const empty = document.createElement("div");
      empty.className = "text-muted";
      empty.style.padding = "12px";
      empty.style.textAlign = "center";
      empty.textContent = tr("no_results", "No contacts found");
      listEl.appendChild(empty);
      return;
    }

    filtered.forEach((c) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "forward-recipient-item";

      const nameSpan = document.createElement("span");
      nameSpan.textContent = c.nick;
      const metaSpan = document.createElement("span");
      metaSpan.className = "text-muted";
      metaSpan.style.fontSize = "11px";
      metaSpan.textContent = c.badge;

      btn.appendChild(nameSpan);
      btn.appendChild(metaSpan);
      btn.addEventListener("click", () => {
        const modal = document.getElementById("modal-forward-recipient");
        if (modal) modal.classList.add("hidden");
        enhState.dmReply = null;
        enhState.dmForward = enhState.forwardDraft;
        if (typeof openChatModal === "function") {
          openChatModal("e2e", c.pk);
        }
        renderDMBanner();
        const input = document.getElementById("chat-input-text");
        if (input) input.focus();
      });
      listEl.appendChild(btn);
    });
  }

  // =========================================================================
  // 3. Jump-to-Original Navigation, Pulse & Fragment Highlight
  // =========================================================================
  function ensureJumpBottomBtn(containerEl, btnId) {
    if (!containerEl) return null;
    let btn = document.getElementById(btnId);
    if (!btn) {
      btn = document.createElement("button");
      btn.type = "button";
      btn.id = btnId;
      btn.className = "chat-jump-bottom-btn hidden";
      btn.title = tr("jump_back_bottom", "Back to bottom");
      btn.textContent = "↓";
      btn.addEventListener("click", () => {
        containerEl.scrollTo({ top: containerEl.scrollHeight, behavior: "smooth" });
        btn.classList.add("hidden");
      });
      containerEl.appendChild(btn);
    }
    return btn;
  }

  function highlightSubstringInElement(textEl, snippet) {
    if (!textEl || !snippet) return;
    const probe = snippet.replace(/[…]+$/, "").trim();
    if (probe.length < 2) return;

    const walker = document.createTreeWalker(textEl, NodeFilter.SHOW_TEXT, null);
    let node;
    const lowerProbe = probe.toLowerCase();
    while ((node = walker.nextNode())) {
      const idx = node.nodeValue.toLowerCase().indexOf(lowerProbe);
      if (idx >= 0) {
        const before = document.createTextNode(node.nodeValue.slice(0, idx));
        const mark = document.createElement("mark");
        mark.className = "quote-fragment-mark";
        mark.textContent = node.nodeValue.slice(idx, idx + probe.length);
        const after = document.createTextNode(node.nodeValue.slice(idx + probe.length));
        const parent = node.parentNode;
        if (parent) {
          parent.insertBefore(before, node);
          parent.insertBefore(mark, node);
          parent.insertBefore(after, node);
          parent.removeChild(node);
          setTimeout(() => mark.classList.add("fade-out"), 1200);
          setTimeout(() => {
            if (mark.parentNode) {
              mark.parentNode.replaceChild(document.createTextNode(mark.textContent), mark);
            }
          }, 2800);
        }
        break;
      }
    }
  }

  function jumpToMessageInContainer(containerId, jumpBtnId, msgId, partialSnippet) {
    const container = document.getElementById(containerId);
    if (!container || !msgId) return;
    const rows = container.querySelectorAll("[data-msg-id]");
    let targetRow = null;
    for (const r of rows) {
      if (r.dataset.msgId === msgId) {
        targetRow = r;
        break;
      }
    }
    if (!targetRow) {
      toast(tr("quote_orig_not_found", "Original message not found"));
      return;
    }

    targetRow.scrollIntoView({ behavior: "smooth", block: "center" });
    targetRow.classList.remove("msg-jump-highlight");
    void targetRow.offsetWidth;
    targetRow.classList.add("msg-jump-highlight");
    setTimeout(() => targetRow.classList.remove("msg-jump-highlight"), 1700);

    if (partialSnippet) {
      const textEl = targetRow.querySelector(".chat-msg-text");
      highlightSubstringInElement(textEl, partialSnippet);
    }

    const jumpBtn = ensureJumpBottomBtn(container, jumpBtnId);
    if (jumpBtn) jumpBtn.classList.remove("hidden");
  }

  async function jumpToForwardedEcho(area, eventId) {
    if (!area || !eventId) {
      toast(tr("forward_source_unavailable", "Original post is unavailable locally"));
      return;
    }
    try {
      if (typeof closeChatModal === "function") closeChatModal();
      if (typeof setStageMode === "function") setStageMode("conference");
      await invokeGo("goSelectArea", area);
      const st = getAppState();
      if (st) {
        st.currentArea = area;
        st.selectedMessageId = null;
      }
      if (typeof syncStateWithBackend === "function") {
        await syncStateWithBackend();
      }
      const tree = (st && st.treeItems) || [];
      const found = tree.some((it) => it && (it.id === eventId || it.message_id === eventId));
      if (found && typeof selectTreeItemById === "function") {
        selectTreeItemById(eventId, true);
        return;
      }
      toast(tr("forward_source_unavailable", "Original post is unavailable locally"));
    } catch (_) {
      toast(tr("forward_source_unavailable", "Original post is unavailable locally"));
    }
  }

  // =========================================================================
  // 4. Message Bubble Decorators (Safe DOM APIs — Zero innerHTML)
  // =========================================================================
  function buildQuoteCard(replyTo, onJump) {
    const card = document.createElement("button");
    card.type = "button";
    card.className = "msg-quote-card";

    const author = document.createElement("div");
    author.className = "msg-quote-author";
    author.textContent = "↩ " + (replyTo.nick || "");
    card.appendChild(author);

    const snip = document.createElement("div");
    snip.className = "msg-quote-snippet";
    snip.textContent = replyTo.partial ? ("«" + (replyTo.snippet || "") + "»") : (replyTo.snippet || "");
    card.appendChild(snip);

    if (replyTo.mismatch) {
      const warn = document.createElement("div");
      warn.className = "msg-quote-mismatch";
      warn.textContent = "⚠ " + tr("quote_mismatch_warn", "Quote differs from original");
      card.appendChild(warn);
    }

    card.addEventListener("click", (e) => {
      e.stopPropagation();
      onJump();
    });
    return card;
  }

  function buildForwardCard(fwd) {
    const card = document.createElement("button");
    card.type = "button";
    card.className = "msg-forward-card";

    const hdr = document.createElement("div");
    hdr.className = "msg-forward-header";
    hdr.textContent = "↪ " + tr("forward_from_label", "Forwarded from") + " " + (fwd.area || "") + (fwd.author ? " · " + fwd.author : "");
    card.appendChild(hdr);

    if (fwd.subject) {
      const subj = document.createElement("div");
      subj.className = "msg-quote-author";
      subj.textContent = fwd.subject;
      card.appendChild(subj);
    }

    if (fwd.excerpt) {
      const ex = document.createElement("div");
      ex.className = "msg-forward-excerpt";
      ex.textContent = fwd.excerpt;
      card.appendChild(ex);
    }

    card.addEventListener("click", (e) => {
      e.stopPropagation();
      jumpToForwardedEcho(fwd.area, fwd.event_id);
    });
    return card;
  }

  function attachCopyImageButtons(rowEl) {
    if (!rowEl) return;
    const imgs = rowEl.querySelectorAll("img");
    imgs.forEach((img) => {
      const src = img.getAttribute("src") || "";
      const localPath = (img.closest("[data-local-path]") && img.closest("[data-local-path]").dataset.localPath) || "";
      const source = localPath || src;
      if (!source || isBurnMedia(source) || img.dataset.burnMedia === "1" || img.classList.contains("burn-media-thumb-bg") || img.closest(".burn-media-card")) return;
      if (img.parentNode && img.parentNode.querySelector(".btn-copy-img")) return;

      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn btn-xs btn-secondary btn-copy-img";
      btn.title = tr("copy_image_btn", "Copy image");
      btn.textContent = "📋 " + tr("copy_image_btn", "Copy image");
      btn.addEventListener("click", async (e) => {
        e.stopPropagation();
        const res = await invokeGo("goClipboardSetImage", source, false);
        if (res && res.ok) {
          toast(tr("copy_image_ok", "Image copied to clipboard"));
        } else {
          toast(tr("copy_image_err", "Failed to copy image"));
        }
      });
      if (img.parentNode) img.parentNode.appendChild(btn);
    });
  }

  function decorateDMMessage(rowEl, msg) {
    if (!rowEl || !msg) return;
    rowEl.dataset.msgId = msg.id || "";
    rowEl.dataset.senderNick = msg.from || "";
    const bubble = rowEl.querySelector(".chat-bubble");
    if (!bubble) return;

    if (msg.forward_meta) {
      const fwdCard = buildForwardCard(msg.forward_meta);
      bubble.insertBefore(fwdCard, bubble.firstChild);
      // Replace fallback body with clean user commentary on updated clients
      const textEl = bubble.querySelector(".chat-msg-text");
      if (textEl) {
        textEl.textContent = msg.forward_meta.commentary || "";
        if (!msg.forward_meta.commentary) textEl.style.display = "none";
      }
    } else if (msg.reply_to) {
      const qCard = buildQuoteCard(msg.reply_to, () => {
        jumpToMessageInContainer(
          "chat-messages-container",
          "chat-jump-bottom-btn",
          msg.reply_to.mid,
          msg.reply_to.partial && !msg.reply_to.mismatch ? msg.reply_to.snippet : ""
        );
      });
      bubble.insertBefore(qCard, bubble.firstChild);
    }

    // Visible Reply button in message meta
    const metaEl = rowEl.querySelector(".chat-msg-meta");
    if (metaEl && !metaEl.querySelector(".btn-msg-reply")) {
      const replyBtn = document.createElement("button");
      replyBtn.type = "button";
      replyBtn.className = "btn-msg-reply";
      replyBtn.title = tr("reply_quote_action", "Reply");
      replyBtn.textContent = "↩";
      replyBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        setDMReply(msg.id, msg.from || "", msg.body || msg.attachment_name || "", false);
      });
      metaEl.appendChild(replyBtn);
    }

    // Double-click bubble outside text triggers full-message reply
    bubble.addEventListener("dblclick", (e) => {
      if (e.target && e.target.closest(".chat-msg-text")) return;
      setDMReply(msg.id, msg.from || "", msg.body || msg.attachment_name || "", false);
    });

    if (msg.burn_media) {
      const textEl = bubble.querySelector(".chat-msg-text");
      if (textEl) textEl.style.display = "none";
      const cs = getChatState();
      const targetID = (cs && cs.target) ? cs.target : "";
      const burnNode = buildBurnMediaNode("dm", targetID, msg.id || "", msg.burn_media);
      bubble.appendChild(burnNode);
    }

    attachCopyImageButtons(rowEl);
  }

  function decorateSGMessage(rowEl, msg) {
    if (!rowEl || !msg) return;
    rowEl.dataset.msgId = msg.id || "";
    rowEl.dataset.senderNick = msg.sender_nick || "";
    const bubble = rowEl.querySelector(".chat-msg-bubble");
    if (!bubble) return;

    const header = bubble.querySelector(".chat-msg-header");
    if (header && !header.querySelector(".btn-msg-reply")) {
      const replyBtn = document.createElement("button");
      replyBtn.type = "button";
      replyBtn.className = "btn-msg-reply";
      replyBtn.title = tr("reply_quote_action", "Reply");
      replyBtn.textContent = "↩";
      replyBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        setSGReply(msg.id, msg.sender_nick || "", msg.text || (msg.attachment && msg.attachment.file_name) || "", false);
      });
      header.appendChild(replyBtn);
    }

    if (msg.reply_to) {
      const qCard = buildQuoteCard(msg.reply_to, () => {
        jumpToMessageInContainer(
          "sg-chat-messages-container",
          "sg-jump-bottom-btn",
          msg.reply_to.mid,
          msg.reply_to.partial && !msg.reply_to.mismatch ? msg.reply_to.snippet : ""
        );
      });
      if (header && header.nextSibling) {
        bubble.insertBefore(qCard, header.nextSibling);
      } else {
        bubble.appendChild(qCard);
      }
    }

    if (msg.burn_media) {
      const textEl = bubble.querySelector(".chat-msg-text");
      if (textEl) textEl.style.display = "none";
      const sgs = getSGState();
      const groupID = (sgs && sgs.activeGroupId) ? sgs.activeGroupId : (msg.group_id || "");
      const burnNode = buildBurnMediaNode("sg", groupID, msg.id || "", msg.burn_media);
      bubble.appendChild(burnNode);
    }

    bubble.addEventListener("dblclick", (e) => {
      if (e.target && e.target.closest(".chat-msg-text")) return;
      setSGReply(msg.id, msg.sender_nick || "", msg.text || (msg.attachment && msg.attachment.file_name) || "", false);
    });

    attachCopyImageButtons(rowEl);
  }

  // =========================================================================
  // 5. Text Selection Floating Quote Popover
  // =========================================================================
  function hideSelectionPopover() {
    const pop = document.getElementById("quote-selection-popover");
    if (pop) pop.classList.add("hidden");
    enhState.pendingSelection = null;
  }

  function handleSelectionChange() {
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed) {
      hideSelectionPopover();
      return;
    }
    const selectedText = sanitizeSnippet(sel.toString());
    if (!selectedText || selectedText.length < 2) {
      hideSelectionPopover();
      return;
    }
    const anchorNode = sel.anchorNode && (sel.anchorNode.nodeType === 3 ? sel.anchorNode.parentElement : sel.anchorNode);
    if (!anchorNode) {
      hideSelectionPopover();
      return;
    }
    const textBox = anchorNode.closest(".chat-msg-text");
    if (!textBox) {
      hideSelectionPopover();
      return;
    }
    const dmContainer = textBox.closest("#chat-messages-container");
    const sgContainer = textBox.closest("#sg-chat-messages-container");
    if (!dmContainer && !sgContainer) {
      hideSelectionPopover();
      return;
    }
    const row = textBox.closest("[data-msg-id]");
    if (!row || !row.dataset.msgId) {
      hideSelectionPopover();
      return;
    }

    const range = sel.getRangeAt(0);
    const rect = range.getBoundingClientRect();
    const pop = document.getElementById("quote-selection-popover");
    if (!pop) return;

    enhState.pendingSelection = {
      scope: sgContainer ? "sg" : "dm",
      mid: row.dataset.msgId,
      nick: row.dataset.senderNick || "",
      snippet: selectedText,
    };
    pop.style.left = Math.max(12, Math.min(window.innerWidth - 130, rect.left + rect.width / 2 - 48)) + "px";
    pop.style.top = Math.max(12, rect.top - 36) + "px";
    pop.classList.remove("hidden");
  }

  // =========================================================================
  // 6. Image Clipboard Paste & Drag-and-Drop Staging
  // =========================================================================
  function applyStagedImageToScope(scope, res) {
    if (!res || !res.ok) {
      toast((res && res.error) || tr("unsupported_image_format", "Unsupported image format"));
      return;
    }
    if (scope === "sg") {
      const sgs = getSGState();
      if (sgs) sgs.pendingAttachPath = res.path;
      const badge = document.getElementById("sg-chat-attach-badge");
      const thumb = document.getElementById("sg-chat-attach-thumb");
      const nameEl = document.getElementById("sg-chat-attach-name");
      const iconEl = document.getElementById("sg-chat-attach-icon");
      if (nameEl) nameEl.textContent = res.name || "image";
      if (thumb && res.preview_url) {
        thumb.src = res.preview_url;
        thumb.classList.remove("hidden");
      }
      if (iconEl) iconEl.classList.add("hidden");
      if (badge) badge.classList.remove("hidden");
    } else if (scope === "compose") {
      const pathInput = document.getElementById("compose-attach-path");
      if (pathInput) pathInput.value = res.path;
      const badge = document.getElementById("compose-attach-badge");
      const nameEl = document.getElementById("compose-attach-name");
      if (nameEl) nameEl.textContent = res.name || "image";
      if (badge) badge.classList.remove("hidden");
    } else {
      const cs = getChatState();
      if (cs) cs.attachPath = res.path;
      const badge = document.getElementById("chat-attach-badge");
      const thumb = document.getElementById("chat-attach-thumb");
      const nameEl = document.getElementById("chat-attach-name");
      const iconEl = document.getElementById("chat-attach-icon");
      if (nameEl) nameEl.textContent = res.name || "image";
      if (thumb && res.preview_url) {
        thumb.src = res.preview_url;
        thumb.classList.remove("hidden");
      }
      if (iconEl) iconEl.classList.add("hidden");
      if (badge) badge.classList.remove("hidden");
    }

    toast(res.compressed ? tr("paste_image_compressed", "Image compressed for sending") : tr("paste_image_staged", "Image pasted from clipboard"));
  }

  function stageFileObject(file, scope) {
    if (!file) return;
    const allowed = ["image/png", "image/jpeg", "image/gif", "image/webp"];
    if (file.type && !allowed.includes(file.type.toLowerCase())) {
      toast(tr("unsupported_image_format", "Unsupported image format (PNG, JPEG, GIF, WebP only)"));
      return;
    }
    const reader = new FileReader();
    reader.onload = async () => {
      const res = await invokeGo("goStageImageDataURL", String(reader.result || ""), file.name || "image.png");
      applyStagedImageToScope(scope, res);
    };
    reader.readAsDataURL(file);
  }

  async function tryPasteImageForScope(scope) {
    if (!scope) return false;
    const res = await invokeGo("goClipboardGetImage");
    if (res && res.ok) {
      applyStagedImageToScope(scope, res);
      return true;
    }
    return false;
  }

  async function tryPasteImageForActiveScope() {
    const scope = activeDropScope();
    if (!scope) return false;
    return tryPasteImageForScope(scope);
  }

  function bindPasteOnComposer(inputId, scope) {
    const el = document.getElementById(inputId);
    if (!el) return;
    el.addEventListener("paste", async (e) => {
      const items = (e.clipboardData && e.clipboardData.items) || [];
      const directAllowed = ["image/png", "image/jpeg", "image/gif", "image/webp"];
      let sawImageItem = false;
      for (const item of items) {
        if (item.kind === "file" && item.type && item.type.startsWith("image/")) {
          sawImageItem = true;
          const file = item.getAsFile();
          if (file && directAllowed.includes(item.type.toLowerCase())) {
            e.preventDefault();
            e.stopPropagation();
            stageFileObject(file, scope);
            return;
          }
        }
      }
      // If clipboard has no text OR had a non-standard image (e.g. image/tiff from macOS Telegram/Preview),
      // try native Go OS clipboard image fallback.
      const plainText = e.clipboardData ? e.clipboardData.getData("text/plain") : "";
      if (!plainText || sawImageItem) {
        e.preventDefault();
        e.stopPropagation();
        const pastedImg = await tryPasteImageForScope(scope);
        if (!pastedImg && plainText && typeof insertPastedText === "function") {
          insertPastedText(el, plainText);
        } else if (!pastedImg) {
          const txtRes = await invokeGo("goClipboardGet");
          if (txtRes && txtRes.text && typeof insertPastedText === "function") {
            insertPastedText(el, txtRes.text);
          }
        }
      }
    });
  }

  function activeDropScope() {
    const composeModal = document.getElementById("modal-compose");
    if (composeModal && !composeModal.classList.contains("hidden")) return "compose";
    const sgStage = document.getElementById("stage-sg-view");
    if (sgStage && !sgStage.classList.contains("hidden")) return "sg";
    const dmStage = document.getElementById("stage-dm-view");
    if (dmStage && !dmStage.classList.contains("hidden")) return "dm";
    return null;
  }

  function initDragAndDrop() {
    const overlay = document.getElementById("dnd-image-overlay");
    let dragDepth = 0;

    document.addEventListener("dragenter", (e) => {
      if (!activeDropScope()) return;
      if (e.dataTransfer && Array.from(e.dataTransfer.types || []).includes("Files")) {
        dragDepth++;
        if (overlay) overlay.classList.remove("hidden");
      }
    });
    document.addEventListener("dragover", (e) => {
      if (!activeDropScope()) return;
      if (e.dataTransfer && Array.from(e.dataTransfer.types || []).includes("Files")) {
        e.preventDefault();
      }
    });
    document.addEventListener("dragleave", () => {
      dragDepth = Math.max(0, dragDepth - 1);
      if (dragDepth === 0 && overlay) overlay.classList.add("hidden");
    });
    document.addEventListener("drop", (e) => {
      dragDepth = 0;
      if (overlay) overlay.classList.add("hidden");
      const scope = activeDropScope();
      if (!scope || !e.dataTransfer || !e.dataTransfer.files || e.dataTransfer.files.length === 0) return;
      const file = e.dataTransfer.files[0];
      if (file && file.type && file.type.startsWith("image/")) {
        e.preventDefault();
        stageFileObject(file, scope);
      }
    });
  }

  // =========================================================================
  // 7. Burn-After-Unblur Ephemeral Images (DM & Secret Groups Only)
  // =========================================================================
  const RASTER_IMAGE_EXTS = /\.(jpe?g|png|webp|gif|bmp)$/i;
  const burnComposerState = {
    dm: { enabled: false, ttl: 10 },
    sg: { enabled: false, ttl: 10 },
  };
  let activeBurnSession = null; // { scope, targetOrGroupID, msgID, burnID, timerId, remaining, cardEl }

  function isRasterImageFilename(name) {
    return RASTER_IMAGE_EXTS.test(String(name || "").trim());
  }

  function clampBurnTTL(val) {
    const n = parseInt(val, 10);
    if (!Number.isFinite(n) || n < 1) return 10;
    return Math.min(300, Math.max(1, n));
  }

  function updateBurnComposerUI(scope) {
    const prefix = scope === "sg" ? "sg-chat-burn" : "chat-burn";
    const toggleBtn = document.getElementById(prefix + "-toggle");
    const ttlSelect = document.getElementById(prefix + "-ttl-select");
    const ttlCustom = document.getElementById(prefix + "-ttl-custom");
    const st = burnComposerState[scope];
    if (!toggleBtn || !ttlSelect || !ttlCustom || !st) return;

    if (st.enabled) {
      toggleBtn.classList.add("active");
      ttlSelect.classList.remove("hidden");
      if (ttlSelect.value === "custom") {
        ttlCustom.classList.remove("hidden");
        st.ttl = clampBurnTTL(ttlCustom.value);
      } else {
        ttlCustom.classList.add("hidden");
        st.ttl = clampBurnTTL(ttlSelect.value);
      }
    } else {
      toggleBtn.classList.remove("active");
      ttlSelect.classList.add("hidden");
      ttlCustom.classList.add("hidden");
    }
  }

  function resetBurnComposer(scope) {
    if (!burnComposerState[scope]) return;
    burnComposerState[scope].enabled = false;
    updateBurnComposerUI(scope);
  }

  function syncBurnControlsVisibility(scope) {
    const badgeId = scope === "sg" ? "sg-chat-attach-badge" : "chat-attach-badge";
    const nameId = scope === "sg" ? "sg-chat-attach-name" : "chat-attach-name";
    const ctrlId = scope === "sg" ? "sg-chat-burn-controls" : "chat-burn-controls";
    const badge = document.getElementById(badgeId);
    const nameEl = document.getElementById(nameId);
    const ctrlEl = document.getElementById(ctrlId);
    if (!badge || !ctrlEl) return;

    const visible = !badge.classList.contains("hidden");
    const fname = nameEl ? nameEl.textContent : "";
    let isImg = isRasterImageFilename(fname);
    if (!isImg) {
      const thumbEl = document.getElementById(scope === "sg" ? "sg-chat-attach-thumb" : "chat-attach-thumb");
      if (thumbEl && !thumbEl.classList.contains("hidden") && thumbEl.getAttribute("src")) {
        isImg = true;
      }
    }
    if (visible && isImg) {
      ctrlEl.classList.remove("hidden");
      updateBurnComposerUI(scope);
    } else {
      ctrlEl.classList.add("hidden");
      resetBurnComposer(scope);
    }
  }

  function initBurnComposerControls(scope) {
    const prefix = scope === "sg" ? "sg-chat-burn" : "chat-burn";
    const toggleBtn = document.getElementById(prefix + "-toggle");
    const ttlSelect = document.getElementById(prefix + "-ttl-select");
    const ttlCustom = document.getElementById(prefix + "-ttl-custom");
    const badge = document.getElementById(scope === "sg" ? "sg-chat-attach-badge" : "chat-attach-badge");
    const nameEl = document.getElementById(scope === "sg" ? "sg-chat-attach-name" : "chat-attach-name");

    if (toggleBtn) {
      toggleBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        burnComposerState[scope].enabled = !burnComposerState[scope].enabled;
        updateBurnComposerUI(scope);
      });
    }
    if (ttlSelect) {
      ttlSelect.addEventListener("change", () => updateBurnComposerUI(scope));
    }
    if (ttlCustom) {
      ttlCustom.addEventListener("input", () => {
        burnComposerState[scope].ttl = clampBurnTTL(ttlCustom.value);
      });
    }
    if (badge && typeof MutationObserver !== "undefined") {
      const obs = new MutationObserver(() => syncBurnControlsVisibility(scope));
      obs.observe(badge, { attributes: true, attributeFilter: ["class"] });
      if (nameEl) {
        obs.observe(nameEl, { childList: true, characterData: true, subtree: true });
      }
    }
  }

  function buildBurnTombstoneNode() {
    const el = document.createElement("div");
    el.className = "burn-media-tombstone";
    el.textContent = "🔥 " + tr("burn_photo_burned", "Photo burned");
    return el;
  }

  function buildBurnMediaNode(scope, targetOrGroupID, msgID, bm) {
    if (!bm || bm.burned) {
      return buildBurnTombstoneNode();
    }
    const card = document.createElement("div");
    card.className = "burn-media-card";
    card.setAttribute("role", "button");
    card.setAttribute("tabindex", "0");
    card.dataset.burnId = bm.burn_id || "";

    if (bm.thumb_blur_b64) {
      const img = document.createElement("img");
      img.className = "burn-media-thumb-bg";
      img.alt = "";
      img.draggable = false;
      img.dataset.burnMedia = "1";
      const rawThumb = String(bm.thumb_blur_b64).trim();
      img.src = rawThumb.startsWith("data:") ? rawThumb : ("data:image/jpeg;base64," + rawThumb);
      card.appendChild(img);
    }

    const overlay = document.createElement("div");
    overlay.className = "burn-media-overlay";
    const ttl = clampBurnTTL(bm.ttl_seconds || 10);
    overlay.textContent = "🔥 " + tr("burn_tap_to_view", "View") + " (" + ttl + "s)";
    card.appendChild(overlay);

    const triggerOpen = (e) => {
      e.preventDefault();
      e.stopPropagation();
      openBurnViewer(scope, targetOrGroupID, msgID, bm, card);
    };
    card.addEventListener("click", triggerOpen);
    card.addEventListener("contextmenu", (e) => e.preventDefault());
    card.addEventListener("dragstart", (e) => e.preventDefault());
    return card;
  }

  function clearBurnCanvasPixels() {
    const canvas = document.getElementById("burn-viewer-canvas");
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (ctx) {
      ctx.clearRect(0, 0, canvas.width, canvas.height);
    }
    canvas.width = 1;
    canvas.height = 1;
  }

  function closeAndBurnViewer() {
    const session = activeBurnSession;
    activeBurnSession = null;

    if (session && session.timerId) {
      clearInterval(session.timerId);
    }
    clearBurnCanvasPixels();

    const modal = document.getElementById("modal-burn-viewer");
    if (modal) modal.classList.add("hidden");

    // ALWAYS restore OS screenshot/capture permission as soon as viewer closes!
    invokeGo("goSetBurnCaptureProtection", false);

    if (session) {
      invokeGo("goBurnImageNow", session.scope, session.targetOrGroupID || "", session.msgID || "", session.burnID || "");
      if (session.cardEl) {
        const rowEl = session.cardEl.closest("[data-msg-id]") || session.cardEl.closest(".chat-msg-row");
        if (rowEl && rowEl.parentNode) {
          rowEl.parentNode.removeChild(rowEl);
        } else if (session.cardEl.parentNode) {
          session.cardEl.parentNode.removeChild(session.cardEl);
        }
      }
      if (session.scope === "sg" && typeof loadSecretGroupMessages === "function" && session.targetOrGroupID) {
        loadSecretGroupMessages(session.targetOrGroupID);
      } else if (session.scope === "dm" && typeof loadChatHistory === "function") {
        loadChatHistory(true);
      }
    }
  }

  function removeBurnCardRow(cardEl) {
    if (!cardEl) return;
    const rowEl = cardEl.closest("[data-msg-id]") || cardEl.closest(".chat-msg-row");
    if (rowEl && rowEl.parentNode) {
      rowEl.parentNode.removeChild(rowEl);
    } else if (cardEl.parentNode) {
      cardEl.parentNode.removeChild(cardEl);
    }
  }

  async function openBurnViewer(scope, targetOrGroupID, msgID, bm, cardEl) {
    if (activeBurnSession) {
      closeAndBurnViewer();
    }
    const modal = document.getElementById("modal-burn-viewer");
    const canvas = document.getElementById("burn-viewer-canvas");
    const countdownEl = document.getElementById("burn-viewer-countdown");
    if (!modal || !canvas || !countdownEl) return;

    // Enable scoped OS capture exclusion BEFORE decrypting/fetching plaintext
    await invokeGo("goSetBurnCaptureProtection", true);

    try {
      const res = await invokeGo("goUnblurBurnImage", scope, targetOrGroupID || "", msgID || "");
      if (!res || !res.ok || (!res.image_b64 && !res.url)) {
        await invokeGo("goSetBurnCaptureProtection", false);
        toast((res && res.error) ? res.error : tr("burn_already_burned", "Photo already burned"));
        removeBurnCardRow(cardEl);
        return;
      }

      let blob = null;
      if (res.image_b64) {
        const binStr = atob(res.image_b64);
        const bytes = new Uint8Array(binStr.length);
        for (let i = 0; i < binStr.length; i++) {
          bytes[i] = binStr.charCodeAt(i);
        }
        blob = new Blob([bytes], { type: res.mime_type || "image/jpeg" });
        bytes.fill(0);
      } else {
        const resp = await fetch(res.url, { cache: "no-store" });
        if (!resp.ok) {
          await invokeGo("goSetBurnCaptureProtection", false);
          toast(tr("burn_already_burned", "Photo already burned"));
          removeBurnCardRow(cardEl);
          return;
        }
        blob = await resp.blob();
      }

      const bitmap = await createImageBitmap(blob);
      try {
        const maxW = Math.max(320, Math.floor(window.innerWidth * 0.88));
        const maxH = Math.max(240, Math.floor(window.innerHeight * 0.78));
        const scale = Math.min(1, maxW / bitmap.width, maxH / bitmap.height);
        canvas.width = Math.max(1, Math.floor(bitmap.width * scale));
        canvas.height = Math.max(1, Math.floor(bitmap.height * scale));
        const ctx = canvas.getContext("2d");
        if (ctx) {
          ctx.clearRect(0, 0, canvas.width, canvas.height);
          ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
        }
      } finally {
        bitmap.close();
      }

      const ttl = clampBurnTTL(res.ttl_seconds || (bm && bm.ttl_seconds) || 10);
      let remaining = ttl;
      countdownEl.textContent = remaining + "s";
      modal.classList.remove("hidden");

      const session = {
        scope,
        targetOrGroupID: targetOrGroupID || "",
        msgID: msgID || "",
        burnID: res.burn_id || (bm && bm.burn_id) || "",
        remaining,
        cardEl,
        timerId: null,
      };
      activeBurnSession = session;

      session.timerId = setInterval(() => {
        if (activeBurnSession !== session) return;
        session.remaining -= 1;
        if (session.remaining <= 0) {
          closeAndBurnViewer();
          return;
        }
        countdownEl.textContent = session.remaining + "s";
      }, 1000);
    } catch (err) {
      console.error("Burn viewer error:", err);
      closeAndBurnViewer();
      toast(tr("burn_already_burned", "Photo already burned"));
    }
  }

  function initBurnViewerEvents() {
    const modal = document.getElementById("modal-burn-viewer");
    const closeBtn = document.getElementById("btn-close-burn-viewer");
    if (closeBtn) {
      closeBtn.addEventListener("click", (e) => {
        e.preventDefault();
        closeAndBurnViewer();
      });
    }
    if (modal) {
      modal.addEventListener("contextmenu", (e) => e.preventDefault());
      modal.addEventListener("dragstart", (e) => e.preventDefault());
      modal.addEventListener("copy", (e) => e.preventDefault());
      modal.addEventListener("selectstart", (e) => e.preventDefault());
      modal.addEventListener("click", (e) => {
        if (e.target === modal) closeAndBurnViewer();
      });
    }
    window.addEventListener("blur", () => {
      if (activeBurnSession) closeAndBurnViewer();
    });
    document.addEventListener("visibilitychange", () => {
      if (document.hidden && activeBurnSession) closeAndBurnViewer();
    });
    document.addEventListener("keydown", (e) => {
      if (!activeBurnSession) return;
      if (e.key === "Escape") {
        e.preventDefault();
        closeAndBurnViewer();
        return;
      }
      if ((e.metaKey || e.ctrlKey) && (e.key.toLowerCase() === "s" || e.key.toLowerCase() === "c" || e.key.toLowerCase() === "p")) {
        e.preventDefault();
        e.stopPropagation();
      }
    });
  }

  // =========================================================================
  // 8. Wire DOM Events & Export Public Hooks for app.js
  // =========================================================================
  function init() {
    const btnFwd = document.getElementById("btn-forward-dm");
    if (btnFwd) btnFwd.addEventListener("click", openForwardRecipientModal);

    const btnCloseFwd = document.getElementById("btn-close-forward-modal");
    if (btnCloseFwd) {
      btnCloseFwd.addEventListener("click", () => {
        const m = document.getElementById("modal-forward-recipient");
        if (m) m.classList.add("hidden");
      });
    }
    const fwdSearch = document.getElementById("forward-recipient-search");
    if (fwdSearch) {
      fwdSearch.addEventListener("input", (e) => renderForwardRecipientList(e.target.value));
    }

    const dmClear = document.getElementById("chat-composer-banner-clear");
    if (dmClear) dmClear.addEventListener("click", clearDMContext);
    const sgClear = document.getElementById("sg-composer-banner-clear");
    if (sgClear) sgClear.addEventListener("click", clearSGContext);

    const btnQuoteSel = document.getElementById("btn-quote-selection");
    if (btnQuoteSel) {
      btnQuoteSel.addEventListener("mousedown", (e) => e.preventDefault());
      btnQuoteSel.addEventListener("click", () => {
        if (!enhState.pendingSelection) return;
        const p = enhState.pendingSelection;
        hideSelectionPopover();
        if (window.getSelection) window.getSelection().removeAllRanges();
        if (p.scope === "sg") {
          setSGReply(p.mid, p.nick, p.snippet, true);
        } else {
          setDMReply(p.mid, p.nick, p.snippet, true);
        }
      });
    }

    document.addEventListener("mouseup", () => setTimeout(handleSelectionChange, 10));
    document.addEventListener("keyup", (e) => {
      if (e.key === "Escape") {
        hideSelectionPopover();
        const m = document.getElementById("modal-forward-recipient");
        if (m && !m.classList.contains("hidden")) m.classList.add("hidden");
      }
    });

    bindPasteOnComposer("chat-input-text", "dm");
    bindPasteOnComposer("sg-chat-input-text", "sg");
    bindPasteOnComposer("compose-body", "compose");
    initDragAndDrop();
    initBurnComposerControls("dm");
    initBurnComposerControls("sg");
    initBurnViewerEvents();
  }

  window.voqEnhancements = {
    decorateDMMessage,
    decorateSGMessage,
    setDMReply,
    setSGReply,
    clearDMContext,
    clearSGContext,
    stageFileObject,
    activeDropScope,
    tryPasteImageForScope,
    tryPasteImageForActiveScope,
    closeBurnViewerIfOpen: () => {
      if (activeBurnSession) closeAndBurnViewer();
    },
    consumeDMBurn: () => {
      const out = { enabled: Boolean(burnComposerState.dm.enabled), ttl: clampBurnTTL(burnComposerState.dm.ttl) };
      resetBurnComposer("dm");
      return out;
    },
    consumeSGBurn: () => {
      const out = { enabled: Boolean(burnComposerState.sg.enabled), ttl: clampBurnTTL(burnComposerState.sg.ttl) };
      resetBurnComposer("sg");
      return out;
    },
    getDMForward: () => enhState.dmForward,
    getDMReply: () => enhState.dmReply,
    getSGReply: () => enhState.sgReply,
    consumeDMContext: () => {
      const out = { forward: enhState.dmForward, reply: enhState.dmReply };
      clearDMContext();
      return out;
    },
    consumeSGReply: () => {
      const out = enhState.sgReply;
      clearSGContext();
      return out;
    },
  };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();

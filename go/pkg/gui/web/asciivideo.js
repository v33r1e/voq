// ASCII video channel for 1-on-1 E2E calls (desktop webview).
// Camera capture + 80x40 ASCII conversion (16-char ramp, Bayer 4x4,
// percentile normalization + gamma 1.5) + Matrix-green overlay renderer.
const ASCIIVideo = (() => {
  const RAMP = " .,:;=+*xraow%#@";
  const N = RAMP.length, W = 96, H = 48, SH = 96;
  const BAYER = [[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]
    .map(r => r.map(v => v / 16 - 0.5));

  let stream = null, videoEl = null, canvas = null, ctx = null;
  let sendTimer = null, recvTimer = null, rainTimer = null, prevLum = null;
  let sending = false, nativeCam = false;
  let lastRecvText = "";
  let lastSelfText = "";
  let lastMainText = "";
  let curLayer = null, nextLayer = null;
  let selfPre = null, titleEl = null;
  let rainDrops = null;

  function notify(msg, kind) {
    if (typeof showToast === "function") {
      showToast(msg, kind || "info");
    } else {
      console.warn("[ASCIIVideo]", msg);
    }
  }

  function els() {
    return {
      overlay: document.getElementById("ascii-video-overlay"),
      frameA: document.getElementById("ascii-frame-a"),
      frameB: document.getElementById("ascii-frame-b"),
      button: document.getElementById("btn-ascii-video"),
    };
  }

  function ensureLayers() {
    const e = els();
    if (!e.overlay || curLayer) return;
    curLayer = e.frameA;
    nextLayer = e.frameB;
    selfPre = document.getElementById("ascii-self");
    titleEl = document.getElementById("ascii-video-title");
  }

  let toggling = false;

  async function toggle() {
    if (toggling) return;
    toggling = true;
    try {
      let st;
      try { st = await callGo("goGetASCIIVideoState"); } catch (e) { return; }
      if (st && st.enabled) {
        await callGo("goToggleASCIIVideo", false);
        stopCapture();
        refreshButton();
        return;
      }
      if (st && !st.peer_supported) {
        notify("Peer does not support Matrix View", "warning");
        return;
      }

      const res = await callGo("goToggleASCIIVideo", true);
      if (!res || !res.ok) {
        stopCapture();
        notify((res && res.error) || "Matrix View unavailable", "warning");
        return;
      }

      let useWebCam = !!(navigator.mediaDevices && navigator.mediaDevices.getUserMedia);
      if (useWebCam) {
        try {
          stream = await navigator.mediaDevices.getUserMedia({
            video: { width: { ideal: 480 }, height: { ideal: 480 } }, audio: false,
          });
        } catch (err) {
          useWebCam = false;
        }
      }

      if (!useWebCam) {
        const nat = await callGo("goStartNativeCamera");
        if (!nat || !nat.ok) {
          await callGo("goToggleASCIIVideo", false);
          stopCapture();
          notify((nat && nat.error) || "Camera unavailable in this environment", "warning");
          refreshButton();
          return;
        }
        nativeCam = true;
      }

      if (useWebCam) {
        startCapture();
      } else {
        sending = true;
        showOverlay();
      }
      refreshButton();
    } finally {
      toggling = false;
    }
  }

  function startCapture() {
    videoEl = document.createElement("video");
    videoEl.muted = true;
    videoEl.playsInline = true;
    videoEl.srcObject = stream;
    videoEl.play();
    canvas = document.createElement("canvas");
    canvas.width = W; canvas.height = SH;
    ctx = canvas.getContext("2d", { willReadFrequently: true });
    sending = true;
    sendTimer = setInterval(captureAndPush, 120);
    showOverlay();
  }

  function stopCamera() {
    if (stream) { stream.getTracks().forEach(t => t.stop()); stream = null; }
    if (nativeCam) {
      nativeCam = false;
      callGo("goStopNativeCamera");
    }
  }

  function stopCapture() {
    sending = false;
    if (sendTimer) { clearInterval(sendTimer); sendTimer = null; }
    stopCamera();
    lastSelfText = "";
    renderLayout();
  }

  function stop() {
    stopCapture();
    if (recvTimer) { clearInterval(recvTimer); recvTimer = null; }
    lastRecvText = "";
    lastSelfText = "";
    lastMainText = "";
    hideOverlay();
    sending = false;
  }

  function captureAndPush() {
    if (!sending || !videoEl || !ctx || !videoEl.videoWidth) return;
    const vw = videoEl.videoWidth, vh = videoEl.videoHeight;
    const side = Math.min(vw, vh);
    const sx = (vw - side) / 2, sy = (vh - side) / 2;
    // Selfie mirror
    ctx.save(); ctx.translate(W, 0); ctx.scale(-1, 1);
    ctx.drawImage(videoEl, sx, sy, side, side, 0, 0, W, SH);
    ctx.restore();
    const d = ctx.getImageData(0, 0, W, SH).data;
    const lum = new Float64Array(W * SH);
    for (let i = 0; i < W * SH; i++) {
      lum[i] = (0.2126 * d[i * 4] + 0.7152 * d[i * 4 + 1] + 0.0722 * d[i * 4 + 2]) / 255;
    }
    if (prevLum) for (let i = 0; i < lum.length; i++) lum[i] = 0.65 * lum[i] + 0.35 * prevLum[i];
    prevLum = lum.slice();
    const sorted = Float64Array.from(lum).sort();
    let lo = sorted[Math.floor(sorted.length * 0.02)];
    let hi = sorted[Math.floor(sorted.length * 0.98)];
    if (hi - lo < 0.02) hi = lo + 0.02;
    const lines = [];
    for (let y = 0; y < H; y++) {
      let line = "";
      for (let x = 0; x < W; x++) {
        let acc = 0;
        for (let k = 0; k < 2; k++) {
          const yy = y * 2 + k;
          let v = (lum[yy * W + x] - lo) / (hi - lo);
          v = v < 0 ? 0 : v > 1 ? 1 : v;
          v = Math.pow(v, 1.5);
          let t = v * (N - 1) + BAYER[yy % 4][x % 4];
          acc += Math.min(N - 1, Math.max(0, Math.floor(t + 0.5)));
        }
        line += RAMP[Math.round(acc / 2)];
      }
      lines.push(line);
    }
    lastSelfText = lines.join("\n");
    renderLayout();
    callGo("goPushASCIIFrame", lastSelfText);
  }

  function startRain() {
    if (rainTimer) return;
    const rc = document.getElementById("ascii-matrix-rain");
    if (!rc) return;
    const rctx = rc.getContext("2d");
    const cols = Math.floor(rc.width / 12);
    if (!rainDrops || rainDrops.length !== cols) {
      rainDrops = Array.from({ length: cols }, () => Math.floor(Math.random() * 28));
    }
    const chars = "01アイウエオカキクケコサシスセソ";
    rainTimer = setInterval(() => {
      rctx.fillStyle = "rgba(2, 6, 3, 0.18)";
      rctx.fillRect(0, 0, rc.width, rc.height);
      rctx.fillStyle = "#33ff66";
      rctx.font = "10px Menlo, monospace";
      for (let i = 0; i < rainDrops.length; i++) {
        const ch = chars[Math.floor(Math.random() * chars.length)];
        rctx.fillText(ch, i * 12, rainDrops[i] * 12);
        if (rainDrops[i] * 12 > rc.height && Math.random() > 0.94) {
          rainDrops[i] = 0;
        }
        rainDrops[i]++;
      }
    }, 75);
  }

  function stopRain() {
    if (rainTimer) { clearInterval(rainTimer); rainTimer = null; }
  }

  function showOverlay() {
    ensureLayers();
    const e = els();
    if (e.overlay) e.overlay.classList.remove("hidden");
    startRain();
    if (!recvTimer) recvTimer = setInterval(pollFrame, 120);
  }

  function hideOverlay() {
    stopRain();
    const e = els();
    if (e.overlay) e.overlay.classList.add("hidden");
    lastMainText = "";
  }

  function renderLayout() {
    ensureLayers();
    const hasRemote = lastRecvText.length > 0;
    const hasSelf = lastSelfText.length > 0;
    if (!hasRemote && !hasSelf) {
      if (selfPre) { selfPre.textContent = ""; selfPre.classList.add("hidden"); }
      hideOverlay();
      return;
    }
    const e = els();
    if (e.overlay && e.overlay.classList.contains("hidden")) showOverlay();
    const mainText = hasRemote ? lastRecvText : lastSelfText;
    if (mainText !== lastMainText) {
      lastMainText = mainText;
      renderMain(mainText);
    }
    if (titleEl) {
      titleEl.textContent = hasRemote ? "MATRIX VIEW · E2E" : "MATRIX VIEW · YOU";
    }
    if (selfPre) {
      if (hasRemote && hasSelf) {
        selfPre.textContent = lastSelfText;
        selfPre.classList.remove("hidden");
      } else {
        selfPre.textContent = "";
        selfPre.classList.add("hidden");
      }
    }
  }

  async function pollFrame() {
    // Also auto-show overlay when the peer starts streaming or native camera produces self_lines.
    try {
      const res = await callGo("goGetASCIIFrame");
      const nextRecv = (res && res.lines && res.lines.length) ? res.lines.join("\n") : "";
      const nextSelf = (nativeCam && res && res.self_lines && res.self_lines.length)
        ? res.self_lines.join("\n")
        : lastSelfText;
      if (nextRecv !== lastRecvText || nextSelf !== lastSelfText) {
        lastRecvText = nextRecv;
        if (nativeCam) lastSelfText = nextSelf;
        renderLayout();
      }
    } catch (e) { /* keep polling */ }
  }

  function renderMain(text) {
    ensureLayers();
    if (!curLayer) return;
    nextLayer.textContent = text;
    nextLayer.className = "ascii-frame layer front";
    curLayer.className = "ascii-frame layer back";
    const t = curLayer; curLayer = nextLayer; nextLayer = t;
  }

  async function refreshButton() {
    const e = els();
    if (!e.button) return;
    let st = {};
    try { st = await callGo("goGetASCIIVideoState"); } catch (err) { }
    if (st.enabled) {
      e.button.classList.add("ascii-active");
      e.button.setAttribute("aria-pressed", "true");
    } else {
      e.button.classList.remove("ascii-active");
      e.button.setAttribute("aria-pressed", "false");
    }
    e.button.title = st.peer_supported
      ? (st.enabled ? "Matrix View: ON (click to stop)" : "Matrix View (Camera)")
      : "Matrix View — not supported by peer";
  }

  function onCallBarShown() {
    refreshButton();
    if (!recvTimer) recvTimer = setInterval(pollFrame, 120);
  }

  return { toggle, stop, onCallBarShown, refreshButton };
})();

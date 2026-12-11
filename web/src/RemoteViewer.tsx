import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { createSecureViewer } from "./MediaCrypto";
const TOKEN = /^[A-Za-z0-9_-]{43}$/;

// Only the baseline, 8-bit JPEG emitted by the current native encoder is
// supported. Inspect the bounded segment headers before any browser decode.
export function jpegGeometry(bytes: Uint8Array): [number, number] | null {
  if (bytes.length < 4 || bytes[0] !== 0xff || bytes[1] !== 0xd8 ||
      bytes[bytes.length - 2] !== 0xff || bytes[bytes.length - 1] !== 0xd9) return null;
  let i = 2;
  let geometry: [number, number] | null = null, components = 0;
  while (i + 3 < bytes.length) {
    if (bytes[i++] !== 0xff) return null;
    while (i < bytes.length && bytes[i] === 0xff) i++;
    const marker = bytes[i++];
    if (i + 2 > bytes.length) return null;
    const length = (bytes[i] << 8) | bytes[i + 1];
    if (length < 2 || i + length > bytes.length) return null;
    if (marker === 0xc0) {
      if (geometry || length < 8 || bytes[i + 2] !== 8) return null;
      const h = (bytes[i + 3] << 8) | bytes[i + 4];
      const w = (bytes[i + 5] << 8) | bytes[i + 6];
      components = bytes[i + 7];
      if (w < 1 || w > 1280 || h < 1 || h > 720 ||
          (components !== 1 && components !== 3) || length !== 8 + 3 * components) return null;
      geometry = [w, h];
    } else if (marker === 0xda) {
      // The native encoder emits a single baseline interleaved scan.
      // Reject later frame/scan headers, DNL and trailing concatenated images.
      if (!geometry || length !== 6 + 2 * components || bytes[i + 2] !== components) return null;
      for (let j = i + length; j < bytes.length - 1; j++) {
        if (bytes[j] !== 0xff) continue;
        while (j + 1 < bytes.length && bytes[j + 1] === 0xff) j++;
        const next = bytes[++j];
        if (next === 0xd9) return j === bytes.length - 1 ? geometry : null;
        if (next !== 0 && !(next >= 0xd0 && next <= 0xd7)) return null;
      }
      return null;
    } else if (!(marker === 0xc4 || marker === 0xdb || marker === 0xdd ||
                 marker === 0xfe || (marker >= 0xe0 && marker <= 0xef))) return null;
    i += length;
  }
  return null;
}

function acknowledge(ws: WebSocket, sequence: bigint) {
  const ack = new DataView(new ArrayBuffer(12));
  ack.setUint8(0, 65); ack.setUint8(1, 77); ack.setUint8(2, 1); ack.setUint8(3, 1);
  ack.setBigUint64(4, sequence);
  ws.send(ack.buffer);
}

// Exactly one requested view per dashboard. Canvas is the active thumbnail
// and expanded view: no second stream, background snapshot, history or storage.
export function RemoteViewer({device, onEnd, onThumbnail}: {device: string; onEnd: () => void; onThumbnail: (at: number) => void}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const stopRef = useRef<() => void>(() => {});
  const [status, setStatus] = useState("Connecting to device…");
  const [expanded, setExpanded] = useState(false);
  useEffect(() => {
    const ctrl = new AbortController();
    let session = "", ws: WebSocket | undefined, timer: number | undefined;
    let diagnosticRef: Promise<string> = Promise.resolve("unassigned");
    let url = "", image: HTMLImageElement | undefined;
    let decoding = false, stopped = false;
    let secure: Awaited<ReturnType<typeof createSecureViewer>> | undefined;
    let frameCount = 0, savedCount = 0, lastSaved = 0;
    let saving: Promise<void> = Promise.resolve();
    function saveThumbnail(force = false) {
      const source = canvas.current;
      if (!source || frameCount === 0 || savedCount === frameCount ||
          (!force && Date.now() - lastSaved < 5000)) return;
      savedCount = frameCount;
      lastSaved = Date.now();
      // Copy synchronously before stop clears the live canvas. Only the
      // last small rendered image is stored; no idle capture or history.
      const small = document.createElement("canvas");
      const ratio = Math.min(320 / source.width, 180 / source.height, 1);
      small.width = Math.max(1, Math.round(source.width * ratio));
      small.height = Math.max(1, Math.round(source.height * ratio));
      const context = small.getContext("2d", {alpha: false});
      if (!context) return;
      context.drawImage(source, 0, 0, small.width, small.height);
      const blob = new Promise<Blob | null>(resolve => small.toBlob(resolve, "image/jpeg", 0.72));
      saving = saving.catch(() => {}).then(async () => {
        const data = await blob;
        if (!data || data.size > 128 * 1024) return;
        const result = await api.saveThumbnail(device, data);
        if (Number.isSafeInteger(result.thumbnail_at) && result.thumbnail_at > 0) onThumbnail(result.thumbnail_at);
      }).catch(() => {});
    }
    function stop(notify = true, reason = "user_stop", closeCode?: number) {
      if (stopped) return;
      const at = new Date().toISOString();
      void diagnosticRef.then(ref => console.info("allmy media", {ref, at, stage: "viewer_stop", reason, closeCode}));
      if (notify) saveThumbnail(true);
      stopped = true;
      ctrl.abort();
      secure?.close(); secure = undefined;
      if (timer !== undefined) window.clearTimeout(timer);
      if (image) { image.onload = image.onerror = null; image.src = ""; image = undefined; }
      if (url) { URL.revokeObjectURL(url); url = ""; }
      if (ws) {
        ws.onmessage = ws.onopen = ws.onclose = ws.onerror = null;
        ws.close();
      }
      if (canvas.current) { canvas.current.width = 1; canvas.current.height = 1; }
      if (session) void api.mediaStop(session).catch(() => {});
      if (notify) onEnd();
    }
    stopRef.current = () => stop();
    const visibility = () => { if (document.visibilityState !== "visible") stop(true, "page_hidden"); };
    const pagehide = () => stop(true, "pagehide");
    document.addEventListener("visibilitychange", visibility);
    window.addEventListener("pagehide", pagehide);
    function connect(ticket: string) {
      if (stopped || !secure || !TOKEN.test(ticket)) { stop(true, "attachment_invalid"); return; }
      const socket = new WebSocket("wss://" + location.host + "/api/v1/media/viewer", "allmy.media.v2");
      ws = socket;
      socket.binaryType = "arraybuffer";
      timer = window.setTimeout(() => stop(true, "socket_open_timeout"), 15000);
      socket.onopen = () => {
        if (stopped || !secure || socket.protocol !== "allmy.media.v2") { stop(true, "protocol_invalid"); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        timer = window.setTimeout(() => stop(true, "first_frame_timeout"), 60000);
        socket.send(JSON.stringify({session, ticket}));
        socket.send(secure.proof);
        secure.proof.fill(0);
        setStatus("Starting encrypted view…");
      };
      socket.onclose = event => stop(true, "socket_closed", event.code);
      socket.onerror = () => stop(true, "socket_error");
      socket.onmessage = async event => {
        // A conforming relay waits for ACK before sending again. Terminate
        // rather than enqueue a second unacknowledged or malformed message.
        if (stopped || !secure || decoding || !(event.data instanceof ArrayBuffer)) { stop(true, "frame_state_invalid"); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        decoding = true;
        timer = window.setTimeout(() => stop(true, "decode_timeout"), 2500);
        let frame;
        try { frame = await secure.open(event.data); } catch { stop(true, "decrypt_failed"); return; }
        const geometry = jpegGeometry(frame.jpeg);
        if (stopped || !canvas.current || !geometry || geometry[0] !== frame.width || geometry[1] !== frame.height) {
          frame.jpeg.fill(0); stop(true, "jpeg_geometry_invalid"); return;
        }
        const img = new Image();
        image = img;
        url = URL.createObjectURL(new Blob([frame.jpeg], {type: "image/jpeg"}));
        frame.jpeg.fill(0);
        img.onerror = () => stop(true, "image_decode_failed");
        img.onload = () => {
          if (stopped || !canvas.current || img.naturalWidth !== frame.width || img.naturalHeight !== frame.height) { stop(true, "decoded_geometry_invalid"); return; }
          try {
            const target = canvas.current;
            if (target.width !== frame.width || target.height !== frame.height) {
              target.width = frame.width; target.height = frame.height;
            }
            const context = target.getContext("2d", {alpha: false});
            if (!context) { stop(true, "canvas_unavailable"); return; }
            context.drawImage(img, 0, 0);
            frameCount++;
            saveThumbnail();
            URL.revokeObjectURL(url); url = "";
            img.onload = img.onerror = null;
            image = undefined;
            decoding = false;
            if (timer !== undefined) window.clearTimeout(timer);
            timer = undefined;
            acknowledge(socket, frame.sequence);
            setStatus("Live · Encrypted view only");
          } catch { stop(true, "render_or_ack_failed"); }
        };
        img.src = url;
      };
    }
    async function poll() {
      try {
        const result = await api.mediaStatus(session, ctrl.signal);
        if (stopped) return;
        if (result.ticket) { connect(result.ticket); return; }
        if (result.state !== "requested") { stop(true, "status_unexpected"); return; }
        timer = window.setTimeout(() => void poll(), 1000);
      } catch { if (!stopped) stop(true, "status_request_failed"); }
    }
    async function begin() {
      // The backend enforces the trusted HTTPS boundary; this is only an
      // additional UI gate, not an authorization decision.
      if (location.protocol !== "https:" || document.visibilityState !== "visible") { stop(true, "viewer_boundary"); return; }
      try {
        const result = await api.mediaRequest(device, ctrl.signal);
        if (!TOKEN.test(result.session)) { stop(true, "session_invalid"); return; }
        session = result.session;
        // Same domain-separated correlation label as Go. Never print the
        // session identifier, peer reason, ticket, key or frame content.
        diagnosticRef = crypto.subtle.digest("SHA-256", new TextEncoder().encode("allmy-media-diagnostic-v1:" + session))
          .then(hash => Array.from(new Uint8Array(hash).slice(0, 8), b => b.toString(16).padStart(2, "0")).join(""))
          .catch(() => "unavailable");
        if (stopped) { void api.mediaStop(session).catch(() => {}); return; }
        const derived = await createSecureViewer(result.session_secret, session);
        if (stopped) { derived.close(); return; }
        secure = derived;
        setStatus("Connecting to paired device…");
        void poll();
      } catch { if (!stopped) stop(true, "request_or_key_setup_failed"); }
    }
    void begin();
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      window.removeEventListener("pagehide", pagehide);
      stop(false, "component_cleanup");
    };
  }, [device, onEnd, onThumbnail]);

  return <section className={"remote-view" + (expanded ? " remote-expanded" : "")} aria-label="Remote desktop viewer">
    <div className="remote-screen"><canvas ref={canvas} width={1} height={1} aria-label="Authorized desktop image" /></div>
    <p role="status" className="small">{status}</p>
    <div className="actions">
      <button type="button" onClick={() => setExpanded(v => !v)}>{expanded ? "Reduce" : "Expand"}</button>
      <button type="button" className="danger" onClick={() => stopRef.current()}>Stop view</button>
    </div>
  </section>;
}

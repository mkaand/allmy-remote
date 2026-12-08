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
export function RemoteViewer({device, onEnd}: {device: string; onEnd: () => void}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const stopRef = useRef<() => void>(() => {});
  const [status, setStatus] = useState("Waiting for local approval…");
  const [expanded, setExpanded] = useState(false);
  const [needCode, setNeedCode] = useState(false);
  const codeInput = useRef<HTMLInputElement>(null);
  const submitCode = useRef<(value: string) => void>(() => {});
  useEffect(() => {
    const ctrl = new AbortController();
    let session = "", ws: WebSocket | undefined, timer: number | undefined;
    let url = "", image: HTMLImageElement | undefined;
    let decoding = false, stopped = false;
    let secure: Awaited<ReturnType<typeof createSecureViewer>> | undefined;
    let resolveCode: ((value: string | null) => void) | undefined;
    function stop(notify = true) {
      if (stopped) return;
      stopped = true;
      ctrl.abort();
      resolveCode?.(null); resolveCode = undefined;
      submitCode.current = () => {};
      if (codeInput.current) codeInput.current.value = "";
      secure?.close(); secure = undefined;
      if (notify) setNeedCode(false);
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
    const visibility = () => { if (document.visibilityState !== "visible") stop(); };
    const pagehide = () => stop();
    document.addEventListener("visibilitychange", visibility);
    window.addEventListener("pagehide", pagehide);
    function connect(ticket: string) {
      if (stopped || !secure || !TOKEN.test(ticket)) { stop(); return; }
      const socket = new WebSocket("wss://" + location.host + "/api/v1/media/viewer", "allmy.media.v2");
      ws = socket;
      socket.binaryType = "arraybuffer";
      timer = window.setTimeout(() => stop(), 15000);
      socket.onopen = () => {
        if (stopped || !secure || socket.protocol !== "allmy.media.v2") { stop(); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        timer = undefined;
        socket.send(JSON.stringify({session, ticket}));
        socket.send(secure.proof);
        secure.proof.fill(0);
        setStatus("Connecting to approved session…");
      };
      socket.onclose = socket.onerror = () => stop();
      socket.onmessage = async event => {
        // A conforming relay waits for ACK before sending again. Terminate
        // rather than enqueue a second unacknowledged or malformed message.
        if (stopped || !secure || decoding || !(event.data instanceof ArrayBuffer)) { stop(); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        decoding = true;
        timer = window.setTimeout(() => stop(), 2500);
        let frame;
        try { frame = await secure.open(event.data); } catch { stop(); return; }
        const geometry = jpegGeometry(frame.jpeg);
        if (stopped || !canvas.current || !geometry || geometry[0] !== frame.width || geometry[1] !== frame.height) {
          frame.jpeg.fill(0); stop(); return;
        }
        const img = new Image();
        image = img;
        url = URL.createObjectURL(new Blob([frame.jpeg], {type: "image/jpeg"}));
        frame.jpeg.fill(0);
        img.onerror = () => stop();
        img.onload = () => {
          if (stopped || !canvas.current || img.naturalWidth !== frame.width || img.naturalHeight !== frame.height) { stop(); return; }
          try {
            const target = canvas.current;
            if (target.width !== frame.width || target.height !== frame.height) {
              target.width = frame.width; target.height = frame.height;
            }
            const context = target.getContext("2d", {alpha: false});
            if (!context) { stop(); return; }
            context.drawImage(img, 0, 0);
            URL.revokeObjectURL(url); url = "";
            img.onload = img.onerror = null;
            image = undefined;
            decoding = false;
            if (timer !== undefined) window.clearTimeout(timer);
            timer = undefined;
            acknowledge(socket, frame.sequence);
            setStatus("Live · Encrypted view only");
          } catch { stop(); }
        };
        img.src = url;
      };
    }
    async function poll() {
      try {
        const result = await api.mediaStatus(session, ctrl.signal);
        if (stopped) return;
        if (result.ticket) { connect(result.ticket); return; }
        if (result.state !== "requested") { stop(); return; }
        timer = window.setTimeout(() => void poll(), 1000);
      } catch { if (!stopped) stop(); }
    }
    async function begin() {
      // The backend also enforces isolated TLS; this is only an additional
      // UI gate, not an authorization decision.
      if (location.protocol !== "https:" || !["localhost", "127.0.0.1", "[::1]"].includes(location.hostname) || document.visibilityState !== "visible") { stop(); return; }
      try {
        const result = await api.mediaRequest(device, ctrl.signal);
        if (!TOKEN.test(result.session)) { stop(); return; }
        session = result.session;
        if (stopped) { void api.mediaStop(session).catch(() => {}); return; }
        setStatus("Enter the one-time code from the local device, then approve on that device.");
        setNeedCode(true);
        timer = window.setTimeout(() => stop(), 60000);
        const code = await new Promise<string | null>(resolve => {
          resolveCode = resolve;
          submitCode.current = value => resolve(value);
        });
        resolveCode = undefined;
        submitCode.current = () => {};
        if (stopped || code === null) return;
        if (timer !== undefined) window.clearTimeout(timer);
        timer = undefined;
        setNeedCode(false);
        const derived = await createSecureViewer(code, session);
        if (stopped) { derived.close(); return; }
        secure = derived;
        setStatus("Waiting for local approval…");
        void poll();
      } catch { if (!stopped) stop(); }
    }
    void begin();
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      window.removeEventListener("pagehide", pagehide);
      stop(false);
    };
  }, [device, onEnd]);

  return <section className={"remote-view" + (expanded ? " remote-expanded" : "")} aria-label="Remote desktop viewer">
    <div className="remote-screen"><canvas ref={canvas} width={1} height={1} aria-label="Authorized desktop image" /></div>
    <p role="status" className="small">{status}</p>
    {needCode && <form onSubmit={event => {
      event.preventDefault();
      if (!codeInput.current) return;
      const code = codeInput.current.value.trim();
      codeInput.current.value = "";
      submitCode.current(code);
    }}>
      <label>One-time view code<input ref={codeInput} type="password" autoComplete="off" spellCheck={false} maxLength={22} required pattern="[A-Za-z0-9_-]{22}" /></label>
      <button type="submit">Verify code</button>
    </form>}
    <div className="actions">
      <button type="button" onClick={() => setExpanded(v => !v)}>{expanded ? "Reduce" : "Expand"}</button>
      <button type="button" className="danger" onClick={() => stopRef.current()}>Stop view</button>
    </div>
  </section>;
}

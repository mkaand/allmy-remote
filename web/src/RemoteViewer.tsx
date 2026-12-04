import { useEffect, useRef, useState } from "react";
import { api } from "./api";

const MAX_PAYLOAD = 1 << 20;
const HEADER = 20;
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

function parseFrame(buffer: ArrayBuffer, previous: bigint) {
  if (buffer.byteLength <= HEADER || buffer.byteLength > HEADER + MAX_PAYLOAD) return null;
  const v = new DataView(buffer);
  if (v.getUint8(0) !== 65 || v.getUint8(1) !== 77 || v.getUint8(2) !== 1 || v.getUint8(3) !== 0) return null;
  const sequence = v.getBigUint64(4);
  const width = v.getUint16(12), height = v.getUint16(14);
  const length = v.getUint32(16);
  if (sequence <= previous || width < 1 || width > 1280 || height < 1 || height > 720 || length !== buffer.byteLength - HEADER) return null;
  const jpeg = new Uint8Array(buffer, HEADER);
  const geometry = jpegGeometry(jpeg);
  if (!geometry || geometry[0] !== width || geometry[1] !== height) return null;
  return {sequence, width, height, jpeg};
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
  useEffect(() => {
    const ctrl = new AbortController();
    let session = "", ws: WebSocket | undefined, timer: number | undefined;
    let url = "", image: HTMLImageElement | undefined;
    let decoding = false, previous = 0n, stopped = false;
    function stop(notify = true) {
      if (stopped) return;
      stopped = true;
      ctrl.abort();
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
      if (stopped || !TOKEN.test(ticket)) { stop(); return; }
      const socket = new WebSocket("wss://" + location.host + "/api/v1/media/viewer", "allmy.media.v1");
      ws = socket;
      socket.binaryType = "arraybuffer";
      timer = window.setTimeout(() => stop(), 15000);
      socket.onopen = () => {
        if (stopped || socket.protocol !== "allmy.media.v1") { stop(); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        timer = undefined;
        socket.send(JSON.stringify({session, ticket}));
        setStatus("Connecting to approved session…");
      };
      socket.onclose = socket.onerror = () => stop();
      socket.onmessage = event => {
        // A conforming relay waits for ACK before sending again. Terminate
        // rather than enqueue a second unacknowledged or malformed message.
        if (stopped || decoding || !(event.data instanceof ArrayBuffer)) { stop(); return; }
        const frame = parseFrame(event.data, previous);
        if (!frame || !canvas.current) { stop(); return; }
        if (timer !== undefined) window.clearTimeout(timer);
        decoding = true;
        timer = window.setTimeout(() => stop(), 2500);
        const img = new Image();
        image = img;
        url = URL.createObjectURL(new Blob([frame.jpeg.slice().buffer], {type: "image/jpeg"}));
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
            previous = frame.sequence;
            URL.revokeObjectURL(url); url = "";
            img.onload = img.onerror = null;
            image = undefined;
            decoding = false;
            if (timer !== undefined) window.clearTimeout(timer);
            timer = undefined;
            acknowledge(socket, previous);
            setStatus("Live · View only");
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
    <div className="actions">
      <button type="button" onClick={() => setExpanded(v => !v)}>{expanded ? "Reduce" : "Expand"}</button>
      <button type="button" className="danger" onClick={() => stopRef.current()}>Stop view</button>
    </div>
  </section>;
}

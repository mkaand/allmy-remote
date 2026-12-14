import {api} from "./api";
import {createTerminalCrypto, TERMINAL_PROTOCOL, TERMINAL_KIND, TERMINAL_MAX_DATA, TERMINAL_MAX_PACKET, terminalResize, type TerminalMode} from "./TerminalCrypto";

const encoder = new TextEncoder();
const TOKEN = /^[A-Za-z0-9_-]{43}$/;
const MAX_QUEUED = 16;
const MAX_BUFFER = 256 * 1024;

// Output is awaited so a slow emulator cannot create an unbounded JS queue.
// This controller has no renderer, storage, logging or automatic reconnect.
export type TerminalCallbacks = {
  status: (text: string) => void;
  ready: () => void;
  output: (data: Uint8Array<ArrayBuffer>) => Promise<void>;
  end: (reason: string) => void;
};

export function startTerminalSession(device: string, callbacks: TerminalCallbacks, mode: TerminalMode = "standard") {
  const ctrl = new AbortController();
  let session = "", socket: WebSocket | undefined;
  let secure: Awaited<ReturnType<typeof createTerminalCrypto>> | undefined;
  let timer: number | undefined, stopped = false, ready = false;
  let sending = false, receiving = false;
  const outgoing: {kind: number; data: Uint8Array<ArrayBuffer>}[] = [];
  const incoming: ArrayBuffer[] = [];

  function stop(reason = "Terminal stopped.", notify = true) {
    if (stopped) return;
    stopped = true;
    ready = false;
    ctrl.abort();
    if (timer !== undefined) window.clearTimeout(timer);
    secure?.close();
    secure = undefined;
    for (const p of outgoing) p.data.fill(0);
    for (const p of incoming) new Uint8Array(p).fill(0);
    outgoing.length = incoming.length = 0;
    if (socket) {
      socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null;
      socket.close();
    }
    if (session) void api.terminalStop(session).catch(() => {});
    document.removeEventListener("visibilitychange", visibility);
    window.removeEventListener("pagehide", pagehide);
    if (notify) callbacks.end(reason);
  }

  const visibility = () => { if (document.visibilityState !== "visible") stop("Terminal closed when page was hidden."); };
  const pagehide = () => stop("Terminal closed.");
  document.addEventListener("visibilitychange", visibility);
  window.addEventListener("pagehide", pagehide);

  async function drainOutgoing() {
    if (sending) return;
    sending = true;
    try {
      while (!stopped && outgoing.length) {
        const p = outgoing.shift()!;
        let packet: Uint8Array<ArrayBuffer> | undefined;
        try {
          if (!secure || !socket || socket.readyState !== WebSocket.OPEN) throw Error();
          packet = await secure.seal(p.kind, p.data);
          if (stopped) return;
          if (socket.bufferedAmount + packet.length > MAX_BUFFER) throw Error();
          socket.send(packet);
        } finally { p.data.fill(0); packet?.fill(0); }
      }
    } catch { stop("Terminal input failed."); }
    finally { sending = false; }
  }

  function enqueue(kind: number, data: Uint8Array<ArrayBuffer>) {
    if (!ready || stopped) { data.fill(0); return; }
    if (outgoing.length >= MAX_QUEUED) { data.fill(0); stop("Terminal input backpressure."); return; }
    outgoing.push({kind, data});
    void drainOutgoing();
  }

  async function drainIncoming() {
    if (receiving) return;
    receiving = true;
    try {
      while (!stopped && incoming.length) {
        const packet = incoming.shift()!;
        let message: Awaited<ReturnType<NonNullable<typeof secure>["open"]>> | undefined;
        try {
          if (!secure) throw Error();
          message = await secure.open(packet);
          if (stopped) return;
          if (message.kind === TERMINAL_KIND.ready && !ready) {
            if (timer !== undefined) window.clearTimeout(timer);
            timer = undefined;
            ready = true;
            callbacks.status(mode === "elevated" ? "Connected · Encrypted elevated terminal" : "Connected · Encrypted terminal");
            callbacks.ready();
          } else if (ready && message.kind === TERMINAL_KIND.output) {
            let deadline: number | undefined;
            try {
              await Promise.race([callbacks.output(message.data), new Promise<never>((_, reject) => {
                deadline = window.setTimeout(() => reject(Error()), 5000);
              })]);
            } finally { if (deadline !== undefined) window.clearTimeout(deadline); }
          } else if (ready && message.kind === TERMINAL_KIND.exit) {
            const code = new DataView(message.data.buffer, message.data.byteOffset, 4).getUint32(0);
            stop("Terminal exited (" + code + ").");
          } else throw Error();
        } finally { new Uint8Array(packet).fill(0); message?.data.fill(0); }
      }
    } catch { stop("Terminal output or authentication failed."); }
    finally { receiving = false; }
  }

  function connect(ticket: string) {
    if (stopped || !secure || !TOKEN.test(ticket)) { stop("Terminal attachment denied."); return; }
    const ws = new WebSocket("wss://" + location.host + "/api/v1/terminal/viewer", TERMINAL_PROTOCOL);
    socket = ws;
    ws.binaryType = "arraybuffer";
    ws.onopen = async () => {
      try {
        if (stopped || !secure || ws.protocol !== TERMINAL_PROTOCOL) throw Error();
        ws.send(JSON.stringify({session, ticket}));
        const proof = await secure.ready();
        try { if (!stopped) ws.send(proof); } finally { proof.fill(0); }
        if (!stopped) callbacks.status("Authenticating terminal…");
      } catch { stop("Terminal attachment failed."); }
    };
    ws.onmessage = event => {
      if (stopped) return;
      if (!(event.data instanceof ArrayBuffer) || event.data.byteLength > TERMINAL_MAX_PACKET ||
          incoming.length >= MAX_QUEUED) { stop("Terminal output backpressure or invalid packet."); return; }
      incoming.push(event.data);
      void drainIncoming();
    };
    // Drain packets already dispatched before a natural server close. No new
    // shell input is accepted once the WebSocket is closing.
    ws.onclose = () => {
      if (!receiving && incoming.length === 0) stop("Terminal disconnected.");
      else {
        const finish = () => {
          if (stopped) return;
          if (!receiving && incoming.length === 0) stop("Terminal disconnected.");
          else window.setTimeout(finish, 50);
        };
        window.setTimeout(finish, 50);
      }
    };
    ws.onerror = () => stop("Terminal connection failed.");
  }

  async function poll() {
    try {
      const result = await api.terminalStatus(session, ctrl.signal);
      if (stopped) return;
      if (result.ticket) { connect(result.ticket); return; }
      if (result.state !== "requested") { stop("Terminal permission unavailable."); return; }
      window.setTimeout(() => { if (!stopped) void poll(); }, 1000);
    } catch { if (!stopped) stop("Terminal request unavailable."); }
  }

  async function begin() {
    if (location.protocol !== "https:" || document.visibilityState !== "visible") { stop("Secure visible Dashboard required."); return; }
    timer = window.setTimeout(() => stop("Terminal connection timed out."), 60000);
    try {
      const result = await api.terminalRequest(device, ctrl.signal, mode);
      if (!TOKEN.test(result.session)) throw Error();
      session = result.session;
      if (stopped) { void api.terminalStop(session).catch(() => {}); return; }
      // An elevated request must receive an explicit elevated response.
      // A legacy missing mode is accepted only for a standard request.
      if ((result.mode ?? "standard") !== mode) { stop("Terminal mode mismatch. Session closed."); return; }
      const keys = await createTerminalCrypto(result.session_secret, session, mode);
      if (stopped) { keys.close(); return; }
      secure = keys;
      callbacks.status("Waiting for authorized agent…");
      void poll();
    } catch { if (!stopped) stop("Terminal request denied."); }
  }

  void begin();
  return {
    input(value: string) {
      if (!ready || stopped) return;
      // Bound before encoding, then preserve UTF-8 bytes across packet splits.
      if (value.length > MAX_BUFFER) { stop("Terminal input too large."); return; }
      const data = encoder.encode(value);
      if (data.length > MAX_BUFFER) { data.fill(0); stop("Terminal input too large."); return; }
      for (let at = 0; at < data.length && !stopped; at += TERMINAL_MAX_DATA)
        enqueue(TERMINAL_KIND.input, data.slice(at, at + TERMINAL_MAX_DATA));
      data.fill(0);
    },
    resize(columns: number, rows: number) {
      if (!ready || stopped) return;
      try { enqueue(TERMINAL_KIND.resize, terminalResize(columns, rows)); }
      catch { stop("Invalid terminal dimensions."); }
    },
    stop: (reason?: string) => stop(reason),
    dispose: () => stop("Terminal closed.", false),
  };
}

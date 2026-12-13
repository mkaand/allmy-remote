// Independent WebCrypto implementation of allmy.terminal.v1.
// One fresh session and independent directional keys; no desktop key reuse.
export const TERMINAL_PROTOCOL = "allmy.terminal.v1";
export const TERMINAL_MAX_DATA = 16 * 1024;
export const TERMINAL_MAX_PACKET = 16 + TERMINAL_MAX_DATA + 16;
export const TERMINAL_KIND = {ready: 1, input: 2, resize: 3, output: 4, exit: 5} as const;
const encoder = new TextEncoder();
const MAX_SEQUENCE = (1n << 64n) - 1n;

function invalid(): never { throw new Error("Invalid terminal protocol"); }

function canonical(value: string, size: number): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]+$/.test(value)) return invalid();
  const raw = atob(value.replace(/-/g, "+").replace(/_/g, "/"));
  if (raw.length !== size || btoa(raw).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "") !== value)
    return invalid();
  return Uint8Array.from(raw, char => char.charCodeAt(0));
}

export function terminalResize(columns: number, rows: number): Uint8Array<ArrayBuffer> {
  if (!Number.isInteger(columns) || !Number.isInteger(rows) || columns < 1 || columns > 500 || rows < 1 || rows > 250)
    return invalid();
  const bytes = new Uint8Array(4);
  const view = new DataView(bytes.buffer);
  view.setUint16(0, columns);
  view.setUint16(2, rows);
  return bytes;
}

function equal(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false;
  let difference = 0;
  for (let i = 0; i < a.length; i++) difference |= a[i] ^ b[i];
  return difference === 0;
}

function nonce(sequence: bigint) {
  const bytes = new Uint8Array(12);
  new DataView(bytes.buffer).setBigUint64(4, sequence);
  return bytes;
}

export type TerminalMode = "standard" | "elevated";

export async function createTerminalCrypto(code: string, session: string, mode: TerminalMode = "standard") {
  if (mode !== "standard" && mode !== "elevated") return invalid();
  const protocol = mode === "elevated" ? TERMINAL_PROTOCOL + "/elevated" : TERMINAL_PROTOCOL;
  canonical(session, 32);
  const secret = canonical(code, 16);
  const salt = encoder.encode(session);
  const derive = (label: string) => ({name: "HKDF", hash: "SHA-256", salt, info: encoder.encode(label)});
  async function direction(material: CryptoKey, label: string, usage: "encrypt" | "decrypt") {
    const prefix = protocol + "/" + label;
    const key = await crypto.subtle.deriveKey(derive(prefix + "/aes-256-gcm"), material,
      {name: "AES-GCM", length: 256}, false, [usage]);
    const proofKey = await crypto.subtle.deriveKey(derive(prefix + "/ready/hmac-sha256"), material,
      {name: "HMAC", hash: "SHA-256", length: 256}, false, ["sign"]);
    const proof = new Uint8Array(await crypto.subtle.sign("HMAC", proofKey, encoder.encode(prefix + "/ready/" + session)));
    return {key, proof};
  }
  const [send, receive] = await (async () => {
    try {
      const material = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
      return await Promise.all([direction(material, "browser-to-agent", "encrypt"), direction(material, "agent-to-browser", "decrypt")]);
    } finally { secret.fill(0); }
  })();

  let active = true, sending = false, receiving = false, ended = false;
  let sent = 0n, received = 0n;
  function close() {
    active = false;
    send.proof.fill(0);
    receive.proof.fill(0);
  }
  async function seal(kind: number, payload: Uint8Array<ArrayBuffer>) {
    if (!active || ended || sending || sent === MAX_SEQUENCE) { close(); return invalid(); }
    sending = true;
    try {
      const first = sent === 0n;
      if (first ? kind !== TERMINAL_KIND.ready || !equal(payload, send.proof) :
        kind === TERMINAL_KIND.input ? payload.length < 1 || payload.length > TERMINAL_MAX_DATA :
        kind === TERMINAL_KIND.resize ? payload.length !== 4 : true) return invalid();
      if (kind === TERMINAL_KIND.resize) {
        const v = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
        terminalResize(v.getUint16(0), v.getUint16(2));
      }
      const seq = sent + 1n;
      const header = new Uint8Array(16);
      const v = new DataView(header.buffer);
      header.set([84, 1, 1, kind]);
      v.setBigUint64(4, seq);
      v.setUint32(12, payload.length);
      const ciphertext = new Uint8Array(await crypto.subtle.encrypt({
        name: "AES-GCM", iv: nonce(seq), additionalData: header, tagLength: 128
      }, send.key, payload));
      if (!active) { ciphertext.fill(0); return invalid(); }
      const packet = new Uint8Array(header.length + ciphertext.length);
      packet.set(header);
      packet.set(ciphertext, header.length);
      ciphertext.fill(0);
      sent = seq;
      if (first) send.proof.fill(0);
      return packet;
    } catch { close(); return invalid(); }
    finally { sending = false; }
  }
  async function open(buffer: ArrayBuffer) {
    if (!active || ended || receiving || received === MAX_SEQUENCE) { close(); return invalid(); }
    receiving = true;
    let plaintext: Uint8Array<ArrayBuffer> | undefined;
    try {
      if (buffer.byteLength < 32 || buffer.byteLength > TERMINAL_MAX_PACKET) return invalid();
      const v = new DataView(buffer);
      const kind = v.getUint8(3), seq = v.getBigUint64(4), length = v.getUint32(12);
      if (v.getUint8(0) !== 84 || v.getUint8(1) !== 1 || v.getUint8(2) !== 2 ||
          seq !== received + 1n || buffer.byteLength !== 32 + length ||
          (received === 0n ? kind !== TERMINAL_KIND.ready || length !== 32 :
            kind === TERMINAL_KIND.output ? length < 1 || length > TERMINAL_MAX_DATA :
            kind === TERMINAL_KIND.exit ? length !== 4 : true)) return invalid();
      plaintext = new Uint8Array(await crypto.subtle.decrypt({
        name: "AES-GCM", iv: nonce(seq), additionalData: new Uint8Array(buffer, 0, 16), tagLength: 128
      }, receive.key, new Uint8Array(buffer, 16)));
      if (!active || (kind === TERMINAL_KIND.ready && !equal(plaintext, receive.proof))) return invalid();
      received = seq;
      if (kind === TERMINAL_KIND.ready) {
        receive.proof.fill(0);
        plaintext.fill(0);
        return {kind, data: new Uint8Array(0)};
      }
      if (kind === TERMINAL_KIND.exit) ended = true;
      return {kind, data: plaintext};
    } catch { plaintext?.fill(0); close(); return invalid(); }
    finally { receiving = false; }
  }
  return {close, ready: () => seal(TERMINAL_KIND.ready, send.proof), seal, open};
}

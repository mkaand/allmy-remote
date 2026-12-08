// WebCrypto derives per-session keys from the authenticated server response.
const encoder = new TextEncoder();
const HEADER = 20;
const TAG = 16;
const MAX_PAYLOAD = 1 << 20;

function decodeCanonical(value: string, size: number): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]+$/.test(value)) throw new Error("Invalid session secret");
  const raw = atob(value.replace(/-/g, "+").replace(/_/g, "/"));
  if (raw.length !== size || btoa(raw).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "") !== value)
    throw new Error("Invalid session secret");
  return Uint8Array.from(raw, c => c.charCodeAt(0));
}

export async function createSecureViewer(code: string, session: string) {
  decodeCanonical(session, 32);
  const secret = decodeCanonical(code, 16);
  const salt = encoder.encode(session);
  let key: CryptoKey;
  let proof: Uint8Array<ArrayBuffer>;
  try {
    const material = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
    const derive = (info: string) => ({name:"HKDF", hash:"SHA-256", salt, info:encoder.encode(info)});
    key = await crypto.subtle.deriveKey(derive("allmy.media.v2/frame/aes-256-gcm"), material,
      {name:"AES-GCM", length:256}, false, ["decrypt"]);
    const proofKey = await crypto.subtle.deriveKey(derive("allmy.media.v2/viewer/hmac-sha256"), material,
      {name:"HMAC", hash:"SHA-256", length:256}, false, ["sign"]);
    proof = new Uint8Array(await crypto.subtle.sign("HMAC", proofKey, encoder.encode("allmy.media.v2/viewer-ready/" + session)));
  } finally { secret.fill(0); }
  let previous = 0n;
  let active = true;
  return {
    proof,
    close() { active = false; proof.fill(0); },
    async open(buffer: ArrayBuffer) {
      if (!active || buffer.byteLength <= HEADER + TAG || buffer.byteLength > HEADER + MAX_PAYLOAD + TAG)
        throw new Error("Invalid encrypted frame");
      const v = new DataView(buffer);
      if (v.getUint8(0) !== 65 || v.getUint8(1) !== 77 || v.getUint8(2) !== 2 || v.getUint8(3) !== 0)
        throw new Error("Invalid encrypted protocol");
      const sequence = v.getBigUint64(4), width = v.getUint16(12), height = v.getUint16(14), length = v.getUint32(16);
      if (sequence <= previous || width < 1 || width > 1280 || height < 1 || height > 720 ||
          length < 1 || length > MAX_PAYLOAD || length + HEADER + TAG !== buffer.byteLength)
        throw new Error("Invalid encrypted frame metadata");
      const nonce = new Uint8Array(12);
      new DataView(nonce.buffer).setBigUint64(4, sequence);
      const jpeg = new Uint8Array(await crypto.subtle.decrypt({
        name:"AES-GCM", iv:nonce, additionalData:new Uint8Array(buffer,0,HEADER), tagLength:128
      }, key, new Uint8Array(buffer,HEADER)));
      if (!active || sequence <= previous) { jpeg.fill(0); throw new Error("Ended or replayed session"); }
      previous = sequence;
      return {sequence, width, height, jpeg};
    }
  };
}

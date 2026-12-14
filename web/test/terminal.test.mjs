import {test} from "node:test";
import assert from "node:assert/strict";
import {readFile} from "node:fs/promises";
import {transform} from "esbuild";
import {hkdfSync, createHmac, createCipheriv} from "node:crypto";

async function source(name) {
  const {code} = await transform(await readFile(new URL("../src/" + name + ".ts", import.meta.url), "utf8"),
    {loader: "ts", format: "esm", target: "es2022"});
  return import("data:text/javascript;base64," + Buffer.from(code).toString("base64"));
}

const {createTerminalCrypto, terminalResize, TERMINAL_KIND: K} = await source("TerminalCrypto");
const {terminalTitle, terminalPalette} = await source("TerminalPresentation");
const session = Buffer.alloc(32, 34).toString("base64url");
const secret = Buffer.alloc(16, 17);
const code = secret.toString("base64url");
const protocol = "allmy.terminal.v1";
const derive = (label, purpose, prefix = protocol) => Buffer.from(hkdfSync("sha256", secret, Buffer.from(session), prefix + "/" + label + "/" + purpose, 32));
const proof = (label, prefix = protocol) => createHmac("sha256", derive(label, "ready/hmac-sha256", prefix)).update(prefix + "/" + label + "/ready/" + session).digest();
function makePacket(direction, kind, sequence, data, prefix = protocol) {
  const label = direction === 1 ? "browser-to-agent" : "agent-to-browser";
  const header = Buffer.alloc(16);
  header.set([84, 1, direction, kind]);
  header.writeBigUInt64BE(BigInt(sequence), 4);
  header.writeUInt32BE(data.length, 12);
  const nonce = Buffer.alloc(12);
  nonce.writeBigUInt64BE(BigInt(sequence), 4);
  const cipher = createCipheriv("aes-256-gcm", derive(label, "aes-256-gcm", prefix), nonce);
  cipher.setAAD(header);
  return Buffer.concat([header, cipher.update(data), cipher.final(), cipher.getAuthTag()]);
}

test("terminal browser crypto matches independent wire fixture in both directions", async () => {
  const crypto = await createTerminalCrypto(code, session);
  assert.deepEqual(Buffer.from(await crypto.ready()), makePacket(1, K.ready, 1, proof("browser-to-agent")));
  const ready = await crypto.open(Uint8Array.from(makePacket(2, K.ready, 1, proof("agent-to-browser"))).buffer);
  assert.equal(ready.kind, K.ready);
  assert.equal(ready.data.length, 0);
  const input = new TextEncoder().encode("echo test\r");
  const encrypted = await crypto.seal(K.input, input);
  assert.deepEqual(Buffer.from(encrypted), makePacket(1, K.input, 2, input));
  const resize = terminalResize(120, 40);
  assert.deepEqual(Buffer.from(await crypto.seal(K.resize, resize)), makePacket(1, K.resize, 3, resize));
  const output = Buffer.from("\x1b[32mtest\x1b[0m\r\n");
  const got = await crypto.open(Uint8Array.from(makePacket(2, K.output, 2, output)).buffer);
  assert.equal(got.kind, K.output);
  assert.deepEqual(Buffer.from(got.data), output);
  const exit = await crypto.open(Uint8Array.from(makePacket(2, K.exit, 3, Buffer.from([0,0,0,7]))).buffer);
  assert.equal(new DataView(exit.data.buffer).getUint32(0), 7);
  await assert.rejects(crypto.open(Uint8Array.from(makePacket(2, K.output, 4, output)).buffer));
  crypto.close();
});

test("terminal browser crypto rejects wrong proof, replay, altered header and skipped sequence", async () => {
  for (const variant of ["proof", "replay", "header", "skip", "tag", "direction"]) {
    const crypto = await createTerminalCrypto(code, session);
    const packet = makePacket(2, K.ready, 1, variant === "proof" ? Buffer.alloc(32) : proof("agent-to-browser"));
    if (variant === "proof") {
      await assert.rejects(crypto.open(Uint8Array.from(packet).buffer));
    } else {
      await crypto.open(Uint8Array.from(packet).buffer);
      const invalid = variant === "replay" ? packet :
        makePacket(variant === "direction" ? 1 : 2, variant === "direction" ? K.input : K.output,
          variant === "skip" ? 3 : 2, Buffer.from("x"));
      if (variant === "header") invalid[3] ^= 1;
      if (variant === "tag") invalid[invalid.length - 1] ^= 1;
      await assert.rejects(crypto.open(Uint8Array.from(invalid).buffer));
    }
    await assert.rejects(crypto.ready());
  }
  assert.throws(() => terminalResize(501, 24));
  assert.throws(() => terminalResize(80, 0));
  await assert.rejects(createTerminalCrypto("invalid", session));
});

test("terminal heading and palette follow native platform and resolved Dashboard theme", () => {
  assert.equal(terminalTitle("windows", "Workstation"), "PowerShell · Workstation");
  assert.equal(terminalTitle("linux", "Mini PC"), "Linux Terminal (Bash) · Mini PC");
  assert.equal(terminalTitle("windows", "Workstation", "elevated"), "Administrator PowerShell · Workstation");
  assert.equal(terminalTitle("linux", "Mini PC", "elevated"), "Root Bash · Mini PC");
  const light = terminalPalette("light"), dark = terminalPalette("dark");
  assert.equal(light.background, "#ffffff");
  assert.equal(light.foreground, "#172334");
  assert.equal(dark.background, "#10151e");
  assert.equal(dark.foreground, "#e2e8f0");
  assert.notEqual(light.cursor, dark.cursor);
  assert.deepEqual(Object.keys(light).sort(), Object.keys(dark).sort());
});

test("elevated terminal crypto uses separate mode-bound keys and proof", async () => {
  const prefix = protocol + "/elevated";
  const elevated = await createTerminalCrypto(code, session, "elevated");
  assert.deepEqual(Buffer.from(await elevated.ready()), makePacket(1, K.ready, 1, proof("browser-to-agent", prefix), prefix));
  const ready = makePacket(2, K.ready, 1, proof("agent-to-browser", prefix), prefix);
  await elevated.open(Uint8Array.from(ready).buffer);
  const input = new TextEncoder().encode("fixture");
  assert.deepEqual(Buffer.from(await elevated.seal(K.input, input)), makePacket(1, K.input, 2, input, prefix));
  const data = Buffer.from("fixture output");
  const output = await elevated.open(Uint8Array.from(makePacket(2, K.output, 2, data, prefix)).buffer);
  assert.deepEqual(Buffer.from(output.data), data);
  elevated.close();
  const standard = await createTerminalCrypto(code, session);
  await assert.rejects(standard.open(Uint8Array.from(ready).buffer));
  const wrong = await createTerminalCrypto(code, session, "elevated");
  await assert.rejects(wrong.open(Uint8Array.from(makePacket(2, K.ready, 1, proof("agent-to-browser"))).buffer));
  await assert.rejects(createTerminalCrypto(code, session, "root"));
});

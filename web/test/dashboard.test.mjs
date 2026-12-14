import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn, execFileSync } from "node:child_process";
import { createServer as createHTTPS } from "node:https";
import { request as requestHTTP } from "node:http";
import { readFile } from "node:fs/promises";
import { once } from "node:events";
import { createHash, createHmac, hkdfSync, createCipheriv, createDecipheriv } from "node:crypto";
import { chromium, webkit } from "playwright";

for (const [engine, browserType] of [["Chromium", chromium], ["WebKit", webkit]]) {
test(engine + ": dashboard authentication, themes, enrollment and revocation", { timeout: 90000 }, async () => {
  const binary = process.env.ALLMY_TEST_BINARY;
  assert.ok(binary, "ALLMY_TEST_BINARY required");
  const dir = await mkdtemp(join(tmpdir(), "allmy-ui-"));
  const backend = "http://127.0.0.1:18888";
  const origin = "https://127.0.0.1:18889";
  const env = { ...process.env, ALLMY_DATA_DIR: join(dir, "data"), ALLMY_LISTEN: "127.0.0.1:18888", ALLMY_ORIGIN: origin };
  const password = "test-only-password-long";
  let server, browser, proxy;
  let viewerFixture = false, wireFrame, viewerAcks = 0, viewerStops = 0;
  let terminalFixture = false, terminalRequests = 0, terminalStops = 0, terminalConnections = 0;
  let terminalSession = "", terminalInput = "", terminalSizes = [], terminalSockets = new Set();
  const terminalTicket = Buffer.alloc(32, 29).toString("base64url");
  const terminalSecret = Buffer.alloc(16, 31), terminalCode = terminalSecret.toString("base64url");
  const terminalKey = (direction, purpose) => Buffer.from(hkdfSync("sha256", terminalSecret, Buffer.from(terminalSession), "allmy.terminal.v1/" + direction + "/" + purpose, 32));
  const terminalProof = direction => createHmac("sha256", terminalKey(direction, "ready/hmac-sha256")).update("allmy.terminal.v1/" + direction + "/ready/" + terminalSession).digest();
  function terminalPacket(kind, seq, data) {
    const header = Buffer.alloc(16), nonce = Buffer.alloc(12);
    header.set([84,1,2,kind]); header.writeBigUInt64BE(seq,4); header.writeUInt32BE(data.length,12);
    nonce.writeBigUInt64BE(seq,4);
    const cipher = createCipheriv("aes-256-gcm",terminalKey("agent-to-browser","aes-256-gcm"),nonce);
    cipher.setAAD(header);
    return Buffer.concat([header,cipher.update(data),cipher.final(),cipher.getAuthTag()]);
  }
  function terminalFrame(socket, packet) {
    assert.ok(packet.length < 126);
    socket.write(Buffer.concat([Buffer.from([0x82,packet.length]),packet]));
  }
  let thumbnailBody, thumbnailWrites = 0;
  const thumbnailAt = Date.now();
  const mediaSession = "A".repeat(43), mediaTicket = "B".repeat(43);
  const secret = Buffer.alloc(16, 7), mediaCode = secret.toString("base64url");
  const derive = info => Buffer.from(hkdfSync("sha256", secret, Buffer.from(mediaSession), info, 32));
  const frameKey = derive("allmy.media.v2/frame/aes-256-gcm");
  const proof = createHmac("sha256", derive("allmy.media.v2/viewer/hmac-sha256")).update("allmy.media.v2/viewer-ready/" + mediaSession).digest();
  const upgraded = new Set();
  try {
    const init = spawn(binary, ["init-admin"], { env, stdio: ["pipe", "ignore", "ignore"] });
    const initialized = once(init, "exit");
    init.stdin.end(password + "\n");
    assert.equal((await initialized)[0], 0);
    server = spawn(binary, [], { env, stdio: "ignore" });
    let ready = false;
    for (let i = 0; i < 100; i++) {
      try { if ((await fetch(backend + "/ready")).ok) { ready = true; break; } } catch {}
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    assert.ok(ready, "server did not start");
    // Ephemeral loopback HTTPS only for the browser test. Never ship this certificate.
    const key = join(dir, "test.key");
    const cert = join(dir, "test.pem");
    execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
      "-subj", "/CN=localhost", "-keyout", key, "-out", cert], { stdio: "ignore" });
    proxy = createHTTPS({ key: await readFile(key), cert: await readFile(cert) }, (req, res) => {
      // Read the real HTTP entity: WebKit's interception protocol may omit
      // Blob request bodies even though the browser sends them over HTTPS.
      if (viewerFixture && /^\/api\/v1\/devices\/[^/]+\/thumbnail$/.test(req.url)) {
        if (req.method === "POST") {
          if (req.headers.origin !== origin || req.headers["content-type"] !== "image/jpeg" || !req.headers.cookie) {
            res.writeHead(403); res.end(); return;
          }
          const chunks = [];
          let size = 0;
          req.on("data", chunk => {
            size += chunk.length;
            if (size <= 128 * 1024) chunks.push(chunk);
          });
          req.on("end", () => {
            if (size < 4 || size > 128 * 1024) { res.writeHead(400); res.end(); return; }
            const body = Buffer.concat(chunks);
            if (body[0] !== 255 || body[1] !== 216 || body.at(-2) !== 255 || body.at(-1) !== 217) {
              res.writeHead(400); res.end(); return;
            }
            thumbnailBody = body;
            thumbnailWrites++;
            res.writeHead(200, {"Content-Type":"application/json","Cache-Control":"no-store"});
            res.end(JSON.stringify({thumbnail_at:thumbnailAt}));
          });
        } else if (req.method === "GET" && thumbnailBody && req.headers.cookie) {
          res.writeHead(200, {"Content-Type":"image/jpeg","Cache-Control":"no-store"});
          res.end(thumbnailBody);
        } else {
          res.writeHead(404); res.end();
        }
        return;
      }
      const upstream = requestHTTP(backend + req.url, { method: req.method, headers: req.headers }, response => {
        const headers = {...response.headers};
        if (viewerFixture && req.url === "/") headers["content-security-policy"] = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob:; connect-src 'self' wss://127.0.0.1:18889; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";
        res.writeHead(response.statusCode, headers);
        response.pipe(res);
      });
      upstream.on("error", () => { if (!res.headersSent) res.writeHead(502); res.end(); });
      req.pipe(upstream);
    });
    // Isolated synthetic browser peer; real application authentication and
    // native sender/Hub transfer are tested separately by Go integration CI.
    proxy.on("upgrade", (req, socket, head) => {
      if (terminalFixture && req.url === "/api/v1/terminal/viewer") {
        if (req.headers.origin !== origin || !req.headers.cookie || req.headers["sec-websocket-protocol"] !== "allmy.terminal.v1" ||
            typeof req.headers["sec-websocket-key"] !== "string") { socket.destroy(); return; }
        upgraded.add(socket); terminalSockets.add(socket); terminalConnections++;
        socket.on("close", () => { upgraded.delete(socket); terminalSockets.delete(socket); });
        socket.on("error", () => socket.destroy());
        const accept = createHash("sha1").update(req.headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
        socket.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nSec-WebSocket-Protocol: allmy.terminal.v1\r\n\r\n");
        let pending = Buffer.alloc(0), attached = false, sequence = 0n;
        const consume = chunk => {
          pending = Buffer.concat([pending,chunk]);
          if (pending.length > 4096) { socket.destroy(); return; }
          while (pending.length >= 2) {
            const opcode = pending[0] & 15, size = pending[1] & 127;
            if (!(pending[0]&128) || !(pending[1]&128) || size>125) { socket.destroy(); return; }
            if (pending.length < 6+size) return;
            const mask = pending.subarray(2,6), data = Buffer.from(pending.subarray(6,6+size));
            pending = pending.subarray(6+size);
            for (let i=0;i<data.length;i++) data[i]^=mask[i%4];
            if (opcode===8) { socket.end(Buffer.from([0x88,0])); return; }
            try {
              if (!attached && opcode===1) {
                const value=JSON.parse(data.toString());
                if (value.session!==terminalSession || value.ticket!==terminalTicket) throw Error();
                attached=true; continue;
              }
              if (!attached || opcode!==2 || data.length<32 || !data.subarray(0,3).equals(Buffer.from([84,1,1])) ||
                  data.readBigUInt64BE(4)!==sequence+1n || data.readUInt32BE(12)!==data.length-32) throw Error();
              sequence++;
              const nonce=Buffer.alloc(12); nonce.writeBigUInt64BE(sequence,4);
              const decipher=createDecipheriv("aes-256-gcm",terminalKey("browser-to-agent","aes-256-gcm"),nonce);
              decipher.setAAD(data.subarray(0,16)); decipher.setAuthTag(data.subarray(-16));
              const plain=Buffer.concat([decipher.update(data.subarray(16,-16)),decipher.final()]);
              if (sequence===1n) {
                if (data[3]!==1 || !plain.equals(terminalProof("browser-to-agent"))) throw Error();
                terminalFrame(socket,terminalPacket(1,1n,terminalProof("agent-to-browser")));
                terminalFrame(socket,terminalPacket(4,2n,Buffer.from("\x1b[32mALLMY-TERMINAL\x1b[0m\r\n")));
              } else if (data[3]===2) terminalInput+=plain.toString();
              else if (data[3]===3 && plain.length===4) terminalSizes.push([plain.readUInt16BE(0),plain.readUInt16BE(2)]);
              else throw Error();
            } catch { socket.destroy(); return; }
          }
        };
        socket.on("data",consume);
        if (head.length) consume(head);
        return;
      }
      if (!viewerFixture || req.url !== "/api/v1/media/viewer" ||
          req.headers.origin !== origin || req.headers["sec-websocket-protocol"] !== "allmy.media.v2" ||
          typeof req.headers["sec-websocket-key"] !== "string") { socket.destroy(); return; }
      upgraded.add(socket);
      socket.on("close", () => upgraded.delete(socket));
      socket.on("error", () => socket.destroy());
      const accept = createHash("sha1").update(req.headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
      socket.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nSec-WebSocket-Protocol: allmy.media.v2\r\n\r\n");
      let pending = Buffer.alloc(0), attached = false, authenticated = false;
      const consume = chunk => {
        pending = Buffer.concat([pending, chunk]);
        if (pending.length > 4096) { socket.destroy(); return; }
        while (pending.length >= 2) {
          const opcode = pending[0] & 15, size = pending[1] & 127;
          if (!(pending[0] & 128) || !(pending[1] & 128) || size > 125) { socket.destroy(); return; }
          if (pending.length < 6 + size) return;
          const mask = pending.subarray(2,6), data = Buffer.from(pending.subarray(6,6+size));
          pending = pending.subarray(6+size);
          for (let i=0; i<data.length; i++) data[i] ^= mask[i%4];
          if (opcode === 8) { socket.end(Buffer.from([0x88,0])); return; }
          if (!attached && opcode === 1) {
            let value;
            try { value = JSON.parse(data.toString()); } catch { socket.destroy(); return; }
            if (value.session !== mediaSession || value.ticket !== mediaTicket) { socket.destroy(); return; }
            attached = true;
          } else if (attached && !authenticated && opcode === 2 && data.equals(proof)) {
            authenticated = true;
            const length = wireFrame.length;
            if (length > 65535) { socket.destroy(); return; }
            const header = Buffer.alloc(4);
            header[0] = 0x82; header[1] = 126; header.writeUInt16BE(length,2);
            socket.write(Buffer.concat([header, wireFrame]));
          } else if (authenticated && opcode === 2 && data.length === 12 && data.subarray(0,4).equals(Buffer.from([65,77,1,1])) && data.readBigUInt64BE(4) === 1n) {
            viewerAcks++;
          } else { socket.destroy(); return; }
        }
      };
      socket.on("data", consume);
      if (head.length) consume(head);
    });
    proxy.listen(18889, "127.0.0.1");
    await once(proxy, "listening");
    browser = await browserType.launch({ headless: true });
    const page = await browser.newPage({ viewport: { width: 1280, height: 800 }, ignoreHTTPSErrors: true });
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto(origin);
    await page.getByRole("heading", { name: "Sign in", exact: true }).waitFor();
    const logo = page.getByRole("img", { name: "AllMy Remote", exact: true });
    await logo.waitFor();
    await page.waitForFunction(() => { const img = document.querySelector(".brand-logo"); return img?.complete && img.naturalWidth === 480; });
    for (const [rel, path] of [["icon", "/favicon.png"], ["apple-touch-icon", "/apple-touch-icon.png"]]) {
      assert.equal(await page.locator(`link[rel="${rel}"]`).getAttribute("href"), path);
      const response = await page.request.get(origin + path);
      assert.equal(response.status(), 200);
      assert.equal(response.headers()["content-type"], "image/png");
    }
    await page.getByLabel("Password", { exact: true }).fill(password);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await page.getByRole("heading", { name: "Dashboard", exact: true }).waitFor();
    assert.equal(await logo.isVisible(), true);
    await page.getByText("No devices enrolled", { exact: true }).waitFor();
    // Display the server's actual release identity, not a development milestone.
    const releaseResponse = await page.request.get(origin + "/api/v1/version");
    assert.equal(releaseResponse.status(), 200);
    const release = await releaseResponse.json();
    const expectedFooter = release.version === "development" ? "AllMy Remote · Development build" : "AllMy Remote · v" + release.version;
    await page.getByText(expectedFooter, {exact: true}).waitFor();
    await page.route("**/api/v1/version", route => route.fulfill({status: 200, json: {version: "0.2.0-preview.123"}}));
    await page.reload();
    await page.getByText("AllMy Remote · v0.2.0-preview.123", {exact:true}).waitFor();
    await page.unroute("**/api/v1/version");
    await page.route("**/api/v1/version", route => route.fulfill({status: 200, json: {version: "0.2.1"}}));
    await page.reload();
    await page.getByText("AllMy Remote · v0.2.1", {exact:true}).waitFor();
    await page.unroute("**/api/v1/version");
    await page.route("**/api/v1/version", route => route.fulfill({status: 503, json: {}}));
    await page.reload();
    await page.getByText("AllMy Remote · Version unavailable", {exact:true}).waitFor();
    await page.getByText("No devices enrolled", {exact:true}).waitFor();
    await page.unroute("**/api/v1/version");

    // Measure three authenticated reloads without routing/interception.
    // Device API is both the authentication check and the initial snapshot.
    for (let run = 1; run <= 3; run++) {
      const requests = [];
      const track = request => requests.push(new URL(request.url()).pathname);
      page.on("request", track);
      const start = performance.now();
      await page.reload({waitUntil: "domcontentloaded"});
      await page.getByText("No devices enrolled", {exact:true}).waitFor();
      const readyMs = performance.now() - start;
      page.off("request", track);
      const metrics = await page.evaluate(() => {
        const n = performance.getEntriesByType("navigation")[0];
        const resources = performance.getEntriesByType("resource");
        return {ttfb_ms: n.responseStart, dom_ms: n.domContentLoadedEventEnd,
          transfer_bytes: resources.reduce((a,r)=>a+r.transferSize,0),
          js_bytes: resources.filter(r=>new URL(r.name).pathname==="/app.js").reduce((a,r)=>a+r.decodedBodySize,0)};
      });
      assert.equal(requests.filter(p=>p==="/api/v1/devices").length,1,"one authorized startup snapshot required");
      assert.equal(requests.filter(p=>p==="/api/v1/session" || p.startsWith("/api/v1/media/")).length,0,"extra startup API or idle media");
      assert.ok(readyMs < 10000, "dashboard readiness exceeded generous CI guardrail");
      console.log("DASHBOARD_PERF " + JSON.stringify({engine,run,ready_ms:readyMs,requests:requests.length,...metrics}));
    }
    await page.emulateMedia({ colorScheme: "light" });
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light" && document.documentElement.dataset.themeMode === "system");
    await page.getByRole("switch", { name: "Switch to dark theme" }).click();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark" && document.documentElement.dataset.themeMode === "dark");
    await page.reload();
    await page.getByRole("heading", { name: "Dashboard", exact: true }).waitFor();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await page.waitForFunction(() => { const img = document.querySelector(".brand-logo"); return img?.complete && img.naturalWidth === 480; });
    await page.waitForFunction(() => { const img = document.querySelector(".brand-logo"); return img?.complete && img.naturalWidth === 480 && img.getAttribute("src") === "/logo-dark.png"; });
    assert.equal(await logo.evaluate(img => getComputedStyle(img).backgroundColor), "rgba(0, 0, 0, 0)");
    await page.getByRole("switch", { name: "Switch to light theme" }).click();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
    await page.emulateMedia({ colorScheme: "dark" });
    assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), "light");
    await page.getByRole("button", { name: "Use automatic system theme" }).click();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark" && document.documentElement.dataset.themeMode === "system");
    await page.emulateMedia({ colorScheme: "light" });
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
    assert.equal(await page.evaluate(() => localStorage.getItem("allmy-theme")), null);
    await page.evaluate(() => localStorage.setItem("allmy.theme", "dark"));
    await page.reload();
    await page.getByRole("heading", { name: "Dashboard", exact: true }).waitFor();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark" && localStorage.getItem("allmy-theme") === "dark" && localStorage.getItem("allmy.theme") === null);
    await page.getByRole("button", { name: "Use automatic system theme" }).click();
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light" && document.documentElement.dataset.themeMode === "system");
    await page.setViewportSize({ width: 390, height: 844 });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "mobile overflow");
    assert.equal(await logo.isVisible(), true);
    for (const width of [320, 390, 560, 1280]) {
      await page.setViewportSize({ width, height: 844 });
      const boxes = await page.locator(".summary .panel").evaluateAll(cards =>
        cards.map(c => ({top: c.getBoundingClientRect().top, height: c.getBoundingClientRect().height})));
      assert.equal(boxes.length, 3);
      assert.ok(boxes.every(b => Math.abs(b.top - boxes[0].top) < 1 && b.height <= 110), "overview must be a compact single row");
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "overview overflow");
    }
    await page.setViewportSize({ width: 390, height: 844 });
    const enrollInfo = page.getByRole("button", { name: "Enrollment information", exact: true });
    const enrollDescription = page.locator("#enroll-info");
    assert.equal(await enrollInfo.getAttribute("aria-expanded"), "false");
    assert.equal(await enrollDescription.isVisible(), false);
    await enrollInfo.click();
    assert.equal(await enrollInfo.getAttribute("aria-expanded"), "true");
    assert.equal(await enrollDescription.isVisible(), true);
    await enrollInfo.click();
    assert.equal(await enrollInfo.getAttribute("aria-expanded"), "false");
    assert.equal(await enrollDescription.isVisible(), false);
    for (const width of [320,390,834,1280]) {
      await page.setViewportSize({width,height:844});
      assert.ok(await page.locator(".enroll-row").evaluate(node => {
        const input = node.querySelector("input").getBoundingClientRect();
        const button = node.querySelector("button").getBoundingClientRect();
        return button.left >= input.right && Math.abs(button.top-input.top) < 2 && button.height >= 44;
      }), "compact enrollment row at " + width);
      assert.ok(await page.locator(".devices-heading").evaluate(node => {
        const heading = node.querySelector("h2").getBoundingClientRect();
        const button = node.querySelector("button").getBoundingClientRect();
        return button.left >= heading.right && Math.abs((heading.top+heading.bottom)-(button.top+button.bottom)) < 4;
      }), "compact devices heading at " + width);
    }
    await page.getByLabel("Device name", { exact: true }).fill("Mock acceptance device");
    await page.getByRole("button", { name: "Add" }).click();
    const grantInput = page.getByLabel("Enrollment grant", { exact: true });
    await grantInput.waitFor();
    const grant = await grantInput.inputValue();
    assert.equal(grant.length, 43);
    const enrolled = await fetch(backend + "/api/v1/enrollment/exchange", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ grant })
    });
    assert.equal(enrolled.status, 201);
    await enrolled.json();
    await page.getByRole("button", { name: "Hide grant" }).click();
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    let card = page.getByRole("article", { name: "Mock acceptance device" });
    await card.waitFor();
    await card.getByText("offline", { exact: true }).waitFor();
    assert.equal(await card.locator("progress").count(), 0);
    assert.equal(await card.locator(".metric-unavailable").count(), 3);
    // Presentation-only synthetic sample; backend telemetry is tested separately in Go.
    let syntheticCount = 1;
    await page.route("**/api/v1/devices", async route => {
      const response = await route.fetch();
      const devices = await response.json();
      const online = devices.map(d => ({...d, status: "online",
        metrics: {cpu_percent: 0, ram_percent: 32, disk_percent: 100}}));
      const copies = Array.from({length: syntheticCount - 1}, (_, i) => ({
        ...online[0], id: "layout-fixture-" + i, name: "Layout fixture " + (i + 2)
      }));
      await route.fulfill({response, json: [...online, ...copies]});
    });
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await card.getByText("online", { exact: true }).waitFor();
    for (const [label, value] of [["CPU", "0"], ["RAM", "32"], ["Disk", "100"]]) {
      const bar = card.getByRole("progressbar", {name: label + " utilization"});
      await bar.waitFor();
      assert.equal(await bar.getAttribute("value"), value);
      assert.equal(await bar.getAttribute("max"), "100");
    }
    // Exercise the exact 720/721 breakpoint, common tablet portrait and
    // landscape widths, desktop and both theme palettes. No screenshot
    // service or additional dependency is needed.
    for (const theme of ["light", "dark"]) {
      await page.emulateMedia({colorScheme: theme});
      await page.waitForFunction(theme => document.documentElement.dataset.theme === theme, theme);
      for (const width of [320, 390, 720, 721, 768, 834, 1024, 1280]) {
        await page.setViewportSize({width, height: 844});
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "telemetry overflow");
        assert.ok(await card.locator("progress").evaluateAll(bars => bars.every(b => b.getBoundingClientRect().width > 0 && b.getBoundingClientRect().height > 0)));
        const layout = await card.evaluate(node => {
          const rect = selector => {
            const r = node.querySelector(selector).getBoundingClientRect();
            return {left:r.left, right:r.right, top:r.top, bottom:r.bottom, width:r.width, height:r.height};
          };
          return {card:node.getBoundingClientRect().width, grid:node.parentElement.getBoundingClientRect().width,
            visual:rect(".desktop-placeholder"), metrics:rect(".metrics"), details:rect(".device-details")};
        });
        assert.ok(Math.abs(layout.card - layout.grid) < 2, "single card must fill grid");
        assert.ok(Math.abs(layout.visual.width / layout.visual.height - 16 / 9) < .03, "16:9 preview");
        assert.ok(layout.metrics.left >= layout.visual.right - 1, "preview and metrics must be side by side");
        assert.ok(layout.details.top >= Math.max(layout.visual.bottom, layout.metrics.bottom) - 1, "IP and actions below overview");
        assert.ok(layout.visual.width < layout.card * .65, "idle preview must not span the card");
        assert.equal(await card.getByRole("button", {name:"Reveal internal IP",exact:true}).count(), 1);
        assert.equal(await card.getByRole("button", {name:"Reveal external IP",exact:true}).count(), 1);
        assert.equal(await card.locator("canvas").count(), 0, "no idle canvas");
      }
    }
    for (const count of [2,3]) {
      syntheticCount = count;
      await page.getByRole("button", {name:"Refresh",exact:true}).click();
      await page.waitForFunction(n=>document.querySelectorAll(".device-grid > .device").length===n,count);
      for (const width of [390, 720, 721, 768, 1024, 1280]) {
        await page.setViewportSize({width,height:844});
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"multi-device overflow");
        const boxes = await page.locator(".device-grid > .device").evaluateAll(cards=>cards.map(node=>{
          const a=node.getBoundingClientRect(), v=node.querySelector(".desktop-placeholder").getBoundingClientRect(), m=node.querySelector(".metrics").getBoundingClientRect(), d=node.querySelector(".device-details").getBoundingClientRect();
          return {left:a.left,right:a.right,top:a.top,bottom:a.bottom,visualRight:v.right,metricsLeft:m.left,overviewBottom:Math.max(v.bottom,m.bottom),detailsTop:d.top};
        }));
        assert.ok(boxes.every(b=>b.metricsLeft>=b.visualRight-1 && b.detailsTop>=b.overviewBottom-1),"multiple cards retain compact preview and metrics row");
        if (width > 720) {
          assert.ok(Math.abs(boxes[0].top-boxes[1].top)<2 && boxes[1].left>=boxes[0].right,"two-column grid");
          if (count===3) assert.ok(boxes[2].top>=boxes[0].bottom-1 && Math.abs(boxes[2].left-boxes[0].left)<2,"third card starts next row");
        } else {
          assert.ok(boxes.slice(1).every((b,i)=>b.top>=boxes[i].bottom-1 && Math.abs(b.left-boxes[0].left)<2),"one-column grid");
        }
      }
    }
    syntheticCount = 1;
    await page.getByRole("button", {name:"Refresh",exact:true}).click();
    await page.waitForFunction(()=>document.querySelectorAll(".device-grid > .device").length===1);
    console.log("DASHBOARD_LAYOUT " + engine + " PASS: 1/2/3 devices, phone/tablet/desktop, Light/Dark, 16:9, no overflow");
    await page.unroute("**/api/v1/devices");
    // Real browser JPEG decode and binary ACK against a synthetic WSS peer.
    // No desktop capture, real device or production media enablement.
    viewerFixture = true;
    const jpeg = Buffer.from(await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = 32; canvas.height = 16;
      const ctx = canvas.getContext("2d"); ctx.fillStyle = "#2563eb"; ctx.fillRect(0,0,32,16);
      return canvas.toDataURL("image/jpeg", .75).split(",")[1];
    }), "base64");
    const makeFrame = width => {
      const header = Buffer.alloc(20);
      header.set([65,77,2,0]); header.writeBigUInt64BE(1n,4);
      header.writeUInt16BE(width,12); header.writeUInt16BE(16,14); header.writeUInt32BE(jpeg.length,16);
      const nonce = Buffer.alloc(12);
      nonce.writeBigUInt64BE(1n,4);
      const cipher = createCipheriv("aes-256-gcm", frameKey, nonce);
      cipher.setAAD(header);
      return Buffer.concat([header,cipher.update(jpeg),cipher.final(),cipher.getAuthTag()]);
    };
    wireFrame = makeFrame(32);
    await page.route("**/api/v1/devices", async route => {
      const response = await route.fetch();
      const devices = await response.json();
      await route.fulfill({response,json:devices.map(d=>({...d,status:"online",media_available:true,...(thumbnailBody ? {thumbnail_at:thumbnailAt} : {})}))});
    });
    await page.route("**/api/v1/media/request", route=>{
      assert.equal(route.request().postDataJSON().secure, true);
      assert.ok(!route.request().postData().includes(mediaCode));
      return route.fulfill({status:201,json:{session:mediaSession,session_secret:mediaCode}});
    });
    await page.route("**/api/v1/media/status", route=>route.fulfill({status:200,json:{state:"attaching",ticket:mediaTicket}}));
    await page.route("**/api/v1/media/stop", route=>{viewerStops++; return route.fulfill({status:200,json:{status:"ended"}});});
    await page.reload();
    card = page.getByRole("article", {name:"Mock acceptance device"});
    await card.getByRole("button", {name:"Desktop"}).waitFor();
    assert.equal(await card.locator("canvas").count(),0,"idle preview must not allocate a canvas");
    await card.getByRole("button", {name:"Desktop"}).click();
    await card.getByText("Live · Encrypted view only", {exact:true}).waitFor();
    assert.equal(await card.getByRole("textbox", {name:"One-time view code"}).count(), 0, "no manual session code");
    await page.waitForFunction(()=>document.querySelector("canvas")?.width===32);
    await page.setViewportSize({width:834,height:1194});
    assert.equal(await card.locator("canvas").count(),1,"tablet resize must retain one canvas");
    await page.setViewportSize({width:390,height:844});
    assert.equal(await card.locator("canvas").count(),1,"phone resize must retain one canvas");
    assert.ok(await card.evaluate(node => {
      const screen = node.querySelector(".remote-screen").getBoundingClientRect();
      const overview = node.querySelector(".device-overview").getBoundingClientRect();
      const canvas = node.querySelector(".remote-screen canvas").getBoundingClientRect();
      return screen.width >= overview.width - 2 && Math.abs(canvas.width / canvas.height - 2) < .03;
    }), "active phone viewer must use full card width");
    await card.getByRole("button",{name:"Expand",exact:true}).click();
    assert.equal(await page.locator(".remote-expanded").count(),1);
    await page.getByRole("button",{name:"Reduce",exact:true}).click();
    await card.getByRole("button",{name:"Stop view",exact:true}).click();
    await card.locator("canvas").waitFor({state:"detached"});
    for (let i=0;i<50 && (viewerAcks!==1 || viewerStops!==1);i++) await new Promise(r=>setTimeout(r,20));
    assert.equal(viewerAcks,1,"viewer must acknowledge only processed frame");
    assert.equal(viewerStops,1,"explicit Stop must terminate session");
    await card.getByAltText("Last desktop thumbnail").waitFor();
    await page.waitForFunction(() => { const img = document.querySelector(".last-desktop img"); return img?.complete && img.naturalWidth === 32 && Math.abs(img.clientWidth / img.clientHeight - 2) < .04; });
    assert.equal(thumbnailWrites,1,"one rendered thumbnail, no idle capture");
    assert.ok(thumbnailBody && thumbnailBody.length <= 128 * 1024);
    await page.waitForFunction(() => { const img = document.querySelector(".last-desktop img"); return img?.complete && img.naturalWidth === 32 && img.naturalHeight === 16; });
    await page.reload();
    await card.getByAltText("Last desktop thumbnail").waitFor();
    assert.equal(await card.locator("canvas").count(),0,"refresh retains thumbnail, not capture");
    await page.waitForFunction(() => { const img = document.querySelector(".last-desktop img"); return img?.complete && img.naturalWidth === 32; });
    wireFrame = makeFrame(33); // header/JPEG geometry mismatch must fail before decode
    await card.getByRole("button",{name:"Desktop"}).click();
    for (let i=0;i<100 && viewerStops!==2;i++) await new Promise(r=>setTimeout(r,20));
    assert.equal(viewerStops,2,"malformed frame must stop viewer");
    assert.equal(viewerAcks,1,"malformed frame must not be acknowledged");
    await card.locator("canvas").waitFor({state:"detached"});
    wireFrame = makeFrame(32);
    wireFrame[wireFrame.length-1] ^= 1; // authentication tag corruption
    await card.getByRole("button",{name:"Desktop"}).click();
    await card.locator("canvas").waitFor({state:"detached"});
    for (let i=0;i<100 && viewerStops!==3;i++) await new Promise(r=>setTimeout(r,20));
    assert.equal(viewerStops,3,"tampered ciphertext must stop viewer");
    assert.equal(viewerAcks,1,"tampered ciphertext must not be acknowledged");
    assert.equal(thumbnailWrites,1,"invalid media must not overwrite thumbnail");
    await page.unroute("**/api/v1/media/request");
    await page.unroute("**/api/v1/media/status");
    await page.unroute("**/api/v1/media/stop");
    await page.unroute("**/api/v1/devices");
    // Real bundled renderer + encrypted browser session through a synthetic
    // WSS peer; native shell and authoritative server integration are separate.
    terminalFixture = true;
    let platform = "windows", terminalAvailable = true, elevatedAvailable = false, terminalModeMismatch = false;
    await page.route("**/api/v1/devices", async route => {
      const response = await route.fetch();
      const devices = await response.json();
      await route.fulfill({response,json:devices.map(d=>({...d,platform,status:"online",media_available:true,terminal_available:terminalAvailable,elevated_terminal_available:elevatedAvailable}))});
    });
    await page.route("**/api/v1/terminal/request", route => {
      const body = route.request().postDataJSON();
      assert.deepEqual(Object.keys(body), terminalModeMismatch ? ["device","mode"] : ["device"]);
      if (terminalModeMismatch) assert.equal(body.mode,"elevated");
      terminalRequests++;
      terminalSession=Buffer.alloc(32,terminalRequests).toString("base64url");
      return route.fulfill({status:201,json:{session:terminalSession,session_secret:terminalCode}});
    });
    await page.route("**/api/v1/terminal/status", route=>route.fulfill({status:200,json:{state:"attaching",ticket:terminalTicket}}));
    await page.route("**/api/v1/terminal/stop", route=>{terminalStops++;return route.fulfill({status:200,json:{status:"ended"}});});
    const cspViolations=[];
    await page.exposeFunction("reportTerminalCSP", directive=>cspViolations.push(directive));
    await page.addInitScript(()=>document.addEventListener("securitypolicyviolation", event=>window.reportTerminalCSP(event.violatedDirective)));
    await page.reload();
    for (const os of ["windows","linux"]) {
      platform=os;
      terminalInput=""; terminalSizes=[];
      await page.setViewportSize({width:834,height:1194});
      await page.getByRole("button",{name:"Refresh",exact:true}).click();
      await card.getByText(os==="windows"?"Windows · Agent preview":"Linux · Agent preview",{exact:true}).waitFor();
      assert.equal(await page.locator(".xterm").count(),0,"no idle terminal");
      await card.getByRole("button",{name:"Terminal",exact:true}).click();
      const picker = card.getByRole("group",{name:"Terminal mode"});
      assert.equal(await picker.getByRole("button",{name:os==="windows"?"Administrator PowerShell":"Root Bash",exact:true}).isDisabled(),true);
      await picker.getByRole("button",{name:os==="windows"?"PowerShell":"Linux Terminal (Bash)",exact:true}).click();
      const title=(os==="windows"?"PowerShell":"Linux Terminal (Bash)")+" · Mock acceptance device";
      await page.getByRole("heading",{name:title,exact:true}).waitFor();
      await page.getByText("Connected · Encrypted terminal",{exact:true}).waitFor();
      await page.waitForFunction(()=>document.querySelector(".xterm-rows")?.textContent.includes("ALLMY-TERMINAL"));
      assert.equal(await card.getByRole("button",{name:"Desktop",exact:true}).isDisabled(),true);
      assert.equal(await card.getByRole("button",{name:"Terminal",exact:true}).isDisabled(),true);
      assert.equal(await page.locator(".summary-sessions .value").textContent(),"1");
      const requests=terminalRequests, connections=terminalConnections;
      await page.getByRole("button",{name:"Use automatic system theme"}).click();
      await page.emulateMedia({colorScheme:"light"});
      await page.waitForFunction(()=>document.querySelector(".terminal-surface")?.dataset.terminalTheme==="light");
      await page.getByRole("switch",{name:"Switch to dark theme"}).click();
      await page.waitForFunction(()=>document.querySelector(".terminal-surface")?.dataset.terminalTheme==="dark");
      assert.equal(terminalRequests,requests,"theme must not start a new session");
      assert.equal(terminalConnections,connections,"theme must not reconnect");
      await page.locator(".xterm-helper-textarea").focus();
      await page.keyboard.type("hello");
      await page.keyboard.press("Enter");
      for(let i=0;i<100&&!terminalInput.includes("hello\r");i++) await new Promise(r=>setTimeout(r,20));
      assert.ok(terminalInput.includes("hello\r"),"encrypted terminal input");
      await page.setViewportSize({width:390,height:844});
      await page.getByRole("button",{name:"Expand",exact:true}).click();
      assert.equal(await page.locator(".terminal-expanded").count(),1);
      await page.getByRole("button",{name:"Reduce",exact:true}).click();
      for(let i=0;i<100&&terminalSizes.length<2;i++) await new Promise(r=>setTimeout(r,20));
      assert.ok(terminalSizes.length>=2,"encrypted resize");
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"terminal mobile overflow");
      await page.getByRole("button",{name:"Stop terminal",exact:true}).click();
      await page.locator(".xterm").waitFor({state:"detached"});
      for(let i=0;i<100&&terminalStops!==requests;i++) await new Promise(r=>setTimeout(r,20));
      assert.equal(terminalStops,requests,"explicit terminal stop");
      assert.equal(await page.locator(".summary-sessions .value").textContent(),"0");
      assert.equal(await page.evaluate(()=>document.adoptedStyleSheets.length),0,"terminal CSS disposed");
      await page.getByRole("button",{name:"Use automatic system theme"}).click();
    }
    // Explicit capability allows the selection, but a legacy/standard
    // response to an elevated request must never attach or downgrade.
    elevatedAvailable=true;
    terminalModeMismatch=true;
    await page.getByRole("button",{name:"Refresh",exact:true}).click();
    await card.getByRole("button",{name:"Terminal",exact:true}).click();
    const rootChoice = card.getByRole("button",{name:"Root Bash",exact:true});
    // Refresh polling may have closed the picker while capability changed;
    // only an explicit enabled option can issue the request.
    await rootChoice.waitFor();
    const beforeMismatch = terminalConnections, beforeStop = terminalStops;
    await rootChoice.click();
    await page.getByText("Terminal mode mismatch. Session closed.",{exact:true}).waitFor();
    assert.equal(terminalConnections,beforeMismatch,"mismatched mode must not attach");
    for(let i=0;i<100&&terminalStops!==beforeStop+1;i++) await new Promise(r=>setTimeout(r,20));
    assert.equal(terminalStops,beforeStop+1,"mismatched session must stop");
    terminalModeMismatch=false;
    terminalAvailable=false;
    await page.getByRole("button",{name:"Refresh",exact:true}).click();
    await page.waitForFunction(()=>Array.from(document.querySelectorAll(".device button")).some(b=>b.textContent==="Terminal"&&b.disabled));
    assert.deepEqual(cspViolations,[]);
    for(const socket of terminalSockets) socket.destroy();
    await page.unroute("**/api/v1/terminal/request");
    await page.unroute("**/api/v1/terminal/status");
    await page.unroute("**/api/v1/terminal/stop");
    await page.unroute("**/api/v1/devices");
    terminalFixture=false;
    viewerFixture = false;
    await page.reload();
    await page.setViewportSize({width: 390, height: 844});
    await page.emulateMedia({colorScheme: "light"});
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await card.getByText("offline", { exact: true }).waitFor();
    assert.equal(await card.locator("progress").count(), 0);
    assert.equal(await card.getByRole("button", { name: "Desktop" }).isDisabled(), true);
    await card.getByRole("button", { name: "Edit device" }).click();
    await card.getByLabel("Device name", { exact: true }).fill("Renamed acceptance device");
    await card.locator(".icon-option").filter({hasText: "Mini PC"}).click();
    assert.equal(await card.getByRole("radio", { name: "Mini PC", exact: true }).isChecked(), true);
    await card.getByRole("button", { name: "Save changes" }).click();
    card = page.getByRole("article", { name: "Renamed acceptance device", exact: true });
    await card.waitFor();
    await card.locator('.device-icon [data-device-icon="mini-pc"]').waitFor();
    await page.reload();
    await card.waitFor();
    await card.locator('.device-icon [data-device-icon="mini-pc"]').waitFor();
    await card.getByRole("button", { name: "Edit device" }).click();
    await card.getByLabel("Device name", { exact: true }).fill("Unsaved name");
    await card.getByRole("button", { name: "Cancel edit" }).click();
    await card.waitFor();
    await card.getByRole("button", { name: "Revoke device" }).click();
    await card.getByRole("button", { name: "Confirm revoke" }).click();
    await card.getByText("revoked", { exact: true }).waitFor();
    await card.getByRole("button", { name: "Delete device", exact: true }).click();
    await card.getByRole("button", { name: "Cancel", exact: true }).click();
    await card.getByText("revoked", { exact: true }).waitFor();
    await card.getByRole("button", { name: "Delete device", exact: true }).click();
    await card.getByRole("button", { name: "Confirm delete", exact: true }).click();
    await card.waitFor({state: "detached"});
    await page.getByText("No devices enrolled", { exact: true }).waitFor();
    assert.ok(await page.evaluate(() => Object.keys(localStorage).every(key => key === "allmy-theme")));
    await page.getByRole("button", { name: "Sign out" }).click();
    await page.getByRole("heading", { name: "Sign in", exact: true }).waitFor();
    assert.equal(await page.getByRole("article", { name: "Renamed acceptance device" }).count(), 0);
    const status = await page.evaluate(async () => (await fetch("/api/v1/devices")).status);
    assert.equal(status, 401);
    assert.deepEqual(errors, []);
  } finally {
    if (browser) await browser.close();
    if (proxy) {
      for (const socket of upgraded) socket.destroy();
      proxy.closeAllConnections();
      await new Promise(resolve => proxy.close(resolve));
    }
    if (server && server.exitCode === null) {
      const exited = once(server, "exit");
      server.kill("SIGTERM");
      await exited;
    }
    await rm(dir, { recursive: true, force: true });
  }
});
}

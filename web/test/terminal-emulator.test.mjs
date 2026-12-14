import {test} from "node:test";
import assert from "node:assert/strict";
import {createServer} from "node:http";
import {once} from "node:events";
import {readFile} from "node:fs/promises";
import {fileURLToPath} from "node:url";
import {build} from "esbuild";
import {chromium, webkit} from "playwright";
import {terminalCSP} from "../build/terminal-csp.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const fixture = [
  'import {createTerminalEmulator} from "./src/TerminalEmulator";',
  'window.violations = []; window.inputs = []; window.sizes = []; window.failures = 0;',
  'document.addEventListener("securitypolicyviolation", event => window.violations.push(event.violatedDirective));',
  'const emulator = createTerminalEmulator(document.querySelector("#terminal"), "light", {input: text => window.inputs.push(text), resize: (cols, rows) => window.sizes.push([cols, rows]), failure: () => window.failures++});',
  'window.emulator = emulator; emulator.enable();',
  'void emulator.write(new TextEncoder().encode("\\x1b[32mALLMY-PTY\\x1b[0m\\r\\n"));'
].join("\n");

for (const [engine, browserType] of [["Chromium", chromium], ["WebKit", webkit]]) {
  test(engine + ": pinned terminal renderer under strict CSP", {timeout: 45000}, async () => {
    const bundle = await build({
      stdin: {contents: fixture, resolveDir: root, loader: "js"},
      bundle: true, write: false, target: "es2022", plugins: [terminalCSP()],
    });
    const css = await readFile(new URL("../node_modules/@xterm/xterm/css/xterm.css", import.meta.url));
    const server = createServer((req, res) => {
      res.setHeader("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'");
      if (req.url === "/") {
        res.setHeader("Content-Type", "text/html");
        res.end('<!doctype html><meta charset="utf-8"><title>Terminal fixture</title><link rel="stylesheet" href="/style.css"><div id="terminal"></div><script src="/fixture.js" defer></script>');
      } else if (req.url === "/style.css") {
        res.setHeader("Content-Type", "text/css");
        res.end(Buffer.concat([css, Buffer.from("\n#terminal {width:800px;height:400px;}")]));
      } else if (req.url === "/fixture.js") {
        res.setHeader("Content-Type", "text/javascript");
        res.end(bundle.outputFiles[0].contents);
      } else { res.writeHead(404); res.end(); }
    });
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    let browser;
    try {
      browser = await browserType.launch({headless: true});
      const page = await browser.newPage();
      const errors = [];
      page.on("pageerror", error => errors.push(error.message));
      await page.goto("http://127.0.0.1:" + server.address().port);
      await page.waitForFunction(() => window.emulator && document.querySelector(".xterm-rows")?.textContent.includes("ALLMY-PTY"));
      const first = await page.evaluate(() => ({sheets: document.adoptedStyleSheets.length, sizes: window.sizes, failures: window.failures, violations: window.violations}));
      assert.equal(first.sheets, 2);
      assert.ok(first.sizes.length > 0);
      assert.equal(first.failures, 0);
      assert.deepEqual(first.violations, []);
      await page.locator(".xterm-helper-textarea").focus();
      await page.keyboard.type("hello");
      await page.waitForFunction(() => window.inputs.join("").includes("hello"));
      await page.evaluate(() => {
        window.emulator.setTheme("dark");
        document.querySelector("#terminal").style.width = "500px";
      });
      await page.waitForFunction(() => window.sizes.length > 1);
      await page.waitForFunction(() => Array.from(document.adoptedStyleSheets).some(sheet =>
        Array.from(sheet.cssRules).some(rule => rule.cssText.includes("226, 232, 240"))));
      await page.evaluate(() => window.emulator.dispose());
      assert.equal(await page.evaluate(() => document.adoptedStyleSheets.length), 0);
      assert.equal(await page.locator(".xterm").count(), 0);
      assert.deepEqual(await page.evaluate(() => window.violations), []);
      assert.deepEqual(errors, []);
    } finally {
      await browser?.close();
      await new Promise(resolve => server.close(resolve));
    }
  });
}

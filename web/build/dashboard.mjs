import {build} from "esbuild";
import {copyFile} from "node:fs/promises";
import {terminalCSP} from "./terminal-csp.mjs";

await build({
  entryPoints: ["src/main.tsx"], bundle: true, minify: true, target: "es2022",
  outfile: "../internal/core/static/app.js", legalComments: "eof", plugins: [terminalCSP()],
});
await copyFile("node_modules/@xterm/xterm/css/xterm.css", "../internal/core/static/terminal.css");

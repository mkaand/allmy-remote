import {Terminal} from "@xterm/xterm";
import {FitAddon} from "@xterm/addon-fit";
import {terminalPalette, type TerminalTheme} from "./TerminalPresentation";

export type EmulatorCallbacks = {
  input: (text: string) => void;
  resize: (columns: number, rows: number) => void;
  failure: () => void;
};

export function createTerminalEmulator(host: HTMLElement, theme: TerminalTheme, callbacks: EmulatorCallbacks) {
  const terminal = new Terminal({
    cols: 80, rows: 24, scrollback: 1000, cursorBlink: false,
    fontFamily: "ui-monospace, SFMono-Regular, Consolas, Liberation Mono, monospace",
    fontSize: 14, theme: terminalPalette(theme), disableStdin: true,
    allowProposedApi: false, convertEol: false,
    linkHandler: {activate: () => {}},
  });
  const fit = new FitAddon();
  let disposed = false, ready = false;
  // Never let remote output change application title, activate links or
  // write clipboard data. No link/image add-ons or persistent history.
  const handlers = [0, 1, 2, 8, 52].map(id =>
    terminal.parser.registerOscHandler(id, () => true));
  terminal.loadAddon(fit);
  try { terminal.open(host); }
  catch (error) { terminal.dispose(); throw error; }
  const input = terminal.onData(value => { if (ready && !disposed) callbacks.input(value); });
  const resized = terminal.onResize(({cols, rows}) => {
    if (ready && !disposed) callbacks.resize(cols, rows);
  });
  function fitNow() {
    if (disposed) return;
    try {
      const dims = fit.proposeDimensions();
      if (dims && Number.isFinite(dims.cols) && Number.isFinite(dims.rows) &&
          host.clientWidth > 0 && host.clientHeight > 0)
        terminal.resize(Math.max(2, Math.min(500, dims.cols)), Math.max(1, Math.min(250, dims.rows)));
    } catch { callbacks.failure(); }
  }
  const observer = new ResizeObserver(fitNow);
  observer.observe(host);
  fitNow();
  return {
    setTheme(next: TerminalTheme) {
      if (!disposed) terminal.options.theme = terminalPalette(next);
    },
    enable() {
      if (disposed || ready) return;
      fitNow();
      ready = true;
      terminal.options.disableStdin = false;
      callbacks.resize(terminal.cols, terminal.rows);
      terminal.focus();
    },
    write(data: Uint8Array<ArrayBuffer>): Promise<void> {
      if (disposed) return Promise.reject(Error("Terminal disposed"));
      return new Promise(resolve => terminal.write(data, resolve));
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      ready = false;
      observer.disconnect();
      input.dispose();
      resized.dispose();
      for (const handler of handlers) handler.dispose();
      terminal.dispose();
      host.replaceChildren();
    },
  };
}

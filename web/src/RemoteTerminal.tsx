import {useEffect, useRef, useState} from "react";
import {useThemeAdapter} from "./theme";
import {TerminalChrome} from "./TerminalChrome";
import {createTerminalEmulator} from "./TerminalEmulator";
import {startTerminalSession} from "./TerminalSession";
import type {TerminalPlatform} from "./TerminalPresentation";

export function RemoteTerminal({device, name, platform, onEnd}: {
  device: string; name: string; platform: TerminalPlatform; onEnd: (reason: string) => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const emulatorRef = useRef<ReturnType<typeof createTerminalEmulator> | null>(null);
  const sessionRef = useRef<ReturnType<typeof startTerminalSession> | null>(null);
  const {resolved} = useThemeAdapter();
  const themeRef = useRef(resolved);
  const [status, setStatus] = useState("Preparing terminal…");

  useEffect(() => {
    themeRef.current = resolved;
    try { emulatorRef.current?.setTheme(resolved); }
    catch { sessionRef.current?.stop("Terminal theme update failed."); }
  }, [resolved]);

  useEffect(() => {
    const target = host.current;
    if (!target) { onEnd("Terminal surface unavailable."); return; }
    let emulator: ReturnType<typeof createTerminalEmulator> | undefined;
    let session: ReturnType<typeof startTerminalSession> | undefined;
    let live = true, failed = false;
    try {
      emulator = createTerminalEmulator(target, themeRef.current, {
        input: text => session?.input(text),
        resize: (cols, rows) => session?.resize(cols, rows),
        failure: () => {
          failed = true;
          if (live) session?.stop("Terminal renderer failed.");
        },
      });
      if (failed) throw Error();
      emulatorRef.current = emulator;
      target.scrollIntoView({block: "nearest"});
      session = startTerminalSession(device, {
        status: text => { if (live) setStatus(text); },
        ready: () => { if (live) emulator?.enable(); },
        output: data => live && emulator ? emulator.write(data) : Promise.reject(Error()),
        end: reason => { if (live) onEnd(reason); },
      });
      sessionRef.current = session;
    } catch {
      session?.dispose();
      emulator?.dispose();
      emulatorRef.current = null;
      sessionRef.current = null;
      onEnd("Terminal renderer unavailable.");
    }
    return () => {
      live = false;
      sessionRef.current = null;
      emulatorRef.current = null;
      session?.dispose();
      emulator?.dispose();
    };
  }, [device, onEnd]);

  return <TerminalChrome platform={platform} name={name} status={status}
    onStop={() => sessionRef.current ? sessionRef.current.stop() : onEnd("Terminal stopped.")}>
    {() => <div className="terminal-host" ref={host} aria-label="Interactive terminal output" />}
  </TerminalChrome>;
}

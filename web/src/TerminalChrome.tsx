import {useState, type ReactNode} from "react";
import {useThemeAdapter} from "./theme";
import type {TerminalMode} from "./TerminalCrypto";
import {terminalTitle, terminalPalette, type TerminalPlatform} from "./TerminalPresentation";

// The renderer is supplied by the separately reviewed terminal emulator
// integration. Theme updates only alter presentation, never session identity.
export function TerminalChrome({platform, name, status, onStop, children, mode = "standard"}: {
  platform: TerminalPlatform; name: string; status: string; onStop: () => void; mode?: TerminalMode;
  children: (palette: ReturnType<typeof terminalPalette>) => ReactNode;
}) {
  const {resolved} = useThemeAdapter();
  const [expanded, setExpanded] = useState(false);
  const title = terminalTitle(platform, name, mode);
  return <section className={"terminal-panel panel" + (expanded ? " terminal-expanded" : "")} aria-label={title}>
    <div className="terminal-heading">
      <h2>{title}</h2>
      <div className="actions">
        <button type="button" onClick={() => setExpanded(value => !value)}>{expanded ? "Reduce" : "Expand"}</button>
        <button type="button" className="danger" onClick={onStop}>Stop terminal</button>
      </div>
    </div>
    {mode === "elevated" && <p className="terminal-privilege">Elevated privileges · Changes may affect the entire device.</p>}
    <p role="status" className="small">{status}</p>
    <div className="terminal-surface" data-terminal-theme={resolved}>{children(terminalPalette(resolved))}</div>
  </section>;
}

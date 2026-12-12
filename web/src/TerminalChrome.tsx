import {useState, type ReactNode} from "react";
import {useThemeAdapter} from "./theme";
import {terminalTitle, terminalPalette, type TerminalPlatform} from "./TerminalPresentation";

// The renderer is supplied by the separately reviewed terminal emulator
// integration. Theme updates only alter presentation, never session identity.
export function TerminalChrome({platform, name, status, onStop, children}: {
  platform: TerminalPlatform; name: string; status: string; onStop: () => void;
  children: (palette: ReturnType<typeof terminalPalette>) => ReactNode;
}) {
  const {resolved} = useThemeAdapter();
  const [expanded, setExpanded] = useState(false);
  const title = terminalTitle(platform, name);
  return <section className={"terminal-panel panel" + (expanded ? " terminal-expanded" : "")} aria-label={title}>
    <div className="terminal-heading">
      <h2>{title}</h2>
      <div className="actions">
        <button type="button" onClick={() => setExpanded(value => !value)}>{expanded ? "Reduce" : "Expand"}</button>
        <button type="button" className="danger" onClick={onStop}>Stop terminal</button>
      </div>
    </div>
    <p role="status" className="small">{status}</p>
    <div className="terminal-surface" data-terminal-theme={resolved}>{children(terminalPalette(resolved))}</div>
  </section>;
}

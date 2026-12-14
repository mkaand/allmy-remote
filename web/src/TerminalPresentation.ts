// Shell labels come from the authenticated device platform, not from remote
// OSC title sequences or shell output. Theme is the existing Dashboard theme.
import type {TerminalMode} from "./TerminalCrypto";

export type TerminalPlatform = "windows" | "linux";
export type TerminalTheme = "light" | "dark";

export function terminalShell(platform: TerminalPlatform, mode: TerminalMode = "standard"): string {
  if (mode === "elevated") return platform === "windows" ? "Administrator PowerShell" : "Root Bash";
  return platform === "windows" ? "PowerShell" : "Linux Terminal (Bash)";
}

export function terminalTitle(platform: TerminalPlatform, name: string, mode: TerminalMode = "standard"): string {
  return terminalShell(platform, mode) + " · " + name;
}

export function terminalPalette(theme: TerminalTheme) {
  if (theme === "dark") return {
    background: "#10151e", foreground: "#e2e8f0", cursor: "#60a5fa", cursorAccent: "#10151e",
    selectionBackground: "#334155", black: "#172334", red: "#f87171", green: "#4ade80",
    yellow: "#fbbf24", blue: "#60a5fa", magenta: "#c084fc", cyan: "#67e8f9", white: "#e2e8f0",
    brightBlack: "#94a3b8", brightRed: "#fca5a5", brightGreen: "#86efac", brightYellow: "#fde68a",
    brightBlue: "#93c5fd", brightMagenta: "#e9d5ff", brightCyan: "#a5f3fc", brightWhite: "#f8fafc",
  };
  return {
    background: "#ffffff", foreground: "#172334", cursor: "#1d4ed8", cursorAccent: "#ffffff",
    selectionBackground: "#dbeafe", black: "#172334", red: "#b91c1c", green: "#166534",
    yellow: "#92400e", blue: "#1d4ed8", magenta: "#7e22ce", cyan: "#0e7490", white: "#475569",
    brightBlack: "#64748b", brightRed: "#dc2626", brightGreen: "#15803d", brightYellow: "#a16207",
    brightBlue: "#2563eb", brightMagenta: "#9333ea", brightCyan: "#0f766e", brightWhite: "#334155",
  };
}

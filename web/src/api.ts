import type {TerminalMode} from "./TerminalCrypto";

export type Device = {
  id: string;
  name: string;
  platform: "mock" | "windows" | "linux";
  icon: string;
  status: "online" | "offline" | "revoked";
  last_seen: number | null;
  metrics?: {cpu_percent?: number; ram_percent?: number; disk_percent?: number};
  internal_ip_available?: boolean;
  external_ip_available?: boolean;
  media_available?: boolean;
  terminal_available?: boolean;
  elevated_terminal_available?: boolean;
  thumbnail_at?: number;
};

export type Grant = { grant: string; expires_at: number };

export class APIError extends Error {
  constructor(readonly status: number) {
    super(status === 401 ? "Sign in required or invalid credentials." :
      status === 429 ? "Too many attempts. Try again shortly." :
      status === 409 ? "Request conflicts with the current limit." :
      status === 403 ? "Request not permitted." : "Request failed. Try again.");
  }
}

async function request<T>(path: string, method = "GET", body?: unknown, signal?: AbortSignal): Promise<T> {
  const response = await fetch("/api/v1" + path, {
    method,
    credentials: "same-origin",
    cache: "no-store",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (!response.ok) throw new APIError(response.status);
  return await response.json() as T;
}

export const api = {
  version: (signal?: AbortSignal) => request<{version: string}>("/version", "GET", undefined, signal),
  mediaRequest: (device: string, signal: AbortSignal) => request<{session: string; session_secret: string}>("/media/request", "POST", {device, secure: true}, signal),
  mediaStatus: (session: string, signal: AbortSignal) => request<{state: string; ticket?: string}>("/media/status", "POST", {session}, signal),
  saveThumbnail: async (device: string, blob: Blob) => {
    const response = await fetch("/api/v1/devices/" + encodeURIComponent(device) + "/thumbnail", {
      method: "POST", credentials: "same-origin", cache: "no-store",
      headers: {"Content-Type": "image/jpeg"}, body: blob, signal: AbortSignal.timeout(3000),
    });
    if (!response.ok) throw new APIError(response.status);
    return await response.json() as {thumbnail_at: number};
  },
  mediaStop: (session: string) => request<{status: string}>("/media/stop", "POST", {session}, AbortSignal.timeout(3000)),
  terminalRequest: (device: string, signal: AbortSignal, mode: TerminalMode = "standard") => request<{session: string; session_secret: string; mode?: TerminalMode}>("/terminal/request", "POST", mode === "elevated" ? {device, mode} : {device}, signal),
  terminalStatus: (session: string, signal: AbortSignal) => request<{state: string; ticket?: string}>("/terminal/status", "POST", {session}, signal),
  terminalStop: (session: string) => request<{status: string}>("/terminal/stop", "POST", {session}, AbortSignal.timeout(3000)),
  session: (signal?: AbortSignal) => request<{status: string}>("/session", "GET", undefined, signal),
  login: (password: string) => request<{status: string}>("/session/login", "POST", {username: "admin", password}),
  logout: () => request<{status: string}>("/session/logout", "POST"),
  devices: (signal?: AbortSignal) => request<Device[]>("/devices", "GET", undefined, signal),
  revealIP: (id: string, kind: "internal" | "external", signal?: AbortSignal) => request<{ip: string}>("/devices/" + encodeURIComponent(id) + "/ip", "POST", {kind}, signal),
  grant: (name: string) => request<Grant>("/enrollment/grants", "POST", {name}),
  revoke: (id: string) => request<{status: string}>("/devices/" + encodeURIComponent(id) + "/revoke", "POST"),
  editDevice: (id: string, name: string, icon: string) => request<{status: string}>("/devices/" + encodeURIComponent(id), "PATCH", {name, icon}),
  deleteDevice: (id: string) => request<{status: string}>("/devices/" + encodeURIComponent(id), "DELETE"),
};

export function message(error: unknown): string {
  return error instanceof APIError ? error.message : "Connection unavailable. Try again.";
}

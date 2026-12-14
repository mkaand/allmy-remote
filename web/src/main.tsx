import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import { api, APIError, message, type Device, type Grant } from "./api";
import { AllMyThemeControls } from "./AllMyThemeControls";
import { useThemeAdapter } from "./theme";
import { DeviceIcon, iconOptions } from "./DeviceIcon";
import { RemoteViewer } from "./RemoteViewer";
import { RemoteTerminal } from "./RemoteTerminal";
import {terminalShell} from "./TerminalPresentation";
import type {TerminalMode} from "./TerminalCrypto";

type SessionState = "checking" | "signed-out" | "signed-in" | "unavailable";

function Login({ onLogin }: {onLogin: () => void}) {
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await api.login(password);
      setPassword("");
      onLogin();
    } catch (error) {
      setPassword("");
      setError(message(error));
    } finally {
      setBusy(false);
    }
  }
  return <section className="panel login" aria-labelledby="login-title">
    <p className="eyebrow">OPERATOR ACCESS</p>
    <h2 id="login-title">Sign in</h2>
    <p>Use the administrator account initialized on this server.</p>
    <form onSubmit={submit}>
      <label htmlFor="username">Username</label>
      <input id="username" autoComplete="username" value="admin" readOnly />
      <label htmlFor="password">Password</label>
      <input id="password" type="password" autoComplete="current-password" required
        maxLength={256} value={password} onChange={e => setPassword(e.target.value)} />
      {error && <p className="error" role="alert">{error}</p>}
      <button className="primary" type="submit" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</button>
    </form>
  </section>;
}

function IPField({id, kind, available}: {id: string; kind: "internal" | "external"; available: boolean}) {
  const [value, setValue] = useState("");
  const [pending, setPending] = useState(false);
  const abort = useRef<AbortController | null>(null);
  useEffect(() => {
    setValue("");
    setPending(false);
    return () => abort.current?.abort();
  }, [id, kind, available]);
  async function reveal() {
    if (value) { setValue(""); return; }
    if (!available || pending) return;
    const controller = new AbortController();
    abort.current = controller;
    setPending(true);
    try {
      const result = await api.revealIP(id, kind, controller.signal);
      if (!controller.signal.aborted) setValue(result.ip);
    } catch { /* Unavailable or expired: remain masked. */ }
    finally { if (!controller.signal.aborted) setPending(false); }
  }
  return <div className="ip-field"><span>{kind === "internal" ? "Internal IP" : "External IP"}</span>
    <code>{available ? value || "••••••••" : "—"}</code>
    <button type="button" disabled={!available || pending} aria-label={(value ? "Hide " : "Reveal ") + kind + " IP"} onClick={() => void reveal()}>
      <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.7" aria-hidden="true"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/>{value && <path d="M3 3l18 18"/>}</svg>
    </button>
    {available && value && <button type="button" onClick={() => void navigator.clipboard.writeText(value).catch(() => {})}>Copy</button>}
  </div>;
}

function Metric({label, value, kind}: {label: string; value?: number; kind: "cpu" | "ram" | "disk"}) {
  const known = typeof value === "number" && Number.isFinite(value) && value >= 0 && value <= 100;
  return <div className={"metric metric-" + kind}>
    <dt>{label}</dt><dd>{known ? value + "%" : "—"}</dd>
    {known ? <progress className="metric-bar" max={100} value={value} aria-label={label + " utilization"} />
      : <span className="metric-bar metric-unavailable" aria-hidden="true" />}
  </div>;
}

function terminalAllowed(device: Device, mode: TerminalMode): boolean {
  return device.status === "online" && (device.platform === "windows" || device.platform === "linux") &&
    device.terminal_available === true && (mode === "standard" || device.elevated_terminal_available === true);
}

function DeviceCard({ device, onRevoke, onDelete, onEdit, busy, revealEpoch, viewing, viewBusy, onView, onEnd, onTerminal }: {device: Device; onRevoke: (id: string) => void; onDelete: (id: string) => void; onEdit: (id: string, name: string, icon: string) => Promise<boolean>; busy: boolean; revealEpoch: number; viewing: boolean; viewBusy: boolean; onView: (id: string) => void; onEnd: () => void; onTerminal: (id: string, mode: TerminalMode) => void}) {
  const [terminalMenu, setTerminalMenu] = useState(false);
  const standardAllowed = terminalAllowed(device, "standard");
  const elevatedAllowed = terminalAllowed(device, "elevated");
  useEffect(() => {
    if (busy || viewBusy || !standardAllowed) setTerminalMenu(false);
  }, [busy, viewBusy, standardAllowed]);
  const [confirm, setConfirm] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draftName, setDraftName] = useState(device.name);
  const [draftIcon, setDraftIcon] = useState(device.icon);
  const [savedThumbnail, setSavedThumbnail] = useState(0);
  const thumbnailAt = Math.max(device.thumbnail_at ?? 0, savedThumbnail);
  const [failedThumbnail, setFailedThumbnail] = useState(0);
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || device.status === "revoked") return;
    if (await onEdit(device.id, draftName.trim(), draftIcon)) setEditing(false);
  }
  const lastSeen = device.last_seen === null ? "Never" : new Date(device.last_seen * 1000).toLocaleString();
  const activeView = viewing && device.status === "online" && !!device.media_available;
  return <article className="panel device" aria-label={device.name}>
    <div className="device-head">
      <div className="device-icon"><DeviceIcon value={device.icon} platform={device.platform} /></div>
      <div className="device-name"><h3>{device.name}</h3><p>{device.platform === "windows" ? "Windows · Agent preview" : device.platform === "linux" ? "Linux · Agent preview" : "Mock device · Preview"}</p></div>
      <span className={"status " + device.status}><span aria-hidden="true" className="dot" />{device.status}</span>
    </div>
    <p className="last-seen">Last seen: {lastSeen}</p>
    <div className="device-body">
      <div className={"device-overview" + (activeView ? " has-live-view" : "") + (device.status === "revoked" ? " revoked-overview" : "")}>
        <div className="device-visual">
          {activeView ? <RemoteViewer device={device.id} onEnd={onEnd} onThumbnail={setSavedThumbnail} /> : device.status !== "revoked" && thumbnailAt > 0 && failedThumbnail !== thumbnailAt ? <div className="last-desktop"><img key={thumbnailAt} src={"/api/v1/devices/" + encodeURIComponent(device.id) + "/thumbnail"} alt="Last desktop thumbnail" onError={() => setFailedThumbnail(thumbnailAt)} /><span>Last view · {new Date(thumbnailAt).toLocaleString()}</span></div> : <div className="desktop-placeholder" aria-label="No active desktop preview"><DeviceIcon value={device.icon} platform={device.platform} /><span>{device.status === "online" ? "No active view session" : "Desktop unavailable"}</span></div>}
        </div>
        {device.status !== "revoked" && <dl className="metrics" aria-label="Host utilization; Disk is the system drive">
          <Metric label="CPU" kind="cpu" value={device.status === "online" ? device.metrics?.cpu_percent : undefined} />
          <Metric label="RAM" kind="ram" value={device.status === "online" ? device.metrics?.ram_percent : undefined} />
          <Metric label="Disk" kind="disk" value={device.status === "online" ? device.metrics?.disk_percent : undefined} />
        </dl>}
      </div>
      <div className="device-details">
        {device.status !== "revoked" && <>
        <div className="device-ips" key={revealEpoch}><IPField id={device.id} kind="internal" available={device.status === "online" && !!device.internal_ip_available}/><IPField id={device.id} kind="external" available={device.status === "online" && !!device.external_ip_available}/></div>
        <div className="actions">
          <button disabled={busy || viewBusy || device.status !== "online" || !device.media_available} title="Authorized view-only session" onClick={() => onView(device.id)}>Desktop</button><button disabled title="Planned">Files</button>
          <button disabled={busy || viewBusy || !standardAllowed} title={standardAllowed ? "Choose terminal mode" : "Enable Remote Terminal in the local agent"} aria-expanded={terminalMenu && standardAllowed && !viewBusy && !busy} onClick={() => setTerminalMenu(open => !open)}>Terminal</button>
        </div>
        {terminalMenu && standardAllowed && !busy && !viewBusy && device.platform !== "mock" && <div className="terminal-mode-picker" role="group" aria-label="Terminal mode">
          <button type="button" onClick={() => {setTerminalMenu(false); onTerminal(device.id, "standard");}}>{terminalShell(device.platform)}</button>
          <button type="button" className="danger" disabled={!elevatedAllowed} onClick={() => {setTerminalMenu(false); onTerminal(device.id, "elevated");}}>{terminalShell(device.platform, "elevated")}</button>
          <p className="small">{elevatedAllowed ? "Elevated mode uses administrator or root privileges." : "Elevated Terminal unavailable. Local authorization and a verified helper connection are required."}</p>
        </div>}
        </>}
        {device.status !== "revoked" && (editing ?
          <form className="device-editor" onSubmit={save}>
            <label>Device name<input required maxLength={96} value={draftName} onChange={e => setDraftName(e.target.value)} disabled={busy} /></label>
            <fieldset disabled={busy}><legend>Device icon</legend>
              <div className="icon-options">{iconOptions.map(([value, label]) =>
                <label className="icon-option" key={value}>
                  <input type="radio" name={"icon-" + device.id} value={value} checked={draftIcon === value} onChange={() => setDraftIcon(value)} />
                  <DeviceIcon value={value} platform={device.platform} /><span>{label}</span>
                </label>
              )}</div>
            </fieldset>
            <div className="actions"><button className="primary" type="submit" disabled={busy || !draftName.trim() || new TextEncoder().encode(draftName.trim()).length > 96}>Save changes</button>
              <button type="button" disabled={busy} onClick={() => setEditing(false)}>Cancel edit</button></div>
          </form> :
          <button className="quiet" disabled={busy || confirm} onClick={() => { setDraftName(device.name); setDraftIcon(device.icon); setEditing(true); }}>Edit device</button>)}
        {device.status !== "revoked" ? (confirm ?
          <div className="confirm"><p>Revoke this device and disconnect it?</p>
            <button className="danger" disabled={busy} onClick={() => { setConfirm(false); onRevoke(device.id); }}>Confirm revoke</button>
            <button disabled={busy} onClick={() => setConfirm(false)}>Cancel</button></div> :
          <button className="quiet" disabled={busy || editing} onClick={() => setConfirm(true)}>Revoke device</button>) : confirmDelete ?
          <div className="confirm"><p>Permanently delete this revoked device? Its old credential will remain unusable.</p>
            <button className="danger" disabled={busy} onClick={() => { setConfirmDelete(false); onDelete(device.id); }}>Confirm delete</button>
            <button disabled={busy} onClick={() => setConfirmDelete(false)}>Cancel</button></div> :
          <button className="danger" disabled={busy} onClick={() => setConfirmDelete(true)}>Delete device</button>}
      </div>
    </div>
  </article>;
}

function Dashboard({ onUnauthorized, initialDevices }: {onUnauthorized: () => void; initialDevices: Device[] | null}) {
  const [devices, setDevices] = useState<Device[] | null>(initialDevices);
  const [interactive, setInteractive] = useState<{id: string; kind: "desktop"} | {id: string; kind: "terminal"; mode: TerminalMode} | null>(null);
  const [terminalNotice, setTerminalNotice] = useState("");
  const viewing = interactive?.kind === "desktop" ? interactive.id : null;
  const endView = useCallback(() => setInteractive(current => current?.kind === "desktop" ? null : current), []);
  const viewDevice = useCallback((id: string) => setInteractive(current => current ?? {id, kind: "desktop"}), []);
  const openTerminal = useCallback((id: string, mode: TerminalMode) => {
    setTerminalNotice("");
    setInteractive(current => current ?? {id, kind: "terminal", mode});
  }, []);
  const endTerminal = useCallback((reason: string) => {
    setTerminalNotice(reason);
    setInteractive(current => current?.kind === "terminal" ? null : current);
  }, []);
  const endInteractive = useCallback(() => setInteractive(null), []);
  const [revealEpoch, setRevealEpoch] = useState(0);
  const [error, setError] = useState("");
  const [name, setName] = useState("");
  const [enrollInfo, setEnrollInfo] = useState(false);
  const [grant, setGrant] = useState<Grant | null>(null);
  const [copyStatus, setCopyStatus] = useState("");
  const [busy, setBusy] = useState(false);
  const [seconds, setSeconds] = useState(0);
  const abort = useRef<AbortController | null>(null);
  const alive = useRef(false);

  const handleError = useCallback((err: unknown) => {
    if (!alive.current || (err instanceof DOMException && err.name === "AbortError")) return;
    if (err instanceof APIError && err.status === 401) {
      onUnauthorized();
      return;
    }
    setError(message(err));
  }, [onUnauthorized]);

  const refresh = useCallback(async () => {
    if (!alive.current) return;
    abort.current?.abort();
    const controller = new AbortController();
    abort.current = controller;
    try {
      const result = await api.devices(controller.signal);
      if (alive.current && !controller.signal.aborted) {
        setDevices(previous => JSON.stringify(previous) === JSON.stringify(result) ? previous : result);
        setInteractive(current => current && result.some(d => d.id === current.id && d.status === "online" && (current.kind === "desktop" ? d.media_available : terminalAllowed(d, current.mode))) ? current : null);
        setError("");
      }
    } catch (err) {
      if (!controller.signal.aborted) handleError(err);
    } finally {
      if (abort.current === controller) abort.current = null;
    }
  }, [handleError]);

  useEffect(() => {
    alive.current = true;
    if (initialDevices === null) void refresh();
    const tick = window.setInterval(() => {
      if (document.visibilityState === "visible" && !abort.current) void refresh();
    }, 10000);
    const visible = () => {
      if (document.visibilityState === "visible" && !abort.current) void refresh();
      else if (document.visibilityState !== "visible") endInteractive();
    };
    document.addEventListener("visibilitychange", visible);
    return () => {
      alive.current = false;
      window.clearInterval(tick);
      document.removeEventListener("visibilitychange", visible);
      abort.current?.abort();
    };
  }, [refresh, initialDevices, endInteractive]);

  useEffect(() => {
    if (!grant) return;
    const update = () => {
      const left = Math.max(0, Math.ceil(grant.expires_at - Date.now() / 1000));
      setSeconds(left);
      if (!left) { setGrant(null); setCopyStatus(""); }
    };
    update();
    const timer = window.setInterval(update, 1000);
    return () => window.clearInterval(timer);
  }, [grant]);

  async function enroll(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError("");
    setGrant(null);
    setCopyStatus("");
    try {
      const value = await api.grant(name.trim());
      if (alive.current) {
        setSeconds(Math.max(0, Math.ceil(value.expires_at - Date.now() / 1000)));
        setGrant(value);
        setName("");
      }
    } catch (err) { handleError(err); }
    finally { if (alive.current) setBusy(false); }
  }

  async function revoke(id: string) {
    if (busy) return;
    setBusy(true);
    try {
      await api.revoke(id);
      await refresh();
    } catch (err) { handleError(err); }
    finally { if (alive.current) setBusy(false); }
  }

  async function deleteDevice(id: string) {
    if (busy) return;
    setBusy(true);
    try {
      await api.deleteDevice(id);
      await refresh();
    } catch (err) { handleError(err); }
    finally { if (alive.current) setBusy(false); }
  }

  async function editDevice(id: string, name: string, icon: string) {
    if (busy) return false;
    setBusy(true);
    try {
      await api.editDevice(id, name, icon);
      await refresh();
      return true;
    } catch (err) { handleError(err); return false; }
    finally { if (alive.current) setBusy(false); }
  }

  async function copy() {
    if (!grant || grant.expires_at <= Date.now() / 1000) return;
    try {
      await navigator.clipboard.writeText(grant.grant);
      setCopyStatus("Copied.");
    } catch { setCopyStatus("Select the code and copy it manually."); }
  }

  const terminalMode = interactive?.kind === "terminal" ? interactive.mode : "standard";
  const terminalDevice = interactive?.kind === "terminal" ? devices?.find(d => d.id === interactive.id && terminalAllowed(d, terminalMode)) : undefined;
  const enrolled = devices?.filter(d => d.status !== "revoked");
  const online = enrolled?.filter(d => d.status === "online").length;
  return <>
    <section className="summary" aria-label="Overview">
      <article className="panel summary-devices" aria-label="Enrolled devices"><h2>Devices</h2><p className="value">{enrolled?.length ?? "—"}</p></article>
      <article className="panel summary-online" aria-label="Online devices"><h2>Online</h2><p className="value">{online ?? "—"}</p></article>
      <article className="panel summary-sessions" aria-label="Requested or active view sessions"><h2>Sessions</h2><p className="value">{interactive ? "1" : "0"}</p></article>
    </section>
    <section className="panel enrollment" aria-labelledby="enroll-title">
      <div className="enrollment-heading">
        <h2 id="enroll-title">Enroll a device</h2>
        <button type="button" className="enrollment-info" aria-label="Enrollment information"
          aria-expanded={enrollInfo} aria-controls="enroll-info" onClick={() => setEnrollInfo(value => !value)}>
          <span aria-hidden="true">i</span>
        </button>
      </div>
      <p id="enroll-info" hidden={!enrollInfo}>Generate a single-use grant for an authorized agent or mock client. Valid for five minutes.</p>
      <form onSubmit={enroll}>
        <label className="sr-only" htmlFor="device-name">Device name</label>
        <div className="form-row enroll-row"><input id="device-name" required maxLength={96} value={name}
          onChange={e => setName(e.target.value)} placeholder="Device name" />
          <button className="primary" type="submit" disabled={busy || !name.trim()}>Add</button></div>
      </form>
      {grant && seconds > 0 && <div className="grant">
        <label htmlFor="grant-code">Enrollment grant</label>
        <div className="form-row"><input id="grant-code" readOnly spellCheck={false} autoComplete="off"
          value={grant.grant} onFocus={e => e.target.select()} /><button onClick={() => void copy()}>Copy</button></div>
        <p className="small">Expires in {seconds}s. Enter only in your authorized local agent or test client.</p>
        <p className="small" role="status">{copyStatus}</p>
        <button className="quiet" onClick={() => { setGrant(null); setCopyStatus(""); }}>Hide grant</button>
      </div>}
    </section>
    <section aria-labelledby="devices-title">
      <div className="section-head devices-heading"><h2 id="devices-title">Devices</h2>
        <button className="primary" title="Auto-refreshes every 10 seconds while visible" onClick={() => { setRevealEpoch(n => n + 1); void refresh(); }}>Refresh</button></div>
      {error && <p className="error panel" role="alert">{error}{devices !== null ? " Displayed data may be stale." : ""}</p>}
      {terminalNotice && <p className="panel small" role="status">{terminalNotice}</p>}
      {terminalDevice && terminalDevice.platform !== "mock" && <RemoteTerminal key={terminalDevice.id + ":" + terminalMode} device={terminalDevice.id} name={terminalDevice.name} platform={terminalDevice.platform} mode={terminalMode} onEnd={endTerminal} />}
      {devices === null ? <p role="status">Loading devices…</p> : devices.length === 0 ?
        <div className="panel empty"><h3>No devices enrolled</h3><p>Generate a grant to connect an authorized agent.</p></div> :
        <div className="device-grid">{devices.map(d => <DeviceCard key={d.id} device={d} onRevoke={revoke} onDelete={deleteDevice} onEdit={editDevice} busy={busy} revealEpoch={revealEpoch} viewing={viewing === d.id} viewBusy={interactive !== null} onView={viewDevice} onEnd={endView} onTerminal={openTerminal} />)}</div>}
    </section>
    <section className="panel clipboard"><h2>Universal clipboard</h2><p>Planned · Not enabled. No clipboard data is collected.</p></section>
  </>;
}

function App() {
  const theme = useThemeAdapter();
  const [state, setState] = useState<SessionState>("checking");
  const [serverVersion, setServerVersion] = useState("Checking version…");
  const [initialDevices, setInitialDevices] = useState<Device[] | null>(null);
  const [logoutError, setLogoutError] = useState("");
  const [loggingOut, setLoggingOut] = useState(false);
  const unauthorized = useCallback(() => { setInitialDevices(null); setState("signed-out"); }, []);
  const signedIn = useCallback(() => { setInitialDevices(null); setState("signed-in"); }, []);
  const checkSession = useCallback(async (signal?: AbortSignal) => {
    setState("checking");
    try {
      const devices = await api.devices(signal);
      if (!signal?.aborted) { setInitialDevices(devices); setState("signed-in"); }
    } catch (err) {
      if (signal?.aborted) return;
      setState(err instanceof APIError && err.status === 401 ? "signed-out" : "unavailable");
    }
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    void checkSession(controller.signal);
    return () => controller.abort();
  }, [checkSession]);
  useEffect(() => {
    const controller = new AbortController();
    void api.version(controller.signal).then(({version}) => {
      if (controller.signal.aborted) return;
      setServerVersion(/^(?:0\.2\.[1-9]\d*|\d+\.\d+\.\d+-preview\.[1-9]\d*)$/.test(version)
        ? "v" + version : version === "development" ? "Development build" : "Version unavailable");
    }).catch(() => {
      if (!controller.signal.aborted) setServerVersion("Version unavailable");
    });
    return () => controller.abort();
  }, []);
  async function logout() {
    setLoggingOut(true);
    setLogoutError("");
    try {
      await api.logout();
      unauthorized();
    } catch (err) {
      if (err instanceof APIError && err.status === 401) unauthorized();
      else setLogoutError(message(err));
    } finally { setLoggingOut(false); }
  }
  return <main className="shell">
    <header className="topbar"><div className="brand">
      <img className="brand-logo" src={theme.resolved === "dark" ? "/logo-dark.png" : "/logo.png"} alt="AllMy Remote" width={480} height={78} />
      <p className="small brand-tagline">One platform. All your devices.</p>
    </div><div className="header-actions"><AllMyThemeControls adapter={theme} />
      {state === "signed-in" && <button onClick={() => void logout()} disabled={loggingOut}>Sign out</button>}</div></header>
    <div className="preview" role="note"><strong>Development preview</strong><span>Authorized development testing only · No remote control · Not production-ready</span></div>
    <div className="page-title"><h1>{state === "signed-in" ? "Dashboard" : "Welcome to AllMy Remote"}</h1>
      <p>{state === "signed-in" ? "Manage your authorized devices in one place." : "Secure operator access to your development workspace."}</p></div>
    {logoutError && state === "signed-in" && <p role="alert" className="error">{logoutError}</p>}
    {state === "checking" && <p role="status">Checking session…</p>}
    {state === "unavailable" && <section className="panel"><p role="alert">Server unavailable.</p><button onClick={() => void checkSession()}>Retry</button></section>}
    {state === "signed-out" && <Login onLogin={signedIn} />}
    {state === "signed-in" && <Dashboard onUnauthorized={unauthorized} initialDevices={initialDevices} />}
    <footer>AllMy Remote · {serverVersion}</footer>
  </main>;
}

const root = document.getElementById("root");
if (!root) throw new Error("Missing application root");
createRoot(root).render(<App />);

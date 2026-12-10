# Live remote desktop: Sprint 3A.5c (development preview)

This is a paired-device view-only implementation. Production media remains
disabled by default. No hardware or deployment acceptance is implied.

## Native Linux capture

The GTK agent probes the local unlocked Wayland login and the desktop portal's
monitor-sharing support without requesting permission. If unavailable at
connect time, it remains a presence agent; reconnect after resolving the
desktop session. The CLI remains presence-only. The desktop agent automatically accepts authenticated paired-device offers
and sets a sharing indicator before obtaining the media grant. After successful encrypted
viewer proof, the screen-cast source creates a transient portal session,
requests one monitor, starts native selection/consent, and consumes only the
portal-provided PipeWire remote FD and authorized node. It never connects to
an unrestricted PipeWire instance, restores permission or captures via X11.

The source accepts bounded BGRA/BGRx shared-memory frames, copies rows only
after validating geometry, pitch, offsets and mapped lengths, and feeds the
existing synchronous encoder. Invalid buffers, portal closure, cancellation,
PipeWire failure and an inactive/locked/remote login terminate capture. The
GNOME/Wayland lock behavior and Stop visibility require real-hardware
verification. The desktop portal retains its native permission and sharing indicators. The agent uses its existing status and, where available, attention tray icon and Stop menu.

## Proxy activation contract

The application supports any correctly configured HTTPS reverse proxy. No
Cloudflare account, external identity provider, special viewer assertion
header or additional authentication service is required. Enable paired-device
viewing with:

```yaml
environment:
  ALLMY_ORIGIN: https://remote.example.com
  ALLMY_TRUSTED_PROXY_IP: <actual immediate private proxy peer>
  ALLMY_MEDIA_ENABLED: "true"
```

The existing backend listener must remain private. Use a trusted TLS
certificate, forward the exact configured Host, overwrite
`X-Forwarded-Proto` from the actual HTTPS connection, and support HTTP/1.1
WebSocket upgrades. For example, a dedicated Nginx HTTPS location can use
`proxy_set_header Host $host;`, `proxy_set_header X-Forwarded-Proto $scheme;`,
`proxy_http_version 1.1;`, `proxy_set_header Upgrade $http_upgrade;`, and
`proxy_set_header Connection $connection_upgrade;` with the standard
http-context Upgrade map. Adapt the Host setting for a non-default port.
Do not accept forwarding chains or publish the backend port.

Viewer authorization uses the application's secure session cookie, exact
Origin, current login, and one-use ticket. Agent authorization uses the
enrolled device bearer credential and current control-connection binding.
No external identity header, including the former
`X-AllMy-Verified-Viewer`, grants authority. Viewer proof remains mandatory before capture. The trusted server generates
fresh random session material and delivers it only to the authenticated
requesting browser and current enrolled device. No manual code or app-level
approval is required. Operating-system capture permissions still apply. External access policies,
MFA, VPNs and origin restrictions are optional deployment hardening. If an
edge policy is used, direct origin access can bypass that policy unless
the operator independently restricts it; application authentication and
the paired-device authorization still applies. The application does not verify external JWTs.

Media stays off unless explicitly enabled. For existing automatic-updater
installations, use the media-aware updater and deliberately repin the
validated Compose fingerprint under the maintenance lock; do not disable
drift detection. See automatic-updater.md.

Public media negotiation uses automatic secure control v3 and media v2 only.
Older agents remain presence-only until upgraded. The server is trusted with
session key material; encryption is not end-to-end against the server. Plaintext
fixtures remain isolated to the loopback TLS harness. New native clients
offer secure control while preserving telemetry fallback for a disabled or
older server. Browser HTTPS and visibility guards remain in addition to
server authorization.

## Acceptance gates

- Both platform builds and encrypted synthetic lifecycle tests must pass.
- Install matching verified Windows/Linux artifacts; no developer toolchain
  on real devices. Test system portal permission, proof, stop/lock, session switch,
  disconnect, logout/revocation, and resource recovery.
- Verify private backend binding, trusted HTTPS forwarding and application authorization. Test any optional edge policy and its origin restrictions separately.
- Measure active FPS, encoding time, resource use, bandwidth, latency where
  measurable, and concurrent-session memory under the existing server cap.
- Confirm one-click desktop, iPhone and iPad usability.
- Review endpoint/browser-origin trust and unsigned client distribution. Additional MFA and independent security review are recommended for deployments requiring stronger protection.

Remote input, clipboard, permanent OS permission restore,
and automatic signed client updates are outside this milestone.

## Windows view indicator and display power

The remote view uses a red notification-area icon and Stop remote view menu,
not a foreground dialog. A hidden Win32 event window retains the existing
session, display and power cancellation checks. Local diagnostics retain the
visible local preview. Remote errors are reported in the normal agent status
instead of modal dialogs. The capture worker requests display availability
only during an active session using SetThreadExecutionState; it clears the
request on exit. This is not a guarantee of capture with a disconnected,
physically powered-off or incompatible display. Real hardware acceptance is
required.

## Last desktop thumbnail

After a valid decrypted JPEG is rendered, the authenticated browser saves a
small (at most 320×180) JPEG through the same-origin device thumbnail API.
The first frame, periodic updates at most every five seconds, and the last
rendered frame on a normal stop are saved on a best-effort basis. The server
keeps only one private JPEG per nonrevoked device in the existing data
volume, with atomic replacement and no schema change. There is no idle
capture or thumbnail history. The last successful save time is shown on
the dashboard; a failed upload leaves the previous image in place.
Thumbnails survive refresh/restart and are accessible only through authenticated
media-enabled requests. Revocation hides and removes the saved thumbnail.
Unlike transport ciphertext, these deliberately retained thumbnails are
readable by the trusted self-hosted server and its storage administrator.

### Windows DXGI recovery

The remote-only capture worker re-enumerates the primary output on display
change, selected recoverable DXGI HRESULTs, missing primary output, or a
five-second initial-frame deadline. At most four attempts occur per authorized
session, with a cancellable 500 ms delay. Consumer/transport failures, protected
content, lock, suspend and revocation do not restart capture. The normal local
diagnostic path is unchanged. A bounded 64 KiB capture.log in the local agent
data directory records UTC timestamps, fixed stage labels, output geometry and
native capture HRESULTs; no credentials, image contents or network errors.
Physical display disconnection is not guaranteed to work if Windows supplies
no capturable output. No virtual display, wake-on-LAN or power plan changes.

### Wayland user-service session discovery

When the PID has no logind session and no inherited session ID exists, the
agent enumerates the current UID's logind sessions and accepts exactly one
active local unlocked Wayland login on a seat. Unknown, root, remote,
locked or ambiguous matches fail closed; explicit session IDs are not
substituted. The selected session remains pinned and checked during capture.
Readiness failures appear as nonmodal status. Native portal consent is
unchanged; persistent permission restoration is not implemented here.

### Capture reliability and diagnostic correlation

Remote Windows capture observes console display notifications, waits briefly
if the console reports off, and retries DuplicateOutput E_ACCESSDENIED only
within the existing four-attempt budget and while the ordinary local desktop
remains authorized. No privilege elevation or secure desktop capture.
Linux portal stages and numeric response status are emitted to local stderr;
no screen names, tokens or D-Bus paths are logged. Server media lifecycle and
agent grant logs use a truncated domain-separated SHA-256 correlation label,
never the raw session ID. Missing-record agent-stop remains forbidden.
Portal persistence and unattended credential storage are not changed here.

## Windows display-off GDI fallback

The remote agent keeps DXGI primary capture and bounded recovery. If no frame
was delivered, the terminal error is DuplicateOutput E_ACCESSDENIED, the
console display is reported off, topology is unchanged, and the existing
authorized local desktop gate still passes, it may use ordinary GDI BitBlt
(SRCCOPY | CAPTUREBLT) on the primary screen. A reusable top-down 32-bit DIB,
GdiFlush, per-thread DPI awareness and existing frame/encoder bounds apply.
No fallback follows protected-content signals, delivered frames, transport
errors, revoked sessions or topology changes. OS capture exclusions remain
authoritative. GDI does not independently report protected-content masking,
cannot prove freshness from a static image, and rejects a fully black first
frame. GDI does not add cursor capture. The existing JPEG quality and maximum
10 fps are unchanged; actual throughput is device-dependent.

Hardware basis: a 60-second full-size GDI transfer experiment completed
209 transfers with 208 matching control-pixel samples at 2560x1440 while
the monitor was reported physically off. This does not prove every pixel,
10 fps, or end-to-end production streaming. The fallback requires real
device acceptance before claiming the monitor-off issue resolved.

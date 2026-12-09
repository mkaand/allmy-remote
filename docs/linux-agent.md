# Linux agent foundation (development)

Linux amd64 preview CLI uses the shared Go enrollment, authenticated channel and
reconnect implementation. Current-user credentials use libsecret / Secret
Service; the agent never falls back to plaintext storage. A private
XDG_RUNTIME_DIR lock prevents simultaneous local operations.

The `linuxdesktop` build tag enables the Linux client without adding native
desktop build dependencies to the server or Windows builds. CI builds on Ubuntu
24.04 using libsecret development headers; end-user systems need the libsecret
runtime and a functioning Secret Service.

The Linux collector reports aggregate CPU, MemAvailable-based RAM usage and
root-filesystem occupancy via the existing telemetry contract. Missing
measurements are omitted. No media, input, clipboard or root privileges are
required.

Development commands:

```sh
./allmy-agent --version
./allmy-agent pair --server https://example.invalid
./allmy-agent run
./allmy-agent unpair
```

Pairing requires a schema-5 Linux-capable server. Release 84 supports Linux enrollment; synthetic protocol acceptance passed. Physical Zorin acceptance is still pending. Schema-4 servers reject Linux enrollment.

The native GTK3 desktop executable is `allmy-remote`. It shares the CLI
enrollment and exclusive lock, exposes Pair, Connect, Disconnect, Unpair,
Light/Auto/Dark appearance, Exit and optional Hide to tray. Tray integration
uses Ayatana AppIndicator and an observed StatusNotifierWatcher; loss of the
tray host brings the window back. Autostart is off by default; it writes only
the app-owned current-user XDG desktop entry. An enrolled agent starts
connecting on an opted-in autostart launch. No root or service is required.

If the default keyring is locked, select **Unlock keyring** to request the
native Secret Service authentication prompt. If no default collection exists,
**Set up default keyring** explicitly requests creation via Secret Service;
an existing enrollment elsewhere blocks creation until the keyring is repaired.
Cancellation, timeout, an unavailable service or inaccessible/ambiguous stored
enrollment leaves pairing disabled. Never reset a keyring or use an empty password.
The CLI reports actionable errors; unlock/setup through the desktop GUI or
system keyring manager before retrying. Background checks never request unlocking.
An opted-in autostart may passively retry locked/unavailable storage up to twelve
times at ten-second intervals (plus operation duration); a later manual unlock
can resume that same startup intent. Automatic login and screen unlock do not
guarantee Secret Service access. No credential is stored outside Secret Service.

CI uses GTK3, Ayatana AppIndicator and libsecret development packages on
Ubuntu 24.04. Target machines need their corresponding runtime libraries;
no compiler is required. The GUI smoke test runs under Xvfb without reading
credentials or connecting to a server. Real Zorin tray rendering, keyring
operations, theme behavior and login autostart require hardware acceptance.

Schema 5 is the current accepted server contract. See [fresh self-hosted installation](self-hosted-installation.md) for a new server; older databases require an explicit reviewed migration.

### Desktop parity and authorized screen selection

The GTK agent displays its build version, groups connection and preferences,
hides pairing-only controls after enrollment, and starts hidden on opted-in
autostart when the tray registers. Missing tray or inaccessible protected
enrollment exposes the window. Closing the window hides it when a tray exists;
Exit is explicit. ScreenCast v4+ may grant persistent monitor selection after
the native OS prompt. Single-use tokens are stored in a separate Secret Service
item bound to the existing enrollment and consumed before reuse. If protected
storage is unavailable, ordinary interactive OS consent is required. No
unprotected fallback. The GNOME backend crash and keyring unlock on autologin
still require device evidence. TPM migration is not implemented: verify
systemd user-scoped TPM support, permissions, recovery and hardware first.

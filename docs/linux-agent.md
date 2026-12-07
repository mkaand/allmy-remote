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

CI uses GTK3, Ayatana AppIndicator and libsecret development packages on
Ubuntu 24.04. Target machines need their corresponding runtime libraries;
no compiler is required. The GUI smoke test runs under Xvfb without reading
credentials or connecting to a server. Real Zorin tray rendering, keyring
operations, theme behavior and login autostart require hardware acceptance.

Schema 5 is the current accepted server contract. See [fresh self-hosted installation](self-hosted-installation.md) for a new server; older databases require an explicit reviewed migration.

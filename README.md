<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="internal/core/static/logo-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="internal/core/static/logo.png">
    <img src="internal/core/static/logo.png" alt="AllMy Remote" width="440">
  </picture>
</p>

<p align="center"><strong>One platform. All your devices.</strong></p>

<p align="center">
  <a href="https://github.com/mkaand/allmy-remote/actions/workflows/ci.yml"><img src="https://github.com/mkaand/allmy-remote/actions/workflows/ci.yml/badge.svg?branch=master" alt="CI"></a>
  <a href="https://github.com/mkaand/allmy-remote/pkgs/container/allmy-remote"><img src="https://img.shields.io/badge/GHCR-preview-blue" alt="Container previews"></a>
  <img src="https://img.shields.io/badge/Windows-x64-0078D4" alt="Windows x64">
  <img src="https://img.shields.io/badge/Linux-amd64-FCC624" alt="Linux amd64">
  <img src="https://img.shields.io/badge/Go-00ADD8?logo=go&logoColor=white" alt="Go">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-green" alt="MIT license"></a>
</p>

## Overview

AllMy Remote is a lightweight, self-hosted device management and remote viewing
platform: native agents, a responsive web dashboard and a small Go server.
Use only with devices you own or are authorized to administer.

**Development preview:** live view-only remote desktop, Windows and Linux
presence, telemetry and digest-pinned server updates are implemented.
The reference Zorin Wayland tests passed for monitor sleep/wake, desktop and
iPhone viewing, manual-lock protection and recovery after unlocking. A narrow
GNOME portal 46.2 backport passed one reboot/restore test. Clean-agent
installation, broader distro acceptance and sustained performance are not
yet established. No general-availability or universal unattended-access claim.

[CI and client artifacts](https://github.com/mkaand/allmy-remote/actions/workflows/ci.yml) ·
[Server container previews](https://github.com/mkaand/allmy-remote/pkgs/container/allmy-remote) ·
[Security policy](SECURITY.md)

## Features

| Capability | Status |
| --- | --- |
| Enrollment, device names/icons, presence, revocation | Available |
| CPU, RAM, system-drive telemetry and controlled IP reveal | Windows and Linux |
| Responsive dashboard, Light/Dark/Auto | Desktop, tablet and mobile |
| Native GUI and CLI, user logon startup, tray | Windows and Linux (tray host required) |
| Automatic agent reconnection | Available |
| Live remote screen viewing | Windows DXGI/GDI, Linux ScreenCast/PipeWire; separately opted-in native X11 |
| GNOME Wayland Remote Ready Mode | Opt-in preview; monitor sleep/wake without bypassing manual lock |
| Protected credential storage | Windows DPAPI; Linux Secret Service or isolated credential broker |
| Verified Linux installation bundle and narrow portal backport | Preview; see setup and limitations |
| Digest-pinned server updates, rollback and image retention | Available on reviewed Linux deployments |
| Remote terminal, files, keyboard/mouse, clipboard | Planned |

## Architecture

```mermaid
flowchart LR
    Browser["Browser dashboard"] <-->|"HTTPS / authenticated WSS"| Server["Go server + React UI"]
    Agent["Native Windows / Linux agent"] <-->|"WSS / presence + telemetry"| Server
    Agent -->|"Bounded encrypted media frames"| Server
    Server -->|"Latest-frame relay / viewer ACK"| Browser
    Server --- DB[("SQLite")]
    CI["GitHub Actions"] --> Registry["GHCR"]
    Registry -->|"Verified immutable image"| Updater["Host systemd updater"]
    Updater -->|"Validated container replacement"| Server
```

No Electron or embedded browser in the agents. No routine root agent,
Docker socket, or background capture for presence. Remote viewing uses
bounded JPEG frames, authenticated media transport and local OS authorization.
Live frames are not archived by the relay; the dashboard may retain
authorized device thumbnails as described in the live-view documentation.

## Getting started

### Server

Use the [self-hosted installation guide](docs/self-hosted-installation.md)
and [live remote desktop deployment guide](docs/live-remote-desktop.md).
Select a successfully published immutable GHCR manifest digest from a verified
master CI run, not an unreviewed mutable tag. Keep the backend bound to loopback,
use HTTPS, protect the persistent volume and configure appropriate access
controls. Do not expose the backend port directly to the Internet.

For local source development (Go 1.26.11, Node.js 24.22.3):

```sh
cd web
npm ci --ignore-scripts
npm run build
cd ..
go run ./cmd/server init-admin
go run ./cmd/server
```

Initialize the administrator once with protected standard input; do not
include passwords or grants in command arguments or logs.

### Windows x64

Download matching GUI and CLI artifacts from a successful master CI run.
Verify the build identity and SHA-256 manifest. Preview binaries are unsigned;
do not disable Windows security controls.

1. Generate a one-time enrollment grant in the dashboard.
2. Launch `allmy-remote.exe`, enter your HTTPS origin and pair.
3. Connect and optionally enable Start with Windows.
4. Use authorized remote viewing from the dashboard; keep OS lock protection.
5. Revoke the device before removing its local enrollment.

### Linux amd64

Follow [Linux installation and removal](docs/linux-installation.md) for the
verified CI installer bundle, runtime dependencies, local desktop integration,
credential broker and optional narrow Ubuntu Noble portal backport.
Do not use fresh provisioning over existing credentials. Ubuntu 22.04/24.04
and corresponding Zorin bases are installer targets; other distributions and
versions require separate compatibility review. No compiler is needed on the
client.

Launch AllMy Remote from the application menu, pair, connect, and optionally
enable Start with Linux. In GNOME Wayland, [Remote Ready Mode](docs/remote-ready-mode.md)
is off by default and requires an explicit warning/confirmation: it inhibits
automatic idle locking while connected, manages monitor sleep separately, and
never bypasses manual lock. Anyone with physical access can use the unlocked
desktop. Portal consent remains required; permission persistence depends on
the OS backend. A locked desktop or logged-out device cannot be remotely viewed.

TPM-backed broker protection is preferred where available; host-bound
encryption and explicitly approved legacy protection are documented separately.
There is no permanent passwordless sudo requirement.

## Updates and security

- Server updates validate the tested image, immutable digest, identity,
  persistent data and runtime checks. The host updater has rollback and a
  durable journal; normally only one active image remains. No global prune.
- Short-lived single-use grants, protected enrollment, HTTPS/WSS, cookie and
  origin checks, device revocation and bounded media/ACK queues.
- Non-root container, read-only root filesystem, dropped capabilities,
  no-new-privileges and resource limits.
- Media protocol uses authenticated encryption; the paired-device flow trusts
  the server for session material and browser code. Do not claim confidentiality
  against a compromised server.
- Signed client distribution and automatic client updates remain future work.
  CI provenance and checksums are not a publisher signature.
- Manual lock and local OS consent are not bypassed. Screen thumbnails,
  when enabled, are separate from live-frame retention.

## Roadmap

| Milestone | Status |
| --- | --- |
| Core, presence, telemetry, responsive dashboard | Implemented |
| Cross-platform native agents and credential protection | Implemented; broader acceptance pending |
| Live view-only remote desktop | Development preview; reference hardware tests |
| Linux installation standardization | Preview; clean-agent acceptance pending |
| Remote terminal | Next: separately authorized PTY/ConPTY |
| Remote files | Planned: bounded transfer and scoped permissions |
| Remote input | Planned: separately authorized keyboard, mouse and touch |
| Universal clipboard | Planned |
| Signed client updates, broader Linux/ARM support | Planned |

## Documentation

- [Fresh server installation](docs/self-hosted-installation.md)
- [Live remote desktop](docs/live-remote-desktop.md)
- [Linux installation](docs/linux-installation.md) and [Remote Ready Mode](docs/remote-ready-mode.md)
- [Universal Linux compatibility](docs/universal-linux-agent.md)
- [Architecture](docs/architecture.md) and [threat model](docs/threat-model.md)
- [Release publication](docs/release-publication.md) and [automatic updater](docs/automatic-updater.md)

[MIT license](LICENSE). Preview software; use only on authorized systems.

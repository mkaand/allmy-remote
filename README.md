<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="internal/core/static/logo-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="internal/core/static/logo.png">
    <img src="internal/core/static/logo.png" alt="AllMy Remote" width="440">
  </picture>
</p>

<p align="center"><strong>One platform. All your devices.</strong></p>

<p align="center">
  <a href="https://github.com/mkaand/allmy-remote/actions/runs/47677358434"><img src="https://img.shields.io/badge/CI%20%2384-passing-brightgreen?style=flat-square" alt="Accepted CI #84"></a>
  <a href="https://github.com/mkaand/allmy-remote/pkgs/container/allmy-remote"><img src="https://img.shields.io/badge/server-v0.2.0--preview.84-blue?style=flat-square" alt="Accepted server preview"></a>
  <img src="https://img.shields.io/badge/Go-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/React-TypeScript-3178C6?style=flat-square&amp;logo=typescript&amp;logoColor=white" alt="React and TypeScript">
  <img src="https://img.shields.io/badge/Docker-GHCR-2496ED?style=flat-square&amp;logo=docker&amp;logoColor=white" alt="Docker and GHCR">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-green?style=flat-square" alt="MIT license"></a>
</p>

## Overview

AllMy Remote is a lightweight, self-hosted device management and remote desktop project built around a native agent, a responsive browser dashboard, and a small server footprint. It is designed for devices you own or are explicitly authorized to administer.

**Current status (December 2026):** server preview `v0.2.0-preview.84` is deployed and accepted on the project's reference host. Windows presence, telemetry, responsive dashboard, and digest-pinned automatic server updates are operational. Remote screen viewing is implemented in isolated development fixtures but remains disabled in the normal server runtime. This is a development preview, not a generally available stable remote desktop product.

[Current accepted container image](https://github.com/mkaand/allmy-remote/pkgs/container/allmy-remote) · [Windows CI artifacts](https://github.com/mkaand/allmy-remote/actions/runs/47677358434) · [Security policy](SECURITY.md)

## Current features

| Feature | Availability |
| --- | --- |
| Device enrollment, presence and online/offline status | Available |
| CPU, RAM and system-drive utilization; controlled IP reveal | Windows accepted; Linux protocol tested |
| Device names, icons, revocation and revoked-device deletion | Available |
| Responsive desktop, tablet and mobile dashboard; Light/Dark/Auto | Available |
| Native Windows GUI, system tray, opt-in user logon startup | Available |
| Automatic agent reconnection | Available |
| Explicitly approved local screen preview | Available in native Windows Diagnostics |
| View-only media relay and browser viewer | Isolated development only |
| Digest-pinned server updates, rollback and image retention | Available on reviewed Linux deployments |
| Remote keyboard/mouse, universal clipboard, files and terminal | Planned |

No background screen capture is required for device presence. Telemetry is a live sample, not historical monitoring; unavailable values remain blank and IP addresses are masked by default.

## Architecture

```mermaid
flowchart LR
    Browser["Browser dashboard"] <-->|"HTTPS / session"| Server["Go server + embedded React UI"]
    Agent["Native Windows / Linux agent"] <-->|"WSS / presence + telemetry"| Server
    Server --- DB[("SQLite WAL")]
    GitHub["GitHub Actions"] --> Registry["GHCR"]
    Registry -->|"Verified immutable image"| Updater["Host systemd updater"]
    Updater -->|"Validated container replacement"| Server
```

The web client is built into the Go executable; Node.js is needed at build time only. The server uses a named persistent SQLite volume, and the native Win32 agent runs without Electron or an embedded browser. A separate host-side Python standard-library updater manages the container lifecycle. Neither the application container nor the agent requires a Docker socket.

The view-only development path uses DXGI capture, bounded JPEG frames, explicit local consent, a separate authenticated binary WebSocket relay and browser canvas rendering. Media is not persisted by the application. Production media routes remain disabled pending security and end-to-end acceptance; the diagram intentionally shows only enabled connections.

## Platform support

| Platform | Current status |
| --- | --- |
| Linux amd64 server | Containerized preview; automatic updates on reviewed hosts |
| Windows 11 x64 | Native presence/telemetry agent, GUI and CLI |
| Desktop Chromium / WebKit browsers | Responsive dashboard tested in CI |
| iPhone / tablet browsers | Dashboard accepted on reference devices |
| Linux x64 (including Zorin OS) agent | Native GTK3 presence agent; schema-5 server supported; physical Zorin acceptance pending |
| Linux ARMv6 agent | Planned |

Client CI produces matching Windows and Linux amd64 GUI and CLI artifacts, with checksums and a complete cross-platform release manifest. See the [current roadmap](docs/roadmap.md).

## Getting started

### Server: isolated local development

Prerequisites: Go 1.26.11 and Node.js 24.22.3.

```sh
cd web
npm ci --ignore-scripts
npm run typecheck
npm run build
cd ..
go run ./cmd/server init-admin
go run ./cmd/server
```

Initialize the single administrator only once using protected standard input; never include the password in command arguments, logs, or Git. Open `http://localhost:8080`. Use trusted local HTTPS if the browser does not accept secure cookies over localhost. The status endpoints are `/health` and `/ready`.

### Server: Docker deployment

The public registry publishes reviewed linux/amd64 preview images. For the accepted release:

```sh
docker pull ghcr.io/mkaand/allmy-remote@sha256:b694453bbbe89a31d8d49e03e111b6d40075def55f995ba3b2c8cd65d51dc483
```

Pulling an image is not a complete deployment. Follow the [fresh self-hosted installation guide](docs/self-hosted-installation.md) for a new schema-5 server and optional host updater, or the [isolated deployment guide](docs/deployment-preview.md) for local development. The [automatic updater contract](docs/automatic-updater.md) defines persistent host acceptance.

Keep the backend bound to loopback, use a dedicated persistent named volume, initialize the administrator securely, and review TLS, access control and proxy isolation before allowing network access. Never expose the container port directly to the Internet or delete the persistent volume during routine updates.

### Windows agent

Download the Windows x64 preview artifacts from a [verified CI run](https://github.com/mkaand/allmy-remote/actions/runs/47677358434). The standalone GUI is `allmy-remote.exe`; the optional console agent is `allmy-agent.exe`. These preview binaries are unsigned; verify their source and do not disable Windows security controls.

1. Create a named, one-time enrollment grant in the dashboard.
2. Open the GUI, enter the approved HTTPS server URL and the grant, then pair.
3. Connect to publish presence and supported telemetry. Use Disconnect or Exit to stop the connection.
4. Optionally enable **Start with Windows** for the current user. It is off by default and does not install a service or require elevation.
5. Revoke access from the dashboard and unpair locally when removing a device.

The agent protects enrollment credentials using Windows DPAPI for the current user. GUI and CLI share enrollment and an exclusive lock; do not run both simultaneously. The native Diagnostics local preview requires explicit approval. It does not enable remote viewing.

### Linux agent

Download the matching Linux x64 GUI and CLI from the same [verified CI run](https://github.com/mkaand/allmy-remote/actions/runs/47677358434). See [Linux agent setup](docs/linux-agent.md) for runtime dependencies, keyring and desktop integration. Use your own HTTPS origin and a dashboard-generated enrollment grant. Physical Zorin acceptance remains pending.

## Automatic updates & single-image retention

The server updater checks GHCR every five minutes after a completed invocation. GitHub Actions publishes the exact tested server image; the host verifies the immutable manifest, configuration digest, release identity and runtime contract before accepting an update.

| Phase | Local image policy |
| --- | --- |
| Normal operation | One active verified GHCR release |
| In-flight update | Keep the current and candidate images temporarily |
| Verified commit | Remove the retired image when safe |
| Verified rollback | Remove the rejected candidate when safe |
| Later manual rollback | Pull the stored immutable registry digest and revalidate |

The updater uses a durable transaction journal, an exclusive lock, pre/post-update SQLite checks and verified recovery. Failed cleanup is deferred without rolling back a healthy release. Active, referenced, shared or ambiguous images are protected; legacy bootstrap images may remain as explicit exceptions. No forced removal or global Docker prune is used.

The accepted release identity is independent of a documentation-only Git commit. The updater does not rebuild images, update its own code, perform scheduled database backups or migrate schemas automatically. Container replacement can briefly interrupt service; image rollback does not undo database mutations. See [release publication](docs/release-publication.md) and [updater details](docs/automatic-updater.md).

## Security & privacy

- Single-operator authentication with Argon2id password hashing, secure HttpOnly SameSite=Strict cookies, exact-origin checks and expiring sessions.
- Short-lived, single-use enrollment grants and hashed device credentials; authenticated WebSocket connections with normal TLS validation.
- Non-root container, read-only root filesystem, dropped capabilities, no-new-privileges and bounded resource/logging settings.
- IP disclosure is masked by default and requires authorized reveal. Optional observed external IP requires an explicitly trusted proxy that overwrites the client-address header.
- No production screen-sharing, remote input, unattended capture, clipboard, file or terminal endpoint is enabled. MFA, signed agent updates and end-to-end media confidentiality remain future gates.

A verified GHCR publication and digest pinning protect release identity within the registry trust boundary; they are not cryptographic publisher attestation. Access proxy configuration is not a substitute for origin isolation. See the [threat model](docs/threat-model.md) and [security policy](SECURITY.md).

## Roadmap

| Milestone | Status |
| --- | --- |
| Core, device enrollment and Windows presence/telemetry | Accepted |
| Sprint 3A.2–3A.4: isolated capture, relay, viewer and adaptive dashboard | Implementation complete; media security/real-device acceptance pending |
| Sprint 3A.4.2: GHCR publication and automatic updater | Production accepted |
| Sprint 3A.5a: cross-platform foundation | Schema 5 and updater accepted; hardware acceptance pending |
| Sprint 3A.5b: media security | Next |
| Sprint 3A.5c: live remote desktop | Planned |
| Sprint 3B: separately authorized keyboard and mouse input | Planned |
| Sprint 4: universal clipboard | Planned |
| Sprint 5: zero-touch client updates and digital signing | Planned; owner approved |
| Sprints 6–8: file transfer, terminal and ARMv6 | Planned |
| Sprints 9–11: mobile/PWA, performance and security | Planned |

Synthetic CI workloads do not establish real-device sustained performance or end-to-end display latency. The earlier local-preview performance acceptance remains partial. See the [roadmap](docs/roadmap.md) for historical milestone details.

## Documentation

| Document | Purpose |
| --- | --- |
| [Architecture](docs/architecture.md) | System design and components |
| [Technical specification](docs/specification.md) | Protocol and application requirements |
| [Media protocol](docs/media-protocol-v1.md) | Isolated bounded view-only transport |
| [View-only desktop design](docs/remote-desktop-view-only.md) | Capture and consent design |
| [Acceptance criteria](docs/acceptance.md) | Scope-specific test requirements |
| [UI guidelines](docs/ui.md) | Responsive dashboard and appearance |
| [Fresh self-hosted installation](docs/self-hosted-installation.md) | Schema-5 server and optional updater setup |
| [Deployment guide](docs/deployment-preview.md) | Isolated development setup |
| [Automatic updater](docs/automatic-updater.md) | Host deployment and recovery contract |
| [Release publication](docs/release-publication.md) | Tested immutable GHCR images |

## License

[MIT](LICENSE). Preview software; use only on devices and infrastructure you are authorized to administer.

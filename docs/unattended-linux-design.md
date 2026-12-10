# Linux unattended access — design constraints

Status: development branch, not a released implementation.

## Goals

For an explicitly provisioned device, normal startup and remote viewing require
no per-connection AllMy Remote prompts. Preserve owner consent, OS authorization,
visible capture indication, local stop, active unlocked local-session checks,
existing media authentication and encryption. Never treat a missing or revoked
OS permission as authorization. Retain the ScreenCast portal backend for
ordinary desktops. Do not enable an additional network listener by default.

## Tray

A real StatusNotifierWatcher and connected AppIndicator are required before
hiding. An opted-in automatic launch waits for registration, exposes the
window if the tray is unavailable, and can hide again when a late watcher
appears and protected enrollment is ready. Manual window interaction cancels
automatic hiding. No agent can make an absent GNOME tray host render an icon.
Host extension compatibility is a separate provisioning concern.

## Credential storage

The target machine has TPM2 and systemd 255, but its desktop UID cannot open
TPM devices and systemd-creds lacks user-scope support. A system service may
receive a host+TPM2 sealed random master key through LoadCredentialEncrypted.
Before implementing deployment, verify an ephemeral synthetic credential
round trip in a non-root service. Do not use auto fallback to a host-only key.

Design candidate: dedicated unprivileged service, isolated state directory,
authenticated local socket with SO_PEERCRED and a root-provisioned exact UID,
bounded requests, no network access, no generic command or decryption API.
Use AEAD with random nonces, purpose and version binding, atomic durable
writes, and one-use token consumption before returning a restore token.
Bind token state to the enrollment. Keep enrollment and token writes
transactional across unpair/migration. Never log credential material.

Explicit opt-in and migration must verify the existing enrollment, preserve
identity, and verify protected state before switching providers. An unavailable
or corrupt selected provider must fail closed, not silently fall back to
libsecret or plaintext. Keep rollback recoverable and disclose same-UID,
root and full-device compromise limits. TPM/PCR policy changes can require
owner recovery. Keyring unlock remains a recovery action for legacy storage
only, not normal broker-mode startup.

## Capture

GNOME Remote Desktop is a supported OS-provisioned remote desktop service.
Its existing-session screen sharing is distinct from remote login/headless
sessions; its user-mode credential path can also depend on libsecret.
Do not assume system-mode login shares the existing physical desktop.
Check installed version, documented provisioning and listener/security
boundaries before selecting an integration. Do not rely on private Mutter
interfaces to defeat portal consent. If supported provisioning cannot provide
the required existing-session behavior, retain the OS-authorized portal
path and report the limitation explicitly.

The release 118 portal persistence flow has been observed working after
the owner selected Remember my choice. Keep it intact until a supported
alternative is verified. No new OS permissions or network service are
enabled by this design document.

References:
- https://www.freedesktop.org/software/systemd/man/255/systemd-creds.html
- https://manpages.ubuntu.com/manpages/noble/man1/grdctl.1.html
- https://github.com/GNOME/gnome-remote-desktop/blob/main/docs/configuration.md
- https://extensions.gnome.org/extension/615/appindicator-support/

## Local protocol implementation

The development branch now has an independent encrypted vault and a bounded
Unix-domain protocol with kernel peer UID verification in both directions.
It exposes only get/import/clear and save/take restore operations, validates
canonical enrollment through the existing agent State contract, and serves
one request per connection. Tests cover identity binding, token consumption,
wrong peer UID and malformed/oversize messages. It is not installed or
selected by the agent. Service activation, root-owned socket path validation,
TPM key provisioning, and crash-consistent migration remain deployment gates.

## Broker entry point

The Linux-only cmd/credential-broker entry point expects a canonical
non-root desktop UID, a different unprivileged service UID, one inherited
systemd socket, the systemd credentials directory with a 32-byte vault-key,
and a private state directory. It never invokes systemd-creds, opens TPM
devices, accepts a plaintext key argument, or creates a network listener.
CallProvisioned checks the root-controlled runtime directories, exact
per-user socket type/ownership/mode, and root peer UID before sending secrets.
These are implementation components, not a deployed unit: verify the actual
systemd 255 socket activation and credential sandbox on the target before
shipping service configuration. No agent provider selection or migration
has been enabled. Core CI covers Go compilation and tests.

## Explicit provider selection and staged migration

Root-owned /etc/allmy-remote/credentials/<desktop-uid>.mode (0644) selects
migration-v1 or broker-v1, with a final newline. Missing configuration
retains the legacy keyring provider. Invalid configuration fails closed.
A migration marker prevents normal agent launch; migrate-credentials imports
the existing enrollment and verifies exact identity before transferring the
one-use restore token. No automatic provider switch or keyring deletion.
Only after the operator verifies the migration should root select broker-v1.
After a successful broker-backed connection, finalize-credentials verifies
the exact legacy identity before deleting it. Run these commands under the
exclusive agent lock, with the legacy keyring accessible during provisioning.
Until finalization, a rollback copy remains in the legacy keyring; revoke
the device server-side if unpairing or abandoning a migration. Do not switch
back to legacy automatically. An ambiguous restore transfer may require
renewed native permission; never restore a potentially consumed token.
Broker mode uses bounded passive retries and a secure-storage retry action,
never the Unlock keyring action. A broker storage failure does not fall
back to interactive portal consent. A valid native portal grant may still
require compositor consent; this is not a native capture replacement.
The systemd unit, installer, provisioning, end-to-end migration and actual
TPM-backed startup are not yet verified. Keep this PR in draft.

## Draft deployment templates and release packaging

The same-revision Linux artifact now includes allmy-credential-broker as
a third executable, checked by SHA256SUMS and the cross-platform manifest.
Windows artifact contents are unchanged. deploy/credentials contains
systemd socket and service templates for a future administrator-approved
installation. A static, distinct unprivileged allmy-cred-<uid> account
is required for each provisioned desktop UID. The socket is created by
the system manager, mode 0600 owned by the desktop UID; the parent is
root-controlled and must not be writable by that UID. The service
receives the decrypted vault-key through LoadCredentialEncrypted and
does not open TPM devices. StateDirectory is private to the service.
No unit is installed or started by the build.

Before selecting the broker provider, verify the target systemd 255.4
synthetic host+tpm2 round trip and real systemd socket activation,
SO_PEERCRED identity, service isolation, directory ownership, persistence
and migration/recovery. The reported host credential secret is absent:
creation of the standard systemd host key requires explicit administrator
approval, is persistent, and must not be removed as test cleanup.
Do not auto-fallback to host-only encryption. Keep the previous enrollment
and permission workflow intact until migration is verified. Do not ship
the draft as a completed unattended solution.

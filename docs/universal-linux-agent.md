# Universal Linux agent — compatibility and provisioning

The amd64 artifact is built against Ubuntu 22.04 native libraries rather
than Ubuntu 24.04 to reduce the minimum glibc and PipeWire ABI requirements.
Ubuntu 22.04/24.04/26.04, Zorin, Mint and Kubuntu are acceptance targets,
not guaranteed supported distributions. A functioning graphical session,
matching runtime libraries and ScreenCast portal backend are required for
viewing. X11 and Wayland are accepted through the same OS-authorized portal;
native X11 capture is separately opt-in, never a fallback from a portal denial. Portal versions 1–3 may require a
native picker each session; v4+ can persist permission if the compositor
grants it. The agent fails closed on lock, remote login, cancellation,
backend disappearance or rejection. It does not restart system services
or reissue a consent prompt automatically.

## Credential broker

The same broker binary and vault format work with three administrator-selected
key provisioning mechanisms. Existing deployments keep their key and unit.
Do not replace keys, change providers, or migrate automatically on upgrade.

- systemd >=250 with working TPM: provision a random 32-byte vault key
  using systemd-creds encrypt --with-key=host+tpm2 --name=vault-key and
  the existing LoadCredentialEncrypted unit.
- systemd >=250 without usable TPM: explicitly provision with
  --with-key=host instead; this lacks TPM binding and disk-compromise
  resistance of TPM sealing. Verify service activation before switching
  the provider marker. Never silently downgrade an existing TPM key.
- systemd 247–249: use the per-UID legacy override with LoadCredential
  and a 32-byte root-owned mode 0400 random key in the protected root
  credential directory. This is a plaintext master key on disk, not a
  plaintext enrollment; a root/full-disk attacker can decrypt the vault.
  Explicit administrator acceptance of this protection level is required.

The dedicated service account, socket peer authentication, AEAD vault,
root-owned provider marker and enrollment migration are identical. No
routine desktop keyring unlock or permanent passwordless sudo is required
in provisioned broker mode. The legacy keyring remains a supported opt-in
recovery/migration provider. No automatic key conversion or deletion.

## Monitor-off limitations

A compositor that removes the physical output or crashes during portal
Start cannot be repaired by a JPEG or transport change. No hardware dummy,
private compositor API, headless login substitution, or unrestricted screen
capture is required or silently enabled. Virtual monitor sources extend the
desktop and do not establish access to the original physical workspace.
The current release can detect portal backend disappearance earlier, but
does not resolve the upstream GNOME crash. Existing-session monitor-off
capture requires actual device acceptance. Do not advertise universal
unattended viewing until a supported path is verified.

References: https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.ScreenCast.html
and https://www.freedesktop.org/software/systemd/man/250/systemd.exec.html

## Fresh provisioning utility

`deploy/credentials/provision-broker.sh --fresh UID VERIFIED_ARTIFACT_DIR`
installs the three binaries and per-UID credential broker from a separately
authenticated, root-staged release. The administrator must explicitly confirm
the user has no prior AllMy enrollment. The tool verifies local checksums,
requires runtime libraries already installed, chooses TPM or host protection
on new modern systemd installations, and requires `--allow-legacy-key` for
systemd 247–249. It refuses existing keys, accounts, vaults or conflicting
shared files. It selects broker-v1 only after successful real socket activation
and an empty-vault request by the desktop UID. On a partial failure it leaves
unselected provisioning for administrator review rather than destroying state.
Do not use this tool for existing devices, upgrade, or migration. The full
graphical installer and automated runtime dependency installation are not
implemented. Actual systemd host provisioning tests are still required.

## Native X11 and isolated portal lifetime

The native X11 route is opt-in on the local GUI while disconnected. Consent
is bound to the enrollment identity; unpair removes it. The agent verifies
the logind session type, active/unlocked local seat, exact local Display,
Unix socket transport, primary monitor geometry and supported BGRx format.
It captures with XCB GetImage (not XShm), never via Xwayland. Monitor changes,
session loss, cancellation or a consumer error end capture. Unsupported
configurations retain the ordinary portal route. No input capability is
requested or enabled. The desktop runtime also needs libxcb-randr0.

Each portal attempt has a private session-bus client. Disconnect cancels
its session by the documented portal lifetime contract; no competing
Request.Close/Session.Close calls are sent after an unfinished Start.
A newly granted token may be saved even if opening PipeWire fails.
This is lifecycle hardening, not a demonstrated fix for GNOME 46.2 crashes.
RemoteDesktop portal input permissions are deferred to the Remote Input
phase; GNOME Desktop Sharing is not silently enabled.

The agent retains AppIndicator / StatusNotifier for working tray hosts.
A visible main-window capture notice and Stop button remain available if
the host disappears. A missing desktop tray host cannot be created by a
StatusNotifierItem; no shell extensions are enabled or installed by the agent.
The actual Wayland monitor-off issue remains an acceptance blocker.

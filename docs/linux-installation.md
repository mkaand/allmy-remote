# Linux installation and removal (preview)

The matching master CI run provides `allmy-remote-linux-installer` alongside
the unchanged Linux/Windows binary artifacts. It contains GUI, CLI, broker,
provisioning templates, desktop entry, compatibility DEB and the corresponding
upstream/source archives and build recipe. The CI job prints the SHA-256 of
`INSTALL-SHA256SUMS`. Artifacts expire after seven days; archive the verified
bundle for rollback and removal. No claim of reproducible bit-identical builds
or publisher signatures. Trust the canonical repository, exact successful
master workflow and independent manifest digest, not checksums obtained only
from the archive itself.

## Fresh installation

Current automated installer targets amd64 Ubuntu jammy/noble and corresponding
Zorin bases. One desktop user, running systemd, working graphical session.
Other distributions need separately reviewed dependencies. Do not use this
fresh installer over an existing agent/broker/keyring enrollment.

As the desktop user, first revoke and remove any previous enrollment. For old
manual installations follow the selective inventory/removal procedure below.
Administrator: obtain the archive from the reviewed CI run, stage its regular
files in a root-owned, non-writable-by-users directory under /opt or /root,
verify the externally obtained manifest digest and all files before executing
any code as root. Do not run an installer directly from a user-writable
Downloads directory. Example with locally supplied verified digest:

```sh
cd /opt/allmy-verified
sha256sum INSTALL-SHA256SUMS
sha256sum --strict -c INSTALL-SHA256SUMS
sudo python3 -I /opt/allmy-verified/install-linux.py install --uid "$(id -u)" \
  --bundle /opt/allmy-verified --manifest-sha256 VERIFIED_MANIFEST_SHA256
```

The digest placeholder must be replaced with the independently verified value.
Use `--portal-backport` only after explicit approval of the GNOME compatibility
package. This installs runtime libraries through normal authenticated APT,
uses the existing reviewed fresh broker provisioner, installs application
menu entry and binaries, and creates a root-controlled install record.
The provisioner selects TPM or host protection and refuses implicit legacy
downgrade; `--allow-legacy-key` is a separate explicit opt-in. No routine
passwordless sudo, autologin, GSettings reset, extension installation, HDMI
dummy or firmware modification. Existing desktop portal backend and tray
host must work. System packages may receive necessary dependency upgrades;
no package removals are authorized by the installer.

No automatic pairing, autostart activation or Remote Ready Mode activation.
Log in, launch the agent, use a new enrollment grant, then optionally enable
startup and Remote Ready Mode in the GUI. First native screen sharing consent
is still required. A partial installation stops with a pending root-owned
record; reconcile the recorded state rather than blindly rerunning or
deleting system files. Never run the agent itself as root.

## GNOME compatibility backport

The only supported compatibility target is installed amd64 Noble
`xdg-desktop-portal-gnome 46.2-0ubuntu1`. The CI recipe pins the official
Ubuntu source and packaging archive hashes and the GNOME upstream patch
7c440350b17a6007d2054db741340993b6e9aac7. It produces
`46.2-0ubuntu1+allmy1`. The backport is not a new GNOME version or
official Ubuntu package. One successful reference-device restore test does not
prove the historical Start crash is fixed; upstream/root-cause verification
remains partial.

The installer requires the exact original package to be available for rollback,
downloads it via authenticated APT before installing, checks package metadata
and does not pin or hold the package. A newer Noble repository version causes
the backport to be skipped; prefer normal official updates (the newer version
is not assumed to contain the specific patch). An unknown installed version,
missing GNOME backend or non-Noble base is never patched automatically.
A user-authorized normal logout/reboot activates the backend; no automatic
session restart. Restore the original package when necessary using:

```sh
sudo python3 -I /opt/allmy-verified/install-linux.py rollback-portal
```

Rollback refuses an unknown/newer installed version and refuses when a newer
repository package is available. Reboot/logout afterward. Normal APT updates
remain enabled. Source material, license files within the upstream source and
Debian packaging, patch and buildinfo accompany the binary bundle.

## Remove application

For installs made by this installer, revoke the device in the dashboard,
exit the agent, then as the same logged-in user run:

```sh
/usr/local/bin/allmy-agent wipe-local --confirm-revoked
```

If the legacy keyring is locked, unlock it normally; the wipe refuses an
ambiguous/different enrollment. It clears the selected enrollment, local
restore token and known app preferences and removes only app-owned autostart.
It does not erase the shared portal permission database. Without a locally
stored restore token a new enrollment requests native screen selection.
The CLI cannot revoke the remote dashboard device itself. Do not proceed if
local wipe fails. Then the administrator runs:

```sh
sudo python3 -I /opt/allmy-verified/install-linux.py uninstall --uid "$(id -u)" --confirm-local-wipe
```

The installer verifies the record, empty broker, installed file digests and
single-user provisioning before disabling the exact socket/service and removing
the known binaries, unit files, vault/key and service account. It deliberately
retains shared system credential secret, keyring, portal store, other desktop
settings, runtime packages and portal backport/rollback material. Portal
rollback is a separate operation. Unknown/changed files or multi-user
provisioning require administrator reconciliation, never global purge.

Older manually provisioned deployments lack this installer record. Inventory
and verify their exact paths and enrollment first, use the same local
wipe command from a verified matching binary, then remove only proven
application-owned components. Do not apply the installer uninstaller to
unrecorded deployments. Old backups may contain secrets; retain or remove
selectively under separate authorization. Do not delete a whole keyring,
permission store or systemd host credential secret.

## Acceptance

CI checks policy, checksum boundaries, builds the narrow package and packages
the matching agent artifacts. Real systemd provisioning, tray host, reboot,
default automatic lock, native permission persistence, monitor wake/sleep,
manual lock and browser stability require physical clean-agent acceptance.
A normalized existing OS test is not a pristine OS install.

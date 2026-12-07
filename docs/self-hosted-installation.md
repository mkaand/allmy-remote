# Fresh self-hosted installation (schema 5)

AllMy Remote is a development preview. These are reviewed manual setup and acceptance steps, not a one-command installer. The reference host passed schema-5 migration and updater acceptance; an independent clean-host end-to-end installation has not yet been accepted. Use your own domain, administrator credentials, local configuration and access policy. Do not copy configuration or state from another installation.

## 1. Server foundation

- Use a Linux amd64 host, supported Docker Engine and Compose v2. The optional automatic updater additionally requires systemd, Python 3 (standard library and SQLite), and the local Docker socket. Verify that the fixed project name, volume, network and loopback port 18081 are unused. The current updater intentionally supports one fixed deployment per host.
- Choose an official, immutable GHCR release with schema label 5. Resolve the public preview manifest and validate its exact digest, configuration descriptor, source, revision, version, sequence and linux/amd64 platform using the updater's registry/image verification functions. Pull by digest, not mutable tag. Detect the actual Docker image store rather than equating config and manifest IDs.
- For a new deployment, explicitly create the dedicated named volume allmy-remote-preview_preview-data and network allmy-remote-preview_default after confirming they do not exist. Never reuse or initialize unidentified existing data. Adapt deploy/updater/compose.example.yml in a private directory: set your actual trusted HTTPS origin, specify the verified immutable image via image.json, retain the fixed project/service, loopback mapping, external resources, UID/GID 65532:65532 and all resource/security settings. Do not copy placeholder values or expose port 18081 publicly.
- On a truly empty volume, run the initializer through that same Compose configuration using protected stdin (no password on the command line, in files or logs): docker compose ... run --rm -T --interactive --no-deps server init-admin. Here the ellipsis denotes your actual private Compose options, not literal shell syntax. Docker seeds /data/state from the image. The initializer creates schema 5 and one administrator. If data already exists, stop and assess it; never overwrite it or run migration as part of a fresh install.
- Start only the server with Compose up -d --no-build --pull never. Verify actual immutable runtime identity, health/readiness, live schema 5 and integrity, private file ownership and modes, authentication denial and all seven disabled media routes.
- Configure your own reviewed HTTPS reverse proxy and access control, with loopback backend and protected origin. Keep forwarded client IP disabled unless the trusted proxy contract is verified. No public backend bind. See deployment-preview.md for proxy safety details.

## 2. Optional automatic updater bootstrap

The server may run without the optional updater. Installing the updater is a separate root-level host setup; follow automatic-updater.md and use the exact reviewed schema-5 updater source.

- Set up /etc/allmy-remote/updater (0700 root:root), private files (0600), empty.env, docker/config.json containing only an empty JSON object, the private Compose file and immutable image override. Keep an install-journal.json guard during incomplete setup.
- Render the exact Compose configuration using the documented Runtime.compose options. Validate it using compose_contract and pin the returned image-independent fingerprint and actual Docker volume mountpoint in config.json. Never copy the reference host fingerprint. Derive the accepted release identity using Registry.get, image_store and image_release, and initialize release-state.json with current set to that verified identity and previous=null only after actual runtime acceptance. Do not invent digests or bypass validation.
- Install the reviewed service/timer units; verify the real systemd sandbox exposes the actual SQLite volume read-only to the updater while the container retains its own write access. Verify actual read-only mount enforcement and that the updater cannot create root-owned SQLite sidecars. Never weaken the sandbox to make checks pass.
- Complete isolated update and recovery acceptance before allowing automatic replacement on a new host. Finalize the install journal durably only after bootstrap is accepted. Under the real service-equivalent sandbox, check-only must return NO_UPDATE when the accepted image equals preview; otherwise stop and assess the discrepancy. Run one normal service invocation and verify NO_UPDATE without recreation or accepted-state change.
- Correlate successful completed oneshot execution via journal _SYSTEMD_INVOCATION_ID, not the inactive unit's current InvocationID. Enable and start the supplied timer only after acceptance. Check enabled and active state, OnBootSec=5min and OnUnitInactiveSec=5min, NextElapseUSecMonotonic while waiting and systemctl list-timers. Do not require a realtime next trigger. Account for a currently running oneshot. Record each assertion separately.
- Keep recovery evidence private. No routine database backups, automatic schema migration, broad Docker prune, or deletion of unverified images. See the updater contract for rollback and single-image retention.

## 3. Clients

Download the complete matching Windows/Linux CI build set and verify SHA256SUMS and the release manifest. Use the server's own HTTPS origin and a single-use grant from its dashboard. Windows stores credentials using DPAPI; Linux requires a working Secret Service/keyring and the GTK3/Ayatana runtime. Start with presence and telemetry only. Production remote screen viewing remains disabled.

## Existing schema-4 installation?

This fresh-install guide does not apply to an existing schema-4 database. Use the separately reviewed migration and recovery procedure in schema-5-development.md. Never initialize a new administrator over existing data or run a schema-4 image on schema 5.

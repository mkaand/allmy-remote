# Isolated development preview

This guide is for isolated local development, not a persistent Internet-facing deployment. For a new schema-5 self-hosted server and optional automatic updater, see [fresh self-hosted installation](self-hosted-installation.md). Native Windows and Linux presence clients exist; production remote media, input, file management, terminal, clipboard and MFA remain unavailable. Do not expose the isolated preview port publicly.

## Prerequisites and isolation

- Use a dedicated project checkout and Compose project. Confirm the source commit and disk capacity before building. Build only this project, never prune unrelated Docker images, volumes or containers.
- Docker Engine and Compose v2 on Linux. Use the included compose.preview.yml. Its host binding is fixed to 127.0.0.1; ALLMY_PREVIEW_PORT selects only the host port (default 18080). Check for a port conflict before starting.
- The volume is mounted at /data; SQLite lives in the private child /data/state (0700, UID 65532). The child is seeded from the image on first use. The application continues to reject unsafe data-directory and database permissions. Do not chmod the volume root recursively. This is a fresh-deployment layout; if an earlier experimental volume contains /data/core.sqlite, stop and back it up before a separately reviewed migration. Never initialize a new empty database over existing data.
- Separate persistent named volume, non-root UID 65532, read-only root filesystem, all Linux capabilities dropped, no-new-privileges, bounded logs. Do not mount the Docker socket, host root, or other project directories.
- The preview has a 256 MiB container ceiling and 64 PID limit; these are safety caps, not measured consumption. Keep configuration and credentials outside Git.
- Access from the server itself or an authorized SSH local-forwarding tunnel to localhost using the same local port. Use the exact configured origin. A localhost browser may accept Secure cookies over loopback HTTP; if the browser rejects them, use separately configured private trusted HTTPS, not insecure cookies or public exposure. Real Safari/iOS acceptance remains pending.
- Use a strong unique password from a password manager. Initialize it only once with the init-admin command using protected stdin, before starting the service; no default password, no command-line password, no password in a file or transcript. For example from a trusted Bash terminal, read without echo, pass through printf, and unset the variable immediately. Do not enable shell tracing. Run the initializer against the same named volume.
- Start with docker compose -f compose.preview.yml build, then initialize the administrator using docker compose -f compose.preview.yml run --rm -T --interactive --no-deps server init-admin with the protected input described above. Start with docker compose -f compose.preview.yml up -d --no-build. Check /health and /ready from loopback. Do not reuse the CI fixture or its credentials.
- Use docker compose -f compose.preview.yml stop for shutdown. Do not use down -v for normal maintenance; it deletes persisted data. The container is disposable, the volume is not.
- For a backup, stop the preview first, then copy the entire private volume (including SQLite WAL/SHM if present) to a protected location. Verify restore on a separate volume before deleting the only usable backup or changing schema. Do not back up other projects or store backups in Git.

## Manual acceptance after isolated deployment

1. Access from the approved local path, sign in with the initialized administrator. Expected: dashboard, empty or authorized device registry.
2. Toggle the AllMy light/dark switch and Auto; reload. Expected: manual choice persists and Auto follows the system.
3. Verify mobile-width layout without horizontal overflow; real iPhone Safari is a separate acceptance step when a private access method is available.
4. Generate a mock enrollment grant; expected: single-use secret and five-minute expiration. Only pass to an authorized test client. Do not paste secrets in issues or chat transcripts.
5. Verify online/offline and revoke with an authorized mock client if one is available; CI already tests these paths. Native Windows and Linux hardware acceptance is separate from CI.
6. Sign out; expected: login screen and protected API returns unauthorized.
7. Verify service restart, volume persistence, no public bind, and measured idle CPU/RAM on the actual deployment. Report measurements, not assumptions.

## Gates

Automated CI includes Go race tests, dependency checks, browser acceptance and a disposable Compose persistence fixture. CI success is not equivalent to server deployment or manual acceptance. Production requires further security review, MFA, trusted TLS and reviewed confidentiality/consent designs before enabling remote access.

## Optional trusted-proxy address disclosure

The isolated preview does not require external IP. Default: unset `ALLMY_TRUSTED_PROXY_IP`, which ignores all forwarded client addresses. If a separately reviewed proxy deployment enables this feature, verify the exact TCP peer as seen by the container and ensure that only the authorized proxy can forward untrusted requests on that path. Configure the proxy to overwrite `X-AllMy-Client-IP` with the verified client address, never with a request header or an appended forwarding chain. An example Nginx directive, only after verifying its real-IP configuration, is `proxy_set_header X-AllMy-Client-IP $remote_addr;`. This must be effective in the actual device-channel location, not merely an unused template. Set the environment variable to the exact observed private/loopback peer, not a subnet. Test spoofed headers from both the edge and direct-origin paths, duplicate headers, and absence of the trusted header. If origin isolation or overwrite cannot be established, leave the feature off. A public edge policy does not itself prevent direct-origin bypass. Keep all site-specific proxy configuration outside Git. Do not expose the backend port.

## Persistent recovery policy

For a separately approved persistent deployment, use a local Compose override setting `services.server.restart: unless-stopped` and verify the effective policy with Docker inspect. The disposable checked-in preview intentionally uses `restart: no`. Docker must be enabled at boot; a deliberately stopped container remains stopped. Verify recovery with an authorized maintenance window and an already connected agent. Do not reboot unrelated infrastructure without approval.

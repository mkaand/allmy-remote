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

Pairing requires a Linux-capable server. The current schema-4 production server
rejects Linux enrollment. Do not test pairing against production until the
server contract and separately approved database migration are ready. The
existing host updater must continue rejecting incompatible schemas.

GTK3 GUI, tray, appearance and opt-in autostart are not yet implemented.

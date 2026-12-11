# Remote Ready Mode (GNOME Wayland preview)

This optional local GUI preference defaults to Off and is scoped to the current
enrollment. Enabling requires explicit local confirmation that automatic idle
locking will be inhibited while the agent is running. This is not a lock bypass.
Manual lock, inactive/unknown sessions, compositor shield and portal consent
remain enforced. No synthesized input, unlock call, GSettings write, root
privilege, X11 fallback or credential change is introduced.

The controller uses a private session bus with the GNOME SessionManager idle
inhibitor (flag 8 only), Mutter IdleMonitor, and DisplayConfig PowerSaveMode.
The system's existing idle-delay is read, never modified. A zero delay preserves
Never. Other application inhibitors conservatively prevent managed display
sleep. Only a display Off transition owned by this controller may be restored.
The controller revalidates the pinned unlocked local Wayland session and
service owners, rejects active or unknown ScreenShield state, and releases its
inhibitor on lock, disable, disconnect, exit or native failure. Automatic retry
while opted in is bounded; after manual unlock it can become ready again.

Wake occurs only after authenticated viewer proof and before portal capture.
The display stays awake during viewing and the configured idle period after
viewing. Local input also wakes controller-owned sleep. A power change must
read back the intended state. Unsupported or externally changed power states
are not overridden. The controller is paused on failure and standard portal
security checks remain independent. The GUI reports mode state separately.

Capability discovery no longer depends on temporary lock state; actual
eligibility is checked per request before approval and again by capture.
A supported dashboard capability does not mean a locked desktop is viewable.

This preview uses bounded one-second observations while opted in; no native
controller/timer while disabled. Real hardware wake, physical display power
saving, restore consent persistence, manual lock during capture, tray and
resource use require device acceptance. The D-Bus power property alone is not
proof that a physical monitor sleeps. No remote access to a manually locked
desktop is supported.

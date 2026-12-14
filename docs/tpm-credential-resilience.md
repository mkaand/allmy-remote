# OP-86: TPM credential resilience (backlog)

Owner-provided incident note, 2026-12-13. Separate from OP-85 Remote Terminal.
No TPM policy or installed machine is changed by this document.

## Incident and local recovery

After a legitimate UEFI db certificate update, a Linux agent using host +
TPM2 credentials bound to PCR 7 failed to unseal its broker credential.
Reported errors included "Failed to unseal secret using TPM2: Operation not
permitted", "Failed to set up credentials: Protocol error",
status=243/CREDENTIALS, credential broker unavailable, and
service-start-limit-hit. Pre-update PCR measurements were unavailable.
TPM policy incompatibility is a high-confidence explanation, not a
measured before/after PCR comparison.

Owner reports local recovery closed and accepted (11/11 tests):
revoked old enrollment, secured old credential/vault backup, preserved
installed binaries and broker account, generated a new 256-bit host +
TPM2 credential with explicit PCR 7 policy, verified decryption and
authenticated broker access, and paired again. This is incident history,
not authorization to add an automatic backup or recovery mechanism.

## Permanent requirements

1. Evaluate the security and availability tradeoffs of fixed PCR 7.
2. Evaluate signed or authorized PCR policies.
3. Evaluate secure resealing before legitimate firmware updates.
4. Design explicit, secure credential recovery.
5. Explain broker credential failure in the local GUI.
6. Handle service-start-limit without uncontrolled restart loops.
7. Support safe re-enrollment without uninstalling the application.
8. Test simulated BIOS/UEFI/db/dbx updates and policy mismatch.

Acceptance: legitimate firmware security updates must not leave the agent
permanently offline. Secure recovery must remain possible without silently
weakening credential protection or permitting unauthorized use of old
device credentials. Removing PCR 7, weakening TPM protection, or falling
back to plaintext is NOT approved. Verify actual platform/systemd/TPM
capabilities before choosing an architecture. Include negative tests for
unapproved measured boot state, revoked identity and wrong recovery
authorization. Apply the same requirements to future Linux privileged
helper credentials. Implementation, firmware testing and policy changes
require their own review after OP-85.

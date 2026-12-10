#!/usr/bin/env bash
# Fresh broker provisioning only. Never run against an existing enrollment.
set -euo pipefail
umask 077

die() { printf '%s\n' "$*" >&2; exit 1; }
choose_mode() {
    local version=$1 tpm=$2 allow_legacy=$3
    [[ "$version" =~ ^[0-9]{3,4}$ ]] || return 1
    if (( version >= 250 )); then
        if [[ "$tpm" == yes ]]; then printf 'tpm\n'; else printf 'host\n'; fi
    elif (( version >= 247 )) && [[ "$allow_legacy" == yes ]]; then
        printf 'legacy\n'
    else
        return 1
    fi
}
if [[ "${1:-}" == --test-selection && $# == 4 ]]; then
    choose_mode "$2" "$3" "$4"
    exit
fi

[[ $# == 3 || $# == 4 ]] || die 'Usage: provision-broker.sh --fresh UID VERIFIED_ARTIFACT_DIR [--allow-legacy-key]'
[[ "$1" == --fresh && "$2" =~ ^[1-9][0-9]{0,8}$ ]] || die 'Explicit fresh provisioning and numeric UID required'
[[ $# == 3 || "$4" == --allow-legacy-key ]] || die 'Unknown option'
[[ $EUID == 0 ]] || die 'One-time administrator provisioning required'
uid=$2
desktop_user=$(getent passwd "$uid" | cut -d: -f1)
[[ -n "$desktop_user" && $(id -u "$desktop_user") == "$uid" ]] || die 'Desktop UID not found'
[[ $(uname -m) == x86_64 ]] || die 'Requires Linux amd64'
[[ -d /run/systemd/system ]] || die 'Requires running systemd'
source_dir=$(realpath -e -- "$3")
templates=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
# Administrator must stage the separately authenticated release archive
# in a root-controlled directory. Never execute a user-writable artifact.
protected_dir() {
    local path=$1 mode
    while :; do
        [[ -d "$path" && ! -L "$path" && $(stat -c '%u' "$path") == 0 ]] || return 1
        mode=$(stat -c '%a' "$path")
        (( (8#$mode & 0022) == 0 )) || return 1
        [[ "$path" == / ]] && break
        path=$(dirname -- "$path")
    done
}
protected_file() {
    local path=$1 mode
    [[ -f "$path" && ! -L "$path" && $(stat -c '%u:%h' "$path") == 0:1 ]] || return 1
    mode=$(stat -c '%a' "$path")
    (( (8#$mode & 0022) == 0 ))
}
protected_dir "$source_dir" || die 'Artifact directory must be root-controlled'
protected_dir "$templates" || die 'Provisioning templates must be root-controlled'
for f in allmy-credential-broker allmy-agent allmy-remote SHA256SUMS BUILD-INFO; do
    protected_file "$source_dir/$f" || die 'Unsafe release file'
done
for f in allmy-remote-credential@.service allmy-remote-credential@.socket allmy-remote-credential-legacy.conf; do
    protected_file "$templates/$f" || die 'Unsafe provisioning template'
done
# Parse only the expected three binary entries, not arbitrary manifest paths.
(
    cd "$source_dir"
    [[ $(wc -l < SHA256SUMS) == 3 ]]
    for f in allmy-credential-broker allmy-agent allmy-remote; do
        [[ $(grep -Ec "^[a-f0-9]{64}  $f$" SHA256SUMS) == 1 ]]
    done
    sha256sum --strict -c SHA256SUMS >/dev/null
    grep -qx 'platform=linux/amd64' BUILD-INFO
) || die 'Artifact verification failed'
for f in allmy-agent allmy-remote; do
    # Check dynamic dependencies without running the agent as root.
    if ldd "$source_dir/$f" | grep -q 'not found'; then die 'Missing desktop runtime libraries'; fi
done
version=$(systemctl --version | awk 'NR==1 {print $2}')
tpm=no
if command -v systemd-creds >/dev/null && systemd-creds has-tpm2 >/dev/null 2>&1; then tpm=yes; fi
allow=no
[[ $# == 3 ]] || allow=yes
mode=$(choose_mode "$version" "$tpm" "$allow") || die 'Unsupported systemd or legacy key protection not approved'
printf 'Credential key protection: %s\n' "$mode"
if [[ "$mode" == host ]]; then
    printf '%s\n' 'TPM unavailable: new vault will use host-bound encryption, not TPM protection.'
elif [[ "$mode" == legacy ]]; then
    printf '%s\n' 'Legacy mode: master key protected by root-only file permissions; no TPM or disk-compromise protection.'
fi

for dir in /etc /etc/systemd/system /usr/local /var/lib /run; do
    protected_dir "$dir" || die 'Unsafe system directory'
done
for dir in /etc/allmy-remote /etc/allmy-remote/credentials /usr/local/libexec /usr/local/bin; do
    if [[ -e "$dir" || -L "$dir" ]]; then
        protected_dir "$dir" || die 'Unsafe existing installation directory'
    else
        install -d -o root -g root -m 0755 "$dir"
    fi
done
creds=/etc/allmy-remote/credentials
account=allmy-cred-$uid
service=allmy-remote-credential@$uid.service
socket=allmy-remote-credential@$uid.socket
dropin=/etc/systemd/system/$service.d
state=/var/lib/allmy-remote-cred-$uid
for path in "$creds/$uid.mode" "$creds/$uid.key" "$creds/$uid.key.cred" "$state" "$dropin" "/run/allmy-remote-credentials/$uid.sock"; do
    [[ ! -e "$path" && ! -L "$path" ]] || die 'Existing or partial provisioning; do not replace keys or migrate automatically'
done
if getent passwd "$account" >/dev/null || getent group "$account" >/dev/null; then die 'Existing broker account; manual reconciliation required'; fi
# Shared files may already belong to another provisioned UID. Refuse updates.
install_shared() {
    local src=$1 dst=$2 mode=$3
    if [[ -e "$dst" || -L "$dst" ]]; then
        protected_file "$dst" && cmp -s "$src" "$dst" || die 'Conflicting shared installation; use reviewed upgrade'
    else
        install -o root -g root -m "$mode" "$src" "$dst"
    fi
}
install_shared "$source_dir/allmy-credential-broker" /usr/local/libexec/allmy-credential-broker 0755
install_shared "$source_dir/allmy-agent" /usr/local/bin/allmy-agent 0755
install_shared "$source_dir/allmy-remote" /usr/local/bin/allmy-remote 0755
install_shared "$templates/allmy-remote-credential@.service" /etc/systemd/system/allmy-remote-credential@.service 0644
install_shared "$templates/allmy-remote-credential@.socket" /etc/systemd/system/allmy-remote-credential@.socket 0644
# No provider marker until the actual socket and decrypted vault are verified.
# Failure leaves only unselected provisioning; no enrollment is deleted.
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$account"
if [[ "$mode" == legacy ]]; then
    dd if=/dev/urandom of="$creds/$uid.key" bs=32 count=1 status=none
    chmod 0400 "$creds/$uid.key"
    install -d -o root -g root -m 0755 "$dropin"
    install -o root -g root -m 0644 "$templates/allmy-remote-credential-legacy.conf" "$dropin/10-key.conf"
else
    seal=host
    [[ "$mode" != tpm ]] || seal=host+tpm2
    # Never downgrade if TPM sealing fails after capability selection.
    head -c 32 /dev/urandom | systemd-creds encrypt --with-key="$seal" --name=vault-key - "$creds/$uid.key.cred"
    chmod 0400 "$creds/$uid.key.cred"
fi
systemctl daemon-reload
systemctl enable --now "$socket"
# Non-root client, no network or key output. Check exact empty enrollment.
runuser -u "$desktop_user" -- python3 - "$uid" <<'PY'
import json, socket, struct, sys
s=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM)
s.settimeout(8)
s.connect('/run/allmy-remote-credentials/'+sys.argv[1]+'.sock')
_, peer, _=struct.unpack('3i',s.getsockopt(socket.SOL_SOCKET,socket.SO_PEERCRED,12))
assert peer == 0
data=b'{"operation":"get","enrollment":{}}'
s.sendall(struct.pack('!I',len(data))+data)
def read(n):
    out=b''
    while len(out)<n:
        part=s.recv(n-len(out))
        if not part: raise RuntimeError('broker closed')
        out+=part
    return out
n=struct.unpack('!I',read(4))[0]
assert 0<n<=32768
r=json.loads(read(n))
assert r['ok'] is True and not any(r['enrollment'].values()) and not r.get('restore')
PY
systemctl is-active --quiet "$service" || die 'Broker activation not verified'
# Atomic marker publication, no overwrite.
tmp=$(mktemp "$creds/.mode-XXXXXX")
printf 'broker-v1\n' > "$tmp"
chmod 0644 "$tmp"
ln "$tmp" "$creds/$uid.mode"
rm "$tmp"
printf '%s\n' 'Fresh broker provisioned; launch AllMy Remote as the desktop user and pair. No permanent sudo privilege required.'

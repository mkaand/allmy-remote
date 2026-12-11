#!/usr/bin/env bash
# Build the narrow Ubuntu Noble compatibility package. CI only, never on the client.
set -euo pipefail
export LC_ALL=C
[[ $(dpkg --print-architecture) == amd64 ]]
. /etc/os-release
[[ "$ID" == ubuntu && "$VERSION_CODENAME" == noble ]]
[[ $# == 1 ]]
out=$(realpath -m "$1")
mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cd "$work"
base=xdg-desktop-portal-gnome
archive=https://archive.ubuntu.com/ubuntu/pool/main/x/$base
fetch() { curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --retry 3 -o "$2" "$1"; }
fetch "$archive/${base}_46.2.orig.tar.xz" "${base}_46.2.orig.tar.xz"
fetch "$archive/${base}_46.2-0ubuntu1.debian.tar.xz" "${base}_46.2-0ubuntu1.debian.tar.xz"
fetch "https://gitlab.gnome.org/GNOME/xdg-desktop-portal-gnome/-/commit/7c440350b17a6007d2054db741340993b6e9aac7.patch" upstream.patch
sha256sum -c <<'SUMS'
b5c65ea25e8483502d033a613be6dc6b71883ac07f1a3e474ad18049c47d16d6  xdg-desktop-portal-gnome_46.2.orig.tar.xz
dc41ac2f5b98e669e67167ac0f44d166ea366276091717c110b9fb1a566f0fd6  xdg-desktop-portal-gnome_46.2-0ubuntu1.debian.tar.xz
856df7a66db25f2c7ead164ce9e157c9726d1050cc07c936dee965585243e53a  upstream.patch
SUMS
tar -xf "${base}_46.2.orig.tar.xz"
cd "${base}-46.2"
tar -xf "../${base}_46.2-0ubuntu1.debian.tar.xz"
mkdir -p debian/patches
test ! -s debian/patches/series
cp ../upstream.patch debian/patches/allmy-gnome-restore-close.patch
printf '%s\n' allmy-gnome-restore-close.patch >> debian/patches/series
export DEBFULLNAME='AllMy Remote compatibility build' DEBEMAIL='build@example.invalid'
dch --newversion 46.2-0ubuntu1+allmy1 --distribution noble 'Backport upstream ScreenCast dialog lifetime fix (7c44035).'
sudo mk-build-deps --install --remove --tool 'apt-get -y --no-install-recommends' debian/control
dpkg-checkbuilddeps
dpkg-buildpackage -b -us -uc -j2
deb="../${base}_46.2-0ubuntu1+allmy1_amd64.deb"
test "$(dpkg-deb -f "$deb" Package)" = "$base"
test "$(dpkg-deb -f "$deb" Version)" = 46.2-0ubuntu1+allmy1
test "$(dpkg-deb -f "$deb" Architecture)" = amd64
install -m 0644 "$deb" "$out/portal-backport.deb"
# Include source material and license/recipe for redistribution and review.
install -m 0644 "../${base}_46.2.orig.tar.xz" "$out/"
install -m 0644 "../${base}_46.2-0ubuntu1.debian.tar.xz" "$out/"
install -m 0644 ../upstream.patch "$out/"
install -m 0644 "../${base}_46.2-0ubuntu1+allmy1_amd64.buildinfo" "$out/portal.buildinfo"

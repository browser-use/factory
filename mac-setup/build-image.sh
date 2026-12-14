#!/bin/bash
# ShellCheck can also follow the sourced files with -x.
# shellcheck disable=SC1091,SC2154
# Clone a pinned clean macOS base and copy in only Apple's verified Xcode.
# The source VM is read-only. The previous image is kept as NAME-prev.
# The single-quoted commands expand inside the VM.
# shellcheck disable=SC2016
set -euo pipefail
setup_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
# shellcheck source=mac-setup/lib/config.sh
. "$setup_dir/lib/config.sh"
usage='usage: build-image.sh <ghcr.io/cirruslabs/macos-*-base@sha256:digest> <running VM with Xcode>'
if [[ ${1:-} == --help || ${1:-} == -h ]]; then printf '%s\n' "$usage"; exit 0; fi
[[ $# == 2 ]] || { printf '%s\n' "$usage" >&2; exit 2; }
load_config || { printf '%s\n' "$config_error" >&2; exit 1; }
PATH="$HOME/Applications/tart.app/Contents/MacOS:$HOME/.local/bin:$PATH:/Applications/tart.app/Contents/MacOS:/opt/homebrew/bin:/usr/local/bin"
export PATH
command -v tart > /dev/null || { echo 'STOP: install Tart with setup.sh run 4'; exit 1; }
base=$1
xsrc=$2
image=${BUILD_IMAGE_NAME:-}
if [[ ! $base =~ ^ghcr[.]io/cirruslabs/macos-[a-z0-9.-]+-base@sha256:[a-f0-9]{64}$ ]]; then
    echo 'STOP: use a Cirrus Labs macOS base image pinned by SHA-256'
    exit 1
fi
for name in "$image" "$xsrc"; do
    if [[ ! $name =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]; then
        echo 'STOP: set BUILD_IMAGE_NAME and supply a valid local Xcode source VM name'
        exit 1
    fi
done
new=$image-new
prev=$image-prev
if [[ $xsrc == "${JOB_VM_PREFIX:-mj-}"* || $xsrc == mac-build-* ||
    $xsrc == "$image" || $xsrc == "$new" || $xsrc == "$prev" ]]; then
    echo 'STOP: the Xcode source must be separate from job VMs and build images'
    exit 1
fi
log=$AGENT_HOME/logs/build-image.log
mkdir -p "$AGENT_HOME/logs"
jhome=$BUILD_TART_HOME
[ -d "$(dirname "$jhome")" ] || { echo "STOP: $(dirname "$jhome") is not mounted"; exit 1; }
mkdir -p "$jhome"
if [[ "$jhome" != "$BUILD_SOURCE_TART_HOME" && ! -e $jhome/cache && -d $BUILD_SOURCE_TART_HOME/cache ]]; then
    ln -s "$(cd "$BUILD_SOURCE_TART_HOME/cache" && pwd -P)" "$jhome/cache"
fi
st() { TART_HOME="$BUILD_SOURCE_TART_HOME" tart "$@"; }
export TART_HOME="$jhome"
images=$(st list)
state=$(awk -v n="$xsrc" '$1 == "local" && $2 == n { print $NF }' <<<"$images")
[ "$state" = running ] || { echo "STOP: $xsrc is ${state:-not a local VM}; it must be running to copy Xcode from it"; exit 1; }
images=$(tart list --quiet)
if grep -Fxq -- "$new" <<<"$images"; then echo "STOP: $new exists (an earlier run's copy); look at it, then tart delete $new"; exit 1; fi

started=""
cloned=""
# stops the VM this script started, bounded: tart stop in the background, up to 90 s, then the PIDs this script started
# returns 0 only when tart stop succeeded and the VM ended by itself
vm_stop() {
	tart stop "$new" > /dev/null 2>&1 &
	stopper=$!
	for _ in $(seq 1 90); do
		kill -0 "$started" 2> /dev/null || kill -0 "$stopper" 2> /dev/null || break
		sleep 1
	done
	clean=yes
	if kill -0 "$started" 2> /dev/null || kill -0 "$stopper" 2> /dev/null; then
		clean=""
		kill -9 "$started" "$stopper" 2> /dev/null || true
	fi
	wait "$stopper" 2> /dev/null || clean=""
	wait "$started" 2> /dev/null || clean=""
	started=""
	[ -n "$clean" ]
}
finish() {
	rc=$?
	[ -z "$started" ] || vm_stop || true
	if [ "$rc" -ne 0 ] && [ -n "$cloned" ]; then
		tart delete "$new" > /dev/null 2>&1 && echo "deleted the unfinished $new"
	fi
}
trap finish EXIT

echo "== 1 clone $base"
tart clone "$base" "$new"
cloned=yes
tart run --no-graphics "$new" > "$log" 2>&1 &
started=$!
up=""
for _ in $(seq 1 60); do
	if tart exec "$new" true > /dev/null 2>&1; then up=yes; break; fi
	kill -0 "$started" 2> /dev/null || { echo "STOP: the VM exited while starting"; tail -20 "$log"; exit 1; }
	sleep 3
done
[ -n "$up" ] || { echo "STOP: the VM did not answer tart exec within 3 minutes (no guest agent in this image?)"; exit 1; }
tart exec "$new" sw_vers -productVersion

echo "== 2 Xcode from $xsrc"
st exec "$xsrc" /bin/bash -c 'set -o pipefail; test -d /Applications/Xcode.app && /usr/bin/xcodebuild -version | head -1'
# the stream comes from a used VM, so it is unpacked as the normal user into an empty staging folder, must hold
# exactly Xcode.app, and must verify as Apple's unmodified Xcode after each step below; only then does root move it
# to /Applications. A failed check names the stage and the files codesign reports.
verify() {
	tart exec "$new" /bin/bash -c 'cd "$HOME/xstage" && codesign --verify --deep --strict -vv -R "=anchor apple" Xcode.app > "$HOME/xverify.log" 2>&1; rc=$?; grep -v -e "^--prepared:" -e "^--validated:" "$HOME/xverify.log" | head -200; rm -f "$HOME/xverify.log"; exit $rc' \
		|| { echo "STOP: the copied Xcode.app is not Apple's unmodified Xcode ($1)"; exit 1; }
	echo "codesign after $1: Apple, unmodified"
}
st exec "$xsrc" /bin/bash -c 'cd /Applications && tar -cf - Xcode.app' | tart exec -i "$new" /bin/bash -c 'set -e; rm -rf "$HOME/xstage"; mkdir "$HOME/xstage"; tar -xf - -C "$HOME/xstage"'
tart exec "$new" /bin/bash -c 'cd "$HOME/xstage" && [ "$(ls -A | xargs)" = Xcode.app ]' || { echo "STOP: the stream held more than Xcode.app"; exit 1; }
verify "unpack"
# extended attributes go, except code signatures that Apple's anchor verifies on their own file (clear-xattrs.sh)
tart exec -i "$new" /bin/bash -c 'bash -s "$HOME/xstage/Xcode.app"' < "$setup_dir/clear-xattrs.sh"
verify "extended attributes"
tart exec "$new" /bin/bash -c 'set -e; if [ -e /Applications/Xcode.app ] || [ -L /Applications/Xcode.app ]; then echo "STOP: the base already has Xcode.app"; exit 1; fi; sudo -n mv "$HOME/xstage/Xcode.app" /Applications/Xcode.app; sudo -n chown -R root:wheel /Applications/Xcode.app; rmdir "$HOME/xstage"'
tart exec "$new" /bin/bash -c 'spctl --assess --type execute --verbose=2 /Applications/Xcode.app 2>&1'

echo "== 3 prepare"
tart exec "$new" /bin/bash -c 'set -e; sudo -n xcode-select -s /Applications/Xcode.app; sudo -n xcodebuild -license accept; sudo -n xcodebuild -runFirstLaunch; sudo -n pmset -a sleep 0 displaysleep 0 || true'
tart exec "$new" xcodebuild -version
tart exec "$new" /bin/bash -c 'set -o pipefail; swift --version 2>&1 | head -1'
tart exec "$new" /bin/bash -c 'xcrun --find appintentsmetadataprocessor && xcrun --find notarytool && xcrun --find stapler'
# the iOS simulator runtime, from Apple, for run jobs that build and test iOS apps (a few GB, downloaded once per image)
tart exec "$new" /bin/bash -c 'set -o pipefail; xcodebuild -downloadPlatform iOS 2>&1 | tail -3' || { echo "STOP: the iOS simulator runtime download failed"; exit 1; }
tart exec "$new" /bin/bash -c 'set -o pipefail; xcrun simctl list runtimes available | grep -E "^iOS "' || { echo "STOP: no available iOS simulator runtime in the image"; exit 1; }
tart exec "$new" /bin/bash -c 'echo "iPhone simulators: $(xcrun simctl list devices available | grep -c iPhone)"'
vm_stop || { echo "STOP: the VM did not shut down cleanly; the image is not used"; exit 1; }

echo "== 4 swap"
images=$(tart list --quiet)
if grep -Fxq -- "$image" <<<"$images"; then
	if grep -Fxq -- "$prev" <<<"$images"; then tart delete "$prev"; fi
	tart rename "$image" "$prev"
	echo "kept the old image as $prev"
fi
if ! tart rename "$new" "$image"; then
	images=$(tart list --quiet)
	if grep -Fxq -- "$prev" <<<"$images" && ! grep -Fxq -- "$image" <<<"$images"; then
		tart rename "$prev" "$image" && echo "put the old image back as $image"
	fi
	exit 1
fi
cloned=""
tart list
echo "image ready: $image from $base with Xcode from $xsrc"

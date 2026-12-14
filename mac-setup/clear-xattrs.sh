#!/bin/bash
# Run inside the new image VM by build-image.sh, on the staged copy of Xcode.app: removes every extended attribute
# except a code signature (the exact com.apple.cs.* names a signed file that is not Mach-O keeps its signature in),
# and keeps one of those only on a file that codesign verifies on its own against Apple's anchor, and only if taking
# that attribute away breaks the verification (so the signature uses it). Prints counts only.
# Usage (in the VM): bash clear-xattrs.sh <path to Xcode.app>
# Written for macOS bash 3.2: no arrays.
set -euo pipefail
app=${1:?usage: clear-xattrs.sh <bundle>}
[ -d "$app" ] || { echo "STOP: no bundle at $app"; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# xattr -rs prints "path: name" per attribute; -s acts on a symbolic link itself (Xcode holds a dangling one, on
# which a plain -r stops). A line with two ": " cannot be split for sure, so it stops the image.
list() {
	xattr -rs "$app" > "$tmp/list"
	if grep -q ': .*: ' "$tmp/list"; then
		echo "STOP: a path or attribute name holds \": \", so the attribute list cannot be read for sure:"
		grep ': .*: ' "$tmp/list" | head -3
		exit 1
	fi
}
signature() {
	case "$1" in
	com.apple.cs.CodeDirectory | com.apple.cs.CodeRequirements | com.apple.cs.CodeRequirements-[0-9] | \
		com.apple.cs.CodeSignature | com.apple.cs.CodeEntitlements | com.apple.cs.CodeResources) return 0 ;;
	esac
	return 1
}
list
removed=0
: > "$tmp/signed"
while IFS= read -r line; do
	path=${line%: *}
	name=${line##*: }
	if signature "$name"; then
		printf '%s\n' "$path" >> "$tmp/signed"
	else
		xattr -ds "$name" "$path"
		removed=$((removed + 1))
	fi
done < "$tmp/list"
# a signature is kept only where Apple's anchor verifies the file with it, and each attribute only if the
# verification fails without it (an attribute the signature does not use, on a Mach-O say, is just data)
verifies() { codesign --verify --strict -R "=anchor apple" "$1" 2> /dev/null; }
kept=0
dropped=0
: > "$tmp/ok"
sort -u "$tmp/signed" > "$tmp/signed.u"
while IFS= read -r path; do
	if [ -L "$path" ] || [ -d "$path" ] || ! verifies "$path"; then
		xattr -cs "$path"
		dropped=$((dropped + 1))
		continue
	fi
	# each attribute is tried on a copy of the file (ditto keeps attributes), so the file itself only loses some
	xattr -s "$path" > "$tmp/names"
	while IFS= read -r name; do
		rm -f "$tmp/try"
		ditto "$path" "$tmp/try"
		xattr -ds "$name" "$tmp/try"
		if verifies "$tmp/try"; then
			xattr -ds "$name" "$path"
			dropped=$((dropped + 1))
		else
			kept=$((kept + 1))
		fi
	done < "$tmp/names"
	rm -f "$tmp/try"
	verifies "$path" || { echo "STOP: a signed file no longer verifies after its attributes were checked"; exit 1; }
	printf '%s\n' "$path" >> "$tmp/ok"
done < "$tmp/signed.u"
# what is left must be exactly those signatures
list
while IFS= read -r line; do
	path=${line%: *}
	name=${line##*: }
	if ! { signature "$name" && grep -qxF -- "$path" "$tmp/ok"; }; then echo "STOP: an extended attribute remains: $name"; exit 1; fi
done < "$tmp/list"
echo "extended attributes removed: $removed; signature attributes kept: $kept, unused or unverified removed: $dropped"

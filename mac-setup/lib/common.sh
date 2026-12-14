#!/bin/bash
# shellcheck shell=bash
# gui_domain and LABEL_PREFIX are initialized by setup.sh.
# shellcheck disable=SC2154

sha256() {
    local sum
    sum=$(shasum -a 256 < "$1") || return 1
    printf '%s\n' "${sum%% *}"
}

valid_pin() { [[ $1 =~ ^[[:xdigit:]]{64}$ ]]; }

matches_pin() {
    local sum expected
    [[ -f $1 ]] && valid_pin "$2" || return 1
    sum=$(sha256 "$1") || return 1
    expected=$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')
    [[ $sum == "$expected" ]]
}

# Replace template markers once, without interpreting replacement text.
xml_string() {
    local value=$1
    value=${value//&/'&amp;'}
    value=${value//</'&lt;'}
    value=${value//>/'&gt;'}
    printf '%s' "$value"
}

render() {
    local line key
    while IFS= read -r line || [[ -n $line ]]; do
        while [[ $line == *@*@* ]]; do
            printf '%s' "${line%%@*}"
            line=${line#*@}
            key=${line%%@*}
            line=${line#*@}
            [[ $key =~ ^[A-Z][A-Z0-9_]*$ && ${!key+x} ]] || return 1
            xml_string "${!key}"
        done
        printf '%s\n' "$line"
    done < "$1"
}

atomic_copy() (
    local src=$1 dest=$2 mode=$3 temp
    [[ ! -d $dest ]] || return 1
    temp=$(mktemp "${dest}.XXXXXX") || return 1
    trap 'rm -f "$temp"' EXIT
    cat < "$src" > "$temp" && chmod "$mode" "$temp" && mv -f "$temp" "$dest"
)

fetch_pinned() {
    local src=$1 pin=$2 dest=$3
    valid_pin "$pin" || return 1
    case $src in
        https://*) curl -q --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --output "$dest" -- "$src" ;;
        /*) cat < "$src" > "$dest" ;;
        *) return 1 ;;
    esac && matches_pin "$dest" "$pin"
}

gui_available() { launchctl print "$gui_domain" > /dev/null 2>&1; }

job_running() {
    local status
    status=$(launchctl print "$gui_domain/$LABEL_PREFIX.$1" 2>/dev/null) &&
        [[ $status =~ state[[:space:]]*=[[:space:]]*running ]]
}

# A step can take a few seconds to reach its ready state after bootstrap.
wait_ready() {
    local attempt
    for ((attempt=0; attempt<20; attempt++)); do
        "$@" && return 0
        sleep 1
    done
    "$@"
}

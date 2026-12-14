#!/bin/bash
# shellcheck shell=bash
# The entry points use variables assigned by this library.
# shellcheck disable=SC2034

trim() {
    trimmed=${1#"${1%%[![:space:]]*}"}
    trimmed=${trimmed%"${trimmed##*[![:space:]]}"}
}

load_config() {
    local line key value trimmed config_parent number=0 keys seen=' '
    keys=' LABEL_PREFIX AGENT_HOME AGENT_FROM AGENT_SANDBOX AGENT_INSTRUCTIONS AGENT_APPROVER AGENT_APPROVAL_FROM AGENT_GATES
        BROKER_URL BROKER_CHECK_PATH AGENT_TOKEN_ITEM BROKER_HEADER_NAME BROKER_HEADER_PREFIX BROKER_HEADER_ITEM
        SSH_KEY_ONLY MAC_TOOLS_CHECK MAC_TOOLS_APP MAC_TOOLS_FDA XCODE_VERSION
        CODEX_SRC CODEX_SHA256 CODE_MODE_HOST_SRC CODE_MODE_HOST_SHA256 CROSSTALK_SRC CROSSTALK_SHA256
        JQ_SRC JQ_SHA256 UI_HARNESS UI_HARNESS_SRC UI_HARNESS_SHA256 UI_HARNESS_VERSION TART TART_SRC TART_SHA256
        GUARD FILE_DROP FILE_DROP_SRC FILE_DROP_SHA256 FILE_DROP_DIR FILE_DROP_PORT FILE_DROP_PREFIXES
        EXECONNECT_SRC EXECONNECT_SHA256 BUILD_IMAGE BUILD_IMAGE_NAME BUILD_TART_HOME BUILD_SOURCE_TART_HOME JOB_VM_PREFIX
        RULES_FILE RULES_SRC RULES_SHA256 '
    keys=${keys//$'\n'/ }
    # Only the file and these defaults supply configuration, even if the caller
    # exports a variable with the same name.
    for key in $keys; do
        unset "$key"
    done
    LABEL_PREFIX=com.example.factory
    AGENT_HOME=$HOME/.local/state/factory-mac
    AGENT_SANDBOX=workspace-write
    BROKER_CHECK_PATH='/v1/events?after=0'
    SSH_KEY_ONLY=1
    MAC_TOOLS_FDA=0
    UI_HARNESS=0
    TART=0
    GUARD=0
    FILE_DROP=0
    BUILD_IMAGE=0
    BUILD_TART_HOME=$HOME/.tart
    BUILD_SOURCE_TART_HOME=$HOME/.tart
    JOB_VM_PREFIX=mj-

    config_path=${MAC_SETUP_CONF:-$HOME/.config/factory-mac/mac-setup.conf}
    config_error="Cannot read $config_path. See mac-setup.conf.example."
    [[ -r $config_path && -f $config_path ]] || return 1
    config_parent=$(cd "$(dirname "$config_path")" && pwd -P) || return 1
    while IFS= read -r line || [[ -n $line ]]; do
        number=$((number + 1))
        trim "$line"
        case $trimmed in ''|'#'*) continue ;; esac
        config_error="$config_path line $number must use KEY=value with a known uppercase key."
        [[ $trimmed == *=* ]] || return 1
        key=${trimmed%%=*}
        [[ $key =~ ^[A-Z][A-Z0-9_]*$ && $keys == *" $key "* ]] || return 1
        config_error="$config_path line $number duplicates $key."
        [[ $seen != *" $key "* ]] || return 1
        seen="$seen$key "
        value=${trimmed#*=}
        if [[ $value == \"* || $value == *\" ]]; then
            config_error="$config_path line $number must use matching double quotes around $key."
            [[ $value == \"*\" ]] || return 1
            value=${value:1:${#value}-2}
        fi
        # Match the literal prefixes before expanding them.
        # shellcheck disable=SC2088,SC2016
        case $value in
            '~/'*) value=$HOME/${value:2} ;;
            '$HOME/'*) value=$HOME/${value:6} ;;
        esac
        if [[ $key == *_SRC && -n $value && $value != /* && $value != *://* ]]; then
            value=$config_parent/$value
        fi
        config_error="$config_path line $number contains a control character in $key."
        [[ ! $value =~ [[:cntrl:]] ]] || return 1
        printf -v "$key" '%s' "$value"
    done < "$config_path"

    for key in SSH_KEY_ONLY MAC_TOOLS_FDA UI_HARNESS TART GUARD FILE_DROP BUILD_IMAGE; do
        config_error="$key must be 0 or 1."
        [[ ${!key} == 0 || ${!key} == 1 ]] || return 1
    done
    config_error='LABEL_PREFIX must be a reverse-DNS label, such as com.example.factory.'
    local label_pattern='^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)+$'
    [[ $LABEL_PREFIX =~ $label_pattern ]] || return 1
    for key in AGENT_HOME AGENT_INSTRUCTIONS AGENT_APPROVER AGENT_GATES FILE_DROP_DIR BUILD_TART_HOME BUILD_SOURCE_TART_HOME RULES_FILE; do
        config_error="$key must be an absolute path."
        [[ -z ${!key:-} || ${!key} == /* ]] || return 1
    done
    config_error='MAC_TOOLS_APP must be empty or an absolute path ending in .app.'
    [[ -z ${MAC_TOOLS_APP:-} || $MAC_TOOLS_APP == /*.app ]] || return 1
    config_error='AGENT_HOME, BUILD_TART_HOME, and BUILD_SOURCE_TART_HOME must be nonempty.'
    [[ -n $AGENT_HOME && -n $BUILD_TART_HOME && -n $BUILD_SOURCE_TART_HOME ]] || return 1
    # Setup makes these owner-only (chmod 700): never a shared root.
    for key in AGENT_HOME FILE_DROP_DIR; do
        config_error="$key must be a dedicated directory, not / or the home directory."
        local dir=${!key:-}
        while [[ $dir == */ && $dir != / ]]; do dir=${dir%/}; done
        [[ -z ${!key:-} || ( $dir != / && $dir != "${HOME%/}" ) ]] || return 1
    done
    config_error='BROKER_URL must be an HTTP(S) base URL and BROKER_CHECK_PATH must start with /.'
    local url_pattern='^https?://[^/[:space:]?#@]+(/[^[:space:]?#]*)?$'
    [[ ( -z ${BROKER_URL:-} || ( $BROKER_URL =~ $url_pattern && $BROKER_URL != *\"* && $BROKER_URL != *\\* ) ) &&
        $BROKER_CHECK_PATH == /* ]] || return 1
    if [[ ${BROKER_URL:-} == http://* ]]; then
        local loopback_url='^http://((127[.]0[.]0[.]1|[Ll][Oo][Cc][Aa][Ll][Hh][Oo][Ss][Tt]|\[::1\])(:[0-9]+)?|::1)(/|$)'
        config_error='BROKER_URL requires HTTPS except for HTTP on 127.0.0.1, ::1, or localhost.'
        [[ $BROKER_URL =~ $loopback_url ]] || return 1
        # HTTP clients require brackets around an IPv6 address in a URL.
        case $BROKER_URL in
            http://::1|http://::1/*) BROKER_URL="http://[::1]${BROKER_URL#http://::1}" ;;
        esac
    fi
    config_error='Set BROKER_HEADER_NAME and BROKER_HEADER_ITEM together. Use letters, digits, underscores or hyphens in the header name.'
    if [[ -n ${BROKER_HEADER_NAME:-}${BROKER_HEADER_PREFIX:-}${BROKER_HEADER_ITEM:-} ]]; then
        [[ ${BROKER_HEADER_NAME:-} =~ ^[A-Za-z0-9_-]+$ && -n ${BROKER_HEADER_ITEM:-} ]] || return 1
    fi
    config_error='The proxy header and agent token must use different Keychain items.'
    [[ -z ${BROKER_HEADER_ITEM:-} || $BROKER_HEADER_ITEM != "${AGENT_TOKEN_ITEM:-}" ]] || return 1
}

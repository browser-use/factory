#!/bin/bash
# shellcheck shell=bash
# Settings and diagnostics shared with setup.sh.
# shellcheck disable=SC2034,SC2154

toml_quote() { jq -Rn --arg value "$1" '$value'; }

codex_append() {
    local backup
    mkdir -p "$HOME/.codex" || return 1
    if [[ -e $codex_config ]]; then
        backup=$(mktemp "${codex_config}.bak.XXXXXX") &&
            cp -p "$codex_config" "$backup" || return 1
    fi
    printf '\n%s\n' "$1" >> "$codex_config"
}

guard_command() {
    local executable=$BIN_DIR/codex-guard
    case $executable in
        *[!a-zA-Z0-9_./-]*)
            executable=${executable//\'/\'\\\'\'}
            printf "'%s'" "$executable" ;;
        *) printf '%s' "$executable" ;;
    esac
}

guard_metadata() {
    local command
    command=$(guard_command) &&
        "$BIN_DIR/codex-hooks" --sock "$app_socket" list 2>/dev/null |
        jq -ces --arg command "$command" '[.[] | select(.command == $command)] | first // empty'
}

check_guard() {
    [[ $GUARD == 1 ]] || { detail='GUARD=0.'; return 3; }
    local name entry verdict
    detail='Install the guard and its hook client with setup.sh run 8.'
    for name in codex-guard codex-hooks; do
        [[ -x $BIN_DIR/$name ]] && cmp -s "$BIN_DIR/$name" "$setup_dir/hooks/$name" || return 1
    done
    detail='The app-server must be running before Codex can load and trust the guard. Complete step 7 and check the hook config.'
    entry=$(guard_metadata) && jq -e '.enabled and (.trustStatus == "trusted")' <<<"$entry" > /dev/null || return 1
    detail='The installed guard did not deny followup_task. Check jq and the guard hook.'
    verdict=$(printf '%s\n' '{"tool_name":"collaborationfollowup_task"}' | "$BIN_DIR/codex-guard") &&
        jq -e '.hookSpecificOutput.permissionDecision == "deny"' <<<"$verdict" > /dev/null || return 1
    detail='Codex trusts the guard and the guard denies followup_task.'
}

apply_guard() {
    local name entry command hook_string hook_key hook_hash header block
    app_ready && command -v jq >/dev/null || return 1
    for name in codex-guard codex-hooks; do
        if [[ ! -x $BIN_DIR/$name ]] || ! cmp -s "$BIN_DIR/$name" "$setup_dir/hooks/$name"; then
            atomic_copy "$setup_dir/hooks/$name" "$BIN_DIR/$name" 755 || return 1
        fi
    done
    command=$(guard_command) && hook_string=$(toml_quote "$command") || return 1
    # Reload first so a hook already present on disk is never appended twice.
    "$BIN_DIR/codex-hooks" --sock "$app_socket" reload >/dev/null || return 1
    if ! entry=$(guard_metadata); then
        printf -v block '%s\n%s\n%s\n%s\n%s' '[[hooks.PreToolUse]]' '[[hooks.PreToolUse.hooks]]' \
            'type = "command"' "command = $hook_string" 'timeout = 5'
        codex_append "$block" && "$BIN_DIR/codex-hooks" --sock "$app_socket" reload >/dev/null &&
            entry=$(guard_metadata) || return 1
    fi
    if ! jq -e '.enabled' <<<"$entry" >/dev/null; then
        printf 'Enable the guard hook in %s before trusting it.\n' "$codex_config" >&2
        return 1
    fi
    if jq -e '.trustStatus == "trusted"' <<<"$entry" >/dev/null; then return 0; fi
    hook_key=$(jq -er '.key | strings | select(length > 0)' <<<"$entry") &&
        hook_hash=$(jq -er '.currentHash | strings | select(length > 0)' <<<"$entry") &&
        hook_key=$(toml_quote "$hook_key") && hook_hash=$(toml_quote "$hook_hash") || return 1
    header="[hooks.state.$hook_key]"
    if grep -Fxq "$header" "$codex_config"; then
        printf 'Remove the stale trust table %s from %s and rerun step 8.\n' "$header" "$codex_config" >&2
        return 1
    fi
    printf -v block '%s\n%s' "$header" "trusted_hash = $hook_hash"
    codex_append "$block" && "$BIN_DIR/codex-hooks" --sock "$app_socket" reload >/dev/null
}

ui_config() {
    local command app_path=
    [[ -e $codex_config || -L $codex_config ]] || return 1
    [[ -f $codex_config && -r $codex_config ]] && command=$(toml_quote "$BIN_DIR/ui-harness") || return 2
    if [[ -n ${MAC_TOOLS_APP:-} ]]; then
        app_path=$(toml_quote "$MAC_TOOLS_APP") || return 2
    fi
    EXPECTED_UI_COMMAND=$command EXPECTED_UI_APP=$app_path UI_APP_PATH=${MAC_TOOLS_APP:-} awk '
        BEGIN {
            app = ENVIRON["EXPECTED_UI_APP"]
            quote = sprintf("%c", 39)
            literal = quote "[^" quote "]*" quote
            string = "(\"([^\"\\\\]|\\\\.)*\"|" literal ")"
            env_key = "([A-Za-z0-9_-]+|\"[^\"\\\\]*\"|" literal ")"
            trailer = "^[[:space:]]*(#.*)?$"
        }
        # Read one string-valued environment variable and keep the rest of the line.
        function env_assignment(line,    key, value) {
            if (!match(line, "^[[:space:]]*" env_key "[[:space:]]*=[[:space:]]*"))
                return 0
            key = substr(line, 1, RLENGTH)
            sub(/^[[:space:]]*/, "", key)
            sub(/[[:space:]]*=[[:space:]]*$/, "", key)
            if (key ~ /^"/ || index(key, quote) == 1)
                key = substr(key, 2, length(key) - 2)
            line = substr(line, RLENGTH + 1)
            if (!match(line, "^" string) || seen_env[key]++)
                return 0
            value = substr(line, 1, RLENGTH)
            if (key == "BH_COMPUTER_USE_COMMAND") {
                if (value != app && value != quote ENVIRON["UI_APP_PATH"] quote)
                    return 0
                ++app_values
            }
            env_rest = substr(line, RLENGTH + 1)
            return 1
        }
        function inline_env(line) {
            while (env_assignment(line)) {
                if (env_rest ~ /^[[:space:]]*}[[:space:]]*(#.*)?$/)
                    return 1
                if (!sub(/^[[:space:]]*,/, "", env_rest))
                    return 0
                line = env_rest
            }
            return 0
        }
        /^[[:space:]]*\[[[:space:]]*mcp_servers[.]ui_harness[[:space:]]*\][[:space:]]*(#.*)?$/ {
            ++tables
            in_ui = 1
            in_env = 0
            next
        }
        app && /^[[:space:]]*\[[[:space:]]*mcp_servers[[:space:]]*[.][[:space:]]*ui_harness[[:space:]]*[.][[:space:]]*env[[:space:]]*\][[:space:]]*(#.*)?$/ {
            ++env_forms
            in_env = 1
            in_ui = 0
            next
        }
        /^[[:space:]]*\[/ {
            in_ui = in_env = 0
        }
        in_ui && /^[[:space:]]*command[[:space:]]*=/ {
            sub(/^[^=]*=[[:space:]]*/, "")
            expected = ENVIRON["EXPECTED_UI_COMMAND"]
            if (index($0, expected) == 1 && substr($0, length(expected) + 1) ~ /^[[:space:]]*(#.*)?$/)
                ++commands
            else
                conflict = 1
            next
        }
        in_ui && /^[[:space:]]*args[[:space:]]*=[[:space:]]*\[[[:space:]]*"mcp"[[:space:]]*\][[:space:]]*(#.*)?$/ {
            ++args
            next
        }
        app && in_ui && /^[[:space:]]*env[[:space:]]*=[[:space:]]*[{]/ {
            ++env_forms
            sub(/^[^{]*[{]/, "")
            if (!inline_env($0)) conflict = 1
            next
        }
        in_env && $0 !~ trailer {
            if (!env_assignment($0) || env_rest !~ trailer) conflict = 1
            next
        }
        /ui_harness/ || ((in_ui || in_env) && $0 !~ trailer) { conflict = 1 }
        END {
            if (conflict) exit 2
            if (!tables && env_forms) exit 2
            if (!tables) exit 1
            if (tables != 1 || commands != 1 || args != 1) exit 2
            if (!app) exit 0
            if (!env_forms) exit 3
            exit (env_forms == 1 && app_values == 1 ? 0 : 2)
        }
    ' "$codex_config"
}

ui_version_matches() {
    local version
    [[ -n ${UI_HARNESS_VERSION:-} ]] &&
        version=$("$BIN_DIR/ui-harness" --version 2>/dev/null) &&
        [[ $version == "$UI_HARNESS_VERSION" || $version == "ui-harness $UI_HARNESS_VERSION" ]]
}

ui_app_verified() {
    [[ -n ${MAC_TOOLS_APP:-} ]] || return 0
    detail="Build or install the Mac tools app at $MAC_TOOLS_APP."
    [[ -d $MAC_TOOLS_APP ]] || return 1
    detail="The signature on $MAC_TOOLS_APP failed codesign --verify --strict. Rebuild or re-sign the app."
    codesign --verify --strict "$MAC_TOOLS_APP" >/dev/null 2>&1
}

check_ui() {
    local rc=0
    [[ $UI_HARNESS == 1 ]] || { detail='UI_HARNESS=0.'; return 3; }
    detail='Install ui-harness in step 4 and set UI_HARNESS_VERSION to the expected version.'
    ui_version_matches || return 1
    ui_app_verified || return 1
    detail="Set [mcp_servers.ui_harness] in $codex_config to $BIN_DIR/ui-harness with args = [\"mcp\"]."
    ui_config || rc=$?
    if [[ $rc == 2 ]]; then
        detail="Fix the existing ui_harness entry in $codex_config. Use [mcp_servers.ui_harness] with the command path $BIN_DIR/ui-harness and args = [\"mcp\"]."
    fi
    if [[ $rc != 0 ]]; then
        if [[ -n ${MAC_TOOLS_APP:-} ]]; then
            detail="$detail Set BH_COMPUTER_USE_COMMAND to the string \"$MAC_TOOLS_APP\" under [mcp_servers.ui_harness.env]."
        fi
        return 1
    fi
    detail="ui-harness $UI_HARNESS_VERSION is configured for Codex MCP."
}

apply_ui() {
    local rc=0 command app_path block=
    ui_version_matches && ui_app_verified || return 1
    ui_config || rc=$?
    case $rc in
        0) return 0 ;;
        1)
            command=$(toml_quote "$BIN_DIR/ui-harness") || return 1
            printf -v block '%s\n%s\n%s' '[mcp_servers.ui_harness]' "command = $command" 'args = ["mcp"]'
            ;;
        3) ;; # The existing entry matches and only needs the env table.
        *) return 1 ;; # The existing table needs an in-place correction by its owner.
    esac
    if [[ -n ${MAC_TOOLS_APP:-} ]]; then
        app_path=$(toml_quote "$MAC_TOOLS_APP") || return 1
        printf -v block '%s%s\n%s' "${block:+$block$'\n\n'}" \
            '[mcp_servers.ui_harness.env]' "BH_COMPUTER_USE_COMMAND = $app_path"
    fi
    codex_append "$block" || return 1
    # Restart the agent and server so Codex's next turn uses the updated MCP config.
    if app_ready; then
        job_pin_tags && install_job app-server 1 && wait_ready app_ready &&
            install_job agent 1 && wait_ready job_running agent
    fi
}

file_drop_configured() {
    detail='Set FILE_DROP_DIR, FILE_DROP_PORT (1–65535) and FILE_DROP_PREFIXES (comma-separated key prefixes).'
    local part='[A-Za-z0-9][A-Za-z0-9._-]*' prefix prefix_list
    prefix="$part(/$part)*"
    prefix_list="^$prefix(,$prefix)*$"
    [[ -n ${FILE_DROP_DIR:-} && ${FILE_DROP_PORT:-} =~ ^[1-9][0-9]{0,4}$ ]] &&
        (( FILE_DROP_PORT <= 65535 )) &&
        [[ ${FILE_DROP_PREFIXES:-} =~ $prefix_list && $FILE_DROP_PREFIXES != *.part* ]]
}

connection_private() {
    local wrong
    private_dir "$CONNECTION_STATE" && private_dir "$CONNECTION_RUN" &&
        [[ -O $CONNECTION_RUN && ! -L ${CONNECTION_SOCKET%/*} ]] || return 1
    wrong=$(find "$CONNECTION_STATE" ! \( -type d -perm 0700 -o -type f -perm 0600 \) -print) &&
        [[ -z $wrong ]]
}

connection_status() {
    "$BIN_DIR/execonnect" --state-dir "$CONNECTION_STATE" --socket "$CONNECTION_SOCKET" status 2>/dev/null
}

connection_ready() {
    job_running connection && [[ -S $CONNECTION_SOCKET ]] && connection_status >/dev/null
}

file_drop_ready() {
    job_running file-drop && connection_ready &&
        [[ $(curl -q --noproxy '*' --fail --silent --max-time 5 \
            "http://127.0.0.1:$FILE_DROP_PORT/health") == ok ]]
}

check_file_drop() {
    [[ $FILE_DROP == 1 ]] || { detail='FILE_DROP=0.'; return 3; }
    file_drop_configured || return 1
    local status
    detail='Install pinned file-drop and execonnect binaries. Set FILE_DROP_SRC, FILE_DROP_SHA256, EXECONNECT_SRC, and EXECONNECT_SHA256.'
    tool_matches file-drop FILE_DROP && tool_matches execonnect EXECONNECT || return 1
    detail='FILE_DROP_DIR must be mode 0700 and cannot be a symlink.'
    private_dir "$FILE_DROP_DIR" || return 1
    detail='The execonnect state and execonnect-run directories must be mode 0700, execonnect-run must be owned by the login user, and state files must be mode 0600.'
    connection_private || return 1
    detail='The file-drop and connection jobs must be running and the local /health endpoint must return ok.'
    plist_matches file-drop && plist_matches connection && file_drop_ready || return 1
    detail='Enrol a new connection with setup.sh run 10 and send its one-time token on stdin.'
    status=$(connection_status) && grep -Fxq 'Enrollment: enrolled' <<<"$status" || return 1
    detail="File drop is healthy on 127.0.0.1:$FILE_DROP_PORT and execonnect state is private."
}

apply_file_drop() (
    local stage name prefix status enroll_restart=0 drop_restart=0
    file_drop_configured && gui_available || return 1
    stage=$(mktemp -d "${TMPDIR:-/tmp}/factory-mac-file-drop.XXXXXX") || return 1
    trap 'rm -rf "$stage"' EXIT
    for prefix in FILE_DROP EXECONNECT; do
        case $prefix in FILE_DROP) name=file-drop ;; EXECONNECT) name=execonnect ;; esac
        if ! tool_matches "$name" "$prefix"; then stage_tool "$name" "$prefix" "$stage" || return 1; fi
    done
    # execonnect can chmod ctl to 0770. The private parent protects the socket from startup.
    mkdir -p "$BIN_DIR" && make_private_dir "$FILE_DROP_DIR" &&
        make_private_dir "$AGENT_HOME/logs" && make_private_dir "$CONNECTION_STATE" &&
        make_private_dir "$CONNECTION_RUN" && connection_private &&
        mkdir -p "${CONNECTION_SOCKET%/*}" || return 1
    if [[ -f $stage/file-drop ]]; then
        atomic_copy "$stage/file-drop" "$BIN_DIR/file-drop" 755 || return 1
        drop_restart=1
    fi
    if [[ -f $stage/execonnect ]]; then
        atomic_copy "$stage/execonnect" "$BIN_DIR/execonnect" 755 || return 1
        enroll_restart=1
    fi
    install_job file-drop "$drop_restart" && install_job connection "$enroll_restart" &&
        wait_ready file_drop_ready && connection_private && status=$(connection_status) || return 1
    if grep -Fxq 'Enrollment: unenrolled' <<<"$status"; then
        local secret_value
        [[ ! -t 0 ]] || printf '%s\n' 'Enter the one-time execonnect enrolment token on stdin.' >&2
        read_secret_line && {
            printf '%s\n' "$secret_value" | "$BIN_DIR/execonnect" --state-dir "$CONNECTION_STATE" \
                --socket "$CONNECTION_SOCKET" enroll >/dev/null 2>&1
        } || return 1
        unset secret_value
        status=$(connection_status) || return 1
    fi
    grep -Fxq 'Enrollment: enrolled' <<<"$status" && connection_private
)

check_image() {
    [[ $BUILD_IMAGE == 1 ]] || { detail='BUILD_IMAGE=0.'; return 3; }
    detail="Build the configured Tart image with $setup_dir/build-image.sh <pinned base image> <running Xcode source VM>."
    [[ -n ${BUILD_IMAGE_NAME:-} ]] &&
        TART_HOME=$BUILD_TART_HOME tart list --quiet | grep -Fx -- "$BUILD_IMAGE_NAME" >/dev/null || return 1
    detail="Tart image $BUILD_IMAGE_NAME exists in $BUILD_TART_HOME."
}

check_rules() {
    if [[ -z ${RULES_FILE:-}${RULES_SHA256:-}${RULES_SRC:-} ]]; then detail='Rules are not configured.'; return 3; fi
    detail='Set RULES_SRC to the locally approved rules file, RULES_FILE to the destination, and RULES_SHA256 to the approved digest.'
    [[ -n ${RULES_FILE:-} && ${RULES_SRC:-} == /* ]] && valid_pin "${RULES_SHA256:-}" || return 1
    detail="Installed rules $RULES_FILE do not match the approved SHA-256."
    matches_pin "$RULES_FILE" "$RULES_SHA256" || return 1
    detail="Installed rules match the approved SHA-256."
}

apply_rules() (
    local stage parent
    [[ -n ${RULES_FILE:-} && ${RULES_SRC:-} == /* ]] || return 1
    parent=$(dirname "$RULES_FILE") || return 1
    stage=$(mktemp "${TMPDIR:-/tmp}/factory-mac-rules.XXXXXX") || return 1
    trap 'rm -f "$stage"' EXIT
    cat < "$RULES_SRC" > "$stage" && matches_pin "$stage" "${RULES_SHA256:-}" &&
        mkdir -p "$parent" && atomic_copy "$stage" "$RULES_FILE" 600
)

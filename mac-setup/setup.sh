#!/bin/bash
# ShellCheck can also follow the sourced files with -x.
# shellcheck disable=SC1091,SC2034,SC2154
set +x
set -euo pipefail
umask 077
unset secret_value

CONNECTION_STATE=$HOME/.local/state/execonnect
CONNECTION_RUN=$HOME/.local/state/execonnect-run
CONNECTION_SOCKET=$CONNECTION_RUN/ctl/control.sock

usage() {
    cat <<'HELP'
Usage: setup.sh help
       setup.sh check [step]
       setup.sh run [step]
       setup.sh secret-set <item>
       setup.sh handback
       setup.sh reboot-test [--yes]

Copy mac-setup.conf.example to ~/.config/factory-mac/mac-setup.conf or set
MAC_SETUP_CONF to its path. Run as the Mac account that will run the agents.
Use the Mac desktop for steps marked PERSON. Use sudo -v before SSH setup
or reboot if sudo requires a password. The configuration uses literal values.

 1 login       Verify automatic login, FileVault off and a GUI session.
 2 grants      Check the configured Mac tools helper's privacy grants.
 3 ssh         Install and verify a key-only sshd drop-in.
 4 tools       Check Xcode and install SHA-256-pinned tools.
 5 secrets     Create a missing agent token and verify GUI Keychain reads.
 6 broker      Check bearer authentication. Use handback to enrol the agent.
 7 jobs        Set up Codex app-server and agent LaunchAgents.
 8 guard       Install and trust the optional Codex PreToolUse hook.
 9 ui-harness  Register optional ui-harness MCP tools.
10 file-drop   Install the optional file drop and External Connection.
11 build-image Check for a Tart build image (see build-image.sh).
12 rules       Install a locally supplied, approved rules file.

secret-set reads one line from stdin and stores it in the login Keychain.
Run step 5 to create the agent token, enrol with handback, then resume.
If RULES_FILE supplies a missing AGENT_INSTRUCTIONS file, run step 12 first.
For native Mac tools in step 9, build UI Harness Mac Tools.app yourself with
Go by running desktop/macos/build.sh from a pinned browser-use/ui-harness
checkout. Set MAC_TOOLS_APP to the absolute app path (~ is expanded). Keep
the bundle ID and signing identity across rebuilds to preserve privacy grants.
Build file-drop on the Mac, or in file-drop run:
  GOOS=darwin GOARCH=arm64 go build -o file-drop .
For step 10, send the one-time execonnect enrolment token on stdin on the
first run. Publish the loopback URL and attach it to the intended VM in exe.dev:
HELP
    # shellcheck disable=SC2016
    printf '  execonnect --state-dir "$HOME%s" \\\n    --socket "$HOME%s" \\\n' \
        "${CONNECTION_STATE#"$HOME"}" "${CONNECTION_SOCKET#"$HOME"}"
    cat <<'HELP'
    endpoint add <name> http://127.0.0.1:<FILE_DROP_PORT>
After reboot-test, reconnect over SSH and run check to see the summary diff.
HELP
}

step_pattern='^(all|[1-9]|1[0-2])$'
command_name=${1:-help}
if [[ $# -gt 0 ]]; then shift; fi
case $command_name in
    help|-h|--help) [[ $# == 0 ]] || { usage >&2; exit 2; }; usage; exit 0 ;;
    check|run)
        [[ $# -le 1 && ${1:-all} =~ $step_pattern ]] || { usage >&2; exit 2; } ;;
    secret-set) [[ $# == 1 && -n $1 ]] || { usage >&2; exit 2; } ;;
    handback) [[ $# == 0 ]] || { usage >&2; exit 2; } ;;
    reboot-test) [[ $# == 0 || ( $# == 1 && $1 == --yes ) ]] || { usage >&2; exit 2; } ;;
    *) usage >&2; exit 2 ;;
esac

setup_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
# shellcheck source=mac-setup/lib/config.sh
. "$setup_dir/lib/config.sh"
# shellcheck source=mac-setup/lib/common.sh
. "$setup_dir/lib/common.sh"
# shellcheck source=mac-setup/lib/keychain.sh
. "$setup_dir/lib/keychain.sh"
# shellcheck source=mac-setup/lib/prerequisites.sh
. "$setup_dir/lib/prerequisites.sh"
# shellcheck source=mac-setup/lib/jobs.sh
. "$setup_dir/lib/jobs.sh"
# shellcheck source=mac-setup/lib/options.sh
. "$setup_dir/lib/options.sh"

if ! load_config; then
    if [[ $command_name == check || $command_name == run ]]; then
        printf 'FAIL config: %s\n' "$config_error"
        if [[ $command_name == run ]]; then printf '%s\n' '0 changed'; fi
    else
        printf '%s\n' "$config_error" >&2
    fi
    exit 1
fi

login_user=$(id -un)
gui_domain=gui/$(id -u)
if [[ $(uname -s) == Darwin ]]; then
    security_bin=/usr/bin/security
else
    security_bin=$(command -v security || printf '%s' security)
fi

BIN_DIR=$HOME/.local/bin
config_dir=$HOME/.config/factory-mac
tools_restart_marker=$config_dir/tools-restart-pending
tart_app=$HOME/Applications/tart.app
ssh_config=/etc/ssh/sshd_config
ssh_dropin=$ssh_config.d/00-key-only.conf
launch_dir=$HOME/Library/LaunchAgents
codex_config=$HOME/.codex/config.toml
app_socket=$AGENT_HOME/run/codex-app.sock
AGENT_APPROVER=${AGENT_APPROVER:-}
AGENT_APPROVAL_FROM=${AGENT_APPROVAL_FROM:-}
AGENT_GATES=${AGENT_GATES:-}
reboot_summary=$config_dir/pre-reboot.txt
PATH="$BIN_DIR:$tart_app/Contents/MacOS:$PATH:/opt/homebrew/bin:/usr/local/bin:/usr/sbin:/sbin"
export PATH

names=(unused login grants ssh tools secrets broker jobs guard ui-harness file-drop build-image rules)
checks=(unused check_login check_grants check_ssh check_tools check_secrets check_broker check_jobs check_guard check_ui check_file_drop check_image check_rules)
actions=(unused false false apply_ssh apply_tools apply_secrets false apply_jobs apply_guard apply_ui apply_file_drop false apply_rules)

print_status() {
    local step=$1 rc=$2 status
    case $rc in
        0) status=PASS ;;
        2) status=PERSON ;;
        3) status=SKIP ;;
        *) status=FAIL ;;
    esac
    printf '%s %s %s: %s\n' "$status" "$step" "${names[step]}" "$detail"
}

check_steps() {
    local from=$1 to=$2 step rc failed=0 detail missing_token=0
    for ((step=from; step<=to; step++)); do
        rc=0
        detail='Check failed.'
        "${checks[step]}" || rc=$?
        print_status "$step" "$rc"
        if [[ $rc != 0 && $rc != 3 ]]; then failed=1; fi
    done
    return "$failed"
}

run_steps() {
    local from=$1 to=$2 step rc changed=0 detail missing_token=0
    for ((step=from; step<=to; step++)); do
        rc=0
        detail='Check failed.'
        "${checks[step]}" || rc=$?
        if [[ $rc == 1 && ${actions[step]} != false ]]; then
            if "${actions[step]}" >/dev/null; then
                rc=0
                "${checks[step]}" || rc=$?
                if [[ $rc == 0 ]]; then changed=$((changed + 1)); fi
            else
                # Refresh the diagnostic if an installation could only partly complete.
                "${checks[step]}" || true
                rc=1
            fi
        fi
        print_status "$step" "$rc"
        if [[ $rc != 0 && $rc != 3 ]]; then
            printf '%s changed\n' "$changed"
            return 1
        fi
    done
    printf '%s changed\n' "$changed"
}

read_secret_line() {
    local trimmed
    secret_value=''
    if [[ -t 0 ]]; then
        IFS= read -rs secret_value || [[ -n $secret_value ]] || return 1
        printf '\n' >&2
    else
        # Reject embedded newlines and NUL. Allow one line terminator or EOF.
        if IFS= read -r -d '' secret_value; then return 1; fi
        secret_value=${secret_value%$'\n'}
    fi
    [[ $secret_value != *$'\n'* ]] || return 1
    trim "$secret_value"
    secret_value=$trimmed
    [[ -n $secret_value ]]
}

from=1
to=12
if [[ ( $command_name == check || $command_name == run ) && ${1:-all} != all ]]; then
    from=$1
    to=$1
fi

# Serialize setup commands that edit the same account's files or Keychain.
case $command_name in
    run|secret-set|reboot-test)
        setup_lock=$config_dir/.setup-lock
        mkdir -p "$config_dir"
        if ! mkdir "$setup_lock" 2>/dev/null; then
            printf 'Another setup command holds %s. If it has exited, remove the empty lock directory and retry.\n' "$setup_lock" >&2
            exit 1
        fi
        trap 'rmdir "$setup_lock"' EXIT
        trap 'exit 1' HUP INT TERM
        ;;
esac

case $command_name in
    check)
        status=0
        summary=$(check_steps "$from" "$to") || status=$?
        printf '%s\n' "$summary"
        if [[ -f $reboot_summary ]]; then
            diff -u -L pre-reboot -L current \
                <(awk -v from="$from" -v to="$to" '$2 >= from && $2 <= to' "$reboot_summary") \
                <(printf '%s\n' "$summary") || true
        fi
        exit "$status"
        ;;
    run) run_steps "$from" "$to" ;;
    secret-set)
        if ! gui_available; then printf '%s\n' 'Complete step 1 before using secret-set.' >&2; exit 1; fi
        if ! read_secret_line || ! valid_keychain_string "$secret_value"; then
            printf '%s\n' 'Supply one nonempty line without quotes, backslashes or control characters.' >&2
            exit 1
        fi
        if ! store_value "$1"; then
            printf '%s\n' 'Could not store and verify the Keychain item. Check the item name and unlock the login Keychain in the GUI session.' >&2
            exit 1
        fi
        ;;
    handback)
        if ! gui_available; then printf '%s\n' 'Complete step 1 before using handback.' >&2; exit 1; fi
        if ! valid_keychain_string "${AGENT_TOKEN_ITEM:-}" || ! digest=$(gui_keychain digest 10 "$AGENT_TOKEN_ITEM"); then
            printf '%s\n' 'Cannot read the agent token. Complete step 5.' >&2
            exit 1
        fi
        printf 'agent-token-sha256 %s\n' "$digest"
        ;;
    reboot-test)
        summary=$(check_steps 1 12) || true
        printf '%s\n' "$summary"
        mkdir -p "$config_dir"
        atomic_copy <(printf '%s\n' "$summary") "$reboot_summary" 600
        if [[ ${1:-} != --yes ]]; then
            printf 'Reboot now? [y/N] ' >&2
            IFS= read -r answer || exit 0
            case $answer in y|Y|yes|YES) ;; *) exit 0 ;; esac
        fi
        # Release the lock before shutdown, which may terminate this shell.
        rmdir "$setup_lock"
        trap - EXIT
        sudo shutdown -r now
        ;;
esac

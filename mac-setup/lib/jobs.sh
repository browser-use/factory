#!/bin/bash
# shellcheck shell=bash
# Settings and diagnostics shared with setup.sh.
# shellcheck disable=SC2034,SC2154

dir_symlink() {
    local path=$1
    while [[ $path == */ || $path == */. ]]; do
        path=${path%/}
        path=${path%/.}
    done
    [[ -L $path ]]
}

private_dir() {
    local wrong
    [[ -d $1 ]] && ! dir_symlink "$1" || return 1
    wrong=$(find "$1" -maxdepth 0 ! -perm 0700 -print) && [[ -z $wrong ]]
}

make_private_dir() {
    ! dir_symlink "$1" && mkdir -p "$1" && chmod 700 "$1"
}

plist_matches() {
    local name=$1 file=$launch_dir/$LABEL_PREFIX.$1.plist
    [[ -f $file ]] && render "$setup_dir/templates/$name.plist.in" | cmp -s "$file" -
}

install_job() (
    local name=$1 restart=$2 label=$LABEL_PREFIX.$1
    local file=$launch_dir/$label.plist temp
    mkdir -p "$launch_dir" || return 1
    if ! plist_matches "$name"; then
        temp=$(mktemp "$launch_dir/.factory-mac.XXXXXX") || return 1
        trap 'rm -f "$temp"' EXIT
        # The macOS plutil expects an XML plist; lint before unloading anything.
        render "$setup_dir/templates/$name.plist.in" > "$temp" &&
            plutil -lint "$temp" >/dev/null || return 1
        if launchctl print "$gui_domain/$label" >/dev/null 2>&1; then
            launchctl bootout "$gui_domain/$label" || return 1
            # bootout returns before launchd has removed the job; a bootstrap before then fails (error 5).
            wait_ready job_unloaded "$label" || return 1
        fi
        mv -f "$temp" "$file" || return 1
    elif [[ $restart == 1 ]] && launchctl print "$gui_domain/$label" >/dev/null 2>&1; then
        # Same plist: restart in place, with no unload/load race.
        launchctl kickstart -k "$gui_domain/$label"
        return
    fi
    if launchctl print "$gui_domain/$label" >/dev/null 2>&1; then
        job_running "$name" || launchctl kickstart -k "$gui_domain/$label"
    else
        wait_ready launchctl bootstrap "$gui_domain" "$file"
    fi
)

job_unloaded() { ! launchctl print "$gui_domain/$1" >/dev/null 2>&1; }

job_pin_tag() {
    local sum
    sum=$(printf '%s\n' "$@" | shasum -a 256) || return 1
    printf '%s\n' "${sum%% *}"
}

job_pin_tags() {
    CODEX_PIN_TAG=$(job_pin_tag "${CODEX_SHA256:-}" "${CODE_MODE_HOST_SHA256:-}") &&
        CROSSTALK_PIN_TAG=$(job_pin_tag "${CROSSTALK_SHA256:-}")
}

agent_env() {
    printf '%s\n' "BROKER_URL=$BROKER_URL" "AGENT_TOKEN_ITEM=$AGENT_TOKEN_ITEM" \
        "BROKER_HEADER_NAME=${BROKER_HEADER_NAME:-}" "BROKER_HEADER_PREFIX=${BROKER_HEADER_PREFIX:-}" \
        "BROKER_HEADER_ITEM=${BROKER_HEADER_ITEM:-}" "AGENT_HOME=$AGENT_HOME"
}

agent_files_match() {
    local name
    for name in agent-env codex-app-server agent-codex; do
        [[ -x $BIN_DIR/$name ]] && cmp -s "$BIN_DIR/$name" "$setup_dir/bin/$name" || return 1
    done
    [[ -f $config_dir/agent.env ]] && agent_env | cmp -s "$config_dir/agent.env" -
}

agent_log_unauthorized() {
    local log=$AGENT_HOME/logs/agent.log
    [[ -f $log ]] && tail -n 50 "$log" | grep -Ei '401|unauthorized' >/dev/null
}

app_ready() { job_running app-server && [[ -S $app_socket ]]; }

jobs_configured() {
    detail='Complete step 1 and set BROKER_URL, AGENT_TOKEN_ITEM, AGENT_FROM, AGENT_SANDBOX, and AGENT_INSTRUCTIONS (an existing file).'
    gui_available && [[ -n ${BROKER_URL:-} && -n ${AGENT_TOKEN_ITEM:-} &&
        -n ${AGENT_FROM:-} && -n $AGENT_SANDBOX && -f ${AGENT_INSTRUCTIONS:-} ]] || return 1
    detail='If AGENT_APPROVER is configured, provide its file and AGENT_APPROVAL_FROM. AGENT_GATES must exist when configured.'
    [[ ( -z $AGENT_APPROVER || ( -f $AGENT_APPROVER && -n $AGENT_APPROVAL_FROM ) ) &&
        ( -z $AGENT_GATES || -f $AGENT_GATES ) ]] || return 1
    detail='AGENT_HOME is too long for the macOS app-server socket path.'
    local LC_ALL=C
    [[ ${#app_socket} -lt 104 ]] || return 1
    detail='Could not compute the LaunchAgent tool fingerprints with shasum.'
    job_pin_tags
}

check_jobs() {
    jobs_configured || return 1
    detail='Installed agent tools changed. Run step 7 to restart both LaunchAgents.'
    [[ ! -e $tools_restart_marker ]] || return 1
    detail='Agent wrappers, agent.env, LaunchAgents or private AGENT_HOME directories need setup. AGENT_HOME, logs, work, and run must be mode 0700 and cannot be symlinks.'
    agent_files_match && private_dir "$AGENT_HOME" && private_dir "$AGENT_HOME/logs" &&
        private_dir "$AGENT_HOME/work" && private_dir "$AGENT_HOME/run" &&
        plist_matches app-server && plist_matches agent || return 1
    detail='The app-server socket or a running LaunchAgent is missing. See the logs in AGENT_HOME/logs.'
    app_ready && job_running agent || return 1
    detail='The agent logs show an authorization failure. Check step 6 and see AGENT_HOME/logs/agent.log.'
    if agent_log_unauthorized; then return 1; fi
    detail='App-server and agent are running with a private Unix socket.'
}

apply_jobs() (
    local stage name restart=0
    jobs_configured || return 1
    stage=$(mktemp -d "${TMPDIR:-/tmp}/factory-mac-jobs.XXXXXX") || return 1
    trap 'rm -rf "$stage"' EXIT
    mkdir -p "$BIN_DIR" "$config_dir" && make_private_dir "$AGENT_HOME" &&
        make_private_dir "$AGENT_HOME/logs" && make_private_dir "$AGENT_HOME/work" &&
        make_private_dir "$AGENT_HOME/run" || return 1
    if ! agent_files_match; then
        for name in agent-env codex-app-server agent-codex; do
            atomic_copy "$setup_dir/bin/$name" "$BIN_DIR/$name" 755 || return 1
        done
        agent_env > "$stage/agent.env" &&
            atomic_copy "$stage/agent.env" "$config_dir/agent.env" 600 || return 1
        restart=1
    fi
    if [[ -e $tools_restart_marker ]] || ! plist_matches app-server || ! app_ready; then restart=1; fi
    if agent_log_unauthorized; then
        # Retain the failed session's log and reopen it under the fresh job.
        if launchctl print "$gui_domain/$LABEL_PREFIX.agent" >/dev/null 2>&1; then
            launchctl bootout "$gui_domain/$LABEL_PREFIX.agent" || return 1
            wait_ready job_unloaded "$LABEL_PREFIX.agent" || return 1
        fi
        local old_log
        old_log=$(mktemp "$AGENT_HOME/logs/agent.previous.XXXXXX") &&
            mv -f "$AGENT_HOME/logs/agent.log" "$old_log" || return 1
    fi
    install_job app-server "$restart" && wait_ready app_ready &&
        install_job agent "$restart" && wait_ready job_running agent &&
        rm -f "$tools_restart_marker"
)

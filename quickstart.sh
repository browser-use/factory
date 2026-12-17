#!/bin/sh
# Sets up and runs the Factory on an exe.dev VM, one step at a time; every step can be run again.
#   quickstart.sh install          install the missing tools and build (needs sudo)
#   quickstart.sh check            check every prerequisite; prints the command that fixes each one missing
#   quickstart.sh signin <tool>    sign in claude, codex or gh: prints a link (and a code) to open in your browser
#   quickstart.sh start <email>    start the Gate, Front desk and the web app as services, with <email> as the admin
#   quickstart.sh agent            start the Front desk agent (Claude Code) that people talk to
#   quickstart.sh link <email>     print a one-time sign-in link for <email>
#   quickstart.sh config ...       set up releases, health and Slack in factory.config, and check them
set -eu

root=$(CDPATH='' cd -- "$(dirname "$0")" && pwd)
qs=$root/quickstart.sh
vm=${FACTORY_VM:-$(hostname)}
origin=${FACTORY_ORIGIN:-https://$vm.exe.xyz}
host=${origin#https://}
web_port=${WEB_PORT:-8000} # exe.dev's proxy is pointed at it once: ssh exe.dev share port <vm> 8000
gate_port=${GATE_PORT:-8430}
frontdesk_port=${FRONTDESK_PORT:-8420}
state=$HOME/.local/state/factory-gate
config=$HOME/.config/factory
units=$HOME/.config/systemd/user
go_version=1.27.5
bun_version=1.4.5
codex_version=0.178.0
export PATH="$HOME/.local/bin:/usr/local/go/bin:$PATH"

say() { printf '%s\n' "$*"; }
fail() {
    printf '%s\n' "$*" >&2
    exit 1
}
lower() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }

version_at_least() { # version_at_least <have> <want>
    [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]
}

go_ok() { command -v go >/dev/null && version_at_least "$(go env GOVERSION | sed 's/^go//')" 1.27.4; }
node_ok() { command -v node >/dev/null && command -v npm >/dev/null && node -e 'process.exit(Number(process.versions.node.split(".")[0]) >= 24 ? 0 : 1)'; }
claude_ok() { command -v claude >/dev/null && claude auth status 2>/dev/null | jq -e .loggedIn >/dev/null; }
codex_ok() { command -v codex >/dev/null && codex login status >/dev/null 2>&1; }
gh_ok() { command -v gh >/dev/null && gh auth status --hostname github.com >/dev/null 2>&1; }

# fetch <url> <file>: download, failing on any error, so a broken download never runs
fetch() { curl -fsSL --retry 3 -o "$2" "$1" || fail "could not download $1"; }

cmd_install() {
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    # Go's checksums from https://go.dev/dl/?mode=json
    case $(uname -m) in
    x86_64) goarch=amd64 go_sha256=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
    aarch64) goarch=arm64 go_sha256=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb ;;
    *) fail "unsupported machine type $(uname -m)" ;;
    esac
    missing=""
    for tool in curl jq git gh; do command -v "$tool" >/dev/null || missing="$missing $tool"; done
    if [ -n "$missing" ]; then
        # shellcheck disable=SC2086 # one word per package
        { sudo apt-get update -q && sudo apt-get install -y -q $missing; } || fail "could not install$missing"
    fi
    if ! go_ok; then
        say "Installing Go $go_version in /usr/local/go"
        fetch "https://go.dev/dl/go$go_version.linux-$goarch.tar.gz" "$tmp/go.tar.gz"
        printf '%s  %s\n' "$go_sha256" "$tmp/go.tar.gz" | sha256sum -c --quiet - || fail "the Go download does not match its checksum"
        { sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf "$tmp/go.tar.gz"; } || fail "could not install Go in /usr/local/go"
        go_ok || fail "Go $go_version did not install"
    fi
    if ! node_ok; then
        say "Installing Node.js 24"
        fetch https://deb.nodesource.com/setup_24.x "$tmp/nodesource.sh"
        { sudo -E bash "$tmp/nodesource.sh" >/dev/null && sudo apt-get install -y -q nodejs; } || fail "could not install Node.js 24"
        node_ok || fail "Node.js 24 did not install"
    fi
    mkdir -p "$HOME/.local/bin"
    if ! command -v claude >/dev/null; then
        fetch https://claude.ai/install.sh "$tmp/claude.sh"
        bash "$tmp/claude.sh"
    fi
    command -v codex >/dev/null || npm install --global --prefix "$HOME/.local" --no-audit --no-fund "@openai/codex@$codex_version"
    command -v bun >/dev/null || npm install --global --prefix "$HOME/.local" --no-audit --no-fund --allow-scripts=bun "bun@$bun_version"
    # shellcheck disable=SC2016 # expanded when the profile runs
    line='export PATH="$HOME/.local/bin:/usr/local/go/bin:$PATH"'
    grep -qxF "$line" "$HOME/.profile" 2>/dev/null || printf '%s\n' "$line" >>"$HOME/.profile"
    "$root/setup.sh"
    say "Installed. Next: $qs check"
}

# check: one line per prerequisite, with the command that fixes it
problems=0
ok() { printf '  ok    %s\n' "$1"; }
fix() {
    printf '  FIX   %s\n        %s\n' "$1" "$2"
    problems=$((problems + 1))
}

cmd_check() {
    say "Tools"
    if go_ok; then ok "Go $(go env GOVERSION)"; else fix "Go 1.27.4 or later" "$qs install"; fi
    if node_ok; then ok "Node.js $(node --version)"; else fix "Node.js 24 or later with npm" "$qs install"; fi
    for tool in bun curl jq git gh claude codex; do
        if command -v "$tool" >/dev/null; then ok "$tool"; else fix "$tool" "$qs install"; fi
    done
    if [ -x "$root/dist/factory-gate" ] && [ -x "$root/dist/frontdesk-service" ] && [ -f "$root/factory-ui/.output/server/index.mjs" ]; then
        ok "built"
    else
        fix "build" "$root/setup.sh"
    fi
    say "This VM"
    if getent hosts "$host" >/dev/null; then
        ok "web address $origin"
    else
        fix "web address $origin does not resolve: run this on an exe.dev VM, or set FACTORY_VM to its name" "export FACTORY_VM=<your-vm>"
    fi
    if [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" = yes ]; then
        ok "services keep running after you log out"
    else
        fix "services stop when you log out" "sudo loginctl enable-linger $(id -un)"
    fi
    say "Sign-ins (each prints a link to open in your browser)"
    if claude_ok; then ok "Claude Code signed in"; else fix "Claude Code: sign in with your Claude Max account" "$qs signin claude"; fi
    if codex_ok; then ok "Codex signed in"; else fix "Codex: sign in with your ChatGPT account" "$qs signin codex"; fi
    if gh_ok; then ok "GitHub CLI signed in"; else fix "GitHub CLI (workers open pull requests with it)" "$qs signin gh"; fi
    if [ "$problems" -eq 0 ]; then
        say "All set. Next: $qs start <your email>"
    else
        say "$problems to fix; run $qs check again after."
        return 1
    fi
}

write_unit() { # write_unit <name> <description> <command> [After=] [KillMode=]
    cat >"$units/$1.service" <<EOF
[Unit]
Description=$2
${4:+After=$4.service}

[Service]
EnvironmentFile=$config/factory.env
EnvironmentFile=-$config/local.env
Environment=PATH=$HOME/.local/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
WorkingDirectory=$root
ExecStart=$3
Restart=on-failure
RestartSec=2
${5:+KillMode=$5}

[Install]
WantedBy=default.target
EOF
}

cmd_start() {
    email=$(lower "${1:-}")
    case $email in *@*.*) ;; *) fail "usage: $qs start <your email>" ;; esac
    [ -x "$root/dist/factory-gate" ] || fail "build first: $root/setup.sh"
    login=${email%@*}
    domain=${email#*@}
    # the Gate's approver login: a letter or digit first, then letters, digits, . _ or -
    printf '%s' "$login" | grep -Eq '^[a-z0-9][a-z0-9._-]*$' ||
        fail "use an email whose part before @ has only letters, digits, . _ or - (no +): $email"
    mkdir -p "$config" "$units" "$HOME/.config/frontdesk-service" "$HOME/.local/bin"
    chmod 700 "$config" "$HOME/.config/frontdesk-service"
    # Rewritten on every start, so it always matches this command; your own settings go in local.env, which stays.
    # GATE_PASSKEY_DEADLINE: until then people can add their first passkey without an admin's approval. It is kept
    # while it lies ahead, and set a week out only once it has passed, so a sole admin who missed it can still enrol:
    # renewing takes a shell on this VM, which already holds the Gate's keys.
    deadline=$(sed -n 's/^GATE_PASSKEY_DEADLINE=//p' "$config/factory.env" 2>/dev/null || true)
    if ! printf '%s' "$deadline" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$' ||
        [ "$(date -u -d "$deadline" +%s 2>/dev/null || echo 0)" -le "$(date -u +%s)" ]; then
        deadline=$(date -u -d '+7 days' +%FT%TZ)
    fi
    generated='^(GATE_ADMINS|GATE_APPROVER_EMAIL|GATE_APPROVER_LOGIN|GATE_ORIGIN|GATE_RP_BASE_DOMAIN|GATE_FRONTDESK_URL|GATE_PASSKEY_DEADLINE|CARD_ROOT|FRONTDESK_ADMIN_LOGIN|FRONTDESK_STAFF_DOMAIN|FRONTDESK_PUBLIC_ORIGIN|FRONTDESK_GATE_ENV|FRONTDESK_GATE_PUBLIC_KEY_FILE|FRONTDESK_ADDR|HOST|PORT|FACTORY_GATE_URL|FACTORY_PUBLIC_ORIGIN)='
    if [ -f "$config/factory.env" ] && grep -Evq "$generated|^[[:space:]]*(#|$)" "$config/factory.env"; then
        # settings someone added by hand move to local.env, once, so the rewrite below keeps them
        (
            umask 077
            # a newline first if local.env doesn't end in one, so no two settings join
            [ ! -s "$config/local.env" ] || [ -z "$(tail -c 1 "$config/local.env")" ] || printf '\n' >>"$config/local.env"
            grep -Ev "$generated|^[[:space:]]*(#|$)" "$config/factory.env" >>"$config/local.env"
            chmod 600 "$config/local.env"
        )
        say "Moved your own settings from factory.env to $config/local.env"
    fi
    rm -f "$config/factory.env"
    (
        umask 077
        cat >"$config/factory.env" <<EOF
GATE_ADMINS=$email
GATE_APPROVER_EMAIL=$email
GATE_APPROVER_LOGIN=$login
GATE_ORIGIN=$origin
GATE_RP_BASE_DOMAIN=$host
GATE_FRONTDESK_URL=http://127.0.0.1:$frontdesk_port
GATE_PASSKEY_DEADLINE=$deadline
CARD_ROOT=$root
FRONTDESK_ADMIN_LOGIN=$login
FRONTDESK_STAFF_DOMAIN=$domain
FRONTDESK_PUBLIC_ORIGIN=$origin
FRONTDESK_GATE_ENV=production
FRONTDESK_GATE_PUBLIC_KEY_FILE=$HOME/.config/frontdesk-service/gate-public-key
FRONTDESK_ADDR=127.0.0.1:$frontdesk_port
HOST=0.0.0.0
PORT=$web_port
FACTORY_GATE_URL=http://127.0.0.1:$gate_port
FACTORY_PUBLIC_ORIGIN=$origin
EOF
    )
    write_unit factory-gate "Factory Gate (sign-in and approvals)" \
        "$root/dist/factory-gate -listen 127.0.0.1:$gate_port -state $state"
    # KillMode=process: restarting Front desk must not stop the workers it started
    write_unit factory-frontdesk "Factory Front desk" "$root/dist/frontdesk-service serve" factory-gate process
    write_unit factory-web "Factory web app" "$(command -v node) $root/factory-ui/.output/server/index.mjs" factory-frontdesk
    systemctl --user daemon-reload
    systemctl --user enable factory-gate factory-frontdesk factory-web >/dev/null 2>&1
    systemctl --user restart factory-gate
    key=""
    for _ in 1 2 3 4 5 6 7 8 9 10; do
        key=$(curl -fsS "http://127.0.0.1:$gate_port/api/gate/public-key" 2>/dev/null | jq -er .public_key) && break
        sleep 1
    done
    [ -n "$key" ] || fail "the Gate did not start: journalctl --user -u factory-gate -n 50"
    # Front desk trusts only envelopes signed with this key; it starts after the key is pinned
    printf '%s\n' "$key" >"$HOME/.config/frontdesk-service/gate-public-key"
    systemctl --user restart factory-frontdesk factory-web
    ln -sfn "$root/dist/frontdesk-service" "$HOME/.local/bin/frontdesk-service"
    code=000
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
        code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$web_port/auth/gate") && [ "$code" = 200 ] && break
        sleep 1
    done
    [ "$code" = 200 ] || fail "the web app did not answer: journalctl --user -u factory-web -n 50"
    say "Running: the Gate, Front desk and the web app (systemctl --user status 'factory-*')."
    say "The Factory is at $origin. Once, on the computer you use to reach exe.dev, point its proxy at the web app:"
    say "  ssh exe.dev share port $vm $web_port"
    say "Your one-time sign-in link (15 minutes; it leads to adding your passkey):"
    cmd_link "$email"
}

cmd_link() {
    [ -n "${1:-}" ] || fail "usage: $qs link <email>"
    "$root/dist/factory-gate" -state "$state" -mint-link "$(lower "$1")"
}

cmd_agent() {
    command -v claude >/dev/null || fail "install Claude Code first: $qs install"
    claude_ok || fail "sign in to Claude Code first: claude auth login"
    ln -sfn "$root" "$HOME/factory-live"
    mkdir -p "$root/.claude" && ln -sfn ../skills "$root/.claude/skills"
    claude plugin marketplace list 2>/dev/null | grep -q factory-local ||
        claude plugin marketplace add "$root/jobs/frontdesk-channel"
    claude plugin list 2>/dev/null | grep -q 'frontdesk@factory-local' ||
        claude plugin install frontdesk@factory-local
    settings=/etc/claude-code/managed-settings.json
    if [ ! -e "$settings" ]; then
        printf '%s\n' '{"channelsEnabled":true,"allowedChannelPlugins":[{"marketplace":"factory-local","plugin":"frontdesk"}]}' |
            sudo sh -c "mkdir -p /etc/claude-code && cat > $settings"
    elif ! jq -e '.channelsEnabled == true and any(.allowedChannelPlugins[]?; .marketplace == "factory-local" and .plugin == "frontdesk")' "$settings" >/dev/null; then
        fail "$settings exists: add \"channelsEnabled\": true and {\"marketplace\":\"factory-local\",\"plugin\":\"frontdesk\"} in allowedChannelPlugins to it"
    fi
    # you trust this checkout: Claude Code asks once per folder, and a background session can't answer
    claude_config=$HOME/.claude.json
    [ -f "$claude_config" ] || printf '{}\n' >"$claude_config"
    trusted=$(mktemp)
    jq --arg dir "$root" '.projects[$dir].hasTrustDialogAccepted = true' "$claude_config" >"$trusted" && mv "$trusted" "$claude_config"
    if claude agents --json 2>/dev/null | jq -e 'any(.[]; .name == "Front desk")' >/dev/null; then
        say "Front desk is already running (claude agents). Talk to it in the web app at $origin."
        return
    fi
    # Front desk's workers need the links above on PATH: restart it so it sees them
    systemctl --user restart factory-frontdesk
    (cd "$root" && claude --bg --channels plugin:frontdesk@factory-local -n "Front desk" \
        "Run Front desk: follow skills/front-desk/SKILL.md and config/AGENTS.md.")
    say "Front desk is running. Talk to it in the web app at $origin, or with: claude agents"
}

# signin <claude|codex|gh> [--code]: each sign-in runs as a short-lived user service, so it needs no terminal and
# outlives this ssh call. It prints the link to open in a browser; Codex and GitHub then finish on their own, and
# Claude finishes when its code arrives on stdin: printf '%s\n' "<code>" | quickstart.sh signin claude --code
cmd_signin() {
    tool=${1:-}
    # the sign-in links and codes only pass through pipes, never a file
    dir=/run/user/$(id -u)/factory-signin
    # earlier versions kept them in a log on disk
    rm -rf "$HOME/.local/state/factory-signin"
    case $tool in
    claude) login='claude auth login --claudeai' ready='https://' ;;
    # codex prints its code after the link, gh before it
    codex) login='codex login --device-auth' ready='[A-Z0-9][A-Z0-9][A-Z0-9][A-Z0-9]-[A-Z0-9][A-Z0-9][A-Z0-9][A-Z0-9]' ;;
    gh) login='gh auth login --hostname github.com --git-protocol https --web && gh auth setup-git' ready='https://' ;;
    *) fail "usage: $qs signin claude|codex|gh" ;;
    esac
    unit=factory-signin-$tool
    out=$dir/$tool.out
    if [ "${2:-}" = --code ]; then
        [ "$tool" = claude ] || fail "only claude takes a code; $tool finishes on its own once you approve in the browser"
        { systemctl --user is-active --quiet "$unit" && [ -p "$dir/claude.in" ]; } || fail "no Claude sign-in is waiting; run $qs signin claude first"
        IFS= read -r code || fail "pass the code on stdin: printf '%s\\n' '<code>' | $qs signin claude --code"
        # shellcheck disable=SC2016 # expanded by the inner sh
        printf '%s\n' "$code" | timeout 10 sh -c '[ -p "$1" ] && cat >"$1"' sh "$dir/claude.in" || fail "could not hand the code to the sign-in"
        i=0
        while systemctl --user is-active --quiet "$unit" && [ "$i" -lt 60 ]; do sleep 1 && i=$((i + 1)); done
        if claude_ok; then
            rm -f "$dir/claude.in"
            say "Claude Code signed in. Next: $qs check"
            return
        fi
        fail "Claude Code did not sign in; run $qs signin claude again for a new link"
    fi
    case $tool in claude) ! claude_ok ;; codex) ! codex_ok ;; gh) ! gh_ok ;; esac || {
        # git over HTTPS uses gh's sign-in, which a sign-in made before this script may not have set up
        [ "$tool" != gh ] || gh auth setup-git
        say "$tool is already signed in"
        return
    }
    # without linger the user's services, this one included, stop when the ssh session ends
    [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" = yes ] || fail "first run: sudo loginctl enable-linger $(id -un)"
    mkdir -p "$dir"
    [ ! -L "$dir" ] || fail "$dir is a symlink"
    chmod 700 "$dir"
    systemctl --user stop "$unit" 2>/dev/null || true
    systemctl --user reset-failed "$unit" 2>/dev/null || true
    rm -f "$dir/$tool.in" "$out"
    mkfifo -m 600 "$out"
    input=/dev/null
    if [ "$tool" = claude ]; then
        mkfifo -m 600 "$dir/claude.in"
        input=$dir/claude.in
    fi
    # both FIFOs open read-write, so neither open waits and the sign-in never gets SIGPIPE once this script
    # stops reading. Only the first 4 KiB reaches the output pipe: the least any Linux pipe holds, so the
    # sign-in never blocks, and far more than the link and code need. dd passes each byte on at once, and the
    # echo ends a last line that has no newline.
    # The link is good for 15 minutes.
    # shellcheck disable=SC2016 # expanded by the inner sh
    systemd-run --user --quiet --collect --unit "$unit" -p RuntimeMaxSec=900 \
        --setenv=PATH="$PATH" --setenv=HOME="$HOME" --setenv=NO_COLOR=1 \
        sh -c 'exec <>"$1" 3<>"$2"; { eval "$3"; echo; } 2>&1 | { dd bs=1 count=4096 status=none >&3; cat >/dev/null; }' \
        sh "$input" "$out" "$login"
    # show the output up to the line the person needs: the link, or Codex's code after it
    # shellcheck disable=SC2016 # awk code
    timeout 30 awk -v ready="$ready" '{ gsub(/\033\[[0-9;]*m/, "") }
        /[^[:space:]]/ && !/Paste code here/ { print; fflush() }
        $0 ~ ready { found = 1; exit }
        END { exit !found }' <>"$out" || {
        systemctl --user stop "$unit" 2>/dev/null || true
        rm -f "$out" "$dir/$tool.in"
        fail "$tool printed no sign-in link or code"
    }
    rm -f "$out"
    case $tool in
    claude) say "Open the link, sign in with Claude Max, then pass the code it shows: printf '%s\\n' '<code>' | $qs signin claude --code" ;;
    *) say "Open the link and enter the code; it finishes on its own. Then: $qs check" ;;
    esac
}

case ${1:-} in
install) cmd_install ;;
check) cmd_check ;;
signin) shift && cmd_signin "$@" ;;
start) shift && cmd_start "$@" ;;
link) shift && cmd_link "$@" ;;
agent) cmd_agent ;;
config) shift && exec "$root/dist/frontdesk-service" config "$@" ;;
*) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//' && exit 2 ;;
esac

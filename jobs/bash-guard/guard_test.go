package main

import "testing"

// Only judges command text; nothing here is ever executed.
var denied = []string{
	"ssh vm 'git clone -q u 2>&1 | tail -1; ls'; pkill -f x 2>/dev/null; true",
	"pkill -f x",
	"pkill node",
	"killall node",
	"/usr/bin/pkill -f x",
	"\\pkill -f x",
	"true; pkill -f x",
	"true && pkill -f x",
	"false || pkill -f x",
	"true | pkill -f x",
	"sleep 1 & pkill -f x",
	"(pkill -f x)",
	"{ pkill -f x; }",
	"echo $(pkill -f x)",
	"echo \"$(pkill -f x)\"",
	"echo `pkill -f x`",
	"cat <(pkill -f x)",
	"if true; then pkill -f x; fi",
	"for i in 1 2; do pkill -f $i; done",
	"true\npkill -f x",
	"bash -c 'pkill -f x'",
	"sh -lc \"pkill -f x\"",
	"bash -c \"bash -c 'pkill -f x'\"",
	"eval 'pkill -f x'",
	"echo 'pkill -f x' | bash",
	"bash <<< 'pkill -f x'",
	"bash <<'EOF'\npkill -f x\nEOF",
	"cat <<'EOF' | sh\npkill -f x\nEOF",
	"cat <<EOF\n$(pkill -f x)\nEOF",
	"sudo pkill -f x",
	"sudo -u root pkill -f x",
	"timeout 5 pkill -f x",
	"timeout -s KILL 5 pkill -f x",
	"nohup pkill -f x",
	"env A=1 pkill -f x",
	"A=1 pkill -f x",
	"exec pkill -f x",
	"ssh vm bash -s <<'EOF'\npkill -f x\nEOF",
	"ssh vm 'cd /tmp; bash -s' <<'EOF'\npkill -f x\nEOF",
	"ssh vm 'gh pr view 1; pkill -f x 2>&1 | tail -1; rm -f c'",
	"ssh vm \"echo '\"; pkill -f x",
	"kill -1",
	"kill -- -1",
	"kill -9 -1",
	"kill -s TERM -1",
	"kill 0",
	"kill -9 0",
	"kill $(pgrep -f x)",
	"kill -9 \"$(pgrep x)\"",
	"kill `pgrep x`",
	"kill $(ps aux | grep x | awk '{print $2}')",
	"kill $(lsof -ti :3000)",
	"pids=$(pgrep x); kill $pids",
	"for p in $(pgrep x); do kill $p; done",
	"pgrep x | while read p; do kill $p; done",
	"pgrep x | xargs kill",
	"pgrep x | xargs -r kill -9",
	"ps aux | grep x | awk '{print $2}' | xargs kill",
	"pgrep x | xargs -n1 kill",
	"pgrep x | xargs -I{} kill {}",
	"pgrep x | xargs -I {} sh -c 'kill -9 {} ; pkill y'",
	"cat pids | xargs kill",
	"find /proc -maxdepth 1 -exec kill {} \\;",
	"fuser -k 3000/tcp",
	"ssh vm 'pkill -f x'",
	"ssh vm pkill -f x",
	"ssh vm \"pkill -f x\"",
	"ssh -i key -o IdentitiesOnly=yes vm.example.com 'cd /tmp; pkill -f x'",
	"ssh vm 'kill $(pgrep x)'",
	"ssh vm \"kill \\$(pgrep x)\"",
	"ssh vm 'pgrep x | xargs kill'",
	"ssh vm 'bash -c \"pkill -f x\"'",
	"ssh vm <<'EOF'\npkill -f x\nEOF",
	"systemctl --user stop 'factory-*'",
	"kill ${PID:-$(pgrep x)}",
	"echo ${PID:-$(pkill x)}",
	"echo $(cat <<''\nhello\n\n); pkill -f x",
	"case $a in b) pkill -f x;; esac",
	"pkill -f 'x",
}

var allowed = []string{
	"ssh vm 'cat > notes.md' <<'EOF'\npkill -f x\nEOF",
	"kill 1234",
	"kill -9 1234",
	"kill -TERM 1234 1235",
	"kill -s TERM 1234",
	"kill -HUP 1234",
	"kill %1",
	"kill $!",
	"sleep 100 & kill $!",
	"kill $PID",
	"kill $(cat server.pid)",
	"kill -0 1234",
	"kill -0 $(pgrep x)",
	"kill -l",
	"ssh vm 'kill 1234'",
	"ssh vm 'pgrep -a x'",
	"systemctl --user stop factory-frontdesk",
	"systemctl --user restart factory-frontdesk.service",
	"systemctl --user status 'factory-*'",
	"pgrep -a x",
	"ps aux | grep x",
	"git commit -m \"pkill -f x is now denied\"",
	"git commit -m 'kill -1 and killall'",
	"git commit -m \"$(cat <<'EOF'\nDeny pkill -f x.\n\nkill $(pgrep x) too; don't.\nEOF\n)\"",
	"grep -rn 'pkill -f' skills",
	"grep pkill file",
	"rg killall jobs",
	"echo pkill -f x",
	"echo 'pkill -f x'",
	"echo 'pkill -f x' > note.txt",
	"cat > f.sh <<'EOF'\npkill -f x\nEOF",
	"cat <<EOF > f.txt\npkill -f x\nEOF",
	"# pkill -f x\nls",
	"ls # pkill -f x",
	"man pkill",
	"which pkill",
	"command -v pkill",
	"gh pr create --body 'never kill -1 or pkill -f'",
	"git log --grep=killall",
	"xargs grep -n kill",
	"ls | xargs grep kill",
	"claude agents kill foo",
	"tmux kill-session -t x",
	"docker kill abc",
	"find . -name '*kill*'",
	"ssh vm 'grep -n pkill f'",
	"ssh vm 'git commit -m \"pkill -f x\"'",
	"ssh vm ls",
	"ssh vm.example.com 'cd /tmp; ls' 2>&1 | tail -3",
	"bash script.sh",
	"echo 'pkill -f x' | cat",
	"python3 - <<'EOF'\nprint('pkill -f x')\nEOF",
	"echo it's",
	"A=1 B=2 ls && echo done; true",
	"echo $((1 + 2)) ${HOME} $?",
	"2>&1 ls >/dev/null &",
	"case \"$tool\" in pkill|killall) echo forbidden;; esac",
	"echo ${HOME:-/tmp} ${a:-${b}}",
}

func TestDenied(t *testing.T) {
	for _, c := range denied {
		if check(c, 0) == "" {
			t.Errorf("allowed %q", c)
		}
	}
}

func TestAllowed(t *testing.T) {
	for _, c := range allowed {
		if reason := check(c, 0); reason != "" {
			t.Errorf("denied %q: %s", c, reason)
		}
	}
}

// A value flag with no value: the guard still judges the commands after it.
func TestMissingFlagValue(t *testing.T) {
	for _, c := range []string{"ssh -o && pkill -f x", "ssh -o | xargs kill", "xargs -n | pkill x"} {
		if check(c, 0) != "`pkill` kills by name or pattern" && check(c, 0) != "`xargs kill` kills PIDs that nobody verified" {
			t.Errorf("%q: %q", c, check(c, 0))
		}
	}
}

// The fallback's word boundaries are Python's: letters beyond ASCII are word characters.
func TestFallbackBoundaries(t *testing.T) {
	for text, want := range map[string]bool{
		"xargs -n1 kill 'x": true, "xargs ünïkill 'x": false, "xargs kill;'x": true, "xargs; kill 'x": false,
		"kill -9 -1 'x": true, "kill -1é 'x": false, "kill $(pgrep x 'x": true, "kill $(psé 'x": false,
		"skill -9 'x": true, " pkill x 'x": true,
	} {
		if got := fallback.MatchString(text); got != want {
			t.Errorf("fallback(%q) = %v, want %v", text, got, want)
		}
	}
}

// Python's str.isdigit decides whether a word before a redirect is its fd.
func TestRedirectFd(t *testing.T) {
	for _, c := range []string{"①>file pkill x", "²>file pkill x", "12>file pkill x"} {
		if check(c, 0) == "" {
			t.Errorf("allowed %q", c)
		}
	}
}

// Administrative operations are guarded; ordinary reads remain available.
func TestCheckAdmin(t *testing.T) {
	for text, denied := range map[string]bool{
		"aws --profile your-org-sso ssm put-parameter --name /p/x --value v --overwrite": true,
		"aws ssm get-parameter --name /p/x --with-decryption --query Parameter.Value":    true,
		"v=$(aws secretsmanager get-secret-value --secret-id x)":                         true,
		"cd x && AWS_PROFILE=your-org-sso aws ecs update-service --force-new-deployment": true,
		"aws ecr get-login-password": true,
		"aws s3 rm s3://b/k --endpoint-url https://s3.us-east-2.amazonaws.com": true,
		"aws ssm get-$op --name x":                                                  true,
		"npx -y vercel@latest env pull":                                             true,
		"aws cognito-identity get-credentials-for-identity --identity-id x":         true,
		"bash -c 'aws ssm put-parameter --name x --value y'":                        true,
		"eval 'vercel deploy'":                                                      true,
		"vercel env pull .env":                                                      true,
		"vercel env add KEY production":                                             true,
		"vercel --prod":                                                             true,
		"vercel --scope your-org deploy":                                            true,
		"ssh exe.dev integrations attach your-integration vm:task-checks":           true,
		"ssh exe.dev int detach cloud-rw vm:x":                                      true,
		"ssh exe.dev new --name t --integration chatgpt-llm,cloud-rw":               true,
		"ssh -o BatchMode=yes exe.dev 'rm old-vm'":                                  true,
		"ssh me@exe.dev share add vm a@b.c --root":                                  true,
		"ssh exe.dev $cmd":                                                          true,
		"ssh -oHostName=exe.dev team-host-alias integrations attach x vm:y":         true,
		"ssh exe.dev. rm x":                                                         true,
		"ssh ssh://exe.dev rm x":                                                    true,
		"ssh $'exe\\x2edev' rm x":                                                   true,
		"ssh -o UserKnownHostsFile=/tmp/exe.dev task-vm rm x":                       false,
		"ssh -oHostName=exe.dev me@alias rm x":                                      true,
		"ssh exe.dev $'\\x72m' x":                                                   true,
		"ssh exe.dev '' \"$cmd\"":                                                   true,
		"ssh exe.dev integrations --json attach x vm:y":                             true,
		"ssh exe.dev integrations --json list":                                      false,
		"ssh exe.dev ls --json":                                                     false,
		"ssh exe.dev integrations list":                                             false,
		"ssh exe.dev help new":                                                      false,
		"ssh task-checks.example.com 'rm -rf ~/wt/x'":                               false,
		"aws --profile your-org-sso ecs describe-services --cluster c --services s": false,
		"aws ssm get-parameter --name /p/x":                                         false,
		"aws logs tail /ecs/x --since 1h":                                           false,
		"aws s3 ls s3://bucket/":                                                    false,
		"aws s3 cp x.webp s3://shots/x.webp --endpoint-url https://example-account.r2.cloudflarestorage.com": false,
		"aws sso login --profile your-org-sso --use-device-code --no-browser":                                false,
		"aws --version":                           false,
		"vercel ls your-dashboard":                false,
		"vercel env ls":                           false,
		"ssh vm 'aws ssm put-parameter --name x'": false,
		"echo aws ssm put-parameter":              false,
	} {
		if got := checkAdmin(text); (got != "") != denied {
			t.Errorf("checkAdmin(%q) = %q, want denied %v", text, got, denied)
		}
	}
}

// Literal / and the home directory are refused, and a variable is
// trusted to hold a value.
func TestCheckCopy(t *testing.T) {
	for text, denied := range map[string]bool{
		"for d in a b; do rsync -az $DIR/ vm.example.com:backup/$d; done": false,
		"for d in a b; do rsync -az / vm.example.com:backup/$d; done":     true,
		"cp -r -t /tmp/out /":                      true,
		"cp -r --target-directory=/tmp/out \"$D\"": false,
		"rsync -a \"${HOME:?}/\" vm:x":             true,
		"rsync -a ~exedev/ vm:x":                   true,
		"eval 'rsync -a $D/ vm:x'":                 false,
		"eval 'rsync -a / vm:x'":                   true,
		"rsync -a /** vm:x":                        true,
		"bash -s <<< 'rsync -a / vm:x'":            true,
		"echo 'rsync -a $D/ vm:x' | bash":          false,
		"rsync -a --exclude / file vm:x":           false,
		"rsync -a \"${HOME:?}/notes.md\" vm:x":     false,
		"rsync -a \"$SRC\" vm:x/":                  false,
		"rsync -a \"\" vm:x/":                      true,
		"rsync -e 'ssh -i k' -a ${SRC:-/} vm:x/":   true,
		"rsync -a ${SRC:-\"/\"} vm:x/":             true,
		"rsync -a ${SRC:-${X:-/}} vm:x/":           true,
		"rsync -a ${SRC:-\\/} vm:x/":               true,
		"rsync -a ${HOME:-/x} vm:x/":               true,
		"rsync -a ${SRC:-$'/'} vm:x/":              true,
		"rsync -a ${SRC:+/} vm:x/":                 true,
		"rsync -a ${SRC:=$'/'} vm:x/":              true,
		"rsync -a ${HOME#prefix} vm:x/":            true,
		"rsync -a ${HOME%/} vm:x/":                 true,
		"rsync -a \"${HOME}/notes.md\" vm:x/":      false,
		"rsync -a ${SRC:+./dist} vm:x/":            false,
		"rsync -a ${SRC:-./dist} vm:x/":            false,
		"bash -c 'rsync -a $X/ vm:'":               false,
		"rsync -a / vm:root/":                      true,
		"scp -r ~ vm:":                             true,
		"rsync -a /home/exedev/ vm:home/":          true,
		"cp -a \"$D\"/* /tmp/x":                    false,
		"rsync -a \"${SRC:?}/\" vm:x/":             false,
		"rsync -a \"$DIR/out\" vm:x/":              false,
		"rsync -a ./dist/ vm:app/":                 false,
		"scp ~/factory-notes/a.md vm:":             false,
		"scp -i ~/.ssh/id vm:/tmp/x .":             false,
		"rsync -a vm:/ ./vm-root/":                 false,
		"cp \"$f\" \"$dest\"":                      false,
		"cp -r ~ /tmp/home-copy":                   false,
		"echo rsync -a / vm:":                      false,
	} {
		if got := checkCopy(text); (got != "") != denied {
			t.Errorf("checkCopy(%q) = %q, want denied %v", text, got, denied)
		}
	}
}

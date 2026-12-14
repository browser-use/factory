#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
export GOTOOLCHAIN=go1.27.4
binary=$(sh "$root/tools/go-lint/install.sh")
report=${GO_LINT_REPORT_DIR:-$(mktemp -d)}
mkdir -p "$report"
report=$(CDPATH= cd -- "$report" && pwd)
# Independent modules: invoke every one even when an earlier one reports findings.
result=0
if sh "$root/tools/go-lint/format.sh" --check >"$report/format.log" 2>&1; then
    printf 'Go formatting PASS\n'
    echo 0 >"$report/format.exit"
else
    code=$?
    echo "$code" >"$report/format.exit"
    printf 'Go formatting FAIL (see %s)\n' "$report/format.log"
    result=1
fi
for module in $(git -C "$root" ls-files --cached --others --exclude-standard -- ':(glob)**/go.mod' | xargs -n1 dirname); do
    mkdir -p "$report/$(dirname "$module")"
    if (cd "$root/$module" && "$binary" run --config "$root/tools/go-lint/.golangci.yml" --max-issues-per-linter 0 --max-same-issues 0 --output.json.path "$report/$module.json") >"$report/$module.log" 2>&1; then
        printf '%s: standard lint PASS\n' "$module"
        echo 0 >"$report/$module.exit"
    else
        code=$?
        echo "$code" >"$report/$module.exit"
        printf '%s: standard lint FAIL (see %s)\n' "$module" "$report/$module.log"
        result=1
    fi
done
printf 'Lint reports: %s\n' "$report"
exit "$result"

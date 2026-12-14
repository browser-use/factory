package frontdesk

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func assertGitHubResponse(t *testing.T, label string, got *httptest.ResponseRecorder, code int, body string) {
	t.Helper()
	if got.Code != code || got.Header().Get("Content-Type") != "application/json" || got.Body.String() != body ||
		(got.Header().Get("Connection") == "close") != (code == 401 || code == 403) {
		t.Fatalf("%s: response = %d %v %q; want %d application/json %q", label, got.Code, got.Header(), got.Body, code, body)
	}
	t.Logf("PARITY %s %d %q %q %q", label, got.Code, got.Header().Get("Content-Type"), got.Header().Get("Connection"), got.Body.String())
}

func TestGitHubIngressParity(t *testing.T) {
	_, cfg := fixture(t)
	track := newTracker(cfg.store, nil, "", "")
	secret := []byte("local-fixture")
	var effects []string
	refresh := func() {
		effects = append(effects, fmt.Sprintf("refresh with %d pending", len(track.pending)))
	}
	cfg.webhook = newGitHubWebhook(secret, track, refresh)
	handler := newHandler(cfg)
	missingCfg := cfg
	missingCfg.webhook = newGitHubWebhook(nil, track, refresh)
	missing := newHandler(missingCfg)
	const accepted = "{\"status\":\"accepted\"}\n"
	const unauthorized = "{\"error\":\"unauthorized\"}\n"
	const invalid = "{\"error\":\"bad payload\"}\n"
	pr := fmt.Sprintf(" {\n\"repository\":{\"full_name\":%q},\"action\":\"closed\",\"pull_request\":{\"number\":7,\"merged\":true,\"base\":{\"ref\":\"main\"}}}\n", factoryRepo)
	other := `{"repository":{"full_name":"fixture/service"},`
	for _, fixture := range []struct {
		name, event, delivery, payload string
		key                            []byte
		code                           int
		body                           string
		effects                        []string
	}{
		{"unsigned", "pull_request", "merge", pr, nil, 401, unauthorized, nil},
		{"wrong secret", "pull_request", "merge", pr, []byte("wrong"), 401, unauthorized, nil},
		{"unsigned malformed", "pull_request", "merge", "{", nil, 401, unauthorized, nil},
		{"signed malformed", "pull_request", "merge", "{", secret, 400, invalid, nil},
		{"invalid repo", "pull_request", "merge", `{"repository":{"full_name":"../repo"}}`, secret, 400, invalid, nil},
		{"oversize", "pull_request", "merge", strings.Repeat(" ", 2<<20+1), secret, 401, unauthorized, nil},
		{"pull request merge", "pull_request", "merge", pr, secret, 202, accepted, []string{"refresh with 0 pending", factoryRepo + "#7"}},
		{"duplicate", "pull_request", "merge", pr, secret, 202, "{\"status\":\"duplicate\"}\n", nil},
		{"pull request no number", "pull_request", "", other + `"number":9}`, secret, 202, accepted, nil},
		{"review", "pull_request_review", "", other + `"pull_request":{"number":9}}`, secret, 202, accepted, []string{"fixture/service#9"}},
		{"check run", "check_run", "", other + `"check_run":{"pull_requests":[{"number":10}]},"check_suite":{"pull_requests":[{"number":11}]}}`, secret, 202, accepted, []string{"fixture/service#10"}},
		{"check suite", "check_suite", "", other + `"check_suite":{"pull_requests":[{"number":11},{"number":12}]}}`, secret, 202, accepted, []string{"fixture/service#11", "fixture/service#12"}},
		{"check run suite fallback", "check_run", "", other + `"check_suite":{"pull_requests":[{"number":11}]}}`, secret, 202, accepted, []string{"fixture/service#11"}},
		{"workflow", "workflow_run", "", other + `"workflow_run":{"head_sha":"workflow"}}`, secret, 202, accepted, []string{"fixture/service@workflow"}},
		{"status", "status", "", other + `"sha":"status","workflow_run":{"head_sha":"ignored"}}`, secret, 202, accepted, []string{"fixture/service@status"}},
		{"deployment", "deployment_status", "", other + `"deployment":{"sha":"deployment"}}`, secret, 202, accepted, []string{"fixture/service@deployment"}},
		{"empty revision", "status", "", other + `"sha":""}`, secret, 202, accepted, []string{"fixture/service@"}},
		{"main push", "push", "", fmt.Sprintf(`{"repository":{"full_name":%q},"ref":"refs/heads/main"}`, factoryRepo), secret, 202, accepted, []string{"refresh with 0 pending"}},
		{"branch push", "push", "", fmt.Sprintf(`{"repository":{"full_name":%q},"ref":"refs/heads/branch"}`, factoryRepo), secret, 202, accepted, nil},
		{"other repo push", "push", "", other + `"ref":"refs/heads/main"}`, secret, 202, accepted, nil},
		{"unknown event", "ping", "", other + `"sha":"ignored"}`, secret, 202, accepted, nil},
	} {
		effects = nil
		clear(track.pending)
		clear(track.due)
		got := sendGitHubFixture(handler, fixture.event, fixture.delivery, fixture.payload, fixture.key)
		assertGitHubResponse(t, fixture.name, got, fixture.code, fixture.body)
		var requests []string
		for key := range track.pending {
			requests = append(requests, fmt.Sprintf("%s#%d", key.repo, key.n))
		}
		for repo, revisions := range track.due {
			for revision := range revisions {
				requests = append(requests, repo+"@"+revision)
			}
		}
		slices.Sort(requests)
		effects = append(effects, requests...)
		if !slices.Equal(effects, fixture.effects) {
			t.Fatalf("%s: effects = %q; want %q", fixture.name, effects, fixture.effects)
		}
		t.Logf("PARITY %s effects %q", fixture.name, effects)
	}
	assertGitHubResponse(t, "unavailable secret", sendGitHubFixture(missing, "pull_request", "", "{", secret), 503, "{\"error\":\"webhook not configured\"}\n")
	assertGitHubResponse(t, "bearer not a signature", do(handler, "POST", "/webhook/github", bearer, pr), 401, unauthorized)
	assertGitHubResponse(t, "GET webhook remains protected", do(handler, "GET", "/webhook/github", "", ""), 401, unauthorized)
	assertGitHubResponse(t, "neighbor remains protected", do(handler, "GET", "/status", "", ""), 401, unauthorized)
}

type githubParityTransport func(*http.Request) (*http.Response, error)

func (transport githubParityTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

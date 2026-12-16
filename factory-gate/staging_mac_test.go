package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The release gate's Mac has no Touch ID: on the staging gate only, a test account's Mac key may talk (calls, spoken
// words, its reads) without an answer key, and never answer; everywhere else a key without an answer key only reads.
func TestStagingTestMacMayTalkWithoutAnswerKey(t *testing.T) {
	may := func(environment string, test bool, answerKey string, method, path string) bool {
		r := &request{gate: &gate{cfg: config{environment: environment}}, Request: httptest.NewRequest(method, forwardPrefix+path, nil)}
		r.session.value = session{Kind: deviceKind, Test: test, AnswerKey: answerKey}
		return r.deviceMay()
	}
	talking := []struct{ method, path string }{
		{"GET", "voice/settings"}, {"POST", "voice/settings"},
		{"POST", "voice/session"}, {"POST", "voice/call"}, {"POST", "voice/end"}, {"POST", "voice/pending/arm"}, {"POST", "voice/turn"}, {"GET", "voice/pending"}, {"GET", "voice/catchup"},
		{"POST", "voice/pending/cancel"}, {"POST", "messages?spoken=1"}, {"GET", "conversation?offset=0&page_size=30&view=all"},
	}
	answering := []struct{ method, path string }{{"POST", "voice/pending/confirm"}, {"POST", "approvals/1.2/answer"}}
	for _, c := range talking {
		if !may("staging", true, "", c.method, c.path) {
			t.Errorf("staging test Mac without an answer key can't %s %s", c.method, c.path)
		}
		for _, refused := range []struct {
			environment string
			test        bool
		}{{"production", true}, {"production", false}, {"staging", false}, {"preview", true}} {
			if may(refused.environment, refused.test, "", c.method, c.path) {
				t.Errorf("%s test=%v Mac without an answer key may %s %s", refused.environment, refused.test, c.method, c.path)
			}
		}
		if !may("production", false, "key", c.method, c.path) {
			t.Errorf("a production voice key can't %s %s", c.method, c.path)
		}
	}
	for _, c := range answering {
		for _, environment := range []string{"staging", "production"} {
			if may(environment, true, "", c.method, c.path) {
				t.Errorf("%s test Mac without an answer key may %s %s", environment, c.method, c.path)
			}
		}
	}
	if !may("staging", true, "", http.MethodGet, "helper/latest") || may("staging", true, "", http.MethodGet, "tasks") {
		t.Error("a staging test Mac key's reads changed")
	}
}

func TestForwardEnvelopeCarriesTalk(t *testing.T) {
	signer, err := newLocalSigner(nil)
	if err != nil {
		t.Fatal(err)
	}
	claims := func(environment string, test bool, answerKey string) forwardClaims {
		r := &request{gate: &gate{cfg: config{environment: environment}, signer: signer, now: time.Now}, Request: httptest.NewRequest("POST", forwardPrefix+"voice/call", nil)}
		r.session.value = session{Kind: deviceKind, Test: test, AnswerKey: answerKey}
		upstream := httptest.NewRequest("POST", "/voice/call", nil)
		if err := r.signForward(upstream, "/voice/call", nil, ""); err != nil {
			t.Fatal(err)
		}
		payload, _, _ := strings.Cut(strings.TrimPrefix(upstream.Header.Get("X-Factory-Gate"), "v1."), ".")
		data, err := base64.RawURLEncoding.DecodeString(payload)
		var c forwardClaims
		if err != nil || json.Unmarshal(data, &c) != nil {
			t.Fatalf("bad envelope %q: %v", payload, err)
		}
		return c
	}
	if c := claims("staging", true, ""); !c.Talk || c.Voice {
		t.Errorf("staging test Mac without an answer key: talk %v voice %v", c.Talk, c.Voice)
	}
	for _, environment := range []string{"staging", "production"} {
		if c := claims(environment, true, "key"); c.Talk || !c.Voice {
			t.Errorf("%s voice key: talk %v voice %v", environment, c.Talk, c.Voice)
		}
	}
	if c := claims("production", true, ""); c.Talk || c.Voice {
		t.Errorf("production Mac without an answer key: talk %v voice %v", c.Talk, c.Voice)
	}
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
)

// A phone key may add or remove its own device for Post's notifications and nothing else on v1, and ending its session
// tells Front desk to drop the devices it registered.
func TestPhonePushDevices(t *testing.T) {
	f, browser, public := v1Fixture(t)
	f.gate.cfg.postPushTopic = "com.example.post"
	phone := f.existingDevice(approvalTestEmail, session{Device: "iPhone", Phone: true, Test: true})
	mac := f.existingDevice(approvalTestEmail, session{Device: "Mac", Test: true})
	var forwarded []capturedForward
	original := frontdeskClient
	t.Cleanup(func() { frontdeskClient = original })
	frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = append(forwarded, captureForward(t, r, public))
		w.WriteHeader(http.StatusOK)
	})}}
	call := func(method, path string, key *http.Cookie, body string, want int) {
		t.Helper()
		f.callHeaders(method, path, nil, body, want, map[string]string{"X-Real-IP": firstIP, "Authorization": "Bearer " + key.Value,
			"Content-Type": "application/json"})
	}
	post := `{"token":"` + hexToken + `","topic":"com.example.post","env":"production"}`
	call("POST", "/v1/push/devices", phone, post, 200)
	call("POST", "/v1/push/devices/remove", phone, `{"token":"`+hexToken+`"}`, 200)
	if len(forwarded) != 2 {
		t.Fatalf("forwarded: %+v", forwarded)
	}
	for _, sent := range forwarded {
		if sent.claims.Ended {
			t.Fatalf("a forwarded request carries the ended claim: %+v", sent.claims)
		}
	}
	claims := forwarded[0].claims
	if !claims.Device || !claims.Phone || claims.App != "" || claims.Path != "/factory/v1/push/devices" || forwarded[0].body != post {
		t.Fatalf("signed claims: %+v %s", claims, forwarded[0].body)
	}
	call("POST", "/v1/push/devices", phone, `{"token":"`+hexToken+`","topic":"com.example.other","env":"production"}`, 403)
	call("POST", "/v1/push/devices", phone, `{"token":"`+hexToken+`","topic":"com.example.post","Topic":"com.example.other","env":"production"}`, 403)
	call("POST", "/v1/push/devices?x=1", phone, post, 403)
	call("POST", "/v1/push/test", phone, `{"token":"`+hexToken+`"}`, 403)
	call("GET", "/v1/cards", phone, "", 403)
	call("POST", "/v1/push/devices", mac, post, 403)
	if len(forwarded) != 2 {
		t.Fatalf("refused requests were forwarded: %+v", forwarded[2:])
	}

	f.call("POST", "/sessions/end", firstIP, browser, `{"id":"`+digest(phone.Value)+`"}`, 204)
	if len(forwarded) != 3 {
		t.Fatalf("no ended-session call: %+v", forwarded)
	}
	ended := forwarded[2]
	sid := sha256.Sum256([]byte(digest(phone.Value)))
	if ended.claims.Path != "/factory/push/ended" || ended.claims.Method != "POST" || ended.claims.Email != approvalTestEmail ||
		ended.claims.SID != hex.EncodeToString(sid[:16]) || !ended.claims.Ended || ended.claims.Device || ended.body != `{"every":false}` {
		t.Fatalf("ended call: %+v %s", ended.claims, ended.body)
	}
	call("POST", "/v1/push/devices", phone, post, 401)
}

const hexToken = "abababababababababababababababababababababababababababababababab"

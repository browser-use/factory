package frontdesk

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A device key (the Mac helper's, the iPhone app's) reads only the open cards that wait on its owner: the one "waiting on
// you" list every page counts (waitsOn). A browser session still gets every card it may see, each marked.
func TestDeviceKeyReadsOnlyWhatWaitsOnItsOwner(t *testing.T) {
	ctx := context.Background()
	e := deskFixture(t)
	if w := e.post(lena, "", "hello"); w.Code != 202 { // lena.w becomes a known desk
		t.Fatal(w.Code, w.Body)
	}
	st := e.cfg.store
	for task, asker := range map[string]string{"own": "admin", "lenas": "lena.w", "shared": "lena.w"} {
		if err := st.update(ctx, task, newTask(task), nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(ctx, task, asker); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(
		`{"ts":"3.1","feature":"own","task":"own","needs":true,"note":"Admin's own card","at":1793850000}`+"\n"+
			`{"ts":"3.2","feature":"lenas","task":"lenas","needs":true,"note":"Lena's card","at":1793850001}`+"\n"+
			`{"ts":"3.3","feature":"shared","task":"shared","needs":true,"note":"Lena's card, shared with Bob","at":1793850002}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.handOver(ctx, "3.3", primaryAdminLogin, secondaryAdminFixture); err != nil { // a card handed over to an admin waits on him alone
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	h := e.srv.factoryRoutes(e.srv.routes())
	read := func(u gateUser) map[string]bool {
		t.Helper()
		w := factoryTestCall(h, "GET", "/approvals", "", u)
		var body struct {
			Approvals []struct {
				ID      string `json:"id"`
				Waiting bool   `json:"waits_on_you"`
			} `json:"approvals"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("GET /approvals as %+v: %d %s", u, w.Code, w.Body)
		}
		out := map[string]bool{}
		for _, a := range body.Approvals {
			out[a.ID] = a.Waiting
		}
		return out
	}
	got := read(factoryAdminUser)
	_, has2 := got["3.2"]
	_, has3 := got["3.3"]
	if len(got) != 2 || !got["3.1"] || !has2 || got["3.2"] || has3 {
		t.Fatalf("browser: %v, want 3.1 waiting and 3.2, not 3.3, which was handed over to Bob", got)
	}
	for _, key := range []gateUser{
		{Email: factoryAdminUser.Email, Admin: true, Key: true, Device: "build machine"},
		{Email: factoryAdminUser.Email, Admin: true, Key: true, Voice: true, Talk: true, DeviceKind: "iPhone", Device: "iPhone"},
	} {
		if got := read(key); len(got) != 1 || !got["3.1"] {
			t.Errorf("device %q: %v, want only the card waiting on Admin", key.Device, got)
		}
	}
	bob := gateUser{Email: secondaryAdminFixture, Admin: true, Key: true, Device: "Bob's Mac"}
	if got := read(bob); len(got) != 1 || !got["3.3"] {
		t.Errorf("Bob's device: %v, want only the card handed over to him", got)
	}
}

// A signed device envelope is what makes a request a device key's read: verify sets Key from the device claim alone.
func TestGateDeviceClaimSetsKey(t *testing.T) {
	public, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &gateVerifier{keys: map[string]ed25519.PublicKey{"production": public}, now: time.Now, nonces: make(map[[16]byte]int64)}
	for _, device := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/factory/approvals", nil)
		var nonce [16]byte
		rand.Read(nonce[:])
		hash := sha256.Sum256(nil)
		claims := map[string]any{"email": factoryAdminUser.Email, "sid": strings.Repeat("ab", 16), "admin": true, "device": device,
			"device_name": "build machine", "method": http.MethodGet, "path": "/factory/approvals", "body": hex.EncodeToString(hash[:]),
			"iat": time.Now().Unix(), "nonce": base64.RawURLEncoding.EncodeToString(nonce[:]), "env": "production"}
		envelope := "v1." + base64.RawURLEncoding.EncodeToString([]byte(jl(t, claims)))
		req.Header.Set("X-Factory-Gate", envelope+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(signer, []byte(envelope))))
		user, status, reason, _ := verifier.verify(httptest.NewRecorder(), req, false)
		if status != http.StatusOK || user.Key != device || (device && user.Device != "build machine") {
			t.Errorf("device=%v: status %d %s, user %+v", device, status, reason, user)
		}
	}
}

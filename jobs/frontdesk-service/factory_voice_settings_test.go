package frontdesk

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestVoiceSettingsLayout(t *testing.T) {
	server := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	h := server.factoryRoutes(server.routes())
	admin := gateUser{Email: "admin@staff.example.com"}
	other := gateUser{Email: secondaryAdminFixture}
	check := gateUser{Email: factoryCheck}
	const on = `{"engine":"gpt-live","chat_context":true,"voice":"marin"}`
	const off = `{"engine":"gpt-live","chat_context":false,"voice":"marin"}`
	const gemini = `{"engine":"gemini-live","chat_context":false,"voice":"marin"}`
	const conflict = `{"detail":"Pick it once in Factory's Settings on the web; then it follows you here."}`
	assert := func(user gateUser, method, path, body string, code int, want string) {
		t.Helper()
		response := factoryTestCall(h, method, path, body, user)
		if response.Code != code || want != "" && strings.TrimSpace(response.Body.String()) != want {
			t.Fatalf("%s %s %s: %d %s; want %d %s", user.Email, method, path, response.Code, response.Body, code, want)
		}
	}
	assert(admin, "GET", "/voice/settings", "", 200, on)
	assert(check, "GET", "/voice/settings", "", 200, on)
	assert(other, "GET", "/voice/settings", "", 200, off)
	assert(other, "POST", "/voice/settings", `{"engine":"gemini-live"}`, 409, conflict)
	assert(other, "GET", "/layout", "", 200, emptyFactoryLayout)
	assert(check, "POST", "/voice/settings", `{"chat_context":false}`, 403, "")
	assert(admin, "GET", "/voice/settings", "", 200, on)
	assert(admin, "POST", "/voice/settings?desk=bob", `{"chat_context":false}`, 422, "")
	assert(other, "GET", "/voice/settings?desk=admin", ``, 422, "")

	const noChat = `{"layout":{"panels":[{"id":"cards","slot":"right","options":{"cardBox":true}}]}}`
	assert(other, "POST", "/layout", noChat, 200, "")
	assert(other, "POST", "/voice/settings", `{"chat_context":true}`, 409, conflict)
	assert(other, "GET", "/layout", "", 200, noChat)
	assert(other, "GET", "/voice/settings", "", 200, off)

	assert(other, "POST", "/layout", `{"layout":{"panels":[{"id":"chat","slot":"main"}]}}`, 200, "")
	assert(other, "POST", "/voice/settings", `{"chat_context":true}`, 200, on)
	assert(other, "POST", "/voice/settings", `{"engine":"gemini-live"}`, 200, `{"engine":"gemini-live","chat_context":true,"voice":"marin"}`)
	assert(other, "POST", "/voice/settings", `{"chat_context":false}`, 200, gemini)

	const layout = `{"layout":{"panels":[{"id":"chat","options":{"title":"D\u0065sk","voiceEngine":"gpt-live","voiceChatContext":true,"size":9007199254740993},"slot":"main"},{"id":"cards","slot":"right","options":{"cardBox":true,"weight":1e400}}]}}`
	assert(admin, "POST", "/layout", layout, 200, "")
	assert(admin, "POST", "/voice/settings", `{"engine":"gemini-live","chat_context":false}`, 200, gemini)
	response := factoryTestCall(h, "GET", "/layout", "", admin)
	want := strings.NewReplacer(`"gpt-live"`, `"gemini-live"`, `"voiceChatContext":true`, `"voiceChatContext":false`).Replace(layout)
	decode := func(body string) any {
		t.Helper()
		decoder := json.NewDecoder(strings.NewReader(body))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if response.Code != 200 || !reflect.DeepEqual(decode(response.Body.String()), decode(want)) {
		t.Fatalf("stored layout: %d %s; want %s", response.Code, response.Body, want)
	}

	for _, bad := range []string{
		``, `null`, `[]`, `{}`, `{"engine":null}`, `{"chat_context":null}`, `{"engine":"other"}`,
		`{"engine":true}`, `{"chat_context":"true"}`, `{"engine":"gpt-live","desk":"admin"}`,
		`{"chat_context":true} {}`, `{"chat_context":true} null`, `{"chat_context":true} x`, `{"chat_context":false`,
		`{"chat_context":true}` + strings.Repeat(" ", 1024),
		`{"voice":"nova"}`, `{"voice":"Marin"}`, `{"voice":null}`, `{"voice":"cedar","engine":"gpt-live"}`,
		`{"voice":"cedar","chat_context":true}`,
	} {
		assert(admin, "POST", "/voice/settings", bad, 422, "")
	}
	assert(admin, "GET", "/voice/settings", "", 200, gemini)
}

func TestVoiceSettingsLayoutBodyLimit(t *testing.T) {
	server := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	handler := server.factoryRoutes(server.routes())
	user := gateUser{Email: secondaryAdminFixture}
	const prefix = `{"layout":{"panels":[{"id":"chat","slot":"main","options":{"size":`
	const suffix = `}}]}}`
	layout := prefix + strings.Repeat("1", maxLayoutBody-len(prefix)-len(suffix)) + suffix
	if response := factoryTestCall(handler, "POST", "/layout", layout, user); response.Code != 200 {
		t.Fatalf("saving layout: %d %s", response.Code, response.Body)
	}
	if response := factoryTestCall(handler, "POST", "/voice/settings", `{"engine":"gemini-live"}`, user); response.Code != 422 {
		t.Fatalf("saving voice settings: got %d, want 422", response.Code)
	}
	if response := factoryTestCall(handler, "GET", "/layout", "", user); response.Code != 200 || strings.TrimSpace(response.Body.String()) != layout {
		t.Fatalf("layout changed after a rejected save: status %d", response.Code)
	}
}

func TestVoiceSettingsOfReadsChatContextAsCallsDo(t *testing.T) {
	layout := `{"panels":[{"id":"chat","options":{"voiceChatContext":false},"options":{"other":1}}]}`
	_, set, err := layoutBool(json.RawMessage(layout), "chat", voiceContextOption)
	if err != nil {
		t.Fatal(err)
	}
	if got := voiceSettingsOf(layout, primaryAdminLogin+"@staff.example.com").ChatContext; set || !got {
		t.Fatalf("set=%t chat_context=%t; want both parsers to see no saved choice (default on for Admin)", set, got)
	}
}

func TestVoiceSettingsOfSkipsEarlierRepeatedOptions(t *testing.T) {
	layout := `{"panels":[{"id":"chat","options":[],"options":{"voiceChatContext":true,"voiceEngine":"gemini-live"}}]}`
	got := voiceSettingsOf(layout, "someone@staff.example.com")
	if !got.ChatContext || got.Engine != "gemini-live" {
		t.Fatalf("got %+v; want the last options object read, as calls read it", got)
	}
}

func TestVoiceSettingsOfReadsLastRepeatedPanels(t *testing.T) {
	layout := `{"panels":"bad","panels":[{"id":"chat","slot":"main","options":{"voiceChatContext":false,"voiceEngine":"gemini-live"}}]}`
	on, set, err := layoutBool(json.RawMessage(layout), "chat", voiceContextOption)
	got := voiceSettingsOf(layout, primaryAdminLogin+"@staff.example.com")
	if err != nil || !set || on || got.ChatContext || got.Engine != "gemini-live" {
		t.Fatalf("layoutBool=%t,%t,%v settings=%+v; want the last panels read by both", on, set, err, got)
	}
}

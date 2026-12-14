package frontdesk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const emptyFactoryLayout = `{"layout":null}`
const cardsFactoryLayout = `{"layout":{"panels":[{"id":"cards","slot":"right"}]}}`
const chatFactoryLayout = `{"layout":{"panels":[{"id":"chat","slot":"main","options":{"liveDictation":true,"size":1.5,"title":"Desk"}}]}}`

func TestFactoryLayoutOwnership(t *testing.T) {
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.desks.records = []deskRecord{
		{ID: "bob", Email: secondaryAdminFixture},
		{ID: "bob-emil", Owner: "bob", Email: secondaryAdminFixture},
		{ID: "removed", Owner: "bob", Email: secondaryAdminFixture, Removed: true},
	}
	h := s.factoryRoutes(s.routes())
	check := gateUser{Email: factoryCheck}
	staff := gateUser{Email: secondaryAdminFixture, Admin: true}
	for _, test := range []struct {
		user                       gateUser
		method, query, body, reply string
		status                     int
	}{
		{staff, "GET", "", "", emptyFactoryLayout, 200},
		{staff, "POST", "?desk=admin&email=admin@staff.example.com", cardsFactoryLayout, cardsFactoryLayout, 200},
		{check, "GET", "", "", emptyFactoryLayout, 200},
		{gateUser{Email: " admin@staff.example.com "}, "POST", "?desk=bob", chatFactoryLayout, chatFactoryLayout, 200},
		{check, "GET", "?desk=bob-emil", "", cardsFactoryLayout, 200},
		{staff, "GET", "?desk=bob-emil", "", cardsFactoryLayout, 200},
		{staff, "GET", "?desk=removed", "", "", 403},
		{staff, "GET", "?desk=bob&desk=admin", "", "", 422},
		{staff, "GET", "?desk=", "", "", 422},
		{check, "POST", "", cardsFactoryLayout, "", 403},
		{check, "GET", "", "", chatFactoryLayout, 200},
		{gateUser{Email: "other@example.com"}, "GET", "", "", "", 403},
	} {
		w := factoryTestCall(h, test.method, "/layout"+test.query, test.body, test.user)
		if w.Code != test.status || test.reply != "" && strings.TrimSpace(w.Body.String()) != test.reply {
			t.Errorf("%s %s%s: %d %s; want %d %s", test.user.Email, test.method, test.query, w.Code, w.Body, test.status, test.reply)
		}
		if test.status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("cache policy: %s", w.Header())
		}
	}
}

func TestFactoryLayoutValidation(t *testing.T) {
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	h := s.factoryRoutes(s.routes())
	for _, body := range []string{
		`{}`, emptyFactoryLayout, `{"layout":{"panels":null}}`, `{"layout":{"panels":[null]}}`,
		`{"layout":{"panels":[{"id":"Chat","slot":"main"}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","extra":true}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"title":null}}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"title":"\u0000"}}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"title":"\ud800"}}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"size":1e999999}}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"live_dictation":true}}]}}`,
		`{"layout":{"panels":[{"id":"chat","slot":"main","options":{"title":"` + strings.Repeat("é", 201) + `"}}]}}`,
		`{"layout":{"panels":[` + strings.Repeat(`{"id":"chat","slot":"main"},`, 50) + `null]}}`,
		cardsFactoryLayout + ` {}`, cardsFactoryLayout + strings.Repeat(" ", maxLayoutBody),
	} {
		if w := factoryTestCall(h, "POST", "/layout", body, factoryAdminUser); w.Code != 422 {
			t.Errorf("body of %d bytes: %d %s; want 422", len(body), w.Code, w.Body)
		}
	}
	if w := factoryTestCall(h, "GET", "/layout", "", factoryAdminUser); strings.TrimSpace(w.Body.String()) != emptyFactoryLayout {
		t.Fatalf("invalid layout was saved: %d %s", w.Code, w.Body)
	}
	if w := factoryTestCall(h, "POST", "/layout", cardsFactoryLayout+strings.Repeat(" ", maxLayoutBody-len(cardsFactoryLayout)), factoryAdminUser); w.Code != 200 {
		t.Fatalf("body exactly at limit: %d %s", w.Code, w.Body)
	}
	if w := factoryTestCall(h, "POST", "/layout", `{"layout":{"panels":[{"id":"chat","slot":"main","options":{"title":"\ud83d\ude00"}}]}}`, factoryAdminUser); w.Code != 200 {
		t.Fatalf("surrogate pair: %d %s", w.Code, w.Body)
	}
}

func TestFactoryLayoutImport(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.db")
	file := filepath.Join(dir, "export.jsonl")
	s := newServer(config{alertsPath: path})
	h := s.factoryRoutes(s.routes())
	line := func(email, layout, at string) string {
		return fmt.Sprintf("{\"email\":%q,\"layout\":%s,\"updated_at\":%q}\n", email, strings.TrimSuffix(strings.TrimPrefix(layout, `{"layout":`), "}"), at)
	}
	const older = "2024-11-28T15:00:00+05:30"
	const newer = "2024-11-28T10:00:01Z"
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"import", file}
	write(line(secondaryAdminFixture, chatFactoryLayout, older) + "invalid\n")
	if err := runLayoutCommand(ctx, path, args, io.Discard); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("invalid export: %v", err)
	}
	read := func(user gateUser, want string) {
		t.Helper()
		if w := factoryTestCall(h, "GET", "/layout", "", user); w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("%s: %d %s; want %s", user.Email, w.Code, w.Body, want)
		}
	}
	read(gateUser{Email: secondaryAdminFixture}, emptyFactoryLayout)
	write(line(" admin@staff.example.com ", chatFactoryLayout, older) + line(secondaryAdminFixture, cardsFactoryLayout, newer) + line(secondaryAdminFixture, chatFactoryLayout, older))
	var out bytes.Buffer
	if err := runLayoutCommand(ctx, path, args, &out); err != nil || out.String() != "Processed 3 layout rows\n" {
		t.Fatalf("import: %v %s", err, &out)
	}
	read(gateUser{Email: factoryCheck}, chatFactoryLayout)
	read(gateUser{Email: secondaryAdminFixture}, cardsFactoryLayout)
	db, err := openLayoutDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var at string
	if err := db.QueryRow(`SELECT updated_at FROM front_desk_layout WHERE email = 'admin@staff.example.com'`).Scan(&at); err != nil || at != "2024-11-28T09:30:00.000000000Z" {
		t.Fatalf("timestamp: %q %v", at, err)
	}
	if w := factoryTestCall(h, "POST", "/layout", cardsFactoryLayout, factoryAdminUser); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if err := runLayoutCommand(ctx, path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	read(factoryAdminUser, cardsFactoryLayout)
}

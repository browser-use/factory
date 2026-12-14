package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A saved layout's Report style is the report field of its chat panel's look; anything else is Quiet.
func TestReportStyleOf(t *testing.T) {
	for _, c := range []struct{ layout, want string }{
		{`{"panels":[{"id":"chat","options":{"look":"mode:dark.report:artifact"}}]}`, "artifact"},
		{`{"panels":[{"id":"chat","options":{"look":"mode:paper.accent:tide"}}]}`, "quiet"},
		{`{"panels":[{"id":"chat","options":{"look":"mode:dark.report:loud"}}]}`, "quiet"},
		// the last valid field wins, as in the dashboard (parseLook)
		{`{"panels":[{"id":"chat","options":{"look":"mode:dark.report:artifact.report:quiet"}}]}`, "quiet"},
		{`{"panels":[{"id":"chat","options":{"look":"report:artifact.report:loud"}}]}`, "artifact"},
		{`{"panels":[{"id":"chat","options":{"look":"report:quiet.report:artifact:extra"}}]}`, "artifact"},
		{`{"panels":[{"id":"tasks","options":{"look":"report:artifact"}},{"id":"chat"}]}`, "quiet"},
		{`{"panels":[]}`, "quiet"},
		{``, "quiet"},
	} {
		if got := reportStyleOf(json.RawMessage(c.layout)); got != c.want {
			t.Errorf("reportStyleOf(%s) = %q, want %q", c.layout, got, c.want)
		}
	}
}

// layout report prints a person's Report style from the saved layouts, Quiet for someone who never saved one.
func TestLayoutReportCommand(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := openLayoutDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, saveLayoutSQL, "admin@staff.example.com",
		`{"panels":[{"id":"chat","options":{"look":"mode:dark.report:artifact"}}]}`, time.Now().UTC().Format(layoutTimestamp)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for login, want := range map[string]string{"admin": "artifact\n", "bob": "quiet\n"} {
		var out bytes.Buffer
		if err := runLayoutCommand(ctx, path, []string{"report", login}, &out); err != nil || out.String() != want {
			t.Errorf("layout report %s = %q, %v; want %q", login, out.String(), err, want)
		}
	}
	// on a machine without the store it refuses, and makes none
	missing := filepath.Join(t.TempDir(), "none.db")
	if err := runLayoutCommand(ctx, missing, []string{"report", "admin"}, io.Discard); err == nil {
		t.Error("layout report without a store printed a style")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("layout report made a store")
	}
	// nor where a tasks database has no layouts (a task VM's), and it adds no table there
	other := filepath.Join(t.TempDir(), "tasks.db")
	odb, err := sql.Open("sqlite", "file:"+other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := odb.ExecContext(ctx, `CREATE TABLE tasks (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	_ = odb.Close()
	if err := runLayoutCommand(ctx, other, []string{"report", "admin"}, io.Discard); err == nil {
		t.Error("layout report without layouts printed a style")
	}
	odb, _ = sql.Open("sqlite", "file:"+other)
	var n int
	if err := odb.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'front_desk_layout'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("layout report added the layout table (%d, %v)", n, err)
	}
	_ = odb.Close()
}

// card-page -report draws the style on the page's root, inside the helper's stamp; another value is refused.
func TestCardPageReport(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "spec.json")
	if err := os.WriteFile(spec, []byte(`{"kind":"Report","title":"Comet postcards this week","lead":"The print shop delivered 320 comet postcards.","sections":[{"heading":"Delivery","bullets":["320 postcards"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.html")
	for _, style := range []string{"quiet", "artifact"} {
		if err := runCardPage("../..", []string{"-report", style, spec, out}); err != nil {
			t.Fatal(err)
		}
		page, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(page), `<html lang="en" data-report="`+style+`">`) || !madeByHelper(string(page)) {
			t.Errorf("-report %s: root or stamp wrong: %.200s", style, page)
		}
	}
	if err := runCardPage("../..", []string{spec, out}); err != nil {
		t.Fatal(err)
	}
	if page, _ := os.ReadFile(out); strings.Contains(string(page), "<html lang=\"en\" data-report") {
		t.Error("a page without -report carries a style")
	}
	if err := runCardPage("../..", []string{"-report", "loud", spec, out}); err == nil {
		t.Error("-report loud was accepted")
	}
}

package alerts

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAlertBriefPrintsTheFlagsForRaise(t *testing.T) {
	dir := t.TempDir()
	tmpl := filepath.Join(dir, "t.md")
	os.WriteFile(tmpl, []byte("{job} {task}"), 0o644)
	s := &BriefWriter{Workers: filepath.Join(dir, "w"), Briefs: filepath.Join(dir, "factory-notes"), Template: tmpl, AgentProgram: "false"}
	var out bytes.Buffer
	if err := s.Run([]string{"--job", "run-creation"}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "--task alert-run-creation --brief " + filepath.Join(s.Briefs, "brief-alert-run-creation.md") + "\n"; out.String() != want {
		t.Fatalf("%q", out.String())
	}
	out.Reset()
	if err := s.Run([]string{"--job", "run-creation"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "--task alert-run-creation\n" {
		t.Fatalf("within a day: %q", out.String())
	}
}

func TestAlertBriefJoinsOnlyALiveInvestigator(t *testing.T) {
	dir := t.TempDir()
	tmpl := filepath.Join(dir, "t.md")
	os.WriteFile(tmpl, []byte("{job} {task}"), 0o644)
	newRun := "--task alert-run-creation --brief " + filepath.Join(dir, "brief-alert-run-creation.md") + "\n"
	for _, c := range []struct{ name, pid, want string }{
		{"gone", "", newRun},
		{"dead pid left by a crash", `,"pid":1073741824`, newRun},
		{"malformed agent", fmt.Sprintf(`,"pid":%d,"startedAt":"not a number"`, os.Getpid()), newRun},
		{"live", fmt.Sprintf(`,"pid":%d`, os.Getpid()), "--task alert-run-creation\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := t.TempDir()
			claude := filepath.Join(w, "claude")
			os.WriteFile(claude, []byte("#!/bin/sh\necho '[{\"name\":\"alert-run-creation\",\"state\":\"blocked\""+c.pid+"}]'\n"), 0o700)
			s := &BriefWriter{Workers: w, Briefs: dir, Template: tmpl, AgentProgram: claude}
			var out bytes.Buffer
			if err := s.Run([]string{"--job", "run-creation"}, &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != c.want {
				t.Fatalf("got %q, want %q", out.String(), c.want)
			}
		})
	}
}

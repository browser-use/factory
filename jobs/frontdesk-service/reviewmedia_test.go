package frontdesk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReviewMediaKeepsALargeVideoUnderTheRouterLimit(t *testing.T) {
	video := testClip(t, "noise.mp4", "-f", "lavfi", "-i", "nullsrc=s=1280x720:rate=5:duration=40,geq=random(1)*255:128:128", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	dir := t.TempDir()
	path := filepath.Join(dir, "noise.mp4")
	if err := os.WriteFile(path, video, 0o600); err != nil {
		t.Fatal(err)
	}
	// The fake codex fails like the account-router when the attached images exceed maxAttachBytes.
	codex := "#!/bin/sh\ntotal=0\nwhile [ $# -gt 0 ]; do\n  case $1 in -i) total=$((total + $(stat -c %s \"$2\"))); shift ;; -o) out=$2; shift ;; esac\n  shift\ndone\n" +
		"cat >/dev/null\n[ $total -le " + strconv.Itoa(maxAttachBytes) + " ] || { echo \"413: $total bytes\" >&2; exit 1; }\nprintf 'Checked.\\nVERDICT: PASS\\n' >\"$out\"\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(codex), 0o700); err != nil { //nolint:gosec // The fake codex must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	verdict, err := reviewMedia(context.Background(), []string{path}, "noise", filepath.Join(dir, "note.md"))
	if err != nil || verdict != "PASS" {
		t.Fatalf("reviewMedia = %q, %v; want PASS", verdict, err)
	}
}

// The scan's problems fail the review whatever Codex says, and Codex hears the sound through its transcript.
func TestReviewMediaScanProblemsFailAndSoundIsHeard(t *testing.T) {
	var asked atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil || r.FormValue("model") != "whisper-1" || r.FormValue("temperature") != "0" {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		asked.Store(true)
		_, _ = w.Write([]byte(`{"text":"Hey Post, what's waiting?","segments":[{"start":0.2,"end":1.4,"text":" Hey Post, what's waiting?"}]}`))
	}))
	defer srv.Close()
	t.Setenv("REVIEW_MEDIA_TRANSCRIBE_URL", srv.URL)
	dir := t.TempDir()
	prompt := filepath.Join(dir, "prompt.txt")
	codex := "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  case $1 in -o) out=$2; shift ;; esac\n  shift\ndone\ncat >" + prompt + "\nprintf 'Looks right.\\nVERDICT: PASS\\n' >\"$out\"\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(codex), 0o700); err != nil { //nolint:gosec // The fake codex must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	enc := []string{"-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "aac", "-shortest"}
	clean := writeClip(t, "clean.mp4", append([]string{"-f", "lavfi", "-i", noiseVideo, "-f", "lavfi", "-i", toneAudio}, enc...)...)
	if verdict, err := reviewMedia(context.Background(), []string{clean}, "a clip", filepath.Join(dir, "clean.md")); err != nil || verdict != "PASS" {
		t.Fatalf("clean: %q, %v", verdict, err)
	}
	if p, _ := os.ReadFile(prompt); !asked.Load() || !strings.Contains(string(p), "- 0.20–1.40: Hey Post, what's waiting?") {
		t.Fatalf("the prompt lacks the transcript (asked %v):\n%s", asked.Load(), p)
	}
	cut := writeClip(t, "cut.mp4", append([]string{"-f", "lavfi", "-i", noiseVideo, "-f", "lavfi", "-i", toneAudio, "-af", "volume=enable='between(t,1,1.5)':volume=0"}, enc...)...)
	if verdict, err := reviewMedia(context.Background(), []string{cut}, "a clip", filepath.Join(dir, "cut.md")); err != nil || verdict != "FAIL" {
		t.Fatalf("cut: %q, %v; want FAIL though Codex passed it", verdict, err)
	}
	srv.Close()
	if _, err := reviewMedia(context.Background(), []string{clean}, "a clip", filepath.Join(dir, "deaf.md")); err == nil {
		t.Fatal("a review that could not hear the sound did not fail")
	}
	partial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blank":
			_, _ = w.Write([]byte(`{"text":"Hey Post, approve the card","segments":[{"start":0,"end":1,"text":""}]}`))
			return
		case "/short":
			_, _ = w.Write([]byte(`{"text":"Hey Post, approve the card","segments":[{"start":0,"end":1,"text":"Hey Post"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"text":"Hey Post, approve the card"}`))
	}))
	defer partial.Close()
	t.Setenv("REVIEW_MEDIA_TRANSCRIBE_URL", partial.URL)
	if _, err := reviewMedia(context.Background(), []string{clean}, "a clip", filepath.Join(dir, "partial.md")); err == nil {
		t.Fatal("a transcript without its segments passed as silence")
	}
	t.Setenv("REVIEW_MEDIA_TRANSCRIBE_URL", partial.URL+"/blank")
	if _, err := reviewMedia(context.Background(), []string{clean}, "a clip", filepath.Join(dir, "blank.md")); err == nil {
		t.Fatal("blank timed segments passed though the text holds words")
	}
	t.Setenv("REVIEW_MEDIA_TRANSCRIBE_URL", partial.URL+"/short")
	if _, err := reviewMedia(context.Background(), []string{clean}, "a clip", filepath.Join(dir, "short.md")); err == nil {
		t.Fatal("timed segments missing words of the text passed")
	}
}

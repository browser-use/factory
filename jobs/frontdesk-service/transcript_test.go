package frontdesk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkReadTranscriptAppend(b *testing.B) {
	raw := `{"type":"assistant","uuid":"a","timestamp":"2026-11-04T07:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 2048) + `"}]}}` + "\n"
	path := filepath.Join(b.TempDir(), "session.jsonl")
	body := strings.Repeat(raw, (30_000_000+len(raw)-1)/len(raw))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		b.Fatal(err)
	}
	body = ""
	readTranscript(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := f.WriteString(raw); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		readTranscript(path)
	}
	b.StopTimer()
}

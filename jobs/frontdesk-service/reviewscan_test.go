package frontdesk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	noiseVideo = "color=c=gray:s=320x240:rate=10:duration=3,noise=alls=100:allf=t+u" // every frame differs, so nothing holds
	toneAudio  = "sine=f=440:d=3"
	boxVideo   = "color=c=gray:s=320x240:rate=10:duration=3[a];color=c=white:s=40x80:rate=10[b];[a][b]overlay=x='t*100':y=80:shortest=1"
)

// boxClip is a white box crossing a grey screen, its left edge at x (an expression of t): motion at a steady pace, so lost
// frames show as a hold and a jump.
func boxClip(size string, rate int, seconds float64, box, x string) string {
	return fmt.Sprintf("color=c=gray:s=%s:rate=%d:duration=%g[a];color=c=white:s=%s:rate=%d[b];[a][b]overlay=x='%s':y=40:shortest=1", size, rate, seconds, box, rate, x)
}

func writeClip(t *testing.T, name string, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, testClip(t, name, args...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The scan finds each kind of bad file, with a real-rate frame sheet around it, and finds nothing on a clean one or in
// rests: a screen that holds still between motions and a sound that fades into a pause.
func TestScanVideoFindsBadPlayback(t *testing.T) {
	video := []string{"-f", "lavfi", "-i", noiseVideo}
	box := []string{"-f", "lavfi", "-i", boxVideo}
	tone := []string{"-f", "lavfi", "-i", toneAudio}
	enc := []string{"-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "aac", "-shortest"}
	join := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for _, tc := range []struct {
		name, file, want string
		problem          bool
		args             []string
	}{
		{"clean", "clean.mp4", "It found no playback problem", false, join(video, tone, enc)},
		{"dropped frames", "drop.mp4", "frames lost in motion: the picture holds for 0.60 s from 0.90 s", true,
			join(box, []string{"-vf", "select=not(between(n\\,10\\,14))", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264"})},
		{"short drop", "short.mp4", "frames lost in motion: the picture holds for 0.08 s from 0.98 s", true,
			join([]string{"-f", "lavfi", "-i", boxClip("160x120", 60, 2, "20x40", "mod(t*240,160)")}, []string{"-vf", "select=not(between(n\\,60\\,63))", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264"})},
		{"repeated frames", "freeze.mp4", "frames lost in motion: the picture holds for 1.20 s from 0.90 s", true,
			join(box, []string{"-filter_complex", "[0:v]split[a][b];[a][b]freezeframes=first=10:last=20:replace=9", "-pix_fmt", "yuv420p", "-c:v", "libx264"})},
		{"rest", "rest.mp4", "1 hold(s) where the screen rests", false,
			join([]string{"-f", "lavfi", "-i", boxClip("320x240", 10, 3, "40x80", "if(lt(t,1),t*100,if(lt(t,1.5),100,100+(t-1.5)*100))")}, []string{"-pix_fmt", "yuv420p", "-c:v", "libx264"})},
		{"black frames", "black.mp4", "black frames for 0.20 s from 1.00 s", true,
			join(video, []string{"-vf", "drawbox=c=black:t=fill:enable='between(t,1,1.15)'", "-pix_fmt", "yuv420p", "-c:v", "libx264"})},
		{"audio gap", "agap.mkv", "audio packet step of 0.5", true,
			join(video, tone, []string{"-af", "aselect=not(between(t\\,1\\,1.5)),asetpts=PTS", "-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "pcm_s16le"})},
		{"cut", "cut.mp4", "sound cut off: it stops at", true, join(video, tone, []string{"-af", "volume=enable='between(t,1,1.5)':volume=0"}, enc)},
		{"pause", "pause.mp4", "1 silence(s) of 0.1 s or more that the sound fades into", false,
			join(video, tone, []string{"-af", "volume='if(between(t,0.8,1),(1-t)/0.2,if(between(t,1,1.5),0,1))':eval=frame"}, enc)},
		{"late audio", "late.mp4", "the audio starts at 0.4", true, join(video, []string{"-itsoffset", "0.5"}, tone, []string{"-map", "0:v", "-map", "1:a"}, enc)},
		{"no audio", "mute.mp4", "no audio track", false, join(video, []string{"-pix_fmt", "yuv420p", "-c:v", "libx264"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeClip(t, tc.file, tc.args...)
			scan, err := scanVideo(context.Background(), path, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(scan.report, tc.want) {
				t.Fatalf("the report lacks %q:\n%s", tc.want, scan.report)
			}
			if tc.problem != (scan.points > 0) || tc.problem != (len(scan.sheets) > 0) {
				t.Fatalf("%d problems and %d sheets:\n%s", scan.points, len(scan.sheets), scan.report)
			}
			for _, s := range scan.sheets {
				if info, err := os.Stat(s); err != nil || info.Size() == 0 {
					t.Fatalf("sheet %s: %v", s, err)
				}
			}
		})
	}
}

// A file the scan cannot read fails the review instead of passing unscanned.
func TestScanVideoErrorFails(t *testing.T) {
	writeClip(t, "probe.mp4", "-f", "lavfi", "-i", noiseVideo, "-pix_fmt", "yuv420p", "-c:v", "libx264") // skips without ffmpeg
	path := filepath.Join(t.TempDir(), "broken.mp4")
	if err := os.WriteFile(path, []byte("not a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := scanVideo(context.Background(), path, t.TempDir()); err == nil {
		t.Fatal("a broken file scanned without an error")
	}
	if _, err := reviewMedia(context.Background(), []string{path}, "a clip", filepath.Join(t.TempDir(), "note.md")); err == nil {
		t.Fatal("review-media passed a file it could not scan")
	}
}

// review-media gives Codex the scan's problems and their frame sheet, and the note records the scan.
func TestReviewMediaSendsTheScanToCodex(t *testing.T) {
	path := writeClip(t, "drop.mp4", "-f", "lavfi", "-i", boxVideo, "-vf", "select=not(between(n\\,10\\,14))", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	dir := t.TempDir()
	prompt, images := filepath.Join(dir, "prompt.txt"), filepath.Join(dir, "images.txt")
	codex := "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  case $1 in -i) echo \"$2\" >>" + images + "; shift ;; -o) out=$2; shift ;; esac\n  shift\ndone\n" +
		"cat >" + prompt + "\nprintf 'Choppy at 0.9 s.\\nVERDICT: FAIL\\n' >\"$out\"\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(codex), 0o700); err != nil { //nolint:gosec // The fake codex must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	note := filepath.Join(dir, "note.md")
	verdict, err := reviewMedia(context.Background(), []string{path}, "a clip", note)
	if err != nil || verdict != "FAIL" {
		t.Fatalf("reviewMedia = %q, %v; want FAIL", verdict, err)
	}
	p, _ := os.ReadFile(prompt)
	im, _ := os.ReadFile(images)
	n, _ := os.ReadFile(note)
	if !strings.Contains(string(p), "frames lost in motion: the picture holds for 0.60 s from 0.90 s") || !strings.Contains(string(p), "sheet 1, around 0.90 s: frames at") {
		t.Fatalf("the prompt lacks the scan:\n%s", p)
	}
	if got := strings.Count(string(im), "\n"); got != 4 { // three sampled frames and one sheet
		t.Fatalf("%d images attached, want 4:\n%s", got, im)
	}
	if !strings.Contains(string(n), "\nscan: drop.mp4 1 problem(s)\n") {
		t.Fatalf("the note lacks the scan line:\n%s", n)
	}
	if err := checkReviewed([]string{path}, []string{note}); err == nil || !strings.Contains(err.Error(), "review it again") {
		t.Fatalf("checkReviewed of a failed review = %v", err)
	}
}

// --known-issues is gone: a video's review must pass.
func TestAskRefusesKnownIssues(t *testing.T) {
	if _, err := parseAsk([]string{"--fyi", "--known-issues", "choppy", "feature", "note"}); err == nil || !strings.Contains(err.Error(), "--known-issues is gone") {
		t.Fatalf("parseAsk = %v", err)
	}
}

// Every problem reaches Codex, also past the sheet limit.
func TestScanVideoListsEveryPoint(t *testing.T) {
	path := writeClip(t, "choppy.mp4", "-f", "lavfi", "-i", boxClip("160x120", 60, 15, "20x40", "mod(t*240,160)"),
		"-vf", "select=lt(mod(n\\,12)\\,6)", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	scan, err := scanVideo(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(scan.report, "\n- frames lost in motion"); scan.points < 60 || got != scan.points {
		t.Fatalf("%d problems, %d listed:\n%s", scan.points, got, scan.report)
	}
	if len(scan.sheets) != maxScanWindows || !strings.Contains(scan.report, "have no sheet") {
		t.Fatalf("%d sheets:\n%s", len(scan.sheets), scan.report)
	}
}

// Two holds 1 s apart at 60 fps each get a sheet that shows frames on both sides of them.
func TestScanVideoSheetsShowEveryPoint(t *testing.T) {
	path := writeClip(t, "drops60.mp4", "-f", "lavfi", "-i", boxClip("160x120", 60, 3, "20x40", "mod(t*240,160)"),
		"-vf", "select=not(between(n\\,60\\,67)+between(n\\,120\\,127))", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	scan, err := scanVideo(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if scan.points != 2 || len(scan.sheets) != 2 || !strings.Contains(scan.report, "around 0.98 s") || !strings.Contains(scan.report, "around 1.98 s") {
		t.Fatalf("%d problems, %d sheets:\n%s", scan.points, len(scan.sheets), scan.report)
	}
}

// A step of exactly 1.5 times the usual one is flagged, though the usual step is not a whole millisecond.
func TestStepsFlagOneAndAHalf(t *testing.T) {
	var ts []float64
	for i := range 30 {
		ts = append(ts, float64(i)/60)
	}
	ts = append(ts, ts[29]+0.025)
	usual := usualStep(ts)
	if got := steps(ts, usual, "video frame"); len(got) != 1 {
		t.Fatalf("usual %v: %v", usual, got)
	}
}

// A long gap's sheet shows where playback resumes, not only the frames before it.
func TestScanVideoSheetShowsTheResume(t *testing.T) {
	path := writeClip(t, "gap.mp4", "-f", "lavfi", "-i", boxVideo, "-vf", "select=not(between(n\\,10\\,19))", "-fps_mode", "vfr", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	scan, err := scanVideo(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.sheets) != 1 || !strings.Contains(scan.report, "holds for 1.10 s") || !strings.Contains(scan.report, "0.80, 0.90, 2.00, 2.10") {
		t.Fatalf("%d sheets:\n%s", len(scan.sheets), scan.report)
	}
}

// A burst of frames before a gap cannot push the resumed frame off the sheet: frames are picked by count, not time.
func TestSheetSpansAfterABurst(t *testing.T) {
	var vts []float64
	for i := range 60 {
		vts = append(vts, float64(i)/60)
	}
	for i := range 48 {
		vts = append(vts, 1+float64(i)/240)
	}
	for i := range 60 {
		vts = append(vts, 2+float64(i)/60)
	}
	k := 107 // the last burst frame, just before 1.2 s
	spans := sheetSpans(vts, scanPoint{vts[k], 2, "gap"})
	frames := 0
	for _, v := range vts {
		if v >= spans[0].lo && v <= spans[len(spans)-1].hi {
			frames++
		}
	}
	if spans[len(spans)-1].hi < 2 || frames > sheetCols*sheetRows {
		t.Fatalf("spans %v hold %d frames", spans, frames)
	}
}

// Time that goes back in stream order is flagged, and the times come out sorted.
func TestBackwardsFlagsTimeGoingBack(t *testing.T) {
	ts := []float64{0, 0.1, 0.2, 0.15, 0.3}
	got := backwards(ts, "video frame")
	if len(got) != 1 || got[0].what != "video frame time goes back from 0.20 to 0.15 s" || !slices.IsSorted(ts) {
		t.Fatalf("%v %v", got, ts)
	}
}

// A file whose timestamps start after 0 is scanned on one timeline: the hold and its sheet line up, and a picture that
// stops short is found.
func TestScanVideoStartingLate(t *testing.T) {
	path := writeClip(t, "late.mp4", "-f", "lavfi", "-i", boxVideo, "-vf", "select=not(between(n\\,10\\,19))", "-fps_mode", "vfr", "-output_ts_offset", "5", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	scan, err := scanVideo(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.sheets) != 1 || !strings.Contains(scan.report, "holds for 1.10 s from 0.90 s") || !strings.Contains(scan.report, "0.90, 2.00") {
		t.Fatalf("%d sheets:\n%s", len(scan.sheets), scan.report)
	}
	short := writeClip(t, "short.mp4", "-f", "lavfi", "-i", "color=c=gray:s=160x120:rate=10:duration=2,noise=alls=100:allf=t+u", "-f", "lavfi", "-i", "sine=f=440:d=4",
		"-output_ts_offset", "5", "-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "aac")
	if scan, err = scanVideo(context.Background(), short, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scan.report, "the frames stop at 2.0") {
		t.Fatalf("no stop:\n%s", scan.report)
	}
	webm := writeClip(t, "late.webm", "-f", "lavfi", "-i", noiseVideo, "-output_ts_offset", "5", "-c:v", "libvpx", "-deadline", "realtime")
	if scan, err = scanVideo(context.Background(), webm, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(scan.report, "frames stop") {
		t.Fatalf("a whole WebM stops short:\n%s", scan.report)
	}
}

// A hold breaks motion only when the motion was at pace and the frame after it carries the lost frames' motion at once.
func TestHeldFrames(t *testing.T) {
	pace := func(from float64, n int, area, mean float64) []frameChange {
		var out []frameChange
		for i := range n {
			out = append(out, frameChange{from + float64(i)/60, area, mean})
		}
		return out
	}
	still := func(from float64, n int) []frameChange { return pace(from, n, 0, 0) }
	join := func(parts ...[]frameChange) []frameChange {
		var out []frameChange
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for _, tc := range []struct {
		name    string
		changes []frameChange
		drops   int
	}{
		{"drop then motion goes on", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 12), []frameChange{{22.0 / 60, 1.5, 0.6}}, pace(23.0/60, 10, 0.4, 0.1)), 1},
		{"drop that ends the motion", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 12), []frameChange{{22.0 / 60, 1.5, 0.6}}, still(23.0/60, 10)), 1},
		{"drop ending on a frame that only sharpens", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 12), []frameChange{{22.0 / 60, 0.02, 0.006}, {23.0 / 60, 0.4, 0.45}}, still(24.0/60, 10)), 1},
		{"rest, then the same pace", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 12), pace(22.0/60, 10, 0.4, 0.1)), 0},
		{"ease to a stop, then a new motion", join(pace(0, 9, 0.4, 0.1), []frameChange{{9.0 / 60, 0.07, 0.04}}, still(10.0/60, 12), pace(22.0/60, 1, 0.07, 0.08), pace(23.0/60, 1, 0.2, 0.16), pace(24.0/60, 5, 0.35, 0.36)), 0},
		{"faint indicator, then new text", join(pace(0, 10, 0.01, 0.01), still(10.0/60, 30), []frameChange{{40.0 / 60, 0.1, 0.06}}, still(41.0/60, 10)), 0},
		{"new motion easing in after a hold", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 12), pace(22.0/60, 1, 0.5, 0.2), pace(23.0/60, 1, 0.8, 0.4), pace(24.0/60, 5, 1, 0.5)), 0},
		{"hold of one frame", join(pace(0, 10, 0.4, 0.1), still(10.0/60, 1), []frameChange{{11.0 / 60, 1.5, 0.6}}, still(12.0/60, 5)), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if drops, _ := heldFrames(tc.changes, 1.0/60); len(drops) != tc.drops {
				t.Fatalf("%d drops, want %d: %v", len(drops), tc.drops, drops)
			}
		})
	}
}

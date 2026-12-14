package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// `frontdesk-service review-media --expect "<what the media must show>" [--out <note.md>] <file>...` has Codex review videos
// before they go to Admin (images, and a PDF with every page rendered, only on request). It runs on a company task VM (copy
// the binary there; it needs codex via chatgpt-llm, ffmpeg, ffprobe and Ghostscript for PDFs). A video is cut into frames,
// one per second (at most 40) plus scene changes, each labelled with its time, and the frames' own statistics go in the
// prompt; its full-length scan (reviewscan.go) adds its playback problems, with the frames at the real rate around each, and
// its sound is transcribed (whisper-1 through chatgpt-llm) so the review hears it. A scan problem fails the review whatever
// Codex says, and a scan or transcription that errors fails it too. Codex lists every problem and ends with "VERDICT: PASS" or "VERDICT: FAIL". The note lists each file's sha256;
// `frontdesk-service ask --reviewed <note>` refuses a video no note lists, and a FAIL unless the post says so.

const (
	maxSecondFrames  = 40
	maxSceneFrames   = 12
	maxAttachBytes   = 5 << 20 // base64 makes this about 6.7 MiB, under the 8 MiB request limit of the Codex account-router
	reviewPromptText = `You are the reviewer of media that is about to be sent to a person as proof of work. Review it against what it is supposed to show.

It is supposed to show: %s

%s

List every problem with its timestamp (for video) or position (for images): content that is missing, static where it should move, duplicated, cut off, overlapping, unreadable, wrong, off-topic, or a test or error page. Also say if it does not show what it is supposed to show.

A video also has a full-length scan of every frame and audio packet, judged by fixed rules, and the transcript of its sound. The scan's problems are settled and already fail the review: name each one, with what its sheet shows. What the scan calls rests (the screen holding still between changes, such as text revealed word by word or a level indicator settling, and pauses in speech) are not problems: do not judge playback smoothness, holds or silences yourself. A video with no audio track when it should have sound (a voiceover, narration, a call or sound it is supposed to have) is a problem. The transcript, with its times, is what the viewer hears: check that what is said matches the picture and what the media is supposed to show, and that no word or sentence is missing or cut short. Be specific and do not pad: if it is fine, say what you checked. End with exactly one line, "VERDICT: PASS" if you found no problem that would mislead or waste the viewer, otherwise "VERDICT: FAIL".`
)

var videoExts = []string{".mp4", ".webm", ".mov", ".gif", ".webp"} // animated GIF and WebP are reviewed as video; a still WebP is an image

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func mediaDuration(ctx context.Context, path string) (float64, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", path).Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
}

type frame struct {
	at   float64
	path string
}

var ptsTime = regexp.MustCompile(`pts_time:(\S+)`)

// videoFrames is one frame per second (or per step for a long video) plus the scene changes, in time order, and a line of
// statistics about the sampled frames.
func videoFrames(ctx context.Context, path, dir string) ([]frame, string, error) {
	seconds, err := mediaDuration(ctx, path)
	if err != nil {
		return nil, "", err
	}
	step := max(1.0, seconds/maxSecondFrames)
	var frames []frame
	for _, pass := range []struct{ name, vf string }{
		{"s", fmt.Sprintf("fps=1/%s,scale=960:-2", strconv.FormatFloat(step, 'g', -1, 64))},
		{"c", "select='gt(scene,0.08)',scale=960:-2,showinfo"},
	} {
		args := []string{"-v", "info", "-y", "-i", path, "-vf", pass.vf, "-fps_mode", "passthrough"}
		if pass.name == "c" {
			args = []string{"-v", "info", "-y", "-i", path, "-vf", pass.vf, "-fps_mode", "vfr", "-frames:v", strconv.Itoa(maxSceneFrames)}
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", append(args, filepath.Join(dir, pass.name+"-%03d.png"))...) //nolint:gosec // Frame arguments come from fixed filters, operator media paths and a temporary directory.
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			s := stderr.String()
			return nil, "", fmt.Errorf("ffmpeg failed on %s: %s", path, s[max(0, len(s)-300):])
		}
		entries, _ := os.ReadDir(dir)
		var files []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), pass.name+"-") {
				files = append(files, e.Name())
			}
		}
		slices.Sort(files)
		if pass.name == "s" {
			for i, f := range files {
				frames = append(frames, frame{float64(i) * step, f})
			}
			continue
		}
		for i, m := range ptsTime.FindAllStringSubmatch(stderr.String(), -1) {
			if i < len(files) {
				t, _ := strconv.ParseFloat(m[1], 64)
				frames = append(frames, frame{t, files[i]})
			}
		}
	}
	slices.SortStableFunc(frames, func(a, b frame) int {
		if a.at != b.at {
			if a.at < b.at {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	var hashes []string
	for _, f := range frames {
		if strings.HasPrefix(f.path, "s-") {
			h, _ := fileSHA256(filepath.Join(dir, f.path))
			hashes = append(hashes, h)
		}
	}
	if len(hashes) == 0 {
		return nil, "", fmt.Errorf("no frames extracted from %s", path)
	}
	longest, run := 0, 0
	for i, h := range hashes {
		if i > 0 && h == hashes[i-1] {
			run++
		} else {
			run = 1
		}
		longest = max(longest, run)
	}
	distinct := map[string]bool{}
	for _, h := range hashes {
		distinct[h] = true
	}
	g := func(v float64) string { return strconv.FormatFloat(v, 'g', 6, 64) } // Python's "{:g}"
	stats := fmt.Sprintf("%.1f s long, %d frames sampled once per %s s, %d distinct; the longest run of identical sampled frames is %d (%s s); %d scene-change frames",
		seconds, len(hashes), g(step), len(distinct), longest, g(float64(longest)*step), len(frames)-len(hashes))
	for i := range frames {
		frames[i].path = filepath.Join(dir, frames[i].path)
	}
	return frames, stats, nil
}

// pdfPages renders every page of a PDF to a PNG with Ghostscript, in page order.
func pdfPages(ctx context.Context, path, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "gs", "-q", "-dNOPAUSE", "-dBATCH", "-dSAFER", "-sDEVICE=png16m", "-r110", "-sOutputFile="+filepath.Join(dir, "page-%05d.png"), path) //nolint:gosec // PDF arguments come from an operator media path and a temporary output directory.
	msg, err := cmd.CombinedOutput()
	pages, _ := filepath.Glob(filepath.Join(dir, "page-*.png"))
	slices.Sort(pages)
	if err != nil || len(pages) == 0 {
		return nil, fmt.Errorf("could not render %s: %s", path, msg[max(0, len(msg)-300):])
	}
	return pages, nil
}

// fitAttachments keeps the attachments when they fit in maxAttachBytes, else re-encodes them as JPEGs and halves the width cap until they fit.
func fitAttachments(ctx context.Context, paths []string, dir string) ([]string, error) {
	fitted := paths
	for width := 1280; ; width /= 2 {
		var total int64
		for _, p := range fitted {
			info, err := os.Stat(p)
			if err != nil {
				return nil, err
			}
			total += info.Size()
		}
		if total <= maxAttachBytes {
			return fitted, nil
		}
		if width < 160 {
			return nil, fmt.Errorf("%d images do not fit in one review request: review fewer files", len(paths))
		}
		fitted = make([]string, len(paths))
		for i, p := range paths {
			fitted[i] = filepath.Join(dir, fmt.Sprintf("fit-%d-%03d.jpg", width, i))
			cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-y", "-i", p, "-frames:v", "1", "-vf", fmt.Sprintf("scale='min(iw,%d)':-2", width), "-q:v", "5", fitted[i]) //nolint:gosec // Arguments come from generated or operator media paths and a temporary directory.
			if msg, err := cmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("ffmpeg could not shrink %s: %s", filepath.Base(p), msg[max(0, len(msg)-300):])
			}
		}
	}
}

// reviewMedia writes the note and returns the verdict, PASS or FAIL.
func reviewMedia(ctx context.Context, files []string, expect, out string) (string, error) {
	hashes := map[string]string{}
	for _, p := range files {
		h, err := fileSHA256(p)
		if err != nil {
			return "", err
		}
		hashes[p] = h
	}
	tmp, err := os.MkdirTemp("", "review-media-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	var attach, lines, scans []string
	problems := 0
	for n, path := range files {
		name := filepath.Base(path)
		dir := filepath.Join(tmp, strconv.Itoa(n+1))
		switch {
		case hasExt(path, ".pdf"):
			_ = os.Mkdir(dir, 0o700)
			pages, err := pdfPages(ctx, path, dir)
			if err != nil {
				return "", err
			}
			lines = append(lines, fmt.Sprintf("PDF %s: %d page(s), attached in order as images, one per page", name, len(pages)))
			attach = append(attach, pages...)
		case hasExt(path, videoExts...) && isVideo(ctx, path):
			_ = os.Mkdir(dir, 0o700)
			frames, stats, err := videoFrames(ctx, path, dir)
			if err != nil {
				return "", err
			}
			scan, err := scanVideo(ctx, path, dir)
			if err != nil {
				return "", err
			}
			var at []string
			for _, f := range frames {
				at = append(at, fmt.Sprintf("%.1f", f.at))
				attach = append(attach, f.path)
			}
			attach = append(attach, scan.sheets...)
			heard, err := transcribe(ctx, path, dir)
			if err != nil {
				return "", err
			}
			lines = append(lines, fmt.Sprintf("Video %s: %s. Its frames follow in order, as these timestamps in seconds: %s\n%s%s", name, stats, strings.Join(at, ", "), scan.report, heard))
			scans = append(scans, fmt.Sprintf("scan: %s %d problem(s)", name, scan.points))
			problems += scan.points
		default:
			lines = append(lines, "Image "+name)
			attach = append(attach, path)
		}
	}
	attach, err = fitAttachments(ctx, attach, tmp)
	if err != nil {
		return "", err
	}
	args := []string{"exec", "--skip-git-repo-check", "--sandbox", "read-only"}
	for _, a := range attach {
		args = append(args, "-i", a)
	}
	reply := filepath.Join(tmp, "reply.md")
	cmd := exec.CommandContext(ctx, "codex", append(args, "-o", reply, "-")...) //nolint:gosec // Review arguments come from generated attachments and a temporary reply path.
	cmd.Stdin = strings.NewReader(fmt.Sprintf(reviewPromptText, expect, strings.Join(lines, "\n")))
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("codex: %w", err)
	}
	raw, err := os.ReadFile(reply) //nolint:gosec // The reply path is generated in the review temporary directory.
	if err != nil {
		return "", err
	}
	for _, p := range files {
		if h, _ := fileSHA256(p); h != hashes[p] {
			return "", errors.New("a file changed while it was being reviewed: review it again")
		}
	}
	findings := strings.Split(strings.TrimSpace(string(raw)), "\n")
	verdict := "FAIL"
	if strings.TrimSpace(findings[len(findings)-1]) == "VERDICT: PASS" && problems == 0 { // the scan's problems fail it whatever Codex says
		verdict = "PASS"
	}
	if strings.HasPrefix(findings[len(findings)-1], "VERDICT:") { // only the exact two verdict lines are kept; anything else counts as FAIL
		findings = findings[:len(findings)-1]
	}
	head := []string{"# Codex media review", "reviewed: " + time.Now().Format(time.RFC3339), "expected: " + expect}
	for _, p := range files {
		head = append(head, fmt.Sprintf("file: %s %s", hashes[p], filepath.Base(p)))
	}
	head = append(head, scans...)
	note := strings.Join(head, "\n") + "\n\n" + strings.TrimRightFunc(strings.Join(findings, "\n"), unicode.IsSpace) + "\nVERDICT: " + verdict + "\n"
	return verdict, os.WriteFile(out, []byte(note), 0o644)
}

// isVideo: the file has a duration. A still WebP has none and is an image; anything else that ffprobe cannot read is
// reviewed as a video, so the frame cut reports the problem.
func isVideo(ctx context.Context, path string) bool {
	d, err := mediaDuration(ctx, path)
	if err != nil {
		return !hasExt(path, ".webp")
	}
	return d > 0
}

func runReviewMedia(args []string, out io.Writer) (bool, error) {
	fs := flag.NewFlagSet("review-media", flag.ContinueOnError)
	fs.SetOutput(out)
	expect, note := fs.String("expect", "", "what the media is supposed to show"), fs.String("out", "", "the review note to write (default: <first file>.review.md)")
	if err := fs.Parse(args); err != nil {
		return false, err
	}
	if *expect == "" || fs.NArg() == 0 {
		return false, errors.New(`usage: frontdesk-service review-media --expect "<what the media must show>" [--out <note.md>] <file>...`)
	}
	if *note == "" {
		*note = fs.Arg(0) + ".review.md"
	}
	verdict, err := reviewMedia(context.Background(), fs.Args(), *expect, *note)
	if err != nil {
		return false, err
	}
	_, _ = fmt.Fprintf(out, "%s: VERDICT %s\n", *note, verdict)
	return verdict == "PASS", nil
}

// heardWords is a text's letters and digits in lower case, to compare two spellings of the same words.
func heardWords(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// transcribe returns what a video's sound says, with times, for the prompt: whisper-1 through the chatgpt-llm integration
// (REVIEW_MEDIA_TRANSCRIBE_URL overrides it), at temperature 0 so the same sound gives the same words (its fallback to
// higher temperatures makes up words in silence). Nothing for a video without sound.
func transcribe(ctx context.Context, path, dir string) (string, error) {
	audio, err := hasAudio(ctx, path)
	if err != nil || !audio {
		return "", err
	}
	clip := filepath.Join(dir, "sound.mp3")
	if msg, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-i", path, "-map", "0:a:0", "-ac", "1", "-ar", "16000", "-b:a", "48k", clip).CombinedOutput(); err != nil { //nolint:gosec // Arguments come from an operator media path and a temporary directory.
		return "", fmt.Errorf("ffmpeg could not extract the sound of %s: %s", filepath.Base(path), msg[max(0, len(msg)-300):])
	}
	data, err := os.ReadFile(clip) //nolint:gosec // The clip is written in the review temporary directory.
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for k, v := range map[string]string{"model": "whisper-1", "response_format": "verbose_json", "temperature": "0"} {
		_ = form.WriteField(k, v)
	}
	part, _ := form.CreateFormFile("file", "sound.mp3")
	_, _ = part.Write(data)
	_ = form.Close()
	url := cmp.Or(os.Getenv("REVIEW_MEDIA_TRANSCRIBE_URL"), llmOrigin+"/v1/audio/transcriptions")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return "", fmt.Errorf("transcribing %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var heard struct {
		Text     string
		Segments *[]struct {
			Start, End float64
			Text       string
		}
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &heard) != nil || heard.Segments == nil {
		return "", fmt.Errorf("transcribing %s: %s %s", filepath.Base(path), resp.Status, raw[:min(len(raw), 300)])
	}
	var said strings.Builder
	for _, s := range *heard.Segments {
		said.WriteString(strings.TrimSpace(s.Text))
	}
	if heardWords(said.String()) != heardWords(heard.Text) { // the timed segments must hold every word that was heard
		return "", fmt.Errorf("transcribing %s: the timed segments and the text disagree: %s", filepath.Base(path), raw[:min(len(raw), 300)])
	}
	if said.Len() == 0 {
		return "Transcript of its sound: no speech heard.\n", nil
	}
	var b strings.Builder
	b.WriteString("Transcript of its sound (whisper-1; times in seconds, to about half a second):\n")
	for _, s := range *heard.Segments {
		fmt.Fprintf(&b, "- %s–%s: %s\n", fmtS(s.Start), fmtS(s.End), strings.TrimSpace(s.Text))
	}
	return b.String(), nil
}

package frontdesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The full-length scan of a video (skill frontend-ui-fix, videos) judges playback by fixed rules, so the same file always
// gets the same findings: every frame and audio packet timestamp, how much each frame changes from the one before, black
// frames and silences over the whole file. A problem it finds fails the review whatever Codex says; Codex sees it with a
// sheet of frames at the real rate around it, and judges only what the video shows. A scan that errors fails the review.
//
// Rests are not problems: a screen that holds still between changes (text revealed word by word, a level indicator that
// settles, a wait for a reply) and a pause in speech that fades out first. Problems are what a viewer notices as broken:
// frames lost in the middle of motion (the motion was going at full rate, then the picture holds and resumes with a jump,
// the missing frames' motion at once: the rule ios-demo's cut.py applies to raw captures), black frames, sound that stops
// at full loudness (a cut into a word), audio packet gaps, and audio and picture that start or end apart.

const (
	maxScanWindows = 20 // sheets of real-rate frames; points past this are listed without one
	sheetCols      = 6
	sheetRows      = 4
	audioSlack     = 0.2   // seconds the audio may start or end away from the picture
	holdMin        = 0.05  // seconds without change that count as a hold (3 frames at 60 fps; cut.py's capture hitch)
	stillArea      = 0.005 // percent of pixels changed (by more than 6 of 255, at half size) below which a frame repeats the one before
	movingArea     = 0.05  // percent of pixels changed on each of three frames that make motion, not a faint indicator
	jumpRatio      = 1.5   // a frame after a hold that changes this much more than the motion before it carries the lost frames
	cutBelowSpeech = 10.0  // dB under the file's speech level: sound this loud just before a silence stopped without fading
)

type scanPoint struct {
	at, end float64 // the end of a step, hold or silence; at for a single moment
	what    string
}

type videoScan struct {
	report string   // the problems and the rests, for the prompt
	sheets []string // one image per problem window, in time order
	points int      // problems
}

var (
	scanSilence = regexp.MustCompile(`silence_(start|duration): (\S+)`)
	scanBlack   = regexp.MustCompile(`black_start:(\S+) black_end:(\S+)`)
	scanMeta    = regexp.MustCompile(`\[Parsed_metadata_(\d+) @ [^\]]+\] (?:frame:(\d+) .*pts_time:(\S+)|lavfi\.signalstats\.YAVG=(\S+))`)
)

func fmtS(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// mediaStart is the file's start time, which ffmpeg subtracts so that its filters' timeline starts at 0; 0 when it has none.
func mediaStart(ctx context.Context, path string) (float64, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=start_time", "-of", "default=nw=1:nk=1", path).Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return 0, fmt.Errorf("ffprobe could not read the start time of %s: %w", filepath.Base(path), err)
	}
	if v := strings.TrimSpace(string(out)); v != "N/A" {
		return strconv.ParseFloat(v, 64)
	}
	return 0, nil
}

// mediaEnd is when the file's last packet of any stream ends, from its start; the container's duration cannot be used, as
// some containers (WebM) count it from 0 and others (MP4) from the start time.
func mediaEnd(ctx context.Context, path string, start float64) (float64, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "packet=pts_time,duration_time", "-of", "csv=p=0", path).Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return 0, fmt.Errorf("ffprobe could not list the packets of %s: %w", filepath.Base(path), err)
	}
	end := math.Inf(-1)
	for line := range strings.FieldsSeq(string(out)) {
		f := strings.Split(line, ",")
		t, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue // a packet without a time; the stream scans below fail on any that matter
		}
		if len(f) > 1 {
			if d, err := strconv.ParseFloat(f[1], 64); err == nil {
				t += d
			}
		}
		end = max(end, t-start)
	}
	if math.IsInf(end, -1) {
		return 0, fmt.Errorf("%s has no packet times", filepath.Base(path))
	}
	return end, nil
}

// timestamps lists one stream's frame or packet times in seconds from the file's start, in stream order; any unparsable line is an error. Frames
// use the best-effort timestamp, the one ffmpeg's filters and the frame sheets see (pts_time can disagree with it).
func timestamps(ctx context.Context, path, stream, entry string, start float64) ([]float64, error) {
	field := map[string]string{"frame": "best_effort_timestamp_time", "packet": "pts_time"}[entry]
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", entry+"="+field, "-of", "csv=p=0", path).Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return nil, fmt.Errorf("ffprobe could not list the %s timestamps of %s: %w", stream, filepath.Base(path), err)
	}
	var ts []float64
	for line := range strings.FieldsSeq(string(out)) {
		v, _, _ := strings.Cut(line, ",")
		t, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("ffprobe gave an unreadable %s timestamp %q in %s", stream, line, filepath.Base(path))
		}
		ts = append(ts, t-start)
	}
	if len(ts) == 0 {
		return nil, fmt.Errorf("%s has no %s timestamps", filepath.Base(path), stream)
	}
	return ts, nil
}

// backwards flags every timestamp earlier than the one before it in stream order, and sorts the timestamps.
func backwards(ts []float64, what string) []scanPoint {
	var points []scanPoint
	for i := 1; i < len(ts); i++ {
		if ts[i] < ts[i-1]-1e-6 {
			points = append(points, scanPoint{ts[i], ts[i-1], fmt.Sprintf("%s time goes back from %s to %s s", what, fmtS(ts[i-1]), fmtS(ts[i]))})
		}
	}
	slices.Sort(ts)
	return points
}

// usualStep is the most common step between timestamps (counted to the millisecond), as the mean of the steps in that
// millisecond, so 1.5 times it is not off by the rounding.
func usualStep(ts []float64) float64 {
	count, sum := map[int64]int{}, map[int64]float64{}
	var best int64
	for i := 1; i < len(ts); i++ {
		d := ts[i] - ts[i-1]
		ms := int64(math.Round(d * 1000))
		if ms <= 0 {
			continue
		}
		count[ms]++
		sum[ms] += d
		if count[ms] > count[best] || (count[ms] == count[best] && ms < best) {
			best = ms
		}
	}
	if best == 0 {
		return 0
	}
	return sum[best] / float64(count[best])
}

// steps flags every step of 1.5 times the usual one or more.
func steps(ts []float64, usual float64, what string) []scanPoint {
	var points []scanPoint
	if usual <= 0 {
		return nil
	}
	for i := 1; i < len(ts); i++ {
		if d := ts[i] - ts[i-1]; d >= 1.5*usual-1e-6 {
			points = append(points, scanPoint{ts[i-1], ts[i], fmt.Sprintf("%s step of %s s (usual %s s) from %s to %s s", what, fmtS(d), fmtS(usual), fmtS(ts[i-1]), fmtS(ts[i]))})
		}
	}
	return points
}

func hasAudio(ctx context.Context, path string) (bool, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "a", "-show_entries", "stream=index", "-of", "csv=p=0", path).Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return false, fmt.Errorf("ffprobe could not list the streams of %s: %w", filepath.Base(path), err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// scanVideo runs the full-length scan and cuts a frame sheet around each flagged point into dir.
func scanVideo(ctx context.Context, path, dir string) (videoScan, error) {
	name := filepath.Base(path)
	start, err := mediaStart(ctx, path)
	if err != nil {
		return videoScan{}, err
	}
	seconds, err := mediaEnd(ctx, path, start)
	if err != nil {
		return videoScan{}, err
	}
	vts, err := timestamps(ctx, path, "v:0", "frame", start)
	if err != nil {
		return videoScan{}, err
	}
	points := backwards(vts, "video frame")
	vStep := usualStep(vts)
	vEnd := vts[len(vts)-1] + vStep
	if vEnd < seconds-audioSlack {
		points = append(points, scanPoint{vEnd, vEnd, fmt.Sprintf("the frames stop at %s s of %s s", fmtS(vEnd), fmtS(seconds))})
	}
	audio, err := hasAudio(ctx, path)
	if err != nil {
		return videoScan{}, err
	}
	var head, rests []string
	head = append(head, fmt.Sprintf("%d video frames, usually %s s apart (%s fps), from %s to %s s", len(vts), fmtS(vStep), fmtS(1/max(vStep, 1e-3)), fmtS(vts[0]), fmtS(vEnd)))
	changes, black, err := frameChanges(ctx, path)
	if err != nil {
		return videoScan{}, fmt.Errorf("the frame scan of %s failed: %w", name, err)
	}
	if len(changes) == 0 && len(vts) > 1 {
		return videoScan{}, fmt.Errorf("the frame scan of %s measured no frame", name)
	}
	drops, holds := heldFrames(changes, vStep)
	points = append(points, drops...)
	if holds > 0 {
		rests = append(rests, fmt.Sprintf("%d hold(s) where the screen rests between changes, none breaking motion that was under way", holds))
	}
	for _, b := range black {
		points = append(points, scanPoint{b.start, b.end, fmt.Sprintf("black frames for %s s from %s s", fmtS(b.end-b.start), fmtS(b.start))})
	}
	if audio {
		ats, err := timestamps(ctx, path, "a:0", "packet", start)
		if err != nil {
			return videoScan{}, err
		}
		points = append(points, backwards(ats, "audio packet")...)
		aStep := usualStep(ats)
		aEnd := ats[len(ats)-1] + aStep
		head = append(head, fmt.Sprintf("%d audio packets, usually %s s apart, from %s to %s s", len(ats), fmtS(aStep), fmtS(ats[0]), fmtS(aEnd)))
		points = append(points, steps(ats, aStep, "audio packet")...)
		if math.Abs(ats[0]-vts[0]) > audioSlack {
			points = append(points, scanPoint{min(ats[0], vts[0]), max(ats[0], vts[0]), fmt.Sprintf("the audio starts at %s s and the picture at %s s", fmtS(ats[0]), fmtS(vts[0]))})
		}
		if math.Abs(aEnd-vEnd) > audioSlack {
			points = append(points, scanPoint{min(aEnd, vEnd), max(aEnd, vEnd), fmt.Sprintf("the audio ends at %s s and the picture at %s s", fmtS(aEnd), fmtS(vEnd))})
		}
		cuts, pauses, err := soundCuts(ctx, path, seconds)
		if err != nil {
			return videoScan{}, fmt.Errorf("the silence scan of %s failed: %w", name, err)
		}
		points = append(points, cuts...)
		if pauses > 0 {
			rests = append(rests, fmt.Sprintf("%d silence(s) of 0.1 s or more that the sound fades into (pauses, not cuts)", pauses))
		}
	} else {
		head = append(head, "no audio track")
	}

	slices.SortStableFunc(points, func(a, b scanPoint) int { return cmp.Compare(a.at, b.at) })
	var lines []string
	for _, p := range points {
		lines = append(lines, "- "+p.what)
	}
	// A sheet per point, unless the previous sheet shows frames on both sides of its start and of its end.
	var sheets, captions []string
	var shown []span
	covered := func(x float64) bool {
		return slices.ContainsFunc(shown, func(s span) bool { return s.lo <= x && x < s.hi })
	}
	for i, p := range points {
		if covered(p.at) && covered(p.end) {
			continue
		}
		if len(sheets) == maxScanWindows {
			captions = append(captions, fmt.Sprintf("the %d problems from %s s on have no sheet", len(points)-i, fmtS(p.at)))
			break
		}
		shown = sheetSpans(vts, p)
		sheet, times, err := frameSheet(ctx, path, filepath.Join(dir, fmt.Sprintf("w-%03d.jpg", i)), shown, start)
		if err != nil {
			return videoScan{}, err
		}
		if sheet == "" {
			captions = append(captions, fmt.Sprintf("around %s s: no frames", fmtS(p.at)))
			shown = nil
			continue
		}
		sheets = append(sheets, sheet)
		at := make([]string, len(times))
		for k, t := range times {
			at[k] = fmtS(t)
		}
		captions = append(captions, fmt.Sprintf("sheet %d, around %s s: frames at %s", len(sheets), fmtS(p.at), strings.Join(at, ", ")))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Full-length scan of %s: %s.\n", name, strings.Join(head, "; "))
	if len(points) == 0 {
		b.WriteString("It found no playback problem: no frames lost in motion, no black frame, no audio packet gap, no sound cut off at full loudness, audio within 0.2 s of the picture.\n")
	} else {
		fmt.Fprintf(&b, "It found %d playback problem(s), each failing the review:\n%s\n", len(points), strings.Join(lines, "\n"))
		fmt.Fprintf(&b, "After this video's sampled frames come %d sheet(s) of consecutive frames at the real frame rate around the problems, each %d across and %d down, read left to right then top to bottom: %s.\n", len(sheets), sheetCols, sheetRows, strings.Join(captions, "; "))
	}
	if len(rests) > 0 {
		fmt.Fprintf(&b, "By the same rules these are rests, not problems: %s.\n", strings.Join(rests, "; "))
	}
	return videoScan{report: b.String(), sheets: sheets, points: len(points)}, nil
}

// frameChange is how much a frame differs from the one before it: the percent of pixels that changed by more than 6 of 255
// and the mean change, both at half size in grey.
type frameChange struct{ at, area, mean float64 }

// frameChanges measures every frame against the one before, at the file's own timestamps, and finds black frames (the
// whole picture under 5% brightness).
func frameChanges(ctx context.Context, path string) ([]frameChange, []interval, error) {
	graph := "[0:v:0]split[m][k];[k]blackdetect=d=0:pix_th=0.05:pic_th=0.995,nullsink;" +
		"[m]scale=trunc(iw/4)*2:-2:flags=neighbor,format=gray,tblend=all_mode=difference,signalstats," +
		"metadata=print:key=lavfi.signalstats.YAVG,lut=y='if(gt(val,6),255,0)',signalstats,metadata=print:key=lavfi.signalstats.YAVG"
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-nostats", "-v", "info", "-i", path, "-filter_complex", graph, "-fps_mode", "passthrough", "-f", "null", "-") //nolint:gosec // Scan arguments come from fixed filters and an operator media path.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		s := stderr.String()
		return nil, nil, errors.New(s[max(0, len(s)-300):])
	}
	log := stderr.String()
	// The first metadata filter prints the mean change, the second (after the threshold) the changed area.
	byFrame := map[int]*frameChange{}
	current := map[string]int{}
	var order []int
	first := ""
	for _, m := range scanMeta.FindAllStringSubmatch(log, -1) {
		inst := m[1]
		if first == "" {
			first = inst
		}
		if m[2] != "" {
			n, _ := strconv.Atoi(m[2])
			current[inst] = n
			if byFrame[n] == nil {
				t, err := strconv.ParseFloat(m[3], 64)
				if err != nil {
					return nil, nil, fmt.Errorf("unreadable frame time %q", m[3])
				}
				byFrame[n] = &frameChange{at: t, area: -1, mean: -1}
				order = append(order, n)
			}
			continue
		}
		v, err := strconv.ParseFloat(m[4], 64)
		f, ok := current[inst]
		if err != nil || !ok {
			return nil, nil, fmt.Errorf("unreadable frame change %q", m[0])
		}
		if inst == first {
			byFrame[f].mean = v
		} else {
			byFrame[f].area = v / 255 * 100
		}
	}
	var out []frameChange
	for _, n := range order {
		if c := byFrame[n]; c.area >= 0 && c.mean >= 0 {
			out = append(out, *c)
		}
	}
	slices.SortStableFunc(out, func(a, b frameChange) int { return cmp.Compare(a.at, b.at) })
	var black []interval
	for _, m := range scanBlack.FindAllStringSubmatch(log, -1) {
		s, err1 := strconv.ParseFloat(m[1], 64)
		e, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil {
			return nil, nil, fmt.Errorf("unreadable black frame line %q", m[0])
		}
		black = append(black, interval{start: s, end: e})
	}
	return out, black, nil
}

// heldFrames finds every hold: holdMin or more (and 1.5 frames or more) between two frames that change. A hold is frames
// lost in motion when the three frames before it each changed movingArea or more at full rate, the last of them at least
// half as much as the most (the motion was still at pace, not easing to a stop), and the bigger of the two frames after it
// changes jumpRatio times the most any of those did, in area or in mean, more than the frame after it (the lost frames'
// motion at once, not a new motion easing in); any other hold is a rest.
func heldFrames(changes []frameChange, usual float64) (drops []scanPoint, rests int) {
	var moved []int
	for i, c := range changes {
		if c.area > stillArea {
			moved = append(moved, i)
		}
	}
	full := 1.5*usual + 1e-6
	for k := 1; k < len(moved); k++ {
		p, q := moved[k-1], moved[k]
		gap := changes[q].at - changes[p].at
		if gap < max(holdMin, full)-1e-6 {
			continue
		}
		moving := p >= 2
		var area, mean float64
		for i := p - 2; moving && i <= p; i++ {
			c := changes[i]
			moving = c.area >= movingArea && (i == p-2 || c.at-changes[i-1].at < full)
			area, mean = max(area, c.area), max(mean, c.mean)
		}
		moving = moving && changes[p].area >= area/2 // still at pace when the picture stopped, not settling at the end of an ease
		m := q                                       // the jump: the bigger of the two frames after the hold (a re-encoded hold can end on a frame that only sharpens)
		if q+1 < len(changes) && changes[q+1].mean > changes[q].mean {
			m = q + 1
		}
		jump := changes[m].area >= jumpRatio*area || changes[m].mean >= jumpRatio*mean
		oneOff := m+1 == len(changes) || changes[m+1].mean < changes[m].mean // a new motion easing in grows instead
		if moving && jump && oneOff {
			drops = append(drops, scanPoint{changes[p].at, changes[q].at, fmt.Sprintf("frames lost in motion: the picture holds for %s s from %s s, then jumps", fmtS(gap), fmtS(changes[p].at))})
			continue
		}
		rests++
	}
	return drops, rests
}

// soundCuts finds every silence (under -45 dB for 0.1 s or more) and counts it as a cut when the sound just before it (the
// last 10 ms) is within cutBelowSpeech of the file's speech level (the loudest 5% of its 10 ms windows): speech stopped
// without fading. Every other silence is a pause.
func soundCuts(ctx context.Context, path string, seconds float64) (cuts []scanPoint, pauses int, err error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "info", "-i", path, "-map", "0:a:0", "-af", "silencedetect=n=-45dB:d=0.1", "-f", "null", "-") //nolint:gosec // Scan arguments come from fixed filters and an operator media path.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		s := stderr.String()
		return nil, 0, errors.New(s[max(0, len(s)-300):])
	}
	silences, err := intervals(stderr.String(), scanSilence, 0)
	if err != nil {
		return nil, 0, fmt.Errorf("unreadable silence line: %w", err)
	}
	if len(silences) == 0 {
		return nil, 0, nil
	}
	levels, err := audioLevels(ctx, path)
	if err != nil {
		return nil, 0, err
	}
	var loud []float64
	for _, l := range levels {
		if l > -60 {
			loud = append(loud, l)
		}
	}
	if len(loud) == 0 {
		return nil, 0, nil // no sound at all: whether it should have some is for the review to judge
	}
	slices.Sort(loud)
	speech := loud[int(float64(len(loud)-1)*0.95)]
	for _, s := range silences {
		w := int(math.Round(s.start*100)) - 1 // the 10 ms window that ends where the silence starts
		if w < 0 || w >= len(levels) {
			pauses++
			continue
		}
		if before := levels[w]; before >= speech-cutBelowSpeech {
			cuts = append(cuts, scanPoint{s.start, s.until(seconds), fmt.Sprintf("sound cut off: it stops at %.0f dB (speech level %.0f dB) at %s s, silence %s", before, speech, fmtS(s.start), s)})
			continue
		}
		pauses++
	}
	return cuts, pauses, nil
}

// audioLevels is the first audio track's loudness in dB for every 10 ms, mixed to mono at 16 kHz.
func audioLevels(ctx context.Context, path string) ([]float64, error) {
	out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-i", path, "-map", "0:a:0", "-ac", "1", "-ar", "16000", "-f", "s16le", "-").Output() //nolint:gosec // The media path comes from operator review command arguments.
	if err != nil {
		return nil, fmt.Errorf("ffmpeg could not decode the audio: %w", err)
	}
	const window = 160
	var levels []float64
	for i := 0; i+2*window <= len(out); i += 2 * window {
		var sum float64
		for k := i; k < i+2*window; k += 2 {
			v := float64(int16(uint16(out[k])|uint16(out[k+1])<<8)) / 32768
			sum += v * v
		}
		levels = append(levels, 10*math.Log10(max(sum/window, 1e-12)))
	}
	return levels, nil
}

type span struct{ lo, hi float64 } // the times of a sheet's first and last frame in one stretch

// sheetSpans picks a sheet's frames by their place among all the video's frames, so a burst of frames cannot crowd out the
// rest: six frames before the point and seventeen from it, or, when its end is more than six frames later, six on each side
// of its start and four before and six from its end, so the sheet shows where playback resumes. Either way at most 24.
func sheetSpans(vts []float64, p scanPoint) []span {
	n := len(vts)
	k := min(n-1, sort.SearchFloat64s(vts, p.at-1e-6))
	j := min(n-1, sort.SearchFloat64s(vts, p.end-1e-6))
	if j-k <= 6 {
		return []span{{vts[max(0, k-6)], vts[min(n-1, k+17)]}}
	}
	return []span{{vts[max(0, k-6)], vts[min(n-1, k+6)]}, {vts[max(0, j-4)], vts[min(n-1, j+6)]}}
}

// frameSheet tiles the frames of the spans at the real rate into one image, and returns it with the frames' times; no image
// when they hold no frame.
func frameSheet(ctx context.Context, path, out string, spans []span, start float64) (string, []float64, error) {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	var sel []string
	for _, s := range spans { // with -copyts the filter sees the file's own times, while -ss and -to count from its start
		sel = append(sel, fmt.Sprintf("between(t,%s,%s)", f(start+s.lo-5e-4), f(start+s.hi+5e-4)))
	}
	at := spans[0].lo
	from, to := f(max(0, at-5e-4)), f(spans[len(spans)-1].hi+5e-4)
	spanSel := strings.Join(sel, "+")
	vf := fmt.Sprintf("select='%s',scale=240:-2,showinfo,tile=%dx%d", spanSel, sheetCols, sheetRows)                         // the seek alone can let in a held frame from outside
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "info", "-y", "-copyts", "-ss", from, "-to", to, "-i", path, //nolint:gosec // Sheet arguments come from fixed filters, an operator media path and a temporary directory.
		"-vf", vf, "-frames:v", "1", "-update", "1", "-q:v", "4", out)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		s := stderr.String()
		return "", nil, fmt.Errorf("ffmpeg could not cut the frames around %s s of %s: %s", fmtS(at), filepath.Base(path), s[max(0, len(s)-300):])
	}
	var times []float64
	for _, m := range ptsTime.FindAllStringSubmatch(stderr.String(), -1) {
		t, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return "", nil, fmt.Errorf("unreadable frame time %q in %s", m[1], filepath.Base(path))
		}
		times = append(times, t-start)
	}
	if _, err := os.Stat(out); errors.Is(err, os.ErrNotExist) || len(times) == 0 {
		return "", nil, nil
	}
	return out, times[:min(len(times), sheetCols*sheetRows)], nil
}

type interval struct {
	start, end float64
	open       bool // still open when the file ended
}

func (v interval) until(end float64) float64 {
	if v.open {
		return end
	}
	return v.end
}

func (v interval) String() string {
	if v.open {
		return fmt.Sprintf("from %s s to the end", fmtS(v.start))
	}
	return fmt.Sprintf("for %s s from %s s", fmtS(v.end-v.start), fmtS(v.start))
}

// intervals reads ffmpeg's start and duration lines in order, joining one that starts within join seconds of the previous
// one's end.
func intervals(log string, re *regexp.Regexp, join float64) ([]interval, error) {
	var out []interval
	var start float64
	for _, m := range re.FindAllStringSubmatch(log, -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			return nil, err
		}
		n := len(out)
		switch {
		case m[1] == "duration" && n > 0:
			out[n-1].end, out[n-1].open = start+v, false
		case m[1] == "start":
			start = max(v, 0)
			if n > 0 && !out[n-1].open && start-out[n-1].end <= join+1e-3 {
				out[n-1].open = true
			} else {
				out = append(out, interval{start, start, true})
			}
		}
	}
	return out, nil
}

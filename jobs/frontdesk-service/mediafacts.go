package frontdesk

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A video or a voice clip shows in the chat as a tile before anything of it plays: a video's still frame and its length,
// a clip's length and the shape of its sound. Both are made once, right after the file is stored, and kept beside it: the
// still under stillKey, the facts under factsKey. A file stored before, or one whose drawing failed, is drawn the first
// time either is asked for, and kept.

// MediaFacts is what the page knows about a video or a voice clip before it plays.
type MediaFacts struct {
	DurationMS int64 `json:"duration_ms"`
	// Peaks is the loudness of a voice clip in wavePeaks equal slices, 0 to 100; a video has none.
	Peaks []int `json:"peaks,omitempty"`
}

const (
	wavePeaks = 48
	// stillWidth is the widest a still is kept: the chat shows it at most about 290 px wide, twice that on a sharp screen
	stillWidth = 640
	// waveRate is the sample rate a clip is read at for its peaks: plenty for a picture of its loudness
	waveRate = 4000
	// maxWaveSamples bounds what one clip's peaks read: 30 minutes at waveRate, a longer clip at a lower rate
	maxWaveSamples = 30 * 60 * waveRate
)

func stillKey(key string) string { return key + "-page1" }

// factsKey names a file's facts for the kind it is read as: a chat file is stored by its bytes, which a name can make a
// video (.mp4) or a voice clip (.m4a), and each gets its own facts.
func factsKey(key, typ string) string { return key + "-" + mediaKind(typ) + "-facts" }

// demuxers name the one container each kept type is read as: ffmpeg never guesses one from the bytes, so a file that is
// really a playlist or a concat list (which name other files) is refused instead of followed.
var demuxers = map[string]string{
	"video/mp4": "mov", "video/webm": "matroska", "audio/mpeg": "mp3", "audio/mp4": "mov", "audio/wave": "wav", "audio/ogg": "ogg",
}

// mediaKind is "video" or "audio" for a type that has facts, or "".
func mediaKind(typ string) string {
	switch {
	case strings.HasPrefix(typ, "video/"):
		return "video"
	case strings.HasPrefix(typ, "audio/"):
		return "audio"
	}
	return ""
}

// mediaDrawing lets one drawing of a file run at a time: a tile asks for its still and facts together, maybe while the
// drawing after the store still runs, and they all wait for that one. A file that failed is not drawn again for
// mediaRetryAfterFail, so a broken one never keeps the slots PDFs share busy.
var mediaDrawing = struct {
	sync.Mutex
	busy   map[string]*drawing
	failed map[string]time.Time
}{busy: map[string]*drawing{}, failed: map[string]time.Time{}}

// drawing is one drawing under way; err is set before done closes.
type drawing struct {
	done chan struct{}
	err  error
}

const mediaRetryAfterFail = 10 * time.Minute

// errDrewLately says a file's drawing failed lately and is not tried again yet.
var errDrewLately = errors.New("its drawing failed lately")

// badFile marks what the file itself caused: a tool refused it or found no length, picture or sound in it. Only these
// are remembered; anything else (storage, disk, time) may pass, so the next request tries again.
type badFile struct{ error }

// storeMediaFacts draws and keeps a stored video's still and facts, or a voice clip's facts, unless the same file is being
// drawn (then it waits for that drawing) or failed lately.
func storeMediaFacts(ctx context.Context, blobs blobStore, key, typ string, data []byte) error {
	// a drawing that finished since the caller found the part missing has stored it; the facts are stored last. Read
	// before taking the lock, so a slow store never holds up other files.
	if _, err := blobs.get(factsKey(key, typ)); err == nil {
		return nil
	}
	// a file read as a video and the same bytes read as a voice clip are two drawings
	job := key + " " + mediaKind(typ)
	mediaDrawing.Lock()
	if at, ok := mediaDrawing.failed[job]; ok && time.Since(at) < mediaRetryAfterFail {
		mediaDrawing.Unlock()
		return errDrewLately
	}
	if d, ok := mediaDrawing.busy[job]; ok {
		mediaDrawing.Unlock()
		select {
		case <-d.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if errors.Is(d.err, context.Canceled) || errors.Is(d.err, context.DeadlineExceeded) {
			return storeMediaFacts(ctx, blobs, key, typ, data) // the request that drew it ended: this one still wants it
		}
		return d.err
	}
	d := &drawing{done: make(chan struct{})}
	mediaDrawing.busy[job] = d
	mediaDrawing.Unlock()
	d.err = drawAndStore(ctx, blobs, key, typ, data)
	mediaDrawing.Lock()
	delete(mediaDrawing.busy, job)
	now := time.Now()
	for k, at := range mediaDrawing.failed { // only the failures still remembered stay
		if now.Sub(at) >= mediaRetryAfterFail {
			delete(mediaDrawing.failed, k)
		}
	}
	// only the file itself failing is remembered: never a store, disk or deadline that failed
	if errors.As(d.err, new(badFile)) {
		mediaDrawing.failed[job] = now
	} else {
		delete(mediaDrawing.failed, job)
	}
	mediaDrawing.Unlock()
	close(d.done)
	return d.err
}

func drawAndStore(ctx context.Context, blobs blobStore, key, typ string, data []byte) error {
	facts, still, err := drawMedia(ctx, typ, data)
	if err == nil && still != nil {
		if err = blobs.put(stillKey(key), still, "image/webp"); err != nil {
			err = storageErr{err}
		}
	}
	var body []byte
	if err == nil {
		body, err = json.Marshal(facts)
	}
	if err == nil {
		if err = blobs.put(factsKey(key, typ), body, "application/json"); err != nil {
			err = storageErr{err}
		}
	}
	if err != nil {
		slog.Error(fmt.Sprintf("media facts of %s: %v", key, err))
	}
	return err
}

// Each tool decodes with one thread: ffmpeg starts one per core by default, and on the 16-core service VM their buffers
// passed the memory bound (renderMemory), so no still was drawn.

// drawMedia reads a video's length and a still from its first second (or a tenth of a shorter one), or a voice clip's
// length and peaks. It runs ffprobe and ffmpeg in the slots Ghostscript uses, under the same time and memory bounds.
func drawMedia(ctx context.Context, typ string, data []byte) (MediaFacts, []byte, error) {
	if mediaKind(typ) == "" || demuxers[typ] == "" {
		return MediaFacts{}, nil, badFile{errors.New("not a video or voice clip")}
	}
	ctx, stop := context.WithTimeout(ctx, queueTime+renderTime)
	defer stop()
	select {
	case renderSlots <- struct{}{}:
		defer func() { <-renderSlots }()
	case <-ctx.Done():
		return MediaFacts{}, nil, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "media-facts")
	if err != nil {
		return MediaFacts{}, nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	in := filepath.Join(dir, "in")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return MediaFacts{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, renderTime)
	defer cancel()
	format := demuxers[typ]
	seconds, err := mediaSeconds(ctx, in, format)
	if err != nil {
		return MediaFacts{}, nil, err
	}
	facts := MediaFacts{DurationMS: int64(math.Round(seconds * 1000))}
	if mediaKind(typ) == "audio" {
		facts.Peaks, err = clipPeaks(ctx, in, format, seconds)
		return facts, nil, err
	}
	out := filepath.Join(dir, "still.webp")
	at := strconv.FormatFloat(min(1, seconds/10), 'f', 3, 64)
	if _, err := runBounded(ctx, "ffmpeg", "-nostdin", "-v", "error", "-ss", at, "-threads", "1", "-protocol_whitelist", "file", "-f", format, "-i", in, "-frames:v", "1", "-an",
		"-vf", fmt.Sprintf("scale='min(%d,iw)':-2", stillWidth), "-c:v", "libwebp", "-quality", "80", "-f", "webp", out); err != nil {
		return MediaFacts{}, nil, err
	}
	still, err := os.ReadFile(out) //nolint:gosec // The output path is generated in the temporary directory.
	if err == nil && len(still) == 0 {
		err = badFile{errors.New("ffmpeg drew no still")}
	}
	return facts, still, err
}

// mediaSeconds is a file's length as ffprobe reads it from its container.
func mediaSeconds(ctx context.Context, in, format string) (float64, error) {
	out, err := runBounded(ctx, "ffprobe", "-v", "error", "-threads", "1", "-protocol_whitelist", "file", "-f", format, "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", in)
	if err != nil {
		return 0, err
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || math.IsNaN(seconds) || seconds <= 0 || math.IsInf(seconds, 0) {
		return 0, badFile{fmt.Errorf("no length in %q", strings.TrimSpace(string(out)))}
	}
	return seconds, nil
}

// clipPeaks reads a clip as mono samples and keeps the loudest of each of wavePeaks slices, scaled so the loudest slice
// is 100.
func clipPeaks(ctx context.Context, in, format string, seconds float64) ([]int, error) {
	// a long clip is read at a lower rate, so the whole of it fits in maxWaveSamples
	rate := max(1, min(waveRate, int(maxWaveSamples/seconds)))
	raw, err := runBounded(ctx, "ffmpeg", "-nostdin", "-v", "error", "-threads", "1", "-protocol_whitelist", "file", "-f", format, "-i", in, "-vn", "-ac", "1", "-ar", strconv.Itoa(rate),
		"-t", strconv.FormatFloat(float64(maxWaveSamples)/float64(rate), 'f', 0, 64), "-f", "s16le", "-")
	if err != nil {
		return nil, err
	}
	n := len(raw) / 2
	if n == 0 {
		return nil, badFile{errors.New("no sound in the clip")}
	}
	loud := make([]float64, wavePeaks)
	top := 0.0
	for i := range n {
		v := math.Abs(float64(int16(binary.LittleEndian.Uint16(raw[2*i:]))))
		slice := i * wavePeaks / n
		loud[slice] = max(loud[slice], v)
		top = max(top, v)
	}
	peaks := make([]int, wavePeaks)
	if top > 0 {
		for i, v := range loud {
			peaks[i] = int(math.Round(v / top * 100))
		}
	}
	return peaks, nil
}

// runBounded runs a media tool on a file the service wrote, under the memory bound Ghostscript has, and returns what it
// printed; its messages, cut short, explain a failure.
func runBounded(ctx context.Context, tool string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "prlimit", append([]string{fmt.Sprintf("--as=%d", renderMemory), "--fsize=67108864", tool}, args...)...) //nolint:gosec // The tool and its arguments are constants and paths in a temporary directory.
	var out limitedBuffer
	var msg cappedBuffer
	cmd.Stdout, cmd.Stderr = &out, &msg
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil { // killed at the deadline: the time ran out, not the file
			return nil, fmt.Errorf("%s: %w", tool, ctx.Err())
		}
		// the tool ran and refused the file; prlimit's own 126 and 127 say the tool could not start, which is the machine
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() != 126 && exit.ExitCode() != 127 {
			return nil, badFile{fmt.Errorf("%s: %w: %s", tool, err, msg.String())}
		}
		return nil, fmt.Errorf("%s: %w: %s", tool, err, msg.String())
	}
	if out.total > maxToolOutput {
		return nil, fmt.Errorf("%s printed more than %d bytes", tool, maxToolOutput)
	}
	return out.buf, nil
}

// maxToolOutput bounds what a tool may print: a 30-minute clip's samples at waveRate, and room to spare.
const maxToolOutput = 2*maxWaveSamples + 1<<20

type limitedBuffer struct {
	buf   []byte
	total int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.total += len(p)
	if room := maxToolOutput - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// serveMediaPart serves a stored video's still or a video's or clip's facts, drawing them first when they are missing.
// what is "preview" or "facts".
func serveMediaPart(w http.ResponseWriter, r *http.Request, blobs blobStore, key, typ, what string) {
	if mediaKind(typ) == "" || what == "preview" && mediaKind(typ) != "video" {
		fail(w, 404, "no "+what)
		return
	}
	part, partType := factsKey(key, typ), "application/json"
	if what == "preview" {
		part, partType = stillKey(key), "image/webp"
	}
	serve := func() bool {
		h := w.Header()
		h.Set("Content-Type", partType)
		h.Set("Content-Disposition", "inline")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		h.Set("Cache-Control", "private, max-age=86400, immutable")
		if blobs.serve(w, r, part) {
			return true
		}
		for _, k := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
			h.Del(k)
		}
		return false
	}
	if serve() {
		return
	}
	data, err := blobs.get(key)
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errBlobTooLarge): // a file stored before, over what a read takes
		fail(w, 404, "no "+what)
		return
	case err != nil:
		slog.Error(fmt.Sprintf("media facts of %s: %v", key, err))
		fail(w, 502, "image storage unavailable")
		return
	}
	if err := storeMediaFacts(r.Context(), blobs, key, typ, data); errors.As(err, new(storageErr)) {
		fail(w, 502, "image storage unavailable")
		return
	}
	if !serve() {
		fail(w, 404, "no "+what)
	}
}

// mediaFactsTimeout bounds drawing a file's facts off any request: waiting for a slot and drawing.
const mediaFactsTimeout = queueTime + renderTime + 30*time.Second

// mediaLater bounds the drawings waiting off a request, each holding its file in memory.
var mediaLater = make(chan struct{}, 4)

// drawMediaLater draws a just-stored file's facts off the request that stored it.
func drawMediaLater(ctx context.Context, blobs blobStore, key, typ string, data []byte) {
	if mediaKind(typ) == "" {
		return
	}
	select {
	case mediaLater <- struct{}{}:
	default:
		return // enough are waiting already; this one is drawn when the page first asks for it
	}
	go func() {
		defer func() { <-mediaLater }()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaFactsTimeout)
		defer cancel()
		_ = storeMediaFacts(ctx, blobs, key, typ, data)
	}()
}

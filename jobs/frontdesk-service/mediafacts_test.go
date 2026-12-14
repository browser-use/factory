package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

func webPWidth(t *testing.T, data []byte) int {
	t.Helper()
	c, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return c.Width
}

// imageServer is a server with one task, media-task, to post files to.
func imageServer(t *testing.T) *server {
	t.Helper()
	st := testStore(t)
	st.blobs = dirBlobs(t.TempDir())
	st.update(context.Background(), "media-task", func(t *Task) { t.Title = "Media" }, nil, "")
	return &server{cfg: config{store: st}}
}

// getImagePart asks the server for a posted file's still or facts as Admin.
func getImagePart(s *server, id, part string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/task-images/"+id+"/"+part+"?as=admin", nil)
	r.SetPathValue("id", id)
	if part == "preview" {
		s.taskImagePreview(w, r)
	} else {
		s.taskImageFacts(w, r)
	}
	return w
}

// waitFor waits until the key is stored, as a drawing off the request stores it.
func waitForBlob(t *testing.T, blobs blobStore, key string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := blobs.get(key); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was never stored", key)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// testClip makes a short clip with ffmpeg's own test sources, or skips when ffmpeg is not installed.
func testClip(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe", "prlimit"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	out := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("ffmpeg", append(append([]string{"-nostdin", "-v", "error"}, args...), out)...)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testVideo(t *testing.T) []byte {
	return testClip(t, "clip.mp4", "-f", "lavfi", "-i", "testsrc=size=1280x720:rate=10:duration=3", "-pix_fmt", "yuv420p", "-c:v", "libx264")
}

// a clip that is loud for its first second and silent after
func testVoice(t *testing.T) []byte {
	return testClip(t, "voice.mp3", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono",
		"-filter_complex", "[1]atrim=0:1[s];[0][s]concat=n=2:v=0:a=1", "-c:a", "libmp3lame")
}

// waitIdle waits until no drawing of key is under way.
func waitIdle(t *testing.T, key string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		mediaDrawing.Lock()
		_, busy := mediaDrawing.busy[key+" video"]
		mediaDrawing.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is still being drawn", key)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readFacts(t *testing.T, blobs blobStore, key, typ string) MediaFacts {
	t.Helper()
	body, err := blobs.get(factsKey(key, typ))
	if err != nil {
		t.Fatalf("facts of %s: %v", key, err)
	}
	var f MediaFacts
	if err := json.Unmarshal(body, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestVideoGetsAStillAndItsLength(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "task-images/v1", "video/mp4", testVideo(t)); err != nil {
		t.Fatal(err)
	}
	facts := readFacts(t, blobs, "task-images/v1", "video/mp4")
	if facts.DurationMS < 2900 || facts.DurationMS > 3100 || facts.Peaks != nil {
		t.Errorf("facts: %+v", facts)
	}
	still, err := blobs.get(stillKey("task-images/v1"))
	if err != nil || !isWebP(still) {
		t.Fatalf("still: %v %q", err, still[:min(len(still), 12)])
	}
	if width := webPWidth(t, still); width != stillWidth {
		t.Errorf("still is %d px wide, want %d", width, stillWidth)
	}
}

func TestVoiceClipGetsItsLengthAndPeaks(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "chat-media/a1", "audio/mpeg", testVoice(t)); err != nil {
		t.Fatal(err)
	}
	facts := readFacts(t, blobs, "chat-media/a1", "audio/mpeg")
	if facts.DurationMS < 1900 || facts.DurationMS > 2200 || len(facts.Peaks) != wavePeaks {
		t.Fatalf("facts: %+v", facts)
	}
	first, second := facts.Peaks[:wavePeaks/2-2], facts.Peaks[wavePeaks/2+2:]
	if slices.Max(first) != 100 || slices.Min(first) < 80 || slices.Max(second) > 2 {
		t.Errorf("peaks don't show a loud second then silence: %v", facts.Peaks)
	}
	if _, err := blobs.get(stillKey("chat-media/a1")); err == nil {
		t.Error("a voice clip got a still")
	}
}

func TestBrokenMediaDrawsNothing(t *testing.T) {
	testClip(t, "probe.wav", "-f", "lavfi", "-i", "anullsrc", "-t", "0.1") // skips without ffmpeg
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "k-broken", "video/mp4", []byte("\x00\x00\x00\x18ftypmp42 not a video")); err == nil {
		t.Error("a broken video was drawn")
	}
	for _, key := range []string{stillKey("k-broken"), factsKey("k-broken", "video/mp4")} {
		if _, err := blobs.get(key); err == nil {
			t.Errorf("%s was kept", key)
		}
	}
	if err := storeMediaFacts(context.Background(), blobs, "p", "application/pdf", []byte("%PDF-")); err == nil {
		t.Error("a PDF got media facts")
	}
}

func TestPostedVideoIsDrawnWhenStoredAndServed(t *testing.T) {
	s := imageServer(t)
	id, err := s.cfg.store.addImage(context.Background(), "media-task", "demo.mp4", "", "fyi", "video/mp4", time.Now(), bytes.NewReader(testVideo(t)))
	if err != nil {
		t.Fatal(err)
	}
	waitForBlob(t, s.cfg.store.blobs, factsKey(imageKey(id), "video/mp4"))
	if w := getImagePart(s, id, "preview"); w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" || !isWebP(w.Body.Bytes()) {
		t.Errorf("still: %d %v", w.Code, w.Header())
	}
	w := getImagePart(s, id, "facts")
	var f MediaFacts
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &f) != nil || f.DurationMS < 2900 {
		t.Errorf("facts: %d %s", w.Code, w.Body)
	}
}

func TestOlderVideoIsDrawnWhenFirstAsked(t *testing.T) {
	s := imageServer(t)
	id, err := s.cfg.store.addImage(context.Background(), "media-task", "old.mp4", "", "fyi", "video/mp4", time.Now(), bytes.NewReader(testVideo(t)))
	if err != nil {
		t.Fatal(err)
	}
	// as if it was stored before stills were drawn: let the drawing finish, then remove what it kept
	blobs := s.cfg.store.blobs
	waitForBlob(t, blobs, factsKey(imageKey(id), "video/mp4"))
	waitIdle(t, imageKey(id))
	blobs.remove(stillKey(imageKey(id)))
	blobs.remove(factsKey(imageKey(id), "video/mp4"))
	if w := getImagePart(s, id, "facts"); w.Code != 200 {
		t.Fatalf("facts: %d %s", w.Code, w.Body)
	}
	if _, err := blobs.get(stillKey(imageKey(id))); err != nil {
		t.Errorf("the still was not kept: %v", err)
	}
	if w := getImagePart(s, id, "preview"); w.Code != 200 || !isWebP(w.Body.Bytes()) {
		t.Errorf("still: %d", w.Code)
	}
}

func TestSentClipIsDrawnAndServed(t *testing.T) {
	s := mediaServer(t)
	f := filepath.Join(t.TempDir(), "take.mp3")
	os.WriteFile(f, testVoice(t), 0o600)
	if err := copyMedia(context.Background(), s.cfg, Media{ID: "call_9", Name: "take.mp3", path: f}); err != nil {
		t.Fatal(err)
	}
	get := func(part string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/chat-media/call_9/0/"+part, nil)
		r.SetPathValue("id", "call_9")
		r.SetPathValue("n", "0")
		s.chatMediaPart(part)(w, r)
		return w
	}
	var facts MediaFacts
	if w := get("facts"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &facts) != nil || len(facts.Peaks) != wavePeaks {
		t.Errorf("facts: %d %s", w.Code, w.Body)
	}
	if w := get("preview"); w.Code != 404 {
		t.Errorf("a clip's still: %d", w.Code)
	}
	if rows, _ := s.cfg.store.mediaRows(context.Background()); rows["call_9/0"].typ != "audio/mpeg" {
		t.Errorf("rows: %v", rows)
	}
}

func TestSameBytesAsVideoAndVoiceClipGetTheirOwnFacts(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	clip := testClip(t, "both.mp4", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2", "-f", "lavfi", "-i", "sine=duration=2",
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-c:a", "aac", "-shortest")
	// at once, as the same bytes sent twice under two names are drawn
	errs := make(chan error, 2)
	for _, typ := range []string{"audio/mp4", "video/mp4"} {
		go func() { errs <- storeMediaFacts(context.Background(), blobs, "chat-media/same", typ, clip) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if f := readFacts(t, blobs, "chat-media/same", "audio/mp4"); len(f.Peaks) != wavePeaks {
		t.Errorf("as a voice clip: %+v", f)
	}
	if _, err := blobs.get(stillKey("chat-media/same")); err != nil {
		t.Errorf("as a video it has no still: %v", err)
	}
}

func TestLongClipPeaksCoverAllOfIt(t *testing.T) {
	// silent for 31 minutes, then a loud second: read at a lower rate, the end still shows
	clip := testClip(t, "long.mp3", "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-f", "lavfi", "-i", "sine=frequency=440:duration=1:sample_rate=8000",
		"-filter_complex", "[0]atrim=0:1860[s];[s][1]concat=n=2:v=0:a=1", "-c:a", "libmp3lame", "-b:a", "16k")
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "long", "audio/mpeg", clip); err != nil {
		t.Fatal(err)
	}
	if f := readFacts(t, blobs, "long", "audio/mpeg"); f.Peaks[wavePeaks-1] != 100 || f.DurationMS < 1860_000 {
		t.Errorf("the loud end is missing: %v (%d ms)", f.Peaks, f.DurationMS)
	}
}

func TestPeaksAreNumbersOnTheWire(t *testing.T) {
	body, err := json.Marshal(MediaFacts{DurationMS: 1000, Peaks: []int{0, 100, 50}})
	if err != nil || string(body) != `{"duration_ms":1000,"peaks":[0,100,50]}` {
		t.Errorf("%s %v", body, err)
	}
}

func TestBrokenFileIsNotDrawnAgainSoon(t *testing.T) {
	testClip(t, "probe.wav", "-f", "lavfi", "-i", "anullsrc", "-t", "0.1") // skips without ffmpeg
	blobs := dirBlobs(t.TempDir())
	bad := []byte("\x00\x00\x00\x18ftypmp42 not a video")
	blobs.put("bad", bad, "video/mp4")
	if err := storeMediaFacts(context.Background(), blobs, "bad", "video/mp4", bad); err == nil || errors.Is(err, errDrewLately) {
		t.Fatalf("first drawing: %v", err)
	}
	if err := storeMediaFacts(context.Background(), blobs, "bad", "video/mp4", bad); !errors.Is(err, errDrewLately) {
		t.Errorf("second drawing: %v", err)
	}
	w := httptest.NewRecorder()
	serveMediaPart(w, httptest.NewRequest("GET", "/x", nil), blobs, "bad", "video/mp4", "facts")
	if w.Code != 404 {
		t.Errorf("facts of a broken file: %d", w.Code)
	}
}

func TestATimeoutIsNotRememberedAsABrokenFile(t *testing.T) {
	video := testVideo(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(5 * time.Millisecond)
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(ctx, blobs, "slow", "video/mp4", video); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drawing past its deadline: %v", err)
	}
	if err := storeMediaFacts(context.Background(), blobs, "slow", "video/mp4", video); err != nil {
		t.Errorf("drawing again after a timeout: %v", err)
	}
}

func TestWaitersGetTheDrawingsError(t *testing.T) {
	video := testVideo(t)
	blobs := downBlobs{dirBlobs(t.TempDir())}
	errs := make(chan error, 3)
	for range 3 {
		go func() { errs <- storeMediaFacts(context.Background(), blobs, "store-down", "video/mp4", video) }()
	}
	for range 3 {
		if err := <-errs; !errors.As(err, new(storageErr)) {
			t.Errorf("a request got %v, want the storage error", err)
		}
	}
}

// downBlobs is a store whose writes fail.
type downBlobs struct{ blobStore }

func (downBlobs) put(string, []byte, string) error { return errors.New("store down") }

func TestADrawingAlreadyStoredIsNotDrawnAgain(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	blobs.put(factsKey("done", "video/mp4"), []byte(`{"duration_ms":1000}`), "application/json")
	// not a video at all: drawing it would fail, so a nil error shows it was not drawn
	if err := storeMediaFacts(context.Background(), blobs, "done", "video/mp4", []byte("x")); err != nil {
		t.Errorf("stored facts were drawn again: %v", err)
	}
}

func TestOnlyTheFileFailingIsRemembered(t *testing.T) {
	video := testVideo(t)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone")) // no room to work in: the machine failing, not the file
	blobs := dirBlobs(t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "disk", "video/mp4", video); err == nil || errors.As(err, new(badFile)) {
		t.Fatalf("drawing without a temp dir: %v", err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	if err := storeMediaFacts(context.Background(), blobs, "disk", "video/mp4", video); err != nil {
		t.Errorf("drawing once the disk is back: %v", err)
	}
}

func TestAToolThatCannotStartIsNotTheFile(t *testing.T) {
	testClip(t, "probe.wav", "-f", "lavfi", "-i", "anullsrc", "-t", "0.1") // skips without ffmpeg and prlimit
	_, err := runBounded(context.Background(), "no-such-media-tool", "-v")
	if err == nil || errors.As(err, new(badFile)) {
		t.Errorf("a missing tool: %v", err)
	}
}

func TestPlaylistDressedAsAVideoIsNotFollowed(t *testing.T) {
	video := testVideo(t)
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.mp4")
	os.WriteFile(secret, video, 0o600)
	for i, list := range []string{
		"#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXTINF:3.0,\n" + secret + "\n#EXT-X-ENDLIST\n",
		"ffconcat version 1.0\nfile '" + secret + "'\n",
	} {
		if err := storeMediaFacts(context.Background(), dirBlobs(t.TempDir()), "list-"+string(rune('a'+i)), "video/mp4", []byte(list)); err == nil {
			t.Errorf("a list naming another file was drawn: %q", list[:12])
		}
	}
}

func TestPictureHasNoFacts(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	blobs.put("pic", chatPNG, "image/png")
	for _, what := range []string{"facts", "preview"} {
		w := httptest.NewRecorder()
		serveMediaPart(w, httptest.NewRequest("GET", "/x", nil), blobs, "pic", "image/png", what)
		if w.Code != 404 {
			t.Errorf("%s of a picture: %d", what, w.Code)
		}
	}
}

func TestVoiceClipTypes(t *testing.T) {
	for name, head := range map[string][]byte{
		"a.mp3":  []byte("ID3\x04\x00\x00\x00\x00\x00\x00"),
		"a.wav":  []byte("RIFF\x24\x00\x00\x00WAVEfmt "),
		"a.ogg":  []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00"),
		"a.m4a":  []byte("\x00\x00\x00\x20ftypM4A \x00\x00\x00\x00M4A mp42isom\x00\x00\x00\x00"),
		"a.opus": []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00"),
	} {
		if got := mediaType(name, head); imageTypes[got] != "audio" {
			t.Errorf("%s is %s", name, got)
		}
	}
	if got := mediaType("a.mp3", []byte("<html><script>")); got != "application/octet-stream" {
		t.Errorf("a page named .mp3 is %s", got)
	}
}

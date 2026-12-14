package frontdesk

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// savedPageAge is how old a page on disk may be and still answer the first read after a start.
const savedPageAge = 24 * time.Hour

// savedPages keeps the newest page of each desk's main chat on disk. After a start the first build of a desk's chat
// takes minutes (the name index reads every transcript, gigabytes, then the desk's own are parsed), so until a desk's
// page has been built once in this process its reads are answered from the copy on disk while the build runs.
type savedPages struct {
	dir string // "" keeps nothing

	mu       sync.Mutex
	built    map[string]bool // the desks whose chat this process has built
	building map[string]bool // the desks being built for a read answered from disk
	written  map[string]writtenPage
}

// writtenPage is what was last written for a key, and when.
type writtenPage struct {
	sum [32]byte
	at  time.Time
}

// savedPageRewrite is how often an unchanged page is written again, so a copy a running service keeps reading stays
// younger than savedPageAge.
const savedPageRewrite = time.Hour

// file is where the page for key (a desk, page size and live flag) is kept.
func (p *savedPages) file(key string) string {
	h := sha256.Sum256([]byte(key))
	return filepath.Join(p.dir, hex.EncodeToString(h[:8])+".json")
}

// early is the page on disk for key while desk has not been built in this process, and whether the caller is the one to
// build it now; nil once it has been built, or when there is no fresh copy.
func (p *savedPages) early(desk, key string, now time.Time) (raw []byte, build bool) {
	if p.dir == "" {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.built[desk] {
		return nil, false
	}
	path := p.file(key)
	fi, err := os.Stat(path)
	// a copy from the future (a clock set back) is as unknown as an old one
	if err != nil {
		return nil, false
	}
	if age := now.Sub(fi.ModTime()); age > savedPageAge || age < -time.Minute {
		return nil, false
	}
	raw, err = os.ReadFile(path) //nolint:gosec // The path is a hash under the service's own cache directory.
	var page Conversation        // a copy that does not decode as a page is never served
	if err != nil || json.Unmarshal(raw, &page) != nil || page.Items == nil {
		return nil, false
	}
	for _, it := range page.Items {
		if it.ID == "" || it.Role == "" {
			return nil, false
		}
	}
	if p.building == nil {
		p.building = map[string]bool{}
	}
	build = !p.building[desk]
	p.building[desk] = true
	return raw, build
}

// builtDesk records that desk's chat has been built in this process.
func (p *savedPages) builtDesk(desk string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.built == nil {
		p.built = map[string]bool{}
	}
	p.built[desk] = true
	delete(p.building, desk)
}

// put writes a page just built for key when it changed, or when the copy on disk is due to be written again.
func (p *savedPages) put(key string, raw []byte) {
	if p.dir == "" {
		return
	}
	sum := sha256.Sum256(raw)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if w, ok := p.written[key]; ok && w.sum == sum && now.Sub(w.at) < savedPageRewrite {
		return
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return
	}
	path := p.file(key)
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp" // a program handing over may write it at the same time
	if os.WriteFile(tmp, raw, 0o600) != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		return
	}
	if p.written == nil {
		p.written = map[string]writtenPage{}
	}
	p.written[key] = writtenPage{sum, now}
}

// encodeJSON is the body respond writes for v.
func encodeJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) //nolint:errchkjson // A page always encodes.
	return b.Bytes()
}

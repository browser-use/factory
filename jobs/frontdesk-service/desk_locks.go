package frontdesk

import "sync"

// deskLocks gives each desk its own lock, so a slow build of one desk's chat (a cold one, a long transcript) never holds
// up the reads of another: with one lock for every desk, opening a teammate's desk held every other desk's chat past
// dashboard-go's 10 s read limit ("Reconnecting to Front desk"). Builds of the same desk still run one at a time, so a
// burst of reads of one desk cannot multiply its memory.
type deskLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// lock takes the lock of the desk with this id and returns its unlock.
func (d *deskLocks) lock(id string) func() {
	d.mu.Lock()
	if d.locks == nil {
		d.locks = map[string]*sync.Mutex{}
	}
	l := d.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		d.locks[id] = l
	}
	d.mu.Unlock()
	l.Lock()
	return l.Unlock
}

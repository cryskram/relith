package watcher

import (
	"sync"
	"time"
)

// maxWait is how many intervals a change waits at most. Without a limit, an
// agent that keeps writing would keep all its changes out of the index.
const maxWait = 3

// Debouncer collects paths until none has been added for an interval, then
// passes them to the callback, one call at a time.
type Debouncer struct {
	interval time.Duration
	callback func(paths []string)
	calls    sync.Mutex

	mu    sync.Mutex
	timer *time.Timer
	first time.Time // when the oldest waiting path was added
	set   map[string]struct{}
}

func NewDebouncer(interval time.Duration, callback func(paths []string)) *Debouncer {
	return &Debouncer{
		interval: interval,
		callback: callback,
		set:      make(map[string]struct{}),
	}
}

func (d *Debouncer) Add(path string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.set) == 0 {
		d.first = time.Now()
	}
	d.set[path] = struct{}{}

	if d.timer != nil {
		d.timer.Stop()
	}
	left := time.Until(d.first.Add(maxWait * d.interval))
	d.timer = time.AfterFunc(max(0, min(d.interval, left)), d.fire)
}

func (d *Debouncer) fire() {
	d.calls.Lock()
	defer d.calls.Unlock()
	d.mu.Lock()
	paths := make([]string, 0, len(d.set))
	for p := range d.set {
		paths = append(paths, p)
	}
	d.set = make(map[string]struct{})
	d.timer = nil
	d.mu.Unlock()

	if len(paths) > 0 {
		d.callback(paths)
	}
}

func (d *Debouncer) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.set = make(map[string]struct{})
}

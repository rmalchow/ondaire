package group

import (
	"errors"
	"sync"
	"testing"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/stream"
)

// gatedOpener opens sources whose open blocks until the test releases that URI,
// so the preparer's asynchrony is observable. Every opened source is recorded so
// leaks (opened but never closed) can be checked.
type gatedOpener struct {
	mu     sync.Mutex
	gates  map[string]chan struct{} // uri → closed when the open may finish; absent = instant
	fail   map[string]bool
	frames map[string]int
	srcs   []*namedSrc
}

type namedSrc struct {
	qFrameSrc
	uri string
	mu  sync.Mutex
}

func (s *namedSrc) ReadFrame(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.qFrameSrc.ReadFrame(b)
}
func (s *namedSrc) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}
func (s *namedSrc) isClosed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.closed }

func newGatedOpener(frames map[string]int) *gatedOpener {
	return &gatedOpener{gates: map[string]chan struct{}{}, fail: map[string]bool{}, frames: frames}
}

func (g *gatedOpener) gate(uri string) {
	g.mu.Lock()
	g.gates[uri] = make(chan struct{})
	g.mu.Unlock()
}
func (g *gatedOpener) release(uri string) {
	g.mu.Lock()
	ch := g.gates[uri]
	delete(g.gates, uri)
	g.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (g *gatedOpener) open(uri string) (MediaSource, error) {
	g.mu.Lock()
	ch := g.gates[uri]
	fail := g.fail[uri]
	n := g.frames[uri]
	g.mu.Unlock()
	if ch != nil {
		<-ch
	}
	if fail {
		return nil, errors.New("unplayable")
	}
	if n == 0 {
		n = 1_000_000
	}
	s := &namedSrc{qFrameSrc: qFrameSrc{n: n}, uri: uri}
	g.mu.Lock()
	g.srcs = append(g.srcs, s)
	g.mu.Unlock()
	return s, nil
}

func (g *gatedOpener) openCount(uri string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, s := range g.srcs {
		if s.uri == uri {
			n++
		}
	}
	return n
}

func (g *gatedOpener) leaked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, s := range g.srcs {
		if !s.isClosed() {
			out = append(out, s.uri)
		}
	}
	return out
}

func nowURI(q *queueSource) string { u, _, _, _ := q.Now(); return u }

// readWithin reads one frame and fails if it took longer than one frame period —
// the release loop must never wait on a file open.
func readWithin(t *testing.T, q *queueSource) {
	t.Helper()
	buf := make([]byte, stream.FrameBytes)
	start := time.Now()
	if err := q.ReadFrame(buf); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if d := time.Since(start); d > time.Duration(stream.FrameDuration)*time.Millisecond {
		t.Fatalf("ReadFrame blocked %v (> one frame period)", d)
	}
}

func asyncQueue(t *testing.T, g *gatedOpener, uris ...string) *queueSource {
	t.Helper()
	items := make([]contracts.QueueItem, len(uris))
	for i, u := range uris {
		items[i] = item(u)
	}
	q := newQueueSource(items, g.open, nil).async()
	if err := q.prime(); err != nil {
		t.Fatal(err)
	}
	return q
}

// End of track while the next file is still opening: silence, never a block,
// then the next track as soon as it is open.
func TestQueueSlowNextOpenNeverBlocks(t *testing.T) {
	g := newGatedOpener(map[string]int{"a": 2})
	g.gate("b")
	q := asyncQueue(t, g, "a", "b")
	defer q.Close()

	for i := 0; i < 5; i++ { // 2 frames of a, then silence while b opens
		readWithin(t, q)
	}
	if u := nowURI(q); u != "a" {
		t.Fatalf("now = %q while b still opening, want a", u)
	}
	g.release("b")
	waitFor(t, time.Second, func() bool { readWithin(t, q); return nowURI(q) == "b" }, "b plays once open")
}

// Skip to the already-prepared next item is immediate.
func TestQueueSkipToPreparedIsImmediate(t *testing.T) {
	g := newGatedOpener(nil)
	q := asyncQueue(t, g, "a", "b", "c")
	defer q.Close()
	waitFor(t, time.Second, func() bool { return g.openCount("b") == 1 }, "b prepared")

	readWithin(t, q)
	q.Next()
	readWithin(t, q)
	if u := nowURI(q); u != "b" {
		t.Fatalf("after Next now = %q, want b", u)
	}
}

// Promoting an item that is not prepared keeps the current track playing until
// it is open, then switches.
func TestQueuePromoteUnpreparedKeepsCurrent(t *testing.T) {
	g := newGatedOpener(nil)
	g.gate("c")
	q := asyncQueue(t, g, "a", "b", "c")
	defer q.Close()
	waitFor(t, time.Second, func() bool { return g.openCount("b") == 1 }, "b prepared")

	q.PlayUpcoming(1, "c")
	for i := 0; i < 3; i++ {
		readWithin(t, q)
	}
	if u := nowURI(q); u != "a" {
		t.Fatalf("now = %q while c opening, want a (keep playing current)", u)
	}
	g.release("c")
	waitFor(t, time.Second, func() bool { readWithin(t, q); return nowURI(q) == "c" }, "c plays once open")
	if _, _, _, up := q.Now(); len(up) != 1 || up[0].URI != "b" {
		t.Fatalf("upcoming = %v, want [b]", up)
	}
}

// Removing the item being prepared discards the stale result; the new next item
// is prepared instead and nothing leaks.
func TestQueueRemoveDuringPreparationDiscardsStale(t *testing.T) {
	g := newGatedOpener(map[string]int{"a": 3})
	g.gate("b")
	q := asyncQueue(t, g, "a", "b", "c")

	q.RemoveUpcoming(0, "b")
	g.release("b")
	waitFor(t, time.Second, func() bool { return g.openCount("c") == 1 }, "c prepared after b removed")
	waitFor(t, time.Second, func() bool {
		readWithin(t, q)
		return nowURI(q) == "c"
	}, "c follows a")
	_ = q.Close()
	if l := g.leaked(); len(l) != 0 {
		t.Fatalf("sources left open after Close: %v", l)
	}
}

// An unplayable next item is dropped and the one after it plays.
func TestQueueUnplayableNextIsSkipped(t *testing.T) {
	g := newGatedOpener(map[string]int{"a": 1})
	g.fail["b"] = true
	q := asyncQueue(t, g, "a", "b", "c")
	defer q.Close()

	waitFor(t, time.Second, func() bool { readWithin(t, q); return nowURI(q) == "c" }, "c after unplayable b")
	if _, _, _, up := q.Now(); len(up) != 0 {
		t.Fatalf("upcoming = %v, want []", up)
	}
}

// Close with a preparation in flight closes its result when it lands.
func TestQueueCloseDuringPreparationNoLeak(t *testing.T) {
	g := newGatedOpener(nil)
	g.gate("b")
	q := asyncQueue(t, g, "a", "b")
	done := make(chan struct{})
	go func() { _ = q.Close(); close(done) }()
	time.Sleep(10 * time.Millisecond)
	g.release("b")
	<-done
	if l := g.leaked(); len(l) != 0 {
		t.Fatalf("sources left open after Close: %v", l)
	}
}

// Engine level: repeated skips through a queue whose files open slowly keep ONE
// session generation and never restart the source server's session.
func TestEngineSkipsKeepOneGeneration(t *testing.T) {
	self := idN(1)
	r := newRig(self, 0, false)
	r.cl.setSnap(soloSnap(self))
	g := newGatedOpener(nil)
	r.e.p.Media = openerMedia{g.open}

	if err := r.e.Enqueue([]string{"file:a", "file:b", "file:c", "file:d"}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	defer r.e.Close()
	starts := r.srv.startCount()
	for i := 0; i < 3; i++ {
		if err := r.e.Next(); err != nil {
			t.Fatalf("Next: %v", err)
		}
		want := []string{"file:b", "file:c", "file:d"}[i]
		waitFor(t, 2*time.Second, func() bool {
			r.e.mu.Lock()
			defer r.e.mu.Unlock()
			qs := r.e.currentQueueLocked()
			return qs != nil && nowURI(qs) == want
		}, want)
	}
	if got := r.srv.startCount(); got != starts {
		t.Fatalf("source sessions started during skips: %d → %d (want no new gen)", starts, got)
	}
}

type openerMedia struct {
	open func(string) (MediaSource, error)
}

func (m openerMedia) Open(uri string) (MediaSource, error) { return m.open(uri) }
func (m openerMedia) Probe(string) (contracts.TrackMetadata, bool) {
	return contracts.TrackMetadata{}, false
}

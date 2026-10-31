package group

import (
	"sync"
	"testing"
	"time"

	"ondaire/internal/stream"
)

// stallSource is a live-ish pull source that blocks for `stall` on the reads
// listed in stallAt (1-based read numbers) — a slow file open at a track boundary.
type stallSource struct {
	mu      sync.Mutex
	reads   int
	stall   time.Duration
	stallAt map[int]bool
}

func (s *stallSource) ReadFrame(dst []byte) error {
	s.mu.Lock()
	s.reads++
	n := s.reads
	s.mu.Unlock()
	if s.stallAt[n] {
		time.Sleep(s.stall)
	}
	for i := range dst[:stream.FrameBytes] {
		dst[i] = 0
	}
	return nil
}
func (s *stallSource) Live() bool   { return false }
func (s *stallSource) Close() error { return nil }

// timedServer records each release's pts together with the master time it was
// released at, so the test can measure the remaining lead per frame.
type timedServer struct {
	fakeSourceServer
	clock func() int64
	mu    sync.Mutex
	at    []struct{ pts, rel int64 }
}

func (t *timedServer) ReleaseFrame(pts int64, payload []byte) uint64 {
	t.mu.Lock()
	t.at = append(t.at, struct{ pts, rel int64 }{pts, t.clock()})
	t.mu.Unlock()
	return 0
}

func (t *timedServer) snapshot() []struct{ pts, rel int64 } {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]struct{ pts, rel int64 }(nil), t.at...)
}

func runTestSession(src MediaSource, srv SourceServer, clock func() int64, leadMs, bufferMs int) *session {
	s := &session{
		src:       src,
		srv:       srv,
		leadMs:    leadMs,
		bufferMs:  bufferMs,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		onEnd:     func(*session, endReason) {},
		now:       time.Now,
		nowMaster: clock,
	}
	s.startMaster.Store(clock() + int64(leadMs)*1_000_000)
	go s.run()
	return s
}

// Two 240 ms stalls (two slow skips) must not leave a lasting lag: once the loop
// has caught up, frames are again released with ~the full lead ahead of pts.
// Before clock-based scheduling each stall permanently ate ~240 ms of headroom.
func TestReleaseLoopRecoversLeadAfterStalls(t *testing.T) {
	clock := func() int64 { return time.Now().UnixNano() }
	src := &stallSource{stall: 240 * time.Millisecond, stallAt: map[int]bool{10: true, 40: true}}
	srv := &timedServer{clock: clock}
	const leadMs, bufferMs = 50, 300
	s := runTestSession(src, srv, clock, leadMs, bufferMs)
	defer s.halt()

	waitFor(t, 5*time.Second, func() bool { return len(srv.snapshot()) >= 120 }, "120 releases")
	rel := srv.snapshot()

	// pts stay contiguous across the stalls (no frame was late enough to drop).
	for i := 1; i < len(rel); i++ {
		if d := rel[i].pts - rel[i-1].pts; d != stream.FrameNanos {
			t.Fatalf("pts step at %d = %v, want one frame", i, time.Duration(d))
		}
	}
	// The tail is back on schedule: lead remaining ≥ lead − 2 frames (tick jitter).
	minLead := int64(leadMs)*1_000_000 - 2*stream.FrameNanos
	for _, r := range rel[len(rel)-20:] {
		if lead := r.pts - r.rel; lead < minLead {
			t.Fatalf("frame released with %v lead after stalls, want ≥ %v (lag accumulated)",
				time.Duration(lead), time.Duration(minLead))
		}
	}
}

// A stall longer than the headroom drops the frames no speaker could play,
// rather than releasing them late — and keeps going in the same session.
func TestReleaseLoopDiscardsDeadFramesAfterLongStall(t *testing.T) {
	clock := func() int64 { return time.Now().UnixNano() }
	src := &stallSource{stall: 600 * time.Millisecond, stallAt: map[int]bool{5: true}}
	srv := &timedServer{clock: clock}
	s := runTestSession(src, srv, clock, 50, 100) // headroom 150 ms < 600 ms stall
	defer s.halt()

	waitFor(t, 5*time.Second, func() bool { return len(srv.snapshot()) >= 40 }, "40 releases")
	gap := false
	for i, r := range srv.snapshot() {
		if r.pts+100*1_000_000 < r.rel {
			t.Fatalf("frame %d released after its play-out time", i)
		}
		if i > 0 && r.pts-srv.snapshot()[i-1].pts > stream.FrameNanos {
			gap = true
		}
	}
	if !gap {
		t.Fatal("expected a pts gap where dead frames were discarded")
	}
}

func TestFramesDue(t *testing.T) {
	var now int64 = 1_000_000_000
	s := &session{leadMs: 50, bufferMs: 300, nowMaster: func() int64 { return now }}
	s.startMaster.Store(now + 50*1_000_000) // release anchor == now

	if got := s.framesDue(0); got != 1 {
		t.Fatalf("at start: due %d, want 1", got)
	}
	// Steady state: clock advanced exactly one frame per frame released → 1.
	now += 10 * stream.FrameNanos
	if got := s.framesDue(10); got != 1 {
		t.Fatalf("steady: due %d, want 1", got)
	}
	// 240 ms stall: 12 frames owed.
	now += 12 * stream.FrameNanos
	if got := s.framesDue(11); got != 12 {
		t.Fatalf("after stall: due %d, want 12", got)
	}
	// Ahead of the clock (ticker early): still at least one.
	if got := s.framesDue(1000); got != 1 {
		t.Fatalf("ahead: due %d, want 1", got)
	}
	// Huge stall: capped at one headroom of frames.
	now += 10 * int64(time.Second)
	if got, want := s.framesDue(0), s.maxBurst(); got != want {
		t.Fatalf("huge stall: due %d, want cap %d", got, want)
	}
}

// liveSilence is a live source exposing ReadFrameNow; it counts which path ran.
type liveSilence struct {
	mu            sync.Mutex
	blocking, now int
}

func (l *liveSilence) ReadFrame(dst []byte) error {
	l.mu.Lock()
	l.blocking++
	l.mu.Unlock()
	time.Sleep(time.Duration(stream.FrameDuration) * time.Millisecond) // underflow wait
	return nil
}
func (l *liveSilence) ReadFrameNow(dst []byte) error {
	l.mu.Lock()
	l.now++
	l.mu.Unlock()
	return nil
}
func (l *liveSilence) Live() bool   { return true }
func (l *liveSilence) Close() error { return nil }

// A live source in underflow waits one frame period per blocking read, which
// overruns the tick; catch-up frames must use ReadFrameNow so lag can't build.
func TestReleaseLoopLiveUnderflowUsesNonBlockingCatchUp(t *testing.T) {
	clock := func() int64 { return time.Now().UnixNano() }
	src := &liveSilence{}
	srv := &timedServer{clock: clock}
	s := runTestSession(src, srv, clock, 50, 300)
	waitFor(t, 5*time.Second, func() bool { return len(srv.snapshot()) >= 100 }, "100 releases")
	s.halt()

	rel := srv.snapshot()
	minLead := int64(50)*1_000_000 - 3*stream.FrameNanos
	for _, r := range rel[len(rel)-10:] {
		if lead := r.pts - r.rel; lead < minLead {
			t.Fatalf("live underflow accumulated lag: lead %v", time.Duration(lead))
		}
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.now == 0 {
		t.Fatal("catch-up never used ReadFrameNow")
	}
}

package spotify

import (
	"sync"
	"testing"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

type fakeEngine struct {
	mu        sync.Mutex
	plays     []string
	stops     int
	refresh   int
	follows   []id.ID
	unfollows int
	ops       []string // ordered log of "play:<uri>" / "stop" (actual stream starts/stops)
	running   string   // uri of the running session ("" idle) — Ensure is a no-op on it
}

// Play always starts a new stream (a new generation in the real engine).
func (f *fakeEngine) Play(uri string) error {
	f.mu.Lock()
	f.plays = append(f.plays, uri)
	f.ops = append(f.ops, "play:"+uri)
	f.running = uri
	f.mu.Unlock()
	return nil
}

// Ensure starts a stream only when uri isn't already running.
func (f *fakeEngine) Ensure(uri string) error {
	f.mu.Lock()
	running := f.running == uri
	f.mu.Unlock()
	if running {
		return nil
	}
	return f.Play(uri)
}
func (f *fakeEngine) Stop() error {
	f.mu.Lock()
	f.stops++
	f.ops = append(f.ops, "stop")
	f.running = ""
	f.mu.Unlock()
	return nil
}
func (f *fakeEngine) RefreshPlayback() { f.mu.Lock(); f.refresh++; f.mu.Unlock() }
func (f *fakeEngine) Follow(t id.ID) error {
	f.mu.Lock()
	f.follows = append(f.follows, t)
	f.mu.Unlock()
	return nil
}
func (f *fakeEngine) Unfollow() error { f.mu.Lock(); f.unfollows++; f.mu.Unlock(); return nil }

type fakeCl struct {
	self    id.ID
	snap    contracts.Snapshot
	mu      sync.Mutex
	assigns [][2]id.ID
}

func (f *fakeCl) Self() id.ID                  { return f.self }
func (f *fakeCl) Snapshot() contracts.Snapshot { return f.snap }
func (f *fakeCl) AssignPlaybackNode(node, target id.ID) bool {
	f.mu.Lock()
	f.assigns = append(f.assigns, [2]id.ID{node, target})
	f.mu.Unlock()
	return true
}

func mkID(n byte) id.ID { var x id.ID; x[15] = n; return x }

func newTestMgr(eng *fakeEngine, cl *fakeCl) *Manager {
	m, _ := newTimedMgr(eng, cl)
	return m
}

// manualTimers replaces the grace timer: armed callbacks run only when fired.
type manualTimers struct {
	pending []*manualTimer
}

type manualTimer struct {
	f         func()
	cancelled bool
}

// fireAll runs every armed, uncancelled timer (the grace period elapsing).
func (mt *manualTimers) fireAll() {
	p := mt.pending
	mt.pending = nil
	for _, t := range p {
		if !t.cancelled {
			t.f()
		}
	}
}

func newTimedMgr(eng *fakeEngine, cl *fakeCl) (*Manager, *manualTimers) {
	m := NewManager("/bin/true", t1Dir, "lr", 0, eng, cl, nil)
	m.started = true
	mt := &manualTimers{}
	m.afterFunc = func(_ time.Duration, f func()) func() {
		t := &manualTimer{f: f}
		mt.pending = append(mt.pending, t)
		return func() { t.cancelled = true }
	}
	return m, mt
}

const t1Dir = "/tmp/ondaire-spotify-test" // unused at the orchestration layer (no real bridges)

// A preset's OnPlay regroups to its players (join wanted, unjoin others) and
// plays its endpoint URI; the default endpoint plays without regrouping.
func TestOnPlayPresetRegroupsAndPlays(t *testing.T) {
	self, p1, p2, p3 := mkID(1), mkID(2), mkID(3), mkID(4)
	cl := &fakeCl{self: self, snap: contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: p1, PlaybackNode: true},
		{ID: p2, PlaybackNode: true},
		{ID: p3, PlaybackNode: true, Following: self}, // currently in our group, not wanted
	}}}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges["kitchen"] = &managed{ep: contracts.SpotifyEndpoint{ID: "kitchen", Players: []id.ID{p1, p2}}}

	m.onPlay("kitchen")

	if len(eng.plays) != 1 || eng.plays[0] != "spotify:kitchen" {
		t.Fatalf("plays=%v, want [spotify:kitchen]", eng.plays)
	}
	want := map[id.ID]id.ID{p1: self, p2: self, p3: id.ID{}} // p3 unjoined (→ Zero)
	got := map[id.ID]id.ID{}
	for _, a := range cl.assigns {
		got[a[0]] = a[1]
	}
	for n, tgt := range want {
		if got[n] != tgt {
			t.Fatalf("assign[%v]=%v, want %v (all=%v)", n, got[n], tgt, cl.assigns)
		}
	}
}

// When the master's own node is a selected player it joins by following itself
// (gossiping node, not a playback node); other playback nodes still assign.
func TestOnPlayIncludesMasterSelf(t *testing.T) {
	self, p1 := mkID(1), mkID(2)
	cl := &fakeCl{self: self, snap: contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: self},                   // gossiping master (NOT a PlaybackNode)
		{ID: p1, PlaybackNode: true}, // non-gossiping speaker
	}}}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges["all"] = &managed{ep: contracts.SpotifyEndpoint{ID: "all", Players: []id.ID{self, p1}}}

	m.onPlay("all")

	if len(eng.follows) != 1 || eng.follows[0] != self {
		t.Fatalf("master self not joined via Follow(self): follows=%v", eng.follows)
	}
	found := false
	for _, a := range cl.assigns {
		if a == [2]id.ID{p1, self} {
			found = true
		}
	}
	if !found {
		t.Fatalf("playback node p1 not assigned to self: %v", cl.assigns)
	}
}

// When the master is NOT a selected player but currently follows itself, it
// unfollows (leaves its own group); a crosswise follow is left alone.
func TestOnPlayMasterSelfUnfollowsWhenNotWanted(t *testing.T) {
	self, p1 := mkID(1), mkID(2)
	cl := &fakeCl{self: self, snap: contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: self, Following: self}, // currently in its own group
		{ID: p1, PlaybackNode: true},
	}}}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges["x"] = &managed{ep: contracts.SpotifyEndpoint{ID: "x", Players: []id.ID{p1}}}

	m.onPlay("x")
	if eng.unfollows != 1 {
		t.Fatalf("master should unfollow when not a wanted player, unfollows=%d", eng.unfollows)
	}
}

func TestOnPlayDefaultNoRegroup(t *testing.T) {
	cl := &fakeCl{self: mkID(1)}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges[""] = &managed{}

	m.onPlay("")
	if len(eng.plays) != 1 || eng.plays[0] != "spotify:" {
		t.Fatalf("plays=%v, want [spotify:]", eng.plays)
	}
	if len(cl.assigns) != 0 {
		t.Fatalf("default endpoint must not regroup, got %v", cl.assigns)
	}
}

// Switching A→B is a clean handoff: stop the running stream, regroup, then start
// the new one — in that order. A later stale OnStop from the deselected A must NOT
// stop B.
func TestSwitchEndpointCleanHandoff(t *testing.T) {
	self, p := mkID(1), mkID(2)
	cl := &fakeCl{self: self, snap: contracts.Snapshot{Nodes: []contracts.NodeView{{ID: p, PlaybackNode: true}}}}
	eng := &fakeEngine{}
	m, mt := newTimedMgr(eng, cl)
	m.bridges["a"] = &managed{ep: contracts.SpotifyEndpoint{ID: "a", Players: []id.ID{p}}}
	m.bridges["b"] = &managed{ep: contracts.SpotifyEndpoint{ID: "b", Players: []id.ID{p}}}

	m.onPlay("a") // nothing active → just play a
	m.onPlay("b") // switch: stop a, regroup, play b

	// Order: play a, then on switch stop BEFORE play b.
	want := []string{"play:spotify:a", "stop", "play:spotify:b"}
	if got := eng.ops; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("handoff order = %v, want %v", got, want)
	}

	m.onStop("a") // stale stop from the deselected device → ignored
	if eng.stops != 1 {
		t.Fatalf("stale onStop stopped the active endpoint: stops=%d, want 1", eng.stops)
	}
	m.onStop("b") // active → stop once the grace period elapses
	if eng.stops != 1 {
		t.Fatalf("active onStop stopped before the grace period: stops=%d", eng.stops)
	}
	mt.fireAll()
	if eng.stops != 2 {
		t.Fatalf("active onStop did not stop: stops=%d, want 2", eng.stops)
	}
}

// Only the active endpoint's metadata events refresh playback.
func TestOnMetadataActiveOnly(t *testing.T) {
	cl := &fakeCl{self: mkID(1)}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges["a"] = &managed{ep: contracts.SpotifyEndpoint{ID: "a"}}
	m.bridges["b"] = &managed{ep: contracts.SpotifyEndpoint{ID: "b"}}

	m.onPlay("a")
	m.onMetadata("b") // not active → ignored
	m.onMetadata("a") // active → refresh
	if eng.refresh != 1 {
		t.Fatalf("refresh=%d, want 1", eng.refresh)
	}
}

func TestDeviceName(t *testing.T) {
	m := &Manager{nodeName: "lr"}
	if got := m.deviceName("", ""); got != "ondaire lr" {
		t.Fatalf("default device = %q", got)
	}
	if got := m.deviceName("kitchen", "Kitchen"); got != "ondaire lr: Kitchen" {
		t.Fatalf("preset device = %q", got)
	}
}

// go-librespot emits "playing" on every track change. A repeat for the endpoint
// that is already streaming must keep the stream (no new Play, no Stop, no
// regroup) and only refresh the now-playing record.
func TestTrackChangeKeepsStream(t *testing.T) {
	self, p := mkID(1), mkID(2)
	cl := &fakeCl{self: self, snap: contracts.Snapshot{Nodes: []contracts.NodeView{{ID: p, PlaybackNode: true}}}}
	eng := &fakeEngine{}
	m := newTestMgr(eng, cl)
	m.bridges["k"] = &managed{ep: contracts.SpotifyEndpoint{ID: "k", Players: []id.ID{p}}}
	m.bridges[""] = &managed{}

	m.onPlay("k")
	assigns := len(cl.assigns)
	for i := 0; i < 5; i++ {
		m.onPlay("k") // next track
	}
	if len(eng.plays) != 1 || eng.stops != 0 {
		t.Fatalf("track changes restarted the stream: ops=%v", eng.ops)
	}
	if len(cl.assigns) != assigns {
		t.Fatalf("track change regrouped: %d → %d assigns", assigns, len(cl.assigns))
	}
	if eng.refresh != 5 {
		t.Fatalf("refresh=%d, want 5 (one per track change)", eng.refresh)
	}

	// Same for the default endpoint.
	eng2 := &fakeEngine{}
	m2 := newTestMgr(eng2, &fakeCl{self: self})
	m2.bridges[""] = &managed{}
	m2.onPlay("")
	m2.onPlay("")
	m2.onPlay("")
	if len(eng2.plays) != 1 {
		t.Fatalf("default endpoint restarted per track: ops=%v", eng2.ops)
	}
}

// If something else ended the session while the endpoint stayed active, the next
// "playing" restarts it (Ensure, not a blind no-op).
func TestTrackChangeRestartsIfSessionGone(t *testing.T) {
	eng := &fakeEngine{}
	m := newTestMgr(eng, &fakeCl{self: mkID(1)})
	m.bridges[""] = &managed{}
	m.onPlay("")
	eng.running = "" // engine session ended out from under the manager
	m.onPlay("")
	if len(eng.plays) != 2 {
		t.Fatalf("plays=%v, want a restart", eng.plays)
	}
}

// A stop/play blip within the grace period keeps the stream.
func TestStopThenPlayWithinGraceKeepsStream(t *testing.T) {
	eng := &fakeEngine{}
	m, mt := newTimedMgr(eng, &fakeCl{self: mkID(1)})
	m.bridges[""] = &managed{}

	m.onPlay("")
	m.onStop("") // e.g. paused around a skip
	m.onPlay("") // resumed within grace
	mt.fireAll() // the cancelled timer must not stop anything
	if eng.stops != 0 || len(eng.plays) != 1 {
		t.Fatalf("blip restarted the stream: ops=%v", eng.ops)
	}
}

// A real pause stops the stream once the grace period elapses; a resume after
// that starts a fresh stream.
func TestPauseStopsAfterGrace(t *testing.T) {
	eng := &fakeEngine{}
	m, mt := newTimedMgr(eng, &fakeCl{self: mkID(1)})
	m.bridges[""] = &managed{}

	m.onPlay("")
	m.onStop("")
	m.onStop("") // repeated stop events arm only one timer
	if eng.stops != 0 {
		t.Fatalf("stopped before grace elapsed")
	}
	if len(mt.pending) != 1 {
		t.Fatalf("armed %d timers, want 1", len(mt.pending))
	}
	mt.fireAll()
	if eng.stops != 1 {
		t.Fatalf("stops=%d after grace, want 1", eng.stops)
	}
	m.onPlay("")
	if len(eng.plays) != 2 {
		t.Fatalf("resume after grace should start a new stream: ops=%v", eng.ops)
	}
}

// The user's own action (Deactivate on source switch / Stop) during the grace
// period cancels the pending stop — it must not stop the source just selected.
func TestDeactivateCancelsGraceStop(t *testing.T) {
	eng := &fakeEngine{}
	m, mt := newTimedMgr(eng, &fakeCl{self: mkID(1)})
	// A real bridge is needed only for Deactivate's player command; point it at a
	// closed port so the command fails fast (logged at debug, ignored).
	m.bridges[""] = &managed{bridge: &Bridge{cfg: Config{APIPort: 1}}}

	m.onPlay("")
	m.onStop("")
	m.Deactivate(false)
	mt.fireAll()
	if eng.stops != 0 {
		t.Fatalf("grace stop fired after Deactivate: stops=%d", eng.stops)
	}
}

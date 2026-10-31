package group

import (
	"errors"
	"testing"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/dl"
	"ondaire/internal/id"
)

// waitFor polls cond up to d, failing the test on timeout.
func waitFor(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

// New model: a node ALWAYS masters its own group, so it can Play its own group
// even while its player follows another master's group (crosswise).
func TestPlayOwnGroupWhilePlayerElsewhere(t *testing.T) {
	master, self := idN(1), idN(2)
	r := newRig(self, 5, false)
	r.cl.setSnap(masterSnap(master, defaultSettings(), self))
	if err := r.e.Play("song.wav"); err != nil {
		t.Fatalf("Play own group should succeed, got %v", err)
	}
	defer r.e.Close()
	r.e.mu.Lock()
	sess := r.e.sess
	r.e.mu.Unlock()
	if sess == nil || sess.groupID != self {
		t.Fatalf("Play should source the node's OWN group (self); sess=%+v", sess)
	}
}

func TestPlayRejectsBadURI(t *testing.T) {
	self := idN(1)
	r := newRig(self, 5, false)
	r.cl.setSnap(soloSnap(self))
	r.med.err = errors.New("bad uri")
	if err := r.e.Play("garbage"); err == nil {
		t.Fatal("want error")
	}
	if _, ok := r.cl.lastPlayback(); ok {
		t.Fatal("no playback status expected on open failure")
	}
	if r.e.gen != 0 {
		t.Fatalf("gen = %d, want 0 (not consumed)", r.e.gen)
	}
}

func TestPlayDowngradesOpusWithoutCap(t *testing.T) {
	self, follower := idN(1), idN(2)
	r := newRig(self, 5, false)
	// group codec opus; follower lacks opus capability → DOWNGRADE to pcm (not
	// rejected): opus is the default, pcm is the universal fallback.
	s := masterSnap(self, contracts.GroupSettings{Codec: "opus", Transport: "udp", BufferMs: 150}, follower)
	r.cl.setSnap(s)
	if err := r.e.Play("song.wav"); err != nil {
		t.Fatalf("Play should succeed (downgrade), got %v", err)
	}
	defer r.e.Close()
	pc, ok := r.cl.lastPlayback()
	if !ok {
		t.Fatal("no playback status written")
	}
	if pc.pb.Codec != "pcm" {
		t.Fatalf("codec = %q, want pcm (downgraded)", pc.pb.Codec)
	}
}

func TestPlayWritesPlayingStatus(t *testing.T) {
	self := idN(1)
	r := newRig(self, 3, false)
	r.cl.setSnap(soloSnap(self))
	r.srv.stats = contracts.SourceStats{Clients: 1, Connects: 1}
	if err := r.e.Play("song.wav"); err != nil {
		t.Fatalf("Play: %v", err)
	}
	defer r.e.Close()

	pc, ok := r.cl.lastPlayback()
	if !ok {
		t.Fatal("no playback status written")
	}
	if pc.pb.State != "playing" || pc.pb.URI != "song.wav" {
		t.Fatalf("playback = %+v", pc.pb)
	}
	if pc.pb.Codec != "pcm" || pc.pb.Transport != "udp" {
		t.Fatalf("codec/transport = %s/%s", pc.pb.Codec, pc.pb.Transport)
	}
	if pc.pb.Source.Connects != 1 {
		t.Fatalf("Source stats not carried: %+v", pc.pb.Source)
	}
}

func TestPlayBumpsGeneration(t *testing.T) {
	self := idN(1)
	r := newRig(self, 100, true) // live so it doesn't EOF
	r.cl.setSnap(soloSnap(self))
	if err := r.e.Play("input:"); err != nil {
		t.Fatalf("Play 1: %v", err)
	}
	gen1 := r.e.gen
	// Replace with a second play.
	r.med.src = &fakeSource{live: true}
	if err := r.e.Play("input:"); err != nil {
		t.Fatalf("Play 2: %v", err)
	}
	defer r.e.Close()
	if r.e.gen != gen1+1 {
		t.Fatalf("gen = %d, want %d", r.e.gen, gen1+1)
	}
	st, _ := r.srv.lastStart()
	if st.gen != gen1+1 {
		t.Fatalf("StartSession gen = %d, want %d", st.gen, gen1+1)
	}
}

func TestPlayReplacesRunningSession(t *testing.T) {
	self := idN(1)
	r := newRig(self, 100, true)
	r.cl.setSnap(soloSnap(self))
	if err := r.e.Play("input:"); err != nil {
		t.Fatalf("Play 1: %v", err)
	}
	first := r.med.src
	r.med.src = &fakeSource{live: true}
	if err := r.e.Play("input:"); err != nil {
		t.Fatalf("Play 2: %v", err)
	}
	defer r.e.Close()
	// The first source must have been Closed by the replace.
	waitFor(t, time.Second, func() bool {
		first.mu.Lock()
		defer first.mu.Unlock()
		return first.closed
	}, "first source closed")
	if r.srv.stopCount() < 1 {
		t.Fatal("StopSession not called on replace")
	}
}

func TestPlayOpusEncodes(t *testing.T) {
	self := idN(1)
	r := newRig(self, 4, false)
	// self caps include opus; solo group set to opus.
	r.e.p.Caps = contracts.Capabilities{Codecs: []string{"pcm", "opus"}}
	n := node(self, id.Zero, true)
	n.Capabilities.Codecs = []string{"pcm", "opus"}
	g := contracts.GroupView{
		ID:       id.XOR(self),
		Master:   self,
		Members:  []id.ID{self},
		Settings: contracts.GroupSettings{Codec: "opus", Transport: "udp", BufferMs: 150},
	}
	r.cl.setSnap(contracts.Snapshot{Nodes: []contracts.NodeView{n}, Groups: []contracts.GroupView{g}})

	if err := r.e.Play("song.wav"); err != nil {
		t.Fatalf("Play: %v", err)
	}
	waitFor(t, time.Second, func() bool {
		return len(r.srv.snapshotReleases()) >= 1
	}, "first release")
	r.e.Close()
	// Encoder used → released payloads are the (short) opus packets, not 3840 B.
	rel := r.srv.snapshotReleases()
	if len(rel[0].payload) != 8 {
		t.Fatalf("payload len = %d, want 8 (fake opus packet)", len(rel[0].payload))
	}
}

// TestRenegotiateDowngradesMidSession: an opus session whose member loses the
// opus cap mid-session (operator disabled it) is auto-downgraded to pcm by the
// master's reconcile, bumping gen and rewriting the playback record (D33).
func TestRenegotiateDowngradesMidSession(t *testing.T) {
	self := idN(1)
	member := idN(2)
	r := newRig(self, 1000, true) // live source: never EOFs during the test
	r.e.p.Caps = contracts.Capabilities{Codecs: []string{"pcm", "opus"}}

	// 2-node group, both opus-capable, settings=opus.
	mn := node(self, id.Zero, true)
	mn.Capabilities.Codecs = []string{"pcm", "opus"}
	fn := node(member, self, true)
	fn.Capabilities.Codecs = []string{"pcm", "opus"}
	g := contracts.GroupView{
		ID:       self,
		Master:   self,
		Members:  []id.ID{self, member},
		Settings: contracts.GroupSettings{Codec: "opus", Transport: "udp", BufferMs: 150},
		Playback: contracts.Playback{State: "playing"},
	}
	r.cl.setSnap(contracts.Snapshot{Nodes: []contracts.NodeView{mn, fn}, Groups: []contracts.GroupView{g}})

	if err := r.e.Play("song.wav"); err != nil {
		t.Fatalf("Play: %v", err)
	}
	if pc, ok := r.cl.lastPlayback(); !ok || pc.pb.Codec != "opus" {
		t.Fatalf("initial playback codec = %v, want opus", pc.pb.Codec)
	}
	genBefore := r.e.gen

	// Member disables opus → its effective caps drop opus. Reconcile must
	// renegotiate the live session to pcm.
	fn.Capabilities.Codecs = []string{"pcm"}
	g.Settings.Codec = "opus" // settings still want opus; membership can't do it
	r.cl.setSnap(contracts.Snapshot{Nodes: []contracts.NodeView{mn, fn}, Groups: []contracts.GroupView{g}})

	r.e.reconcile()

	if r.e.gen == genBefore {
		t.Fatalf("gen not bumped on renegotiation (%d)", r.e.gen)
	}
	pc, ok := r.cl.lastPlayback()
	if !ok || pc.pb.Codec != "pcm" {
		t.Fatalf("playback codec after renegotiation = %v, want pcm", pc.pb.Codec)
	}
	r.e.Close()
}

func TestPlayOpusUnavailableRejected(t *testing.T) {
	self := idN(1)
	r := newRig(self, 4, false)
	r.e.p.Caps = contracts.Capabilities{Codecs: []string{"pcm", "opus"}}
	r.op.err = dl.ErrUnavailable
	n := node(self, id.Zero, true)
	n.Capabilities.Codecs = []string{"pcm", "opus"}
	g := contracts.GroupView{
		ID:       id.XOR(self),
		Master:   self,
		Members:  []id.ID{self},
		Settings: contracts.GroupSettings{Codec: "opus", Transport: "udp", BufferMs: 150},
	}
	r.cl.setSnap(contracts.Snapshot{Nodes: []contracts.NodeView{n}, Groups: []contracts.GroupView{g}})

	if err := r.e.Play("song.wav"); !errors.Is(err, ErrNoOpus) {
		t.Fatalf("err = %v, want ErrNoOpus", err)
	}
	if r.e.gen != 0 {
		t.Fatal("gen consumed despite opus unavailable")
	}
	// underlying source must be closed.
	waitFor(t, time.Second, func() bool {
		r.med.src.mu.Lock()
		defer r.med.src.mu.Unlock()
		return r.med.src.closed
	}, "source closed")
}

func TestEnsureKeepsRunningSession(t *testing.T) {
	self := idN(1)
	r := newRig(self, 0, true)
	r.cl.setSnap(soloSnap(self))
	defer r.e.Close()

	// idle → starts
	if err := r.e.Ensure("spotify:"); err != nil {
		t.Fatalf("Ensure idle: %v", err)
	}
	if got := r.srv.startCount(); got != 1 {
		t.Fatalf("starts after idle Ensure = %d, want 1", got)
	}
	// same uri running → no new generation
	if err := r.e.Ensure("spotify:"); err != nil {
		t.Fatalf("Ensure running: %v", err)
	}
	if got := r.srv.startCount(); got != 1 {
		t.Fatalf("Ensure on the running uri restarted the session (starts=%d)", got)
	}
	// paused → restarts (same as Play today)
	if err := r.e.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := r.e.Ensure("spotify:"); err != nil {
		t.Fatalf("Ensure paused: %v", err)
	}
	if got := r.srv.startCount(); got != 2 {
		t.Fatalf("starts after Ensure on paused = %d, want 2", got)
	}
	// different uri → replaces
	if err := r.e.Ensure("spotify:other"); err != nil {
		t.Fatalf("Ensure other: %v", err)
	}
	if got := r.srv.startCount(); got != 3 {
		t.Fatalf("starts after Ensure other uri = %d, want 3", got)
	}
	// Play keeps always-replace semantics
	if err := r.e.Play("spotify:other"); err != nil {
		t.Fatalf("Play: %v", err)
	}
	if got := r.srv.startCount(); got != 4 {
		t.Fatalf("Play on the running uri did not replace (starts=%d)", got)
	}
}

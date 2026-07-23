package alarm

import (
	"context"
	"log/slog"
	"math/rand"
	"sort"
	"strings"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

// Cluster is the subset of the cluster store the scheduler reads and writes. The
// concrete *cluster.Cluster satisfies it.
type Cluster interface {
	Self() id.ID
	Snapshot() contracts.Snapshot
	// SetVolume sets THIS node's playback gain (the room master's own speaker).
	SetVolume(v float64)
	// AssignPlaybackNode joins a non-gossiping playback node to a group (D59).
	AssignPlaybackNode(node, target id.ID) bool
	// PatchPlaybackNode sets a playback node's volume master-side (D59); the
	// control driver pushes it live.
	PatchPlaybackNode(node id.ID, name *string, volume *float64, delayMs *int, following *id.ID, channel *string) bool
	// DeleteAlarm soft-deletes an alarm cluster-wide (used to retire a one-off
	// after it fires).
	DeleteAlarm(aid id.ID)
}

// Player is the subset of the group engine the scheduler drives. An alarm fires
// only on the node that masters its target room, so these always act on this
// node's own group.
type Player interface {
	Play(uri string) error
	Enqueue(uris []string) error
	Stop() error
}

// Params configures a Scheduler.
type Params struct {
	Cluster Cluster
	Player  Player
	// MediaFiles returns every local media file path (media-root-relative) on this
	// node, used to expand a "playlist" alarm's folder into file: URIs. nil ⇒ no
	// playlist support (stream alarms still work).
	MediaFiles func() []string
	Now        func() time.Time // wall clock; defaults to time.Now
	Interval   time.Duration    // tick cadence; defaults to 20s
	Log        *slog.Logger
}

// Scheduler evaluates the replicated alarm set once per tick and fires the alarms
// whose target room this node masters. It is soft-state: every node runs one, but
// an alarm keyed to room R fires only on node R (group id == master id, D44), so
// each alarm fires exactly once cluster-wide.
type Scheduler struct {
	p     Params
	rng   *rand.Rand
	fired map[string]int64 // alarm id → unix-minute it last fired (dedup within a minute)
	done  chan struct{}
}

// New builds a Scheduler. Run must be called to start evaluating.
func New(p Params) *Scheduler {
	if p.Now == nil {
		p.Now = time.Now
	}
	if p.Interval <= 0 {
		p.Interval = 20 * time.Second
	}
	if p.Log == nil {
		p.Log = slog.Default()
	}
	// Seed from the wall clock; alarm shuffle needs variety, not cryptographic
	// randomness. Deterministic seeding is fine — each fire re-shuffles.
	seed := p.Now().UnixNano()
	return &Scheduler{
		p:     p,
		rng:   rand.New(rand.NewSource(seed)),
		fired: map[string]int64{},
		done:  make(chan struct{}),
	}
}

// Run evaluates alarms every Interval until ctx is cancelled or Close is called.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(s.p.Interval)
	defer t.Stop()
	s.tick() // initial pass, so an alarm due right at startup is not missed
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case <-t.C:
			s.tick()
		}
	}
}

// Close stops the Run loop.
func (s *Scheduler) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

// tick evaluates the alarm set once against the current wall-clock minute.
func (s *Scheduler) tick() {
	now := s.p.Now()
	minUnix := now.Unix() - int64(now.Second())
	self := s.p.Cluster.Self()
	snap := s.p.Cluster.Snapshot()

	for _, a := range snap.Alarms {
		if a.Room != self || !a.Enabled {
			continue
		}
		if !DueAt(a.AlarmSpec, now) {
			continue
		}
		if s.fired[a.ID] == minUnix {
			continue // already fired this minute
		}
		s.fired[a.ID] = minUnix
		s.fire(snap, a, now)
	}
	s.pruneFired(minUnix)
}

// pruneFired drops dedup entries older than two minutes so the map stays bounded.
func (s *Scheduler) pruneFired(minUnix int64) {
	for aid, m := range s.fired {
		if m < minUnix-120 {
			delete(s.fired, aid)
		}
	}
}

// fire applies the alarm: join speakers, set volume, then play. Each step logs and
// continues on failure so a partial success (e.g. one unreachable speaker) still
// starts playback. Afterwards, if the alarm has no further execution (a one-off
// pinned to a now-past date), it deletes itself.
func (s *Scheduler) fire(snap contracts.Snapshot, a contracts.AlarmView, now time.Time) {
	s.p.Log.Info("alarm firing", "id", a.ID, "room", a.Room.String(), "label", a.Label, "media", a.Media.Kind)
	if a.Speakers.Mode == "set" {
		s.joinSpeakers(snap, a)
	}
	if a.Volume.Mode == "set" {
		s.applyVolume(snap, a)
	}
	if err := s.play(a); err != nil {
		s.p.Log.Warn("alarm playback failed", "id", a.ID, "err", err)
	}
	// No future occurrence (a one-off whose only date has now passed) ⇒ retire it.
	if NextExecution(a.AlarmSpec, now).IsZero() {
		if aid, err := id.Parse(a.ID); err == nil {
			s.p.Log.Info("alarm retired (no next execution)", "id", a.ID)
			s.p.Cluster.DeleteAlarm(aid)
		}
	}
}

// joinSpeakers joins the alarm's speaker set into the room (this node). Playback
// nodes are assigned master-side (D59); the room master itself needs no join, and
// a full gossiping node owns its own membership (can't be grouped remotely) so it
// is logged and skipped.
func (s *Scheduler) joinSpeakers(snap contracts.Snapshot, a contracts.AlarmView) {
	byID := nodesByID(snap)
	for _, n := range a.Speakers.Nodes {
		if n == a.Room {
			continue // the room master already masters its own group
		}
		nv, ok := byID[n]
		if !ok {
			s.p.Log.Warn("alarm speaker unknown", "id", a.ID, "node", n.String())
			continue
		}
		if nv.PlaybackNode {
			s.p.Cluster.AssignPlaybackNode(n, a.Room)
			continue
		}
		s.p.Log.Warn("alarm cannot auto-group full node; skipped", "id", a.ID, "node", n.String())
	}
}

// applyVolume sets the room volume on every reachable member speaker: this node
// via SetVolume, playback nodes via PatchPlaybackNode (driver pushes it live). The
// target set is the room's current members plus any speakers this alarm joins.
func (s *Scheduler) applyVolume(snap contracts.Snapshot, a contracts.AlarmView) {
	level := clampVol(a.Volume.Level)
	byID := nodesByID(snap)
	targets := map[id.ID]bool{a.Room: true}
	for _, g := range snap.Groups {
		if g.ID == a.Room {
			for _, m := range g.Members {
				targets[m] = true
			}
		}
	}
	if a.Speakers.Mode == "set" {
		for _, n := range a.Speakers.Nodes {
			targets[n] = true
		}
	}
	for n := range targets {
		if n == s.p.Cluster.Self() {
			s.p.Cluster.SetVolume(level)
			continue
		}
		nv, ok := byID[n]
		if !ok {
			continue
		}
		if nv.PlaybackNode {
			v := level
			s.p.Cluster.PatchPlaybackNode(n, nil, &v, nil, nil, nil)
		}
	}
}

// play starts the alarm's media on this node's group.
func (s *Scheduler) play(a contracts.AlarmView) error {
	switch a.Media.Kind {
	case "stream":
		if strings.TrimSpace(a.Media.StreamID) == "" {
			s.p.Log.Warn("alarm has no stream selected", "id", a.ID)
			return nil
		}
		return s.p.Player.Play("stream:" + a.Media.StreamID)
	case "playlist":
		uris := s.expandFolder(a.Media.Folder, a.Media.Shuffle)
		if len(uris) == 0 {
			s.p.Log.Warn("alarm playlist folder is empty", "id", a.ID, "folder", a.Media.Folder)
			return nil
		}
		// Stop first so the queue starts fresh from this playlist rather than
		// appending to whatever was playing.
		_ = s.p.Player.Stop()
		return s.p.Player.Enqueue(uris)
	default:
		s.p.Log.Warn("alarm has unknown media kind", "id", a.ID, "kind", a.Media.Kind)
		return nil
	}
}

// expandFolder lists every media file at or beneath folder (media-root-relative),
// sorted by path for a stable order, optionally shuffled, as "file:" URIs.
func (s *Scheduler) expandFolder(folder string, shuffle bool) []string {
	if s.p.MediaFiles == nil {
		return nil
	}
	base := strings.Trim(folder, "/")
	prefix := ""
	if base != "" {
		prefix = base + "/"
	}
	var paths []string
	for _, p := range s.p.MediaFiles() {
		rel := strings.TrimLeft(p, "/")
		if prefix == "" || strings.HasPrefix(rel, prefix) {
			paths = append(paths, rel)
		}
	}
	sort.Strings(paths)
	if shuffle {
		s.rng.Shuffle(len(paths), func(i, j int) { paths[i], paths[j] = paths[j], paths[i] })
	}
	uris := make([]string, len(paths))
	for i, p := range paths {
		uris[i] = "file:" + p
	}
	return uris
}

func nodesByID(snap contracts.Snapshot) map[id.ID]contracts.NodeView {
	m := make(map[id.ID]contracts.NodeView, len(snap.Nodes))
	for _, n := range snap.Nodes {
		m[n.ID] = n
	}
	return m
}

func clampVol(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

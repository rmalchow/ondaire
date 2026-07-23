package alarm

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

type fakeCluster struct {
	self    id.ID
	snap    contracts.Snapshot
	vols    []float64
	assigns [][2]id.ID
	patched []id.ID
	deleted []id.ID
}

func (f *fakeCluster) Self() id.ID                  { return f.self }
func (f *fakeCluster) Snapshot() contracts.Snapshot { return f.snap }
func (f *fakeCluster) SetVolume(v float64)          { f.vols = append(f.vols, v) }
func (f *fakeCluster) AssignPlaybackNode(n, t id.ID) bool {
	f.assigns = append(f.assigns, [2]id.ID{n, t})
	return true
}
func (f *fakeCluster) PatchPlaybackNode(n id.ID, _ *string, _ *float64, _ *int, _ *id.ID, _ *string) bool {
	f.patched = append(f.patched, n)
	return true
}
func (f *fakeCluster) DeleteAlarm(aid id.ID) { f.deleted = append(f.deleted, aid) }

type fakePlayer struct {
	played  []string
	enqueue [][]string
	stops   int
}

func (p *fakePlayer) Play(uri string) error       { p.played = append(p.played, uri); return nil }
func (p *fakePlayer) Enqueue(uris []string) error { p.enqueue = append(p.enqueue, uris); return nil }
func (p *fakePlayer) Stop() error                 { p.stops++; return nil }

func days(idx ...int) [7]bool {
	var d [7]bool
	for _, i := range idx {
		d[i] = true
	}
	return d
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestSchedulerFiresStreamOncePerMinute(t *testing.T) {
	self := id.New()
	fc := &fakeCluster{
		self: self,
		snap: contracts.Snapshot{Alarms: []contracts.AlarmView{{
			ID: "a1",
			AlarmSpec: contracts.AlarmSpec{
				Room: self, Enabled: true, Days: days(5), Hour: 16, Min: 0, // Friday 16:00
				Media:    contracts.AlarmMedia{Kind: "stream", StreamID: "sid"},
				Speakers: contracts.AlarmSpeakers{Mode: "asis"},
				Volume:   contracts.AlarmVolume{Mode: "asis"},
			},
		}}},
	}
	fp := &fakePlayer{}
	now := time.Date(2026, 7, 24, 16, 0, 10, 0, time.UTC) // a Friday
	s := New(Params{Cluster: fc, Player: fp, Now: func() time.Time { return now }, Log: quietLog()})

	s.tick()
	s.tick() // same minute → must not double-fire
	if len(fp.played) != 1 || fp.played[0] != "stream:sid" {
		t.Fatalf("expected one stream:sid play, got %v", fp.played)
	}

	// Advance a minute past the window: still not due, no new fire.
	now = now.Add(2 * time.Minute)
	s.tick()
	if len(fp.played) != 1 {
		t.Fatalf("expected no further fires, got %v", fp.played)
	}
}

func TestSchedulerIgnoresOtherRooms(t *testing.T) {
	self := id.New()
	other := id.New()
	fc := &fakeCluster{
		self: self,
		snap: contracts.Snapshot{Alarms: []contracts.AlarmView{{
			ID: "a1",
			AlarmSpec: contracts.AlarmSpec{
				Room: other, Enabled: true, Days: days(5), Hour: 16, Min: 0,
				Media:    contracts.AlarmMedia{Kind: "stream", StreamID: "sid"},
				Speakers: contracts.AlarmSpeakers{Mode: "asis"},
				Volume:   contracts.AlarmVolume{Mode: "asis"},
			},
		}}},
	}
	fp := &fakePlayer{}
	now := time.Date(2026, 7, 24, 16, 0, 0, 0, time.UTC)
	s := New(Params{Cluster: fc, Player: fp, Now: func() time.Time { return now }, Log: quietLog()})
	s.tick()
	if len(fp.played) != 0 {
		t.Fatalf("must not fire an alarm for another room, got %v", fp.played)
	}
}

func TestSchedulerOneOffFiresThenDeletes(t *testing.T) {
	self := id.New()
	aid := id.New()
	fc := &fakeCluster{
		self: self,
		snap: contracts.Snapshot{Alarms: []contracts.AlarmView{{
			ID: aid.String(),
			AlarmSpec: contracts.AlarmSpec{
				Room: self, Enabled: true, Date: "2026-07-24", Hour: 16, Min: 0, // one-off: date, no days
				Media:    contracts.AlarmMedia{Kind: "stream", StreamID: "sid"},
				Speakers: contracts.AlarmSpeakers{Mode: "asis"},
				Volume:   contracts.AlarmVolume{Mode: "asis"},
			},
		}}},
	}
	fp := &fakePlayer{}
	now := time.Date(2026, 7, 24, 16, 0, 0, 0, time.UTC)
	s := New(Params{Cluster: fc, Player: fp, Now: func() time.Time { return now }, Log: quietLog()})
	s.tick()
	if len(fp.played) != 1 {
		t.Fatalf("expected the one-off to fire once, got %v", fp.played)
	}
	if len(fc.deleted) != 1 || fc.deleted[0] != aid {
		t.Fatalf("expected the one-off to delete itself, got %v", fc.deleted)
	}
}

func TestSchedulerWeeklyIsNotDeleted(t *testing.T) {
	self := id.New()
	fc := &fakeCluster{
		self: self,
		snap: contracts.Snapshot{Alarms: []contracts.AlarmView{{
			ID: id.New().String(),
			AlarmSpec: contracts.AlarmSpec{
				Room: self, Enabled: true, Days: days(5), Hour: 16, Min: 0,
				Media:    contracts.AlarmMedia{Kind: "stream", StreamID: "sid"},
				Speakers: contracts.AlarmSpeakers{Mode: "asis"},
				Volume:   contracts.AlarmVolume{Mode: "asis"},
			},
		}}},
	}
	fp := &fakePlayer{}
	now := time.Date(2026, 7, 24, 16, 0, 0, 0, time.UTC) // Friday
	s := New(Params{Cluster: fc, Player: fp, Now: func() time.Time { return now }, Log: quietLog()})
	s.tick()
	if len(fp.played) != 1 {
		t.Fatalf("expected weekly alarm to fire, got %v", fp.played)
	}
	if len(fc.deleted) != 0 {
		t.Fatalf("weekly alarm must not delete itself, deleted %v", fc.deleted)
	}
}

func TestSchedulerPlaylistExpandsFolder(t *testing.T) {
	self := id.New()
	fc := &fakeCluster{
		self: self,
		snap: contracts.Snapshot{Alarms: []contracts.AlarmView{{
			ID: "a1",
			AlarmSpec: contracts.AlarmSpec{
				Room: self, Enabled: true, Days: days(5), Hour: 16, Min: 0,
				Media:    contracts.AlarmMedia{Kind: "playlist", Folder: "Morning", Shuffle: false},
				Speakers: contracts.AlarmSpeakers{Mode: "asis"},
				Volume:   contracts.AlarmVolume{Mode: "asis"},
			},
		}}},
	}
	fp := &fakePlayer{}
	now := time.Date(2026, 7, 24, 16, 0, 0, 0, time.UTC)
	files := []string{"Other/z.mp3", "Morning/b.mp3", "Morning/a.mp3", "Morning/sub/c.mp3"}
	s := New(Params{
		Cluster:    fc,
		Player:     fp,
		MediaFiles: func() []string { return files },
		Now:        func() time.Time { return now },
		Log:        quietLog(),
	})
	s.tick()
	if fp.stops != 1 {
		t.Fatalf("expected a Stop before a fresh playlist, got %d", fp.stops)
	}
	if len(fp.enqueue) != 1 {
		t.Fatalf("expected one enqueue call, got %v", fp.enqueue)
	}
	want := []string{"file:Morning/a.mp3", "file:Morning/b.mp3", "file:Morning/sub/c.mp3"}
	got := fp.enqueue[0]
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("at %d: expected %q, got %q (full %v)", i, want[i], got[i], got)
		}
	}
}

package group

import (
	"io"
	"sync"
	"sync/atomic"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
	"ondaire/internal/stream"
)

// endReason distinguishes a natural pull-source EOF from an explicit stop.
type endReason int

const (
	endEOF  endReason = iota // natural end of a pull-paced source (§8.6)
	endStop                  // explicit Stop / replace / takeover / master loss
)

// session runs one playback of one URI on the master. Created by Play, owned by
// the Engine (e.sess). Self-contained: one goroutine + a 20 ms ticker.
//
// gen is read/written under the engine mutex (live SetSettings bumps it); the
// run goroutine loads it atomically each tick so a mid-stream gen change applies
// without a data race.
type session struct {
	gen     atomic.Uint32 // current session generation (§8.4); SetSettings may bump
	paused  atomic.Bool   // D39: frozen — run() stops reading/releasing while set
	uri     string
	groupID id.ID
	codec   string
	live    bool // pacing class (§6.1): false = pull (EOF ends), true = live (Stop only)

	src MediaSource
	srv SourceServer
	// enc holds the opus encoder (nil-typed pointer = pcm). Stored atomically so
	// the master can swap it mid-session on a codec renegotiation (D33): the run
	// goroutine loads it each tick. A non-nil *OpusEncoder wraps a live encoder;
	// load returns the interface (possibly nil) to encode with.
	enc atomic.Pointer[encBox]

	startMaster atomic.Int64  // sessionStart in master-clock ns; re-anchored on resume (read each tick)
	anchorSeq   atomic.Uint64 // D39: bumped on resume so run() resets its frame index
	startedUnix int64         // wall-clock unix for positionSec
	pausedSec   float64       // D39: position frozen at pause (positionSec while paused)
	transport   string
	bufferMs    int
	leadMs      int

	stop chan struct{} // closed by halt()
	done chan struct{} // closed when run() exits
	once sync.Once     // guards stop close

	onEnd     func(s *session, reason endReason) // engine callback (clears status on EOF)
	now       func() time.Time
	nowMaster func() int64 // master clock (ns): schedules release + late-frame discard; nil → one frame per tick
}

// encBox wraps an OpusEncoder so it can be stored in an atomic.Pointer (the
// interface itself is not atomically swappable). A nil box (never stored) or a
// box whose enc is nil both mean "pcm, no encode".
type encBox struct{ enc OpusEncoder }

// loadEnc returns the live opus encoder (or nil for pcm).
func (s *session) loadEnc() OpusEncoder {
	if b := s.enc.Load(); b != nil {
		return b.enc
	}
	return nil
}

// setEnc atomically installs (or clears, with enc==nil) the opus encoder and
// returns the previously-installed encoder for the caller to Close (off the run
// goroutine). Called under e.mu (Play install / renegotiation).
func (s *session) setEnc(enc OpusEncoder) (prev OpusEncoder) {
	old := s.enc.Swap(&encBox{enc: enc})
	if old != nil {
		return old.enc
	}
	return nil
}

// run is the release loop (§8.2). Each 20 ms tick it releases every frame that is
// DUE by the master clock (at least one):
//   - read a frame via src.ReadFrame(buf). A live source never EOFs and self-
//     silences on underflow (D30), so nil always means "publish this frame".
//     A pull source returns io.EOF after its last frame → enter drain.
//   - opus: encode the PCM frame; the payload published is the opus packet.
//   - stamp pts = startMaster + idx*FrameNanos and ReleaseFrame; the server
//     stamps seq itself, so idx here is just the local frame index.
//
// Scheduling is by the clock, not by ticks received: time.Ticker drops ticks
// while a read stalls (slow file open, live underflow), and counting ticks would
// leave every later frame permanently closer to its pts — each stall eating the
// speakers' headroom until frames arrive late. Instead, after a stall the loop
// releases the frames it owes (capped per tick), and frames that could no longer
// reach a speaker before pts+bufferMs are read and discarded (never a new gen).
//
// On pull EOF the loop does NOT cut instantly: it keeps ticking (no more reads/
// publishes) until lead+bufferMs has elapsed so the already-released tail plays
// out, then ends EOF (§8.6). Exits on stop (endStop) or drain-complete (endEOF).
func (s *session) run() {
	defer close(s.done)

	tick := time.NewTicker(time.Duration(stream.FrameDuration) * time.Millisecond)
	defer tick.Stop()

	buf := make([]byte, stream.FrameBytes)
	var idx int64
	curAnchor := s.anchorSeq.Load()
	draining := false
	var drainUntil time.Time

	for {
		select {
		case <-s.stop:
			s.onEnd(s, endStop)
			return
		case <-tick.C:
		}

		// D39: while paused the release ticker keeps ticking but reads/releases
		// nothing — the session, gen, and media source stay alive (position
		// frozen). Resume re-anchors startMaster and bumps anchorSeq so the frame
		// index restarts from 0 under the new generation (pts restart with the gen).
		if s.paused.Load() {
			continue
		}
		if a := s.anchorSeq.Load(); a != curAnchor {
			curAnchor = a
			idx = 0
		}

		if draining {
			if !s.now().Before(drainUntil) {
				s.onEnd(s, endEOF)
				return
			}
			continue
		}

		n := s.framesDue(idx)
		for i := int64(0); i < n; i++ {
			// The first frame of a tick may wait briefly for a live source (that
			// wait lets a slightly-late frame be real audio); catch-up frames
			// must not, or each owed frame would cost a full period again.
			var err error
			if nb, ok := s.src.(NonBlockingReader); ok && i > 0 {
				err = nb.ReadFrameNow(buf)
			} else {
				err = s.src.ReadFrame(buf)
			}
			if err == io.EOF {
				// Pull source ended. Drain the already-released lead+buffer tail.
				draining = true
				tail := time.Duration(s.leadMs+s.bufferMs) * time.Millisecond
				drainUntil = s.now().Add(tail)
				break
			}
			if err != nil {
				s.onEnd(s, endStop)
				return
			}

			pts := s.startMaster.Load() + idx*stream.FrameNanos
			idx++
			if s.tooLate(pts) {
				continue // no speaker can play it any more; keep the source on the clock
			}

			payload := buf
			if enc := s.loadEnc(); enc != nil {
				pkt, eerr := enc.Encode(buf)
				if eerr != nil {
					s.onEnd(s, endStop)
					return
				}
				// Copy: Encode aliases the encoder's reused buffer (D33).
				payload = append([]byte(nil), pkt...)
			}
			s.srv.ReleaseFrame(pts, payload)
		}
	}
}

// framesDue returns how many frames to read this tick: the number the master
// clock says are owed (frame idx is due at startMaster − lead + idx·FrameNanos),
// at least one (so pacing never falls below one frame per tick), and at most
// maxBurst (so one huge stall cannot flood the network in a single tick).
func (s *session) framesDue(idx int64) int64 {
	if s.nowMaster == nil {
		return 1
	}
	releaseAnchor := s.startMaster.Load() - int64(s.leadMs)*1_000_000
	elapsed := s.nowMaster() - releaseAnchor
	if elapsed < 0 {
		return 1
	}
	n := elapsed/stream.FrameNanos + 1 - idx
	if n < 1 {
		return 1
	}
	if m := s.maxBurst(); n > m {
		return m
	}
	return n
}

// maxBurst is the per-tick read cap: one headroom's worth (lead + bufferMs) of
// frames, minimum 2.
func (s *session) maxBurst() int64 {
	m := int64(s.leadMs+s.bufferMs) * 1_000_000 / stream.FrameNanos
	if m < 2 {
		m = 2
	}
	return m
}

// tooLate reports whether a frame with this pts can no longer reach any speaker
// in time: speakers play pts at pts+bufferMs and drop anything later, so with a
// one-frame network margin it is dead once pts+bufferMs < now+FrameNanos.
func (s *session) tooLate(pts int64) bool {
	if s.nowMaster == nil {
		return false
	}
	return pts+int64(s.bufferMs)*1_000_000 < s.nowMaster()+stream.FrameNanos
}

// halt closes stop once and waits for done. MUST be called without e.mu held
// (the run goroutine's onEnd re-takes e.mu).
func (s *session) halt() {
	s.once.Do(func() { close(s.stop) })
	<-s.done
}

// closeSrc releases the media source + encoder after the run goroutine exits.
func (s *session) closeSrc() {
	if s.src != nil {
		_ = s.src.Close()
	}
	if enc := s.loadEnc(); enc != nil {
		_ = enc.Close()
	}
}

// playbackRecord assembles the replicated playback record for this session.
// While paused (D39) the state is "paused" and the position is frozen at the
// pause point (pausedSec); otherwise it tracks wall-clock elapsed since start.
func (s *session) playbackRecord(now time.Time, st contracts.SourceStats) contracts.Playback {
	state := "playing"
	pos := float64(now.Unix() - s.startedUnix)
	if pos < 0 {
		pos = 0
	}
	if s.paused.Load() {
		state = "paused"
		pos = s.pausedSec
	}
	rec := contracts.Playback{
		State:       state,
		URI:         s.uri,
		StartedUnix: s.startedUnix,
		PositionSec: pos,
		Codec:       s.codec,
		Transport:   s.transport,
		Source:      st,
	}
	// A queue source drives the now-playing URI/metadata/position from its CURRENT
	// item and carries the upcoming tracks (the file-source queue). While paused
	// the frozen pausedSec is kept; otherwise the per-track position wins.
	if qp, ok := s.src.(QueueProgress); ok {
		uri, meta, posSec, upcoming := qp.Now()
		if uri != "" {
			rec.URI = uri
		}
		rec.Metadata = meta
		rec.QueueLen = len(upcoming)
		rec.QueueRev = qp.QueueRev()
		rec.Seekable = true // file queue: decoded sources seek (POST /seek)
		if !s.paused.Load() {
			rec.PositionSec = posSec
		}
		return rec
	}
	// A source with an authoritative position (Spotify) overrides the wall-clock
	// guess: the phone seeks/replays out from under the master, so now-startedUnix
	// drifts. The source reports go-librespot's real position (and freezes it while
	// paused); the UI clock snaps to the discontinuity. Until one arrives (ok=false)
	// the wall-clock value stands.
	if ps, ok := s.src.(PositionSource); ok {
		if sec, has := ps.Position(); has {
			rec.PositionSec = sec
		}
	}
	// Fold in the source's now-playing metadata, if it has any (D57 channel).
	if ms, ok := s.src.(MetadataSource); ok {
		if md, has := ms.Metadata(); has {
			rec.Metadata = &md
		}
	}
	return rec
}

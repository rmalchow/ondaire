package group

import (
	"io"
	"sync"

	"ondaire/internal/contracts"
	"ondaire/internal/stream"
)

// queueSource plays an ordered list of media URIs as ONE continuous session
// (gapless): when the current item ends it swaps in the next one and keeps
// returning frames — so the session generation never changes, members never
// re-subscribe, and the source server streams without a break. The outer io.EOF
// (which ends the session, §8.6) is returned only when the queue is exhausted.
//
// Opening a file (header, decoder, resampler) can take hundreds of ms on slow
// storage, so it never happens on the release goroutine: a preparer opens the
// NEXT item (items[cur+1]) ahead of time, off-lock, and ReadFrame swaps the
// prepared source in when it is needed. Every move to another track — end of
// track, Next, PlayNow, PlayUpcoming — is the same operation: place the target at
// cur+1 and set switchPending. While the target is still opening the current
// track keeps playing (skip) or silence is returned (the current track already
// ended); ReadFrame never waits.
//
// It is the source for FILE-source playback (the queue is a file-source concept);
// http/input/spotify still play as single, non-queued sources.
//
// Concurrency: ReadFrame runs on the engine's release goroutine; the mutators
// (Append/PlayNow/Next/RemoveUpcoming) and Now() are called from API + heartbeat
// goroutines; the preparer runs on its own goroutine (or inline, see spawn). All
// state is guarded by mu; open is always called WITHOUT mu. onChange (the
// track-boundary re-publish hook) is invoked WITHOUT mu held so the engine's
// re-publish — which calls back into Now() — cannot self-deadlock.
type queueSource struct {
	mu    sync.Mutex
	items []contracts.QueueItem // full playlist: played history, current, upcoming
	cur   int                   // index of the current item; -1 before prime
	inner MediaSource           // open source for items[cur], or nil (ended / not yet open)

	switchPending bool // move to items[cur+1] as soon as it is prepared

	// Preparer state: at most one open in flight, at most one prepared source.
	prep     MediaSource  // opened source for prepURI (nil when none / failed)
	prepURI  string       // URI prep (or prepErr) belongs to; "" when nothing prepared
	prepErr  error        // the open of prepURI failed
	busyURI  string       // URI being opened right now; "" when idle
	closed   bool         // Close ran: the preparer discards its result
	spawn    func(func()) // runs a preparation; nil → inline (deterministic, tests)
	prepWait sync.WaitGroup

	framesInCur int64 // frames emitted from the current item (per-track position)
	rev         int64 // monotonic change counter (bumped on any queue mutation / track advance)

	open     func(uri string) (MediaSource, error)
	onChange func() // engine hook: re-publish the replicated record on a track change
}

// newQueueSource builds a queue source seeded with items (at least one). open is
// the per-item source factory; onChange is fired (off-lock) whenever the playing
// track changes so the engine can re-publish promptly. Preparation runs inline
// until async() is called (the engine does; unit tests stay synchronous).
func newQueueSource(items []contracts.QueueItem, open func(string) (MediaSource, error), onChange func()) *queueSource {
	return &queueSource{
		items:    cloneItems(items),
		cur:      -1,
		open:     open,
		onChange: onChange,
	}
}

// async makes the preparer run on its own goroutine so a slow open never blocks
// the caller (the release loop, or an API request holding the engine lock).
func (q *queueSource) async() *queueSource {
	q.spawn = func(f func()) { go f() }
	return q
}

// prime eagerly opens the first item so a bad first file surfaces as an error at
// Play time (rather than silently EOF-ing), then starts preparing the second.
// items must be non-empty.
func (q *queueSource) prime() error {
	src, err := q.open(q.items[0].URI)
	if err != nil {
		return err
	}
	q.mu.Lock()
	q.cur = 0
	q.inner = src
	q.framesInCur = 0
	q.mu.Unlock()
	q.kick()
	return nil
}

// ReadFrame fills dst with the next canonical frame. It returns io.EOF only when
// the queue is exhausted; it never blocks on opening a file.
func (q *queueSource) ReadFrame(dst []byte) error {
	q.mu.Lock()
	changed := false
	for {
		if q.switchPending || q.inner == nil {
			if q.cur+1 >= len(q.items) {
				q.closeInnerLocked()
				q.mu.Unlock()
				return io.EOF // queue exhausted
			}
			next := q.items[q.cur+1].URI
			if q.prepURI == next && q.prepErr != nil {
				// Unplayable (deleted/corrupt): drop it and try the one after.
				q.items = append(q.items[:q.cur+1], q.items[q.cur+2:]...)
				q.clearPrepLocked()
				q.rev++
				q.switchPending = true
				continue
			}
			if q.prepURI == next && q.prep != nil {
				q.closeInnerLocked()
				q.inner = q.prep
				q.prep, q.prepURI = nil, ""
				q.cur++
				q.switchPending = false
				q.framesInCur = 0
				q.rev++ // track advanced: the upcoming list shifted
				changed = true
			} else {
				q.switchPending = true // target still opening
			}
		}

		if q.inner == nil {
			// Current track ended and the next one isn't open yet: hold the
			// stream with silence rather than stall the release loop.
			q.mu.Unlock()
			q.kick()
			fillSilence(dst)
			return nil
		}

		err := q.inner.ReadFrame(dst)
		if err == io.EOF {
			q.closeInnerLocked()
			q.switchPending = true
			continue // swap in the next item (or wait for it)
		}
		if err != nil {
			q.mu.Unlock()
			return err
		}
		q.framesInCur++
		q.mu.Unlock()
		if changed {
			q.kick() // prepare the item after the new current one
			if q.onChange != nil {
				q.onChange()
			}
		}
		return nil
	}
}

// kick starts preparing items[cur+1] when it is neither prepared nor being
// opened and no other open is in flight (the in-flight one re-kicks on finish).
// Must be called WITHOUT mu.
func (q *queueSource) kick() {
	q.mu.Lock()
	if q.closed || q.busyURI != "" || q.cur < 0 || q.cur+1 >= len(q.items) {
		q.mu.Unlock()
		return
	}
	uri := q.items[q.cur+1].URI
	if q.prepURI == uri {
		q.mu.Unlock()
		return // already prepared (or known unplayable)
	}
	q.clearPrepLocked() // stale: the next item changed
	q.busyURI = uri
	q.prepWait.Add(1)
	spawn := q.spawn
	q.mu.Unlock()

	run := func() {
		defer q.prepWait.Done()
		src, err := q.open(uri)
		q.mu.Lock()
		q.busyURI = ""
		if q.closed {
			q.mu.Unlock()
			if src != nil {
				_ = src.Close()
			}
			return
		}
		q.clearPrepLocked()
		q.prepURI, q.prep, q.prepErr = uri, src, err
		q.mu.Unlock()
		q.kick() // the next item may have changed while we were opening
	}
	if spawn == nil {
		run()
		return
	}
	spawn(run)
}

// clearPrepLocked closes and forgets the prepared source. Caller holds mu.
func (q *queueSource) clearPrepLocked() {
	if q.prep != nil {
		_ = q.prep.Close()
	}
	q.prep, q.prepURI, q.prepErr = nil, "", nil
}

func (q *queueSource) closeInnerLocked() {
	if q.inner != nil {
		_ = q.inner.Close()
		q.inner = nil
	}
}

// Live reports pull pacing (a file queue is EOF-terminated, never live).
func (q *queueSource) Live() bool { return false }

// Close releases the open inner source and any prepared one, and waits for an
// in-flight preparation to finish (it closes its own result).
func (q *queueSource) Close() error {
	q.mu.Lock()
	q.closed = true
	q.closeInnerLocked()
	q.clearPrepLocked()
	q.mu.Unlock()
	q.prepWait.Wait()
	return nil
}

// Now reports the currently-playing item (uri + metadata, preferring the live
// inner source's tags), the per-track position in seconds, and a copy of the
// UPCOMING items. Satisfies QueueProgress (consumed by session.playbackRecord).
func (q *queueSource) Now() (uri string, meta *contracts.TrackMetadata, positionSec float64, upcoming []contracts.QueueItem) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cur >= 0 && q.cur < len(q.items) {
		it := q.items[q.cur]
		uri = it.URI
		meta = it.Metadata
		if ms, ok := q.inner.(MetadataSource); ok {
			if md, has := ms.Metadata(); has {
				m := md
				meta = &m
			}
		}
	}
	positionSec = float64(q.framesInCur*stream.FrameNanos) / 1e9
	from := q.cur + 1
	if from < 0 {
		from = 0
	}
	if from < len(q.items) {
		upcoming = cloneItems(q.items[from:])
	}
	return
}

// Metadata satisfies MetadataSource with the current track's tags.
func (q *queueSource) Metadata() (contracts.TrackMetadata, bool) {
	_, meta, _, _ := q.Now()
	if meta == nil {
		return contracts.TrackMetadata{}, false
	}
	return *meta, true
}

// Append adds items to the END of the queue (the [+] button).
func (q *queueSource) Append(items []contracts.QueueItem) {
	q.mu.Lock()
	q.items = append(q.items, cloneItems(items)...)
	q.rev++
	q.mu.Unlock()
	q.kick()
}

// insertNextLocked places item at cur+1 and requests a switch to it. Caller holds mu.
func (q *queueSource) insertNextLocked(item contracts.QueueItem) {
	if q.cur >= len(q.items) {
		q.cur = len(q.items) - 1
	}
	at := q.cur + 1
	q.items = append(q.items, contracts.QueueItem{})
	copy(q.items[at+1:], q.items[at:])
	q.items[at] = item
	q.switchPending = true
	q.rev++
}

// PlayNow plays item now in place of the current track (the old one is dropped,
// NOT requeued) — a gapless front-switch. Upcoming items are preserved. The
// current track keeps playing until item is open.
func (q *queueSource) PlayNow(item contracts.QueueItem) {
	q.mu.Lock()
	q.insertNextLocked(item)
	q.mu.Unlock()
	q.kick()
}

// PlayUpcoming promotes the upcoming item at index (0 == the next track) to play
// now: the current track is dropped (NOT requeued) and the promoted item leaves
// its upcoming slot and plays next — a gapless front-switch once it is open.
// uriGuard, when non-empty, must match the promoted item's URI — a guard against
// index races with concurrent snapshot updates. No-op on a stale index/guard or
// when nothing is currently playing.
func (q *queueSource) PlayUpcoming(index int, uriGuard string) {
	q.mu.Lock()
	if q.cur < 0 || q.cur >= len(q.items) {
		q.mu.Unlock()
		return
	}
	abs := q.cur + 1 + index
	if abs <= q.cur || abs >= len(q.items) {
		q.mu.Unlock()
		return
	}
	if uriGuard != "" && q.items[abs].URI != uriGuard {
		q.mu.Unlock()
		return
	}
	item := q.items[abs]
	q.items = append(q.items[:abs], q.items[abs+1:]...)
	q.insertNextLocked(item)
	q.mu.Unlock()
	q.kick()
}

// Next skips to the next upcoming item (the Next button). When none remain the
// next ReadFrame returns io.EOF and the session ends.
func (q *queueSource) Next() {
	q.mu.Lock()
	q.switchPending = true
	q.rev++
	q.mu.Unlock()
	q.kick()
}

// RemoveUpcoming removes the upcoming item at index (0 == the next track). uriGuard,
// when non-empty, must match that item's URI — a guard against index races with
// concurrent snapshot updates. No-op on a stale index/guard.
func (q *queueSource) RemoveUpcoming(index int, uriGuard string) {
	q.mu.Lock()
	abs := q.cur + 1 + index
	if abs <= q.cur || abs >= len(q.items) || (uriGuard != "" && q.items[abs].URI != uriGuard) {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items[:abs], q.items[abs+1:]...)
	q.rev++
	q.mu.Unlock()
	q.kick()
}

// ClearUpcoming drops every upcoming item; the current track keeps playing and
// the session ends when it finishes. Returns how many items were removed.
func (q *queueSource) ClearUpcoming() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cur < 0 || q.cur+1 >= len(q.items) {
		return 0
	}
	n := len(q.items) - (q.cur + 1)
	q.items = q.items[:q.cur+1]
	q.clearPrepLocked()
	q.rev++
	return n
}

// Seek repositions the CURRENTLY-PLAYING item to sec (seconds) when its source
// supports it, resetting the per-track position so Now() reports the new spot.
// Returns ErrNotSeekable when nothing is open or the current source can't seek.
// The caller (engine) re-anchors the session so members re-prime from here.
func (q *queueSource) Seek(sec float64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.inner == nil {
		return ErrNotSeekable
	}
	sk, ok := q.inner.(SeekableSource)
	if !ok {
		return ErrNotSeekable
	}
	if sec < 0 {
		sec = 0
	}
	if err := sk.Seek(sec); err != nil {
		return ErrNotSeekable
	}
	q.framesInCur = int64(sec * 1e9 / float64(stream.FrameNanos))
	if q.framesInCur < 0 {
		q.framesInCur = 0
	}
	q.rev++
	return nil
}

// QueueRev returns the monotonic change counter (QueueProgress). The UI re-pulls
// the queue contents whenever this moves; the items are never gossiped.
func (q *queueSource) QueueRev() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rev
}

// hasUpcoming reports whether any items remain after the current one.
func (q *queueSource) hasUpcoming() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cur+1 < len(q.items)
}

// cloneItems returns a deep-ish copy of items (fresh slice; metadata pointers are
// shared, which is safe since records are treated as immutable).
func cloneItems(items []contracts.QueueItem) []contracts.QueueItem {
	if len(items) == 0 {
		return nil
	}
	return append([]contracts.QueueItem(nil), items...)
}

// fillSilence zeroes one canonical frame.
func fillSilence(dst []byte) {
	clear(dst[:stream.FrameBytes])
}

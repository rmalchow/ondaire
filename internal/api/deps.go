package api

import (
	"context"
	"net/netip"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

// Cluster is the subset of the cluster store (piece C) the API depends on.
// C's concrete *cluster.Cluster satisfies this. Reads come from the embedded
// StateStore; the extra methods are C-owned writes + address resolution.
type Cluster interface {
	contracts.StateStore // Self() id.ID, Snapshot() contracts.Snapshot, Subscribe() <-chan struct{}

	// SetName renames THIS node (PATCH /api/node). Bumps version, broadcasts.
	SetName(name string)
	// SetVolume sets THIS node's playback gain (PATCH /api/node {volume}, D35).
	SetVolume(v float64)
	// SetOutputDelayMs sets THIS node's output-delay calibration (D36).
	SetOutputDelayMs(ms int)
	// SetOutputDevice sets THIS node's selected ALSA output device (D37).
	SetOutputDevice(device string)
	// SetChannel sets THIS node's playout channel mode ("stereo"|"L"|"R").
	SetChannel(channel string)
	// SetDisabled sets THIS node's operator-disabled feature list (D40).
	SetDisabled(disabled []string)
	// SetSpotifyEndpoints replicates THIS node's Spotify Connect presets (D57).
	SetSpotifyEndpoints(eps []contracts.SpotifyEndpoint)
	// SetStreamPreset creates (zero pid) or updates a cluster-wide HTTP stream
	// preset (name + URL + optional auth); returns the preset id. Replicated +
	// persisted. An update with a scheme but blank secret preserves the stored one.
	SetStreamPreset(pid id.ID, name, url string, auth *contracts.StreamAuth) id.ID
	// DeleteStreamPreset soft-deletes a stream preset cluster-wide.
	DeleteStreamPreset(pid id.ID)
	// SetAlarm creates (zero aid) or updates a per-room scheduled-playback alarm;
	// returns the alarm id. Replicated + persisted like stream presets.
	SetAlarm(aid id.ID, spec contracts.AlarmSpec) id.ID
	// DeleteAlarm soft-deletes an alarm cluster-wide.
	DeleteAlarm(aid id.ID)
	// ForgetNode deletes an OFFLINE node (tombstone + purge references); errors if
	// the node is self or currently online (POST /api/node/forget).
	ForgetNode(nid id.ID) error
	// AssignPlaybackNode assigns (target != Zero) or clears a non-gossiping
	// playback node's group, master-side (D59). Returns false if the node is
	// unknown or not a playback node.
	AssignPlaybackNode(node, target id.ID) bool
	// PatchPlaybackNode mutates a non-gossiping playback node's record master-side
	// (D59): name / volume / output-delay / group. A playback node has no HTTP API
	// (D56), so these never proxy to the node — the master owns the record and the
	// control driver pushes the knobs. Returns false if unknown / not playback.
	PatchPlaybackNode(node id.ID, name *string, volume *float64, delayMs *int, following *id.ID, channel *string) bool
	// Observe records that we received traffic from peer at ip (§3.1).
	Observe(peer id.ID, ip netip.Addr)
	// DialCandidates returns dial IPs for peer, ordered best-first per §3.1.
	// The caller appends the peer's HTTP port from the snapshot.
	DialCandidates(peer id.ID) []netip.Addr
}

// Group is the subset of the group engine (piece H) the API depends on. Every
// method is a mutation the spec routes to "this node" or "the master". H's
// concrete *group.Engine satisfies this. Each returns a typed error the handler
// maps to an HTTP status + JSON error body (§4).
type Group interface {
	// Follow makes THIS node follow target (§5.1).
	Follow(ctx context.Context, target id.ID) error
	// Unfollow makes THIS node solo master (§5.1).
	Unfollow(ctx context.Context) error
	// NameGroup sets a group's display name (LWW, any node, §4/§9.1).
	NameGroup(ctx context.Context, group id.ID, name string) error
	// Play starts playback of a media-source URI on THIS node's group (master
	// only, §6/§6.1). A file URI plays through the gapless queue.
	Play(ctx context.Context, uri string) error
	// Enqueue appends file URIs to the end of the play queue (master only); a
	// fresh idle queue auto-plays.
	Enqueue(ctx context.Context, uris []string) error
	// RemoveFromQueue removes the upcoming item at index (master only); uriGuard
	// guards an index race when non-empty.
	RemoveFromQueue(ctx context.Context, index int, uriGuard string) error
	// ClearQueue drops every upcoming item; the current track keeps playing
	// (master only).
	ClearQueue(ctx context.Context) error
	// PlayQueuedNow promotes the upcoming item at index to play now, dropping the
	// current track (master only); uriGuard guards an index race when non-empty.
	PlayQueuedNow(ctx context.Context, index int, uriGuard string) error
	// QueueList returns the current UPCOMING queue items, read live from the
	// running session (master only); empty when nothing is queued.
	QueueList() []contracts.QueueItem
	// Seek jumps the current track to positionSec, re-anchoring playback (master
	// only); errors when nothing plays or the source isn't seekable.
	Seek(ctx context.Context, positionSec float64) error
	// Next skips to the next queued track, gaplessly (master only).
	Next(ctx context.Context) error
	// Stop stops THIS node's group playback; master only.
	Stop(ctx context.Context) error
	// Pause freezes THIS node's group playback; master only (D39).
	Pause(ctx context.Context) error
	// Resume un-freezes THIS node's paused group playback; master only (D39).
	Resume(ctx context.Context) error
	// Settings returns this node's group's settings (GET /api/group/settings).
	Settings() contracts.GroupSettings
	// SetSettings updates this node's group's settings; master only (POST).
	// Applies live via RECONFIG (§8.7, D23).
	SetSettings(ctx context.Context, s contracts.GroupSettings) error
}

// Media lists this node's local playable files (§6). Injected as an interface
// so the API need not import the scanner concretely. The package's own
// fsLister (media.go) satisfies it.
type Media interface {
	List() ([]MediaFile, error)
	// Search returns files matching a free-text query, most-relevant first,
	// paginated by limit/offset. The plain fsLister does a substring match on
	// name/path; a media index (§6) matches tag metadata too. An empty query
	// returns no results.
	Search(q string, limit, offset int) ([]MediaFile, error)
	// Cover returns the cover-art bytes + content type for a file: URI under the
	// media root: a sibling cover image (preferred) else the file's embedded
	// picture. ok=false when the URI isn't a local media file or has no art.
	Cover(uri string) (data []byte, contentType string, ok bool)
}

// NodeConfig is the on-disk persistence side of PATCH /api/node (§9.1). Piece A
// (config) owns it; *config.Config satisfies it. The handler persists FIRST,
// then replicates via the Cluster setters and applies live via SinkControl.
type NodeConfig interface {
	Rename(name string) error
	SetVolume(v float64) error           // D35
	SetOutputDelayMs(ms int) error       // D36
	SetOutputDevice(d string) error      // D37
	SetChannel(ch string) error          // playout channel "stereo"|"L"|"R"
	SetDisabled(disabled []string) error // D40
	// SetSpotifyEndpoints persists the presets and returns the NORMALIZED list
	// (stable ids, deduped players) for the caller to replicate + reconcile (D57).
	SetSpotifyEndpoints(eps []contracts.SpotifyEndpoint) ([]contracts.SpotifyEndpoint, error)
}

// Spotify is the live-apply side of PATCH /api/node for Spotify Connect presets
// (D57): the bridge manager. nil when no go-librespot is present (the handler
// then persists + replicates only). *spotify.Manager satisfies it.
type Spotify interface {
	Reconcile(eps []contracts.SpotifyEndpoint) // start/stop/rename preset bridges
	Rename(nodeName string)                    // live-rename every Connect device
	// Deactivate pushes ondaire's stop (disconnect=true) or source-switch
	// (disconnect=false) back to the controlling phone so it stops feeding tracks.
	Deactivate(disconnect bool)
}

// SinkControl is the live-apply side of PATCH /api/node for volume/output-delay
// (§8.5, D35/D36). Piece E (sink) owns it; the local sink satisfies it. A nil
// SinkControl makes the live-apply step a no-op (persistence + replication still
// happen).
type SinkControl interface {
	SetChannel(ch string)       // playout channel "stereo"|"L"|"R" (dual-mono)
	SetGain(g float64)          // D35: g in [0.0, 1.0]
	SetDelayOffset(nanos int64) // D36: outputDelayMs converted to ns
	// TestTone plays a short local tone through the output backend (UI
	// bring-up aid). Errors when a session is active or a tone is playing.
	TestTone(d time.Duration) error
}

// StatusStats is the per-node sink/clock/source snapshot for GET /api/status
// (§9.1, D19). Provided by a closure main (K) wires from the sink (E), the
// clock follower (F), and — only while this node runs a source — G.
type StatusStats struct {
	Sink   contracts.SinkStats    // §8.5 servo + jitter stats
	Clock  ClockStat              // follower offset/rtt
	Source *contracts.SourceStats // non-nil only on an active source (D19/D28)
}

// ClockStat is the clock-follower portion of GET /api/status (§7).
type ClockStat struct {
	Synced   bool  `json:"synced"`
	OffsetNs int64 `json:"offsetNs"`
	RTTNs    int64 `json:"rttNs"`
}

// PlaybackStat is one playback member's live telemetry as collected by the MASTER
// from the STATUS control payload (§7, D19/D63/D64). Exposed by GET
// /api/playback/statuses so the UI and tools can see every member's sync health —
// even members with no reachable HTTP API (D56) or on a different subnet. AgeMs is
// staleness since the last STATUS was received.
type PlaybackStat struct {
	NodeID        string  `json:"nodeId"`
	Synced        bool    `json:"synced"`
	Playing       bool    `json:"playing"`
	OffsetNs      int64   `json:"offsetNs"`      // clock offset master−local
	RTTNs         int64   `json:"rttNs"`         // smallest RTT in the clock window
	RatePPM       float64 `json:"ratePPM"`       // phase-lock servo rate correction, (ratio−1)*1e6
	PhaseErrNs    int64   `json:"phaseErrNs"`    // play-head phase error vs the master clock; ≈0 when locked
	DeviceDelayNs int64   `json:"deviceDelayNs"` // device's queued audio (phase reference), 0 if unknown
	Buffered      int     `json:"buffered"`      // jitter-buffer depth, frames
	Played        uint64  `json:"played"`
	Silence       uint64  `json:"silence"`
	Late          uint64  `json:"late"`
	Calibrated    bool    `json:"calibrated"`
	// Grounded resample accounting: cumulative samples the phase-lock servo
	// actually duplicated into / dropped from the output (per-channel sample
	// units) — the realized DAC correction, not the commanded RatePPM.
	SamplesInjected uint64 `json:"samplesInjected"`
	SamplesDropped  uint64 `json:"samplesDropped"`
	AgeMs           int64  `json:"ageMs"` // ms since last STATUS (staleness)
	// v2 player-health telemetry (WiFi playback nodes; 0 = unknown/wired).
	RSSI        int8   `json:"rssi"`        // connected-STA signal, dBm (negative)
	FreeHeapKB  uint16 `json:"freeHeapKb"`  // free heap headroom
	CPUIdlePct  uint8  `json:"cpuIdlePct"`  // FreeRTOS idle %, low ⇒ pegged
	ResetReason uint8  `json:"resetReason"` // esp_reset_reason() at boot

	// v3 firmware-update telemetry (playback nodes that support over-the-air
	// updates). Phase 0 covers both "idle" and "this node never reports it", which
	// is the same thing to an operator: nothing is being installed.
	OTAPhase    uint8 `json:"otaPhase"`    // 0 idle, 1 downloading, 2 verifying, 3 pending-reboot, 4 failed
	OTAProgress uint8 `json:"otaProgress"` // 0..100 while downloading
	OTAReason   uint8 `json:"otaReason"`   // failure reason when the phase is failed
}

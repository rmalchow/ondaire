package cluster

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ondaire/internal/id"
)

// clusterState is the persisted lookup table (D41, amended by D47): the group
// override-NAMES map (keyed by the group/master id, §4/§5) PLUS this node's OWN
// group-settings record (keyed by self id, D44: group id == master id), each as
// a FULL record (incl. version + writer) so the load-vs-gossip merge follows the
// exact same LWW rule. The own-settings record means a master that restarts
// re-forms its solo group (id == self) with its last codec/transport/bufferMs
// instead of cluster defaults. Node records + playback stay unpersisted
// (runtime/replicated); peers' settings records are NOT persisted (only self's).
type clusterState struct {
	Groups   map[id.ID]*GroupNameRecord     `json:"groups"`
	Settings map[id.ID]*GroupSettingsRecord `json:"settings"`
	// PlaybackAssignments persists which group each non-gossiping playback node is
	// assigned to (nodeID → target, D59). Proxy records are runtime-only and rebuilt
	// from mDNS on restart (which does NOT carry the assignment), so without this a
	// master restart would silently drop every playback node back to solo. Held as
	// master-local authoritative state (c.pbAssign) so it survives the window before
	// the node is re-discovered; the proxy's Following is seeded from it on discovery.
	PlaybackAssignments map[id.ID]id.ID `json:"playbackAssignments,omitempty"`
	// PlaybackChannels persists each playback node's channel mode (nodeID →
	// "stereo"|"L"|"R", D59), restored on re-discovery so a master restart keeps it.
	PlaybackChannels map[id.ID]string `json:"playbackChannels,omitempty"`
	// StreamPresets persists the cluster-wide stream presets. Like the group-names
	// map these are persisted by EVERY node (not self-keyed), so a restarting node
	// still knows the library before gossip re-converges.
	StreamPresets map[id.ID]*StreamPresetRecord `json:"streamPresets,omitempty"`
	// Alarms persists the per-room scheduled-playback entries, on every node like
	// stream presets, so a restarting room master re-arms its alarms immediately.
	Alarms map[id.ID]*AlarmRecord `json:"alarms,omitempty"`
}

// snapshotState clones the doc's override-names map and this node's OWN settings
// record under the lock for an atomic save. Caller must NOT hold c.mu.
func (c *Cluster) snapshotState() clusterState {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := clusterState{
		Groups:   make(map[id.ID]*GroupNameRecord, len(c.doc.Groups)),
		Settings: make(map[id.ID]*GroupSettingsRecord, 1),
	}
	for k, v := range c.doc.Groups {
		cp := *v
		st.Groups[k] = &cp
	}
	if len(c.doc.StreamPresets) > 0 {
		st.StreamPresets = make(map[id.ID]*StreamPresetRecord, len(c.doc.StreamPresets))
		for k, v := range c.doc.StreamPresets {
			st.StreamPresets[k] = cloneStreamPreset(v) // persisted by every node, includes soft-deletes
		}
	}
	if len(c.doc.Alarms) > 0 {
		st.Alarms = make(map[id.ID]*AlarmRecord, len(c.doc.Alarms))
		for k, v := range c.doc.Alarms {
			st.Alarms[k] = cloneAlarm(v) // persisted by every node, includes soft-deletes
		}
	}
	// D47: persist only the self-keyed settings record (this node's own group
	// settings when it is a master); other groups' settings are master-keyed live
	// state owned by other nodes and reload from gossip.
	if v := c.doc.Settings[c.self]; v != nil {
		cp := *v
		st.Settings[c.self] = &cp
	}
	// D59: persist playback-node assignments from the authoritative master-local map
	// (NOT derived from live proxies — those are empty until re-discovery after a
	// restart, and deriving would overwrite the saved assignments with nothing).
	if len(c.pbAssign) > 0 {
		st.PlaybackAssignments = make(map[id.ID]id.ID, len(c.pbAssign))
		for k, v := range c.pbAssign {
			st.PlaybackAssignments[k] = v
		}
	}
	if len(c.pbChannel) > 0 {
		st.PlaybackChannels = make(map[id.ID]string, len(c.pbChannel))
		for k, v := range c.pbChannel {
			st.PlaybackChannels[k] = v
		}
	}
	return st
}

// into merges the loaded state into doc using the exact LWW rules (older loaded
// versions lose to a newer gossiped record, and vice-versa). Called at New with
// a fresh doc (so every loaded record wins into the empty maps); the merge rules
// matter once gossip starts.
func (s clusterState) into(doc *Document) {
	for g, r := range s.Groups {
		doc.mergeGroupName(g, r)
	}
	for g, r := range s.Settings {
		doc.mergeSettings(g, r)
	}
	for pid, r := range s.StreamPresets {
		doc.mergeStreamPreset(pid, r)
	}
	for aid, r := range s.Alarms {
		doc.mergeAlarm(aid, r)
	}
}

// markDirty signals the save loop that the persisted lookup table changed (D41/D47).
// Coalesced (buffer 1, non-blocking); a no-op when persistence is disabled.
func (c *Cluster) markDirty() {
	if c.statePath == "" || c.dirty == nil {
		return
	}
	select {
	case c.dirty <- struct{}{}:
	default:
	}
}

// saveLoop debounces dirty signals and writes the lookup table at most once per
// saveDebounce after the last change (D41). A final save also runs in Close.
func (c *Cluster) saveLoop() {
	defer c.wg.Done()
	var pending bool
	// A stopped timer with a drained channel; (re)armed on the first dirty signal.
	timer := time.NewTimer(c.saveDebounce)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()

	for {
		select {
		case <-c.done:
			return
		case <-c.dirty:
			if !pending {
				pending = true
				timer.Reset(c.saveDebounce)
			}
			// Already pending: coalesce (do NOT reset, so a storm of changes still
			// saves within ~one debounce window — bounded latency).
		case <-timer.C:
			pending = false
			if err := c.saveState(); err != nil {
				c.log.Warn("cluster state save failed", "path", c.statePath, "err", err)
			}
			if c.saveNotify != nil {
				select {
				case c.saveNotify <- struct{}{}:
				default:
				}
			}
		}
	}
}

// saveState writes the names map + own settings record to statePath atomically
// (temp + fsync + rename in the same dir), mirroring node.json's write (D41/D47).
// No-op when persistence is disabled.
func (c *Cluster) saveState() error {
	if c.statePath == "" {
		return nil
	}
	st := c.snapshotState()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("cluster: marshal state: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(c.statePath)
	tmp, err := os.CreateTemp(dir, filepath.Base(c.statePath)+".tmp-*")
	if err != nil {
		return fmt.Errorf("cluster: create temp state: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("cluster: write temp state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("cluster: sync temp state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("cluster: close temp state: %w", err)
	}
	if err := os.Rename(tmpPath, c.statePath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("cluster: replace state: %w", err)
	}
	return nil
}

// loadState reads the persisted lookup table from path (D41). A missing file is
// not an error (returns an empty state); a corrupt file IS an error (the caller
// warns + starts empty, never fatal).
func loadState(path string) (clusterState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return clusterState{}, nil
	}
	if err != nil {
		return clusterState{}, fmt.Errorf("cluster: read state: %w", err)
	}
	var st clusterState
	if err := json.Unmarshal(data, &st); err != nil {
		return clusterState{}, fmt.Errorf("cluster: parse state: %w", err)
	}
	return st, nil
}

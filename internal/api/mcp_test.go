package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

// mcpRPC posts one JSON-RPC request to /mcp (stateless Streamable HTTP) and
// returns the decoded "result" object. Fails the test on transport or
// protocol-level errors.
func mcpRPC(t *testing.T, ts *httptest.Server, method string, params any) map[string]any {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		body["params"] = params
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d", method, resp.StatusCode)
	}
	var envelope struct {
		Result map[string]any `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("%s: decode: %v", method, err)
	}
	if envelope.Error != nil {
		t.Fatalf("%s: rpc error %d: %s", method, envelope.Error.Code, envelope.Error.Message)
	}
	return envelope.Result
}

// mcpCallTool invokes tools/call and returns (isError, joined text content,
// structuredContent).
func mcpCallTool(t *testing.T, ts *httptest.Server, name string, args any) (bool, string, map[string]any) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res := mcpRPC(t, ts, "tools/call", map[string]any{"name": name, "arguments": args})
	isErr, _ := res["isError"].(bool)
	var text strings.Builder
	if content, ok := res["content"].([]any); ok {
		for _, c := range content {
			if m, ok := c.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					text.WriteString(s)
				}
			}
		}
	}
	sc, _ := res["structuredContent"].(map[string]any)
	return isErr, text.String(), sc
}

func TestMCPInitialize(t *testing.T) {
	cfg, _, _ := baseConfig(id.New())
	cfg.Version = "test-1"
	_, ts := testServer(t, cfg)

	res := mcpRPC(t, ts, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "0"},
	})
	info, _ := res["serverInfo"].(map[string]any)
	if info["name"] != "ondaire" || info["version"] != "test-1" {
		t.Errorf("serverInfo = %v", info)
	}
	instructions, _ := res["instructions"].(string)
	for _, want := range []string{"ROOM", "PLAYER", "follow", "assign_player"} {
		if !strings.Contains(instructions, want) {
			t.Errorf("instructions lack %q", want)
		}
	}
}

func TestMCPToolsList(t *testing.T) {
	cfg, _, _ := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	res := mcpRPC(t, ts, "tools/list", nil)
	tools, _ := res["tools"].([]any)
	have := map[string]bool{}
	for _, tl := range tools {
		if m, ok := tl.(map[string]any); ok {
			have[fmt.Sprint(m["name"])] = true
		}
	}
	for _, want := range []string{
		"get_status", "get_cluster", "get_playback_statuses", "search_media",
		"get_queue", "get_group_settings", "play", "enqueue", "queue_remove", "queue_clear",
		"queue_play_now", "seek", "next", "pause", "resume", "stop",
		"set_volume", "follow", "unfollow", "assign_player",
	} {
		if !have[want] {
			t.Errorf("tools/list missing %q (have %v)", want, have)
		}
	}
}

func TestMCPGetStatus(t *testing.T) {
	self := id.New()
	cfg, _, _ := baseConfig(self)
	_, ts := testServer(t, cfg)

	isErr, _, sc := mcpCallTool(t, ts, "get_status", nil)
	if isErr {
		t.Fatal("get_status errored")
	}
	if sc["id"] != self.String() || sc["role"] != "solo" {
		t.Errorf("status = %v", sc)
	}
}

func TestMCPPlay(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "play", map[string]any{"uri": "album/track.flac"})
	if isErr {
		t.Fatalf("play errored: %s", text)
	}
	if fg.playURI != "file:album/track.flac" {
		t.Errorf("playURI = %q", fg.playURI)
	}
}

func TestMCPPlayBadPath(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "play", map[string]any{"uri": "/etc/passwd"})
	if !isErr || !strings.Contains(text, "bad_path") {
		t.Errorf("want bad_path tool error, got isErr=%v text=%q", isErr, text)
	}
	if fg.playURI != "" {
		t.Errorf("play reached the engine: %q", fg.playURI)
	}
}

func TestMCPPlayGroupError(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	fg.playErr = ErrNotMaster
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "play", map[string]any{"uri": "x.flac"})
	if !isErr || !strings.Contains(text, "not_master") {
		t.Errorf("want not_master tool error, got isErr=%v text=%q", isErr, text)
	}
}

func TestMCPUnknownPlayer(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "play", map[string]any{"player": "attic", "uri": "x.flac"})
	if !isErr || !strings.Contains(text, "unknown_player") {
		t.Errorf("want unknown_player tool error, got isErr=%v text=%q", isErr, text)
	}
	if fg.playURI != "" {
		t.Errorf("play reached the engine: %q", fg.playURI)
	}
}

// TestMCPRemotePlayer proves one endpoint controls other players: node1's /mcp
// targets node2 by name and the call rides the one-hop node proxy (§9.3).
func TestMCPRemotePlayer(t *testing.T) {
	id1, id2 := id.New(), id.New()

	fc2 := newFakeCluster(id2)
	_, ts2 := startNode(t, id2, "kitchen", fc2)
	port2 := portOf(t, ts2)

	fc1 := newFakeCluster(id1)
	fc1.setSnapshot(contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: id2, Name: "kitchen", Alive: true, HTTPPort: port2},
	}})
	fc1.dial[id2] = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	_, ts1 := startNode(t, id1, "office", fc1)

	// Read node2's library through node1's /mcp.
	isErr, text, sc := mcpCallTool(t, ts1, "search_media", map[string]any{"player": "kitchen"})
	if isErr {
		t.Fatalf("remote search_media errored: %s", text)
	}
	files, _ := sc["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("files = %v", sc["files"])
	}
	if f, _ := files[0].(map[string]any); f["path"] != "kitchen.flac" {
		t.Errorf("file = %v", files[0])
	}

	// Remote status reports node2's identity.
	isErr, text, sc = mcpCallTool(t, ts1, "get_status", map[string]any{"player": id2.String()})
	if isErr {
		t.Fatalf("remote get_status errored: %s", text)
	}
	if sc["id"] != id2.String() {
		t.Errorf("remote status id = %v", sc["id"])
	}
}

func TestMCPSetVolume(t *testing.T) {
	cfg, fc, _ := baseConfig(id.New())
	nc := &fakeNodeConfig{}
	sink := &fakeSink{}
	cfg.NodeCfg = nc
	cfg.Sink = func() SinkControl { return sink }
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "set_volume", map[string]any{"volume": 0.42})
	if isErr {
		t.Fatalf("set_volume errored: %s", text)
	}
	if len(nc.vols) != 1 || nc.vols[0] != 0.42 {
		t.Errorf("persisted vols = %v", nc.vols)
	}
	if len(fc.setVolume) != 1 || fc.setVolume[0] != 0.42 {
		t.Errorf("replicated vols = %v", fc.setVolume)
	}
	if len(sink.gains) != 1 || sink.gains[0] != 0.42 {
		t.Errorf("sink gains = %v", sink.gains)
	}

	// Out of range is rejected by the same handler validation as the web UI.
	isErr, text, _ = mcpCallTool(t, ts, "set_volume", map[string]any{"volume": 1.5})
	if !isErr || !strings.Contains(text, "bad_volume") {
		t.Errorf("want bad_volume tool error, got isErr=%v text=%q", isErr, text)
	}
	if len(nc.vols) != 1 {
		t.Errorf("out-of-range volume persisted: %v", nc.vols)
	}
}

// TestMCPSetVolumePlaybackNode routes a wireless speaker's volume through the
// master-side playback patch (D56/D59), like the web UI slider.
func TestMCPSetVolumePlaybackNode(t *testing.T) {
	self, speaker := id.New(), id.New()
	cfg, fc, _ := baseConfig(self)
	fc.setSnapshot(contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: speaker, Name: "bathroom", Alive: true, PlaybackNode: true},
	}})
	_, ts := testServer(t, cfg)

	isErr, text, _ := mcpCallTool(t, ts, "set_volume", map[string]any{"player": "bathroom", "volume": 0.3})
	if isErr {
		t.Fatalf("set_volume errored: %s", text)
	}
	if len(fc.patched) != 1 || fc.patched[0] != speaker {
		t.Errorf("patched = %v", fc.patched)
	}
}

func TestMCPAssignPlayer(t *testing.T) {
	self, speaker := id.New(), id.New()
	cfg, fc, _ := baseConfig(self)
	fc.setSnapshot(contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: speaker, Name: "bathroom", Alive: true, PlaybackNode: true},
		{ID: self, Name: "office", Alive: true},
	}})
	_, ts := testServer(t, cfg)

	isErr, text, sc := mcpCallTool(t, ts, "assign_player", map[string]any{"player": "bathroom", "room": "office"})
	if isErr {
		t.Fatalf("assign_player errored: %s", text)
	}
	if sc["status"] != "ok" {
		t.Errorf("result = %v", sc)
	}
	if len(fc.assigned) != 1 || fc.assigned[0] != [2]id.ID{speaker, self} {
		t.Errorf("assigned = %v", fc.assigned)
	}

	// Omitting room detaches (unassign → idle).
	if isErr, text, _ := mcpCallTool(t, ts, "assign_player", map[string]any{"player": "bathroom"}); isErr {
		t.Fatalf("unassign errored: %s", text)
	}
	if len(fc.assigned) != 2 || fc.assigned[1] != [2]id.ID{speaker, id.Zero} {
		t.Errorf("assigned = %v", fc.assigned)
	}
}

// TestMCPEnqueue covers both argument shapes: uris (canonical list) and uri
// (the singular alias agents habitually send because play takes {uri}).
func TestMCPEnqueue(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	if isErr, text, _ := mcpCallTool(t, ts, "enqueue", map[string]any{"uris": []string{"a.flac", "b.flac"}}); isErr {
		t.Fatalf("enqueue errored: %s", text)
	}
	if len(fg.enqueueURIs) != 2 || fg.enqueueURIs[0] != "file:a.flac" {
		t.Errorf("enqueueURIs = %v", fg.enqueueURIs)
	}

	if isErr, text, _ := mcpCallTool(t, ts, "enqueue", map[string]any{"uri": "Ane Brun/song.mp3"}); isErr {
		t.Fatalf("singular-uri enqueue errored: %s", text)
	}
	if len(fg.enqueueURIs) != 1 || fg.enqueueURIs[0] != "file:Ane Brun/song.mp3" {
		t.Errorf("enqueueURIs = %v", fg.enqueueURIs)
	}

	if isErr, text, _ := mcpCallTool(t, ts, "enqueue", map[string]any{}); !isErr || !strings.Contains(text, "bad_request") {
		t.Errorf("want bad_request tool error, got isErr=%v text=%q", isErr, text)
	}
}

func TestMCPSearchMedia(t *testing.T) {
	cfg, _, _ := baseConfig(id.New())
	fm := &fakeMedia{files: []MediaFile{{Path: "a/b.flac", Name: "b.flac", Artist: "X"}}}
	cfg.Media = fm
	_, ts := testServer(t, cfg)

	isErr, _, sc := mcpCallTool(t, ts, "search_media", map[string]any{"query": "b", "limit": 10})
	if isErr {
		t.Fatal("search_media errored")
	}
	if fm.lastQuery != "b" || fm.lastLimit != 10 || fm.lastOffset != 0 {
		t.Errorf("search args = %q/%d/%d", fm.lastQuery, fm.lastLimit, fm.lastOffset)
	}
	files, _ := sc["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("files = %v", sc["files"])
	}
	if f, _ := files[0].(map[string]any); f["path"] != "a/b.flac" {
		t.Errorf("file = %v", files[0])
	}
}

func TestMCPQueueAndTransport(t *testing.T) {
	cfg, _, fg := baseConfig(id.New())
	fg.queueList = []contracts.QueueItem{{URI: "file:q.flac"}}
	_, ts := testServer(t, cfg)

	isErr, _, sc := mcpCallTool(t, ts, "get_queue", nil)
	if isErr {
		t.Fatal("get_queue errored")
	}
	items, _ := sc["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", sc["items"])
	}

	if isErr, text, _ := mcpCallTool(t, ts, "pause", nil); isErr {
		t.Fatalf("pause errored: %s", text)
	}
	if fg.pauseN != 1 {
		t.Errorf("pauseN = %d", fg.pauseN)
	}
	if isErr, text, _ := mcpCallTool(t, ts, "seek", map[string]any{"positionSec": 12.5}); isErr {
		t.Fatalf("seek errored: %s", text)
	}
	if fg.seekPos != 12.5 {
		t.Errorf("seekPos = %v", fg.seekPos)
	}
}

func TestMCPFollow(t *testing.T) {
	cfg, fc, fg := baseConfig(id.New())
	master := id.New()
	fc.setSnapshot(contracts.Snapshot{Nodes: []contracts.NodeView{
		{ID: master, Name: "livingroom", Alive: true},
	}})
	_, ts := testServer(t, cfg)

	// Join by the room master's name.
	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{"room": "livingroom"}); isErr {
		t.Fatalf("follow errored: %s", text)
	}
	if fg.followTarget != master {
		t.Errorf("followTarget = %v", fg.followTarget)
	}

	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{"room": "nonsense"}); !isErr || !strings.Contains(text, "unknown_player") {
		t.Errorf("want unknown_player tool error, got isErr=%v text=%q", isErr, text)
	}
	// Missing room is rejected by the input schema; blank room by the handler.
	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{}); !isErr || !strings.Contains(text, "room") {
		t.Errorf("want missing-room tool error, got isErr=%v text=%q", isErr, text)
	}
	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{"room": " "}); !isErr || !strings.Contains(text, "room is required") {
		t.Errorf("want room-required tool error, got isErr=%v text=%q", isErr, text)
	}
}

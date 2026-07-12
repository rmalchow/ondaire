package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if res["instructions"] == "" {
		t.Error("no instructions advertised")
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
		"get_queue", "get_group_settings", "play", "enqueue", "queue_remove",
		"queue_play_now", "seek", "next", "pause", "resume", "stop",
		"set_volume", "follow", "unfollow",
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

	// Out of range is rejected before persist/replicate/apply.
	isErr, text, _ = mcpCallTool(t, ts, "set_volume", map[string]any{"volume": 1.5})
	if !isErr || !strings.Contains(text, "bad_volume") {
		t.Errorf("want bad_volume tool error, got isErr=%v text=%q", isErr, text)
	}
	if len(nc.vols) != 1 {
		t.Errorf("out-of-range volume persisted: %v", nc.vols)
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
	cfg, _, fg := baseConfig(id.New())
	_, ts := testServer(t, cfg)

	target := id.New()
	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{"target": target.String()}); isErr {
		t.Fatalf("follow errored: %s", text)
	}
	if fg.followTarget != target {
		t.Errorf("followTarget = %v", fg.followTarget)
	}

	if isErr, text, _ := mcpCallTool(t, ts, "follow", map[string]any{"target": "nonsense"}); !isErr || !strings.Contains(text, "bad_target") {
		t.Errorf("want bad_target tool error, got isErr=%v text=%q", isErr, text)
	}
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ondaire/internal/id"
)

// MCP server (§9.1 companion surface): the whole cluster's reads and mutations
// as MCP tools over Streamable HTTP at /mcp. It is stateless (no Mcp-Session-Id
// bookkeeping) and answers plain JSON, so any LAN agent can drive the system
// with nothing but POSTs — same trust model as the rest of the API (LAN-open,
// no auth).
//
// Like the web UI, one endpoint controls EVERY node: each tool takes an
// optional "player" (a node id or unique name) and is executed by driving this
// node's own HTTP router with the equivalent REST request — /api/<player>/…
// for a target, which the one-hop node proxy (§9.3) resolves, forwards, and
// fails over exactly as it does for the SPA. The two surfaces therefore cannot
// drift: validation, master-only rules, audit logging, and machine error codes
// all come from the same handlers.

// mcpInstructions primes connected LLM clients on the model. It deliberately
// speaks "room"/"player" (the UI vocabulary) and maps those onto the API's
// group/node terms once, then gives the core recipes: play in a room, and
// move a player between rooms.
const mcpInstructions = `ondaire is a multi-room synchronized-audio system. This one endpoint sees and
controls the WHOLE system: every tool takes an optional "player" argument (a
32-hex player id or a player's unique name); requests for other players are
transparently forwarded. Omitting "player" targets the player serving this
endpoint.

CONCEPTS
- A PLAYER (a "node" in tool results) is one audio output: a machine or
  speaker. Identified by a 32-hex id; names are editable labels.
- A ROOM (a "group" in tool results) is a set of players playing the same
  audio in perfect sync. Every room has exactly ONE MASTER player that owns
  playback; the other members follow it. A room's id EQUALS its master
  player's id.
- Every player is always in exactly one room: a player in no other room is a
  solo master — its own room of one. get_status.role is "master", "follower",
  or "solo".
- Players flagged playbackNode:true are wire-driven speakers (e.g. WiFi
  speakers) with no API of their own: for those only set_volume and
  assign_player work; everything else targets full players.

TO SEE ROOMS AND PLAYERS: get_cluster. groups[] are the rooms (name, master,
members, live playback state); nodes[] are the players.

TO PLAY IN A ROOM: target the room's MASTER player: play(player=<master>,
uri=…). enqueue/pause/resume/next/seek/stop and get_queue take the same
player argument and control that room. Targeting a follower fails with
not_master — use its room's master. Media is per player: search_media lists
the target player's local library, and play resolves file paths against the
MASTER's own library; http(s):// stream URLs play from anywhere.

TO MAKE A PLAYER JOIN A ROOM: follow(player=<the joining player>, room=<room
id, or the room's master by id or name>). unfollow(player=…) makes a player
leave its room and go solo (music in that player stops; the rest of the room
keeps playing). For a playbackNode:true speaker use assign_player(player=…,
room=…) instead, and assign_player with no room to detach it. Joining a room
mid-playback is fine — the new member picks up in sync.

VOLUME: set_volume(player=…, volume=0.0–1.0) — works for every player,
including playbackNode speakers.`

// initMCP builds the tool server and mounts its Streamable HTTP handler at
// /mcp on the root Echo (all methods — POST carries JSON-RPC; GET/DELETE are
// answered per spec by the SDK handler).
func (s *Server) initMCP(e *echo.Echo) {
	srv := s.newMCPServer()
	h := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			Logger:       s.log,
		})
	e.Any("/mcp", echo.WrapHandler(h))
}

// newMCPServer assembles the MCP server with the ondaire toolset.
func (s *Server) newMCPServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "ondaire",
		Title:   "ondaire multi-room audio",
		Version: s.cfg.Version,
	}, &mcp.ServerOptions{
		Instructions: mcpInstructions,
		Logger:       s.log,
	})

	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	idempotent := &mcp.ToolAnnotations{IdempotentHint: true}

	// --- reads ---------------------------------------------------------------

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_status",
		Description: "A player's identity, role (master/follower/solo), room id, bound ports, and live sink/clock/source stats.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayerIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodGet, "/status", nil, nil, "", "")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_cluster",
		Description: "The whole system, resolved: every player (nodes[]: id, name, addresses, volume, playbackNode flag, liveness) and every room (groups[]: id, name, master, members, live playback state), plus saved stream presets. State is replicated — any player answers the same.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, "", http.MethodGet, "/cluster", nil, nil, "", "")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_playback_statuses",
		Description: "Per-member sync-health telemetry a room master collects from its members (offset, phase error, buffer depth, WiFi RSSI, ...). Target the room's master; empty when it masters no reporting members.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayerIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodGet, "/playback/statuses", nil, nil, "statuses", "")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_media",
		Description: "Search a player's local media library (tag + filename match, ranked). Empty query lists everything. Returned paths are playable via play/enqueue ON THAT PLAYER (libraries are per player).",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchIn) (*mcp.CallToolResult, any, error) {
		q := url.Values{}
		if strings.TrimSpace(in.Query) != "" {
			q.Set("q", in.Query)
			if in.Limit > 0 {
				q.Set("limit", strconv.Itoa(in.Limit))
			}
			if in.Offset > 0 {
				q.Set("offset", strconv.Itoa(in.Offset))
			}
		}
		return s.mcpREST(ctx, in.Player, http.MethodGet, "/media", q, nil, "files", "")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_queue",
		Description: "The upcoming play-queue of a room (index 0 plays next). Target the room's master. Empty when nothing is queued.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayerIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodGet, "/queue", nil, nil, "items", "")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_group_settings",
		Description: "A room's audio settings: codec, transport, and playout buffer. Target any member.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayerIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodGet, "/group/settings", nil, nil, "", "")
	})

	// --- playback (target the room's master, like the web UI) -----------------

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "play",
		Description: "Start playback in a room: target its MASTER player. Accepts a media path from search_media on that player, a file: URI, or an http(s):// stream URL. Replaces whatever is playing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayIn) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.URI) == "" {
			return nil, nil, fmt.Errorf("bad_request: uri is required")
		}
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/play", nil, PlayReq{URI: in.URI}, "", "play")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "enqueue",
		Description: "Append media files to the end of a room's play queue (paths from search_media on the room's master, or file: URIs). Target the master. A fresh idle queue auto-plays. Pass uris (a list) or uri (a single item).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpEnqueueIn) (*mcp.CallToolResult, any, error) {
		uris := in.URIs
		if strings.TrimSpace(in.URI) != "" {
			uris = append(uris, in.URI)
		}
		if len(uris) == 0 {
			return nil, nil, fmt.Errorf("bad_request: pass uris (a list of items) or uri (a single item)")
		}
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/queue", nil, QueueAddReq{URIs: uris}, "", "enqueue")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "queue_remove",
		Description: "Remove the upcoming queue item at index (0 = next) from a room's queue; target the master. Pass the item's uri to guard against a concurrent queue change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpQueueRefIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/queue/remove", nil, QueueRemoveReq{Index: in.Index, URI: in.URI}, "", "queueRemove")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "queue_play_now",
		Description: "Promote the upcoming queue item at index (0 = next) to play immediately, dropping the current track; target the room's master. Pass the item's uri to guard against a concurrent queue change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpQueueRefIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/queue/play", nil, QueuePlayReq{Index: in.Index, URI: in.URI}, "", "queuePlay")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "seek",
		Description: "Jump the room's current track to a position in seconds; target the master. Fails with not_seekable on live sources (streams, line-in).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSeekIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/seek", nil, SeekReq{PositionSec: in.PositionSec}, "", "seek")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "next",
		Description: "Skip a room to the next queued track, gaplessly; target the master.",
	}, s.mcpVerb("/next", "next"))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "pause",
		Description: "Pause a room's playback; target the master.",
	}, s.mcpVerb("/pause", "pause"))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "resume",
		Description: "Resume a room's paused playback; target the master.",
	}, s.mcpVerb("/resume", "resume"))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "stop",
		Description: "Stop a room's playback; target the master.",
		Annotations: idempotent,
	}, s.mcpVerb("/stop", "stop"))

	// --- players & rooms -------------------------------------------------------

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "set_volume",
		Description: "Set a player's volume (0.0–1.0). Persisted, replicated, and applied live. Works for every player, including playbackNode speakers.",
		Annotations: idempotent,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpVolumeIn) (*mcp.CallToolResult, any, error) {
		pid, err := s.resolvePlayer(in.Player)
		if err != nil {
			return nil, nil, err
		}
		v := in.Volume
		if s.isPlaybackNode(pid) {
			// Wireless speakers have no HTTP API; their record is patched
			// master-side (D56/D59), same as the web UI's volume slider.
			return s.mcpREST(ctx, "", http.MethodPost, "/playback/patch",
				nil, PatchPlaybackReq{Node: pid.String(), Volume: &v}, "", "volume")
		}
		return s.mcpREST(ctx, pid.String(), http.MethodPatch, "/node",
			nil, NodePatchReq{Volume: &v}, "", "volume")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "follow",
		Description: "Make a player join a room: player = the joining player, room = the room id (= its master player's id) or the master's unique name. The player starts playing that room's audio in sync.",
		Annotations: idempotent,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpFollowIn) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.Room) == "" {
			return nil, nil, fmt.Errorf("bad_request: room is required (a room id or its master's name)")
		}
		rid, err := s.resolvePlayer(in.Room)
		if err != nil {
			return nil, nil, err
		}
		return s.mcpREST(ctx, in.Player, http.MethodPost, "/follow",
			nil, FollowReq{Target: rid.String()}, "", "follow")
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "unfollow",
		Description: "Make a player leave its room and become a solo master again (its audio stops; the rest of the room keeps playing).",
		Annotations: idempotent,
	}, s.mcpVerb("/unfollow", "unfollow"))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "assign_player",
		Description: "Move a playbackNode:true speaker (a wire-driven player with no API of its own) into a room: player = the speaker, room = the room id or its master's name. Omit room to detach the speaker (idle). Full players use follow/unfollow instead.",
		Annotations: idempotent,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpAssignIn) (*mcp.CallToolResult, any, error) {
		pid, err := s.resolvePlayer(in.Player)
		if err != nil {
			return nil, nil, err
		}
		master := ""
		if strings.TrimSpace(in.Room) != "" {
			rid, err := s.resolvePlayer(in.Room)
			if err != nil {
				return nil, nil, err
			}
			master = rid.String()
		}
		return s.mcpREST(ctx, "", http.MethodPost, "/playback/assign",
			nil, AssignPlaybackReq{Node: pid.String(), Master: master}, "", "assignPlayer")
	})

	return srv
}

// mcpVerb wraps a body-less room mutation (POST /api/<verb>) as a tool handler
// taking the standard optional player target.
func (s *Server) mcpVerb(path, verb string) mcp.ToolHandlerFor[mcpPlayerIn, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayerIn) (*mcp.CallToolResult, any, error) {
		return s.mcpREST(ctx, in.Player, http.MethodPost, path, nil, nil, "", verb)
	}
}

// mcpREST resolves the player target, performs the equivalent REST request
// through this node's own router, and shapes the result for a tool reply:
// bare-array responses are wrapped under wrapKey (tool results must be JSON
// objects), 204 becomes {"status":"ok"}, and mutations get an audit log line.
func (s *Server) mcpREST(ctx context.Context, player, method, path string, query url.Values, body any, wrapKey, verb string) (*mcp.CallToolResult, any, error) {
	pid, err := s.resolvePlayer(player)
	if err != nil {
		return nil, nil, err
	}
	v, err := s.restCall(ctx, pid, method, path, query, body)
	if err != nil {
		return nil, nil, err
	}
	if verb != "" {
		s.log.Info("mcp mutation", "verb", verb, "player", pid.String())
	}
	if wrapKey != "" {
		v = map[string]any{wrapKey: v}
	}
	return nil, v, nil
}

// restCall drives this node's own HTTP router with a synthetic request to
// /api/<pid><path> — the exact route a web-UI action takes. A self target is
// rewritten local by the proxy middleware; any other target is one-hop
// forwarded with address failover (§9.3). Errors carry the REST envelope's
// machine code (+ hint) so agents see the same codes as the SPA.
func (s *Server) restCall(ctx context.Context, pid id.ID, method, path string, query url.Values, body any) (any, error) {
	u := "/api/" + pid.String() + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("internal_error: %v", err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("internal_error: %v", err)
	}
	req.RemoteAddr = "127.0.0.1:0" // synthetic local request (audit-log ip)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := &memResponse{header: http.Header{}, status: http.StatusOK}
	s.e.ServeHTTP(rec, req)

	switch {
	case rec.status == http.StatusNoContent:
		return map[string]any{"status": "ok"}, nil
	case rec.status >= 400:
		var e ErrorResp
		_ = json.Unmarshal(rec.body.Bytes(), &e)
		if e.Error == "" {
			e.Error = httpCodeName(rec.status)
		}
		if e.Hint != "" {
			return nil, fmt.Errorf("%s — %s", e.Error, e.Hint)
		}
		return nil, fmt.Errorf("%s", e.Error)
	default:
		var v any
		if err := json.Unmarshal(rec.body.Bytes(), &v); err != nil {
			return nil, fmt.Errorf("internal_error: unexpected response body")
		}
		return v, nil
	}
}

// memResponse is a minimal in-memory http.ResponseWriter for restCall.
type memResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (m *memResponse) Header() http.Header  { return m.header }
func (m *memResponse) WriteHeader(code int) { m.status = code }
func (m *memResponse) Write(b []byte) (int, error) {
	return m.body.Write(b)
}

// resolvePlayer maps a tool's player argument — "" (this node), a 32-hex id,
// or a unique alive player name — to a node id, with agent-friendly errors.
func (s *Server) resolvePlayer(player string) (id.ID, error) {
	p := strings.TrimSpace(player)
	if p == "" {
		return s.cfg.Cluster.Self(), nil
	}
	pid, ok, ambiguous := s.resolveTarget(p)
	if ambiguous {
		return id.Zero, fmt.Errorf("ambiguous_player: %q names more than one alive player — use its 32-hex id from get_cluster", p)
	}
	if !ok {
		return id.Zero, fmt.Errorf("unknown_player: %q is not a known player id or unique alive player name (see get_cluster)", p)
	}
	return pid, nil
}

// isPlaybackNode reports whether pid is a wire-driven playback node (D56):
// no HTTP API of its own, managed master-side.
func (s *Server) isPlaybackNode(pid id.ID) bool {
	for _, n := range s.cfg.Cluster.Snapshot().Nodes {
		if n.ID == pid {
			return n.PlaybackNode
		}
	}
	return false
}

// --- tool inputs ---------------------------------------------------------
// These infer the tools' JSON schemas ('jsonschema' tags become property
// descriptions). Outputs are untyped (any): they pass through the REST
// responses, which carry custom-marshaled types schema inference would
// mis-describe.

type mcpPlayerIn struct {
	Player string `json:"player,omitempty" jsonschema:"target player: 32-hex id or unique name (get_cluster); omit for the player serving this endpoint"`
}

type mcpSearchIn struct {
	Player string `json:"player,omitempty" jsonschema:"whose library to search: player id or unique name; omit for this player"`
	Query  string `json:"query,omitempty" jsonschema:"free-text search over artist/album/title/filename; empty lists the whole library"`
	Limit  int    `json:"limit,omitempty" jsonschema:"max results (default 200)"`
	Offset int    `json:"offset,omitempty" jsonschema:"pagination offset (default 0)"`
}

type mcpPlayIn struct {
	Player string `json:"player,omitempty" jsonschema:"the room's MASTER player: id or unique name; omit for this player"`
	URI    string `json:"uri" jsonschema:"what to play: a path from search_media on the master, a file:<path> URI, or an http(s):// stream URL"`
}

type mcpEnqueueIn struct {
	Player string   `json:"player,omitempty" jsonschema:"the room's MASTER player: id or unique name; omit for this player"`
	URIs   []string `json:"uris,omitempty" jsonschema:"media to append, in order: paths from search_media on the master, or file:<path> URIs"`
	// URI is a single-item alias: play takes {uri}, so agents habitually send
	// {uri} here too — accept it instead of failing schema validation.
	URI string `json:"uri,omitempty" jsonschema:"a single item to append; shorthand for uris=[item]"`
}

type mcpQueueRefIn struct {
	Player string `json:"player,omitempty" jsonschema:"the room's MASTER player: id or unique name; omit for this player"`
	Index  int    `json:"index" jsonschema:"upcoming-queue index from get_queue; 0 is the next track"`
	URI    string `json:"uri,omitempty" jsonschema:"optional: the item's uri, guards against a concurrent queue change"`
}

type mcpSeekIn struct {
	Player      string  `json:"player,omitempty" jsonschema:"the room's MASTER player: id or unique name; omit for this player"`
	PositionSec float64 `json:"positionSec" jsonschema:"target position in seconds from the start of the current track"`
}

type mcpVolumeIn struct {
	Player string  `json:"player,omitempty" jsonschema:"which player: id or unique name (playbackNode speakers allowed); omit for this player"`
	Volume float64 `json:"volume" jsonschema:"playback gain, 0.0 (mute) to 1.0 (full)"`
}

type mcpFollowIn struct {
	Player string `json:"player,omitempty" jsonschema:"the JOINING player: id or unique name; omit for this player"`
	Room   string `json:"room" jsonschema:"the room to join: room id (= its master player's id) or the master's unique name"`
}

type mcpAssignIn struct {
	Player string `json:"player" jsonschema:"the playbackNode:true speaker to move: id or unique name"`
	Room   string `json:"room,omitempty" jsonschema:"the room to join: room id (= its master player's id) or the master's name; omit to detach the speaker (idle)"`
}

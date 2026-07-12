package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

// MCP server (§9.1 companion surface): the same cluster reads and playback
// mutations the REST routes expose, as MCP tools over Streamable HTTP at /mcp.
// It is stateless (no Mcp-Session-Id bookkeeping) and answers plain JSON, so
// any LAN agent can drive a node with nothing but POSTs — same trust model as
// the rest of the API (LAN-open, no auth). Every tool delegates to the exact
// dependency methods the REST handlers call; validation and audit logging
// mirror those handlers so the two surfaces can't drift in behavior.

// mcpInstructions primes connected LLM clients on the model: node-local tools,
// group-scoped playback, ids come from get_cluster.
const mcpInstructions = `ondaire is a multi-room synchronized audio player. This MCP endpoint controls
THE NODE SERVING IT: playback tools act on that node's group and require it to
be the group's master (solo nodes are their own master). Other nodes serve
their own /mcp — find their ids, names, addresses, groups, and now-playing
state with get_cluster. Node/group ids are 32-hex strings from get_cluster.
Play file media by the "path" returned from search_media (it becomes a
file: URI); http(s):// stream URLs also work.`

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
		Description: "This node's identity, role (master/follower/solo), group id, bound ports, and live sink/clock/source stats.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, StatusResp, error) {
		return nil, s.statusResp(), nil
	})

	// Snapshot carries custom-marshaled types (id.ID); returned as `any` so the
	// SDK skips output-schema inference (which would mis-describe them).
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_cluster",
		Description: "The full resolved cluster snapshot: every node (id, name, addresses, volume, role), group (members, master, name), live playback state per group, and stream presets.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, any, error) {
		return nil, s.cfg.Cluster.Snapshot(), nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_playback_statuses",
		Description: "Per-member sync-health telemetry collected by this node as master (offset, phase error, buffer depth, WiFi RSSI, ...). Empty when this node masters no reporting members.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, mcpStatusesOut, error) {
		var stats []PlaybackStat
		if s.cfg.PlaybackStatuses != nil {
			stats = s.cfg.PlaybackStatuses()
		}
		if stats == nil {
			stats = []PlaybackStat{}
		}
		return nil, mcpStatusesOut{Statuses: stats}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_media",
		Description: "Search this node's local media library (tag + filename match, ranked). Empty query lists everything. Returned paths are playable via the play/enqueue tools.",
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in mcpSearchIn) (*mcp.CallToolResult, mcpMediaOut, error) {
		files, err := s.mediaSearch(in)
		if err != nil {
			return nil, mcpMediaOut{}, err
		}
		return nil, mcpMediaOut{Files: files}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_queue",
		Description: "The upcoming play-queue items of this node's group (index 0 plays next). Empty when nothing is queued or this node isn't the playing master.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, mcpQueueOut, error) {
		items := s.cfg.Group.QueueList()
		if items == nil {
			items = []contracts.QueueItem{}
		}
		return nil, mcpQueueOut{Items: items}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_group_settings",
		Description: "This node's group audio settings: codec, transport, and playout buffer.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, contracts.GroupSettings, error) {
		return nil, s.cfg.Group.Settings(), nil
	})

	// --- playback mutations (master only, like the REST routes) ---------------

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "play",
		Description: "Start playback on this node's group. Accepts a media path from search_media, a file: URI, or an http(s):// stream URL. Replaces whatever is playing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPlayIn) (*mcp.CallToolResult, mcpOK, error) {
		uri := resolvePlayURI(PlayReq{URI: in.URI})
		if uri == "" {
			return nil, mcpOK{}, fmt.Errorf("bad_request: uri is required")
		}
		if path, isFile := fileURIPath(uri); isFile && badMediaPath(path) {
			return nil, mcpOK{}, fmt.Errorf("bad_path: media paths are relative to the library root, no leading / or ..")
		}
		if err := s.cfg.Group.Play(ctx, uri); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		if s.cfg.Spotify != nil && !strings.HasPrefix(uri, "spotify:") {
			s.cfg.Spotify.Deactivate(false) // switched to another source → pause the phone
		}
		s.log.Info("mcp mutation", "verb", "play", "uri", uri)
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "enqueue",
		Description: "Append media files to the end of this node's group play queue (paths from search_media or file: URIs). A fresh idle queue auto-plays.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpEnqueueIn) (*mcp.CallToolResult, mcpOK, error) {
		uris := make([]string, 0, len(in.URIs))
		for _, raw := range in.URIs {
			uri := resolvePlayURI(PlayReq{URI: raw})
			if uri == "" {
				return nil, mcpOK{}, fmt.Errorf("bad_request: empty uri in list")
			}
			if path, isFile := fileURIPath(uri); isFile && badMediaPath(path) {
				return nil, mcpOK{}, fmt.Errorf("bad_path: %q — media paths are relative to the library root, no leading / or ..", raw)
			}
			uris = append(uris, uri)
		}
		if err := s.cfg.Group.Enqueue(ctx, uris); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		if s.cfg.Spotify != nil {
			s.cfg.Spotify.Deactivate(false) // enqueuing files replaces Spotify → pause the phone
		}
		s.log.Info("mcp mutation", "verb", "enqueue", "count", len(uris))
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "queue_remove",
		Description: "Remove the upcoming queue item at index (0 = next). Pass the item's uri to guard against a concurrent queue change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpQueueRefIn) (*mcp.CallToolResult, mcpOK, error) {
		if in.Index < 0 {
			return nil, mcpOK{}, fmt.Errorf("bad_request: index must be >= 0")
		}
		if err := s.cfg.Group.RemoveFromQueue(ctx, in.Index, in.URI); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		s.log.Info("mcp mutation", "verb", "queueRemove", "index", in.Index)
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "queue_play_now",
		Description: "Promote the upcoming queue item at index (0 = next) to play immediately, dropping the current track. Pass the item's uri to guard against a concurrent queue change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpQueueRefIn) (*mcp.CallToolResult, mcpOK, error) {
		if in.Index < 0 {
			return nil, mcpOK{}, fmt.Errorf("bad_request: index must be >= 0")
		}
		if err := s.cfg.Group.PlayQueuedNow(ctx, in.Index, in.URI); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		s.log.Info("mcp mutation", "verb", "queuePlay", "index", in.Index)
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "seek",
		Description: "Jump the current track to a position in seconds. Fails with not_seekable on live sources (streams, line-in).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSeekIn) (*mcp.CallToolResult, mcpOK, error) {
		if in.PositionSec < 0 {
			return nil, mcpOK{}, fmt.Errorf("bad_request: positionSec must be >= 0")
		}
		if err := s.cfg.Group.Seek(ctx, in.PositionSec); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		s.log.Info("mcp mutation", "verb", "seek", "positionSec", in.PositionSec)
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "next",
		Description: "Skip to the next queued track, gaplessly.",
	}, s.mcpGroupVerb("next", s.cfg.Group.Next))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "pause",
		Description: "Pause this node's group playback.",
	}, s.mcpGroupVerb("pause", s.cfg.Group.Pause))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "resume",
		Description: "Resume this node's paused group playback.",
	}, s.mcpGroupVerb("resume", s.cfg.Group.Resume))

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "stop",
		Description: "Stop this node's group playback.",
		Annotations: idempotent,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, mcpOK, error) {
		if err := s.cfg.Group.Stop(ctx); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		if s.cfg.Spotify != nil {
			s.cfg.Spotify.Deactivate(true) // explicit Stop → disconnect the Connect device
		}
		s.log.Info("mcp mutation", "verb", "stop")
		return nil, mcpOK{Status: "ok"}, nil
	})

	// --- node & grouping mutations ---------------------------------------------

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "set_volume",
		Description: "Set THIS node's playback volume (0.0–1.0). Persisted, replicated, and applied live. Other nodes are set via their own /mcp.",
		Annotations: idempotent,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in mcpVolumeIn) (*mcp.CallToolResult, mcpOK, error) {
		if in.Volume < 0.0 || in.Volume > 1.0 {
			return nil, mcpOK{}, fmt.Errorf("bad_volume: must be within 0.0–1.0")
		}
		if err := s.cfg.NodeCfg.SetVolume(in.Volume); err != nil {
			s.log.Warn("volume persist failed", "err", err)
			return nil, mcpOK{}, fmt.Errorf("internal_error: persist failed")
		}
		s.cfg.Cluster.SetVolume(in.Volume)
		if sink := s.sink(); sink != nil {
			sink.SetGain(in.Volume)
		}
		s.log.Info("mcp mutation", "verb", "volume", "volume", in.Volume)
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "follow",
		Description: "Make THIS node join the group mastered by the target node (32-hex id from get_cluster), so it plays that node's audio in sync.",
		Annotations: idempotent,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpFollowIn) (*mcp.CallToolResult, mcpOK, error) {
		target, err := id.Parse(in.Target)
		if err != nil {
			return nil, mcpOK{}, fmt.Errorf("bad_target: expected a 32-hex node id from get_cluster")
		}
		if err := s.cfg.Group.Follow(ctx, target); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		s.log.Info("mcp mutation", "verb", "follow", "target", target.String())
		return nil, mcpOK{Status: "ok"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "unfollow",
		Description: "Make THIS node leave its group and become a solo master again.",
		Annotations: idempotent,
	}, s.mcpGroupVerb("unfollow", s.cfg.Group.Unfollow))

	return srv
}

// mcpGroupVerb wraps a no-argument group mutation as a tool handler with the
// standard error mapping + audit log line.
func (s *Server) mcpGroupVerb(verb string, f func(context.Context) error) mcp.ToolHandlerFor[any, mcpOK] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, mcpOK, error) {
		if err := f(ctx); err != nil {
			return nil, mcpOK{}, mcpErr(err)
		}
		s.log.Info("mcp mutation", "verb", verb)
		return nil, mcpOK{Status: "ok"}, nil
	}
}

// mediaSearch mirrors handleMedia: query → ranked search, empty → full list,
// nil Media → empty.
func (s *Server) mediaSearch(in mcpSearchIn) ([]MediaFile, error) {
	if s.cfg.Media == nil {
		return []MediaFile{}, nil
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 200
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}
	var (
		files []MediaFile
		err   error
	)
	if q := strings.TrimSpace(in.Query); q != "" {
		files, err = s.cfg.Media.Search(q, limit, offset)
	} else {
		files, err = s.cfg.Media.List()
	}
	if err != nil {
		s.log.Warn("mcp media list failed", "err", err)
		return nil, fmt.Errorf("internal_error: media listing failed")
	}
	if files == nil {
		files = []MediaFile{}
	}
	return files, nil
}

// mcpErr renders a group-engine error as a tool error carrying the same
// machine-stable code (+ human hint) the REST envelope would (errors.go).
func mcpErr(err error) error {
	_, code, hint := errStatus(err)
	if hint != "" {
		return fmt.Errorf("%s: %v — %s", code, err, hint)
	}
	return fmt.Errorf("%s: %v", code, err)
}

// --- tool I/O shapes ---------------------------------------------------------
// Inputs infer the tools' JSON schemas ('jsonschema' tags become property
// descriptions); list outputs are wrapped in a struct because tool results
// must be JSON objects.

type mcpOK struct {
	Status string `json:"status"`
}

type mcpStatusesOut struct {
	Statuses []PlaybackStat `json:"statuses"`
}

type mcpMediaOut struct {
	Files []MediaFile `json:"files"`
}

type mcpQueueOut struct {
	Items []contracts.QueueItem `json:"items"`
}

type mcpSearchIn struct {
	Query  string `json:"query,omitempty" jsonschema:"free-text search over artist/album/title/filename; empty lists the whole library"`
	Limit  int    `json:"limit,omitempty" jsonschema:"max results (default 200)"`
	Offset int    `json:"offset,omitempty" jsonschema:"pagination offset (default 0)"`
}

type mcpPlayIn struct {
	URI string `json:"uri" jsonschema:"what to play: a path from search_media, a file:<path> URI, or an http(s):// stream URL"`
}

type mcpEnqueueIn struct {
	URIs []string `json:"uris" jsonschema:"media to append, in order: paths from search_media or file:<path> URIs"`
}

type mcpQueueRefIn struct {
	Index int    `json:"index" jsonschema:"upcoming-queue index from get_queue; 0 is the next track"`
	URI   string `json:"uri,omitempty" jsonschema:"optional: the item's uri, guards against a concurrent queue change"`
}

type mcpSeekIn struct {
	PositionSec float64 `json:"positionSec" jsonschema:"target position in seconds from the start of the current track"`
}

type mcpVolumeIn struct {
	Volume float64 `json:"volume" jsonschema:"playback gain for this node, 0.0 (mute) to 1.0 (full)"`
}

type mcpFollowIn struct {
	Target string `json:"target" jsonschema:"32-hex node id of the master to follow (from get_cluster)"`
}

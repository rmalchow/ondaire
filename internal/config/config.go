// Package config resolves flags + env fallbacks, the data/media directories,
// and node.json persistence (id, name, volume, outputDelayMs). It is pure and
// unit-testable: no sockets, no goroutines, no hardware. Capability detection
// (playback backend, codec/format lists) lives elsewhere (D3); config only
// carries the persistent identity and the resolved knobs main wires in.
package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ondaire/internal/contracts"
	"ondaire/internal/id"
)

// Defaults (spec §2). Ports are bases; bind-or-increment happens in netx/main.
const (
	DefaultHTTPPort    = 8080
	DefaultStreamPort  = 9090
	DefaultSourcePort  = 9200
	DefaultControlPort = 9300 // playback CONTROL_PORT (master→playback commands, D58)
	DefaultGossipPort  = 7946
	DefaultDataDir     = "data" // relative to CWD if not overridden

	// DefaultMediaIndexInterval is the rescan cadence for the searchable media
	// index (§6). /media rarely changes, so a few minutes is plenty.
	DefaultMediaIndexInterval = 5 * time.Minute
	DefaultOutput             = "" // "" = auto-detect backend (sink decides; "auto")
)

// Env var names (spec §2, §8.5). Flags override env; env overrides defaults.
const (
	EnvHTTPPort    = "ONDAIRE_HTTP_PORT"
	EnvStreamPort  = "ONDAIRE_STREAM_PORT"
	EnvSourcePort  = "ONDAIRE_SOURCE_PORT"
	EnvControlPort = "ONDAIRE_CONTROL_PORT"
	EnvGossipPort  = "ONDAIRE_GOSSIP_PORT"
	EnvRole        = "ONDAIRE_ROLE" // "master" | "playback" | "master,playback" (D49); default both
	EnvDataDir     = "ONDAIRE_DATA_DIR"
	EnvMediaDir    = "ONDAIRE_MEDIA_DIR"
	EnvOutput      = "ONDAIRE_OUTPUT"  // named sink backend: "", "auto", "exec", "null", "file:<path>", "alsa"
	EnvJoin        = "ONDAIRE_JOIN"    // dev seed list: comma-separated host:gossipPort (§2, D20)
	EnvNoMDNS      = "ONDAIRE_NO_MDNS" // "1"/"true": disable mDNS register+browse (tests; gossip via --join)

	EnvMediaIndex         = "ONDAIRE_MEDIA_INDEX"          // "0"/"false": disable the searchable SQLite index (§6)
	EnvMediaIndexInterval = "ONDAIRE_MEDIA_INDEX_INTERVAL" // rescan cadence, e.g. "5m"

	// EnvFirmwareCatalog overrides where the master reads the firmware catalog.
	// A DEFAULT, never a hard-coded origin: a site outage, a fork, an air-gapped
	// install, or simply not wanting speakers' firmware to come from a server you
	// do not control must all be a config change rather than a dead fleet.
	EnvFirmwareCatalog = "ONDAIRE_FIRMWARE_CATALOG"
)

// Config is the fully-resolved startup configuration. All fields are final:
// flags+env precedence applied, dirs made absolute, node.json loaded/created.
// Plain value; safe to copy. Holds no open resources.
type Config struct {
	// Identity (from node.json; see Store).
	NodeID   id.ID  // immutable, persisted (§1)
	NodeName string // current name; first 8 hex of id on first start (§1)

	// Live per-node knobs (from node.json; see Store). Defaulted on a
	// back-compat load when absent (§1, D35/D36).
	Volume        float64  // playback software gain 0.0–1.0; default 1.0 (D35)
	OutputDelayMs int      // hardware latency calibration; default 0, clamped ±500 (D36)
	OutputDevice  string   // selected ALSA output device id; default "default" (D37)
	Channel       string   // playout channel: "stereo" (default) | "L" | "R" (dual-mono)
	Disabled      []string // operator-disabled features; subset of {playback,opus,input} (D40)
	Following     id.ID    // last-known follow target; id.Zero == solo (D45)

	// SpotifyEndpoints are the node's extra Spotify Connect presets (D57): the
	// manager starts one go-librespot bridge per entry. The default endpoint is
	// implicit (not stored). From node.json; mutated via SetSpotifyEndpoints.
	SpotifyEndpoints []contracts.SpotifyEndpoint

	// Resolved, absolute directories (§2).
	DataDir  string // e.g. /abs/data; contains node.json
	MediaDir string // e.g. /abs/data/media; default DataDir/media

	// MediaIndex enables the searchable SQLite media index at DataDir/media.db
	// (§6); default true. When off, /api/media walks the filesystem per request.
	// MediaIndexInterval is the background rescan cadence.
	MediaIndex         bool
	MediaIndexInterval time.Duration

	// FirmwareCatalog is the URL of the published firmware index. Empty means the
	// project default (firmware.DefaultCatalogURL). Cached images live in
	// DataDir/firmware.
	FirmwareCatalog string

	// Roles enabled on this node (D49). Default: both. Runtime config, not
	// replicated; the advertised role goes into mDNS TXT (D50/D51).
	Role Role

	// Base ports (§2). Actual bound ports are decided later by netx (K).
	HTTPPort    int
	StreamPort  int
	SourcePort  int // audio source: subscriptions + stream control (§8.7)
	ControlPort int // playback CONTROL_PORT: master→playback commands (D58)
	GossipPort  int

	// ExplicitPorts marks which base ports were pinned via flag/env (vs left at
	// the default). A pinned port binds EXACTLY or fails; an unset port bind-or-
	// increments (§2). This lets a host-networking/Docker operator pin a port and
	// learn immediately if it's taken, instead of silently drifting to the next.
	ExplicitPorts PortFlags

	// Sink backend override (§8.5). "" => auto-detect ("auto"); selects a NAMED
	// backend: "auto" | "exec" | "null" | "file:<path>" | "alsa" (where built).
	// The sink piece (E) interprets the value; config only carries it verbatim.
	Output string

	// Join is the dev-only gossip seed list (§2, D20): comma-separated
	// host:gossipPort entries, parsed from --join / ONDAIRE_JOIN. Empty in
	// production (mDNS is the discovery path). main (K) passes it to
	// cluster.Join for hermetic loopback e2e tests; config only carries it.
	Join []string

	// NoMDNS disables mDNS discovery entirely (register + browse). Dev/test
	// only: hermetic e2e clusters must not advertise into — or absorb nodes
	// from — the surrounding LAN. Gossip then needs --join seeds.
	NoMDNS bool

	// store is the node.json handle for runtime mutations. Unexported; use
	// Rename / SetVolume / SetOutputDelayMs.
	store *Store
}

// Options lets the caller (main, tests) inject argv and an env lookup so the
// package is testable without touching the real process environment.
type Options struct {
	Args   []string                // flag arguments, e.g. os.Args[1:]
	Getenv func(key string) string // nil => os.Getenv
}

// Load resolves configuration (flags > env > defaults), resolves+creates the
// data/media dirs, then opens or creates node.json via Store. Errors are fatal
// to main: bad flag, unwritable data dir, corrupt node.json. See A-config.md §2.
func Load(opts Options) (*Config, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	// Parse flags with zero sentinels so we can tell "unset" from "set to
	// default": 0 for ports, "" for strings. Real defaults are applied after,
	// only when both the flag and env are unset.
	fs := flag.NewFlagSet("ondaire", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		fHTTP    = fs.Int("http-port", 0, "HTTP API base port")
		fStream  = fs.Int("stream-port", 0, "stream + clock base port")
		fSource  = fs.Int("source-port", 0, "audio source base port")
		fControl = fs.Int("control-port", 0, "playback control base port (master→playback)")
		fGossip  = fs.Int("gossip-port", 0, "memberlist gossip base port")
		fRole    = fs.String("role", "", "node roles: master|playback|master,playback (default both)")
		fData    = fs.String("data", "", "data directory (contains node.json)")
		fMedia   = fs.String("media", "", "media directory (default DATA_DIR/media)")
		fName    = fs.String("name", "", "initial node name (first start only)")
		fJoin    = fs.String("join", "", "dev gossip seed list: host:gossipPort,...")
		fNoMDNS  = fs.Bool("no-mdns", false, "disable mDNS discovery (tests; use --join)")

		fMediaIndex    = fs.String("media-index", "", "build a searchable SQLite media index: true|false (default true)")
		fMediaIndexInt = fs.String("media-index-interval", "", "media index rescan interval, e.g. 5m")
	)
	if err := fs.Parse(opts.Args); err != nil {
		return nil, fmt.Errorf("config: parse flags: %w", err)
	}

	cfg := &Config{}

	var err error
	if cfg.HTTPPort, cfg.ExplicitPorts.HTTP, err = resolvePort(*fHTTP, getenv(EnvHTTPPort), DefaultHTTPPort, EnvHTTPPort); err != nil {
		return nil, err
	}
	if cfg.StreamPort, cfg.ExplicitPorts.Stream, err = resolvePort(*fStream, getenv(EnvStreamPort), DefaultStreamPort, EnvStreamPort); err != nil {
		return nil, err
	}
	if cfg.SourcePort, cfg.ExplicitPorts.Source, err = resolvePort(*fSource, getenv(EnvSourcePort), DefaultSourcePort, EnvSourcePort); err != nil {
		return nil, err
	}
	if cfg.ControlPort, cfg.ExplicitPorts.Control, err = resolvePort(*fControl, getenv(EnvControlPort), DefaultControlPort, EnvControlPort); err != nil {
		return nil, err
	}
	if cfg.GossipPort, cfg.ExplicitPorts.Gossip, err = resolvePort(*fGossip, getenv(EnvGossipPort), DefaultGossipPort, EnvGossipPort); err != nil {
		return nil, err
	}
	if cfg.Role, err = ParseRole(resolveString(*fRole, getenv(EnvRole), "")); err != nil {
		return nil, err
	}

	// Directories: flag > env > default; then made absolute.
	cfg.FirmwareCatalog = getenv(EnvFirmwareCatalog)
	dataDir := resolveString(*fData, getenv(EnvDataDir), DefaultDataDir)
	if cfg.DataDir, err = filepath.Abs(dataDir); err != nil {
		return nil, fmt.Errorf("config: resolve data dir: %w", err)
	}
	mediaDir := resolveString(*fMedia, getenv(EnvMediaDir), "")
	if mediaDir == "" {
		mediaDir = filepath.Join(cfg.DataDir, "media")
	}
	if cfg.MediaDir, err = filepath.Abs(mediaDir); err != nil {
		return nil, fmt.Errorf("config: resolve media dir: %w", err)
	}

	cfg.MediaIndex = resolveBool(*fMediaIndex, getenv(EnvMediaIndex), true)
	if cfg.MediaIndexInterval, err = resolveDuration(*fMediaIndexInt, getenv(EnvMediaIndexInterval), DefaultMediaIndexInterval, EnvMediaIndexInterval); err != nil {
		return nil, err
	}

	cfg.Output = resolveString("", getenv(EnvOutput), DefaultOutput)
	cfg.Join = parseJoin(resolveString(*fJoin, getenv(EnvJoin), ""))
	cfg.NoMDNS = *fNoMDNS || isTruthy(getenv(EnvNoMDNS))

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("config: create data dir: %w", err)
	}
	if err := os.MkdirAll(cfg.MediaDir, 0o755); err != nil {
		return nil, fmt.Errorf("config: create media dir: %w", err)
	}

	cfg.store = NewStore(cfg.DataDir)
	nf, err := cfg.store.LoadOrCreate(*fName)
	if err != nil {
		return nil, err
	}
	cfg.NodeID = nf.ID
	cfg.NodeName = nf.Name
	cfg.Volume = nf.Volume
	cfg.OutputDelayMs = nf.OutputDelayMs
	cfg.OutputDevice = nf.OutputDevice
	cfg.Channel = nf.Channel
	cfg.Disabled = nf.Disabled
	cfg.SpotifyEndpoints = nf.SpotifyEndpoints
	// nf.Following is already normalized to "" or valid 32-hex by the store, so
	// this Parse only fails on the empty (solo) case → id.Zero (D45).
	if nf.Following != "" {
		if fid, perr := id.Parse(nf.Following); perr == nil {
			cfg.Following = fid
		}
	}

	return cfg, nil
}

// Rename changes the node name and atomically rewrites node.json, updating
// c.NodeName on success only. Replicating (cluster.SetName) is the caller's job.
func (c *Config) Rename(name string) error {
	nf, err := c.store.Rename(c.NodeID, name)
	if err != nil {
		return err
	}
	c.NodeName = nf.Name
	return nil
}

// SetSpotifyEndpoints persists the Spotify Connect presets (D57) and atomically
// rewrites node.json, updating c.SpotifyEndpoints with the normalized result on
// success only. Replicating (cluster.SetSpotifyEndpoints) + reconciling the
// bridge manager is the caller's job.
func (c *Config) SetSpotifyEndpoints(eps []contracts.SpotifyEndpoint) ([]contracts.SpotifyEndpoint, error) {
	nf, err := c.store.SetSpotifyEndpoints(c.NodeID, eps)
	if err != nil {
		return nil, err
	}
	c.SpotifyEndpoints = nf.SpotifyEndpoints
	return c.SpotifyEndpoints, nil
}

// SetVolume persists the playback gain (D35) and atomically rewrites node.json,
// updating c.Volume on success only. v is clamped to [0.0, 1.0] before write.
func (c *Config) SetVolume(v float64) error {
	nf, err := c.store.SetVolume(c.NodeID, v)
	if err != nil {
		return err
	}
	c.Volume = nf.Volume
	return nil
}

// SetOutputDelayMs persists the output-delay calibration (D36) and atomically
// rewrites node.json, updating c.OutputDelayMs on success only. ms is clamped to
// [-500, 500] before write.
func (c *Config) SetOutputDelayMs(ms int) error {
	nf, err := c.store.SetOutputDelayMs(c.NodeID, ms)
	if err != nil {
		return err
	}
	c.OutputDelayMs = nf.OutputDelayMs
	return nil
}

// SetOutputDevice persists the selected ALSA output device (D37) and atomically
// rewrites node.json, updating c.OutputDevice on success only. The value is
// normalized (blank → "default", trimmed, capped) before write.
func (c *Config) SetOutputDevice(device string) error {
	nf, err := c.store.SetOutputDevice(c.NodeID, device)
	if err != nil {
		return err
	}
	c.OutputDevice = nf.OutputDevice
	return nil
}

// SetChannel persists the playout channel mode ("stereo"|"L"|"R") and atomically
// rewrites node.json, updating c.Channel on success only. The value is normalized
// (unknown → "stereo") before write.
func (c *Config) SetChannel(ch string) error {
	nf, err := c.store.SetChannel(c.NodeID, ch)
	if err != nil {
		return err
	}
	c.Channel = nf.Channel
	return nil
}

// SetFollowing persists this node's last-known follow target (D45) and
// atomically rewrites node.json, updating c.Following on success only. id.Zero
// persists as "" (solo). Called by the group engine at every site it writes the
// replicated cluster.SetFollowing, so a node rejoins its previous group on return.
func (c *Config) SetFollowing(target id.ID) error {
	nf, err := c.store.SetFollowing(c.NodeID, target)
	if err != nil {
		return err
	}
	if nf.Following == "" {
		c.Following = id.Zero
	} else if fid, perr := id.Parse(nf.Following); perr == nil {
		c.Following = fid
	}
	return nil
}

// SetDisabled persists the operator-disabled feature list (D40) and atomically
// rewrites node.json, updating c.Disabled on success only. The list is normalized
// (subset of {playback,opus,input}, deduped + sorted) before write.
func (c *Config) SetDisabled(disabled []string) error {
	nf, err := c.store.SetDisabled(c.NodeID, disabled)
	if err != nil {
		return err
	}
	c.Disabled = nf.Disabled
	return nil
}

// NodeFilePath returns DataDir/node.json (for logs / tests).
func (c *Config) NodeFilePath() string {
	return c.store.Path()
}

// PortFlags records which base ports were explicitly pinned (flag or env), as
// opposed to left at the built-in default. main (K) uses it to decide bind
// policy per port: pinned → bind exactly or fail; unset → bind-or-increment.
type PortFlags struct{ HTTP, Stream, Source, Control, Gossip bool }

// resolvePort applies flag > env > default precedence for a port knob. A flag
// value of 0 means "unset" (port 0 is meaningless for us); the env value, if
// non-empty, must be a valid 1–65535 port number. The bool return reports
// whether the value was set explicitly (flag or env) rather than defaulted.
func resolvePort(flagVal int, envVal string, def int, envName string) (int, bool, error) {
	if flagVal != 0 {
		p, err := validatePort(flagVal, "--"+strings.TrimPrefix(envName, "ONDAIRE_"))
		return p, true, err
	}
	if envVal != "" {
		n, err := strconv.Atoi(envVal)
		if err != nil {
			return 0, true, fmt.Errorf("config: %s=%q is not a number: %w", envName, envVal, err)
		}
		p, err := validatePort(n, envName)
		return p, true, err
	}
	return def, false, nil
}

func validatePort(n int, who string) (int, error) {
	if n < 1 || n > 65535 {
		return 0, fmt.Errorf("config: %s port %d out of range [1,65535]", who, n)
	}
	return n, nil
}

// resolveString applies flag > env > default precedence for a string knob.
func resolveString(flagVal, envVal, def string) string {
	if flagVal != "" {
		return flagVal
	}
	if envVal != "" {
		return envVal
	}
	return def
}

// resolveBool applies flag > env > default precedence for a boolean knob. An
// empty flag and env fall through to def; any explicit value is truthy-parsed
// (so "false"/"0"/"no"/"off" — indeed anything non-truthy — disables it).
func resolveBool(flagVal, envVal string, def bool) bool {
	v := flagVal
	if v == "" {
		v = envVal
	}
	if v == "" {
		return def
	}
	return isTruthy(v)
}

// resolveDuration applies flag > env > default precedence for a duration knob,
// mirroring resolvePort: a malformed or non-positive explicit value is fatal.
func resolveDuration(flagVal, envVal string, def time.Duration, name string) (time.Duration, error) {
	v := flagVal
	if v == "" {
		v = envVal
	}
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("config: %s: invalid duration %q: %w", name, v, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("config: %s: duration must be positive, got %s", name, d)
	}
	return d, nil
}

// parseJoin splits a comma-separated seed list, trims whitespace, and drops
// empty fields. An unset (empty) value yields nil, not an empty non-nil slice.
func parseJoin(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// isTruthy reports whether an env value means "on": 1/true/yes (case-insensitive).
func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

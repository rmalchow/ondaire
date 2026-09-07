// Package nodemgmt talks to a playback node's authenticated management API — the
// HTTP server an ESP32 node runs once it has a credential (esp32/main/mgmt.c). It
// is how the master reads or changes a node's configuration, reboots it, and orders
// a firmware update on the operator's behalf.
//
// The defining property is what this package does NOT have: a credential store.
// Every call takes the node's credential as a parameter, uses it for that one
// request, and forgets it. A map of node id → credential on the master would make
// the master the single thing worth attacking — one compromise, or one leaked
// backup, and every speaker in the house is open. That is precisely the property
// per-node credentials exist to provide, and storing them all in one place gives it
// straight back (design D7). Not storing them is also less code: no encryption at
// rest, no rotation bookkeeping, and no "does this leak into an API response or a
// log line" audit surface, because there is nothing held to leak.
//
// The cost would be real friction if the master offered a fleet-wide "update
// everything" button. It does not — an update reboots a speaker, so it targets one
// node by decision — so there is one credential entered for one action the operator
// already chose to take.
package nodemgmt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Errors callers are expected to distinguish. "The node said no" and "the node was
// not there" lead to completely different operator actions — retype the password
// versus go and look at the speaker — so they must never collapse into one
// "request failed".
var (
	// ErrNoCredential means the caller supplied none. The request is not attempted:
	// an unauthenticated probe would only ever produce a 401, and sending one
	// invites treating 401 as "maybe it needs a password", which is how optional
	// authentication happens by accident.
	ErrNoCredential = errors.New("nodemgmt: no credential supplied")

	// ErrUnauthorized means the node rejected the credential (401/403).
	ErrUnauthorized = errors.New("nodemgmt: node rejected the credential")

	// ErrNoManagementAPI means the node advertises no management port — it has no
	// credential configured, so it runs no server (esp32 design D3). Distinct from
	// unreachable: this node is fine, it simply needs one USB visit.
	ErrNoManagementAPI = errors.New("nodemgmt: node exposes no management API")
)

// Client performs authenticated requests against nodes. The zero value is not
// usable; call New.
type Client struct {
	http *http.Client
}

// New returns a Client with a bounded timeout. Nodes are on the LAN and answer in
// milliseconds; anything slower is a node that has gone away mid-request, and the
// operator is better served by an error than by a spinner.
func New() *Client {
	return &Client{http: &http.Client{Timeout: 10 * time.Second}}
}

// Target identifies one node's management API.
type Target struct {
	Addr string // IP or hostname
	Port int    // management port from the node's mDNS "mgmt" key; 0 == none
}

func (t Target) url(path string) string {
	return "http://" + net.JoinHostPort(t.Addr, strconv.Itoa(t.Port)) + path
}

// do performs one authenticated request. `cred` is used here and nowhere else: it
// is not stored on the Client, not captured in a closure, and not logged. Note that
// it does reach the wire in the clear — there is no TLS on the node, and that is a
// stated non-goal of the design, not an oversight; the protection is against an
// unauthenticated party CHANGING anything, not against one observing it.
func (c *Client) do(ctx context.Context, t Target, method, path, cred string, body any) ([]byte, error) {
	if cred == "" {
		return nil, ErrNoCredential
	}
	if t.Port == 0 {
		return nil, ErrNoManagementAPI
	}

	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("nodemgmt: encoding request: %w", err)
		}
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, t.url(path), rdr)
	if err != nil {
		return nil, fmt.Errorf("nodemgmt: building request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The username is ignored by the node (one credential, one implied user), but
	// Basic requires a field, so it carries a constant rather than anything
	// identifying.
	req.SetBasicAuth("ondaire", cred)

	resp, err := c.http.Do(req)
	if err != nil {
		// http.Client wraps the URL into its error, and the URL never contains the
		// credential (it rides a header), so this is safe to return and to log.
		return nil, fmt.Errorf("nodemgmt: %s unreachable: %w", t.Addr, err)
	}
	defer resp.Body.Close()

	payload, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("nodemgmt: reading response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrUnauthorized
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("nodemgmt: %s: %s", resp.Status, nodeError(payload))
	}
	return payload, nil
}

// nodeError pulls the node's own explanation out of its {"ok":false,"err":"…"}
// envelope. Falling back to the raw body keeps a node that answers with something
// unexpected from producing an empty error.
func nodeError(payload []byte) string {
	var env struct {
		Err string `json:"err"`
	}
	if json.Unmarshal(payload, &env) == nil && env.Err != "" {
		return env.Err
	}
	if len(payload) > 200 {
		payload = payload[:200]
	}
	return string(payload)
}

// Config is a node's configuration as the node reports it. It is deliberately a
// map: the master has no business duplicating the node's field list, which lives in
// esp32/main/cfgapi.c and changes with the firmware, and a typed struct here would
// silently drop fields a newer node knows about.
type Config map[string]any

// GetConfig reads a node's configuration. The node never returns its Wi-Fi password
// or anything from which its credential could be recovered — only `wifi_set` and
// `cred_set` booleans saying whether each exists.
func (c *Client) GetConfig(ctx context.Context, t Target, cred string) (Config, error) {
	body, err := c.do(ctx, t, http.MethodGet, "/api/config", cred, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		OK  bool   `json:"ok"`
		Cfg Config `json:"cfg"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("nodemgmt: decoding config: %w", err)
	}
	return env.Cfg, nil
}

// SetConfig writes the given fields. Fields absent from `fields` are left alone by
// the node, so this is a patch, not a replacement.
func (c *Client) SetConfig(ctx context.Context, t Target, cred string, fields Config) error {
	_, err := c.do(ctx, t, http.MethodPost, "/api/config", cred, map[string]any{"cfg": fields})
	return err
}

// Reboot restarts the node. It answers before rebooting, so a nil return means the
// order was accepted rather than that the node is back.
func (c *Client) Reboot(ctx context.Context, t Target, cred string) error {
	_, err := c.do(ctx, t, http.MethodPost, "/api/reboot", cred, nil)
	return err
}

// Rotation is a new credential, already hashed by the caller. The plaintext never
// reaches this package, let alone the network: see NewRotation.
type Rotation struct {
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"` // hex, 16 bytes
	Hash       string `json:"hash"` // hex, 32 bytes
}

// SetCredential rotates a node's credential. `cred` is the CURRENT credential,
// which authenticates the request; `next` carries the new one pre-hashed.
func (c *Client) SetCredential(ctx context.Context, t Target, cred string, next Rotation) error {
	_, err := c.do(ctx, t, http.MethodPost, "/api/credential", cred, next)
	return err
}

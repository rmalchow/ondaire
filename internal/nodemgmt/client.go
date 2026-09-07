// Package nodemgmt talks to a playback node's management API (esp32/main/mgmt.c):
// read or change a node's configuration, reboot it, and order a firmware update on
// the operator's behalf.
//
// Only the firmware verbs authenticate. Configuration and reboot are open on the
// LAN, at exactly the trust level the rest of this project already operates at —
// anyone who can reach a node can already ATTACH it and play through it,
// unauthenticated, because that is what the control plane is. Firmware is the one
// verb whose consequence is different in kind: arbitrary code execution on a device
// inside the network, persisting across reboots. So that is where the credential
// sits, and a node without one is not a misconfigured node — it is a node that
// simply cannot be updated remotely.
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
	// ErrNoCredential means an authenticated operation was asked for without one.
	// The request is not attempted: an unauthenticated probe would only ever produce
	// a 401, and sending one invites treating 401 as "maybe it needs a password",
	// which is how optional authentication happens by accident.
	ErrNoCredential = errors.New("nodemgmt: no credential supplied")

	// ErrUnauthorized means the node rejected the credential (401/403).
	ErrUnauthorized = errors.New("nodemgmt: node rejected the credential")

	// ErrNoCredentialOnNode means the node has no credential configured at all, so
	// it cannot authenticate anything and cannot be updated over the network (409).
	// Distinct from a wrong password: the fix is a USB visit to set one, not another
	// guess. The node is otherwise healthy and fully configurable.
	ErrNoCredentialOnNode = errors.New("nodemgmt: node has no management credential set")

	// ErrNoManagementAPI means the node advertises no management port — firmware
	// too old to run the server at all. Distinct from unreachable.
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

// do performs one request, authenticating only when `cred` is non-empty. `cred` is
// used here and nowhere else: it is not stored on the Client, not captured in a
// closure, and not logged. Note that it does reach the wire in the clear — there is
// no TLS on the node, and that is a stated non-goal of the design rather than an
// oversight.
func (c *Client) do(ctx context.Context, t Target, method, path, cred string, body any) ([]byte, error) {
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
	if cred != "" {
		// The username is ignored by the node (one credential, one implied user),
		// but Basic requires a field, so it carries a constant rather than anything
		// identifying.
		req.SetBasicAuth("ondaire", cred)
	}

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
	case resp.StatusCode == http.StatusPreconditionFailed:
		// The node's way of saying it has no credential to check against — distinct
		// from a refusal, which is a 409 carrying a reason worth showing.
		return nil, ErrNoCredentialOnNode
	case resp.StatusCode >= 400:
		// The payload comes back WITH the error: a refusal body names which refusal,
		// and the caller may want it (Update unwraps exactly this case).
		return payload, fmt.Errorf("nodemgmt: %s: %s", resp.Status, nodeError(payload))
	}
	return payload, nil
}

// doAuthed is do() for the privileged verbs — firmware and credential rotation.
// It refuses to send anything without a credential rather than letting the request
// go out bare and reading the 401 that comes back: treating 401 as "maybe it wants
// a password" is how authentication quietly becomes optional.
func (c *Client) doAuthed(ctx context.Context, t Target, method, path, cred string, body any) ([]byte, error) {
	if cred == "" {
		return nil, ErrNoCredential
	}
	return c.do(ctx, t, method, path, cred, body)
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

// GetConfig reads a node's configuration. Unauthenticated, like the control plane.
// The node never returns its Wi-Fi password or anything from which its credential
// could be recovered — only `wifi_set` and `cred_set` booleans saying whether each
// exists. `cred_set` is what tells a master whether this node can be updated at all.
func (c *Client) GetConfig(ctx context.Context, t Target) (Config, error) {
	body, err := c.do(ctx, t, http.MethodGet, "/api/config", "", nil)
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
// the node, so this is a patch, not a replacement. Unauthenticated: changing a
// speaker's name or delay is the same class of act as retuning it over the control
// plane, which needs no password either.
func (c *Client) SetConfig(ctx context.Context, t Target, fields Config) error {
	_, err := c.do(ctx, t, http.MethodPost, "/api/config", "", map[string]any{"cfg": fields})
	return err
}

// Reboot restarts the node. It answers before rebooting, so a nil return means the
// order was accepted rather than that the node is back. Unauthenticated: the worst
// it costs is a few seconds of silence, which anyone on the LAN can already cause.
func (c *Client) Reboot(ctx context.Context, t Target) error {
	_, err := c.do(ctx, t, http.MethodPost, "/api/reboot", "", nil)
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

// SetCredential rotates a node's credential. Authenticated — this and the firmware
// update are the two verbs that are. `cred` is the CURRENT credential, which
// authenticates the request; `next` carries the new one pre-hashed. Setting a FIRST
// credential is not possible here: there is nothing to prove, so it stays a USB or
// captive-portal act.
func (c *Client) SetCredential(ctx context.Context, t Target, cred string, next Rotation) error {
	_, err := c.doAuthed(ctx, t, http.MethodPost, "/api/credential", cred, next)
	return err
}

// UpdateOrder is a firmware installation order: where the image is, what it must
// hash to, how long it is, and which board it was built for. The node checks the
// board before it opens the URL and the digest before it moves its boot pointer, so
// every field here is load-bearing rather than advisory.
type UpdateOrder struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Board  string `json:"board"`
}

// UpdateResult is the node's immediate answer. The transfer runs behind it, watched
// through STATUS telemetry rather than by holding the request open — an update takes
// tens of seconds and a caller should not be blocked for them.
type UpdateResult struct {
	OK    bool   `json:"ok"`
	State string `json:"state"` // accepted | already-running | in-progress | refused
	Err   string `json:"err,omitempty"`
	// Reason is the node's machine-readable refusal code (ota_fail_t): 1 wrong
	// board, 2 bad digest, 3 http, 4 no space, 5 playing, 6 busy, 7 flash.
	Reason int `json:"reason,omitempty"`
}

// Update orders a firmware installation. Authenticated: this is the one verb whose
// consequence is arbitrary code execution on the device, which is the whole reason
// the credential exists.
//
// A refusal comes back as a populated UpdateResult with a nil error — "this speaker
// is playing" is the node answering correctly, not the request failing. Only a
// transport or authentication problem is an error.
func (c *Client) Update(ctx context.Context, t Target, cred string, order UpdateOrder) (UpdateResult, error) {
	body, err := c.doAuthed(ctx, t, http.MethodPost, "/api/update", cred, order)
	if err != nil {
		// A refusal is a 409 with a body worth reading, which do() turned into a
		// generic error; unwrap it back into a result.
		var res UpdateResult
		if body != nil && json.Unmarshal(body, &res) == nil && res.State != "" {
			return res, nil
		}
		return UpdateResult{}, err
	}
	var res UpdateResult
	if err := json.Unmarshal(body, &res); err != nil {
		return UpdateResult{}, fmt.Errorf("nodemgmt: decoding update response: %w", err)
	}
	return res, nil
}

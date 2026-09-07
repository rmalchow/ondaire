package nodemgmt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"crypto/pbkdf2"
	"crypto/sha256"
)

const testCred = "correct-horse-battery"

// fakeNode stands in for esp32/main/mgmt.c: Basic auth in front of every route,
// including the reads.
func fakeNode(t *testing.T, h http.HandlerFunc) (*httptest.Server, Target) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Mirrors esp32/main/mgmt.c: only the privileged verbs authenticate.
		// /api/config and /api/reboot are open, at the same trust level as the
		// control plane.
		if r.URL.Path == "/api/credential" || r.URL.Path == "/api/update" {
			_, pass, ok := r.BasicAuth()
			if !ok || pass != testCred {
				w.Header().Set("WWW-Authenticate", `Basic realm="ondaire"`)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"ok":false,"err":"authentication required"}`))
				return
			}
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return srv, Target{Addr: u.Hostname(), Port: port}
}

func TestGetConfigAuthenticates(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/config" || r.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ok":true,"cfg":{"name":"kitchen","cred_set":true,"wifi_set":true}}`))
	})

	cfg, err := New().GetConfig(context.Background(), target)
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if cfg["name"] != "kitchen" {
		t.Fatalf("name = %v, want kitchen", cfg["name"])
	}
	// The node reports whether secrets exist, never the secrets themselves.
	if cfg["cred_set"] != true || cfg["wifi_set"] != true {
		t.Fatalf("expected cred_set/wifi_set booleans, got %v", cfg)
	}
}

// A rejected credential and an absent node lead to completely different operator
// actions — retype the password, or go and look at the speaker — so they must never
// arrive as the same error.
func TestWrongCredentialIsDistinguishableFromUnreachable(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	err = New().SetCredential(context.Background(), target, "wrong-credential-x", rot)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("wrong credential: got %v, want ErrUnauthorized", err)
	}

	// Nothing listening: a port the test server is not on.
	dead := Target{Addr: "127.0.0.1", Port: 1}
	_, err = New().GetConfig(context.Background(), dead)
	if err == nil || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unreachable node: got %v, want a transport error distinct from ErrUnauthorized", err)
	}
}

// Configuration and reboot need no credential at all — the same posture as the
// control plane, which anyone on the LAN can already drive.
func TestConfigAndRebootNeedNoCredential(t *testing.T) {
	var seenAuth bool
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := r.BasicAuth(); ok {
			seenAuth = true
		}
		_, _ = w.Write([]byte(`{"ok":true,"cfg":{"name":"kitchen"}}`))
	})

	c := New()
	if _, err := c.GetConfig(context.Background(), target); err != nil {
		t.Fatalf("GetConfig without a credential: %v", err)
	}
	if err := c.SetConfig(context.Background(), target, Config{"name": "hallway"}); err != nil {
		t.Fatalf("SetConfig without a credential: %v", err)
	}
	if err := c.Reboot(context.Background(), target); err != nil {
		t.Fatalf("Reboot without a credential: %v", err)
	}
	if seenAuth {
		t.Fatal("an unauthenticated verb sent an Authorization header anyway")
	}
}

// A node that has never been given a credential answers 409 to the privileged
// verbs. That is not a wrong password and must not read as one: the fix is a USB
// visit, not another guess.
func TestNodeWithoutCredentialIsDistinctFromWrongPassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 412 is the node's "I have no credential to check against"; 409 is a
		// refusal with a reason. They must not read as the same thing.
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = w.Write([]byte(`{"ok":false,"err":"no management credential on this node"}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	target := Target{Addr: u.Hostname(), Port: port}

	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	err = New().SetCredential(context.Background(), target, testCred, rot)
	if !errors.Is(err, ErrNoCredentialOnNode) {
		t.Fatalf("got %v, want ErrNoCredentialOnNode", err)
	}
	if errors.Is(err, ErrUnauthorized) {
		t.Fatal("a node with no credential must not read as a wrong password")
	}
}

// Missing credential must not produce a request at all. Sending one and reading the
// 401 would invite treating 401 as "maybe it wants a password", which is how
// optional authentication creeps in.
func TestMissingCredentialMakesNoRequest(t *testing.T) {
	var hits int
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"ok":true,"cfg":{}}`))
	})

	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	if err := New().SetCredential(context.Background(), target, "", rot); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("got %v, want ErrNoCredential", err)
	}
	if hits != 0 {
		t.Fatalf("an unauthenticated request reached a privileged route (%d hits)", hits)
	}
}

// A node with no credential runs no server and advertises mgmt=0. That is a healthy
// node needing a USB visit, not a broken one, and the error says so.
func TestNodeWithoutManagementAPI(t *testing.T) {
	err := New().Reboot(context.Background(), Target{Addr: "192.0.2.10", Port: 0})
	if !errors.Is(err, ErrNoManagementAPI) {
		t.Fatalf("got %v, want ErrNoManagementAPI", err)
	}
}

func TestSetConfigSendsAPatch(t *testing.T) {
	var got map[string]any
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	if err := New().SetConfig(context.Background(), target, Config{"name": "hallway"}); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	cfg, _ := got["cfg"].(map[string]any)
	if cfg["name"] != "hallway" {
		t.Fatalf("sent %v, want cfg.name=hallway", got)
	}
	if len(cfg) != 1 {
		t.Fatalf("sent %d fields, want only the one asked for: %v", len(cfg), cfg)
	}
}

// The node's own explanation should survive to the operator: "refused because
// playing" is actionable, "400 Bad Request" is not.
func TestNodeErrorTextIsPreserved(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"err":"mgmt_port collides with control_port"}`))
	})

	err := New().SetConfig(context.Background(), target, Config{"mgmt_port": 9300})
	if err == nil || !strings.Contains(err.Error(), "collides with control_port") {
		t.Fatalf("got %v, want the node's own reason", err)
	}
}

// --- rotation ---------------------------------------------------------------

func TestNewRotationHashesLocally(t *testing.T) {
	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	if rot.KDF != "pbkdf2-sha256" || rot.Iterations != kdfIters {
		t.Fatalf("params: %+v", rot)
	}
	salt, err := hex.DecodeString(rot.Salt)
	if err != nil || len(salt) != saltLen {
		t.Fatalf("salt = %q (%v)", rot.Salt, err)
	}
	// The hash must actually be PBKDF2 over the plaintext — a wrong-but-plausible
	// value would only show up as "nobody can log in any more".
	want, err := pbkdf2.Key(sha256.New, "a-brand-new-credential", salt, kdfIters, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	if rot.Hash != hex.EncodeToString(want) {
		t.Fatal("hash is not PBKDF2-SHA256 over the plaintext and salt")
	}

	// Two rotations of the same credential must differ: the salt is fresh each time.
	other, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	if other.Salt == rot.Salt || other.Hash == rot.Hash {
		t.Fatal("rotation reused a salt")
	}
}

func TestNewRotationEnforcesTheLengthRule(t *testing.T) {
	if _, err := NewRotation("short"); !errors.Is(err, ErrCredentialTooShort) {
		t.Fatalf("got %v, want ErrCredentialTooShort", err)
	}
}

// The new credential's plaintext must never reach the wire — that is the entire
// point of hashing it client-side (design D2).
func TestRotationSendsNoPlaintext(t *testing.T) {
	var body []byte
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		body = buf.Bytes()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	const next = "the-next-credential"
	rot, err := NewRotation(next)
	if err != nil {
		t.Fatal(err)
	}
	if err := New().SetCredential(context.Background(), target, testCred, rot); err != nil {
		t.Fatalf("SetCredential: %v", err)
	}
	if bytes.Contains(body, []byte(next)) {
		t.Fatalf("the new credential's plaintext was sent: %s", body)
	}
}

// A refusal is the node answering correctly, not the request failing: "this speaker
// is playing" must arrive as a result with a reason, not as an opaque error.
func TestUpdateRefusalComesBackAsAResult(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"state":"refused","err":"node is playing","reason":5}`))
	})

	res, err := New().Update(context.Background(), target, testCred, UpdateOrder{
		URL: "http://master/firmware/esp32s3-amped/v1.bin", SHA256: strings.Repeat("a", 64),
		Size: 100, Board: "esp32s3-amped",
	})
	if err != nil {
		t.Fatalf("a refusal must not be an error: %v", err)
	}
	if res.State != "refused" || res.Reason != 5 || res.Err != "node is playing" {
		t.Fatalf("result = %+v", res)
	}
}

func TestUpdateAcceptedIsReported(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		var got UpdateOrder
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got.Board != "esp32s3-amped" || got.Size != 100 {
			t.Errorf("order not sent faithfully: %+v", got)
		}
		_, _ = w.Write([]byte(`{"ok":true,"state":"accepted"}`))
	})
	res, err := New().Update(context.Background(), target, testCred, UpdateOrder{
		URL: "http://master/firmware/esp32s3-amped/v1.bin", SHA256: strings.Repeat("a", 64),
		Size: 100, Board: "esp32s3-amped",
	})
	if err != nil || res.State != "accepted" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// An update must never be attempted without a credential.
func TestUpdateRequiresACredential(t *testing.T) {
	var hits int
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) { hits++ })
	if _, err := New().Update(context.Background(), target, "", UpdateOrder{}); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("got %v, want ErrNoCredential", err)
	}
	if hits != 0 {
		t.Fatal("an update was attempted without a credential")
	}
}

// --- the no-leak property (task 6.4) ----------------------------------------

// Nothing this package produces — an error a caller may surface through the
// master's API, or a log line — may contain a credential. The current credential
// does reach the wire (Basic, by design), but it must not reach anything that is
// stored or displayed.
func TestCredentialNeverAppearsInErrorsOrLogs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"err":"nope"}`))
	})
	dead := Target{Addr: "127.0.0.1", Port: 1}
	c := New()

	// Every path that can produce an error: node error, wrong credential,
	// unreachable, and a config read.
	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	var errs []error
	_, err = c.GetConfig(context.Background(), target)
	errs = append(errs, err)
	errs = append(errs, c.SetConfig(context.Background(), target, Config{"name": "x"}))
	errs = append(errs, c.SetCredential(context.Background(), target, testCred, rot))
	errs = append(errs, c.SetCredential(context.Background(), target, "wrong-credential-x", rot))
	_, err = c.GetConfig(context.Background(), dead)
	errs = append(errs, err)
	errs = append(errs, c.SetCredential(context.Background(), dead, testCred, rot))

	for _, err := range errs {
		if err == nil {
			continue
		}
		if strings.Contains(err.Error(), testCred) {
			t.Fatalf("error text leaked the credential: %v", err)
		}
		// …and not base64-encoded either, which is how it appears on the wire.
		if strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte("ondaire:"+testCred))) {
			t.Fatalf("error text leaked the encoded credential: %v", err)
		}
	}
	if strings.Contains(logs.String(), testCred) {
		t.Fatalf("a log record leaked the credential: %s", logs.String())
	}
}

// The package must hold no credential between calls: there is no store, and a
// Client is safe to keep around precisely because it remembers nothing.
func TestClientRetainsNothing(t *testing.T) {
	_, target := fakeNode(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"cfg":{}}`))
	})
	c := New()
	rot, err := NewRotation("a-brand-new-credential")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetCredential(context.Background(), target, testCred, rot); err != nil {
		t.Fatal(err)
	}
	// A second privileged call with no credential must fail rather than reuse the
	// first one.
	if err := c.SetCredential(context.Background(), target, "", rot); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("got %v, want ErrNoCredential — the client remembered a credential", err)
	}
}

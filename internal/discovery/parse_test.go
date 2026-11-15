package discovery

import (
	"net"
	"net/netip"
	"strings"
	"testing"

	"ondaire/internal/id"
)

var (
	selfID = id.MustParse("00000000000000000000000000000001")
	peerID = id.MustParse("aabbccddeeff00112233445566778899")
)

// entry builds an *mdnsEntry with the given TXT and addresses.
func entry(text []string, v4, v6 []net.IP) *mdnsEntry {
	return &mdnsEntry{Text: text, AddrIPv4: v4, AddrIPv6: v6}
}

func validTXT() []string {
	return []string{
		"id=" + peerID.String(),
		"gossip=7946",
		"http=8080",
		"stream=9090",
		"source=9200",
	}
}

func TestParseEntryValid(t *testing.T) {
	e := entry(validTXT(), []net.IP{net.ParseIP("192.168.1.17")}, nil)
	p, ok := parseEntry(e, selfID)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if p.ID != peerID {
		t.Errorf("ID = %v, want %v", p.ID, peerID)
	}
	if p.GossipPort != 7946 || p.HTTPPort != 8080 || p.StreamPort != 9090 || p.SourcePort != 9200 {
		t.Errorf("ports = %d/%d/%d/%d", p.GossipPort, p.HTTPPort, p.StreamPort, p.SourcePort)
	}
	if p.Addr != netip.MustParseAddr("192.168.1.17") {
		t.Errorf("Addr = %v", p.Addr)
	}
}

func TestParseEntryDropsSelf(t *testing.T) {
	txt := []string{
		"id=" + selfID.String(),
		"gossip=7946", "http=8080", "stream=9090", "source=9200",
	}
	e := entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil)
	if _, ok := parseEntry(e, selfID); ok {
		t.Fatal("expected self advertisement to be dropped")
	}
}

func TestParseEntryMissingKey(t *testing.T) {
	keys := []string{"id", "gossip", "http", "stream", "source"}
	for _, drop := range keys {
		txt := []string{}
		for _, kv := range validTXT() {
			if k, _, _ := strings.Cut(kv, "="); k == drop {
				continue
			}
			txt = append(txt, kv)
		}
		e := entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil)
		if _, ok := parseEntry(e, selfID); ok {
			t.Errorf("missing %q: expected ok=false", drop)
		}
	}
}

func TestParseEntryBadPort(t *testing.T) {
	// Each case overrides one port key with an invalid value.
	cases := []string{"gossip=abc", "http=0", "stream=70000", "source=-1"}
	for _, bad := range cases {
		badKey, _, _ := strings.Cut(bad, "=")
		out := make([]string, 0, 5)
		for _, kv := range validTXT() {
			k, _, _ := strings.Cut(kv, "=")
			if k == badKey {
				out = append(out, bad)
			} else {
				out = append(out, kv)
			}
		}
		e := entry(out, []net.IP{net.ParseIP("192.168.1.17")}, nil)
		if _, ok := parseEntry(e, selfID); ok {
			t.Errorf("bad port %q: expected ok=false", bad)
		}
	}
}

func TestParseEntryBadID(t *testing.T) {
	txt := []string{"id=nothex", "gossip=7946", "http=8080", "stream=9090", "source=9200"}
	e := entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil)
	if _, ok := parseEntry(e, selfID); ok {
		t.Fatal("expected bad id to be dropped")
	}
}

func TestParseEntryPrefersIPv4(t *testing.T) {
	e := entry(validTXT(),
		[]net.IP{net.ParseIP("192.168.1.17")},
		[]net.IP{net.ParseIP("fd00::5")})
	p, ok := parseEntry(e, selfID)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if p.Addr != netip.MustParseAddr("192.168.1.17") {
		t.Errorf("Addr = %v, want IPv4", p.Addr)
	}
}

func TestParseEntryIPv6Fallback(t *testing.T) {
	e := entry(validTXT(), nil, []net.IP{net.ParseIP("fd00::5")})
	p, ok := parseEntry(e, selfID)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if p.Addr != netip.MustParseAddr("fd00::5") {
		t.Errorf("Addr = %v, want fd00::5", p.Addr)
	}
}

func TestParseEntrySkipsLoopbackLinkLocal(t *testing.T) {
	e := entry(validTXT(),
		[]net.IP{net.ParseIP("127.0.0.1")},
		[]net.IP{net.ParseIP("fe80::1")})
	if _, ok := parseEntry(e, selfID); ok {
		t.Fatal("expected loopback+link-local to yield no usable address")
	}
}

func TestGossipAddrPort(t *testing.T) {
	p := Peer{ID: peerID, Addr: netip.MustParseAddr("10.0.0.4"), GossipPort: 7946}
	got := p.GossipAddrPort()
	want := netip.MustParseAddrPort("10.0.0.4:7946")
	if got != want {
		t.Errorf("GossipAddrPort = %v, want %v", got, want)
	}
}

func TestTXTRecords(t *testing.T) {
	// A master (incl. the default/legacy zero-role Config) advertises its name + ports.
	cfg := Config{ID: peerID, Master: true, Name: "living-room", Version: "v9.9.9", GossipPort: 7946, HTTPPort: 8080, StreamPort: 9090, SourcePort: 9200}
	txt := txtRecords(cfg)
	want := []string{
		"id=" + peerID.String(),
		"role=master",
		"ver=v9.9.9",
		"name=living-room",
		"gossip=7946", "http=8080", "stream=9090", "source=9200",
	}
	if len(txt) != len(want) {
		t.Fatalf("got %d records (%v), want %d", len(txt), txt, len(want))
	}
	for i := range want {
		if txt[i] != want[i] {
			t.Errorf("txt[%d] = %q, want %q", i, txt[i], want[i])
		}
	}
}

func TestTXTRecordsPlaybackOnly(t *testing.T) {
	cfg := Config{
		ID: peerID, Playback: true, ControlPort: 9300, Name: "kitchen", Version: "v9.9.9",
		Caps: Caps{Codecs: []string{"opus", "pcm"}, MaxRate: 48000, HWVolume: true, FixedDelayMs: 30, CanReportQueue: true, Input: false},
	}
	want := []string{
		"id=" + peerID.String(),
		"role=playback",
		"ver=v9.9.9",
		"control=9300", "name=kitchen", "codecs=opus,pcm", "rate=48000", "hwvol=1", "delayms=30", "queue=1", "input=0",
	}
	got := txtRecords(cfg)
	if len(got) != len(want) {
		t.Fatalf("got %d records (%v), want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("txt[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// A combined master+playback node advertises as a master (D61).
// A COMBINED node (master + playback, D61) advertises as a master AND carries its
// control port — its own local playout is driven over the control plane like any
// playback peer, so peers (and itself) learn its control endpoint.
func TestTXTRecordsCombinedAdvertisesMasterWithControl(t *testing.T) {
	cfg := Config{ID: peerID, Master: true, Playback: true, GossipPort: 7946, HTTPPort: 8080, StreamPort: 9090, SourcePort: 9200, ControlPort: 9300}
	got := txtRecords(cfg)
	if got[1] != "role=master" {
		t.Fatalf("combined node role = %q, want role=master", got[1])
	}
	var haveControl bool
	for _, r := range got {
		if r == "control=9300" {
			haveControl = true
		}
	}
	if !haveControl {
		t.Fatalf("combined node must advertise its control port; got %v", got)
	}
}

// A master-ONLY advert (no playback role / no control port) omits control=.
func TestTXTRecordsMasterOnlyOmitsControl(t *testing.T) {
	cfg := Config{ID: peerID, Master: true, GossipPort: 7946, HTTPPort: 8080, StreamPort: 9090, SourcePort: 9200}
	for _, r := range txtRecords(cfg) {
		if strings.HasPrefix(r, "control=") {
			t.Fatalf("master-only advert must not carry a control port; got %q", r)
		}
	}
}

func TestParseEntryPlaybackOnly(t *testing.T) {
	txt := []string{
		"id=" + peerID.String(),
		"role=playback", "ver=v0.12.1",
		"control=9300", "codecs=opus,pcm", "rate=48000", "hwvol=1", "delayms=30", "queue=1", "input=0",
	}
	e := entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil)
	p, ok := parseEntry(e, selfID)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if p.Master || !p.Playback || !p.PlaybackOnly() {
		t.Fatalf("roles: master=%v playback=%v only=%v", p.Master, p.Playback, p.PlaybackOnly())
	}
	if p.AppVersion != "v0.12.1" {
		t.Fatalf("AppVersion = %q, want v0.12.1", p.AppVersion)
	}
	if p.ControlPort != 9300 || p.GossipPort != 0 {
		t.Fatalf("ports: control=%d gossip=%d", p.ControlPort, p.GossipPort)
	}
	if len(p.Caps.Codecs) != 2 || p.Caps.Codecs[0] != "opus" || p.Caps.MaxRate != 48000 ||
		!p.Caps.HWVolume || p.Caps.FixedDelayMs != 30 || !p.Caps.CanReportQueue || p.Caps.Input {
		t.Fatalf("caps: %+v", p.Caps)
	}
}

// An ESP32 node advertises its firmware identity: ver= (running app version) and
// board= (build-system board profile, the id that names its firmware image).
func TestParseEntryPlaybackFirmwareIdentity(t *testing.T) {
	txt := []string{
		"id=" + peerID.String(),
		"role=playback", "control=9300", "codecs=opus,pcm",
		"ver=v0.40.1", "board=esp32s3-amped-plus",
	}
	p, ok := parseEntry(entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil), selfID)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if p.AppVersion != "v0.40.1" || p.Board != "esp32s3-amped-plus" {
		t.Fatalf("identity: ver=%q board=%q", p.AppVersion, p.Board)
	}
}

// Firmware predating the identity keys stays fully usable — it is discovered and
// playable, with the identity simply reported as unknown (empty), never as an error.
func TestParseEntryPlaybackWithoutFirmwareIdentity(t *testing.T) {
	txt := []string{"id=" + peerID.String(), "role=playback", "control=9300", "codecs=opus,pcm"}
	p, ok := parseEntry(entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil), selfID)
	if !ok {
		t.Fatal("legacy advert must still be discovered")
	}
	if !p.Playback || p.ControlPort != 9300 {
		t.Fatalf("legacy node must stay usable: playback=%v control=%d", p.Playback, p.ControlPort)
	}
	if p.AppVersion != "" || p.Board != "" {
		t.Fatalf("identity should be unknown, got ver=%q board=%q", p.AppVersion, p.Board)
	}
}

func TestParseEntryPlaybackMissingControlDropped(t *testing.T) {
	txt := []string{"id=" + peerID.String(), "role=playback", "codecs=opus"} // no control=
	e := entry(txt, []net.IP{net.ParseIP("192.168.1.17")}, nil)
	if _, ok := parseEntry(e, selfID); ok {
		t.Fatal("playback advert without a control port must be dropped")
	}
}

// A legacy advert with no role= key parses as a master (back-compat).
func TestParseEntryNoRoleDefaultsMaster(t *testing.T) {
	e := entry(validTXT(), []net.IP{net.ParseIP("192.168.1.17")}, nil)
	p, ok := parseEntry(e, selfID)
	if !ok || !p.Master || p.Playback {
		t.Fatalf("no-role advert: ok=%v master=%v playback=%v", ok, p.Master, p.Playback)
	}
}

// miekg/dns (under hashicorp/mdns) hands TXT strings back in presentation
// format: non-printable-ASCII bytes as \DDD, and '"' / '\' backslash-escaped. A
// node named "Küche" arrived as "K\195\188che" until fromMDNS decoded it.
func TestUnescapeTXT(t *testing.T) {
	cases := map[string]string{
		`name=Wohnzimmer`:       "name=Wohnzimmer",
		`name=K\195\188che`:     "name=Küche",
		`name=Gro\195\159e Bar`: "name=Große Bar",
		`name=a\"b\\c`:          `name=a"b\c`,
		`name=trailing\`:        `name=trailing\`, // malformed: keep as-is
		`name=short\19`:         `name=short\19`,
		`name=big\999`:          `name=big\999`,
	}
	for in, want := range cases {
		if got := unescapeTXT(in); got != want {
			t.Errorf("unescapeTXT(%q) = %q, want %q", in, got, want)
		}
	}
}

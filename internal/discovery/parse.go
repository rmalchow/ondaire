package discovery

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"ondaire/internal/id"
)

// parseEntry converts a raw mDNS entry into a Peer, returning ok=false for our
// own advertisement, malformed TXT, or an entry with no usable address
// (§3 / §3.1). It is pure: no network, no locking.
func parseEntry(e *mdnsEntry, self id.ID) (Peer, bool) {
	if e == nil {
		return Peer{}, false
	}

	txt := parseTXT(e.Text)

	pid, err := id.Parse(txt["id"])
	if err != nil {
		return Peer{}, false
	}
	// Self-discovery: drop our own advertisement (§3). This is the primary
	// filter, not address comparison (own/loopback IPs are unreliable).
	if pid == self {
		return Peer{}, false
	}

	master, playback := parseRoles(txt["role"])
	p := Peer{ID: pid}

	switch {
	case master:
		// A master must carry all four ports (as before role-awareness, §3).
		gossip, ok := parsePort(txt["gossip"])
		if !ok {
			return Peer{}, false
		}
		http, ok := parsePort(txt["http"])
		if !ok {
			return Peer{}, false
		}
		stream, ok := parsePort(txt["stream"])
		if !ok {
			return Peer{}, false
		}
		source, ok := parsePort(txt["source"])
		if !ok {
			return Peer{}, false
		}
		p.Master = true
		p.Name = txt["name"] // masters advertise it too (for the mDNS-only Android picker)
		p.GossipPort, p.HTTPPort, p.StreamPort, p.SourcePort = gossip, http, stream, source
		// A COMBINED node (master + playback, D61) also advertises a control port; it
		// plays via the control plane like any playback peer. Optional on a master
		// advert (a master-only node omits it).
		if control, ok := parsePort(txt["control"]); ok {
			p.Playback = true
			p.ControlPort = control
		}
	case playback:
		// A playback node must carry a control port; ports/caps follow (D50/D51).
		control, ok := parsePort(txt["control"])
		if !ok {
			return Peer{}, false
		}
		p.Playback = true
		p.ControlPort = control
		p.Name = txt["name"]
		p.Caps = parseCaps(txt)
	default:
		return Peer{}, false // no usable role (parseRoles defaults to master)
	}

	p.AppVersion = txt["ver"] // build version (every role); "" for legacy adverts
	p.Board = txt["board"]    // ESP32 board profile; "" for Go nodes and legacy adverts
	if mgmt, ok := parsePort(txt["mgmt"]); ok {
		p.MgmtPort = mgmt
	}
	// Exactly "1", never "anything truthy": treating an unknown value as capable
	// would make a future ota=2 node look updatable to a master that cannot speak
	// to it, and declining is the safe reading of a value we do not understand.
	p.OTA = txt["ota"] == "1"

	addr, ok := chooseAddr(e.AddrIPv4, e.AddrIPv6)
	if !ok {
		return Peer{}, false
	}
	p.Addr = addr
	return p, true
}

// parseRoles parses the TXT "role" value into role flags. An absent/empty/garbage
// value defaults to master (legacy adverts predate the role key, and a master is
// the safe default for the gossip-join path). Adverts emit exactly one of
// "master" / "playback" (§5), but both are tolerated (master wins).
func parseRoles(s string) (master, playback bool) {
	if s == "" {
		return true, false
	}
	for _, f := range strings.Split(s, ",") {
		switch strings.TrimSpace(f) {
		case "master":
			master = true
		case "playback":
			playback = true
		}
	}
	if !master && !playback {
		return true, false
	}
	return master, playback
}

// parseCaps reads the playback capability TXT keys (PLAYER §5). Missing keys
// yield zero values (a conservative "can't do it").
func parseCaps(txt map[string]string) Caps {
	c := Caps{
		MaxRate:        atoiOr(txt["rate"], 0),
		HWVolume:       txt["hwvol"] == "1",
		FixedDelayMs:   atoiOr(txt["delayms"], 0),
		CanReportQueue: txt["queue"] == "1",
		Input:          txt["input"] == "1",
	}
	if cs := strings.TrimSpace(txt["codecs"]); cs != "" {
		for _, codec := range strings.Split(cs, ",") {
			if codec = strings.TrimSpace(codec); codec != "" {
				c.Codecs = append(c.Codecs, codec)
			}
		}
	}
	return c
}

// atoiOr parses a decimal int, returning def on any error.
func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// parseTXT turns ["k=v", ...] into a map. The first occurrence of a key wins;
// entries without '=' are ignored.
func parseTXT(text []string) map[string]string {
	m := make(map[string]string, len(text))
	for _, t := range text {
		k, v, found := strings.Cut(t, "=")
		if !found {
			continue
		}
		if _, dup := m[k]; dup {
			continue
		}
		m[k] = v
	}
	return m
}

// parsePort parses a decimal port string and validates 1..65535.
func parsePort(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, false
	}
	return n, true
}

// chooseAddr picks a usable responder address: IPv4 first, then global/ULA
// IPv6, skipping loopback, unspecified, and link-local (no zone handling in
// v1, §3.1). Returns ok=false if none usable.
func chooseAddr(v4, v6 []net.IP) (netip.Addr, bool) {
	for _, ip := range v4 {
		if a, ok := usableAddr(ip); ok {
			return a, true
		}
	}
	for _, ip := range v6 {
		if a, ok := usableAddr(ip); ok {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// usableAddr converts a net.IP to a netip.Addr if it is a routable unicast
// address (not loopback, unspecified, or link-local).
func usableAddr(ip net.IP) (netip.Addr, bool) {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	a = a.Unmap()
	if a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() {
		return netip.Addr{}, false
	}
	return a, true
}

// unescapeTXT reverses the DNS presentation-format escaping miekg/dns (beneath
// hashicorp/mdns) applies to every TXT string it unpacks: bytes outside printable
// ASCII become \DDD (decimal) and '"' / '\' gain a backslash. Without this a
// UTF-8 name such as "Küche" surfaces as "K\195\188che". A malformed escape (a
// trailing '\', or \DDD that is short or > 255) is kept literally.
func unescapeTXT(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b = append(b, s[i])
			continue
		}
		if i+3 < len(s) && isDigit(s[i+1]) && isDigit(s[i+2]) && isDigit(s[i+3]) {
			if n := int(s[i+1]-'0')*100 + int(s[i+2]-'0')*10 + int(s[i+3]-'0'); n <= 255 {
				b = append(b, byte(n))
				i += 3
				continue
			}
			b = append(b, s[i])
			continue
		}
		if isDigit(s[i+1]) { // short \DD: not a valid escape
			b = append(b, s[i])
			continue
		}
		b = append(b, s[i+1])
		i++
	}
	return string(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Package firmware is the master's firmware store: it reads the published catalog,
// caches images, and serves them to nodes on the LAN.
//
// The shape follows from one asymmetry. The master has a TLS stack, a filesystem and
// a real network path to the internet; a speaker has 4 MB of flash, no certificate
// bundle, and no business talking to anything off the LAN. So the internet-facing
// hop with certificate validation happens here, and the node's hop is plain HTTP
// with integrity carried by the SHA-256 the master already verified. One download
// then serves a whole shelf of same-board speakers, instead of nine copies over the
// household's uplink.
package firmware

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultCatalogURL is where releases are published. It is a DEFAULT, never a
// hard-coded origin: a site outage, a fork, an air-gapped install, or simply not
// wanting your speakers to consult a server you do not control must all be a config
// change rather than a dead fleet.
const DefaultCatalogURL = "https://ondaire.net/assets/firmware/index.json"

// Entry is one published image for one board.
type Entry struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

// Catalog is the published index: board profile → versions, newest first.
type Catalog struct {
	Schema    int                `json:"schema"`
	Generated string             `json:"generated"`
	Boards    map[string][]Entry `json:"boards"`
}

// FetchCatalog reads and validates the index at url. Certificate validation is the
// default http.Client behaviour and is deliberately not relaxed: this is the one hop
// in the whole update path that crosses the internet.
func FetchCatalog(ctx context.Context, cl *http.Client, url string) (*Catalog, error) {
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("firmware: catalog request: %w", err)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("firmware: fetching catalog: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("firmware: catalog %s: %s", url, resp.Status)
	}

	// A catalog is a few KB. Anything wildly larger is not a catalog, and decoding it
	// into memory unbounded would be a gift to whoever is serving it.
	var cat Catalog
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&cat); err != nil {
		return nil, fmt.Errorf("firmware: parsing catalog: %w", err)
	}
	if err := cat.validate(); err != nil {
		return nil, err
	}
	return &cat, nil
}

// validate rejects a catalog that would be dangerous to act on. A malformed entry is
// not dropped quietly: an index that half-parses is far more likely to be a mistake
// at the publishing end than something worth using half of.
func (c *Catalog) validate() error {
	if c.Schema != 1 {
		return fmt.Errorf("firmware: catalog schema %d is not supported", c.Schema)
	}
	if len(c.Boards) == 0 {
		return fmt.Errorf("firmware: catalog lists no boards")
	}
	for board, entries := range c.Boards {
		for _, e := range entries {
			switch {
			case e.Version == "":
				return fmt.Errorf("firmware: %s: entry with no version", board)
			case e.URL == "":
				return fmt.Errorf("firmware: %s %s: entry with no url", board, e.Version)
			case e.Size <= 0:
				return fmt.Errorf("firmware: %s %s: size %d", board, e.Version, e.Size)
			}
			if b, err := hex.DecodeString(e.SHA256); err != nil || len(b) != 32 {
				return fmt.Errorf("firmware: %s %s: sha256 is not 32 hex-encoded bytes",
					board, e.Version)
			}
		}
	}
	return nil
}

// Versions returns the entries for a board, newest first.
func (c *Catalog) Versions(board string) []Entry {
	if c == nil {
		return nil
	}
	out := append([]Entry(nil), c.Boards[board]...)
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i].Version, out[j].Version) > 0 })
	return out
}

// Find returns the entry for one board and version.
func (c *Catalog) Find(board, version string) (Entry, bool) {
	if c == nil {
		return Entry{}, false
	}
	for _, e := range c.Boards[board] {
		if e.Version == version {
			return e, true
		}
	}
	return Entry{}, false
}

// compareVersions orders vMAJOR.MINOR.PATCH. Anything unparseable sorts below
// anything parseable rather than causing an error: a hand-built firmware called
// "bench" is a legitimate thing to have in a catalog, and it should not be mistaken
// for the newest release.
func compareVersions(a, b string) int {
	pa, oka := parseVersion(a)
	pb, okb := parseVersion(b)
	switch {
	case oka && !okb:
		return 1
	case !oka && okb:
		return -1
	case !oka && !okb:
		return strings.Compare(a, b)
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return strings.Compare(a, b)
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		// Tolerate a trailing suffix like "1-rc2" so a pre-release still orders
		// sensibly rather than falling into the unparseable bucket.
		if idx := strings.IndexAny(p, "-+"); idx >= 0 {
			p = p[:idx]
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

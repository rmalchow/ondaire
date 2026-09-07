package firmware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Provenance says where an image came from. It is not decoration: an operator
// looking at "v0.41.0" needs to know whether that is the published release or
// something someone built on a laptop and uploaded, because the two have completely
// different meanings when a speaker starts misbehaving.
type Provenance string

const (
	FromCatalog  Provenance = "catalog"
	FromOperator Provenance = "uploaded"
)

// Image is one cached firmware image on disk.
type Image struct {
	Board      string     `json:"board"`
	Version    string     `json:"version"`
	SHA256     string     `json:"sha256"`
	Size       int64      `json:"size"`
	Provenance Provenance `json:"provenance"`
	AddedAt    time.Time  `json:"addedAt"`
}

// Available is what the operator can choose from for one board: everything cached
// plus everything the catalog offers, de-duplicated.
type Available struct {
	Board      string     `json:"board"`
	Version    string     `json:"version"`
	SHA256     string     `json:"sha256"`
	Size       int64      `json:"size"`
	Provenance Provenance `json:"provenance"`
	Cached     bool       `json:"cached"`
}

// safeName guards the on-disk layout against a board or version from a catalog we do
// not control. Everything else about the catalog is data; these two become path
// segments, so they are the only fields that could escape the cache directory.
var safeName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Store caches firmware images and knows what the catalog offers.
//
// Catalog state is held rather than fetched per request, and deliberately kept on
// failure: a master that cannot reach the site must not lose the ability to install
// what it has already downloaded. Losing capability because a website is down would
// be a strange way to run a house.
type Store struct {
	dir  string
	url  string
	http *http.Client
	log  *slog.Logger

	mu      sync.RWMutex
	images  map[string]Image // key: board/version
	catalog *Catalog
	fetched time.Time
	lastErr error
}

// NewStore opens (creating if needed) the cache directory and loads its index.
func NewStore(dir, catalogURL string, log *slog.Logger) (*Store, error) {
	if catalogURL == "" {
		catalogURL = DefaultCatalogURL
	}
	if log == nil {
		log = slog.Default()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("firmware: cache dir: %w", err)
	}
	s := &Store{
		dir:    dir,
		url:    catalogURL,
		http:   &http.Client{Timeout: 5 * time.Minute}, // an image, not a page
		log:    log,
		images: map[string]Image{},
	}
	s.loadIndex()
	return s, nil
}

func key(board, version string) string { return board + "/" + version }

func (s *Store) indexPath() string { return filepath.Join(s.dir, "index.json") }

func (s *Store) imagePath(board, version string) string {
	return filepath.Join(s.dir, board+"-"+version+".bin")
}

// loadIndex reads the cache's own manifest, dropping entries whose file has gone.
func (s *Store) loadIndex() {
	b, err := os.ReadFile(s.indexPath())
	if err != nil {
		return
	}
	var imgs []Image
	if err := json.Unmarshal(b, &imgs); err != nil {
		s.log.Warn("firmware cache index unreadable; starting empty", "err", err)
		return
	}
	for _, im := range imgs {
		if st, err := os.Stat(s.imagePath(im.Board, im.Version)); err == nil && st.Size() == im.Size {
			s.images[key(im.Board, im.Version)] = im
		}
	}
}

func (s *Store) saveIndexLocked() {
	imgs := make([]Image, 0, len(s.images))
	for _, im := range s.images {
		imgs = append(imgs, im)
	}
	sort.Slice(imgs, func(i, j int) bool { return imgs[i].Board+imgs[i].Version < imgs[j].Board+imgs[j].Version })
	b, err := json.MarshalIndent(imgs, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(s.indexPath(), b, 0o644); err != nil {
		s.log.Warn("could not write the firmware cache index", "err", err)
	}
}

// Refresh re-reads the catalog. A failure is recorded and returned but does NOT
// discard the previous view: yesterday's catalog plus today's cache is a working
// master, and an empty one is not.
func (s *Store) Refresh(ctx context.Context) error {
	cat, err := FetchCatalog(ctx, s.http, s.url)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastErr = err
		s.log.Warn("firmware catalog unavailable; keeping the previous view",
			"url", s.url, "err", err)
		return err
	}
	s.catalog, s.fetched, s.lastErr = cat, time.Now(), nil
	return nil
}

// Catalog returns the last successfully fetched catalog, which may be nil.
func (s *Store) Catalog() *Catalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalog
}

// LastError reports why the most recent refresh failed, if it did.
func (s *Store) LastError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastErr
}

// Cached lists the images held on disk.
func (s *Store) Cached() []Image {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Image, 0, len(s.images))
	for _, im := range s.images {
		out = append(out, im)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Board != out[j].Board {
			return out[i].Board < out[j].Board
		}
		return compareVersions(out[i].Version, out[j].Version) > 0
	})
	return out
}

// AvailableFor lists what could be installed on a board: cached images first, then
// catalog entries not yet downloaded, newest first.
func (s *Store) AvailableFor(board string) []Available {
	s.mu.RLock()
	cat := s.catalog
	cached := map[string]Image{}
	for k, im := range s.images {
		if im.Board == board {
			cached[k] = im
		}
	}
	s.mu.RUnlock()

	seen := map[string]bool{}
	var out []Available
	for _, im := range cached {
		seen[im.Version] = true
		out = append(out, Available{
			Board: im.Board, Version: im.Version, SHA256: im.SHA256,
			Size: im.Size, Provenance: im.Provenance, Cached: true,
		})
	}
	for _, e := range cat.Versions(board) {
		if seen[e.Version] {
			continue
		}
		out = append(out, Available{
			Board: board, Version: e.Version, SHA256: e.SHA256,
			Size: e.Size, Provenance: FromCatalog, Cached: false,
		})
	}
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i].Version, out[j].Version) > 0 })
	return out
}

// ErrUnknownImage is returned for a board/version pair that is neither cached nor in
// the catalog.
var ErrUnknownImage = errors.New("firmware: no such image")

// Ensure makes sure an image is on disk, downloading it from the catalog if needed,
// and returns it. Downloading verifies the digest BEFORE the image is retained, so a
// corrupted or substituted download never becomes something a node can be pointed at.
func (s *Store) Ensure(ctx context.Context, board, version string) (Image, error) {
	if !safeName.MatchString(board) || !safeName.MatchString(version) {
		return Image{}, fmt.Errorf("firmware: unusable board or version name")
	}
	s.mu.RLock()
	im, ok := s.images[key(board, version)]
	cat := s.catalog
	s.mu.RUnlock()
	if ok {
		return im, nil
	}

	entry, found := cat.Find(board, version)
	if !found {
		return Image{}, fmt.Errorf("%w: %s %s", ErrUnknownImage, board, version)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return Image{}, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return Image{}, fmt.Errorf("firmware: downloading %s %s: %w", board, version, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Image{}, fmt.Errorf("firmware: downloading %s %s: %s", board, version, resp.Status)
	}

	// Into a temp file first: a half-written image under the real name would be
	// indistinguishable from a good one after a restart.
	tmp, err := os.CreateTemp(s.dir, "dl-*")
	if err != nil {
		return Image{}, err
	}
	defer os.Remove(tmp.Name())

	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(resp.Body, entry.Size+1))
	tmp.Close()
	if err != nil {
		return Image{}, fmt.Errorf("firmware: downloading %s %s: %w", board, version, err)
	}
	if n != entry.Size {
		return Image{}, fmt.Errorf("firmware: %s %s: got %d bytes, catalog says %d",
			board, version, n, entry.Size)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != entry.SHA256 {
		return Image{}, fmt.Errorf("firmware: %s %s: digest mismatch (got %s, catalog says %s)",
			board, version, got, entry.SHA256)
	}

	// Only now does it get a real name.
	if err := os.Rename(tmp.Name(), s.imagePath(board, version)); err != nil {
		return Image{}, err
	}
	im = Image{
		Board: board, Version: version, SHA256: entry.SHA256,
		Size: entry.Size, Provenance: FromCatalog, AddedAt: time.Now(),
	}
	s.mu.Lock()
	s.images[key(board, version)] = im
	s.saveIndexLocked()
	s.mu.Unlock()
	s.log.Info("firmware image cached", "board", board, "version", version, "bytes", n)
	return im, nil
}

// Open returns a reader for a cached image, for serving to a node.
func (s *Store) Open(board, version string) (io.ReadSeekCloser, Image, error) {
	if !safeName.MatchString(board) || !safeName.MatchString(version) {
		return nil, Image{}, ErrUnknownImage
	}
	s.mu.RLock()
	im, ok := s.images[key(board, version)]
	s.mu.RUnlock()
	if !ok {
		return nil, Image{}, ErrUnknownImage
	}
	f, err := os.Open(s.imagePath(board, version))
	if err != nil {
		return nil, Image{}, err
	}
	return f, im, nil
}

// Upload stores an operator-supplied image. The version is read from the image's own
// embedded descriptor rather than taken from the caller, so an uploaded file cannot
// claim to be a version it is not — and its provenance is recorded, so it is never
// reported as a catalog release.
func (s *Store) Upload(board string, r io.Reader) (Image, error) {
	if !safeName.MatchString(board) {
		return Image{}, fmt.Errorf("firmware: unusable board name")
	}
	tmp, err := os.CreateTemp(s.dir, "up-*")
	if err != nil {
		return Image{}, err
	}
	defer os.Remove(tmp.Name())

	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(r, maxImageBytes+1))
	tmp.Close()
	if err != nil {
		return Image{}, err
	}
	if n > maxImageBytes {
		return Image{}, fmt.Errorf("firmware: image larger than %d bytes", maxImageBytes)
	}

	desc, err := ReadDescriptor(tmp.Name())
	if err != nil {
		return Image{}, err
	}
	version := desc.Version
	if !safeName.MatchString(version) {
		return Image{}, fmt.Errorf("firmware: image declares an unusable version %q", version)
	}

	if err := os.Rename(tmp.Name(), s.imagePath(board, version)); err != nil {
		return Image{}, err
	}
	im := Image{
		Board: board, Version: version, SHA256: hex.EncodeToString(sum.Sum(nil)),
		Size: n, Provenance: FromOperator, AddedAt: time.Now(),
	}
	s.mu.Lock()
	s.images[key(board, version)] = im
	s.saveIndexLocked()
	s.mu.Unlock()
	s.log.Info("firmware image uploaded", "board", board, "version", version, "bytes", n)
	return im, nil
}

// maxImageBytes bounds an upload. An ESP32-S3 app image is about 1 MB and the OTA
// slot is under 2 MB, so anything past this is not firmware for these boards.
const maxImageBytes = 4 << 20

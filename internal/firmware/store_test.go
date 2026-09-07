package firmware

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeImage builds a byte-accurate stand-in for an ESP-IDF app image: the 24-byte
// image header, an 8-byte segment header, then esp_app_desc_t at 0x20. Only the
// descriptor is read, so the rest is padding — but the offsets are the real ones,
// which is the part worth getting right.
func fakeImage(version, project string, size int) []byte {
	img := make([]byte, size)
	img[0] = 0xE9 // ESP image magic
	binary.LittleEndian.PutUint32(img[descOffset:], descMagic)
	copy(img[descOffset+16:], version)
	copy(img[descOffset+48:], project)
	copy(img[descOffset+112:], "v5.4.4")
	for i := descLen + descOffset; i < size; i++ {
		img[i] = byte(i)
	}
	return img
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// catalogServer serves an index plus the images it names. The catalog is served
// from a pointer the caller fills in AFTER the server starts, because an entry's URL
// has to name the server's own address — which does not exist until it is listening.
func catalogServer(t *testing.T, images map[string][]byte, cat *Catalog) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for path, body := range images {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		})
	}
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(cat)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// oneBoard wires up the common case: a server holding one image, and a catalog
// listing it with whatever digest and length the test wants to claim.
func oneBoard(t *testing.T, served []byte, claimSHA string, claimSize int64) (*httptest.Server, *Catalog) {
	t.Helper()
	cat := &Catalog{Schema: 1, Boards: map[string][]Entry{}}
	srv := catalogServer(t, map[string][]byte{"/fw.bin": served}, cat)
	cat.Boards["esp32s3-amped"] = []Entry{{
		Version: "v0.41.0", URL: srv.URL + "/fw.bin", SHA256: claimSHA, Size: claimSize,
	}}
	return srv, cat
}

func newStore(t *testing.T, url string) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir(), url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnsureDownloadsAndVerifies(t *testing.T) {
	img := fakeImage("v0.41.0", "ondaire-node", 4096)
	srv, _ := oneBoard(t, img, sum(img), int64(len(img)))
	s := newStore(t, srv.URL+"/index.json")
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	im, err := s.Ensure(context.Background(), "esp32s3-amped", "v0.41.0")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if im.SHA256 != sum(img) || im.Size != int64(len(img)) {
		t.Fatalf("cached image metadata wrong: %+v", im)
	}
	if im.Provenance != FromCatalog {
		t.Fatalf("provenance = %q, want catalog", im.Provenance)
	}

	// Second call must be served from the cache, not re-downloaded.
	rc, im2, err := s.Open("esp32s3-amped", "v0.41.0")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if sum(got) != im2.SHA256 {
		t.Fatal("bytes on disk do not match the recorded digest")
	}
}

// A digest that does not match must never be retained: the whole integrity story for
// the node's plain-HTTP fetch rests on the master having verified this.
func TestEnsureRejectsADigestMismatch(t *testing.T) {
	img := fakeImage("v0.41.0", "ondaire-node", 4096)
	other := fakeImage("v0.41.0", "ondaire-node", 4096)
	other[3000] ^= 0xff // served bytes differ from the digest the catalog claims

	srv, _ := oneBoard(t, other, sum(img), int64(len(img)))
	s := newStore(t, srv.URL+"/index.json")
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ensure(context.Background(), "esp32s3-amped", "v0.41.0"); err == nil ||
		!strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("got %v, want a digest mismatch", err)
	}
	if _, _, err := s.Open("esp32s3-amped", "v0.41.0"); !errors.Is(err, ErrUnknownImage) {
		t.Fatal("a failed download was retained")
	}
	if files, _ := filepath.Glob(filepath.Join(s.dir, "*.bin")); len(files) != 0 {
		t.Fatalf("temp files left behind: %v", files)
	}
}

func TestEnsureRejectsATruncatedDownload(t *testing.T) {
	img := fakeImage("v0.41.0", "ondaire-node", 4096)
	srv, _ := oneBoard(t, img[:1000], sum(img), int64(len(img)))
	s := newStore(t, srv.URL+"/index.json")
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ensure(context.Background(), "esp32s3-amped", "v0.41.0"); err == nil ||
		!strings.Contains(err.Error(), "bytes") {
		t.Fatalf("got %v, want a length complaint", err)
	}
}

// An unreachable or malformed catalog must not cost the master what it already has.
func TestCatalogFailureKeepsThePreviousView(t *testing.T) {
	img := fakeImage("v0.41.0", "ondaire-node", 4096)
	srv, _ := oneBoard(t, img, sum(img), int64(len(img)))
	s := newStore(t, srv.URL+"/index.json")
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ensure(context.Background(), "esp32s3-amped", "v0.41.0"); err != nil {
		t.Fatal(err)
	}

	// The site goes away.
	s.url = "http://127.0.0.1:1/index.json"
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("expected a refresh error")
	}
	if s.Catalog() == nil {
		t.Fatal("the previous catalog was discarded on a failed refresh")
	}
	if len(s.AvailableFor("esp32s3-amped")) == 0 {
		t.Fatal("a cached image stopped being installable because a website was down")
	}
	if s.LastError() == nil {
		t.Fatal("the failure should still be reportable")
	}
}

func TestMalformedCatalogIsRejected(t *testing.T) {
	cases := map[string]Catalog{
		"bad schema": {Schema: 2, Boards: map[string][]Entry{"b": {{Version: "v1.0.0", URL: "u", SHA256: strings.Repeat("a", 64), Size: 1}}}},
		"no boards":  {Schema: 1, Boards: map[string][]Entry{}},
		"short hash": {Schema: 1, Boards: map[string][]Entry{"b": {{Version: "v1.0.0", URL: "u", SHA256: "abcd", Size: 1}}}},
		"no url":     {Schema: 1, Boards: map[string][]Entry{"b": {{Version: "v1.0.0", SHA256: strings.Repeat("a", 64), Size: 1}}}},
		"zero size":  {Schema: 1, Boards: map[string][]Entry{"b": {{Version: "v1.0.0", URL: "u", SHA256: strings.Repeat("a", 64)}}}},
	}
	for name, cat := range cases {
		t.Run(name, func(t *testing.T) {
			srv := catalogServer(t, nil, &cat)
			if _, err := FetchCatalog(context.Background(), nil, srv.URL+"/index.json"); err == nil {
				t.Fatal("expected a rejection")
			}
		})
	}
}

// --- uploads ----------------------------------------------------------------

func TestUploadReadsTheVersionFromTheImage(t *testing.T) {
	s := newStore(t, "http://example.invalid/index.json")
	img := fakeImage("v9.9.9-bench", "ondaire-node", 8192)

	im, err := s.Upload("esp32s3-amped", strings.NewReader(string(img)))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if im.Version != "v9.9.9-bench" {
		t.Fatalf("version = %q, want the one embedded in the image", im.Version)
	}
	// Provenance must survive: an uploaded image is never a catalog release.
	if im.Provenance != FromOperator {
		t.Fatalf("provenance = %q, want uploaded", im.Provenance)
	}
	avail := s.AvailableFor("esp32s3-amped")
	if len(avail) != 1 || avail[0].Provenance != FromOperator || !avail[0].Cached {
		t.Fatalf("AvailableFor = %+v", avail)
	}
}

// A merged flash image starts with the bootloader, not an app descriptor. Pointing a
// node at one would install something that never boots, so it is refused here.
func TestUploadRejectsSomethingThatIsNotAnAppImage(t *testing.T) {
	s := newStore(t, "http://example.invalid/index.json")
	junk := make([]byte, 4096)
	junk[0] = 0xE9
	if _, err := s.Upload("esp32s3-amped", strings.NewReader(string(junk))); err == nil ||
		!strings.Contains(err.Error(), "app-only") {
		t.Fatalf("got %v, want a refusal naming the app-only image", err)
	}
}

func TestPathTraversalIsRefused(t *testing.T) {
	s := newStore(t, "http://example.invalid/index.json")
	for _, bad := range []string{"../etc", "a/b", "..", ""} {
		if _, err := s.Ensure(context.Background(), bad, "v1.0.0"); err == nil {
			t.Fatalf("board %q was accepted", bad)
		}
		if _, _, err := s.Open("esp32s3-amped", bad); err == nil {
			t.Fatalf("version %q was accepted", bad)
		}
	}
}

// The cache index must survive a restart, and must drop entries whose file is gone.
func TestCacheIndexReload(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, "http://example.invalid/index.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	img := fakeImage("v0.41.0", "ondaire-node", 4096)
	if _, err := s.Upload("esp32s3-amped", strings.NewReader(string(img))); err != nil {
		t.Fatal(err)
	}

	again, err := NewStore(dir, "http://example.invalid/index.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Cached()) != 1 {
		t.Fatalf("cached after reload = %d, want 1", len(again.Cached()))
	}

	os.Remove(filepath.Join(dir, "esp32s3-amped-v0.41.0.bin"))
	third, err := NewStore(dir, "http://example.invalid/index.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Cached()) != 0 {
		t.Fatal("an index entry outlived its file")
	}
}

func TestVersionOrdering(t *testing.T) {
	c := &Catalog{Schema: 1, Boards: map[string][]Entry{"b": {
		{Version: "v0.9.0"}, {Version: "v0.41.0"}, {Version: "v0.40.1"}, {Version: "bench"},
	}}}
	got := c.Versions("b")
	want := []string{"v0.41.0", "v0.40.1", "v0.9.0", "bench"}
	for i, w := range want {
		if got[i].Version != w {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

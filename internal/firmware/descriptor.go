package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
)

// Descriptor is the part of ESP-IDF's esp_app_desc_t worth reading here: what the
// image says about itself.
//
// This is the authoritative version, and the reason it is read at all. The
// alternatives are a filename (which anyone can rename) and a catalog entry (which
// is a claim made elsewhere about this file). The descriptor is compiled into the
// image the bootloader will run, so it is the only version that cannot be wrong
// about the thing it describes — and when it disagrees with the catalog, that
// disagreement is a fact worth surfacing rather than smoothing over.
type Descriptor struct {
	Version     string
	ProjectName string
	IDFVersion  string
	Time        string
	Date        string
}

// esp_app_desc_t sits immediately after the 24-byte image header and the 8-byte
// first segment header, i.e. at offset 0x20, and starts with this magic.
const (
	descOffset = 0x20
	descMagic  = 0xABCD5432
	descLen    = 256
)

// ReadDescriptor reads the app descriptor out of an ESP-IDF application image.
func ReadDescriptor(path string) (Descriptor, error) {
	f, err := os.Open(path)
	if err != nil {
		return Descriptor{}, err
	}
	defer f.Close()

	buf := make([]byte, descLen)
	if _, err := f.ReadAt(buf, descOffset); err != nil {
		return Descriptor{}, fmt.Errorf("firmware: reading app descriptor: %w", err)
	}
	if magic := binary.LittleEndian.Uint32(buf[0:4]); magic != descMagic {
		// Not an app image: a merged flash image (which starts with the bootloader),
		// a truncated download, or something else entirely. Refusing here is what
		// stops a node being pointed at a file that will never boot.
		return Descriptor{}, fmt.Errorf(
			"firmware: not an ESP-IDF application image (descriptor magic %#08x); "+
				"a merged flash image is not usable for an update — use the app-only image", magic)
	}
	str := func(off, n int) string {
		b := buf[off : off+n]
		if i := bytes.IndexByte(b, 0); i >= 0 {
			b = b[:i]
		}
		return string(b)
	}
	d := Descriptor{
		Version:     str(16, 32),
		ProjectName: str(48, 32),
		Time:        str(80, 16),
		Date:        str(96, 16),
		IDFVersion:  str(112, 32),
	}
	if d.Version == "" {
		return Descriptor{}, fmt.Errorf("firmware: image declares no version")
	}
	return d, nil
}

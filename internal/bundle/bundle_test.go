package bundle_test

import (
	"bytes"
	"testing"

	"github.com/jescarri/electro-bench/internal/bundle"
)

// Go's reader accepts an archive that is cut off after its last file; tar and other readers do not.
func TestAnArchiveIsComplete(t *testing.T) {
	_, archive, err := bundle.Pack("esp32", bundle.Flash{Mode: "keep", Freq: "keep", Size: "keep"},
		[]bundle.Source{{Offset: 0x1000, Data: []byte("not a multiple of 512")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(archive)%512 != 0 || !bytes.HasSuffix(archive, make([]byte, 1024)) {
		t.Errorf("%d bytes, without the two empty blocks that end a tar archive", len(archive))
	}
}

package blocks

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the frontend's copy of the catalog")

// catalogFile is the catalog the frontend's tests run against: the designer
// works out what a step reads and gives out from it, so it must be the
// catalog the server serves.
const catalogFile = "../../frontend/addon/test/catalog.json"

// TestFrontendCatalog fails when the frontend's copy of the catalog is not
// MustCatalog as JSON; go test ./internal/blocks -run FrontendCatalog -update
// rewrites it.
func TestFrontendCatalog(t *testing.T) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	if err := enc.Encode(MustCatalog()); err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(catalogFile, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	have, err := os.ReadFile(catalogFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, b.Bytes()) {
		t.Errorf("%s is not the catalog the server serves; run go test ./internal/blocks -run FrontendCatalog -update and review the diff", catalogFile)
	}
}

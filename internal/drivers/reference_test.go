package drivers_test

import (
	"os"
	"testing"

	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers"
	"github.com/jescarri/electro-bench/internal/reference"
)

// The reference in docs is the one the jig serves: it comes from the same operations.
func TestTheReferenceInDocsIsCurrent(t *testing.T) {
	c, err := core.New(core.Options{}, drivers.All(drivers.Config{Bench: &benchconfig.Config{}})...)
	if err != nil {
		t.Fatal(err)
	}
	want := reference.Markdown(c.Operations())
	got, err := os.ReadFile("../../docs/reference.md")
	if err != nil || string(got) != want {
		t.Fatalf("docs/reference.md is not the reference of the operations in this build (%v). Run make reference.", err)
	}
}

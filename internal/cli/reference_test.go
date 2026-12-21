package cli_test

import (
	"strings"
	"testing"
)

func TestTheJigServesTheReferenceToTokenHolders(t *testing.T) {
	b := start(t, horn{})
	exit, out := b.jig("", "reference")
	if exit != 0 || !strings.HasPrefix(out, "# Operation reference") || !strings.Contains(out, "\n### horn.blow-hard\n") ||
		!strings.Contains(out, "`jig horn blow-hard`") {
		t.Fatalf("exit %d:\n%s", exit, out)
	}
	b.env["JIG_TOKEN"] = "wrong"
	if exit, out := b.jig("", "reference"); exit != 4 || strings.Contains(out, "horn") {
		t.Errorf("with a wrong token: exit %d %s", exit, out)
	}
}

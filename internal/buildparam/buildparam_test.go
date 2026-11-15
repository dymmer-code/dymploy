package buildparam

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, ok := range []string{"A", "VITE_API_URL", "_x", "a1", "MIGRATE", "dymploy"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1A", "A-B", "A B", "A=B", "ÑA", "DYMPLOY_COMMIT", "DYMPLOY_", "dymploy_x", "Dymploy_Migrate"} {
		if err := ValidName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestValues(t *testing.T) {
	if err := ValidValues(nil); err != nil {
		t.Fatal(err)
	}
	if err := ValidValues(map[string]string{"A": "x", "B": ""}); err != nil {
		t.Fatal(err)
	}
	many := map[string]string{}
	for i := 0; i <= MaxCount; i++ {
		many["P"+strings.Repeat("X", i+1)] = "v"
	}
	for name, m := range map[string]map[string]string{
		"bad name":   {"DYMPLOY_X": "v"},
		"long value": {"A": strings.Repeat("x", MaxValue+1)},
		"too many":   many,
	} {
		if err := ValidValues(m); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

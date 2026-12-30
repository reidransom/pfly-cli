package auth

import (
	"strings"
	"testing"
)

func TestSiteLabelAndRepositoryPath(t *testing.T) {
	for _, tc := range []struct {
		site             string
		label, supported bool
	}{
		{"0", true, true}, {"demo-1", true, true}, {strings.Repeat("x", 63), true, true},
		{"demo-", false, true}, {strings.Repeat("x", 64), false, true},
		{"-demo", false, false}, {"Demo", false, false}, {"a_b", false, false},
		{"", false, false}, {strings.Repeat("x", 65), false, false},
	} {
		if ValidSiteLabel(tc.site) != tc.label || ValidRepositoryPath("/git/"+tc.site+".git") != tc.supported {
			t.Errorf("incorrect site or repository classification: %q", tc.site)
		}
	}
}

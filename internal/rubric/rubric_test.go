package rubric

import "testing"

// pinnedFingerprints guards against silent rubric edits. If you change a
// rubric on purpose, add a new version (v2) instead of editing v1, so stored
// evaluations stay comparable. Only update a pin when the version is new and
// unreleased.
var pinnedFingerprints = map[string]string{
	"v1": "70670079917d",
}

func TestFingerprintsArePinned(t *testing.T) {
	for _, r := range []Rubric{V1} {
		want, ok := pinnedFingerprints[r.Version]
		if !ok {
			t.Fatalf("rubric %s has no pinned fingerprint", r.Version)
		}
		if got := r.Fingerprint(); got != want {
			t.Fatalf("rubric %s fingerprint = %s, pinned %s: bump the version instead of editing a released rubric", r.Version, got, want)
		}
	}
}

func TestRubricIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Current.Criteria {
		if c.ID == "" || c.Question == "" || c.PassWhen == "" || c.FailWhen == "" {
			t.Errorf("criterion %q has empty guidance", c.ID)
		}
		if seen[c.ID] {
			t.Errorf("duplicate criterion id %q", c.ID)
		}
		seen[c.ID] = true
	}
}

func TestVerdictValid(t *testing.T) {
	tests := []struct {
		v    Verdict
		want bool
	}{
		{Pass, true}, {Fail, true}, {NotApplicable, true},
		{"", false}, {"PASS", false}, {"n/a", false},
	}
	for _, tt := range tests {
		if got := tt.v.Valid(); got != tt.want {
			t.Errorf("Verdict(%q).Valid() = %v, want %v", tt.v, got, tt.want)
		}
	}
}

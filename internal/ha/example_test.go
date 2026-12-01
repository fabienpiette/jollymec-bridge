package ha

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// The example dashboard must only reference entity ids the bridge creates,
// in English (the cards) and in French (the substitution list in its header).
func TestExampleDashboardEntityIDs(t *testing.T) {
	src, err := os.ReadFile("../../examples/home-assistant/dashboard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		device string
		lang   stove.Language
		re     *regexp.Regexp
	}{
		{"Pellet stove", stove.English, regexp.MustCompile(`\b(?:climate|number|sensor|button)\.pellet_stove\w*`)},
		{"Poêle", stove.French, regexp.MustCompile(`\b(?:climate|number|sensor|button)\.poele\w*`)},
	} {
		known := map[string]bool{}
		for _, payload := range Discovery(id, c.device, c.lang, 18) {
			var m map[string]any
			_ = json.Unmarshal(payload, &m)
			known[m["default_entity_id"].(string)] = true
		}
		used := map[string]bool{}
		for _, e := range c.re.FindAllString(string(src), -1) {
			used[e] = true
			if !known[e] {
				t.Errorf("%s: example references %s, which the bridge does not create", c.lang, e)
			}
		}
		var missing []string
		for e := range known {
			if !used[e] {
				missing = append(missing, e)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("%s: example never mentions %v", c.lang, missing)
		}
	}
}

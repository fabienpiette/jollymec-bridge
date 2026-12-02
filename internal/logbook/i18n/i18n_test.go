package i18n

import (
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func subset(t *testing.T, a, b []string, name string) {
	set := map[string]bool{}
	for _, k := range b {
		set[k] = true
	}
	for _, k := range a {
		if !set[k] {
			t.Errorf("key %q missing in %s", k, name)
		}
	}
}

func TestFrenchHasEveryEnglishKey(t *testing.T) {
	en, fr := Keys(stove.English), Keys(stove.French)
	if len(en) == 0 {
		t.Fatal("no english keys")
	}
	subset(t, en, fr, "fr")
	subset(t, fr, en, "en")
}

func TestT(t *testing.T) {
	if got := T(stove.French, "nav.journal"); got != "Journal" {
		t.Errorf("fr nav.journal = %q", got)
	}
	if got := T(stove.English, "nav.parts"); got != "Parts" {
		t.Errorf("en nav.parts = %q", got)
	}
	if got := T(stove.English, "no.such.key"); got != "no.such.key" {
		t.Errorf("missing = %q", got)
	}
}

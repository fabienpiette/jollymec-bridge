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

func TestFloat(t *testing.T) {
	// English uses period
	if got := Float(stove.English, 5.2); got != "5.2" {
		t.Errorf("en Float(5.2) = %q", got)
	}
	if got := Float(stove.English, 8.4); got != "8.4" {
		t.Errorf("en Float(8.4) = %q", got)
	}
	// French uses comma
	if got := Float(stove.French, 5.2); got != "5,2" {
		t.Errorf("fr Float(5.2) = %q, want 5,2", got)
	}
	if got := Float(stove.French, 8.4); got != "8,4" {
		t.Errorf("fr Float(8.4) = %q, want 8,4", got)
	}
}

func TestGenericAlarmAdvice(t *testing.T) {
	// Verify generic advice keys exist for both languages
	if got := T(stove.English, "alarm.advice.generic"); got != "Check the stove's display and the manual." {
		t.Errorf("en alarm.advice.generic = %q", got)
	}
	if got := T(stove.French, "alarm.advice.generic"); got != "Vérifier l'écran du poêle et le manuel." {
		t.Errorf("fr alarm.advice.generic = %q", got)
	}
}

// Package i18n holds the logbook's English and French labels.
package i18n

import (
	"fmt"
	"sort"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

var en = map[string]string{
	"nav.journal":  "Journal",
	"nav.parts":    "Parts",
	"nav.tasks":    "Tasks",
	"nav.costs":    "Costs",
	"nav.settings": "Settings",
}

var fr = map[string]string{
	"nav.journal":  "Journal",
	"nav.parts":    "Pièces",
	"nav.tasks":    "Tâches",
	"nav.costs":    "Coûts",
	"nav.settings": "Réglages",
}

func table(lang stove.Language) map[string]string {
	if lang == stove.French {
		return fr
	}
	return en
}

// T returns the label for key, formatted with args; a missing key yields the key.
func T(lang stove.Language, key string, args ...any) string {
	s, ok := table(lang)[key]
	if !ok {
		return key
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

// Keys lists the keys of a language table, sorted.
func Keys(lang stove.Language) []string {
	t := table(lang)
	out := make([]string, 0, len(t))
	for k := range t {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

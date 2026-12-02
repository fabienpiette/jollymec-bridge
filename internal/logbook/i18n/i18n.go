// Package i18n holds the logbook's English and French labels.
package i18n

import (
	"fmt"
	"sort"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

var en = map[string]string{
	"nav.journal":                   "Journal",
	"nav.parts":                     "Parts",
	"nav.tasks":                     "Tasks",
	"nav.costs":                     "Costs",
	"nav.settings":                  "Settings",
	"task.ordinary_service.name":    "Ordinary service",
	"task.body_cleaning.name":       "Stove body cleaning + flame-breaker",
	"task.fume_inspection.name":     "Fume inspection cleaning",
	"task.pellet_tank.name":         "Pellet tank cleaning",
	"task.pellet_tank.notes":        "Also every 500-1000 kg burnt.",
	"task.door_gasket.name":         "Door gasket check",
	"task.technician_service.name":  "Annual technician service",
	"task.technician_service.notes": "Flue, fume pass, fans, igniter, gaskets, safety devices, glass, gear motor. Obligatory yearly.",
	"task.chimney_sweep.name":       "Chimney sweep (flue)",
	"remind.soon":                   "Maintenance soon: %s",
	"remind.soon.body":              "%s is coming up. Mark it done in the logbook once finished.",
	"remind.due":                    "Maintenance due: %s",
	"remind.due.body":               "%s is due now. Mark it done in the logbook once finished.",
}

var fr = map[string]string{
	"nav.journal":                   "Journal",
	"nav.parts":                     "Pièces",
	"nav.tasks":                     "Tâches",
	"nav.costs":                     "Coûts",
	"nav.settings":                  "Réglages",
	"task.ordinary_service.name":    "Entretien ordinaire",
	"task.body_cleaning.name":       "Nettoyage du corps du poêle + brise-flamme",
	"task.fume_inspection.name":     "Nettoyage de l'inspection des fumées",
	"task.pellet_tank.name":         "Nettoyage du réservoir à granulés",
	"task.pellet_tank.notes":        "Aussi tous les 500 à 1000 kg brûlés.",
	"task.door_gasket.name":         "Contrôle du joint de porte",
	"task.technician_service.name":  "Entretien annuel par un technicien",
	"task.technician_service.notes": "Conduit, parcours des fumées, ventilateurs, allumeur, joints, dispositifs de sécurité, vitre, motoréducteur. Obligatoire chaque année.",
	"task.chimney_sweep.name":       "Ramonage (conduit)",
	"remind.soon":                   "Entretien bientôt : %s",
	"remind.soon.body":              "%s approche. Marquez-le comme fait dans le carnet une fois terminé.",
	"remind.due":                    "Entretien à faire : %s",
	"remind.due.body":               "%s est à faire maintenant. Marquez-le comme fait dans le carnet une fois terminé.",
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

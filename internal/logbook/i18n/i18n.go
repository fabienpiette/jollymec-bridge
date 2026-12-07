// Package i18n holds the logbook's English and French labels.
package i18n

import (
	"fmt"
	"sort"
	"strings"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

var en = map[string]string{
	"nav.journal":                   "Journal",
	"nav.parts":                     "Parts",
	"nav.tasks":                     "Tasks",
	"nav.costs":                     "Costs",
	"nav.settings":                  "Settings",
	"type.service":                  "Service",
	"type.cleaning":                 "Cleaning",
	"type.repair":                   "Repair",
	"type.technician":               "Technician",
	"type.chimney_sweep":            "Chimney sweep",
	"type.refill":                   "Refill",
	"type.alarm":                    "Alarm",
	"type.summary":                  "Daily summary",
	"type.note":                     "Note",
	"costs.total":                   "Total",
	"costs.year":                    "Year",
	"costs.type":                    "Type",
	"costs.part":                    "Part",
	"costs.amount":                  "Amount",
	"costs.by_year":                 "By year",
	"costs.by_type":                 "By type",
	"costs.by_part":                 "By part",
	"costs.empty":                   "No costs recorded yet.",
	"costs.empty_hint":              "Add a cost to an entry or to a part installation to see totals here.",
	"costs.aria":                    "Costs per year, total %s.",
	"settings.connection":           "Connection",
	"settings.mqtt":                 "MQTT",
	"settings.bridge":               "Bridge",
	"settings.gotify":               "Gotify",
	"settings.connected":            "connected",
	"settings.disconnected":         "disconnected",
	"settings.online":               "online",
	"settings.offline":              "offline",
	"settings.enabled":              "enabled",
	"settings.disabled":             "disabled",
	"settings.last_message":         "Last message",
	"settings.never":                "never",
	"settings.hours":                "Burning hours",
	"settings.source":               "Source",
	"settings.hours.bridge":         "bridge counter",
	"settings.hours.local":          "counted locally — update the bridge",
	"settings.hours.unknown":        "unknown",
	"settings.storage":              "Data",
	"settings.data_dir":             "Data directory",
	"settings.data_size":            "Size on disk",
	"settings.version":              "Version",
	"settings.backup":               "Download backup",
	"settings.backup_hint":          "A tar.gz archive of the database and all attachment files.",
	"settings.unknown":              "unknown",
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
	"alarm.advice.12":               "Refill the hopper, run LOAD PELLET from the stove's menu to refill the auger, empty the brazier, then reset with Off (stove display, or from Home Assistant).",
	"alarm.advice.13":               "Empty and clean the brazier, check the pellet level, then reset with Off (stove display, or from Home Assistant). Never restart with a dirty brazier.",
	"alarm.advice.generic":          "Check the stove's display and the manual.",
	"alarm.advice.unknown":          "This state code is not in the known table: probably an alarm. Check the stove's display.",
	"alarm.cleared":                 "cleared at %s",
	"refill.full":                   "Hopper filled",
	"refill.bag":                    "+1 bag (%s kg)",
	"refill.bag.nokg":               "+1 bag",
	"refill.level":                  "Level set to %s kg",
	"summary.title":                 "%s h · %s kg · %d alarm(s)",
	"summary.title.nokg":            "%s h · %d alarm(s)",
	"attachment.title":              "Attachments",
	"attachment.none":               "No attachments yet.",
	"attachment.add":                "Add photos or invoices",
	"attachment.upload":             "Upload",
	"attachment.delete":             "Delete",
	"attachment.too_large":          "File too large (maximum %d MB).",
	"attachment.type_not_allowed":   "File type not allowed.",
	"delete":                        "Delete",
}

var fr = map[string]string{
	"nav.journal":                   "Journal",
	"nav.parts":                     "Pièces",
	"nav.tasks":                     "Tâches",
	"nav.costs":                     "Coûts",
	"nav.settings":                  "Réglages",
	"type.service":                  "Entretien",
	"type.cleaning":                 "Nettoyage",
	"type.repair":                   "Réparation",
	"type.technician":               "Technicien",
	"type.chimney_sweep":            "Ramonage",
	"type.refill":                   "Rechargement",
	"type.alarm":                    "Alarme",
	"type.summary":                  "Résumé du jour",
	"type.note":                     "Note",
	"costs.total":                   "Total",
	"costs.year":                    "Année",
	"costs.type":                    "Type",
	"costs.part":                    "Pièce",
	"costs.amount":                  "Montant",
	"costs.by_year":                 "Par année",
	"costs.by_type":                 "Par type",
	"costs.by_part":                 "Par pièce",
	"costs.empty":                   "Aucun coût enregistré pour le moment.",
	"costs.empty_hint":              "Ajoutez un coût à une entrée ou à une installation de pièce pour voir les totaux ici.",
	"costs.aria":                    "Coûts par année, total %s.",
	"settings.connection":           "Connexion",
	"settings.mqtt":                 "MQTT",
	"settings.bridge":               "Passerelle",
	"settings.gotify":               "Gotify",
	"settings.connected":            "connecté",
	"settings.disconnected":         "déconnecté",
	"settings.online":               "en ligne",
	"settings.offline":              "hors ligne",
	"settings.enabled":              "activé",
	"settings.disabled":             "désactivé",
	"settings.last_message":         "Dernier message",
	"settings.never":                "jamais",
	"settings.hours":                "Heures de chauffe",
	"settings.source":               "Source",
	"settings.hours.bridge":         "compteur de la passerelle",
	"settings.hours.local":          "compté localement — mettez à jour la passerelle",
	"settings.hours.unknown":        "inconnu",
	"settings.storage":              "Données",
	"settings.data_dir":             "Répertoire des données",
	"settings.data_size":            "Taille sur disque",
	"settings.version":              "Version",
	"settings.backup":               "Télécharger la sauvegarde",
	"settings.backup_hint":          "Une archive tar.gz de la base de données et de toutes les pièces jointes.",
	"settings.unknown":              "inconnue",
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
	"alarm.advice.12":               "Remplir la trémie, lancer LOAD PELLET (chargement pellet) dans le menu du poêle pour remplir la vis, vider le brasier, puis réarmer avec Off (écran du poêle, ou depuis Home Assistant).",
	"alarm.advice.13":               "Vider et nettoyer le brasier, vérifier le niveau de pellets, puis réarmer avec Off (écran du poêle, ou depuis Home Assistant). Ne jamais rallumer avec un brasier sale.",
	"alarm.advice.generic":          "Vérifier l'écran du poêle et le manuel.",
	"alarm.advice.unknown":          "Ce code d'état est absent de la table connue : probablement une alarme. Vérifier l'écran du poêle.",
	"alarm.cleared":                 "acquittée à %s",
	"refill.full":                   "Trémie remplie",
	"refill.bag":                    "+1 sac (%s kg)",
	"refill.bag.nokg":               "+1 sac",
	"refill.level":                  "Niveau réglé à %s kg",
	"summary.title":                 "%s h · %s kg · %d alarme(s)",
	"summary.title.nokg":            "%s h · %d alarme(s)",
	"attachment.title":              "Pièces jointes",
	"attachment.none":               "Aucune pièce jointe.",
	"attachment.add":                "Ajouter des photos ou des factures",
	"attachment.upload":             "Envoyer",
	"attachment.delete":             "Supprimer",
	"attachment.too_large":          "Fichier trop volumineux (maximum %d Mo).",
	"attachment.type_not_allowed":   "Type de fichier non autorisé.",
	"delete":                        "Supprimer",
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

// Float formats v with one decimal place, using a comma for French.
func Float(lang stove.Language, v float64) string {
	if lang == stove.French {
		return strings.ReplaceAll(fmt.Sprintf("%.1f", v), ".", ",")
	}
	return fmt.Sprintf("%.1f", v)
}

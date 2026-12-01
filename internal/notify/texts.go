package notify

import "github.com/fabienpiette/jollymec-bridge/internal/stove"

// texts holds the message templates; %s first is always the device name.
type texts struct {
	unreachable, unreachableBody string         // device; device, duration
	back, backBody               string         // device; state, room
	mqttDown, mqttDownBody       string         // device; duration
	mqttBack, mqttBackBody       string         // device; –
	ignition, ignitionBody       string         // device; –
	unknown, unknownBody         string         // device, code; code
	alarm, alarmBody             string         // device, label; code
	alarmAdvice                  map[int]string // per alarm code, appended to alarmBody
	pelletsLow, pelletsLowBody   string         // device; kg, hoursLeft part ("" when unknown)
	hoursLeft                    string         // hours
	pelletsCritical              string         // device
	pelletsCriticalBody          string         // kg
	service, serviceBody         string         // device; –
	gaveUp, gaveUpBody           string         // device; command
	budget, budgetBody           string         // device; command
	lit, litBody                 string         // device; setpoint, room
	off, offBody                 string         // device; room
}

var catalog = map[stove.Language]texts{
	stove.English: {
		unreachable: "%s: unreachable", unreachableBody: "No reading from the stove for %s. Check its Wi-Fi module and the bridge.",
		back: "%s: reachable again", backBody: "The stove answers again (%s, room %.1f °C).",
		mqttDown: "%s: MQTT broker unreachable", mqttDownBody: "The bridge has lost the MQTT broker for %s: Home Assistant no longer sees the stove.",
		mqttBack: "%s: MQTT broker back", mqttBackBody: "Home Assistant sees the stove again.",
		ignition: "%s: ignition stopped", ignitionBody: "The stove went from ignition to Off without lighting: failed ignition, or switched off by hand during ignition.",
		unknown: "%s: unknown state %d", unknownBody: "The stove reports state code %d, which is not in the known table: probably an alarm. Check the stove's display.",
		alarm: "%s: alarm %s", alarmBody: "The stove stopped in alarm (state code %d).",
		alarmAdvice: map[int]string{
			12: "Refill the hopper, run LOAD PELLET from the stove's menu to refill the auger, empty the brazier, then reset with Off (stove display, or from Home Assistant).",
			13: "Empty and clean the brazier, check the pellet level, then reset with Off (stove display, or from Home Assistant). Never restart with a dirty brazier.",
		},
		pelletsLow: "%s: pellets low", pelletsLowBody: "About %s kg left (estimate)%s. Refill the hopper.",
		hoursLeft:       ", about %s h at the current power",
		pelletsCritical: "%s: pellets nearly empty", pelletsCriticalBody: "About %s kg left (estimate). Refill before it runs out, or the stove stops in alarm and the brazier needs cleaning.",
		service: "%s: service due", serviceBody: "The service interval (burning hours) is reached. Service the stove as its manual says, then press \"Service done\".",
		gaveUp: "%s: command not applied", gaveUpBody: "The stove never acknowledged %s.",
		budget: "%s: daily EEPROM limit reached", budgetBody: "Daily limit of setpoint/power changes reached: %s was not sent. Changes resume tomorrow; on/off still works.",
		lit: "%s: lit", litBody: "The stove is burning (setpoint %.1f °C, room %.1f °C).",
		off: "%s: switched off", offBody: "Room %.1f °C.",
	},
	stove.French: {
		unreachable: "%s : injoignable", unreachableBody: "Aucune lecture du poêle depuis %s. Vérifier son module Wi-Fi et le bridge.",
		back: "%s : de nouveau joignable", backBody: "Le poêle répond à nouveau (%s, ambiante %.1f °C).",
		mqttDown: "%s : broker MQTT injoignable", mqttDownBody: "Le bridge a perdu le broker MQTT depuis %s : Home Assistant ne voit plus le poêle.",
		mqttBack: "%s : broker MQTT rétabli", mqttBackBody: "Home Assistant voit de nouveau le poêle.",
		ignition: "%s : allumage interrompu", ignitionBody: "Le poêle est passé d'Allumage à Off sans s'allumer : échec d'allumage, ou arrêt manuel pendant l'allumage.",
		unknown: "%s : état inconnu %d", unknownBody: "Le poêle indique le code d'état %d, absent de la table connue : probablement une alarme. Vérifier l'écran du poêle.",
		alarm: "%s : alarme %s", alarmBody: "Le poêle s'est arrêté en alarme (code d'état %d).",
		alarmAdvice: map[int]string{
			12: "Remplir la trémie, lancer LOAD PELLET (chargement pellet) dans le menu du poêle pour remplir la vis, vider le brasier, puis réarmer avec Off (écran du poêle, ou depuis Home Assistant).",
			13: "Vider et nettoyer le brasier, vérifier le niveau de pellets, puis réarmer avec Off (écran du poêle, ou depuis Home Assistant). Ne jamais rallumer avec un brasier sale.",
		},
		pelletsLow: "%s : pellets bas", pelletsLowBody: "Environ %s kg restants (estimation)%s. Remplir la trémie.",
		hoursLeft:       ", environ %s h à la puissance actuelle",
		pelletsCritical: "%s : pellets presque vides", pelletsCriticalBody: "Environ %s kg restants (estimation). Remplir avant l'arrêt, sinon alarme Finit pellet et nettoyage du brasier.",
		service: "%s : entretien ordinaire", serviceBody: "Intervalle d'entretien atteint (heures de fonctionnement). Entretien selon le manuel du poêle, puis « Entretien fait ».",
		gaveUp: "%s : commande non appliquée", gaveUpBody: "Le poêle n'a jamais acquitté %s.",
		budget: "%s : limite EEPROM du jour atteinte", budgetBody: "Limite quotidienne de changements de consigne/puissance atteinte : %s n'a pas été envoyé. Reprise demain ; marche/arrêt fonctionne toujours.",
		lit: "%s : allumé", litBody: "Le poêle chauffe (consigne %.1f °C, ambiante %.1f °C).",
		off: "%s : éteint", offBody: "Ambiante %.1f °C.",
	},
}

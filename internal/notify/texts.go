package notify

import "github.com/fabienpiette/jollymec-bridge/internal/stove"

// texts holds the message templates; %s first is always the device name.
type texts struct {
	unreachable, unreachableBody string // device; device, duration
	back, backBody               string // device; state, room
	mqttDown, mqttDownBody       string // device; duration
	mqttBack, mqttBackBody       string // device; –
	ignition, ignitionBody       string // device; –
	unknown, unknownBody         string // device, code; code
	alarm, alarmBody             string // device, label; code
	gaveUp, gaveUpBody           string // device; command
	budget, budgetBody           string // device; command
	lit, litBody                 string // device; setpoint, room
	off, offBody                 string // device; room
}

var catalog = map[stove.Language]texts{
	stove.English: {
		unreachable: "%s: unreachable", unreachableBody: "No reading from the stove for %s. Check its Wi-Fi module and the bridge.",
		back: "%s: reachable again", backBody: "The stove answers again (%s, room %.1f °C).",
		mqttDown: "%s: MQTT broker unreachable", mqttDownBody: "The bridge has lost the MQTT broker for %s: Home Assistant no longer sees the stove.",
		mqttBack: "%s: MQTT broker back", mqttBackBody: "Home Assistant sees the stove again.",
		ignition: "%s: ignition stopped", ignitionBody: "The stove went from ignition to Off without lighting: failed ignition, or switched off by hand during ignition.",
		unknown: "%s: unknown state %d", unknownBody: "The stove reports state code %d, which is not in the known table: probably an alarm. Check the stove's display.",
		alarm: "%s: alarm %s", alarmBody: "The stove stopped in alarm (state code %d). Fix the cause, then reset it from the stove's display.",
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
		alarm: "%s : alarme %s", alarmBody: "Le poêle s'est arrêté en alarme (code d'état %d). Corriger la cause, puis réarmer depuis l'écran du poêle.",
		gaveUp: "%s : commande non appliquée", gaveUpBody: "Le poêle n'a jamais acquitté %s.",
		budget: "%s : limite EEPROM du jour atteinte", budgetBody: "Limite quotidienne de changements de consigne/puissance atteinte : %s n'a pas été envoyé. Reprise demain ; marche/arrêt fonctionne toujours.",
		lit: "%s : allumé", litBody: "Le poêle chauffe (consigne %.1f °C, ambiante %.1f °C).",
		off: "%s : éteint", offBody: "Ambiante %.1f °C.",
	},
}

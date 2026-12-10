package reminders

import (
	"context"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
)

const (
	pelletLowDays   = 14
	pelletRearmDays = 21
	// kPelletsLow holds the purchase the low-stock message was sent for.
	kPelletsLow = "remind:pellets_low"
)

// PelletStock is the pellets left, as far as known.
type PelletStock struct {
	Bags     int
	DaysLeft *float64 // nil: unknown, never notified
	Purchase string   // identifies the latest purchase
}

// CheckPellets sends one message per purchase when less than 14 days are
// left. A stock back above 21 days re-arms it, so a corrected miscount does
// not silence the next real alert.
func (n *Notifier) CheckPellets(ctx context.Context, st PelletStock) error {
	if n.sender == nil || st.DaysLeft == nil {
		return nil
	}
	sent, ok, err := n.kv.GetKV(ctx, kPelletsLow)
	if err != nil {
		return err
	}
	ok = ok && sent != ""
	days := *st.DaysLeft
	key := "purchase:" + st.Purchase
	if days >= pelletRearmDays && ok {
		return n.kv.SetKV(ctx, kPelletsLow, "")
	}
	if days >= pelletLowDays || (ok && sent == key) {
		return nil
	}
	// Record first, as for the tasks.
	if err := n.kv.SetKV(ctx, kPelletsLow, key); err != nil {
		return err
	}
	n.sender.Notify(notify.Message{
		Title:    i18n.T(n.lang, "pellets.alert.title"),
		Body:     i18n.T(n.lang, "pellets.alert.body", i18n.Bags(n.lang, st.Bags), int(days)),
		Priority: prioritySoon,
	})
	return nil
}

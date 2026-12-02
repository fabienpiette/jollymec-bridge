package reminders

import (
	"context"
	"fmt"
	"strconv"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// Gotify priorities for reminder messages.
const (
	prioritySoon = 4
	priorityDue  = 6
)

// Sender delivers a reminder message (fire and forget).
type Sender interface {
	Notify(notify.Message)
}

// Notifier sends one message per state per task cycle. A cycle ends when the
// task is marked done (LastDoneAt changes); the sent state lives in the kv
// table, so restarts do not resend.
type Notifier struct {
	store  *store.Store
	sender Sender // nil: reminders only show in the UI
	lang   stove.Language
}

// NewNotifier returns a notifier; snd may be nil (no Gotify configured).
func NewNotifier(s *store.Store, snd Sender, lang stove.Language) *Notifier {
	return &Notifier{store: s, sender: snd, lang: lang}
}

func cycleKey(t store.Task) string {
	cycle := "never"
	if t.LastDoneAt != nil {
		cycle = strconv.FormatInt(t.LastDoneAt.Unix(), 10)
	}
	return fmt.Sprintf("remind:%d:%s", t.ID, cycle)
}

// Check notifies every enabled task whose state got worse than what was
// already sent in its cycle. OK to Due sends only the due message; Due back
// to Soon in the same cycle sends nothing.
func (n *Notifier) Check(ctx context.Context, statuses []Status) error {
	if n.sender == nil {
		return nil
	}
	for _, st := range statuses {
		if !st.Task.Enabled || st.State.rank() == 0 {
			continue
		}
		key := cycleKey(st.Task)
		sent, _, err := n.store.GetKV(ctx, key)
		if err != nil {
			return err
		}
		if State(sent).rank() >= st.State.rank() {
			continue
		}
		// Record first: a failed write must not turn into a message every check.
		if err := n.store.SetKV(ctx, key, string(st.State)); err != nil {
			return err
		}
		prio := prioritySoon
		if st.State == Due {
			prio = priorityDue
		}
		name := st.Task.Name
		n.sender.Notify(notify.Message{
			Title:    i18n.T(n.lang, "remind."+string(st.State), name),
			Body:     i18n.T(n.lang, "remind."+string(st.State)+".body", name),
			Priority: prio,
		})
	}
	return nil
}

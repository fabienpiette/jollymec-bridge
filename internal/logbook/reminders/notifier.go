package reminders

import (
	"context"
	"errors"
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

// kvStore is the part of the store the notifier uses (*store.Store).
type kvStore interface {
	GetKV(ctx context.Context, key string) (string, bool, error)
	SetKV(ctx context.Context, key, value string) error
	Stock(ctx context.Context, partID int64) (int, error)
}

// Sender delivers a reminder message (fire and forget).
type Sender interface {
	Notify(notify.Message)
}

// Notifier sends one message per state per task cycle. A cycle ends when the
// task is marked done (LastDoneAt changes); the sent state lives in the kv
// table, so restarts do not resend.
type Notifier struct {
	kv     kvStore
	sender Sender // nil: reminders only show in the UI
	lang   stove.Language
}

// NewNotifier returns a notifier; snd may be nil (no Gotify configured).
func NewNotifier(s *store.Store, snd Sender, lang stove.Language) *Notifier {
	return &Notifier{kv: s, sender: snd, lang: lang}
}

func cycleKey(t store.Task) string {
	cycle := "never"
	if t.LastDoneAt != nil {
		cycle = strconv.FormatInt(t.LastDoneAt.Unix(), 10)
	}
	return fmt.Sprintf("remind:%d:%s", t.ID, cycle)
}

// Check notifies every enabled task whose state got worse than what was
// already sent in its cycle; a failing task does not stop the others (the
// errors are joined). OK to Due sends only the due message; Due back
// to Soon in the same cycle sends nothing.
func (n *Notifier) Check(ctx context.Context, statuses []Status) error {
	if n.sender == nil {
		return nil
	}
	var errs []error
	for _, st := range statuses {
		if err := n.check(ctx, st); err != nil {
			errs = append(errs, fmt.Errorf("reminder for task %d: %w", st.Task.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (n *Notifier) check(ctx context.Context, st Status) error {
	if !st.Task.Enabled || st.State.rank() == 0 {
		return nil
	}
	key := cycleKey(st.Task)
	sent, _, err := n.kv.GetKV(ctx, key)
	if err != nil {
		return err
	}
	if State(sent).rank() >= st.State.rank() {
		return nil
	}
	// Record first: a failed write must not turn into a message every check.
	if err := n.kv.SetKV(ctx, key, string(st.State)); err != nil {
		return err
	}
	prio := prioritySoon
	if st.State == Due {
		prio = priorityDue
	}
	name := st.Task.Name
	body := i18n.T(n.lang, "remind."+string(st.State)+".body", name)
	if st.Task.PartID != nil {
		// "Do I have a spare?" is the question a reminder raises.
		if stock, err := n.kv.Stock(ctx, *st.Task.PartID); err == nil {
			if stock > 0 {
				body += " " + i18n.T(n.lang, "stock.count", stock) + "."
			} else {
				body += " " + i18n.T(n.lang, "stock.none") + "."
			}
		}
	}
	n.sender.Notify(notify.Message{
		Title:    i18n.T(n.lang, "remind."+string(st.State), name),
		Body:     body,
		Priority: prio,
	})
	return nil
}

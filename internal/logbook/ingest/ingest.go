// Package ingest turns the bridge's MQTT messages into logbook entries:
// alarms, refills, services and a daily summary, plus the burning-hours clock
// and the day statistics.
//
// Retained messages are redelivered on every (re)connect, so every decision
// is compared with a checkpoint kept in the store's kv table: a restart never
// duplicates an alarm or counts the same hours twice.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/counters"
	"github.com/fabienpiette/jollymec-bridge/internal/ha"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// kv checkpoints.
const (
	kLastCode      = "ingest.last_code"
	kAlarmEntry    = "ingest.alarm_entry"
	kHoursLastRaw  = "ingest.hours_last_raw"
	kHoursOffset   = "ingest.hours_offset"
	kKgLastRaw     = "ingest.kg_last_raw"
	kSummaryDay    = "ingest.summary_day"
	kServiceSeeded = "ingest.service_seeded"
	kHoursLocal    = "ingest.hours_local"
	kFirstRunHours = "first_run_hours"
)

const (
	// maxGap is the longest interval between two state readings that is
	// integrated into local hours (same rule as the bridge).
	maxGap = 15 * time.Minute
	// echoWindow is how long a set/service done is taken as our own echo.
	echoWindow = 10 * time.Second
	// maxCatchUp is the number of missed days Tick summarizes at most.
	maxCatchUp = 7
	// serviceTask is the builtin key of the ordinary-service task.
	serviceTask = "ordinary_service"
)

// Config selects the stove and how entries are labelled and bucketed.
type Config struct {
	ModuleID string
	Lang     stove.Language
	Loc      *time.Location // nil: time.Local
}

// Status is what the ingest knows about the bridge.
type Status struct {
	BridgeOnline bool
	LastMessage  time.Time
}

type reading struct {
	code int
	at   time.Time
}

// Ingest handles the bridge's messages. Its methods are safe for concurrent use.
type Ingest struct {
	s       *store.Store
	cfg     Config
	publish func(topic string, payload []byte) error
	clock   func() time.Time

	mu             sync.Mutex
	onHours        func()
	status         Status
	bagKg          *float64
	pendingService *float64 // pellets service_hours waiting for the counters
	last           reading
	hasLast        bool
	publishedAt    time.Time
}

// New returns an ingest writing to s; publish sends MQTT messages.
func New(s *store.Store, cfg Config, publish func(topic string, payload []byte) error) *Ingest {
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	return &Ingest{s: s, cfg: cfg, publish: publish, clock: time.Now}
}

// Topics lists the topics to subscribe to.
func (i *Ingest) Topics() []string {
	return []string{
		ha.StateTopic(i.cfg.ModuleID),
		ha.CountersTopic(i.cfg.ModuleID),
		ha.PelletsTopic(i.cfg.ModuleID),
		ha.CommandPrefix(i.cfg.ModuleID) + "pellets",
		ha.CommandPrefix(i.cfg.ModuleID) + "service",
		ha.BridgeStatusTopic,
	}
}

// OnHoursChanged sets a hook called (outside any lock) after the burning
// hours changed, so reminders can be re-checked.
func (i *Ingest) OnHoursChanged(f func()) {
	i.mu.Lock()
	i.onHours = f
	i.mu.Unlock()
}

// Status reports the bridge's availability and the last message time.
func (i *Ingest) Status() Status {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.status
}

// Handle processes one message received at now.
func (i *Ingest) Handle(ctx context.Context, topic string, payload []byte, now time.Time) error {
	i.mu.Lock()
	changed, err := i.handle(ctx, topic, payload, now)
	f := i.onHours
	i.mu.Unlock()
	if changed && f != nil {
		f()
	}
	return err
}

func (i *Ingest) handle(ctx context.Context, topic string, payload []byte, now time.Time) (bool, error) {
	id := i.cfg.ModuleID
	switch topic {
	case ha.StateTopic(id):
		i.status.LastMessage = now
		return i.onState(ctx, payload, now)
	case ha.CountersTopic(id):
		i.status.LastMessage = now
		return i.onCounters(ctx, payload, now)
	case ha.PelletsTopic(id):
		i.status.LastMessage = now
		return false, i.onPellets(ctx, payload)
	case ha.CommandPrefix(id) + "pellets":
		i.status.LastMessage = now
		return false, i.onRefill(ctx, payload, now)
	case ha.CommandPrefix(id) + "service":
		i.status.LastMessage = now
		return false, i.onService(ctx, payload, now)
	case ha.BridgeStatusTopic:
		i.status.LastMessage = now
		i.status.BridgeOnline = strings.TrimSpace(string(payload)) == "online"
	}
	return false, nil
}

func isAlarm(code int) bool { return stove.IsAlarm(code) || !stove.IsKnownCode(code) }

func (i *Ingest) onState(ctx context.Context, payload []byte, now time.Time) (bool, error) {
	var p struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return false, fmt.Errorf("state: %w", err)
	}
	if p.Code == nil {
		return false, errors.New("state: no code")
	}
	code := *p.Code
	changed, err := i.integrateLocal(ctx, code, now)
	if err != nil {
		return changed, err
	}
	lastStr, ok, err := i.s.GetKV(ctx, kLastCode)
	if err != nil {
		return changed, err
	}
	if ok && lastStr == strconv.Itoa(code) {
		return changed, nil // retained replay or steady state
	}
	if ok {
		if last, err := strconv.Atoi(lastStr); err == nil && isAlarm(last) {
			if err := i.clearAlarm(ctx, now); err != nil {
				return changed, err
			}
		}
	}
	if isAlarm(code) {
		if err := i.openAlarm(ctx, code, now); err != nil {
			return changed, err
		}
	}
	return changed, i.s.SetKV(ctx, kLastCode, strconv.Itoa(code))
}

func (i *Ingest) openAlarm(ctx context.Context, code int, now time.Time) error {
	key := "alarm.advice.unknown"
	if stove.IsAlarm(code) {
		key = "alarm.advice." + strconv.Itoa(code)
		if i18n.T(i.cfg.Lang, key) == key {
			key = "alarm.advice.generic"
		}
	}
	h, _, err := i.hours(ctx)
	if err != nil {
		return err
	}
	eid, err := i.s.AddEntry(ctx, store.Entry{At: now, Type: store.TypeAlarm, Title: stove.StateText(code, i.cfg.Lang),
		Notes: i18n.T(i.cfg.Lang, key), Source: "auto", BurnHoursAt: h})
	if err != nil {
		return err
	}
	return i.s.SetKV(ctx, kAlarmEntry, strconv.FormatInt(eid, 10))
}

func (i *Ingest) clearAlarm(ctx context.Context, now time.Time) error {
	v, ok, err := i.s.GetKV(ctx, kAlarmEntry)
	if err != nil || !ok || v == "" {
		return err
	}
	eid, err := strconv.ParseInt(v, 10, 64)
	if err == nil {
		e, err := i.s.Entry(ctx, eid)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			if e.Notes != "" {
				e.Notes += "\n"
			}
			e.Notes += i18n.T(i.cfg.Lang, "alarm.cleared", now.In(i.cfg.Loc).Format("15:04"))
			if err := i.s.UpdateEntry(ctx, e); err != nil {
				return err
			}
		}
	}
	return i.s.SetKV(ctx, kAlarmEntry, "")
}

// integrateLocal adds burning time between state readings to the local
// hours, as long as the bridge's counters are unknown.
func (i *Ingest) integrateLocal(ctx context.Context, code int, now time.Time) (bool, error) {
	prev, had := i.last, i.hasLast
	i.last, i.hasLast = reading{code: code, at: now}, true
	if _, ok, err := i.s.GetKV(ctx, kHoursLastRaw); err != nil || ok {
		return false, err
	}
	if !had || !pellets.Burning(prev.code) {
		return false, nil
	}
	dt := now.Sub(prev.at)
	if dt <= 0 || dt > maxGap {
		return false, nil
	}
	cur, _, err := i.getFloat(ctx, kHoursLocal)
	if err != nil {
		return false, err
	}
	h := dt.Hours()
	if err := i.setFloat(ctx, kHoursLocal, cur+h); err != nil {
		return false, err
	}
	if err := i.setFirstRunHours(ctx, cur); err != nil {
		return true, err
	}
	return true, i.s.AddDayStats(ctx, i.day(now), h, 0)
}

func (i *Ingest) onCounters(ctx context.Context, payload []byte, now time.Time) (bool, error) {
	var c counters.Counters
	if err := json.Unmarshal(payload, &c); err != nil {
		return false, fmt.Errorf("counters: %w", err)
	}
	if c.BagKg > 0 {
		v := c.BagKg
		i.bagKg = &v
	}
	raw, kg := c.BurnHoursTotal, c.KgTotal
	lastRaw, ok, err := i.getFloat(ctx, kHoursLastRaw)
	if err != nil {
		return false, err
	}
	offset, _, err := i.getFloat(ctx, kHoursOffset)
	if err != nil {
		return false, err
	}
	changed := !ok
	if ok {
		// Checkpoints first: on a crash, hours are lost rather than counted twice.
		dh := raw - lastRaw
		if dh < 0 { // the bridge's counter was reset
			offset += lastRaw
			if err := i.setFloat(ctx, kHoursOffset, offset); err != nil {
				return false, err
			}
			dh = raw
		}
		lastKg, kok, err := i.getFloat(ctx, kKgLastRaw)
		if err != nil {
			return false, err
		}
		dkg := 0.0
		if kok {
			if dkg = kg - lastKg; dkg < 0 {
				dkg = kg
			}
		}
		if err := i.setCounterCheckpoints(ctx, raw, kg); err != nil {
			return false, err
		}
		if dh > 0 || dkg > 0 {
			if err := i.s.AddDayStats(ctx, i.day(now), dh, dkg); err != nil {
				return false, err
			}
		}
		changed = dh != 0
	} else {
		// First counters message: check if we have local hours to transition from.
		local, hasLocal, err := i.getFloat(ctx, kHoursLocal)
		if err != nil {
			return false, err
		}
		if hasLocal {
			// Set offset so Hours() = raw + offset = local (continues monotonically).
			// offset may be negative if raw > local.
			offset = local - raw
			if err := i.setFloat(ctx, kHoursOffset, offset); err != nil {
				return false, err
			}
		}
		if err := i.setCounterCheckpoints(ctx, raw, kg); err != nil {
			return false, err
		}
	}
	if err := i.setFirstRunHours(ctx, raw+offset); err != nil {
		return changed, err
	}
	return changed, i.seedService(ctx)
}

func (i *Ingest) setCounterCheckpoints(ctx context.Context, hours, kg float64) error {
	if err := i.setFloat(ctx, kHoursLastRaw, hours); err != nil {
		return err
	}
	return i.setFloat(ctx, kKgLastRaw, kg)
}

func (i *Ingest) onPellets(ctx context.Context, payload []byte) error {
	var p struct {
		ServiceHours *float64 `json:"service_hours"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("pellets: %w", err)
	}
	if p.ServiceHours == nil {
		return nil
	}
	i.pendingService = p.ServiceHours
	return i.seedService(ctx)
}

// seedService sets the never-done ordinary-service task's last-done hours
// from the bridge's "hours since service", once, when the counters are known.
func (i *Ingest) seedService(ctx context.Context) error {
	if i.pendingService == nil {
		return nil
	}
	if _, seeded, err := i.s.GetKV(ctx, kServiceSeeded); err != nil || seeded {
		if seeded {
			i.pendingService = nil
		}
		return err
	}
	h, src, err := i.hours(ctx)
	if err != nil || src != "bridge" {
		return err // wait for the counters
	}
	t, err := i.s.TaskByBuiltin(ctx, serviceTask)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	case t.LastDoneAt == nil && t.LastDoneHours == nil:
		v := math.Max(0, *h-*i.pendingService)
		t.LastDoneHours = &v
		if err := i.s.UpdateTask(ctx, t); err != nil {
			return err
		}
	}
	i.pendingService = nil
	return i.s.SetKV(ctx, kServiceSeeded, "1")
}

func fmtKg(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func (i *Ingest) onRefill(ctx context.Context, payload []byte, now time.Time) error {
	lang := i.cfg.Lang
	var title string
	switch v := strings.TrimSpace(string(payload)); v {
	case "full":
		title = i18n.T(lang, "refill.full")
	case "bag":
		title = i18n.T(lang, "refill.bag.nokg")
		if i.bagKg != nil {
			title = i18n.T(lang, "refill.bag", fmtKg(*i.bagKg))
		}
	default:
		kg, err := strconv.ParseFloat(v, 64)
		if err != nil || kg < 0 || math.IsInf(kg, 0) || math.IsNaN(kg) {
			return fmt.Errorf("set/pellets %q: want full, bag or a level in kg", v)
		}
		title = i18n.T(lang, "refill.level", fmtKg(kg))
	}
	h, _, err := i.hours(ctx)
	if err != nil {
		return err
	}
	_, err = i.s.AddEntry(ctx, store.Entry{At: now, Type: store.TypeRefill, Title: title, Source: "auto", BurnHoursAt: h})
	return err
}

func (i *Ingest) onService(ctx context.Context, payload []byte, now time.Time) error {
	if strings.TrimSpace(string(payload)) != "done" {
		return nil
	}
	if !i.publishedAt.IsZero() {
		if d := now.Sub(i.publishedAt); d > -echoWindow && d < echoWindow {
			i.publishedAt = time.Time{}
			return nil // our own echo
		}
	}
	h, _, err := i.hours(ctx)
	if err != nil {
		return err
	}
	e := store.Entry{At: now, Type: store.TypeService, Title: i18n.T(i.cfg.Lang, "task."+serviceTask+".name"),
		Source: "auto", BurnHoursAt: h}
	t, err := i.s.TaskByBuiltin(ctx, serviceTask)
	if errors.Is(err, store.ErrNotFound) {
		_, err = i.s.AddEntry(ctx, e)
		return err
	}
	if err != nil {
		return err
	}
	_, err = i.s.MarkDone(ctx, t.ID, e, h)
	return err
}

// PublishServiceDone sends set/service done (after the UI marked the
// ordinary service done) and ignores its echo for 10 s.
func (i *Ingest) PublishServiceDone() error {
	i.mu.Lock()
	prev := i.publishedAt
	i.publishedAt = i.clock()
	i.mu.Unlock()
	if err := i.publish(ha.CommandPrefix(i.cfg.ModuleID)+"service", []byte("done")); err != nil {
		i.mu.Lock()
		i.publishedAt = prev
		i.mu.Unlock()
		return err
	}
	return nil
}

// Hours returns the burning-hours clock: the bridge's counters (with the
// reset offset), else the hours integrated locally, else nil.
func (i *Ingest) Hours() (hours *float64, source string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	h, src, err := i.hours(context.Background())
	if err != nil {
		return nil, ""
	}
	return h, src
}

func (i *Ingest) hours(ctx context.Context) (*float64, string, error) {
	raw, ok, err := i.getFloat(ctx, kHoursLastRaw)
	if err != nil {
		return nil, "", err
	}
	if ok {
		off, _, err := i.getFloat(ctx, kHoursOffset)
		if err != nil {
			return nil, "", err
		}
		v := raw + off
		return &v, "bridge", nil
	}
	local, ok, err := i.getFloat(ctx, kHoursLocal)
	if err != nil || !ok {
		return nil, "", err
	}
	return &local, "local", nil
}

// FirstRunHours is the burning hours when the logbook first knew them, or nil.
func (i *Ingest) FirstRunHours() *float64 {
	i.mu.Lock()
	defer i.mu.Unlock()
	v, ok, err := i.getFloat(context.Background(), kFirstRunHours)
	if err != nil || !ok {
		return nil
	}
	return &v
}

func (i *Ingest) setFirstRunHours(ctx context.Context, v float64) error {
	if _, ok, err := i.s.GetKV(ctx, kFirstRunHours); err != nil || ok {
		return err
	}
	return i.setFloat(ctx, kFirstRunHours, v)
}

func (i *Ingest) getFloat(ctx context.Context, key string) (float64, bool, error) {
	s, ok, err := i.s.GetKV(ctx, key)
	if err != nil || !ok {
		return 0, false, err
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false, fmt.Errorf("kv %s: %w", key, err)
	}
	return v, true, nil
}

func (i *Ingest) setFloat(ctx context.Context, key string, v float64) error {
	return i.s.SetKV(ctx, key, strconv.FormatFloat(v, 'g', -1, 64))
}

func (i *Ingest) day(t time.Time) string { return t.In(i.cfg.Loc).Format(time.DateOnly) }

// Tick writes the daily summary of each local day before now not yet
// summarized (the days missed since the last one, at most 7), for the days
// the stove burned.
func (i *Ingest) Tick(ctx context.Context, now time.Time) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	loc := i.cfg.Loc
	local := now.In(loc)
	// Civil dates in UTC: AddDate never meets a DST shift.
	yesterday := time.Date(local.Year(), local.Month(), local.Day()-1, 0, 0, 0, 0, time.UTC)
	start := yesterday
	if v, ok, err := i.s.GetKV(ctx, kSummaryDay); err != nil {
		return err
	} else if ok {
		if d, err := time.Parse(time.DateOnly, v); err == nil {
			start = d.AddDate(0, 0, 1)
		}
	}
	if oldest := yesterday.AddDate(0, 0, 1-maxCatchUp); start.Before(oldest) {
		start = oldest
	}
	for d := start; !d.After(yesterday); d = d.AddDate(0, 0, 1) {
		if err := i.summarize(ctx, d); err != nil {
			return err
		}
		if err := i.s.SetKV(ctx, kSummaryDay, d.Format(time.DateOnly)); err != nil {
			return err
		}
	}
	return nil
}

func (i *Ingest) summarize(ctx context.Context, d time.Time) error {
	loc, lang := i.cfg.Loc, i.cfg.Lang
	st, err := i.s.DayStat(ctx, d.Format(time.DateOnly))
	if err != nil || st.BurnHours <= 0 {
		return err
	}
	at := time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 0, 0, loc)
	// A crash between the entry and the checkpoint must not write it twice.
	if n, err := i.s.CountEntries(ctx, store.TypeSummary, at, at.Add(time.Minute)); err != nil || n > 0 {
		return err
	}
	from := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
	to := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc)
	alarms, err := i.s.CountEntries(ctx, store.TypeAlarm, from, to)
	if err != nil {
		return err
	}
	h := i18n.Float(lang, st.BurnHours)
	title := i18n.T(lang, "summary.title.nokg", h, alarms)
	if st.Kg > 0 {
		kg := i18n.Float(lang, st.Kg)
		title = i18n.T(lang, "summary.title", h, kg, alarms)
	}
	_, err = i.s.AddEntry(ctx, store.Entry{At: at, Type: store.TypeSummary, Title: title, Source: "auto"})
	return err
}

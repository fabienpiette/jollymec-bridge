// Package stove decodes the Jolly Mec Botero 2 memory dump and drives one module
// connection: login, keepalive, status polling and serialized writes.
package stove

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/proto"
)

// Memory map (offsets into the 384-byte dump: RAM 0x00–0x7F, then EEPROM
// 0x00–0xFF at +0x80). Confirmed against the stove's display, see docs/protocol.md.
const (
	offRoomTemp = 0x01        // RAM 0x01, °C × 2
	offState    = 0x21        // RAM 0x21, state code
	offSetpoint = 0x80 + 0x6B // EEPROM 0x6B, °C × 2
	offPower    = 0x80 + 0xD0 // EEPROM 0xD0, 1–5
	dumpLen     = 384

	addrSetpoint = 0x6B // EEPROM
	addrPower    = 0xD0 // EEPROM
	addrOnOff    = 0xE8 // RAM command register
	valOn        = 0x55
	valOff       = 0xAA

	MinSetpoint = 12.0
	MaxSetpoint = 26.0
)

// Mode is the coarse operating mode, suited to a Home Assistant climate entity.
type Mode string

const (
	ModeOff     Mode = "off"     // stove switched off
	ModeHeating Mode = "heating" // ignition, running, cleaning
	ModeIdle    Mode = "idle"    // switched on but waiting (stand-by)
)

// State is a decoded snapshot.
type State struct {
	RoomTemp float64
	Setpoint float64
	Power    int
	Code     int
	Text     string // English label, for logs; see StateText
	Mode     Mode
	Raw      []byte
}

// On reports whether the stove is switched on (in any phase).
func (s State) On() bool { return s.Mode != ModeOff }

// Language selects the labels sent to Home Assistant.
type Language string

const (
	English Language = "en"
	French  Language = "fr" // the Botero 2 display labels
)

// ParseLanguage accepts "en" (also the default for "") and "fr".
func ParseLanguage(s string) (Language, error) {
	switch l := Language(strings.ToLower(strings.TrimSpace(s))); l {
	case "", English:
		return English, nil
	case French:
		return French, nil
	default:
		return "", fmt.Errorf("unsupported language %q (want en or fr)", s)
	}
}

// phase groups state codes. Codes 1–6 are ignition steps; the display shows
// one label for all of them. Code 7: the stove burns and the display shows
// no state text. Code 9 comes from JollyMecApi and was not seen yet.
type phase int

const (
	phaseOff phase = iota
	phaseIgnition
	phaseRunning
	phaseRunningCleaning // 8: periodic brazier cleaning while running
	phaseFinalCleaning   // 9: shutdown phase, ends in Off
	phaseStandbyPending
	phaseStandby
	phaseAlarmPellets  // 12, display "Finit pellet" (seen 2026-12-01)
	phaseAlarmIgnition // 13, display "Manque allumage" (seen 2026-12-01)
	phaseUnknown
)

// Well-known state codes.
const (
	CodeOff     = 0
	CodeRunning = 7
)

// IsIgnition reports whether code is one of the ignition steps (1–6).
func IsIgnition(code int) bool { return code >= 1 && code <= 6 }

// IsAlarm reports whether code is a known alarm (12 out of pellets,
// 13 ignition failure).
func IsAlarm(code int) bool {
	p, _ := phaseOf(code)
	return p == phaseAlarmPellets || p == phaseAlarmIgnition
}

// IsKnownCode reports whether code is in the Botero 2 state table; other
// codes are probably alarms.
func IsKnownCode(code int) bool {
	p, _ := phaseOf(code)
	return p != phaseUnknown
}

func phaseOf(code int) (phase, Mode) {
	switch {
	case code == 0:
		return phaseOff, ModeOff
	case code >= 1 && code <= 6:
		return phaseIgnition, ModeHeating
	case code == 7:
		return phaseRunning, ModeHeating
	// SM116 state table: "7-8 Firebox functioning and cleaning", "9 Final
	// cleaning: displayed during the shut-down phase".
	case code == 8:
		return phaseRunningCleaning, ModeHeating
	case code == 9:
		return phaseFinalCleaning, ModeOff
	case code == 10:
		return phaseStandbyPending, ModeIdle
	case code == 11:
		return phaseStandby, ModeIdle
	// Alarms: the stove is still "on" (not burning). Idle keeps HA's mode on
	// heat, so an "off" from HA is sent rather than skipped.
	case code == 12:
		return phaseAlarmPellets, ModeIdle
	case code == 13:
		return phaseAlarmIgnition, ModeIdle
	default:
		return phaseUnknown, ModeHeating
	}
}

var labels = map[Language]map[phase]string{
	English: {phaseOff: "Off", phaseIgnition: "Ignition", phaseRunning: "Running", phaseRunningCleaning: "Running (cleaning)", phaseFinalCleaning: "Shutting down",
		phaseStandbyPending: "Stand-by pending", phaseStandby: "Stand-by",
		phaseAlarmPellets: "Out of pellets", phaseAlarmIgnition: "Ignition failure"},
	French: {phaseOff: "Off", phaseIgnition: "Allumage", phaseRunning: "Travail", phaseRunningCleaning: "Travail (nettoyage)", phaseFinalCleaning: "Nettoyage final",
		phaseStandbyPending: "Attente stand-by", phaseStandby: "Stand-by",
		phaseAlarmPellets: "Finit pellet", phaseAlarmIgnition: "Manque allumage"},
}

// StateText is the label of a state code in the given language.
func StateText(code int, lang Language) string {
	p, _ := phaseOf(code)
	if t, ok := labels[lang][p]; ok {
		return t
	}
	return fmt.Sprintf("Code %d", code)
}

// Decode parses a 384-byte memory dump.
func Decode(p []byte) (State, error) {
	if len(p) != dumpLen {
		return State{}, fmt.Errorf("snapshot is %d bytes, want %d", len(p), dumpLen)
	}
	code := int(p[offState])
	_, mode := phaseOf(code)
	return State{
		RoomTemp: float64(p[offRoomTemp]) / 2,
		Setpoint: float64(p[offSetpoint]) / 2,
		Power:    int(p[offPower]),
		Code:     code,
		Text:     StateText(code, English),
		Mode:     mode,
		Raw:      p,
	}, nil
}

// Command is a request to change the stove.
type Command struct {
	kind  string
	value float64
}

func TurnOn() Command                { return Command{kind: "on"} }
func TurnOff() Command               { return Command{kind: "off"} }
func SetSetpoint(c float64) Command  { return Command{kind: "setpoint", value: c} }
func SetPower(level int) Command     { return Command{kind: "power", value: float64(level)} }
func (c Command) String() string     { return fmt.Sprintf("%s(%g)", c.kind, c.value) }
func (c Command) writesEEPROM() bool { return c.kind == "setpoint" || c.kind == "power" }

func (c Command) frame() ([]byte, error) {
	switch c.kind {
	case "on":
		return proto.EncodeFrame(proto.CmdWriteRAM, []byte{addrOnOff, valOn}), nil
	case "off":
		return proto.EncodeFrame(proto.CmdWriteRAM, []byte{addrOnOff, valOff}), nil
	case "setpoint":
		if c.value < MinSetpoint || c.value > MaxSetpoint || math.Mod(c.value*2, 1) != 0 {
			return nil, fmt.Errorf("setpoint %g outside %g–%g in 0.5 steps", c.value, MinSetpoint, MaxSetpoint)
		}
		return proto.EncodeFrame(proto.CmdWriteEEPROM, []byte{addrSetpoint, byte(c.value * 2)}), nil
	case "power":
		if c.value < 1 || c.value > 5 || c.value != math.Trunc(c.value) {
			return nil, fmt.Errorf("power %g outside 1–5", c.value)
		}
		return proto.EncodeFrame(proto.CmdWriteEEPROM, []byte{addrPower, byte(c.value)}), nil
	}
	return nil, fmt.Errorf("unknown command %q", c.kind)
}

// Config tunes a session.
type Config struct {
	ModuleID           string        // accept only this module id ("" = any)
	PollInterval       time.Duration // status read period
	ReadTimeout        time.Duration // wait for a dump
	WriteTimeout       time.Duration // wait for a write ACK before retrying
	WriteRetries       int           // attempts per write
	EEPROMWritesPerDay int           // budget for setpoint/power writes
	// OnEvent, when set, is called from the session goroutine; it must not block.
	OnEvent func(Event)
	// Budget counts EEPROM writes; share one across sessions (the module
	// reconnects) so the daily limit survives reconnections.
	Budget *Budget
}

// EventKind identifies a session event worth reporting.
type EventKind int

const (
	EventWriteGaveUp   EventKind = iota + 1 // a write was never acknowledged
	EventBudgetReached                      // a write was dropped: daily EEPROM budget used up
)

// Event is reported through Config.OnEvent.
type Event struct {
	Kind EventKind
	Cmd  string // Command.String()
}

// ErrUnknownModule is returned when a module with another id logs in.
var ErrUnknownModule = errors.New("unknown module id")

type request struct {
	cmd     *Command // nil for a status read
	frame   []byte
	sentAt  time.Time
	attempt int
}

// Budget counts EEPROM writes per local calendar day. Only the session
// goroutine touches it, and only one session runs at a time.
type Budget struct {
	day   string
	count int
}

func (b *Budget) allow(limit int, now time.Time) bool {
	if d := now.Format("2006-01-02"); d != b.day {
		b.day, b.count = d, 0
	}
	if b.count >= limit {
		return false
	}
	b.count++
	return true
}

// Serve runs one module connection until it closes or ctx ends. Commands are
// read from cmds; every decoded snapshot is passed to onState. Only one
// request is ever in flight: the module drops a request that arrives while it
// is busy with another one.
func Serve(ctx context.Context, conn net.Conn, cfg Config, cmds <-chan Command, onState func(State)) error {
	defer conn.Close()
	log := slog.With("remote", conn.RemoteAddr().String())
	if cfg.Budget == nil {
		cfg.Budget = &Budget{}
	}
	emit := func(e Event) {
		if cfg.OnEvent != nil {
			cfg.OnEvent(e)
		}
	}

	done := make(chan struct{})
	defer close(done)
	msgs := make(chan proto.Message, 16)
	readErr := make(chan error, 1)
	go func() {
		var p proto.Parser
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				readErr <- err
				return
			}
			for _, m := range p.Feed(buf[:n]) {
				select {
				case msgs <- m:
				case <-done:
					return
				}
			}
		}
	}()

	write := func(b []byte) error {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := conn.Write(b)
		return err
	}

	var (
		loggedIn bool
		pending  *request
		queue    []Command
		lastPoll time.Time
	)
	tick := time.NewTicker(cfg.PollInterval / 4)
	defer tick.Stop()

	send := func(r *request) error {
		r.sentAt = time.Now()
		r.attempt++
		pending = r
		return write(r.frame)
	}

	next := func() error {
		if !loggedIn || pending != nil {
			return nil
		}
		for len(queue) > 0 {
			c := queue[0]
			queue = queue[1:]
			fr, err := c.frame()
			if err != nil {
				log.Warn("command rejected", "cmd", c.String(), "err", err)
				continue
			}
			if c.writesEEPROM() && !cfg.Budget.allow(cfg.EEPROMWritesPerDay, time.Now()) {
				log.Warn("command dropped: daily EEPROM write budget reached", "cmd", c.String(), "budget", cfg.EEPROMWritesPerDay)
				emit(Event{Kind: EventBudgetReached, Cmd: c.String()})
				continue
			}
			log.Info("sending command", "cmd", c.String())
			return send(&request{cmd: &c, frame: fr})
		}
		if time.Since(lastPoll) >= cfg.PollInterval {
			lastPoll = time.Now()
			return send(&request{frame: proto.EncodeFrame(proto.CmdRead, nil)})
		}
		return nil
	}

	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case c := <-cmds:
			queue = append(queue, c)
			err = next()
		case m := <-msgs:
			err = handle(m, cfg, log, write, &loggedIn, &pending, &lastPoll, onState)
			if err == nil {
				err = next()
			}
		case <-tick.C:
			if pending != nil {
				timeout := cfg.ReadTimeout
				if pending.cmd != nil {
					timeout = cfg.WriteTimeout
				}
				if time.Since(pending.sentAt) > timeout {
					if pending.cmd != nil && pending.attempt < cfg.WriteRetries {
						log.Warn("no ACK, retrying", "cmd", pending.cmd.String(), "attempt", pending.attempt+1)
						err = send(pending)
					} else {
						log.Warn("request timed out", "write", pending.cmd != nil)
						if pending.cmd != nil {
							emit(Event{Kind: EventWriteGaveUp, Cmd: pending.cmd.String()})
						}
						pending = nil
					}
				}
			}
			if err == nil {
				err = next()
			}
		}
		if err != nil {
			return err
		}
	}
}

func handle(m proto.Message, cfg Config, log *slog.Logger, write func([]byte) error,
	loggedIn *bool, pending **request, lastPoll *time.Time, onState func(State)) error {
	switch {
	case m.Text != "":
		if l, ok := proto.ParseLogin(m.Text); ok {
			if cfg.ModuleID != "" && l.ID != cfg.ModuleID {
				log.Warn("rejecting module: not MODULE_ID (set MODULE_ID to this id if it is your stove)", "id", l.ID)
				return fmt.Errorf("%w: %s", ErrUnknownModule, l.ID)
			}
			if !*loggedIn {
				log.Info("module logged in", "id", l.ID, "version", l.Version)
			}
			*loggedIn = true
			return write(proto.LoginAccepted)
		}
		if m.Text == "echo" {
			return write(proto.EchoReply)
		}
		log.Info("unknown text message", "text", m.Text)
	case m.Frame != nil:
		f := m.Frame
		if !f.CRCOK {
			log.Warn("frame with bad CRC dropped", "cmd", fmt.Sprintf("%02x", f.Cmd))
			return nil
		}
		switch {
		case f.Cmd == proto.CmdRead && len(f.Payload) == dumpLen:
			st, _ := Decode(f.Payload)
			if p := *pending; p != nil && p.cmd == nil {
				*pending = nil
			}
			onState(st)
		case (f.Cmd == proto.CmdWriteRAM || f.Cmd == proto.CmdWriteEEPROM) && len(f.Payload) == 0:
			if p := *pending; p != nil && p.cmd != nil && p.frame[2] == f.Cmd {
				log.Info("command acknowledged", "cmd", p.cmd.String())
				*pending = nil
				*lastPoll = time.Time{} // refresh the state right away
			}
		default:
			log.Info("unexpected frame", "cmd", fmt.Sprintf("%02x", f.Cmd), "len", len(f.Payload))
		}
	}
	return nil
}

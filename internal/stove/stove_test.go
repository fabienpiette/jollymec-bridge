package stove

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/proto"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Values confirmed against the stove's display on 2026-11-30.
func TestDecodeRealSnapshots(t *testing.T) {
	s, err := Decode(fixture(t, "snapshot_standby.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if s.RoomTemp != 22.5 || s.Setpoint != 19 || s.Power != 2 || s.Code != 11 || s.Text != "Stand-by" || s.Mode != ModeIdle {
		t.Fatalf("standby decoded wrong: %+v", s)
	}
	s, _ = Decode(fixture(t, "snapshot_off.bin"))
	if s.Code != 0 || s.Text != "Off" || s.Mode != ModeOff || s.RoomTemp != 23 {
		t.Fatalf("off decoded wrong: %+v", s)
	}
	if _, err := Decode(make([]byte, 10)); err == nil {
		t.Fatal("short snapshot accepted")
	}
}

func TestStateText(t *testing.T) {
	for code, want := range map[int]string{0: "Off", 1: "Ignition", 6: "Ignition", 7: "Running", 8: "Running (cleaning)", 9: "Shutting down",
		10: "Stand-by pending", 11: "Stand-by", 12: "Out of pellets", 13: "Ignition failure", 42: "Code 42"} {
		if got := StateText(code, English); got != want {
			t.Errorf("en code %d: got %q want %q", code, got, want)
		}
	}
	// French matches the Botero 2 display.
	for code, want := range map[int]string{0: "Off", 1: "Allumage", 6: "Allumage", 7: "Travail", 8: "Travail (nettoyage)", 9: "Nettoyage final",
		10: "Attente stand-by", 11: "Stand-by", 12: "Finit pellet", 13: "Manque allumage", 42: "Code 42"} {
		if got := StateText(code, French); got != want {
			t.Errorf("fr code %d: got %q want %q", code, got, want)
		}
	}
}

func TestParseLanguage(t *testing.T) {
	for in, want := range map[string]Language{"": English, "en": English, "EN": English, "fr": French, " fr ": French} {
		if got, err := ParseLanguage(in); err != nil || got != want {
			t.Errorf("ParseLanguage(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseLanguage("de"); err == nil {
		t.Error("unsupported language accepted")
	}
}

func TestCommandFrames(t *testing.T) {
	cases := []struct {
		cmd  Command
		want string
	}{
		{TurnOn(), "2323a10002e8553082"},
		{TurnOff(), "2323a10002e8aa2e72"},
		{SetSetpoint(19), "2323a200026b26de6f"},
	}
	for _, c := range cases {
		fr, err := c.cmd.frame()
		if err != nil || hex.EncodeToString(fr) != c.want {
			t.Errorf("%+v: got %x err %v want %s", c.cmd, fr, err, c.want)
		}
	}
	for _, bad := range []Command{SetSetpoint(40), SetSetpoint(19.3), SetPower(0), SetPower(6)} {
		if _, err := bad.frame(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if fr, err := SetPower(3).frame(); err != nil || !bytes.Equal(fr[5:7], []byte{0xD0, 3}) || fr[2] != proto.CmdWriteEEPROM {
		t.Errorf("power frame %x %v", fr, err)
	}
}

// fakeModule plays the WiFiMi side over a net.Pipe.
type fakeModule struct {
	t      *testing.T
	conn   net.Conn
	mu     sync.Mutex
	got    []proto.Message
	notify chan struct{}
}

func newFakeModule(t *testing.T, conn net.Conn) *fakeModule {
	m := &fakeModule{t: t, conn: conn, notify: make(chan struct{}, 100)}
	go func() {
		var p proto.Parser
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			// server replies start with "***": turn them into "###" so the parser sees text
			msgs := p.Feed(bytes.ReplaceAll(buf[:n], []byte("***"), []byte("###")))
			m.mu.Lock()
			m.got = append(m.got, msgs...)
			m.mu.Unlock()
			m.notify <- struct{}{}
		}
	}()
	return m
}

func (m *fakeModule) send(b []byte) {
	if _, err := m.conn.Write(b); err != nil {
		m.t.Fatal(err)
	}
}

// waitFor returns the first unseen message matching pred, removing it.
func (m *fakeModule) waitFor(what string, pred func(proto.Message) bool) proto.Message {
	m.t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		m.mu.Lock()
		for i, msg := range m.got {
			if pred(msg) {
				m.got = append(m.got[:i], m.got[i+1:]...)
				m.mu.Unlock()
				return msg
			}
		}
		m.mu.Unlock()
		select {
		case <-m.notify:
		case <-deadline:
			m.t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (m *fakeModule) count(pred func(proto.Message) bool) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, msg := range m.got {
		if pred(msg) {
			n++
		}
	}
	return n
}

func isText(s string) func(proto.Message) bool {
	// server replies are "*** login accepted…" (with a space) and "***echo"
	return func(m proto.Message) bool { return strings.HasPrefix(strings.TrimSpace(m.Text), s) }
}
func isFrame(cmd byte, payload []byte) func(proto.Message) bool {
	return func(m proto.Message) bool {
		return m.Frame != nil && m.Frame.Cmd == cmd && bytes.Equal(m.Frame.Payload, payload)
	}
}

func testConfig() Config {
	return Config{ModuleID: "2c3ae8123456", PollInterval: 80 * time.Millisecond,
		ReadTimeout: 300 * time.Millisecond, WriteTimeout: 150 * time.Millisecond,
		WriteRetries: 3, EEPROMWritesPerDay: 2}
}

type sink struct {
	mu     sync.Mutex
	states []State
}

func (s *sink) add(st State) { s.mu.Lock(); s.states = append(s.states, st); s.mu.Unlock() }
func (s *sink) last() (State, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.states) == 0 {
		return State{}, 0
	}
	return s.states[len(s.states)-1], len(s.states)
}

func startSession(t *testing.T, cfg Config) (*fakeModule, chan Command, *sink, context.CancelFunc, chan error) {
	srv, cli := net.Pipe()
	cmds := make(chan Command, 10)
	sk := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, srv, cfg, cmds, sk.add) }()
	t.Cleanup(func() { cancel(); cli.Close() })
	return newFakeModule(t, cli), cmds, sk, cancel, done
}

func login(m *fakeModule, id string) {
	m.send([]byte("###login customerCode=732584 id=" + id + " security=1 ver=00.22 type=1"))
}

func TestSessionLoginEchoPollAndDecode(t *testing.T) {
	m, _, sk, _, _ := startSession(t, testConfig())
	login(m, "2c3ae8123456")
	m.waitFor("login accepted", isText("login accepted"))
	m.send([]byte("###echo"))
	m.waitFor("echo reply", isText("echo"))
	m.waitFor("status request", isFrame(proto.CmdRead, nil))
	m.send(proto.EncodeFrame(proto.CmdRead, fixture(t, "snapshot_standby.bin")))
	deadline := time.Now().Add(time.Second)
	for {
		if st, n := sk.last(); n > 0 {
			if st.Code != 11 || st.Setpoint != 19 {
				t.Fatalf("bad state %+v", st)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no state delivered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSessionRejectsUnknownModule(t *testing.T) {
	m, _, _, _, done := startSession(t, testConfig())
	login(m, "deadbeef0000")
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error for unknown module")
		}
	case <-time.After(time.Second):
		t.Fatal("session not closed for unknown module")
	}
	if m.count(isText("login accepted")) != 0 {
		t.Fatal("unknown module was accepted")
	}
}

// Lesson from 2026-11-30: a write sent while a read is pending is dropped by
// the module. The session must never have two requests in flight, and must
// retry an unacknowledged write.
func TestSessionOneRequestInFlightAndRetry(t *testing.T) {
	m, cmds, _, _, _ := startSession(t, testConfig())
	login(m, "2c3ae8123456")
	m.waitFor("login accepted", isText("login accepted"))
	m.send([]byte("###echo"))
	m.waitFor("status request", isFrame(proto.CmdRead, nil))

	cmds <- TurnOff() // queued while the read is still pending
	time.Sleep(100 * time.Millisecond)
	if n := m.count(isFrame(proto.CmdWriteRAM, []byte{0xE8, 0xAA})); n != 0 {
		t.Fatal("write sent while a read was in flight")
	}
	m.send(proto.EncodeFrame(proto.CmdRead, fixture(t, "snapshot_standby.bin"))) // read answered

	m.waitFor("off write", isFrame(proto.CmdWriteRAM, []byte{0xE8, 0xAA}))
	// don't ACK: it must be retried
	m.waitFor("off write retry", isFrame(proto.CmdWriteRAM, []byte{0xE8, 0xAA}))
	m.send(proto.EncodeFrame(proto.CmdWriteRAM, nil)) // ACK
	// after the ACK, a fresh status read follows promptly
	m.waitFor("status refresh after write", isFrame(proto.CmdRead, nil))
}

func TestSessionEEPROMBudget(t *testing.T) {
	m, cmds, _, _, _ := startSession(t, testConfig()) // budget = 2 per day
	login(m, "2c3ae8123456")
	m.waitFor("login accepted", isText("login accepted"))
	m.send([]byte("###echo"))
	m.waitFor("status request", isFrame(proto.CmdRead, nil))
	m.send(proto.EncodeFrame(proto.CmdRead, fixture(t, "snapshot_standby.bin")))
	for _, c := range []float64{20, 21, 22} {
		cmds <- SetSetpoint(c)
	}
	for _, v := range []byte{40, 42} {
		m.waitFor("setpoint write", isFrame(proto.CmdWriteEEPROM, []byte{0x6B, v}))
		m.send(proto.EncodeFrame(proto.CmdWriteEEPROM, nil))
	}
	time.Sleep(400 * time.Millisecond)
	if m.count(isFrame(proto.CmdWriteEEPROM, []byte{0x6B, 44})) != 0 {
		t.Fatal("third EEPROM write exceeded the daily budget")
	}
}

func TestCodeHelpers(t *testing.T) {
	for c := 1; c <= 6; c++ {
		if !IsIgnition(c) {
			t.Errorf("IsIgnition(%d) = false", c)
		}
	}
	for _, c := range []int{0, 7, 10} {
		if IsIgnition(c) {
			t.Errorf("IsIgnition(%d) = true", c)
		}
	}
	for _, c := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13} {
		if !IsKnownCode(c) {
			t.Errorf("IsKnownCode(%d) = false", c)
		}
	}
	for _, c := range []int{14, 15, 42} {
		if IsKnownCode(c) {
			t.Errorf("IsKnownCode(%d) = true", c)
		}
	}
	if CodeOff != 0 || CodeRunning != 7 {
		t.Errorf("CodeOff=%d CodeRunning=%d", CodeOff, CodeRunning)
	}
}

type eventSink struct {
	mu     sync.Mutex
	events []Event
}

func (s *eventSink) add(e Event) { s.mu.Lock(); s.events = append(s.events, e); s.mu.Unlock() }
func (s *eventSink) all() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func readySession(t *testing.T, cfg Config) (*fakeModule, chan Command) {
	t.Helper()
	m, cmds, _, _, _ := startSession(t, cfg)
	login(m, "2c3ae8123456")
	m.waitFor("login accepted", isText("login accepted"))
	m.waitFor("status request", isFrame(proto.CmdRead, nil))
	m.send(proto.EncodeFrame(proto.CmdRead, fixture(t, "snapshot_standby.bin")))
	return m, cmds
}

func TestOnEventWriteGaveUp(t *testing.T) {
	es := &eventSink{}
	cfg := testConfig()
	cfg.WriteRetries, cfg.OnEvent = 2, es.add
	m, cmds := readySession(t, cfg)
	cmds <- SetSetpoint(20)
	m.waitFor("write", isFrame(proto.CmdWriteEEPROM, []byte{0x6B, 40}))
	m.waitFor("retry", isFrame(proto.CmdWriteEEPROM, []byte{0x6B, 40})) // never ACKed
	time.Sleep(400 * time.Millisecond)
	got := es.all()
	if len(got) != 1 || got[0] != (Event{Kind: EventWriteGaveUp, Cmd: "setpoint(20)"}) {
		t.Fatalf("events = %+v", got)
	}
}

func TestOnEventBudgetReached(t *testing.T) {
	es := &eventSink{}
	cfg := testConfig()
	cfg.EEPROMWritesPerDay, cfg.OnEvent = 1, es.add
	m, cmds := readySession(t, cfg)
	cmds <- SetPower(3)
	m.waitFor("power write", isFrame(proto.CmdWriteEEPROM, []byte{0xD0, 3}))
	m.send(proto.EncodeFrame(proto.CmdWriteEEPROM, nil))
	cmds <- SetPower(4) // waits behind the post-ACK status read (300 ms timeout)
	time.Sleep(700 * time.Millisecond)
	got := es.all()
	if len(got) != 1 || got[0] != (Event{Kind: EventBudgetReached, Cmd: "power(4)"}) {
		t.Fatalf("events = %+v", got)
	}
}

// Seen on 2026-12-01: 12 = "Finit pellet", 13 = "Manque allumage" on the display.
func TestAlarmCodes(t *testing.T) {
	for _, c := range []int{12, 13} {
		if !IsAlarm(c) {
			t.Errorf("IsAlarm(%d) = false", c)
		}
		// on but not burning: HA shows heat/idle, and an "off" from HA still goes through
		if _, mode := phaseOf(c); mode != ModeIdle {
			t.Errorf("code %d: mode %q, want idle", c, mode)
		}
	}
	for _, c := range []int{0, 7, 11, 42} {
		if IsAlarm(c) {
			t.Errorf("IsAlarm(%d) = true", c)
		}
	}
}

// SM116 (remote manual) state table: "7-8 Firebox functioning and cleaning",
// "9 Final cleaning: displayed during the shut-down phase".
func TestCleaningCodes(t *testing.T) {
	if _, mode := phaseOf(8); mode != ModeHeating {
		t.Errorf("code 8 (cleaning while running): mode %q, want heating", mode)
	}
	if _, mode := phaseOf(9); mode != ModeOff {
		t.Errorf("code 9 (final cleaning, shutting down): mode %q, want off", mode)
	}
}

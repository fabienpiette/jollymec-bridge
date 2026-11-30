package proto

import (
	"bytes"
	"encoding/hex"
	"os"
	"testing"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Vectors captured from the real WiFiMi module / old Jolly Mec server.
func TestEncodeFrameMatchesRealTraffic(t *testing.T) {
	cases := []struct {
		name    string
		cmd     byte
		payload []byte
		want    string
	}{
		{"status request", CmdRead, nil, "2323a00000f768"},
		{"setpoint 17C (old server, Jeedom)", CmdWriteEEPROM, []byte{0x6B, 0x22}, "2323a200026b229eeb"},
		{"setpoint 19C (sent 2026-11-30)", CmdWriteEEPROM, []byte{0x6B, 0x26}, "2323a200026b26de6f"},
		{"off (sent 2026-11-30)", CmdWriteRAM, []byte{0xE8, 0xAA}, "2323a10002e8aa2e72"},
		{"on (sent 2026-11-30)", CmdWriteRAM, []byte{0xE8, 0x55}, "2323a10002e8553082"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := hex.EncodeToString(EncodeFrame(c.cmd, c.payload))
			if got != c.want {
				t.Fatalf("got %s want %s", got, c.want)
			}
		})
	}
}

func TestParserTextMessages(t *testing.T) {
	var p Parser
	msgs := p.Feed([]byte("###login customerCode=732584 id=2c3ae8123456 security=1 ver=00.22 type=1###echo"))
	if len(msgs) != 2 {
		t.Fatalf("want 2 messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Text != "login customerCode=732584 id=2c3ae8123456 security=1 ver=00.22 type=1" {
		t.Fatalf("bad login text %q", msgs[0].Text)
	}
	if msgs[1].Text != "echo" {
		t.Fatalf("bad echo text %q", msgs[1].Text)
	}
}

func TestParseLogin(t *testing.T) {
	l, ok := ParseLogin("login customerCode=732584 id=2c3ae8123456 security=42 ver=00.22 type=1")
	if !ok || l.ID != "2c3ae8123456" || l.CustomerCode != "732584" || l.Version != "00.22" {
		t.Fatalf("bad parse: %+v ok=%v", l, ok)
	}
	if _, ok := ParseLogin("echo"); ok {
		t.Fatal("echo parsed as login")
	}
}

func TestParserRealStatusFrame(t *testing.T) {
	raw, err := os.ReadFile("testdata/frame_a0_standby.bin")
	if err != nil {
		t.Fatal(err)
	}
	var p Parser
	msgs := p.Feed(raw)
	if len(msgs) != 1 || msgs[0].Frame == nil {
		t.Fatalf("want one frame, got %+v", msgs)
	}
	f := msgs[0].Frame
	if f.Cmd != CmdRead || len(f.Payload) != 384 || !f.CRCOK {
		t.Fatalf("bad frame cmd=%x len=%d crc=%v", f.Cmd, len(f.Payload), f.CRCOK)
	}
}

func TestParserSplitAcrossReadsAndMixed(t *testing.T) {
	raw, _ := os.ReadFile("testdata/frame_a0_off.bin")
	stream := append([]byte("###echo"), raw...)
	stream = append(stream, mustHex(t, "2323a10000c058")...) // real RAM-write ACK
	stream = append(stream, []byte("###echo")...)
	var p Parser
	var all []Message
	for i := 0; i < len(stream); i += 50 { // feed in 50-byte chunks
		end := min(i+50, len(stream))
		all = append(all, p.Feed(stream[i:end])...)
	}
	if len(all) != 4 {
		t.Fatalf("want 4 messages, got %d: %+v", len(all), all)
	}
	if all[0].Text != "echo" || all[1].Frame == nil || all[1].Frame.Cmd != CmdRead {
		t.Fatalf("order wrong: %+v", all[:2])
	}
	ack := all[2].Frame
	if ack == nil || ack.Cmd != CmdWriteRAM || len(ack.Payload) != 0 || !ack.CRCOK {
		t.Fatalf("bad ack %+v", ack)
	}
	if all[3].Text != "echo" {
		t.Fatalf("last not echo: %+v", all[3])
	}
}

func TestParserBadCRCIsReported(t *testing.T) {
	bad := mustHex(t, "2323a10000c059")
	var p Parser
	msgs := p.Feed(bad)
	if len(msgs) != 1 || msgs[0].Frame == nil || msgs[0].Frame.CRCOK {
		t.Fatalf("want one frame with CRCOK=false, got %+v", msgs)
	}
}

func TestParserSkipsGarbage(t *testing.T) {
	var p Parser
	msgs := p.Feed(append([]byte{0x00, 0xff, 'x'}, []byte("###echo")...))
	if len(msgs) != 1 || msgs[0].Text != "echo" {
		t.Fatalf("got %+v", msgs)
	}
}

func TestServerReplies(t *testing.T) {
	if !bytes.Equal(LoginAccepted, []byte("*** login accepted - server ver: 1.0.20.2")) {
		t.Fatal("login reply changed")
	}
	if !bytes.Equal(EchoReply, []byte("***echo")) {
		t.Fatal("echo reply changed")
	}
}

// Package proto implements the wire protocol spoken by Micronova's WiFiMi
// Wi-Fi module (as fitted to Jolly Mec stoves) towards its cloud server on
// TCP 1857. See docs/protocol.md for how it was reverse-engineered.
//
// The stream mixes two kinds of messages with no terminator:
//   - text:   "###<text>" from the module ("###login …", "###echo"),
//     "***<text>" from the server;
//   - binary: "##" cmd(1) len(2, BE) payload crc16-xmodem(2, BE),
//     the CRC covering everything before it, "##" included.
package proto

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// Command bytes.
const (
	CmdRead        byte = 0xA0 // empty → module replies with RAM 0x00–0x7F + EEPROM 0x00–0xFF
	CmdWriteRAM    byte = 0xA1 // [addr, value] → empty ACK
	CmdWriteEEPROM byte = 0xA2 // [addr, value] → empty ACK
)

// Server replies.
var (
	LoginAccepted = []byte("*** login accepted - server ver: 1.0.20.2")
	EchoReply     = []byte("***echo")
)

// CRC16XModem is CRC-16/XMODEM (poly 0x1021, init 0, no reflection).
func CRC16XModem(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// EncodeFrame builds a binary frame.
func EncodeFrame(cmd byte, payload []byte) []byte {
	f := make([]byte, 0, 7+len(payload))
	f = append(f, '#', '#', cmd)
	f = binary.BigEndian.AppendUint16(f, uint16(len(payload)))
	f = append(f, payload...)
	return binary.BigEndian.AppendUint16(f, CRC16XModem(f))
}

// Frame is a decoded binary frame.
type Frame struct {
	Cmd     byte
	Payload []byte
	CRCOK   bool
}

// Message is either a text message (Text, without the "###") or a Frame.
type Message struct {
	Text  string
	Frame *Frame
}

// Parser splits the module's byte stream into messages. Not safe for
// concurrent use.
type Parser struct{ buf []byte }

// Feed appends data and returns every complete message. A text message at
// the very end of the buffer is treated as complete: the module writes each
// one in a single TCP segment and they are short.
func (p *Parser) Feed(data []byte) []Message {
	p.buf = append(p.buf, data...)
	var out []Message
	for {
		i := bytes.IndexByte(p.buf, '#')
		if i < 0 {
			p.buf = p.buf[:0]
			return out
		}
		p.buf = p.buf[i:] // drop garbage before '#'
		switch {
		case bytes.HasPrefix(p.buf, []byte("###")):
			end := bytes.IndexByte(p.buf[3:], '#')
			if end < 0 {
				end = len(p.buf) - 3
			}
			out = append(out, Message{Text: string(p.buf[3 : 3+end])})
			p.buf = p.buf[3+end:]
		case len(p.buf) < 3:
			return out // need more data to tell text from binary
		case p.buf[1] == '#':
			if len(p.buf) < 5 {
				return out
			}
			n := int(binary.BigEndian.Uint16(p.buf[3:5]))
			total := 5 + n + 2
			if len(p.buf) < total {
				return out
			}
			body := p.buf[:5+n]
			crc := binary.BigEndian.Uint16(p.buf[5+n : total])
			out = append(out, Message{Frame: &Frame{
				Cmd:     p.buf[2],
				Payload: bytes.Clone(p.buf[5 : 5+n]),
				CRCOK:   CRC16XModem(body) == crc,
			}})
			p.buf = p.buf[total:]
		default:
			p.buf = p.buf[1:] // lone '#', skip
		}
	}
}

// Login holds the fields of a "###login …" message.
type Login struct {
	CustomerCode, ID, Security, Version, Type string
}

// ParseLogin parses the text of a login message ("login k=v …").
func ParseLogin(text string) (Login, bool) {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != "login" {
		return Login{}, false
	}
	var l Login
	for _, kv := range fields[1:] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "customerCode":
			l.CustomerCode = v
		case "id":
			l.ID = strings.ToLower(v)
		case "security":
			l.Security = v
		case "ver":
			l.Version = v
		case "type":
			l.Type = v
		}
	}
	return l, l.ID != ""
}

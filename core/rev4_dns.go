package core

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/Septonious/multidns/transport/v4/wire"
	"github.com/miekg/dns"
)

// This identifies the build. The Rev4.2 wire version and authenticated
// envelope are unchanged. See docs/REV4_RC_4.2.4_RC9.md for field testing.
const TransportVersion = "4.2.4-rc10"

// Upload (opWrite) frames omit the selective-ACK and carry rev4RPCBase bytes of
// header. Frames that acknowledge the download direction (opRead and the control
// ops) set rev4FlagAck in the op byte and append a 4-byte ack, for rev4RPCAck
// bytes of header. The op enum stays well below the flag bit, so stripping it is
// unambiguous.
const (
	rev4RPCBase = 7  // op(1) + stream(2) + seq(4)
	rev4RPCAck  = 11 // + ack(4)
	rev4FlagAck = 0x80
)
const rev4HelloLabel = "h4"
const rev4DataLabel = "r4"
const rev4ProbeLabel = "p4"

var errRev4Packet = errors.New("invalid Rev4 DNS packet")

// The existing historical DNS TXT carrier is retained. The labels explicitly
// separate new authentication/data from the legacy wire format.
func rev4DNSQuery(domain, kind string, raw []byte) (*dns.Msg, error) {
	text := encoding.EncodeToString(raw)
	labels := []string{kind}
	for len(text) > 0 {
		n := min(63, len(text))
		labels = append(labels, text[:n])
		text = text[n:]
	}
	name := strings.Join(labels, ".") + "." + domain + "."
	if len(name) > 254 {
		return nil, fmt.Errorf("Rev4 request exceeds DNS name capacity")
	}
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeTXT)
	m.SetEdns0(1232, false)
	if _, err := m.Pack(); err != nil {
		return nil, err
	}
	return m, nil
}

func rev4DNSExtract(m *dns.Msg, domain string) (string, []byte, error) {
	if m == nil || m.Response || m.Opcode != dns.OpcodeQuery || len(m.Question) != 1 {
		return "", nil, errRev4Packet
	}
	q := m.Question[0]
	if q.Qtype != dns.TypeTXT || q.Qclass != dns.ClassINET {
		return "", nil, errRev4Packet
	}
	name := strings.ToLower(q.Name)
	suffix := "." + domain + "."
	if len(name) > 254 || !strings.HasSuffix(name, suffix) {
		return "", nil, errRev4Packet
	}
	kind, encoded, ok := strings.Cut(strings.TrimSuffix(name, suffix), ".")
	if !ok || kind != rev4HelloLabel && kind != rev4DataLabel && kind != rev4ProbeLabel {
		return "", nil, errRev4Packet
	}
	raw, e := encoding.DecodeString(strings.ReplaceAll(encoded, ".", ""))
	if e != nil || len(raw) == 0 {
		return "", nil, errRev4Packet
	}
	return kind, raw, nil
}

func rev4DNSReply(m *dns.Msg, question string) ([]byte, error) {
	if m == nil || !m.Response || m.Opcode != dns.OpcodeQuery || m.Truncated || m.Rcode != dns.RcodeSuccess || len(m.Question) != 1 {
		return nil, errRev4Packet
	}
	q := m.Question[0]
	if q.Qtype != dns.TypeTXT || q.Qclass != dns.ClassINET || !strings.EqualFold(q.Name, question) {
		return nil, errRev4Packet
	}
	var raw []byte
	for _, rr := range m.Answer {
		t, ok := rr.(*dns.TXT)
		if !ok || !strings.EqualFold(t.Hdr.Name, question) || t.Hdr.Class != dns.ClassINET {
			continue
		}
		if raw != nil {
			return nil, errRev4Packet
		}
		var e error
		raw, e = base64.RawStdEncoding.DecodeString(strings.Join(t.Txt, ""))
		if e != nil || len(raw) == 0 || len(raw) > wire.MaxPlaintext+wire.Overhead {
			return nil, errRev4Packet
		}
	}
	if raw == nil {
		return nil, errRev4Packet
	}
	return raw, nil
}

// Exact QNAME/TXT capacity calculation without allocating packet numbers or
// consuming session replay state. The previous codec remains the V1 control.
func capacityQuery(p Profile, op byte, size int) (*dns.Msg, error) {
	if p.ProtocolVersion != 4 {
		return query(frame{Op: op, Data: make([]byte, size)}, p)
	}
	return rev4DNSQuery(p.Domain, rev4DataLabel, make([]byte, wire.Overhead+rev4RPCHeaderFor(op)+size))
}
func capacityResponse(q *dns.Msg, p Profile, size int) *dns.Msg {
	if p.ProtocolVersion != 4 {
		return response(q, frame{Op: opRead, Data: make([]byte, size)}, p.Key)
	}
	return responsePacket(q, make([]byte, wire.Overhead+size))
}

// rev4RPCHeaderFor is the encoded header length for a frame carrying op: the
// base layout, plus four bytes when the ack is present. A zero ack is never
// serialized, so upload frames (which no longer set it) always take the base.
func rev4RPCHeaderFor(op byte) int {
	if op == opWrite {
		return rev4RPCBase
	}
	return rev4RPCAck
}

func encodeRev4RPC(f frame) []byte {
	ack := f.Ack != 0
	n := rev4RPCBase
	if ack {
		n = rev4RPCAck
	}
	b := make([]byte, n+len(f.Data))
	b[0] = f.Op
	binary.BigEndian.PutUint16(b[1:3], uint16(f.Stream))
	binary.BigEndian.PutUint32(b[3:7], f.Seq)
	if ack {
		b[0] |= rev4FlagAck
		binary.BigEndian.PutUint32(b[7:11], f.Ack)
	}
	copy(b[n:], f.Data)
	return b
}
func decodeRev4RPC(b []byte, session uint64, packetSeq uint32) (frame, error) {
	if len(b) < rev4RPCBase {
		return frame{}, errRev4Packet
	}
	op := b[0] &^ rev4FlagAck
	f := frame{Op: op, Session: session, Stream: uint32(binary.BigEndian.Uint16(b[1:3])), Seq: binary.BigEndian.Uint32(b[3:7]), Nonce: uint64(packetSeq)}
	if b[0]&rev4FlagAck != 0 {
		if len(b) < rev4RPCAck {
			return frame{}, errRev4Packet
		}
		f.Ack = binary.BigEndian.Uint32(b[7:11])
		f.Data = b[rev4RPCAck:]
	} else {
		f.Data = b[rev4RPCBase:]
	}
	if f.Op != opProbe && f.Op != opTune && (f.Op < opOpen || f.Op > opFlush || f.Stream == 0) {
		return frame{}, errRev4Packet
	}
	return f, nil
}

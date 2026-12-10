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

// 4.1.0-rc1 carried the MAC-only envelope (transport/v4/wire): HMAC-SHA256
// authentication + replay + request binding, no GCM confidentiality, 24-byte
// overhead. 4.1.0-rc2 raised the upload selective-ACK reorder window so a single
// upload flow scales across a large resolver pool; the larger bound is symmetric,
// so client and server must run the same revision (it does not interoperate with
// rc1 upgraded-upload streams, nor with the 4.0.0-rc11 GCM wire). 4.1.0-rc3 makes
// bulk dispatch loss-aware: rate-limited resolvers (low RTT, hard throughput cap)
// are parked from the upload/download flood so their drops stop sawtoothing the
// shared window. 4.1.0-rc4 hardens the mobile path: a bounded upload receive
// buffer kills the post-test "phantom upload" backlog drain, the loss-aware
// dispatch gains a quadratic penalty and a hysteretic park latch so a rate-limited
// low-RTT path cannot leak back in, and a bearer signal lets cellular tolerate its
// high baseline RTT (more delay slack for clean bulk paths, a tighter local buffer)
// to lift the cellular upload ceiling. Wire format is unchanged from rc2; the bump
// tracks client behaviour and keeps the version pins in step.
const TransportVersion = "4.1.0-rc4"
const rev4RPCHeader = 13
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
	return rev4DNSQuery(p.Domain, rev4DataLabel, make([]byte, wire.Overhead+rev4RPCHeader+size))
}
func capacityResponse(q *dns.Msg, p Profile, size int) *dns.Msg {
	if p.ProtocolVersion != 4 {
		return response(q, frame{Op: opRead, Data: make([]byte, size)}, p.Key)
	}
	return responsePacket(q, make([]byte, wire.Overhead+size))
}

func encodeRev4RPC(f frame) []byte {
	b := make([]byte, rev4RPCHeader+len(f.Data))
	b[0] = f.Op
	binary.BigEndian.PutUint32(b[1:5], f.Stream)
	binary.BigEndian.PutUint32(b[5:9], f.Seq)
	binary.BigEndian.PutUint32(b[9:13], f.Ack)
	copy(b[13:], f.Data)
	return b
}
func decodeRev4RPC(b []byte, session uint64, packetSeq uint32) (frame, error) {
	if len(b) < rev4RPCHeader {
		return frame{}, errRev4Packet
	}
	f := frame{Op: b[0], Session: session, Stream: binary.BigEndian.Uint32(b[1:5]), Seq: binary.BigEndian.Uint32(b[5:9]), Ack: binary.BigEndian.Uint32(b[9:13]), Nonce: uint64(packetSeq), Data: b[13:]}
	if f.Op != opProbe && f.Op != opTune && (f.Op < opOpen || f.Op > opFlush || f.Stream == 0) {
		return frame{}, errRev4Packet
	}
	return f, nil
}

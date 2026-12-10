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

const TransportVersion = "4.0.0-rc11"
const rev4RPCHeader = 13
const rev4HelloLabel = "h4"
const rev4DataLabel = "r4"
const rev4ProbeLabel = "p4"

var errRev4Packet = errors.New("invalid Rev4 DNS packet")

// The existing historical DNS TXT carrier is retained. The labels explicitly
// separate new authentication/data from the legacy wire format.
func rev4DNSQuery(domain, kind string, raw []byte) (*dns.Msg, error) {
	encodedLen := encoding.EncodedLen(len(raw))
	nameLen := len(kind) + encodedLen + (encodedLen+62)/63 + len(domain) + 2
	if nameLen > 254 {
		return nil, fmt.Errorf("Rev4 request exceeds DNS name capacity")
	}
	var encoded [254]byte
	encoding.Encode(encoded[:encodedLen], raw)
	var name strings.Builder
	name.Grow(nameLen)
	name.WriteString(kind)
	for i := 0; i < encodedLen; i += 63 {
		name.WriteByte('.')
		name.Write(encoded[i:min(i+63, encodedLen)])
	}
	name.WriteByte('.')
	name.WriteString(domain)
	name.WriteByte('.')
	m := new(dns.Msg)
	m.SetQuestion(name.String(), dns.TypeTXT)
	m.SetEdns0(1232, false)
	// The profile validates the domain; this also checks callers outside it
	// without packing and allocating a second copy of every request.
	if _, ok := dns.IsDomainName(m.Question[0].Name); !ok {
		return nil, fmt.Errorf("invalid Rev4 DNS query name")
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

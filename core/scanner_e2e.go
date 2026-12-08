package core

import (
	"context"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/Septonious/multidns/transport/v2/session"
	"github.com/miekg/dns"
)

func protectSocket(protector Protector) func(string, string, syscall.RawConn) error {
	if protector == nil {
		return nil
	}
	return func(_, _ string, raw syscall.RawConn) error {
		var protectErr error
		if err := raw.Control(func(fd uintptr) {
			if !protector.Protect(int(fd)) {
				protectErr = fmt.Errorf("socket protection failed")
			}
		}); err != nil {
			return err
		}
		return protectErr
	}
}

// Use the same stateless authenticated request as the live client's diagnostic,
// without allocating a tunnel client and scheduler for each candidate.
func scanE2E(ctx context.Context, o ScanOptions, endpoint string, protector Protector) ScanResult {
	result := ScanResult{Endpoint: endpoint}
	timeout := time.Duration(o.TimeoutMS) * time.Millisecond
	dialer := &net.Dialer{Control: protectSocket(protector)}
	for _, network := range []string{"udp", "tcp"} {
		if o.scanTicks != nil {
			select {
			case <-ctx.Done():
				return result
			case <-o.scanTicks:
			}
		}
		rtt, responding, err := probeScanEndpoint(ctx, o.Profile, dialer, timeout, network, endpoint)
		result.Responding = result.Responding || responding
		if err != nil {
			result.Error = err.Error()
			if ctx.Err() != nil {
				return result
			}
			continue
		}
		result.Tunnel, result.TXT = true, true
		result.UDP, result.TCP = network == "udp", network == "tcp"
		result.Transport = network
		result.RTTMS = max(1, rtt.Milliseconds())
		result.Error = ""
		break
	}
	check := CapabilityResult{Status: "fail", Detail: result.Error}
	if result.Tunnel {
		check = CapabilityResult{Status: "pass", RTTMS: result.RTTMS}
	}
	result.Capabilities = map[string]CapabilityResult{"E2E": check}
	return result
}

func probeScanEndpoint(ctx context.Context, p Profile, dialer *net.Dialer, timeout time.Duration, network, endpoint string) (time.Duration, bool, error) {
	request, err := session.DiagnosticRequest(p.Key, p.Domain, time.Now())
	if err != nil {
		return 0, false, err
	}
	q, err := v2Query(v2DiagnosticLabel, request.Packet[:], p.Domain, 1232)
	if err != nil {
		return 0, false, err
	}
	reply, rtt, err := scanExchange(ctx, dialer, timeout, network, endpoint, q)
	if err != nil {
		return 0, false, err
	}
	payload, err := v2ParseReply(q, reply)
	if err == nil && !session.VerifyDiagnostic(p.Key, p.Domain, request, payload) {
		err = session.ErrHandshake
	}
	return rtt, true, err
}

// Close the individual probe socket on cancellation so a paused scan does not
// need to wait for outstanding UDP read deadlines.
func scanExchange(ctx context.Context, dialer *net.Dialer, timeout time.Duration, network, endpoint string, msg *dns.Msg) (*dns.Msg, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &dns.Client{Net: network, Timeout: timeout, Dialer: dialer}
	conn, err := client.DialContext(ctx, endpoint)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return client.ExchangeWithConnContext(ctx, msg, conn)
}

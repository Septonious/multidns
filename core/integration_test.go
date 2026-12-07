package core

import (
		"context"
		"io"
	"net"
		"testing"
	
	"github.com/miekg/dns"
)

func testDNS(t testing.TB, handler dns.Handler) string {
	t.Helper()
	pc, e := net.ListenPacket("udp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	// Match the production listener so deliberate loss fixtures, rather than
	// small loopback kernel buffers, determine packet loss under the race detector.
	if udp, ok := pc.(*net.UDPConn); ok {
		_ = udp.SetReadBuffer(1 << 20)
		_ = udp.SetWriteBuffer(1 << 20)
	}
	s := &dns.Server{PacketConn: pc, Handler: handler}
	go s.ActivateAndServe()
	t.Cleanup(func() { s.Shutdown() })
	return pc.LocalAddr().String()
}
func testProfile(t testing.TB) (Profile, *Server) {
	t.Helper()
	s, e := NewServer("t.test", "0123456789abcdef0123456789abcdef")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go s.Cleanup(ctx)
	t.Cleanup(cancel)
	a := testDNS(t, s)
	b := testDNS(t, s)
	p := Profile{Domain: s.Domain, Key: s.Key, Groups: []Group{{Name: "race", Resolvers: []string{a, b}}}, TimeoutMS: 150}
	if e = p.Validate(); e != nil {
		t.Fatal(e)
	}
	return p, s
}
func echoTCP(t testing.TB) string {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func dualDNS(t testing.TB,h dns.Handler)string{
 t.Helper()
 l,e:=net.Listen("tcp","127.0.0.1:0");if e!=nil{t.Fatal(e)}
 pc,e:=net.ListenPacket("udp",l.Addr().String());if e!=nil{l.Close();t.Fatal(e)}
 u:=&dns.Server{PacketConn:pc,Handler:h};v:=&dns.Server{Listener:l,Handler:h}
 go u.ActivateAndServe();go v.ActivateAndServe()
 t.Cleanup(func(){u.Shutdown();v.Shutdown()})
 return l.Addr().String()
}

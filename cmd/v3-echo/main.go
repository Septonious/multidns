// v3-echo is a loopback-only diagnostic service. It cannot forward traffic.
package main

import (
	"flag"
	"log"
	"net"
	"net/netip"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8444", "literal loopback UDP endpoint")
	flag.Parse()
	ep, err := netip.ParseAddrPort(*listen)
	if err != nil || !ep.Addr().IsLoopback() || ep.Port() == 0 { log.Fatal("loopback UDP endpoint required") }
	c, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(ep))
	if err != nil { log.Fatal(err) }
	defer c.Close()
	buf := make([]byte, 1201)
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil { log.Fatal(err) }
		if n > 1200 || !from.Addr().IsLoopback() { continue }
		if _, err := c.WriteToUDPAddrPort(buf[:n], from); err != nil { log.Print("echo write failed") }
	}
}

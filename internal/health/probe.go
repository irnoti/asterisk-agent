package health

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"time"
)

const (
	probeTries = 2
	probeWait  = 2 * time.Second
)

// SIPProbe sends an OPTIONS from a new local port. Any SIP answer, a refusal included, proves that packets go out and come back.
func SIPProbe(ctx context.Context, hostport string) Probe {
	p := Probe{Host: hostport}
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = strings.Trim(hostport, "[]"), "5060"
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(lctx, host)
	if err != nil || len(addrs) == 0 {
		p.Result = "dns_failed"
		return p
	}
	p.IP = addrs[0]
	conn, err := net.Dial("udp", net.JoinHostPort(p.IP, port))
	if err != nil {
		p.Result = "send_failed"
		return p
	}
	defer conn.Close()
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	tag, local := hex.EncodeToString(id), conn.LocalAddr().String()
	msg := fmt.Sprintf("OPTIONS sip:%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK%s;rport\r\nMax-Forwards: 70\r\nFrom: <sip:ping@%s>;tag=%s\r\nTo: <sip:%s>\r\nCall-ID: %s\r\nCSeq: 1 OPTIONS\r\nContact: <sip:ping@%s>\r\nContent-Length: 0\r\n\r\n",
		host, local, tag, local, tag, host, tag, local)
	buf := make([]byte, 2048)
	p.Result = "no_reply"
	for i := 0; i < probeTries && ctx.Err() == nil; i++ {
		if _, err := conn.Write([]byte(msg)); err != nil {
			p.Result = "send_failed"
			return p
		}
		_ = conn.SetReadDeadline(time.Now().Add(probeWait))
		if n, err := conn.Read(buf); err == nil && strings.HasPrefix(string(buf[:n]), "SIP/2.0 ") {
			p.Result = "reply"
			return p
		}
	}
	return p
}

package health

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	uptimeLine = regexp.MustCompile(`(?m)^System uptime:\s*(\d+)`)
	// "Reg.Time" is the last successful registration; it is empty when there never was one.
	sipRegistryLine = regexp.MustCompile(`^(\S+)\s+[YN]\s+(\S+)\s+\d+\s+(Registered|Unregistered|Request Sent|Auth\. Sent|Rejected|Timeout|No Authentication|Unknown|Failed)\s*(.*)$`)
	sipPeerStatus   = regexp.MustCompile(`\b(OK|LAGGED) \((\d+) ms\)|\b(UNREACHABLE|UNKNOWN)\b`)
	pjsipRegLine    = regexp.MustCompile(`^\s*([^/\s]+)/(sips?:\S+)\s.*?\b(Registered|Unregistered|Rejected|Stopped)\b`)
	pjsipContact    = regexp.MustCompile(`^\s*Contact:\s+([^/\s]+)/(sips?:\S+)\s+\S+\s+(Avail|Unavail|Unknown)\S*\s+(\S+)`)
)

func parseUptime(out string) (int, bool) {
	m := uptimeLine.FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	return n, true
}

// parseSIPRegistry reads `sip show registry` (chan_sip). Asterisk prints local time, so loc is the server's zone.
func parseSIPRegistry(out string, loc *time.Location) (regs []Registration) {
	for _, l := range strings.Split(out, "\n") {
		m := sipRegistryLine.FindStringSubmatch(strings.TrimRight(l, " \r"))
		if m == nil {
			continue
		}
		r := Registration{Driver: "sip", Name: m[2], Host: m[1], State: strings.ToLower(m[3])}
		if t, err := time.ParseInLocation("Mon, 02 Jan 2006 15:04:05", strings.TrimSpace(m[4]), loc); err == nil {
			r.LastOkAt = t.UTC().Format(time.RFC3339)
		}
		regs = append(regs, r)
	}
	return
}

// parseSIPPeers keeps only trunks: a peer with a fixed address that Asterisk monitors. A dynamic peer is a phone, and a phone that is
// switched off is not a fault of the server.
func parseSIPPeers(out string) (trunks []Trunk) {
	dyn := -1
	for _, l := range strings.Split(out, "\n") {
		if dyn < 0 {
			if strings.HasPrefix(l, "Name/username") {
				dyn = strings.Index(l, " Dyn ")
			}
			continue
		}
		m := sipPeerStatus.FindStringSubmatch(l)
		if m == nil || len(l) < dyn+5 || strings.Contains(l[dyn:dyn+5], "D") {
			continue
		}
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasSuffix(l, "offline]") {
			continue
		}
		t := Trunk{Driver: "sip", Name: strings.SplitN(f[0], "/", 2)[0], Host: f[1], State: strings.ToLower(m[1] + m[3])}
		t.RttMs, _ = strconv.Atoi(m[2])
		trunks = append(trunks, t)
	}
	return
}

func parsePJSIPRegistrations(out string) (regs []Registration) {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "<Registration/") {
			continue
		}
		if m := pjsipRegLine.FindStringSubmatch(l); m != nil {
			regs = append(regs, Registration{Driver: "pjsip", Name: m[1], Host: uriHost(m[2]), State: strings.ToLower(m[3]), transport: uriTransport(m[2])})
		}
	}
	return
}

// parsePJSIPContacts keeps the contacts without a user part (sip:host:port): that is how a trunk's fixed contact is written, while a
// registered phone is always sip:user@host.
func parsePJSIPContacts(out string) (trunks []Trunk) {
	for _, l := range strings.Split(out, "\n") {
		m := pjsipContact.FindStringSubmatch(l)
		if m == nil || strings.Contains(m[2], "@") {
			continue
		}
		t := Trunk{Driver: "pjsip", Name: m[1], Host: uriHost(m[2]), State: map[string]string{"Avail": "ok", "Unavail": "unreachable", "Unknown": "unknown"}[m[3]]}
		if ms, err := strconv.ParseFloat(m[4], 64); err == nil && ms > 0 && ms < 1e6 {
			t.RttMs = int(ms)
		}
		trunks = append(trunks, t)
	}
	return
}

// uriHost turns sip:user@host:port;params into host:port.
func uriHost(uri string) string {
	s := uri[strings.Index(uri, ":")+1:]
	s = strings.SplitN(s, ";", 2)[0]
	return s[strings.LastIndex(s, "@")+1:]
}

func uriTransport(uri string) string {
	if strings.HasPrefix(uri, "sips:") {
		return "tls"
	}
	if i := strings.Index(strings.ToLower(uri), ";transport="); i >= 0 {
		return strings.SplitN(strings.ToLower(uri[i+len(";transport="):]), ";", 2)[0]
	}
	return "udp"
}

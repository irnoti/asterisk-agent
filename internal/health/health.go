// Package health looks at the local Asterisk and the machine it runs on and reports plain facts. What counts as a problem, and who is
// told about it, is decided by the platform. Nothing here changes the server.
package health

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

const (
	cliTimeout = 10 * time.Second
	// MaxItems bounds each list, so a server with thousands of peers cannot produce a heartbeat the platform refuses.
	MaxItems  = 200
	maxProbes = 5
)

// Registration is one outbound registration to an operator. State is what Asterisk prints, in lower case ("registered", "request sent", "rejected" …).
type Registration struct {
	Driver string `json:"driver"` // sip | pjsip
	Name   string `json:"name"`   // chan_sip: the user name (the line); pjsip: the registration object
	Host   string `json:"host"`
	State  string `json:"state"`
	// LastOkAt is the last successful registration (UTC); only chan_sip tells.
	LastOkAt  string `json:"lastOkAt,omitempty"`
	transport string
}

func (r Registration) up() bool { return r.State == "registered" }

// Trunk is a fixed peer Asterisk itself monitors with OPTIONS. State: ok | lagged | unreachable | unknown.
type Trunk struct {
	Driver string `json:"driver"`
	Name   string `json:"name"`
	Host   string `json:"host"`
	State  string `json:"state"`
	RttMs  int    `json:"rttMs,omitempty"`
}

// Probe is the agent's own check of an operator that a registration is failing with, sent from a fresh local port. It separates "the
// network carries nothing" from "the operator answers but refuses us". Result: reply | no_reply | dns_failed | send_failed.
type Probe struct {
	Host   string `json:"host"`
	IP     string `json:"ip,omitempty"`
	Result string `json:"result"`
}

type Machine struct {
	Load1   float64 `json:"load1"`
	CPUs    int     `json:"cpus"`
	MemPct  int     `json:"memPct"`
	DiskPct int     `json:"diskPct"`
}

type Report struct {
	// CLI is false when there is no asterisk command here (Asterisk in a container, for example); Asterisk is then unknown, not down.
	CLI           bool           `json:"cli"`
	Asterisk      bool           `json:"asterisk"`
	UptimeSec     int            `json:"uptimeSec"`
	Registrations []Registration `json:"registrations"`
	Trunks        []Trunk        `json:"trunks"`
	Probes        []Probe        `json:"probes"`
	Machine       *Machine       `json:"machine,omitempty"`
}

// Runner runs a command (see installer.ExecRunner).
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type Collector struct {
	Runner Runner
	// Probe and Machine are replaced in tests.
	Probe   func(ctx context.Context, host string) Probe
	Machine func() *Machine
}

func New(r Runner) *Collector { return &Collector{Runner: r, Probe: SIPProbe, Machine: readMachine} }

func (c *Collector) cli(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	return c.Runner.Run(ctx, "asterisk", "-rx", cmd)
}

// Collect never fails: whatever cannot be read is reported as missing.
func (c *Collector) Collect(ctx context.Context) Report {
	rep := Report{CLI: true, Registrations: []Registration{}, Trunks: []Trunk{}, Probes: []Probe{}, Machine: c.Machine()}
	out, err := c.cli(ctx, "core show uptime seconds")
	if errors.Is(err, exec.ErrNotFound) {
		rep.CLI = false
		return rep
	}
	if rep.UptimeSec, rep.Asterisk = parseUptime(out); !rep.Asterisk {
		return rep
	}
	// a driver that is not loaded answers "No such command", which parses to nothing
	read := func(cmd string) string { out, _ := c.cli(ctx, cmd); return out }
	rep.Registrations = append(rep.Registrations, parseSIPRegistry(read("sip show registry"), time.Local)...)
	rep.Registrations = append(rep.Registrations, parsePJSIPRegistrations(read("pjsip show registrations"))...)
	rep.Trunks = append(rep.Trunks, parseSIPPeers(read("sip show peers"))...)
	rep.Trunks = append(rep.Trunks, parsePJSIPContacts(read("pjsip show contacts"))...)
	rep.Registrations = rep.Registrations[:min(len(rep.Registrations), MaxItems)]
	rep.Trunks = rep.Trunks[:min(len(rep.Trunks), MaxItems)]

	seen := map[string]bool{}
	for _, r := range rep.Registrations {
		// the probe speaks UDP; silence there would say nothing about a TCP or TLS trunk
		if r.up() || seen[r.Host] || len(rep.Probes) >= maxProbes || (r.transport != "" && r.transport != "udp") {
			continue
		}
		seen[r.Host] = true
		rep.Probes = append(rep.Probes, c.Probe(ctx, r.Host))
	}
	return rep
}

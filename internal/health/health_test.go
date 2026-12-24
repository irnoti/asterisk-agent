package health

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"
)

// testdata holds the output of a real Asterisk 20 with chan_sip and chan_pjsip: two lines whose operator never answers, a healthy one, a
// refused one, a phone that is off, and a PJSIP trunk that is down.
func data(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseSIPRegistry(t *testing.T) {
	want := []Registration{
		{Driver: "sip", Name: "3191011235", Host: "127.0.0.1:5999", State: "request sent"},
		{Driver: "sip", Name: "2191018506", Host: "127.0.0.1:5999", State: "request sent"},
		{Driver: "sip", Name: "1001", Host: "127.0.0.1:5080", State: "registered", LastOkAt: "2026-12-24T07:55:32Z"},
		{Driver: "sip", Name: "1001", Host: "127.0.0.1:5080", State: "auth. sent"},
	}
	if got := parseSIPRegistry(data(t, "sip_registry"), time.UTC); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	// a line that used to work: the state is stale but the time of the last success stays; it is printed in the server's zone
	got := parseSIPRegistry("voip.example.ir:5060                    Y      3191011235         105 Request Sent         Mon, 21 Dec 2026 15:34:35", time.FixedZone("Tehran", 12600))
	if len(got) != 1 || got[0].State != "request sent" || got[0].LastOkAt != "2026-12-21T12:04:35Z" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseTrunksSkipsPhones(t *testing.T) {
	want := []Trunk{{Driver: "sip", Name: "asiatech-6838", Host: "127.0.0.1", State: "unreachable"}, {Driver: "sip", Name: "good-trunk", Host: "127.0.0.1", State: "ok", RttMs: 1001}}
	if got := parseSIPPeers(data(t, "sip_peers")); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if got := parsePJSIPContacts(data(t, "pjsip_contacts")); !reflect.DeepEqual(got, []Trunk{{Driver: "pjsip", Name: "trunk", Host: "127.0.0.1:5999", State: "unreachable"}}) {
		t.Fatalf("got %+v", got)
	}
}

func TestParsePJSIPRegistrations(t *testing.T) {
	want := []Registration{{Driver: "pjsip", Name: "trunk-reg", Host: "127.0.0.1:5999", State: "unregistered", transport: "udp"}}
	if got := parsePJSIPRegistrations(data(t, "pjsip_registrations")); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

type fakeRunner func(cmd string) (string, error)

func (f fakeRunner) Run(_ context.Context, _ string, args ...string) (string, error) {
	return f(args[1])
}

func collector(f fakeRunner) (*Collector, *[]string) {
	var probed []string
	return &Collector{Runner: f, Machine: func() *Machine { return nil }, Probe: func(_ context.Context, h string) Probe {
		probed = append(probed, h)
		return Probe{Host: h, Result: "no_reply"}
	}}, &probed
}

func TestCollect(t *testing.T) {
	files := map[string]string{"sip show registry": "sip_registry", "sip show peers": "sip_peers", "pjsip show registrations": "pjsip_registrations", "pjsip show contacts": "pjsip_contacts"}
	c, probed := collector(func(cmd string) (string, error) {
		if f, ok := files[cmd]; ok {
			return data(t, f), nil
		}
		return "System uptime: 25\nLast reload: 25", nil
	})
	rep := c.Collect(context.Background())
	if !rep.CLI || !rep.Asterisk || rep.UptimeSec != 25 || len(rep.Registrations) != 5 || len(rep.Trunks) != 3 {
		t.Fatalf("got %+v", rep)
	}
	// each failing operator once, however many lines it carries
	if !reflect.DeepEqual(*probed, []string{"127.0.0.1:5999", "127.0.0.1:5080"}) {
		t.Fatalf("probed %v", *probed)
	}
}

func TestCollectAsteriskDownOrAbsent(t *testing.T) {
	c, _ := collector(func(string) (string, error) {
		return "Unable to connect to remote asterisk (does /var/run/asterisk/asterisk.ctl exist?)", errors.New("exit status 1")
	})
	if rep := c.Collect(context.Background()); !rep.CLI || rep.Asterisk {
		t.Fatalf("down: %+v", rep)
	}
	c, _ = collector(func(string) (string, error) { return "", &exec.Error{Name: "asterisk", Err: exec.ErrNotFound} })
	if rep := c.Collect(context.Background()); rep.CLI {
		t.Fatalf("absent: %+v", rep)
	}
}

func TestSIPProbe(t *testing.T) {
	srv, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		b := make([]byte, 2048)
		if _, a, err := srv.ReadFrom(b); err == nil {
			_, _ = srv.WriteTo([]byte("SIP/2.0 403 Forbidden\r\n\r\n"), a)
		}
	}()
	if p := SIPProbe(context.Background(), srv.LocalAddr().String()); p.Result != "reply" || p.IP != "127.0.0.1" {
		t.Fatalf("got %+v", p)
	}
	silent, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer silent.Close()
	if p := SIPProbe(context.Background(), silent.LocalAddr().String()); p.Result != "no_reply" {
		t.Fatalf("got %+v", p)
	}
}

func TestMemPct(t *testing.T) {
	if n := memPct("MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 250 kB\n"); n != 75 {
		t.Fatal(n)
	}
	if n := memPct("MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 50 kB\nCached: 150 kB\n"); n != 70 {
		t.Fatal(n)
	}
}

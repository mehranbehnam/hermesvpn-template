//go:build hvtest

package main

import (
	"os"
	"strings"
	"testing"
)

func TestZZSpeed(t *testing.T) {
	b, _ := os.ReadFile(os.Getenv("HV_LINKS"))
	ls := strings.Fields(string(b))
	var alts []obj
	for _, l := range ls[1:] {
		if ob, err := OutboundFromURI(l); err == nil {
			alts = append(alts, ob)
		}
	}
	if err := extractCore(); err != nil {
		t.Fatal(err)
	}
	choosePorts()
	cfg, _, err := BuildFromEntry(Entry{URI: ls[0], Name: "Main"}, BuildOptions{Mode: "proxy", RouteMode: "bypass_iran", DNSServer: "1.1.1.1", Alternates: alts})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCore()
	if err := c.Start(cfg, "test"); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	t.Logf("test ports %v", routeTestPorts)
	ok := 0
	for i, p := range routeTestPorts {
		r := timeRoute(p)
		t.Logf("route px-%d: %.1f MB/s", i, r/1e6)
		if r > 0 {
			ok++
		}
	}
	if ok == 0 {
		t.Fatal("no route measured")
	}
}

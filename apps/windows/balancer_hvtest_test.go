//go:build hvtest

package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func balCase(t *testing.T, name string, links []string, breakFast bool) {
	var outs []obj
	for i, l := range links {
		ob, err := OutboundFromURI(l)
		if err != nil {
			t.Fatal(err)
		}
		if breakFast && i == 0 { // the selected route goes dead
			ob["settings"].(obj)["vnext"].(arr)[0].(obj)["address"] = "192.0.2.1" // dead
		}
		outs = append(outs, ob)
	}
	choosePorts()
	cfg, _, err := BuildConfig(outs[0], BuildOptions{Mode: "proxy", RouteMode: "bypass_iran", Alternates: outs[1:]})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(cfg), 0o600)
	x := exec.Command(os.Getenv("HV_XRAY"), "run", "-c", p)
	x.Env = append(os.Environ(), "XRAY_LOCATION_ASSET="+os.Getenv("HV_ASSETS"))
	logf, _ := os.Create(filepath.Join(dir, "x.log"))
	x.Stdout, x.Stderr = logf, logf
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	defer x.Process.Kill()
	time.Sleep(25 * time.Second) // let the observatory probe once
	pu, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", httpPort))
	cl := &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	for _, u := range []string{"https://i.pinimg.com/originals/d5/3b/01/d53b014d86a6b6761bf649a0ed813c2b.png", "https://speed.cloudflare.com/__down?bytes=20000000", "https://chatgpt.com/", "https://ws.chatgpt.com/"} {
		st := time.Now()
		resp, err := cl.Get(u)
		if err != nil {
			t.Errorf("%s %s: %v", name, u, err)
			continue
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		t.Logf("%s: %d %d bytes %.1fs", name, resp.StatusCode, n, time.Since(st).Seconds())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "x.log"))
	sel := ""
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "balancer") || strings.Contains(l, "observatory") {
			sel = l
		}
	}
	t.Logf("%s: last balancer/observatory log: %.160s", name, sel)
}

func TestZZBalancer(t *testing.T) {
	if os.Getenv("HV_LINKS") == "" || os.Getenv("HV_XRAY") == "" {
		t.Skip("HV_LINKS/HV_XRAY not set")
	}
	b, _ := os.ReadFile(os.Getenv("HV_LINKS"))
	links := strings.Fields(string(b))
	balCase(t, "all-healthy", links, false)
	balCase(t, "selected-route-dead", links, true)
}

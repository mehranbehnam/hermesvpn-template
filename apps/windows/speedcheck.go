package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// Background check of the Cloudflare routes (Main, Main 2/3/4): once a day, a while after
// connecting, each route downloads the same 1 MB file one after another through its own local
// test port. The fastest is remembered per account and used from the NEXT connect on — the
// running connection is never restarted or switched.
const speedTestURL = apiBase + "/dl/hv-speed-1m.zip"

func copyPorts(m map[int]int) map[int]int {
	out := make(map[int]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func timeRoute(port int) float64 {
	pu, _ := url.Parse(fmt.Sprintf("socks5://127.0.0.1:%d", port))
	cl := http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}}
	start := time.Now()
	resp, err := cl.Get(speedTestURL)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	n, _ := io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 200 || n < 1000000 {
		return 0
	}
	return float64(n) / time.Since(start).Seconds()
}

func (a *App) speedCheck(gen int, e Entry, alternates []obj, ports map[int]int) {
	key := accountKey(e)
	if time.Now().Unix()-a.prefs.GetInt64("route_fast_ts:"+key, 0) < 24*3600 {
		return
	}
	time.Sleep(12 * time.Second)
	idx := make([]int, 0, len(ports))
	for i := range ports {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	uris := map[int]string{0: e.URI}
	_, alt := a.accountAlternateList(e)
	for j, u := range alt {
		uris[j+1] = u
	}
	best, bestRate := -1, 0.0
	for _, i := range idx {
		if gen != a.speedGen || !a.core.Running() {
			return
		}
		r := timeRoute(ports[i])
		if r > bestRate {
			best, bestRate = i, r
		}
	}
	if best < 0 || uris[best] == "" {
		return
	}
	a.prefs.SetMany(map[string]any{"route_fast:" + key: uris[best], "route_fast_ts:" + key: time.Now().Unix()})
}

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"
)

// diagBeta: owner-only beta builds send the tunnel core's log (connections, routing decisions,
// errors) to our server every 15 s, so problems seen on the owner's own line can be diagnosed
// from the server. Must be false in any build released to customers.
const diagBeta = false

const diagKey = "hv-diag-2026-11"

func (a *App) diagLoop() {
	if !diagBeta {
		return
	}
	for {
		time.Sleep(15 * time.Second)
		if a.core == nil || a.core.logBuf == nil {
			continue
		}
		lines := a.core.logBuf.TakeDiag()
		if len(lines) == 0 {
			continue
		}
		info := map[string]any{}
		snap := a.prefs.Snapshot()
		for _, k := range []string{"route_mode", "tunnel_mode", "excluded_apps", "included_apps", "enable_ipv6",
			"mux_enabled", "dns_server", "win_connection_mode", "bypass_lan", "last_tun_summary"} {
			if v, ok := snap[k]; ok {
				info[k] = v
			}
		}
		if e := a.store.Selected(); e != nil {
			info["selected"] = e.Name
		}
		body, _ := json.Marshal(map[string]any{
			"device":  a.prefs.GetString("device_id", "unknown"),
			"version": AppVersionName,
			"info":    info,
			"lines":   lines,
		})
		req, err := http.NewRequest("POST", apiBase+"/app/diag", bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Diag-Key", diagKey)
		req.Header.Set("User-Agent", "HermesVPN-Windows/"+AppVersionName)
		c := http.Client{Timeout: 20 * time.Second}
		if resp, err := c.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

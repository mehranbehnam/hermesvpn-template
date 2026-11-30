package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Port of VlessConfig.kt. The routing/DNS part is kept identical to Android;
// only the inbound side differs (Windows Wintun TUN instead of Android's fd).

const (
	irDNSPrimary   = "178.22.122.100"
	irDNSSecondary = "185.51.200.2"
)

// Local ports. Preferred values match Android; if another program (another VPN
// client, or a leftover process) holds one, a free port is picked instead.
var (
	socksPort = 10808
	httpPort  = 10809
	apiPort   = 10813
)

func freePort(preferred int) int {
	if preferred == 0 {
		if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
			defer l.Close()
			return l.Addr().(*net.TCPAddr).Port
		}
		return 0
	}
	if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
		l.Close()
		return preferred
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return preferred
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// choosePorts is called right before each connect.
func choosePorts() {
	socksPort = freePort(10808)
	httpPort = freePort(10809)
	if httpPort == socksPort {
		httpPort = freePort(0)
	}
	apiPort = freePort(10813)
	for apiPort == socksPort || apiPort == httpPort {
		apiPort = freePort(0)
	}
}

// Same list as HermesVpnService.PUBLIC_IPV4_ROUTES: everything except private/LAN ranges.
var publicIPv4Routes = []string{
	"0.0.0.0/5", "8.0.0.0/7", "11.0.0.0/8", "12.0.0.0/6", "16.0.0.0/4", "32.0.0.0/3", "64.0.0.0/3",
	"96.0.0.0/4", "112.0.0.0/5", "120.0.0.0/6", "124.0.0.0/7", "126.0.0.0/8", "128.0.0.0/3",
	"160.0.0.0/5", "168.0.0.0/8", "169.0.0.0/9", "169.128.0.0/10", "169.192.0.0/11", "169.224.0.0/12",
	"169.240.0.0/13", "169.248.0.0/14", "169.252.0.0/15", "169.255.0.0/16", "170.0.0.0/7",
	"172.0.0.0/12", "172.32.0.0/11", "172.64.0.0/10", "172.128.0.0/9", "173.0.0.0/8", "174.0.0.0/7",
	"176.0.0.0/4", "192.0.0.0/9", "192.128.0.0/11", "192.160.0.0/13", "192.169.0.0/16",
	"192.170.0.0/15", "192.172.0.0/14", "192.176.0.0/12", "192.192.0.0/10", "193.0.0.0/8",
	"194.0.0.0/7", "196.0.0.0/6", "200.0.0.0/5", "208.0.0.0/4",
}

type BuildOptions struct {
	Mode        string // "tun" or "proxy"
	Mux         bool
	BypassLAN   bool
	IPv6        bool
	RouteMode   string // "global" or "bypass_iran"
	DNSServer   string
	SplitMode   string // "exclude" / "include"
	SplitApps   []string
	WfpLeak     bool
	ProxyDomain []string
	DirectDom   []string
	// emergency route: proxy outbound is the local SOCKS of the engine (no UDP)
	Tunnel       bool
	TunnelDirect []string // IPs the engine dials itself → always direct
	// Alternates: the account's other routes (Reality, XHTTP, Main 2-4 …). When set, the
	// core gets all of them and picks the healthy, fastest one by itself (observatory +
	// balancer), switching within seconds if a route is cut — the customer only presses Connect.
	Alternates []obj
}

type obj = map[string]any
type arr = []any

func parseQuery(raw string) map[string]string {
	out := map[string]string{}
	for _, p := range strings.Split(raw, "&") {
		i := strings.Index(p, "=")
		if i < 0 {
			continue
		}
		v, err := url.QueryUnescape(p[i+1:])
		if err != nil {
			v = p[i+1:]
		}
		out[p[:i]] = v
	}
	return out
}

func get(m map[string]string, k, def string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}

func buildStreamSettings(security string, q map[string]string) obj {
	network := get(q, "type", "tcp")
	ss := obj{"network": network}
	switch security {
	case "tls":
		ss["security"] = "tls"
		sni := q["sni"]
		if sni == "" {
			sni = q["host"]
		}
		tls := obj{"serverName": sni, "fingerprint": get(q, "fp", "chrome")}
		if a := q["alpn"]; a != "" {
			al := arr{}
			for _, x := range strings.Split(a, ",") {
				al = append(al, x)
			}
			tls["alpn"] = al
		}
		if q["allowInsecure"] == "1" || q["insecure"] == "1" {
			tls["allowInsecure"] = true
		}
		ss["tlsSettings"] = tls
		ss["finalmask"] = tlsHelloFragment()
	case "reality":
		ss["security"] = "reality"
		ss["realitySettings"] = obj{
			"serverName":  q["sni"],
			"fingerprint": get(q, "fp", "chrome"),
			"publicKey":   q["pbk"],
			"shortId":     q["sid"],
			"spiderX":     get(q, "spx", "/"),
		}
	default:
		ss["security"] = "none"
	}
	switch network {
	case "ws":
		ss["wsSettings"] = obj{"path": get(q, "path", "/"), "host": q["host"]}
	case "grpc":
		ss["grpcSettings"] = obj{"serviceName": q["serviceName"], "multiMode": q["mode"] == "multi"}
	case "httpupgrade":
		ss["httpupgradeSettings"] = obj{"path": get(q, "path", "/"), "host": q["host"]}
	case "xhttp", "splithttp":
		ss["network"] = "xhttp"
		x := obj{"path": get(q, "path", "/"), "host": q["host"]}
		if m := q["mode"]; m != "" {
			x["mode"] = m
		}
		ss["xhttpSettings"] = x
	case "tcp":
		if q["headerType"] == "http" {
			ss["tcpSettings"] = obj{"header": obj{"type": "http", "request": obj{
				"path": arr{get(q, "path", "/")}, "headers": obj{"Host": arr{q["host"]}},
			}}}
		}
	}
	return ss
}

// tlsHelloFragment splits the TLS ClientHello into several small TLS records sent as separate
// TCP segments. Filtering boxes that read the SNI from the first packet to throttle or cut the
// connection (images/ChatGPT stall while text loads) can no longer classify it. Valid TLS, so
// Cloudflare and every normal server accept it; costs only a few ms per new connection.
func tlsHelloFragment() obj {
	return obj{"tcp": arr{obj{"type": "fragment", "settings": obj{
		"packets": "tlshello",
		"lengths": arr{"10-20", "100-200"},
		"delay":   0, // all records in one write: no added latency per connection
	}}}}
}

func splitHostPort(u *url.URL) (string, int, error) {
	host := u.Hostname()
	if host == "" {
		return "", 0, errors.New("آدرس سرور در لینک پیدا نشد")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 {
		return "", 0, errors.New("پورت در لینک پیدا نشد")
	}
	return host, port, nil
}

func decodeVmess(link string) map[string]any {
	b, err := b64decodeAny(strings.TrimPrefix(strings.TrimSpace(link), "vmess://"))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

// OutboundFromURI turns a share link into an Xray outbound. VLESS follows
// VlessConfig.buildXrayConfig exactly; the other protocols are an addition so
// that configs the app lets you import also connect.
func OutboundFromURI(link string) (obj, error) {
	link = strings.TrimSpace(link)
	scheme := strings.ToLower(link[:max(0, strings.Index(link, "://"))])
	switch scheme {
	case "vless":
		u, err := url.Parse(link)
		if err != nil {
			return nil, fmt.Errorf("لینک نامعتبر است: %v", err)
		}
		if u.User == nil || u.User.Username() == "" {
			return nil, errors.New("UUID در لینک پیدا نشد")
		}
		host, port, err := splitHostPort(u)
		if err != nil {
			return nil, err
		}
		q := parseQuery(u.RawQuery)
		sec := get(q, "security", "none")
		user := obj{"id": u.User.Username(), "encryption": get(q, "encryption", "none")}
		if sec == "reality" {
			user["flow"] = get(q, "flow", "xtls-rprx-vision")
		} else if f := q["flow"]; f != "" {
			user["flow"] = f
		}
		return obj{
			"protocol": "vless", "tag": "proxy",
			"settings":       obj{"vnext": arr{obj{"address": host, "port": port, "users": arr{user}}}},
			"streamSettings": buildStreamSettings(sec, q),
		}, nil
	case "trojan":
		u, err := url.Parse(link)
		if err != nil {
			return nil, err
		}
		host, port, err := splitHostPort(u)
		if err != nil {
			return nil, err
		}
		q := parseQuery(u.RawQuery)
		pw := ""
		if u.User != nil {
			pw = u.User.Username()
		}
		sec := get(q, "security", "tls")
		if q["sni"] == "" && q["host"] == "" && sec == "tls" {
			q["sni"] = host
		}
		return obj{
			"protocol": "trojan", "tag": "proxy",
			"settings":       obj{"servers": arr{obj{"address": host, "port": port, "password": pw}}},
			"streamSettings": buildStreamSettings(sec, q),
		}, nil
	case "vmess":
		v := decodeVmess(link)
		if v == nil {
			return nil, errors.New("لینک vmess نامعتبر است")
		}
		s := func(k string) string {
			if x, ok := v[k]; ok && x != nil {
				return strings.TrimSpace(fmt.Sprint(x))
			}
			return ""
		}
		port, _ := strconv.Atoi(s("port"))
		aid, _ := strconv.Atoi(s("aid"))
		q := map[string]string{"type": s("net"), "host": s("host"), "path": s("path"), "sni": s("sni"), "fp": s("fp"), "alpn": s("alpn"), "headerType": s("type")}
		if q["type"] == "" {
			q["type"] = "tcp"
		}
		sec := s("tls")
		if sec == "" {
			sec = "none"
		}
		scy := s("scy")
		if scy == "" {
			scy = "auto"
		}
		return obj{
			"protocol": "vmess", "tag": "proxy",
			"settings":       obj{"vnext": arr{obj{"address": s("add"), "port": port, "users": arr{obj{"id": s("id"), "alterId": aid, "security": scy}}}}},
			"streamSettings": buildStreamSettings(sec, q),
		}, nil
	case "ss":
		rest := strings.TrimPrefix(link, link[:5])
		if h := strings.Index(rest, "#"); h >= 0 {
			rest = rest[:h]
		}
		if q := strings.Index(rest, "?"); q >= 0 {
			rest = rest[:q]
		}
		rest = strings.TrimSuffix(rest, "/")
		var method, pw, hostport string
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			ui := rest[:at]
			hostport = rest[at+1:]
			if d, err := url.PathUnescape(ui); err == nil {
				ui = d
			}
			if b, err := b64decodeAny(ui); err == nil && strings.Contains(string(b), ":") {
				ui = string(b)
			}
			i := strings.Index(ui, ":")
			if i < 0 {
				return nil, errors.New("لینک ss نامعتبر است")
			}
			method, pw = ui[:i], ui[i+1:]
		} else {
			b, err := b64decodeAny(rest)
			if err != nil {
				return nil, errors.New("لینک ss نامعتبر است")
			}
			full := string(b)
			at := strings.LastIndex(full, "@")
			i := strings.Index(full, ":")
			if at < 0 || i < 0 || i > at {
				return nil, errors.New("لینک ss نامعتبر است")
			}
			method, pw, hostport = full[:i], full[i+1:at], full[at+1:]
		}
		h, p, err := net.SplitHostPort(hostport)
		if err != nil {
			return nil, errors.New("پورت در لینک پیدا نشد")
		}
		port, _ := strconv.Atoi(p)
		return obj{
			"protocol": "shadowsocks", "tag": "proxy",
			"settings": obj{"servers": arr{obj{"address": h, "port": port, "method": method, "password": pw}}},
		}, nil
	case "socks":
		u, err := url.Parse(link)
		if err != nil {
			return nil, err
		}
		host, port, err := splitHostPort(u)
		if err != nil {
			return nil, err
		}
		srv := obj{"address": host, "port": port}
		if u.User != nil && u.User.Username() != "" {
			ui := u.User.Username()
			if p, ok := u.User.Password(); ok {
				srv["users"] = arr{obj{"user": ui, "pass": p}}
			} else if b, err := b64decodeAny(ui); err == nil && strings.Contains(string(b), ":") {
				i := strings.Index(string(b), ":")
				srv["users"] = arr{obj{"user": string(b)[:i], "pass": string(b)[i+1:]}}
			}
		}
		return obj{"protocol": "socks", "tag": "proxy", "settings": obj{"servers": arr{srv}}}, nil
	}
	return nil, errors.New("این نوع لینک در نسخه‌ی ویندوز پشتیبانی نمی‌شود")
}

var ipv4Re = regexp.MustCompile(`^[0-9.]+$`)

// pinAddress resolves the server domain once (IPv4) and pins it, exactly like
// Android. Returns the resolved IPs (used for diagnostics).
func pinAddress(out obj) []string {
	settings, _ := out["settings"].(obj)
	if settings == nil {
		return nil
	}
	var target obj
	for _, key := range []string{"vnext", "servers"} {
		if a, ok := settings[key].(arr); ok && len(a) > 0 {
			target, _ = a[0].(obj)
		}
	}
	if target == nil {
		return nil
	}
	addr, _ := target["address"].(string)
	if addr == "" || ipv4Re.MatchString(addr) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", addr)
	if err != nil || len(ips) == 0 {
		return nil
	}
	res := []string{}
	for _, ip := range ips {
		res = append(res, ip.String())
	}
	target["address"] = res[0]
	return res
}

// applyMux multiplexes many browser connections over a few long-lived tunnel connections.
// Always on for WebSocket/HTTPUpgrade (Cloudflare) routes: a page like Pinterest opens dozens of
// connections at once and some operators cut bursts of new TLS connections to Cloudflare, so
// images/ChatGPT break while text loads. XHTTP multiplexes by itself; Reality uses Vision.
func applyMux(out obj, enabled bool) {
	udpOnly := false
	if ss, ok := out["streamSettings"].(obj); ok {
		if n, _ := ss["network"].(string); !enabled && (n == "ws" || n == "httpupgrade") {
			// TCP stays on parallel connections (fast downloads); only UDP — above all the DNS
			// lookups that now travel inside the tunnel — shares one long-lived connection, so a
			// lookup costs one round trip instead of a new TLS connection to Cloudflare.
			enabled, udpOnly = true, true
		}
	}
	if !enabled {
		return
	}
	switch out["protocol"] {
	case "vless", "vmess", "trojan":
	default:
		return // socks (emergency route) and others: no mux
	}
	if _, ok := out["mux"]; ok {
		return
	}
	flow := ""
	if s, ok := out["settings"].(obj); ok {
		if v, ok := s["vnext"].(arr); ok && len(v) > 0 {
			if vo, ok := v[0].(obj); ok {
				if us, ok := vo["users"].(arr); ok && len(us) > 0 {
					if u, ok := us[0].(obj); ok {
						flow, _ = u["flow"].(string)
					}
				}
			}
		}
	}
	if strings.Contains(strings.ToLower(flow), "vision") {
		return
	}
	if udpOnly {
		out["mux"] = obj{"enabled": true, "concurrency": -1, "xudpConcurrency": 16, "xudpProxyUDP443": "reject"}
		return
	}
	out["mux"] = obj{"enabled": true, "concurrency": 8, "xudpConcurrency": 8, "xudpProxyUDP443": "reject"}
}

func coreLogLevel() string {
	if diagBeta {
		return "info"
	}
	return "warning"
}

func rule(kv ...any) obj {
	r := obj{"type": "field"}
	for i := 0; i+1 < len(kv); i += 2 {
		r[kv[i].(string)] = kv[i+1]
	}
	return r
}

func strArr(s ...string) arr {
	a := arr{}
	for _, x := range s {
		a = append(a, x)
	}
	return a
}

// BuildConfig = VlessConfig.wrapOutbound for Windows.
func BuildConfig(outbound obj, o BuildOptions) (string, []string, error) {
	outbound["tag"] = "proxy"
	ips := pinAddress(outbound)
	applyMux(outbound, o.Mux)

	sniff := obj{"enabled": true, "destOverride": strArr("http", "tls", "quic")}
	inbounds := arr{}
	if o.Mode == "tun" {
		gw := strArr("10.10.14.1/30")
		routes := strArr("0.0.0.0/0")
		if o.BypassLAN {
			routes = strArr(publicIPv4Routes...)
		}
		// IPv6 is ALWAYS captured by the TUN, even when IPv6 tunnelling is off. Otherwise a browser
		// with its own secure DNS gets AAAA answers (i.pinimg.com, chatgpt.com…) and goes around the
		// VPN over the ISP's IPv6, where those sites are filtered — images break, ChatGPT stalls.
		// Inside the TUN, sniffing turns the connection back into its domain, which the server
		// reaches over IPv4; only IPv6 traffic without a readable name is refused.
		gw = append(gw, "fd00:1:fd00:1:fd00:1:fd00:1/126")
		routes = append(routes, "::/0")
		dns := o.DNSServer
		if dns == "" {
			dns = "1.1.1.1"
		}
		ts := obj{
			"name": "HermesVPN", "desc": "HermesVPN", "mtu": 1500,
			"gateway": gw, "dns": strArr(dns), "autoSystemRoutingTable": routes,
		}
		if o.WfpLeak {
			// DNS must only go through the tunnel. Windows otherwise also asks the Wi-Fi/ISP DNS
			// and takes the filtered answer (i.pinimg.com → 10.10.34.35, the filter's sinkhole).
			// The tunnel still reaches the site by its name, but Chrome/Edge then see a public page
			// loading images from a private 10.x address and block them (Private Network Access):
			// Pinterest images break, ChatGPT stalls. "dns" keeps port 53/853 and the Windows DNS
			// Client inside the TUN; Xray's own DNS (Iranian DNS for .ir) is exempt.
			leaks := strArr("dns")
			if !o.IPv6 {
				leaks = append(leaks, "misconfigtun")
			}
			ts["autoSystemWfpBlockLeak"] = leaks
		}
		inbounds = append(inbounds, obj{"tag": "tun-in", "protocol": "tun", "port": 0, "settings": ts, "sniffing": sniff})
	}
	inbounds = append(inbounds,
		obj{"tag": "socks-in", "protocol": "socks", "listen": "127.0.0.1", "port": socksPort,
			"settings": obj{"udp": true}, "sniffing": sniff},
		obj{"tag": "http-in", "protocol": "http", "listen": "127.0.0.1", "port": httpPort, "sniffing": sniff},
	)

	// The core's own DNS lookups (the answers Windows and the browser get, and IPIfNonMatch
	// routing) must travel inside the tunnel. Sent directly, Iranian operators intercept plain DNS
	// to 1.1.1.1/8.8.8.8 and answer filtered names (i.pinimg.com, i.ytimg.com…) with the sinkhole
	// 10.10.34.35; Chrome/Edge then refuse to load a public page's images from that private address.
	// Only the Iranian DNS (used for .ir names) stays direct.
	rules := arr{
		rule("inboundTag", strArr(dnsInTag), "ip", strArr(irDNSPrimary, irDNSSecondary), "outboundTag", "direct"),
		rule("inboundTag", strArr(dnsInTag), "outboundTag", "proxy"),
	}
	if o.Tunnel {
		// The engine runs inside this exe: its own sockets enter the TUN too, so
		// send them (and the route's server IPs) out directly, never back into the proxy.
		if exe, err := os.Executable(); err == nil {
			// only what enters through the TUN: the app's own requests via its
			// local proxy port must still go through the route
			rules = append(rules, rule("inboundTag", strArr("tun-in"), "process", strArr(filepath.Base(exe)), "outboundTag", "direct"))
		}
		if len(o.TunnelDirect) > 0 {
			rules = append(rules, rule("ip", strArr(o.TunnelDirect...), "outboundTag", "direct"))
		}
	}
	if !o.IPv6 {
		rules = append(rules, rule("ip", strArr("::/0"), "outboundTag", "block"))
	}
	rules = append(rules, rule("port", 53, "outboundTag", "dns-out"))
	if o.Mode == "tun" && len(o.SplitApps) > 0 {
		if o.SplitMode == "include" {
			rules = append(rules, rule("inboundTag", strArr("tun-in"), "process", strArr(o.SplitApps...), "outboundTag", "proxy"))
			rules = append(rules, rule("inboundTag", strArr("tun-in"), "outboundTag", "direct"))
		} else {
			rules = append(rules, rule("process", strArr(o.SplitApps...), "outboundTag", "direct"))
		}
	}
	rules = append(rules,
		// Iranian DNS sends filtered names to 10.10.34.x; over QUIC the name cannot be sniffed back,
		// so the tunnel would dial a dead address — refuse it so the browser retries over TCP.
		rule("ip", strArr("10.10.34.0/24"), "network", "udp", "port", "443", "outboundTag", "block"),
		rule("ip", strArr("10.10.34.0/24"), "outboundTag", "proxy"),
		rule("ip", strArr("geoip:private"), "outboundTag", "direct"),
		rule("ip", strArr(irDNSPrimary, irDNSSecondary), "outboundTag", "direct"),
	)
	if len(o.ProxyDomain) > 0 {
		d := arr{}
		for _, x := range o.ProxyDomain {
			d = append(d, "domain:"+x)
		}
		rules = append(rules, rule("domain", d, "outboundTag", "proxy"))
	}
	if o.RouteMode != "global" {
		if len(o.DirectDom) > 0 {
			d := arr{}
			for _, x := range o.DirectDom {
				d = append(d, "domain:"+x)
			}
			rules = append(rules, rule("domain", d, "outboundTag", "direct"))
		}
		rules = append(rules,
			rule("domain", strArr("geosite:category-ir", "domain:ir"), "outboundTag", "direct"),
			rule("ip", strArr("geoip:ir"), "outboundTag", "direct"),
		)
	}

	// QUIC (HTTP/3 on UDP 443) only for what would go THROUGH the tunnel: it stalls there (UDP over
	// WS/Reality; Iranian DNS answers like 10.10.34.x cannot be sniffed back to a name over QUIC), so
	// Pinterest/Instagram images hung. Placed after every direct rule, so Iranian sites, the LAN and
	// split-tunnel apps keep their QUIC; browsers fall back to TCP at once for the rest.
	rules = append(rules, rule("network", "udp", "port", "443", "outboundTag", "block"))

	irDomains := strArr("geosite:category-ir", "domain:ir")
	cfg := obj{
		"log":      obj{"loglevel": coreLogLevel()},
		"inbounds": inbounds,
		"outbounds": arr{
			outbound,
			obj{"protocol": "freedom", "tag": "direct"},
			obj{"protocol": "dns", "tag": "dns-out"},
			obj{"protocol": "blackhole", "tag": "block"},
		},
		"dns": obj{
			"servers": arr{
				obj{"address": irDNSPrimary, "domains": irDomains, "skipFallback": true},
				obj{"address": irDNSSecondary, "domains": irDomains, "skipFallback": true},
				foreignDNS(o.Tunnel, "1.1.1.1"), foreignDNS(o.Tunnel, "8.8.8.8"),
			},
			"queryStrategy": "UseIPv4",
			"tag":           dnsInTag,
		},
		"routing": obj{"domainStrategy": "IPIfNonMatch", "rules": rules},
		"stats":   obj{},
		"metrics": obj{"tag": "metrics", "listen": fmt.Sprintf("127.0.0.1:%d", apiPort)},
		"policy": obj{"system": obj{
			"statsInboundUplink": true, "statsInboundDownlink": true,
			"statsOutboundUplink": true, "statsOutboundDownlink": true,
		}},
	}
	if len(o.Alternates) > 0 {
		applyBalancer(cfg, outbound, o)
	}
	b, err := json.MarshalIndent(cfg, "", " ")
	return string(b), ips, err
}

// routeKind: "fast" = Reality, straight to our server; "cdn" = anything fronted by Cloudflare
// (WebSocket Main…, XHTTP), which Iranian operators throttle first under load.
func routeKind(out obj) string {
	if ss, ok := out["streamSettings"].(obj); ok {
		if sec, _ := ss["security"].(string); sec == "reality" {
			return "fast"
		}
	}
	return "cdn"
}

// applyBalancer turns the single "proxy" outbound into a self-healing group:
// every route of the account is an outbound; the observatory probes them all through the
// tunnel every 20 s; traffic goes to the fastest healthy direct route (leastPing), and to a
// Cloudflare route only if none of those answer. Rules keep saying "proxy" (now a balancer).
// routeTestPorts[i] = local SOCKS port that reaches route px-i only; filled by applyBalancer for
// the Cloudflare WebSocket routes (Main, Main 2/3/4) so the app can time them in the background.
var routeTestPorts = map[int]int{}

// isCDNWebSocket: a WebSocket+TLS route through Cloudflare (the "Main" family).
func isCDNWebSocket(ob obj) bool {
	ss, ok := ob["streamSettings"].(obj)
	return ok && ss["network"] == "ws" && ss["security"] == "tls"
}

func applyBalancer(cfg obj, primary obj, o BuildOptions) {
	all := append([]obj{primary}, o.Alternates...)
	var fast, cdn []string
	outs := arr{}
	for i, ob := range all {
		tag := fmt.Sprintf("px-%d", i)
		ob["tag"] = tag
		if i > 0 {
			pinAddress(ob)
			applyMux(ob, o.Mux)
		}
		if routeKind(ob) == "fast" {
			fast = append(fast, tag)
		} else {
			cdn = append(cdn, tag)
		}
		outs = append(outs, ob)
	}
	// The selected route (the one the account/customer uses, normally Main) carries everything.
	// Small probes are a poor judge: on some operators Reality passes probes but chokes real
	// downloads, so we never move traffic to "the fastest probe". Only when the selected route
	// stops answering does the core fall back — XHTTP first (built for operators that choke
	// WebSocket), else the next route.
	_ = fast
	sel := []string{"px-0"}
	fallback := ""
	for i, ob := range all {
		if i == 0 {
			continue
		}
		if ss, ok := ob["streamSettings"].(obj); ok && ss["network"] == "xhttp" {
			fallback = fmt.Sprintf("px-%d", i)
			break
		}
	}
	if fallback == "" {
		fallback = "px-1"
	}
	routeTestPorts = map[int]int{}
	testRules := arr{}
	ins := cfg["inbounds"].(arr)
	for i, ob := range all {
		if !isCDNWebSocket(ob) {
			continue
		}
		port := freePort(0)
		tag := fmt.Sprintf("t-%d", i)
		routeTestPorts[i] = port
		ins = append(ins, obj{"tag": tag, "protocol": "socks", "listen": "127.0.0.1", "port": port, "settings": obj{"udp": false}})
		testRules = append(testRules, rule("inboundTag", strArr(tag), "outboundTag", fmt.Sprintf("px-%d", i)))
	}
	cfg["inbounds"] = ins
	rest := cfg["outbounds"].(arr)[1:] // direct, dns-out, block
	cfg["outbounds"] = append(outs, rest...)
	rr := cfg["routing"].(obj)
	rules := rr["rules"].(arr)
	for _, r := range rules {
		m := r.(obj)
		if m["outboundTag"] == "proxy" {
			delete(m, "outboundTag")
			m["balancerTag"] = "proxy"
		}
	}
	rules = append(rules, rule("network", "tcp,udp", "balancerTag", "proxy"))
	rr["rules"] = append(testRules, rules...)
	rr["balancers"] = arr{obj{"tag": "proxy", "selector": strArr(sel...),
		"strategy": obj{"type": "leastPing"}, "fallbackTag": fallback}}
	// burst observatory: the selected route counts as alive while ANY of its last 3 checks
	// answered, so one slow check during a heavy page load never flips traffic to the fallback;
	// a route that is really down (3 misses in a row, ~30-45 s) is left.
	cfg["burstObservatory"] = obj{"subjectSelector": strArr(sel...), "pingConfig": obj{
		"destination": "https://www.gstatic.com/generate_204", "interval": "15s",
		"sampling": 3, "timeout": "8s"}}
}

const dnsInTag = "dns-in"

// foreignDNS: plain DNS to the IP, routed through the tunnel (rule on dnsInTag, UDP shares one mux
// connection) — one round trip per lookup and out of the operator's reach. (DoH measured ~475 ms
// per lookup on the owner's line.) The emergency DNS-tunnel engine only carries TCP.
func foreignDNS(tunnel bool, ip string) string {
	if tunnel {
		return "tcp://" + ip
	}
	return ip
}

// BuildFromEntry picks the raw outbound or the share link.
func BuildFromEntry(e Entry, o BuildOptions) (string, []string, error) {
	var out obj
	if e.RawOutbound != "" {
		if err := json.Unmarshal([]byte(e.RawOutbound), &out); err != nil {
			return "", nil, fmt.Errorf("JSON نامعتبر است: %v", err)
		}
		delete(out, tunnelMark)
	} else {
		var err error
		out, err = OutboundFromURI(e.URI)
		if err != nil {
			return "", nil, err
		}
	}
	return BuildConfig(out, o)
}

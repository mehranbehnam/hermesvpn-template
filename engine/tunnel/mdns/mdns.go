// Package mdns runs the MasterDnsVPN client (vendored from github.com/masterking32/MasterDnsVPN,
// MIT, see LICENSE-MasterDnsVPN) inside the HermesVPN tunnel engine as its own route
// ("Master DNS"), separate from the dnstt route.
package mdns

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hermesvpn/tunnel/mdns/internal/client"
	"hermesvpn/tunnel/mdns/internal/config"
)

// DefaultResolvers: public resolvers plus Iranian ones (often the only DNS that still works on a
// throttled line); the client tests and ranks them itself.
var DefaultResolvers = []string{
	"8.8.8.8", "1.1.1.1", "9.9.9.9", "208.67.222.222", "8.8.4.4", "1.0.0.1",
	"178.22.122.100", "185.51.200.2", "10.202.10.202", "10.202.10.102",
}

type Options struct {
	Domain    string
	Key       string
	Method    int      // 2 = ChaCha20
	Listen    string   // local listen host:port
	Protocol  string   // "TCP" (raw pipe to the server's forward target) or "SOCKS5"
	Resolvers []string // empty = DefaultResolvers
	DataDir   string   // writable dir for the resolver list / caches
	Log       func(string)
}

func (o Options) resolvers() []string {
	if len(o.Resolvers) > 0 {
		return o.Resolvers
	}
	return DefaultResolvers
}

// Start launches the client and returns once its local port accepts connections.
func Start(o Options) (stop func(), err error) {
	host, port, err := net.SplitHostPort(o.Listen)
	if err != nil {
		return nil, err
	}
	dir := o.DataDir
	if dir == "" {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "masterdns")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	rf := filepath.Join(dir, "resolvers.txt")
	if err := os.WriteFile(rf, []byte(strings.Join(o.resolvers(), "\n")+"\n"), 0o600); err != nil {
		return nil, err
	}
	proto := o.Protocol
	if proto == "" {
		proto = "TCP"
	}
	var p int
	for _, ch := range port {
		p = p*10 + int(ch-'0')
	}
	raw, _ := json.Marshal(map[string]any{
		"PROTOCOL_TYPE": proto, "DOMAINS": []string{o.Domain},
		"DATA_ENCRYPTION_METHOD": o.Method, "ENCRYPTION_KEY": o.Key,
		"LISTEN_IP": host, "LISTEN_PORT": p,
		"LOCAL_DNS_ENABLED": false, "LOCAL_DNS_CACHE_PERSIST_TO_FILE": false,
		"AUTO_SAVE_RANKED_RESOLVERS": false, "SAVE_MTU_SERVERS_TO_FILE": false,
		"LOG_LEVEL": "WARN",
	})
	cfg, err := config.LoadClientConfigFromJSONBase64WithOverrides(base64.StdEncoding.EncodeToString(raw),
		config.ClientConfigOverrides{ResolversFilePath: &rf})
	if err != nil {
		return nil, err
	}
	app, err := client.BootstrapLoadedConfig(cfg, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case e := <-done:
			cancel()
			if e == nil {
				e = errors.New("master dns client stopped")
			}
			return nil, e
		default:
		}
		if c, err := net.DialTimeout("tcp", o.Listen, time.Second); err == nil {
			c.Close()
			if o.Log != nil {
				o.Log("master dns ready")
			}
			return cancel, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	cancel()
	return nil, errors.New("master dns: no working resolver path (timeout)")
}

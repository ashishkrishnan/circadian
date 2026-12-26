// Package discover scans a network for machines the model could include
// and proposes an entry for each.
package discover

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"circadian/internal/agent"
	"circadian/internal/model"
	"circadian/internal/nut"
)

// Protocols a port can be probed as.
const (
	SSH   = "ssh"
	HTTP  = "http"
	HTTPS = "https"
	NUT   = "nut"
	Agent = "agent"
	TCP   = "tcp"
)

// DefaultPorts are the ports a scan tries, with how each is fingerprinted.
var DefaultPorts = map[int]string{
	22: SSH, 80: HTTP, 443: HTTPS, 3493: NUT, 1883: TCP, 2049: TCP, 445: TCP,
	8006: HTTPS, 5000: HTTP, 8123: HTTP, agent.DefaultPort: Agent,
}

// MaxHosts is the largest network a scan accepts.
const MaxHosts = 1024

// Options tune a scan. The zero value scans DefaultPorts.
type Options struct {
	Ports   map[int]string
	Timeout time.Duration
	Workers int
	// MAC looks an address up in the ARP cache; it may be nil.
	MAC func(ctx context.Context, address string) string
	// Name looks up the host name of an address; the resolver is used if
	// it is nil.
	Name func(ctx context.Context, address string) string
}

// Candidate is a machine that answered. Kind is the best guess at what it
// is. As says where Suggest belongs in the model: node, device or
// power_group; it is empty when there is nothing to suggest. Known names
// the model entry that already has this address.
type Candidate struct {
	Address  string         `json:"address"`
	Name     string         `json:"name,omitempty"`
	MAC      string         `json:"mac,omitempty"`
	Ports    []int          `json:"ports"`
	Kind     string         `json:"kind"`
	Evidence []string       `json:"evidence,omitempty"`
	Known    string         `json:"known,omitempty"`
	As       string         `json:"as,omitempty"`
	Key      string         `json:"key,omitempty"`
	Suggest  map[string]any `json:"suggest,omitempty"`
	// Note says what the suggestion still needs, such as a secret.
	Note string `json:"note,omitempty"`
	// Adopt is true for a node that runs the circadian agent: it is added
	// by adopting it with the agent's pairing code.
	Adopt bool `json:"adopt,omitempty"`
	// AgentPort is the agent's port when it is not the usual one.
	AgentPort int `json:"agent_port,omitempty"`
}

// Scan probes every address of the network and returns those that
// answered, in address order. The model, which may be nil, is used to mark
// machines it already has.
func Scan(ctx context.Context, network string, m *model.Model, o Options) ([]Candidate, error) {
	prefix, err := netip.ParsePrefix(network)
	if err != nil {
		if addr, addrErr := netip.ParseAddr(network); addrErr == nil {
			prefix, err = netip.PrefixFrom(addr, addr.BitLen()), nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%q is not a network such as 192.0.2.0/24", network)
	}
	prefix = prefix.Masked()
	if !prefix.Addr().Is4() {
		return nil, errors.New("only IPv4 networks can be scanned")
	}
	if hosts := 1 << (32 - prefix.Bits()); hosts > MaxHosts {
		return nil, fmt.Errorf("%s has %d addresses; the most a scan takes is %d", prefix, hosts, MaxHosts)
	}
	if o.Ports == nil {
		o.Ports = DefaultPorts
	}
	if o.Timeout <= 0 {
		o.Timeout = 500 * time.Millisecond
	}
	if o.Workers <= 0 {
		o.Workers = 64
	}

	var addrs []netip.Addr
	for a := prefix.Addr(); prefix.Contains(a); a = a.Next() {
		addrs = append(addrs, a)
	}
	if len(addrs) > 2 {
		addrs = addrs[1 : len(addrs)-1]
	}
	known := knownAddresses(m)

	var (
		mu    sync.Mutex
		found []Candidate
		wg    sync.WaitGroup
	)
	jobs := make(chan netip.Addr)
	for i := 0; i < o.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				if c, ok := probe(ctx, addr.String(), o); ok {
					c.Known = known[c.Address]
					mu.Lock()
					found = append(found, c)
					mu.Unlock()
				}
			}
		}()
	}
	for _, addr := range addrs {
		if ctx.Err() != nil {
			break
		}
		jobs <- addr
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool {
		a, _ := netip.ParseAddr(found[i].Address)
		b, _ := netip.ParseAddr(found[j].Address)
		return a.Less(b)
	})
	return found, nil
}

func knownAddresses(m *model.Model) map[string]string {
	known := map[string]string{}
	if m == nil {
		return known
	}
	for name, node := range m.Nodes {
		known[node.Address] = "node " + name
	}
	for name, dev := range m.Devices {
		if addr, ok := dev.Options["address"].(string); ok {
			known[addr] = "device " + name
		}
	}
	return known
}

func probe(ctx context.Context, address string, o Options) (Candidate, bool) {
	c := Candidate{Address: address, Kind: "unknown"}
	type hit struct {
		port     int
		evidence string
	}
	var (
		mu   sync.Mutex
		hits []hit
		wg   sync.WaitGroup
	)
	for port, protocol := range o.Ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			evidence, open := fingerprint(ctx, address, port, protocol, o.Timeout)
			if open {
				mu.Lock()
				hits = append(hits, hit{port, evidence})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(hits) == 0 {
		return c, false
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].port < hits[j].port })
	protocols := map[string]int{}
	for _, h := range hits {
		c.Ports = append(c.Ports, h.port)
		protocols[o.Ports[h.port]] = h.port
		if h.evidence != "" {
			c.Evidence = append(c.Evidence, fmt.Sprintf("%d: %s", h.port, h.evidence))
		}
	}
	if o.MAC != nil {
		c.MAC = o.MAC(ctx, address)
	}
	if o.Name != nil {
		c.Name = o.Name(ctx, address)
	} else {
		lookup, cancel := context.WithTimeout(ctx, o.Timeout)
		if names, err := net.DefaultResolver.LookupAddr(lookup, address); err == nil && len(names) > 0 {
			c.Name = strings.TrimSuffix(names[0], ".")
		}
		cancel()
	}
	classify(&c, protocols)
	return c, true
}

var title = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func fingerprint(ctx context.Context, address string, port int, protocol string, timeout time.Duration) (string, bool) {
	target := net.JoinHostPort(address, strconv.Itoa(port))
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return "", false
	}
	defer func() { _ = conn.Close() }()
	switch protocol {
	case SSH:
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		line, _ := bufio.NewReader(io.LimitReader(conn, 256)).ReadString('\n')
		return strings.TrimSpace(line), true
	case NUT:
		_ = conn.Close()
		c, err := nut.Dial(ctx, target)
		if err != nil {
			return "", true
		}
		defer c.Close()
		upses, err := c.UPSes(ctx)
		if err != nil || len(upses) == 0 {
			return "NUT server", true
		}
		names := make([]string, 0, len(upses))
		for name := range upses {
			names = append(names, name)
		}
		sort.Strings(names)
		return "NUT server with UPS " + strings.Join(names, ", "), true
	case Agent:
		_ = conn.Close()
		c := agent.Client{Address: address, Port: port, Timeout: 4 * timeout}
		info, err := c.Info(context.WithoutCancel(ctx))
		if err != nil {
			return "", true
		}
		text := "circadian agent on " + info.Name
		if info.Paired {
			text += ", already adopted"
		}
		return text, true
	case HTTP, HTTPS:
		_ = conn.Close()
		client := &http.Client{
			Timeout:       4 * timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
				DisableKeepAlives: true,
			},
		}
		req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, protocol+"://"+target+"/", nil)
		if err != nil {
			return "", true
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", true
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var parts []string
		if m := title.FindSubmatch(body); m != nil {
			parts = append(parts, strings.Join(strings.Fields(string(m[1])), " "))
		}
		if server := resp.Header.Get("Server"); server != "" {
			parts = append(parts, "server "+server)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			parts = append(parts, "redirects to "+loc)
		}
		base := protocol + "://" + target
		var redfish struct {
			Version string `json:"RedfishVersion"`
		}
		if getJSON(ctx, client, base+"/redfish/v1/", &redfish) && redfish.Version != "" {
			parts = append(parts, "Redfish "+redfish.Version)
		}
		var shelly struct {
			Gen int `json:"gen"`
		}
		if getJSON(ctx, client, base+"/shelly", &shelly) && shelly.Gen >= 2 {
			parts = append(parts, fmt.Sprintf("Shelly gen %d", shelly.Gen))
		}
		return strings.Join(parts, "; "), true
	}
	return "", true
}

func getJSON(ctx context.Context, client *http.Client, target string, into any) bool {
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(into) == nil
}

var nameUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

func classify(c *Candidate, protocols map[string]int) {
	all := strings.ToLower(strings.Join(c.Evidence, "\n"))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(all, w) {
				return true
			}
		}
		return false
	}
	key := strings.ToLower(strings.Split(c.Name, ".")[0])
	key = strings.Trim(nameUnsafe.ReplaceAllString(key, "-"), "-")
	if key == "" || (key[0] >= '0' && key[0] <= '9') {
		key = "host-" + strings.ReplaceAll(c.Address, ".", "-")
	}
	c.Key = key
	wake := []any{map[string]any{"adapter": "autopoweron"}}
	if c.MAC != "" {
		wake = append(wake, map[string]any{"adapter": "wol", "mac": c.MAC})
	}
	node := func(kind string, shutdown map[string]any, ready ...any) {
		c.Kind, c.As = kind, "node"
		c.Suggest = map[string]any{"address": c.Address, "shutdown": shutdown, "wake": wake, "ready": ready}
	}
	device := func(kind string, entry map[string]any) {
		c.Kind, c.As = kind, "device"
		entry["address"] = c.Address
		c.Suggest = entry
	}
	web := protocols[HTTPS]
	if web == 0 {
		web = protocols[HTTP]
	}
	overSSH := func(kind, command string) {
		ready := map[string]any{"tcp": web}
		shutdown := map[string]any{"adapter": "sshcommand", "command": command}
		if port := protocols[SSH]; port != 0 {
			ready = map[string]any{"tcp": port}
			if port != 22 {
				shutdown["port"] = port
			}
		} else {
			c.Note = "turn on SSH on this host; the shutdown command is sent over it"
		}
		node(kind, shutdown, ready)
	}
	switch {
	case has("circadian agent"):
		c.Kind, c.Adopt = "circadian-agent", true
		c.Note = "adopt it with the pairing code its agent printed"
		if has("already adopted") {
			c.Note = "another circadian adopted it; adopting it here ends that"
		}
		if port := protocols[Agent]; port != agent.DefaultPort {
			c.AgentPort = port
		}
	case has("truenas"):
		node("truenas", map[string]any{"adapter": "truenas", "api_key": "env://TRUENAS_API_KEY"},
			map[string]any{"tcp": 443}, map[string]any{"truenas_pools": "ONLINE"})
		c.Note = "needs an API key in TRUENAS_API_KEY"
	case has("jetkvm"):
		device("jetkvm", map[string]any{"adapter": "jetkvm", "password": "env://JETKVM_PASSWORD"})
		c.Note = "needs the local password in JETKVM_PASSWORD"
	case has("tasmota"):
		device("tasmota", map[string]any{"adapter": "tasmota"})
	case has("sparkplug"):
		device("sparkplug", map[string]any{"adapter": "sparkplug"})
	case has("nut server with ups"):
		c.Kind, c.As = "nut", "power_group"
		i := strings.Index(all, "nut server with ups ") + len("nut server with ups ")
		ups := strings.TrimSpace(strings.Split(strings.Split(all[i:], "\n")[0], ",")[0])
		c.Key = "ups-" + ups
		spec := ups + "@" + c.Address
		if port := protocols[NUT]; port != 3493 {
			spec += ":" + strconv.Itoa(port)
		}
		c.Suggest = map[string]any{"sense": map[string]any{"adapter": "nut", "ups": spec}}
	case has("shelly gen"):
		device("shelly", map[string]any{"adapter": "shelly"})
	case has("proxmox"):
		shutdown := map[string]any{"adapter": "proxmox", "api_token": "env://PROXMOX_API_TOKEN", "insecure_tls": true}
		if web != 8006 {
			shutdown["url"] = fmt.Sprintf("https://%s:%d", c.Address, web)
		}
		node("proxmox", shutdown, map[string]any{"tcp": web})
		c.Note = "needs an API token with Sys.PowerMgmt in PROXMOX_API_TOKEN"
	case has("synology"):
		overSSH("synology", "poweroff")
	case has("unraid"):
		overSSH("unraid", "powerdown")
	case has("home assistant"):
		overSSH("home-assistant", "ha host shutdown")
	case has("redfish "):
		device("redfish", map[string]any{"adapter": "redfish", "username": "", "password": "env://REDFISH_PASSWORD", "insecure_tls": true})
		c.Key += "-bmc"
		c.Note = "needs the controller's user, and its password in REDFISH_PASSWORD; then choose it as the shutdown or wake of the server it manages"
	case has("esphome"):
		c.Kind = "esphome"
	case protocols[SSH] != 0:
		ready := map[string]any{"tcp": protocols[SSH]}
		node("linux", map[string]any{"adapter": "sshsystemd"}, ready)
		if port := protocols[SSH]; port != 22 {
			c.Suggest["shutdown"].(map[string]any)["port"] = port
		}
	}
}

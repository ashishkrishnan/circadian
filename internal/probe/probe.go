// Package probe decides whether a node is up or down from its ready checks.
package probe

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapters/truenas"
	"circadian/internal/model"
	"circadian/internal/secret"
	"circadian/internal/sshx"
)

// Prober implements adapter.Prober.
//
// A node is up when every ready check passes. It is down when none of its
// network checks (tcp, http) gets an answer; a node with no network check
// is tested on TCP port 22. Anything in between is unknown: booting, or
// shutting down.
//
// The container_health and truenas_pools checks log in to the node with the
// options of its shutdown adapter.
type Prober struct {
	SSH     sshx.Runner
	Timeout time.Duration
}

// Result is the outcome of one ready check.
type Result struct {
	Check string
	OK    bool
	Error string
}

// Probe implements adapter.Prober.
func (p Prober) Probe(ctx context.Context, _ string, node model.Node) (adapter.State, error) {
	state, _ := p.Check(ctx, node)
	return state, nil
}

// Check runs the ready checks and returns the state with the result of
// each check that ran. Checks that log in are skipped until every network
// check passes.
func (p Prober) Check(ctx context.Context, node model.Node) (adapter.State, []Result) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	var network, deep []map[string]any
	for _, check := range node.Ready {
		if _, ok := check["tcp"]; ok {
			network = append(network, check)
		} else if _, ok := check["http"]; ok {
			network = append(network, check)
		} else {
			deep = append(deep, check)
		}
	}
	implicit := len(network) == 0
	if implicit {
		network = []map[string]any{{"tcp": 22}}
	}

	var results []Result
	reached, all := false, true
	for _, check := range network {
		res := p.run(ctx, node, check, timeout)
		reached = reached || res.OK
		all = all && res.OK
		results = append(results, res)
	}
	if !reached {
		return adapter.Down, results
	}
	if !all && !implicit {
		return adapter.Unknown, results
	}
	state := adapter.Up
	for _, check := range deep {
		res := p.run(ctx, node, check, 4*timeout)
		if !res.OK {
			state = adapter.Unknown
		}
		results = append(results, res)
	}
	return state, results
}

func (p Prober) run(ctx context.Context, node model.Node, check map[string]any, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var name string
	var err error
	for kind, arg := range check {
		name = fmt.Sprintf("%s %v", kind, arg)
		switch kind {
		case "tcp":
			err = tcp(ctx, node.Address, arg)
		case "http":
			err = httpGet(ctx, fmt.Sprint(arg))
		case "container_health":
			err = p.container(ctx, node, fmt.Sprint(arg))
		case "truenas_pools":
			err = pools(ctx, node, fmt.Sprint(arg))
		default:
			err = fmt.Errorf("unknown ready check %q", kind)
		}
	}
	if err != nil {
		return Result{Check: name, Error: err.Error()}
	}
	return Result{Check: name, OK: true}
}

func tcp(ctx context.Context, address string, port any) error {
	n, err := strconv.Atoi(fmt.Sprint(port))
	if err != nil {
		return fmt.Errorf("tcp port %v is not a number", port)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(n)))
	if err != nil {
		return err
	}
	return conn.Close()
}

var insecure = &http.Client{
	Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func httpGet(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := insecure.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

var containerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func (p Prober) container(ctx context.Context, node model.Node, name string) error {
	if !containerName.MatchString(name) {
		return fmt.Errorf("%q is not a container name", name)
	}
	if p.SSH == nil {
		return fmt.Errorf("no SSH runner is configured")
	}
	opts, err := loginOptions(node)
	if err != nil {
		return err
	}
	target, err := sshx.TargetFromOptions(node.Address, opts)
	if err != nil {
		return err
	}
	const format = `'{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}'`
	out, err := p.SSH.Run(ctx, target, "docker inspect --format "+format+" "+name)
	if err != nil {
		return err
	}
	if status := strings.TrimSpace(out); status != "healthy" && status != "running" {
		return fmt.Errorf("container is %s", status)
	}
	return nil
}

func pools(ctx context.Context, node model.Node, want string) error {
	opts, err := loginOptions(node)
	if err != nil {
		return err
	}
	cfg, err := truenas.ConfigFromOptions(node.Address, opts)
	if err != nil {
		return err
	}
	ok, err := truenas.PoolsOnline(ctx, cfg, want)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("not every pool is %s", want)
	}
	return nil
}

func loginOptions(node model.Node) (map[string]any, error) {
	if node.Shutdown == nil {
		return nil, fmt.Errorf("the node has no shutdown adapter to take login options from")
	}
	var s secret.Scrubber
	return s.Resolve(node.Shutdown.Options)
}

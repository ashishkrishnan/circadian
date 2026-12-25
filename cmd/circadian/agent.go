package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"circadian/internal/adapters/agentnode"
	"circadian/internal/agent"
	"circadian/internal/model"
)

var (
	agentHost      = agent.LinuxHost
	agentListening = func(net.Addr) {}
	beatEvery      = 10 * time.Second
)

func agentCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", fmt.Sprintf(":%d", agent.DefaultPort), "address to listen on")
	dir := fs.String("dir", "/var/lib/circadian-agent", "directory for the agent's certificate and state")
	name := fs.String("name", "", "name of this node (default: the host name)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "circadian agent: %v\n", err)
		return 2
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	a := &agent.Agent{Dir: *dir, Name: *name, Version: version, Host: agentHost(), Log: func(format string, v ...any) {
		fmt.Fprintf(stdout, "%s %s\n", timeNow().Format("15:04:05"), fmt.Sprintf(format, v...))
	}}
	code, err := a.Open()
	if err != nil {
		return fail(err)
	}
	ln, err := tls.Listen("tcp", *listen, &tls.Config{Certificates: []tls.Certificate{a.Certificate()}, MinVersion: tls.VersionTLS12})
	if err != nil {
		return fail(err)
	}
	server := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: nil}
	fmt.Fprintf(stdout, "circadian agent %s for %s on %s\n", version, *name, ln.Addr())
	fmt.Fprintf(stdout, "pairing code: %s\n", code)
	fmt.Fprintf(stdout, "adopt this node from the web interface's network scan, or with: circadian adopt <this node's address> %s\n", code)
	agentListening(ln.Addr())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	go a.Run(ctx, time.Second)
	select {
	case <-ctx.Done():
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			return fail(err)
		}
	}
	stopCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	_ = server.Shutdown(stopCtx)
	return 0
}

// adoptNode pairs with the agent at address and keeps its token in a file
// beside the model. It returns the node entry to add to the model.
func adoptNode(ctx context.Context, modelFile, address, code string) (map[string]any, agent.Info, error) {
	host, port := address, 0
	if h, p, err := net.SplitHostPort(address); err == nil {
		host = h
		_, _ = fmt.Sscan(p, &port)
	}
	c := &agent.Client{Address: host, Port: port}
	token, err := c.Pair(ctx, code)
	if err != nil {
		return nil, agent.Info{}, err
	}
	info, err := c.Info(ctx)
	if err != nil {
		return nil, info, err
	}
	dir, err := filepath.Abs(filepath.Join(filepath.Dir(modelFile), ".circadian", "agents"))
	if err != nil {
		return nil, info, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, info, err
	}
	file := filepath.Join(dir, strings.NewReplacer(":", "_", "/", "_").Replace(host)+".token")
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		return nil, info, err
	}
	shutdown := map[string]any{"adapter": agentnode.Name, "token": "file://" + file, "fingerprint": c.Fingerprint}
	ready := agent.DefaultPort
	if port != 0 && port != agent.DefaultPort {
		shutdown["port"], ready = port, port
	}
	wake := []any{map[string]any{"adapter": "autopoweron"}}
	for _, nic := range info.NICs {
		if nic.WOL {
			wake = append(wake, map[string]any{"adapter": "wol", "mac": nic.MAC})
			break
		}
	}
	return map[string]any{"address": host, "shutdown": shutdown, "wake": wake, "ready": []any{map[string]any{"tcp": ready}}}, info, nil
}

func adoptCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file the node will be added to")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(stderr, "circadian adopt: give the node's address and the pairing code its agent printed")
		return 2
	}
	entry, info, err := adoptNode(ctx, *file, fs.Arg(0), fs.Arg(1))
	if err != nil {
		fmt.Fprintf(stderr, "circadian adopt: %v\n", err)
		return 1
	}
	shutdown := entry["shutdown"].(map[string]any)
	fmt.Fprintf(stdout, "Adopted %s. Add this under nodes: in %s, then put it in the shutdown order:\n\n", info.Name, *file)
	fmt.Fprintf(stdout, "  %s:\n    address: %s\n    shutdown:\n", nodeKey(info.Name), entry["address"])
	keys := make([]string, 0, len(shutdown))
	for k := range shutdown {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(stdout, "      %s: %v\n", k, shutdown[k])
	}
	fmt.Fprintln(stdout, "    wake:")
	for _, w := range entry["wake"].([]any) {
		step := w.(map[string]any)
		if mac, ok := step["mac"]; ok {
			fmt.Fprintf(stdout, "      - {adapter: %v, mac: %q}\n", step["adapter"], mac)
		} else {
			fmt.Fprintf(stdout, "      - {adapter: %v}\n", step["adapter"])
		}
	}
	fmt.Fprintf(stdout, "    ready:\n      - {tcp: %v}\n", entry["ready"].([]any)[0].(map[string]any)["tcp"])
	return 0
}

func nodeKey(name string) string {
	key := strings.ToLower(strings.Split(name, ".")[0])
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, key)
	if clean = strings.Trim(clean, "-"); clean == "" {
		return "node"
	}
	return clean
}

// beatAgents keeps the adopted agents told whether their node is on
// battery, until the context ends. A failure is reported once, when it
// starts.
func beatAgents(ctx context.Context, every time.Duration, stderr io.Writer, current func() *model.Model, onBattery func(group string) bool) {
	said := map[string]string{}
	for {
		if m := current(); m != nil {
			failed := agentnode.Beat(ctx, m, onBattery)
			for name, err := range failed {
				if said[name] != err.Error() {
					said[name] = err.Error()
					fmt.Fprintf(stderr, "agent on %s: %v\n", name, err)
				}
			}
			for name := range said {
				if failed[name] == nil {
					delete(said, name)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

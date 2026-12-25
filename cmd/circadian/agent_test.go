package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/agent"
	"circadian/internal/model"
	"circadian/internal/secret"
)

type fakeNode struct {
	mu    sync.Mutex
	calls []string
}

func (n *fakeNode) did(call string) {
	n.mu.Lock()
	n.calls = append(n.calls, call)
	n.mu.Unlock()
}

func (n *fakeNode) got() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.calls, ",")
}

func startAgent(t *testing.T) (address, code string, node *fakeNode) {
	t.Helper()
	node = &fakeNode{}
	oldHost, oldListening := agentHost, agentListening
	t.Cleanup(func() { agentHost, agentListening = oldHost, oldListening })
	agentHost = func() agent.Host {
		return agent.Host{
			Halt: func(context.Context) error { node.did("halt"); return nil },
			NICs: func(context.Context) []agent.NIC {
				return []agent.NIC{{Name: "eth0", MAC: "02:00:00:00:00:05", WOL: true}}
			},
			ArmWOL: func(_ context.Context, nic string) error { node.did("arm " + nic); return nil },
		}
	}
	addr := make(chan net.Addr, 1)
	agentListening = func(a net.Addr) { addr <- a }
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"agent", "-listen", "127.0.0.1:0", "-dir", t.TempDir(), "-name", "Tower.example.org"}, out, out)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	address = (<-addr).String()
	m := regexp.MustCompile(`pairing code: (\S+)`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("no pairing code in %q", out.String())
	}
	return address, m[1], node
}

func TestANodeIsAdoptedAndThenShutDownByItsAgent(t *testing.T) {
	address, code, node := startAgent(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "circadian.yml")

	out := &syncBuffer{}
	if got := run(context.Background(), []string{"adopt", "-f", file, address, "WRONG"}, out, out); got != 1 || !strings.Contains(out.String(), "not the pairing code") {
		t.Fatalf("wrong code: %d %s", got, out.String())
	}
	out = &syncBuffer{}
	if got := run(context.Background(), []string{"adopt", "-f", file, address, code}, out, out); got != 0 {
		t.Fatal(out.String())
	}
	text := out.String()
	for _, want := range []string{"  tower:\n", "adapter: agent", "token: file://", `{adapter: wol, mac: "02:00:00:00:00:05"}`, "fingerprint: "} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "token: file://"+dir) == false {
		t.Errorf("the token is not kept beside the model:\n%s", text)
	}
	tokens, _ := filepath.Glob(filepath.Join(dir, ".circadian", "agents", "*.token"))
	if len(tokens) != 1 {
		t.Fatalf("token files = %v", tokens)
	}
	if info, _ := os.Stat(tokens[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v", info.Mode())
	}
	if token, _ := os.ReadFile(tokens[0]); strings.Contains(text, strings.TrimSpace(string(token))) {
		t.Error("the token itself was printed")
	}

	entry, _, err := adoptNode(context.Background(), file, address, "NOPE")
	if err == nil || entry != nil {
		t.Fatalf("a second adoption with a wrong code: %v %v", entry, err)
	}
	snippet := text[strings.Index(text, "  tower:"):]
	data := "power_groups:\n  mains: {}\nnodes:\n" + snippet + "sequence:\n  shutdown:\n    order: [[tower]]\n  restore:\n    order: from_depends_on\n"
	m, problems, err := model.Parse([]byte(data))
	if err != nil || model.HasErrors(problems) {
		t.Fatalf("the printed entry does not load: %v %v\n%s", err, problems, data)
	}
	n := m.Nodes["tower"]
	var scrub secret.Scrubber
	opts, err := scrub.Resolve(n.Shutdown.Options)
	if err != nil {
		t.Fatal(err)
	}
	if err := realRegistry().Shutdown["agent"].Shutdown(context.Background(), adapter.Request{Node: "tower", Address: n.Address, Options: opts}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.HasSuffix(node.got(), "arm eth0,halt") {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %s", node.got())
		}
		time.Sleep(time.Millisecond)
	}
}

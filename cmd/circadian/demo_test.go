//go:build !lite

package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDemoRunsAPowerFailureFromStartToFinish(t *testing.T) {
	addr := make(chan net.Addr, 1)
	oldListening, oldInput := listening, demoInput
	t.Cleanup(func() { listening, demoInput = oldListening, oldInput })
	listening = func(a net.Addr) { addr <- a }
	input, type_ := io.Pipe()
	demoInput = input

	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"demo", "-listen", "127.0.0.1:0", "-dir", filepath.Join(t.TempDir(), "new"), "-work", "5ms", "-grace-min", "0.0005", "-runtime-min", "0.002"}, out, out)
	}()
	base := "http://" + (<-addr).String()
	resp, err := http.Get(base + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("the page: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	wait := func(what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(out.String(), what) {
			if time.Now().After(deadline) {
				t.Fatalf("never saw %q in:\n%s", what, out.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	wait("ups-servers: online")
	_, _ = type_.Write([]byte("unplug\n"))
	wait("shutting down")
	wait("would power this machine on at")
	wait("would power itself off now")
	_, _ = type_.Write([]byte("plug\n"))
	wait("restoring")
	_, _ = type_.Write([]byte("quit\n"))
	if code := <-done; code != 0 {
		t.Errorf("exit = %d\n%s", code, out.String())
	}
	cancel()
}

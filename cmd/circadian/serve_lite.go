//go:build lite

package main

import (
	"context"
	"fmt"
	"io"
)

func demo(_ context.Context, _ []string, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "circadian demo: this is the lite build, which has no web interface")
	return 2
}

func serve(_ context.Context, _ []string, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "circadian serve: this is the lite build, which has no web interface; use `circadian sense`")
	return 2
}

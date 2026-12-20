//go:build lite

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestTheLiteBuildHasNoWebInterface(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"serve"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "lite build") {
		t.Errorf("code = %d stderr = %q", code, errb.String())
	}
}

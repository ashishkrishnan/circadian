// Package sshdocker shuts down a Linux host that runs Docker: application
// containers first, then databases with a longer timeout, then the Docker
// daemon, then network mounts, then the host.
package sshdocker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"circadian/internal/adapter"
	"circadian/internal/sshx"
)

// Name is the adapter name used in the model.
const Name = "sshdocker"

// DatabaseImages are the image names treated as databases by default.
var DatabaseImages = []string{
	"postgres", "postgis", "timescaledb", "mysql", "mariadb", "percona", "mongo", "redis", "valkey",
	"influxdb", "clickhouse", "elasticsearch", "opensearch", "cockroach", "cassandra", "couchdb",
	"etcd", "mssql", "victoria-metrics", "prometheus",
}

// Adapter implements adapter.Shutdowner.
//
// Options, besides the SSH options of sshx.TargetFromOptions:
//
//	docker_stop_timeout  seconds an application container gets to stop (30)
//	db_stop_timeout      seconds a database container gets to stop (120)
//	databases            container names or image names to treat as databases,
//	                     in addition to DatabaseImages
type Adapter struct {
	SSH sshx.Runner
}

// Shutdown stops the containers in order and powers the host off. A step
// that fails is reported as a note and does not stop the host from powering
// off; only a failure to reach the host or to power it off is an error.
func (a Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	target, err := sshx.TargetFromOptions(req.Address, req.Options)
	if err != nil {
		return err
	}
	appTimeout, err := intOption(req.Options, "docker_stop_timeout", 30)
	if err != nil {
		return err
	}
	dbTimeout, err := intOption(req.Options, "db_stop_timeout", 120)
	if err != nil {
		return err
	}
	extra, err := stringList(req.Options, "databases")
	if err != nil {
		return err
	}

	out, err := a.SSH.Run(ctx, target, "docker ps --format '{{.ID}} {{.Image}} {{.Names}}'")
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	apps, dbs := split(out, extra)
	step := func(what, command string) {
		if _, err := a.SSH.Run(ctx, target, command); err != nil {
			req.Notef("%s: %v", what, err)
		}
	}
	if len(apps) > 0 {
		step("stop application containers", fmt.Sprintf("docker stop -t %d %s", appTimeout, strings.Join(apps, " ")))
	}
	if len(dbs) > 0 {
		step("stop database containers", fmt.Sprintf("docker stop -t %d %s", dbTimeout, strings.Join(dbs, " ")))
	}
	step("stop the Docker daemon", "systemctl stop docker.socket docker.service")
	if _, err := a.SSH.Run(ctx, target, "umount -a -t nfs,nfs4"); err != nil {
		req.Notef("unmount NFS: %v; forcing", err)
		step("force unmount NFS", "umount -a -f -l -t nfs,nfs4")
	}
	if _, err := a.SSH.Run(ctx, target, "systemctl poweroff"); err != nil && !errors.Is(err, sshx.ErrDisconnected) {
		return fmt.Errorf("poweroff: %w", err)
	}
	return nil
}

func split(ps string, extra []string) (apps, dbs []string) {
	for _, line := range strings.Split(strings.TrimSpace(ps), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		id, image, name := fields[0], fields[1], fields[2]
		if isDatabase(image, name, extra) {
			dbs = append(dbs, id)
		} else {
			apps = append(apps, id)
		}
	}
	return apps, dbs
}

func isDatabase(image, name string, extra []string) bool {
	base := image
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.IndexAny(base, ":@"); i >= 0 {
		base = base[:i]
	}
	for _, e := range extra {
		if e == name || e == base || e == image {
			return true
		}
	}
	for _, db := range DatabaseImages {
		if base == db || strings.HasPrefix(base, db+"-") {
			return true
		}
	}
	return false
}

func intOption(opts map[string]any, key string, fallback int) (int, error) {
	v, ok := opts[key]
	if !ok {
		return fallback, nil
	}
	n, err := strconv.Atoi(fmt.Sprint(v))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a number of seconds, got %v", key, v)
	}
	return n, nil
}

func stringList(opts map[string]any, key string) ([]string, error) {
	v, ok := opts[key]
	if !ok {
		return nil, nil
	}
	items, isList := v.([]any)
	if !isList {
		return nil, fmt.Errorf("%s must be a list", key)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, isString := item.(string)
		if !isString {
			return nil, fmt.Errorf("%s must be a list of names", key)
		}
		out = append(out, s)
	}
	return out, nil
}

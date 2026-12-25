package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var supportsMagic = regexp.MustCompile(`(?m)^\s*Supports Wake-on:\s*\S*g`)

func command(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// LinuxHost acts on a Linux machine with systemd, ethtool and rtcwake.
// What is missing is reported when it is used, not before.
func LinuxHost() Host {
	return Host{
		Halt: func(ctx context.Context) error {
			_, err := command(ctx, "systemctl", "poweroff")
			return err
		},
		NICs: func(ctx context.Context) []NIC {
			var nics []NIC
			dirs, _ := filepath.Glob("/sys/class/net/*")
			for _, dir := range dirs {
				if _, err := os.Stat(filepath.Join(dir, "device")); err != nil {
					continue
				}
				mac, err := os.ReadFile(filepath.Join(dir, "address"))
				if err != nil {
					continue
				}
				name := filepath.Base(dir)
				out, _ := command(ctx, "ethtool", name)
				nics = append(nics, NIC{Name: name, MAC: strings.TrimSpace(string(mac)), WOL: supportsMagic.MatchString(out)})
			}
			return nics
		},
		ArmWOL: func(ctx context.Context, nic string) error {
			_, err := command(ctx, "ethtool", "-s", nic, "wol", "g")
			return err
		},
		Alarm: func(ctx context.Context, at time.Time) error {
			_, err := command(ctx, "rtcwake", "-m", "no", "-t", strconv.FormatInt(at.Unix(), 10))
			return err
		},
	}
}

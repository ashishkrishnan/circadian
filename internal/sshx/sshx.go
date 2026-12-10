// Package sshx runs commands on nodes over SSH.
package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrDisconnected is returned when the connection ends before the command
// reports an exit status, as it does when the command powers the host off.
var ErrDisconnected = errors.New("connection closed before the command finished")

// Target is where and how to connect. Key is the path of a private key and
// KnownHosts the path of a known_hosts file; both default to the usual
// files under ~/.ssh. Sudo runs every command through sudo -n.
type Target struct {
	Address    string
	Port       int
	User       string
	Key        string
	KnownHosts string
	Sudo       bool
}

// TargetFromOptions reads the SSH options of an adapter: user, port, key,
// known_hosts and sudo.
func TargetFromOptions(address string, opts map[string]any) (Target, error) {
	t := Target{Address: address, Port: 22, User: "root"}
	if v, ok := opts["user"]; ok {
		s, isString := v.(string)
		if !isString || s == "" {
			return t, errors.New("user must be a non-empty string")
		}
		t.User = s
	}
	if v, ok := opts["port"]; ok {
		n, err := strconv.Atoi(fmt.Sprint(v))
		if err != nil || n < 1 || n > 65535 {
			return t, fmt.Errorf("port %v is not a port number", v)
		}
		t.Port = n
	}
	t.Key, _ = opts["key"].(string)
	t.KnownHosts, _ = opts["known_hosts"].(string)
	t.Sudo, _ = opts["sudo"].(bool)
	return t, nil
}

// Runner runs one command on a target and returns its standard output.
type Runner interface {
	Run(ctx context.Context, t Target, command string) (string, error)
}

// Client is the Runner that makes real SSH connections, one per command.
// The host key must be in the known_hosts file.
type Client struct {
	DialTimeout time.Duration
}

// Run implements Runner. A non-zero exit status is an error that carries
// the command's standard error.
func (c Client) Run(ctx context.Context, t Target, command string) (string, error) {
	cfg, err := config(t, c.DialTimeout)
	if err != nil {
		return "", err
	}
	addr := net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("ssh %s@%s: %w", t.User, addr, err)
	}
	client := ssh.NewClient(sc, chans, reqs)
	defer func() { _ = client.Close() }()

	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer func() { _ = session.Close() }()
	var stdout, stderr bytes.Buffer
	session.Stdout, session.Stderr = &stdout, &stderr
	if t.Sudo {
		command = "sudo -n " + command
	}
	err = session.Run(command)
	out := stdout.String()
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	var missing *ssh.ExitMissingError
	if errors.As(err, &missing) || errors.Is(err, io.EOF) {
		return out, ErrDisconnected
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return out, fmt.Errorf("%w: %s", err, msg)
	}
	return out, err
}

func config(t Target, dialTimeout time.Duration) (*ssh.ClientConfig, error) {
	home, _ := os.UserHomeDir()
	keys := []string{t.Key}
	if t.Key == "" {
		keys = []string{filepath.Join(home, ".ssh", "id_ed25519"), filepath.Join(home, ".ssh", "id_rsa")}
	}
	var signers []ssh.Signer
	var keyErr error
	for _, path := range keys {
		pem, err := os.ReadFile(path)
		if err != nil {
			keyErr = err
			continue
		}
		signer, err := ssh.ParsePrivateKey(pem)
		if err != nil {
			keyErr = fmt.Errorf("%s: %w", path, err)
			continue
		}
		signers = append(signers, signer)
	}
	if len(signers) == 0 {
		return nil, fmt.Errorf("no usable SSH key: %w", keyErr)
	}
	known := t.KnownHosts
	if known == "" {
		known = filepath.Join(home, ".ssh", "known_hosts")
	}
	hostKeys, err := knownhosts.New(known)
	if err != nil {
		return nil, fmt.Errorf("known_hosts: %w", err)
	}
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	return &ssh.ClientConfig{
		User:            t.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signers...)},
		HostKeyCallback: hostKeys,
		Timeout:         dialTimeout,
	}, nil
}

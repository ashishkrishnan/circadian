// Package nuttest is a pretend upsd for tests.
package nuttest

import (
	"bufio"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
)

// Server is a running pretend upsd with one user and any number of UPSes.
type Server struct {
	// Addr is the host:port to dial.
	Addr string
	// Username and Password are the credentials INSTCMD requires.
	Username string
	Password string

	mu       sync.Mutex
	vars     map[string]map[string]string
	commands []string
	down     bool
	conns    map[net.Conn]bool
}

// Start runs the server until the test ends.
func Start(t *testing.T) *Server {
	t.Helper()
	s, stop, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return s
}

// Listen runs the server until stop is called. It is for simulations
// outside tests.
func Listen() (s *Server, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	s = &Server{Addr: ln.Addr().String(), Username: "circadian", Password: "pw", vars: map[string]map[string]string{}, conns: map[net.Conn]bool{}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s, func() { _ = ln.Close() }, nil
}

// Set sets a variable of a UPS, creating the UPS if needed.
func (s *Server) Set(ups, name, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vars[ups] == nil {
		s.vars[ups] = map[string]string{}
	}
	s.vars[ups][name] = value
}

// SetDown closes every open connection and, while down, drops new ones as
// soon as they are made.
func (s *Server) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
	if down {
		for conn := range s.conns {
			_ = conn.Close()
		}
	}
}

// Commands returns the instant commands accepted so far, as "ups command".
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *Server) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	s.mu.Lock()
	down := s.down
	if !down {
		s.conns[conn] = true
	}
	s.mu.Unlock()
	if down {
		return
	}
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	var user, pass string
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		reply := "ERR UNKNOWN-COMMAND"
		switch {
		case len(f) == 2 && f[0] == "USERNAME":
			user, reply = strings.Trim(f[1], `"`), "OK"
		case len(f) == 2 && f[0] == "PASSWORD":
			pass, reply = strings.Trim(f[1], `"`), "OK"
		case len(f) == 1 && f[0] == "LOGOUT":
			_, _ = fmt.Fprint(conn, "OK Goodbye\n")
			return
		case len(f) == 2 && f[0] == "LIST" && f[1] == "UPS":
			reply = s.list("UPS", func(ups string, _ map[string]string) []string {
				return []string{fmt.Sprintf("UPS %s %q", ups, "pretend "+ups)}
			})
		case len(f) == 3 && f[0] == "LIST" && f[1] == "VAR":
			reply = s.one(f[2], "VAR "+f[2], func(vars map[string]string) []string {
				var lines []string
				for _, name := range sorted(vars) {
					lines = append(lines, fmt.Sprintf("VAR %s %s %q", f[2], name, vars[name]))
				}
				return lines
			})
		case len(f) == 3 && f[0] == "LIST" && f[1] == "CMD":
			reply = s.one(f[2], "CMD "+f[2], func(map[string]string) []string {
				return []string{"CMD " + f[2] + " shutdown.return", "CMD " + f[2] + " test.battery.start"}
			})
		case len(f) == 4 && f[0] == "GET" && f[1] == "VAR":
			s.mu.Lock()
			vars, ok := s.vars[f[2]]
			value, has := vars[f[3]]
			s.mu.Unlock()
			switch {
			case !ok:
				reply = "ERR UNKNOWN-UPS"
			case !has:
				reply = "ERR VAR-NOT-SUPPORTED"
			default:
				reply = fmt.Sprintf("VAR %s %s %q", f[2], f[3], value)
			}
		case len(f) == 3 && f[0] == "INSTCMD":
			s.mu.Lock()
			_, ok := s.vars[f[1]]
			switch {
			case user != s.Username || pass != s.Password:
				reply = "ERR ACCESS-DENIED"
			case !ok:
				reply = "ERR UNKNOWN-UPS"
			case f[2] != "shutdown.return" && f[2] != "test.battery.start":
				reply = "ERR CMD-NOT-SUPPORTED"
			default:
				s.commands = append(s.commands, f[1]+" "+f[2])
				reply = "OK"
			}
			s.mu.Unlock()
		}
		if _, err := fmt.Fprint(conn, reply+"\n"); err != nil {
			return
		}
	}
}

func (s *Server) list(what string, each func(ups string, vars map[string]string) []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := []string{"BEGIN LIST " + what}
	for _, ups := range sorted(s.vars) {
		lines = append(lines, each(ups, s.vars[ups])...)
	}
	return strings.Join(append(lines, "END LIST "+what), "\n")
}

func (s *Server) one(ups, what string, each func(vars map[string]string) []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	vars, ok := s.vars[ups]
	if !ok {
		return "ERR UNKNOWN-UPS"
	}
	lines := append([]string{"BEGIN LIST " + what}, each(vars)...)
	return strings.Join(append(lines, "END LIST "+what), "\n")
}

func sorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

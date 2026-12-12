// Package nut is a client for the Network UPS Tools protocol (RFC 9271).
package nut

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// DefaultPort is the port upsd listens on.
const DefaultPort = "3493"

// ParseSpec splits "ups@host" or "ups@host:port" into the UPS name and the
// address of its upsd.
func ParseSpec(spec string) (ups, addr string, err error) {
	ups, host, found := strings.Cut(spec, "@")
	if !found || ups == "" || host == "" {
		return "", "", fmt.Errorf("UPS %q must look like name@host or name@host:port", spec)
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, DefaultPort)
	}
	return ups, host, nil
}

// Client is a connection to upsd. It is not safe for concurrent use.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
}

// Dial connects to upsd at addr.
func Dial(ctx context.Context, addr string) (*Client, error) {
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, r: bufio.NewReader(conn)}, nil
}

// Close logs out and closes the connection.
func (c *Client) Close() {
	_ = c.conn.SetDeadline(time.Now().Add(time.Second))
	_, _ = fmt.Fprint(c.conn, "LOGOUT\n")
	_ = c.conn.Close()
}

// Login sends the credentials that later commands run with.
func (c *Client) Login(ctx context.Context, username, password string) error {
	if _, err := c.single(ctx, "USERNAME "+quote(username)); err != nil {
		return err
	}
	_, err := c.single(ctx, "PASSWORD "+quote(password))
	return err
}

// UPSes lists the UPSes the server knows, by name with their description.
func (c *Client) UPSes(ctx context.Context) (map[string]string, error) {
	return c.list(ctx, "UPS", "UPS", 0)
}

// Vars returns every variable of a UPS.
func (c *Client) Vars(ctx context.Context, ups string) (map[string]string, error) {
	return c.list(ctx, "VAR "+ups, "VAR", 1)
}

// Var returns one variable of a UPS.
func (c *Client) Var(ctx context.Context, ups, name string) (string, error) {
	fields, err := c.single(ctx, "GET VAR "+ups+" "+name)
	if err != nil {
		return "", err
	}
	if len(fields) != 4 || fields[0] != "VAR" {
		return "", fmt.Errorf("unexpected answer %q", strings.Join(fields, " "))
	}
	return fields[3], nil
}

// Commands lists the instant commands a UPS supports.
func (c *Client) Commands(ctx context.Context, ups string) ([]string, error) {
	if err := c.send(ctx, "LIST CMD "+ups); err != nil {
		return nil, err
	}
	var out []string
	err := c.readList("CMD "+ups, func(fields []string) {
		if len(fields) == 3 && fields[0] == "CMD" {
			out = append(out, fields[2])
		}
	})
	return out, err
}

// InstCmd runs an instant command on a UPS, such as shutdown.return.
func (c *Client) InstCmd(ctx context.Context, ups, command string) error {
	_, err := c.single(ctx, "INSTCMD "+ups+" "+command)
	return err
}

func (c *Client) list(ctx context.Context, what, kind string, skip int) (map[string]string, error) {
	if err := c.send(ctx, "LIST "+what); err != nil {
		return nil, err
	}
	out := map[string]string{}
	err := c.readList(what, func(fields []string) {
		if len(fields) == 3+skip && fields[0] == kind {
			out[fields[1+skip]] = fields[2+skip]
		}
	})
	return out, err
}

func (c *Client) readList(what string, each func(fields []string)) error {
	fields, err := c.read()
	if err != nil {
		return err
	}
	if got := strings.Join(fields, " "); got != "BEGIN LIST "+what {
		return fmt.Errorf("unexpected answer %q", got)
	}
	for {
		fields, err := c.read()
		if err != nil {
			return err
		}
		if len(fields) >= 2 && fields[0] == "END" && fields[1] == "LIST" {
			return nil
		}
		each(fields)
	}
}

func (c *Client) single(ctx context.Context, command string) ([]string, error) {
	if err := c.send(ctx, command); err != nil {
		return nil, err
	}
	return c.read()
}

func (c *Client) send(ctx context.Context, command string) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Second)
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return err
	}
	_, err := fmt.Fprint(c.conn, command+"\n")
	return err
}

func (c *Client) read() ([]string, error) {
	line, err := c.r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	fields := split(strings.TrimRight(line, "\r\n"))
	if len(fields) > 0 && fields[0] == "ERR" {
		return nil, errors.New("upsd: " + strings.Join(fields[1:], " "))
	}
	return fields, nil
}

func split(line string) []string {
	var fields []string
	var cur strings.Builder
	inQuotes, started := false, false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case inQuotes && ch == '\\' && i+1 < len(line):
			i++
			cur.WriteByte(line[i])
		case ch == '"':
			inQuotes = !inQuotes
			started = true
		case ch == ' ' && !inQuotes:
			if started {
				fields = append(fields, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteByte(ch)
			started = true
		}
	}
	if started {
		fields = append(fields, cur.String())
	}
	return fields
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

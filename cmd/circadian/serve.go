package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"circadian/internal/adapters/smartplug"
	"circadian/internal/discover"
	"circadian/internal/engine"
	"circadian/internal/model"
	"circadian/internal/power"
	"circadian/internal/secret"
	"circadian/internal/ui"
	"circadian/web"
)

var listening = func(net.Addr) {}

func plugWatts(ctx context.Context, name string, dev model.Adapter) (float64, error) {
	var scrub secret.Scrubber
	opts, err := scrub.Resolve(dev.Options)
	if err != nil {
		return 0, err
	}
	return smartplug.Watts(ctx, name, model.Adapter{Adapter: dev.Adapter, Options: opts})
}

func serve(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file")
	journal := fs.String("journal", "", "journal file (default .circadian/journal.jsonl beside the model file)")
	listen := fs.String("listen", ":8790", "address to serve the web interface on")
	cert := fs.String("tls-cert", "", "TLS certificate file; with -tls-key, serve HTTPS")
	key := fs.String("tls-key", "", "TLS key file")
	metricsPublic := fs.Bool("metrics-public", false, "serve /metrics without a login")
	trustedHeader := fs.String("trusted-header", "", "header in which an access proxy passes the user name")
	trustedProxies := fs.String("trusted-proxies", "", "comma-separated networks the trusted header is believed from")
	trustedRole := fs.String("trusted-role", "viewer", "role of a proxy user with no local account")
	issuer := fs.String("oidc-issuer", "", "OpenID Connect issuer URL; turns on single sign-on")
	clientID := fs.String("oidc-client-id", "", "OpenID Connect client id")
	clientSecret := fs.String("oidc-client-secret", "", "OpenID Connect client secret; use env://NAME or file://path")
	redirect := fs.String("oidc-redirect-url", "", "callback URL registered with the provider (default: derived from the request)")
	roleClaim := fs.String("oidc-role-claim", "groups", "claim that lists the user's groups")
	adminGroup := fs.String("oidc-admin-group", "", "group whose members are admins")
	operatorGroup := fs.String("oidc-operator-group", "", "group whose members are operators")
	defaultRole := fs.String("oidc-default-role", "", "role of a user in neither group; empty refuses them")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "circadian serve: %s\n", fmt.Sprintf(format, a...))
		return 2
	}
	if fs.NArg() > 0 {
		return fail("unexpected argument %q", fs.Arg(0))
	}

	auth := &ui.Auth{Dir: filepath.Join(filepath.Dir(*file), ".circadian"), TrustedHeader: *trustedHeader, TrustedRole: ui.Role(*trustedRole)}
	if *trustedHeader != "" {
		for _, text := range strings.Split(*trustedProxies, ",") {
			if text = strings.TrimSpace(text); text == "" {
				continue
			}
			prefix, err := netip.ParsePrefix(text)
			if err != nil {
				return fail("-trusted-proxies: %q is not a network such as 192.0.2.0/28", text)
			}
			auth.TrustedProxies = append(auth.TrustedProxies, prefix)
		}
		if len(auth.TrustedProxies) == 0 {
			return fail("-trusted-header needs -trusted-proxies, or anyone could claim to be anyone")
		}
		if !auth.TrustedRole.Allows(ui.Viewer) {
			return fail("-trusted-role: unknown role %q", *trustedRole)
		}
	}
	var oidc *ui.OIDC
	if *issuer != "" {
		if *clientID == "" {
			return fail("-oidc-issuer needs -oidc-client-id")
		}
		secretValue, _, err := secret.Lookup(*clientSecret)
		if err != nil {
			return fail("-oidc-client-secret: %v", err)
		}
		oidc = &ui.OIDC{
			Issuer: *issuer, ClientID: *clientID, ClientSecret: secretValue, RedirectURL: *redirect,
			RoleClaim: *roleClaim, AdminGroup: *adminGroup, OperatorGroup: *operatorGroup, DefaultRole: ui.Role(*defaultRole),
		}
		if *defaultRole != "" && !oidc.DefaultRole.Allows(ui.Viewer) {
			return fail("-oidc-default-role: unknown role %q", *defaultRole)
		}
	}
	if (*cert == "") != (*key == "") {
		return fail("-tls-cert and -tls-key go together")
	}

	eng, err := engine.Open(engine.Config{
		File: *file, JournalPath: *journal, Registry: newRegistry, Notifiers: newNotifiers,
		Options: runOptions, Halt: haltController, Tick: tick,
	})
	if err != nil {
		return fail("%v", err)
	}
	defer eng.Close()
	for _, p := range eng.Snapshot().Problems {
		fmt.Fprintf(stderr, "%s: %s\n", *file, p)
	}

	server := &ui.Server{
		Engine: eng, Auth: auth, OIDC: oidc, Assets: web.FS(), MetricsPublic: *metricsPublic, Version: version,
		Power: func(ctx context.Context, m *model.Model) power.Report {
			return power.Reporter{Plug: plugWatts}.Report(ctx, m)
		},
		Scan: func(ctx context.Context, network string, m *model.Model) ([]discover.Candidate, error) {
			return discover.Scan(ctx, network, m, discover.Options{MAC: arpLookup})
		},
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fail("%v", err)
	}
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() {
		if *cert != "" {
			served <- httpServer.ServeTLS(ln, *cert, *key)
		} else {
			served <- httpServer.Serve(ln)
		}
	}()
	fmt.Fprintf(stdout, "circadian %s serving on %s\n", version, ln.Addr())
	if auth.SetupNeeded() && oidc == nil && *trustedHeader == "" {
		fmt.Fprintln(stdout, "No account exists yet: open the page to create the admin account.")
	}
	listening(ln.Addr())

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	engineDone := make(chan struct{})
	go func() {
		_ = eng.Run(runCtx)
		close(engineDone)
	}()
	code := 0
	select {
	case <-ctx.Done():
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "circadian serve: %v\n", err)
			code = 1
		}
	}
	cancel()
	stopCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpServer.Shutdown(stopCtx)
	_ = httpServer.Close()
	<-engineDone
	return code
}

func discoverCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "", "model file; machines it already has are marked")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "circadian discover: give one network, such as 192.0.2.0/24")
		return 2
	}
	var m *model.Model
	if *file != "" {
		var err error
		if m, _, err = model.LoadFile(*file); err != nil {
			fmt.Fprintf(stderr, "circadian discover: %v\n", err)
			return 2
		}
	}
	found, err := scanNetwork(ctx, fs.Arg(0), m)
	if err != nil {
		fmt.Fprintf(stderr, "circadian discover: %v\n", err)
		return 2
	}
	if len(found) == 0 {
		fmt.Fprintln(stdout, "Nothing answered.")
		return 0
	}
	for _, c := range found {
		line := fmt.Sprintf("%-15s %-14s", c.Address, c.Kind)
		if c.Name != "" {
			line += " " + c.Name
		}
		if c.MAC != "" {
			line += " " + c.MAC
		}
		if c.Known != "" {
			line += "  (already in the model as " + c.Known + ")"
		}
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
		for _, e := range c.Evidence {
			fmt.Fprintf(stdout, "    %s\n", e)
		}
		if c.As != "" && c.Known == "" {
			fmt.Fprintf(stdout, "    could be added as %s %q\n", strings.ReplaceAll(c.As, "_", " "), c.Key)
		}
	}
	return 0
}

var scanNetwork = func(ctx context.Context, network string, m *model.Model) ([]discover.Candidate, error) {
	return discover.Scan(ctx, network, m, discover.Options{MAC: arpLookup})
}

// Package ui serves the web interface and its HTTP API.
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"circadian/internal/adapter"
	"circadian/internal/discover"
	"circadian/internal/engine"
	"circadian/internal/model"
	"circadian/internal/power"
	"circadian/internal/sense"
	"circadian/internal/sequencer"
	"circadian/schema"
)

// Server is the web interface. Engine and Auth are required. Assets holds
// the built pages; OIDC turns on single sign-on. With MetricsPublic,
// /metrics needs no login.
type Server struct {
	Engine        *engine.Engine
	Auth          *Auth
	OIDC          *OIDC
	Assets        fs.FS
	MetricsPublic bool
	Version       string
	// Scan finds machines on a network; discover.Scan is used if nil.
	Scan func(ctx context.Context, network string, m *model.Model) ([]discover.Candidate, error)
	// Adopt pairs with the agent on a node and returns the node entry to
	// add and a name for it; adoption is refused if nil.
	Adopt func(ctx context.Context, address, code string) (entry map[string]any, key string, err error)
	// Power builds the power report; the zero Reporter is used if nil.
	Power func(ctx context.Context, m *model.Model) power.Report
}

type apiError struct {
	status  int
	message string
}

func (e apiError) Error() string { return e.message }

func fail(status int, format string, args ...any) error {
	return apiError{status, fmt.Sprintf(format, args...)}
}

type handler func(r *http.Request, id Identity) (any, error)

// Handler returns the HTTP handler for the interface and the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, need Role, h handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			id, err := s.authorize(r, need)
			if err == nil {
				var out any
				if out, err = h(r, id); err == nil {
					writeJSON(w, http.StatusOK, out)
					return
				}
			}
			writeError(w, err)
		})
	}

	mux.HandleFunc("GET /api/session", s.session)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /auth/oidc/login", s.oidcLogin)
	mux.HandleFunc("GET /auth/oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /metrics", s.metrics)

	api("GET /api/state", Viewer, func(*http.Request, Identity) (any, error) { return s.Engine.Snapshot(), nil })
	api("GET /api/schema", Viewer, func(*http.Request, Identity) (any, error) { return json.RawMessage(schema.JSON), nil })
	api("GET /api/adapters", Viewer, func(*http.Request, Identity) (any, error) { return Catalogue, nil })
	api("GET /api/logs", Viewer, func(*http.Request, Identity) (any, error) { return s.Engine.Logs(), nil })
	api("GET /api/plan", Viewer, s.plan)
	api("GET /api/runs", Viewer, func(*http.Request, Identity) (any, error) { return Runs(s.Engine.Records()), nil })
	api("GET /api/runs/{run}", Viewer, s.run)
	api("POST /api/runs", Operator, s.startRun)
	api("POST /api/model/check", Viewer, s.checkModel)
	api("PUT /api/model", Admin, s.saveModel)
	api("GET /api/users", Admin, func(*http.Request, Identity) (any, error) { return s.Auth.Users(), nil })
	api("PUT /api/users/{name}", Admin, s.putUser)
	api("DELETE /api/users/{name}", Admin, s.deleteUser)
	api("POST /api/password", Viewer, s.password)
	api("GET /api/tokens", Admin, func(*http.Request, Identity) (any, error) { return s.Auth.Tokens(), nil })
	api("POST /api/tokens", Admin, s.newToken)
	api("DELETE /api/tokens/{id}", Admin, s.deleteToken)
	api("GET /api/power", Viewer, s.power)
	api("POST /api/discover", Admin, s.discover)
	api("POST /api/adopt", Admin, s.adopt)
	api("GET /api/audit", Admin, func(*http.Request, Identity) (any, error) { return s.Auth.AuditLog(500), nil })

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, fail(http.StatusNotFound, "no such endpoint"))
	})
	mux.HandleFunc("/", s.asset)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var ae apiError
	switch {
	case errors.As(err, &ae):
		status = ae.status
	case errors.Is(err, engine.ErrBusy):
		status = http.StatusConflict
	case errors.Is(err, engine.ErrNoModel):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func readJSON(r *http.Request, into any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return fail(http.StatusBadRequest, "the request could not be read")
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fail(http.StatusBadRequest, "the request is not valid JSON")
	}
	return nil
}

// A request that changes something and is authenticated by the browser
// must carry a header that a page on another site cannot set.
func fromThisSite(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead || r.Header.Get("X-Circadian") != ""
}

func (s *Server) authorize(r *http.Request, need Role) (Identity, error) {
	id, ok := s.Auth.Identify(r)
	if !ok {
		return id, fail(http.StatusUnauthorized, "sign in first")
	}
	if id.Via != "token" && !fromThisSite(r) {
		return id, fail(http.StatusForbidden, "the X-Circadian header is missing")
	}
	if !id.Role.Allows(need) {
		return id, fail(http.StatusForbidden, "this needs the %s role; you are %s", need, id.Role)
	}
	return id, nil
}

func (s *Server) audit(r *http.Request, id Identity, action, detail string) {
	s.Auth.Audit(AuditEntry{Actor: id.Name, Role: id.Role, Action: action, Detail: detail, Remote: remoteHost(r)})
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, key string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionName, Value: key, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"setup_needed": s.Auth.SetupNeeded(), "oidc": s.OIDC != nil, "version": s.Version, "user": nil}
	if id, ok := s.Auth.Identify(r); ok {
		out["user"] = id
	}
	writeJSON(w, http.StatusOK, out)
}

type credentials struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !fromThisSite(r) {
		writeError(w, fail(http.StatusForbidden, "the X-Circadian header is missing"))
		return
	}
	if err := readJSON(r, &c); err != nil {
		writeError(w, err)
		return
	}
	if err := s.Auth.Setup(c.Name, c.Password); err != nil {
		writeError(w, fail(http.StatusBadRequest, "%v", err))
		return
	}
	s.audit(r, Identity{Name: c.Name, Role: Admin}, "setup", "")
	s.finishLogin(w, r, c)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !fromThisSite(r) {
		writeError(w, fail(http.StatusForbidden, "the X-Circadian header is missing"))
		return
	}
	if err := readJSON(r, &c); err != nil {
		writeError(w, err)
		return
	}
	s.finishLogin(w, r, c)
}

func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, c credentials) {
	key, err := s.Auth.Login(c.Name, c.Password, remoteHost(r))
	switch {
	case errors.Is(err, errTooMany):
		writeError(w, fail(http.StatusTooManyRequests, "%v", err))
	case err != nil:
		s.audit(r, Identity{Name: c.Name}, "login.failed", "")
		writeError(w, fail(http.StatusUnauthorized, "%v", err))
	default:
		s.setCookie(w, r, key, 0)
		s.audit(r, Identity{Name: c.Name}, "login", "")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionName); err == nil && fromThisSite(r) {
		s.Auth.Logout(c.Value)
	}
	s.setCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	target, err := s.OIDC.Begin(r.Context(), scheme+"://"+r.Host+"/auth/oidc/callback")
	if err != nil {
		http.Error(w, "single sign-on is not available: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	id, err := s.OIDC.Finish(r.Context(), r.URL.Query().Get("state"), r.URL.Query().Get("code"))
	if err != nil {
		s.audit(r, Identity{Name: "?"}, "login.failed", "oidc: "+err.Error())
		http.Error(w, "sign-in failed: "+err.Error(), http.StatusForbidden)
		return
	}
	key, err := s.Auth.StartSession(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.setCookie(w, r, key, 0)
	s.audit(r, id, "login", "oidc")
	http.Redirect(w, r, "/", http.StatusFound)
}

func only(r *http.Request) []string {
	var out []string
	for _, name := range strings.Split(r.URL.Query().Get("only"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func (s *Server) plan(r *http.Request, _ Identity) (any, error) {
	kind := r.URL.Query().Get("kind")
	plan, err := s.Engine.Plan(kind, only(r))
	if err != nil {
		if errors.Is(err, engine.ErrNoModel) {
			return nil, err
		}
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	return plan, nil
}

func (s *Server) startRun(r *http.Request, id Identity) (any, error) {
	var req struct {
		Kind   string   `json:"kind"`
		Only   []string `json:"only"`
		Reason string   `json:"reason"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if strings.HasPrefix(req.Reason, "power: ") {
		return nil, fail(http.StatusBadRequest, "a reason starting with \"power: \" is reserved for the power trigger")
	}
	err := s.Engine.Start(engine.Request{Kind: req.Kind, Only: req.Only, Reason: req.Reason, Actor: id.Name})
	if err != nil {
		if errors.Is(err, engine.ErrBusy) || errors.Is(err, engine.ErrNoModel) {
			return nil, err
		}
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	detail := req.Kind
	if len(req.Only) > 0 {
		detail += " only " + strings.Join(req.Only, ",")
	}
	if req.Reason != "" {
		detail += ": " + req.Reason
	}
	s.audit(r, id, "run.start", detail)
	return map[string]bool{"ok": true}, nil
}

func (s *Server) run(r *http.Request, _ Identity) (any, error) {
	out := []sequencer.Record{}
	for _, rec := range s.Engine.Records() {
		if rec.Run == r.PathValue("run") {
			out = append(out, rec)
		}
	}
	if len(out) == 0 {
		return nil, fail(http.StatusNotFound, "no such run")
	}
	return out, nil
}

type modelRequest struct {
	Source  *string `json:"source"`
	Model   any     `json:"model"`
	Message string  `json:"message"`
}

func (s *Server) checkModel(r *http.Request, _ Identity) (any, error) {
	var req modelRequest
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	data := []byte{}
	switch {
	case req.Source != nil:
		data = []byte(*req.Source)
	case req.Model != nil:
		var err error
		if data, err = yaml.Marshal(engine.Plain(req.Model)); err != nil {
			return nil, fail(http.StatusBadRequest, "%v", err)
		}
	}
	_, problems, err := model.Parse(data)
	if err != nil {
		return nil, err
	}
	if req.Source == nil {
		for i := range problems {
			problems[i].Line = 0
		}
	}
	return map[string]any{"problems": append([]model.Problem{}, problems...), "valid": !model.HasErrors(problems)}, nil
}

func (s *Server) saveModel(r *http.Request, id Identity) (any, error) {
	var req modelRequest
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	var res engine.SaveResult
	var err error
	switch {
	case req.Source != nil:
		res, err = s.Engine.Save([]byte(*req.Source), id.Name, req.Message)
	case req.Model != nil:
		res, err = s.Engine.SaveModel(req.Model, id.Name, req.Message)
	default:
		return nil, fail(http.StatusBadRequest, "give source or model")
	}
	if err != nil {
		return nil, err
	}
	if res.Saved {
		s.audit(r, id, "model.save", req.Message)
	}
	return res, nil
}

func (s *Server) putUser(r *http.Request, id Identity) (any, error) {
	var req struct {
		Password string `json:"password"`
		Role     Role   `json:"role"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	if err := s.Auth.PutUser(name, req.Password, req.Role); err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	s.audit(r, id, "user.put", name+" as "+string(req.Role))
	return map[string]bool{"ok": true}, nil
}

func (s *Server) deleteUser(r *http.Request, id Identity) (any, error) {
	name := r.PathValue("name")
	if err := s.Auth.DeleteUser(name); err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	s.audit(r, id, "user.delete", name)
	return map[string]bool{"ok": true}, nil
}

func (s *Server) password(r *http.Request, id Identity) (any, error) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if id.Via != "session" {
		return nil, fail(http.StatusBadRequest, "only a signed-in local account can change its password")
	}
	if _, err := s.Auth.Login(id.Name, req.Current, remoteHost(r)); err != nil {
		return nil, fail(http.StatusBadRequest, "the current password is wrong, or this is not a local account")
	}
	if err := s.Auth.PutUser(id.Name, req.New, id.Role); err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	s.audit(r, id, "password.change", "")
	return map[string]bool{"ok": true}, nil
}

func (s *Server) newToken(r *http.Request, id Identity) (any, error) {
	var req struct {
		Name string `json:"name"`
		Role Role   `json:"role"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	tok, secret, err := s.Auth.NewToken(req.Name, req.Role, id.Name)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	s.audit(r, id, "token.create", tok.Name+" as "+string(tok.Role))
	return map[string]any{"token": tok, "secret": secret}, nil
}

func (s *Server) deleteToken(r *http.Request, id Identity) (any, error) {
	if err := s.Auth.DeleteToken(r.PathValue("id")); err != nil {
		return nil, fail(http.StatusNotFound, "%v", err)
	}
	s.audit(r, id, "token.delete", r.PathValue("id"))
	return map[string]bool{"ok": true}, nil
}

func (s *Server) power(r *http.Request, _ Identity) (any, error) {
	m := s.Engine.Model()
	if m == nil {
		return nil, engine.ErrNoModel
	}
	if s.Power != nil {
		return s.Power(r.Context(), m), nil
	}
	return power.Reporter{}.Report(r.Context(), m), nil
}

func (s *Server) discover(r *http.Request, id Identity) (any, error) {
	var req struct {
		Network string `json:"network"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	scan := s.Scan
	if scan == nil {
		scan = func(ctx context.Context, network string, m *model.Model) ([]discover.Candidate, error) {
			return discover.Scan(ctx, network, m, discover.Options{})
		}
	}
	s.audit(r, id, "discover", req.Network)
	found, err := scan(r.Context(), req.Network, s.Engine.Model())
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	if found == nil {
		found = []discover.Candidate{}
	}
	return map[string]any{"candidates": found}, nil
}

func (s *Server) adopt(r *http.Request, id Identity) (any, error) {
	var req struct {
		Address string `json:"address"`
		Code    string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if s.Adopt == nil || req.Address == "" || req.Code == "" {
		return nil, fail(http.StatusBadRequest, "adoption needs an address and the agent's pairing code")
	}
	entry, key, err := s.Adopt(r.Context(), req.Address, req.Code)
	if err != nil {
		s.audit(r, id, "adopt.refused", req.Address)
		return nil, fail(http.StatusBadGateway, "%v", err)
	}
	s.audit(r, id, "adopt", req.Address)
	return map[string]any{"suggest": entry, "key": key}, nil
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authorize(r, Viewer); err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, fail(http.StatusInternalServerError, "streaming is not supported"))
		return
	}
	ch, cancel := s.Engine.Subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(name string, v any) {
		data, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
		flusher.Flush()
	}
	send("state", struct{}{})
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			_, _ = io.WriteString(w, ": beat\n\n")
			flusher.Flush()
		case ev := <-ch:
			switch {
			case ev.Record != nil:
				send("record", ev.Record)
			case ev.Log != nil:
				send("log", ev.Log)
			default:
				send("state", struct{}{})
			}
		}
	}
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	if s.Assets == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if info, err := fs.Stat(s.Assets, name); name == "" || err != nil || info.IsDir() {
		if strings.Contains(name, ".") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, s.Assets, name)
}

// RunSummary is one run, as the journal shows it.
type RunSummary struct {
	Run     string                 `json:"run"`
	Kind    sequencer.Kind         `json:"kind"`
	Drill   bool                   `json:"drill"`
	Reason  string                 `json:"reason"`
	Started time.Time              `json:"started"`
	Ended   *time.Time             `json:"ended"`
	Outcome sequencer.Outcome      `json:"outcome"`
	Error   string                 `json:"error,omitempty"`
	Nodes   map[string]StepSummary `json:"nodes"`
	Cuts    map[string]StepSummary `json:"cuts"`
}

// StepSummary is the last recorded outcome of a node or an outlet cut.
type StepSummary struct {
	Outcome sequencer.Outcome `json:"outcome"`
	Method  string            `json:"method,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// Runs summarises the journal, newest run first.
func Runs(records []sequencer.Record) []RunSummary {
	byRun := map[string]*RunSummary{}
	out := []*RunSummary{}
	for _, rec := range records {
		run := byRun[rec.Run]
		if run == nil {
			if rec.Event != sequencer.EventRunStart || rec.Plan == nil {
				continue
			}
			run = &RunSummary{
				Run: rec.Run, Kind: rec.Plan.Kind, Drill: rec.Plan.Drill, Reason: rec.Reason, Started: rec.Time,
				Outcome: sequencer.Started, Nodes: map[string]StepSummary{}, Cuts: map[string]StepSummary{},
			}
			byRun[rec.Run] = run
			out = append(out, run)
			continue
		}
		step := StepSummary{Outcome: rec.Outcome, Method: rec.Method, Error: rec.Error}
		switch rec.Event {
		case sequencer.EventNode:
			run.Nodes[rec.Node] = step
		case sequencer.EventCut:
			run.Cuts[rec.Group] = step
		case sequencer.EventRunEnd:
			ended := rec.Time
			run.Ended, run.Outcome, run.Error = &ended, rec.Outcome, rec.Error
		}
	}
	summaries := make([]RunSummary, len(out))
	for i, run := range out {
		summaries[len(out)-1-i] = *run
	}
	return summaries
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if !s.MetricsPublic {
		if _, err := s.authorize(r, Viewer); err != nil {
			writeError(w, err)
			return
		}
	}
	snap := s.Engine.Snapshot()
	var b strings.Builder
	metric := func(name, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	}
	flag := func(ok bool) int {
		if ok {
			return 1
		}
		return 0
	}
	label := strconv.Quote

	metric("circadian_model_valid", "1 when the model file loads without errors.")
	fmt.Fprintf(&b, "circadian_model_valid %d\n", flag(snap.Valid))
	metric("circadian_run_in_progress", "1 while a run is in progress.")
	fmt.Fprintf(&b, "circadian_run_in_progress %d\n", flag(snap.Current != nil))

	metric("circadian_power_group_state", "1 for the state the power group is in.")
	groups := sortedKeys(snap.Groups)
	for _, name := range groups {
		for _, state := range []sense.Mains{sense.Online, sense.OnBattery, sense.Unknown} {
			fmt.Fprintf(&b, "circadian_power_group_state{group=%s,state=%s} %d\n", label(name), label(string(state)), flag(snap.Groups[name].Mains == state))
		}
	}
	metric("circadian_power_group_low", "1 when the power group's battery is nearly empty.")
	for _, name := range groups {
		fmt.Fprintf(&b, "circadian_power_group_low{group=%s} %d\n", label(name), flag(snap.Groups[name].Low))
	}
	metric("circadian_node_state", "1 for the state the node is in.")
	for _, name := range sortedKeys(snap.Nodes) {
		for _, state := range []adapter.State{adapter.Up, adapter.Down, adapter.Unknown} {
			fmt.Fprintf(&b, "circadian_node_state{node=%s,state=%s} %d\n", label(name), label(string(state)), flag(snap.Nodes[name].State == state))
		}
	}

	type last struct {
		seconds float64
		ok      bool
		at      time.Time
	}
	lastRun := map[string]last{}
	var drill *last
	runs := Runs(s.Engine.Records())
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		if run.Ended == nil {
			continue
		}
		l := last{run.Ended.Sub(run.Started).Seconds(), run.Outcome == sequencer.Done, *run.Ended}
		if run.Drill {
			if run.Kind == sequencer.Restore {
				drill = &l
			}
			continue
		}
		lastRun[string(run.Kind)] = l
	}
	metric("circadian_run_duration_seconds", "How long the last run of each kind took, drills excluded.")
	for _, kind := range sortedKeys(lastRun) {
		fmt.Fprintf(&b, "circadian_run_duration_seconds{kind=%s} %g\n", label(kind), lastRun[kind].seconds)
	}
	metric("circadian_last_run_ok", "1 when the last run of each kind went well, drills excluded.")
	for _, kind := range sortedKeys(lastRun) {
		fmt.Fprintf(&b, "circadian_last_run_ok{kind=%s} %d\n", label(kind), flag(lastRun[kind].ok))
	}
	if drill != nil {
		metric("circadian_last_drill_timestamp_seconds", "When the last drill ended.")
		fmt.Fprintf(&b, "circadian_last_drill_timestamp_seconds %d\n", drill.at.Unix())
		metric("circadian_last_drill_ok", "1 when the restore half of the last drill went well.")
		fmt.Fprintf(&b, "circadian_last_drill_ok %d\n", flag(drill.ok))
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

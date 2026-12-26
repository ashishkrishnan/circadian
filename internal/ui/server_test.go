package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapter/fake"
	"circadian/internal/discover"
	"circadian/internal/engine"
	"circadian/internal/model"
	"circadian/internal/notify"
	"circadian/internal/power"
	"circadian/internal/sequencer"
)

type site struct {
	t      *testing.T
	url    string
	server *Server
	engine *engine.Engine
	lab    *fake.Lab
	file   string
}

func newSite(t *testing.T) *site {
	t.Helper()
	for _, name := range []string{"TRUENAS_API_KEY", "JETKVM_PASSWORD", "NUT_PASSWORD", "SLACK_WEBHOOK"} {
		t.Setenv(name, "example")
	}
	data, err := os.ReadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("servers@192.0.2.2", "servers@127.0.0.1:1", "mqtt://192.0.2.2:1883", "mqtt://127.0.0.1:1").Replace(string(data))
	s := &site{t: t, file: filepath.Join(t.TempDir(), "circadian.yml")}
	if err := os.WriteFile(s.file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := model.LoadFile(s.file)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	s.lab = fake.NewLab(m, adapter.Up)
	s.engine, err = engine.Open(engine.Config{
		File: s.file,
		Registry: func() adapter.Registry {
			return s.lab.Registry([]string{"sshdocker", "truenas"}, []string{"autopoweron", "wol", "jetkvm", "smartplug"}, []string{"nut"})
		},
		Notifiers:  func() map[string]notify.Notifier { return map[string]notify.Notifier{} },
		Tick:       time.Millisecond,
		ProbeEvery: 5 * time.Millisecond,
		Options: sequencer.Options{
			ShutdownTimeout: time.Second, WakeTimeout: time.Second, PollInterval: time.Millisecond,
			Sleep: func(context.Context, time.Duration) error { return nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = s.engine.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		s.engine.Close()
	})
	s.server = &Server{
		Engine:  s.engine,
		Auth:    newAuth(t),
		Version: "test",
		Assets: fstest.MapFS{
			"index.html": {Data: []byte("<title>circadian</title>")},
			"app.js":     {Data: []byte("export {}")},
		},
	}
	srv := httptest.NewServer(s.server.Handler())
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

type browser struct {
	t      *testing.T
	site   *site
	client *http.Client
	token  string
	bare   bool
}

func (s *site) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: s.t, site: s, client: &http.Client{Jar: jar}}
}

func (b *browser) do(method, path string, body any) (int, map[string]any, string) {
	b.t.Helper()
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, b.site.url+path, reader)
	if err != nil {
		b.t.Fatal(err)
	}
	if !b.bare {
		req.Header.Set("X-Circadian", "1")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, string(raw)
}

func (b *browser) must(method, path string, body any) map[string]any {
	b.t.Helper()
	code, out, raw := b.do(method, path, body)
	if code != http.StatusOK {
		b.t.Fatalf("%s %s = %d %s", method, path, code, raw)
	}
	return out
}

func (s *site) admin() *browser {
	b := s.browser()
	b.must("POST", "/api/setup", map[string]string{"name": "ada", "password": "correct horse"})
	return b
}

func (s *site) as(admin *browser, name string, role Role) *browser {
	admin.must("PUT", "/api/users/"+name, map[string]string{"password": "correct horse", "role": string(role)})
	b := s.browser()
	b.must("POST", "/api/login", map[string]string{"name": name, "password": "correct horse"})
	return b
}

func TestFirstRunSetupThenLogin(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	if got := b.must("GET", "/api/session", nil); got["setup_needed"] != true || got["user"] != nil {
		t.Errorf("session = %v", got)
	}
	if code, _, _ := b.do("GET", "/api/state", nil); code != http.StatusUnauthorized {
		t.Errorf("state without login = %d", code)
	}
	b.must("POST", "/api/setup", map[string]string{"name": "ada", "password": "correct horse"})
	got := b.must("GET", "/api/session", nil)
	if user, _ := got["user"].(map[string]any); got["setup_needed"] != false || user["name"] != "ada" || user["role"] != "admin" {
		t.Errorf("session = %v", got)
	}
	if code, _, _ := s.browser().do("POST", "/api/setup", map[string]string{"name": "eve", "password": "correct horse"}); code != http.StatusBadRequest {
		t.Errorf("second setup = %d", code)
	}
	if code, _, _ := s.browser().do("POST", "/api/login", map[string]string{"name": "ada", "password": "wrong"}); code != http.StatusUnauthorized {
		t.Errorf("wrong password = %d", code)
	}
	b.must("POST", "/api/logout", nil)
	if code, _, _ := b.do("GET", "/api/state", nil); code != http.StatusUnauthorized {
		t.Errorf("state after logout = %d", code)
	}
	actions := []string{}
	for _, e := range s.server.Auth.AuditLog(10) {
		actions = append(actions, e.Action)
	}
	if got := strings.Join(actions, ","); got != "login.failed,login,setup" {
		t.Errorf("audit = %s", got)
	}
}

func TestRolesLimitWhatARequestMayDo(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	viewer := s.as(admin, "vera", Viewer)
	operator := s.as(admin, "oscar", Operator)
	source := s.engine.Snapshot().Source

	cases := []struct {
		method, path string
		body         any
		viewer, op   int
	}{
		{"GET", "/api/state", nil, 200, 200},
		{"GET", "/api/plan?kind=shutdown", nil, 200, 200},
		{"GET", "/api/runs", nil, 200, 200},
		{"POST", "/api/model/check", map[string]any{"source": source}, 200, 200},
		{"POST", "/api/runs", map[string]any{"kind": "drill", "only": []string{"gpu-box"}}, 403, 200},
		{"PUT", "/api/model", map[string]any{"source": source}, 403, 403},
		{"GET", "/api/users", nil, 403, 403},
		{"PUT", "/api/users/mallory", map[string]string{"password": "correct horse", "role": "admin"}, 403, 403},
		{"POST", "/api/tokens", map[string]string{"name": "x", "role": "admin"}, 403, 403},
		{"GET", "/api/audit", nil, 403, 403},
	}
	for _, tc := range cases {
		if code, _, raw := viewer.do(tc.method, tc.path, tc.body); code != tc.viewer {
			t.Errorf("viewer %s %s = %d %s", tc.method, tc.path, code, raw)
		}
		if code, _, raw := operator.do(tc.method, tc.path, tc.body); code != tc.op {
			t.Errorf("operator %s %s = %d %s", tc.method, tc.path, code, raw)
		}
	}
	if code, _, raw := admin.do("PUT", "/api/model", map[string]any{"source": source}); code != 200 {
		t.Errorf("admin save = %d %s", code, raw)
	}
}

func TestAChangeFromAnotherSiteIsRefused(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	admin.bare = true
	if code, _, _ := admin.do("POST", "/api/runs", map[string]any{"kind": "restore"}); code != http.StatusForbidden {
		t.Errorf("run without the header = %d", code)
	}
	if code, _, _ := admin.do("GET", "/api/state", nil); code != http.StatusOK {
		t.Errorf("read without the header = %d", code)
	}
	if code, _, _ := s.browser().do("GET", "/api/state", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous read = %d", code)
	}
	stranger := s.browser()
	stranger.bare = true
	if code, _, _ := stranger.do("POST", "/api/login", map[string]string{"name": "ada", "password": "correct horse"}); code != http.StatusForbidden {
		t.Errorf("login without the header = %d", code)
	}
	if len(s.lab.Calls()) != 0 {
		t.Errorf("calls = %v", s.lab.Calls())
	}
}

func TestTokensWorkWithoutACookie(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	made := admin.must("POST", "/api/tokens", map[string]string{"name": "ci", "role": "operator"})
	script := s.browser()
	script.bare = true
	script.token = made["secret"].(string)
	script.must("POST", "/api/runs", map[string]any{"kind": "drill", "only": []string{"gpu-box"}})
	if code, _, _ := script.do("GET", "/api/users", nil); code != http.StatusForbidden {
		t.Errorf("operator token listing users = %d", code)
	}
	id := made["token"].(map[string]any)["id"].(string)
	admin.must("DELETE", "/api/tokens/"+id, nil)
	if code, _, _ := script.do("GET", "/api/state", nil); code != http.StatusUnauthorized {
		t.Errorf("revoked token = %d", code)
	}
}

func TestRunsAreStartedListedAndStreamed(t *testing.T) {
	s := newSite(t)
	admin := s.admin()

	req, _ := http.NewRequest("GET", s.url+"/api/events", nil)
	resp, err := admin.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type = %q", resp.Header.Get("Content-Type"))
	}
	lines := make(chan string, 1000)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()

	if plan := admin.must("GET", "/api/plan?kind=shutdown&only=gpu-box", nil); len(plan["tiers"].([]any)) != 1 {
		t.Errorf("plan = %v", plan)
	}
	if code, out, _ := admin.do("POST", "/api/runs", map[string]any{"kind": "shutdown"}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "reason") {
		t.Errorf("shutdown without a reason = %d %v", code, out)
	}
	if code, _, _ := admin.do("POST", "/api/runs", map[string]any{"kind": "shutdown", "reason": "power: forged"}); code != http.StatusBadRequest {
		t.Errorf("reserved reason = %d", code)
	}
	s.lab.Hold = make(chan struct{})
	admin.must("POST", "/api/runs", map[string]any{"kind": "drill", "only": []string{"gpu-box"}})
	if code, _, _ := admin.do("POST", "/api/runs", map[string]any{"kind": "restore"}); code != http.StatusConflict {
		t.Errorf("second run = %d", code)
	}
	close(s.lab.Hold)

	seen := map[string]int{}
	deadline := time.After(10 * time.Second)
	for seen["run_end"] < 2 {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the stream ended")
			}
			if data, found := strings.CutPrefix(line, "data: "); found && strings.Contains(data, `"event"`) {
				var rec sequencer.Record
				_ = json.Unmarshal([]byte(data), &rec)
				seen[rec.Event]++
			}
		case <-deadline:
			t.Fatalf("the stream never showed both runs ending: %v", seen)
		}
	}

	_, _, raw := admin.do("GET", "/api/runs", nil)
	var runs []RunSummary
	if err := json.Unmarshal([]byte(raw), &runs); err != nil || len(runs) != 2 {
		t.Fatalf("runs = %s", raw)
	}
	newest := runs[0]
	if newest.Kind != sequencer.Restore || !newest.Drill || newest.Outcome != sequencer.Done || newest.Ended == nil ||
		newest.Nodes["gpu-box"] != (StepSummary{Outcome: sequencer.Done, Method: "autopoweron"}) {
		t.Errorf("newest run = %+v", newest)
	}
	_, _, raw = admin.do("GET", "/api/runs/"+newest.Run, nil)
	if !strings.Contains(raw, `"run_start"`) || !strings.Contains(raw, `"run_end"`) {
		t.Errorf("run records = %s", raw)
	}
	if code, _, _ := admin.do("GET", "/api/runs/nope", nil); code != http.StatusNotFound {
		t.Errorf("unknown run = %d", code)
	}
	if e := s.server.Auth.AuditLog(1)[0]; e.Action != "run.start" || e.Detail != "drill only gpu-box" || e.Actor != "ada" {
		t.Errorf("audit = %+v", e)
	}
}

func TestModelIsCheckedAndSaved(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	state := admin.must("GET", "/api/state", nil)
	source := state["source"].(string)
	doc := state["model"].(map[string]any)

	bad := strings.Replace(source, "depends_on: [nas]", "depends_on: [ghost]", 1)
	got := admin.must("POST", "/api/model/check", map[string]any{"source": bad})
	problems := got["problems"].([]any)
	if got["valid"] != false || len(problems) != 1 || problems[0].(map[string]any)["line"].(float64) == 0 {
		t.Errorf("check = %v", got)
	}
	if got := admin.must("PUT", "/api/model", map[string]any{"source": bad}); got["saved"] != false {
		t.Errorf("an invalid file was saved: %v", got)
	}

	doc["sequence"].(map[string]any)["restore"].(map[string]any)["settle_sec"] = 15
	if got := admin.must("POST", "/api/model/check", map[string]any{"model": doc}); got["valid"] != true {
		t.Errorf("check of a model = %v", got)
	}
	got = admin.must("PUT", "/api/model", map[string]any{"model": doc, "message": "shorter settle"})
	if got["saved"] != true || got["rewritten"] != false {
		t.Errorf("save = %v", got)
	}
	saved, _ := os.ReadFile(s.file)
	if strings.Contains(string(saved), ".0\n") {
		t.Errorf("whole numbers were written as fractions:\n%s", saved)
	}
	if !strings.Contains(string(saved), "settle_sec: 15") || !strings.Contains(string(saved), "# Wake methods are tried in order") {
		t.Errorf("file:\n%s", saved)
	}
	if e := s.server.Auth.AuditLog(1)[0]; e.Action != "model.save" || e.Detail != "shorter settle" {
		t.Errorf("audit = %+v", e)
	}
	if code, _, _ := admin.do("PUT", "/api/model", map[string]any{}); code != http.StatusBadRequest {
		t.Errorf("empty save = %d", code)
	}
}

func TestPasswordChange(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	if code, _, _ := admin.do("POST", "/api/password", map[string]string{"current": "wrong", "new": "battery staple"}); code != http.StatusBadRequest {
		t.Errorf("wrong current password = %d", code)
	}
	admin.must("POST", "/api/password", map[string]string{"current": "correct horse", "new": "battery staple"})
	again := s.browser()
	again.must("POST", "/api/login", map[string]string{"name": "ada", "password": "battery staple"})
}

func TestMetrics(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	if code, _, _ := s.browser().do("GET", "/metrics", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous metrics = %d", code)
	}
	admin.must("POST", "/api/runs", map[string]any{"kind": "drill", "only": []string{"gpu-box"}})
	deadline := time.Now().Add(10 * time.Second)
	for s.engine.Snapshot().Current != nil && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	admin.must("POST", "/api/runs", map[string]any{"kind": "restore", "only": []string{"nas"}})
	for (s.engine.Snapshot().Current != nil || len(Runs(s.engine.Records())) < 3) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	for s.engine.Snapshot().Groups["ups-servers"].Mains == "" && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	_, _, raw := admin.do("GET", "/metrics", nil)
	for _, want := range []string{
		"circadian_model_valid 1\n",
		"circadian_run_in_progress 0\n",
		`circadian_power_group_state{group="ups-servers",state="unknown"} `,
		`circadian_node_state{node="gpu-box",state="up"} 1`,
		`circadian_run_duration_seconds{kind="restore"} `,
		`circadian_last_run_ok{kind="restore"} 1`,
		"circadian_last_drill_timestamp_seconds ",
		"circadian_last_drill_ok 1\n",
		"# TYPE circadian_node_state gauge",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("metrics lack %q:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, `circadian_run_duration_seconds{kind="shutdown"}`) {
		t.Error("a drill was counted as a real shutdown")
	}
	s.server.MetricsPublic = true
	if code, _, _ := s.browser().do("GET", "/metrics", nil); code != http.StatusOK {
		t.Errorf("public metrics = %d", code)
	}
}

func TestPagesAreServed(t *testing.T) {
	s := newSite(t)
	get := func(path string) (int, string, http.Header) {
		resp, err := http.Get(s.url + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), resp.Header
	}
	for _, path := range []string{"/", "/runs", "/config/nodes"} {
		if code, body, h := get(path); code != 200 || !strings.Contains(body, "<title>circadian</title>") || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") {
			t.Errorf("%s = %d %q", path, code, body)
		}
	}
	if code, body, _ := get("/app.js"); code != 200 || body != "export {}" {
		t.Errorf("/app.js = %d %q", code, body)
	}
	if code, _, _ := get("/missing.js"); code != 404 {
		t.Errorf("/missing.js = %d", code)
	}
	if code, body, _ := get("/api/nope"); code != 404 || !strings.Contains(body, "no such endpoint") {
		t.Errorf("/api/nope = %d %q", code, body)
	}
}

func provider(t *testing.T, claims map[string]any) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	challenges := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"authorization_endpoint": srv.URL + "/authorize",
			"token_endpoint":         srv.URL + "/token",
			"userinfo_endpoint":      srv.URL + "/userinfo",
		})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "circadian" || q.Get("code_challenge_method") != "S256" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		challenges["the-code"] = q.Get("code_challenge")
		back, _ := url.Parse(q.Get("redirect_uri"))
		back.RawQuery = url.Values{"state": {q.Get("state")}, "code": {"the-code"}}.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sum := sha256Base64(r.Form.Get("code_verifier"))
		if r.Form.Get("client_secret") != "s3cret" || sum != challenges[r.Form.Get("code")] || sum == "" {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "at-1"})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(claims)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSingleSignOn(t *testing.T) {
	cases := []struct {
		name   string
		claims map[string]any
		role   string
	}{
		{"admin group", map[string]any{"preferred_username": "ada", "groups": []string{"staff", "lab-admins"}}, "admin"},
		{"operator group", map[string]any{"email": "oscar@example.org", "groups": []string{"lab-operators"}}, "operator"},
		{"no group gets the default", map[string]any{"sub": "u-123", "groups": []string{"staff"}}, "viewer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSite(t)
			idp := provider(t, tc.claims)
			s.server.OIDC = &OIDC{Issuer: idp.URL, ClientID: "circadian", ClientSecret: "s3cret", AdminGroup: "lab-admins", OperatorGroup: "lab-operators", DefaultRole: Viewer}
			b := s.browser()
			resp, err := b.client.Get(s.url + "/auth/oidc/login")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != 200 || resp.Request.URL.Path != "/" {
				t.Fatalf("landed on %s with %d", resp.Request.URL, resp.StatusCode)
			}
			got := b.must("GET", "/api/session", nil)
			if user, _ := got["user"].(map[string]any); user["role"] != tc.role || got["oidc"] != true {
				t.Errorf("session = %v", got)
			}
		})
	}
}

func TestSingleSignOnRefusals(t *testing.T) {
	s := newSite(t)
	idp := provider(t, map[string]any{"preferred_username": "mallory", "groups": []string{"staff"}})
	s.server.OIDC = &OIDC{Issuer: idp.URL, ClientID: "circadian", ClientSecret: "s3cret", AdminGroup: "lab-admins"}
	b := s.browser()
	resp, err := b.client.Get(s.url + "/auth/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "not in a group") {
		t.Errorf("outsider = %d %s", resp.StatusCode, body)
	}
	resp, err = b.client.Get(s.url + "/auth/oidc/callback?state=forged&code=the-code")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("forged state = %d", resp.StatusCode)
	}
	if got := b.must("GET", "/api/session", nil); got["user"] != nil {
		t.Errorf("session = %v", got)
	}
	s.server.OIDC = nil
	if resp, _ := http.Get(s.url + "/auth/oidc/login"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("sign-on while off = %d", resp.StatusCode)
	}
}

func TestPowerAndDiscovery(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	viewer := s.as(admin, "vera", Viewer)
	s.server.Power = func(_ context.Context, m *model.Model) power.Report {
		return power.Report{Nodes: map[string]power.Draw{"nas": {Watts: m.Nodes["nas"].Watts, Source: power.Modelled}}}
	}
	var scanned string
	s.server.Scan = func(_ context.Context, network string, _ *model.Model) ([]discover.Candidate, error) {
		scanned = network
		if network == "bad" {
			return nil, errors.New("not a network")
		}
		return []discover.Candidate{{Address: "192.0.2.50", Kind: "linux", As: "node"}}, nil
	}

	got := viewer.must("GET", "/api/power", nil)
	if nas := got["nodes"].(map[string]any)["nas"].(map[string]any); nas["watts"] != 65.0 || nas["source"] != "modelled" {
		t.Errorf("power = %v", got)
	}
	if code, _, _ := viewer.do("POST", "/api/discover", map[string]string{"network": "192.0.2.0/24"}); code != http.StatusForbidden || scanned != "" {
		t.Errorf("viewer scan = %d, scanned %q", code, scanned)
	}
	got = admin.must("POST", "/api/discover", map[string]string{"network": "192.0.2.0/24"})
	if list := got["candidates"].([]any); len(list) != 1 || list[0].(map[string]any)["address"] != "192.0.2.50" || scanned != "192.0.2.0/24" {
		t.Errorf("discover = %v", got)
	}
	if code, _, _ := admin.do("POST", "/api/discover", map[string]string{"network": "bad"}); code != http.StatusBadRequest {
		t.Errorf("bad network = %d", code)
	}
	if e := s.server.Auth.AuditLog(2)[1]; e.Action != "discover" || e.Detail != "192.0.2.0/24" {
		t.Errorf("audit = %+v", e)
	}
}

func TestAdoptionIsForAdminsAndIsAudited(t *testing.T) {
	s := newSite(t)
	admin := s.admin()
	s.server.Adopt = func(_ context.Context, address, code string) (map[string]any, string, error) {
		if code != "RIGHT" {
			return nil, "", errors.New("that is not the pairing code")
		}
		return map[string]any{"address": address}, "tower", nil
	}
	got := admin.must("POST", "/api/adopt", map[string]string{"address": "192.0.2.50", "code": "RIGHT"})
	if got["key"] != "tower" || got["suggest"].(map[string]any)["address"] != "192.0.2.50" {
		t.Errorf("adopt = %v", got)
	}
	if code, _, _ := admin.do("POST", "/api/adopt", map[string]string{"address": "192.0.2.50", "code": "WRONG"}); code != http.StatusBadGateway {
		t.Errorf("wrong code = %d", code)
	}
	if code, _, _ := admin.do("POST", "/api/adopt", map[string]string{"address": "192.0.2.50"}); code != http.StatusBadRequest {
		t.Errorf("no code = %d", code)
	}
	log := s.server.Auth.AuditLog(3)
	if log[0].Action != "adopt.refused" || log[1].Action != "adopt" || log[1].Detail != "192.0.2.50" {
		t.Errorf("audit = %+v", log)
	}
}

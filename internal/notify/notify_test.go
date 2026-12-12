package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/model"
	"circadian/internal/notify"
)

type recorder struct {
	mu       sync.Mutex
	requests []string
	bodies   []string
}

func (r *recorder) server(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.requests = append(r.requests, req.Method+" "+req.URL.Path)
		r.bodies = append(r.bodies, string(body))
		r.mu.Unlock()
		if handler != nil {
			handler(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestEventText(t *testing.T) {
	cases := []struct {
		event notify.Event
		want  string
	}{
		{notify.Event{Kind: "shutdown", Phase: notify.Start, Reason: "ups-servers on battery"}, "circadian: shutdown started (ups-servers on battery)"},
		{notify.Event{Kind: "restore", Phase: notify.End, OK: true}, "circadian: restore finished"},
		{notify.Event{Kind: "shutdown", Phase: notify.End, Drill: true, Summary: "core: failed"}, "circadian: drill shutdown FAILED\ncore: failed"},
	}
	for _, tc := range cases {
		if got := tc.event.Text(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestSlack(t *testing.T) {
	var rec recorder
	url := rec.server(t, nil)
	e := notify.Event{Kind: "shutdown", Phase: notify.Start, Reason: "test"}
	if err := (notify.Slack{}).Notify(context.Background(), map[string]any{"webhook": url + "/hook"}, e); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.requests, []string{"POST /hook"}) || rec.bodies[0] != `{"text":"circadian: shutdown started (test)"}` {
		t.Errorf("requests = %q bodies = %q", rec.requests, rec.bodies)
	}
	if err := (notify.Slack{}).Notify(context.Background(), map[string]any{}, e); err == nil {
		t.Error("a missing webhook was accepted")
	}
}

func TestHealthchecks(t *testing.T) {
	cases := []struct {
		event notify.Event
		want  string
	}{
		{notify.Event{Phase: notify.Start}, "GET /ping/abc/start"},
		{notify.Event{Phase: notify.End, OK: true}, "GET /ping/abc"},
		{notify.Event{Phase: notify.End}, "GET /ping/abc/fail"},
	}
	for _, tc := range cases {
		var rec recorder
		url := rec.server(t, nil)
		if err := (notify.Healthchecks{}).Notify(context.Background(), map[string]any{"url": url + "/ping/abc/"}, tc.event); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(rec.requests, []string{tc.want}) {
			t.Errorf("requests = %q, want %q", rec.requests, tc.want)
		}
	}
}

func TestAlertmanagerSilencesOnShutdownStart(t *testing.T) {
	var rec recorder
	url := rec.server(t, nil)
	opts := map[string]any{"url": url, "matchers": []any{"job=node", "instance=~192\\.0\\.2\\..*"}, "duration_min": 30}
	e := notify.Event{Kind: "shutdown", Phase: notify.Start, Reason: "test"}
	if err := (notify.Alertmanager{}).Notify(context.Background(), opts, e); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.requests, []string{"POST /api/v2/silences"}) {
		t.Fatalf("requests = %q", rec.requests)
	}
	var body struct {
		Matchers []struct {
			Name, Value string
			IsRegex     bool
			IsEqual     bool
		}
		StartsAt, EndsAt time.Time
		CreatedBy        string
		Comment          string
	}
	if err := json.Unmarshal([]byte(rec.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Matchers) != 2 || body.Matchers[0].Name != "job" || body.Matchers[0].IsRegex ||
		body.Matchers[1].Value != `192\.0\.2\..*` || !body.Matchers[1].IsRegex || !body.Matchers[1].IsEqual {
		t.Errorf("matchers = %+v", body.Matchers)
	}
	if got := body.EndsAt.Sub(body.StartsAt); got != 30*time.Minute {
		t.Errorf("silence lasts %s", got)
	}
	if body.CreatedBy != "circadian" || !strings.Contains(body.Comment, "shutdown started (test)") {
		t.Errorf("createdBy = %q comment = %q", body.CreatedBy, body.Comment)
	}
}

func TestAlertmanagerSilencesEverythingByDefault(t *testing.T) {
	var rec recorder
	url := rec.server(t, nil)
	e := notify.Event{Kind: "shutdown", Phase: notify.Start}
	if err := (notify.Alertmanager{}).Notify(context.Background(), map[string]any{"url": url}, e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.bodies[0], `"name":"alertname"`) || !strings.Contains(rec.bodies[0], `"value":".+"`) {
		t.Errorf("body = %s", rec.bodies[0])
	}
}

func TestAlertmanagerExpiresOnlyItsOwnSilencesAfterAGoodRestore(t *testing.T) {
	const silences = `[
		{"id":"mine","createdBy":"circadian","status":{"state":"active"}},
		{"id":"old","createdBy":"circadian","status":{"state":"expired"}},
		{"id":"theirs","createdBy":"someone","status":{"state":"active"}},
		{"id":"queued","createdBy":"circadian","status":{"state":"pending"}}]`
	var rec recorder
	url := rec.server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(silences))
		}
	})
	e := notify.Event{Kind: "restore", Phase: notify.End, OK: true}
	if err := (notify.Alertmanager{}).Notify(context.Background(), map[string]any{"url": url}, e); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /api/v2/silences", "DELETE /api/v2/silence/mine", "DELETE /api/v2/silence/queued"}
	if !reflect.DeepEqual(rec.requests, want) {
		t.Errorf("requests = %q, want %q", rec.requests, want)
	}
}

func TestAlertmanagerDoesNothingAtOtherTimes(t *testing.T) {
	events := []notify.Event{
		{Kind: "shutdown", Phase: notify.End, OK: true},
		{Kind: "restore", Phase: notify.Start},
		{Kind: "restore", Phase: notify.End, OK: false},
	}
	for _, e := range events {
		var rec recorder
		url := rec.server(t, nil)
		if err := (notify.Alertmanager{}).Notify(context.Background(), map[string]any{"url": url}, e); err != nil {
			t.Fatal(err)
		}
		if len(rec.requests) != 0 {
			t.Errorf("%+v: requests = %q", e, rec.requests)
		}
	}
}

func TestAlertmanagerOptionErrors(t *testing.T) {
	e := notify.Event{Kind: "shutdown", Phase: notify.Start}
	for _, opts := range []map[string]any{
		{},
		{"url": "http://192.0.2.4:9093", "matchers": []any{"no-equals"}},
		{"url": "http://192.0.2.4:9093", "matchers": "job=node"},
		{"url": "http://192.0.2.4:9093", "duration_min": -5},
	} {
		if err := (notify.Alertmanager{}).Notify(context.Background(), opts, e); err == nil {
			t.Errorf("%v accepted", opts)
		}
	}
}

func TestSendReachesEveryTargetAndHidesSecrets(t *testing.T) {
	var good, bad recorder
	goodURL := good.server(t, nil)
	badURL := bad.server(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) })
	t.Setenv("CIRCADIAN_TEST_HOOK", badURL+"/services/T000/secret-token")

	targets := []model.Adapter{
		{Adapter: "healthchecks", Options: map[string]any{"url": goodURL + "/ping"}},
		{Adapter: "slack", Options: map[string]any{"webhook": "env://CIRCADIAN_TEST_HOOK"}},
		{Adapter: "pager", Options: map[string]any{}},
		{Adapter: "slack", Options: map[string]any{"webhook": "env://CIRCADIAN_TEST_UNSET"}},
	}
	errs := notify.Send(context.Background(), targets, notify.Notifiers(), notify.Event{Kind: "shutdown", Phase: notify.Start})

	if !reflect.DeepEqual(good.requests, []string{"GET /ping/start"}) || len(bad.requests) != 1 {
		t.Errorf("good = %q bad = %q", good.requests, bad.requests)
	}
	if len(errs) != 3 {
		t.Fatalf("errs = %v", errs)
	}
	all := errs[0].Error() + errs[1].Error() + errs[2].Error()
	for _, want := range []string{"notify pager: adapter is not available", "CIRCADIAN_TEST_UNSET", "403 Forbidden", "***"} {
		if !strings.Contains(all, want) {
			t.Errorf("errors %q do not contain %q", all, want)
		}
	}
	if strings.Contains(all, "secret-token") {
		t.Errorf("errors leak the webhook: %q", all)
	}
}

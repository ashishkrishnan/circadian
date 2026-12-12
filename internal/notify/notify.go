// Package notify tells people and monitoring systems about runs.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"circadian/internal/model"
	"circadian/internal/secret"
)

// Phases of a run that are notified.
const (
	Start = "start"
	End   = "end"
)

// Event is the start or the end of a run. Kind is shutdown or restore. OK
// and Summary are set at the end.
type Event struct {
	Run     string
	Kind    string
	Phase   string
	Drill   bool
	OK      bool
	Reason  string
	Summary string
}

// Text renders the event as a short message.
func (e Event) Text() string {
	what := e.Kind
	if e.Drill {
		what = "drill " + what
	}
	var b strings.Builder
	switch {
	case e.Phase == Start:
		b.WriteString("circadian: " + what + " started")
	case e.OK:
		b.WriteString("circadian: " + what + " finished")
	default:
		b.WriteString("circadian: " + what + " FAILED")
	}
	if e.Reason != "" {
		b.WriteString(" (" + e.Reason + ")")
	}
	if e.Summary != "" {
		b.WriteString("\n" + e.Summary)
	}
	return b.String()
}

// Notifier delivers an event to one target, configured by the options of
// its entry under notify in the model.
type Notifier interface {
	Notify(ctx context.Context, opts map[string]any, e Event) error
}

// Notifiers returns the built-in notifiers by adapter name.
func Notifiers() map[string]Notifier {
	return map[string]Notifier{
		"slack":        Slack{},
		"alertmanager": Alertmanager{},
		"healthchecks": Healthchecks{},
	}
}

// Send delivers the event to every target at once, giving each ten
// seconds. It returns one error per target that failed, with secrets
// removed.
func Send(ctx context.Context, targets []model.Adapter, notifiers map[string]Notifier, e Event) []error {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		scrub secret.Scrubber
		errs  []error
	)
	fail := func(name string, err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, fmt.Errorf("notify %s: %s", name, scrub.Scrub(err.Error())))
	}
	for _, target := range targets {
		n, ok := notifiers[target.Adapter]
		if !ok {
			fail(target.Adapter, errors.New("adapter is not available"))
			continue
		}
		opts, err := scrub.Resolve(target.Options)
		if err != nil {
			fail(target.Adapter, err)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := n.Notify(ctx, opts, e); err != nil {
				fail(target.Adapter, err)
			}
		}()
	}
	wg.Wait()
	sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
	return errs
}

// Slack posts the event text to an incoming webhook.
//
// Options:
//
//	webhook  required; use an env:// or file:// reference
type Slack struct{}

// Notify implements Notifier.
func (Slack) Notify(ctx context.Context, opts map[string]any, e Event) error {
	webhook, _ := opts["webhook"].(string)
	if webhook == "" {
		return errors.New("webhook is required")
	}
	_, err := do(ctx, http.MethodPost, webhook, map[string]string{"text": e.Text()})
	return err
}

// Healthchecks pings a dead-man's-switch URL: /start when a run starts,
// the URL itself when it ends well, /fail when it does not.
//
// Options:
//
//	url  required; the check's ping URL
type Healthchecks struct{}

// Notify implements Notifier.
func (Healthchecks) Notify(ctx context.Context, opts map[string]any, e Event) error {
	url, _ := opts["url"].(string)
	if url == "" {
		return errors.New("url is required")
	}
	url = strings.TrimRight(url, "/")
	switch {
	case e.Phase == Start:
		url += "/start"
	case !e.OK:
		url += "/fail"
	}
	_, err := do(ctx, http.MethodGet, url, nil)
	return err
}

// Alertmanager silences alerts while the lab is down. It creates a silence
// when a shutdown starts and expires its silences when a restore ends well.
//
// Options:
//
//	url           required; the Alertmanager base URL
//	matchers      alerts to silence, as name=value or name=~regex; by
//	              default every alert
//	duration_min  how long the silence lasts if no restore clears it (120)
type Alertmanager struct{}

const createdBy = "circadian"

// Notify implements Notifier.
func (Alertmanager) Notify(ctx context.Context, opts map[string]any, e Event) error {
	base, _ := opts["url"].(string)
	if base == "" {
		return errors.New("url is required")
	}
	base = strings.TrimRight(base, "/")
	switch {
	case e.Kind == "shutdown" && e.Phase == Start:
		return silence(ctx, base, opts, e)
	case e.Kind == "restore" && e.Phase == End && e.OK:
		return expire(ctx, base)
	}
	return nil
}

func silence(ctx context.Context, base string, opts map[string]any, e Event) error {
	matchers, err := matchers(opts["matchers"])
	if err != nil {
		return err
	}
	minutes := 120.0
	if v, ok := opts["duration_min"]; ok {
		if _, err := fmt.Sscan(fmt.Sprint(v), &minutes); err != nil || minutes <= 0 {
			return fmt.Errorf("duration_min must be a positive number, got %v", v)
		}
	}
	now := time.Now().UTC()
	body := map[string]any{
		"matchers":  matchers,
		"startsAt":  now.Format(time.RFC3339),
		"endsAt":    now.Add(time.Duration(minutes * float64(time.Minute))).Format(time.RFC3339),
		"createdBy": createdBy,
		"comment":   e.Text(),
	}
	_, err = do(ctx, http.MethodPost, base+"/api/v2/silences", body)
	return err
}

func matchers(v any) ([]map[string]any, error) {
	if v == nil {
		return []map[string]any{{"name": "alertname", "value": ".+", "isRegex": true, "isEqual": true}}, nil
	}
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return nil, errors.New("matchers must be a non-empty list")
	}
	var out []map[string]any
	for _, item := range items {
		s, _ := item.(string)
		name, value, found := strings.Cut(s, "=")
		if !found || name == "" {
			return nil, fmt.Errorf("matcher %v must look like name=value or name=~regex", item)
		}
		isRegex := strings.HasPrefix(value, "~")
		out = append(out, map[string]any{
			"name": name, "value": strings.TrimPrefix(value, "~"), "isRegex": isRegex, "isEqual": true,
		})
	}
	return out, nil
}

func expire(ctx context.Context, base string) error {
	data, err := do(ctx, http.MethodGet, base+"/api/v2/silences", nil)
	if err != nil {
		return err
	}
	var silences []struct {
		ID        string `json:"id"`
		CreatedBy string `json:"createdBy"`
		Status    struct {
			State string `json:"state"`
		} `json:"status"`
	}
	if err := json.Unmarshal(data, &silences); err != nil {
		return fmt.Errorf("list silences: %w", err)
	}
	var errs []error
	for _, s := range silences {
		if s.CreatedBy != createdBy || s.Status.State == "expired" {
			continue
		}
		if _, err := do(ctx, http.MethodDelete, base+"/api/v2/silence/"+s.ID, nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func do(ctx context.Context, method, url string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		text := strings.TrimSpace(string(data))
		if len(text) > 200 {
			text = text[:200]
		}
		return nil, fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, text)
	}
	return data, nil
}

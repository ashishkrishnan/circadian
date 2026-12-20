// Package power reports what the nodes draw and what that costs.
package power

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"circadian/internal/model"
)

// Sources of a figure.
const (
	Measured = "measured"
	Modelled = "modelled"
	Unknown  = "unknown"
)

// Draw is the power of a node or of a group of nodes. KWhDay is the
// energy of the last 24 hours when measured, and of a day at the modelled
// figure otherwise. CostDay is zero when the model has no price.
type Draw struct {
	Watts   float64 `json:"watts"`
	Source  string  `json:"source"`
	KWhDay  float64 `json:"kwh_day"`
	CostDay float64 `json:"cost_day"`
	Error   string  `json:"error,omitempty"`
}

// Report is the draw of every node, of every power group, and in total.
// A group or total is measured only if every node counted in it is.
type Report struct {
	Nodes    map[string]Draw `json:"nodes"`
	Groups   map[string]Draw `json:"groups"`
	Total    Draw            `json:"total"`
	Currency string          `json:"currency,omitempty"`
	Price    float64         `json:"price_per_kwh,omitempty"`
}

// Reporter builds reports. Client may be nil. Plug reads the power of a
// metering smart plug; with it, a node woken through such a plug is
// measured there when Prometheus has no figure for it.
type Reporter struct {
	Client *http.Client
	Plug   func(ctx context.Context, name string, dev model.Adapter) (float64, error)
}

// Report asks Prometheus for the nodes that have a query and uses the
// modelled watts for the rest.
func (r Reporter) Report(ctx context.Context, m *model.Model) Report {
	rep := Report{Nodes: map[string]Draw{}, Groups: map[string]Draw{}}
	base := ""
	if m.Observe != nil {
		base, rep.Price, rep.Currency = m.Observe.Prometheus, m.Observe.PricePerKWh, m.Observe.Currency
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, node := range m.Nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := r.node(ctx, base, node)
			if d.Source != Measured {
				if watts, ok := r.plug(ctx, m, node); ok {
					d = Draw{Watts: watts, Source: Measured, KWhDay: watts * 24 / 1000}
				}
			}
			d.CostDay = d.KWhDay * rep.Price
			mu.Lock()
			rep.Nodes[name] = d
			mu.Unlock()
		}()
	}
	wg.Wait()

	add := func(sum Draw, d Draw, first bool) Draw {
		if d.Source == Unknown {
			if first {
				sum.Source = Unknown
			}
			return sum
		}
		sum.Watts += d.Watts
		sum.KWhDay += d.KWhDay
		sum.CostDay += d.CostDay
		if first || sum.Source == Unknown || d.Source == Modelled {
			sum.Source = d.Source
		}
		return sum
	}
	seen := map[string]bool{}
	first := true
	for name, d := range rep.Nodes {
		group := m.Nodes[name].PowerGroup
		rep.Groups[group] = add(rep.Groups[group], d, !seen[group])
		seen[group] = true
		rep.Total = add(rep.Total, d, first)
		first = false
	}
	if len(rep.Nodes) == 0 {
		rep.Total.Source = Unknown
	}
	delete(rep.Groups, "")
	return rep
}

func (r Reporter) plug(ctx context.Context, m *model.Model, node model.Node) (float64, bool) {
	if r.Plug == nil {
		return 0, false
	}
	for _, w := range node.Wake {
		name, _ := w.Options["device"].(string)
		dev, ok := m.Devices[name]
		if w.Adapter != "smartplug" || !ok {
			continue
		}
		if metering, _ := dev.Options["metering"].(bool); !metering {
			continue
		}
		if watts, err := r.Plug(ctx, name, dev); err == nil {
			return watts, true
		}
	}
	return 0, false
}

func (r Reporter) node(ctx context.Context, base string, node model.Node) Draw {
	modelled := Draw{Source: Unknown}
	if node.Watts > 0 {
		modelled = Draw{Watts: node.Watts, Source: Modelled, KWhDay: node.Watts * 24 / 1000}
	}
	if node.WattsQuery == "" || base == "" {
		return modelled
	}
	now, err := r.query(ctx, base, node.WattsQuery)
	if err != nil {
		modelled.Error = err.Error()
		return modelled
	}
	d := Draw{Watts: now, Source: Measured, KWhDay: now * 24 / 1000}
	if avg, err := r.query(ctx, base, "avg_over_time(("+node.WattsQuery+")[24h:5m])"); err == nil {
		d.KWhDay = avg * 24 / 1000
	}
	return d
}

func (r Reporter) query(ctx context.Context, base, expr string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	target := strings.TrimRight(base, "/") + "/api/v1/query?" + url.Values{"query": {expr}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	client := r.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("prometheus: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, fmt.Errorf("prometheus answered %s with something that is not JSON", resp.Status)
	}
	if out.Status != "success" {
		return 0, fmt.Errorf("prometheus: %s", out.Error)
	}
	var sample []any
	switch out.Data.ResultType {
	case "scalar":
		_ = json.Unmarshal(out.Data.Result, &sample)
	case "vector":
		var series []struct {
			Value []any `json:"value"`
		}
		_ = json.Unmarshal(out.Data.Result, &series)
		switch len(series) {
		case 0:
			return 0, fmt.Errorf("the query returned no data")
		case 1:
			sample = series[0].Value
		default:
			return 0, fmt.Errorf("the query returned %d series; wrap it in sum()", len(series))
		}
	default:
		return 0, fmt.Errorf("the query returned a %s, not a number", out.Data.ResultType)
	}
	if len(sample) != 2 {
		return 0, fmt.Errorf("the query returned no value")
	}
	text, _ := sample[1].(string)
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("the query returned %q, not a number", text)
	}
	return v, nil
}

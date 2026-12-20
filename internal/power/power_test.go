package power

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"circadian/internal/model"
)

func prometheus(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		vector := func(values ...string) {
			var series []string
			for _, v := range values {
				series = append(series, fmt.Sprintf(`{"metric":{},"value":[1767268800,%q]}`, v))
			}
			_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(series, ","))
		}
		switch {
		case r.URL.Path != "/api/v1/query":
			http.NotFound(w, r)
		case q == "gpu_watts":
			vector("200")
		case q == "avg_over_time((gpu_watts)[24h:5m])":
			vector("100")
		case q == "no_history":
			vector("50")
		case q == "two_series":
			vector("1", "2")
		case q == "nothing":
			vector()
		case q == "broken(":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","error":"parse error"}`))
		default:
			vector()
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestReport(t *testing.T) {
	m := &model.Model{
		Observe: &model.Observe{Prometheus: prometheus(t), PricePerKWh: 0.25, Currency: "GBP"},
		Nodes: map[string]model.Node{
			"gpu":     {PowerGroup: "servers", Watts: 300, WattsQuery: "gpu_watts"},
			"fresh":   {PowerGroup: "servers", WattsQuery: "no_history"},
			"nas":     {PowerGroup: "storage", Watts: 60},
			"split":   {PowerGroup: "storage", Watts: 40, WattsQuery: "two_series"},
			"silent":  {PowerGroup: "storage", WattsQuery: "nothing"},
			"typo":    {PowerGroup: "edge", Watts: 10, WattsQuery: "broken("},
			"mystery": {PowerGroup: "edge"},
			"loose":   {Watts: 5},
		},
	}
	rep := Reporter{}.Report(context.Background(), m)

	cases := map[string]struct {
		watts, kwh, cost float64
		source, err      string
	}{
		"gpu":     {200, 2.4, 0.6, Measured, ""},
		"fresh":   {50, 1.2, 0.3, Measured, ""},
		"nas":     {60, 1.44, 0.36, Modelled, ""},
		"split":   {40, 0.96, 0.24, Modelled, "2 series"},
		"silent":  {0, 0, 0, Unknown, "no data"},
		"typo":    {10, 0.24, 0.06, Modelled, "parse error"},
		"mystery": {0, 0, 0, Unknown, ""},
		"loose":   {5, 0.12, 0.03, Modelled, ""},
	}
	for name, want := range cases {
		got := rep.Nodes[name]
		if !near(got.Watts, want.watts) || !near(got.KWhDay, want.kwh) || !near(got.CostDay, want.cost) || got.Source != want.source ||
			!strings.Contains(got.Error, want.err) || (want.err == "" && got.Error != "") {
			t.Errorf("%s = %+v", name, got)
		}
	}
	groups := map[string]struct {
		watts  float64
		source string
	}{"servers": {250, Measured}, "storage": {100, Modelled}, "edge": {10, Modelled}}
	for name, want := range groups {
		if got := rep.Groups[name]; !near(got.Watts, want.watts) || got.Source != want.source {
			t.Errorf("group %s = %+v", name, got)
		}
	}
	if len(rep.Groups) != 3 {
		t.Errorf("groups = %v", rep.Groups)
	}
	if !near(rep.Total.Watts, 365) || !near(rep.Total.KWhDay, 6.36) || !near(rep.Total.CostDay, 1.59) || rep.Total.Source != Modelled {
		t.Errorf("total = %+v", rep.Total)
	}
	if rep.Currency != "GBP" || rep.Price != 0.25 {
		t.Errorf("price = %v %s", rep.Price, rep.Currency)
	}
}

func TestReportWithoutPrometheus(t *testing.T) {
	m := &model.Model{Nodes: map[string]model.Node{"a": {Watts: 100, WattsQuery: "ignored"}}}
	rep := Reporter{}.Report(context.Background(), m)
	if got := rep.Nodes["a"]; got.Source != Modelled || got.Watts != 100 || got.CostDay != 0 || got.Error != "" {
		t.Errorf("a = %+v", got)
	}
	if rep := (Reporter{}).Report(context.Background(), &model.Model{}); rep.Total.Source != Unknown {
		t.Errorf("empty total = %+v", rep.Total)
	}
}

func TestAMeteringPlugMeasuresItsNode(t *testing.T) {
	plugged := model.Node{Watts: 300, Wake: []model.Adapter{
		{Adapter: "autopoweron"},
		{Adapter: "smartplug", Options: map[string]any{"device": "plug-a"}},
	}}
	m := &model.Model{
		Nodes: map[string]model.Node{
			"metered":   plugged,
			"unmetered": {Watts: 50, Wake: []model.Adapter{{Adapter: "smartplug", Options: map[string]any{"device": "plug-b"}}}},
			"offline":   {Watts: 20, Wake: []model.Adapter{{Adapter: "smartplug", Options: map[string]any{"device": "plug-c"}}}},
		},
		Devices: map[string]model.Adapter{
			"plug-a": {Adapter: "tasmota", Options: map[string]any{"metering": true}},
			"plug-b": {Adapter: "tasmota"},
			"plug-c": {Adapter: "shelly", Options: map[string]any{"metering": true}},
		},
	}
	r := Reporter{Plug: func(_ context.Context, name string, _ model.Adapter) (float64, error) {
		if name == "plug-c" {
			return 0, errors.New("unreachable")
		}
		return 180, nil
	}}
	rep := r.Report(context.Background(), m)
	if got := rep.Nodes["metered"]; got.Source != Measured || got.Watts != 180 || !near(got.KWhDay, 4.32) {
		t.Errorf("metered = %+v", got)
	}
	for _, name := range []string{"unmetered", "offline"} {
		if got := rep.Nodes[name]; got.Source != Modelled {
			t.Errorf("%s = %+v", name, got)
		}
	}
}

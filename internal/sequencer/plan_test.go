package sequencer

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"circadian/internal/model"
)

func exampleModel(t *testing.T) *model.Model {
	t.Helper()
	m, problems, err := model.LoadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil || m == nil {
		t.Fatalf("err=%v problems=%v", err, problems)
	}
	return m
}

func TestBuild(t *testing.T) {
	cases := []struct {
		name string
		kind Kind
		opts BuildOptions
		want Plan
	}{
		{"shutdown", Shutdown, BuildOptions{}, Plan{
			Kind:      Shutdown,
			Tiers:     [][]string{{"gpu-box", "apps-box"}, {"core"}, {"nas"}},
			CutGroups: []string{"ups-servers"},
		}},
		{"restore from depends_on", Restore, BuildOptions{}, Plan{
			Kind:   Restore,
			Tiers:  [][]string{{"nas"}, {"core"}, {"apps-box", "gpu-box"}},
			Settle: 120 * time.Second,
		}},
		{"drill has no outlet cut", Shutdown, BuildOptions{Drill: true}, Plan{
			Kind:  Shutdown,
			Tiers: [][]string{{"gpu-box", "apps-box"}, {"core"}, {"nas"}},
			Drill: true,
		}},
		{"only a leaf node", Shutdown, BuildOptions{Only: []string{"gpu-box"}, Drill: true}, Plan{
			Kind:  Shutdown,
			Tiers: [][]string{{"gpu-box"}},
			Drill: true,
		}},
		{"only a node and its dependents", Shutdown, BuildOptions{Only: []string{"core", "gpu-box", "apps-box"}}, Plan{
			Kind:      Shutdown,
			Tiers:     [][]string{{"gpu-box", "apps-box"}, {"core"}},
			CutGroups: []string{"ups-servers"},
		}},
		{"drill restore does not settle", Restore, BuildOptions{Drill: true}, Plan{
			Kind:  Restore,
			Tiers: [][]string{{"nas"}, {"core"}, {"apps-box", "gpu-box"}},
			Drill: true,
		}},
		{"restore only one node", Restore, BuildOptions{Only: []string{"core"}}, Plan{
			Kind:   Restore,
			Tiers:  [][]string{{"core"}},
			Settle: 120 * time.Second,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Build(exampleModel(t), tc.kind, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestBuildExplicitRestoreTiers(t *testing.T) {
	m := exampleModel(t)
	m.Sequence.Restore.Order = model.RestoreOrder{Tiers: [][]string{{"nas"}, {"core"}, {"gpu-box"}, {"apps-box"}}}
	got, err := Build(m, Restore, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"nas"}, {"core"}, {"gpu-box"}, {"apps-box"}}; !reflect.DeepEqual(got.Tiers, want) {
		t.Errorf("tiers = %v, want %v", got.Tiers, want)
	}
}

func TestBuildNoCutWhenTheModelDoesNotAskForOne(t *testing.T) {
	m := exampleModel(t)
	m.Sequence.Shutdown.Then = "nothing"
	got, err := Build(m, Shutdown, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CutGroups) != 0 {
		t.Errorf("cut groups = %v", got.CutGroups)
	}
}

func TestBuildErrors(t *testing.T) {
	cases := []struct {
		name     string
		kind     Kind
		only     []string
		contains string
	}{
		{"unknown node", Shutdown, []string{"ghost"}, `"ghost"`},
		{"dependency without its dependents", Shutdown, []string{"nas"}, "core depends on nas"},
		{"unknown kind", Kind("sideways"), nil, "sideways"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(exampleModel(t), tc.kind, BuildOptions{Only: tc.only})
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v, want it to contain %q", err, tc.contains)
			}
		})
	}
}

// Package model defines circadian.yml: the power groups, nodes, devices and
// sequence of one lab. Everything lab-specific is data in this model.
package model

import (
	"fmt"

	"github.com/goccy/go-yaml"
)

// Adapter names an adapter and carries its options. The options are checked
// by the adapter, not by the model.
type Adapter struct {
	Adapter string
	Options map[string]any
}

// UnmarshalYAML reads the adapter name and keeps every other key as an option.
func (a *Adapter) UnmarshalYAML(data []byte) error {
	var fields map[string]any
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return err
	}
	name, _ := fields["adapter"].(string)
	delete(fields, "adapter")
	a.Adapter, a.Options = name, fields
	return nil
}

// MarshalYAML writes the adapter name alongside its options.
func (a Adapter) MarshalYAML() (any, error) {
	fields := map[string]any{"adapter": a.Adapter}
	for k, v := range a.Options {
		fields[k] = v
	}
	return fields, nil
}

// PowerGroup is one source of power: a UPS, a smart PDU, a mains circuit.
type PowerGroup struct {
	Sense         *Adapter `yaml:"sense,omitempty"`
	CanCutOutlets bool     `yaml:"can_cut_outlets,omitempty"`
}

// Node is a machine the sequence shuts down and wakes.
type Node struct {
	Address    string           `yaml:"address"`
	PowerGroup string           `yaml:"power_group,omitempty"`
	Shutdown   *Adapter         `yaml:"shutdown,omitempty"`
	Wake       []Adapter        `yaml:"wake,omitempty"`
	Ready      []map[string]any `yaml:"ready,omitempty"`
	DependsOn  []string         `yaml:"depends_on,omitempty"`
	Watts      float64          `yaml:"watts,omitempty"`
	WattsQuery string           `yaml:"watts_query,omitempty"`
}

// Trigger starts the shutdown sequence from a power-group event.
type Trigger struct {
	Group    string  `yaml:"group"`
	Event    string  `yaml:"event"`
	GraceMin float64 `yaml:"grace_min,omitempty"`
}

// Shutdown is the shutdown half of the sequence. Tiers run in order; nodes
// inside a tier run in parallel.
type Shutdown struct {
	Trigger *Trigger   `yaml:"trigger,omitempty"`
	Order   [][]string `yaml:"order"`
	Then    string     `yaml:"then,omitempty"`
}

// RestoreOrder is either derived from depends_on or given as explicit tiers.
type RestoreOrder struct {
	FromDependsOn bool
	Tiers         [][]string
}

// FromDependsOnKeyword is the value of sequence.restore.order that asks for
// the order to be derived from depends_on.
const FromDependsOnKeyword = "from_depends_on"

// UnmarshalYAML accepts the keyword or a list of tiers.
func (o *RestoreOrder) UnmarshalYAML(data []byte) error {
	var keyword string
	if err := yaml.Unmarshal(data, &keyword); err == nil {
		if keyword != FromDependsOnKeyword {
			return fmt.Errorf("restore order must be %q or a list of tiers", FromDependsOnKeyword)
		}
		o.FromDependsOn = true
		return nil
	}
	return yaml.Unmarshal(data, &o.Tiers)
}

// MarshalYAML writes the keyword or the tiers.
func (o RestoreOrder) MarshalYAML() (any, error) {
	if o.FromDependsOn {
		return FromDependsOnKeyword, nil
	}
	return o.Tiers, nil
}

// Restore is the restore half of the sequence.
type Restore struct {
	Order     RestoreOrder `yaml:"order"`
	SettleSec int          `yaml:"settle_sec,omitempty"`
}

// Sequence holds both halves.
type Sequence struct {
	Shutdown Shutdown `yaml:"shutdown"`
	Restore  Restore  `yaml:"restore"`
}

// Controller describes the machine circadian runs on. With SelfHalt, the
// controller powers itself off when its own power group runs low. With
// WakeEveryMin as well, it first sets its hardware clock to power it on
// that many minutes later, so a machine whose UPS never cut its output
// still comes back to look for mains.
type Controller struct {
	PowerGroup   string  `yaml:"power_group"`
	SelfHalt     bool    `yaml:"self_halt,omitempty"`
	WakeEveryMin float64 `yaml:"wake_every_min,omitempty"`
}

// Observe says where measured power comes from and what energy costs. A
// node's watts_query is a PromQL expression answered by Prometheus; a
// node's watts is the figure used when nothing is measured.
type Observe struct {
	Prometheus  string  `yaml:"prometheus,omitempty"`
	PricePerKWh float64 `yaml:"price_per_kwh,omitempty"`
	Currency    string  `yaml:"currency,omitempty"`
}

// Model is a whole circadian.yml.
type Model struct {
	PowerGroups map[string]PowerGroup `yaml:"power_groups"`
	Nodes       map[string]Node       `yaml:"nodes"`
	Devices     map[string]Adapter    `yaml:"devices,omitempty"`
	Controller  *Controller           `yaml:"controller,omitempty"`
	Sequence    Sequence              `yaml:"sequence"`
	Notify      []Adapter             `yaml:"notify,omitempty"`
	Observe     *Observe              `yaml:"observe,omitempty"`
}

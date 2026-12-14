package sense

import (
	"fmt"
	"sort"

	"circadian/internal/model"
	"circadian/internal/secret"
)

// Build makes the sensor of every power group that has one. Groups sensed
// by a timer are returned separately, since they are derived from another
// group's readings.
func Build(m *model.Model) (map[string]Sensor, map[string]*Timer, error) {
	sensors := map[string]Sensor{}
	timers := map[string]*Timer{}
	var scrub secret.Scrubber
	names := make([]string, 0, len(m.PowerGroups))
	for name := range m.PowerGroups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := m.PowerGroups[name].Sense
		if entry == nil {
			continue
		}
		opts, err := scrub.Resolve(entry.Options)
		if err != nil {
			return nil, nil, fmt.Errorf("power group %s: %w", name, err)
		}
		switch entry.Adapter {
		case "nut":
			sensors[name], err = NUTFromOptions(opts)
		case "mqtt":
			sensors[name], err = MQTTFromOptions(opts)
		case "timer":
			timers[name], err = TimerFromOptions(opts)
		default:
			err = fmt.Errorf("sense adapter %q is not available", entry.Adapter)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("power group %s: %s", name, scrub.Scrub(err.Error()))
		}
	}
	return sensors, timers, nil
}

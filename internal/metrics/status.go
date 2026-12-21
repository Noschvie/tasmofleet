package metrics

import (
	"strconv"

	"github.com/hellwand/tasmofleet/internal/fleetstatus"
)

// LocationSample is the status of one location.
type LocationSample struct {
	ID     int64
	Name   string
	Status fleetstatus.Group
}

var statusLevels = []fleetstatus.Level{fleetstatus.OK, fleetstatus.Warning, fleetstatus.Critical, fleetstatus.Unknown}

// SetStatus replaces the status series (#1624). A status is one series per level, 1 for the one that holds, so an alert
// names the level it fires on. perLocation adds the locations, which carry their names.
func (s *Standard) SetStatus(locs []LocationSample, perLocation bool) {
	for _, v := range []*Vec{s.Status, s.LocationStatus, s.LocationDevices} {
		v.Reset()
	}
	groups := make([]fleetstatus.Group, len(locs))
	for i, l := range locs {
		groups[i] = l.Status
		if !perLocation || l.Status.Production == 0 {
			continue // no production device: no verdict
		}
		id := strconv.FormatInt(l.ID, 10)
		count := map[fleetstatus.Level]int{
			fleetstatus.OK: l.Status.OK, fleetstatus.Warning: l.Status.Warning, fleetstatus.Critical: l.Status.Critical, fleetstatus.Unknown: l.Status.Unknown,
		}
		for _, lv := range statusLevels {
			s.LocationStatus.With(l.Name, id, lv.String()).Set(oneIf(l.Status.Level == lv))
			s.LocationDevices.With(l.Name, id, lv.String()).Set(float64(count[lv]))
		}
	}
	top := fleetstatus.Top(groups)
	for _, lv := range statusLevels {
		s.Status.With(lv.String()).Set(oneIf(top == lv))
	}
}

func oneIf(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

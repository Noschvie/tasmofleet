package web

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hellwand/tasmofleet/internal/fleetstatus"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

type fakeFleetStatus struct {
	locs []LocationStatus
	err  error
}

func (f fakeFleetStatus) Locations(context.Context, []model.Device, map[model.DeviceID]int) ([]LocationStatus, error) {
	return f.locs, f.err
}

// Why: the tile is read at a glance, so its word and tone must be the location's level, and the counters must say why.
func TestLocationTile(t *testing.T) {
	for _, tc := range []struct {
		name        string
		g           fleetstatus.Group
		tone        ui.Tone
		value, hint string
	}{
		{"ok", fleetstatus.Group{Level: fleetstatus.OK, Production: 14, OK: 14}, ui.ToneOK, "OK", "14 production devices"},
		{"critical says how many, then the rest", fleetstatus.Group{Level: fleetstatus.Critical, Production: 14, OK: 10, Critical: 1, Warning: 3, Other: 3, OtherOffline: 2},
			ui.ToneDanger, "Critical", "1 of 14 production devices offline · 3 devices with warnings · 2 development or lab offline"},
		{"warning", fleetstatus.Group{Level: fleetstatus.Warning, Production: 2, Warning: 1, Unknown: 1}, ui.ToneWarn, "Warning", "1 device with warnings · 1 unknown"},
		{"unknown", fleetstatus.Group{Level: fleetstatus.Unknown, Production: 1, Unknown: 1}, ui.ToneNeutral, "Unknown", "1 unknown"},
		{"no device has no verdict", fleetstatus.Group{}, ui.ToneNeutral, "–", "No devices"},
		{"lab only has no verdict", fleetstatus.Group{Other: 1, OtherOffline: 1}, ui.ToneNeutral, "–", "1 development or lab device · 1 development or lab offline"},
		{"ok with a lab device off", fleetstatus.Group{Level: fleetstatus.OK, Production: 1, OK: 1, Other: 1, OtherOffline: 1}, ui.ToneOK, "OK", "1 production device · 1 development or lab offline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := locationTile("/tf", LocationStatus{Location: model.Location{ID: 7, Name: "Cabin"}, Status: tc.g})
			want := ui.StatTileData{Tone: tc.tone, Label: "Cabin", Value: tc.value, Hint: tc.hint, Href: "/tf/devices?location=7"}
			if got != want {
				t.Errorf("tile = %+v, want %+v", got, want)
			}
		})
	}
}

// Why: with one location the tiles would repeat the row above them, and a status that cannot be read must not take the
// dashboard down with it.
func TestDashboardLocationTiles(t *testing.T) {
	home := LocationStatus{Location: model.Location{ID: 1, Name: "Home base"}}
	cabin := LocationStatus{Location: model.Location{ID: 7, Name: "Cabin"}, Status: fleetstatus.Group{Level: fleetstatus.Critical, Production: 1, Critical: 1}}
	for _, tc := range []struct {
		name string
		s    FleetStatus
		want bool

		simple bool
	}{
		{"two locations", fakeFleetStatus{locs: []LocationStatus{home, cabin}}, true, false},
		{"Simple mode leaves locations out", fakeFleetStatus{locs: []LocationStatus{home, cabin}}, false, true},
		{"one location", fakeFleetStatus{locs: []LocationStatus{home}}, false, false},
		{"not readable", fakeFleetStatus{err: errors.New("disk")}, false, false},
		{"no service", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupWith(t, func(d *Deps) { d.FleetStatus = tc.s; d.SimpleMode = func() bool { return tc.simple } })
			res, body := e.do(t, "GET", "/", "operator", nil)
			if res.StatusCode != 200 {
				t.Fatalf("status %d", res.StatusCode)
			}
			if got := strings.Contains(body, `href="/tf/devices?location=7"`) && strings.Contains(body, "dash-locs"); got != tc.want {
				t.Errorf("location tiles drawn: %v, want %v", got, tc.want)
			}
			// an offline device turns critical by time alone: an open page must ask again
			if got := strings.Contains(body, "sse:resync, every 60s"); got != tc.want {
				t.Errorf("the page reloads by time: %v, want %v", got, tc.want)
			}
		})
	}
}

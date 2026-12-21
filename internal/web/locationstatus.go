package web

import (
	"context"
	"fmt"
	"strings"

	"github.com/hellwand/tasmofleet/internal/fleetstatus"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// LocationStatus is a location with the rolled-up status of its devices (#1343).
type LocationStatus struct {
	Location model.Location
	Status   fleetstatus.Group
}

// FleetStatus judges the locations from what TasmoFleet knows; it never asks a device.
type FleetStatus interface {
	// Locations is every location with its status, in the order of the Locations page. deviations is how many values of
	// each device differ from the policy.
	Locations(ctx context.Context, devs []model.Device, deviations map[model.DeviceID]int) ([]LocationStatus, error)
}

// Deviations counts the values of each device that differ from a rule, as fleetFacts does for the dashboard: a value that
// was not read is no deviation.
func Deviations(rep PolicyReport) map[model.DeviceID]int {
	n := map[model.DeviceID]int{}
	for _, f := range rep.Findings {
		if !f.Unknown {
			n[f.DeviceID]++
		}
	}
	return n
}

// locationTiles are the dashboard's tiles, one per location. None while there is only one location: the tiles above
// describe the same devices then.
func (h *handler) locationTiles(ctx context.Context, base string, rows []deviceRow, f fleetFacts) []ui.StatTileData {
	if h.d.FleetStatus == nil || (h.d.Policy != nil && !f.HasPolicy) { // a failed report must not read as "no deviation"
		return nil
	}
	devs := make([]model.Device, len(rows))
	for i, r := range rows {
		devs[i] = r.Device
	}
	locs, err := h.d.FleetStatus.Locations(ctx, devs, f.Deviations)
	if err != nil { // not worth a failed dashboard
		h.log.WarnContext(ctx, "dashboard: location status", "err", err)
		return nil
	}
	if len(locs) < 2 {
		return nil
	}
	tiles := make([]ui.StatTileData, len(locs))
	for i, l := range locs {
		tiles[i] = locationTile(base, l)
	}
	return tiles
}

func locationTile(base string, l LocationStatus) ui.StatTileData {
	t := ui.StatTileData{Label: l.Location.Name, Hint: locationHint(l.Status), Href: locDevicesHref(base, l.Location.ID)}
	switch l.Status.Level {
	case fleetstatus.OK:
		t.Tone, t.Value = ui.ToneOK, "OK"
	case fleetstatus.Warning:
		t.Tone, t.Value = ui.ToneWarn, "Warning"
	case fleetstatus.Critical:
		t.Tone, t.Value = ui.ToneDanger, "Critical"
	case fleetstatus.Unknown:
		t.Tone, t.Value = ui.ToneNeutral, "Unknown"
	}
	if l.Status.Production == 0 { // nothing here counts: no verdict, not an unknown one
		t.Value = "–"
	}
	return t
}

// locationHint words the counters: "1 of 14 production devices offline · 3 devices with warnings · 2 development or lab offline".
func locationHint(g fleetstatus.Group) string {
	var w []string
	add := func(n int, format string, a ...any) {
		if n > 0 {
			w = append(w, fmt.Sprintf(format, a...))
		}
	}
	add(g.Critical, "%d of %d production %s offline", g.Critical, g.Production, noun(g.Production, "device", "devices"))
	add(g.Warning, "%d %s with warnings", g.Warning, noun(g.Warning, "device", "devices"))
	add(g.Unknown, "%d unknown", g.Unknown)
	switch {
	case g.Production+g.Other == 0:
		return "No devices"
	case g.Production == 0:
		add(g.Other, "%d development or lab %s", g.Other, noun(g.Other, "device", "devices"))
	case len(w) == 0:
		add(g.Production, "%d production %s", g.Production, noun(g.Production, "device", "devices"))
	}
	add(g.OtherOffline, "%d development or lab offline", g.OtherOffline)
	return strings.Join(w, " · ")
}

package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hellwand/tasmofleet/internal/fleetstatus"
)

// Why: alerts are written on these series. The level that holds is 1 and the others 0 (not missing, or an alert could
// not tell "fine" from "not exported"), and a location's name leaves the app only when the setting allows names.
func TestSetStatus(t *testing.T) {
	locs := []LocationSample{
		{ID: 1, Name: "Home base", Status: fleetstatus.Group{Level: fleetstatus.OK, Production: 2, OK: 2}},
		{ID: 7, Name: "Cabin", Status: fleetstatus.Group{Level: fleetstatus.Critical, Production: 3, Critical: 1, Warning: 2}},
		{ID: 9, Name: "Lab", Status: fleetstatus.Group{Other: 1}},
	}
	reg := NewRegistry()
	std := NewStandard(reg, "test", false)
	scrape := func() string {
		w := httptest.NewRecorder()
		reg.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
	std.SetStatus(locs, true)
	out := scrape()
	for _, want := range []string{
		`tasmofleet_status{status="critical"} 1`,
		`tasmofleet_status{status="ok"} 0`,
		`tasmofleet_location_status{id="7",location="Cabin",status="critical"} 1`,
		`tasmofleet_location_status{id="7",location="Cabin",status="warning"} 0`,
		`tasmofleet_location_status{id="1",location="Home base",status="ok"} 1`,
		`tasmofleet_location_devices{id="7",location="Cabin",status="warning"} 2`,
		`tasmofleet_location_devices{id="7",location="Cabin",status="unknown"} 0`,
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(out, "Lab") {
		t.Error("a location without a production device has no verdict to export")
	}

	std.SetStatus(locs[:1], false)
	out = scrape()
	if strings.Contains(out, "Cabin") || strings.Contains(out, "Home base") {
		t.Error("names are off (or the location is gone) and still exported")
	}
	if !strings.Contains(out, `tasmofleet_status{status="ok"} 1`) || !strings.Contains(out, `tasmofleet_status{status="critical"} 0`) {
		t.Errorf("the fleet status did not follow:\n%s", out)
	}
}

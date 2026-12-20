package web

import (
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/inventory"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/secretbox"
	"github.com/hellwand/tasmofleet/internal/store"
)

// The location (#1341) where a device is looked at: the list's column and filter, Device backups, the device header and
// the Edit page. The Locations page itself is locations_test.go.

var (
	locSelect = regexp.MustCompile(`(?s)<select name="location"[^>]*>(.*?)</select>`)
	locHeader = regexp.MustCompile(`(?s)<span class="devhd-loc">.*?</a></span>`)
)

// locListEnv is the device list of envListEnv in three places: kitchen and attic at home, lab-off and lab-on in the
// Workshop (2), prod-off in the Garden shed (3); the Holiday flat (4) is empty.
func locListEnv(t *testing.T, f *fakeLocations) *env {
	t.Helper()
	e := envListEnv(t, func(d *Deps) { d.Locations = f })
	for id, loc := range map[model.DeviceID]model.LocationID{1: model.HomeLocation, 2: model.HomeLocation, 3: 2, 4: 2, 5: 3} {
		d := e.inv.devs[id]
		d.LocationID = loc
		e.inv.devs[id] = d
	}
	return e
}

func threePlaces() *fakeLocations {
	return newFakeLocations(model.Location{ID: 2, Name: "Workshop"}, model.Location{ID: 3, Name: "Garden shed"}, model.Location{ID: 4, Name: "Holiday flat"})
}

// Why: most fleets are in one place. For them nothing may appear that has only one answer: no select in the bar, no
// location in the header, no field on the Edit page. The column is offered in the Columns menu and stays off.
func TestOneLocationChangesNothing(t *testing.T) {
	for name, mutate := range map[string]func(*Deps){
		"home base only": func(d *Deps) { d.Locations = newFakeLocations() },
		"no service":     nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := envListEnv(t, mutate)
			_, list := e.do(t, "GET", "/devices", "admin", nil)
			if strings.Contains(list, `name="location"`) {
				t.Error("the filter bar has a Location select with one location")
			}
			if !strings.Contains(list, `data-colid="location">`) {
				t.Error("the Columns menu must offer Location, unchecked")
			}
			_, head := e.do(t, "GET", "/devices/1", "admin", nil)
			if strings.Contains(head, "devhd-loc") {
				t.Error("the header names the only location")
			}
			_, edit := e.do(t, "GET", "/devices/1/edit", "admin", nil)
			if strings.Contains(edit, `name="location"`) {
				t.Error("the Edit page asks for the only location")
			}
		})
	}
}

// Why: "what is in the workshop, and what of it is off" is the question a second location raises. The location narrows
// together with the other filters, and the page reads the locations once, not once per row.
func TestLocationFilterCombinesWithTheOthers(t *testing.T) {
	f := threePlaces()
	e := locListEnv(t, f)
	for _, c := range []struct{ q, want string }{
		{"location=2", "3,4"},
		{"location=2&health=offline", "3"},
		{"location=3&environment=production", "5"},
		{"location=3&environment=lab", ""},
		{"location=4", ""},
	} {
		before := len(f.Calls())
		_, body := e.do(t, "GET", "/devices?sort=name&"+c.q, "operator", nil)
		if got := listedIDs(body); got != c.want {
			t.Errorf("%s: rows %q, want %q", c.q, got, c.want)
		}
		if n := len(f.Calls()) - before; n != 1 {
			t.Errorf("%s: %d reads of the locations, want 1", c.q, n)
		}
	}
}

// Why: the select is how a person learns which places there are, so an empty one is listed too (unlike an environment
// nobody uses), the default first as on the Locations page, each with its count. It counts as a filter on the phone's
// fold, and it stays in the links of the list.
func TestLocationSelect(t *testing.T) {
	e := locListEnv(t, threePlaces())
	_, body := e.do(t, "GET", "/devices?location=2", "operator", nil)
	m := locSelect.FindStringSubmatch(body)
	want := `<option value="">All</option><option value="1">Home base · 2</option><option value="3">Garden shed · 1</option><option value="4">Holiday flat · 0</option><option value="2" selected>Workshop · 2</option>`
	if m == nil || squash(strings.TrimSpace(m[1])) != want {
		t.Fatalf("Location select\n got %v\nwant %s", m, want)
	}
	env, loc, tag := strings.Index(body, `name="environment"`), strings.Index(body, `name="location"`), strings.Index(body, `name="tag"`)
	if env >= loc || loc >= tag {
		t.Errorf("want Location between Environment and Tag (positions %d, %d, %d)", env, loc, tag)
	}
	if !strings.Contains(body, "Filters (1)") {
		t.Error("the Filters fold does not count the location")
	}
	if !regexp.MustCompile(`data-sortbase="[^"]*location=2`).MatchString(body) {
		t.Error("a click on a column header loses the location")
	}
}

// Why: a link to a location that was deleted since must not show an empty fleet, nor travel on with every later click.
// With one location left, a link to it still shows what narrows the list.
func TestStaleLocationReadsAsAll(t *testing.T) {
	for _, v := range []string{"99", "-1", "workshop"} {
		e := locListEnv(t, threePlaces())
		_, body := e.do(t, "GET", "/devices?sort=name&location="+v, "operator", nil)
		if got := listedIDs(body); got != "2,1,3,4,5" {
			t.Errorf("location=%s: rows %q, want the whole fleet", v, got)
		}
		if strings.Contains(body, "location="+v) || strings.Contains(body, "Filters (1)") {
			t.Errorf("location=%s travels with the page's links or counts as a filter", v)
		}
	}
	e := envListEnv(t, func(d *Deps) { d.Locations = newFakeLocations() })
	_, body := e.do(t, "GET", "/devices?location=1", "operator", nil)
	if m := locSelect.FindStringSubmatch(body); m == nil || !strings.Contains(m[1], `value="1" selected`) {
		t.Errorf("a list narrowed to the only location must say so: %v", m)
	}
}

// Why: the column answers "where is it" for every row and is the shortest way to "what else is there": its cell links to
// the list narrowed to that place, keeping the filters and the sort, as a tag does. The name is a person's text.
func TestLocationColumnLinksToItsPlace(t *testing.T) {
	e := locListEnv(t, newFakeLocations(model.Location{ID: 2, Name: "Shed <b>"}, model.Location{ID: 3, Name: "Garden shed"}))
	_, body := e.do(t, "GET", "/devices?sort=name&environment=lab", "operator", nil)
	cells := regexp.MustCompile(`(?s)<td data-label="Location"[^>]*>(.*?)</td>`).FindAllStringSubmatch(body, -1)
	if len(cells) != 2 {
		t.Fatalf("want one Location cell per listed device, got %d", len(cells))
	}
	for _, c := range cells {
		for _, want := range []string{`Shed &lt;b&gt;</a>`, `location=2`, `environment=lab`, `sort=name`} {
			if !strings.Contains(c[1], want) {
				t.Errorf("cell lacks %s: %s", want, c[1])
			}
		}
	}
	cd, ok := tableDefs["devices"].col("location")
	if !ok || !cd.Off || !cd.Sort {
		t.Errorf("location column = %+v (registered %v), want it off by default and sortable", cd, ok)
	}
}

// Why: sorted by location the devices of one place stand together, places by name as a person reads them; a device whose
// place could not be named goes last in both directions.
func TestSortDevicesByLocation(t *testing.T) {
	e := locListEnv(t, newFakeLocations(model.Location{ID: 2, Name: "workshop"}, model.Location{ID: 3, Name: "Garden shed"}))
	d := e.inv.devs[2] // attic
	d.LocationID = 99
	e.inv.devs[2] = d
	for dir, want := range map[string]string{"asc": "5,1,3,4,2", "desc": "3,4,1,5,2"} {
		_, body := e.do(t, "GET", "/devices?sort=location&dir="+dir, "operator", nil)
		if got := listedIDs(body); got != want {
			t.Errorf("sort location %s = %q, want %q", dir, got, want)
		}
	}
}

// Why: a locations read that fails must not look like a fleet without locations (the filter would silently show every
// device); the list says it failed. The header only loses the name: the device page is worth more than that.
func TestLocationsReadFails(t *testing.T) {
	f := threePlaces()
	e := locListEnv(t, f)
	f.Err["ListLocations"] = store.ErrNotFound
	if res, _ := e.do(t, "GET", "/devices?location=2", "operator", nil); res.StatusCode < 400 {
		t.Errorf("the list answers %d although the filter could not be applied", res.StatusCode)
	}
	res, body := e.do(t, "GET", "/devices/3", "operator", nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "devhd-loc") {
		t.Errorf("device page: status %d, want 200 without a location", res.StatusCode)
	}
}

// Why: on the device page the place tells two devices of the same kind apart, and its link leads to its neighbours. The
// word "Location" is there for a screen reader, because a bare name among address and chip says nothing.
func TestDeviceHeaderNamesTheLocation(t *testing.T) {
	e := locListEnv(t, threePlaces())
	for id, want := range map[string][2]string{"1": {"1", "Home base"}, "3": {"2", "Workshop"}} {
		_, body := e.do(t, "GET", "/devices/"+id, "operator", nil)
		got := locHeader.FindString(squash(body))
		if !strings.Contains(got, "Location: ") || !strings.Contains(got, `/devices?location=`+want[0]+`"`) || !strings.Contains(got, ">"+want[1]+"</a>") {
			t.Errorf("device %s: header location %q, want %s linked to location %s", id, got, want[1], want[0])
		}
	}
}

// Why: "back up what is in the workshop" is the same filter on Device backups: rows, chip counts and chip links follow.
func TestFleetBackupsFilterByLocation(t *testing.T) {
	dev := func(id model.DeviceID, name string, loc model.LocationID) model.Device {
		return model.Device{ID: id, Name: name, Address: "10.0.0." + itoa(int(id)), LocationID: loc}
	}
	e, _, _, _ := sysEnvFull(t, true, func(d *Deps) {
		d.BackupFleet = fleetFixture(time.Now())
		d.Locations = newFakeLocations(model.Location{ID: 2, Name: "Workshop"})
		d.Inventory = newInv(dev(1, "attic", 2), dev(2, "balcony", 1), dev(3, "cellar", 2), dev(4, "garage", 1), dev(5, "kitchen", 1), dev(6, "porch", 1))
	}, "TASMOFLEET_BACKUP_DAYS=mon,tue,wed,thu,fri,sat,sun")
	_, body := e.do(t, "GET", "/devices/backups?location=2&filter=all", "admin", nil)
	if got := strings.Join(rowNames(t, body), ","); got != "attic,cellar" {
		t.Errorf("the devices in the Workshop are attic and cellar, got %v", got)
	}
	if got := chipCounts(body)["All"]; got != "2" {
		t.Errorf("All counts the 2 devices there, got %q", got)
	}
	if m := locSelect.FindStringSubmatch(body); m == nil || !strings.Contains(squash(m[1]), `<option value="2" selected>Workshop · 2</option>`) {
		t.Errorf("Location select %v", m)
	}
	for label, c := range chipsOf(body) {
		if !strings.Contains(c[0], "location=2") {
			t.Errorf("chip %q drops the location: %s", label, c[0])
		}
	}
	_, body = e.do(t, "GET", "/devices/backups?location=99&filter=all", "admin", nil)
	if got := rowNames(t, body); len(got) != 6 || strings.Contains(body, "location=99") {
		t.Errorf("a stale location reads as All and is dropped, got %v", got)
	}
}

// locEdit is the Edit page on the real inventory and store, with the device "porch" in the second location.
func locEdit(t *testing.T) (*env, *inventory.Manager, model.DeviceID, model.LocationID) {
	t.Helper()
	dir := t.TempDir()
	box, err := secretbox.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "tasmofleet.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud := &fakeAudit{}
	inv, err := inventory.New(inventory.Options{Store: st, Locations: st, Audit: aud, Networks: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}})
	if err != nil {
		t.Fatal(err)
	}
	loc, err := inv.CreateLocation(t.Context(), "seed", "Workshop")
	if err != nil {
		t.Fatal(err)
	}
	id, err := inv.Create(t.Context(), "seed", model.Device{Name: "porch", Address: "10.0.0.7", LocationID: loc})
	if err != nil {
		t.Fatal(err)
	}
	return setupWith(t, func(d *Deps) { d.Inventory, d.Locations, d.Recorder, d.Audit = inv, inv, aud, aud }), inv, id, loc
}

// Why: a save moves the device only when the person chose another place. A post without the field (a form from before
// there was a second location, a script) keeps it. A place that is gone saves nothing, is said at the field, and the
// select stands on the stored place: with no option selected a browser would offer the first, the home base, and the next
// save would move the device there unasked.
func TestEditSavesTheLocation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		form   url.Values
		status int
		moved  bool
	}{
		{"home base picked", url.Values{"location": {"1"}}, 303, true},
		{"no field", url.Values{"notes": {"by the door"}}, 303, false},
		{"gone", url.Values{"location": {"99"}, "notes": {"by the door"}}, 422, false},
		{"no id", url.Values{"location": {""}, "notes": {"by the door"}}, 422, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, inv, id, loc := locEdit(t)
			res, body := e.do(t, "POST", "/devices/"+strconv.FormatInt(int64(id), 10), "admin", editPost(tc.form))
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, tc.status, body)
			}
			got, err := inv.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			want := loc
			if tc.moved {
				want = model.HomeLocation
			}
			if got.LocationID != want {
				t.Fatalf("stored location %d, want %d", got.LocationID, want)
			}
			if tc.status != 422 {
				return
			}
			if got.Notes != "" {
				t.Errorf("the refused save stored the notes %q", got.Notes)
			}
			if !regexp.MustCompile(`<select name="location"[^>]*aria-invalid="true"`).MatchString(body) || !strings.Contains(body, msgBulkEditLocationGone) {
				t.Errorf("the refusal does not point at the Location field: %s", body)
			}
			if !strings.Contains(body, `<option value="`+locIDText(loc)+`" selected>Workshop</option>`) {
				t.Error("the refused form must stand on the stored location")
			}
			if !strings.Contains(body, "by the door") {
				t.Error("the refused form lost what was typed")
			}
		})
	}
}

// Why: when the chosen place was the last one besides the home base and is gone, the redrawn form has no Location select
// the error could stand at. It must still be said.
func TestEditSaysTheLastLocationIsGone(t *testing.T) {
	e, inv, id, loc := locEdit(t)
	d, err := inv.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	d.LocationID = model.HomeLocation
	if err := inv.Update(t.Context(), "seed", d); err != nil {
		t.Fatal(err)
	}
	if err := inv.DeleteLocation(t.Context(), "seed", loc); err != nil {
		t.Fatal(err)
	}
	res, body := e.do(t, "POST", "/devices/"+strconv.FormatInt(int64(id), 10), "admin", editPost(url.Values{"location": {locIDText(loc)}}))
	if res.StatusCode != 422 || strings.Contains(body, `name="location"`) || !strings.Contains(body, msgBulkEditLocationGone) {
		t.Errorf("status %d; want 422 with the reason in the page's banner: %s", res.StatusCode, body)
	}
}

// Why: the port is refused after every other field was read (#1130), so a wrong port must not undo the place just
// chosen: the person corrects the port, saves, and the device has to move. A place that is no id is not offered back,
// and the select then stands on the stored one.
func TestEditBadPortKeepsTheChosenLocation(t *testing.T) {
	e, _, id, loc := locEdit(t)
	for posted, want := range map[string]string{"1": `<option value="1" selected>`, "shed": `<option value="` + locIDText(loc) + `" selected>`} {
		res, body := e.do(t, "POST", "/devices/"+strconv.FormatInt(int64(id), 10), "admin", editPost(url.Values{"location": {posted}, "port": {"99999"}}))
		if res.StatusCode != 422 || !strings.Contains(body, "port number between 1 and 65535") {
			t.Fatalf("location %s: status %d, want 422 for the port", posted, res.StatusCode)
		}
		if !strings.Contains(body, want) {
			t.Errorf("location %s: the redrawn form lacks %s", posted, want)
		}
	}
}

// Why: a live reload swaps the rows and not the filter bar. When the location the list is narrowed to is deleted
// meanwhile, the rows must not become the whole fleet under a bar that still names the place: "Select all" would then
// take every device.
func TestLiveReloadNeverWidensAGoneLocation(t *testing.T) {
	e := locListEnv(t, threePlaces())
	_, body := e.do(t, "GET", "/devices/table?location=99", "operator", nil, "HX-Request", "true")
	if got := listedIDs(body); got != "" {
		t.Errorf("device list: rows %q, want none", got)
	}
	b, _, _, _ := sysEnvFull(t, true, func(d *Deps) {
		d.BackupFleet, d.Locations = fleetFixture(time.Now()), threePlaces()
		d.Inventory = newInv(model.Device{ID: 1, Name: "attic", Address: "10.0.0.1", LocationID: model.HomeLocation})
	}, "TASMOFLEET_BACKUP_DAYS=mon,tue,wed,thu,fri,sat,sun")
	_, body = b.do(t, "GET", "/devices/backups?location=99&filter=all", "admin", nil, "HX-Request", "true")
	if strings.Contains(body, `aria-label="Select attic"`) {
		t.Error("Device backups: the reload lists a device that is not in the place")
	}
}

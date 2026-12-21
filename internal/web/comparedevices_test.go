package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/backup"
	"github.com/hellwand/tasmofleet/internal/model"
)

func compareEnv(t *testing.T) (*env, *diffBackups) {
	t.Helper()
	now := time.Now()
	bs := &diffBackups{files: map[model.BackupID][]byte{
		1: []byte(`{"mqtt_host":"stale.example","tele_period":10}`),
		2: []byte(`{"mqtt_host":"old.example","mqtt_pwd":"FAKE-SECRET-a","hostname":"board-a","friendlyname":["Pump"],"tele_period":300,"bootcount":7,"rules":["on x do y endon"],"only_a":1}`),
		3: []byte(`{"mqtt_host":"new.example","mqtt_pwd":"FAKE-SECRET-b","hostname":"board-b","friendlyname":["Pump 2"],"tele_period":300,"bootcount":900,"rules":["on x do z endon"]}`),
	}}
	bs.list = []model.Backup{
		{ID: 1, DeviceID: 1, Kind: model.BackupDecoded, TakenAt: now.Add(-90 * time.Hour)},
		{ID: 2, DeviceID: 1, Kind: model.BackupDecoded, TakenAt: now.Add(-50 * time.Hour)},
		{ID: 4, DeviceID: 1, Kind: model.BackupConfigDump, TakenAt: now.Add(-50 * time.Hour)},
		{ID: 3, DeviceID: 2, Kind: model.BackupDecoded, TakenAt: now.Add(-time.Hour)},
	}
	e := setupWith(t, func(d *Deps) { d.Backups = bs; d.DeviceCmd = &fakeCmd{} })
	e.inv.devs[1] = model.Device{ID: 1, Name: "Old board", Address: "10.0.0.1"}
	e.inv.devs[2] = model.Device{ID: 2, Name: "New board", Address: "10.0.0.2"}
	e.inv.devs[3] = model.Device{ID: 3, Name: "Lamp", Address: "10.0.0.3"}
	// the old board is gone: the comparison must not need it
	e.health[1] = model.Health{DeviceID: 1, State: model.HealthOffline, LastSeen: now.Add(-48 * time.Hour), Since: now.Add(-48 * time.Hour)}
	return e, bs
}

// Why (#1202): a replaced relay board did not reach the broker, and the old one that did was the only place with the
// right address. The page must show that difference first, without the names and counters every two devices differ in,
// say how many of those there are, and never print a secret.
func TestCompareTwoDevices(t *testing.T) {
	e, _ := compareEnv(t)
	get := func(role, query string) string {
		t.Helper()
		resp, body := e.do(t, "GET", "/devices/compare?"+query, role, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", query, resp.StatusCode)
		}
		if strings.Contains(body, "FAKE-SECRET") {
			t.Errorf("%s: a secret is on the page", query)
		}
		return strings.ReplaceAll(body, "<wbr>", "")
	}
	has := func(what, body string, want, not []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q", what, w)
			}
		}
		for _, w := range not {
			if strings.Contains(body, w) {
				t.Errorf("%s holds %q", what, w)
			}
		}
	}
	has("the comparison", get("admin", "a=1&b=2"),
		[]string{"old.example", "new.example", "4 of 5 settings differ", "different secret (not shown)", "on x do z endon", ">only_a<", "(absent)", "(3 differences)", "Old board ·", "New board ·"},
		[]string{"stale.example", ">hostname<", ">bootcount<", ">tele_period<", "(removed)", "Older ·"})
	has("with the devices' own values", get("admin", "a=1&b=2&own=1"), []string{">hostname<", ">friendlyname[0]<", ">bootcount<", "7 of 8 settings differ"}, []string{">tele_period<"})
	has("with every setting", get("admin", "a=1&b=2&all=1"), []string{">tele_period<"}, []string{">hostname<"})
	has("unified", get("admin", "a=1&b=2&view=unified"), []string{"− Old board ·", "+ New board ·"}, nil)
	has("for an operator", get("operator", "a=1&b=2"), []string{"different text (visible to admins only)", "old.example"}, []string{"on x do"})
}

// Why: every way into the page that has nothing to compare must say what is missing, not show "no differences".
func TestCompareDevicesWithNothingToCompare(t *testing.T) {
	e, bs := compareEnv(t)
	for q, want := range map[string]string{
		"":        "Choose two devices.",
		"a=1":     "Choose two devices.",
		"a=1&b=1": "Choose two different devices.",
		"a=1&b=3": "Lamp has no decoded backup that can be used.",
	} {
		resp, body := e.do(t, "GET", "/devices/compare?"+q, "operator", nil)
		if resp.StatusCode != 200 || !strings.Contains(body, want) || strings.Contains(body, "same settings") {
			t.Errorf("%q: %d, want %q", q, resp.StatusCode, want)
		}
	}
	for _, q := range []string{"a=1&b=99", "a=x&b=1"} {
		if resp, _ := e.do(t, "GET", "/devices/compare?"+q, "operator", nil); resp.StatusCode != 404 {
			t.Errorf("%q: %d, want 404", q, resp.StatusCode)
		}
	}
	bs.files[3] = bs.files[2]
	if _, body := e.do(t, "GET", "/devices/compare?a=1&b=2", "operator", nil); !strings.Contains(body, "These two devices have the same settings.") {
		t.Error("two devices with the same settings: the page does not say so")
	}
	// a wrong gateway is a setting, and what is only hidden must not read as "the same"
	bs.files[2], bs.files[3] = []byte(`{"hostname":"a","ip_address":["10.0.0.1","10.0.0.254"]}`), []byte(`{"hostname":"b","ip_address":["10.0.0.2","10.0.0.254"]}`)
	if _, body := e.do(t, "GET", "/devices/compare?a=1&b=2", "operator", nil); !strings.Contains(body, "the same settings, apart from 2 differences in names, addresses and counters.") {
		t.Error("hidden differences are not mentioned")
	}
	bs.files[3] = []byte(`{"hostname":"b","ip_address":["10.0.0.2","10.0.0.99"]}`)
	if _, body := e.do(t, "GET", "/devices/compare?a=1&b=2", "operator", nil); !strings.Contains(body, "10.0.0.99") {
		t.Error("another gateway is not shown")
	}
	// a copy an older decoder made can hold a secret under another name (#1334): it is never compared
	for i := range bs.list {
		if bs.list[i].ID == 3 {
			bs.list[i].Note = backup.NoteOlderDecoder
		}
	}
	if _, body := e.do(t, "GET", "/devices/compare?a=1&b=2", "admin", nil); !strings.Contains(body, "New board has no decoded backup that can be used.") || strings.Contains(body, "10.0.0.99") {
		t.Error("a copy of an older decoder is compared")
	}
}

// Why: the device list posts its ticked boxes, a row and a card per device, with the CSRF token; the page itself must be a plain address without it.
func TestCompareFromTheDeviceList(t *testing.T) {
	e, _ := compareEnv(t)
	resp, _ := e.do(t, "POST", "/devices/compare", "operator", url.Values{"csrf": {"tok"}, "id": {"2", "2", "1", "1"}})
	if loc := resp.Header.Get("Location"); resp.StatusCode != 303 || !strings.HasSuffix(loc, "/devices/compare?a=2&b=1") {
		t.Errorf("%d %q", resp.StatusCode, loc)
	}
	if _, body := e.do(t, "GET", "/devices", "operator", nil); !strings.Contains(body, "data-needs-pair") {
		t.Error("the list offers no comparison")
	}
	if _, body := e.do(t, "GET", "/devices/1/backups", "operator", nil); !strings.Contains(body, `href="/tf/devices/compare?a=1"`) {
		t.Error("the Backups tab does not lead to the comparison")
	}
}

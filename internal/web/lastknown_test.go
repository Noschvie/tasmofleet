package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/settings"
)

// knownEnv is device 1, offline for an hour, with a decoded backup from yesterday and a newer dump that was not decoded.
func knownEnv(t *testing.T, doc string, last *settings.Snapshot) (*env, *fakeSettings) {
	t.Helper()
	fs := &fakeSettings{last: last}
	now := time.Now()
	bs := &diffBackups{files: map[model.BackupID][]byte{}}
	if doc != "" {
		bs.list = []model.Backup{
			{ID: 9, DeviceID: 1, Kind: model.BackupConfigDump, TakenAt: now.Add(-time.Hour), Trigger: model.TriggerManual},
			{ID: 8, DeviceID: 1, Kind: model.BackupDecoded, TakenAt: now.Add(-26 * time.Hour), Trigger: model.TriggerScheduled},
			{ID: 7, DeviceID: 1, Kind: model.BackupDecoded, TakenAt: now.Add(-50 * time.Hour), Trigger: model.TriggerManual},
		}
		bs.files[8], bs.files[7] = []byte(doc), []byte(`{"mqtt_host":"older.example"}`)
	}
	e := setupWith(t, func(d *Deps) { d.Settings, d.Backups = fs, bs })
	e.health[1] = model.Health{DeviceID: 1, State: model.HealthOffline, LastSeen: now.Add(-time.Hour), Since: now.Add(-time.Hour)}
	return e, fs
}

// knownPage is the page without the break opportunities inside long values.
func knownPage(t *testing.T, e *env) (*result, string) {
	t.Helper()
	resp, body := e.do(t, "GET", "/devices/1/settings", "admin", nil)
	return resp, strings.ReplaceAll(body, "<wbr>", "")
}

// Why (#1201): a relay board could not reach its broker because of a wrong address, and the only page that would have
// said so was closed because the board was offline. The page must show the values of the newest readable backup, say
// where they are from, send nothing, offer no form, and never show a password.
func TestAnOfflineDeviceShowsTheSettingsOfItsNewestBackup(t *testing.T) {
	raw, err := os.ReadFile("../policy/testdata/decoded-16.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.NewReplacer(`"mqtt_grptopic": ""`, `"mqtt_grptopic": "tasmotas"`, `"mqtt_client": ""`, `"mqtt_client": "DVES_%06X"`).Replace(string(raw))
	e, fs := knownEnv(t, doc, &settings.Snapshot{Values: map[string]string{"MqttHost": "memory.example"}, At: time.Now()})
	if tag, link := tabOf(t, func() string { _, p := e.do(t, "GET", "/devices/1", "admin", nil); return p }(), "Settings"); !link {
		t.Errorf("the Settings tab of an offline device is closed: %s", tag)
	}
	resp, body := knownPage(t, e)
	text := visibleText(body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, w := range []string{
		"The device is offline; its settings can be changed when it is back.", "(Scheduled)", "MQTT broker mqtt.example.invalid", "MQTT port 1883", "MQTT user synthetic-user", "MQTT password Set",
		"MQTT client DVES_%06X", "MQTT topic synthetic_plug", "Group topic tasmotas", "Encrypted (TLS) Off", "Hostname synthetic-plug", "IP address From the network (DHCP)", "Wi-Fi network synthetic-wifi",
		"Friendly name Synthetic Plug", "Telemetry interval (seconds) 300", "Relay state after power loss 3 (last state, saved)",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("the page lacks %q", w)
		}
	}
	for _, secret := range []string{"synthetic-mqtt-pass-0002", "synthetic-wifi-pass-0001"} {
		if strings.Contains(body, secret) {
			t.Errorf("the page shows the password %q", secret)
		}
	}
	for _, no := range []string{"memory.example", "older.example", "Save to device", "settings/form"} {
		if strings.Contains(body, no) {
			t.Errorf("the page holds %q", no)
		}
	}
	if t.Failed() {
		t.Log(text)
	}
	if n := fs.reads.Load(); n != 0 {
		t.Errorf("the offline device was read %d times", n)
	}
}

// Why: a fixed address is the other usual reason a device cannot be reached.
func TestLastKnownFixedAddress(t *testing.T) {
	k, ok := knownFromDecoded([]byte(`{"mqtt_host":"b.example","ip_address":["10.0.0.7","10.0.0.1","255.255.255.0","10.0.0.53","0.0.0.0"],"flag4":{"mqtt_tls":1}}`))
	if !ok || !k.Static || k.IP != "10.0.0.7" || k.Gateway != "10.0.0.1" || k.Subnet != "255.255.255.0" || strings.Join(k.DNS, ",") != "10.0.0.53" || k.TLS != "On" || k.Password != "" {
		t.Errorf("known = %+v, %v", k, ok)
	}
	for _, bad := range []string{``, `{}`, `[]`, `{"mqtt_host":7}`} {
		if _, ok := knownFromDecoded([]byte(bad)); ok {
			t.Errorf("%q passes as a decoded backup", bad)
		}
	}
}

// Why: without a readable backup the page falls back to what was read before and says that it is only a part; with
// nothing at all it must say so and not show an empty page as if the device had no settings.
func TestAnOfflineDeviceWithoutABackup(t *testing.T) {
	at := time.Now().Add(-3 * time.Hour)
	e, _ := knownEnv(t, "", &settings.Snapshot{Values: map[string]string{"MqttHost": "memory.example", "MqttPort": "1883"}, At: at})
	_, body := knownPage(t, e)
	if text := visibleText(body); !strings.Contains(text, "MQTT broker memory.example") || !strings.Contains(text, "There is no backup with readable settings, so this is only a part of them.") || !strings.Contains(text, "3h ago") {
		t.Errorf("the values of the last read are not shown with their age:\n%s", text)
	}
	e, _ = knownEnv(t, "", nil)
	if _, body := knownPage(t, e); !strings.Contains(visibleText(body), "No settings are known.") {
		t.Errorf("nothing is known, and the page does not say so:\n%s", visibleText(body))
	}
	e, _ = knownEnv(t, "not json", &settings.Snapshot{Values: map[string]string{"MqttHost": "memory.example"}, At: at})
	if _, body := knownPage(t, e); !strings.Contains(body, "memory.example") {
		t.Error("an unreadable backup hides what is known from the last read")
	}
}

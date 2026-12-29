package web

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/hellwand/tasmofleet/internal/config"
	"github.com/hellwand/tasmofleet/internal/sysconfig"
)

const haPassword = "ha-login-secret"

func offered(context.Context) (sysconfig.MQTTParams, error) {
	return sysconfig.MQTTParams{URL: "tcp://core-mosquitto:1883", User: "addons", Password: haPassword}, nil
}

func notOffered(context.Context) (sysconfig.MQTTParams, error) {
	return sysconfig.MQTTParams{}, sysconfig.ErrNoHABroker
}

// checkedSource is the option of the broker choice that is on, "" when the page has no choice.
func checkedSource(body string) string {
	for _, v := range config.MQTTSources() {
		if strings.Contains(body, `name="v.MQTT_SOURCE" value="`+v+`" checked`) {
			return v
		}
	}
	return ""
}

func haEnv(t *testing.T, ha func(context.Context) (sysconfig.MQTTParams, error), mutate func(*Deps)) (*env, *sysconfig.Service, *[]sysconfig.MQTTParams) {
	t.Helper()
	var tried []sysconfig.MQTTParams
	e, svc, _, _ := sysEnvIn(t, true, ha, func(_ context.Context, p sysconfig.MQTTParams) error { tried = append(tried, p); return nil }, nil, mutate)
	return e, svc, &tried
}

// Why (#1625): the choice exists only where Home Assistant can be asked. Docker and Unraid keep the page they had.
func TestTheBrokerChoiceIsOnlyInTheHomeAssistantApp(t *testing.T) {
	e, _, _, _ := sysEnvWithDeps(t, nil)
	if _, body := e.do(t, "GET", "/settings/system?tab=mqtt", "admin", nil); strings.Contains(body, "MQTT_SOURCE") || strings.Contains(body, "src-ha") {
		t.Error("the choice shows outside the app")
	}
	e, _, _ = haEnv(t, offered, nil)
	_, body := e.do(t, "GET", "/settings/system?tab=mqtt", "admin", nil)
	if got := checkedSource(body); got != config.MQTTSourceManual {
		t.Errorf("the typed broker is in use, the page says %q", got)
	}
	if !strings.Contains(body, "MQTT broker found in Home Assistant") || strings.Contains(body, haPassword) {
		t.Error("the page must say what Home Assistant offers, and never its password")
	}
}

// Why: with Home Assistant chosen the fields of the typed broker are hidden but still posted. What they hold must not
// be saved, tested or refused, and the typed broker must be there again on the way back.
func TestChoosingHomeAssistantLeavesTheTypedBrokerAlone(t *testing.T) {
	e, svc, tried := haEnv(t, offered, nil)
	hidden := url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"homeassistant"}, "mqtt.host": {"half typed host"}, "mqtt.port": {"99999"}, "v.MQTT_USER": {"x"}, "v.MQTT_PASSWORD": {"y"}}
	if r, body := e.do(t, "POST", "/settings/system/mqtt-test?tab=mqtt", "admin", hidden); r.StatusCode != 200 || len(*tried) != 1 || (*tried)[0].URL != "tcp://core-mosquitto:1883" || (*tried)[0].Password != haPassword || strings.Contains(body, haPassword) {
		t.Fatalf("test: %d %d", r.StatusCode, len(*tried))
	}
	if r, _ := e.do(t, "POST", "/settings/system?tab=mqtt", "admin", hidden); r.StatusCode != 303 {
		t.Fatalf("save: %d", r.StatusCode)
	}
	if c := svc.Snapshot(); c.MQTTURL != "tcp://core-mosquitto:1883" || c.MQTTUser != "addons" {
		t.Fatalf("in use: %q %q", c.MQTTURL, c.MQTTUser)
	}
	_, body := e.do(t, "GET", "/settings/system?tab=mqtt", "admin", nil)
	if checkedSource(body) != config.MQTTSourceHomeAssistant || !strings.Contains(body, `value="broker.lan"`) || strings.Contains(body, haPassword) {
		t.Error("the page must show the choice and keep the typed broker in its fields")
	}
	if r, _ := e.do(t, "POST", "/settings/system?tab=mqtt", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"manual"}, "mqtt.host": {"broker.lan"}, "mqtt.port": {"1883"}}); r.StatusCode != 303 {
		t.Fatalf("back: %d", r.StatusCode)
	}
	if c := svc.Snapshot(); c.MQTTURL != "tcp://broker.lan:1883" || c.MQTTPassword != "fake-stored-pw" {
		t.Errorf("the typed broker lost its login: %q", c.MQTTURL)
	}
}

// Why: "No MQTT" must turn MQTT off without asking for the stored password and without losing the typed broker.
func TestNoMQTTKeepsTheTypedBroker(t *testing.T) {
	e, svc, _ := haEnv(t, offered, nil)
	if r, _ := e.do(t, "POST", "/settings/system?tab=mqtt", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"off"}, "mqtt.host": {""}}); r.StatusCode != 303 {
		t.Fatalf("%d", r.StatusCode)
	}
	if svc.Snapshot().MQTTURL != "" {
		t.Error("MQTT is still on")
	}
	_, body := e.do(t, "GET", "/settings/system?tab=mqtt", "admin", nil)
	if checkedSource(body) != config.MQTTSourceOff || !strings.Contains(body, `value="broker.lan"`) || !strings.Contains(body, "MQTT is off.") {
		t.Error("the page must say that MQTT is off and keep the typed broker")
	}
}

// Why (safety rule 4): "Use the broker password for these devices" would publish TasmoFleet's Home Assistant login in
// the command topics of the devices. It must be off, also for a posted form, and say why.
func TestTheHomeAssistantLoginIsNotGivenToDevices(t *testing.T) {
	e, _, _ := haEnv(t, offered, func(d *Deps) { d.PasswordFleet = &fakePWFleet{} })
	form := url.Values{"csrf": {"tok"}, "confirm": {"1"}, "id": {"1"}}
	if _, body := e.do(t, "POST", sysPath+pwBrokerPath, "admin", form); strings.Contains(body, "No broker password set") {
		t.Fatal("a typed broker has a password (the test would prove nothing otherwise)")
	}
	if r, _ := e.do(t, "POST", "/settings/system?tab=mqtt", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"homeassistant"}}); r.StatusCode != 303 {
		t.Fatal(r.StatusCode)
	}
	if r, body := e.do(t, "POST", sysPath+pwBrokerPath, "admin", form); r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "no device has it") {
		t.Errorf("%d", r.StatusCode)
	}
}

func haSetupEnv(t *testing.T, ha func(context.Context) (sysconfig.MQTTParams, error), offer SetupSuggestions) (*env, *sysconfig.Service, *fakeSetup) {
	t.Helper()
	fs := &fakeSetup{offer: &offer}
	e, svc, _ := haEnv(t, ha, func(d *Deps) { d.Setup = fs })
	fs.svc = svc
	clear(e.inv.devs) // a fresh install holds no device
	if _, err := svc.Apply(t.Context(), sysconfig.Request{Actor: "t", Clear: []string{"DEVICE_NETWORKS", "MQTT_URL", "MQTT_PASSWORD"}}); err != nil {
		t.Fatal(err)
	}
	return e, svc, fs
}

// Why (#1625, #1803): in the app the setup needs nothing typed: broker, network and firmware address are what Home
// Assistant says, and all three are saved by Finish and not before.
func TestSetupInHomeAssistantNeedsNothingTyped(t *testing.T) {
	offer := SetupSuggestions{HomeAssistant: true, Networks: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}, FirmwareURL: "http://192.168.1.10:8092"}
	e, svc, fs := haSetupEnv(t, offered, offer)
	_, body := e.do(t, "GET", "/setup", "admin", nil)
	if checkedSource(body) != config.MQTTSourceHomeAssistant || !strings.Contains(body, ">192.168.1.0/24</textarea>") || !strings.Contains(body, `value="http://192.168.1.10:8092"`) || strings.Contains(body, haPassword) {
		t.Fatalf("suggestions are missing:\n%s", body)
	}
	if c := svc.Snapshot(); c.MQTTURL != "" || c.FWBaseURL != "" {
		t.Fatal("a suggestion must not configure anything")
	}
	form := url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"homeassistant"}, "mqtt.host": {""}, "v.DEVICE_NETWORKS": {"192.168.1.0/24"}, "v.FIRMWARE_BASE_URL": {offer.FirmwareURL}}
	if r, _ := e.do(t, "POST", "/setup/finish", "admin", form); r.StatusCode != 303 || !fs.done {
		t.Fatalf("finish: %d", r.StatusCode)
	}
	if c := svc.Snapshot(); c.MQTTURL != "tcp://core-mosquitto:1883" || c.FWBaseURL != offer.FirmwareURL || len(c.DeviceNetworks) != 1 {
		t.Errorf("saved: %q %q %v", c.MQTTURL, c.FWBaseURL, c.DeviceNetworks)
	}
}

// Why: without a broker app the setup must not start on a choice that cannot work, "No MQTT" must finish, another broker
// without a host is a slip and not "no MQTT", and a refused form comes back with the option that was chosen.
func TestSetupInHomeAssistantWithoutABroker(t *testing.T) {
	e, svc, fs := haSetupEnv(t, notOffered, SetupSuggestions{HomeAssistant: true})
	_, body := e.do(t, "GET", "/setup", "admin", nil)
	if checkedSource(body) != config.MQTTSourceOff || !strings.Contains(body, "Home Assistant has no MQTT broker") {
		t.Errorf("chosen: %q", checkedSource(body))
	}
	if r, body := e.do(t, "POST", "/setup/finish", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"manual"}, "mqtt.host": {""}}); r.StatusCode != 422 || fs.done || !strings.Contains(body, "enter the broker host, or choose No MQTT") {
		t.Errorf("another broker without a host: %d", r.StatusCode)
	}
	if r, body := e.do(t, "POST", "/setup/finish", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"off"}, "v.DEVICE_NETWORKS": {"nonsense"}}); r.StatusCode != 422 || checkedSource(body) != config.MQTTSourceOff {
		t.Errorf("a refused form: %d, chosen %q", r.StatusCode, checkedSource(body))
	}
	if r, _ := e.do(t, "POST", "/setup/finish", "admin", url.Values{"csrf": {"tok"}, "v.MQTT_SOURCE": {"off"}, "v.DEVICE_NETWORKS": {"192.168.1.0/24"}}); r.StatusCode != 303 || !fs.done || svc.Snapshot().MQTTURL != "" {
		t.Errorf("finish: %d", r.StatusCode)
	}
}

// Why (#1804): the switch is on and only the broker is missing. "Switched off" sent the person to a switch that is on.
func TestAddDevicesSaysWhetherTheSwitchOrTheBrokerIsMissing(t *testing.T) {
	e, svc, _ := haEnv(t, offered, func(d *Deps) { d.MQTT = func() string { return "disabled" }; d.Discovery = &fakeDiscovery{} })
	_, body := e.do(t, "GET", "/devices/new?why=192.168.1.50", "admin", nil)
	if !strings.Contains(body, "No MQTT broker is set up.") || strings.Contains(body, "MQTT discovery is switched off") || !strings.Contains(body, sysTabPath("mqtt")) {
		t.Error("the broker is what is missing")
	}
	if _, err := svc.Apply(t.Context(), sysconfig.Request{Actor: "t", Values: map[string]string{"DISCOVERY_MQTT": "false"}}); err != nil {
		t.Fatal(err)
	}
	if _, body = e.do(t, "GET", "/devices/new", "admin", nil); !strings.Contains(body, "MQTT discovery is switched off.") || strings.Contains(body, "No MQTT broker is set up.") {
		t.Error("the switch is what is off")
	}
}

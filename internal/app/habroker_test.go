package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/config"
	"github.com/hellwand/tasmofleet/internal/hassupervisor"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/sysconfig"
)

// Why (#1625): the whole way from the Supervisor's answer to the configuration every component reads, across a restart:
// the login is asked for again and is not in the database file.
func TestTheHomeAssistantBrokerFromTheSupervisorToTheConfiguration(t *testing.T) {
	var asked atomic.Int32
	sup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/services/mqtt" || r.Header.Get("Authorization") != "Bearer app-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		asked.Add(1)
		_, _ = io.WriteString(w, `{"result":"ok","data":{"host":"core-mosquitto","port":8883,"ssl":true,"username":"addons","password":"ha-login-secret"}}`) // test response
	}))
	defer sup.Close()
	old := supervisorURL
	supervisorURL = sup.URL
	defer func() { supervisorURL = old }()

	dir := t.TempDir()
	cfg, err := config.Load([]string{"TASMOFLEET_DATA_DIR=" + dir, "TASMOFLEET_CONFIG_FILE=/dev/null"})
	if err != nil {
		t.Fatal(err)
	}
	cfg.HAProfile, cfg.SupervisorToken = true, "app-token" // what Load sets with SUPERVISOR_TOKEN and /data/options.json
	for _, start := range []string{"first", "second"} {
		svc, err := openServices(cfg, slog.New(slog.DiscardHandler), "test", true)
		if err != nil {
			t.Fatal(err)
		}
		if start == "first" {
			if asked.Load() != 0 {
				t.Error("Home Assistant was asked although nobody chose its broker")
			}
			if _, err := svc.Sys.Apply(t.Context(), sysconfig.Request{Actor: "a", Values: map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant}, StepUp: sysconfig.StepUp{Done: true}}); err != nil {
				t.Fatal(err)
			}
		}
		c := svc.Sys.Snapshot()
		if c.MQTTURL != "ssl://core-mosquitto:8883" || c.MQTTUser != "addons" || c.MQTTPassword != "ha-login-secret" {
			t.Errorf("%s start: broker %q user %q", start, c.MQTTURL, c.MQTTUser)
		}
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "tasmofleet.db*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err != nil || strings.Contains(string(b), "ha-login-secret") {
			t.Errorf("%s holds the login (%v)", filepath.Base(f), err)
		}
	}
}

// Why (safety rule 4): what is sent to a device must be sysconfig.DevicePassword, which is empty for the Home Assistant
// broker. The one reader of the connection's own password is the connection (app.go); a new reader has to be a decision.
func TestOnlyTheConnectionReadsTheBrokerPassword(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no sources", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "app.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "Snapshot().MQTTPassword }") || strings.Contains(string(b), "Snapshot().MQTTPassword\n") {
			t.Errorf("%s reads the connection's password; use Sys.DevicePassword for anything about a device", f)
		}
	}
}

// Why (#1803): the app's own interface is Home Assistant's container network. The setup must offer the network of the
// Home Assistant machine and the address devices can reach, and nothing at all when the Supervisor does not say.
func TestSetupSuggestsHomeAssistantsNetworkNotTheContainers(t *testing.T) {
	var down atomic.Bool
	sup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case down.Load():
			w.WriteHeader(http.StatusBadGateway)
		case r.URL.Path == "/network/info":
			_, _ = io.WriteString(w, `{"data":{"interfaces":[
				{"interface":"wlan0","enabled":true,"connected":true,"primary":false,"ipv4":{"address":["10.9.0.4/16"]}},
				{"interface":"end1","enabled":true,"connected":false,"primary":false,"ipv4":{"address":["192.168.5.4/24"]}},
				{"interface":"end0","enabled":true,"connected":true,"primary":true,"ipv4":{"address":["192.168.1.10/24"]}},
				{"interface":"none","enabled":true,"connected":true,"primary":false,"ipv4":null}]}}`) // test response
		case r.URL.Path == "/addons/self/info":
			_, _ = io.WriteString(w, `{"data":{"network":{"80/tcp":8092,"8080/tcp":null}}}`) // test response
		}
	}))
	defer sup.Close()
	s := newSetupService(nil, hassupervisor.New(sup.URL, "t"))
	s.addrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.IPv4(172, 30, 33, 7), Mask: net.CIDRMask(23, 32)}}, nil
	}
	got := s.Suggest(t.Context())
	if !got.HomeAssistant || got.FirmwareURL != "http://192.168.1.10:8092" || len(got.Networks) != 1 || got.Networks[0].String() != "192.168.1.0/24" {
		t.Errorf("%+v", got)
	}
	down.Store(true)
	if got := s.Suggest(t.Context()); !got.HomeAssistant || len(got.Networks) != 0 || got.FirmwareURL != "" {
		t.Errorf("without an answer: %+v", got)
	}
}

// Why: devices report to Home Assistant's address, the app to core-mosquitto. Without the aliases every device page would
// say "Differs from broker host".
func TestTheInternalBrokerNameIsNoDifference(t *testing.T) {
	b := &liveBroker{}
	b.set("tcp://127.0.0.1:1883")
	b.aliases.Store(newBrokerAliases(func(context.Context) ([]model.Device, error) {
		return []model.Device{{ID: 1, MQTTHost: "127.0.0.2", MQTTPort: 1883}}, nil // heard on our broker, under this name
	}, func(model.DeviceID) time.Time { return time.Now() }, time.Now))
	if b.SameAsURL("127.0.0.2", 1883) {
		t.Error("a typed broker: the other name must stay visible (#1330)")
	}
	b.internal.Store(true)
	if !b.SameAsURL("127.0.0.2", 1883) {
		t.Error("the Home Assistant broker: the devices' name for it is flagged")
	}
	if b.SameAsURL("127.0.0.3", 1883) {
		t.Error("a device on a broker nobody is heard on must still be flagged")
	}
}

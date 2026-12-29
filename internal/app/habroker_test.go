package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hellwand/tasmofleet/internal/config"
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

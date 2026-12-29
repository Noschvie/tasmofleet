package sysconfig

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/config"
	"github.com/hellwand/tasmofleet/internal/store"
)

// fakeHA is Home Assistant's answer about its broker.
type fakeHA struct {
	p   MQTTParams
	err error
}

func (f *fakeHA) ask(context.Context) (MQTTParams, error) { return f.p, f.err }

func newHASvc(t *testing.T, st *memStore, ha *fakeHA, test func(context.Context, MQTTParams) error) (*Service, *memAudit) {
	t.Helper()
	cfg, err := loadCfg(baseEnv())
	if err != nil {
		t.Fatal(err)
	}
	aud := &memAudit{}
	now := time.Unix(1000, 0)
	s, err := New(t.Context(), Options{Base: cfg, Store: st, Audit: aud, HABroker: ha.ask, TestMQTT: test,
		Now: func() time.Time { now = now.Add(time.Minute); return now }})
	if err != nil {
		t.Fatal(err)
	}
	return s, aud
}

func mustApply(t *testing.T, s *Service, v map[string]string) {
	t.Helper()
	if _, err := s.Apply(t.Context(), Request{Actor: "a", Values: v, StepUp: stepped}); err != nil {
		t.Fatal(err)
	}
}

var mosquitto = MQTTParams{URL: "tcp://core-mosquitto:1883", User: "addons", Password: "ha-secret"}

const typedURL = "tcp://broker.lan:1883"

// Why (#1625): choosing Home Assistant must connect without anything typed, tell every reader of the broker setting,
// leave no trace of the login in the database or the audit, and keep the typed broker for the way back.
func TestHomeAssistantBrokerIsUsedButNeverStored(t *testing.T) {
	st := newMem()
	s, aud := newHASvc(t, st, &fakeHA{p: mosquitto}, nil)
	mustApply(t, s, map[string]string{"MQTT_URL": typedURL, "MQTT_USER": "me", "MQTT_PASSWORD": "typed"})
	var keys []string
	s.Subscribe(func(e Event) { keys = e.Keys })

	mustApply(t, s, map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant})
	c := s.Snapshot()
	if c.MQTTURL != mosquitto.URL || c.MQTTUser != mosquitto.User || c.MQTTPassword != mosquitto.Password {
		t.Fatalf("effective broker: %q %q", c.MQTTURL, c.MQTTUser)
	}
	for _, k := range []string{"MQTT_SOURCE", "MQTT_URL", "MQTT_USER", "MQTT_PASSWORD"} {
		if !slices.Contains(keys, k) {
			t.Errorf("subscribers were not told that %s changed: %v", k, keys)
		}
	}
	rows, _ := json.Marshal(st.userRows())
	audited, _ := json.Marshal(aud.ev)
	state, _ := json.Marshal(s.State())
	for name, text := range map[string]string{"database": string(rows), "audit": string(audited), "page state": string(state)} {
		if strings.Contains(text, mosquitto.Password) || strings.Contains(text, "core-mosquitto") {
			t.Errorf("the %s holds the broker of Home Assistant", name)
		}
	}

	mustApply(t, s, map[string]string{"MQTT_SOURCE": config.MQTTSourceManual})
	if c := s.Snapshot(); c.MQTTURL != typedURL || c.MQTTUser != "me" || c.MQTTPassword != "typed" {
		t.Errorf("the typed broker did not come back: %q %q", c.MQTTURL, c.MQTTUser)
	}
}

// Why (safety rule 4): a device in broker mode gets the broker password with every file transfer, in a topic other
// clients can read. The login of the Home Assistant broker opens every topic there and belongs to no device.
func TestDevicesNeverGetTheHomeAssistantPassword(t *testing.T) {
	s, _ := newHASvc(t, newMem(), &fakeHA{p: mosquitto}, nil)
	mustApply(t, s, map[string]string{"MQTT_URL": typedURL, "MQTT_PASSWORD": "typed"})
	if got := s.DevicePassword(); got != "typed" {
		t.Fatalf("a typed broker: %q", got)
	}
	mustApply(t, s, map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant})
	if got := s.DevicePassword(); got != "" {
		t.Errorf("a device would be sent %q", got)
	}
}

// Why: a new password in Home Assistant is picked up by the next question; a Supervisor that restarts must not end a
// working connection, but a broker app that was removed does.
func TestRefreshFollowsHomeAssistant(t *testing.T) {
	ha := &fakeHA{p: mosquitto}
	s, _ := newHASvc(t, newMem(), ha, nil)
	mustApply(t, s, map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant})
	var events [][]string
	s.Subscribe(func(e Event) { events = append(events, e.Keys) })

	if err := s.RefreshHABroker(t.Context()); err != nil || len(events) != 0 {
		t.Fatalf("the same answer reconnected: %v %v", err, events)
	}
	ha.p.Password = "rotated"
	if err := s.RefreshHABroker(t.Context()); err != nil || len(events) != 1 || !slices.Equal(events[0], []string{"MQTT_PASSWORD"}) || s.Snapshot().MQTTPassword != "rotated" {
		t.Fatalf("a new password: %v %v", err, events)
	}
	ha.p, ha.err = MQTTParams{}, errors.New("supervisor: 502")
	if err := s.RefreshHABroker(t.Context()); err == nil || len(events) != 1 || s.Snapshot().MQTTURL != mosquitto.URL {
		t.Errorf("no answer changed the broker: %v %v", err, events)
	}
	if s.HABroker().Err == nil {
		t.Error("the page cannot say that Home Assistant did not answer")
	}
	ha.err = ErrNoHABroker
	if err := s.RefreshHABroker(t.Context()); !errors.Is(err, ErrNoHABroker) || len(events) != 2 || s.Snapshot().MQTTURL != "" {
		t.Errorf("a removed broker is still in use: %v %v", err, events)
	}
}

// Why: with a typed broker in use, what Home Assistant offers is only a suggestion on the page and must not reconnect.
func TestAnOfferedBrokerIsNotUsedUnasked(t *testing.T) {
	s, _ := newHASvc(t, newMem(), &fakeHA{p: mosquitto}, nil)
	s.Subscribe(func(e Event) { t.Errorf("event %v", e.Keys) })
	if err := s.RefreshHABroker(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().MQTTURL != "" || s.HABroker().URL != mosquitto.URL {
		t.Errorf("in use %q, offered %q", s.Snapshot().MQTTURL, s.HABroker().URL)
	}
}

// Why: a database moved from the app to Docker keeps the choice; there is nobody to ask there, so MQTT is off instead
// of falling back to a broker the administrator did not choose, and the choice cannot be made anew.
func TestOutsideHomeAssistantTheSourceIsOff(t *testing.T) {
	st := newMem()
	st.rows["MQTT_SOURCE"] = store.SystemSetting{Key: "MQTT_SOURCE", Value: config.MQTTSourceHomeAssistant}
	st.rows["MQTT_URL"] = store.SystemSetting{Key: "MQTT_URL", Value: typedURL}
	s, _ := newSvc(t, st)
	if s.Snapshot().MQTTURL != "" {
		t.Errorf("MQTT is on: %q", s.Snapshot().MQTTURL)
	}
	fresh, _ := newSvc(t, newMem())
	var ve *ValidationError
	if _, err := fresh.Apply(t.Context(), Request{Values: map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant}, StepUp: stepped}); !errors.As(err, &ve) || ve.Fields["MQTT_SOURCE"] == "" {
		t.Errorf("the source was accepted outside the app: %v", err)
	}
}

// Why: the test button is how the administrator learns whether the choice works, before saving it. Testing a typed
// host while Home Assistant is the source must never send Home Assistant's password to that host.
func TestTheConnectionTestKeepsTheTwoLoginsApart(t *testing.T) {
	var tried MQTTParams
	s, aud := newHASvc(t, newMem(), &fakeHA{p: mosquitto}, func(_ context.Context, p MQTTParams) error { tried = p; return nil })
	msg, err := s.TestMQTT(t.Context(), TestRequest{Values: map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant}})
	if err != nil || tried.URL != mosquitto.URL || tried.Password != mosquitto.Password || msg != "connected to tcp://core-mosquitto:1883 as addons" {
		t.Fatalf("%q %v", msg, err)
	}
	if strings.Contains(aud.last().Detail, mosquitto.Password) {
		t.Error("the audit holds the password")
	}
	mustApply(t, s, map[string]string{"MQTT_SOURCE": config.MQTTSourceHomeAssistant})
	for _, typed := range []string{"tcp://evil.lan:1883", mosquitto.URL} {
		if _, err := s.TestMQTT(t.Context(), TestRequest{Values: map[string]string{"MQTT_SOURCE": config.MQTTSourceManual, "MQTT_URL": typed}}); err != nil {
			t.Fatal(err)
		}
		if tried.URL != typed || tried.Password != "" {
			t.Errorf("%s got a password that was not typed for it", typed)
		}
	}
}

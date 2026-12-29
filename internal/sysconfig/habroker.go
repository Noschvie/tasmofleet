package sysconfig

import (
	"context"
	"errors"

	"github.com/hellwand/tasmofleet/internal/config"
)

// The Home Assistant broker (#1625): with MQTT_SOURCE=homeassistant the broker, its user and its password come from
// Home Assistant. They are asked for, kept in memory and laid over the stored broker in effective, the one place every
// reader of the configuration goes through; nothing of them is written to the database, so a new password in Home
// Assistant needs no change here.

// Errors of the question.
var (
	ErrNoHABroker   = errors.New("sysconfig: Home Assistant offers no MQTT broker")
	ErrNotInHAssist = errors.New("sysconfig: not running as a Home Assistant app")
)

// HABroker is the Home Assistant broker as the pages may show it: never the password.
type HABroker struct {
	Available bool   // TasmoFleet runs as a Home Assistant app, so the source can be chosen
	URL       string // the broker of the latest answer, "" without one
	User      string
	Err       error // why the latest question had no answer: ErrNoHABroker, or the Supervisor did not answer
}

// HABroker returns the latest answer.
func (s *Service) HABroker() HABroker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return HABroker{Available: s.askHA != nil, URL: s.ha.URL, User: s.ha.User, Err: s.haErr}
}

// RefreshHABroker asks Home Assistant again. While the source is homeassistant, a changed answer reaches the
// subscribers like a saved change does. No answer keeps the broker that is known, because a Supervisor that restarts must
// not end a working connection; "there is none" (ErrNoHABroker) is an answer and turns MQTT off.
func (s *Service) RefreshHABroker(ctx context.Context) error {
	if s.askHA == nil {
		return ErrNotInHAssist
	}
	s.askMu.Lock()
	defer s.askMu.Unlock()
	p, err := s.askHA(ctx)

	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.mu.Lock()
	old := s.effective(s.cur)
	s.haErr = err
	if err == nil || errors.Is(err, ErrNoHABroker) {
		s.ha = p
	}
	next := s.effective(s.cur)
	keys, subs := brokerChanges(old, next), s.subscribers()
	s.mu.Unlock()
	if len(keys) > 0 {
		for _, f := range subs {
			f(Event{Old: old, New: next, Keys: keys})
		}
	}
	return err
}

// brokerChanges are the broker settings that differ between two effective configurations.
func brokerChanges(a, b config.Config) []string {
	var keys []string
	for _, k := range []string{"MQTT_URL", "MQTT_USER", "MQTT_PASSWORD", "MQTT_CA"} {
		if !config.Equal(a, b, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// DevicePassword is the broker password that a device in broker mode uses as its own MqttPassword, for everything that
// is sent to a device or compared with it. It is "" with the Home Assistant broker: that login belongs to TasmoFleet
// alone, no device has it, and a file transfer would publish it in the device's command topic (safety rule 4).
func (s *Service) DevicePassword() string {
	c := s.Snapshot()
	if c.MQTTSource == config.MQTTSourceHomeAssistant {
		return ""
	}
	return c.MQTTPassword
}

// typed is the effective configuration with the broker a person typed, whatever source is in use: what the connection
// test of the typed broker compares with. Without it, the test would send Home Assistant's password to a typed host.
func (s *Service) typed() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cur
	c.MQTTSource = config.MQTTSourceManual
	return s.effective(c)
}

// testHABroker is TestMQTT for the Home Assistant broker: it asks for the current login and tries that.
func (s *Service) testHABroker(ctx context.Context, req TestRequest) (string, error) {
	if err := s.RefreshHABroker(ctx); err != nil {
		msg := "Home Assistant did not answer"
		switch {
		case errors.Is(err, ErrNoHABroker):
			msg = "Home Assistant offers no MQTT broker"
		case errors.Is(err, ErrNotInHAssist):
			msg = "the Home Assistant broker can only be used in the Home Assistant app"
		}
		return "", &ValidationError{Fields: map[string]string{"MQTT_SOURCE": msg}}
	}
	s.mu.Lock()
	p := s.ha
	p.FullTopic = s.cur.MQTTFullTopic
	s.mu.Unlock()
	return s.runMQTTTest(ctx, req, p, true)
}

package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/hellwand/tasmofleet/internal/config"
	"github.com/hellwand/tasmofleet/internal/sysconfig"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// The choice of the MQTT broker in the Home Assistant app (#1625): Home Assistant, another broker, or none. Outside the
// app there is no choice, and the pages show the fields of the typed broker as they always did.

// brokerPick is that choice on the Broker card and in the setup.
type brokerPick struct {
	On     bool   // the choice is drawn
	Source string // the option that is on
	HA     haBrokerView
}

// haBrokerView is what the pages say about the Home Assistant broker, in the words of ui's status row.
type haBrokerView struct {
	Tone, Title, Text string
	Host              string // the broker as host:port, "" without one
}

// haBrokerAsk bounds the question to Home Assistant while a page waits for it.
const haBrokerAsk = 2 * time.Second

// askHABroker asks Home Assistant for its broker, so the page shows what is there now and not a minute ago.
func (h *handler) askHABroker(r *http.Request) {
	if !h.d.SysConfig.HABroker().Available {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), haBrokerAsk) // a closed tab is no answer of Home Assistant
	defer cancel()
	_ = h.d.SysConfig.RefreshHABroker(ctx) // HABroker().Err says it on the page
}

// brokerPickOf is the choice as the page shows it. stored and url are the saved source and typed broker, shown the
// source the form holds. A choice of Home Assistant that came along with a database from the app stays visible outside
// it, or nobody could change it.
func (h *handler) brokerPickOf(stored, url, shown string) brokerPick {
	b := h.d.SysConfig.HABroker()
	p := brokerPick{On: b.Available || stored == config.MQTTSourceHomeAssistant, Source: sourceShown(shown, url)}
	if p.On {
		p.HA = h.haBrokerView(b, stored == config.MQTTSourceHomeAssistant)
	}
	return p
}

// sourceShown is the option for a source: a typed broker that was never entered is no MQTT.
func sourceShown(source, url string) string {
	if source == config.MQTTSourceManual && url == "" {
		return config.MQTTSourceOff
	}
	return source
}

func (h *handler) haBrokerView(b sysconfig.HABroker, inUse bool) haBrokerView {
	host := brokerHostPort(b.URL)
	view := func(tone, title, text string) haBrokerView {
		return haBrokerView{Tone: tone, Title: title, Text: text, Host: host}
	}
	switch {
	case !b.Available:
		return view("warn", "Not running in Home Assistant", "TasmoFleet gets this broker only as a Home Assistant app. Choose another broker, or none.")
	case errors.Is(b.Err, sysconfig.ErrNoHABroker):
		return view("warn", "Home Assistant has no MQTT broker", "Install and start the Mosquitto broker app. TasmoFleet looks for it every minute and reaches the devices over HTTP until then.")
	case b.URL == "":
		return view("warn", "Home Assistant did not answer", "TasmoFleet asks again every minute and reaches the devices over HTTP until then.")
	case !inUse:
		return view("ok", "MQTT broker found in Home Assistant", host+". TasmoFleet asks Home Assistant for the user and the password and stores neither.")
	}
	if cause := h.brokerCause(b.URL, ""); cause != "" {
		return view("danger", "Not connected", cause+" Check that the Mosquitto broker app is running.")
	}
	if h.d.MQTT != nil && h.d.MQTT() == "connected" {
		return view("ok", "Connected to "+host, "The user and the password come from Home Assistant and are not stored. A new password there is picked up within a minute.")
	}
	return view("neutral", "Connecting to "+host, "The user and the password come from Home Assistant and are not stored.")
}

// brokerHostPort is the broker of a URL as host:port, without the scheme.
func brokerHostPort(raw string) string {
	m := sysMQTTOf(raw)
	if m.Host == "" {
		return ""
	}
	return net.JoinHostPort(m.Host, m.Port)
}

// dropUnusedBroker removes the typed broker from a form that chooses another source: its fields are hidden then, and
// what they hold must neither be saved nor refused. "No MQTT" without a typed broker is what is stored already.
func (h *handler) dropUnusedBroker(values, extra map[string]string) {
	source, ok := values["MQTT_SOURCE"]
	if !ok || source == config.MQTTSourceManual {
		return
	}
	for _, k := range typedBrokerKeys {
		delete(values, k)
	}
	for _, k := range mqttPartKeys {
		delete(extra, k)
	}
	if stored := h.storedValue("MQTT_SOURCE"); source == config.MQTTSourceOff && sourceShown(stored, h.storedMQTTURL()) == source {
		delete(values, "MQTT_SOURCE")
	}
}

// typedBrokerKeys are the rows of the Broker card that belong to a typed broker.
var typedBrokerKeys = []string{"MQTT_URL", "MQTT_CA", "MQTT_USER", "MQTT_PASSWORD"}

// noBrokerPasswordWhy is why the broker password cannot be given to devices.
func (h *handler) noBrokerPasswordWhy() string {
	if h.mqttSettings().MQTTSource == config.MQTTSourceHomeAssistant {
		return "TasmoFleet’s login at the Home Assistant broker is its own; no device has it. Enter the devices’ passwords, or let TasmoFleet take them from backups."
	}
	return "Set the broker password under Broker first: it is what TasmoFleet would send."
}

// brokerSourceOptions are the segments of the choice.
func brokerSourceOptions(source string) []ui.Option {
	out := make([]ui.Option, 0, 3)
	for _, v := range config.MQTTSources() {
		out = append(out, ui.Option{Value: v, Label: sysEnumLabel("MQTT_SOURCE", v), Checked: v == source})
	}
	return out
}

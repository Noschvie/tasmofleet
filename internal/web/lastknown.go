package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hellwand/tasmofleet/internal/backup"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
	"github.com/hellwand/tasmofleet/internal/settings"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// The Settings tab of a device that cannot be asked now, offline (#1201) or on limited firmware (#1614): what
// TasmoFleet knows about its settings, read-only, with where it is from and how old it is.

// lastKnown is that view. Without Cards nothing is known; At is zero when the age of what is known is not.
type lastKnown struct {
	Why   string // why nothing can be changed now
	Cards []lastKnownCard
	At    time.Time
	Words string // "3 days ago"
	// FromBackup: the values are from the newest readable backup, else from memory. Took is what took it (" (Scheduled)").
	FromBackup bool
	Took       string
	Backups    string // the Backups tab
	// Newer is how old the values are that were read after that backup and are shown in place of its own; "" for none.
	Newer string
}

type lastKnownCard struct {
	ID, Name string
	Col      int // the column stack, as in settingsGroup
	Rows     []ui.KVRow
}

// knownValues are settings by command name, as the form's fields name them, and what the form has no field for.
type knownValues struct {
	V           map[string]string
	Names       []string // the friendly names, "" for one that is not set
	Client      string
	Password    string // "Set" or "Not set", never the value
	TLS         string
	GroupTopics []string
	SSIDs       []string
	NTP         []string
	Static      bool // the device has a fixed address: IP, Gateway, Subnet, DNS
	IPKnown     bool // Static says something
	IP          string
	Gateway     string
	Subnet      string
	DNS         []string
}

// newestDecoded opens the newest decoded backup of a device; false when there is no usable one. A copy an older decoder
// made is passed over, as the policy does: its values may be wrong. So is one that cannot be read, for the one before it.
func (h *handler) newestDecoded(ctx context.Context, id model.DeviceID) ([]byte, model.Backup, bool) {
	if h.d.Backups == nil {
		return nil, model.Backup{}, false
	}
	list, err := h.d.Backups.List(ctx, id)
	if err != nil {
		h.log.WarnContext(ctx, "newest decoded backup: list", "device", id, "err", err)
		return nil, model.Backup{}, false
	}
	list = slices.DeleteFunc(slices.Clone(list), func(b model.Backup) bool {
		return b.DeviceID != id || b.Kind != model.BackupDecoded || backup.DecodedByOlder(b)
	})
	slices.SortFunc(list, func(a, b model.Backup) int { return b.TakenAt.Compare(a.TakenAt) })
	for _, b := range list {
		doc, _, err := h.d.Backups.Open(ctx, b.ID)
		if err == nil && !json.Valid(doc) {
			err = errors.New("not JSON")
		}
		if err == nil {
			return doc, b, true
		}
		if ctx.Err() != nil {
			break
		}
		h.log.WarnContext(ctx, "newest decoded backup: unreadable", "backup", b.ID, "err", err)
	}
	return nil, model.Backup{}, false
}

// knownFromDecoded reads a decoded backup (decode-config JSON); false when it is none.
func knownFromDecoded(doc []byte) (knownValues, bool) {
	var d struct {
		Host   *string  `json:"mqtt_host"`
		Names  []string `json:"friendlyname"`
		Client string   `json:"mqtt_client"`
		Pwd    *string  `json:"mqtt_pwd"`
		Group  string   `json:"mqtt_grptopic"`
		Group2 []string `json:"mqtt_grptopic2"`
		SSID   []string `json:"sta_ssid"`
		NTP    []string `json:"ntp_server"`
		IP     []string `json:"ip_address"` // address, gateway, subnet, DNS 1, DNS 2; the address is 0.0.0.0 with DHCP
		Flag4  struct {
			TLS *int `json:"mqtt_tls"`
		} `json:"flag4"`
	}
	if json.Unmarshal(doc, &d) != nil || d.Host == nil {
		return knownValues{}, false
	}
	k := knownValues{V: policy.ValuesFromDecoded(doc), Names: d.Names, Client: d.Client, GroupTopics: setOnly(append([]string{d.Group}, d.Group2...)), SSIDs: setOnly(d.SSID), NTP: setOnly(d.NTP)}
	if d.Pwd != nil {
		k.Password = "Not set"
		if *d.Pwd != "" {
			k.Password = "Set"
		}
	}
	if d.Flag4.TLS != nil {
		k.TLS = onOff(strconv.Itoa(*d.Flag4.TLS))
	}
	if len(d.IP) >= 4 {
		k.IPKnown = true
		if ip := setOnly(d.IP[:1]); len(ip) > 0 {
			k.Static, k.IP, k.Gateway, k.Subnet, k.DNS = true, d.IP[0], d.IP[1], d.IP[2], setOnly(d.IP[3:])
		}
	}
	return k, true
}

// knownFromMemory is what is known without a backup: the last settings read of this run and what the device reported
// about itself. The time is that of the oldest part that has one; the broker and the relay names have none, so the page
// says "or earlier".
func (h *handler) knownFromMemory(d model.Device) (knownValues, time.Time) {
	k := knownValues{V: map[string]string{}, Names: d.RelayNames, GroupTopics: d.GroupTopics()}
	at := d.Net.ReadAt
	if !at.IsZero() {
		k.SSIDs = setOnly([]string{d.Net.SSID})
		k.V["Hostname"] = d.Net.Hostname
	}
	if d.MQTTHost != "" {
		k.V["MqttHost"], k.V["MqttPort"] = d.MQTTHost, strconv.Itoa(d.MQTTPort)
	}
	older := func(t time.Time) {
		if !t.IsZero() && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	if len(k.GroupTopics) > 0 {
		older(d.GroupTopicReadAt)
		older(d.MoreGroupTopicsReadAt)
	}
	if snap, ok := h.d.Settings.Last(d.ID); ok {
		k.take(snap)
		older(snap.At)
	}
	return k, at
}

// take puts the values of a settings read in place of the ones k has.
func (k *knownValues) take(snap settings.Snapshot) {
	for key, v := range snap.Values {
		k.V[key] = v
	}
	if _, read := snap.Values["NtpServer1"]; read {
		k.NTP = setOnly([]string{snap.Values["NtpServer1"], snap.Values["NtpServer2"], snap.Values["NtpServer3"]})
	}
	if _, read := snap.Values["FriendlyName1"]; read {
		k.Names = nil
		for i := 1; i <= friendlyKeys; i++ {
			k.Names = append(k.Names, snap.Values["FriendlyName"+strconv.Itoa(i)])
		}
	}
}

// setOnly drops the entries that are not set: empty, or the address 0.0.0.0.
func setOnly(in []string) []string {
	return slices.DeleteFunc(slices.Clone(in), func(s string) bool { return s == "" || s == "0.0.0.0" })
}

func onOff(v string) string {
	switch v {
	case "0":
		return "Off"
	case "1":
		return "On"
	}
	return v
}

// lastKnownOf builds the view; why is the reason nothing can be changed.
func (h *handler) lastKnownOf(ctx context.Context, d model.Device, why string) *lastKnown {
	p := &lastKnown{Why: why, Backups: devPath(d.ID, "/backups")}
	var k knownValues
	ok := false
	if doc, b, found := h.newestDecoded(ctx, d.ID); found {
		if k, ok = knownFromDecoded(doc); ok {
			p.At, p.FromBackup = b.TakenAt, true
			if s := triggerShort(b.Trigger); s != "" {
				p.Took = " (" + s + ")"
			}
			if snap, read := h.d.Settings.Last(d.ID); read && snap.At.After(b.TakenAt) { // a change since the backup must show
				k.take(snap)
				p.Newer = newReadAge(h.d.Clock.Now(), snap.At).Words
			}
		}
	}
	if !ok {
		k, p.At = h.knownFromMemory(d)
	}
	if !p.At.IsZero() {
		p.Words = newReadAge(h.d.Clock.Now(), p.At).Words
	}
	p.Cards = k.cards(d, h.relaysOf(d))
	return p
}

// cards lays the values out like the form: the same cards, order and words. A value that is not known has no row, one
// that is known to be empty says so.
func (k knownValues) cards(d model.Device, relays int) []lastKnownCard {
	field := func(key string, mono bool) []ui.KVRow {
		v, ok := k.V[key]
		if !ok {
			return nil
		}
		f, _ := settings.Lookup(key)
		switch f.Kind {
		case settings.KindToggle:
			v = onOff(v)
			if key == "SetOption19" { // on stops the announcement, and the form's help that says so is not here
				v = map[string]string{"On": "Stopped", "Off": "Announced"}[v]
			}
		case settings.KindSelect:
			for _, o := range f.Options {
				if o.Value == v {
					v = o.Label
				}
			}
		case settings.KindText, settings.KindNumber, settings.KindPassword:
			if key == "FullTopic" && v == "" {
				v = "%prefix%/%topic%/" // what Tasmota uses then
			}
		}
		return []ui.KVRow{{Key: settingsWords[key].Label, Value: cmp.Or(v, "Not set"), Mono: mono && v != "", Soft: mono && v != ""}}
	}
	text := func(key, v string) []ui.KVRow {
		if v == "" {
			return nil
		}
		return []ui.KVRow{{Key: key, Value: v}}
	}
	mono := func(key, v string) []ui.KVRow {
		if v == "" {
			return nil
		}
		return []ui.KVRow{{Key: key, Value: v, Mono: true, Soft: true}}
	}
	names := []ui.KVRow{}
	for i, n := range k.Names {
		if n == "" && i > 0 {
			continue
		}
		label := "Friendly name " + strconv.Itoa(i+1)
		if i == 0 && relays == 1 {
			label = "Friendly name"
		}
		names = append(names, ui.KVRow{Key: label, Value: cmp.Or(n, "Not set")})
	}
	var address []ui.KVRow
	switch {
	case k.Static:
		address = mono("IP address (fixed)", k.IP)
	case k.IPKnown:
		address = text("IP address", "From the network (DHCP)")
	}
	last := d.Net.IP
	if last == k.IP {
		last = ""
	}
	var broker string // the one the device reported, which may be newer than the backup
	if d.MQTTHost != "" && (d.MQTTHost != k.V["MqttHost"] || strconv.Itoa(d.MQTTPort) != k.V["MqttPort"]) {
		broker = d.MQTTHost + ":" + strconv.Itoa(d.MQTTPort)
	}
	cards := []lastKnownCard{
		{ID: "mqtt", Name: "MQTT", Rows: slices.Concat(field("SetOption3", false), field("MqttHost", true), field("MqttPort", true), mono("Last reported broker", broker), text("Encrypted (TLS)", k.TLS), field("MqttUser", true), text("MQTT password", k.Password),
			mono("MQTT client", k.Client), field("Topic", true), field("FullTopic", true), mono("Group topic", strings.Join(k.GroupTopics, ", ")))},
		{ID: "network", Name: "Network", Rows: slices.Concat(field("Hostname", true), address, mono("Gateway", k.Gateway), mono("Subnet mask", k.Subnet), mono("DNS servers", strings.Join(k.DNS, ", ")),
			mono("Last reported address", last), text("Wi-Fi network", strings.Join(k.SSIDs, ", ")), field("TelePeriod", true))},
		{ID: namesCardID, Name: "Names", Col: 1, Rows: names},
		{ID: "time", Name: "Time", Col: 1, Rows: slices.Concat(field("Timezone", true), mono("Time servers", strings.Join(k.NTP, ", ")))},
		{ID: "power", Name: "Power", Col: 1, Rows: slices.Concat(field("PowerOnState", false), field("SaveData", true))},
		{ID: "advanced", Name: "Advanced Tasmota options", Col: 1, Rows: slices.Concat(field("SetOption4", false), field("SetOption19", false), field("SetOption0", false))},
	}
	return slices.DeleteFunc(cards, func(c lastKnownCard) bool { return len(c.Rows) == 0 })
}

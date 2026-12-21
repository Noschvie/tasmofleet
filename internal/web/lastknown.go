package web

import (
	"cmp"
	"context"
	"encoding/json"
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

// lastKnown is that view. At is zero when nothing is known.
type lastKnown struct {
	Why   string // why nothing can be changed now
	Cards []lastKnownCard
	At    time.Time
	Words string // "3 days ago"
	// FromBackup: the values are from the newest readable backup, else from memory. Took is what took it (" (Scheduled)").
	FromBackup bool
	Took       string
	Backups    string // the Backups tab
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
// made is passed over, as the policy does: its values may be wrong.
func (h *handler) newestDecoded(ctx context.Context, id model.DeviceID) ([]byte, model.Backup, bool) {
	if h.d.Backups == nil {
		return nil, model.Backup{}, false
	}
	list, err := h.d.Backups.List(ctx, id)
	if err != nil {
		h.log.WarnContext(ctx, "newest decoded backup: list", "device", id, "err", err)
		return nil, model.Backup{}, false
	}
	var newest model.Backup
	for _, b := range list {
		if b.DeviceID == id && b.Kind == model.BackupDecoded && !backup.DecodedByOlder(b) && b.TakenAt.After(newest.TakenAt) {
			newest = b
		}
	}
	if newest.ID == 0 {
		return nil, newest, false
	}
	doc, _, err := h.d.Backups.Open(ctx, newest.ID)
	if err != nil {
		h.log.WarnContext(ctx, "newest decoded backup: unreadable", "backup", newest.ID, "err", err)
		return nil, newest, false
	}
	return doc, newest, true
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
// about itself. The time is that of the oldest part, so the page never says a value is newer than it is.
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
	if snap, ok := h.d.Settings.Last(d.ID); ok {
		for key, v := range snap.Values {
			k.V[key] = v
		}
		k.NTP = setOnly([]string{snap.Values["NtpServer1"], snap.Values["NtpServer2"], snap.Values["NtpServer3"]})
		if _, read := snap.Values["FriendlyName1"]; read {
			k.Names = nil
			for i := 1; i <= friendlyKeys; i++ {
				k.Names = append(k.Names, snap.Values["FriendlyName"+strconv.Itoa(i)])
			}
		}
		if at.IsZero() || snap.At.Before(at) {
			at = snap.At
		}
	}
	return k, at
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
		}
	}
	if !ok {
		k, p.At = h.knownFromMemory(d)
	}
	if p.At.IsZero() {
		return p
	}
	p.Words = newReadAge(h.d.Clock.Now(), p.At).Words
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
		case settings.KindSelect:
			for _, o := range f.Options {
				if o.Value == v {
					v = o.Label
				}
			}
		case settings.KindText, settings.KindNumber, settings.KindPassword:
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
	cards := []lastKnownCard{
		{ID: "mqtt", Name: "MQTT", Rows: slices.Concat(field("SetOption3", false), field("MqttHost", true), field("MqttPort", true), text("Encrypted (TLS)", k.TLS), field("MqttUser", true), text("MQTT password", k.Password),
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

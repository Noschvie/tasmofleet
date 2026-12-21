package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hellwand/tasmofleet/internal/backup"
	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// The comparison of two devices (#1202): the newest decoded backup of each, so a device that is offline, or was taken
// down, can be compared with one that works. Nothing is read from a device.

const compareDevicesPath = "/devices/compare"

// compareDevicesHref is the comparison of one device with another one still to be chosen.
func compareDevicesHref(base string, a model.DeviceID) string {
	return base + compareDevicesPath + "?a=" + devStr(a)
}

// compareSide is one of the two devices.
type compareSide struct {
	ID    model.DeviceID // 0: not chosen yet
	Name  string
	At    time.Time // of the backup; zero without a readable one
	Words string    // "3 days ago"
	Href  string    // its Backups tab
}

type compareDevicesView struct {
	Base    string
	Sub     string
	Options []compareDeviceOption
	Sides   [2]compareSide
	All     bool // also the settings that are the same
	Own     bool // also what is a device's own (backup.IsPerDevice)
	Unified bool
	NAll    int    // settings compared, without the hidden own ones
	NOwn    int    // of the device's own ones, how many differ
	Hiding  bool   // free-text bodies are hidden for this role
	Missing string // why there is nothing to compare; "" when there is
	Diff    ui.DiffData
	None    string // the text instead of an empty table
}

type compareDeviceOption struct {
	ID    model.DeviceID
	Label string
}

// compareDevicesPost is the device list's "Compare settings": the ticked ids come from a POST form, the page is a GET.
func (h *handler) compareDevicesPost(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	var ids []string
	for _, id := range r.PostForm["id"] {
		if !slices.Contains(ids, id) { // the list posts a device's row and its card
			ids = append(ids, id)
		}
	}
	q := url.Values{}
	for i, key := range []string{"a", "b"} {
		if i < len(ids) {
			q.Set(key, ids[i])
		}
	}
	redirect(w, r, compareDevicesPath+"?"+q.Encode())
}

func (h *handler) compareDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := h.d.Inventory.List(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	slices.SortStableFunc(devs, func(a, b model.Device) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	q := r.URL.Query()
	v := h.view(r, "Compare devices", "devices", nil)
	v.Crumbs = []ui.Crumb{{Label: "Compare devices"}}
	p := compareDevicesView{Base: v.Base, All: q.Get("all") == "1", Own: q.Get("own") == "1", Unified: q.Get("view") == "unified", Hiding: !v.IsAdmin}
	names := map[string]int{}
	for _, d := range devs {
		names[d.Name]++
	}
	for _, d := range devs {
		label := d.Name
		if names[d.Name] > 1 { // two devices of one name are told apart by their address
			label += " (" + d.Address + ")"
		}
		p.Options = append(p.Options, compareDeviceOption{ID: d.ID, Label: label})
	}
	for i, key := range []string{"a", "b"} {
		raw := q.Get(key)
		if raw == "" {
			continue
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		at := slices.IndexFunc(devs, func(d model.Device) bool { return d.ID == model.DeviceID(id) })
		if err != nil || at < 0 {
			h.notFound(w, r)
			return
		}
		p.Sides[i] = compareSide{ID: devs[at].ID, Name: p.Options[at].Label, Href: v.Base + devPath(devs[at].ID, "/backups")}
	}
	if err := h.compareInto(r, &p); err != nil {
		h.fail(w, r, err)
		return
	}
	h.show(w, r, http.StatusOK, "compare", v, compareDevicesPage(p))
}

// compareInto reads the two backups and fills the view.
func (h *handler) compareInto(r *http.Request, p *compareDevicesView) error {
	a, b := &p.Sides[0], &p.Sides[1]
	switch {
	case a.ID == 0 || b.ID == 0:
		p.Missing = "Choose two devices."
		return nil
	case a.ID == b.ID:
		p.Missing = "Choose two different devices. The backups of one device are compared on its Backups tab."
		return nil
	}
	var docs [2][]byte
	var without []string
	for i := range p.Sides {
		s := &p.Sides[i]
		doc, bk, ok := h.newestDecoded(r.Context(), s.ID)
		if !ok {
			without = append(without, s.Name)
			continue
		}
		docs[i], s.At, s.Words = doc, bk.TakenAt, newReadAge(h.d.Clock.Now(), bk.TakenAt).Words
	}
	if len(without) > 0 {
		p.Missing = strings.Join(without, " and ") + " " + noun(len(without), "has", "have") + " no decoded backup that can be used. A backup is decoded when the decoder is installed and not older than the firmware; About shows its version."
		return nil
	}
	changes, err := backup.Compare(docs[0], docs[1])
	if err != nil {
		return err
	}
	if p.Hiding {
		changes = backup.HideBodies(changes)
	}
	var shown []backup.Change
	differ := 0
	for _, c := range changes {
		own := backup.IsPerDevice(c.Path)
		if own && !c.Same {
			p.NOwn++
		}
		if own && !p.Own {
			continue
		}
		p.NAll++
		if !c.Same {
			differ++
		}
		if p.All || !c.Same {
			shown = append(shown, c)
		}
	}
	p.Sub = fmt.Sprintf("%d of %s differ", differ, plural(p.NAll, "setting"))
	if len(shown) == 0 {
		p.None = "These two devices have the same settings."
		if p.NOwn > 0 { // hidden here: with Own on, they would be rows
			p.None = "These two devices have the same settings, apart from " + plural(p.NOwn, "difference") + " in names, addresses and counters."
		}
	}
	p.Diff = ui.DiffData{OldSide: a.Name, NewSide: b.Name, OldAt: a.At, NewAt: b.At, Unified: p.Unified, Rows: deviceDiffRows(shown)}
	return nil
}

// deviceDiffRows is diffRows in the words for two devices: nothing was changed or removed, the two are different.
func deviceDiffRows(cs []backup.Change) []ui.DiffRow {
	rows := diffRows(cs)
	for i := range rows {
		switch rows[i].New {
		case "(removed)":
			rows[i].New = "(absent)"
		case "secret value changed (not shown)":
			rows[i].New = "different secret (not shown)"
		case "text changed (visible to admins only)":
			rows[i].New = "different text (visible to admins only)"
		}
	}
	return rows
}

package hassupervisor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/clock"
)

// Why (#444): the comparison decides whether the headers that name an administrator can be believed. A plain string
// comparison puts 2026.9 above 2026.10, and a version nobody can read must not pass.
func TestAtLeast(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"2026.10.4": true, "2026.10.10": true, "2026.12.0": true, "2027.1.0": true, "2026.10.4.dev0412": true, "99.9.9dev": false,
		"2026.10.3": false, "2026.9.9": false, "2025.12.9": false, "": false, "2026.10": false, "dev": false, "2026.x.4": false, "2026.10.dev": false, "2026.-1.4": false,
	} {
		if got := AtLeast(v, MinVersion); got != want {
			t.Errorf("AtLeast(%q) = %v, want %v", v, got, want)
		}
	}
	if AtLeast("2026.10.4", "soon") {
		t.Error("an unreadable minimum lets everything in")
	}
}

type testClock struct {
	clock.Real
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }

type fakeSupervisor struct {
	*httptest.Server
	body  atomic.Value
	asked atomic.Int32
}

func newFake(t *testing.T, body string) *fakeSupervisor {
	t.Helper()
	f := &fakeSupervisor{}
	f.body.Store(body)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.asked.Add(1)
		if r.URL.Path != "/info" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, f.body.Load().(string)) // test response
	}))
	t.Cleanup(f.Close)
	return f
}

// Why: an answer without a version, a refusal or a page of something else must be an error, never an empty version that
// some later code reads as fine.
func TestVersion(t *testing.T) {
	t.Parallel()
	f := newFake(t, `{"result":"ok","data":{"supervisor":"2026.12.0","homeassistant":"2026.12.1"}}`)
	if v, err := New(f.URL, "tok").Version(t.Context()); err != nil || v != "2026.12.0" {
		t.Errorf("%q, %v", v, err)
	}
	if v, err := New(f.URL, "wrong").Version(t.Context()); err == nil {
		t.Errorf("a refused token gives %q", v)
	}
	for _, body := range []string{`{"result":"ok","data":{}}`, "<html>"} {
		f.body.Store(body)
		if v, err := New(f.URL, "tok").Version(t.Context()); err == nil {
			t.Errorf("%s gives %q", body, v)
		}
	}
	for _, base := range []string{"http://127.0.0.1:1", "http://bad host"} {
		if _, err := New(base, "tok").Version(t.Context()); err == nil {
			t.Errorf("%s: no error", base)
		}
	}
}

// Why: a person who sees "update the Supervisor" updates it and reloads the page; that must work without a restart of
// the app, and a page that is reloaded all the time must not ask the Supervisor each time.
func TestGateNoticesAnUpdateAndAsksRarely(t *testing.T) {
	t.Parallel()
	f := newFake(t, `{"data":{"supervisor":"2026.9.1"}}`)
	clk := &testClock{now: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)}
	g := NewGate(New(f.URL, "tok"), clk)
	for i := range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		if i == 0 {
			cancel() // the tab that asks first is closed: its answer must still be good for everybody
		}
		if a := g.Check(ctx); a.OK || a.Version != "2026.9.1" || a.Err != nil || a.Fresh != (i == 0) {
			t.Fatalf("an old Supervisor, request %d: %+v", i, a)
		}
		cancel()
	}
	if n := f.asked.Load(); n != 1 {
		t.Errorf("asked %d times within 10 seconds", n)
	}
	f.body.Store(`{"data":{"supervisor":"2026.12.0"}}`)
	clk.now = clk.now.Add(askEvery)
	if a := g.Check(t.Context()); !a.OK {
		t.Errorf("the update is not noticed: %+v", a)
	}
	f.body.Store("restarting")
	clk.now = clk.now.Add(askAgain)
	if a := g.Check(t.Context()); !a.OK || a.Err != nil {
		t.Errorf("a Supervisor that restarts locks the administrators out: %+v", a)
	}
	f.body.Store(`{"data":{"supervisor":"2026.9.1"}}`)
	clk.now = clk.now.Add(askAgain)
	if a := g.Check(t.Context()); a.OK {
		t.Error("a Supervisor put back to an old version is still believed")
	}
}

// Why: the request carries the app's token. A redirect must not take it anywhere, nor may what stands there answer.
func TestARedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	f := newFake(t, `{"data":{"supervisor":"2026.12.0"}}`)
	away := httptest.NewServer(http.RedirectHandler(f.URL+"/info", http.StatusFound))
	defer away.Close()
	if v, err := New(away.URL, "tok").Version(t.Context()); err == nil || f.asked.Load() != 0 {
		t.Errorf("%q, %v, the other server was asked %d times", v, err, f.asked.Load())
	}
}

// Why (#1625): "no broker app" must be told apart from "no answer" (the first turns MQTT off, the second keeps the
// connection), and no error may repeat the answer, which holds the broker's password.
func TestMQTT(t *testing.T) {
	t.Parallel()
	const ok = `{"result":"ok","data":{"host":"core-mosquitto","port":1883,"ssl":false,"protocol":"3.1.1","username":"addons","password":"s3cret","addon":"core_mosquitto"}}`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   MQTT
		none   bool
		fails  bool
	}{
		"offered":      {200, ok, MQTT{Host: "core-mosquitto", Port: 1883, Username: "addons", Password: "s3cret"}, false, false},
		"none":         {400, `{"result":"error","message":"Service not enabled"}`, MQTT{}, true, true},
		"no access":    {403, `{"result":"error","message":"No access to mqtt service!"}`, MQTT{}, false, true},
		"other 400":    {400, `{"result":"error","message":"s3cret"}`, MQTT{}, false, true},
		"restarting":   {502, `bad gateway s3cret`, MQTT{}, false, true},
		"no host":      {200, `{"result":"ok","data":{"port":1883,"password":"s3cret"}}`, MQTT{}, false, true},
		"broken":       {200, `{"data":{"host":"h","port":"s3cret"}}`, MQTT{}, false, true},
		"port too big": {200, `{"data":{"host":"h","port":70000,"password":"s3cret"}}`, MQTT{}, false, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/services/mqtt" || r.Header.Get("Authorization") != "Bearer tok" {
				t.Errorf("%s: asked %s", name, r.URL.Path)
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body) // test response
		}))
		got, err := New(srv.URL, "tok").MQTT(t.Context())
		srv.Close()
		if got != tc.want || (err != nil) != tc.fails || errors.Is(err, ErrNoMQTT) != tc.none {
			t.Errorf("%s: %+v %v", name, got.Host, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: the error repeats the answer: %v", name, err)
		}
	}
}

// Why (#1803): the setup turns this answer into the networks TasmoFleet may talk to and the address devices download
// from. The primary interface has to come first (its address is the one people know), and what is off, unplugged or not
// IPv4 must not be offered.
func TestNetworkAndHostPort(t *testing.T) {
	t.Parallel()
	var body atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if body.Load().(string) == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, body.Load().(string)) // test response
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")

	body.Store(`{"data":{"interfaces":[
		{"enabled":true,"connected":true,"primary":false,"ipv4":{"address":["10.0.5.4/24"]}},
		{"enabled":false,"connected":true,"primary":false,"ipv4":{"address":["10.0.6.4/24"]}},
		{"enabled":true,"connected":false,"primary":false,"ipv4":{"address":["10.0.7.4/24"]}},
		{"enabled":true,"connected":true,"primary":true,"ipv4":{"address":["nonsense","fd00::1/64","192.168.1.10/24"]}},
		{"enabled":true,"connected":true,"primary":false,"ipv4":null}]}}`)
	n, err := c.Network(t.Context())
	if err != nil || n.Host.String() != "192.168.1.10" || len(n.Networks) != 2 || n.Networks[0].String() != "192.168.1.0/24" || n.Networks[1].String() != "10.0.5.0/24" {
		t.Errorf("%+v %v", n, err)
	}
	body.Store(`{"data":{"interfaces":[]}}`)
	if _, err := c.Network(t.Context()); err == nil {
		t.Error("no address is no answer")
	}

	body.Store(`{"data":{"network":{"80/tcp":8092,"8080/tcp":null}}}`)
	for port, want := range map[string]int{"80/tcp": 8092, "8080/tcp": 0, "99/tcp": 0} {
		if got, err := c.HostPort(t.Context(), port); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", port, got, err, want)
		}
	}
	body.Store("")
	if _, err := c.Network(t.Context()); err == nil {
		t.Error("a refused question must be an error")
	}
	if _, err := c.HostPort(t.Context(), "80/tcp"); err == nil {
		t.Error("a refused question must be an error")
	}
}

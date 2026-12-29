// Package hassupervisor asks the Home Assistant Supervisor, inside a Home Assistant app only (#444). It is one
// of the few places that make outbound requests: to the fixed host "supervisor" on Home Assistant's own network,
// with the token the Supervisor gave the app, no proxy, no redirects.
package hassupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hellwand/tasmofleet/internal/clock"
)

// URL is the Supervisor's API as every app reaches it.
const URL = "http://supervisor"

// MinVersion is the oldest Supervisor that strips the X-Remote-User-Groups a client sent and sets its own. Behind an
// older one a user could claim to be an administrator.
const MinVersion = "2026.10.4"

const (
	askTimeout = 5 * time.Second
	askEvery   = 10 * time.Second // while the answer is no: an updated Supervisor is noticed without a restart
	askAgain   = time.Hour        // after a yes: a Supervisor can be put back to an older version while the app runs
	maxAnswer  = 64 << 10
)

// Client asks the Supervisor's API.
type Client struct {
	base, token string
	http        *http.Client
}

// New returns a client for base (URL outside tests) and the app's SUPERVISOR_TOKEN.
func New(base, token string) *Client {
	return &Client{base: base, token: token, http: &http.Client{
		Timeout:       askTimeout,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// refusal is an answer of the Supervisor other than 200. Its text names the path and the status only: a body is never
// repeated, since the one of /services/mqtt holds a password.
type refusal struct {
	path, status string
	code         int
	message      string // the Supervisor's own words, for the caller's decision, never for a log
}

func (e *refusal) Error() string { return "supervisor: GET " + e.path + ": " + e.status }

// get reads the data of GET path into data.
func (c *Client) get(ctx context.Context, path string, data any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("supervisor: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read to the limit below
	body := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode != http.StatusOK {
		var a struct {
			Message string `json:"message"`
		}
		_ = body.Decode(&a) // an answer without a readable message is still a refusal
		return &refusal{path: path, status: resp.Status, code: resp.StatusCode, message: a.Message}
	}
	a := struct {
		Data any `json:"data"`
	}{Data: data}
	if err := body.Decode(&a); err != nil {
		return fmt.Errorf("supervisor: GET %s: %w", path, err)
	}
	return nil
}

// Version is the Supervisor's version. GET /info needs no permission in the app's config.yaml.
func (c *Client) Version(ctx context.Context) (string, error) {
	var a struct {
		Supervisor string `json:"supervisor"`
	}
	if err := c.get(ctx, "/info", &a); err != nil {
		return "", err
	}
	if a.Supervisor == "" {
		return "", errors.New("supervisor: GET /info names no version")
	}
	return a.Supervisor, nil
}

// MQTT is the broker that a Home Assistant app (the Mosquitto broker app) offers to the other apps, with the login the
// Supervisor hands out. The password is not the one of any device.
type MQTT struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	SSL      bool   `json:"ssl"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// ErrNoMQTT: no app offers a broker (the Mosquitto broker app is not installed or was never started).
var ErrNoMQTT = errors.New("supervisor: no app offers an MQTT broker")

// MQTT asks for the broker. It needs "services: [mqtt:want]" in the app's config.yaml. The Supervisor keeps the entry
// while the broker app is stopped, so an answer does not mean that the broker runs.
func (c *Client) MQTT(ctx context.Context) (MQTT, error) {
	var m MQTT
	err := c.get(ctx, "/services/mqtt", &m)
	var no *refusal
	if errors.As(err, &no) && no.code == http.StatusBadRequest && strings.Contains(strings.ToLower(no.message), "not enabled") {
		return MQTT{}, ErrNoMQTT
	}
	if err != nil {
		return MQTT{}, err
	}
	if m.Host == "" || m.Port < 1 || m.Port > 65535 {
		return MQTT{}, errors.New("supervisor: GET /services/mqtt names no usable broker")
	}
	return m, nil
}

// Network is Home Assistant's own place in the network: its address and the IPv4 networks it is connected to, the
// primary interface first. An app sees only the container network itself. It needs "hassio_api: true".
type Network struct {
	Host     netip.Addr
	Networks []netip.Prefix
}

// Network asks for the network of the machine that Home Assistant runs on.
func (c *Client) Network(ctx context.Context) (Network, error) {
	var a struct {
		Interfaces []struct {
			Enabled   bool `json:"enabled"`
			Connected bool `json:"connected"`
			Primary   bool `json:"primary"`
			IPv4      struct {
				Address []string `json:"address"`
			} `json:"ipv4"`
		} `json:"interfaces"`
	}
	if err := c.get(ctx, "/network/info", &a); err != nil {
		return Network{}, err
	}
	var n Network
	for _, primary := range []bool{true, false} {
		for _, i := range a.Interfaces {
			if i.Primary != primary || !i.Enabled || !i.Connected {
				continue
			}
			for _, text := range i.IPv4.Address {
				p, err := netip.ParsePrefix(text)
				if err != nil || !p.Addr().Is4() {
					continue
				}
				if !n.Host.IsValid() {
					n.Host = p.Addr()
				}
				n.Networks = append(n.Networks, p.Masked())
			}
		}
	}
	if !n.Host.IsValid() {
		return Network{}, errors.New("supervisor: GET /network/info names no IPv4 address")
	}
	return n, nil
}

// HostPort is the port of the Home Assistant machine that leads to the app's container port ("80/tcp"), 0 when the
// administrator switched it off.
func (c *Client) HostPort(ctx context.Context, container string) (int, error) {
	var a struct {
		Network map[string]*int `json:"network"`
	}
	if err := c.get(ctx, "/addons/self/info", &a); err != nil {
		return 0, err
	}
	if p := a.Network[container]; p != nil {
		return *p, nil
	}
	return 0, nil
}

// AtLeast compares two versions of the form year.month.patch; what follows the patch number (".dev0412") does not
// count. A version it cannot read is not at least anything.
func AtLeast(version, minimum string) bool {
	v, ok1 := parse(version)
	m, ok2 := parse(minimum)
	if !ok1 || !ok2 {
		return false
	}
	for i := range v {
		if v[i] != m[i] {
			return v[i] > m[i]
		}
	}
	return true
}

func parse(s string) (v [3]int, ok bool) {
	parts := strings.SplitN(s, ".", 4)
	if len(parts) < 3 {
		return v, false
	}
	for i := range v {
		p := parts[i]
		if i == 2 { // "9dev": the development build of 99.9.9
			p = p[:len(p)-len(strings.TrimLeft(p, "0123456789"))]
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// Gate says whether the Supervisor in front of the ingress listener is new enough. It asks on demand, at most every
// 10 seconds while the answer is no and once an hour after a yes. No answer does not end a yes: a Supervisor that
// restarts must not lock the administrators out.
type Gate struct {
	c     *Client
	clock clock.Clock

	mu      sync.Mutex
	asked   time.Time
	version string
	err     error
	ok      bool
}

// NewGate returns a gate that has not asked yet.
func NewGate(c *Client, clk clock.Clock) *Gate { return &Gate{c: c, clock: clk} }

// Answer is what a Check found. Fresh is true for the one request that asked the Supervisor.
type Answer struct {
	OK      bool
	Version string
	Err     error // why the version is unknown
	Fresh   bool
}

// Check returns the current answer and asks the Supervisor when it is due.
func (g *Gate) Check(ctx context.Context) Answer {
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := askEvery
	if g.ok {
		wait = askAgain
	}
	if !g.asked.IsZero() && g.clock.Now().Sub(g.asked) < wait {
		return Answer{OK: g.ok, Version: g.version, Err: g.err}
	}
	// The answer is shared by every request that waits here, so one that is given up must not end it for all.
	version, err := g.c.Version(context.WithoutCancel(ctx))
	g.asked = g.clock.Now()
	if err == nil || !g.ok {
		g.version, g.err = version, err
		g.ok = err == nil && AtLeast(version, MinVersion)
	}
	return Answer{OK: g.ok, Version: g.version, Err: g.err, Fresh: true}
}

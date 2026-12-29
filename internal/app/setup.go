package app

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/hellwand/tasmofleet/internal/discovery"
	"github.com/hellwand/tasmofleet/internal/hassupervisor"
	"github.com/hellwand/tasmofleet/internal/sysconfig"
	"github.com/hellwand/tasmofleet/internal/web"
)

// setupService backs the first-run setup page.
type setupService struct {
	sys   *sysconfig.Service
	addrs func() ([]net.Addr, error)
	ha    *hassupervisor.Client // nil outside a Home Assistant app
}

func newSetupService(sys *sysconfig.Service, ha *hassupervisor.Client) *setupService {
	return &setupService{sys: sys, addrs: net.InterfaceAddrs, ha: ha}
}

// setupAsk bounds the questions to the Supervisor while the setup page waits for its suggestions.
const setupAsk = 3 * time.Second

// firmwareContainerPort is the firmware server's port in the app's config.yaml.
const firmwareContainerPort = "80/tcp"

// Suggest are the values the setup offers; nothing is configured until the admin saves. In a Home Assistant app the
// machine's own interfaces are Home Assistant's internal container network, where no device ever is (#1803): there the
// Supervisor names the real network, and the address the devices reach the firmware server at. Without its answer
// nothing is suggested.
func (s *setupService) Suggest(ctx context.Context) web.SetupSuggestions {
	if s.ha == nil {
		return web.SetupSuggestions{Networks: s.interfaceNetworks()}
	}
	ctx, cancel := context.WithTimeout(ctx, setupAsk)
	defer cancel()
	n, err := s.ha.Network(ctx)
	if err != nil {
		return web.SetupSuggestions{HomeAssistant: true}
	}
	out := web.SetupSuggestions{HomeAssistant: true}
	for _, p := range n.Networks {
		if p.Addr().IsPrivate() && discovery.FitsOneScan(p) && !slices.Contains(out.Networks, p) {
			out.Networks = append(out.Networks, p)
		}
	}
	if port, err := s.ha.HostPort(ctx, firmwareContainerPort); err == nil && port > 0 {
		out.FirmwareURL = "http://" + netip.AddrPortFrom(n.Host, uint16(port)).String() //nolint:gosec // a port of the Supervisor, 1 to 65535
		if port == 80 {
			out.FirmwareURL = "http://" + n.Host.String()
		}
	}
	return out
}

// Done: the setup was finished or skipped (the stored marker), nothing else. Device networks that the environment
// sets do not make a new installation old: NetworksConfigured keeps an upgraded installation that holds devices
// out of the setup. Whether an installation is new is installIsNew in internal/web/setup.go (no marker and no
// device); the networks alone do not decide it (#1693).
func (s *setupService) Done() bool { return s.sys.SetupDone() }

func (s *setupService) Finish(ctx context.Context, actor string) error {
	return s.sys.MarkSetupDone(ctx, actor)
}

func (s *setupService) NetworksConfigured() bool { return len(s.sys.Snapshot().DeviceNetworks) > 0 }

// interfaceNetworks lists the private IPv4 subnets of the machine's own interfaces.
func (s *setupService) interfaceNetworks() []netip.Prefix {
	addrs, err := s.addrs()
	if err != nil {
		return nil
	}
	return privateSubnets(addrs)
}

// privateSubnets turns interface addresses into the private IPv4 networks they
// sit in (never loopback, link-local, public or IPv6 ones), deduplicated. Only a
// network that one scan accepts is suggested (at most /22): the setup ticks the scan
// for what it suggests, and the default Docker bridge (a /16 with no devices on it)
// or a mistyped mask must not put half the private space in the field (#1325).
func privateSubnets(addrs []net.Addr) []netip.Prefix {
	var out []netip.Prefix
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		ones, _ := ipn.Mask.Size()
		if !ip.Is4() || !ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		p := netip.PrefixFrom(ip, ones).Masked()
		if discovery.FitsOneScan(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

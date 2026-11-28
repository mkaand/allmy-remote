package core

import (
	"errors"
	"net/http"
	"net/netip"
)

const proxyClientIPHeader = "X-AllMy-Client-IP"

func trustedProxyIP(raw string) (netip.Addr, error) {
	if raw == "" {
		return netip.Addr{}, nil
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, errors.New("ALLMY_TRUSTED_PROXY_IP must be one private or loopback IP address")
	}
	ip = ip.Unmap()
	if !ip.IsPrivate() && !ip.IsLoopback() {
		return netip.Addr{}, errors.New("ALLMY_TRUSTED_PROXY_IP must be one private or loopback IP address")
	}
	return ip, nil
}

// Reject private, documentation, carrier-grade NAT and other obvious
// non-public ranges. This is not a reachability test.
var nonPublicNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicIPv6 = netip.MustParsePrefix("2000::/3")

// proxyExternalIP accepts a single address from one explicitly trusted
// immediate peer. The isolated reverse proxy MUST overwrite this header
// using its verified client address. Forwarding chains are never consulted.
func proxyExternalIP(r *http.Request, trusted netip.Addr) string {
	if !trusted.IsValid() {
		return ""
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr().Zone() != "" || peer.Addr().Unmap() != trusted {
		return ""
	}
	values := r.Header.Values(proxyClientIPHeader)
	if len(values) != 1 {
		return ""
	}
	ip, err := netip.ParseAddr(values[0])
	if err != nil || ip.Zone() != "" {
		return ""
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !publicIPv6.Contains(ip)) {
		return ""
	}
	for _, network := range nonPublicNetworks {
		if network.Contains(ip) {
			return ""
		}
	}
	return ip.String()
}

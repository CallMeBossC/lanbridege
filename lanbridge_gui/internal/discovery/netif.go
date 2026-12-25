package discovery

import (
	"errors"
	"net"
	"sort"
	"strings"
)

var virtualIfacePrefixes = []string{
	"docker",
	"br-",
	"bridge",
	"veth",
	"wsl",
	"vmnet",
	"vboxnet",
	"tailscale",
	"utun",
	"tun",
	"tap",
	"awdl",
	"llw",
	"anpi",
	"feth",
	"gif",
	"stf",
	"pktap",
	"ap1",
	"virbr",
	"lxcbr",
	"cni",
	"flannel",
	"wg",
	"zt",
	"podman",
	"incusbr",
	"vethernet",
	"vmware",
	"virtualbox",
	"wintun",
	"wireguard",
	"zerotier",
	"clash",
	"mihomo",
	"sing-tun",
	"nordlynx",
	"radmin",
	"hamachi",
}

var virtualIfaceSubstrings = []string{
	"vethernet",
	"hyper-v",
	"virtual",
	"vmware",
	"vbox",
	"wsl",
	"docker",
	"tailscale",
	"zerotier",
	"wireguard",
	"wintun",
	"tap-windows",
	"openvpn",
	"clash",
	"mihomo",
	"loopback",
	"bluetooth",
	"蓝牙",
	"teredo",
	"isatap",
	"npcap",
	"本地连接*",
}

// IfaceCandidate represents a physical network interface and its preferred IPv4 address.
type IfaceCandidate struct {
	Interface net.Interface
	IPv4      net.IP
	IPNet     *net.IPNet
	IsPrivate bool
}

// ListPhysicalInterfaces returns the names of active physical interfaces with IPv4 addresses.
func ListPhysicalInterfaces() []string {
	candidates := findPhysicalCandidates()
	names := make([]string, 0, len(candidates))
	for _, c := range candidates {
		names = append(names, c.Interface.Name)
	}
	return names
}

// SelectBestInterface picks the preferred interface if specified and valid,
// otherwise picks the best physical interface (preferring the default route, then private LAN subnets).
func SelectBestInterface(preferred string) (IfaceCandidate, error) {
	candidates := findPhysicalCandidates()
	if len(candidates) == 0 {
		return IfaceCandidate{}, errors.New("no active physical IPv4 network interface found")
	}

	if preferred != "" {
		for _, c := range candidates {
			if c.Interface.Name == preferred {
				return c, nil
			}
		}
	}

	return candidates[0], nil
}

// PreferredLocalIPv4 returns the best local physical IPv4 address, or nil if unavailable.
func PreferredLocalIPv4(preferred string) net.IP {
	cand, err := SelectBestInterface(preferred)
	if err != nil {
		return nil
	}
	return cand.IPv4
}

// ActiveIPv4Signature returns a stable sorted comma-joined list of active physical IPv4 addresses.
func ActiveIPv4Signature(preferred string) string {
	candidates := findPhysicalCandidates()
	if len(candidates) == 0 {
		return ""
	}
	ips := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if preferred != "" && c.Interface.Name != preferred {
			continue
		}
		ips = append(ips, c.IPv4.String())
	}
	if len(ips) == 0 && preferred != "" {
		for _, c := range candidates {
			ips = append(ips, c.IPv4.String())
		}
	}
	sort.Strings(ips)
	return strings.Join(ips, ",")
}

// SelectedCandidates returns the preferred physical candidate (or all private physical
// candidates, falling back to all physical candidates) for LAN discovery binding.
func SelectedCandidates(preferred string) []IfaceCandidate {
	candidates := findPhysicalCandidates()
	if len(candidates) == 0 {
		return nil
	}
	if preferred != "" {
		for _, c := range candidates {
			if c.Interface.Name == preferred {
				return []IfaceCandidate{c}
			}
		}
	}
	out := make([]IfaceCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.IsPrivate {
			out = append(out, c)
		}
	}
	if len(out) > 0 {
		return out
	}
	return candidates
}

// SelectedInterfaces returns a slice containing the preferred physical interface
// (or all physical interfaces if preferred is empty) for mDNS binding.
func SelectedInterfaces(preferred string) []net.Interface {
	candidates := SelectedCandidates(preferred)
	if len(candidates) == 0 {
		return nil
	}
	out := make([]net.Interface, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.Interface)
	}
	return out
}

// BroadcastAddr computes the IPv4 directed broadcast address for ipNet.
// Returns nil for non-IPv4 networks or point-to-point/host masks (/31, /32).
func BroadcastAddr(ipNet *net.IPNet) net.IP {
	if ipNet == nil || ipNet.IP == nil || ipNet.Mask == nil {
		return nil
	}
	ip4 := ipNet.IP.To4()
	if ip4 == nil {
		return nil
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones >= 31 || len(ipNet.Mask) < 4 {
		return nil
	}
	mask := ipNet.Mask
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	bcast := make(net.IP, net.IPv4len)
	for i := 0; i < net.IPv4len; i++ {
		bcast[i] = ip4[i] | ^mask[i]
	}
	return bcast
}

// IPInCandidatesSubnet reports whether ip is an IPv4 address contained in any candidate's subnet.
func IPInCandidatesSubnet(ip net.IP, candidates []IfaceCandidate) bool {
	if ip == nil || len(candidates) == 0 {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	for _, c := range candidates {
		if c.IPNet != nil && c.IPNet.Contains(ip4) {
			return true
		}
	}
	return false
}

func defaultRouteIPv4() net.IP {
	for _, target := range []string{"8.8.8.8:80", "10.255.255.255:80"} {
		conn, err := net.Dial("udp4", target)
		if err != nil {
			continue
		}
		addr, ok := conn.LocalAddr().(*net.UDPAddr)
		_ = conn.Close()
		if ok && addr != nil && addr.IP != nil {
			if ip4 := addr.IP.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
				return ip4
			}
		}
	}
	return nil
}

func privateIPRank(ip net.IP) int {
	ip4 := ip.To4()
	if ip4 == nil {
		return 3
	}
	if ip4[0] == 192 && ip4[1] == 168 {
		return 0
	}
	if ip4[0] == 10 {
		return 1
	}
	if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
		return 2
	}
	return 3
}

func findPhysicalCandidates() []IfaceCandidate {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var candidates []IfaceCandidate
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if iface.Flags&net.FlagMulticast == 0 && iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		if isVirtualInterface(iface.Name) {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		var bestIP net.IP
		var bestNet *net.IPNet
		bestPrivate := false
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			priv := isPrivateLANIP(ip4)
			if bestIP == nil || (priv && !bestPrivate) {
				ipCopy := make(net.IP, net.IPv4len)
				copy(ipCopy, ip4)
				maskCopy := make(net.IPMask, len(ipNet.Mask))
				copy(maskCopy, ipNet.Mask)
				bestIP = ipCopy
				bestNet = &net.IPNet{IP: ipCopy, Mask: maskCopy}
				bestPrivate = priv
			}
		}

		if bestIP != nil {
			candidates = append(candidates, IfaceCandidate{
				Interface: iface,
				IPv4:      bestIP,
				IPNet:     bestNet,
				IsPrivate: bestPrivate,
			})
		}
	}

	defaultIP := defaultRouteIPv4()
	sort.SliceStable(candidates, func(i, j int) bool {
		di := defaultIP != nil && candidates[i].IPv4.Equal(defaultIP)
		dj := defaultIP != nil && candidates[j].IPv4.Equal(defaultIP)
		if di != dj {
			return di
		}
		if candidates[i].IsPrivate != candidates[j].IsPrivate {
			return candidates[i].IsPrivate
		}
		ri, rj := privateIPRank(candidates[i].IPv4), privateIPRank(candidates[j].IPv4)
		if ri != rj {
			return ri < rj
		}
		return candidates[i].Interface.Name < candidates[j].Interface.Name
	})

	return candidates
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	for _, prefix := range virtualIfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, sub := range virtualIfaceSubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func isPrivateLANIP(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	// 10.0.0.0/8
	if ip4[0] == 10 {
		return true
	}
	// 172.16.0.0/12
	if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
		return true
	}
	// 192.168.0.0/16
	if ip4[0] == 192 && ip4[1] == 168 {
		return true
	}
	return false
}

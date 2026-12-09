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
	"veth",
	"wsl",
	"vmnet",
	"vboxnet",
	"tailscale",
	"utun",
	"tun",
	"tap",
}

// IfaceCandidate represents a physical network interface and its preferred IPv4 address.
type IfaceCandidate struct {
	Interface net.Interface
	IPv4      net.IP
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
// otherwise picks the best physical interface (preferring private LAN subnets).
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

	for _, c := range candidates {
		if c.IsPrivate {
			return c, nil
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

// SelectedInterfaces returns a slice containing the preferred physical interface
// (or all physical interfaces if preferred is empty) for mDNS binding.
func SelectedInterfaces(preferred string) []net.Interface {
	candidates := findPhysicalCandidates()
	if len(candidates) == 0 {
		return nil
	}
	if preferred != "" {
		for _, c := range candidates {
			if c.Interface.Name == preferred {
				return []net.Interface{c.Interface}
			}
		}
	}
	out := make([]net.Interface, 0, len(candidates))
	for _, c := range candidates {
		if c.IsPrivate {
			out = append(out, c.Interface)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, c := range candidates {
		out = append(out, c.Interface)
	}
	return out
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
		if isVirtualInterface(iface.Name) {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		var bestIP net.IP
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
				bestIP = ip4
				bestPrivate = priv
			}
		}

		if bestIP != nil {
			candidates = append(candidates, IfaceCandidate{
				Interface: iface,
				IPv4:      bestIP,
				IsPrivate: bestPrivate,
			})
		}
	}
	return candidates
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range virtualIfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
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

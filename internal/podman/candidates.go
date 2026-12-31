package podman

import (
	"sort"
	"strings"

	"github.com/daemonless/reverse-proxy-src/internal/sources"
)

// Candidate is a running unlabelled container the proxy can reach that does
// not have a name yet, offered as a one-click suggestion in Add a name.
type Candidate struct {
	Container string `json:"container"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Port      int    `json:"port"`
}

// infraPorts are well-known non-HTTP infrastructure ports (databases, caches,
// queues, mail, SSH, DNS, file sharing, remote desktop) skipped when guessing
// a web port for an unlabelled container.
var infraPorts = map[int]bool{
	21: true, 22: true, 25: true, 53: true, 110: true, 139: true, 143: true,
	389: true, 445: true, 465: true, 587: true, 636: true, 993: true, 995: true,
	1883: true, 3306: true, 3389: true, 5432: true, 5672: true, 5900: true,
	6379: true, 8883: true, 9092: true, 11211: true, 27017: true,
}

// preferredWebPorts break ties when a container publishes or exposes several
// ports without declaring io.daemonless.port.
var preferredWebPorts = []int{80, 443, 8080, 8000, 3000, 8443, 9000, 5000}

// Candidates picks running unlabelled containers that the proxy can reach
// and that no live host already points at.
func Candidates(containers []Container, hosts []Host, env Env) []Candidate {
	hostNames := append([]string{env.HostAddress}, env.HostNames...)
	var out []Candidate
	for _, c := range containers {
		if c.Name == env.Self || c.State != "running" {
			continue
		}
		if Labelled(c.Labels) {
			continue
		}
		if v, set := c.Labels[LabelOn]; set && !truthy(v) {
			continue // explicitly opted out with io.daemonless.proxy=false
		}
		p := candidatePort(c)
		if p == 0 {
			continue
		}
		var addr string
		var port int
		// Prefer a published host port over an ephemeral bridge IP so a
		// hand-made host survives container restarts without breaking.
		if hp := c.Published[p]; hp > 0 && env.HostAddress != "" && len(c.LAN) == 0 && !c.HostNet {
			addr, port = env.HostAddress, hp
		} else {
			var problem string
			addr, port, _, problem = Address(c, env.Reach, env.HostAddress, p)
			if problem != "" {
				continue
			}
		}
		if addr == "" || port == 0 {
			continue
		}
		already := false
		for _, h := range hosts {
			if pointsAt(h, c, p, hostNames) || (strings.EqualFold(h.Target.Address, addr) && h.Target.Port == port) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		name := suggestedName(c)
		if name == "" {
			continue
		}
		out = append(out, Candidate{
			Container: c.Name,
			Name:      name,
			Address:   addr,
			Port:      port,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Container < out[j].Container
	})
	return out
}

// candidatePort chooses the best web-facing container port, skipping
// well-known database/infrastructure ports.
func candidatePort(c Container) int {
	if v := strings.TrimSpace(c.Labels[LabelImagePort]); v != "" {
		if n := portOf(v); n >= 1 && n <= 65535 && !infraPorts[n] {
			return n
		}
	}
	var pub []int
	for cp := range c.Published {
		if cp > 0 && !infraPorts[cp] {
			pub = append(pub, cp)
		}
	}
	if p := pickPort(pub); p > 0 {
		return p
	}
	var exp []int
	for _, cp := range c.Exposed {
		if cp > 0 && !infraPorts[cp] {
			exp = append(exp, cp)
		}
	}
	return pickPort(exp)
}

func pickPort(ports []int) int {
	if len(ports) == 0 {
		return 0
	}
	sort.Ints(ports)
	for _, pref := range preferredWebPorts {
		for _, p := range ports {
			if p == pref {
				return p
			}
		}
	}
	return ports[0]
}

// suggestedName turns a container or compose service into a clean DNS label.
func suggestedName(c Container) string {
	proj := strings.TrimSpace(c.Labels["com.docker.compose.project"])
	if proj == "" {
		proj = strings.TrimSpace(c.Labels["io.podman.compose.project"])
	}
	svc := strings.TrimSpace(c.Labels["com.docker.compose.service"])
	if svc == "" {
		svc = strings.TrimSpace(c.Labels["io.podman.compose.service"])
	}
	if proj != "" {
		switch strings.ToLower(svc) {
		case "", strings.ToLower(proj), "app", "web", "server":
			if l := sources.Label(proj); l != "" {
				return l
			}
		}
	}
	if svc != "" {
		if l := sources.Label(svc); l != "" {
			return l
		}
	}
	return sources.Label(c.Name)
}

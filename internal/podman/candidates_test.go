package podman

import (
	"testing"
)

func TestCandidates(t *testing.T) {
	env := Env{
		Self:        "reverse-proxy",
		Reach:       Reach{Networks: []string{"proxy"}},
		HostAddress: "192.168.1.10",
		HostNames:   []string{"jupiter"},
	}
	existing := []Host{
		{
			ID:   "h1",
			Name: "radarr",
			Target: struct {
				Address         string `json:"address"`
				Port            int    `json:"port"`
				HTTPS           bool   `json:"https"`
				AcceptUntrusted bool   `json:"acceptUntrusted"`
			}{Address: "10.89.0.5", Port: 7878},
		},
	}
	containers := []Container{
		// Proxy itself: skipped.
		{Name: "reverse-proxy", State: "running", IPs: map[string]string{"proxy": "10.89.0.2"}, Exposed: []int{8443}},
		// Stopped container: skipped.
		{Name: "stopped-app", State: "exited", IPs: map[string]string{"proxy": "10.89.0.3"}, Exposed: []int{8080}},
		// Already labelled: skipped (handled by Reconcile).
		{Name: "labelled-app", State: "running", Labels: map[string]string{LabelOn: "true"}, IPs: map[string]string{"proxy": "10.89.0.4"}, Exposed: []int{8080}},
		// Explicitly opted out: skipped.
		{Name: "opted-out", State: "running", Labels: map[string]string{LabelOn: "false"}, IPs: map[string]string{"proxy": "10.89.0.6"}, Exposed: []int{8080}},
		// Already named by an existing host: skipped.
		{Name: "radarr", State: "running", IPs: map[string]string{"proxy": "10.89.0.5"}, Exposed: []int{7878}},
		// Database / cache containers: skipped by infraPorts.
		{Name: "postgres", State: "running", IPs: map[string]string{"proxy": "10.89.0.7"}, Exposed: []int{5432}},
		{Name: "redis", State: "running", IPs: map[string]string{"proxy": "10.89.0.8"}, Published: map[int]int{6379: 6379}},
		// Unreachable container (not on shared network and no published port): skipped.
		{Name: "isolated", State: "running", IPs: map[string]string{"other": "10.90.0.2"}, Exposed: []int{8080}},
		// Reachable on shared network with compose labels (project=immich, service=server -> "immich").
		{
			Name:    "immich_server_1",
			State:   "running",
			Labels:  map[string]string{"com.docker.compose.project": "immich", "com.docker.compose.service": "server", LabelImagePort: "2283/tcp"},
			IPs:     map[string]string{"proxy": "10.89.0.9"},
			Exposed: []int{2283, 8080},
		},
		// UDP-only io.daemonless.port: skipped.
		{
			Name:   "wireguard",
			State:  "running",
			Labels: map[string]string{LabelImagePort: "51820/udp"},
			IPs:    map[string]string{"proxy": "10.89.0.10"},
		},
		// Shared bridge network + published host port: prefers stable host port over bridge IP.
		{
			Name:      "tautulli",
			State:     "running",
			IPs:       map[string]string{"proxy": "10.89.0.11"},
			Exposed:   []int{8181},
			Published: map[int]int{8181: 8181},
		},
		// Reachable via published host port, preferring web port 8080 over 9999.
		{
			Name:      "qbittorrent",
			State:     "running",
			IPs:       map[string]string{"other": "10.90.0.3"},
			Published: map[int]int{9999: 9999, 8080: 18080},
		},
	}

	got := Candidates(containers, existing, env)
	if len(got) != 3 {
		t.Fatalf("got %d candidates: %+v", len(got), got)
	}
	if got[0] != (Candidate{Container: "immich_server_1", Name: "immich", Address: "10.89.0.9", Port: 2283}) {
		t.Fatalf("first candidate = %+v", got[0])
	}
	if got[1] != (Candidate{Container: "qbittorrent", Name: "qbittorrent", Address: "192.168.1.10", Port: 18080}) {
		t.Fatalf("second candidate = %+v", got[1])
	}
	if got[2] != (Candidate{Container: "tautulli", Name: "tautulli", Address: "192.168.1.10", Port: 8181}) {
		t.Fatalf("third candidate = %+v", got[2])
	}
}

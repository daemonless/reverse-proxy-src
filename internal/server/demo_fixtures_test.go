package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daemonless/reverse-proxy-src/internal/app"
	"github.com/daemonless/reverse-proxy-src/internal/ca"
	"github.com/daemonless/reverse-proxy-src/internal/state"
)

var demoFixturesOut = flag.String("demo-fixtures", "", "write deterministic reverse-proxy demo fixtures JSON to path")

type rpDemoFixturesBundle struct {
	Version     string                     `json:"version"`
	GeneratedAt string                     `json:"generatedAt"`
	Get         map[string]json.RawMessage `json:"get"`
}

func TestDemoFixtures(t *testing.T) {
	baseTime := time.Date(2026, 9, 21, 14, 0, 0, 0, time.UTC)

	dir := t.TempDir()
	mgr, err := app.New(state.NewStore(filepath.Join(dir, "state.json")), okLoader{}, func(*state.State) any { return map[string]any{} })
	if err != nil {
		t.Fatal(err)
	}
	tok := "K7RT-9XPM-2WQF-HJ4N"
	secretsDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ca.Ensure(secretsDir, "home.arpa"); err != nil {
		t.Fatal(err)
	}
	s := New("0.4.2", upRunner{}, mgr, tok, secretsDir)

	pairKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := RegisterPairingKey(s.mgr, pairKey, "fjord", "https://fjord.daemonless.io/demo/", "demo-freebsd"); err != nil {
		t.Fatal(err)
	}

	admin := &client{t: t, s: s, origin: true}
	if rr, _ := admin.do("POST", "/api/v1/setup/token", `{"token":"`+tok+`"}`); rr.Code != 200 {
		t.Fatalf("setup token: %d", rr.Code)
	}
	if rr, _ := admin.do("POST", "/api/v1/setup/password", `{"password":"demo-reverse-proxy-admin"}`); rr.Code != 200 {
		t.Fatalf("setup password: %d", rr.Code)
	}
	if rr, _ := admin.do("PUT", "/api/v1/settings", `{"domain":"home.arpa","trustedNetworks":["192.168.1.0/24","100.64.0.0/10"],"shortLinks":"go"}`); rr.Code != 200 {
		t.Fatalf("put settings: %d", rr.Code)
	}

	fjordClient := &client{t: t, s: s, bearer: pairKey}
	type hostSeed struct {
		id     string
		name   string
		addr   string
		port   int
		https  bool
		ref    string
		icon   string
		manual bool
		ms     int
	}
	seeds := []hostSeed{
		{id: "h-pkg-cache", name: "pkg-cache", addr: "192.168.1.39", port: 80, ref: "fjord:demo-freebsd:pkg-cache", icon: "https://catalog.daemonless.io/v1/daemonless/icons/pkg-cache.svg", ms: 1},
		{id: "h-dns", name: "dns", addr: "192.168.1.53", port: 3000, ref: "fjord:demo-freebsd:adguardhome", icon: "https://catalog.daemonless.io/v1/daemonless/icons/adguardhome.svg", ms: 2},
		{id: "h-jellyfin", name: "jellyfin", addr: "192.168.1.41", port: 8096, ref: "fjord:demo-freebsd:jellyfin", icon: "https://catalog.daemonless.io/v1/daemonless/icons/jellyfin.svg", ms: 3},
		{id: "h-radarr", name: "radarr", addr: "192.168.1.42", port: 7878, ref: "fjord:demo-freebsd:radarr", icon: "https://catalog.daemonless.io/v1/daemonless/icons/radarr.svg", ms: 2},
		{id: "h-sonarr", name: "sonarr", addr: "192.168.1.43", port: 8989, ref: "fjord:demo-freebsd:sonarr", icon: "https://catalog.daemonless.io/v1/daemonless/icons/sonarr.svg", ms: 2},
		{id: "h-photos", name: "photos", addr: "192.168.1.44", port: 2283, ref: "fjord:demo-freebsd:immich", icon: "https://catalog.daemonless.io/v1/daemonless/icons/immich.svg", ms: 4},
		{id: "h-git", name: "git", addr: "192.168.1.45", port: 3000, ref: "fjord:demo-freebsd:gitea", icon: "https://catalog.daemonless.io/v1/daemonless/icons/gitea.svg", ms: 3},
		{id: "h-router", name: "router", addr: "192.168.1.1", port: 443, https: true, manual: true, ms: 2},
	}

	createdIDs := make([]string, 0, len(seeds))
	seedByRealID := map[string]hostSeed{}
	for _, hs := range seeds {
		payload := map[string]any{
			"name": hs.name,
			"target": map[string]any{
				"address":         hs.addr,
				"port":            hs.port,
				"https":           hs.https,
				"acceptUntrusted": hs.https,
			},
			"access": "home",
		}
		if hs.ref != "" {
			payload["ref"] = hs.ref
		}
		rawBody, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		actor := fjordClient
		if hs.manual {
			actor = admin
		}
		rr, out := actor.do("POST", "/api/v1/hosts", string(rawBody))
		if rr.Code != 201 {
			t.Fatalf("create host %s: %d %s", hs.name, rr.Code, rr.Body.String())
		}
		id, _ := out["id"].(string)
		createdIDs = append(createdIDs, id)
		seedByRealID[id] = hs
	}

	bundle := rpDemoFixturesBundle{
		GeneratedAt: baseTime.Format(time.RFC3339),
		Get:         map[string]json.RawMessage{},
	}

	captureGet := func(path string) json.RawMessage {
		rr, _ := admin.do("GET", path, "")
		if rr.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, rr.Code, rr.Body.String())
		}
		var v any
		if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
			t.Fatalf("GET %s invalid JSON: %v", path, err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	readPaths := []string{
		"/api/v1/session",
		"/api/v1/status",
		"/api/v1/trust",
		"/api/v1/hosts",
		"/api/v1/hosts?include=removed",
		"/api/v1/settings",
		"/api/v1/certificates",
		"/api/v1/tokens",
		"/api/v1/alerts",
		"/api/v1/sources/podman",
		"/api/v1/openapi.json",
	}
	for _, p := range readPaths {
		bundle.Get[p] = captureGet(p)
	}

	// Deterministic IDs, timestamps, and catalog icons on hosts.
	idRemap := map[string]string{}
	for idx, oldID := range createdIDs {
		idRemap[oldID] = seeds[idx].id
	}

	rewriteHostsDoc := func(raw json.RawMessage) json.RawMessage {
		var doc struct {
			Hosts []map[string]any `json:"hosts"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for i, h := range doc.Hosts {
			oldID, _ := h["id"].(string)
			hs := seedByRealID[oldID]
			newID := idRemap[oldID]
			h["id"] = newID
			h["createdAt"] = baseTime.Add(-time.Duration(len(doc.Hosts)-i) * 24 * time.Hour).Format(time.RFC3339)
			if hs.icon != "" {
				h["icon"] = hs.icon
			}
			if !hs.manual {
				h["by"] = "tok-fjord"
			}
			b, err := json.Marshal(h)
			if err != nil {
				t.Fatal(err)
			}
			bundle.Get["/api/v1/hosts/"+newID] = b
		}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	bundle.Get["/api/v1/hosts"] = rewriteHostsDoc(bundle.Get["/api/v1/hosts"])
	bundle.Get["/api/v1/hosts?include=removed"] = rewriteHostsDoc(bundle.Get["/api/v1/hosts?include=removed"])

	// Normalize tokens for deterministic output.
	var tokDoc struct {
		Tokens []map[string]any `json:"tokens"`
	}
	if err := json.Unmarshal(bundle.Get["/api/v1/tokens"], &tokDoc); err != nil {
		t.Fatal(err)
	}
	for i := range tokDoc.Tokens {
		tokDoc.Tokens[i]["id"] = fmt.Sprintf("tok-%s", strings.ToLower(fmt.Sprint(tokDoc.Tokens[i]["label"])))
		tokDoc.Tokens[i]["createdAt"] = baseTime.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
		tokDoc.Tokens[i]["lastUsedAt"] = baseTime.Add(-2 * time.Minute).Format(time.RFC3339)
	}
	rawToks, err := json.Marshal(tokDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Get["/api/v1/tokens"] = rawToks

	// Enrich settings with realistic FreeBSD interface info.
	var settingsDoc map[string]any
	if err := json.Unmarshal(bundle.Get["/api/v1/settings"], &settingsDoc); err != nil {
		t.Fatal(err)
	}
	settingsDoc["networks"] = []map[string]any{
		{"interface": "eth0", "network": "192.168.1.0/24", "address": "192.168.1.40"},
	}
	settingsDoc["here"] = "192.168.1.0/24"
	settingsDoc["listen"] = []string{}
	rawSettings, err := json.Marshal(settingsDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Get["/api/v1/settings"] = rawSettings

	// Capture real QR PNG and root certificate PEM as data URIs for static hosting.
	qrReq := httptest.NewRequest("GET", "http://proxy.home.arpa/trust/qr.png?u=http%3A%2F%2F192.168.1.40%2Ftrust", nil)
	qrRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(qrRec, qrReq)
	if qrRec.Code != 200 {
		t.Fatalf("GET /trust/qr.png: %d", qrRec.Code)
	}
	crtReq := httptest.NewRequest("GET", "http://proxy.home.arpa/trust/root.crt", nil)
	crtRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(crtRec, crtReq)
	if crtRec.Code != 200 {
		t.Fatalf("GET /trust/root.crt: %d", crtRec.Code)
	}

	var trustDoc map[string]any
	if err := json.Unmarshal(bundle.Get["/api/v1/trust"], &trustDoc); err != nil {
		t.Fatal(err)
	}
	trustDoc["instance"] = "demo-rp-freebsd"
	trustDoc["fingerprint"] = "7F:4A:9C:1E:82:B0:3D:65:11:A4:C9:E8:05:73:2B:9D:4E:F1:60:8A:3C:52:77:D0:19:BE:44:A2:81:6F:0E:55"
	trustDoc["notAfter"] = baseTime.Add(3650 * 24 * time.Hour).Format(time.RFC3339)
	trustDoc["qrUrl"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(qrRec.Body.Bytes())
	demoCertNotice := "# Simulated Daemonless Reverse Proxy root certificate placeholder (browser demo).\n"
	trustDoc["rootUrl"] = "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(demoCertNotice))
	rawTrust, err := json.Marshal(trustDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Get["/api/v1/trust"] = rawTrust

	var statusDoc map[string]any
	if err := json.Unmarshal(bundle.Get["/api/v1/status"], &statusDoc); err != nil {
		t.Fatal(err)
	}
	statusDoc["caddy"] = map[string]any{"running": true, "version": "v2.10.2"}
	statusDoc["adminUrl"] = "https://proxy.home.arpa"
	statusDoc["proxyName"] = "proxy.home.arpa"
	statusDoc["trustUrl"] = "http://192.168.1.40/trust"
	rawStatus, err := json.Marshal(statusDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Get["/api/v1/status"] = rawStatus

	// Health, uptime bars (last 24 hours), DNS check, and Fjord services.
	healthMap := map[string]any{}
	uptimeMap := map[string]any{}
	hourStart := baseTime.Truncate(time.Hour).Add(-23 * time.Hour).Unix()
	for _, hs := range seeds {
		healthMap[hs.id] = map[string]any{
			"reachable":     true,
			"https":         hs.https,
			"untrustedCert": false,
			"status":        200,
		}
		hours := make([][4]int64, 24)
		for hIdx := 0; hIdx < 24; hIdx++ {
			hours[hIdx] = [4]int64{hourStart + int64(hIdx*3600), 60, 60, int64(60 * hs.ms)}
		}
		uEntry := map[string]any{
			"state": "up",
			"since": baseTime.Add(-14 * 24 * time.Hour).Format(time.RFC3339),
			"day":   100.0,
			"week":  100.0,
			"month": 99.98,
			"avgMs": hs.ms,
			"hours": hours,
			"from":  baseTime.Add(-30 * 24 * time.Hour).Format(time.RFC3339),
		}
		uptimeMap[hs.id] = uEntry
		detail := map[string]any{
			"state":   "up",
			"since":   uEntry["since"],
			"day":     100.0,
			"week":    100.0,
			"month":   99.98,
			"avgMs":   hs.ms,
			"hours":   hours,
			"from":    uEntry["from"],
			"outages": []any{},
		}
		b, err := json.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		bundle.Get["/api/v1/hosts/"+hs.id+"/uptime"] = b
	}

	rawHealth, _ := json.Marshal(map[string]any{"health": healthMap})
	bundle.Get["/api/v1/hosts/health"] = rawHealth

	rawUptime, _ := json.Marshal(map[string]any{"uptime": uptimeMap, "every": 60, "enabled": true})
	bundle.Get["/api/v1/hosts/uptime"] = rawUptime

	rawDNS, _ := json.Marshal(map[string]any{
		"name":           "proxy.home.arpa",
		"addresses":      []string{"192.168.1.40"},
		"proxyAddresses": []string{"192.168.1.40"},
		"short": map[string]any{
			"name":      "go",
			"addresses": []string{"192.168.1.40"},
		},
	})
	bundle.Get["/api/v1/dns-check"] = rawDNS

	rawSuggest, _ := json.Marshal(map[string]any{
		"suggestions": []string{"home.arpa", "apps.lan", "home.lan"},
	})
	bundle.Get["/api/v1/suggest-domain"] = rawSuggest

	rawDetect, _ := json.Marshal(map[string]any{
		"zone":        "home.arpa",
		"nameservers": []string{"192.168.1.53"},
	})
	bundle.Get["/api/v1/certificates/detect"] = rawDetect

	prelim, err := json.Marshal(bundle.Get)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(prelim)
	bundle.Version = hex.EncodeToString(sum[:8])

	outBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	outBytes = append(outBytes, '\n')

	if *demoFixturesOut != "" {
		if err := os.MkdirAll(filepath.Dir(*demoFixturesOut), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(*demoFixturesOut, outBytes, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

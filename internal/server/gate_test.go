package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/daemonless/reverse-proxy-src/internal/caddy"
)

func TestSafeNext(t *testing.T) {
	for _, c := range []struct {
		in, want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/movies?tab=trending&page=2", "/movies?tab=trending&page=2"},
		{"//evil.example/steal", "/"},
		{"/\\evil.example/steal", "/"},
		{"/foo\\bar", "/"},
		{"https://evil.example/steal", "/"},
		{"javascript:alert(1)", "/"},
		{"/.well-known/rp-auth", "/"},
		{"/.well-known/rp-auth/login", "/"},
		{"/.well-known/rp-auth?next=/movies", "/"},
		{"/bad\r\nSet-Cookie:x=1", "/"},
		{"/bad\t/evil", "/"},
	} {
		if got := safeNext(c.in); got != c.want {
			t.Errorf("safeNext(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPasswordGateFlowAndPrivilegeSeparation(t *testing.T) {
	s, admin, key := setUp(t)
	// Create one gated internet host and one ordinary internet host.
	rr, gated := admin.do("POST", "/api/v1/hosts", `{"name":"overseerr","target":{"address":"192.168.1.30","port":5055},"access":"internet","requirePassword":true}`)
	if rr.Code != 201 || gated["requirePassword"] != true {
		t.Fatalf("create gated host: %d %v", rr.Code, gated)
	}
	gatedID := gated["id"].(string)
	if rr, open := admin.do("POST", "/api/v1/hosts", `{"name":"status","target":{"address":"192.168.1.31","port":3001},"access":"internet"}`); rr.Code != 201 || open["requirePassword"] != nil {
		t.Fatalf("create open host: %d %v", rr.Code, open)
	}

	// Connected app PUT omitting requirePassword preserves it while internet-open,
	// and clears it when switched back to home.
	api := &client{t: t, s: s, bearer: key}
	if rr, h := api.do("PUT", "/api/v1/hosts/"+gatedID, `{"name":"overseerr","target":{"address":"192.168.1.30","port":5056},"access":"internet"}`); rr.Code != 200 || h["requirePassword"] != true {
		t.Fatalf("PUT without requirePassword dropped it: %d %v", rr.Code, h)
	}

	// 1. Browser navigation without gate cookie redirects to /.well-known/rp-auth?next=...
	gateCheck := func(host, method, uri, accept, fetchMode string, ck *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/internal/gate", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-For", "203.0.113.42")
		req.Header.Set("X-Forwarded-Method", method)
		req.Header.Set("X-Forwarded-Uri", uri)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if fetchMode != "" {
			req.Header.Set("Sec-Fetch-Mode", fetchMode)
		}
		if ck != nil {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := gateCheck("overseerr.apps.test", "GET", "/movie/42?play=1", "text/html,application/xhtml+xml", "navigate", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/.well-known/rp-auth?next=%2Fmovie%2F42%3Fplay%3D1" {
		t.Fatalf("unauthenticated nav: %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// 2. Non-navigation API/XHR call without cookie gets 401 instead of an HTML redirect.
	rec = gateCheck("overseerr.apps.test", "GET", "/api/v1/request", "application/json", "cors", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated XHR: %d, want 401", rec.Code)
	}
	rec = gateCheck("overseerr.apps.test", "POST", "/api/v1/request", "text/html", "cors", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST: %d, want 401", rec.Code)
	}

	// 3. Non-gated or admin host never issues gate redirects or cookies.
	if rec := gateCheck("status.apps.test", "GET", "/", "text/html", "navigate", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("non-gated host on /internal/gate: %d, want 404", rec.Code)
	}
	proxyPageReq := httptest.NewRequest(http.MethodGet, "https://proxy.apps.test/.well-known/rp-auth", nil)
	proxyPageReq.Host = "proxy.apps.test"
	proxyPageRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(proxyPageRec, proxyPageReq)
	if proxyPageRec.Code != http.StatusSeeOther || proxyPageRec.Header().Get("Location") != "/" {
		t.Fatalf("proxy host on /.well-known/rp-auth: %d loc=%q", proxyPageRec.Code, proxyPageRec.Header().Get("Location"))
	}

	// 4. Sign-in page renders self-contained HTML with anti-framing headers.
	pageReq := httptest.NewRequest(http.MethodGet, "https://overseerr.apps.test/.well-known/rp-auth?next=%2Fmovie%2F42", nil)
	pageReq.Host = "overseerr.apps.test"
	pageRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "overseerr.apps.test") || pageRec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("gate page: %d headers=%v", pageRec.Code, pageRec.Header())
	}

	// 5. Cross-origin POST is refused; wrong password fails; right password sets __Host-rp_gate.
	postLogin := func(ip, origin, password, next string) *httptest.ResponseRecorder {
		form := url.Values{"password": {password}, "next": {next}}
		req := httptest.NewRequest(http.MethodPost, "https://overseerr.apps.test/.well-known/rp-auth/login", strings.NewReader(form.Encode()))
		req.Host = "overseerr.apps.test"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", ip)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	if r := postLogin("203.0.113.42", "https://evil.example", "a long enough password", "/movie/42"); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin gate login: %d, want 403", r.Code)
	}
	if r := postLogin("203.0.113.42", "https://overseerr.apps.test", "wrong password", "/movie/42"); r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), "That password isn&#39;t right.") {
		t.Fatalf("wrong password: %d %s", r.Code, r.Body.String())
	}

	// Rate-limit kicks in on a noisy IP without locking out our main visitor IP.
	var lastCode int
	for i := 0; i < 6; i++ {
		lastCode = postLogin("203.0.113.99", "https://overseerr.apps.test", "wrong", "/").Code
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 lockout on noisy IP, got %d", lastCode)
	}

	// Evil open-redirect next parameter is sanitized to "/" on login redirect.
	evilLogin := postLogin("203.0.113.42", "https://overseerr.apps.test", "a long enough password", "//evil.example/pwn")
	if evilLogin.Code != http.StatusSeeOther || evilLogin.Header().Get("Location") != "/" {
		t.Fatalf("open redirect not sanitized: %d loc=%q", evilLogin.Code, evilLogin.Header().Get("Location"))
	}

	goodLogin := postLogin("203.0.113.42", "https://overseerr.apps.test", "a long enough password", "/movie/42?play=1")
	if goodLogin.Code != http.StatusSeeOther || goodLogin.Header().Get("Location") != "/movie/42?play=1" {
		t.Fatalf("good login: %d loc=%q", goodLogin.Code, goodLogin.Header().Get("Location"))
	}
	var gateCk *http.Cookie
	for _, ck := range goodLogin.Result().Cookies() {
		if ck.Name == caddy.GateCookie {
			gateCk = ck
		}
	}
	if gateCk == nil || !gateCk.HttpOnly || !gateCk.Secure || gateCk.SameSite != http.SameSiteLaxMode || gateCk.Path != "/" || gateCk.Domain != "" {
		t.Fatalf("unexpected gate cookie attributes: %+v", gateCk)
	}

	// 6. Valid gate cookie passes /internal/gate on its own host, and MUST NOT
	// unlock a second gated host.
	if rec := gateCheck("overseerr.apps.test", "GET", "/movie/42?play=1", "text/html", "navigate", gateCk); rec.Code != http.StatusNoContent {
		t.Fatalf("authenticated gate check: %d, want 204", rec.Code)
	}
	if rr, _ := admin.do("POST", "/api/v1/hosts", `{"name":"radarr","target":{"address":"192.168.1.32","port":7878},"access":"internet","requirePassword":true}`); rr.Code != 201 {
		t.Fatalf("create second gated host: %d", rr.Code)
	}
	if rec := gateCheck("radarr.apps.test", "GET", "/", "text/html", "navigate", gateCk); rec.Code != http.StatusSeeOther {
		t.Fatalf("gate cookie from overseerr unlocked radarr: %d", rec.Code)
	}

	// Case-variant path on a gated host gets 404, never the admin SPA.
	upperReq := httptest.NewRequest(http.MethodGet, "https://overseerr.apps.test/.WELL-KNOWN/RP-AUTH", nil)
	upperReq.Host = "overseerr.apps.test"
	upperRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(upperRec, upperReq)
	if upperRec.Code != http.StatusNotFound {
		t.Fatalf("uppercase gate path served %d, want 404", upperRec.Code)
	}

	// 7. Privilege separation: __Host-rp_gate session ID stuffed into rp_session
	// MUST NEVER grant admin API access!
	attacker := &client{
		t:       t,
		s:       s,
		origin:  true,
		cookies: []*http.Cookie{{Name: sessionCookie, Value: gateCk.Value}},
	}
	if rr, _ := attacker.do("GET", "/api/v1/hosts", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("gate session granted admin API access: %d", rr.Code)
	}
	if _, out := attacker.do("GET", "/api/v1/session", ""); out["authenticated"] != false {
		t.Fatalf("gate session treated as authenticated admin: %v", out)
	}

	// 8. Admin session ID stuffed into __Host-rp_gate MUST NOT pass /internal/gate.
	var adminCkVal string
	for _, ck := range admin.cookies {
		if ck.Name == sessionCookie {
			adminCkVal = ck.Value
		}
	}
	if rec := gateCheck("overseerr.apps.test", "GET", "/", "text/html", "navigate", &http.Cookie{Name: caddy.GateCookie, Value: adminCkVal}); rec.Code != http.StatusSeeOther {
		t.Fatalf("admin cookie accepted as gate cookie: %d", rec.Code)
	}

	// 9. Changing the proxy password immediately revokes existing gate sessions.
	if rr, _ := admin.do("PUT", "/api/v1/password", `{"current":"a long enough password","new":"a brand new proxy password"}`); rr.Code != 200 {
		t.Fatalf("change password: %d", rr.Code)
	}
	if rec := gateCheck("overseerr.apps.test", "GET", "/movie/42", "text/html", "navigate", gateCk); rec.Code != http.StatusSeeOther {
		t.Fatalf("gate session survived password change: %d", rec.Code)
	}

	// 10. Switching host back to home clears requirePassword.
	if rr, h := admin.do("PUT", "/api/v1/hosts/"+gatedID, `{"name":"overseerr","target":{"address":"192.168.1.30","port":5056},"access":"home"}`); rr.Code != 200 || h["requirePassword"] != nil {
		t.Fatalf("switching to home did not clear requirePassword: %d %v", rr.Code, h)
	}
}

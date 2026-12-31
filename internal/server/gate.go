package server

import (
	"html/template"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/daemonless/reverse-proxy-src/internal/auth"
	"github.com/daemonless/reverse-proxy-src/internal/caddy"
	"github.com/daemonless/reverse-proxy-src/internal/state"
)

// isGatedHost reports whether host[:port] belongs to a live internet-open
// host that requires the proxy password outside the home network.
func (s *Server) isGatedHost(hostport string) (string, bool) {
	host := strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return "", false
	}
	st := s.mgr.State()
	if st.Settings.Mode() == state.ModeUnset {
		return "", false
	}
	for _, h := range st.Live() {
		if h.Access != state.AccessInternet || !h.RequirePassword {
			continue
		}
		if slices.Contains(h.Names(st.Settings), host) {
			return host, true
		}
	}
	return "", false
}

// safeNext keeps a same-origin relative path (+ optional query) and rejects
// scheme-relative URLs, backslashes, control characters, and auth-loop paths.
func safeNext(raw string) string {
	if raw == "" || len(raw) > 2048 {
		return "/"
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 || c == 0x7f || c == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	if u.Path == caddy.GatePath || strings.HasPrefix(u.Path, caddy.GatePath+"/") {
		return "/"
	}
	return raw
}

func setGateCookie(w http.ResponseWriter, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     caddy.GateCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearGateCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     caddy.GateCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) validGateCookie(r *http.Request, host string) bool {
	if !s.setupComplete() {
		return false
	}
	c, err := r.Cookie(caddy.GateCookie)
	if err != nil || c.Value == "" {
		return false
	}
	return s.sessions.LookupGate(c.Value, host)
}

// internalGate answers Caddy's forward_auth check for visitors outside the
// home network on a password-gated internet host.
func (s *Server) internalGate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, ok := s.isGatedHost(r.Host)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if s.validGateCookie(r, host) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	method := r.Header.Get("X-Forwarded-Method")
	if method == "" {
		method = r.Method
	}
	isNav := (method == http.MethodGet || method == http.MethodHead) &&
		!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		(r.Header.Get("Sec-Fetch-Mode") == "navigate" || strings.Contains(r.Header.Get("Accept"), "text/html"))
	if !isNav {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("sign in required\n"))
		return
	}
	next := safeNext(r.Header.Get("X-Forwarded-Uri"))
	loc := caddy.GatePath
	if next != "/" {
		loc += "?next=" + url.QueryEscape(next)
	}
	http.Redirect(w, r, loc, http.StatusSeeOther)
}

// gatePage renders the self-contained sign-in card on the gated host itself.
func (s *Server) gatePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, ok := s.isGatedHost(r.Host)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	next := safeNext(r.URL.Query().Get("next"))
	if s.validGateCookie(r, host) {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	if !s.setupComplete() {
		renderGateHTML(w, http.StatusServiceUnavailable, gateView{
			Host:  host,
			Next:  next,
			Error: "Finish setting up the proxy before signing in here.",
		})
		return
	}
	renderGateHTML(w, http.StatusOK, gateView{Host: host, Next: next})
}

// gateLogin checks the proxy password, applies rate limiting, and sets
// __Host-rp_gate on the gated host.
func (s *Server) gateLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, ok := s.isGatedHost(r.Host)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		renderGateHTML(w, http.StatusBadRequest, gateView{
			Host:  host,
			Next:  "/",
			Error: "Could not read that sign-in request. Try again.",
		})
		return
	}
	next := safeNext(r.FormValue("next"))
	if !sameOrigin(r) {
		renderGateHTML(w, http.StatusForbidden, gateView{
			Host:  host,
			Next:  next,
			Error: "Submit the form from this page to sign in.",
		})
		return
	}
	if !s.setupComplete() {
		renderGateHTML(w, http.StatusServiceUnavailable, gateView{
			Host:  host,
			Next:  next,
			Error: "Finish setting up the proxy before signing in here.",
		})
		return
	}
	if wait := s.limiter.Wait(clientAddr(r)); wait > 0 {
		secs := int(wait.Round(time.Second).Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		renderGateHTML(w, http.StatusTooManyRequests, gateView{
			Host:  host,
			Next:  next,
			Error: "Too many attempts. Try again in " + strconv.Itoa(secs) + " seconds.",
		})
		return
	}
	if !auth.VerifyPassword(s.mgr.State().Settings.AdminPasswordHash, r.FormValue("password")) {
		s.limiter.Fail(clientAddr(r))
		renderGateHTML(w, http.StatusUnauthorized, gateView{
			Host:  host,
			Next:  next,
			Error: "That password isn't right.",
		})
		return
	}
	s.limiter.Succeed(clientAddr(r))
	setGateCookie(w, s.sessions.CreateGate(host), auth.SessionAbsolute)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// gateLogout ends the visitor's gate session on this host.
func (s *Server) gateLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := s.isGatedHost(r.Host); !ok {
		http.NotFound(w, r)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "request did not come from this page", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(caddy.GateCookie); err == nil && c.Value != "" {
		s.sessions.Delete(c.Value)
	}
	clearGateCookie(w)
	http.Redirect(w, r, caddy.GatePath, http.StatusSeeOther)
}

type gateView struct {
	Host  string
	Next  string
	Error string
}

func renderGateHTML(w http.ResponseWriter, code int, v gateView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(code)
	_ = gateTmpl.Execute(w, v)
}

var gateTmpl = template.Must(template.New("gate").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in · {{.Host}}</title>
<style>
  :root {
    --bg: #f4f4f2;
    --card: #ffffff;
    --fg: #1d1d1f;
    --dim: #5c5c62;
    --border: #d9d9d6;
    --accent: #2563eb;
    --accent-fg: #ffffff;
    --danger: #dc2626;
    --input-bg: #ffffff;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #1d1d20;
      --card: #28282c;
      --fg: #f4f4f2;
      --dim: #a6a6ae;
      --border: #3b3b40;
      --accent: #3b82f6;
      --accent-fg: #ffffff;
      --danger: #f87171;
      --input-bg: #1d1d20;
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    display: grid;
    place-items: center;
    padding: 4rem 1rem;
    background: var(--bg);
    color: var(--fg);
    font-family: system-ui, -apple-system, sans-serif;
  }
  main {
    width: 100%;
    max-width: 420px;
    padding: 2rem;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 1rem;
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
  }
  .head {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }
  .badge {
    width: 2.5rem;
    height: 2.5rem;
    flex-shrink: 0;
    border-radius: 0.75rem;
    background: rgba(59, 130, 246, 0.15);
    border: 1px solid rgba(59, 130, 246, 0.3);
    color: var(--accent);
    display: flex;
    align-items: center;
    justify-content: center;
  }
  h1 {
    margin: 0;
    font-size: 1rem;
    font-weight: 700;
    line-height: 1.3;
  }
  .host {
    margin: 0.15rem 0 0;
    font-size: 0.875rem;
    color: var(--dim);
    word-break: break-all;
  }
  label {
    display: block;
    font-size: 0.875rem;
    font-weight: 600;
    margin-bottom: 0.4rem;
  }
  input[type="password"] {
    width: 100%;
    min-height: 2.625rem;
    padding: 0.5rem 0.75rem;
    font-size: 0.9375rem;
    color: var(--fg);
    background: var(--input-bg);
    border: 1px solid var(--border);
    border-radius: 0.5rem;
  }
  input[type="password"]:focus {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
    border-color: transparent;
  }
  .error {
    margin-top: 0.45rem;
    font-size: 0.875rem;
    color: var(--danger);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
  }
  button {
    min-height: 2.5rem;
    padding: 0 1.1rem;
    font-size: 0.875rem;
    font-weight: 600;
    color: var(--accent-fg);
    background: var(--accent);
    border: 0;
    border-radius: 0.5rem;
    cursor: pointer;
  }
  button:hover { filter: brightness(1.06); }
</style>
</head>
<body>
<main>
  <form method="post" action="/.well-known/rp-auth/login" style="display:contents">
    <input type="hidden" name="next" value="{{.Next}}">
    <div class="head">
      <div class="badge" aria-hidden="true">
        <svg width="22" height="22" viewBox="0 0 512 512"><path d="M256,24 C352,24 456,58 456,128 C456,300 362,432 256,500 C150,432 56,300 56,128 C56,58 160,24 256,24 Z" fill="currentColor"/><path d="M256,86 L302,172 L274,172 L274,334 L326,306 L326,230 L308,230 C328,180 376,150 376,220 L376,328 C340,366 296,386 274,394 L274,452 L238,452 L238,394 C216,386 172,366 136,328 L136,220 C136,150 184,180 204,230 L186,230 L186,306 L238,334 L238,172 L210,172 Z" fill="var(--card)" transform="translate(256 256) scale(0.98) translate(-256 -262)"/></svg>
      </div>
      <div>
        <h1>Sign in to continue</h1>
        <p class="host">{{.Host}}</p>
      </div>
    </div>
    <div>
      <label for="password">Proxy password</label>
      <input id="password" name="password" type="password" autocomplete="current-password" autofocus required>
      {{if .Error}}<div class="error" role="alert">{{.Error}}</div>{{end}}
    </div>
    <div class="actions">
      <button type="submit">Sign in</button>
    </div>
  </form>
</main>
</body>
</html>
`))

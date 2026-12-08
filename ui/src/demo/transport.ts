import { navigate } from '../lib/router.svelte'
import { toast } from '../lib/toast.svelte'
import { clearRpDemoStorage, RpDemoSandbox, type RpDemoFixturesBundle } from './sandbox'

function mountDemoBanner(fjordUrl: string, pkgCacheUrl: string, onReset: () => void): void {
  const attach = () => {
    if (document.getElementById('rp-demo-pill')) return
    const pill = document.createElement('div')
    pill.id = 'rp-demo-pill'
    pill.setAttribute('role', 'note')
    pill.style.cssText = [
      'position:fixed',
      'right:16px',
      'bottom:12px',
      'z-index:25',
      'display:flex',
      'align-items:center',
      'gap:8px',
      'padding:5px 10px',
      'border-radius:9999px',
      'font-size:12px',
      'line-height:1.3',
      'background:var(--card, #28282c)',
      'color:var(--muted, #94a3b8)',
      'border:1px solid var(--border, #3b3b40)',
      'box-shadow:0 4px 14px rgba(0,0,0,0.28)',
    ].join(';')

    const dot = document.createElement('span')
    dot.style.cssText = 'width:7px;height:7px;border-radius:9999px;background:var(--accent, #3584e4);flex-shrink:0'
    pill.appendChild(dot)

    const label = document.createElement('span')
    label.textContent = 'Simulated proxy'
    pill.appendChild(label)

    const linkCss = 'color:var(--fg-body, #e2e8f0);text-decoration:underline;text-underline-offset:2px'

    const fjordLink = document.createElement('a')
    fjordLink.href = fjordUrl
    fjordLink.textContent = 'Fjord'
    fjordLink.style.cssText = linkCss
    pill.appendChild(fjordLink)

    const cacheLink = document.createElement('a')
    cacheLink.href = pkgCacheUrl
    cacheLink.textContent = 'Cache'
    cacheLink.style.cssText = linkCss
    pill.appendChild(cacheLink)

    const docs = document.createElement('a')
    docs.href = 'https://daemonless.io/reverse-proxy/'
    docs.textContent = 'Docs'
    docs.style.cssText = linkCss
    pill.appendChild(docs)

    const reset = document.createElement('button')
    reset.type = 'button'
    reset.textContent = 'Reset'
    reset.style.cssText = [
      'padding:1px 7px',
      'border-radius:9999px',
      'border:1px solid var(--border, #3b3b40)',
      'background:transparent',
      'color:var(--fg-body, #e2e8f0)',
      'cursor:pointer',
      'font-size:11px',
    ].join(';')
    reset.addEventListener('click', () => {
      if (!window.confirm('Reset the demo and discard simulated changes in this tab?')) return
      onReset()
      location.hash = '#/hosts'
      location.reload()
    })
    pill.appendChild(reset)

    document.body.appendChild(pill)
  }

  if (document.body) attach()
  else window.addEventListener('DOMContentLoaded', attach, { once: true })
}

export function installDemoTransport(): void {
  const realFetch = window.fetch.bind(window)
  const isProdSite = location.hostname === 'daemonless.io'
  const fjordDemoUrl = isProdSite
    ? 'https://fjord.daemonless.io/demo/#/stacks/reverse-proxy'
    : `${location.origin}/demo/#/stacks/reverse-proxy`
  const pkgCacheDemoUrl = isProdSite
    ? 'https://daemonless.io/pkg-cache/demo/'
    : `${location.origin}/pkg-cache/demo/`

  let liveSandbox: RpDemoSandbox | null = null
  let sandboxPromise: Promise<RpDemoSandbox> | null = null

  const getSandbox = (): Promise<RpDemoSandbox> => {
    if (!sandboxPromise) {
      const fixturesUrl = new URL(`${import.meta.env.BASE_URL}demo-fixtures.json`, location.href).toString()
      sandboxPromise = realFetch(fixturesUrl, { cache: 'no-cache' })
        .then((r) => {
          if (!r.ok) throw new Error(`Failed to load demo fixtures: ${r.status}`)
          return r.json() as Promise<RpDemoFixturesBundle>
        })
        .then((bundle) => {
          const sb = new RpDemoSandbox(bundle, {
            storage: window.sessionStorage,
            fjordDemoUrl,
          })
          liveSandbox = sb
          return sb
        })
    }
    return sandboxPromise
  }

  window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const rawUrl = input instanceof Request ? input.url : String(input)
    const u = new URL(rawUrl, location.href)
    const method = (init?.method || (input instanceof Request ? input.method : 'GET')).toUpperCase()

    if (u.pathname === '/trust/check') {
      const sb = await getSandbox()
      return new Response(
        JSON.stringify({ ok: true, secure: true, instance: sb.getTrustInstance() }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      )
    }

    if (u.pathname === '/api/v1/backup' && method === 'POST') {
      return new Response('demo-encrypted-reverse-proxy-backup\n', {
        status: 200,
        headers: { 'Content-Type': 'application/octet-stream' },
      })
    }

    if (u.pathname === '/api/v1/restore' && method === 'POST') {
      const sb = await getSandbox()
      toast('Simulated backup restore validated in demo mode.')
      return new Response(JSON.stringify({ ok: true, domain: sb.getDomain() }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }

    const isLocalApi =
      u.origin === location.origin &&
      (u.pathname.startsWith('/api/') || u.pathname === '/healthz')

    if (!isLocalApi) {
      return realFetch(input, init)
    }

    let bodyText = ''
    if (typeof init?.body === 'string') {
      bodyText = init.body
    } else if (input instanceof Request && method !== 'GET' && method !== 'HEAD') {
      try {
        bodyText = await input.clone().text()
      } catch {}
    }

    const sb = await getSandbox()
    const res = await sb.handle(method, u, bodyText)
    const headers = new Headers(res.headers || {})
    if (res.json !== undefined) {
      if (!headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
      return new Response(JSON.stringify(res.json), { status: res.status, headers })
    }
    const body = res.status === 204 || res.status === 304 ? null : (res.text ?? '')
    return new Response(body, { status: res.status, headers })
  }

  const isSampleHost = (hostname: string): boolean => {
    if (!hostname || hostname === location.hostname) return false
    const domain = liveSandbox?.getDomain() || 'home.arpa'
    return (
      hostname === domain ||
      hostname.endsWith(`.${domain}`) ||
      hostname.startsWith('192.168.1.') ||
      hostname === 'go'
    )
  }

  const companionAction = (u: URL): { selfRoute?: string; externalUrl?: string } | null => {
    const domain = liveSandbox?.getDomain() || 'home.arpa'
    const host = u.hostname.toLowerCase()
    if (host === `pkg-cache.${domain}` || host === '192.168.1.39' || (host === 'go' && u.pathname.startsWith('/pkg-cache'))) {
      return { externalUrl: pkgCacheDemoUrl }
    }
    if (host === `proxy.${domain}`) {
      return { selfRoute: '/hosts' }
    }
    return null
  }

  const origOpen = window.open?.bind(window)
  const linkGuard = (e: MouseEvent) => {
    if (e.type === 'auxclick' && e.button !== 1) return
    const anchor = (e.target as HTMLElement | null)?.closest?.('a[href]') as HTMLAnchorElement | null
    if (!anchor) return
    try {
      const u = new URL(anchor.href, location.href)
      if (u.origin !== location.origin && isSampleHost(u.hostname)) {
        e.preventDefault()
        e.stopPropagation()
        const comp = companionAction(u)
        if (comp?.selfRoute) {
          navigate(comp.selfRoute)
          return
        }
        if (comp?.externalUrl) {
          if (e.type === 'auxclick' && origOpen) origOpen(comp.externalUrl, '_blank', 'noopener')
          else location.assign(comp.externalUrl)
          return
        }
        toast(`Sample name (${u.origin}): in a real install this opens the proxied app over HTTPS.`)
      }
    } catch {}
  }
  document.addEventListener('click', linkGuard, true)
  document.addEventListener('auxclick', linkGuard, true)

  if (origOpen) {
    window.open = ((url?: string | URL, target?: string, features?: string): WindowProxy | null => {
      if (url !== undefined) {
        try {
          const u = new URL(String(url), location.href)
          if (u.origin !== location.origin && isSampleHost(u.hostname)) {
            const comp = companionAction(u)
            if (comp?.selfRoute) {
              navigate(comp.selfRoute)
              return null
            }
            if (comp?.externalUrl) {
              location.assign(comp.externalUrl)
              return null
            }
            toast(`Sample name (${u.origin}): in a real install this opens the proxied app over HTTPS.`)
            return null
          }
        } catch {}
      }
      return origOpen(url, target, features)
    }) as typeof window.open
  }

  mountDemoBanner(fjordDemoUrl, pkgCacheDemoUrl, () => {
    clearRpDemoStorage(window.sessionStorage)
  })
}

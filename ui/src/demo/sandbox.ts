export interface RpDemoFixturesBundle {
  version?: string
  generatedAt?: string
  get: Record<string, any>
}

export interface RpSandboxResult {
  status: number
  headers?: Record<string, string>
  json?: any
  text?: string
}

const STORAGE_KEY_PREFIX = 'rp.demo.v1'
const ISO_TS_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/

function clone<T>(v: T): T {
  return v === undefined ? v : JSON.parse(JSON.stringify(v))
}

function shiftTimestamps<T>(val: T, offsetMs: number): T {
  if (!offsetMs || val === null || val === undefined) return val
  if (typeof val === 'string') {
    if (ISO_TS_RE.test(val)) {
      const ms = Date.parse(val)
      if (!Number.isNaN(ms)) return new Date(ms + offsetMs).toISOString() as unknown as T
    }
    return val
  }
  if (Array.isArray(val)) {
    return val.map((item) => shiftTimestamps(item, offsetMs)) as unknown as T
  }
  if (typeof val === 'object') {
    const out: Record<string, any> = {}
    for (const [k, v] of Object.entries(val as Record<string, any>)) {
      if (k === 'hours' && Array.isArray(v)) {
        const hourShiftSec = Math.round(offsetMs / 3600000) * 3600
        out[k] = v.map((row: any) =>
          Array.isArray(row) && typeof row[0] === 'number'
            ? [row[0] + hourShiftSec, row[1], row[2], row[3]]
            : row,
        )
      } else {
        out[k] = shiftTimestamps(v, offsetMs)
      }
    }
    return out as T
  }
  return val
}

export function clearRpDemoStorage(storage?: Storage | null): void {
  if (!storage) return
  try {
    const toRemove: string[] = []
    for (let i = 0; i < storage.length; i++) {
      const k = storage.key(i)
      if (k && (k === STORAGE_KEY_PREFIX || k.startsWith(STORAGE_KEY_PREFIX + '.'))) {
        toRemove.push(k)
      }
    }
    for (const k of toRemove) storage.removeItem(k)
  } catch {}
}

export class RpDemoSandbox {
  private state: { get: Record<string, any>; nextId: number }
  private storage?: Storage | null
  private storageKey: string
  private fjordDemoUrl: string

  constructor(
    fixtures: RpDemoFixturesBundle,
    opts?: { storage?: Storage | null; fjordDemoUrl?: string; nowMs?: number },
  ) {
    this.storage = opts?.storage
    this.fjordDemoUrl = opts?.fjordDemoUrl || 'https://fjord.daemonless.io/demo/#/stacks/reverse-proxy'
    const ver = fixtures.version || 'dev'
    this.storageKey = `${STORAGE_KEY_PREFIX}.${ver}`

    let loaded: any = null
    if (this.storage) {
      try {
        const raw = this.storage.getItem(this.storageKey)
        if (raw) loaded = JSON.parse(raw)
      } catch {}
    }

    if (loaded && loaded.get) {
      this.state = loaded
    } else {
      const baseMs = fixtures.generatedAt ? Date.parse(fixtures.generatedAt) : NaN
      const nowMs = opts?.nowMs ?? Date.now()
      const offsetMs = !Number.isNaN(baseMs) ? nowMs - baseMs : 0
      this.state = {
        get: shiftTimestamps(clone(fixtures.get || {}), offsetMs),
        nextId: 100,
      }
    }
    this.syncPairedUrl()
  }

  private syncPairedUrl(): void {
    const tokDoc = this.state.get['/api/v1/tokens']
    if (Array.isArray(tokDoc?.tokens)) {
      for (const t of tokDoc.tokens) {
        if (t.paired) t.url = this.fjordDemoUrl
      }
    }
    const fjServices = this.state.get['/api/v1/sources/fjord/services']
    if (fjServices && typeof fjServices === 'object') {
      fjServices.fjord = this.fjordDemoUrl
    }
  }

  private save(): void {
    if (!this.storage) return
    try {
      this.storage.setItem(this.storageKey, JSON.stringify(this.state))
    } catch {}
  }

  getDomain(): string {
    return String(this.state.get['/api/v1/settings']?.domain || 'home.arpa')
  }

  getTrustInstance(): string {
    return String(this.state.get['/api/v1/trust']?.instance || 'demo-rp-freebsd')
  }

  getHosts(): any[] {
    return Array.isArray(this.state.get['/api/v1/hosts?include=removed']?.hosts)
      ? this.state.get['/api/v1/hosts?include=removed'].hosts
      : []
  }

  private writeHosts(all: any[]): void {
    const active = all.filter((h) => !h.deletedAt)
    this.state.get['/api/v1/hosts?include=removed'] = { hosts: all }
    this.state.get['/api/v1/hosts'] = { hosts: active }
    for (const h of all) {
      this.state.get[`/api/v1/hosts/${h.id}`] = h
    }
    if (this.state.get['/api/v1/status']) {
      this.state.get['/api/v1/status'].hosts = active.length
    }
  }

  private rebuildHostUrls(domain: string): void {
    const all = this.getHosts()
    for (const h of all) {
      const extras: string[] = Array.isArray(h.extraNames) ? h.extraNames : []
      h.names = [h.name, ...extras].map((n) => `${n}.${domain}`)
      h.url = `https://${h.name}.${domain}`
    }
    this.writeHosts(all)
  }

  async handle(method: string, url: URL, bodyText: string): Promise<RpSandboxResult> {
    const path = url.pathname
    const full = path + url.search
    const parseBody = (): any => {
      if (!bodyText) return {}
      try {
        return JSON.parse(bodyText)
      } catch {
        return {}
      }
    }

    if (path === '/healthz') {
      return { status: 200, text: 'ok' }
    }

    if (method === 'POST' && path === '/api/v1/login') {
      this.state.get['/api/v1/session'] = { authenticated: true, kind: 'admin', setupRequired: false }
      this.save()
      return { status: 200, json: { ok: true } }
    }

    if (method === 'POST' && path === '/api/v1/logout') {
      this.state.get['/api/v1/session'] = { authenticated: false, kind: 'none', setupRequired: false }
      this.save()
      return { status: 200, json: { ok: true } }
    }

    if (method === 'POST' && path === '/api/v1/restore') {
      return { status: 200, json: { ok: true, domain: this.getDomain() } }
    }

    if (method === 'GET' && path === '/api/v1/certificates/detect') {
      return {
        status: 200,
        json: clone(
          this.state.get['/api/v1/certificates/detect'] || {
            zone: this.getDomain(),
            nameservers: ['192.168.1.53'],
          },
        ),
      }
    }

    if (method === 'GET' && path === '/api/v1/probe') {
      const port = Number(url.searchParams.get('port') || '80')
      const https = port === 443 || port === 8443
      return { status: 200, json: { reachable: true, https, untrustedCert: https, status: 200 } }
    }

    if (method === 'GET' && path === '/api/v1/suggest-domain') {
      return { status: 200, json: clone(this.state.get['/api/v1/suggest-domain'] || { suggestions: ['home.arpa', 'apps.lan'] }) }
    }

    if (method === 'POST' && path === '/api/v1/hosts') {
      return this.createHost(parseBody())
    }

    const hostRestoreMatch = /^\/api\/v1\/hosts\/([^/]+)\/restore$/.exec(path)
    if (method === 'POST' && hostRestoreMatch) {
      return this.restoreHost(decodeURIComponent(hostRestoreMatch[1]))
    }

    const hostDirectMatch = /^\/api\/v1\/hosts\/([^/]+)$/.exec(path)
    if (hostDirectMatch && hostDirectMatch[1] !== 'health' && hostDirectMatch[1] !== 'uptime') {
      const id = decodeURIComponent(hostDirectMatch[1])
      if (method === 'PUT') return this.updateHost(id, parseBody())
      if (method === 'DELETE') return this.deleteHost(id)
    }

    if (method === 'PUT' && path === '/api/v1/settings') {
      const b = parseBody()
      const cur = this.state.get['/api/v1/settings'] || {}
      const domain = String(b.domain || cur.domain || 'home.arpa').trim().replace(/^\.+|\.+$/g, '')
      const isPrivate = /\.(arpa|lan|local|home|internal|test)$/i.test(domain) || !domain.includes('.')
      const updated = {
        ...cur,
        ...b,
        domain,
        mode: isPrivate ? 'private' : 'public',
      }
      this.state.get['/api/v1/settings'] = updated
      if (this.state.get['/api/v1/status']) {
        this.state.get['/api/v1/status'].domain = domain
        this.state.get['/api/v1/status'].mode = updated.mode
        this.state.get['/api/v1/status'].proxyName = `proxy.${domain}`
        this.state.get['/api/v1/status'].adminUrl = `https://proxy.${domain}`
        this.state.get['/api/v1/status'].trustUrl = 'http://192.168.1.40/trust'
      }
      if (this.state.get['/api/v1/trust']) {
        this.state.get['/api/v1/trust'].domain = domain
        this.state.get['/api/v1/trust'].mode = updated.mode
        this.state.get['/api/v1/trust'].needed = isPrivate
        this.state.get['/api/v1/trust'].proxyName = `proxy.${domain}`
      }
      if (this.state.get['/api/v1/certificates']) {
        this.state.get['/api/v1/certificates'].domain = domain
        this.state.get['/api/v1/certificates'].mode = updated.mode
      }
      if (this.state.get['/api/v1/dns-check']) {
        this.state.get['/api/v1/dns-check'].name = `proxy.${domain}`
        if (updated.shortLinks) {
          this.state.get['/api/v1/dns-check'].short = { name: updated.shortLinks, addresses: ['192.168.1.40'] }
        } else {
          delete this.state.get['/api/v1/dns-check'].short
        }
      }
      this.rebuildHostUrls(domain)
      this.save()
      return { status: 200, json: clone(updated) }
    }

    if (method === 'PUT' && path === '/api/v1/listen') {
      const b = parseBody()
      const cur = this.state.get['/api/v1/settings'] || {}
      cur.listen = Array.isArray(b.listen) ? b.listen : []
      this.save()
      return { status: 200, json: clone(cur) }
    }

    if (path === '/api/v1/certificates' && (method === 'PUT' || method === 'DELETE')) {
      const b = parseBody()
      const cur = this.state.get['/api/v1/certificates'] || {}
      if (method === 'DELETE') {
        delete cur.provider
        cur.status = { state: cur.mode === 'private' ? 'manual' : 'failed', message: 'Disconnected' }
      } else {
        cur.provider = b.provider
        cur.status = {
          state: 'ok',
          provider: b.provider,
          issuer: "Let's Encrypt",
          daysLeft: 89,
          notAfter: new Date(Date.now() + 89 * 86400000).toISOString(),
        }
      }
      this.save()
      return { status: 200, json: clone(cur) }
    }

    if (path === '/api/v1/alerts' && method === 'PUT') {
      const b = parseBody()
      const cur = this.state.get['/api/v1/alerts'] || { enabled: true, kind: '', to: '' }
      cur.kind = b.kind || ''
      cur.to = b.url || b.to || ''
      this.state.get['/api/v1/alerts'] = cur
      this.save()
      return { status: 200, json: clone(cur) }
    }
    if (path === '/api/v1/alerts/test' && method === 'POST') {
      return { status: 200, json: { sent: true } }
    }
    if (path === '/api/v1/uptime/enabled' && method === 'PUT') {
      const b = parseBody()
      const on = !!b.enabled
      if (this.state.get['/api/v1/alerts']) this.state.get['/api/v1/alerts'].enabled = on
      if (this.state.get['/api/v1/hosts/uptime']) this.state.get['/api/v1/hosts/uptime'].enabled = on
      this.save()
      return { status: 200, json: clone(this.state.get['/api/v1/alerts'] || { enabled: on, kind: '', to: '' }) }
    }

    if (path === '/api/v1/sources/podman/enabled' && method === 'PUT') {
      const b = parseBody()
      const cur = this.state.get['/api/v1/sources/podman'] || { socket: false, enabled: false, containers: 0 }
      cur.enabled = !!b.enabled
      this.state.get['/api/v1/sources/podman'] = cur
      this.save()
      return { status: 200, json: clone(cur) }
    }

    if (path === '/api/v1/pair/code' && method === 'POST') {
      const code = 'DEMO-7K9P-4X2M'
      return {
        status: 201,
        json: {
          code,
          link: `https://proxy.${this.getDomain()}/link#code=${code}`,
          expiresAt: new Date(Date.now() + 10 * 60000).toISOString(),
        },
      }
    }

    if (path === '/api/v1/tokens' && method === 'POST') {
      const b = parseBody()
      const id = `tok-${++this.state.nextId}`
      const tok = {
        id,
        label: String(b.label || 'script').trim() || 'script',
        createdAt: new Date().toISOString(),
        names: 0,
      }
      const list = this.state.get['/api/v1/tokens']?.tokens || []
      list.push(tok)
      this.state.get['/api/v1/tokens'] = { tokens: list }
      this.save()
      return { status: 201, json: { ...tok, token: `rp_${id}_demo9f8e7d6c5b4a3210fedcba987654` } }
    }

    const tokMatch = /^\/api\/v1\/tokens\/([^/]+)$/.exec(path)
    if (tokMatch) {
      const id = decodeURIComponent(tokMatch[1])
      const list: any[] = this.state.get['/api/v1/tokens']?.tokens || []
      if (method === 'PUT') {
        const b = parseBody()
        const found = list.find((t) => t.id === id)
        if (!found) return { status: 404, json: { error: 'Token not found' } }
        found.disabled = !!b.disabled
        this.save()
        return { status: 200, json: { id, disabled: found.disabled } }
      }
      if (method === 'DELETE') {
        this.state.get['/api/v1/tokens'] = { tokens: list.filter((t) => t.id !== id) }
        this.save()
        return { status: 200, json: { ok: true } }
      }
    }

    if (path === '/api/v1/password' && method === 'PUT') {
      return { status: 200, json: { ok: true } }
    }

    if (method === 'GET' && path === '/api/v1/dns-check') {
      const doc = clone(this.state.get['/api/v1/dns-check'] || { name: `proxy.${this.getDomain()}`, addresses: ['192.168.1.40'], proxyAddresses: ['192.168.1.40'] })
      if (typeof location !== 'undefined' && /^[0-9.]+$/.test(location.hostname) && Array.isArray(doc.addresses) && !doc.addresses.includes(location.hostname)) {
        doc.addresses.push(location.hostname)
      }
      return { status: 200, json: doc }
    }

    if (method === 'GET') {
      if (full in this.state.get) return { status: 200, json: clone(this.state.get[full]) }
      if (path in this.state.get) return { status: 200, json: clone(this.state.get[path]) }
    }

    return { status: 404, json: { error: `Not simulated in browser demo (${method} ${path})` } }
  }

  private createHost(body: any): RpSandboxResult {
    const rawName = String(body.name || '').trim().toLowerCase().replace(/[^a-z0-9-]+/g, '-')
    if (!rawName) return { status: 400, json: { error: 'Enter a name', field: 'name' } }
    const all = this.getHosts()
    if (all.some((h) => !h.deletedAt && (h.name === rawName || (h.extraNames || []).includes(rawName)))) {
      return { status: 409, json: { error: `${rawName}.${this.getDomain()} is already used`, field: 'name' } }
    }
    const domain = this.getDomain()
    const id = `h-${++this.state.nextId}`
    const extras: string[] = Array.isArray(body.extraNames) ? body.extraNames : []
    const now = new Date().toISOString()
    const host = {
      id,
      name: rawName,
      extraNames: extras.length ? extras : undefined,
      target: {
        address: String(body.target?.address || '192.168.1.50'),
        port: Number(body.target?.port || 8080),
        https: !!body.target?.https,
        acceptUntrusted: !!body.target?.acceptUntrusted,
      },
      access: body.access === 'internet' ? 'internet' : 'home',
      ownOrigin: !!body.ownOrigin,
      unwatched: !!body.unwatched,
      ref: body.ref || undefined,
      createdAt: now,
      names: [rawName, ...extras].map((n) => `${n}.${domain}`),
      url: `https://${rawName}.${domain}`,
    }
    all.push(host)
    this.writeHosts(all)

    const healthDoc = this.state.get['/api/v1/hosts/health'] || { health: {} }
    healthDoc.health[id] = { reachable: true, https: host.target.https, untrustedCert: false, status: 200 }
    this.state.get['/api/v1/hosts/health'] = healthDoc

    const hourStart = Math.floor(Date.now() / 3600000) * 3600 - 23 * 3600
    const hours = Array.from({ length: 24 }, (_, idx) => [hourStart + idx * 3600, idx === 23 ? 1 : 0, idx === 23 ? 1 : 0, idx === 23 ? 2 : 0])
    const uEntry = { state: 'up', since: now, day: 100, week: 100, month: 100, avgMs: 2, hours, from: now }
    const upDoc = this.state.get['/api/v1/hosts/uptime'] || { uptime: {}, every: 60, enabled: true }
    upDoc.uptime[id] = uEntry
    this.state.get['/api/v1/hosts/uptime'] = upDoc
    this.state.get[`/api/v1/hosts/${id}/uptime`] = { ...uEntry, outages: [] }

    if (body.ref) {
      const svcs = this.state.get['/api/v1/sources/fjord/services']?.services || []
      const match = svcs.find((s: any) => s.ref === body.ref)
      if (match) {
        match.added = id
        match.addedName = rawName
      }
    }

    this.save()
    return { status: 201, json: clone(host) }
  }

  private updateHost(id: string, body: any): RpSandboxResult {
    const all = this.getHosts()
    const idx = all.findIndex((h) => h.id === id)
    if (idx < 0) return { status: 404, json: { error: 'Name not found' } }
    const cur = all[idx]
    const nextName = body.name ? String(body.name).trim().toLowerCase() : cur.name
    const extras: string[] = Array.isArray(body.extraNames) ? body.extraNames : cur.extraNames || []
    const domain = this.getDomain()
    const updated = {
      ...cur,
      ...body,
      id,
      name: nextName,
      extraNames: extras.length ? extras : undefined,
      target: body.target ? { ...cur.target, ...body.target } : cur.target,
      names: [nextName, ...extras].map((n) => `${n}.${domain}`),
      url: `https://${nextName}.${domain}`,
    }
    all[idx] = updated
    this.writeHosts(all)
    this.save()
    return { status: 200, json: clone(updated) }
  }

  private deleteHost(id: string): RpSandboxResult {
    const all = this.getHosts()
    const found = all.find((h) => h.id === id)
    if (!found) return { status: 404, json: { error: 'Name not found' } }
    found.deletedAt = new Date().toISOString()
    this.writeHosts(all)
    this.save()
    return {
      status: 200,
      json: { id, undoUntil: new Date(Date.now() + 86400000).toISOString() },
    }
  }

  private restoreHost(id: string): RpSandboxResult {
    const all = this.getHosts()
    const found = all.find((h) => h.id === id)
    if (!found) return { status: 404, json: { error: 'Name not found' } }
    delete found.deletedAt
    this.writeHosts(all)
    this.save()
    return { status: 200, json: clone(found) }
  }
}

// A few screens, no dependency: the path is state, links call navigate().
const hashMode = import.meta.env.MODE === 'demo'

function currentPath(): string {
  if (!hashMode) return location.pathname
  const h = location.hash
  if (h.startsWith('#/')) return h.slice(1).split('#')[0]
  return '/hosts'
}

function currentAnchor(): string {
  if (!hashMode) return location.hash
  const h = location.hash
  if (!h.startsWith('#/')) return ''
  const idx = h.indexOf('#', 2)
  return idx >= 0 ? h.slice(idx) : ''
}

let path = $state(currentPath())
let anchor = $state(currentAnchor())

const syncFromLocation = () => {
  path = currentPath()
  anchor = currentAnchor()
}

window.addEventListener('popstate', syncFromLocation)
if (hashMode) {
  window.addEventListener('hashchange', syncFromLocation)
}

export function navigate(to: string, replace = false) {
  const hashIdx = to.indexOf('#')
  const nextPath = (hashIdx >= 0 ? to.slice(0, hashIdx) : to) || '/hosts'
  const nextAnchor = hashIdx >= 0 ? to.slice(hashIdx) : ''
  if (hashMode) {
    const targetHash = '#' + nextPath + nextAnchor
    if (location.hash === targetHash && path === nextPath && anchor === nextAnchor) return
    if (replace) history.replaceState(null, '', targetHash)
    else history.pushState(null, '', targetHash)
    path = nextPath
    anchor = nextAnchor
    return
  }
  if (to === path + anchor) return
  if (replace) history.replaceState(null, '', to)
  else history.pushState(null, '', to)
  // "/settings#dns": the path is what routes; the hash is the screen's.
  path = nextPath
  anchor = nextAnchor
}

export const route = {
  get path() { return path },
  get anchor() { return anchor },
}

/** Intercepts clicks on same-origin links so the app routes them. */
export function link(node: HTMLAnchorElement) {
  let mo: MutationObserver | null = null
  if (hashMode) {
    const syncHref = () => {
      const raw = node.getAttribute('href')
      if (raw && raw.startsWith('/')) node.setAttribute('href', '#' + raw)
    }
    syncHref()
    mo = new MutationObserver(syncHref)
    mo.observe(node, { attributes: true, attributeFilter: ['href'] })
  }
  const onClick = (e: MouseEvent) => {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    const raw = node.getAttribute('href')
    if (!raw || node.target === '_blank') return
    const href = hashMode && raw.startsWith('#/') ? raw.slice(1) : raw
    if (!href.startsWith('/')) return
    e.preventDefault()
    navigate(href)
  }
  node.addEventListener('click', onClick)
  return {
    destroy: () => {
      node.removeEventListener('click', onClick)
      mo?.disconnect()
    },
  }
}

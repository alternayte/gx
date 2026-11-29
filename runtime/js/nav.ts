// The morph navigation module of the Gx runtime (REQ-RTE-12). `just runtime`
// builds this file to nav.js. A page with a layout slot loads it after
// gx.js; it uses the core through __gx. It fetches the slot of a link and
// applies it, and it owns the history entries, the scroll position, the
// focus after a navigation and the prefetch of links.

type Core = {
  apply: (res: Response) => Promise<void>
  busy: (...els: (Element | null)[]) => () => void
  active: () => void
  navigate?: typeof navigate
}

// Pos is the scroll position that a history entry keeps.
type Pos = { x?: number; y?: number } | null

// Kept is the answer of one prefetch, with the layout chain of its request.
type Kept = { at: number; layouts: string; res: Promise<Response | undefined> }

const core = (globalThis as { __gx?: Core }).__gx as Core

// life is how long the runtime keeps the answer of a prefetch: the Turbo
// cache life.
const life = 10000
const cache = new Map<string, Kept>()

const slots = (): HTMLElement[] => [...document.querySelectorAll<HTMLElement>('[data-gx-slot]')]

const layoutChain = (): string => slots().map((el) => el.getAttribute('data-gx-slot') ?? '').join(',')

// pageOf returns the path and the query of a URL: the key of a page.
const pageOf = (url: string): string => {
  const u = new URL(url, location.href)
  return u.pathname + u.search
}

// patches reports whether an answer holds patches, not a page.
const patches = (res: Response): boolean =>
  (res.headers.get('Content-Type') ?? '').includes('text/event-stream') || res.headers.get('Gx-Answer') === 'patches'

// request sends the request of a navigation. fetch throws when a
// same-origin link redirects to a different origin (CORS): the answer is
// then undefined, and the browser loads that link in full.
const request = (url: string, extra: Record<string, string>, signal?: AbortSignal): Promise<Response | undefined> =>
  fetch(pageOf(url), {
    headers: {
      'Gx-Nav': '1',
      'Gx-Layouts': layoutChain(),
      'Datastar-Request': 'true',
      Accept: 'text/event-stream',
      ...extra,
    },
    credentials: 'same-origin',
    signal,
  }).catch(() => undefined)

// take returns the kept answer of a page and forgets it. An answer older
// than life, or for a different layout chain, is not used.
const take = (url: string): Promise<Response | undefined> | undefined => {
  const key = pageOf(url)
  const kept = cache.get(key)
  cache.delete(key)
  if (!kept || Date.now() - kept.at > life || kept.layouts !== layoutChain()) return undefined
  return kept.res
}

// prefetch sends the request of a navigation before the click, with
// Gx-Prefetch: 1, and keeps the answer. It sends nothing when the user asks
// to save data.
const prefetch = (url: string): void => {
  if ((navigator as { connection?: { saveData?: boolean } }).connection?.saveData) return
  const key = pageOf(url)
  const kept = cache.get(key)
  if (kept && Date.now() - kept.at <= life) return
  cache.set(key, { at: Date.now(), layouts: layoutChain(), res: request(key, { 'Gx-Prefetch': '1' }) })
}

// target returns the URL that a morph navigation loads for a link, or ""
// when the browser loads the link itself. The click and the prefetch use
// the same rule.
const target = (a: HTMLAnchorElement): string => {
  if (!document.querySelector('[data-gx-slot]')) return ''
  if (a.target && a.target !== '_self') return ''
  if (a.hasAttribute('download') || a.dataset.gxNav === 'off') return ''
  if ((a.getAttribute('href') ?? '').startsWith('#')) return ''
  const url = new URL(a.href, document.baseURI)
  if (url.origin !== location.origin) return ''
  if (url.pathname === location.pathname && url.search === location.search) return ''
  return url.pathname + url.search + url.hash
}

// prefetchMode returns the prefetch mode of a link: its own
// data-gx-prefetch, else the mode of the app on the deepest slot.
const prefetchMode = (a: HTMLAnchorElement): string =>
  a.dataset.gxPrefetch ?? slots().pop()?.dataset.gxPrefetch ?? 'none'

const anchorOf = (e: Event): HTMLAnchorElement | null =>
  (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null

// reduceMotion reports the user's motion preference (REQ-STY-10).
const reduceMotion = (): boolean => window.matchMedia('(prefers-reduced-motion: reduce)').matches

// dedupeTransitionNames keeps the first view-transition-name and clears
// duplicates before a transition (REQ-STY-08).
const dedupeTransitionNames = (): void => {
  const seen = new Set<string>()
  document.querySelectorAll<HTMLElement>('[style*="view-transition-name"]').forEach((el) => {
    const name = el.style.getPropertyValue('view-transition-name')
    if (name === '') return
    if (seen.has(name)) {
      el.style.removeProperty('view-transition-name')
      el.style.removeProperty('view-transition-class')
      if (document.querySelector('meta[name="gx-dev"]')) {
        console.warn(`gx: duplicate view-transition-name ${name}; the first element keeps it`)
      }
      return
    }
    seen.add(name)
  })
}

// withViewTransition runs update inside a view transition when the browser
// supports one and the user allows motion (REQ-STY-09, REQ-STY-10).
const withViewTransition = async (update: () => Promise<void>): Promise<void> => {
  const doc = document as Document & {
    startViewTransition?: (cb: () => Promise<void>) => { finished: Promise<void> }
  }
  if (typeof doc.startViewTransition !== 'function' || reduceMotion()) {
    await update()
    return
  }
  dedupeTransitionNames()
  const transition = doc.startViewTransition(async () => {
    await update()
  })
  try {
    await transition.finished
  } catch {
    // A skipped transition is not a page error.
  }
}

// announcer is the polite live region that reads the title of a new page.
let announcer: HTMLElement | undefined
const announce = (): void => {
  if (!announcer?.isConnected) {
    announcer = document.createElement('div')
    announcer.setAttribute('aria-live', 'polite')
    announcer.setAttribute('data-gx-announcer', '')
    announcer.style.cssText =
      'position:absolute;width:1px;height:1px;margin:-1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap'
    document.body.append(announcer)
  }
  announcer.textContent = document.title
}

// moveFocus puts focus on [data-gx-focus], else on the first h1, and
// announces the title. An element that takes no focus gets tabindex="-1".
const moveFocus = (): void => {
  if (slots().pop()?.hasAttribute('data-gx-keep-focus')) return
  const el = document.querySelector<HTMLElement>('[data-gx-focus]') ?? document.querySelector<HTMLElement>('h1')
  if (el) {
    if (!el.hasAttribute('tabindex') && el.tabIndex < 0) el.tabIndex = -1
    el.focus({ preventScroll: true })
  }
  announce()
}

// shown is the page in the document now. The browser sends popstate for a
// link to a fragment of the same page too; only a change of the path or of
// the query is a navigation.
let shown = location.pathname + location.search

// pending is the controller of the navigation in flight. A new navigation
// aborts it, so a slow earlier answer never replaces a newer page.
let pending: AbortController | undefined

// navigate fetches the patch of a page and applies it. keep is for the
// reload of the dev loop: the page is the same, so the scroll position, the
// focus and the signal values stay (REQ-DEV-03).
const navigate = async (url: string, push: boolean, keep = false): Promise<void> => {
  clearTimeout(saveTimer)
  pending?.abort()
  const ctrl = new AbortController()
  pending = ctrl
  try {
    await run(url, push, keep, ctrl.signal)
  } finally {
    if (pending === ctrl) pending = undefined
  }
}

const run = async (url: string, push: boolean, keep: boolean, signal: AbortSignal): Promise<void> => {
  // A back or forward navigation restores the position that its entry
  // keeps.
  const back = push ? null : (history.state as Pos)
  const kept = keep ? undefined : take(url)
  const res = await (kept ?? request(url, keep ? { 'Gx-Dev-Reload': '1' } : {}, signal))
  if (signal.aborted) return
  // A page with no layout slot answers HTML, not patches: load it in full.
  if (!res || !res.ok || !res.body || !patches(res) || res.headers.get('Gx-Nav') === 'full') {
    if (keep) location.reload()
    else location.href = url
    return
  }
  // The new page can have a stylesheet of its own (REQ-STY-13). It loads
  // with no effect on the page of now, and takes the place of the
  // stylesheet of now when the new page is in the document. The rules of
  // two stylesheets never apply at the same time: their order decides
  // between a class and its variant.
  const sheets = [...document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"][href*="/_gx/"]')]
  const need = res.headers.get('Gx-Sheet') ?? ''
  let fresh: HTMLLinkElement | undefined
  if (need !== '' && !sheets.some((l) => l.getAttribute('href') === need)) {
    const link = document.createElement('link')
    link.rel = 'stylesheet'
    link.media = 'not all'
    link.href = need
    await new Promise<void>((done) => {
      link.onload = link.onerror = () => done()
      document.head.append(link)
    })
    fresh = link
  }
  if (signal.aborted) {
    fresh?.remove()
    return
  }
  // A morph can make the page short for a moment, and the browser then
  // moves the scroll position to the top. keep puts it back.
  const left = window.scrollX
  const top = window.scrollY
  await withViewTransition(async () => {
    if (signal.aborted) return
    // Back can restore the position of the page of now.
    if (push) history.replaceState({ ...history.state, x: left, y: top }, '')
    // Gx owns scroll: scroll before the morph so an on:visible element of
    // the new page never sees the old scroll position.
    if (!keep) window.scrollTo(0, 0)
    try {
      await core.apply(res)
    } catch (err) {
      if (!signal.aborted) throw err
    }
    if (fresh) {
      fresh.media = 'all'
      for (const old of sheets) old.remove()
    }
    if (signal.aborted) return
    if (keep) window.scrollTo(left, top)
    if (push) {
      // After a redirect the address is the page that answered, with the
      // fragment of the link.
      const to = res.redirected ? pageOf(res.url) + new URL(url, location.href).hash : url
      history.pushState({ gx: true }, '', to)
      shown = pageOf(to)
    }
    core.active()
    if (keep) return
    const id = decodeURIComponent(location.hash.slice(1))
    const at = id === '' ? null : document.getElementById(id)
    if (typeof back?.y === 'number') window.scrollTo(back.x ?? 0, back.y)
    else at?.scrollIntoView()
    moveFocus()
  })
}

// go navigates and marks the link and the document as busy. A new
// navigation takes the mark of the pending one.
let unmark: (() => void) | undefined
const go = (url: string, push: boolean, link: Element | null): void => {
  unmark?.()
  const done = (unmark = core.busy(link, document.documentElement))
  void navigate(url, push).finally(() => {
    if (unmark === done) {
      done()
      unmark = undefined
    }
  })
}

// saveTimer saves the scroll position into the history entry of now when
// the scroll stops, so Forward restores it too. No save runs while a
// navigation is in flight: the page in view is not the page of the entry.
let saveTimer = 0
const savePosition = (): void => {
  clearTimeout(saveTimer)
  if (pending) return
  saveTimer = window.setTimeout(() => {
    if (!pending) history.replaceState({ ...history.state, x: window.scrollX, y: window.scrollY }, '')
  }, 100)
}

// hover prefetches a link 100 ms after the pointer, the focus or a touch
// comes to it, the Turbo default.
let hoverTimer = 0
let hoverURL = ''
const hoverStart = (e: Event): void => {
  const a = anchorOf(e)
  if (!a || prefetchMode(a) !== 'hover') return
  const url = target(a)
  if (url === '' || url === hoverURL) return
  clearTimeout(hoverTimer)
  hoverURL = url
  hoverTimer = window.setTimeout(() => {
    hoverURL = ''
    prefetch(url)
  }, 100)
}
const hoverEnd = (e: Event): void => {
  if (!(e.target as Element | null)?.matches?.('a[href]')) return
  clearTimeout(hoverTimer)
  hoverURL = ''
}

// viewport prefetches a link with the viewport mode when it comes into
// view.
const viewport =
  typeof IntersectionObserver === 'function'
    ? new IntersectionObserver((entries) => {
        for (const e of entries) {
          if (!e.isIntersecting) continue
          const url = target(e.target as HTMLAnchorElement)
          if (url !== '') prefetch(url)
        }
      })
    : undefined
const watched = new WeakSet<Element>()
const watchLinks = (): void => {
  if (!viewport || !document.querySelector('[data-gx-slot]')) return
  document.querySelectorAll<HTMLAnchorElement>('a[href]').forEach((a) => {
    if (watched.has(a) || prefetchMode(a) !== 'viewport') return
    watched.add(a)
    viewport.observe(a)
  })
}

// clearOnWrite forgets every kept answer when a write request goes out:
// the write can change any page.
const native = globalThis.fetch.bind(globalThis)
globalThis.fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase()
  if (method !== 'GET' && method !== 'HEAD') cache.clear()
  return native(input, init)
}

// The dev client morphs the page through navigate after a rebuild
// (REQ-DEV-03).
core.navigate = navigate

if ('scrollRestoration' in history) history.scrollRestoration = 'manual'
document.addEventListener('click', (e) => {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
  const a = anchorOf(e)
  if (!a) return
  const url = target(a)
  if (url === '') return
  e.preventDefault()
  // A click before the hover delay ends needs no prefetch.
  clearTimeout(hoverTimer)
  hoverURL = ''
  go(url, true, a)
})
window.addEventListener('popstate', () => {
  const next = location.pathname + location.search
  if (next === shown) return
  shown = next
  go(next, false, null)
})
window.addEventListener('scroll', savePosition, { passive: true })
document.addEventListener('mouseenter', hoverStart, true)
document.addEventListener('focusin', hoverStart)
document.addEventListener('touchstart', hoverStart, { capture: true, passive: true })
document.addEventListener('mouseleave', hoverEnd, true)
document.addEventListener('focusout', hoverEnd)
// A write of the htmx adapter goes through XMLHttpRequest, not fetch.
document.addEventListener('htmx:configRequest', (e) => {
  if ((e as CustomEvent<{ verb?: string }>).detail.verb !== 'get') cache.clear()
})
new MutationObserver(watchLinks).observe(document.documentElement, { subtree: true, childList: true })
watchLinks()

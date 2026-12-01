// The morph navigation module of the Gx runtime (REQ-RTE-12). `just runtime`
// builds this file to nav.js. A page with a layout slot loads it after
// gx.js; it uses the core through __gx. It fetches the slot of a link and
// applies it, and it owns the history entries, the scroll position, the
// focus after a navigation, the prefetch of links, the copies of the pages
// for Back and Forward, and the submit of a GET form.

type Core = {
  apply: (res: Response) => Promise<void>
  busy: (...els: (Element | null)[]) => () => void
  active: () => void
  navigate?: (url: string, push: boolean, keep: boolean) => Promise<void>
}

// How is the kind of one navigation. push adds a history entry: a link or
// a form. pop is Back or Forward. keep is the reload of the dev loop: the
// page is the same, so the scroll position, the focus and the signal values
// stay (REQ-DEV-03). shown is true when a kept copy of the page is in the
// document already. A navigation with none of them is a refresh of the
// page of now: a link to it.
type How = { push?: boolean; pop?: boolean; keep?: boolean; shown?: boolean }

// Copy is the kept copy of one page: the content of its outermost slot,
// the id of that slot and the title.
type Copy = { html: string; root: string; title: string }

// Pos is the scroll position that a history entry keeps.
type Pos = { x?: number; y?: number } | null

// Kept is the answer of one prefetch, with the layout chain of its request.
type Kept = { at: number; layouts: string; res: Promise<Response | undefined> }

const core = (globalThis as { __gx?: Core }).__gx as Core

// shown is the page in the document now. The browser sends popstate for a
// link to a fragment of the same page too; only a change of the path or of
// the query is a navigation.
let shown = location.pathname + location.search

// life is how long the runtime keeps the answer of a prefetch: the Turbo
// cache life.
const life = 10000
const cache = new Map<string, Kept>()

// copies holds the kept copies of the pages that a navigation replaced,
// keyed by path and query, the last 10 only. The page of the first load
// has no patch of its own, so the copy is of the document.
const copies = new Map<string, Copy>()
const copiesMax = 10

// noStore is true when the answer of the page of now has Cache-Control:
// no-store: the runtime keeps no copy of it. The server marks the page of
// a full load with a meta element.
let noStore = document.querySelector('meta[name="gx-no-store"]') !== null

const slots = (): HTMLElement[] => [...document.querySelectorAll<HTMLElement>('[data-gx-slot]')]

// layoutChain lists each layout slot of the page with the hash of its
// layout, "id=hash", from the root layout inwards. The server answers one
// morph of the body when a hash differs (REQ-RTE-12).
const layoutChain = (): string =>
  slots()
    .map((el) => `${el.getAttribute('data-gx-slot') ?? ''}=${el.getAttribute('data-gx-layout-hash') ?? ''}`)
    .join(',')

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
  // A link to the page of now is a refresh: it needs a new answer.
  if (key === shown) return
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
  // A link to a fragment of the page of now keeps the browser default. A
  // link to the page of now with no fragment refreshes it.
  if (url.pathname === location.pathname && url.search === location.search && url.hash !== '') return ''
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

// limbo is true while the slot shows a pending view and the page of the
// address is gone from the document (REQ-RTE-12).
let limbo = false

// keepCopy keeps a copy of the page of now under key, before a navigation
// replaces it. A page with Cache-Control: no-store gets no copy.
const keepCopy = (key: string): void => {
  // A pending view is not the page of key: the copy of key stays as it was.
  if (limbo) return
  copies.delete(key)
  const slot = slots()[0]
  if (noStore || !slot) return
  copies.set(key, { html: slot.innerHTML, root: slot.getAttribute('data-gx-slot') ?? '', title: document.title })
  if (copies.size > copiesMax) copies.delete(copies.keys().next().value as string)
}

// isLoad reports whether an element runs an action when it comes into the
// page: on:load is data-init under Datastar and an hx-trigger that starts
// with load under htmx.
const isLoad = (el: Element): boolean =>
  [...el.attributes].some((a) => a.name.startsWith('data-init') || (a.name === 'hx-trigger' && /^\s*load\b/.test(a.value)))

const loads = (root: ParentNode): Element[] => [...root.querySelectorAll('*')].filter(isLoad)

// initOf returns the data-init attributes of an element, names and values.
const initOf = (el: Element): string =>
  [...el.attributes]
    .filter((a) => a.name.startsWith('data-init'))
    .map((a) => a.name + '=' + a.value)
    .join(' ')

// held holds the on:load elements of a kept copy. Their trigger attributes
// carry the prefix data-gx-held- until the answer of the server: the copy
// and its answer run each on:load action one time, after the answer.
const held = new Set<Element>()
const heldPrefix = 'data-gx-held-'

// hold renames the trigger attributes of the on:load elements under root.
// A copy of a page with held elements holds them as they are.
const hold = (root: ParentNode): void => {
  for (const el of root.querySelectorAll('*')) {
    if ([...el.attributes].some((a) => a.name.startsWith(heldPrefix))) held.add(el)
  }
  for (const el of loads(root)) {
    for (const a of [...el.attributes]) {
      if (!a.name.startsWith('data-init') && a.name !== 'hx-trigger') continue
      el.setAttribute(heldPrefix + a.name, a.value)
      el.removeAttribute(a.name)
    }
    held.add(el)
  }
}

// release gives the held elements their trigger attributes back, so the
// adapter runs them: the copy stays when its answer fails.
const release = (): void => {
  for (const el of held) {
    if (!el.isConnected) continue
    for (const a of [...el.attributes]) {
      if (!a.name.startsWith(heldPrefix)) continue
      el.removeAttribute(a.name)
      el.setAttribute(a.name.slice(heldPrefix.length), a.value)
    }
    htmxOf()?.process(el)
  }
  held.clear()
}

const htmxOf = (): { process: (el: Element) => void } | undefined =>
  (globalThis as { htmx?: { process: (el: Element) => void } }).htmx

// patchedRoot returns the element that the answer of a navigation put new
// content into: the slot of the deepest layout that the page kept, or the
// body when the answer morphed the body (a kept layout changed its hash,
// or no layout stayed). was holds the slots and their hashes before.
const patchedRoot = (was: [Element, string][]): Element => {
  const now = slots()
  let n = 0
  while (n < was.length && n < now.length && was[n][0] === now[n]) n++
  for (let i = 0; i < n; i++) if (now[i].getAttribute('data-gx-layout-hash') !== was[i][1]) return document.body
  return n > 0 ? now[n - 1] : document.body
}

// rerun runs the on:load actions of the content that a navigation applied,
// one time, as a full load does (REQ-RTE-12). A morph keeps an element whose
// action ran before, and an adapter runs on:load only for an element that
// comes into the page: such an element gets a copy of itself in its place.
// A new element ran its action already. A held element of a kept copy gets
// its trigger back from the morph: Datastar runs it on the change of the
// attribute. htmx ran its first init on the copy, so under htmx it gets a
// copy of itself too. Datastar also runs a kept element whose data-init
// value the morph changed: a copy would run it a second time.
const rerun = (root: Element, before: Map<Element, string>): void => {
  const again: Element[] = []
  for (const el of loads(root)) {
    if (held.delete(el) && !htmxOf()) continue
    if (before.get(el) !== initOf(el) || again.some((o) => o.contains(el))) continue
    again.push(el)
  }
  for (const el of again) {
    const fresh = el.cloneNode(true) as Element
    el.replaceWith(fresh)
    htmxOf()?.process(fresh)
  }
  release()
}

// showCopy puts the kept copy of a page into the outermost slot, when the
// page of now has the same root layout. The answer of the server then
// morphs the page: the Turbo preview rule. Its on:load actions wait for
// the answer.
const showCopy = (key: string): boolean => {
  const copy = copies.get(key)
  const slot = slots()[0]
  if (!copy || !slot || slot.getAttribute('data-gx-slot') !== copy.root) return false
  release()
  const t = document.createElement('template')
  t.innerHTML = copy.html
  hold(t.content)
  slot.replaceChildren(t.content)
  document.title = copy.title
  noStore = false
  // htmx wires the elements that it did not swap only through process.
  htmxOf()?.process(slot)
  return true
}

// failed handles a navigation that got no answer. A link to a different
// origin through a redirect makes fetch throw too: a second request that
// does not follow the redirect tells the two apart. The browser loads such
// a link. A network failure keeps the page and shows the error toast; a
// page with no toaster loads the URL, so the browser shows its error. So
// does Back with no kept copy: the page in view is not the page of the
// address.
const failed = async (url: string, how: How, signal: AbortSignal): Promise<void> => {
  const answer = await fetch(pageOf(url), { headers: { 'Gx-Nav': '1' }, credentials: 'same-origin', redirect: 'manual', signal }).catch(
    () => undefined,
  )
  if (signal.aborted) return
  const toast = document.querySelector<HTMLTemplateElement>('template[data-gx-toast-nav]')
  const toaster = document.querySelector('[data-gx-toaster]')
  if (answer || !toast || !toaster || how.keep || (how.pop && !how.shown)) {
    location.href = url
    return
  }
  // The kept copy stays: its on:load actions run now.
  release()
  toaster.append(toast.content.cloneNode(true))
}

// pending is the controller of the navigation in flight. A new navigation
// aborts it, so a slow earlier answer never replaces a newer page. latest
// is the controller of the newest navigation: its answer can still stream
// the deferred sections of the page after the page is in. A new navigation
// aborts that stream too.
let pending: AbortController | undefined
let latest: AbortController | undefined

// navigate fetches the patch of a page and applies it. It ends when the
// page is in; the deferred sections of the page come after it.
const navigate = async (url: string, how: How): Promise<void> => {
  clearTimeout(saveTimer)
  latest?.abort()
  const ctrl = new AbortController()
  pending = latest = ctrl
  try {
    await run(url, how, ctrl.signal)
  } finally {
    if (pending === ctrl) pending = undefined
  }
}

// frames returns the frames of an event stream as an answer that the core
// applies.
const frames = (text: string): Response => new Response(text, { headers: { 'Content-Type': 'text/event-stream' } })

// Part is a part of the answer of a navigation: "pending" is the pending
// view of the page and ends with the frame gx-pending, "page" is the page
// and ends with the frame gx-head, and "late" is one deferred section after
// the page (REQ-RTE-12).
type Part = (kind: 'pending' | 'page' | 'late', text: string, min: number) => Promise<void>

// split reads the event stream of an answer and gives each part to part,
// one after the other. An abort of the navigation stops the read and
// closes the answer, so the server stops the deferred values.
const split = async (res: Response, signal: AbortSignal, part: Part): Promise<void> => {
  const reader = res.body?.getReader()
  if (!reader) return part('page', '', 0)
  const stop = (): void => void reader.cancel().catch(() => undefined)
  signal.addEventListener('abort', stop)
  const decoder = new TextDecoder()
  let buffer = ''
  let text = ''
  let landed = false
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (signal.aborted) return
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      for (let at = buffer.indexOf('\n\n'); at >= 0; at = buffer.indexOf('\n\n')) {
        const frame = buffer.slice(0, at + 2)
        buffer = buffer.slice(at + 2)
        text += frame
        const event = /^event: *(\S+)/m.exec(frame)?.[1]
        if (landed) await part('late', text, 0)
        else if (event === 'gx-pending') await part('pending', text, Number(/^data: *(\d+)/m.exec(frame)?.[1] ?? 0))
        else if (event === 'gx-head') {
          landed = true
          await part('page', text, 0)
        } else continue
        text = ''
        if (signal.aborted) return
      }
    }
    if (!landed) await part('page', text + buffer, 0)
  } finally {
    signal.removeEventListener('abort', stop)
  }
}

const run = async (url: string, how: How, signal: AbortSignal): Promise<void> => {
  const { push = false, pop = false, keep = false, shown: previewed = false } = how
  // A back or forward navigation restores the position that its entry
  // keeps.
  const back = pop ? (history.state as Pos) : null
  const kept = keep ? undefined : take(url)
  const res = await (kept ?? request(url, keep ? { 'Gx-Dev-Reload': '1' } : {}, signal))
  if (signal.aborted) return
  if (!res) {
    await failed(url, how, signal)
    return
  }
  // A page with no shared layout, a redirect and an answer that is not
  // patches, such as a page with no layout slot, load in full: the page
  // can have a different layout. An answer of patches with an error
  // status, such as the 404 component in the slot, is applied.
  if (res.headers.get('Gx-Nav') === 'full' || res.redirected || !patches(res)) {
    if (keep) location.reload()
    else location.href = res.redirected ? pageOf(res.url) + new URL(url, location.href).hash : url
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
  // moves the scroll position to the top. still puts it back.
  const left = window.scrollX
  const top = window.scrollY
  const still = keep || previewed
  // leave runs one time, before the first part of the answer goes in:
  // Back can restore the position and the copy of the page of now, as the
  // user left it.
  let gone = false
  const leave = (): void => {
    if (gone) return
    gone = true
    if (push) {
      history.replaceState({ ...history.state, x: left, y: top }, '')
      keepCopy(shown)
    }
    // Gx owns scroll: scroll before the morph so an on:visible element of
    // the new page never sees the old scroll position.
    if (!still) window.scrollTo(0, 0)
  }
  const sheet = (): void => {
    if (!fresh) return
    fresh.media = 'all'
    for (const old of sheets) old.remove()
    fresh = undefined
  }
  // busy is the slot that shows the pending view, until when is the time
  // that it shows it until at least.
  let busy: Element | undefined
  let until = 0
  // A slow page sends its pending view first (REQ-RTE-12). The slot is
  // busy while it shows: the pending view is not a page, so focus and the
  // announcement wait for the page. A kept copy and a reload show no
  // pending view.
  const showPending = async (text: string, min: number): Promise<void> => {
    if (still) return
    const was = slots().map((el): [Element, string] => [el, el.getAttribute('data-gx-layout-hash') ?? ''])
    await withViewTransition(async () => {
      if (signal.aborted) return
      leave()
      await core.apply(frames(text))
      sheet()
    })
    if (signal.aborted) return
    limbo = true
    busy = patchedRoot(was)
    busy.setAttribute('aria-busy', 'true')
    // A newer navigation takes the slot: the mark goes.
    signal.addEventListener('abort', () => busy?.removeAttribute('aria-busy'), { once: true })
    until = Date.now() + min
  }
  const showPage = async (apply: () => Promise<void>): Promise<void> => {
    // The pending view stays for its minimum time: a page that comes just
    // after it does not flicker.
    if (until > Date.now()) await new Promise((done) => setTimeout(done, until - Date.now()))
    const update = async (): Promise<void> => {
      if (signal.aborted) return
      leave()
      const was = slots().map((el): [Element, string] => [el, el.getAttribute('data-gx-layout-hash') ?? ''])
      const before = new Map([...loads(document), ...held].map((el): [Element, string] => [el, initOf(el)]))
      try {
        await apply()
      } catch (err) {
        if (!signal.aborted) throw err
      }
      busy?.removeAttribute('aria-busy')
      limbo = false
      sheet()
      if (signal.aborted) return
      if (!keep) rerun(patchedRoot(was), before)
      noStore = /no-store/.test(res.headers.get('Cache-Control') ?? '')
      if (still) window.scrollTo(left, top)
      if (push) {
        history.pushState({ gx: true }, '', url)
        shown = pageOf(url)
      }
      core.active()
      if (still) return
      const id = decodeURIComponent(location.hash.slice(1))
      const at = id === '' ? null : document.getElementById(id)
      if (typeof back?.y === 'number') window.scrollTo(back.x ?? 0, back.y)
      else at?.scrollIntoView()
      moveFocus()
    }
    // The answer to a kept copy morphs the same page: no transition.
    if (previewed) await update()
    else await withViewTransition(update)
  }
  // An adapter that answers with HTML sends the page in one part.
  if (!(res.headers.get('Content-Type') ?? '').includes('text/event-stream')) return showPage(() => core.apply(res))
  // The navigation ends when the page is in. The deferred sections of the
  // page come after it in the same answer, each one when its value is
  // ready, and they never move focus.
  let land = (): void => undefined
  const landed = new Promise<void>((done) => (land = done))
  let failure: unknown
  let paged = false
  void split(res, signal, async (kind, text, min) => {
    if (kind === 'pending') return showPending(text, min)
    if (kind === 'late') return core.apply(frames(text))
    await showPage(() => core.apply(frames(text)))
    paged = true
    land()
  })
    .catch((err: unknown) => {
      failure = err
    })
    .finally(land)
  await landed
  if (failure === undefined || signal.aborted || paged) return
  // The answer broke before the page came. The pending view is not a
  // page: the browser loads the URL.
  if (gone) location.href = url
  else throw failure
}

// closeAround closes each open overlay around the link or the form of a
// navigation: a dialog, a popover, or a custom overlay that the behaviour
// runtime opened (data-gx-open with no value; a trigger has a selector). A
// full load removes them, and a morph keeps the layout, so the runtime
// closes them at the click (issue 46). The behaviour runtime closes an overlay on gx:close;
// a page with no behaviour runtime gets the plain close.
const closeAround = (el: Element): void => {
  for (let at = el.parentElement; at; at = at.parentElement) {
    const open = () => at!.matches('dialog[open],[popover]:popover-open,[data-gx-open=""]')
    if (!open()) continue
    at.dispatchEvent(new CustomEvent('gx:close', { bubbles: true }))
    if (!open()) continue
    if (at instanceof HTMLDialogElement) at.close()
    else if (at.matches(':popover-open')) at.hidePopover()
    else at.removeAttribute('data-gx-open')
  }
}

// go navigates and marks the link and the document as busy. A new
// navigation takes the mark of the pending one.
let unmark: (() => void) | undefined
const go = (url: string, how: How, link: Element | null): void => {
  if (link) closeAround(link)
  unmark?.()
  const done = (unmark = core.busy(link, document.documentElement))
  void navigate(url, how).finally(() => {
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

// A write request forgets every kept answer and every kept copy of a page:
// the write can change any page.
const native = globalThis.fetch.bind(globalThis)
globalThis.fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase()
  if (method !== 'GET' && method !== 'HEAD') forget()
  return native(input, init)
}

// forget drops the kept answers and the kept copies of the pages.
const forget = (): void => {
  cache.clear()
  copies.clear()
}

// formData holds the fields of a form and the name and value of the button
// that submitted it, as the submit of the browser does. A browser that does
// not take the submitter throws, and gets them appended.
const formData = (form: HTMLFormElement, submitter: HTMLElement | null): FormData => {
  try {
    return new FormData(form, submitter)
  } catch {
    const data = new FormData(form)
    const name = submitter?.getAttribute('name')
    if (name) data.append(name, (submitter as HTMLButtonElement).value ?? '')
    return data
  }
}

// formTarget returns the URL that a morph navigation loads for the submit
// of a form, or "" when the browser submits it: a GET form of this origin
// with no data-gx-form (the form module owns those) in a page with a slot.
const formTarget = (form: HTMLFormElement, submitter: HTMLElement | null): string => {
  if (!document.querySelector('[data-gx-slot]')) return ''
  if (form.hasAttribute('data-gx-form') || form.dataset.gxNav === 'off') return ''
  const method = submitter?.getAttribute('formmethod') ?? form.getAttribute('method') ?? 'get'
  if (method.toLowerCase() !== 'get') return ''
  const into = submitter?.getAttribute('formtarget') ?? form.target
  if (into && into !== '_self') return ''
  const action = new URL(submitter?.getAttribute('formaction') ?? form.action, document.baseURI)
  if (action.origin !== location.origin) return ''
  const query = new URLSearchParams()
  formData(form, submitter).forEach((value, key) => query.append(key, typeof value === 'string' ? value : value.name))
  return action.pathname + '?' + query.toString() + action.hash
}

// The dev client morphs the page through navigate after a rebuild
// (REQ-DEV-03).
core.navigate = (url, push, keep) => navigate(url, { push, keep })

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
  // A link to the page of now refreshes it: no new history entry.
  go(url, { push: pageOf(url) !== shown }, a)
})
// A GET form, such as a search, submits as a morph navigation. A handler
// of the page that takes the submit runs first.
document.addEventListener('submit', (e) => {
  const form = e.target
  if (e.defaultPrevented || !(form instanceof HTMLFormElement)) return
  const submitter = (e as SubmitEvent).submitter as HTMLElement | null
  const url = formTarget(form, submitter)
  if (url === '') return
  e.preventDefault()
  go(url, { push: true }, form)
})
// Back and Forward show the kept copy of the page at once, at its scroll
// position, and the answer of the server then morphs it.
window.addEventListener('popstate', () => {
  const next = location.pathname + location.search
  if (next === shown) return
  keepCopy(shown)
  shown = next
  const preview = showCopy(next)
  if (preview) {
    const back = history.state as Pos
    window.scrollTo(back?.x ?? 0, typeof back?.y === 'number' ? back.y : 0)
    core.active()
    moveFocus()
  }
  go(next, { pop: true, shown: preview }, null)
})
window.addEventListener('scroll', savePosition, { passive: true })
document.addEventListener('mouseenter', hoverStart, true)
document.addEventListener('focusin', hoverStart)
document.addEventListener('touchstart', hoverStart, { capture: true, passive: true })
document.addEventListener('mouseleave', hoverEnd, true)
document.addEventListener('focusout', hoverEnd)
// A write of the htmx adapter goes through XMLHttpRequest, not fetch.
document.addEventListener('htmx:configRequest', (e) => {
  if ((e as CustomEvent<{ verb?: string }>).detail.verb !== 'get') forget()
})
new MutationObserver(watchLinks).observe(document.documentElement, { subtree: true, childList: true })
watchLinks()

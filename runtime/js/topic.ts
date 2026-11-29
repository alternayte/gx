// The topic module (REQ-ACT-22). A page loads it only when an element
// listens to a server topic: the element carries data-gx-topic with the
// token of the topic. The module opens one stream for every token of the
// page. The stream says which topic changed, and the module dispatches the
// DOM event gx-topic on each element that listens to it. The adapter maps
// on:topic to a listener of that event, which runs the action of the
// element. The stream carries no HTML and no data.

const attr = 'data-gx-topic'

// The stream is next to the module: /_gx/topics, with the module at
// /_gx/v/<hash>/topic.js or at its old URL /_gx/topic.js (REQ-RTE-21).
const url = new URL('./topics', import.meta.url).href.replace(/\/v\/[^/]+\/topics$/, '/topics')

// A token is "<key>.<expiry>.<signature>". The first part names the topic.
const topicOf = (token: string): string => token.slice(0, token.indexOf('.'))
const expiryOf = (token: string): number => Number(token.split('.')[1]) || 0

// renewed holds the newest token of each topic that the stream gave.
const renewed = new Map<string, string>()

let source: EventSource | null = null
let open = ''
let queued = false
// missed is true after an error of the stream: a Publish can have come
// while the stream was not open, so the page asks for its state when the
// stream opens again.
let missed = false
// delay is the wait before the module opens a stream again that the
// server closed: 1 s, two times longer after each failure, at most 30 s.
let delay = 1000
let retry = 0

// tokens returns the newest token of each topic of the page, in order.
const tokens = (): string[] => {
  const newest = new Map(renewed)
  document.querySelectorAll(`[${attr}]`).forEach((el) => {
    const token = el.getAttribute(attr) ?? ''
    if (token.indexOf('.') < 1) return
    const have = newest.get(topicOf(token))
    if (!have || expiryOf(token) > expiryOf(have)) newest.set(topicOf(token), token)
  })
  // A topic that no element listens to any more leaves the stream.
  const listened = new Set<string>()
  document.querySelectorAll(`[${attr}]`).forEach((el) => listened.add(topicOf(el.getAttribute(attr) ?? '')))
  return [...newest].filter(([topic]) => listened.has(topic)).map(([, token]) => token).sort()
}

// pull dispatches gx-topic on each element that listens to a topic, or to
// each topic: the action of each element then runs.
const pull = (topic?: string): void => {
  document.querySelectorAll(`[${attr}]`).forEach((el) => {
    if (topic === undefined || topicOf(el.getAttribute(attr) ?? '') === topic) el.dispatchEvent(new CustomEvent('gx-topic'))
  })
}

// sync opens the stream again when the set of tokens changed: after a
// patch, a navigation or a renewal.
const sync = (): void => {
  queued = false
  const list = tokens()
  const query = list.map((t) => 't=' + encodeURIComponent(t)).join('&')
  if (query === open) return
  clearTimeout(retry)
  source?.close()
  source = null
  open = query
  if (query === '') return
  const s = new EventSource(url + '?' + query)
  s.addEventListener('gx-topic', (e) => pull((e as MessageEvent<string>).data))
  s.addEventListener('gx-topic-key', (e) => {
    for (const token of (e as MessageEvent<string>).data.split(' ')) {
      if (token !== '') renewed.set(topicOf(token), token)
    }
    sync()
  })
  s.onopen = () => {
    delay = 1000
    if (missed) {
      missed = false
      pull()
    }
  }
  // The browser opens the stream again after a network error by itself.
  // An answer that is not a stream closes it for good: the module asks for
  // the status. A 403 says that the tokens expired: the page asks for its
  // state one time, and the patch of its actions brings new tokens, which
  // open the stream again. Each other answer opens it again after the
  // delay.
  s.onerror = () => {
    missed = true
    if (s.readyState !== EventSource.CLOSED) return
    const stop = new AbortController()
    void fetch(s.url, { signal: stop.signal })
      .then((res) => res.status, () => 0)
      .then((status) => {
        stop.abort()
        if (source !== s) return
        if (status === 403) {
          missed = false
          pull()
          return
        }
        retry = window.setTimeout(() => {
          open = ''
          sync()
        }, delay)
        delay = Math.min(delay * 2, 30000)
      })
  }
  source = s
}

const later = (): void => {
  if (queued) return
  queued = true
  setTimeout(sync, 0)
}

new MutationObserver(later).observe(document.documentElement, {
  subtree: true,
  childList: true,
  attributes: true,
  attributeFilter: [attr],
})
sync()

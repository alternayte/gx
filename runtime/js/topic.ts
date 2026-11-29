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

// sync opens the stream again when the set of tokens changed: after a
// patch, a navigation or a renewal.
const sync = (): void => {
  queued = false
  const list = tokens()
  const query = list.map((t) => 't=' + encodeURIComponent(t)).join('&')
  if (query === open) return
  source?.close()
  source = null
  open = query
  if (query === '') return
  const s = new EventSource(url + '?' + query)
  s.addEventListener('gx-topic', (e) => {
    const topic = (e as MessageEvent<string>).data
    document.querySelectorAll(`[${attr}]`).forEach((el) => {
      if (topicOf(el.getAttribute(attr) ?? '') === topic) el.dispatchEvent(new CustomEvent('gx-topic'))
    })
  })
  s.addEventListener('gx-topic-key', (e) => {
    for (const token of (e as MessageEvent<string>).data.split(' ')) {
      if (token !== '') renewed.set(topicOf(token), token)
    }
    sync()
  })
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

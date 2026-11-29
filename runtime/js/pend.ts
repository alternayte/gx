// The pending state of the element of an on: action (REQ-ACT-08). The
// adapter starts the expression of a user event with __gx.pend(el): the
// element gets aria-busy while its requests are in flight, and a click, a
// double click or a submit does not run a second time then.

type Entry = { n: number; many: boolean; done: () => void }

const pending = new WeakMap<Element, Entry>()

// pend reports whether the action of the element runs. many is true for a
// concurrent invocation and for an event that is not a repeat of the first,
// such as input: it always runs. mark marks the element and returns the
// function that clears the mark.
export const pend = (el: Element, many: boolean, mark: (el: Element) => () => void): boolean => {
  const p = pending.get(el)
  if (!p) pending.set(el, { n: 0, many, done: mark(el) })
  else if (!many && !p.many) return false
  else p.many &&= many
  return true
}

// held reports whether a guarded request of the element is in flight. An
// optimistic directive of the element then changes no signal (REQ-ACT-18).
export const held = (el: Element): boolean => pending.get(el)?.many === false

// settle counts the requests of the element from the datastar-fetch events.
// Datastar 1.0.4 sends started at the start of each request and finished at
// its end, also after an error status, an abort of its request
// cancellation and the removal of the element; error comes before finished
// and is not counted. The mark goes with the last request.
export const settle = (type: string, el: Element): void => {
  const p = pending.get(el)
  if (!p) return
  if (type === 'started') p.n++
  else if (type === 'finished' && --p.n <= 0) {
    pending.delete(el)
    p.done()
  }
}

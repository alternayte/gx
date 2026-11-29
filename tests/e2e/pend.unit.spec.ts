// The pending state of the element of an on: action (REQ-ACT-08): the
// count of its requests from the datastar-fetch events of Datastar 1.0.4.
import { expect, test } from 'bun:test'
import { held, pend, settle } from '../../runtime/js/pend'

// marker counts the marks of each element that are on now.
const marker = () => {
  const on = new Map<Element, number>()
  const mark = (el: Element): (() => void) => {
    on.set(el, (on.get(el) ?? 0) + 1)
    return () => on.set(el, (on.get(el) ?? 0) - 1)
  }
  return { mark, busy: (el: Element): boolean => (on.get(el) ?? 0) > 0 }
}

const el = (): Element => ({}) as Element

test('REQ-ACT-08 an error of one request of a concurrent element keeps the mark of the other', () => {
  const { mark, busy } = marker()
  const button = el()
  expect(pend(button, true, mark)).toBe(true)
  settle('started', button)
  expect(pend(button, true, mark)).toBe(true)
  settle('started', button)
  // The first answer has an error status: Datastar sends error, then
  // finished.
  settle('error', button)
  settle('finished', button)
  expect(busy(button)).toBe(true)
  settle('finished', button)
  expect(busy(button)).toBe(false)
})

test('REQ-ACT-08 the end of an old request does not free a newer request of the element', () => {
  const { mark, busy } = marker()
  const button = el()
  expect(pend(button, false, mark)).toBe(true)
  settle('started', button)
  // A second click while the request is in flight does not run.
  expect(pend(button, false, mark)).toBe(false)
  expect(held(button)).toBe(true)
  settle('error', button)
  // error does not free the element: finished comes after it.
  expect(pend(button, false, mark)).toBe(false)
  settle('finished', button)
  expect(busy(button)).toBe(false)
  expect(held(button)).toBe(false)
  expect(pend(button, false, mark)).toBe(true)
  settle('started', button)
  // A finished of no request of the element in flight changes nothing.
  settle('finished', el())
  expect(pend(button, false, mark)).toBe(false)
  expect(busy(button)).toBe(true)
})

test('REQ-ACT-08 an aborted request ends with finished and frees the element', () => {
  const { mark, busy } = marker()
  const input = el()
  // An input event is not guarded: the newer request cancels the older.
  expect(pend(input, true, mark)).toBe(true)
  settle('started', input)
  expect(held(input)).toBe(false)
  expect(pend(input, true, mark)).toBe(true)
  settle('started', input)
  settle('finished', input)
  settle('finished', input)
  expect(busy(input)).toBe(false)
})

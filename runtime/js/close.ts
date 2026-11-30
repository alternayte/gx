// The overlays that a request closes, and the modal dialogs that a patch
// closes (REQ-REG-07).
import { failed } from './optimistic'

type Answer = Parameters<typeof failed>[0]

// overlayOf returns the overlay that the element closes when its request
// succeeds: the nearest overlay of data-gx-close="success" on the element
// or on a parent of it, such as its form. It is null for each other element.
export const overlayOf = (el: Element | null | undefined): Element | null => {
  const at = el?.closest?.('[data-gx-close="success"]')
  return at ? (at.closest('[data-gx-dismiss]') ?? at.closest('dialog[open],[popover]:popover-open')) : null
}

// closeOn closes the overlay when the answer has no error status, no
// Gx-Error header and no field error (the server marks a field error with
// Gx-Error too). The behaviour runtime closes it on gx:close.
export const closeOn = (overlay: Element | null, res: Answer | undefined): void => {
  if (overlay && res && !failed(res)) overlay.dispatchEvent(new CustomEvent('gx:close', { bubbles: true }))
}

// next is the overlay of the on: action that Datastar started in this task.
// Datastar dispatches started and then calls fetch in the same task, so the
// next fetch is the request of that action.
let next: Element | null = null

// started marks the request of an on: element that Datastar starts.
export const started = (el: Element): void => {
  next = overlayOf(el)
  if (next) queueMicrotask(() => (next = null))
}

// track closes the overlay of the request when its answer arrives.
export const track = (request: Promise<Response>): Promise<Response> => {
  const overlay = next
  next = null
  if (overlay) request.then((res) => closeOn(overlay, res), () => {})
  return request
}

// shut closes each modal dialog that the new content of a patch renders
// closed, before the morph. A morph removes the open attribute, and the
// browser runs no close steps for that: the dialog stays modal, and the rest
// of the page stays inert. The counterpart of a dialog is the element with
// its id in the new content. A dialog with no id has its counterpart at the
// same position below its nearest parent with an id, or below at: the
// element whose new children root holds (a patch of the inner mode).
export const shut = (root: ParentNode, at?: Element | null): void => {
  document.querySelectorAll<HTMLDialogElement>('dialog:modal').forEach((d) => {
    const path: number[] = []
    let a: Element | null = d
    while (a && a !== at && !a.id) {
      path.unshift([...(a.parentElement?.children ?? [])].indexOf(a))
      a = a.parentElement
    }
    let n: ParentNode | Element | null | undefined = !a ? null : a === at ? root : root.querySelector('#' + CSS.escape(a.id))
    for (const i of path) n = n?.children[i]
    if (n instanceof Element && n.localName === 'dialog' && !n.hasAttribute('open')) d.close()
  })
}

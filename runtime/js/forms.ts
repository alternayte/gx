// The Gx form module (REQ-FRM-05, REQ-FRM-06). `just runtime` builds this
// file to forms.js. A page with a Gx form or a field with live validation
// loads it after the core runtime, and the core runtime loads it when a
// patch brings the first form. A submit before the module runs is the
// submit of the browser.
//
// It posts a Gx form through the adapter and applies the answer, and it
// posts one field for live validation. It uses the core runtime through
// __gx.
import { closeOn, overlayOf } from './close'
import { cookieValue, loadHeader } from './csrf'

type Core = {
  apply: (res: Response) => Promise<void>
  busy: (...els: (Element | null)[]) => () => void
  active: () => void
}

const core = (): Core => (globalThis as { __gx?: Core }).__gx as Core

const headers = (token: string): Record<string, string> => ({
  'Datastar-Request': 'true',
  'Gx-Action': '1',
  Accept: 'text/event-stream',
  'Gx-CSRF': token,
})

// formData holds the fields of the form and the name and value of the
// button that submitted it, as the submit of the browser does. A browser
// that does not take the submitter throws, and gets them appended.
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

// failedToast shows the error toast of a submit with no answer that the
// runtime can apply: a network failure, or a plain-text answer such as the
// 403 of the CSRF check or the 500 of a panic. The head of a page with a
// form holds its markup in a template, rendered by the toast component of
// the app. A page with no toaster gets a polite live region for it at the
// end of the body. The core then loads the toast module for the region,
// and the module runs the toast.
const failedToast = (): void => {
  const t = document.querySelector<HTMLTemplateElement>('template[data-gx-toast-failed]')
  if (!t) return
  let region = document.querySelector('[data-gx-toaster]')
  if (!region) {
    const el = document.createElement('div')
    el.setAttribute('data-gx-toaster', '')
    el.setAttribute('aria-live', 'polite')
    Object.assign(el.style, { position: 'fixed', insetInline: '1rem', bottom: '1rem', zIndex: '50' })
    region = document.body.appendChild(el)
  }
  region.append(t.content.cloneNode(true))
}

// patches reports whether an answer holds patches of the adapter, of any
// status: an event stream, or the HTML of an adapter that names it so.
const patches = (res: Response): boolean =>
  (res.headers.get('Content-Type') ?? '').includes('text/event-stream') || res.headers.get('Gx-Answer') === 'patches'

// sendForm posts the form and applies the answer. It never submits the
// form a second time: the handler runs one time. It returns the answer, or
// undefined when the page loads in full or the submit failed.
const sendForm = async (form: HTMLFormElement, submitter: HTMLElement | null): Promise<Response | undefined> => {
  const data = formData(form, submitter)
  const token = cookieValue('gx_csrf')
  if (token !== '' && !data.has('gx_csrf')) data.set('gx_csrf', token)
  const multipart = (form.getAttribute('enctype') ?? '').toLowerCase() === 'multipart/form-data'
  const h = headers(token)
  let body: URLSearchParams | FormData = data
  if (!multipart) {
    body = new URLSearchParams()
    data.forEach((value, key) => {
      if (typeof value === 'string') (body as URLSearchParams).append(key, value)
    })
    h['Content-Type'] = 'application/x-www-form-urlencoded'
  }
  const res = await fetch(submitter?.getAttribute('formaction') ?? form.action, {
    method: (form.getAttribute('method') ?? 'post').toUpperCase(),
    headers: h,
    credentials: 'same-origin',
    body,
  }).catch(() => undefined)
  // The answer is a page, and the fetch wrapper loads it (REQ-FRM-05).
  if (res?.headers.has(loadHeader)) return
  if (res && (res.status === 204 || patches(res))) {
    await core().apply(res)
    return res
  }
  failedToast()
}

// submitting holds the forms with a submit in flight. A second submit of
// such a form is ignored, so a double click sends one request.
const submitting = new WeakSet<HTMLFormElement>()

// submitForm posts a Gx form through the adapter and applies the patches
// (REQ-FRM-05). Native validation has already run; this path skips only the
// browser's own form post.
const submitForm = async (form: HTMLFormElement, submitter: HTMLElement | null): Promise<void> => {
  if (submitting.has(form)) return
  submitting.add(form)
  const done = core().busy(form, submitter)
  const overlay = overlayOf(submitter ?? form)
  // The morph of a failed submit can land after the answer is read, so
  // the runtime notes from the start each change of the form that an error
  // makes: its markup, its text or an aria-invalid mark. The busy marks do
  // not count.
  let changed = false
  const watch = new MutationObserver(() => {
    changed = true
  })
  watch.observe(form, { subtree: true, childList: true, characterData: true, attributeFilter: ['aria-invalid'] })
  let res: Response | undefined
  try {
    // An optimistic:submit directive of the form runs now, and saves the
    // signals that it changes for the request that follows in this task
    // (REQ-ACT-18).
    form.dispatchEvent(new Event('gx-submit'))
    res = await sendForm(form, submitter)
    if (res) closeOn(overlay, res)
  } finally {
    submitting.delete(form)
    done()
  }
  if (!res) {
    watch.disconnect()
    return
  }
  // A failed submit has the Gx-Error mark. Once the patched form lands,
  // focus goes to the error summary, else to the first invalid control of
  // the form, so the reader sees the error on a small screen (REQ-FRM-11).
  if (res.headers.get('Gx-Error') !== null) {
    for (let i = 0; i < 20 && !changed; i++) await new Promise((resolve) => setTimeout(resolve, 16))
    await new Promise((resolve) => requestAnimationFrame(resolve))
    const now = (form.id !== '' && document.getElementById(form.id)) || form
    const target =
      document.querySelector<HTMLElement>('[data-gx-error-summary]') ??
      now.querySelector<HTMLElement>('[aria-invalid="true"]:is(input, select, textarea, button, [tabindex])')
    if (target) {
      target.focus({ preventScroll: true })
      target.scrollIntoView({ block: 'center' })
    }
  }
  watch.disconnect()
  core().active()
}

// validateField posts one field value to its validation URL (REQ-FRM-06).
// A form with a key field sends the key too, so the patch finds the field
// of this form (REQ-FRM-03).
const validateField = async (el: HTMLInputElement): Promise<void> => {
  const url = el.getAttribute('data-gx-validate-url') ?? ''
  const name = el.getAttribute('name') ?? ''
  if (url === '' || name === '') return
  const body = new URLSearchParams()
  if (el.type === 'checkbox') {
    if (el.checked) body.set(name, el.value === '' ? 'on' : el.value)
  } else {
    body.set(name, el.value)
  }
  const keyName = el.form?.getAttribute('data-gx-key-field') ?? ''
  const key = keyName === '' ? null : el.form?.elements.namedItem(keyName)
  if (key instanceof HTMLInputElement && keyName !== name) body.set(keyName, key.value)
  const token = cookieValue('gx_csrf')
  if (token !== '') body.set('gx_csrf', token)
  const h = headers(token)
  h['Content-Type'] = 'application/x-www-form-urlencoded'
  const res = await fetch(url, { method: 'POST', headers: h, credentials: 'same-origin', body })
  if (res.ok && res.body) await core().apply(res)
}

// validateTimers debounces input validation per element (REQ-FRM-06).
const validateTimers = new WeakMap<Element, number>()

const adapterPresent = (): boolean => document.querySelector('script[data-gx-adapter]') !== null

if (typeof document !== 'undefined') {
  document.addEventListener('submit', (e) => {
    if (!adapterPresent()) return
    const form = (e.target as Element | null)?.closest?.('form[data-gx-form]') as HTMLFormElement | null
    if (!form) return
    e.preventDefault()
    void submitForm(form, (e as SubmitEvent).submitter as HTMLElement | null)
  }, true)
  document.addEventListener('blur', (e) => {
    const el = e.target as HTMLInputElement | null
    if (el?.getAttribute?.('data-gx-validate') === 'blur') void validateField(el)
  }, true)
  document.addEventListener('input', (e) => {
    const el = e.target as HTMLInputElement | null
    if (el?.getAttribute?.('data-gx-validate') !== 'input') return
    clearTimeout(validateTimers.get(el))
    validateTimers.set(el, window.setTimeout(() => void validateField(el), 300))
  }, true)
}

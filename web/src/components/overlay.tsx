import { useEffect, useRef } from 'react'
import { usePhone } from '../lib/usePhone'
import { Icon } from './Icon'

type CloseWatcher = EventTarget & { destroy: () => void }
const Watcher = (window as { CloseWatcher?: new () => CloseWatcher }).CloseWatcher

/** Position of the current entry in the history, as the router numbers them. */
const entryIndex = () => (window.history.state as { idx?: number } | null)?.idx

// Safari and Firefox have no CloseWatcher: there the page only hears of Back
// when it is one entry back already. It returns to where it was, and neither
// step reaches the router. Listeners run in the order they were added: this
// one is here, and not in an effect, to be ahead of the router's.
const opened: { close: () => void; at?: number }[] = []
let returning = false
if (!Watcher) {
  window.addEventListener('popstate', (e) => {
    const top = opened.at(-1)
    const now = entryIndex()
    if (!returning && (top?.at === undefined || now === undefined || now === top.at)) return
    e.stopImmediatePropagation()
    if (returning) {
      returning = false
      return
    }
    returning = true
    window.history.go(top!.at! - now!)
    top!.close()
  })
}

/**
 * Rendered inside anything that opens over a pane. On a phone, Back then
 * closes that first and only the next Back leaves the pane.
 */
export function BackCloses({ onClose }: { onClose: () => void }) {
  const phone = usePhone()
  const latest = useRef(onClose)
  useEffect(() => {
    latest.current = onClose
  })
  useEffect(() => {
    if (!phone) return
    const close = () => latest.current()
    if (!Watcher) {
      const entry = { close, at: entryIndex() }
      opened.push(entry)
      return () => {
        opened.splice(opened.indexOf(entry), 1)
      }
    }
    const watcher = new Watcher()
    watcher.addEventListener('close', close)
    // The history can still move under it, then it must not stay open over
    // another pane.
    window.addEventListener('popstate', close)
    return () => {
      watcher.destroy()
      window.removeEventListener('popstate', close)
    }
  }, [phone])
  return null
}

/** The face of a close button: the key to press, or × where there are no keys. */
export function EscMark() {
  return usePhone() ? <Icon name="x" size={18} /> : <>esc</>
}

/**
 * × of a small menu or popover. Only on a phone, where it is a sheet at the
 * bottom; elsewhere it hangs under its button and a click beside it is enough.
 */
export function SheetClose({ onClose }: { onClose: () => void }) {
  return usePhone() ? (
    <button className="ws-sheet-close" aria-label="Close" onClick={onClose}>
      <Icon name="x" size={18} />
    </button>
  ) : null
}

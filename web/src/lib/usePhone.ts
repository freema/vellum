import { useSyncExternalStore } from 'react'

/**
 * Width at which the workspace shows one pane at a time instead of three
 * columns. The layout itself is in styles/phone.css under the same query;
 * this is for the few things CSS cannot decide.
 */
const query = window.matchMedia('(max-width: 760px)')

export const isPhone = () => query.matches

function subscribe(onChange: () => void) {
  query.addEventListener('change', onChange)
  return () => query.removeEventListener('change', onChange)
}

export const usePhone = () => useSyncExternalStore(subscribe, isPhone)

// A title is committed when its field loses focus. A tap on the back control
// does that, the phone's own Back button does not, and the field would be gone
// with what was typed. Listeners run in the order they were added: this one is
// here, and not in an effect, to be ahead of the router's.
window.addEventListener('popstate', () => {
  if (isPhone() && document.activeElement instanceof HTMLElement) document.activeElement.blur()
})

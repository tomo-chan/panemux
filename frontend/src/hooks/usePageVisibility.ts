import { useSyncExternalStore } from 'react'

const listeners = new Set<() => void>()
function notify() {
  for (const listener of listeners) listener()
}

export function subscribePageVisibility(listener: () => void): () => void {
  if (listeners.size === 0) document.addEventListener('visibilitychange', notify)
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
    if (listeners.size === 0) document.removeEventListener('visibilitychange', notify)
  }
}

export function usePageVisibility(): boolean {
  return useSyncExternalStore(subscribePageVisibility, () => document.visibilityState === 'visible')
}

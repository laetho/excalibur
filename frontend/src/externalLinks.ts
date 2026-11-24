/**
 * Routes links that point outside the app to the native side.
 *
 * Neither webview opens a new window: a `<a target="_blank">` (or Excalidraw's
 * named-target library browser) does nothing at all, and an ordinary external
 * link would navigate the app away from itself. Excalidraw renders several of
 * both — the "Browse libraries" entry in the library menu, the publish dialog,
 * the help links — so intercept the click and hand the URL to the native opener,
 * which validates the scheme and hands it to the system browser.
 *
 * Runs on both hosts: `openLink` talks to the Go backend in the Wails app and to
 * the Swift host through the bridge.
 */
import { isWails, openLink } from './backend'

/** Only these schemes are opened; anything else is left alone. */
const EXTERNAL_SCHEMES = new Set(['http:', 'https:', 'mailto:'])

/** The absolute external URL an event targets, or null when it is not one. */
function externalHref(target: EventTarget | null): string | null {
  if (!(target instanceof Element)) return null
  const anchor = target.closest('a[href]')
  if (!(anchor instanceof HTMLAnchorElement)) return null
  const href = anchor.getAttribute('href')
  if (!href) return null
  let url: URL
  try {
    url = new URL(href, window.location.href)
  } catch {
    return null
  }
  if (!EXTERNAL_SCHEMES.has(url.protocol)) return null
  // Links inside the app's own origin are none of our business.
  if (url.protocol !== 'mailto:' && url.origin === window.location.origin) return null
  return url.href
}

export function installExternalLinkHandler(): void {
  const openExternally = (event: MouseEvent, isMiddleClick: boolean) => {
    if (isMiddleClick && event.button !== 1) return
    const href = externalHref(event.target)
    if (!href) return
    // Stop the webview from navigating away from the app or silently no-oping.
    event.preventDefault()
    openLink(href)
  }
  // Capture phase, so this wins over any handler the app or Excalidraw installs.
  document.addEventListener('click', (event) => openExternally(event, false), true)
  document.addEventListener('auxclick', (event) => openExternally(event, true), true)

  // `window.open` reaches the same dead end. Route it to the system browser too,
  // but never in the SwiftUI host: there the bridge itself answers an `openLink`
  // message with `window.open`, and overriding it would loop.
  if (isWails) {
    window.open = (url?: string | URL) => {
      if (url) openLink(String(url))
      return null
    }
  }
}

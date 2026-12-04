/**
 * The "Slides" feature: named camera anchors stored on a board, plus a
 * presenter that travels between them.
 *
 * Excalidraw only reads the top-level keys it knows (`type`, `version`,
 * `elements`, `appState`, `files`, `libraryItems`); it ignores anything else.
 * So the anchors live under an app-owned, top-level node `excalibur.slides`,
 * exactly like the existing `collaboration` key. That keeps Excalidraw's own
 * parse/save path untouched while the anchors travel with the board file.
 *
 * An anchor is a scene-space focus point + a zoom, NOT a raw scroll offset.
 * Framing a point survives a window resize, whereas a scroll offset does not:
 *   screenX = (sceneX + scrollX) * zoom   =>  sceneX = screenX / zoom - scrollX
 * so the scene point at the viewport centre is `width/(2*zoom) - scrollX`.
 */
import { CaptureUpdateAction } from '@excalidraw/excalidraw'
import type { AppState } from '@excalidraw/excalidraw/types'
import type { Viewport } from './backend'

export type SlideAnchor = { id: string; x: number; y: number; zoom: number; name?: string }
export type SlidesData = { slides?: SlideAnchor[] }
/** The top-level app-owned node on the serialized board JSON. */
export type ExcaliburWire = { excalibur?: SlidesData }

function isFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** Validates one anchor (finite numbers, zoom > 0, printable name). */
export function isSlideAnchor(value: unknown): value is SlideAnchor {
  const a = value as SlideAnchor | null | undefined
  return (
    !!a &&
    typeof a.id === 'string' &&
    a.id.length > 0 &&
    isFiniteNumber(a.x) &&
    isFiniteNumber(a.y) &&
    isFiniteNumber(a.zoom) &&
    a.zoom > 0 &&
    (a.name === undefined || typeof a.name === 'string')
  )
}

/** The slide anchors stored on a board, or [] when there are none. */
export function readSlides(data: unknown): SlideAnchor[] {
  const excalibur = (data as ExcaliburWire | null | undefined)?.excalibur
  const slides = Array.isArray(excalibur?.slides) ? excalibur.slides : []
  return slides.filter(isSlideAnchor)
}

/**
 * Inject the anchors into a serialized board JSON string. When there are none
 * the `excalibur` node is dropped entirely, so an emptied board tidies itself.
 */
export function injectSlides(json: string, slides: SlideAnchor[]): string {
  const data = JSON.parse(json) as Record<string, unknown>
  const next = slides.map(({ id, x, y, zoom, name }) =>
    ({ id, x, y, zoom, ...(name ? { name } : {}) }),
  )
  if (next.length === 0) {
    if ('excalibur' in data) delete data.excalibur
    return JSON.stringify(data)
  }
  const existing = data.excalibur as Record<string, unknown> | undefined
  return JSON.stringify({ ...data, excalibur: { ...existing, slides: next } })
}

/** A fresh anchor id, unique enough within a board. */
export function viewId(): string {
  return `s${Date.now().toString(36)}${Math.random().toString(36).slice(2, 7)}`
}

/** The viewport that frames a scene point, given the live canvas size. */
export function anchorToView(anchor: SlideAnchor, width: number, height: number): Viewport {
  return { scrollX: width / (2 * anchor.zoom) - anchor.x, scrollY: height / (2 * anchor.zoom) - anchor.y, zoom: anchor.zoom }
}

/** Capture the current viewport as a new anchor (an id is supplied by the caller). */
export function viewToAnchor(view: Viewport, width: number, height: number, id = viewId()): SlideAnchor {
  return { id, x: width / (2 * view.zoom) - view.scrollX, y: height / (2 * view.zoom) - view.scrollY, zoom: view.zoom }
}

/** Excalidraw clamps its camera to these zoom limits. */
const MIN_ANCHOR_ZOOM = 0.1
const MAX_ANCHOR_ZOOM = 30
/** A little air around a framed region, so nothing is clipped at the viewport edge. */
const FRAME_MARGIN = 1.12

/** A scene-space rectangle a slide should show (how Merlin asks for a slide). */
export type SlideRegion = { x: number; y: number; width: number; height: number }

/**
 * Frame a scene rectangle in a canvas of this size. A region says what the
 * audience should see, so the arithmetic stays here: the anchor is the region
 * centre and the zoom is whatever fits the region with a little margin. Regions
 * survive a window resize for the same reason anchors do.
 */
export function regionToAnchor(region: SlideRegion, width: number, height: number, id = viewId(), name?: string): SlideAnchor {
  const fitX = width > 0 && region.width > 0 ? width / (region.width * FRAME_MARGIN) : Number.POSITIVE_INFINITY
  const fitY = height > 0 && region.height > 0 ? height / (region.height * FRAME_MARGIN) : Number.POSITIVE_INFINITY
  const fit = Math.min(fitX, fitY)
  const zoom = Math.min(MAX_ANCHOR_ZOOM, Math.max(MIN_ANCHOR_ZOOM, Number.isFinite(fit) ? fit : 1))
  return {
    id,
    x: region.x + region.width / 2,
    y: region.y + region.height / 2,
    zoom,
    ...(name ? { name } : {}),
  }
}

/** Shallow order-sensitive comparison used to avoid re-applying unchanged data. */
export function sameSlides(a: SlideAnchor[], b: SlideAnchor[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const left = a[i]
    const right = b[i]
    if (left.id !== right.id || left.x !== right.x || left.y !== right.y || left.zoom !== right.zoom || (left.name ?? '') !== (right.name ?? '')) {
      return false
    }
  }
  return true
}

/** Set the canvas camera without touching the undo stack (present/follow moves). */
export function applyPresentView(api: { updateScene: (arg: unknown) => void }, view: Viewport, viewModeEnabled = true): void {
  api.updateScene({
    appState: {
      scrollX: view.scrollX,
      scrollY: view.scrollY,
      zoom: { value: view.zoom as AppState['zoom']['value'] },
      viewModeEnabled,
    },
    captureUpdate: CaptureUpdateAction.NEVER,
  })
}

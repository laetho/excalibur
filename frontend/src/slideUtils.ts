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
 * An anchor is a scene-space box (centre + size) and NOT a raw scroll offset.
 * Framing a box survives a window resize, whereas a scroll offset does not:
 *   screenX = (sceneX + scrollX) * zoom   =>  sceneX = screenX / zoom - scrollX
 * so the scene point at the viewport centre is `width/(2*zoom) - scrollX`.
 *
 * The box is what the slide shows. `zoom` is the zoom that fits it and is kept
 * for anchors written before boxes existed; those fill the viewport, which is
 * exactly what a box of `viewport size / zoom` means.
 */
import { CaptureUpdateAction } from '@excalidraw/excalidraw'
import type { AppState } from '@excalidraw/excalidraw/types'
import type { Viewport } from './backend'

/** A CSS-style cubic-bezier easing: `cubic-bezier(x1, y1, x2, y2)`. */
export type SlideEasing = [number, number, number, number]
/** How the presenter travels between slides. */
export type SlideTransition = { easing: SlideEasing; duration: number }

export type SlideAnchor = {
  id: string
  /** Scene-space centre of the framed box. */
  x: number
  y: number
  /** Zoom that fits the box; the whole framing for anchors without a size. */
  zoom: number
  /** Framed box in scene units; absent on anchors captured before boxes. */
  width?: number
  height?: number
  name?: string
}
export type SlidesData = { slides?: SlideAnchor[]; transition?: SlideTransition }
/** The top-level app-owned node on the serialized board JSON. */
export type ExcaliburWire = { excalibur?: SlidesData }

function isFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** A box side is only meaningful when it is a positive finite number. */
function isBoxSide(value: unknown): value is number {
  return isFiniteNumber(value) && value > 0
}

/** Validates one anchor (finite numbers, zoom > 0, sane box, printable name). */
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
    (a.width === undefined || isBoxSide(a.width)) &&
    (a.height === undefined || isBoxSide(a.height)) &&
    (a.name === undefined || typeof a.name === 'string')
  )
}

/** The ease-out cubic the presenter used before transitions were tunable. */
export const DEFAULT_TRANSITION: SlideTransition = { easing: [0.33, 1, 0.68, 1], duration: 380 }
export const MAX_TRANSITION_MS = 3000

/** Named easings offered in the panel; each is a plain cubic-bezier. */
export const TRANSITION_PRESETS: { id: string; name: string; transition: SlideTransition }[] = [
  { id: 'cut', name: 'Cut', transition: { easing: [0, 0, 1, 1], duration: 0 } },
  { id: 'linear', name: 'Linear', transition: { easing: [0, 0, 1, 1], duration: 320 } },
  { id: 'ease', name: 'Ease', transition: { easing: [0.25, 0.1, 0.25, 1], duration: 380 } },
  { id: 'glide', name: 'Glide', transition: DEFAULT_TRANSITION },
  { id: 'ease-in', name: 'Ease in', transition: { easing: [0.42, 0, 1, 1], duration: 420 } },
  { id: 'ease-out', name: 'Ease out', transition: { easing: [0, 0, 0.58, 1], duration: 420 } },
  { id: 'smooth', name: 'Smooth', transition: { easing: [0.65, 0, 0.35, 1], duration: 520 } },
  { id: 'overshoot', name: 'Overshoot', transition: { easing: [0.34, 1.56, 0.64, 1], duration: 560 } },
]

function isFiniteBetween(value: unknown, min: number, max: number): value is number {
  return isFiniteNumber(value) && value >= min && value <= max
}

/** A cubic-bezier with both x control points inside [0, 1], as CSS requires. */
export function isSlideEasing(value: unknown): value is SlideEasing {
  const easing = value as unknown[] | null | undefined
  return (
    Array.isArray(easing) &&
    easing.length === 4 &&
    isFiniteBetween(easing[0], 0, 1) &&
    isFiniteNumber(easing[1]) &&
    isFiniteBetween(easing[2], 0, 1) &&
    isFiniteNumber(easing[3])
  )
}

export function isSlideTransition(value: unknown): value is SlideTransition {
  const transition = value as SlideTransition | null | undefined
  return (
    !!transition &&
    isSlideEasing(transition.easing) &&
    isFiniteBetween(transition.duration, 0, MAX_TRANSITION_MS)
  )
}

export function sameTransition(a: SlideTransition, b: SlideTransition): boolean {
  return (
    a.duration === b.duration &&
    a.easing[0] === b.easing[0] &&
    a.easing[1] === b.easing[1] &&
    a.easing[2] === b.easing[2] &&
    a.easing[3] === b.easing[3]
  )
}

/** The transition stored on a board, or the default when it has none. */
export function readTransition(data: unknown): SlideTransition {
  const transition = (data as ExcaliburWire | null | undefined)?.excalibur?.transition
  return isSlideTransition(transition) ? transition : DEFAULT_TRANSITION
}

/** One axis of a cubic-bezier, for the parameters `u` in [0, 1]. */
function bezierAxis(u: number, p1: number, p2: number): number {
  const inverse = 1 - u
  return 3 * inverse * inverse * u * p1 + 3 * inverse * u * u * p2 + u * u * u
}

function bezierSlope(u: number, p1: number, p2: number): number {
  const inverse = 1 - u
  return 3 * inverse * inverse * p1 + 6 * inverse * u * (p2 - p1) + 3 * u * u * (1 - p2)
}

/**
 * Progress through an easing at time fraction `t`, the way CSS reads
 * `cubic-bezier(...)` with `animation-timing-function`. Newton converges in a few
 * steps for the curves the presets use, and bisection finishes the rare curve
 * where the slope goes flat.
 */
export function easeWith(easing: SlideEasing, t: number): number {
  const time = Math.min(1, Math.max(0, t))
  if (time === 0 || time === 1) return time
  let u = time
  for (let step = 0; step < 8; step++) {
    const x = bezierAxis(u, easing[0], easing[2])
    const delta = x - time
    if (Math.abs(delta) < 1e-6) break
    const slope = bezierSlope(u, easing[0], easing[2])
    if (Math.abs(slope) < 1e-6) break
    u = Math.min(1, Math.max(0, u - delta / slope))
  }
  if (Math.abs(bezierAxis(u, easing[0], easing[2]) - time) > 1e-4) {
    let low = 0
    let high = 1
    for (let step = 0; step < 20; step++) {
      const middle = (low + high) / 2
      if (bezierAxis(middle, easing[0], easing[2]) < time) low = middle
      else high = middle
    }
    u = (low + high) / 2
  }
  return bezierAxis(u, easing[1], easing[3])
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
export function injectSlides(json: string, slides: SlideAnchor[], transition: SlideTransition = DEFAULT_TRANSITION): string {
  const data = JSON.parse(json) as Record<string, unknown>
  const next = slides.map(({ id, x, y, zoom, width, height, name }) => ({
    id,
    x,
    y,
    zoom,
    ...(isBoxSide(width) ? { width } : {}),
    ...(isBoxSide(height) ? { height } : {}),
    ...(name ? { name } : {}),
  }))
  if (next.length === 0) {
    if ('excalibur' in data) delete data.excalibur
    return JSON.stringify(data)
  }
  const existing = data.excalibur as Record<string, unknown> | undefined
  const wire: SlidesData = { slides: next, ...(isSlideTransition(transition) ? { transition } : {}) }
  return JSON.stringify({ ...data, excalibur: { ...existing, ...wire } })
}

/** A fresh anchor id, unique enough within a board. */
export function viewId(): string {
  return `s${Date.now().toString(36)}${Math.random().toString(36).slice(2, 7)}`
}

/**
 * The scene box a slide shows on a canvas of this size. An anchor without a size
 * fills the viewport at its zoom, which is how anchors were stored before the
 * framing box became adjustable.
 */
export function anchorRect(anchor: SlideAnchor, width: number, height: number): SlideRegion {
  const boxWidth = isBoxSide(anchor.width) ? anchor.width : width > 0 && anchor.zoom > 0 ? width / anchor.zoom : 0
  const boxHeight = isBoxSide(anchor.height) ? anchor.height : height > 0 && anchor.zoom > 0 ? height / anchor.zoom : 0
  return { x: anchor.x - boxWidth / 2, y: anchor.y - boxHeight / 2, width: boxWidth, height: boxHeight }
}

/** The viewport that shows a whole box centred in a canvas of this size. */
export function anchorToView(anchor: SlideAnchor, width: number, height: number): Viewport {
  const hasBox = isBoxSide(anchor.width) && isBoxSide(anchor.height)
  const zoom = hasBox ? fitZoom(anchorRect(anchor, width, height), width, height) : clampZoom(anchor.zoom)
  return { scrollX: width / (2 * zoom) - anchor.x, scrollY: height / (2 * zoom) - anchor.y, zoom }
}

/** Capture the current viewport as a new anchor (an id is supplied by the caller). */
export function viewToAnchor(view: Viewport, width: number, height: number, id = viewId()): SlideAnchor {
  const zoom = clampZoom(view.zoom)
  return {
    id,
    x: width / (2 * zoom) - view.scrollX,
    y: height / (2 * zoom) - view.scrollY,
    zoom,
    width: width / zoom,
    height: height / zoom,
  }
}

/** Excalidraw clamps its camera to these zoom limits. */
const MIN_ANCHOR_ZOOM = 0.1
const MAX_ANCHOR_ZOOM = 30
/** A little air around a framed region, so nothing is clipped at the viewport edge. */
const FRAME_MARGIN = 1.12
/** How far out the framing editor pulls back, so the whole box and its handles fit. */
const FRAMING_ZOOM_OUT = 0.8

function clampZoom(zoom: number): number {
  return Math.min(MAX_ANCHOR_ZOOM, Math.max(MIN_ANCHOR_ZOOM, Number.isFinite(zoom) && zoom > 0 ? zoom : 1))
}

/** A scene-space rectangle a slide should show (how Merlin asks for a slide). */
export type SlideRegion = { x: number; y: number; width: number; height: number }

/** The zoom that fits a whole box in a canvas of this size, leaving no cropping. */
export function fitZoom(box: SlideRegion, width: number, height: number): number {
  const fitX = width > 0 && box.width > 0 ? width / box.width : Number.POSITIVE_INFINITY
  const fitY = height > 0 && box.height > 0 ? height / box.height : Number.POSITIVE_INFINITY
  const fit = Math.min(fitX, fitY)
  return clampZoom(Number.isFinite(fit) ? fit : 1)
}

/**
 * The view the framing editor opens on: the slide's box pulled back a little, so
 * the whole bounding box and its resize handles sit inside the canvas.
 */
export function framingEditView(box: SlideRegion, width: number, height: number): Viewport {
  const zoom = clampZoom(fitZoom(box, width, height) * FRAMING_ZOOM_OUT)
  return { scrollX: width / (2 * zoom) - (box.x + box.width / 2), scrollY: height / (2 * zoom) - (box.y + box.height / 2), zoom }
}

/** The slide that frames an edited box: centre, size, and the fitting zoom. */
export function boxToAnchor(anchor: SlideAnchor, box: SlideRegion, width: number, height: number): SlideAnchor {
  return {
    ...anchor,
    x: box.x + box.width / 2,
    y: box.y + box.height / 2,
    width: box.width,
    height: box.height,
    zoom: fitZoom(box, width, height),
  }
}

/**
 * Frame a scene rectangle in a canvas of this size. A region says what the
 * audience should see, so the arithmetic stays here: the anchor is the region
 * centre and the zoom is whatever fits the region with a little margin. Regions
 * survive a window resize for the same reason anchors do.
 */
export function regionToAnchor(region: SlideRegion, width: number, height: number, id = viewId(), name?: string): SlideAnchor {
  const box = {
    x: region.x - (region.width * (FRAME_MARGIN - 1)) / 2,
    y: region.y - (region.height * (FRAME_MARGIN - 1)) / 2,
    width: region.width * FRAME_MARGIN,
    height: region.height * FRAME_MARGIN,
  }
  return {
    id,
    x: region.x + region.width / 2,
    y: region.y + region.height / 2,
    zoom: fitZoom(box, width, height),
    width: box.width,
    height: box.height,
    ...(name ? { name } : {}),
  }
}

/** Shallow order-sensitive comparison used to avoid re-applying unchanged data. */
export function sameSlides(a: SlideAnchor[], b: SlideAnchor[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const left = a[i]
    const right = b[i]
    if (
      left.id !== right.id ||
      left.x !== right.x ||
      left.y !== right.y ||
      left.zoom !== right.zoom ||
      (left.width ?? 0) !== (right.width ?? 0) ||
      (left.height ?? 0) !== (right.height ?? 0) ||
      (left.name ?? '') !== (right.name ?? '')
    ) {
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

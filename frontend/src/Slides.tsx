import { CaptureUpdateAction } from '@excalidraw/excalidraw'
import type { AppState } from '@excalidraw/excalidraw/types'
import type { ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types'
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import type { Viewport } from './backend'
import {
  ArrowUpIcon,
  ChevronDownIcon,
  CloseIcon,
  EyeIcon,
  FrameIcon,
  LaserIcon,
  PlayIcon,
  PlusIcon,
  SlidesIcon,
  SparklesIcon,
  StopIcon,
} from './icons'
import {
  MAX_TRANSITION_MS,
  TRANSITION_PRESETS,
  anchorRect,
  anchorToView,
  boxToAnchor,
  easeWith,
  framingEditView,
  sameTransition,
  viewToAnchor,
  viewId,
  type SlideAnchor,
  type SlideEasing,
  type SlideRegion,
  type SlideTransition,
} from './slideUtils'
import LaserPointer from './LaserPointer'

/** The smallest framing box the editor allows, in screen pixels. */
const MIN_FRAMING_PX = 32
const FRAMING_HANDLES = ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w'] as const
type FramingHandle = (typeof FRAMING_HANDLES)[number] | 'move'
/** The box being dragged: the slide it belongs to plus its scene rectangle. */
type Framing = { index: number; id: string; box: SlideRegion }
const lerp = (a: number, b: number, t: number) => a + (b - a) * t

/** The frame-editing shortcut, spelled the way the platform spells it. */
const EDIT_SHORTCUT =
  typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
    ? '\u2318E'
    : 'Ctrl+E'

/** A framed value for the row summary: whole scene units, so the line stays short. */
const formatCoord = (value: number) => (Number.isFinite(value) ? String(Math.round(value)) : '–')
const formatZoom = (value: number) => (Number.isFinite(value) ? String(Math.round(value * 100) / 100) : '–')

/**
 * Room around the unit square in the curve editor, in 0-100 curve units. It is
 * what makes the plot land centred in its box whether or not a handle overshoots,
 * and it is how far a handle can be dragged past 0 and 1.
 */
const CURVE_PAD = 60
/** The editor's viewBox side, with the unit square in the middle of it. */
const CURVE_VIEW = 100 + CURVE_PAD * 2
/** Handles may leave the square, but not the box that draws them. */
const CURVE_MIN_Y = -CURVE_PAD / 100
const CURVE_MAX_Y = 1 + CURVE_PAD / 100

/** Curve space: x runs left to right, y grows upwards like the easing it draws. */
const curveX = (value: number) => value * 100
const curveY = (value: number) => 100 - value * 100

/** The easing drawn as an SVG path through the unit square. */
function easingPath(easing: SlideEasing): string {
  const [x1, y1, x2, y2] = easing
  return `M 0 100 C ${curveX(x1)} ${curveY(y1)} ${curveX(x2)} ${curveY(y2)} 100 0`
}

/** The viewport currently on the canvas. */
function currentView(api: ExcalidrawImperativeAPI): Viewport {
  const s = api.getAppState()
  return { scrollX: s.scrollX, scrollY: s.scrollY, zoom: s.zoom.value }
}

function setCamera(api: ExcalidrawImperativeAPI, view: Viewport, viewModeEnabled: boolean) {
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

/** Tween the camera to a viewport, never touching the undo stack. The deck's
 *  transition decides the easing and the duration, and a "Cut" (0 ms) moves
 *  straight there. `box.current` is updated with the id of the latest scheduled
 *  frame so the caller's `stopAnimation()` can cancel the genuine in-flight frame
 *  (not just the first one), which is what lets exit return to edit mode. */
function animateCamera(
  api: ExcalidrawImperativeAPI,
  to: Viewport,
  viewModeEnabled: boolean,
  box: { current: number },
  transition: SlideTransition,
) {
  const from = currentView(api)
  if (transition.duration <= 0) {
    box.current = 0
    setCamera(api, to, viewModeEnabled)
    return
  }
  const t0 = performance.now()
  box.current = 0
  const frame = (t: number) => {
    const p = Math.min(1, (t - t0) / transition.duration)
    // An overshoot easing is allowed to run past 1 and settle back.
    const e = easeWith(transition.easing, p)
    setCamera(api, {
      scrollX: lerp(from.scrollX, to.scrollX, e),
      scrollY: lerp(from.scrollY, to.scrollY, e),
      zoom: lerp(from.zoom, to.zoom, e),
    }, viewModeEnabled)
    if (p < 1) box.current = requestAnimationFrame(frame)
    else box.current = 0
  }
  box.current = requestAnimationFrame(frame)
}

type SlidesProps = {
  boardName: string
  slides: SlideAnchor[]
  /** Bumped by the host when Merlin builds a deck, which opens the panel. */
  openRequest?: number
  onChange: (slides: SlideAnchor[]) => void
  /** How the deck travels between slides; saved with the deck. */
  transition: SlideTransition
  onTransitionChange: (transition: SlideTransition) => void
  /** Asks the host to build a deck with Merlin; absent when Merlin is disabled. */
  onGenerate?: () => void
  getApi: () => ExcalidrawImperativeAPI | null
  onPresentingChange: (presenting: boolean) => void
}

export default function Slides({
  boardName,
  slides,
  openRequest = 0,
  onChange,
  transition,
  onTransitionChange,
  onGenerate,
  getApi,
  onPresentingChange,
}: SlidesProps) {
  const [open, setOpen] = useState(false)
  const [presenting, setPresenting] = useState(false)
  const [current, setCurrent] = useState(0)
  /** Whether the local laser pointer is shown while presenting. */
  const [laserOn, setLaserOn] = useState(false)
  const slidesRef = useRef(slides)
  slidesRef.current = slides
  const transitionRef = useRef(transition)
  transitionRef.current = transition
  /** Rows whose framing inputs are open, keyed by slide id so reordering keeps them. */
  const [openFraming, setOpenFraming] = useState<Set<string>>(() => new Set())
  const [showTransition, setShowTransition] = useState(false)
  const rowRefs = useRef(new Map<string, HTMLLIElement>())
  const rowTops = useRef(new Map<string, number>())
  const previousOrder = useRef('')
  const currentRef = useRef(0)
  const rafRef = useRef(0)
  const restoreViewRef = useRef<Viewport | null>(null)
  const [framingIndex, setFramingIndex] = useState<number | null>(null)
  /** A slide whose frame the presenter asked to edit, started once it is closed. */
  const [pendingFrame, setPendingFrame] = useState<number | null>(null)
  /** The slide to present again once an edit started from the presenter is done. */
  const resumePresentRef = useRef<number | null>(null)
  const framingRef = useRef<Framing | null>(null)
  const overlayRef = useRef<HTMLDivElement | null>(null)
  const framingBoxRef = useRef<HTMLDivElement | null>(null)
  const panelRef = useRef<HTMLElement | null>(null)

  const stopAnimation = useCallback(() => {
    if (rafRef.current) cancelAnimationFrame(rafRef.current)
    rafRef.current = 0
  }, [])

  const onPresentRef = useRef(onPresentingChange)
  onPresentRef.current = onPresentingChange

  const getApiRef = useRef(getApi)
  getApiRef.current = getApi

  // Reset scrub state whenever the board (key) changes.
  useEffect(() => {
    stopAnimation()
    setOpen(false)
    setPresenting(false)
    setCurrent(0)
    currentRef.current = 0
  }, [stopAnimation])

  // A deck built outside the panel (Merlin) opens it, so the new slides are
  // visible without hunting for the toggle. The first value only seeds the ref,
  // so a board change does not pop the panel open by itself.
  const openRequestRef = useRef(openRequest)
  useEffect(() => {
    if (openRequest === openRequestRef.current) return
    openRequestRef.current = openRequest
    setOpen(true)
  }, [openRequest])

  // If this Slides instance unmounts (e.g. the board switched mid-presentation),
  // release the canvas so it reports the user's own views again, and never leave
  // the canvas stuck in read-only view mode.
  useEffect(
    () => () => {
      onPresentRef.current(false)
      const api = getApiRef.current()
      if (api) setCamera(api, currentView(api), false)
    },
    [],
  )

  /**
   * The canvas width the panel leaves visible. The panel docks over the canvas it
   * edits, so framing centred on the whole canvas would sit half under it.
   */
  const visibleWidth = useCallback((api: ExcalidrawImperativeAPI) => {
    const s = api.getAppState()
    const panel = panelRef.current
    const covered = panel ? Math.max(0, s.offsetLeft + s.width - panel.getBoundingClientRect().left) : 0
    return Math.max(240, s.width - covered)
  }, [])

  const toggleFraming = useCallback((id: string) => {
    setOpenFraming((current) => {
      const next = new Set(current)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const registerRow = useCallback((id: string, element: HTMLLIElement | null) => {
    if (element) rowRefs.current.set(id, element)
    else rowRefs.current.delete(id)
  }, [])

  const setDuration = useCallback(
    (raw: string) => {
      const value = Number(raw)
      if (!Number.isFinite(value)) return
      onTransitionChange({ ...transition, duration: Math.min(MAX_TRANSITION_MS, Math.max(0, Math.round(value))) })
    },
    [onTransitionChange, transition],
  )

  /** Drag a control point of the curve, which is how the easing is tuned by hand. */
  const startCurveDrag = useCallback(
    (event: ReactPointerEvent<SVGCircleElement>) => {
      const svg = event.currentTarget.ownerSVGElement
      if (!svg) return
      event.preventDefault()
      event.stopPropagation()
      const handle = event.currentTarget.dataset.handle === '2' ? 2 : 1
      const box = svg.getBoundingClientRect()
      if (box.width === 0 || box.height === 0) return
      const easingAt = (clientX: number, clientY: number): SlideEasing => {
        const unitX = (((clientX - box.left) / box.width) * CURVE_VIEW - CURVE_PAD) / 100
        const unitY = 1 - (((clientY - box.top) / box.height) * CURVE_VIEW - CURVE_PAD) / 100
        // CSS keeps both x handles inside [0, 1]; y may leave the square, which is
        // what an overshoot curve needs.
        const next: SlideEasing = [...transitionRef.current.easing]
        const slot = handle === 1 ? 0 : 2
        next[slot] = Math.min(1, Math.max(0, unitX))
        next[slot + 1] = Math.min(CURVE_MAX_Y, Math.max(CURVE_MIN_Y, unitY))
        return next
      }
      const onMove = (move: PointerEvent) => {
        move.preventDefault()
        onTransitionChange({ ...transitionRef.current, easing: easingAt(move.clientX, move.clientY) })
      }
      const onEnd = () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onEnd)
        window.removeEventListener('pointercancel', onEnd)
      }
      window.addEventListener('pointermove', onMove, { passive: false })
      window.addEventListener('pointerup', onEnd)
      window.addEventListener('pointercancel', onEnd)
    },
    [onTransitionChange],
  )

  const activePreset = TRANSITION_PRESETS.find((preset) => sameTransition(preset.transition, transition))
  /** Identifies the row order, so the reorder animation only runs when it changes. */
  const order = slides.map((slide) => slide.id).join('|')

  const captureCurrent = useCallback(() => {
    const api = getApi()
    if (!api) return
    const s = api.getAppState()
    const anchor = viewToAnchor(currentView(api), s.width, s.height, viewId())
    onChange([...slidesRef.current, anchor])
  }, [getApi, onChange])

  const updateAnchor = useCallback(
    (index: number, patch: Partial<SlideAnchor>) => {
      const next = slidesRef.current.map((a, i) => (i === index ? { ...a, ...patch } : a))
      onChange(next)
    },
    [onChange],
  )

  const removeAnchor = useCallback(
    (index: number) => onChange(slidesRef.current.filter((_, i) => i !== index)),
    [onChange],
  )

  const moveAnchor = useCallback(
    (index: number, direction: -1 | 1) => {
      const target = index + direction
      if (target < 0 || target >= slidesRef.current.length) return
      const next = [...slidesRef.current]
      ;[next[index], next[target]] = [next[target], next[index]]
      onChange(next)
    },
    [onChange],
  )

  const jumpTo = useCallback(
    (index: number) => {
      stopAnimation()
      const api = getApi()
      if (!api) return
      const anchor = slidesRef.current[index]
      if (!anchor) return
      const s = api.getAppState()
      animateCamera(api, anchorToView(anchor, visibleWidth(api), s.height), false, rafRef, transitionRef.current)
    },
    [getApi, stopAnimation, visibleWidth],
  )

  const goTo = useCallback(
    (index: number, animate = true) => {
      const api = getApi()
      if (!api || !presenting) return
      if (index < 0 || index >= slidesRef.current.length) return
      stopAnimation()
      setCurrent(index)
      currentRef.current = index
      if (!animate) return
      const s = api.getAppState()
      const anchor = slidesRef.current[index]
      if (anchor) animateCamera(api, anchorToView(anchor, s.width, s.height), true, rafRef, transitionRef.current)
    },
    [getApi, presenting, stopAnimation],
  )

  const enterPresent = useCallback(
    (from?: number) => {
      const api = getApi()
      if (!api || slidesRef.current.length === 0) return
      stopAnimation()
      // Resuming after a frame edit keeps the view the user was on before the
      // presentation started, so Exit still lands them back there.
      if (from === undefined) restoreViewRef.current = currentView(api)
      const index = Math.min(Math.max(0, from ?? 0), slidesRef.current.length - 1)
      setPresenting(true)
      setCurrent(index)
      currentRef.current = index
      onPresentRef.current(true)
      const s = api.getAppState()
      const anchor = slidesRef.current[index]
      if (anchor) animateCamera(api, anchorToView(anchor, s.width, s.height), true, rafRef, transitionRef.current)
    },
    [getApi, stopAnimation],
  )

  const exitPresent = useCallback(
    (restoreCamera = true) => {
      stopAnimation()
      const api = getApi()
      if (api) {
        const restore = restoreViewRef.current
        // Leaving to edit a frame keeps the camera where it is; the framing editor
        // pulls back from there, so restoring first would be a visible detour.
        if (restoreCamera && restore) setCamera(api, restore, false)
        else setCamera(api, currentView(api), false)
      }
      setPresenting(false)
      onPresentRef.current(false)
    },
    [getApi, stopAnimation],
  )

  /**
   * The slide on screen is framed slightly off, and it is easier to fix it from
   * the presenter than to leave, find the row, and present again: drop out of the
   * presentation onto that exact frame and reopen it when the edit is done.
   */
  const editCurrentFrame = useCallback(() => {
    if (slidesRef.current.length === 0) return
    resumePresentRef.current = currentRef.current
    exitPresent(false)
    setPendingFrame(currentRef.current)
  }, [exitPresent])

  const startFraming = useCallback(
    (index: number) => {
      const api = getApi()
      const anchor = slidesRef.current[index]
      if (!api || !anchor) return
      const s = api.getAppState()
      const box = anchorRect(anchor, s.width, s.height)
      framingRef.current = { index, id: anchor.id, box }
      setFramingIndex(index)
      stopAnimation()
      // Pull back from the slide, so the whole box and its handles are on screen.
      animateCamera(api, framingEditView(box, visibleWidth(api), s.height), false, rafRef, transitionRef.current)
    },
    [getApi, stopAnimation, visibleWidth],
  )

  const confirmFraming = useCallback(() => {
    const framing = framingRef.current
    framingRef.current = null
    setFramingIndex(null)
    const resume = resumePresentRef.current
    resumePresentRef.current = null
    const api = getApi()
    if (!framing || !api) return
    const s = api.getAppState()
    // Look the slide up by id: the deck can be reordered, or rebuilt by Merlin,
    // while the box is open.
    const index = slidesRef.current.findIndex((slide) => slide.id === framing.id)
    if (index < 0) {
      if (resume !== null) enterPresent(resume)
      return
    }
    const next = slidesRef.current.map((slide, slot) => (slot === index ? boxToAnchor(slide, framing.box, s.width, s.height) : slide))
    onChange(next)
    // Back to presenting the slide that was just fixed, so the change is seen
    // against the deck it belongs to.
    if (resume !== null) {
      enterPresent(resume)
      return
    }
    stopAnimation()
    animateCamera(api, anchorToView(next[index], visibleWidth(api), s.height), false, rafRef, transitionRef.current)
  }, [enterPresent, getApi, onChange, stopAnimation, visibleWidth])

  const cancelFraming = useCallback(() => {
    const framing = framingRef.current
    framingRef.current = null
    setFramingIndex(null)
    const resume = resumePresentRef.current
    resumePresentRef.current = null
    if (resume !== null) {
      enterPresent(resume)
      return
    }
    const api = getApi()
    const anchor = framing ? slidesRef.current.find((slide) => slide.id === framing.id) : undefined
    if (!api || !anchor) return
    const s = api.getAppState()
    stopAnimation()
    animateCamera(api, anchorToView(anchor, visibleWidth(api), s.height), false, rafRef, transitionRef.current)
  }, [enterPresent, getApi, stopAnimation, visibleWidth])

  // The presenter has to be gone (and the panel, if it was open, back on screen)
  // before the framing editor starts, or it would pull back to a box centred in
  // the wrong area.
  useEffect(() => {
    if (pendingFrame === null) return
    setPendingFrame(null)
    startFraming(pendingFrame)
  }, [pendingFrame, startFraming])

  /** The keyboard listener outlives renders, so it reaches the handlers through refs. */
  const confirmFramingRef = useRef(confirmFraming)
  confirmFramingRef.current = confirmFraming
  const cancelFramingRef = useRef(cancelFraming)
  cancelFramingRef.current = cancelFraming

  const startFramingDrag = useCallback((event: ReactPointerEvent<HTMLElement>) => {
    const framing = framingRef.current
    const api = getApiRef.current()
    if (!framing || !api) return
    event.preventDefault()
    event.stopPropagation()
    const handle = (event.currentTarget.dataset.handle ?? 'move') as FramingHandle
    const zoom = api.getAppState().zoom.value
    const startX = event.clientX
    const startY = event.clientY
    const origin = framing.box
    // The minimum is a screen size, so the box stays grabbable at any zoom.
    const minWidth = MIN_FRAMING_PX / zoom
    const minHeight = MIN_FRAMING_PX / zoom
    const apply = (box: SlideRegion) => {
      const live = framingRef.current
      if (live) framingRef.current = { ...live, box }
    }
    const onMove = (move: PointerEvent) => {
      move.preventDefault()
      const dx = (move.clientX - startX) / zoom
      const dy = (move.clientY - startY) / zoom
      if (handle === 'move') {
        apply({ x: origin.x + dx, y: origin.y + dy, width: origin.width, height: origin.height })
        return
      }
      let left = origin.x
      let top = origin.y
      let right = origin.x + origin.width
      let bottom = origin.y + origin.height
      if (handle.includes('w')) left = Math.min(left + dx, right - minWidth)
      if (handle.includes('e')) right = Math.max(right + dx, left + minWidth)
      if (handle.includes('n')) top = Math.min(top + dy, bottom - minHeight)
      if (handle.includes('s')) bottom = Math.max(bottom + dy, top + minHeight)
      apply({ x: left, y: top, width: right - left, height: bottom - top })
    }
    const onEnd = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onEnd)
      window.removeEventListener('pointercancel', onEnd)
    }
    window.addEventListener('pointermove', onMove, { passive: false })
    window.addEventListener('pointerup', onEnd)
    window.addEventListener('pointercancel', onEnd)
  }, [])

  // The framing box is a scene rectangle, so it has to follow the live camera:
  // panning or zooming under the overlay moves it, and a drag only touches the
  // ref, which keeps React from re-rendering on every pointer move. Layout
  // effect, so the box is placed before the browser paints it.
  useLayoutEffect(() => {
    if (framingIndex === null) return
    let frame = 0
    const paint = () => {
      const api = getApiRef.current()
      const overlay = overlayRef.current
      if (!api || !overlay) return
      const s = api.getAppState()
      overlay.style.left = `${s.offsetLeft}px`
      overlay.style.top = `${s.offsetTop}px`
      overlay.style.width = `${s.width}px`
      overlay.style.height = `${s.height}px`
      // Centre the confirm bar in the part of the canvas the panel leaves visible.
      overlay.style.setProperty('--framing-covered', `${s.width - visibleWidth(api)}px`)
      const box = framingRef.current?.box
      const element = framingBoxRef.current
      if (!box || !element) return
      element.style.transform = `translate3d(${(box.x + s.scrollX) * s.zoom.value}px, ${(box.y + s.scrollY) * s.zoom.value}px, 0)`
      element.style.width = `${box.width * s.zoom.value}px`
      element.style.height = `${box.height * s.zoom.value}px`
    }
    const tick = () => {
      paint()
      frame = requestAnimationFrame(tick)
    }
    paint()
    frame = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(frame)
  }, [framingIndex, visibleWidth])

  // A slide that moves up or down the list is animated to its new place, so a
  // reorder reads as a move. offsetTop ignores the transform a row is animating
  // with, so a second reorder measures the real list position.
  useLayoutEffect(() => {
    const reordered = previousOrder.current !== '' && previousOrder.current !== order
    previousOrder.current = order
    const measured = new Map<string, number>()
    rowRefs.current.forEach((element, id) => {
      const top = element.offsetTop
      measured.set(id, top)
      const before = rowTops.current.get(id)
      if (!reordered || before === undefined) return
      const delta = before - top
      if (Math.abs(delta) < 1) return
      element.style.transition = 'none'
      element.style.transform = `translateY(${delta}px)`
      requestAnimationFrame(() => {
        element.style.transition = 'transform 200ms cubic-bezier(0.33, 1, 0.68, 1)'
        element.style.transform = ''
      })
      element.addEventListener(
        'transitionend',
        () => {
          element.style.transition = ''
        },
        { once: true },
      )
    })
    rowTops.current = measured
    // Only a reorder or a row that changed height can move rows, so name typing
    // does not force a layout read.
  }, [order, openFraming])

  // Enter saves the framing, Escape drops it - both from anywhere, so the user
  // never has to find the confirm button with the pointer still on a handle.
  useEffect(() => {
    if (framingIndex === null || presenting) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Enter' && event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      if (event.key === 'Enter') confirmFramingRef.current()
      else cancelFramingRef.current()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [framingIndex, presenting])

  // A deck rebuilt by Merlin can arrive under an open editor, so drop a box whose
  // slide is gone.
  useEffect(() => {
    const framing = framingRef.current
    if (!framing) return
    if (!slides.some((slide) => slide.id === framing.id)) cancelFramingRef.current()
  }, [slides])

  // Safety net: if the underlying canvas disappears while presenting (board
  // switched or the keyed Excalidraw remounted), fall out of present mode.
  useEffect(() => {
    if (presenting && !getApiRef.current()) exitPresent()
  }, [presenting, exitPresent])

  // Keep the current slide framed when the window resizes: anchors store a
  // scene point + zoom (viewport-size independent), so recompute the scroll
  // offsets from the fresh width/height to avoid a slight framing drift.
  useEffect(() => {
    if (!presenting) return
    const onResize = () => {
      const api = getApiRef.current()
      if (!api) return
      const anchor = slidesRef.current[currentRef.current]
      if (!anchor) return
      const s = api.getAppState()
      setCamera(api, anchorToView(anchor, s.width, s.height), true)
    }
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [presenting])

  // Keyboard navigation while presenting.
  useEffect(() => {
    if (!presenting) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        exitPresent()
      } else if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'e') {
        event.preventDefault()
        editCurrentFrame()
      } else if (event.key.toLowerCase() === 'l') {
        event.preventDefault()
        setLaserOn((on) => !on)
      } else if (event.key === 'ArrowRight' || event.key === 'ArrowDown' || event.key === ' ') {
        event.preventDefault()
        goTo(Math.min(currentRef.current + 1, slidesRef.current.length - 1))
      } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
        event.preventDefault()
        goTo(Math.max(currentRef.current - 1, 0))
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [presenting, exitPresent, goTo, editCurrentFrame])

  const hasSlides = slides.length > 0

  return (
    <>
      {!presenting && (
        <>
          {/* Toggle button, mirroring the Merlin canvas toggle placement. */}
          <button
            type="button"
            className={`slides-toggle${open ? ' open' : ''}`}
            onClick={() => setOpen((value) => !value)}
            title="Slides"
            aria-label="Slides"
            aria-expanded={open}
          >
            <SlidesIcon />
            <span>Slides</span>
          </button>

          {/* Right-docked editor panel. Mounted only while open, so a closed
              panel can never sit over the canvas or intercept clicks. */}
          {open && (
            <aside className="slides-panel open" ref={panelRef}>
            <div className="slides-header">
              <span className="slides-badge">
                <SlidesIcon />
              </span>
              <div className="slides-title">
                <h2>Slides</h2>
                <p>{boardName}</p>
              </div>
              <button
                type="button"
                className="slides-close"
                onClick={() => {
                  // Closing the panel is a way out, not a way back to presenting.
                  resumePresentRef.current = null
                  cancelFraming()
                  setOpen(false)
                }}
                aria-label="Close"
              >
                <CloseIcon />
              </button>
            </div>

            <div className="slides-actions">
              <button type="button" className="slides-action primary" onClick={captureCurrent} disabled={!getApi()}>
                <PlusIcon />
                <span>Capture view</span>
              </button>
              <button type="button" className="slides-action" onClick={() => enterPresent()} disabled={!hasSlides}>
                <PlayIcon />
                <span>Present</span>
              </button>
              {onGenerate && (
                <button
                  type="button"
                  className="slides-action deck"
                  onClick={onGenerate}
                  disabled={!getApi()}
                  title="Ask Merlin to build a deck from this board"
                >
                  <SparklesIcon />
                  <span>Generate with Merlin</span>
                </button>
              )}
            </div>

            {/* Transition between slides: a cubic-bezier plus its duration, with
                presets for the curves worth reaching for. */}
            <div className="slides-transition">
              <button
                type="button"
                className={`slides-section-toggle${showTransition ? ' open' : ''}`}
                aria-expanded={showTransition}
                onClick={() => setShowTransition((open) => !open)}
              >
                <span>Transition</span>
                <span className="slides-section-value">{activePreset?.name ?? 'Custom'} · {transition.duration} ms</span>
                <ChevronDownIcon />
              </button>
              {showTransition && (
                <div className="slides-transition-body">
                  <svg
                    className="slides-curve"
                    viewBox={`${-CURVE_PAD} ${-CURVE_PAD} ${CURVE_VIEW} ${CURVE_VIEW}`}
                    role="img"
                    aria-label="Transition curve: drag the handles to shape the easing"
                  >
                    <rect className="slides-curve-plot" x="0" y="0" width="100" height="100" />
                    <line className="slides-curve-guide" x1="0" y1="100" x2="100" y2="0" />
                    <line className="slides-curve-tangent" x1="0" y1="100" x2={curveX(transition.easing[0])} y2={curveY(transition.easing[1])} />
                    <line className="slides-curve-tangent" x1="100" y1="0" x2={curveX(transition.easing[2])} y2={curveY(transition.easing[3])} />
                    <path className="slides-curve-line" d={easingPath(transition.easing)} />
                    {[1, 2].map((handle) => {
                      const slot = handle === 1 ? 0 : 2
                      const x = curveX(transition.easing[slot])
                      const y = curveY(transition.easing[slot + 1])
                      return (
                        <g key={handle}>
                          <circle
                            className="slides-curve-handle-hit"
                            data-handle={String(handle)}
                            cx={x}
                            cy={y}
                            r="16"
                            onPointerDown={startCurveDrag}
                          />
                          <circle className="slides-curve-handle" cx={x} cy={y} r="6" />
                        </g>
                      )
                    })}
                  </svg>
                  <div className="slides-presets">
                    {TRANSITION_PRESETS.map((preset) => (
                      <button
                        key={preset.id}
                        type="button"
                        className={`slides-preset${activePreset?.id === preset.id ? ' active' : ''}`}
                        onClick={() => onTransitionChange(preset.transition)}
                      >
                        {preset.name}
                      </button>
                    ))}
                  </div>
                  <label className="slides-duration" title="How long the move between slides takes">
                    <span>Duration</span>
                    <input
                      type="number"
                      min="0"
                      max={MAX_TRANSITION_MS}
                      step="20"
                      value={transition.duration}
                      onChange={(event) => setDuration(event.target.value)}
                    />
                    <span>ms</span>
                  </label>
                </div>
              )}
            </div>

            {hasSlides ? (
              <ol className="slides-list">
                {slides.map((anchor, index) => (
                  <li key={anchor.id} className="slides-row" ref={(element) => registerRow(anchor.id, element)}>
                    <div className="slides-row-top">
                      <span className="slides-index">{index + 1}</span>
                      <input
                        className="slides-name"
                        value={anchor.name ?? ''}
                        placeholder={`Slide ${index + 1}`}
                        onChange={(event) => updateAnchor(index, { name: event.target.value })}
                      />
                      <div className="slides-row-buttons">
                        <button
                          type="button"
                          className={`slides-framing-toggle${openFraming.has(anchor.id) ? ' open' : ''}`}
                          title={`Framing · x ${formatCoord(anchor.x)} · y ${formatCoord(anchor.y)} · zoom ${formatZoom(anchor.zoom)}`}
                          aria-label={`Framing details for slide ${index + 1}`}
                          aria-expanded={openFraming.has(anchor.id)}
                          onClick={() => toggleFraming(anchor.id)}
                        >
                          <ChevronDownIcon />
                        </button>
                        <button
                          type="button"
                          className="slides-frame"
                          title="Adjust this slide's bounding box"
                          aria-label={`Adjust the bounding box of slide ${index + 1}`}
                          onClick={() => startFraming(index)}
                        >
                          <FrameIcon />
                        </button>
                        <button type="button" title="Look at this slide" onClick={() => jumpTo(index)}>
                          <EyeIcon />
                        </button>
                        <button type="button" title="Move up" onClick={() => moveAnchor(index, -1)} disabled={index === 0}>
                          <ArrowUpIcon />
                        </button>
                        <button type="button" title="Move down" onClick={() => moveAnchor(index, 1)} disabled={index === slides.length - 1}>
                          <ArrowUpIcon style={{ transform: 'rotate(180deg)' }} />
                        </button>
                        <button type="button" title="Delete slide" onClick={() => removeAnchor(index)}>
                          <CloseIcon />
                        </button>
                      </div>
                    </div>
                    {openFraming.has(anchor.id) && (
                    <div className="slides-coords">
                      <label>
                        <span>x</span>
                        <input
                          type="number"
                          value={Number.isFinite(anchor.x) ? anchor.x : ''}
                          onChange={(event) => updateAnchor(index, { x: Number(event.target.value) })}
                        />
                      </label>
                      <label>
                        <span>y</span>
                        <input
                          type="number"
                          value={Number.isFinite(anchor.y) ? anchor.y : ''}
                          onChange={(event) => updateAnchor(index, { y: Number(event.target.value) })}
                        />
                      </label>
                      <label>
                        <span>zoom</span>
                        <input
                          type="number"
                          step="0.05"
                          min="0.05"
                          value={Number.isFinite(anchor.zoom) ? anchor.zoom : ''}
                          onChange={(event) => {
                            const zoom = Number(event.target.value)
                            if (!Number.isFinite(zoom) || zoom <= 0) return
                            // Zoom is the box fitted to the canvas, so typing one
                            // resizes the box instead of leaving the two disagreeing.
                            const s = getApi()?.getAppState()
                            updateAnchor(index, s ? { zoom, width: s.width / zoom, height: s.height / zoom } : { zoom })
                          }}
                        />
                      </label>
                    </div>
                    )}
                  </li>
                ))}
              </ol>
            ) : (
              <p className="slides-empty">No slides yet. Move the canvas and press “Capture view”.</p>
            )}
          </aside>
          )}

          {/* Framing editor: a purple box over the slide's scene rectangle, with
              the confirm bar at the bottom of the canvas. */}
          {framingIndex !== null && (
            <div className="slides-framing" ref={overlayRef}>
              <div className="slides-framing-box" ref={framingBoxRef} data-handle="move" onPointerDown={startFramingDrag}>
                <span className="slides-framing-tag">Slide {framingIndex + 1}</span>
                {FRAMING_HANDLES.map((handle) => (
                  <span
                    key={handle}
                    className={`slides-framing-handle ${handle}`}
                    data-handle={handle}
                    onPointerDown={startFramingDrag}
                  />
                ))}
              </div>
              <div className="slides-framing-bar">
                <p className="slides-framing-label">Drag the purple box to frame slide {framingIndex + 1}</p>
                <div className="slides-framing-actions">
                  <button type="button" className="slides-framing-cancel" onClick={cancelFraming}>
                    Cancel
                  </button>
                  <button type="button" className="slides-framing-confirm" onClick={confirmFraming}>
                    <FrameIcon />
                    <span>Save framing</span>
                  </button>
                </div>
                <p className="slides-framing-hint">Enter to save · Esc to cancel</p>
              </div>
            </div>
          )}
        </>
      )}

      {/* Full-canvas presenter overlay. */}
      {presenting && (
        <div className="slides-presenter" role="dialog" aria-modal="true" aria-label="Presenting slides">
          <LaserPointer enabled={laserOn} />
          <div className="slides-presenter-bar">
            <span className="slides-presenter-count">
              {current + 1} / {slides.length}
            </span>
          </div>
          <div className="slides-presenter-controls">
            <button type="button" className="slides-nav" onClick={() => goTo(currentRef.current - 1)} disabled={current === 0} aria-label="Previous slide">
              <ArrowUpIcon style={{ transform: 'rotate(-90deg)' }} />
            </button>
            <button type="button" className="slides-nav" onClick={() => goTo(currentRef.current + 1)} disabled={current >= slides.length - 1} aria-label="Next slide">
              <ArrowUpIcon style={{ transform: 'rotate(90deg)' }} />
            </button>
            <button
              type="button"
              className={`slides-laser-toggle${laserOn ? ' active' : ''}`}
              onClick={() => setLaserOn((on) => !on)}
              title={laserOn ? 'Hide the laser pointer (L)' : 'Show the laser pointer (L)'}
              aria-label={laserOn ? 'Hide the laser pointer' : 'Show the laser pointer'}
              aria-pressed={laserOn}
            >
              <LaserIcon />
            </button>
            <button type="button" className="slides-edit" onClick={editCurrentFrame} title={`Adjust this slide's frame (${EDIT_SHORTCUT})`}>
              <FrameIcon />
              <span>Edit</span>
            </button>
            <button type="button" className="slides-exit" onClick={() => exitPresent()}>
              <StopIcon />
              <span>Exit</span>
            </button>
          </div>
        </div>
      )}
    </>
  )
}

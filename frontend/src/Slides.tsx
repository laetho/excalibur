import { CaptureUpdateAction } from '@excalidraw/excalidraw'
import type { AppState } from '@excalidraw/excalidraw/types'
import type { ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types'
import { useCallback, useEffect, useRef, useState } from 'react'
import type { Viewport } from './backend'
import { ArrowUpIcon, CloseIcon, EyeIcon, PlayIcon, PlusIcon, SlidesIcon, SparklesIcon, StopIcon } from './icons'
import { anchorToView, viewToAnchor, viewId, type SlideAnchor } from './slideUtils'

const ANIMATE_MS = 380
const easeOutCubic = (t: number) => 1 - (1 - t) ** 3
const lerp = (a: number, b: number, t: number) => a + (b - a) * t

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

/** Tween the camera to a viewport over ~380ms, never touching the undo stack.
 *  `box.current` is updated with the id of the latest scheduled frame so the
 *  caller's `stopAnimation()` can cancel the genuine in-flight frame (not just
 *  the first one), which is what lets exit return to edit mode. */
function animateCamera(
  api: ExcalidrawImperativeAPI,
  to: Viewport,
  viewModeEnabled: boolean,
  box: { current: number },
) {
  const from = currentView(api)
  const t0 = performance.now()
  box.current = 0
  const frame = (t: number) => {
    const p = Math.min(1, (t - t0) / ANIMATE_MS)
    const e = easeOutCubic(p)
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
  /** Asks the host to build a deck with Merlin; absent when Merlin is disabled. */
  onGenerate?: () => void
  getApi: () => ExcalidrawImperativeAPI | null
  onPresentingChange: (presenting: boolean) => void
}

export default function Slides({ boardName, slides, openRequest = 0, onChange, onGenerate, getApi, onPresentingChange }: SlidesProps) {
  const [open, setOpen] = useState(false)
  const [presenting, setPresenting] = useState(false)
  const [current, setCurrent] = useState(0)
  const slidesRef = useRef(slides)
  slidesRef.current = slides
  const currentRef = useRef(0)
  const rafRef = useRef(0)
  const restoreViewRef = useRef<Viewport | null>(null)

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
      animateCamera(api, anchorToView(anchor, s.width, s.height), false, rafRef)
    },
    [getApi, stopAnimation],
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
      if (anchor) animateCamera(api, anchorToView(anchor, s.width, s.height), true, rafRef)
    },
    [getApi, presenting, stopAnimation],
  )

  const enterPresent = useCallback(() => {
    const api = getApi()
    if (!api || slidesRef.current.length === 0) return
    stopAnimation()
    restoreViewRef.current = currentView(api)
    setPresenting(true)
    setCurrent(0)
    currentRef.current = 0
    onPresentRef.current(true)
    const s = api.getAppState()
    const anchor = slidesRef.current[0]
    if (anchor) animateCamera(api, anchorToView(anchor, s.width, s.height), true, rafRef)
  }, [getApi, stopAnimation])

  const exitPresent = useCallback(() => {
    stopAnimation()
    const api = getApi()
    if (api) {
      const restore = restoreViewRef.current
      if (restore) setCamera(api, restore, false)
      else setCamera(api, currentView(api), false)
    }
    setPresenting(false)
    onPresentRef.current(false)
  }, [getApi, stopAnimation])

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
  }, [presenting, exitPresent, goTo])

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
            <aside className="slides-panel open">
            <div className="slides-header">
              <span className="slides-badge">
                <SlidesIcon />
              </span>
              <div className="slides-title">
                <h2>Slides</h2>
                <p>{boardName}</p>
              </div>
              <button type="button" className="slides-close" onClick={() => setOpen(false)} aria-label="Close">
                <CloseIcon />
              </button>
            </div>

            <div className="slides-actions">
              <button type="button" className="slides-action primary" onClick={captureCurrent} disabled={!getApi()}>
                <PlusIcon />
                <span>Capture view</span>
              </button>
              <button type="button" className="slides-action" onClick={enterPresent} disabled={!hasSlides}>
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

            {hasSlides ? (
              <ol className="slides-list">
                {slides.map((anchor, index) => (
                  <li key={anchor.id} className="slides-row">
                    <div className="slides-row-top">
                      <span className="slides-index">{index + 1}</span>
                      <input
                        className="slides-name"
                        value={anchor.name ?? ''}
                        placeholder={`Slide ${index + 1}`}
                        onChange={(event) => updateAnchor(index, { name: event.target.value })}
                      />
                      <div className="slides-row-buttons">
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
                            updateAnchor(index, { zoom: Number.isFinite(zoom) && zoom > 0 ? zoom : anchor.zoom })
                          }}
                        />
                      </label>
                    </div>
                  </li>
                ))}
              </ol>
            ) : (
              <p className="slides-empty">No slides yet. Move the canvas and press “Capture view”.</p>
            )}
          </aside>
          )}
        </>
      )}

      {/* Full-canvas presenter overlay. */}
      {presenting && (
        <div className="slides-presenter" role="dialog" aria-modal="true" aria-label="Presenting slides">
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
            <button type="button" className="slides-exit" onClick={exitPresent}>
              <StopIcon />
              <span>Exit</span>
            </button>
          </div>
        </div>
      )}
    </>
  )
}

import { useEffect, useRef } from 'react'

/**
 * A presentation laser pointer: a glowing dot with a short fading trail that
 * follows the mouse over the canvas while the Slides presenter is up.
 *
 * It is purely local and decorative — the presenter's own pointing aid, drawn
 * in screen space, so it stays under the mouse even as the camera moves between
 * slides. The canvas sits inside the presenter overlay, which already hides the
 * OS cursor (`cursor: none`), so the laser dot is what the audience watches.
 *
 * It is driven through refs and a requestAnimationFrame loop rather than React
 * state, so a pointer moving at frame rate never re-renders the canvas or the
 * presenter. The trail is a short history of recent positions that fades with
 * age; the dot itself stays put while the pointer is over the canvas, so using
 * the keyboard to move between slides does not make it vanish. It only hides
 * when the pointer leaves the canvas.
 */

/** How long a trail segment stays visible, in ms. */
const TRAIL_MS = 420
/** The dot radius, in px. */
const DOT_RADIUS = 5
/** The soft glow radius around the dot, in px. */
const GLOW_RADIUS = 18
/** The trail line width, in px. */
const TRAIL_WIDTH = 2.5

type Point = { x: number; y: number; t: number }

export default function LaserPointer({ enabled }: { enabled: boolean }) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const pointsRef = useRef<Point[]>([])
  const rafRef = useRef(0)
  const sizeRef = useRef({ width: 0, height: 0 })
  const enabledRef = useRef(enabled)
  enabledRef.current = enabled
  const hideRef = useRef<() => void>(() => {})

  useEffect(() => {
    const canvas = canvasRef.current
    const parent = canvas?.parentElement
    if (!canvas || !parent) return

    const drawHead = (ctx: CanvasRenderingContext2D, head: Point) => {
      const glow = ctx.createRadialGradient(head.x, head.y, 0, head.x, head.y, GLOW_RADIUS)
      glow.addColorStop(0, 'rgba(255, 60, 60, 0.55)')
      glow.addColorStop(1, 'rgba(255, 60, 60, 0)')
      ctx.fillStyle = glow
      ctx.beginPath()
      ctx.arc(head.x, head.y, GLOW_RADIUS, 0, Math.PI * 2)
      ctx.fill()
      ctx.fillStyle = 'rgba(255, 70, 70, 1)'
      ctx.beginPath()
      ctx.arc(head.x, head.y, DOT_RADIUS, 0, Math.PI * 2)
      ctx.fill()
    }

    const resize = () => {
      const rect = parent.getBoundingClientRect()
      const dpr = window.devicePixelRatio || 1
      // The backing store is device-pixel sized, but the canvas must display at
      // the overlay's CSS size. Without this, the canvas renders at dpr× the
      // overlay, so the dot lands at (x*dpr, y*dpr) and never follows the mouse,
      // and the oversized canvas spills over the toolbar and other UI.
      canvas.width = Math.max(1, Math.round(rect.width * dpr))
      canvas.height = Math.max(1, Math.round(rect.height * dpr))
      canvas.style.width = `${rect.width}px`
      canvas.style.height = `${rect.height}px`
      sizeRef.current = { width: rect.width, height: rect.height }
      const ctx = canvas.getContext('2d')
      if (ctx) ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      // Resizing clears the bitmap, so repaint the dot if the pointer is still over the canvas.
      const head = pointsRef.current[pointsRef.current.length - 1]
      if (head && ctx) drawHead(ctx, head)
    }
    resize()

    const draw = () => {
      const ctx = canvas.getContext('2d')
      if (!ctx) return
      const now = performance.now()
      ctx.clearRect(0, 0, sizeRef.current.width, sizeRef.current.height)
      const points = pointsRef.current
      while (points.length > 0 && now - points[0].t > TRAIL_MS) points.shift()
      if (points.length === 0) {
        rafRef.current = 0
        return
      }
      // The trail: one fading segment per step, so the line thins out with age.
      for (let i = 1; i < points.length; i++) {
        const a = points[i - 1]
        const b = points[i]
        const segAlpha = Math.max(0, 1 - (now - b.t) / TRAIL_MS)
        if (segAlpha <= 0) continue
        ctx.strokeStyle = `rgba(255, 45, 45, ${segAlpha * 0.9})`
        ctx.lineWidth = TRAIL_WIDTH
        ctx.lineCap = 'round'
        ctx.beginPath()
        ctx.moveTo(a.x, a.y)
        ctx.lineTo(b.x, b.y)
        ctx.stroke()
      }
      drawHead(ctx, points[points.length - 1])
      // Keep drawing while the trail is still fading; once only the dot remains,
      // stop the loop so a still pointer doesn't run a frame loop forever. The
      // dot stays painted and is repainted on resize.
      if (points.length === 1) {
        rafRef.current = 0
        return
      }
      rafRef.current = requestAnimationFrame(draw)
    }

    const start = () => {
      if (!rafRef.current) rafRef.current = requestAnimationFrame(draw)
    }

    const hide = () => {
      pointsRef.current = []
      if (rafRef.current) cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
      const ctx = canvas.getContext('2d')
      if (ctx) ctx.clearRect(0, 0, sizeRef.current.width, sizeRef.current.height)
    }
    hideRef.current = hide

    const onMove = (event: PointerEvent) => {
      if (!enabledRef.current) return
      const rect = parent.getBoundingClientRect()
      const x = event.clientX - rect.left
      const y = event.clientY - rect.top
      // Hide when the pointer leaves the canvas (e.g. onto the controls or out of
      // the window), so the dot doesn't linger at the edge.
      if (x < 0 || y < 0 || x > rect.width || y > rect.height) {
        hide()
        return
      }
      pointsRef.current.push({ x, y, t: performance.now() })
      while (pointsRef.current.length > 0 && performance.now() - pointsRef.current[0].t > TRAIL_MS) {
        pointsRef.current.shift()
      }
      start()
    }

    window.addEventListener('pointermove', onMove, { passive: true })
    const observer = new ResizeObserver(resize)
    observer.observe(parent)

    return () => {
      cancelAnimationFrame(rafRef.current)
      window.removeEventListener('pointermove', onMove)
      observer.disconnect()
    }
  }, [])

  // Toggling the laser off clears the dot and stops the loop; toggling it back on
  // simply lets the next pointer move redraw it.
  useEffect(() => {
    if (!enabled) hideRef.current()
  }, [enabled])

  return <canvas ref={canvasRef} className="slides-laser" aria-hidden="true" />
}

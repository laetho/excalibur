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
 * age; the whole thing fades out after a couple of seconds without movement.
 */

/** How long a trail segment stays visible, in ms. */
const TRAIL_MS = 420
/** How long after the last movement the laser starts to fade out, in ms. */
const IDLE_MS = 2_000
/** The dot radius, in px. */
const DOT_RADIUS = 5
/** The soft glow radius around the dot, in px. */
const GLOW_RADIUS = 18
/** The trail line width, in px. */
const TRAIL_WIDTH = 2.5
/** How quickly the fade moves toward its target (per frame). */
const FADE_STEP = 0.15

type Point = { x: number; y: number; t: number }

export default function LaserPointer() {
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const pointsRef = useRef<Point[]>([])
  const lastMoveRef = useRef(0)
  const alphaRef = useRef(1)
  const rafRef = useRef(0)
  const sizeRef = useRef({ width: 0, height: 0 })

  useEffect(() => {
    const canvas = canvasRef.current
    const parent = canvas?.parentElement
    if (!canvas || !parent) return

    const resize = () => {
      const rect = parent.getBoundingClientRect()
      const dpr = window.devicePixelRatio || 1
      canvas.width = Math.max(1, Math.round(rect.width * dpr))
      canvas.height = Math.max(1, Math.round(rect.height * dpr))
      sizeRef.current = { width: rect.width, height: rect.height }
      const ctx = canvas.getContext('2d')
      if (ctx) ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    }
    resize()

    const draw = () => {
      const ctx = canvas.getContext('2d')
      if (!ctx) return
      const now = performance.now()
      const sinceMove = now - lastMoveRef.current
      // Fade toward fully visible while moving, and out once idle.
      const target = sinceMove > IDLE_MS ? 0 : 1
      const alpha = alphaRef.current + (target - alphaRef.current) * FADE_STEP
      alphaRef.current = alpha < 0.01 ? 0 : alpha

      ctx.clearRect(0, 0, sizeRef.current.width, sizeRef.current.height)
      const points = pointsRef.current
      if (alphaRef.current <= 0 || points.length === 0) {
        rafRef.current = 0
        return
      }

      // Drop trail points that have aged out.
      while (points.length > 0 && now - points[0].t > TRAIL_MS) points.shift()

      // The trail: one fading segment per step, so the line thins out with age.
      for (let i = 1; i < points.length; i++) {
        const a = points[i - 1]
        const b = points[i]
        const segAlpha = alphaRef.current * Math.max(0, 1 - (now - b.t) / TRAIL_MS)
        if (segAlpha <= 0) continue
        ctx.strokeStyle = `rgba(255, 45, 45, ${segAlpha * 0.9})`
        ctx.lineWidth = TRAIL_WIDTH
        ctx.lineCap = 'round'
        ctx.beginPath()
        ctx.moveTo(a.x, a.y)
        ctx.lineTo(b.x, b.y)
        ctx.stroke()
      }

      // The head: a soft glow with a bright dot in the middle.
      const head = points[points.length - 1]
      const glow = ctx.createRadialGradient(head.x, head.y, 0, head.x, head.y, GLOW_RADIUS)
      glow.addColorStop(0, `rgba(255, 60, 60, ${0.55 * alphaRef.current})`)
      glow.addColorStop(1, 'rgba(255, 60, 60, 0)')
      ctx.fillStyle = glow
      ctx.beginPath()
      ctx.arc(head.x, head.y, GLOW_RADIUS, 0, Math.PI * 2)
      ctx.fill()

      ctx.fillStyle = `rgba(255, 70, 70, ${alphaRef.current})`
      ctx.beginPath()
      ctx.arc(head.x, head.y, DOT_RADIUS, 0, Math.PI * 2)
      ctx.fill()

      rafRef.current = requestAnimationFrame(draw)
    }

    const start = () => {
      if (!rafRef.current) rafRef.current = requestAnimationFrame(draw)
    }

    const onMove = (event: PointerEvent) => {
      const rect = parent.getBoundingClientRect()
      const x = event.clientX - rect.left
      const y = event.clientY - rect.top
      // Only track while the pointer is over the canvas; otherwise treat it as
      // idle so the laser fades out rather than lingering at the edge.
      if (x < 0 || y < 0 || x > rect.width || y > rect.height) {
        lastMoveRef.current = 0
        return
      }
      lastMoveRef.current = performance.now()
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

  return <canvas ref={canvasRef} className="slides-laser" aria-hidden="true" />
}

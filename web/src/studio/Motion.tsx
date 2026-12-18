import { useLayoutEffect, useRef } from 'react'
import { gsap } from 'gsap'

// Keep the actual button (including its keyboard target) stationary. Only its
// selection surface travels. Interrupt from its current position on rapid taps.
export function Indicator({
  value,
  selector = 'button[aria-pressed="true"]',
}: {
  value: string | number
  selector?: string
}) {
  const mark = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    const element = mark.current
    const parent = element?.parentElement
    const target = parent?.querySelector<HTMLElement>(selector)
    if (!parent || !element || !target) return
    const move = (animate: boolean) => {
      const outer = parent.getBoundingClientRect()
      const inner = target.getBoundingClientRect()
      const pos = {
        x: inner.left - outer.left + parent.scrollLeft,
        y: inner.top - outer.top + parent.scrollTop,
        width: inner.width,
        height: inner.height,
      }
      gsap.killTweensOf(element)
      if (animate && element.style.width && !window.matchMedia?.('(prefers-reduced-motion:reduce)').matches) {
        gsap.to(element, { ...pos, duration: 0.35, ease: 'power3.out' })
      } else gsap.set(element, pos)
    }
    move(true)
    let observer: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      const bounds = parent.getBoundingClientRect()
      let prev = [bounds.width, bounds.height, target.offsetWidth, target.offsetHeight]
      observer = new ResizeObserver(() => {
        const box = parent.getBoundingClientRect()
        const dims = [box.width, box.height, target.offsetWidth, target.offsetHeight]
        if (prev.some((n, i) => n !== dims[i])) move(false)
        prev = dims
      })
      observer.observe(parent)
      observer.observe(target)
    }
    return () => {
      observer?.disconnect()
      gsap.killTweensOf(element)
    }
  }, [selector, value])
  return <i ref={mark} className="rr-indicator" aria-hidden />
}

// The same 72 points are rearranged rather than fading between unrelated images.
type Dot = [number, number, number, number]
const points = Array.from({ length: 72 }, (_, i) => i)
const diagrams: Dot[][] = [
  // Three parallel data planes
  points.map((i) => {
    const x = i % 6,
      y = Math.floor(i / 6) % 4,
      z = Math.floor(i / 24)
    return [39 + (x + y) * 16, 55 + (y - x) * 8 + z * 40, 3.9, z === 0 ? 1 : z === 1 ? 0.48 : 0.2]
  }),
  // A feature projection
  points.map((i) => {
    const x = Math.floor(i / 9),
      y = i % 9
    return [
      32 + x * 21,
      90 + (y - 4) * (15 - x * 1.34) - x * 3,
      3.3 - x * 0.14,
      y % 3 === 1 ? 1 : 0.45 - x * 0.052,
    ]
  }),
  // Successive layers of a network
  points.map((i) => {
    const x = Math.floor(i / 12),
      y = i % 12
    return [34 + x * 30, 87 + (y - 5.5) * [6, 9, 12, 12, 9, 6][x], 2.65, x === 3 ? 1 : 0.65]
  }),
  // Evaluation columns
  points.map((i) => {
    const x = Math.floor(i / 9),
      y = i % 9
    return [37 + x * 20, 140 - y * 14, 5.2, y < [3, 4, 6, 4, 7, 6, 8, 9][x] ? (x === 7 ? 1 : 0.72) : 0.09]
  }),
  // A branching output
  points.map((i) => {
    const x = Math.floor(i / 6),
      y = i % 6,
      spread = y < 3 ? -1 : 1
    return [
      26 + x * 15,
      85 + ((y % 3) - 1) * 11 + spread * (7 + 40 / (1 + Math.exp(4.5 - x))),
      4.4,
      x > 8 ? 1 : 0.13 + x * 0.07,
    ]
  }),
]
export function StepDiagram({ step }: { step: number }) {
  const ref = useRef<SVGSVGElement>(null)
  useLayoutEffect(() => {
    const svg = ref.current
    if (!svg) return
    const dots = svg.querySelectorAll('circle')
    const layout = diagrams[step]
    dots.forEach((dot, i) => dot.classList.toggle('gold', layout[i][3] === 1))
    const reduced = window.matchMedia?.('(prefers-reduced-motion:reduce)').matches
    const tween = gsap.to(dots, {
      attr: {
        cx: (i: number) => layout[i][0],
        cy: (i: number) => layout[i][1],
        r: (i: number) => layout[i][2],
      },
      opacity: (i: number) => layout[i][3],
      duration: reduced ? 0 : 0.47,
      ease: 'power3.inOut',
      stagger: reduced ? 0 : { amount: 0.12, from: 'center' },
    })
    return () => {
      tween.kill()
    }
  }, [step])
  return (
    <svg ref={ref} className="rr-diagram" viewBox="0 0 220 175" aria-hidden>
      {step === 2 && (
        <g stroke="currentColor" strokeWidth=".6" opacity=".2">
          {diagrams[2]
            .slice(0, 60)
            .map(([x, y], i) =>
              [12, i % 12 < 6 ? 16 : 8].map((n) => (
                <line key={i + '-' + n} x1={x} y1={y} x2={diagrams[2][i + n][0]} y2={diagrams[2][i + n][1]} />
              )),
            )}
        </g>
      )}
      {points.map((i) => (
        <circle key={i} cx={diagrams[0][i][0]} cy={diagrams[0][i][1]} r={0} />
      ))}
    </svg>
  )
}

export function ActionLabel({ children }: { children: string }) {
  return (
    <>
      <span className="rr-action-copy">
        <span>{children}</span>
        <span aria-hidden="true" data-label={children} />
      </span>
      <svg className="rr-forward" aria-hidden="true" viewBox="0 0 24 24">
        <path d="M5 12h14" />
        <path d="m13 6 6 6-6 6" />
      </svg>
    </>
  )
}

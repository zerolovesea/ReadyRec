import { createPortal } from 'react-dom'
import {
  cloneElement,
  createContext,
  useContext,
  isValidElement,
  useCallback,
  useId,
  useImperativeHandle,
  useLayoutEffect,
  useEffect,
  useRef,
  useState,
  type AriaAttributes,
  type ComponentPropsWithRef,
  type CSSProperties,
  type ReactNode,
  type Ref,
} from 'react'
import { ChevronsLeft, PanelLeftOpen, PanelRightOpen, X } from 'lucide-react'
import { Choice } from '../shared/Choice'

export type Page =
  | 'home'
  | 'data'
  | 'features'
  | 'models'
  | 'experiments'
  | 'versions'
  | 'deploy'
  | 'reports'
  | 'settings'
  | 'spark'
export type API = <T>(path: string, body?: unknown, method?: string) => Promise<T>
export type StudioProps = {
  project: string
  go: (page: Page, id?: string) => void
  id: string
  api: API
  notice: (message: string) => void
}
export type Api = API

/** Do not display a previous project or an obsolete request during navigation. */
export function useResource<T>(api: API, path: string, intervalMs: number | ((data?: T) => number) = 0) {
  const [state, setState] = useState<{ api: API; path: string; data?: T; error: string; loading: boolean }>({
    api,
    path,
    error: '',
    loading: !!path,
  })
  const [epoch, setEpoch] = useState(0)
  const refresh = useCallback(() => setEpoch((n) => n + 1), [])
  useEffect(() => {
    if (!path) return
    let disposed = false,
      timer: number
    async function load() {
      let data: T | undefined
      try {
        data = await api<T>(path)
        if (!disposed) setState({ api, path, data, error: '', loading: false })
      } catch (err) {
        if (!disposed)
          setState((old) => ({
            api,
            path,
            data: old.api === api && old.path === path ? old.data : undefined,
            error: (err as Error).message,
            loading: false,
          }))
      }
      const delay = typeof intervalMs === 'function' ? intervalMs(data) : intervalMs
      if (!disposed && delay > 0)
        timer = window.setTimeout(load, document.hidden ? Math.max(10000, delay) : delay)
    }
    void load()
    return () => {
      disposed = true
      clearTimeout(timer)
    }
  }, [api, path, epoch, intervalMs])
  return {
    ...(state.path === path && state.api === api && path
      ? state
      : { data: undefined, loading: !!path, error: '' }),
    refresh,
  }
}

type Btn = ComponentPropsWithRef<'button'> & { primary?: boolean; busy?: boolean; danger?: boolean }
export function Button({
  primary,
  danger,
  busy,
  children,
  className = '',
  disabled,
  type = 'button',
  ...rest
}: Btn) {
  return (
    <button
      type={type}
      className={['btn', primary ? 'primary' : '', danger ? 'danger' : '', className].join(' ')}
      disabled={disabled || busy}
      aria-busy={busy}
      {...rest}
    >
      {busy && (
        <span className="rr-busy" aria-hidden="true">
          <i />
          <i />
          <i />
        </span>
      )}
      {children}
    </button>
  )
}
export function IconButton({ label, children, className = '', ...rest }: Btn & { label: string }) {
  return (
    <Button aria-label={label} title={label} className={'icon-btn ' + className} {...rest}>
      {children}
    </Button>
  )
}

function validationMessage(control: HTMLElement | null) {
  // Base UI redirects focus to its trigger but submits and validates an input.
  const choice = control?.matches('.rr-select')
  const input = choice ? control?.parentElement?.querySelector('input[aria-hidden="true"]') : control
  if (
    !(
      input instanceof HTMLInputElement ||
      input instanceof HTMLSelectElement ||
      input instanceof HTMLTextAreaElement
    ) ||
    !input.willValidate ||
    input.validity.valid
  )
    return ''
  const v = input.validity
  if (v.customError) return input.validationMessage
  if (v.badInput) return '请输入有效的数值。'
  if (v.valueMissing) return choice || input instanceof HTMLSelectElement ? '请选择一项。' : '请填写此项。'
  if (input instanceof HTMLInputElement) {
    if (v.rangeUnderflow) return '最小值为 ' + input.min + '。'
    if (v.rangeOverflow) return '最大值为 ' + input.max + '。'
    if (v.stepMismatch && input.step) return '请按 ' + input.step + ' 的步长调整。'
  }
  return input.validationMessage
}

export function Field({
  label,
  hint,
  children,
}: {
  label: ReactNode
  hint?: ReactNode
  children: ReactNode
}) {
  const id = useId()
  const ref = useRef<HTMLLabelElement>(null)
  const [issue, setIssue] = useState('')
  const check = () => setIssue(validationMessage(ref.current?.control ?? null))
  // Updating a second field (e.g. Top K) can change this input's range.
  // Only revalidate fields already showing an error.
  useLayoutEffect(() => {
    if (issue) check()
  }, [children, issue])
  let control = children
  if (
    isValidElement<AriaAttributes>(children) &&
    (children.type === 'input' ||
      children.type === 'textarea' ||
      children.type === 'select' ||
      children.type === Choice)
  ) {
    const props = children.props
    const description = [props['aria-describedby'], hint && id + '-hint', issue && id + '-error']
      .filter(Boolean)
      .join(' ')
    control = cloneElement(children, {
      'aria-labelledby': props['aria-labelledby'] ?? (props['aria-label'] ? undefined : id),
      'aria-invalid': issue ? true : props['aria-invalid'],
      'aria-describedby': description || undefined,
    })
  }
  return (
    <label
      ref={ref}
      className="rr-field"
      onInvalidCapture={() => {
        // An invalid control in collapsed advanced settings also needs to
        // be reachable when validation originates outside the form.
        let section = ref.current?.closest('details')
        while (section) {
          section.open = true
          section = section.parentElement?.closest('details')
        }
        check()
      }}
      onBlur={(event) => {
        // Focus enters the portalled list while the user is still editing.
        if (event.relatedTarget instanceof Element && event.relatedTarget.closest('.rr-select-popup')) return
        if (event.currentTarget.contains(event.relatedTarget)) return
        check()
      }}
      onFocus={issue ? check : undefined}
      onInput={issue ? check : undefined}
    >
      <span id={id}>{label}</span>
      {control}
      {hint && <small id={id + '-hint'}>{hint}</small>}
      {issue && (
        <small id={id + '-error'} className="danger" aria-live="polite">
          {issue}
        </small>
      )}
    </label>
  )
}
// Advanced views share the content slot below the project tabs. Keeping the
// previous editor mounted preserves its draft, selection and scroll position.
export const ViewHost = createContext<HTMLElement | null>(null)

export function Modal({
  title,
  children,
  close,
  wide = false,
  inline = false,
}: {
  title: string
  children: ReactNode
  close: () => void
  wide?: boolean
  inline?: boolean
}) {
  const host = useContext(ViewHost)
  const ref = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const el = ref.current
    const trigger = document.activeElement
    const previous = host?.nextElementSibling
    const sync = () => {
      if (previous instanceof HTMLElement) previous.inert = !!host?.querySelector('dialog[open]:not(.inline)')
    }
    if (el) el.open = true
    sync()
    return () => {
      if (el) el.open = false
      sync()
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus({ preventScroll: true })
    }
  }, [host, inline])
  // A confirmation with no editable text should keep the safe close action.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    el.scrollTop = 0
    const target =
      el.querySelector<HTMLElement>('[autofocus]:enabled') ??
      el.querySelector<HTMLElement>(
        ':is(input:not([type]), input[type="text"], input[type="search"], textarea):enabled:not([readonly], [aria-hidden="true"])',
      ) ??
      el.querySelector<HTMLButtonElement>('.modal-head button')
    target?.focus()
  }, [title])
  const view = (
    <dialog
      onKeyDown={(e) => {
        if (
          e.key === 'Escape' &&
          !e.defaultPrevented &&
          !e.nativeEvent.isComposing &&
          !e.currentTarget.querySelector('[aria-expanded="true"][role="combobox"]')
        ) {
          e.preventDefault()
          close()
        }
      }}
      onCancel={(e) => {
        e.preventDefault()
        close()
      }}
      aria-label={title}
      ref={ref}
      className={'rr-page' + (wide ? ' wide' : '') + (inline ? ' inline' : '')}
    >
      <div className="rr-page-inner">
        <div className="row modal-head">
          <h2>{title}</h2>
          <span className="spacer" />
          <IconButton label="关闭" onClick={close}>
            <X />
          </IconButton>
        </div>
        {children}
      </div>
    </dialog>
  )
  return host ? createPortal(view, host) : view
}

/** A divider reacts immediately to a drag. Escape restores the original size. */
function Grip({
  min,
  max,
  initial,
  value,
  change,
  axis,
}: {
  min: number
  max: number
  initial: number
  value: number
  change: (v: number) => void
  axis: 'left' | 'right' | 'bottom'
}) {
  const origin = useRef<{ v: number; x: number } | null>(null)
  const vertical = axis !== 'bottom',
    sign = axis === 'left' ? 1 : -1
  const set = (v: number) => change(Math.round(Math.max(min, Math.min(max, v))))
  const abort = () => {
    if (origin.current) set(origin.current.v)
    origin.current = null
  }
  return (
    <div
      tabIndex={0}
      role="separator"
      aria-label={{ left: '资源列表宽度', right: '检查器宽度', bottom: '预览高度' }[axis]}
      aria-valuenow={value}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-orientation={vertical ? 'vertical' : 'horizontal'}
      className={'rr-grip ' + axis}
      onPointerDown={(e) => {
        if (e.button !== 0) return
        e.currentTarget.focus()
        e.currentTarget.setPointerCapture(e.pointerId)
        origin.current = { v: value, x: vertical ? e.clientX : e.clientY }
      }}
      onPointerMove={(e) => {
        const a = origin.current
        if (a) set(a.v + sign * ((vertical ? e.clientX : e.clientY) - a.x))
      }}
      onPointerUp={() => {
        origin.current = null
      }}
      onPointerCancel={abort}
      onLostPointerCapture={abort}
      onDoubleClick={() => set(initial)}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && origin.current) abort()
        else if (e.key === 'Enter') set(initial)
        else if (e.key === 'Home') set(min)
        else if (e.key === 'End') set(max)
        else if (e.key === (vertical ? 'ArrowLeft' : 'ArrowUp')) set(value - 8 * sign)
        else if (e.key === (vertical ? 'ArrowRight' : 'ArrowDown')) set(value + 8 * sign)
        else return
        e.preventDefault()
      }}
    />
  )
}
function useSize(name: string, initial: number, min: number, max: number) {
  const key = 'studio.size.' + location.search.split('&id=')[0] + name
  const [value, update] = useState(() => {
    try {
      return Math.min(max, Math.max(min, Number(localStorage.getItem(key)) || initial))
    } catch {
      return initial
    }
  })
  useEffect(() => {
    const t = setTimeout(() => {
      try {
        localStorage.setItem(key, String(value))
      } catch {
        // A restricted browser can still resize the current view.
      }
    }, 150)
    return () => clearTimeout(t)
  }, [key, value])
  return { value, min, max, initial, change: update }
}
export type InspectorHandle = { focus: (target: HTMLElement) => void; revealCanvas: () => boolean }

function focusControl(target: HTMLElement) {
  target.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  target.focus({ preventScroll: true })
}

export function Panel({
  sidebar,
  toolbar,
  inspector,
  inspectorRef,
  bottom,
  children,
  className = '',
}: {
  sidebar?: ReactNode
  toolbar?: ReactNode
  inspector?: ReactNode
  inspectorRef?: Ref<InspectorHandle>
  bottom?: ReactNode
  children?: ReactNode
  className?: string
}) {
  const left = useSize('list', 210, 180, 340),
    right = useSize('properties', 300, 248, 384),
    base = useSize(
      window.innerHeight < 740 ? 'previewShort' : 'preview',
      window.innerHeight < 740 ? 176 : 248,
      128,
      456,
    )
  const [compact, setCompact] = useState(() => window.innerWidth < 1024)
  const [hidden, setHidden] = useState(false)
  const [drawer, setDrawer] = useState<'list' | 'inspector' | null>(null)
  const id = useId()
  const showList = useRef<HTMLButtonElement>(null)
  const hideList = useRef<HTMLButtonElement>(null)
  const showInspector = useRef<HTMLButtonElement>(null)
  const hideInspector = useRef<HTMLButtonElement>(null)
  const inspectorRoot = useRef<HTMLElement>(null)
  const returnFocus = useRef<HTMLElement | null>(null)
  const pending = useRef<HTMLElement | null>(null)
  useEffect(() => {
    const resize = () => {
      const next = window.innerWidth < 1024
      if (next !== compact) {
        setCompact(next)
        setDrawer(null)
      }
    }
    window.addEventListener('resize', resize)
    return () => window.removeEventListener('resize', resize)
  }, [compact])
  const list = !!sidebar && (compact ? drawer === 'list' : !hidden)
  const body = useRef<HTMLDivElement>(null)
  const [available, measure] = useState(0)
  // Measure outside the inspector so opening it cannot change the breakpoint.
  useLayoutEffect(() => {
    const el = body.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(([entry]) => measure(entry.contentRect.width))
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  const overlay = compact || (available > 0 && available - right.value < 660)
  const propsOpen = !!inspector && (!overlay || drawer === 'inspector')
  useLayoutEffect(() => {
    if (!overlay) setDrawer(null)
  }, [overlay])
  useImperativeHandle(
    inspectorRef,
    () => ({
      revealCanvas() {
        if (!overlay) return false
        if (drawer) {
          pending.current = drawer === 'list' ? showList.current : showInspector.current
          returnFocus.current = null
          setDrawer(null)
        }
        return true
      },
      focus(target) {
        if (!inspectorRoot.current?.contains(target)) return
        if (propsOpen) {
          focusControl(target)
          return
        }
        const active = document.activeElement
        returnFocus.current = active instanceof HTMLElement && active !== document.body ? active : null
        pending.current = target
        setDrawer('inspector')
      },
    }),
    [propsOpen, overlay, drawer],
  )
  function toggle(side: 'list' | 'inspector', open: boolean) {
    pending.current = (
      side === 'list' ? (open ? hideList : showList) : open ? hideInspector : showInspector
    ).current
    if (side === 'inspector' && !open && returnFocus.current?.isConnected)
      pending.current = returnFocus.current
    returnFocus.current = null
    if (compact || side === 'inspector') setDrawer(open ? side : null)
    else setHidden(!open)
  }
  useLayoutEffect(() => {
    const target = pending.current
    pending.current = null
    if (target?.isConnected) focusControl(target)
  }, [list, propsOpen])
  return (
    <div
      className={'rr-panel ' + className}
      onKeyDown={(e) => {
        if (
          e.key !== 'Escape' ||
          e.defaultPrevented ||
          e.nativeEvent.isComposing ||
          !overlay ||
          !drawer ||
          (e.target instanceof Element && e.target.closest('dialog[open]'))
        )
          return
        e.preventDefault()
        toggle(drawer, false)
      }}
      style={
        {
          '--rr-left': left.value + 'px',
          '--rr-right': right.value + 'px',
          '--rr-base': base.value + 'px',
        } as CSSProperties
      }
    >
      {!!sidebar && (
        <aside hidden={!list} id={id + '-list'} aria-label="资源列表" className="rr-sidebar">
          <IconButton
            ref={hideList}
            label="收起资源列表"
            className="rr-hide"
            onClick={() => toggle('list', false)}
          >
            <ChevronsLeft />
          </IconButton>
          {sidebar}
          <Grip axis="left" {...left} />
        </aside>
      )}
      <div className="rr-body" ref={body} inert={compact && list}>
        {(toolbar || sidebar || (overlay && inspector)) && (
          <div className="rr-bar">
            {!!sidebar && (
              <IconButton
                ref={showList}
                hidden={list}
                aria-controls={id + '-list'}
                aria-expanded={list}
                label="展开资源列表"
                onClick={() => toggle('list', true)}
              >
                <PanelLeftOpen />
              </IconButton>
            )}
            {overlay && !!inspector && (
              <Button
                ref={showInspector}
                aria-controls={id + '-inspector'}
                aria-expanded={propsOpen}
                onClick={() => toggle('inspector', !propsOpen)}
              >
                <PanelRightOpen />
                检查器
              </Button>
            )}
            {toolbar}
          </div>
        )}
        <div className="rr-stage" data-overlay={overlay}>
          <div className="rr-main" inert={overlay && propsOpen}>
            {children}
          </div>
          {!!inspector && (
            <aside
              ref={inspectorRoot}
              className="rr-inspector"
              hidden={!propsOpen}
              id={id + '-inspector'}
              aria-label="属性检查器"
              onInvalidCapture={(e) => {
                // Keep the form mounted when collapsed. reportValidity() must
                // still guard submissions from the toolbar on a narrow screen.
                if (propsOpen) return
                e.preventDefault()
                if (!pending.current && e.target instanceof HTMLElement) pending.current = e.target
                setDrawer('inspector')
              }}
            >
              {!overlay && <Grip axis="right" {...right} />}
              {overlay && (
                <div className="row rr-inspector-head">
                  <strong>检查器</strong>
                  <span className="spacer" />
                  <IconButton ref={hideInspector} label="收起属性" onClick={() => toggle('inspector', false)}>
                    <X />
                  </IconButton>
                </div>
              )}
              {inspector}
            </aside>
          )}
        </div>
        {!!bottom && (
          <div className="rr-bottom">
            <Grip axis="bottom" {...base} />
            <div>{bottom}</div>
          </div>
        )}
      </div>
    </div>
  )
}

import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowRight, ShieldCheck, TriangleAlert } from 'lucide-react'

type Request = {
  title: string
  message: string
  label: string
  identity?: string
  danger?: boolean
  details?: [string, string][]
}

type Pending = Request & { finish: (ok: boolean) => void }
const Confirmation = createContext<(request: Request) => Promise<boolean>>(async () => false)

/** 与服务端的版本检查配合，用户看到的版本和提交的版本保持一致。 */
export function useConfirmation() {
  return useContext(Confirmation)
}

/** 由浏览器负责焦点约束、Esc 和关闭后的焦点恢复。 */
function Prompt({ request }: { request: Pending }) {
  const element = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    element.current?.showModal()
  }, [])
  const Icon = request.danger ? TriangleAlert : ShieldCheck
  return (
    <dialog
      ref={element}
      aria-labelledby="prompt-title"
      aria-describedby="prompt-copy"
      className={'prompt' + (request.danger ? ' risk' : '')}
      onCancel={() => request.finish(false)}
    >
      <Icon size={26} strokeWidth={1.6} />
      <h2 id="prompt-title">{request.title}</h2>
      <p id="prompt-copy">{request.message}</p>
      {request.identity && <code>{request.identity}</code>}
      {request.details && (
        <dl>
          {request.details.map(([key, value]) => (
            <div key={key}>
              <dt>{key}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      <div className="actions">
        <button
          onClick={() => {
            element.current?.close()
            request.finish(false)
          }}
        >
          取消
        </button>
        <button
          className="primary"
          onClick={() => {
            element.current?.close()
            request.finish(true)
          }}
        >
          {request.label}
          <ArrowRight size={15} />
        </button>
      </div>
    </dialog>
  )
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [pending, set] = useState<Pending>()
  function open(request: Request) {
    return new Promise<boolean>((resolve) =>
      set({
        ...request,
        finish: (ok) => {
          set(undefined)
          resolve(ok)
        },
      }),
    )
  }
  return (
    <Confirmation.Provider value={open}>
      {children}
      {pending && <Prompt request={pending} />}
    </Confirmation.Provider>
  )
}

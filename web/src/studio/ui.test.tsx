import { useRef, useState } from 'react'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { Button, Field, IconButton, Modal, Panel } from './ui'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function resize(width: number) {
  act(() => {
    vi.stubGlobal('innerWidth', width)
    window.dispatchEvent(new Event('resize'))
  })
}

it('按钮默认不提交，繁忙状态保留可读名称并阻止第二次操作', async () => {
  const submit = vi.fn()
  const onClick = vi.fn()
  render(
    <form onSubmit={submit}>
      <Button>预览</Button>
      <IconButton label="刷新" busy onClick={onClick}>
        ↻
      </IconButton>
    </form>,
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: '预览' }))
  const button = screen.getByRole('button', { name: '刷新', busy: true })
  await user.click(button)
  expect(submit).not.toHaveBeenCalled()
  expect(onClick).not.toHaveBeenCalled()
})

it('打开对话框聚焦搜索框，切换内容及取消后恢复原触发器', async () => {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function () {
    this.open = false
  }
  function Workspace() {
    const [name, show] = useState('')
    return (
      <>
        <Button onClick={() => show('打开视图')}>搜索工作区</Button>
        {name && (
          <Modal title={name} close={() => show('')}>
            {name === '打开视图' ? (
              <>
                <input placeholder="搜索页面" />
                <Button onClick={() => show('取消计划')}>计划</Button>
              </>
            ) : (
              <Button danger>确认取消</Button>
            )}
          </Modal>
        )}
      </>
    )
  }
  const user = userEvent.setup()
  render(<Workspace />)
  const open = screen.getByRole('button', { name: '搜索工作区' })
  await user.click(open)
  expect(document.activeElement).toBe(screen.getByRole('textbox'))
  await user.click(screen.getByRole('button', { name: '计划' }))
  expect(document.activeElement).toBe(screen.getByRole('button', { name: '关闭' }))
  fireEvent(screen.getByRole('dialog', { name: '取消计划' }), new Event('cancel', { cancelable: true }))
  expect(document.activeElement).toBe(open)
})

it('侧栏支持键盘调整宽度、复位与焦点往返', async () => {
  resize(1132)
  const user = userEvent.setup()
  render(<Panel sidebar={<h2>素材</h2>} inspector={<h2>算法</h2>} />)
  const grip = screen.getByRole('separator', { name: '资源列表宽度' })
  grip.focus()
  await user.keyboard('{End}')
  expect(grip.getAttribute('aria-valuenow')).toBe('340')
  await user.keyboard('{ArrowLeft}')
  expect(grip.getAttribute('aria-valuenow')).toBe('332')
  await user.keyboard('{Enter}')
  expect(grip.getAttribute('aria-valuenow')).toBe('210')
  await user.click(screen.getByRole('button', { name: '收起资源列表' }))
  expect(document.activeElement).toBe(screen.getByRole('button', { name: '展开资源列表' }))
  await user.keyboard('{Enter}')
  expect(document.activeElement).toBe(screen.getByRole('button', { name: '收起资源列表' }))
})

it('窄屏默认露出画布，两个面板互斥，Esc 收起并恢复焦点，宽屏恢复并列', async () => {
  resize(1132)
  const user = userEvent.setup()
  render(
    <Panel sidebar={<h2>算法</h2>} inspector={<h2>参数</h2>} toolbar={<Button primary>Spark 预检</Button>}>
      训练依赖
    </Panel>,
  )
  expect(screen.getAllByRole('complementary')).toHaveLength(2)
  resize(390)
  expect(screen.queryByRole('complementary')).toBeNull()
  const controls = screen.getByRole('button', { name: '检查器' })
  await user.click(controls)
  expect(controls.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getAllByRole('complementary')).toHaveLength(1)
  expect(document.activeElement).toBe(screen.getByRole('button', { name: '收起属性' }))
  await user.keyboard('{Escape}')
  expect(document.activeElement).toBe(controls)
  const list = screen.getByRole('button', { name: '展开资源列表' })
  await user.click(controls)
  await user.click(list)
  expect(screen.getAllByRole('complementary')).toHaveLength(1)
  expect(screen.getByRole('complementary', { name: '资源列表' })).toBeTruthy()
  await user.keyboard('{Escape}')
  expect(document.activeElement).toBe(list)
  resize(1132)
  expect(screen.getAllByRole('complementary')).toHaveLength(2)
})

it('收起检查器仍校验表单并聚焦首个错误，修正输入后恢复提交', async () => {
  resize(390)
  const submit = vi.fn()
  function Training() {
    const ref = useRef<HTMLFormElement>(null)
    const [limit, setLimit] = useState(20)
    return (
      <Panel
        toolbar={
          <Button
            primary
            onClick={() => {
              if (ref.current?.reportValidity()) submit()
            }}
          >
            Spark 预检
          </Button>
        }
        inspector={
          <form ref={ref}>
            <details>
              <summary>优化参数</summary>
              <Field label="返回数量" hint="每个用户的推荐项数">
                <input type="number" min={1} max={limit} required defaultValue={21} />
              </Field>
            </details>
            <Field label="版本名">
              <input required />
            </Field>
            <Button onClick={() => setLimit(30)}>增加上限</Button>
          </form>
        }
      />
    )
  }
  const user = userEvent.setup()
  render(<Training />)
  const plan = screen.getByRole('button', { name: 'Spark 预检' })
  expect(screen.queryByRole('spinbutton')).toBeNull()
  await user.click(plan)
  expect(submit).not.toHaveBeenCalled()
  const inspector = screen.getByRole('complementary', { name: '属性检查器' })
  const number = within(inspector).getByRole('spinbutton', {
    name: '返回数量',
    description: '每个用户的推荐项数 最大值为 20。',
  })
  expect(document.activeElement).toBe(number)
  expect(number.closest('details')?.open).toBe(true)
  expect(number.getAttribute('aria-invalid')).toBe('true')
  await user.click(screen.getByRole('button', { name: '增加上限' }))
  expect(number.hasAttribute('aria-invalid')).toBe(false)
  const name = screen.getByRole('textbox', { name: '版本名' })
  await user.type(name, 'movie')
  expect(screen.queryByText('请填写此项。')).toBeNull()
  await user.keyboard('{Escape}')
  await user.click(plan)
  expect(submit).toHaveBeenCalledTimes(1)
})

it('窗口保持宽屏时根据剩余空间切换检查器，画布至少保留 660px', async () => {
  resize(1280)
  let measure: (width: number) => void
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: (entries: { contentRect: { width: number } }[]) => void) {
        measure = (width) => callback([{ contentRect: { width } }])
      }
      observe() {}
      disconnect() {}
    },
  )
  const user = userEvent.setup()
  render(
    <Panel sidebar="算法" inspector="属性">
      画布
    </Panel>,
  )
  act(() => measure(959))
  const button = screen.getByRole('button', { name: '检查器' })
  expect(screen.getAllByRole('complementary')).toHaveLength(1)
  await user.click(button)
  expect(screen.getAllByRole('complementary')).toHaveLength(2)
  await user.keyboard('{Escape}')
  expect(document.activeElement).toBe(button)
  act(() => measure(960))
  expect(screen.getAllByRole('complementary')).toHaveLength(2)
  expect(screen.queryByRole('button', { name: '检查器' })).toBeNull()
})

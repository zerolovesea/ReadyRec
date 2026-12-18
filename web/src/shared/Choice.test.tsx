import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Field, Modal } from '../studio/ui'
import { Choice } from './Choice'
import { chooseOption, optionValues } from './choice.test-utils'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('键盘打开、选择及提交分组中的数值，进入列表时仍可继续填写', async () => {
  // jsdom lacks PointerEvent, used for keyboard activation by Base UI.
  if (!window.PointerEvent) vi.stubGlobal('PointerEvent', MouseEvent)
  const user = userEvent.setup()
  const submit = vi.fn()
  render(
    <form
      onSubmit={(event) => {
        event.preventDefault()
        submit(new FormData(event.currentTarget).get('size'))
      }}
    >
      <Field label="输入规模" hint="按行数">
        <Choice name="size" required defaultValue="">
          <option value="" disabled>
            请选择
          </option>
          <optgroup label="公开回放">
            <option value={100000}>10 万行</option>
            <option value={1800000}>180 万行</option>
          </optgroup>
        </Choice>
      </Field>
      <button>应用</button>
    </form>,
  )
  const trigger = screen.getByRole('combobox', { name: '输入规模', description: '按行数' })
  await user.tab()
  expect(document.activeElement).toBe(trigger)
  await user.keyboard('{Enter}')
  expect(await screen.findByRole('group', { name: '公开回放' })).toBeTruthy()
  expect(screen.queryByText('请选择一项。')).toBeNull()
  await user.keyboard('{End}{Enter}')
  await waitFor(() => expect(trigger.textContent).toContain('180 万行'))
  await user.click(screen.getByRole('button', { name: '应用' }))
  expect(submit).toHaveBeenCalledWith('1800000')
})

it('必填项拦截空选项，选择后清除错误且不接受不可用的选项', async () => {
  const user = userEvent.setup()
  const submit = vi.fn()
  render(
    <form
      onSubmit={(event) => {
        event.preventDefault()
        submit()
      }}
    >
      <Field label="算法">
        <Choice required defaultValue="">
          <option value="">请选择</option>
          <option disabled>GPU</option>
          <option>CPU</option>
        </Choice>
      </Field>
      <button>保存</button>
    </form>,
  )
  const trigger = screen.getByLabelText('算法')
  await user.click(screen.getByText('保存'))
  expect(submit).not.toHaveBeenCalled()
  expect(screen.getByText('请选择一项。')).toBeTruthy()
  expect(trigger.getAttribute('aria-invalid')).toBe('true')
  await user.click(trigger)
  await user.click(await screen.findByRole('option', { name: 'GPU' }))
  expect(trigger.textContent).toBe('请选择')
  await user.click(screen.getByRole('option', { name: 'CPU' }))
  expect(trigger.hasAttribute('aria-invalid')).toBe(false)
  expect(screen.queryByText('请选择一项。')).toBeNull()
  await user.click(screen.getByText('保存'))
  expect(submit).toHaveBeenCalledTimes(1)
})

it('Esc 仅关闭当前选择器并将焦点还给触发按钮，下一次 Esc 才返回上层', async () => {
  const user = userEvent.setup()
  const close = vi.fn()
  render(
    <Modal title="训练参数" close={close}>
      <Choice aria-label="优化器" defaultValue="Adam">
        <option>Adam</option>
        <option>SGD</option>
      </Choice>
    </Modal>,
  )
  const trigger = screen.getByLabelText('优化器')
  await user.tab()
  expect(document.activeElement).toBe(trigger)
  await user.keyboard('{Enter}')
  await screen.findByRole('listbox')
  expect(trigger.getAttribute('aria-expanded')).toBe('true')
  expect(close).not.toHaveBeenCalled()
  await user.keyboard('{End}')
  expect(trigger.getAttribute('aria-expanded')).toBe('true')
  expect(close).not.toHaveBeenCalled()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(document.activeElement).toBe(trigger))
  expect(trigger.textContent).toBe('Adam')
  expect(close).not.toHaveBeenCalled()
  await user.keyboard('{Escape}')
  expect(close).toHaveBeenCalledTimes(1)
})

it('选项随模型切换后保持调用方指定的引擎，不写回旧值', async () => {
  const user = userEvent.setup()
  const change = vi.fn()
  const engines = (value: string, items: string[]) => (
    <Choice aria-label="引擎" value={value} onValueChange={change}>
      {items.map((item) => (
        <option key={item}>{item}</option>
      ))}
    </Choice>
  )
  const { rerender } = render(engines('CPU', ['CPU', 'Spark']))
  const trigger = screen.getByLabelText('引擎')
  expect(await optionValues(user, trigger)).toEqual(['CPU', 'Spark'])
  rerender(engines('GPU', ['GPU']))
  rerender(engines('Spark', ['CPU', 'Spark']))
  expect(trigger.textContent).toBe('Spark')
  expect(change).not.toHaveBeenCalled()
  await chooseOption(user, trigger, 'CPU')
  expect(change).toHaveBeenCalledWith('CPU')
})

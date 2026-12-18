import { screen, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'

export async function chooseOption(user: UserEvent, trigger: HTMLElement, value: string) {
  await user.click(trigger)
  const list = within(await screen.findByRole('listbox'))
  const item = (await list.findAllByRole('option')).find((item) => item.dataset.value === value)
  if (!item || item.hasAttribute('data-disabled')) throw Error('Unavailable option: ' + value)
  await user.click(item)
}

export async function optionValues(user: UserEvent, trigger: HTMLElement) {
  await user.click(trigger)
  const list = within(await screen.findByRole('listbox'))
  const values = (await list.findAllByRole('option')).map((item) => item.dataset.value)
  await user.keyboard('{Escape}')
  return values
}

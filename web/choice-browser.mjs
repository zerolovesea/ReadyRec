// Match the submitted value even when the option text includes a human label.
export async function chooseOption(page, name, value) {
  const trigger = page.getByRole('combobox', { name, exact: true })
  await trigger.click()
  const list = page.getByRole('listbox')
  await list.locator('[role="option"][data-value=' + JSON.stringify(value) + ']').click()
  await list.waitFor({ state: 'hidden' })
}

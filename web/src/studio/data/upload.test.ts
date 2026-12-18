// @vitest-environment node
import { describe, expect, it, vi } from 'vitest'
import { prepareUpload } from './upload'
import type { API } from '../ui'

const options = { table: 'users', key: 'id', mode: 'merge', parent_id: 'snap_one', delimiter: '' }
const independent = { ...options, key: '', mode: 'replace', independent: true }
const upload_id = 'upload_' + 'a'.repeat(64)

describe('file uploads', () => {
  it('requests checksummed parts and resumes only server-reported gaps', async () => {
    const api = vi
      .fn()
      .mockResolvedValueOnce({ upload_id, missing: [1] })
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce({ plan_id: 'sealed' })
    const file = new File([new Uint8Array(1 << 20), 'tail'], 'users.CSV')
    const plan = await prepareUpload(api as API, file, options, vi.fn())
    expect(api).toHaveBeenCalledTimes(3)
    const declaration = api.mock.calls[0][1]
    expect(declaration).toMatchObject({ ...options, extension: '.csv', length: file.size })
    expect(declaration).not.toHaveProperty('independent')
    expect(declaration.sha256).toMatch(/^[a-f0-9]{64}$/)
    expect(declaration.parts).toHaveLength(2)
    expect(api.mock.calls[1]).toEqual(['/uploads/' + upload_id + '/parts/1', expect.any(FormData), 'PUT'])
    expect(await api.mock.calls[1][1].get('part').text()).toBe('tail')
    expect(api.mock.calls[2]).toEqual(['/uploads/' + upload_id + '/complete', {}])
    expect(plan).toMatchObject({ plan_id: 'sealed' })
  })

  it('keeps independent as a boolean in the initial and resumed JSON declarations only', async () => {
    const file = new File([new Uint8Array(1 << 20), 'tail'], 'users.csv')
    const api = vi
      .fn()
      .mockResolvedValueOnce({ upload_id, missing: [0, 1] })
      .mockResolvedValueOnce({})
      .mockRejectedValueOnce(new Error('interrupted'))
      .mockResolvedValueOnce({ upload_id, missing: [1] })
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce({ plan_id: 'sealed' })
    await expect(prepareUpload(api as API, file, independent, vi.fn())).rejects.toThrow('interrupted')
    await expect(prepareUpload(api as API, file, independent, vi.fn())).resolves.toEqual({
      plan_id: 'sealed',
    })
    const [path, declaration] = api.mock.calls[0]
    expect(path).toBe('/uploads')
    expect(declaration).toMatchObject({ ...independent, extension: '.csv', length: file.size })
    expect(api.mock.calls[3]).toEqual([path, declaration])
    expect(api.mock.calls[4][0]).toBe('/uploads/' + upload_id + '/parts/1')
    expect([...api.mock.calls[4][1].keys()]).toEqual(['part'])
    expect(api).toHaveBeenLastCalledWith('/uploads/' + upload_id + '/complete', {})
  })
  it('rejects invalid part numbers without sending data', async () => {
    const api = vi.fn().mockResolvedValueOnce({ upload_id, missing: [-1] })
    const file = new File([new Uint8Array(2 << 20)], 'users.csv')
    await expect(prepareUpload(api as API, file, options, vi.fn())).rejects.toThrow('分片清单无效')
    expect(api).toHaveBeenCalledTimes(1)
  })
})

it('binds sheet authorization to the verified workbook, including chunk retries', async () => {
  const file = new File([new Uint8Array(2 << 20)], 'scores.xlsx')
  const sum = await crypto.subtle.digest('SHA-256', await file.arrayBuffer())
  const sha256 = Buffer.from(sum).toString('hex')
  const api = vi
    .fn()
    .mockResolvedValueOnce({ upload_id, missing: [] })
    .mockResolvedValueOnce({ sheet: '二期', original: sha256 })
  await prepareUpload(api as API, file, options, vi.fn(), { sheet: '二期', sha256 })
  expect(api).toHaveBeenLastCalledWith('/uploads/' + upload_id + '/complete', { sheet: '二期' })
  const changed = new File(['different'], 'scores.xlsx')
  await expect(
    prepareUpload(api as API, changed, options, vi.fn(), { sheet: '二期', sha256 }),
  ).rejects.toThrow('文件已变化')
  expect(api).toHaveBeenCalledTimes(2)
})

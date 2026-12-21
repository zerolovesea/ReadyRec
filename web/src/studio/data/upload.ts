import type { API } from '../ui'
import type { UpdatePlan, UploadDeclaration, WorkbookChoice } from './types'

const partSize = 1 << 20
type FileOptions = {
  independent?: boolean
  table: string
  key: string
  second_key?: string
  mode: string
  parent_id: string
  delimiter: string
}
type UploadResponse = UpdatePlan | WorkbookChoice

async function checksum(content: Blob) {
  const digest = await crypto.subtle.digest('SHA-256', await content.arrayBuffer())
  return Array.from(new Uint8Array(digest), (v) => v.toString(16).padStart(2, '0')).join('')
}

// Reselecting identical bytes on the same parent snapshot requests only the
// missing parts. No file contents or source values go into browser storage.
export async function prepareUpload(
  api: API,
  file: File,
  options: FileOptions,
  progress: (msg: string) => void,
  selected?: { sheet: string; sha256: string },
) {
  if (!file.size || file.size > 10 * partSize) throw Error('请上传非空且不超过 10 MiB 的文件')
  const sha256 = crypto.subtle ? await checksum(file) : undefined
  if (selected && selected.sha256 !== sha256) throw Error('文件已变化，请重新选择工作簿')
  function verified(result: UploadResponse) {
    if ('sheets' in result) {
      if (
        result.sha256 !== sha256 ||
        !Array.isArray(result.sheets) ||
        !result.sheets.length ||
        result.sheets.some((name) => typeof name !== 'string' || !name)
      )
        throw Error('工作表清单与文件不符，请重新选择')
    } else if (selected && (result.sheet !== selected.sheet || result.original !== sha256)) {
      throw Error('工作表或文件与确认内容不符，请重新选择')
    }
    return result
  }
  if (file.size <= partSize) {
    const body = new FormData()
    for (const [k, v] of Object.entries(options)) body.set(k, String(v))
    if (sha256) body.set('sha256', sha256)
    if (selected) body.set('sheet', selected.sheet)
    body.set('file', file)
    return verified(await api<UploadResponse>('/uploads', body))
  }
  if (!crypto.subtle) throw Error('分片校验需要安全的浏览器环境，请从本机启动器重新打开')
  progress('校验文件…')
  const slices = Array.from({ length: Math.ceil(file.size / partSize) }, (_, i) =>
    file.slice(i * partSize, (i + 1) * partSize),
  )
  const parts = await Promise.all(slices.map(checksum))
  const decl = await api<UploadDeclaration>('/uploads', {
    ...options,
    length: file.size,
    extension: file.name.slice(file.name.lastIndexOf('.')).toLowerCase(),
    sha256,
    parts,
  })
  if (
    !/^upload_[a-f0-9]{64}$/.test(decl.upload_id) ||
    !Array.isArray(decl.missing) ||
    !decl.missing.every((k) => Number.isInteger(k) && k >= 0 && k < slices.length)
  )
    throw Error('分片清单无效')
  const root = '/uploads/' + decl.upload_id
  let received = slices.length - decl.missing.length
  for (const n of decl.missing) {
    progress('已校验 ' + received + ' / ' + slices.length + ' 片')
    const body = new FormData()
    body.set('part', slices[n], 'part')
    await api(root + '/parts/' + n, body, 'PUT')
    received++
  }
  progress('核对整份文件…')
  return verified(await api<UploadResponse>(root + '/complete', selected ? { sheet: selected.sheet } : {}))
}

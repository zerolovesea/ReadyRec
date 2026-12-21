import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { chooseOption } from '../../shared/choice.test-utils'
import type { API } from '../ui'
import { Connect } from './source'
import type { Snapshot } from './types'

afterEach(cleanup)

function setup(initial: string, current?: Snapshot) {
  const probe = { columns: ['viewer_id', 'score', 'private'], proof: 'signature', expires: 123 }
  const request = vi.fn(async (path: string, data?: unknown) => {
    if (path === '/connections' && !data) return { items: [] }
    if (path === '/connections/test') return probe
    if (path === '/connections/read')
      return {
        table: 'ratings',
        original: '0123',
        plan_id: 'one',
        digest: 'fixture',
        delta: { inserted: 2, changed: 0, removed: 0, kept: 0 },
      }
    if (path === '/snapshots') return { id: 'new', name: 'ratings' }
    throw Error('unexpected route ' + path)
  })
  const go = vi.fn()
  render(
    <Connect
      project="p"
      id={initial}
      initial={initial}
      current={current}
      notice={vi.fn()}
      go={go}
      api={request as API}
    />,
  )
  function body(path: string) {
    const data = request.mock.calls.find(([p]) => p === path)?.[1]
    expect(data).toBeInstanceOf(FormData)
    return JSON.parse(String((data as FormData).get('input')))
  }
  return { request, go, body, probe }
}

const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })
const input = (name: string) => screen.getByLabelText<HTMLInputElement>(name)
function change(name: string, value: string) {
  fireEvent.change(input(name), { target: { value } })
}
function fillDatabase() {
  change('数据库名', 'demo')
  change('表或视图', 'ratings')
  change('数据库账号', 'demo_reader')
  change('数据库密码', ' fake:secret ')
}
const alias = () => screen.getByRole<HTMLInputElement>('textbox', { name: /SSH 别名/ })

it('PostgreSQL 入口直接使用 5432 和 public，独立测试只读表结构', async () => {
  const { body, request } = setup('postgres')
  expect(button('PostgreSQL').getAttribute('aria-pressed')).toBe('true')
  expect(input('端口').value).toBe('5432')
  expect(input('模式').value).toBe('public')
  fillDatabase()
  fireEvent.click(button('测试连接'))
  await screen.findByRole('button', { name: '读取并核对数据' })
  expect(body('/connections/test').connection).toMatchObject({
    driver: 'postgres',
    port: 5432,
    schema: 'public',
  })
  expect(request).toHaveBeenCalledTimes(1)
})

it('DuckDB 仅传本机文件别名、模式与关系，授权后仅读取勾选的字段', async () => {
  const { body, probe } = setup('duckdb')
  expect(input('模式').value).toBe('main')
  expect(screen.queryByLabelText('主机地址')).toBeNull()
  expect(screen.queryByLabelText('数据库密码')).toBeNull()
  fireEvent.change(screen.getByRole('textbox', { name: /数据库名/ }), { target: { value: 'demo' } })
  change('表或视图', 'ratings')
  fireEvent.click(button('测试连接'))
  const read = await screen.findByRole('button', { name: '读取并核对数据' })
  const { connection } = body('/connections/test')
  expect(connection).toMatchObject({
    driver: 'duckdb',
    database: 'demo',
    schema: 'main',
    relation: 'ratings',
  })
  for (const field of ['host', 'port', 'username', 'password']) expect(connection).not.toHaveProperty(field)
  fireEvent.click(input('private'))
  fireEvent.click(input('允许读取所选字段并在本机项目中保存副本'))
  fireEvent.click(read)
  await screen.findByRole('button', { name: '确认导入' })
  expect(body('/connections/read')).toMatchObject({
    connection,
    probe,
    columns: ['viewer_id', 'score'],
    authorized: true,
  })
})

it('Flink 使用 SQL Gateway 的 Catalog 和数据库，允许未启用 Basic 认证的网关', async () => {
  const { body } = setup('flink')
  expect(input('Catalog').value).toBe('default_catalog')
  expect(input('数据库名').value).toBe('default_database')
  expect(screen.queryByRole('button', { name: '经 SSH 服务器' })).toBeNull()
  change('表或视图', 'ratings')
  fireEvent.click(button('测试连接'))
  await screen.findByRole('button', { name: '读取并核对数据' })
  expect(body('/connections/test').connection).toMatchObject({
    driver: 'flink',
    port: 8083,
    schema: 'default_catalog',
    database: 'default_database',
    username: '',
    password: '',
  })
})

it('ClickHouse 采用 HTTP 端口，远端切换为 HTTPS 并要求密码', async () => {
  const { body } = setup('clickhouse')
  expect(input('端口').value).toBe('8123')
  expect(input('数据库名').value).toBe('default')
  expect(input('数据库账号').value).toBe('default')
  expect(input('数据库密码').required).toBe(false)
  change('主机地址', 'db.example.test')
  expect(input('端口').value).toBe('8443')
  expect(input('数据库密码').required).toBe(true)
  fillDatabase()
  fireEvent.click(button('测试连接'))
  await screen.findByRole('button', { name: '读取并核对数据' })
  expect(body('/connections/test').connection).toMatchObject({
    driver: 'clickhouse',
    port: 8443,
    database: 'demo',
    tls: true,
    ssh: '',
  })
})

it('新接入默认只显示入口，测试后需明确授权所选列，最后仅凭计划确认快照', async () => {
  const { request, go, body, probe } = setup('connect')
  expect(screen.queryByRole('button', { name: '载入 MovieLens' })).toBeNull()
  expect(screen.queryByLabelText('数据库密码')).toBeNull()
  expect(request.mock.calls.map(([path]) => path)).toEqual(['/connections'])
  fireEvent.click(button('数据库'))
  expect(input('主机地址').value).toBe('127.0.0.1')
  expect(input('端口').value).toBe('3306')
  expect(button('直接连接').getAttribute('aria-pressed')).toBe('true')
  fillDatabase()
  fireEvent.click(button('测试连接'))
  const read = await screen.findByRole<HTMLButtonElement>('button', { name: '读取并核对数据' })
  expect(read.disabled).toBe(true)
  const { connection } = body('/connections/test')
  expect(connection).toMatchObject({
    driver: 'mysql',
    username: 'demo_reader',
    password: ' fake:secret ',
    port: 3306,
    tls: false,
    ssh: '',
  })
  expect(request.mock.calls.some(([path]) => path === '/connections/read')).toBe(false)
  fireEvent.click(input('private'))
  fireEvent.click(input('允许读取所选字段并在本机项目中保存副本'))
  fireEvent.click(read)
  const confirm = await screen.findByRole('button', { name: '确认导入' })
  expect(body('/connections/read')).toEqual({
    connection,
    probe,
    columns: ['viewer_id', 'score'],
    table: 'ratings',
    parent_id: '',
    authorized: true,
  })
  expect(screen.queryByLabelText('数据库密码')).toBeNull()
  expect(go).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'new'))
  expect(request).toHaveBeenCalledWith('/snapshots', { plan_id: 'one', digest: 'fixture' })
})

it('云托管支持切换提供商和引擎，验证 TLS，切换来源时清除旧密码', async () => {
  setup('cloud')
  const user = userEvent.setup()
  await chooseOption(user, screen.getByRole('combobox', { name: '云服务商' }), 'aliyun')
  await chooseOption(user, screen.getByRole('combobox', { name: '数据库引擎' }), 'postgres')
  expect(input('端口').value).toBe('5432')
  expect(input('模式').value).toBe('public')
  expect(input('TLS 证书校验').checked).toBe(true)
  expect(input('TLS 证书校验').disabled).toBe(true)
  change('数据库密码', 'fake')
  fireEvent.click(button('数据库'))
  expect(input('数据库密码').value).toBe('')
  expect(input('TLS 证书校验').disabled).toBe(false)
  change('主机地址', 'db.example.test')
  expect(input('TLS 证书校验').disabled).toBe(true)
  expect(input('TLS 证书校验').checked).toBe(true)
})

it.each([
  ['云服务商', 'tencent', 'tencent'],
  ['数据库引擎', 'postgres', 'google'],
])('切换%s时丢弃原连接、密码、SSH 路径和 CA 证书', async (field, value, provider) => {
  const { request, body } = setup('cloud')
  const user = userEvent.setup()
  const certificate = () => screen.getByLabelText<HTMLInputElement>(/^CA 证书/)
  if (field === '云服务商') {
    await chooseOption(user, input('数据库引擎'), 'postgres')
    change('模式', 'old_schema')
  }
  fireEvent.click(button('经 SSH 服务器'))
  fireEvent.change(alias(), { target: { value: 'old-gateway' } })
  change('主机地址', 'old.example.test')
  change('端口', '5900')
  fillDatabase()
  await user.upload(certificate(), new File(['fixture'], 'old.pem'))
  expect(certificate().files?.length).toBe(1)
  await chooseOption(user, input(field), value)
  expect(request).not.toHaveBeenCalled()
  for (const label of ['主机地址', '数据库名', '表或视图', '数据库账号', '数据库密码']) {
    expect(input(label).value).toBe('')
  }
  expect(input('端口').value).toBe('5432')
  expect(input('模式').value).toBe('public')
  expect(input('TLS 证书校验').checked).toBe(true)
  expect(input('TLS 证书校验').disabled).toBe(true)
  expect(certificate().files?.length).toBe(0)
  expect(button('直接连接').getAttribute('aria-pressed')).toBe('true')
  expect(screen.queryByRole('textbox', { name: /SSH 别名/ })).toBeNull()
  change('主机地址', 'new.example.test')
  change('数据库名', 'new_db')
  change('表或视图', 'events')
  change('数据库账号', 'new_reader')
  change('数据库密码', 'new_password')
  fireEvent.click(button('测试连接'))
  await screen.findByRole('button', { name: '读取并核对数据' })
  expect(body('/connections/test').connection).toEqual({
    provider,
    driver: 'postgres',
    host: 'new.example.test',
    port: 5432,
    database: 'new_db',
    relation: 'events',
    schema: 'public',
    username: 'new_reader',
    password: 'new_password',
    tls: true,
    ca: '',
    ssh: '',
  })
})

it('旧 SSH 链接进入 MySQL 转发路径，切换数据库时清空账号、密码和 SSH 别名', async () => {
  const { body } = setup('ssh')
  expect(button('MySQL').getAttribute('aria-pressed')).toBe('true')
  expect(button('经 SSH 服务器').getAttribute('aria-pressed')).toBe('true')
  expect(alias().required).toBe(true)
  fireEvent.change(alias(), { target: { value: 'old-gateway' } })
  fillDatabase()
  fireEvent.click(button('PostgreSQL'))
  expect(input('端口').value).toBe('5432')
  expect(input('模式').value).toBe('public')
  expect(input('数据库账号').value).toBe('')
  expect(input('数据库密码').value).toBe('')
  expect(button('直接连接').getAttribute('aria-pressed')).toBe('true')
  expect(screen.queryByRole('textbox', { name: /SSH 别名/ })).toBeNull()
  fireEvent.click(button('经 SSH 服务器'))
  expect(alias().value).toBe('')
  fireEvent.change(alias(), { target: { value: 'new-gateway' } })
  fireEvent.click(button('直接连接'))
  expect(screen.queryByRole('textbox', { name: /SSH 别名/ })).toBeNull()
  fillDatabase()
  fireEvent.click(button('测试连接'))
  await screen.findByRole('button', { name: '读取并核对数据' })
  expect(body('/connections/test').connection).toMatchObject({ driver: 'postgres', ssh: '' })
})

it('已有快照时经 SSH 独立添加数据库，测试和授权读取使用同一条连接路径', async () => {
  const current = { id: 'snap-a', name: '旧数据', parent_id: '', base: 'events', tables: [], joins: [] }
  const { body, probe, request, go } = setup('postgres', current)
  fillDatabase()
  fireEvent.click(button('经 SSH 服务器'))
  fireEvent.change(alias(), { target: { value: 'team-gateway' } })
  fireEvent.click(button('测试连接'))
  const read = await screen.findByRole('button', { name: '读取并核对数据' })
  const { connection } = body('/connections/test')
  expect(connection).toMatchObject({ driver: 'postgres', port: 5432, ssh: 'team-gateway' })
  fireEvent.click(input('允许读取所选字段并在本机项目中保存副本'))
  fireEvent.click(read)
  const confirm = await screen.findByRole('button', { name: '添加到项目' })
  expect(body('/connections/read')).toEqual({
    connection,
    probe,
    columns: probe.columns,
    table: 'ratings',
    parent_id: current.id,
    independent: true,
    authorized: true,
  })
  expect(go).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'new'))
  expect(request).toHaveBeenLastCalledWith('/snapshots', { plan_id: 'one', digest: 'fixture' })
})

it('离开接入页时忽略尚未返回的快照，避免自动跳转到先前项目', async () => {
  let complete!: () => void
  const pending = new Promise<void>((resolve) => {
    complete = resolve
  })
  const request = vi.fn(async () => {
    await pending
    return { id: 'prior', name: 'prior' }
  })
  const go = vi.fn()
  const notice = vi.fn()
  const { unmount } = render(
    <Connect initial="movies" project="one" id="movies" api={request as API} go={go} notice={notice} />,
  )
  fireEvent.click(button('载入 MovieLens'))
  expect(request).toHaveBeenCalledTimes(1)
  expect(button('数据库').disabled).toBe(true)
  unmount()
  await act(async () => complete())
  expect(go).not.toHaveBeenCalled()
  expect(notice).not.toHaveBeenCalled()
})

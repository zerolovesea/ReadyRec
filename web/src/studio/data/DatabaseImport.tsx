import { useState, type FormEvent } from 'react'
import { databaseEngines } from './engines'
import { ArrowRight, Check, LockKeyhole, Pencil, Plug } from 'lucide-react'
import { Indicator } from '../Motion'
import { markFor } from '../SourceMark'
import { Choice } from '../../shared/Choice'
import { Button, Field, type API } from '../ui'
import type { UpdatePlan } from './types'
import './connections.css'

type Probe = { columns: string[]; expires: number; proof: string }
type Props = {
  api: API
  kind: string
  parent: string
  independent?: boolean
  busy: boolean
  lock: (value: boolean) => void
  onPlan: (plan: UpdatePlan) => void
}

export function DatabaseImport({ api, kind, parent, independent, busy, lock, onPlan }: Props) {
  const cloud = kind === 'cloud'
  const [engine, setEngine] = useState<string>(
    databaseEngines.find(([driver]) => driver === kind)?.[0] ?? 'mysql',
  )
  const [provider, setProvider] = useState('google')
  const [tunnel, setTunnel] = useState(kind === 'ssh')
  const [host, setHost] = useState(cloud ? '' : '127.0.0.1')
  const [tls, setTLS] = useState(false)
  const requiresTLS = cloud || !['127.0.0.1', '::1', 'localhost'].includes(host)
  const secure = requiresTLS || tls
  const [probe, tested] = useState<Probe>()
  const [selected, choose] = useState<string[]>([])
  const [agree, authorize] = useState(false)
  const [relation, setRelation] = useState('')
  const [error, fail] = useState('')
  const name = databaseEngines.find(([driver]) => driver === engine)?.[1]
  const local = engine === 'duckdb'
  const flink = engine === 'flink'
  const clickhouse = engine === 'clickhouse'
  const networkSQL = engine === 'mysql' || engine === 'postgres'
  const defaultPort = flink ? 8083 : clickhouse ? (secure ? 8443 : 8123) : engine === 'mysql' ? 3306 : 5432
  function changeCloudTarget(nextProvider: string, nextEngine: string) {
    if (busy || (nextProvider === provider && nextEngine === engine)) return
    setProvider(nextProvider)
    setEngine(nextEngine)
    setTunnel(false)
    setHost('')
    setRelation('')
    fail('')
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    const form = event.currentTarget
    const fields = new FormData(form)
    const value = (key: string) => String(fields.get(key) ?? '').trim()
    lock(true)
    fail('')
    try {
      const certificate = fields.get('certificate')
      let ca = ''
      if (certificate instanceof File && certificate.size) {
        if (certificate.size > 65536) throw Error('CA 证书不能超过 64 KiB。')
        ca = await certificate.text()
        if (!form.isConnected) return
        if (!ca.includes('BEGIN CERTIFICATE') || ca.includes('PRIVATE KEY'))
          throw Error('仅接受公开 CA 证书。')
      }
      const connection = {
        driver: engine,
        provider: cloud ? provider : '',
        ...(!local && {
          host,
          port: Number(value('port')),
          username: value('username'),
          password: String(fields.get('password') ?? ''),
        }),
        database: value('database'),
        schema: value('schema'),
        relation: relation.trim(),
        tls: secure,
        ca,
        ssh: tunnel ? value('alias') : '',
      }
      // The standard JSON transport retains pending bodies to retry failed
      // requests. FormData keeps the secret out of that retry cache.
      const data = new FormData()
      const request = probe
        ? {
            connection,
            probe,
            columns: probe.columns.filter((c) => selected.includes(c)),
            table: value('local') || connection.relation,
            parent_id: parent,
            ...(independent ? { independent: true } : {}),
            authorized: agree,
          }
        : { connection }
      data.set('input', JSON.stringify(request))
      if (!probe) {
        const result = await api<Probe>('/connections/test', data)
        choose(result.columns.length <= 64 ? result.columns : [])
        authorize(false)
        tested(result)
      } else {
        const plan = await api<UpdatePlan>('/connections/read', data)
        if (!form.isConnected) return
        form.reset()
        onPlan(plan)
      }
    } catch (e) {
      fail((e as Error).message)
    } finally {
      lock(false)
    }
  }
  return (
    <form autoComplete="off" method="post" onSubmit={submit} className="ds-sql-import stack">
      {cloud && !probe && (
        <div className="ds-form-grid">
          <Field label="云服务商">
            <Choice
              disabled={busy}
              renderMark={markFor}
              value={provider}
              onValueChange={(next) => changeCloudTarget(next, engine)}
            >
              <option value="google">Google Cloud SQL</option>
              <option value="tencent">腾讯云数据库</option>
              <option value="aliyun">阿里云 RDS</option>
            </Choice>
          </Field>
          <Field label="数据库引擎">
            <Choice
              disabled={busy}
              renderMark={markFor}
              value={engine}
              onValueChange={(next) => changeCloudTarget(provider, next)}
            >
              <option value="mysql">MySQL</option>
              <option value="postgres">PostgreSQL</option>
            </Choice>
          </Field>
        </div>
      )}
      {/* Keep focus on the selectors while replacing all credentials, including the uploaded CA. */}
      <fieldset
        key={provider + ':' + engine}
        className="ds-source-body stack"
        disabled={busy}
        hidden={!!probe}
      >
        {local && (
          <small>
            从 RR_STUDIO_DUCKDB_DIR 读取 .duckdb 文件。请在工作台所在机器安装 DuckDB CLI，关闭文件写入进程。
          </small>
        )}
        {flink && (
          <small>
            连接 Flink SQL Gateway REST v2，按批模式读取已登记的有界表。若网关使用 HTTP Basic
            认证，请填写账号与密码。
          </small>
        )}
        {clickhouse && <small>使用 ClickHouse HTTP 接口。HTTPS 常用端口为 8443，HTTP 为 8123。</small>}
        {networkSQL && (
          <div className="ds-network-row">
            <div className="rr-methods" role="group" aria-label="连接路径">
              <Indicator value={Number(tunnel)} />
              <Button aria-pressed={!tunnel} onClick={() => setTunnel(false)}>
                直接连接
              </Button>
              <Button aria-pressed={tunnel} onClick={() => setTunnel(true)}>
                经 SSH 服务器
              </Button>
            </div>
            <small key={String(tunnel)}>
              本机 {tunnel ? '→ SSH 转发 ' : ''}→ {name} {cloud && '· 云托管'}
            </small>
          </div>
        )}
        {tunnel && (
          <Field
            label="SSH 别名"
            hint="使用本机 OpenSSH 已配置 HostName 且已核验主机密钥的别名。主机地址从跳板机访问。"
          >
            <input
              name="alias"
              required
              maxLength={63}
              placeholder="例如 team-gateway"
              autoCapitalize="off"
            />
          </Field>
        )}
        <div className="ds-form-grid">
          {!local && (
            <>
              <Field label="主机地址">
                <input
                  required
                  autoCapitalize="off"
                  spellCheck={false}
                  value={host}
                  onChange={(e) => setHost(e.target.value.trim())}
                  placeholder={cloud ? '填写实例连接域名或 IP' : '例如 127.0.0.1'}
                />
              </Field>
              <Field label="端口">
                <input
                  key={defaultPort}
                  type="number"
                  name="port"
                  required
                  min={1}
                  max={65535}
                  defaultValue={defaultPort}
                />
              </Field>
            </>
          )}
          {flink && (
            <Field label="Catalog">
              <input name="schema" required defaultValue="default_catalog" autoCapitalize="off" />
            </Field>
          )}
          <Field label="数据库名" hint={local ? '填写文件名，省略 .duckdb 后缀。' : undefined}>
            <input
              required
              name="database"
              autoCapitalize="off"
              defaultValue={flink ? 'default_database' : clickhouse ? 'default' : ''}
              placeholder="例如 analytics"
            />
          </Field>
          {(engine === 'postgres' || local) && (
            <Field label="模式">
              <input required name="schema" autoCapitalize="off" defaultValue={local ? 'main' : 'public'} />
            </Field>
          )}
          <Field label="表或视图">
            <input
              required
              value={relation}
              autoCapitalize="off"
              placeholder="例如 ratings"
              onChange={(e) => setRelation(e.target.value)}
            />
          </Field>
        </div>
        {!local && (
          <>
            <div className="ds-form-grid">
              <Field label="数据库账号">
                <input
                  required={!flink}
                  defaultValue={clickhouse ? 'default' : ''}
                  name="username"
                  autoComplete="off"
                  spellCheck={false}
                  autoCapitalize="off"
                  placeholder="使用自己的只读账号"
                />
              </Field>
              <Field label="数据库密码">
                <input
                  type="password"
                  required={!flink && (!clickhouse || secure)}
                  name="password"
                  autoComplete="off"
                  maxLength={4096}
                />
              </Field>
            </div>
            <div className="row ds-db-network">
              <label className="row">
                <input
                  type="checkbox"
                  checked={secure}
                  disabled={requiresTLS}
                  onChange={(e) => setTLS(e.target.checked)}
                />
                TLS 证书校验
              </label>
            </div>
            {secure && (
              <Field
                label="CA 证书（可选）"
                hint="默认使用系统信任链。私有 CA 可上传公开 PEM 证书，主机地址须与证书匹配。"
              >
                <input name="certificate" type="file" accept=".crt,.pem,.cer" />
              </Field>
            )}
            <small className="row">
              <LockKeyhole />
              密码仅用于本次连接。测试只读取字段名，确认授权后才读取数据。
            </small>
          </>
        )}
      </fieldset>
      {probe && (
        <div className="stack ds-source-body">
          <div className="row ds-tested">
            <Check size={15} />
            {markFor(engine)}
            <b role="status">{name} 已连接</b>
            <span>{relation}</span>
            <span className="spacer" />
            <Button
              disabled={busy}
              onClick={() => {
                tested(undefined)
                fail('')
              }}
            >
              <Pencil />
              修改连接
            </Button>
          </div>
          <div className="row">
            <b>
              读取字段 · {selected.length} / {probe.columns.length}
            </b>
            <span className="spacer" />
            <Button
              disabled={busy || (!selected.length && probe.columns.length > 64)}
              onClick={() => choose(selected.length ? [] : probe.columns)}
            >
              {selected.length ? '清空' : '全选'}
            </Button>
          </div>
          <div className="ds-projection" role="group" aria-label="读取字段">
            {probe.columns.map((c) => (
              <label className="row" key={c} title={c}>
                <input
                  type="checkbox"
                  checked={selected.includes(c)}
                  disabled={busy || (!selected.includes(c) && selected.length >= 64)}
                  onChange={(e) =>
                    choose(e.target.checked ? [...selected, c] : selected.filter((x) => x !== c))
                  }
                />
                <span>{c}</span>
              </label>
            ))}
          </div>
          <Field
            label="本机表名"
            hint={
              independent
                ? '作为独立来源添加，已有同名表仍可在数据源库中使用。'
                : '核对差异后再确认，已有快照保持不变。'
            }
          >
            <input name="local" disabled={busy} placeholder={relation} />
          </Field>
          <label className="row ds-authorize">
            <input
              type="checkbox"
              disabled={busy}
              checked={agree}
              onChange={(e) => authorize(e.target.checked)}
            />
            允许读取所选字段并在本机项目中保存副本
          </label>
          <small>单次最多 64 列、1 万行、10 MiB，超限会停止。测试结果 10 分钟内有效。</small>
        </div>
      )}
      {error && <p role="alert">{error}</p>}
      <div className="row ds-source-footer">
        <span className="spacer" />
        <Button primary type="submit" busy={busy} disabled={!!probe && (!agree || !selected.length)}>
          {probe ? (
            <>
              读取并核对数据
              <ArrowRight />
            </>
          ) : (
            <>
              <Plug />
              测试连接
            </>
          )}
        </Button>
      </div>
    </form>
  )
}

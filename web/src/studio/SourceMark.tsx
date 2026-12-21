import { Table2, DatabaseZap, HardDrive, Waves } from 'lucide-react'
import { databaseEngines } from './data/engines'
import mysql from './marks/mysql.svg?inline'
import postgres from './marks/postgres.svg?inline'
import google from './marks/google.svg?inline'
import tencent from './marks/tencent.svg?inline'
import aliyun from './marks/aliyun.svg?inline'
import warehouse from './marks/warehouse.svg?inline'
import hive from './marks/hive.svg?inline'
import gcs from './marks/gcs.svg?inline'
import s3 from './marks/s3.svg?inline'
import excel from './marks/excel.svg?inline'
import type { Table } from './data/types'
import './marks.css'

const sources = new Map<string, [string, string]>([
  ['mysql', [mysql, 'MySQL']],
  ['postgres', [postgres, 'PostgreSQL']],
  ['google', [google, 'Google Cloud SQL']],
  ['tencent', [tencent, '腾讯云数据库']],
  ['aliyun', [aliyun, '阿里云 RDS']],
  ['warehouse', [warehouse, 'Google BigQuery']],
  ['hive', [hive, 'Apache Hive']],
  ['excel', [excel, 'Excel']],
  ['oss', [aliyun, '阿里云 OSS']],
  ['cos', [tencent, '腾讯云 COS']],
  ['gcs', [gcs, 'Google Cloud Storage']],
  ['s3', [s3, 'Amazon S3']],
])

const engineIcons = new Map([
  ['clickhouse', DatabaseZap],
  ['duckdb', HardDrive],
  ['flink', Waves],
])

export function markFor(key: string) {
  const Icon = engineIcons.get(key)
  if (Icon) return <Icon aria-hidden="true" className="rr-source-mark" />
  const mark = sources.get(key)
  return (
    mark && (
      <img
        aria-hidden="true"
        draggable={false}
        className="rr-source-mark"
        src={mark[0]}
        alt=""
        title={mark[1]}
      />
    )
  )
}

export function TableMark({ table }: { table: Table }) {
  const key = table.origin || (table.sheet ? 'excel' : table.source)
  const name = sources.get(key)?.[1] ?? databaseEngines.find(([driver]) => driver === key)?.[1]
  return name ? (
    <span className="rr-source-label" role="img" aria-label={name}>
      {markFor(key)}
    </span>
  ) : (
    <Table2 size={15} />
  )
}

const collections: Record<string, string[]> = {
  mysql: ['mysql', 'postgres'],
  cloud: ['google', 'tencent', 'aliyun'],
  connect: ['hive', 'warehouse', 's3'],
  object: ['oss', 'cos', 'gcs', 's3'],
}

export function MarkGroup({ kind, labels = false }: { kind: string; labels?: boolean }) {
  return (
    <span className={'rr-marks' + (labels ? ' labeled' : '')} aria-hidden={!labels}>
      {(collections[kind] ?? [kind]).map((key) => (
        <span key={key}>
          {markFor(key)}
          {labels && sources.get(key)?.[1]}
        </span>
      ))}
    </span>
  )
}

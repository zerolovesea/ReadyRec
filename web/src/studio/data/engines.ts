import type { components } from './contracts'

type Driver = components['schemas']['PersonalConnection']['driver']

/** 新项目、工作台、项目数据源和命令菜单共用同一组数据库入口。 */
export const databaseEngines = [
  ['mysql', 'MySQL', '直连或经 SSH 转发'],
  ['postgres', 'PostgreSQL', '直连或经 SSH 转发'],
  ['clickhouse', 'ClickHouse', 'HTTP 或 HTTPS 只读查询'],
  ['duckdb', 'DuckDB', '读取已配置目录内的数据库'],
  ['flink', 'Flink', 'SQL Gateway · 有界批表'],
] as const satisfies readonly (readonly [Driver, string, string])[]

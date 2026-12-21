import { useState } from 'react'
import { type API, Button, useResource } from '../ui'
import type { Replay, Run } from './types'

type Page = {
  offset: number
  rows: number
  hidden: number
  items: { row: string; subject: string; item?: string; time?: string; score: number }[]
}

const pageSize = 50

function Scores({ api, path, classification }: { api: API; path: string; classification: boolean }) {
  const [offset, setOffset] = useState(0)
  const { data, error, refresh } = useResource<Page>(api, path + '?offset=' + offset)
  if (error)
    return (
      <p role="alert" className="danger">
        {error} <Button onClick={refresh}>重试</Button>
      </p>
    )
  if (!data) return <p role="status">正在核验快照并计算本页结果…</p>
  const items = data.items.some((row) => row.item)
  const time = data.items.some((row) => row.time)
  return (
    <>
      <div className="row">
        <small role="status">
          第 {offset + 1}–{Math.min(offset + pageSize, data.rows)} 行，共 {data.rows.toLocaleString()} 行
          {data.hidden > 0 && '，本页已隐藏 ' + data.hidden + ' 行'}
        </small>
        {data.rows > pageSize && (
          <>
            <span className="spacer" />
            <Button disabled={!offset} onClick={() => setOffset(offset - pageSize)}>
              上一页
            </Button>
            <Button disabled={offset + pageSize >= data.rows} onClick={() => setOffset(offset + pageSize)}>
              下一页
            </Button>
          </>
        )}
      </div>
      {data.items.length > 0 && (
        <div key={offset} className="ev-scroll">
          <table aria-label="逐行预测结果">
            <thead>
              <tr>
                <th>样本号</th>
                <th>主体编号</th>
                {items && <th>物品编号</th>}
                {time && <th>事件时间（UTC）</th>}
                <th>{classification ? '正类概率' : '预测值'}</th>
              </tr>
            </thead>
            <tbody>
              {data.items.map((row) => (
                <tr key={row.row}>
                  <th scope="row">{row.row}</th>
                  <td>{row.subject}</td>
                  {items && <td>{row.item}</td>}
                  {time && <td>{row.time}</td>}
                  <td>{row.score}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  )
}

export function PredictionRows({
  api,
  run,
  replay,
  endpoint,
}: {
  api: API
  run: Run
  replay: Replay
  endpoint: string
}) {
  const [open, setOpen] = useState(false)
  const excluded = Object.values(replay.excluded ?? {}).reduce((a, b) => a + b, 0)
  return (
    <div className="stack">
      <small>
        预测快照 {replay.snapshot_id}
        {excluded > 0 && '，按时间规则排除 ' + excluded + ' 行'}
      </small>
      {run.approved && (
        <div className="row">
          <Button aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? '收起逐行预测' : '查看逐行预测'}
          </Button>
        </div>
      )}
      {open && run.approved && (
        <Scores
          api={api}
          path={endpoint + '/replays/' + encodeURIComponent(replay.id) + '/predictions'}
          classification={run.task === 'classification'}
        />
      )}
    </div>
  )
}

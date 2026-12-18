// 把本次浏览器回归生成的固定页面打包成离线核对页，不读取工作区或用户上传目录。
import { existsSync, readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

const web = dirname(fileURLToPath(import.meta.url))
const cluster = process.argv.includes('--spark')
const variant = process.argv.includes('--hive')
  ? 'hive'
  : process.argv.includes('--custom')
    ? 'custom'
    : process.argv.includes('--capacity')
      ? 'capacity'
      : ''
const source = cluster ? 'spark' + (variant ? '-' + variant : '') : 'dashboard'
const directory = join(web, 'output/playwright', source)
const existing = (name) => (existsSync(join(directory, name + '.png')) ? name : undefined)
const withdrawal = cluster && !!existing('12-withdraw')
const pages = cluster
  ? [
      ['Spark · 数据准备', '数据源', '01-source', '01-source-mobile'],
      ['Spark · 数据准备', '特征窗口', '02-features'],
      ['Spark · 数据准备', '作业已提交', 'running-preparing'],
      ['Spark · 训练审批', '推荐算法与参数', '03-training', existing('03-training-mobile')],
      ...(existing('03-template')
        ? [
            ['Spark · 训练审批', '保存任务模板', '03-template'],
            ['Spark · 训练审批', '载入与确认', '03-import', existing('03-import-mobile')],
          ]
        : []),
      ['Spark · 训练审批', '模型拟合', 'running-fitting'],
      ['Spark · 训练审批', '训练产物', '04-model'],
      ['Spark · 训练审批', '审批确认', '04-review'],
      ['Spark · 批量预测', '推理计划', '05-predict'],
      ['Spark · 批量预测', '预测作业', 'running-predicting'],
      ['Spark · 批量预测', '覆盖核对', '06-coverage'],
      ['Spark · 批量预测', '查询预览', '07-preview'],
      ['Spark · 发布交付', '发布结果', '08-published'],
      ['Spark · 发布交付', '推荐总览', '09-overview', '09-overview-mobile'],
      ...(variant === 'hive'
        ? [
            ['Spark · Hive 落表', '库表映射与业务分区', '10-hive'],
            ['Spark · Hive 落表', '写入确认', '11-hive-confirm'],
            ['Spark · Hive 落表', '回执与 SQL 预览', '12-hive-preview'],
          ]
        : [
            ['Spark · 发布交付', '交付确认', '10-delivery'],
            ['Spark · 发布交付', '接收回执', '11-receipt'],
          ]),
      ...(withdrawal || variant === 'custom'
        ? [
            ['Spark · 人员授权', '撤回确认', '12-withdraw'],
            ['Spark · 人员授权', '旧投影停用与回执留存', '13-invalidated', existing('13-invalidated-mobile')],
          ]
        : []),
    ]
  : [
      ['工作区', '登录', '01-login', '01-login-mobile'],
      ['工作区', '首次使用', '02-empty', '02-empty-mobile'],
      ['工作区', '深色主题', '02-empty-dark'],
      ['小表推荐', '连接数据源', '03-source', '03-source-mobile'],
      ['小表推荐', '特征映射', '04-features'],
      ['小表推荐', '推荐策略', '05-training'],
      ['小表推荐', '生成进度', '05-progress'],
      ['小表推荐', '中断与恢复', '05-retry'],
      ['小表推荐', '预览结果', '06-compare'],
      ['小表推荐', '反馈趋势', '07-live', '07-live-mobile'],
      ['小表推荐', '版本管理', '07-versions'],
      ['小表推荐', '运维监控', '08-ops', '08-ops-mobile'],
      ['小表推荐', '停荐确认', '08-block'],
      ['课程批处理', '创建任务', '09-batch', '09-batch-mobile'],
      ['课程批处理', '特征配置', '10-pipeline'],
      ['课程批处理', '实验报告', '11-experiment'],
      ['课程批处理', '模型审核', '12-approval'],
      ['课程批处理', '生产审批', '12-review', '12-review-mobile'],
      ['课程批处理', '发布成功', '13-published'],
      ['课程批处理', '名单覆盖', '13-overview', '13-overview-mobile'],
      ['课程批处理', '交付确认', '14-confirm'],
      ['课程批处理', '接收回执', '14-receipt'],
    ]
const screens = pages.flatMap(([section, label, desktop, mobile]) =>
  [desktop, mobile].filter(Boolean).map((name, i) => {
    const png = readFileSync(join(directory, name + '.png'))
    return { section, label: label + (i ? ' · 手机' : ''), src: png.toString('base64') }
  }),
)
const logo = readFileSync(join(web, 'public/ReadyRec.svg')).toString('base64')
const favicon = readFileSync(join(web, 'public/favicon.svg')).toString('base64')
const output = join(web, '../dist')
mkdirSync(output, { recursive: true })
writeFileSync(
  join(output, cluster ? 'readyrec-' + source + '-dashboard.html' : 'readyrec-dashboard.html'),
  `<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ReadyRec · 控制台实测截图</title>
<link rel="icon" href="data:image/svg+xml;base64,${favicon}">
<style>
*{box-sizing:border-box}body{margin:0;color:#20201e;background:#f1f0ec;font:14px/1.5 system-ui,sans-serif}
header,nav,footer{display:flex;align-items:center;gap:14px}header{padding:0 3vw;border-bottom:1px solid #dddcd6;background:#faf9f6;height:72px}
header>img{width:112px}nav{margin-left:auto}button,select{font:inherit;color:inherit;border:1px solid #dad9d4;background:#fff;border-radius:24px;padding:8px 15px;cursor:pointer}
button:hover{background:#181817;color:white}button:disabled{opacity:.3;cursor:default}select{max-width:44vw}
main{display:grid;place-items:center;padding:16px 3vw;min-height:calc(100dvh - 126px)}
main img{background:white;max-width:100%;max-height:calc(100dvh - 158px);border-radius:9px;box-shadow:0 4px 21px #221e150d,0 0 0 1px #0001;cursor:zoom-in}
main.zoom img{max-height:none;cursor:zoom-out}
footer{justify-content:center;color:#595954;flex-wrap:wrap;min-height:54px;font-size:13px;padding:0 10px}strong{color:#ce380e}
@media(max-width:740px){header{height:auto;min-height:92px;flex-wrap:wrap;padding:12px;gap:8px}header>img{width:94px}nav{width:100%;gap:8px}select{flex:1;max-width:none}button{padding:6px 12px}main{min-height:unset}footer{gap:5px}}
</style>
<header><img alt="ReadyRec" src="data:image/svg+xml;base64,${logo}"><span>控制台实测截图</span>
<nav><button id="prev" aria-label="上一张">←</button><select id="pick" aria-label="选择实测画面"></select><button id="next" aria-label="下一张">→</button></nav></header>
<main><img id="shot" alt=""></main>
<footer><strong id="index" aria-live="polite"></strong><span>${cluster ? (variant === 'capacity' ? 'MovieLens · 5 万人容量回放 · 热门推荐' : withdrawal ? 'MovieLens 100K · 内容相似 · 每人最多 10 项' : 'MovieLens 100K · YARN default · 公开回放') : '本机浏览器 · 隔离测试数据'}</span><span>使用左右方向键切换，点按图片缩放</span></footer>
<script>
const screens=${JSON.stringify(screens)}
const el = id => document.getElementById(id)
const menu = el('pick')
let position = 0
let group
for(const scene of screens){
 if(!group || group.label !== scene.section){
   group = document.createElement('optgroup')
   group.label = scene.section
   menu.append(group)
 }
 group.append(new Option(scene.label))
}
function show(i){
 position=Math.max(0,Math.min(i,screens.length-1))
 const scene=screens[position]
 menu.selectedIndex=position
 el('prev').disabled=!position
 el('next').disabled=position===screens.length-1
 el('index').textContent=(position+1)+' / '+screens.length
 el('shot').alt=scene.section+' · '+scene.label
 el('shot').src='data:image/png;base64,'+scene.src
}
menu.onchange=()=>show(menu.selectedIndex)
el('prev').onclick=()=>show(position-1)
el('next').onclick=()=>show(position+1)
el('shot').onclick=()=>document.querySelector('main').classList.toggle('zoom')
document.onkeydown=e=>{
 if(e.target===menu)return
 if(e.key==='ArrowRight')show(position+1)
 if(e.key==='ArrowLeft')show(position-1)
}
show(0)
</script></html>`,
)

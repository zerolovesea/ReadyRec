// 只由 TestConsole 启动，管理操作都经过真实页面，服务与反馈由独立的 HTTP 客户端产生。
import { chromium } from 'playwright'
import { chooseOption } from './choice-browser.mjs'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const [small, batch, template] = process.argv.slice(2)
const browser = await chromium.launch({ channel: process.env.RR_BROWSER_CHANNEL || 'chrome' })
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })
async function capture(name, phone = false) {
  if (!process.env.RR_BROWSER_SHOTS) return
  if (phone) await page.setViewportSize({ width: 390, height: 844 })
  await page.evaluate(() => document.fonts.ready)
  await page.waitForTimeout(810)
  assert.equal(
    await page.evaluate(() => {
      const el = document.querySelector('.console') ?? document.documentElement
      const dock = document.querySelector('.dock')
      return el.scrollWidth <= innerWidth && (!dock || dock.getBoundingClientRect().top >= el.clientHeight)
    }),
    true,
    '视口溢出或导航遮挡 ' + name,
  )
  await page.screenshot({ path: 'output/playwright/dashboard/' + name + '.png' })
  if (phone) await page.setViewportSize({ width: 1440, height: 900 })
}
page.setDefaultTimeout(12000)
const errors = []
page.on('pageerror', (error) => errors.push(error.message))
page.on('response', (response) => {
  if (!response.ok() && response.status() >= 400)
    errors.push(response.status() + ' ' + new URL(response.url()).pathname)
})
const button = (name) => page.getByRole('button', { name, exact: true })
const select = (name, value) => chooseOption(page, name, value)
const text = (value) => page.getByText(value, { exact: true }).first().waitFor()

async function login(version) {
  await select('工作区类型', version)
  await page.getByLabel('管理令牌').fill(process.env.RR_BROWSER_TOKEN)
  await button('进入工作区').click()
  await button('新任务').waitFor()
}

async function query(id, expected) {
  await page.getByRole('textbox', { name: '查询内容' }).fill(id)
  await button('查结果').click()
  const result = page
    .locator('section')
    .filter({ hasText: ' · ' + id })
    .filter({ has: page.getByRole('heading', { name: new RegExp('^(待核对|正在使用) · ' + id + '$') }) })
    .first()
  await result.waitFor()
  assert.deepEqual(await result.locator('td:nth-child(2)').allTextContents(), expected)
  assert.equal(page.url().includes('subject_id'), false)
}

// 向刚刚发布的本机版本发送请求及反馈，使用服务实际返回的推荐编号。
async function submitFeedback() {
  const send = async (path, token, data) => {
    const response = await page.request.post(small + '/v1/' + path, {
      headers: { Authorization: 'Bearer ' + token },
      data,
    })
    assert.equal(response.status(), 200, await response.text())
    return response.json()
  }
  for (let i = 0; i < 4; i++) {
    const result = await send('recommendations', process.env.RR_BROWSER_SERVICE, {
      seed_item_id: '001',
      top_k: 3,
    })
    // 浏览器事件只有毫秒精度，越过请求记录所在的微秒区间后再回传。
    await page.waitForTimeout(5)
    const events = result.items.map((item, index) => ({
      event_id: 'show' + i + '_' + index,
      action: 'impression',
      position: index + 1,
      item_id: item.item_id,
      event_time: new Date().toISOString(),
    }))
    if (i !== 2) events.push({ ...events[0], event_id: 'click' + i, action: 'click' })
    await send('feedback', process.env.RR_BROWSER_INGEST, { request_id: result.request_id, events })
  }
  await button('总览').click()
  await button('刷新').click()
  await text('37.5%')
  await text('最近 48 小时')
  assert.deepEqual(await page.locator('.stats b').allTextContents(), ['4', '8', '3', '37.5%'])
  await capture('07-live')
  await capture('07-live-mobile', true)
  await page.getByRole('button', { name: /曝光点击率/ }).click()
  const slider = page.getByRole('slider')
  await slider.press('ArrowLeft')
  assert.match(await slider.getAttribute('aria-valuetext'), /无曝光/)
  await slider.press('ArrowRight')
  assert.match(await slider.getAttribute('aria-valuetext'), /37.5%/)
}

async function publish() {
  await page.getByLabel(/这是完整目录/).check()
  await button('确认发布').click()
  await text('已上线，可在交付区查看目标。')
  await button('前往交付与回执').scrollIntoViewIfNeeded()
}

try {
  await page.goto(small)
  await capture('01-login')
  await capture('01-login-mobile', true)
  await login('v1')
  await capture('02-empty')
  await capture('02-empty-mobile', true)
  await button('切换深色').click()
  await capture('02-empty-dark')
  await button('切换浅色').click()
  await button('新任务').click()
  await capture('03-source')
  await capture('03-source-mobile', true)
  await button('上传文件').setInputFiles('../docs/reference/examples/related/items.csv')
  await button('确认映射并保存数据').waitFor()
  await button('特征').click()
  await capture('04-features')
  await button('数据源').click()
  await button('确认映射并保存数据').click()
  await button('生成推荐').waitFor()
  await capture('05-training')
  // 只中断一次状态读取，随后从相同地址恢复，不替换服务端数据。
  await page.route('**/v1/builds/*', (route) => route.abort('connectionreset'), { times: 1 })
  await button('生成推荐').click()
  await page.getByRole('progressbar').waitFor()
  await capture('05-progress')
  await button('继续查询').waitFor()
  const retryAddress = page.url()
  await capture('05-retry')
  await button('继续查询').click()
  await button('查结果').waitFor()
  assert.equal(page.url(), retryAddress)
  await query('001', ['002', '003'])
  await text('符合条件的内容只有 2 条')
  await capture('06-compare')
  await publish()
  await submitFeedback()
  await button('版本').click()
  await capture('07-versions')
  await button('运维').click()
  await capture('08-ops')
  await capture('08-ops-mobile', true)
  await text('停荐与撤回')
  await page.getByText('停荐与撤回').click()
  await page.getByRole('textbox', { name: '内容编号', exact: true }).fill('002')
  await button('停荐').click()
  await capture('08-block')
  await button('确认停荐').click()
  await text('已停荐 1 项 · 002')
  await button('推理').click()
  await query('001', ['003'])
  await button('运维').click()
  await page.getByText('下载当前名单').click()
  const download = page.waitForEvent('download')
  await button('CSV').click()
  const csv = await readFile(await (await download).path(), 'utf8')
  assert.match(csv, /,001,003,1,SAME_CATEGORY/)
  assert.doesNotMatch(csv, /,002,/)
  await page.reload()
  await login('v1')
  await page.getByRole('textbox', { name: '查询内容' }).waitFor()
  await button('新任务').click()
  await button('按兴趣推荐').click()
  for (const [role, file] of [
    ['catalog', 'catalog'],
    ['subjects', 'people'],
    ['links', 'links'],
    ['topics', 'topics'],
  ]) {
    await select('本次添加', role)
    const done = page.waitForResponse((r) => r.url().endsWith('/v1/imports'))
    await button('上传文件').setInputFiles('../docs/reference/examples/multi_table/' + file + '.csv')
    assert.equal((await done).status(), 201)
  }
  await button('套用四表样例 · 查询主题码并按资源号归集').click()
  await button('预演配方').click()
  await text('人员 4 · 空兴趣 1 · 去重 1')
  await button('确认映射并保存数据').click()
  await page.getByLabel('增加独立场景策略').check()
  await button('生成推荐').click()
  await query('001', ['A', 'B', 'C'])
  await query('1', ['B', 'A'])
  await query('003', [])
  await text('没有匹配内容')
  await query('004', [])
  await page.getByText(/未填写兴趣/).waitFor()
  await select('场景', 'detail')
  await query('A', ['B', 'C'])
  await page.goto(batch)
  await login('v2')
  await button('新任务').click()
  await capture('09-batch')
  await capture('09-batch-mobile', true)
  await button('导入任务模板').setInputFiles(template)
  await page.getByText(/当前是演示数据/).waitFor({ state: 'hidden' })
  await button('特征').click()
  await capture('10-pipeline')
  await button('4 样本').click()
  await button('准备数据').click()
  await button('训练实验模型').click()
  await button('生产拟合').waitFor()
  await capture('11-experiment')
  await button('生产拟合').click()
  await button('批准生产模型').waitFor()
  await button('批准生产模型').scrollIntoViewIfNeeded()
  await capture('12-approval')
  await button('批准生产模型').click()
  await capture('12-review')
  await capture('12-review-mobile', true)
  await page.keyboard.press('Escape')
  await button('批准生产模型').click()
  await button('批准使用').click()
  await button('设置推荐数量').click()
  await button('生成推荐').click()
  await query('U001', ['C003', 'C006', 'C005'])
  await publish()
  await capture('13-published')
  await button('总览').click()
  await page.getByRole('slider').waitFor()
  await page.locator('.title .caption').filter({ hasText: '线上版本' }).waitFor()
  await capture('13-overview')
  await capture('13-overview-mobile', true)
  await button('运维').click()
  await page.getByText('交付到授权目标').click()
  await page.getByLabel('业务日期').fill('2026-12-01')
  await page.getByLabel('每项最多条数').fill('20')
  await button('确认交付').click()
  await capture('14-confirm')
  await button('确认发送').click()
  await page.getByText('local · 接收方已确认').click()
  await text('home · 2026-12-01 · 28 行')
  await capture('14-receipt')
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}

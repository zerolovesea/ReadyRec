// A new loopback worker with no gateway and no previously configured sources.
// Use only generated rows. All project changes go through the visible UI.
import { chromium } from 'playwright'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const root = await mkdtemp(join(tmpdir(), 'readyrec-studio-test-'))
let browser
let worker
try {
  const binary = join(root, 'readyrec-studio')
  execFileSync('go', ['build', '-o', binary, '../cmd/readyrec-studio'], { stdio: 'inherit' })
  worker = spawn(binary, ['-open=false', '-gateway', '', '-movies', '', '-data', join(root, 'workspace')], {
    cwd: root,
    env: { HOME: root, TMPDIR: root, PATH: process.env.PATH },
    stdio: 'ignore',
  })
  browser = await chromium.launch({ channel: process.env.RR_BROWSER_CHANNEL || 'chrome' })
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 }, locale: 'zh-CN' })
  page.setDefaultTimeout(12000)
  const errors = []
  page.on('pageerror', (e) => errors.push(e.name))
  const launch = join(root, 'workspace', 'artifacts', 'launch.url')
  let url
  for (let n = 0; n < 100 && !url; n++) {
    try {
      url = new URL((await readFile(launch, 'utf8')).trim())
    } catch (e) {
      if (e.code !== 'ENOENT') throw e
      await delay(100)
    }
  }
  assert.equal(url?.hostname, '127.0.0.1')
  await page.goto(url.href).catch(() => {
    throw Error('无法打开临时工作区')
  })
  const button = (name, where = page) => where.getByRole('button', { name, exact: true })
  const click = (name) => button(name).click()
  const confirm = (name) => button(name, page.getByRole('dialog')).click()
  const nav = (name) => button(name, page.locator('.rr-rail')).click()
  const fill = (label, value) => page.getByLabel(label, { exact: true }).fill(value)
  const contrasts = []
  async function checkHoverContrast(...names) {
    for (const theme of ['light', 'dark']) {
      if (theme === 'dark') await click('深色模式')
      for (const name of names) {
        const target = button(name, page.getByRole('main'))
        await target.hover()
        const result = await target.evaluate(async (el) => {
          // Wait for the hover fill and the sliding copy to reach their final colors.
          const transitions = el.getAnimations({ subtree: true }).filter((a) => a instanceof CSSTransition)
          await Promise.allSettled(transitions.map((a) => a.finished))
          const copy = el.querySelector('.rr-action-copy [data-label]')
          const color = copy ? getComputedStyle(copy, '::before').color : getComputedStyle(el).color
          const layers = []
          for (let node = copy ?? el; node; node = node.parentElement) {
            layers.unshift(getComputedStyle(node).backgroundColor)
          }
          // Let the browser resolve color-mix() and composite translucent backgrounds.
          const canvas = document.createElement('canvas')
          canvas.width = canvas.height = 1
          const ctx = canvas.getContext('2d', { willReadFrequently: true })
          function paint(value) {
            ctx.fillStyle = value
            ctx.fillRect(0, 0, 1, 1)
          }
          function luminance() {
            const [r, g, b] = Array.from(ctx.getImageData(0, 0, 1, 1).data, (v) => {
              const c = v / 255
              return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
            })
            return 0.2126 * r + 0.7152 * g + 0.0722 * b
          }
          paint('#fff')
          layers.forEach(paint)
          const bg = luminance()
          paint(color)
          const fg = luminance()
          return {
            theme: getComputedStyle(el).colorScheme,
            hovered: el.matches(':enabled:hover'),
            ratio: (Math.max(bg, fg) + 0.05) / (Math.min(bg, fg) + 0.05),
          }
        })
        assert.equal(result.theme, theme, name)
        assert.ok(result.hovered, `${theme}「${name}」未进入可用悬停状态`)
        assert.ok(
          result.ratio >= 4.5,
          `${theme}「${name}」悬停对比度 ${result.ratio.toFixed(2)}:1，低于 4.5:1`,
        )
        contrasts.push(result.ratio)
      }
    }
    await click('浅色模式')
  }
  async function upload(name, header, row, action) {
    await page
      .locator('.sl-connect')
      .getByRole('button', { name: /本地文件/ })
      .click()
    const lines = Array.from({ length: 2400 }, (_, i) => row(i).join(','))
    await page
      .locator('input[type=file]')
      .first()
      .setInputFiles({
        name: name + '.csv',
        mimeType: 'text/csv',
        buffer: Buffer.from([header, ...lines].join('\n')),
      })
    await click('核对文件')
    await click(action)
    await click('项目数据源')
  }
  // Check the database shortcuts without connecting to any remote service.
  const engines = ['MySQL', 'PostgreSQL', 'DuckDB', 'ClickHouse', 'Flink']
  await page.getByRole('button', { name: /^连接数据库/ }).click()
  for (const name of engines) {
    await button(name, page.locator('.rr-methods')).click()
    await button('创建项目，连接 ' + name).waitFor()
  }
  await page.getByRole('button', { name: /^本地文件/ }).click()
  await fill('项目名称', '行为测试')
  await checkHoverContrast('仅创建项目', '创建项目，导入文件')
  await click('仅创建项目')
  await page.getByRole('heading', { name: '行为测试' }).waitFor()
  async function checkEngine(name) {
    const selected = button(name, page.locator('.ds-source-types'))
    await selected.waitFor()
    assert.equal(await selected.getAttribute('aria-pressed'), 'true')
    assert.equal(await page.locator('.ds-sql-import [name="port"]').count(), name === 'DuckDB' ? 0 : 1)
  }
  for (const name of engines) {
    await button(name, page.locator('.rr-source-links')).click()
    await checkEngine(name)
    await nav('数据源')
    await page
      .locator('.sl-connect')
      .getByRole('button', { name: new RegExp('^' + name) })
      .click()
    await checkEngine(name)
    await nav('工作台')
    await page.keyboard.press('Control+k')
    await button(name, page.getByRole('dialog')).click()
    await checkEngine(name)
    await nav('工作台')
  }
  await nav('数据源')
  await upload(
    'events',
    'user_id,item_id,label,visits,channel',
    (i) => ['qa_' + i, i % 63, +((i % 13) + (i % 19) > 16), i % 13, ['web', 'mobile'][i % 2]],
    '确认导入',
  )
  await upload('members', 'user_id,active_days', (i) => ['qa_' + i, i % 32], '添加到项目')
  await page.getByRole('checkbox', { name: /选用 members/ }).check()
  await page.getByRole('checkbox', { name: /选用 events/ }).check()
  await click('设 events 为主表')
  await checkHoverContrast('配置表关联')
  await click('配置表关联')
  // A desktop window can still leave too little space for two fixed sidebars.
  await page.setViewportSize({ width: 1024, height: 768 })
  await button('检查器').waitFor()
  assert.ok((await page.locator('.rr-main').boundingBox()).width >= 660)
  await click('检查器')
  await button('收起属性').waitFor()
  await page.keyboard.press('Escape')
  await button('收起属性').waitFor({ state: 'hidden' })
  await page.setViewportSize({ width: 390, height: 844 })
  const touch = await page.locator('.rr-rail button').first().boundingBox()
  assert.ok(touch.width >= 44 && touch.height >= 44)
  assert.ok((await page.locator('.rr-bar .btn.primary').first().boundingBox()).height >= 44)
  await page.setViewportSize({ width: 1366, height: 860 })
  await click('关联 members')
  await page.getByText('100%', { exact: true }).first().waitFor()
  await click('确认关联')
  await page.getByText('active_days', { exact: true }).first().waitFor()
  await click('切分')
  await click('保存版本')
  await fill('版本名称', 'joined-qa')
  await click('保存并配置模型')
  await click('设置迭代优化')
  await fill('最多迭代', '40')
  await click('设置正类概率')
  await fill('分类阈值', '0.51')
  await checkHoverContrast('训练预检')
  await click('训练预检')
  await click('开始训练')
  await page.getByText('训练已提交', { exact: false }).first().waitFor()
  await nav('工作台')
  await button('查看并审批').click({ timeout: 30000 })
  await click('批准模型')
  await fill('审核意见', '合成数据测试')
  await click('确认批准')
  await button('部署与推理', page.locator('.rr-bar')).waitFor()
  await nav('工作台')
  await click('编排部署方案')
  await click('发布预检')
  await click('核对与发布')
  await click('提交审核')
  await confirm('提交审核')
  await click('批准发布')
  await fill('审批意见', '仅在临时工作区交付合成结果')
  await confirm('批准发布')
  await click('确认发布')
  await confirm('确认发布')
  await click('交付文件')
  await confirm('确认交付')
  await page.getByText(/已生成，可下载并核对回执/).waitFor()
  assert.equal(await button('生成或轮换密钥').count(), 0)
  await click('用编号 1 核对')
  assert.equal(await page.getByRole('textbox', { name: '主体编号' }).inputValue(), '1')
  await click('查结果')
  await page.getByText(/决策号 .*1 条结果/).waitFor()
  const download = page.waitForEvent('download')
  await page.locator('a[download]').first().click()
  const csv = await readFile(await (await download).path(), 'utf8')
  assert.equal(csv.trim().split('\n').length - 1, 2400)
  await nav('工作台')
  await button('查看交付记录').waitFor()
  await checkHoverContrast('查看交付记录', '监控报表', '项目数据源')
  assert.equal(await page.locator('.rr-pulse-job').count(), 0)
  // The first two rows of training curves must fit at the design breakpoint.
  await nav('实验对比')
  await page.setViewportSize({ width: 1235, height: 896 })
  const charts = page.locator('.ex-group').first().locator('.metric-chart')
  await charts.nth(5).waitFor()
  const dimensions = await charts.evaluateAll((els) =>
    els.slice(0, 6).map((el) => {
      const { top, bottom, left, right } = el.getBoundingClientRect()
      return { top, bottom, left, right }
    }),
  )
  assert.equal(new Set(dimensions.map((box) => box.left)).size, 3)
  assert.ok(dimensions.every((box) => box.top >= 0 && box.bottom <= 896 && box.right <= 1235))
  // Removing the last temporary project must leave an accessible restore path.
  await click('行为测试')
  await click('删除项目 行为测试')
  await confirm('确认删除')
  await page.getByText('从回收站恢复项目').click()
  await click('恢复项目 行为测试')
  await page.getByRole('heading', { name: '行为测试' }).waitFor()
  await button('查看交付记录').waitFor()
  assert.deepEqual(errors, [])
  console.log('两张独立表、关联、特征、训练、审批、离线交付和核对均已通过')
  console.log(
    `浅深色按钮悬停共 ${contrasts.length} 项，最低文字对比度 ${Math.min(...contrasts).toFixed(2)}:1`,
  )
} finally {
  await browser?.close()
  if (worker && worker.exitCode === null && worker.signalCode === null) {
    const ended = once(worker, 'exit')
    worker.kill('SIGTERM')
    await ended
  }
  await rm(root, { recursive: true, force: true })
}

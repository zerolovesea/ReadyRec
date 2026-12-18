# ReadyRec 官网

[官网](https://readyrec.work/) · [查看首页源码](public/index.html) · [ReadyRec 源码](https://github.com/zerolovesea/ReadyRec)

官网是独立的静态站点。工作台的八个场景由 HTML、SVG 和 GSAP 实时渲染。阅读平台示例使用深读标签。独立站案例使用虚构的商品与行为记录在浏览器内训练、评估和推理，包含热门、内容、ItemCF、双路融合和逻辑回归精排。计算资源选项用于构建运行方案，浏览器按分片顺序汇总梯度，不会连接真实数据库、申请集群资源或发布对外服务。页面只保存主题偏好。

## 构建

「建模任务」支持独立站、阅读平台和影音三个场景，各自使用[业务样例](public/scenarios.js)计算七类结果。切换任务和参数时，[界面](src/tasks.html)从[计算模块](public/objectives.js)取得指标与明细。分类和回归取前五天训练、第六天测试。策略和推荐保留第七天评估。其余任务使用完整七天的无监督画像。推荐架构图按召回、融合、粗排、精排与重排组织，另列分类、回归和异常检测的树模型，官网只在浏览器里运行小型样例。

在官网目录中使用 Node.js 24 和 npm。构建只读取本目录的源码和锁定依赖。

```sh
cd website
npm ci --ignore-scripts --no-audit --no-fund
npm run pages
```

- `npm run build` 从模板生成 `public/index.html`，同步字体和图标，另生成可直接打开的单文件 `design/ReadyRec-v3.html`。
- `npm run check` 检查生成结果、交互控件、链接、公开素材摘要和离线封装。单独运行时请先构建。
- `npm run pages` 依次构建和检查，再按[发布清单](scripts/pages.cjs)重建 `output/pages/`。部署时只上传这个目录中的文件。该目录可随时重新生成，请勿在其中保存源文件。

可直接打开 `output/pages/index.html` 查看页面。站内资源使用相对地址，支持项目子路径和独立域名根路径，无需修改资源前缀。

发布脚本根据文件内容给本地脚本、样式、字体、图片和指南的链接添加版本号。浏览器和 CDN 可以继续使用没有变化的文件。字体变化会同时更新引用它的样式链接。

## GitHub Pages

在仓库的 **Settings → Pages → Build and deployment** 中选择 **GitHub Actions**。参见 [GitHub Pages 工作流说明](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages)。

[发布工作流](../.github/workflows/pages.yml) 由推送到 `main` 或手动运行触发。构建任务只读源码，部署任务单独使用 Pages 写入和身份令牌权限。仅 `main` 可以部署，发布地址显示在工作流的部署记录中。工作流不写入 CNAME，不修改域名配置。

## 维护

- 编辑[模板](src/index.html)、[动态工作台](src/studio.html)、[数据源](src/sources.html)、[模型与编排](src/explore.html)、[独立站案例](src/example.html)、[资源配置](src/resource.html)、[推荐计算](public/scenarios.js)、[字标](src/ReadyRec.svg)、[场景插画](src/films.svg)、[样式](public/ui.css)、[点线动画](public/signal.js)和[交互](public/motion.js)。GSAP、ScrollTrigger、字体和图标均随网站提供。
- [三份操作指南](public/docs/)由官网独立维护。替换前检查示例、字段和画面，确认没有私人地址、真实记录或凭据。用 `shasum -a 256 public/docs/*.md` 核对 SHA-256，再更新[构建脚本](scripts/build.cjs)中的摘要。
- 新增静态资源时一并更新发布清单。外部链接需要在[检查脚本](scripts/check.cjs)中登记。页面不依赖外部接口、字体服务或远程图片。
- 检查正向和反向滚动、键盘切换、调整模型、切换计算方式、减少动态效果和移动布局。核对下载文件的 60 行明细与每位访客的商品清单一致。

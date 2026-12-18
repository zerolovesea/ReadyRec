# ReadyRec 官网

[官网](https://readyrec.work/) · [查看首页源码](public/index.html) · [ReadyRec 源码](https://github.com/zerolovesea/ReadyRec)

官网是独立的静态站点。页面演示电影评分关联、模型开发、实验对比和推荐名单交付。案例记录、指标、CSV 和三张工作台截图都使用虚构的电影推荐数据，没有附带 MovieLens 原始记录。浏览器只保存主题偏好。团队地址仅在用户提交时用于打开 HTTPS 页面。

## 构建

在官网目录中使用 Node.js 24 和 npm。构建只读取本目录的源码和锁定依赖。

```sh
cd website
npm ci --ignore-scripts --no-audit --no-fund
npm run pages
```

- `npm run build` 从模板生成 `public/index.html`，同步字体、图标和模拟截图，另生成可直接打开的单文件 `design/ReadyRec-v3.html`。
- `npm run check` 检查生成结果、交互控件、链接、公开素材摘要和离线封装。单独运行时请先构建。
- `npm run pages` 依次构建和检查，再按[发布清单](scripts/pages.cjs)重建 `output/pages/`。部署时只上传这个目录中的文件。该目录可随时重新生成，请勿在其中保存源文件。

可直接打开 `output/pages/index.html` 查看页面。站内资源使用相对地址，支持项目子路径和独立域名根路径，无需修改资源前缀。

发布脚本根据文件内容给本地脚本、样式、字体、图片和指南的链接添加版本号。浏览器和 CDN 可以继续使用没有变化的文件。字体变化会同时更新引用它的样式链接。

## GitHub Pages

在仓库的 **Settings → Pages → Build and deployment** 中选择 **GitHub Actions**。参见 [GitHub Pages 工作流说明](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages)。

[发布工作流](../.github/workflows/pages.yml) 由推送到 `main` 或手动运行触发。构建任务只读源码，部署任务单独使用 Pages 写入和身份令牌权限。仅 `main` 可以部署，发布地址显示在工作流的部署记录中。工作流不写入 CNAME，不修改域名配置。

## 维护

- 编辑[模板](src/index.html)、[字标](src/ReadyRec.svg)、[电影插画](src/films.svg)、[样式](public/ui.css)、[点线动画](public/signal.js)和[交互](public/motion.js)。GSAP、ScrollTrigger、字体和图标均随网站提供。
- [三份操作指南](public/docs/)和[三张截图](src/screens/)由官网独立维护。替换前检查示例、字段和画面，确认没有私人地址、真实记录或凭据。用 `shasum -a 256 public/docs/*.md src/screens/*.png` 核对 SHA-256，再更新[构建脚本](scripts/build.cjs)中的摘要。
- 新增静态资源时一并更新发布清单。外部链接需要在[检查脚本](scripts/check.cjs)中登记。页面不依赖外部接口、字体服务或远程图片。
- 检查正向和反向滚动、键盘切换、放大预览、减少动态效果和移动布局。切换推荐策略后，重新签收才能下载新的示例 CSV。

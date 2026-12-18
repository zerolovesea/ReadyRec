<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/ReadyRec-dark.svg">
    <img src="web/public/ReadyRec.svg" width="308" alt="ReadyRec">
  </picture>
</h1>

<p align="center">
  <strong>Any team can build its own recommendation system, fast.</strong><br>
  Import your data, choose a model, and generate personalized recommendations without writing code.
</p>

<p align="center">
  <a href="https://readyrec.work/#case">Live demo</a> · <a href="#start-with-one-spreadsheet">Try the sample</a> · <a href="#use-your-own-data">Use your data</a> · <a href="#check-the-results">Check results</a> · <a href="README.md">简体中文</a>
</p>

[![The movie demo gives each of 20 viewers three recommendations. Click to try it.](docs/examples/demo.png)](https://readyrec.work/#case)

## Pick three movies for one viewer

Xiaohe loves science fiction. Which three movies should appear on her home screen that she hasn't seen yet?

[Open the movie demo](https://readyrec.work/#case). It runs in your browser with sample data. The Chinese button labels below match the interface. Keep the defaults on your first run.

1. **Connect the ratings.** Click 关联三张表 to match viewers with movies and ratings. Keep 4 星及以上 so four or five stars count as a like.
2. **Let the system learn.** Click 编排流程, 配置资源 and 开始训练. ReadyRec learns from past ratings and checks its choices against ratings it set aside.
3. **Browse the lists.** Click 批准此版本, choose 离线文件 and click 发布并生成片单. Switch viewers to compare their picks. Click 导出 CSV to open all **60 recommendations for 20 viewers** in a spreadsheet.

Click 调整方案 and change the rule to 仅 5 星 (five stars only). Does Xiaohe get a different first pick?

## Start with one spreadsheet

Try the full workflow on your computer with [ratings.csv](docs/examples/ratings.csv). It contains 2,400 fictional ratings from 120 viewers across 60 movies. Each row is one rating.

| Viewer | Movie | Genre | Stars | Time (UTC) |
| --- | --- | --- | ---: | --- |
| U101 | M105 | Drama | 5 | 2025-01-01 00:00 |
| U102 | M135 | Action | 3 | 2025-01-01 01:00 |

### 1. Open the workbench

If your team already has ReadyRec running, open it in your browser. Building from source requires a one-time setup.

<details>
<summary><strong>Installation and startup for the person setting up ReadyRec</strong></summary>

Install Git, [Go 1.25+](go.mod), Node.js 24 and npm. The first build downloads dependencies. A local CPU is enough.

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

The browser opens automatically. Keep the terminal open and press `Ctrl+C` to stop. Run the script again from the project directory or double-click it on macOS to reopen the workspace.

</details>

### 2. Import the ratings

Name your project and click 仅创建项目. Open 数据源 → 本地文件 and select `docs/examples/ratings.csv` from the repository.

Click 核对文件 and 确认导入. Check for five columns. Genre is already in the file, so click 确认关联 without adding another table.

### 3. Define a like

Open 特征工程 → 标签与样本 and check how ReadyRec interpreted the columns.

| Field | Setting | Meaning |
| --- | --- | --- |
| 主体编号 | `user_id` | Who gets the list? |
| 物品编号 | `movie_id` | What can we recommend? |
| 物品分组 | `genre` | Which movies share a genre? |
| 事件时间 | `timestamp` | When did they rate it? |
| 标签字段 and 正例阈值（含） | 二元标签, `rating`, threshold `4` | How many stars count as a like? |

Click 切分 to see which ratings are used for learning and which are reserved for testing. Keep the default split. Click 保存版本, name it `movies` and click 保存并配置模型.

### 4. Choose how to pick movies

Select **内容召回** to favor genres each viewer likes. This option considers both the viewer's favorite genres and movie popularity.

In 模型开发, choose 本机 CPU and set 返回数量 Top K to **3** for up to three picks per viewer. Leave other settings unchanged. Click 训练预检, then 开始训练 once the checks pass.

![Select content retrieval on the left, set Top K to 3 on the right and run preflight at the top right](docs/examples/model.png)

### 5. Download and check the first list

1. Return to 工作台 and click 查看并审批. Review the sample predictions, select 批准模型, enter a review note and confirm.
2. From 工作台, open 编排部署方案 and choose 离线文件. Click 发布预检 and 核对与发布. Submit for review (提交审核), approve (批准发布) and confirm publication (确认发布).
3. Click 交付文件, confirm delivery and download `predictions.csv`. Filter `query_key` to `U101` and sort by `rank` in ascending order.

Our run produced **360 recommendations**. Here are the three columns you need for the first viewer.

| Viewer `query_key` | Movie `item_id` | Display order `rank` |
| --- | --- | ---: |
| U101 | M113 | 1 |
| U101 | M153 | 2 |
| U101 | M129 | 3 |

Match the movie IDs to titles and posters in your catalog. To show these picks in a product, have your app read the file or [query saved results through the local API](docs/studio/serving.md).

## Use your own data

Pick one place to show recommendations and one action that signals interest.

| Placement | Audience | Recommend | Example signal |
| --- | --- | --- | --- |
| Store homepage | Members | Products | Saved after viewing = 1, viewed without saving = 0 |
| Learning dashboard | Learners | Courses | Enrolled after a preview = 1, otherwise 0 |
| End of an article | Readers | Related articles | Read at least 80% = 1, otherwise 0 |

Prepare a CSV or Excel file with one interaction per row. Include user ID, item ID, category, time and outcome. **For 0/1 outcomes, change the threshold to 1.** Allow time for people to act before recording a zero. If you only have purchases, add actual views without purchases. An unseen item tells you little about a person's preferences.

If categories live in a separate catalog, use views as your main table and join on product ID. Check unmatched IDs and row counts to catch duplicate views. [Files, databases and cloud sources](docs/studio/connections.md)

## Check the results

- **Inspect a few lists.** Look for duplicates, previously seen items and unavailable products. If someone gets no picks, check their IDs and the available catalog.
- **Compare against popularity.** Run 热门召回 with the same data and list length. In 实验对比, compare hit rate (HR), the share of eligible viewers whose list included at least one movie they later rated highly.
- **Measure the outcome.** Try the new lists with a small audience and compare saves, enrollments or reading completion against your current approach. Full coverage only tells you that everyone received a list.

<details>
<summary><strong>More models, scheduled runs and cluster jobs</strong></summary>

- [38 models and feature selectors](docs/studio/pytorch.md) · [Local training, MovieLens and metrics](docs/studio/contracts/training.md)
- [CPU schedules and backups](docs/studio/contracts/operations.md) · [Multi-stage pipelines](docs/studio/cascade.md)
- [Spark and Hive](docs/studio/spark-graph.md) · [PyTorch GPU](docs/studio/contracts/torch-models.md) · [Technical documentation](docs/studio/README.md)

</details>

<details>
<summary><strong>Development and verification</strong></summary>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.25%2B-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go 1.25+"></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Node.js-24-417E38?style=flat-square&logo=nodedotjs&logoColor=white" alt="Node.js 24"></a>
  <a href="docs/studio/pytorch.md"><img src="https://img.shields.io/badge/Models_%26_selectors-38-FAC908?style=flat-square" alt="38 models and selectors"></a>
</p>

[React UI](web/) · [Go services](cmd/) · [Core packages](internal/) · [Spark jobs](warehouse/) · [Website](website/) · [Architecture](docs/studio/architecture.md)

Keep the workspace (`.readyrec-studio/`), personal settings (`.rr-private/`), credentials and receipts out of version control. After source changes, stop the service and run `RR_REBUILD=1 scripts/start-studio.command`.

| Command from the repository root | Purpose |
| --- | --- |
| `make studio` | Build the workbench and backup utility |
| `make check` | Build, run frontend tests, static checks and Go race tests |
| `(cd web && npm run test:studio)` | Test project creation through file download with synthetic data in an isolated workspace using Chrome |
| `(cd website && npm ci && npm run pages)` | Build and check the static website |

Service logos identify their respective providers. Trademarks belong to their owners. See [icon credits](web/src/studio/marks/README.md) and [font and icon licenses](website/public/assets/).

</details>

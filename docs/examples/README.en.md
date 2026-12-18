# Movie recommendations with ReadyRec

[ReadyRec](../../README.en.md) · [简体中文](README.md)

Try the full workflow on your computer with [ratings.csv](ratings.csv). It contains 2,400 fictional ratings from 120 viewers across 60 movies. Each row is one rating.

| Viewer | Movie | Genre | Stars | Time (UTC) |
| --- | --- | --- | ---: | --- |
| U101 | M105 | Drama | 5 | 2025-01-01 00:00 |
| U102 | M135 | Action | 3 | 2025-01-01 01:00 |

## Setup

If your team already has ReadyRec running, open it in your browser. Building from source requires a one-time setup.

<details>
<summary><strong>Installation and startup for the person setting up ReadyRec</strong></summary>

Install Git, [Go 1.25+](../../go.mod), Node.js 24 and npm. The first build downloads dependencies. A local CPU is enough.

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

The browser opens automatically. Keep the terminal open and press `Ctrl+C` to stop. Run the script again from the project directory or double-click it on macOS to reopen the workspace.

</details>

## Import ratings

Name your project and click 仅创建项目. Open 数据源 → 本地文件 and select `docs/examples/ratings.csv` from the repository.

Click 核对文件 and 确认导入. Check for five columns. Genre is already in the file, so click 确认关联 without adding another table.

## Rating threshold

Open 特征工程 → 标签与样本 and check how ReadyRec interpreted the columns.

| Field | Setting | Meaning |
| --- | --- | --- |
| 主体编号 | `user_id` | Who gets the list? |
| 物品编号 | `movie_id` | What can we recommend? |
| 物品分组 | `genre` | Which movies share a genre? |
| 事件时间 | `timestamp` | When did they rate it? |
| 标签字段 and 正例阈值（含） | 二元标签, `rating`, threshold `4` | How many stars count as a like? |

Click 切分 to see which ratings are used for learning and which are reserved for testing. Keep the default split. Click 保存版本, name it `movies` and click 保存并配置模型.

## Content-based retrieval

Select **内容召回** to favor genres each viewer likes. This option considers both the viewer's favorite genres and movie popularity.

In 模型开发, choose 本机 CPU and set 返回数量 Top K to **3** for up to three picks per viewer. Leave other settings unchanged. Click 训练预检, then 开始训练 once the checks pass.

![Select content retrieval on the left, set Top K to 3 on the right and run preflight at the top right](model.png)

## Export recommendations

1. Return to 工作台 and click 查看并审批. Review the sample predictions, select 批准模型, enter a review note and confirm.
2. From 工作台, open 编排部署方案 and choose 离线文件. Click 发布预检 and 核对与发布. Submit for review (提交审核), approve (批准发布) and confirm publication (确认发布).
3. Click 交付文件, confirm delivery and download `predictions.csv`. Filter `query_key` to `U101` and sort by `rank` in ascending order.

Our run produced **360 recommendations**. Here are the three columns you need for the first viewer.

| Viewer `query_key` | Movie `item_id` | Display order `rank` |
| --- | --- | ---: |
| U101 | M113 | 1 |
| U101 | M153 | 2 |
| U101 | M129 | 3 |

Match the movie IDs to titles and posters in your catalog. To show these picks in a product, have your app read the file or [query saved results through the local API](../studio/serving.md).

## Use your own data

Pick one place to show recommendations and one action that signals interest.

| Placement | Audience | Recommend | Example signal |
| --- | --- | --- | --- |
| Store homepage | Members | Products | Saved after viewing = 1, viewed without saving = 0 |
| Learning dashboard | Learners | Courses | Enrolled after a preview = 1, otherwise 0 |
| End of an article | Readers | Related articles | Read at least 80% = 1, otherwise 0 |

Prepare a CSV or Excel file with one interaction per row. Include user ID, item ID, category, time and outcome. **For 0/1 outcomes, change the threshold to 1.** Allow time for people to act before recording a zero. If you only have purchases, add actual views without purchases. An unseen item tells you little about a person's preferences.

If categories live in a separate catalog, use views as your main table and join on product ID. Check unmatched IDs and row counts to catch duplicate views. [Files, databases and cloud sources](../studio/connections.md)

## Check the results

- **Inspect a few lists.** Look for duplicates, previously seen items and unavailable products. If someone gets no picks, check their IDs and the available catalog.
- **Compare against popularity.** Run 热门召回 with the same data and list length. In 实验对比, compare hit rate (HR), the share of eligible viewers whose list included at least one movie they later rated highly.
- **Measure the outcome.** Try the new lists with a small audience and compare saves, enrollments or reading completion against your current approach. Full coverage only tells you that everyone received a list.

<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/ReadyRec-dark.svg">
    <img src="web/public/ReadyRec.svg" width="308" alt="ReadyRec">
  </picture>
</h1>

<p align="center"><strong>Any team can build its own recommendation system, fast.</strong></p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.25%2B-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go 1.25+"></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Node.js-24-417E38?style=flat-square&logo=nodedotjs&logoColor=white" alt="Node.js 24"></a>
  <a href="docs/studio/pytorch.md"><img src="https://img.shields.io/badge/Models_%26_selectors-44-FAC908?style=flat-square" alt="44 models and selectors"></a>
</p>

<p align="center">
  <a href="https://readyrec.work/">Website</a> · <a href="https://readyrec.work/#case">Live demo</a> · <a href="docs/examples/README.en.md">Movie example</a> · <a href="docs/studio/README.md">Documentation</a> · <a href="README.md">简体中文</a>
</p>

ReadyRec is a visual tool for building recommendation systems. Import a spreadsheet of user activity, train a model on your own data and generate a list of recommendations for each user. You can prepare data, train models and publish results in the browser without writing code.

[![Movie recommendations in ReadyRec](docs/examples/demo.png)](https://readyrec.work/#case)

## Quick start

The [live demo](https://readyrec.work/#case) includes a set of movie ratings. Train a model in your browser, browse individual watchlists and export the results as a CSV file.

To use your own data, run ReadyRec locally. The first build requires [Go 1.25+](go.mod), Node.js 24 and npm.

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

The launcher opens your browser automatically. On macOS, you can also double-click [start-studio.command](scripts/start-studio.command). Local training runs on the CPU without Python or a GPU.

## Movie recommendations

The [sample project](docs/examples/README.en.md) includes 2,400 ratings from 120 viewers across 60 movies.

Import [ratings.csv](docs/examples/ratings.csv), count ratings of four stars or more as likes, and select content-based retrieval (内容召回). Set the list length to three. ReadyRec uses each viewer’s favorite genres and movie popularity to pick three films they haven’t rated.

![Selecting content-based retrieval and setting the list length](docs/examples/model.png)

Viewer `U101` gave four or five stars to all five dramas they rated. Their list included three other dramas. The [export](docs/examples/README.en.md#export-recommendations) contained 360 recommendations, three per viewer.

## Data sources and features

Import CSV and Excel files or connect to MySQL, PostgreSQL and Hive. [Supported data sources](docs/studio/connections.md)

For example, a store might keep product views in a database and categories in a spreadsheet. Add both tables to the canvas and join them by product ID. The preview shows each view alongside the product and its category.

![Joining tables and previewing the results](website/src/screens/02.png)

Calculate features such as each user’s view count or average rating over the past seven days. Save the feature version to reuse the same inputs across experiments.

## Training and experiments

ReadyRec includes popularity, content-based retrieval and item-based collaborative filtering (ItemCF). Train each model separately or combine their candidates and rank them together.

Choose a goal in the workspace to predict a probability or a continuous value, group samples, or detect outliers. The [GPU worker](docs/studio/pytorch.md) supports WuKong, STEM, HiNet, HSTU, LLM4Rec and generative retrieval. LLM4Rec requires local model weights.

Select several runs to overlay their training curves. Each version retains its settings, evaluation report and sample predictions for review.

![Comparing training curves across model versions](website/src/screens/01.png)

[Model catalog](docs/studio/pytorch.md) · [Multi-stage pipelines](docs/studio/cascade.md) · [Spark](docs/studio/spark-graph.md) · [PyTorch on GPU](docs/studio/contracts/torch-models.md)

## Publishing recommendations

After approving a version in the model registry, export the lists as a CSV file or let an application look up saved recommendations by user ID through the query API.

The local workbench supports [scheduled training](docs/studio/contracts/operations.md). Spark jobs can write batch results to Hive for other applications to read.

[Serving and delivery](docs/studio/serving.md)

<details>
<summary><strong>Development and verification</strong></summary>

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

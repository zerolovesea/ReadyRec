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

[![Movie recommendations in ReadyRec](docs/examples/demo.png)](docs/examples/README.en.md)

## Quick start

Try the [live demo](https://readyrec.work/#case) with simulated storefront activity. To use your own data, install Studio locally.

### Install from PyPI

Use Python 3.10+ on macOS 12+ or Linux with glibc 2.17+. [ReadyRec](https://pypi.org/project/readyrec/) includes prebuilt wheels for ARM64 and x86-64. You can skip the source checkout, Go and Node.js.

**With pip**, create a virtual environment, install Studio and start it.

```sh
python3 -m venv .venv
source .venv/bin/activate
pip install readyrec
readyrec
```

**With uv**, install Studio in an isolated environment.

```sh
uv tool install readyrec
readyrec
```

`readyrec` starts the workbench and its v3 backend, opens your browser and stores projects in `.readyrec-studio/` under the startup directory. Import the sample movie ratings below to get started. Local training uses the CPU.

Run `uvx readyrec` to try it once. Use `readyrec --help` to list commands and `readyrec version` to check the installed version. The v1/v2 service now starts with `readyrec serve`. See the [command reference](docs/studio/package.md#one-command-for-the-workbench-and-services) for backups, refreshes and Spark operations.

### Run with Docker or from source

Get the source and enter the repository directory.

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
```

**With Docker Compose** you can build and run the app without installing Go or Node.js on the host.

```sh
docker compose up --build -d --wait
docker compose exec -T studio readyrec -url
```

Open the private link printed by the second command. It works once and expires in five minutes. Repeat that command for a new link. Stop the service with `docker compose down`. The named volume keeps your workspace.

**Building from source** requires [Go 1.25+](go.mod), Node.js 24 and npm. Run `scripts/start-studio.command` or double-click it on macOS. To install from this checkout, run `python -m pip install .` in a virtual environment or use `uv tool install .`.

For offline wheels, uvx, Docker mounts and backups, see the [installation guide](docs/studio/install.md) in Chinese.

## Movie recommendations

The [sample project](docs/examples/README.en.md) includes 2,400 ratings from 120 viewers across 60 movies.

Import [ratings.csv](docs/examples/ratings.csv), count ratings of four stars or more as likes, and select content-based retrieval (内容召回). Set the list length to three. ReadyRec uses each viewer’s favorite genres and movie popularity to pick three films they haven’t rated.

![Selecting content-based retrieval and setting the list length](docs/examples/model.png)

Viewer `U101` gave four or five stars to all five dramas they rated. Their list included three other dramas. The [export](docs/examples/README.en.md#export-recommendations) contained 360 recommendations, three per viewer.

## Data sources and features

Import CSV and Excel files or read from MySQL, PostgreSQL, ClickHouse, DuckDB, bounded tables via Flink SQL Gateway, and authorized Hive tables. [Supported data sources](docs/studio/connections.md)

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

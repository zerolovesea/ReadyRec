<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/ReadyRec-dark.svg">
    <img src="web/public/ReadyRec.svg" width="308" alt="ReadyRec">
  </picture>
</h1>

<p align="center">
  <strong>A local-first workbench for recommender systems and machine learning</strong><br>
  Join tables on a canvas, compare model runs, and deliver predictions from the version you approve.
</p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.25%2B-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go 1.25+"></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Node.js-24-417E38?style=flat-square&logo=nodedotjs&logoColor=white" alt="Node.js 24"></a>
  <a href="docs/studio/pytorch.md"><img src="https://img.shields.io/badge/Models_%26_selectors-38-FAC908?style=flat-square" alt="38 models and selectors"></a>
</p>

<p align="center">
  <a href="https://readyrec.work/">Live demo</a> · <a href="#quick-start">Quick start</a> · <a href="#movie-recommendations">Movie recommendations</a> · <a href="#models-and-compute">Models and compute</a> · <a href="README.md">简体中文</a>
</p>

![A two-tower retrieval model with separate user and item towers and editable training parameters](website/src/screens/03.png)

## Quick start

[Explore the demo](https://readyrec.work/) with fictional movie data. To train on your own data, run ReadyRec locally. **A CPU is enough for your first experiment.** Spark, a GPU and an external database are optional.

Install Git, [Go 1.25+](go.mod), Node.js 24 and npm. The first build downloads dependencies.

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

The launcher opens the workbench in your browser on the loopback interface. Press `Ctrl+C` to stop it. Run the same command to reopen your workspace.

## Movie recommendations

**Which ten unseen movies would you recommend to each viewer?** Compare a popularity baseline with item-based collaborative filtering (ItemCF) on the same ratings.

### 1. Join ratings, users and movies

Review the [MovieLens 100K terms](https://grouplens.org/datasets/movielens/100k/) and download the original ZIP. Stop the service and restart it from the repository root with the path to your archive.

```sh
scripts/start-studio.command -movies "$HOME/Downloads/ml-100k.zip"
```

Create a project, choose the public sample (公开样例) and select **载入 MovieLens**. Start with ratings and check the user and movie keys. Compare the match rate and row counts before confirming the joins.

![The demo joins ratings to viewers and films and shows the match rate and row count](website/src/screens/02.png)

### 2. Train two models on one feature version

In **特征工程**, assign `user_id` to the user, `movie_id` to the item and `timestamp` to event time. Treat ratings of **four stars or higher** as positive. Check the split and save the feature version.

In **模型开发**, select the local CPU and set Top K to 10. Choose **热门召回**, run the preflight check (训练预检) and start training (开始训练). Repeat with **ItemCF 协同**, keeping the feature version and Top K fixed. [Training guide and metrics](docs/studio/contracts/training.md)

### 3. Compare results and export a list

Select both runs in **实验对比**. Compare **Recall** to see how many held-out favorites each model retrieved, **NDCG** to see how high they ranked, and **Coverage** to see how much of the catalog appeared across all lists.

![Example comparison of loss, AUC and other training curves for MLP, FM and logistic regression](website/src/screens/01.png)

Review the evaluation report and sample predictions in **模型仓库**. Approve a version, then open **部署与推理**. Choose file delivery, complete the preflight and review steps, publish, download the lists and check the receipt. The local API can also serve saved predictions. [Serving and delivery](docs/studio/serving.md)

## Models and compute

The [catalog](docs/studio/pytorch.md) includes **38 models and feature selectors**. Select a node to change algorithms. Preflight checks validate inputs, hardware and permissions.

| Runtime | Count | Examples |
| --- | ---: | --- |
| [Local CPU](docs/studio/contracts/training.md) or [Spark CPU](docs/studio/contracts/spark-models.md) | 15 | Popularity, content retrieval, ItemCF, fusion, LR and FM ranking, random forests, K-Means, isolation forest, feature selection |
| [Spark CPU only](docs/studio/spark-graph.md) | 2 | MLP, multi-source retrieval with DNN ranking |
| [Spark and a single PyTorch GPU](docs/studio/contracts/torch-models.md) | 21 | Two-tower retrieval, SASRec, DeepFM, DIN, MMoE, PLE |

- [Connect data](docs/studio/connections.md) from CSV, Excel, cloud sources, MySQL or PostgreSQL. Database connections support SSH tunnels.
- [Compose a pipeline](docs/studio/cascade.md) with multiple retrieval branches, fusion, ranking and reranking. Nodes train sequentially. Once approved, the graph passes candidates between stages during inference.
- [Run cluster jobs](docs/studio/spark-graph.md) on Spark / YARN and verify Hive output with SQL. Check the queue, permissions and destination before submitting jobs.

## Development

[React UI](web/) · [Go services](cmd/) · [Core packages](internal/) · [Spark jobs](warehouse/) · [Website](website/) · [Architecture](docs/studio/architecture.md)

Keep the workspace (`.readyrec-studio/`), personal settings (`.rr-private/`), credentials and receipts out of version control. After source changes, stop the service and run `RR_REBUILD=1 scripts/start-studio.command`.

| Command from the repository root | Purpose |
| --- | --- |
| `make studio` | Build the workbench and backup utility |
| `make check` | Build, run frontend tests, static checks and Go race tests |
| `(cd web && npm run test:studio)` | Test project creation through file download with synthetic data in an isolated workspace using Chrome |
| `(cd website && npm ci && npm run pages)` | Build and check the static website |

Service logos identify their respective providers. Trademarks belong to their owners. See [icon credits](web/src/studio/marks/README.md) and [font and icon licenses](website/public/assets/).

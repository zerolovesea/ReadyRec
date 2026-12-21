# 安装与部署 ReadyRec

执行 `readyrec` 即可同时启动个人工作台和 v3 后端，在本机浏览器中使用。首次使用可打开[商品推荐演示](https://readyrec.work/#case)，或启动后用[电影评分样例](../examples/README.md)走完训练、审批与 CSV 导出。普通本机任务使用 CPU。

| 已有环境 | 建议方式 | 项目位置 |
| --- | --- | --- |
| macOS 12+ 或 Linux（glibc 2.17+），ARM64 或 x86-64，Python 3.10+ | 用 [pip](#pip) 或 [uv](#uv) 从 [PyPI](https://pypi.org/project/readyrec/) 安装 | 启动目录中的 `.readyrec-studio/` |
| 已安装 Docker 和 Compose，含 Windows 的 Linux 容器 | [Compose](#docker-compose) | 命名卷中的 `/data/.readyrec-studio` |
| macOS 或 Linux，已有对应平台的 wheel | [pip](#pip) 或 [uv](#uv) 安装离线包 | 启动目录中的 `.readyrec-studio/` |
| 有 Go、Node.js 和 npm | [本机启动](#本机启动)或从源码用 pip、uv 安装 | 启动脚本使用仓库根目录，已安装的命令使用当前目录 |

从 PyPI 安装预编译包或使用离线 wheel，无需下载源码，也无需安装 Go、Node.js 或 npm。使用 Docker 或从源码运行时，先获取源码并进入仓库根目录。

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
```

## 命令一览

安装后运行 `readyrec --help` 查看全部命令。要查看某个子命令的参数，可执行 `readyrec help studio` 或 `readyrec help serve`。通过源码构建时，将下表中的 `readyrec` 换成 `dist/readyrec`。

| 命令 | 用途 |
| --- | --- |
| `readyrec` 或 `readyrec studio` | 启动个人工作台和后端，`-port` 固定端口，`-data` 选择工作区，`-url` 获取运行中工作台的一次性链接 |
| `readyrec backup`、`readyrec restore` | [备份工作台历史或恢复只读副本](contracts/operations.md#离线备份及只读恢复) |
| `readyrec serve` | 启动[旧版 v1/v2 服务](../../README.local.md#启动旧版工作台)，需要独立数据目录和 `RR_ADMIN_TOKEN` |
| `readyrec server-backup` | [旧版服务备份、导出拒绝记录和恢复](../backup.md)，分别使用 `save`、`ledger` 和 `restore` |
| `readyrec refresh` | [按阶段刷新 v2 课程任务](../refresh.md) |
| `readyrec spark`、`readyrec handoff` | 在已配置的集群上[管理 Spark 作业和交付](../warehouse.md) |
| `readyrec spark-refresh` | [按业务日刷新 Spark 课程任务](../spark-refresh.md) |
| `readyrec version` | 查看安装版本 |

### 从 0.1.0 升级

1. 先停止旧进程。保留已有的 `.readyrec-studio` 目录。使用 Docker 时，保留命名卷，直接按[容器备份与升级步骤](#升级前保存历史)操作。
2. 在新虚拟环境中执行 `pip install readyrec`，或使用 `uv tool install readyrec`。新包仅提供 `readyrec` 一个命令。原环境里的旧包需要用原安装工具单独卸载。
3. 用 `readyrec version` 核对版本，先[备份数据](#升级前保存历史)，再回到原启动目录运行 `readyrec`，或用 `readyrec -data /path/to/.readyrec-studio` 指向已有工作区。运行 v1/v2 服务的脚本需要改用 `readyrec serve`，继续使用独立的服务数据目录。

## Docker Compose

建议使用 Docker Engine 28 或更新版本、支持 `--wait` 的 Compose 和 Linux 容器。首次构建需联网拉取镜像、Go 模块与锁定的 npm 依赖。

```sh
docker compose up --build -d --wait
docker compose exec -T studio readyrec -url
```

在同一台机器的浏览器中打开第二条命令打印的**完整私有链接**。它只能使用一次，5 分钟过期。重新打开时可再次执行第二条命令。链接包含登录凭证，请勿分享、截图或写入日志。只访问裸端口会要求从启动器进入。

- 使用 `docker compose ps` 查看健康状态，使用 `docker compose logs --tail=50 studio` 检查启动失败原因。
- 端口冲突时先执行 `export READYREC_PORT=9876` 再启动。Compose 同步调整宿主机和容器端口，工作台会校验访问时的完整 Host 与 Origin。使用命令给出的 `127.0.0.1` 地址。
- `docker compose stop` 暂停服务，`docker compose up -d --wait` 再次启动。`docker compose down` 删除容器并保留命名卷。**加上 `-v` 会删除工作区。** 更换仓库目录或 Compose 项目名会选用另一个卷。
- 容器内以 UID 10001 运行。数据和临时文件分别写入 `/data` 和 `/tmp`，构建时不会读取宿主机的工作区或私有连接配置。
- 镜像的 `-container` 参数仅用于隔离的容器网络。不要在宿主机上直接使用该参数、启用 host 网络或公开映射端口。按 [Docker 端口发布说明](https://docs.docker.com/engine/network/port-publishing/) 限定宿主机回环地址。请勿将个人版作为公网多人服务。

### 只使用 Docker CLI

以下命令建立独立的命名卷。两种 Docker 方式任选其一。升级已有容器时，请将示例中的 `readyrec-data` 换成原卷名，以便访问已有项目。

```sh
docker build -t readyrec:local .
docker run -d --name readyrec -p 127.0.0.1:8765:8765 \
  -v readyrec-data:/data readyrec:local
docker exec readyrec readyrec -url
```

首次启动未完成时稍候再执行最后一条命令。使用 `docker stop -t 30 readyrec` 停止，`docker start readyrec` 重启。

### 连接数据库

在容器中，`127.0.0.1` 指向容器自身。其他 Compose 服务应使用同网络的服务名。Docker Desktop 上可通过 `host.docker.internal` 访问宿主机提供的数据库，仍需符合数据库的访问策略。请使用只读账号并确认有权保存本机副本。各来源的协议、限额和认证方式见[接入数据](connections.md)。

如要使用 DuckDB，在仓库根目录新建本机专用的 `compose.override.yaml`，将示例中的两个绝对路径换成受信任的数据库目录和**与容器 CPU 架构一致的 Linux DuckDB CLI**。确保 UID 10001 对目录可读、对程序可执行。macOS 或 Windows 的原生可执行文件无法在 Linux 容器中运行。

```yaml
services:
  studio:
    environment:
      RR_STUDIO_DUCKDB_DIR: /sources
    volumes:
      - /absolute/path/to/duckdb-files:/sources:ro
      - /absolute/path/to/linux-duckdb:/usr/local/bin/duckdb:ro
```

重新运行 `docker compose up -d --wait` 后，`/sources/shop.duckdb` 在工作台中填写库名 `shop`。请仅挂载获准读取的文件。镜像默认未附带 DuckDB、集群授权或 SSH 凭据。

## pip

在 macOS 或 Linux 上，使用 Python 3.10+ 创建独立环境，从 [PyPI](https://pypi.org/project/readyrec/) 安装。

```sh
python3 -m venv .venv
source .venv/bin/activate
pip install readyrec
readyrec
```

启动器会打开浏览器。以后回到同一目录执行 `.venv/bin/readyrec`，或用 `readyrec -data "$HOME/.readyrec-studio"` 固定工作区。升级时在已激活的虚拟环境中执行 `python -m pip install --upgrade readyrec`。卸载用 `python -m pip uninstall readyrec`，工作区保留。

也可在已激活的虚拟环境中选择以下安装方式。

- **离线安装**。从 [PyPI 文件列表](https://pypi.org/project/readyrec/#files) 下载对应系统和 CPU 的 wheel，放入单独目录。在该目录执行 `python -m pip install --no-index ./readyrec-*.whl`。如需开发版，可从 [GitHub Actions](https://github.com/zerolovesea/ReadyRec/actions/workflows/wheels.yml) 的成功构建中下载对应的 Artifact 并解压。
- **从源码安装**。在仓库根目录运行 `python -m pip install .`。需要 Go 1.25+、Node.js 24 和 npm。也可用 `python -m pip install "git+https://github.com/zerolovesea/ReadyRec.git"` 从 GitHub 获取源码。

## uv

[uv 工具安装](https://docs.astral.sh/uv/concepts/tools/)会创建独立环境。使用 Python 3.10+，从 PyPI 安装完整的 ReadyRec 命令行工具。

```sh
uv tool install readyrec
readyrec
```

临时试用可运行 `uvx readyrec`。升级已安装的工具时，执行 `uv tool upgrade readyrec`。

### 从已有 wheel 安装

在只放置一个对应平台 wheel 的目录执行。工具包不依赖 Python 运行库，已有兼容解释器时可离线安装。请先确认来源和校验值。

```sh
uv tool install --offline ./readyrec-*.whl
readyrec -data "$HOME/.readyrec-studio"
```

### 从源码安装或直接试用

源码构建需 Go、Node.js 和 npm。首次安装在临时副本中编译前端及 Go 工具。下列命令使用本地源码，无需同名 PyPI 包。

```sh
uv tool install .
readyrec
```

临时试运行可执行 `uvx --from . readyrec`。需要更新时，停止旧进程，在新版本源码根目录执行 `uv tool install --reinstall .`。如命令找不到，使用 `uv tool dir --bin` 查看可执行目录并将它加入 PATH。卸载命令为 `uv tool uninstall readyrec`，用户工作区单独保留。

要为同平台其他机器构建可分发安装包，在源码根目录执行 `uv build --wheel --out-dir dist/wheels`。产物为当前操作系统及架构的 wheel，仅包含统一命令和安装元数据。可用 `python3 scripts/check-studio-install.py` 在临时目录检查已安装版本的页面和一次性登录。

## 维护者发布流程

[官网工作流](../../.github/workflows/pages.yml)检查官网变更，在 `main` 推送后部署到 [readyrec.work](https://readyrec.work/)。[打包工作流](../../.github/workflows/wheels.yml)在 Linux 和 macOS 的两种架构上从源码包构建 wheel，检查包元数据、pip 和 uv 离线安装、工作台启动及登录。可手动运行下载构建产物，手动运行和 PR 均不发布到软件仓库。

1. 在 [PyPI](https://docs.pypi.org/trusted-publishers/adding-a-publisher/) 和 [TestPyPI](https://test.pypi.org/manage/account/publishing/) 分别为 `readyrec` 配置 GitHub Trusted Publisher。所有者为 `zerolovesea`，仓库名为 `ReadyRec`，工作流文件名为 `wheels.yml`。对应 GitHub 环境为 `pypi` 和 `testpypi`，建议限制环境允许的发布分支。无需在仓库存储 PyPI 令牌。
2. 在 `dev` 更新 `pyproject.toml` 的版本号，推送后自动发布到 TestPyPI。首次添加打包配置、新建分支或版本号未变时只构建。
3. 在 `main` 更新为新的三段式正式版本号，如 `0.2.0`。四个平台的检查都通过后，工作流才会向 PyPI 上传这四个 wheel 和一份源码包。`0.2.0.dev0` 这样的开发版不会从 `main` 发布。
4. 正式发布后，四个平台分别从 PyPI 安装刚发布的版本，验证工作台启动、一次性登录和项目读写。重跑时，如果 PyPI 已经有完整的同名文件集，且源码包 SHA-256 与构建一致，则跳过重复上传并重新验证安装。

## 本机启动

准备 [Go 1.25+](../../go.mod)、Node.js 24 和 npm。Go 会按 go.mod 选择工具链。macOS 可双击 [start-studio.command](../../scripts/start-studio.command)，也可执行以下命令。

```sh
scripts/start-studio.command
```

浏览器未自动打开时，在另一个终端从仓库根目录执行 `dist/readyrec -url`。若指定了 `-data`，取链接时需使用同一路径。直接运行已安装的命令时，请从可信目录启动，既有站点配置会从当前目录下的 `.rr-private/` 读取。使用固定工作区可避免切换目录时误以为项目丢失。

按 Ctrl+C 停止。源码更改后用 `RR_REBUILD=1 scripts/start-studio.command` 重建。另可执行 `make studio` 生成 `dist/readyrec`。

## 升级前保存历史

以下命令使用 0.2.0 的工具。请先停止原服务，备份完成前不要在原工作区启动新版本。`readyrec backup` 将历史写入新目录，恢复的副本仅供只读查询。请独立保存输出的摘要，升级与恢复注意事项见[运维手册](contracts/operations.md)。Docker 升级前也应保留原始命名卷。

```sh
# Compose，备份保存在同一命名卷内，另行复制到宿主机
docker compose stop
docker compose build studio
docker compose run --rm --no-deps studio backup -to /data/history-before-update
docker compose cp studio:/data/history-before-update ./history-before-update
docker compose up -d --wait
```

本机安装时，按以下方式备份和恢复。为每次操作选择尚不存在的目标目录。将备份输出的摘要通过独立位置保管，恢复时用它设置 `MANIFEST_SHA256`。

```sh
readyrec backup -from .readyrec-studio -to history-before-update
readyrec restore -from history-before-update -to history-review -sha256 "$MANIFEST_SHA256"
readyrec -data history-review
```

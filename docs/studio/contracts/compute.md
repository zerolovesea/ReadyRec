# GPU 设备登记与模拟调度

「计算与设置」中的**模拟匹配**读取现场管理员准备的静态设备快照。只使用静态总量，没有设备占用、进程、用户名、连接信息和实时空闲量。所有返回中的 `training_enabled` 恒为 false。此接口没有真实任务提交功能，模拟成功不能用于打开训练权限。实际单卡训练使用独立的 [PyTorch GPU 通道](../pytorch.md#部署-gpu-节点)，通过集群接口读取设备状态并验证数值投影授权。两套登记互不授予权限。

## 现场设备描述

启动器运行目录下的 `.rr-private/studio-gpu.json` 仅在本机维护。目录权限 0700，文件权限 0600，禁止符号链接，最大 16 KiB。按设备型号、单卡总显存、驱动版本合并同类设备，记录真实采集时间。只填面向用户的资源名称。不要写入主机名、连接别名、凭据或命令。以下为虚构示例，队列与运行时长都是模拟策略上限，不表示任何真实配额。

```json
{
  "name": "设备组 01",
  "provider": "nvidia",
  "observed_at": "2026-01-01T00:00:00Z",
  "devices": [{"model": "Demo GPU", "count": 2, "memory_mib": 16384, "driver": "550.10.1"}],
  "frameworks": [],
  "exclusive_only": true,
  "max_queue_seconds": 3600,
  "max_run_seconds": 3600
}
```

`provider` 为 nvidia、amd 或 intel。框架可登记 pytorch、tensorflow、jax，未实测保持空列表。显存单位 MiB。各项时间上限为 1 至 604800 秒。每次请求重新读取文件，不触发远程探测。改变文件后需复核并重新登记。

## 项目 API

沿用 Studio 会话和写入保护，路径前缀为 `/v3/projects/{project_id}/compute/gpu`。

| 请求 | 请求体 | 返回 |
| --- | --- | --- |
| GET | 无 | resource、digest、registered、registered_at、message、training_enabled。文件未配置、权限过宽或格式不合法时省略资源与摘要 |
| POST /register | 仅 digest | 返回已登记状态，当前项目保存描述文件的 SHA-256 和登记时间，重复登记同一摘要沿用时间 |
| POST /simulate | 见下 | state、reasons、training_enabled，只有模拟计算，无设备分配或训练副作用 |

```json
{
  "digest": "<读取到的 SHA-256>",
  "device": 0,
  "count": 1,
  "memory_mib": 8192,
  "min_driver": "550.9",
  "framework": "hardware",
  "exclusive": true,
  "queue_seconds": 300,
  "run_seconds": 1200,
  "simulated_wait_seconds": 30
}
```

设备下标从 0 开始。驱动按数字分段比较，空串表示不限。framework 为 hardware 表示仅检查硬件和策略。也可指定已验证的框架。卡数范围为 1 至 1024，单卡显存范围为 1 至 4194304 MiB。模拟等待可为 0，其他时长必须为正数。检查不通过返回 rejected 和原因列表。模拟等待达到排队上限时返回 timed_out。其余返回 matched。快照已变更、设备缺失或当前项目尚未登记返回 409，字段非法返回 422。刷新页面只重读本地快照。

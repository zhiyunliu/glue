# 本地目录注册中心

以本地目录中的 JSON 文件作为只读注册源，实现 `registry.Registrar` 接口，无需运行外部注册中心。适用于本地开发和静态部署。

每个 JSON 文件描述一个服务实例；同一服务的多个实例可以分别存放在不同文件中。服务发现时读取目录，订阅时通过 `fsnotify` 感知文件变化。

## 接入

业务程序空导入适配器：

```go
import _ "github.com/zhiyunliu/glue/contrib/registry/local"
```

在应用配置中指定注册源：

```json
{
  "registry": "local://default",
  "local": {
    "default": {
      "dir": "./services",
      "options": {
        "group": "DEFAULT_GROUP",
        "cluster": "DEFAULT"
      }
    }
  }
}
```

| 配置项 | 说明 |
| --- | --- |
| `dir` | 必填，注册源目录，必须已存在。相对路径基于进程工作目录。 |
| `options.group` | 默认 `DEFAULT_GROUP`。 |
| `options.cluster` | 默认 `DEFAULT`。 |
| `options.clusters` | 可选集群列表；未设置时 `GetClusters()` 返回包含 `cluster` 的列表。 |

`options` 可整体省略，仅用于接口兼容与信息展示，不参与服务过滤。不同环境应使用不同目录。也可通过 `local.New(dir)` 直接创建注册中心。

## 注册源格式

目录布局示例：

```text
services/
  demo-1.json
  demo-2.json
  other.json
```

读取目录直属的所有 JSON 文件，扩展名不区分大小写；忽略子目录和非 JSON 文件，不递归扫描。空目录是有效注册源，表示没有服务。文件名不参与服务名匹配。

每个文件直接存放一个服务实例对象，不包含外层 `services` 数组。例如 `demo-1.json`：

```json
{
  "id": "demo-1",
  "name": "demo",
  "version": "v1",
  "healthy": true,
  "weight": 100,
  "metadata": {"zone": "local"},
  "endpoints": [
    {"service_name": "rpc.demo", "endpoint_url": "grpc://127.0.0.1:9000"},
    {"service_name": "api.demo", "endpoint_url": "http://127.0.0.1:8000"}
  ]
}
```

字段约束：

| 字段 | 说明 |
| --- | --- |
| `name` | 必须非空，也是 endpoint 未指定服务名时的默认值。 |
| `endpoints` | 必须至少包含一个 endpoint。 |
| `endpoints[].service_name` | 用于服务发现匹配；省略或为空时使用实例的 `name`。 |
| `endpoints[].endpoint_url` | 必须是包含协议和主机的地址，例如 `grpc://127.0.0.1:9000`。 |
| `healthy` | 默认查询仅返回值为 `true` 的实例；省略时为 `false`。 |
| `id`、`version`、`weight`、`metadata` | 实例附加信息，查询时保留。 |

## 服务发现

- `GetService` 按 endpoint 的 `service_name` 精确匹配，聚合所有匹配文件中的实例。返回实例仅保留匹配的 endpoint，`Name` 为查询服务名。
- 上述示例可通过 `rpc.demo` 或 `api.demo` 查询；不能仅因实例的 `name` 为 `demo` 就通过 `demo` 查询到它。
- 默认只返回健康实例。使用 `registry.WithHealthyOnly(false)` 可包含不健康实例。适配器不执行主动健康探测。
- `GetAllServicesInfo` 返回 endpoint 服务名的去重、排序列表，包括不健康实例的服务名。
- `Register` / `Deregister` 是只读空操作，不修改文件，也不自动追加当前进程的实例；context 已取消时返回相应错误。

## 变更订阅

`Watch` 使用 `fsnotify` 监听目录内 JSON 文件的新增、写入、删除和重命名，不使用定时轮询。文件事件使用 20 毫秒合并窗口，再重新读取注册源。

- 首次调用 `Next()` 时，已有匹配的健康实例则立即返回，否则等待变化或 context 取消。
- 后续 `Next()` 仅在所订阅服务的健康实例列表变化时返回，其他服务的变化不会直接产生结果。
- 删除文件或将实例设为不健康可移除对应实例；最后一个匹配的健康实例移除后返回空列表。
- `Stop()` 可重复调用，并解除正在等待的 `Next()`；父 context 取消也会解除等待。

## 文件维护

创建注册中心时校验目录内所有 JSON 文件，每次查询重新读取。任一 JSON 文件读取、解析或字段校验失败都会返回错误，不使用旧缓存；即使错误文件属于其他服务，也会影响当前查询。

增加实例时新增 JSON 文件，修改实例时更新对应文件，移除实例时删除文件。建议先写入 `.tmp` 等非 JSON 临时文件，再重命名为目标 JSON 文件，减少读取到写入中间状态的风险。多个文件的更新不是事务操作。

## 从单文件配置迁移

1. 创建注册源目录，将配置中的 `file` 替换为 `dir`，指向该目录。
2. 将原文件 `services` 数组中的每个实例拆分到独立 JSON 文件。
3. 每个文件只保留实例对象，移除外层 `services` 包装；endpoint 使用 `service_name` 和 `endpoint_url` 字段。
4. 需要参与默认服务发现的实例显式设置 `healthy: true`。

旧的 `file` 配置和 `{"services": [...]}` 文件格式不再支持。
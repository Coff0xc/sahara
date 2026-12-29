# 协议能力目录与本机只读模型

管理端的运营报告内展开“协议状态”即可查看能力目录。管理员、审计员和具有 Monitor 权限的服务账户也可以查询 `GET /api/v1/health` 中的 `protocol_catalog` 字段。目录版本和当前中心的构建版本独立列出，客户端列提供已知回归入口和固定依赖版本。实际节点运行状态来自 `readings.nodes` 的现有上报，采集器重启、旧版本未上报以及状态过期均需要按实际证据判断。

HTTP 采集器附带六项合成本机只读模型，用于检查正常 HTTP 客户端取得目录、解析 JSON 和读取文本资源的能力。

在已启动采集器的同一台设备上，访问 `http://127.0.0.1:<HTTP端口>/_sensor/models`。启用 HTTPS 时使用站点已有的证书信任配置。入口返回版本 1 及六个目录地址。模型均直接使用固定测试对象：

| 模型 | 入口 | 正常操作 |
| --- | --- | --- |
| 文件目录 | `/_sensor/models/files/catalog.json` | 解析文件元数据并按内容地址读取示例指南，支持 GET、HEAD、ETag 及单段范围读取 |
| 云服务清单 | `/_sensor/models/cloud/inventory.json` | 解析合成命名空间和服务期望、就绪实例数，支持 GET、HEAD、ETag |
| Docker 容器 | `/_sensor/models/docker/v1.45/containers/json` | 只读容器投影，含镜像、服务和运行状态 |
| Kubernetes 部署 | `/_sensor/models/kubernetes/apis/apps/v1/namespaces/training/deployments` | 核对命名空间、期望副本和就绪副本 |
| 共享目录 | `/_sensor/models/shares/catalog.json` | 读取只读共享项、文件目录及指南 |
| 桌面目录 | `/_sensor/models/desktops/catalog.json` | 读取显示规格、应用和指南引用 |

模型仅接受回环连接，接口范围为固定资源地址。文件内容为内置文本，云数据为内置清单。服务没有宿主文件操作、上传、共享协议或真实云资源管理能力。HTTP 监听器流量包含这些本机读取，请求不会产生访客调查事件。`/_sensor/healthz` 提供本机模型入口和版本信息。已注册 HTTP 节点通过协商上报本机模型统计。旧节点未上报时显示未核实。详见[受管部署说明](swarm-business.zh-CN.md)。

在仓库根目录运行 `go test ./internal/sensor -run '^TestNormalModelsLoopback$' -count=1 -v` 可启动临时回环服务，验证目录解析、缓存、HEAD、单段读取、正常拒绝和观测边界。

## 独立本机协议模型

四个独立命令运行时只绑定 IPv4 回环地址 `127.0.0.1`，使用固定合成数据，不需要站点配置、中心连接或数据库文件。终端按 Ctrl+C 停止服务。

- `sahara serve local-dns --port 15353`。使用支持自定义端口的 DNS 客户端查询 `inventory.sahara.test.` 的 A 记录，将得到文档保留地址 `192.0.2.10`。其他名称返回否定结果。UDP 服务不递归、不转发，也不查询系统解析器。
- `sahara serve local-postgres --port 15432`。使用 PostgreSQL 3.0 简单查询客户端连接 `127.0.0.1:15432`，数据库和用户名为 `demo`，本机模型不要求密码，关闭客户端 TLS。仅提供 `SELECT service, status FROM demo_inventory`，返回两行固定文本。每次会话最长五秒，最多八次查询，其余简单查询得到固定错误，其余协议操作结束连接。
- `sahara serve local-modbus --port 1502` 只读四个 Modbus/TCP 输入寄存器。
- `sahara serve local-mqtt --port 11883` 仅在订阅固定主题后提供一条 MQTT 3.1.1 快照。两项服务的对应读数和协议限制见[工业遥测仿真](industrial-local.zh-CN.md)。

这些服务没有节点心跳，目录中的状态需在启动服务的本机核对。它们不会存储请求、收集密码或执行 SQL，不访问宿主数据库与网络服务。

回归入口为 `go test ./internal/localproto -run '^TestDNSNormalResolver$'`。安装或已有缓存中备齐独立客户端依赖后，设置 `SAHARA_TEST_LOCAL_POSTGRES=1` 再运行 `go test ./internal/localproto -run '^TestPostgresNormalClient$' -v`，测试使用固定版本 `github.com/lib/pq v1.12.3`，仅连接临时回环端口。

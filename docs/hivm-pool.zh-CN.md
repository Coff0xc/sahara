# 高交互隔离资源池

[English](hivm-pool.md)

`sahara-hivm pool` 供专用、获授权的 Linux amd64 KVM 宿主运行合成任务。运营者在任务边界申请租约并记录交接对象摘要。Firecracker 使用逐份验证过的内核和只读根盘。虚拟机没有网卡、vsock 或控制台输入，Firecracker API 关闭。HTTP、SSH 和 MCP 入口独立提供协议层服务。资源池初始关闭，通过目标宿主验收后启用。

## 安装和检查

准备支持 CPU、内存与 PID 控制器的 systemd 和 cgroup v2 宿主。将 `/dev/kvm` 设为 root 所有，并允许独立 KVM 组读写。为资源池设置专用的本机无登录账户和主组。将编译好的 `sahara-hivm` 安装至 `/usr/local/bin`。

在 `/var/lib/sahara-hivm-assets` 放置事先批准的 Firecracker、兼容内核、可启动的合成只读根盘和按需使用的 initramfs。将[配置范例](hivm-pool.md#installation)保存至 `/etc/sahara-hivm/pool.json`。填写专用账户 UID/GID、批准文件路径、小写 SHA-256 摘要和站点预算。配置、制品和父目录均须由 root 所有，且只允许 root 写入，不得经由符号链接。使用支持持久化原子重命名的本地文件系统，预留资源池专用空间。首次初始化前，状态目录 `/var/lib/sahara-hivm` 须不存在。

```sh
sudo sahara-hivm pool check
sudo sahara-hivm pool init
sudo sahara-hivm pool status
sudo install -m 0644 deploy/firecracker/sahara-hivm-pool-reconcile.service /etc/systemd/system/
sudo install -m 0644 deploy/firecracker/sahara-hivm-pool-reconcile.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now sahara-hivm-pool-reconcile.timer
sudo sahara-hivm pool enable
```

随附的定时服务使用默认配置和状态路径。更改路径时同步修改服务参数和路径条件。`check` 核对宿主前置条件和制品大小。分配时逐份核对私有制品副本的摘要，复核 cgroup 实际生效的资源上限，再返回租约。配置摘要随账本固定，变更前先停止新申请和清空旧租约，再留存旧配置与账本并初始化新目录。

## 申请、观察和回退

使用合成任务编号和经过批准的证据摘要。申请示例参见[操作说明](hivm-pool.md#request-inspect-and-retire)。

- `pool request` 返回 `isolated` 租约或带稳定原因码的 `protocol` 决策。预算不足、宿主不可用或并发操作持锁时，使用合适的协议层路径继续任务。将返回的决策存入本任务证据。
- `pool status` 返回站点、开关、隔离状态、拒收计数、租约及生命周期记录。记录使用摘要关联批准的证据对象。宿主记录证明微虚拟机进程存活，合成工作负载和访客事件需要独立的实验记录。
- `pool retire -lease` 回收指定租约。若操作者持有已验证的输出对象，可使用 `-after-sha256` 将摘要与原任务交接关联。
- `pool reconcile` 在重新启动后清理中断、过期或无法核验的租约。清理先移除该租约的可执行文件，以阻止延迟启动，再核对服务与控制组。宿主无法证明 cgroup 已清空并删除暂存目录时会隔离该资源池，拒绝新租约。完成复核后手动执行 `pool enable`。
- `pool disable` 停止接纳并尝试关闭全部租约。核对全部进入 `destroyed` 后停用定时服务并按站点留存程序保全账本。若销毁无法证实，隔离宿主并保持定时复核。

池按并发数、累计预约 vCPU 秒数、访客内存和 VMM 预留内存、制品字节数实施预算，并用 systemd 独立执行租期上限。租约使用申请时长和空闲上限中的较短值，无法续租。每份账本最多 10,000 个租约，到限前安排受控归档。

实时资源池在读取与保存账本时核对生命周期回执顺序，以及尚未释放的承诺总量。终态必须依次具有预约、回收和已核验销毁回执。准备中、运行中、回收中和隔离状态均占用全部预约预算。`pool status` 新增 `reserved` 和 `limits`，按实例数、vCPU、内存、vCPU 秒和制品字节数报告承诺与上限，用于容量核对。宿主复核和租约持久化之后再次检查到期时间，完成核验时已经到期的租约转入回收。发现账本不一致时拒绝操作，保全原始账本并另行核验宿主清理结果。

离线审阅时，将获批准配置及留存账本复制到具有私有权限的本地目录，使用独立留存的账本 SHA-256 摘要：

```sh
sahara-hivm pool review-ledger -config ./review/pool.json -ledger ./review/ledger.json \
  -ledger-sha256 "$retained_digest"
```

该命令与实时资源池共用配置、生命周期和聚合预算校验，输出 `recorded_status` 和 `target_host_verified=false`。它不联系原宿主，也不启动虚拟机。离线案卷验收另核对独立保全的时间顺序和预约历史。真实宿主隔离、来宾运行与销毁仍须实测证据支持。

## 站点验收

在正式启用前，按[验收矩阵](hivm-pool.md#target-host-acceptance)记录候选提交、宿主配置、制品摘要和实测结果。验收覆盖真实 KVM 启动、连续租约间无残留、授权隔离网络内的出站证据、预算耗尽后协议层可用、重启后清理以及高峰分配和销毁耗时。仓库内 Go 测试覆盖状态机、账本和资源配置。真实宿主实验单独签收。

## 从留存协议会话交接

`pool preview-case` 用受信任公钥核验 v2 案卷，筛选指定站点中成功且获批的
HTTP、SSH 或 MCP 只读观测。`pool request-case` 核对人工批准的摘要并沿用池账本
申请一次租约。微型虚拟机通过第二只读磁盘接收任务 ID 和摘要，批准的镜像可运行
`sahara-guest read-case` 读取该输入。通过站点宿主实验核验实际读取、过期回收和跨租约无残留。
[命令和回执范围](hivm-pool.md#bind-a-retained-protocol-session)

预审和申请同时加上 `-replay` 时，新的批准摘要还绑定结构化业务证明。配套镜像
从只读盘恢复批准的资产、权限状态和修订，再把限定的读取回执写入单扇区结果盘。
宿主确认进程停止后重算预期结果。账本先记录匹配、缺失或失配，再清除私有暂存。
仅匹配结果保存摘要。仍需专用 KVM 宿主验收启动、设备顺序、落盘和断电恢复。
[来宾配置与回退](hivm-pool.md#restore-a-scoped-business-read)

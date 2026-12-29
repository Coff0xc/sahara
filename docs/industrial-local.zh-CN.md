# 本机工业遥测仿真

Modbus/TCP 和 MQTT 3.1.1 提供同一条合成产线的固定测量快照，便于核对不同客户端的字段映射、字节顺序和量纲。两者是独立的回环进程，只绑定 127.0.0.1。服务不连接真实设备，不收集凭据，不保存请求，不转发报文，也不向控制中心发送心跳。协议目录仅列出可用能力，实际运行状态需在本机确认。

## 启动与停止

在本机两个终端分别启动所需的服务。可以省略默认端口，也可以用 `--port` 指定 1 至 65535 范围内的空闲端口。按 Ctrl+C 停止对应进程。

```text
sahara serve local-modbus --port 1502
sahara serve local-mqtt --port 11883
```

每个服务一次只处理一个会话，单次会话最长 5 秒。Modbus 每次连接最多接收 8 个请求，MQTT 在连接握手后最多接收 8 个控制报文。结束后至少等待 100 毫秒再接受下一次连接。客户端读完快照即可断开。

## 核对两种客户端的读数

| Modbus 输入寄存器偏移 | MQTT JSON 字段 | 原始整数 | 换算读数 |
| --- | --- | --- | --- |
| 0 | `temp_dC` | 236 | 温度 23.6 °C |
| 1 | `pressure_kPa` | 310 | 压力 310 kPa |
| 2 | `flow_dL_min` | 275 | 流量 27.5 L/min |
| 3 | `level_pct` | 68 | 液位 68% |

### Modbus/TCP

将本机客户端连接到 `127.0.0.1:1502`，选择单元标识 1 和读取输入寄存器功能码 04。从零基偏移 0 连续读取 4 个无符号 16 位寄存器，按高字节在前解码。也可以仅读取上述范围内的连续子区间。

服务仅支持该读取功能。其他有效功能码返回异常 01，包括写操作。地址超出表格范围返回异常 02，数量无效返回异常 03。未知单元或无效报文头会结束连接。

报文格式依据 [Modbus 应用协议 1.1b3 第 6.4 节](https://www.modbus.org/docs/Modbus_Application_Protocol_V1_1b3.pdf#page=16)和 [Modbus TCP/IP 实现指南 1.0b 的 MBAP 说明](https://www.modbus.org/docs/Modbus_Messaging_Implementation_Guide_V1_0b.pdf#page=5)。

### MQTT 3.1.1

将本机客户端连接到 `127.0.0.1:11883`，使用 MQTT 3.1.1 明文 TCP、清洁会话和 1 至 64 字节的 UTF-8 客户端标识，例如 `demo`。不要配置用户名、密码、遗嘱或自动重连。

一次只订阅一个主题 `demo/plant/line1/telemetry`。成功后收到 QoS 0 的订阅确认和一条不保留的 JSON 快照。服务支持心跳请求，不提供周期推送。其他主题和通配订阅返回失败确认。客户端发布、带凭据的连接、持久会话及不支持的报文会结束连接。仅支持剩余长度为单字节的报文。

握手、订阅、确认和快照传输采用 [OASIS MQTT 3.1.1 第 3 章](https://docs.oasis-open.org/mqtt/mqtt/v3.1.1/os/mqtt-v3.1.1-os.html)中的报文格式。

## 本机验证

在仓库根目录运行以下测试。用例在临时回环端口核对完整读数、部分读取、订阅快照、心跳、操作拒绝及会话限制。

```text
go test ./internal/localproto ./internal/app -run '^(TestModbusLocalRead|TestMQTTLocalSubscription|TestIndustrial.*|TestLocalProtocolCLI)$' -count=1
```

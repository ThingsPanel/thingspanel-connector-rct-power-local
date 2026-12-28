# RCT Power 本地只读采集 · TP-819-v2 P042

免费基础读数，ThingsPanel Connector Kit service-go / SDK v1.1.0。用于获授权的本地 RCT Power 逆变器，TCP 8899 proprietary framed protocol，不是 HTTP、Modbus 或其他设备。任务来源同时有 meter/rct-power + curtailer/rct-power，当前交付 **仅 meter 的只读能力；curtailer、限发、充放电控制、策略设置、周期订阅、设备参数写入均不支持**。不发送写命令；只允许固定标准 READ 帧及固定测量 OID，配置不开放任意地址/寄存器。

## 连接配置

候选安装清单 device-connector.yaml / plugin-catalog-entry.example.json，真实镜像及签名由运营方批准，不能用占位 image_id 正式安装。运行服务标识 rct-power-local、内部 HTTP callback 9001、health /health、MQTT ACL 和 SDK runtime identity 由 ThingsPanel 提供。

按 [grid](examples/grid.json)、[pv](examples/pv.json)、[battery](examples/battery.json) 示例选择固定 profile，填写 rct_config JSON：
- host 是单个获授权逆变器域名/IP（无 URL、路径、密码）；port 默认 8899、physical_id 为运营方稳定资产号。只发现已配置设备，不扫描、无自动访问其他主机。
- usage=grid/pv/battery；PV 可设 external_power=true 才读取 S0 外部功率及累计能量；双电池可显式填写 primary_capacity_kwh 与 secondary_capacity_kwh 才读取第二电池 SoC 并按容量加权。未确认硬件能力不要开可选字段。
- interval_seconds 默认 30（5..86400）；timeout_seconds 默认 10（2..45 秒，整批总预算）。建议维持较长周期，避免多接入点并发占用同一真实逆变器；当前基线不验证不同采集 profile 同时访问设备能力。
- 本地协议没有认证和 TLS，必须在设备侧受控隔离 LAN，运营方设置 RCT_ALLOWED_CIDRS 精确目标 /32 或批准网段，托管模式缺失拒绝启动，所有实际解析 IP 必须在允许范围内，禁止向公网暴露 8899 或可达控制网络。设备写凭据不接收、存储或发送。若厂家额外要求认证则暂缓，不能绕过。
- SDK 发现返回 remote_id、固定 device_number（按 usage 与资产号）；地址轮换不改变外部身份。平台 namespaced svc-* 编号另有作用，不覆盖发现号。通过平台授权绑定、每设备 MQTT token 发送，不互换权限。新增/重配/解绑采用 SDK 代际，旧 generation 不能发送。

## 只读点位

| Profile | 实际字段含义与单位 |
|---|---|
| grid | grid_power_w：正取电 / 负向电网送电；import_energy_kwh＝累计负载读取 Wh÷1000；export_energy_kwh＝厂家/固定 evcc 定义负馈电累计 Wh×-0.001；符号不符拒绝该轮 |
| pv | pv_a_power_w、pv_b_power_w、pv_power_w＝A+B（可选 S0 外部 power），pv_energy_kwh＝有效累计 Wh 合计÷1000；联合值要求所有启用读数成功 |
| battery | battery_power_w 保留厂家原始正放电/负充电；charged_energy_kwh、discharged_energy_kwh=CumulativeWh÷1000；soc_pct 0..1×100，如果明确双电池容量，则两个 SOC 按容量加权 |

只有完整同轮所有请求正确，校验命令、长度、CRC、对象匹配及 finite float32 后才生成遥测；响应截断、错 CRC、OID 不匹配、超时、非有限数/非法 SoC/累计符号即整批失败报告离线，不填零、不复用旧读数。observed_at 是采集起始 UTC 时间，不声称设备原始时间。无写指令、无 plant address、无长包/周期订阅或服务扩展。

按公开厂家协议，固件维护时禁止运行本采集。连接后先短时被动检查流量，预读或响应遇到 bootloader magic 停止该轮，延迟后续至少 1 小时；未检测到 magic 不等于验证逆变器非维护。实际生产安装前必须与维护计划互锁，并实测各固件长度、转义与 CRC 变体；未支持的不降级放宽校验。

## 本地测试

```sh
go test -race -v ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/rct-local-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /tmp/rct-local-arm64 .
```

协议编解码测试包含厂家及公开协议文档的只读黄金向量；本地真实 TCP fixture 仅 loopback，拒绝未知 OID 或非 READ，使用模拟数值；实际 SDK HTTP 与 mock 托管对账，每设备 token、故障恢复、解绑；可用本地 mosquitto 时真实 MQTT 线协议。所有测试不得访问真实逆变器。真实 ThingsPanel 官方 v1.4.10、物理机、ACL 及固件差异仍需正式验收。见 [docs/sources.md](docs/sources.md)、[docs/acceptance.md](docs/acceptance.md)、[LICENSE_SCOPE.md](LICENSE_SCOPE.md)。

## 1.0.1 stock compatibility test-only candidate
Approved 1.0.0 source 10846da37cb75047e7c6168bc0d8457e51561255; no functional Go source changes. Image runs UID:GID 65534:65534 for stock v1.4.10 archive metadata. Required operator-approved RCT_ALLOWED_CIDRS has no fixed/default value; exact target network only, /0 rejected. Test branch only, no published marketplace listing, old image tag or production signing changed.

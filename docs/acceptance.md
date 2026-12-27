# P042 阶段验收（2026-12-28）

- 查重：公开可见范围 PASS；Mac 离线，本人授权私有/本地查重仍需恢复后补。没有新建任何远程仓。
- 代码：固定只读 TCP/CRC/转义/对象匹配和 finite decoder，grid/PV/optional S0/battery dual SOC profiles，维护 bootloader 信号停止与退避，禁止任意 OID/写、精确 CIDR/DNS guard，SDK 和 MQTT 复用 P001。
- 模拟测试详情见 test-results.txt；实际本地 loopback TCP fixture 与 SDK、MQTT（如本地 broker 可运行）、黄金向量，不触及任何真实设备。真实平台测试必须独立运行官方 v1.4.10，并实际读取绑定/current/history/online/unbind 再通过。当前未做真实平台或真机。
- 正式发布：NOT PERFORMED。未推源到远程/建仓、未推镜像，未提交资源中心。P042 新增第一方代码许可仍待明确，未链接 LGPL 依赖。公开来源与 vendor 许可证据见 sources.md。
- 重要：curtailer/限发、写入、周期订阅、plant multi-device routing、维护或控制不在只读基线。任务条目中相关控制不能标通过/完成。
- 最新实际结果：Go 1.22.12 Linux amd64，go test -count=1 -race -v ./... PASS 七主要用例及七无效帧子用例（真实临时本地 Mosquitto、独立文档黄金向量、三 profile TCP 读取与失败恢复、bootloader 静默不发请求、网段和配置拒绝、SDK 在线发现/对账/轮换/解绑）。go vet ./... PASS，CGO_ENABLED=0 Linux amd64/arm64 静态 ELF 交叉编译 PASS。未构建容器。

## 2026-12-28 Mac 恢复后复核

原任务清单 TP-819-v2 已逐条核实，此仓的两项来源、编号、免费策略及仓名均一致。已认证 GitHub 组织仓清单及开放 PR 查询、公开资源中心关键词复核均无重复；本机项目目录恢复前无同名项目。全新独立 checkout 核验 bundle SHA256，go test ./... 与 go vet ./... 均通过。当前仅只读 meter 功能，charger/curtailer 控制明确待办；无真机或正式发布验收。

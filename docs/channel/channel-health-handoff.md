# 渠道健康检查交接摘要

**下一步**　使用用户已打开的外部 Google Chrome，核对生产站的渠道与监测策略，配置定时检测并验证实际执行。用户不希望使用内置浏览器。

- [渠道管理](https://tokenaigate.com/channels) · [系统设置 → 请求策略 → 渠道健康检查](https://tokenaigate.com/system-settings/request-policies/health)
- 本地项目 `D:\data\make-money\workspace\new-api`。本次核对的修复版本为 `main` 上的 `ae7aa2bbd`。以接手时的 `git status -sb` 和 `git log -4 --oneline` 为准。未核实线上版本。
- **线上状态未知**。本轮浏览器与 Windows 窗口接口都在启动阶段报错 `CreateProcessWithLogonW failed: 3`，没有读取网页、改生产配置、触发测试或部署。旧截图中的渠道数、重试次数和测试时间不能当成现状。

## 业务目标与已完成工作

用户接入多家上游中转站。每条渠道对应一个上游分组和一个 API Key，每组通常只提供 GPT、Claude 或 Gemini 等一个系列，同站可有多个倍率。目标是按具体模型建池，优先稳定性，可靠性接近时选更快的线路，性能接近再比较成本。老用户尽量保留健康绑定，故障时在权限范围内切到独立备选。

- `545de41e3` 增加了只读渠道健康弹窗。真实 HTTP 文本转发按尝试记录，按渠道、对外模型、映射模型、实际分组、协议和流式状态分行。可看成功率、失败数、重试挽回、成功和失败平均耗时、首帧 P95、最后一次结果和 HTTP 状态。
- `ae7aa2bbd` 修复了 OpenAI 错误帧、仅角色等空流、部分输出后断流、Claude 别名拆分和 Gemini 多候选提前完成。启用无输出免扣时，空流按原规则退款或安全重试。已输出后中断保留结算，禁止拼接重放，不写成功粘性。另修复了定价提示、路由规则、限流、数据库报错及测试环境问题。
- 上轮本地 14 个后端包及 relaykit 独立构建、相关测试通过。SQLite 3.50.4、MySQL 8.0.41、PostgreSQL 16.16 的审计与日志导出测试通过。未验证 ClickHouse 和真实上游。
- **尚未实现**按健康排名选路、模型级熔断和恢复、跨实例持久统计。当前继续使用已有优先级、权重、亲和与重试规则。不要把离线演示当作线上功能。

## 先区分两个入口

| 入口 | 数据来源与验证方式 |
|---|---|
| 渠道管理 → 渠道健康 | 被动采集真实请求，依赖 `perf_metrics_setting.enabled`。弹窗每 30 秒刷新，可看 15 分钟、1 小时或 24 小时。单实例内存最多 32,768 次有效尝试，重启清空。首帧可能只是元数据。主动测试不计入这里的成功率，无样本不代表故障。 |
| 请求策略 → 渠道健康检查 | 主动定时任务 `channel_test`。用系统任务执行记录、渠道最近测试时间、响应时间及状态变化验证。每次每条渠道只选一个测试模型，优先使用指定测试模型，其次取模型列表第一项，缺失时回退到 `gpt-4o-mini`。不能据此判断整组每个模型的健康程度。 |

## Telegram 渠道告警（方案 B 已实现，待部署和配置）

建议先验证群消息，再扩大自动禁用范围。无需切换 Root 通知方式，也无需配置 Webhook 中转。上线时同时发布前端和后端，并包含新增的 [channel_alert.go](../../service/channel_alert.go)。

1. **准备机器人**。如资源告警已有合适的机器人和群，可直接复用。新建时用 Telegram 官方 [@BotFather](https://t.me/BotFather) 的 `/newbot`，把机器人加入私有运维群并允许发消息。在群内向机器人发命令，从自有机器人接收的事件读取 `message.chat.id`，超级群通常以 `-100` 开头。保留现有回调。只在受信任的后台填 Token，避免粘贴到聊天、文档或截图。
2. **独立启用**。打开[性能设置](https://tokenaigate.com/system-settings/operations/performance)，先核对 Telegram 机器人 Token 和 Chat ID，再打开“启用 Telegram 渠道告警”，保存并刷新回读。配置键 `performance_setting.channel_alert_enabled` 默认关闭。无需打开资源告警、性能保护或自动禁用。两个 Telegram 开关共享机器人和接收群，改动接收群也会改变资源告警的去向。保留 Root 原有邮件、Webhook、Bark 或 Gotify 配置。若原 Webhook 已向同一群转发，请先排除重复通知。
3. **核对范围**。经用户同意可点击“发送测试告警”验证群连接。事件验证在测试环境进行，使用测试渠道触发一次自动禁用和一次恢复，核对群消息中的渠道编号、名称、时间和原因。检查重复状态、仅部分 Key 失效、写入失败均不触发群消息。不要为验证故意停用生产渠道。关闭渠道告警开关可单独停止新消息，不影响 Root 原通知。
4. **排障**。先确认整条渠道确实发生自动禁用或恢复，再查服务端日志中的发送失败或队列已满。单次请求失败、手动改状态、每轮巡检完成均不单独触发此功能。消息仅带 HTTP 状态码、余额不足或通用原因，不转发上游原始错误。单实例内存队列容量 2048，等待 0.5 秒合并最多 8 条变更。网络异常、限流和服务器临时错误最多重试 2 次，重试前重新核对开关和目标群。队列溢出时记录日志并在后续消息中提示。管理员可通过 GET /api/performance/stats 的 channel_alerts 查看待发、溢出、失败、重试与合并数量。重启可能丢失待发消息，网络超时后重发可能出现重复。自动恢复在事务内确认渠道仍为自动禁用，保留人工停用。模型级成功率、首帧延迟、独立上游不足和池耗尽告警仍待开发。

[渠道状态写入](../../model/channel.go) · [自动停用和恢复](../../service/channel.go) · [Telegram 发送](../../service/system_metric_alert.go) · [设置页](../../web/src/features/system-settings/maintenance/performance-section.tsx)

## 同批发布的第三方登录改动

Telegram、OAuth 和微信授权成功后，新用户在允许注册时直接建号登录，已绑定用户进入原账号。已启用的二次验证继续生效，原有密码保留。无密码账号如需增加密码，可在账户安全设置中操作。仅绑定微信的用户可用已绑定微信的全新验证码验证身份，已启用的验证器或通行密钥仍按原规则验证。已撤掉两个旧的补密码接口，升级前打开的旧表单需刷新并重新授权。登录机器人和运维告警机器人配置独立。

## 本地验证记录

- 以 [OWASP ASVS 5.0.0](https://github.com/OWASP/ASVS/releases/tag/v5.0.0_release) V6.5.1、V6.5.5 及 [Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[OAuth2](https://cheatsheetseries.owasp.org/cheatsheets/OAuth2_Cheat_Sheet.html)、[MFA](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html) 指南为参考。回归覆盖无密码注册、再次登录、重复回调、注册关闭、登录挑战过期或重复使用、已有验证器与通行密钥、验证期间移除登录提供方。未进行全面合规审计或真实 Telegram 联调。
- 在隔离测试库按 `sqlite`、`mysql`、`postgres` 分别设置 `TEST_SECURITY_DIALECT` 和 `TEST_TASK_DB_DIALECT`，后两种使用专用 `TEST_MYSQL_DSN` 和 `TEST_POSTGRES_DSN`。SQLite 3.50.4、MySQL 8.0.41、PostgreSQL 16.16 均通过第三方注册与渠道状态用例。不要用生产数据库运行测试。
- 前端认证、账户安全和性能设置 20 个测试文件、172 个用例通过。类型检查和变更文件 lint 通过。告警使用模拟发送端，未向真实群发送消息。

```text
go test ./controller -count=1 -v -run 'Test(WeChatReverification|TelegramOAuthLoginAndRegistration|TelegramOAuthRegistrationHonorsGlobalSwitch|WeChatRegistrationDoesNotRequireSeparateRegionConfirmation|OAuthRegistrationPersistsInviter|PasswordlessOAuthLoginRequiresExistingFactor|OAuthLoginLegacyGitHubBindingRequiresAccountEvidence|SecurityLoginRejectsChangedOrExpiredAuthorization/provider_removed)'
go test ./model -count=1 -run 'TestBatchSetChannelTagDatabaseMatrix|TestChannelStatusTransitionDatabaseMatrix' -v
go test ./controller ./model ./service ./router ./common -run 'OAuth|WeChat|Telegram|LoginVerification|LegacyGitHub|SecurityLogin|ChannelAlert|UpdateChannelStatus|ChannelStatusTransition|SystemMetricAlert|PerformanceOption|LogText' -count=1
go test ./router -count=1
cd web
node node_modules/vitest/vitest.mjs run src/features/auth src/features/security src/features/system-settings/maintenance/__tests__/performance-settings.test.tsx
```

## 浏览器操作清单

1. **先记录原值**。确认站点、管理员页面和部署版本。记下定时开关、模式、间隔、并发、全局自动禁用与恢复、耗时阈值、错误规则、重试次数，以及各渠道的状态、测试模型、端点和自动禁用开关。不要复制密钥。确认同一具体模型是否有独立备选，留意只有一条可用线路的模型。
2. **核实成本和范围**。优先用少量代表性文本渠道验证测试模型与协议。排查图片、视频、长推理等昂贵或不适合通用测试的线路。定时探测可能产生真实上游费用。按每轮每条一次估算，每天约为入选渠道数 × 1440 ÷ 间隔分钟数。手动“测试全部”会按全量模式运行，不适合验证小范围策略。
3. **选择模式并保存**。下表是代码定义。若已有合适的自动禁用渠道子集，可先用 `auto_ban_only`。若要求覆盖所有可测渠道且费用与停用风险可接受，选 `scheduled_all`。建议起步每 10 分钟、并发 1，根据实际轮次耗时再调。以上为建议，非线上已配置值。不要为了凑检测范围批量开启自动禁用，也不要顺带修改价格、重试预算、粘性或手动停用状态。
4. **验证闭环**。刷新页面回读设置，等到至少一轮计划任务执行，核对实际测试范围、成功和失败数、自动禁用和恢复数、代表渠道时间戳及备用覆盖。若没有执行，查系统任务开关、运行记录和环境覆盖。真实请求看板单独验证，不靠主动测试填充。
5. **交付与回滚**。给用户列出原值、新值、覆盖和遗漏渠道、首次运行时间、成本估算及异常。若出现误停或费用异常，恢复原定时配置，单独核对已变化的渠道状态。恢复开关不会自动还原渠道状态，保留人工停用。

| 模式 | 实际范围 |
|---|---|
| `scheduled_all` | 主动检查全部非手动停用渠道，含已自动禁用的渠道。 |
| `auto_ban_only` | 主动检查开启了渠道自动禁用且未被手动停用的渠道。 |
| `passive_recovery` | 定时复查已自动禁用的渠道，不主动检测正常渠道，不在该轮新增禁用。 |

**生效条件**　定时开关、间隔、模式和并发分别为 `monitor_setting.auto_test_channel_enabled`、`auto_test_channel_minutes`、`channel_test_mode`、`channel_test_concurrency`，后面三项同属 `monitor_setting`。代码默认关闭，10 分钟，全量，并发 1，允许并发 1～32。正整数 `CHANNEL_TEST_FREQUENCY` 会启用并强制全量及间隔，`CHANNEL_TEST_ENABLED` 随后可覆盖开关。开启检测前核对全局与渠道自动禁用规则，避免慢模型一次超时牵连整条渠道。恢复也受现有规则约束。

**源码与设计**　[定时配置](../../setting/operation_setting/monitor_setting.go) · [系统任务](../../controller/system_task_handlers.go) · [渠道检测](../../controller/channel-test.go) · [设置表单](../../web/src/features/system-settings/request-policies/channel-health-section.tsx) · [真实请求采集](../../pkg/perf_metrics/attempts.go) · [完整方案与进度](model-pool-routing.md) · [离线交互稿](model-pool-prototype.html)

# MealMate 旧版 DeepSeek 联调修复实施计划

**目标**　修复正式 DeepSeek A 链路的事实工具误选、短回复续接、未来用餐意图和过度追问。

**依据**　共享开发 Spec §1.1、后端现有正式聊天流程及 2026-11-27 负责人审批。以正式 HTTP/SSE 入口做可控模型和真实模型验收。保留原认证、预算、忌口、幂等和提交约束。

## 调用链与改动位置

`POST messages → turnExecutor → NewDialogue → loadDialogContext → modelTurn.attempt → SDK 工具回调 → bindSearch / lookupFollowup → SQLite → 原终态事务`。

| 顺序 | 修改位置 | RED → GREEN 验收 |
| --- | --- | --- |
| 1 | `internal/platform/httpserver/legacy_integration_test.go`，复用 `newDialogueRunWithClock` | 先写 D01–D10，执行测试确认旧行为失败。正常推荐和对照已有结果可作为 GREEN 对照。 |
| 2 | `internal/agent/dialog.go` 的 `modelTurn.attempt`、`model.go` 的旧提示及工具描述 | 现有事实读取入口处理确定的菜单事实，模型误选后先经过 Go 守卫，避免进入选餐候选。允许缺省条件的真正选餐照常。关联 D01–D03、D10。 |
| 3 | `internal/agent/legacy_context.go` 的历史恢复与 `dialog.go` 的事实执行 | 从最近已完成 HTTP 轮次恢复未解决事实对象及首次请求 ID。只从可信原话恢复对象，继续时重新查库。短回复、插问、竞争任务、完成与隔离各用正式入口验收。关联 D04–D07。 |
| 4 | `internal/conversation/dialog.go` 的 `RecentDialog` 增加内部时间投影，`legacy_context.go` 和 `dialog_context.go` 保留 A 的日期与餐次 | 按原话及发送时的校园日期解析未来餐次，重复确认时仍绑定同一餐。支持明确改查今天。指定餐厅营业沿用事实工具。关联 D08–D09。 |
| 5 | 共享 Spec、后端 Spec、测试设计及仓库外联调证据 | 同步 A 的语义，保留 B 的现有范围。执行全量与竞态测试、文档/Git 检查，用隔离 SQLite 实测六组真实请求。 |

## 回滚边界

本轮只在当前 `dev/jingxu` 工作树追加补丁，既有暂存区作为基线。回退时只逆向应用本轮文件级补丁，保留已有工作。验证二进制、日志和数据库副本放在仓库外。对照版本仍可使用启动前的联调构建。公开 API、迁移和 React 工作树按审批边界处理。

## 复核重点

事实查询失败与实际零行分开。短回复依赖同会话的明确对象，闭合的任务不会被重新执行。日期更改需要用户原话。未来营业记录采用数据库时段，实际供餐仍明确未知。A 先验收，B 的兼容性随 Phase 1 接入独立验收。

## 联调独立审查跟进

- P1 · 纳入本轮修复及复审。工具返回 `not_executed` 且没有已核实结果时，Go 直接提供澄清。D03 验证模型的候选断言、预算放宽和格式错误均不进入 SSE、历史、定位或重放。
- P2 · 待负责人排期。“帮我选一份午饭，15元以内”在模型正确传参后仍会澄清。处理时分别识别单份要求、餐次和预算，将前置与后置语序纳入 D02。

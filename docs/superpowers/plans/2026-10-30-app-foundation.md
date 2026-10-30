# 前后端工程初始化实施计划

> **For agentic workers:** Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 建立可启动、可测试、可构建的 Go 和 Taro 工程，并接入实际 CI。

**Architecture:** Go 标准库 HTTP 服务提供进程存活检查；Taro React 小程序提供初始页和可注入传输的健康检查客户端。Agent、数据库和身份业务按已有 specs 后续实现。

**Tech Stack:** Go 1.27、Node 24、npm 锁文件、Taro 4.3.1、React 18、TypeScript 5.9。

**Spec:** [共享 Spec](../../specs/开发-spec.md)。本轮仅工程初始化，不变更业务契约；用户已授权直接实施及接入 CI。

## 约束与审查重点

- 不调用真实模型、不接数据库、不加入部署流程。
- 未知路由与错误方法不得误返回健康成功；客户端不能把 HTTP 错误或错误响应体判为成功。
- 本地地址只作开发默认值；真机需可达地址，正式环境需 HTTPS 合法域名。
- 网络请求有超时；前端无服务端密钥。
- npm ci 使用已提交锁文件；三个 CI 作业独立且无条件执行。

## Task 1：Go 工程

- [x] 创建 go.mod、cmd/server、internal/platform/httpserver。
- [x] 先测试 GET /healthz JSON、未知路由 404、错误方法 405，再实现处理器。
- [x] 添加监听地址环境变量、HTTP 超时与信号退出。
- [x] 运行格式、vet、race 测试、构建与真实进程健康检查。

## Task 2：Taro 工程

- [x] 建立 package.json、锁文件、TypeScript/Taro/微信配置。
- [x] 测试健康客户端正常响应、错误状态、错误数据、传输失败，再实现传输适配与初始页面。
- [x] 执行 npm ci、类型检查、Node 单元测试、小程序生产构建；确认 app.json 与页面产物。

## Task 3：CI 与文档

- [x] 增加 Go 与小程序作业，固定官方 Action SHA，配置超时与只读权限。
- [x] 更新根目录、两端 README 与 CI 说明，记录实际能力与未完成事项。
- [x] 本地全套检查及独立复核。提交推送后的 GitHub 三个作业结果在交付消息中记录。

## 执行记录

Go 格式、vet、race 测试、构建通过；实际进程健康请求和 SIGTERM 正常退出通过。小程序 npm ci、类型检查、4 个客户端测试及生产构建通过，产物完整。补充了 Taro React 插件要求的两个 Babel 依赖。独立复核未发现阻塞问题。

沿用当前开发分支；Go CI 选用 1.27 系列最新补丁，本地验证环境为 1.27.1。Node 使用 .nvmrc 锁定。没有新增 Agent/数据库依赖或修改待定业务契约；真机验收仍待执行。

# MealMate Web

目标为 React + TypeScript + Vite 网页。DSH 按 [Web 前端任务](specs/design/tasks.md) 迁移本目录，并在迁移提交中更新运行说明。下列命令对应当前尚可运行的 Taro 骨架。

## 安装与运行

需要 Node 24（版本见 `.nvmrc`）和 npm 11。在本目录执行：

```bash
npm ci
npm run dev:weapp
```

用微信开发者工具导入本目录，`project.config.json` 指向生成的 `dist/`。仓库使用 `touristappid` 占位；个人 AppID 与开发者工具本地设置放入未跟踪的 `project.private.config.json`。游客模式可用能力有限，真机预览需使用有权限的实际小程序 AppID。

启动后端后，点击“检查后端连接”可验证 HTTP 链路。

## 接口地址

默认编译地址是 `http://127.0.0.1:8080`，可在启动或构建命令前覆盖：

```bash
TARO_APP_API_BASE_URL=http://192.168.1.100:8080 npm run dev:weapp
```

换成自己电脑的局域网地址；后端也需监听可达地址。真机上的 127.0.0.1 指手机自身。地址是编译时常量，修改后需重新构建；程序不自动读取 `.env`，示例文件仅说明变量名。

开发者工具本地 HTTP 联调时，可临时勾选“不校验合法域名”选项；正式版本必须配置 HTTPS request 合法域名。仓库默认保留 `urlCheck: true`。网络请求超时为 5 秒；模型密钥不放在小程序环境变量中。

## 检查与构建

```bash
npm run typecheck
npm test
npm run build:weapp
```

测试使用 Node 内置测试框架及其 TypeScript 类型擦除能力，不安装额外测试运行器。当前覆盖健康检查的正常响应、HTTP 错误、错误数据与网络异常。生产构建输出在 `dist/`，CI 检查 app 与页面产物。

构建成功不等同于微信开发者工具或真机验收；本轮尚未执行真机测试，不上传微信、不发布版本。

## 目录与协作

- `config/`：Taro 构建配置。
- `src/pages/`：页面。
- `src/services/`：平台请求适配、健康契约与单元测试。
- `specs/`：前端需求、状态、任务与测试设计。

Jingxu 负责页面设计验收，DSH 负责 Web 前端实现与接口对接。

开发依据：[共享 Spec](../docs/specs/开发-spec.md)、[开发分工](../docs/开发分工.md)、[前端 Specs](specs/README.md)。

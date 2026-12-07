# CI 使用说明

每次向任意分支 push 或创建、更新 PR，GitHub Actions 都会运行 CI。相同事件、分支的旧运行会被取消；仅打 tag 不触发本工作流。

## 三个检查作业

下表记录当前工作流。前端已迁移到 React + Vite，第三个作业执行类型检查、单元测试、生产构建和 dist/index.html 及其静态资源检查。

| 作业 | 内容 | 超时 |
| --- | --- | --- |
| Repository checks | 文档检查器测试、本地文件链接、JSON 示例、代码围栏、Git 全树空白检查 | 10 分钟 |
| Go test and build | Go 1.27 最新补丁、gofmt、go vet、go test -race、构建服务二进制 | 15 分钟 |
| Web test and build | Node 版本文件、npm ci、TypeScript 检查、单元测试、Vite 生产构建及 dist 产物检查 | 20 分钟 |

三个作业无条件执行，不因为代码未变化而跳过。应用检查通过仅表示当前工程与已有测试通过，不代表未实现的业务已完成，也不替代桌面或手机浏览器验收。

文档扫描仅针对 Git 跟踪文件，检查行内链接与图片的本地文件是否存在；支持中文、URL 编码及一级括号路径。外部网址、标题锚点、引用式链接及复杂 Markdown 语法不在范围内。说明性代码块及行内代码中的示例链接跳过；新文件须先 git add。

## 本地检查

仓库根目录（Python 3.10+，仅标准库）：

```bash
python3 -m unittest discover -s scripts/ci -p 'test_*.py' -v
python3 scripts/ci/check_docs.py
git diff --check "$(git hash-object -t tree /dev/null)"
```

后端目录：

```bash
test -z "$(gofmt -l .)"
go vet ./...
go test -race ./...
go build -o bin/mealmate-server ./cmd/server
```

Web 前端目录：

```bash
npm ci
npm run typecheck
npm test
npm run build
npm run check:build
```

本地空白检查使用已跟踪的工作区内容，CI 检查提交 HEAD。两端环境与启动说明见 [后端 README](../hkustgz-mealmate-server/README.md) 和 [前端 README](../hkustgz-mealmate-web/README.md)。

## 查看结果

1. push 功能分支后，打开仓库 **Actions → CI**，选择对应提交。
2. 点击失败作业，展开具体步骤查看日志；文档错误输出路径和行号。
3. 修正后再次 push，自动重新检查。在 PR 的 Checks 区域也可查看结果。

手动入口为 **Actions → CI → Run workflow**，需要工作流已存在于默认分支。CI 不需要 Secrets、服务器或真实模型。

团队约定三个作业通过再合并。工作流本身不会强制禁止合并；后续可按账户方案支持情况，将三个作业设置为仓库必需检查。当前没有修改仓库合并规则。

## 后续扩展

- 后端加入第三方依赖时提交 go.sum，再启用 setup-go 依赖缓存；当前只有标准库。
- 前端新增测试文件须同步 npm test 的 glob 入口，使其确实执行；引入 lint 工具后增加对应 CI 步骤。
- Python 数据管道建立实际脚本与依赖后，再接入离线样本校验。
- CI 使用 contents: read，官方 Action 固定 SHA，checkout 不保留凭据；Node/npm 依赖使用版本文件与锁文件，Go 1.27 系列获取最新补丁。

本阶段不创建镜像、不访问服务器、不上传微信版本。参考部署指南的 tag 发版流程在后续 CD 阶段适配。

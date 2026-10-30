# CI 使用说明

每次向任意分支 push 或创建、更新 PR，GitHub Actions 都会运行 `CI / Repository checks`。相同事件、分支的旧运行会被取消；单次检查最多运行 10 分钟。仅打 tag 不触发本工作流。

## 当前检查

- 文档检查器自身的回归测试。
- Git 跟踪的 Markdown 文件内，行内链接与图片的本地文件是否存在；支持中文、URL 编码及一级括号路径。
- 标记为 `json` 的围栏代码块是否为合法 JSON，以及代码围栏是否闭合。
- 整个已提交文件树的 Git 空白检查，例如行尾空格、冲突标记及文件末尾多余空行。

外部网址可用性、标题锚点、引用式链接及复杂 Markdown 语法不在当前检查范围。说明性代码块及行内代码中的示例链接跳过；新文件须先 `git add` 才会参与文档扫描。

当前仓库还没有 Go/Taro 应用，绿色状态仅表示以上检查通过，不表示应用测试或构建通过。

## 本地运行

在仓库根目录使用 Python 3.10 或更新版本（仅标准库，无需安装依赖）：

```bash
python3 -m unittest discover -s scripts/ci -p 'test_*.py' -v
python3 scripts/ci/check_docs.py
git diff --check "$(git hash-object -t tree /dev/null)"
```

本地最后一条检查已跟踪的工作区内容，CI 检查提交 `HEAD`。新增文件先暂存，再执行上述检查。

## 在 GitHub 查看

1. 提交并 push 功能分支。
2. 打开仓库 **Actions → CI**，选择对应提交。
3. 点击 **Repository checks** 查看具体步骤；错误文档会输出路径和行号。
4. 修正后再次 push，自动重新检查。在 PR 的 Checks 区域也可以查看结果。

手动运行入口为 **Actions → CI → Run workflow**；该入口需要工作流已存在于默认分支。CI 不需要配置 Secrets 或部署服务器。

团队约定检查通过再合并。工作流本身不会强制禁止合并；如需强制门禁，后续在仓库规则中将 `Repository checks` 设为必需检查，并确认当前账户方案支持私有仓库的相应规则。

## 应用初始化后接入

在创建应用工程的同一个 PR 中补充真实检查，不要用“文件不存在就跳过”代替接入：

| 工程 | 接入条件 | 后续检查 |
| --- | --- | --- |
| Go 后端 | go.mod、选定 Go 版本、实际代码 | 格式检查、go vet、go test、go build；根据驱动配置 SQLite 测试环境 |
| Taro 小程序 | package.json、锁文件、确定包管理器与脚本 | 锁文件安装、类型检查、lint、测试、小程序构建 |
| Python 数据管道 | 依赖文件与实际处理脚本 | 固定依赖、单元测试与数据样本校验 |

检查使用离线 fixtures，不依赖真实用户数据或在线模型。CI 权限为 `contents: read`，checkout 使用固定版本 SHA 且不保留凭据。

本阶段不创建镜像、不推送 GHCR、不访问服务器、不上传微信版本。参考部署指南中的 tag 发版流程在后续 CD 阶段适配；MealMate 使用 SQLite 与小程序，不复制原项目的 MySQL 或服务器配置。

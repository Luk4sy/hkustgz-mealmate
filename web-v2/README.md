# MealMate V2 Web

MealMate V2 的桌面优先 Web 前端：以对话为中心的 AI 用餐助手，配合不经过 AI 的餐厅/菜品检索。

默认演示模式使用虚构餐厅、菜品和价格，页面会显示「演示」标记。HTTP 模式接入 Backend V2 的本地会话、运行、结果卡片和历史恢复。协议见 [适配器契约](docs/adapter-contract.md)。原有的 V1 前端位于 [hkustgz-mealmate-web](../hkustgz-mealmate-web)。

## 运行

需要 Node 24 和 npm 11（见 `.nvmrc`）。

```sh
cd web-v2
npm ci
npm run dev        # http://127.0.0.1:5174
npm run typecheck
npm test
npm run build && npm run check:build
npm run preview    # http://127.0.0.1:4174，预览构建产物
```

默认启动浏览器内的演示适配器。要连接已运行的本地 Backend V2 Catalog 服务，在同一个 shell 里执行：

```sh
export VITE_MEALMATE_ADAPTER=http
export MEALMATE_V2_PROXY_TARGET=http://127.0.0.1:18187
export MEALMATE_V2_DEV_TOKEN="$(cat "$MEALMATE_LOCAL_TOKEN_FILE")"
npm run dev -- --host 127.0.0.1 --port 5175 --strictPort
```

先将 `MEALMATE_LOCAL_TOKEN_FILE` 指向保存后端开发令牌的本机文件。浏览器访问 [127.0.0.1:5175](http://127.0.0.1:5175/)。Vite 开发服务器通过同源代理发送 `/api/v2` 请求，并在服务端附加令牌。开发令牌使用无 `VITE_` 前缀的环境变量。跨站和缺少同源 Origin 的写请求返回 403。

HTTP 模式支持会话列表和历史、新会话、连续完成的对话 Run、进度与推荐卡、取消和中断恢复，以及 Phase 3 Catalog 的发现、餐厅详情与分页菜单、菜品详情（见[适配器契约](docs/adapter-contract.md) 第 6 节）。只做目录联调时，`MEALMATE_V2_PROXY_TARGET` 指向 Phase 3 服务（后端交接文档中的端口为 8093）。个人资料、删除会话、结构化实体附件和在运行中追加输入仍待连接。HTTP 模式下，聊天卡片的菜名和图片打开菜品详情（带推荐的规格 `?variant=`），餐厅名称打开餐厅详情。聊天卡片上的「加入对话」仍只在演示模式出现。生产部署需要自己的同源 API 与身份实现。

## 页面

| 路由 | 页面 | 优先级 |
| --- | --- | --- |
| `#/` | 首页：自然语言输入、助手身份、检索入口 | P0 |
| `#/agent`、`#/agent/{id}` | AI 助手工作区：消息流、执行进度、推荐卡、餐厅列表、对比表、条件栏、上下文 chip、停止/重试 | P0 |
| `#/explore` | 发现：餐厅/菜品检索、分类、校内外、按收录时段营业、价格上限（条件见下文） | P1 |
| `#/restaurants/{id}` | 餐厅详情与菜单 | P1 |
| `#/dishes/{id}` | 菜品详情、规格与价格 | P1 |
| `#/profile` | 账号、偏好、忌口、语言、对话记录 | P2 |

使用 hash 路由，因此 `vite preview` 或任何静态托管都不需要配置重写规则，也不需要新增依赖。

### 发现页的 URL 状态

发现页的查询条件全部放在 URL 里，所以刷新、从详情页返回、复制链接都能还原同一个列表：

| 参数 | 含义 | 生效的标签页 |
| --- | --- | --- |
| `tab=dishes` | 菜品标签页，缺省为餐厅 | — |
| `q` | 搜索词，按「搜索」或回车后才写入 | 两者 |
| `category` | 分类（演示数据）或菜单分类 | 两者 |
| `campus=on_campus\|off_campus\|unknown` | 校内 / 校外 / 未标注 | 餐厅 |
| `open=1` | 只看按收录时段营业的 | 餐厅 |
| `max` | 价格上限（元），正数，最多两位小数 | 菜品 |

- 非法的参数值按「未设置」处理，不报错。切换标签页时，另一个标签页的条件保留在 URL 里，切回来仍然有效。
- 改筛选条件用 `history.replaceState` 替换当前记录，所以浏览器「后退」会离开发现页，而不是一步步撤销筛选。
- 已加载的分页列表在内存里保留 10 分钟（最多 12 组查询）。从详情页返回时直接显示已加载的页，并恢复滚动位置。刷新页面会保留筛选条件，但列表从第一页重新请求。
- 详情页的「返回」：上一条记录是应用内页面时等同浏览器后退；直接打开详情页时，回到本次会话最后一次看到的发现列表。
- 「跳到主要内容」只移动焦点，不改变路由。

## 目录

```text
src/
  app/          App、路由（hash）
  pages/        页面
  components/
    layout/     侧栏、外壳
    agent/      Composer、执行进度、消息流、条件栏、上下文 chip
    recommendation/  菜品卡、餐厅列表、对比表
    catalog/    详情页操作（问 AI、加入对话）
    common/     图标、价格、状态、空/错/加载态
  contracts/    V2 领域类型与运行事件（UI 契约）
  adapters/
    types.ts    适配器接口（唯一的后端边界）
    demo/       演示数据与演示助手（明确标注 demo）
    http/       Backend V2 会话/Run 适配器与 V1 映射
  state/        会话状态（reducer + Provider）、事件归并
  i18n/         中文 / English 文案
  services/ types/ features/   从 V1 复制的通用 HTTP/SSE/契约解析与工具，以及它们的测试
  styles/       设计 token 与样式
```

## 设计约定

- 餐厅 Logo 是静态展示资源，放在 `src/assets/restaurant-logos/`，文件名为 Catalog 餐厅 ID，支持 PNG 和 JPG。缺图或读取失败时显示店铺图标。
- 配色取自品牌 Logo（`src/assets/brand/mealmate-logo.png`），变量集中在 `src/styles/tokens.css`：暖奶油底色、浅暖白卡片、深棕灰正文。珊瑚红是唯一的动作色，用于主要按钮、当前选中和键盘焦点；按钮用更深的红（`--primary`），白字对比度不低于 4.5:1。叶绿、金黄只做装饰；成功、提醒、错误和营业状态保留各自的颜色、文字和图标。
- 品牌元素只出现在少数位置：侧栏完整 Logo、手机顶栏的角色头像加 MealMate 名称、首页和新对话欢迎区的角色插图、助手消息的小头像，以及空状态的饭碗。网页图标用角色头像。
- `mealmate-logo.png` 是原图，不直接上页面。页面用的是从原图派生的小尺寸文件：`mealmate-logo-sm.png`（256px，侧栏）、`mealmate-mascot.webp`（去掉字标的角色，560px）、`mealmate-icon.png`（角色头部，96px，头像和网页图标）。星光和饭碗是按原图颜色重画的 SVG，在 `components/common/BrandArt.tsx`。
- 所有结果都出现在消息流里，没有单独的结果面板。
- 执行进度只显示四个面向用户的阶段和工具摘要，不展示模型推理。
- 未知值显示为未知。价格未知的菜不满足预算，数据无法证明的条件标为「未确认」。
- 条件栏中的修改会作为一条普通的追问消息发出，没有隐藏的表单状态。
- HTTP 流断开后用游标续读并查询已提交的 Run。结果仍不确定时，可手动查询，未确认受理的请求可用原编号重试。
- 聊天结果只带营业状态（`hours_state`，可能缺失）。餐厅卡片按餐厅 ID 从 Catalog 补查「收录营业时间」，同一页面内同一家店只请求一次，失败时卡片保持原样。从历史记录恢复的卡片标注「当前目录收录」，因为时段来自现在的目录，而不是生成推荐时的目录。
- 聊天菜卡的图片是正方形缩略图（桌面 112px，手机 88px），图片在左、文字在右，整道菜可见。目前的源图约 210–250px，放大展示会发虚。
- 断点：聊天菜卡在桌面为两列（只有一张时单张），640px 以下单列；900px 以下侧栏变为抽屉。

## 截图

以下截图来自 2026-11-29 本地 `vite preview` 构建产物，用无头 Chromium 拍摄。数据全部为演示数据，没有在真机上测试。

| 页面 | 截图 |
| --- | --- |
| 首页 | [home.jpg](docs/screenshots/home.jpg) |
| 工作区 · 菜品推荐卡 | [agent-dish-cards.jpg](docs/screenshots/agent-dish-cards.jpg) |
| 工作区 · 对比表 | [agent-comparison.jpg](docs/screenshots/agent-comparison.jpg) |
| 工作区 · 餐厅列表 | [agent-restaurants.jpg](docs/screenshots/agent-restaurants.jpg) |
| 工作区 · 已停止 / 失败 | [agent-failed-cancelled.jpg](docs/screenshots/agent-failed-cancelled.jpg) |
| 工作区 · English | [agent-english.jpg](docs/screenshots/agent-english.jpg) |
| 发现 | [explore.jpg](docs/screenshots/explore.jpg) |
| 餐厅详情 | [restaurant-detail.jpg](docs/screenshots/restaurant-detail.jpg) |
| 菜品详情（价格未知） | [dish-detail.jpg](docs/screenshots/dish-detail.jpg) |
| 我的 | [profile.jpg](docs/screenshots/profile.jpg) |
| 手机 390px（首页、抽屉、卡片、对比、发现、餐厅） | [mobile-390.jpg](docs/screenshots/mobile-390.jpg) |

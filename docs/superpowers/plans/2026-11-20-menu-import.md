# 从最终菜单工作簿导入 SQLite 的实施计划

> 执行时使用 Superpowers executing-plans 或 subagent-driven-development。按最新分工，首版导入由 Jingxu 实现并验收。

**目标**：一次命令将工作簿原子导入 restaurant、food，并可安全重跑。依据为[菜单字段设计](../specs/2026-11-20-menu-storage-design.md)和[建表 SQL](../../../hkustgz-mealmate-server/migrations/001_menu.sql)。分支交接时先确保两份文件在执行分支可用。

**技术**：Python、SQLite 标准库；建议使用 openpyxl 只读解析 xlsx。文件放在 pipeline/。工作簿路径作为参数，运行数据库及个人路径不入库。

## 1. 读取和校验

- [ ] 在 pipeline/test_import_menu.py 中用临时工作簿构造三张业务表“餐厅信息”“菜单明细”“待核对”。写测试覆盖表头缺失、重复菜品编号、引用未知餐厅或问题指向未知菜品，期望报出表名、行号或缺失列名。
- [ ] 运行 `python3 -m unittest discover -s pipeline -p 'test_*.py'`，确认失败来自缺少被测功能。
- [ ] 在 pipeline/import_menu.py 实现 read_menu(path)，按表头映射读取非空行；原始数据与概览只用于对账。按菜品编号汇总核对清单。sha256 从本次读取的文件内容计算。依赖记录在 pipeline/requirements.txt。
- [ ] 重跑测试，要求全部通过。

## 2. 生成可查询的字段

- [ ] 为真实样例和营业边界写测试。F_BF_059 的编号生成 F_BF_059:base，价格 3.50 元，规格“碗”，源行 511；同店同名用不同编号分别保留。校验十进制精度后按元保存 float，未知价格为 null，异常金额报告错误。
- [ ] 为北方家宴午晚餐、中膳周末关闭、整日连续时段、无法解析的时段写用例。建议时段对象固定键 weekdays、start_minute、end_minute、daypart、parse_status；weekday 为 1–7，区间含开始不含结束。保留原文，未知与明确停业分开。
- [ ] 在同一模块实现映射，按字段设计保存来源层级、原值和文件定位。初次 ID 可直接取唯一 code；更新已有记录始终复用数据库 id。只要存在一个未解决的阻断问题就标记 review_hold。输入无可用忌口证据时保留未知。
- [ ] 运行上述 unittest，包括“零价且非菜品”“阻断问题与普通问题并存”“仅缺来源”三个样例。预期暂缓标记分别为 1、1、0。

## 3. 写库与交接

- [ ] 用临时 SQLite 文件测试两次导入、更新菜名和价钱、重复编号、中途写入失败以及新文件缺行。核对原 ID、历史保留和整批回滚。重复导入时不得自动复活已停用记录或覆盖已保留的规格 ID。
- [ ] 实现 import_menu(workbook_path, db_path)，目标为已运行迁移的数据库。每个写连接启用外键，单事务按 code 更新，先写餐厅再写菜品，输出餐厅数、菜品数、规格数、暂缓数和缺行清单。CLI 接受 --workbook 和 --db。
- [ ] 更新 pipeline/README.md，写明先建空库再执行 `python3 pipeline/import_menu.py --workbook "$MENU_XLSX" --db "$MENU_DB"`。运行全套 unittest，再在全新临时库使用最终工作簿导入两遍。
- [ ] 真实数据验收：11 家餐厅、831 道菜、831 个规格、18 道暂缓、813 道进入后续筛选。两次导入后数量与稳定编号一致，外键检查无异常。813 不代表某个用户在某个时刻可推荐的数量。

Jingxu 用 F_BF_059 查回 REST_BF_001、3.50 元和来源；Jingxu 交付导入命令、测试结果及异常摘要。此计划覆盖离线导入，后续 Go 查询复用同一份样例独立验收。

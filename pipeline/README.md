# MealMate 菜单导入

首版由 Jingxu 负责。从仓库根目录运行。使用已确认的菜单整理工作簿，将路径保存到 MENU_XLSX；MENU_DB 指向本地 SQLite 文件。

```sh
python3 -m venv .venv
. .venv/bin/activate
python -m pip install -r pipeline/requirements.txt
export MENU_XLSX="/path/to/副本MealMate-菜单整理.xlsx"
export MENU_DB="hkustgz-mealmate-server/mealmate.db"
```

仅首次创建空库时执行迁移：

```sh
sqlite3 "$MENU_DB" < hkustgz-mealmate-server/migrations/001_menu.sql
```

导入与测试：

```sh
python pipeline/import_menu.py --workbook "$MENU_XLSX" --db "$MENU_DB"
python -m unittest discover -s pipeline -v
```

当前工作簿预期 11 家餐厅、831 道菜、831 项规格、18 道暂缓推荐。命令返回本批数量以及旧库中本次缺失的编号。重新导入按稳定编号更新，缺行保留原数据并列入清单，需人工核对；整批出错时撤销本次写入。导入不修改餐厅与菜品的原启用状态，确认下架需单独停用。已处理疑点以更新后的工作簿为准。原始工作簿和本地数据库不提交。

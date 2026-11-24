import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

from openpyxl import Workbook
from import_menu import import_menu, parse_hours


class ImportTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.file = Path(tmp.name) / "menu.xlsx"
        self.db = Path(tmp.name) / "menu.db"
        migration = Path(__file__).resolve().parents[1] / "hkustgz-mealmate-server/migrations/001_menu.sql"
        self.conn = sqlite3.connect(self.db)
        self.addCleanup(self.conn.close)
        self.conn.executescript(migration.read_text())
        self.book = Workbook()
        self.rest = self.book.active
        self.rest.title = "餐厅信息"
        self.rest.append("餐厅编号 餐厅名称 已有来源 位置（待补） 营业时段（待补） 供应餐次（待补） 采集日期（待补） 最后核验日期（待补） 补充说明".split())
        self.rest.append(["R", "餐厅"])
        self.food = self.book.create_sheet("菜单明细")
        self.food.append("源CSV行号 餐厅编号 菜品编号 菜品名称 价格（元） 分类 规格/份量（原值） 主要食材（原值） 做法（原值） 图片（原值） 来源（原值） 采集备注（原值）".split())
        self.food.append([511, "R", "F", "粥", 3.5, None, "碗"])
        self.issues = self.book.create_sheet("待核对")
        self.issues.append(["菜品编号", "问题类型"])

    def run_import(self):
        self.book.save(self.file)
        return import_menu(self.file, self.db)

    def test_update_hold_and_missing(self):
        self.issues.append(["F", "缺少来源"])
        self.assertEqual(self.run_import()["held"], 0)
        self.conn.execute("update food set active=0")
        self.conn.commit()
        self.issues.append(["F", "非菜品候选"])
        self.food["E2"] = 0
        self.assertEqual(self.run_import()["held"], 1)
        record = self.conn.execute("select variants_json, active from food").fetchone()
        self.assertEqual(json.loads(record[0])[0], dict(variant_id="F:base", name="碗", price_yuan=0.0, active=True))
        self.assertEqual(record[1], 0)
        self.food.delete_rows(2)
        self.issues.delete_rows(2, 2)
        self.assertEqual(self.run_import()["missing_food"], ["F"])

    def test_yuan_price_and_legacy_rows(self):
        self.run_import()
        load = lambda: json.loads(self.conn.execute("select variants_json from food").fetchone()[0])
        self.assertIsInstance(load()[0]["price_yuan"], float)
        self.assertEqual(load()[0]["price_yuan"], 3.50)
        self.conn.execute("update food set variants_json=?", (json.dumps([
            dict(variant_id="F:base", price_cents=350),
            dict(variant_id="F:large", price_cents=1999),
            dict(variant_id="F:unknown", price_cents=None),
        ]),))
        self.conn.commit()
        self.food.delete_rows(2)
        self.run_import()
        self.run_import()
        self.assertEqual([v["price_yuan"] for v in load()], [3.5, 19.99, None])
        self.assertTrue(all("price_cents" not in v for v in load()))

    def test_display_data_and_source_scope(self):
        self.food["G2"] = "份"
        self.food["L2"] = "原采集备注"
        for image in ("商品图在小程序中可见，未导出", "https://example.org/nopic/icon.png", "https://example.org/a.jpg"):
            self.food["J2"] = image
            self.food["K2"] = "小程序（2026-10-19 菜单截图采集，与2026-10-14记录交叉验证）"
            self.run_import()
            url, notes, name, raw = self.conn.execute(
                "select image_url,collector_notes,json_extract(variants_json,'$[0].name'),sources_json from food"
            ).fetchone()
            self.assertIsNone(name)
            self.assertEqual(url, image if image.endswith("a.jpg") else None)
            self.assertIn("原采集备注", notes)
            if url is None:
                self.assertIn(image, notes)
            source, = json.loads(raw)
            self.assertIsNone(source["url"])
            self.assertEqual(source["collected_at"], "2026-10-19")
        self.food["K2"] = "https://example.org/menu"
        self.run_import()
        source, = json.loads(self.conn.execute("select sources_json from food").fetchone()[0])
        self.assertIsNone(source["collected_at"])
        self.assertEqual(source["url"], "https://example.org/menu")

    def test_decimal_yuan(self):
        for value in [0.1, 19.99, 25.0, None]:
            self.food["E2"].value = value
            self.run_import()
            price = self.conn.execute(
                "select json_extract(variants_json,'$[0].price_yuan') from food"
            ).fetchone()[0]
            self.assertEqual(price, value)
        for invalid in [-1, "NaN", "12.345"]:
            self.food["E2"] = invalid
            with self.assertRaisesRegex(ValueError, "无效金额"):
                self.run_import()

    def test_invalid_workbook(self):
        self.food.append([512, "R", "F", "重复", 2])
        with self.assertRaisesRegex(ValueError, "菜单明细"):
            self.run_import()
        self.food.delete_rows(3)
        self.food["B2"] = "unknown"
        with self.assertRaisesRegex(ValueError, "菜单明细"):
            self.run_import()
        self.food["B2"] = "R"
        self.issues.append(["unknown", "缺少来源"])
        with self.assertRaisesRegex(ValueError, "待核对"):
            self.run_import()
        self.rest["A1"] = "错误列"
        with self.assertRaisesRegex(ValueError, "餐厅编号"):
            self.run_import()

    def test_rollback(self):
        self.conn.execute("create trigger reject before insert on food begin select raise(abort,'test'); end")
        with self.assertRaises(sqlite3.IntegrityError):
            self.run_import()
        self.assertEqual(self.conn.execute("select count(*) from restaurant").fetchone()[0], 0)

    def test_variant_collision_rolls_back(self):
        self.run_import()
        self.conn.execute("update food set variants_json=json_insert(variants_json,'$[#]',json(?))",
                          ('{"variant_id":"G:base","name":"大","price_cents":500,"active":true}',))
        self.conn.commit()
        self.food.append([512, "R", "G", "其他", 2])
        with self.assertRaisesRegex(ValueError, "G:base"):
            self.run_import()
        self.assertEqual(self.conn.execute("select count(*) from food").fetchone()[0], 1)

    def test_weekday_scope(self):
        self.assertEqual(parse_hours("午餐 11:00-14:00；晚餐 17:00-20:00(周末不营业)")[1], [6, 7])
        slots, _ = parse_hours("午餐 11:00-14:00；晚餐 17:00-20:00（周三休息）")
        self.assertTrue(all(slot["parse_status"] == "unknown" for slot in slots))

    def test_hours(self):
        slots, closed = parse_hours("午餐 11:00-14:00；晚餐 17:00-20:00（周末不营业）")
        self.assertEqual((len(slots), slots[0]["start_minute"], closed), (2, 660, [6, 7]))
        self.assertEqual(parse_hours("早上8:00-晚上21:00")[0][0]["end_minute"], 1260)
        self.assertEqual(parse_hours("节假日待定")[0][0]["parse_status"], "unknown")

"""Import the MealMate workbook into an initialized local SQLite database."""
import argparse
import hashlib
import io
import json
import re
import sqlite3
from contextlib import closing
from datetime import date, datetime
from decimal import Decimal, InvalidOperation
from pathlib import Path
from urllib.parse import urlsplit

from openpyxl import load_workbook

REST = {"code": "餐厅编号", "name": "餐厅名称", "location": "位置（待补）",
        "hours_raw": "营业时段（待补）", "dayparts_raw": "供应餐次（待补）",
        "source": "已有来源", "notes": "补充说明", "collected_on": "采集日期（待补）",
        "verified_on": "最后核验日期（待补）"}
FOOD = {"code": "菜品编号", "restaurant_id": "餐厅编号", "name": "菜品名称",
        "price": "价格（元）", "portion": "规格/份量（原值）", "source_csv_row": "源CSV行号",
        "category": "分类", "ingredients_raw": "主要食材（原值）", "method_raw": "做法（原值）",
        "image_url": "图片（原值）", "source_raw": "来源（原值）", "collector_notes": "采集备注（原值）"}
BLOCKING = {"非菜品候选", "价格需核实", "疑似下架"}
ALL_DAYS = list(range(1, 8))
RANGE = re.compile(r"(早餐|午餐|晚餐|早上)?\s*(\d{1,2}):([0-5]\d)\s*[-至]\s*(?:晚上)?(\d{1,2}):([0-5]\d)")


def encode(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def parse_hours(raw):
    if not raw:
        return [], []
    raw = raw.replace("(", "（").replace(")", "）")
    closed = [6, 7] if "（周末不营业）" in raw else []
    cleaned = raw.replace("（周末不营业）", "").replace("（周末营业）", "")
    days = [d for d in ALL_DAYS if d not in closed]
    if re.search("周|星期|休息|停业|不营业|工作日|节假日", cleaned):
        return [dict(weekdays=days, start_minute=None, end_minute=None,
                     daypart=None, parse_status="unknown")], closed
    slots = []
    for segment in re.split("[；;]", cleaned):
        matches = list(RANGE.finditer(segment))
        unknown = dict(weekdays=days, start_minute=None, end_minute=None,
                       daypart=None, parse_status="unknown")
        if not matches or RANGE.sub("", segment).strip():
            slots.append(unknown)
            continue
        for match in matches:
            label, h1, m1, h2, m2 = match.groups()
            start = int(h1) * 60 + int(m1)
            end = int(h2) * 60 + int(m2)
            if start >= end or end > 1440:
                slots.append(unknown)
            else:
                slots.append(dict(weekdays=days, start_minute=start, end_minute=end,
                                  daypart=label if label != "早上" else None, parse_status="parsed"))
    return slots, closed


def rows(book, sheet, fields):
    if sheet not in book.sheetnames:
        raise ValueError(f"缺少工作表 {sheet}")
    values = iter(book[sheet].values)
    header = next(values, ())
    for label in fields.values():
        if header.count(label) != 1:
            raise ValueError(f"{sheet}: 缺少或重复列 {label}")
    positions = {key: header.index(label) for key, label in fields.items()}
    for number, cells in enumerate(values, 2):
        if not any(x is not None for x in cells):
            continue
        row = {}
        for key, index in positions.items():
            value = cells[index]
            if isinstance(value, datetime):
                value = value.date()
            if isinstance(value, date):
                value = value.isoformat()
            if isinstance(value, str):
                value = value.strip() or None
            row[key] = value
        yield f"{sheet} 第 {number} 行", row


def web_url(raw):
    if not isinstance(raw, str) or any(ch.isspace() for ch in raw):
        return None
    try:
        parsed = urlsplit(raw)
        if parsed.scheme in {"http", "https"} and parsed.hostname:
            return raw
    except ValueError:
        pass
    return None


def collected_date(raw):
    # A date labeled as collection is distinct from a verification date.
    match = re.search(r"(\d{4}-\d{2}-\d{2})\s*菜单截图采集", raw or "")
    if match:
        try:
            return date.fromisoformat(match[1]).isoformat()
        except ValueError:
            pass
    return None


def sources(scope, code, raw, digest, locator, collected=None):
    ref = f"{digest}/{locator}"
    return encode([dict(source_id=f"{scope}/{code}/{digest}", type="workbook",
                        name=raw or "菜单整理工作簿", evidence_ref=ref,
                        url=web_url(raw), collected_at=collected, scope=scope)])


def index_row(records, row, where):
    code = row["code"]
    if not isinstance(code, str) or not row["name"] or code in records:
        raise ValueError(f"{where}: 编号重复或编号、名称无效 {code}")
    records[code] = row


def price_yuan(value, where):
    if value is None:
        return None
    try:
        amount = Decimal(str(value))
        if amount.is_finite() and amount >= 0 and amount == amount.quantize(Decimal("0.01")):
            result = float(amount)
            if Decimal(str(result)) == amount:
                return result
    except InvalidOperation:
        pass
    raise ValueError(f"{where}: 无效金额 {value}")


def read_menu(path):
    content = Path(path).read_bytes()
    digest = hashlib.sha256(content).hexdigest()
    restaurants, foods = {}, {}
    with closing(load_workbook(io.BytesIO(content), read_only=True, data_only=True)) as book:
        for where, row in rows(book, "餐厅信息", REST):
            index_row(restaurants, row, where)
            slots, closed = parse_hours(row["hours_raw"])
            row.update(hours_json=encode(slots), closed_weekdays_json=encode(closed),
                       sources_json=sources("restaurant", row["code"], row.pop("source"),
                                            digest, where, row["collected_on"]))
        for where, row in rows(book, "菜单明细", FOOD):
            index_row(foods, row, where)
            if row["restaurant_id"] not in restaurants:
                raise ValueError(f"{where}: 未知餐厅 {row['restaurant_id']}")
            if type(row["source_csv_row"]) is not int or row["source_csv_row"] < 1:
                raise ValueError(f"{where}: 源CSV行号无效")
            raw_image = row["image_url"]
            image = web_url(raw_image)
            if raw_image and (not image or "/nopic/" in urlsplit(image).path.lower()):
                row["collector_notes"] = "\n".join(filter(None, (row["collector_notes"], f"图片原值：{raw_image}")))
                image = None
            row["image_url"] = image
            portion = row.pop("portion")
            variant = dict(variant_id=row["code"] + ":base", name=None if portion == "份" else portion,
                           price_yuan=price_yuan(row.pop("price"), where), active=True)
            row.update(variants_json=encode([variant]), workbook_sha256=digest, review_hold=0,
                       sources_json=sources("food", row["code"], row["source_raw"], digest, where, collected_date(row["source_raw"])))
        for where, issue in rows(book, "待核对", {"code": "菜品编号", "type": "问题类型"}):
            if issue["code"] not in foods:
                raise ValueError(f"{where}: 未知菜品 {issue['code']}")
            if issue["type"] in BLOCKING:
                foods[issue["code"]]["review_hold"] = 1
            elif issue["type"] not in {"缺少来源", "同店同名待核对"}:
                raise ValueError(f"{where}: 未识别的问题类型 {issue['type']}")
    return restaurants, foods


def upsert(db, table, row, internal_id):
    # Keys and table names come exclusively from the mappings above.
    columns = ", ".join(row)
    params = ", ".join(":" + key for key in row)
    updates = ", ".join(f"{key}=excluded.{key}" for key in row if key != "code")
    db.execute(f"INSERT INTO {table} (id, {columns}) VALUES (:internal_id, {params}) "
               f"ON CONFLICT(code) DO UPDATE SET {updates}", dict(row, internal_id=internal_id))


def import_menu(workbook_path, db_path):
    restaurants, foods = read_menu(workbook_path)
    uri = Path(db_path).resolve().as_uri() + "?mode=rw"
    with closing(sqlite3.connect(uri, uri=True)) as db, db:
        db.execute("PRAGMA foreign_keys=ON")
        db.execute("BEGIN IMMEDIATE")
        restaurant_ids = dict(db.execute("SELECT code,id FROM restaurant"))
        existing = {code: (fid, variants) for code, fid, variants in
                    db.execute("SELECT code,id,variants_json FROM food")}
        # Convert retained and missing-from-workbook variants in the same transaction.
        for code, (fid, previous) in existing.items():
            variants = json.loads(previous)
            changed = False
            for variant in variants:
                if "price_cents" not in variant:
                    continue
                legacy = variant.pop("price_cents")
                if legacy is not None and (type(legacy) is not int or legacy < 0):
                    raise ValueError(f"{code}: 无效的旧分价格")
                value = None if legacy is None else price_yuan(Decimal(legacy) / 100, code)
                if "price_yuan" in variant and variant["price_yuan"] != value:
                    raise ValueError(f"{code}: 元和分的价格冲突")
                variant["price_yuan"] = value
                changed = True
            if changed:
                converted = encode(variants)
                db.execute("UPDATE food SET variants_json=? WHERE id=?", (converted, fid))
                existing[code] = (fid, converted)
        for code, row in restaurants.items():
            restaurant_ids.setdefault(code, code)
            upsert(db, "restaurant", row, restaurant_ids[code])
        for code, row in foods.items():
            row["restaurant_id"] = restaurant_ids[row["restaurant_id"]]
            fid = code
            if code in existing:
                fid, previous = existing[code]
                variants = json.loads(previous)
                incoming, = json.loads(row["variants_json"])
                for variant in variants:
                    if variant["variant_id"] == incoming["variant_id"]:
                        variant.update(name=incoming["name"], price_yuan=incoming["price_yuan"])
                        break
                else:
                    if variants:
                        raise ValueError(f"{code}: 已有规格与工作簿缺少明确映射")
                    variants.append(incoming)
                row["variants_json"] = encode(variants)
            upsert(db, "food", row, fid)
        duplicate = db.execute("""
            SELECT json_extract(v.value, '$.variant_id') AS variant_id
            FROM food JOIN json_each(food.variants_json) AS v
            GROUP BY variant_id HAVING variant_id IS NULL OR count(*) > 1 LIMIT 1
        """).fetchone()
        if duplicate:
            raise ValueError(f"规格编号缺失或重复: {duplicate[0]}")
        return dict(restaurants=len(restaurants), foods=len(foods),
                    variants=sum(len(json.loads(row["variants_json"])) for row in foods.values()),
                    held=sum(row["review_hold"] for row in foods.values()),
                    missing_food=sorted(existing.keys() - foods.keys()),
                    missing_restaurant=sorted(restaurant_ids.keys() - restaurants.keys()))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--workbook", required=True, type=Path)
    parser.add_argument("--db", required=True, type=Path)
    args = parser.parse_args()
    print(encode(import_menu(args.workbook, args.db)))

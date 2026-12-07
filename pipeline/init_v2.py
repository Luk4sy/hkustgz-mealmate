"""Seed a new MealMate V2 SQLite catalog from the approved offline inputs."""

import argparse
import csv
import hashlib
import io
import json
import os
import re
import sqlite3
import tempfile
from contextlib import closing
from datetime import date
from decimal import Decimal, InvalidOperation, localcontext
from pathlib import Path


# The frozen intake in MealMate-V2-Import-Mapping.md. A changed intake needs
# its own verified digests and approval record.
FROZEN = {
    "source_db_sha256": "4ab1b7f068ba6130ab1573964fbb6d532444b30ef78a547797da5d0510bbed7f",
    "source_inventory_sha256": "3458f969e40fad480802a34c412c21ccec410f86574e422b219a964031deb0b5",
    "inventory_sha256": "b87ee0aff68258d5c7ca5bfdd1681c7b4c6eb49afdd2852b2cedd5b24317f429",
    "source_counts": dict(restaurants=11, foods=831, variants=831, review_hold=18),
    "target_counts": dict(restaurants=11, foods=857, variants=857, review_hold=18),
}
REVIEW_COPY_SHA256 = "c0e68eb0645333abf2246becaaca9b10bb9bf72581028126749224625afe48f9"
FROZEN_APPROVAL_OVERLAY_SHA256 = "6d090ba087da423355878e23c1bac72f90783907c84ee3a09ac604214ea37f36"
APPROVAL_ID = "slice2-phase1-lzlm-double-meals"
LANZHOU_ID = "REST_LZLM_001"
LANZHOU_PRICES = {"LZLM_139": 5800, "LZLM_140": 5400, "LZLM_141": 6500}
PENDING_NOTE = "负责人确认，按双人套餐记录。保留菜单记录，不作为单人正餐。"
STARTING_AT_IDS = (
    {f"F_XLJ_{n:03}" for n in (*range(1, 6), *range(66, 72), 74, 75, 78)}
    | {f"YL_{n:03}" for n in range(91, 104)}
)
REFERENCE_IDS = {f"ZGF_{n:03}" for n in range(11, 45)}

APPLICATION_ID = 0x4D4D4332  # MMC2, separate from the Slice 1 run store.
SCHEMA_VERSION = 1
ROLES = {"main_meal", "staple", "beverage", "snack", "side_dish", "condiment", "non_food", "unknown"}
ITEM_TYPES = {"standalone", "add_on", "combo"}
SERVING_SCOPES = {"single_person", "multi_person", "unknown"}
FEN = Decimal("0.01")
MAX_PRICE = Decimal("92233720368547758.07")
HEX_DIGEST = re.compile(r"[0-9a-f]{64}")
DECIMAL_TEXT = re.compile(r"[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?")
SIDECARS = ("-wal", "-shm", "-journal")

# Column order is part of the catalog digest specified in Import Mapping §3.
RESTAURANT = ("id", "code", "name", "location", "hours_raw", "dayparts_raw", "notes",
              "collected_on", "verified_on", "hours_json", "closed_weekdays_json", "sources_json", "active")
FOOD = ("id", "code", "restaurant_id", "name", "category", "image_url", "collector_notes",
        "source_raw", "aliases_json", "sources_json", "source_food_id", "source_csv_row",
        "workbook_sha256", "meal_role", "item_type", "serving_scope", "review_status",
        "review_note", "review_hold", "active")
VARIANT = ("id", "food_id", "name", "position", "price_fen", "price_basis", "active", "source_variant_id")
TABLES = {"restaurant": RESTAURANT, "food": FOOD, "food_variants": VARIANT}
V1_FOOD = (*FOOD[:10], "source_csv_row", "workbook_sha256", "review_hold", "active", "variants_json")
CSV_FIELDS = {
    "food_id", "restaurant_id", "restaurant_name", "food_name", "original_category", "food_active",
    "review_hold", "confirmed_role", "review_status", "review_note", "variant_count", "variant_id",
    "variant_name", "variant_price_yuan", "variant_active", "variants_json", "restaurant_active",
    "image_url", "collector_notes", "source_raw", "source_csv_row", "workbook_sha256", "sources_json",
}


def digest(payload):
    return hashlib.sha256(payload).hexdigest()


def compact_json(value, *, sort_keys=False):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=sort_keys)


def unique_keys(pairs):
    value = {}
    for key, item in pairs:
        if key in value:
            raise ValueError(f"duplicate JSON key {key!r}")
        value[key] = item
    return value


def invalid_json_number(value):
    raise ValueError(f"non-finite JSON number {value}")


def parse_json(text, label):
    try:
        return json.loads(text, parse_float=Decimal, parse_constant=invalid_json_number, object_pairs_hook=unique_keys)
    except (ValueError, InvalidOperation, TypeError) as err:
        raise ValueError(f"{label}: {err}") from err


def array(text, label):
    value = parse_json(text, label)
    if not isinstance(value, list):
        raise ValueError(f"{label}: expected a JSON array")
    return value


def required_text(value, label):
    if not isinstance(value, str) or not value.strip() or "\x00" in value:
        raise ValueError(f"{label}: expected nonempty text")
    return value


def flag(value, label):
    if type(value) not in (str, int) or value not in ("0", "1", 0, 1):
        raise ValueError(f"{label}: expected 0 or 1")
    return int(value)


def positive_integer(value, label):
    if isinstance(value, str) and re.fullmatch(r"[0-9]+", value):
        value = int(value)
    if type(value) is not int or not 0 < value < 2**63:
        raise ValueError(f"{label}: expected a positive SQLite integer")
    return value


def iso_date(value, label):
    if value is None:
        return
    try:
        canonical = date.fromisoformat(value).isoformat()
    except (ValueError, TypeError) as err:
        raise ValueError(f"{label}: expected YYYY-MM-DD") from err
    if canonical != value:
        raise ValueError(f"{label}: expected YYYY-MM-DD")


def read_csv(payload, label):
    try:
        reader = csv.DictReader(io.StringIO(payload.decode("utf-8-sig"), newline=""), strict=True)
        columns = reader.fieldnames or []
        if len(set(columns)) != len(columns) or not CSV_FIELDS.issubset(columns):
            raise ValueError(f"{label}: missing or duplicate columns")
        records = list(reader)
    except (csv.Error, UnicodeError) as err:
        raise ValueError(f"{label}: invalid CSV: {err}") from err
    indexed = {}
    for row in records:
        if None in row or None in row.values():
            raise ValueError(f"{label}: CSV field count mismatch")
        food_id = required_text(row["food_id"], f"{label}.food_id")
        if food_id in indexed:
            raise ValueError(f"{label}: duplicate food_id {food_id}")
        indexed[food_id] = row
    return columns, indexed


def pending_inventory(payload, expected_hash):
    label = "inventory"
    actual = digest(payload)
    if actual == expected_hash:
        return read_csv(payload, label)[1]
    if expected_hash != FROZEN["inventory_sha256"] or actual != REVIEW_COPY_SHA256:
        raise ValueError("inventory_sha256: input does not match the frozen pending inventory")
    columns, rows = read_csv(payload, label)
    for food_id in LANZHOU_PRICES:
        record = rows[food_id]
        if (record["review_status"], record["confirmed_role"]) != ("confirmed", "unknown"):
            raise ValueError(f"{food_id}: unexpected approved working-copy state")
        record.update(review_status="pending", confirmed_role="", review_note=PENDING_NOTE)
    stream = io.StringIO(newline="")
    writer = csv.DictWriter(stream, fieldnames=columns, lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows.values())
    if digest(stream.getvalue().encode("utf-8-sig")) != expected_hash:
        raise ValueError("inventory_sha256: recovered pending bytes do not match the frozen digest")
    return rows


def price_fen(value, label):
    if value is None or value == "":
        return None
    if type(value) not in (int, str, Decimal) or (isinstance(value, str) and not DECIMAL_TEXT.fullmatch(value)):
        raise ValueError(f"{label}: price_yuan must be an exact decimal")
    try:
        amount = Decimal(value)
        if not amount.is_finite() or not 0 <= amount <= MAX_PRICE:
            raise ValueError(f"{label}: price_yuan out of range")
        with localcontext() as ctx:
            ctx.prec = 21
            cents = amount.quantize(FEN)
            if cents != amount:
                raise ValueError(f"{label}: price_yuan must be an exact number of cents")
            return int(cents.scaleb(2))
    except InvalidOperation as err:
        raise ValueError(f"{label}: invalid price_yuan") from err


def variants(text, label):
    result = {}
    for item in array(text, label):
        if not isinstance(item, dict) or set(item) != {"variant_id", "name", "price_yuan", "active"}:
            raise ValueError(f"{label}: invalid variant fields")
        key = required_text(item["variant_id"], f"{label}.variant_id")
        if key in result:
            raise ValueError(f"{label}: duplicate variant_id {key}")
        if type(item["active"]) is not bool or (item["name"] is not None and not isinstance(item["name"], str)):
            raise ValueError(f"{label}.{key}: invalid variant name or active")
        if item["price_yuan"] is not None and type(item["price_yuan"]) not in (int, Decimal):
            raise ValueError(f"{label}.{key}: price_yuan must be a JSON number or null")
        result[key] = (item["name"] or None, price_fen(item["price_yuan"], label), int(item["active"]))
    if not result:
        raise ValueError(f"{label}: expected at least one variant_id")
    return result


def csv_variants(row, label):
    values = variants(row["variants_json"], label)
    if positive_integer(row["variant_count"], f"{label}.variant_count") != len(values):
        raise ValueError(f"{label}: variant_count mismatch")
    flat_fields = ("variant_id", "variant_name", "variant_price_yuan", "variant_active")
    if len(values) == 1 or any(row[field] for field in flat_fields):
        variant_id, details = next(iter(values.items()))
        if (row["variant_id"], row["variant_name"] or None, price_fen(row["variant_price_yuan"], label),
                flag(row["variant_active"], f"{label}.variant_active")) != (variant_id, *details):
            raise ValueError(f"{label}: flattened variant_id, name, price_yuan or active disagrees with variants_json")
    return values


def sources(text, scope, label):
    values = array(text, f"{label}.sources_json")
    seen = set()
    if scope == "food" and not values:
        raise ValueError(f"{label}: missing source_id")
    for entry in values:
        if not isinstance(entry, dict) or entry.get("scope") != scope or entry.get("type") != "workbook":
            raise ValueError(f"{label}: invalid sources_json entry")
        key = required_text(entry.get("source_id"), f"{label}.source_id")
        required_text(entry.get("evidence_ref"), f"{label}.evidence_ref")
        if key in seen:
            raise ValueError(f"{label}: duplicate source_id {key}")
        seen.add(key)
        iso_date(entry.get("collected_at"), f"{label}.collected_at")
    return values


def validate_restaurant(row):
    label = f"restaurant {row['id']}"
    for column in ("id", "code", "name"):
        required_text(row[column], f"{label}.{column}")
    for column in ("collected_on", "verified_on"):
        iso_date(row[column], f"{label}.{column}")
    flag(row["active"], f"{label}.active")
    sources(row["sources_json"], "restaurant", label)
    days = array(row["closed_weekdays_json"], f"{label}.closed_weekdays_json")
    if any(type(day) is not int or not 1 <= day <= 7 for day in days):
        raise ValueError(f"{label}: invalid closed weekday")
    for slot in array(row["hours_json"], f"{label}.hours_json"):
        if (not isinstance(slot, dict) or not isinstance(slot.get("weekdays"), list)
                or any(type(day) is not int or not 1 <= day <= 7 for day in slot["weekdays"])):
            raise ValueError(f"{label}: invalid hours weekdays")
        start, end = slot.get("start_minute"), slot.get("end_minute")
        if slot.get("parse_status") == "parsed" and type(start) is type(end) is int and 0 <= start < end <= 1440:
            continue
        if slot.get("parse_status") != "unknown" or start is not None or end is not None:
            raise ValueError(f"{label}: invalid hours range")


def check_database(conn, check="quick_check"):
    report = [row[0] for row in conn.execute(f"PRAGMA {check}")]
    if report != ["ok"]:
        raise ValueError(f"SQLite {check}: {report}")
    if conn.execute("PRAGMA foreign_key_check").fetchone() is not None:
        raise ValueError("SQLite foreign_key_check failed")


def check_archive(path, expected_hash):
    if any(os.path.lexists(str(path) + suffix) for suffix in SIDECARS):
        raise ValueError("source database must be a static SQLite snapshot without sidecar journals")
    if digest(path.read_bytes()) != expected_hash:
        raise ValueError("source_db_sha256: source snapshot digest mismatch")


def read_archive(path, expected_hash):
    check_archive(path, expected_hash)
    with closing(sqlite3.connect(f"{path.as_uri()}?mode=ro&immutable=1", uri=True)) as conn:
        conn.row_factory = sqlite3.Row
        check_database(conn, "integrity_check")
        restaurants = {row["id"]: dict(row) for row in conn.execute(f"SELECT {', '.join(RESTAURANT)} FROM restaurant")}
        foods = {row["id"]: dict(row) for row in conn.execute(f"SELECT {', '.join(V1_FOOD)} FROM food")}
    check_archive(path, expected_hash)
    return restaurants, foods


def check_origin(row, old):
    food_id = row["food_id"]
    if row["restaurant_id"] != old["restaurant_id"]:
        raise ValueError(f"{food_id}: restaurant_id does not match the source dish")
    if positive_integer(row["source_csv_row"], f"{food_id}.source_csv_row") != old["source_csv_row"]:
        raise ValueError(f"{food_id}: source_csv_row does not match the source dish")
    if not HEX_DIGEST.fullmatch(row["workbook_sha256"]) or row["workbook_sha256"] != old["workbook_sha256"]:
        raise ValueError(f"{food_id}: workbook_sha256 does not match the source dish")
    if flag(row["review_hold"], f"{food_id}.review_hold") != old["review_hold"]:
        raise ValueError(f"{food_id}: review_hold does not match the source dish")
    if sources(row["sources_json"], "food", food_id) != old["sources"]:
        raise ValueError(f"{food_id}: source_id or evidence_ref does not match the source dish")


def check_restaurant_row(row, restaurants):
    food_id = row["food_id"]
    rest = restaurants.get(row["restaurant_id"])
    if rest is None:
        raise ValueError(f"{food_id}: unknown restaurant_id {row['restaurant_id']!r}")
    if (row["restaurant_name"], flag(row["restaurant_active"], f"{food_id}.restaurant_active")) != (
        rest["name"], rest["active"]
    ):
        raise ValueError(f"{food_id}: restaurant_name or restaurant_active disagrees with restaurant_id")


def validate_archive(restaurants, foods, inventory):
    if inventory.keys() != foods.keys():
        raise ValueError("source inventory food_id set disagrees with the V1 snapshot")
    origins = {}
    variant_ids = set()
    for row in restaurants.values():
        validate_restaurant(row)
    for food_id, old in foods.items():
        record = inventory[food_id]
        check_restaurant_row(record, restaurants)
        required_text(old["code"], f"{food_id}.code")
        old["sources"] = sources(old["sources_json"], "food", food_id)
        old["variants"] = variants(old["variants_json"], f"{food_id}.variants_json")
        if any(not isinstance(value, str) for value in array(old["aliases_json"], f"{food_id}.aliases_json")):
            raise ValueError(f"{food_id}: invalid alias value")
        check_origin(record, old)
        if (record["food_name"], flag(record["food_active"], f"{food_id}.food_active")) != (old["name"], old["active"]):
            raise ValueError(f"{food_id}: source inventory name or active disagrees with the V1 snapshot")
        if list(csv_variants(record, food_id).items()) != list(old["variants"].items()):
            raise ValueError(f"{food_id}: source inventory variant_id or specification facts disagree with the snapshot")
        for key in old["variants"]:
            if key in variant_ids:
                raise ValueError(f"source snapshot: duplicate variant_id {key}")
            variant_ids.add(key)
        for source in old["sources"]:
            key = source["source_id"]
            if key in origins:
                raise ValueError(f"source snapshot: ambiguous source_id {key}")
            origins[key] = old
    return origins, variant_ids


def price_basis(food_id, price, notes, frozen):
    if frozen and food_id in STARTING_AT_IDS:
        if price is None or '价格为"起"' not in notes:
            raise ValueError(f"{food_id}: missing starting price evidence")
        return "starting_at"
    if frozen and food_id in REFERENCE_IDS:
        if price is None or "参考价" not in notes:
            raise ValueError(f"{food_id}: missing reference price evidence")
        return "reference"
    return "listed" if price is not None else None


def map_foods(restaurants, old_foods, origins, old_variant_ids, inventory, frozen):
    foods, specs = {}, {}
    for food_id, row in inventory.items():
        check_restaurant_row(row, restaurants)
        entries = sources(row["sources_json"], "food", food_id)
        parent = origins.get(entries[0]["source_id"])
        if parent is None:
            raise ValueError(f"{food_id}: untraceable source_id {entries[0]['source_id']}")
        retained = food_id in old_foods
        if (retained and parent["id"] != food_id) or (not retained and parent["id"] in inventory):
            raise ValueError(f"{food_id}: source_food_id conflicts with the retained inventory")
        check_origin(row, parent)
        mapped = csv_variants(row, food_id)
        if retained and list(mapped.items()) != list(parent["variants"].items()):
            raise ValueError(f"{food_id}: retained variant_id or specification facts differ from source")
        if not retained and len(parent["variants"]) != 1:
            raise ValueError(f"{food_id}: split requires an explicit source_variant_id mapping")

        role, status = row["confirmed_role"] or None, row["review_status"]
        if (status, role is None) not in {("pending", True), ("confirmed", False)} or (
            role is not None and role not in ROLES
        ):
            raise ValueError(f"{food_id}: invalid confirmed_role/review_status pair")
        active = flag(row["food_active"], f"{food_id}.food_active")
        if active != parent["active"]:
            raise ValueError(f"{food_id}: food_active does not match the source dish")
        foods[food_id] = dict(
            id=food_id, code=parent["code"] if retained else food_id, restaurant_id=row["restaurant_id"],
            name=required_text(row["food_name"], f"{food_id}.food_name"), category=row["original_category"] or None,
            image_url=row["image_url"] or None, collector_notes=row["collector_notes"] or None, source_raw=row["source_raw"] or None,
            aliases_json=parent["aliases_json"] if retained else "[]", sources_json=row["sources_json"],
            source_food_id=parent["id"], source_csv_row=parent["source_csv_row"], workbook_sha256=parent["workbook_sha256"],
            meal_role=role, item_type=None, serving_scope="unknown", review_status=status, review_note=row["review_note"] or None,
            review_hold=parent["review_hold"], active=active,
        )
        for position, (key, (name, price, enabled)) in enumerate(mapped.items()):
            if key in specs or (not retained and key in old_variant_ids):
                raise ValueError(f"{food_id}: duplicate or reused variant_id {key}")
            specs[key] = dict(
                id=key, food_id=food_id, name=name, position=position, price_fen=price,
                price_basis=price_basis(food_id, price, row["collector_notes"], frozen), active=enabled,
                source_variant_id=key if retained else next(iter(parent["variants"])),
            )
    return foods, specs


def apply_confirmed_classifications(entries, foods):
    if not isinstance(entries, list):
        raise ValueError("overlay.confirmed_classifications must be an array")
    fields = {"food_id", "restaurant_id", "item_type", "serving_scope"}
    seen = set()
    for entry in entries:
        if not isinstance(entry, dict) or set(entry) != fields:
            raise ValueError("overlay.confirmed_classifications fields must be food_id, restaurant_id, item_type and serving_scope")
        key = required_text(entry["food_id"], "overlay.confirmed_classifications.food_id")
        restaurant_id = required_text(entry["restaurant_id"], "overlay.confirmed_classifications.restaurant_id")
        if key in seen:
            raise ValueError(f"overlay.confirmed_classifications: duplicate food_id {key}")
        food = foods.get(key)
        if food is None or food["restaurant_id"] != restaurant_id:
            raise ValueError(f"overlay.confirmed_classifications: food_id {key} does not match restaurant_id {restaurant_id}")
        if food["review_status"] != "confirmed":
            raise ValueError(f"overlay.confirmed_classifications: {key} must be an already confirmed inventory row")
        item_type, scope = entry["item_type"], entry["serving_scope"]
        if (not isinstance(item_type, str) or item_type not in ITEM_TYPES
                or not isinstance(scope, str) or scope not in SERVING_SCOPES):
            raise ValueError(f"overlay.confirmed_classifications: invalid item_type or serving_scope for {key}")
        food.update(item_type=item_type, serving_scope=scope)
        seen.add(key)


def apply_overlay(overlay, expected_hash, foods, specs, frozen):
    keys = {"approval_id", "inventory_sha256", "restaurant_id", "items"}
    if (not isinstance(overlay, dict) or set(overlay) - {"confirmed_classifications"} != keys
            or not isinstance(overlay["items"], list)):
        raise ValueError("invalid approval overlay fields")
    required_text(overlay["approval_id"], "overlay.approval_id")
    restaurant_id = required_text(overlay["restaurant_id"], "overlay.restaurant_id")
    if overlay["inventory_sha256"] != expected_hash:
        raise ValueError("overlay.inventory_sha256 does not bind the frozen pending inventory")
    pending = {key for key, row in foods.items() if row["review_status"] == "pending"}
    if frozen and (overlay["approval_id"] != APPROVAL_ID or restaurant_id != LANZHOU_ID or pending != LANZHOU_PRICES.keys()):
        raise ValueError("overlay: unexpected frozen approval identity or pending set")
    apply_confirmed_classifications(overlay.get("confirmed_classifications", []), foods)
    allowed_fields = {"food_id", "meal_role", "item_type", "serving_scope", "review_status"}
    applied = set()
    for item in overlay["items"]:
        if not isinstance(item, dict) or set(item) != allowed_fields:
            raise ValueError("overlay item fields must be food_id, meal_role, item_type, serving_scope and review_status")
        key = required_text(item["food_id"], "overlay.food_id")
        if key not in pending or key in applied or foods[key]["restaurant_id"] != restaurant_id:
            raise ValueError(f"overlay: food_id {key} is duplicate, non-pending, or belongs to another restaurant_id")
        if (not isinstance(item["meal_role"], str) or item["meal_role"] not in ROLES
                or not isinstance(item["item_type"], str) or item["item_type"] not in ITEM_TYPES
                or not isinstance(item["serving_scope"], str) or item["serving_scope"] not in SERVING_SCOPES
                or item["review_status"] != "confirmed"):
            raise ValueError(f"overlay: invalid classification for {key}")
        changes = {field: item[field] for field in allowed_fields - {"food_id"}}
        if frozen:
            spec = specs.get(f"{key}:base")
            if (changes != dict(meal_role="unknown", item_type="combo", serving_scope="multi_person", review_status="confirmed")
                    or spec is None or spec["food_id"] != key or spec["price_fen"] != LANZHOU_PRICES[key]):
                raise ValueError(f"overlay: {key} does not match the approved double-meal record")
        foods[key].update(changes)
        applied.add(key)
    if applied != pending:
        raise ValueError(f"overlay: missing food_id approvals for {', '.join(sorted(pending - applied))}")


def catalog_digest(conn):
    sha = hashlib.sha256()
    for table, columns in TABLES.items():
        sha.update((compact_json([table, columns]) + "\n").encode("utf-8"))
        for row in conn.execute(f"SELECT {', '.join(columns)} FROM {table} ORDER BY id COLLATE BINARY"):
            sha.update((compact_json(row) + "\n").encode("utf-8"))
    return sha.hexdigest()


def counts(restaurants, foods, variant_count):
    return dict(restaurants=len(restaurants), foods=len(foods), variants=variant_count,
                review_hold=sum(food["review_hold"] for food in foods.values()))


def write_catalog(path, tables, manifest):
    schema = Path(__file__).with_name("v2_catalog.sql").read_text(encoding="utf-8")
    with closing(sqlite3.connect(path)) as conn:
        conn.execute("PRAGMA foreign_keys = ON")
        if conn.execute("PRAGMA foreign_keys").fetchone() != (1,):
            raise RuntimeError("SQLite foreign keys could not be enabled")
        try:
            conn.executescript("BEGIN IMMEDIATE;\n" + schema)
            with conn:
                conn.execute(f"PRAGMA application_id = {APPLICATION_ID}")
                conn.execute(f"PRAGMA user_version = {SCHEMA_VERSION}")
                for table, columns in TABLES.items():
                    parameters = ", ".join("?" for _ in columns)
                    conn.executemany(f"INSERT INTO {table} ({', '.join(columns)}) VALUES ({parameters})",
                                     ([row[column] for column in columns] for row in tables[table].values()))
                persisted = conn.execute("""
                    SELECT (SELECT count(*) FROM restaurant), (SELECT count(*) FROM food),
                           (SELECT count(*) FROM food_variants), (SELECT count(*) FROM food WHERE review_hold=1)
                """).fetchone()
                persisted_counts = dict(zip(("restaurants", "foods", "variants", "review_hold"), persisted))
                if manifest["target_counts"] != persisted_counts:
                    raise ValueError("persisted catalog counts do not match the verified ingest")
                manifest["catalog_sha256"] = catalog_digest(conn)
                conn.execute("""
                    INSERT INTO seed_manifest (
                        id, schema_version, source_db_sha256, source_inventory_sha256, inventory_sha256,
                        approved_overlay_sha256, catalog_sha256, source_counts_json, target_counts_json
                    ) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
                """, (manifest["schema_version"], manifest["source_db_sha256"], manifest["source_inventory_sha256"],
                      manifest["inventory_sha256"], manifest["approved_overlay_sha256"], manifest["catalog_sha256"],
                      compact_json(manifest["source_counts"]), compact_json(persisted_counts)))
                check_database(conn)
        except sqlite3.IntegrityError as err:
            raise ValueError(f"catalog schema constraint: {err}") from err


def initialize_catalog(*, source_db, source_inventory, inventory, approval_overlay, target_db, expected):
    """Create a new catalog file and return its manifest. Source files are read-only."""
    source_db = Path(source_db).resolve(strict=True)
    target_db = Path(target_db)
    if os.path.lexists(target_db):
        raise FileExistsError(f"catalog target already exists: {target_db}")
    target_parent = target_db.parent.resolve(strict=True)
    target_db = target_parent / target_db.name
    if any(os.path.lexists(str(target_db) + suffix) for suffix in SIDECARS):
        raise FileExistsError(f"catalog target has existing SQLite sidecars: {target_db}")

    source_csv = Path(source_inventory).read_bytes()
    if digest(source_csv) != expected["source_inventory_sha256"]:
        raise ValueError("source_inventory_sha256: original inventory digest mismatch")
    original = read_csv(source_csv, "source_inventory")[1]
    working = pending_inventory(Path(inventory).read_bytes(), expected["inventory_sha256"])
    overlay = parse_json(Path(approval_overlay).read_bytes(), "approval overlay")
    frozen = expected["inventory_sha256"] == FROZEN["inventory_sha256"]

    restaurants, old_foods = read_archive(source_db, expected["source_db_sha256"])
    origins, old_variant_ids = validate_archive(restaurants, old_foods, original)
    source_counts = counts(restaurants, old_foods, len(old_variant_ids))
    if source_counts != expected["source_counts"]:
        raise ValueError(f"source counts disagree with the frozen inventory: {source_counts}")
    foods, specs = map_foods(restaurants, old_foods, origins, old_variant_ids, working, frozen)
    apply_overlay(overlay, expected["inventory_sha256"], foods, specs, frozen)
    overlay_sha256 = digest(compact_json(overlay, sort_keys=True).encode("utf-8"))
    if frozen and overlay_sha256 != FROZEN_APPROVAL_OVERLAY_SHA256:
        raise ValueError("approved_overlay_sha256: input does not match the approved frozen overlay")
    target_counts = counts(restaurants, foods, len(specs))
    if target_counts != expected["target_counts"]:
        raise ValueError(f"target counts disagree with the frozen inventory: {target_counts}")
    manifest = dict(schema_version=SCHEMA_VERSION, source_db_sha256=expected["source_db_sha256"],
                    source_inventory_sha256=expected["source_inventory_sha256"], inventory_sha256=expected["inventory_sha256"],
                    approved_overlay_sha256=overlay_sha256,
                    source_counts=source_counts, target_counts=target_counts)
    with tempfile.TemporaryDirectory(prefix=".mealmate-v2-seed-", dir=target_parent) as staging:
        database = Path(staging) / "catalog.sqlite"
        write_catalog(database, dict(restaurant=restaurants, food=foods, food_variants=specs), manifest)
        # A same-filesystem hard link publishes the complete file and fails
        # atomically if a concurrent process has already created the destination.
        os.link(database, target_db)
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-db", type=Path, required=True, help="archived V1 database")
    parser.add_argument("--source-inventory", type=Path, required=True, help="original 831-item CSV")
    parser.add_argument("--inventory", type=Path, required=True, help="frozen 857-item CSV or verified working copy")
    parser.add_argument("--approval-overlay", type=Path, required=True, help="approved Meal-Role-Approval-Overlay.json")
    parser.add_argument("--target-db", type=Path, required=True, help="new V2 file in an existing directory")
    args = parser.parse_args()
    try:
        manifest = initialize_catalog(**vars(args), expected=FROZEN)
    except (ValueError, OSError, sqlite3.Error) as err:
        parser.exit(1, f"catalog import failed: {err}\n")
    print(json.dumps(manifest, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()

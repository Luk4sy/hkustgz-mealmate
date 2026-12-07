"""Slice 2 Phase 2 RED contracts for the planned offline catalog initializer."""
import csv
import hashlib
import importlib
import io
import json
import os
import sqlite3
import tempfile
import unittest
from contextlib import closing
from dataclasses import dataclass
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
V1_SCHEMA = ROOT / "hkustgz-mealmate-server/migrations/001_menu.sql"
V2_DOCS = ROOT / "docs/v2"
REVIEW = V2_DOCS / "meal-role-review"
FROZEN_SOURCE_SHA256 = "4ab1b7f068ba6130ab1573964fbb6d532444b30ef78a547797da5d0510bbed7f"
ORIGINAL_CSV_SHA256 = "3458f969e40fad480802a34c412c21ccec410f86574e422b219a964031deb0b5"
PENDING_CSV_SHA256 = "b87ee0aff68258d5c7ca5bfdd1681c7b4c6eb49afdd2852b2cedd5b24317f429"
REVIEW_COPY_SHA256 = "c0e68eb0645333abf2246becaaca9b10bb9bf72581028126749224625afe48f9"
LANZHOU_DOUBLE_IDS = ("LZLM_139", "LZLM_140", "LZLM_141")
PENDING_NOTE = "负责人确认，按双人套餐记录。保留菜单记录，不作为单人正餐。"
WORKBOOK = "a" * 64
FIELDS = (
    "food_id", "restaurant_id", "restaurant_name", "food_name",
    "original_category_id", "original_category", "food_active", "review_hold",
    "suggested_role", "confirmed_role", "review_status", "review_note",
    "suggestion_basis", "variant_count", "variant_id", "variant_name",
    "variant_price_yuan", "variant_active", "variants_json", "restaurant_active",
    "ingredients_raw", "method_raw", "collector_notes", "image_url", "source_raw",
    "source_csv_row", "workbook_sha256", "sources_json",
)


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def file_sha256(path):
    return sha256(path.read_bytes())


def counts(restaurants, foods, variants, review_hold):
    return dict(restaurants=restaurants, foods=foods, variants=variants, review_hold=review_hold)


def read_inventory(path):
    with path.open(encoding="utf-8-sig", newline="") as stream:
        return list(csv.DictReader(stream, strict=True))


def inventory_bytes(rows):
    stream = io.StringIO(newline="")
    writer = csv.DictWriter(stream, fieldnames=FIELDS, lineterminator="\n")
    writer.writeheader()
    writer.writerows(rows)
    return stream.getvalue().encode("utf-8-sig")


def connect_read_only(path):
    conn = sqlite3.connect(f"{path.resolve().as_uri()}?mode=ro&immutable=1", uri=True)
    conn.row_factory = sqlite3.Row
    return conn


@dataclass(frozen=True)
class SeedFiles:
    source_db: Path
    source_inventory: Path
    inventory: Path
    approval_overlay: Path
    expected: dict


class SeedContract(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="mealmate-v2-seed-test-")
        self.addCleanup(temp.cleanup)
        self.temp = Path(temp.name)
        self.target = self.temp / "new-catalog.sqlite"

    def initialize(self, files):
        # Load at the call boundary so a missing entry point fails each contract
        # without preventing test discovery or satisfying a rejection assertion.
        inputs = [files.source_db, files.source_inventory, files.inventory, files.approval_overlay]
        before = {path: file_sha256(path) for path in inputs}
        try:
            initializer = importlib.import_module("init_v2")
        except ModuleNotFoundError as err:
            if err.name != "init_v2":
                raise
            self.fail("Slice 2 catalog initializer is missing: pipeline/init_v2.py")
        try:
            initializer.initialize_catalog(
                source_db=files.source_db,
                source_inventory=files.source_inventory,
                inventory=files.inventory,
                approval_overlay=files.approval_overlay,
                target_db=self.target,
                expected=files.expected,
            )
        finally:
            self.assertEqual({path: file_sha256(path) for path in inputs}, before)

    def reject(self, files, diagnostic):
        with self.assertRaisesRegex(ValueError, diagnostic):
            self.initialize(files)
        self.assertFalse(self.target.exists(), "rejected input published a target")

    def open_target(self):
        self.assertTrue(self.target.is_file(), "initializer published no database")
        return closing(connect_read_only(self.target))


class FrozenCatalogContract(SeedContract):
    def setUp(self):
        super().setUp()
        configured = os.environ.get("MEALMATE_V2_TEST_SOURCE_DB")
        fallback = ROOT.parent / "output/MealMate-V1-Integration-20261126.qHo74L/baseline.db"
        db = Path(configured).expanduser() if configured else fallback
        inventory = REVIEW / "Meal-Role-Inventory-Working.csv"
        original = REVIEW / "Meal-Role-Inventory.csv"
        if not configured and not all(path.is_file() for path in (db, inventory, original)):
            self.skipTest("frozen input absent; set MEALMATE_V2_TEST_SOURCE_DB for the local archive")
        self.assertTrue(db.is_file(), f"no V1 source database at {db}")
        self.assertEqual(file_sha256(db), FROZEN_SOURCE_SHA256)
        self.assertEqual(file_sha256(original), ORIGINAL_CSV_SHA256)
        for suffix in ("-wal", "-shm", "-journal"):
            self.assertFalse(Path(str(db) + suffix).exists(), "expected a static V1 backup")
        overlay_path = self.temp / "approval.json"
        overlay_path.write_bytes((REVIEW / "Meal-Role-Approval-Overlay.json").read_bytes())
        overlay = json.loads(overlay_path.read_text(encoding="utf-8"))
        self.assertEqual(overlay["inventory_sha256"], PENDING_CSV_SHA256)
        self.assertEqual([row["food_id"] for row in overlay["items"]], list(LANZHOU_DOUBLE_IDS))
        self.files = SeedFiles(db, original, inventory, overlay_path, expected={
            "source_db_sha256": FROZEN_SOURCE_SHA256,
            "source_inventory_sha256": ORIGINAL_CSV_SHA256,
            "inventory_sha256": PENDING_CSV_SHA256,
            "source_counts": counts(11, 831, 831, 18),
            "target_counts": counts(11, 857, 857, 18),
        })

    def pending_copy(self):
        # Test input only: authenticate the pending bytes using the known
        # digest before using them to test production approval behavior.
        disk = self.files.inventory.read_bytes()
        if sha256(disk) == PENDING_CSV_SHA256:
            return self.files.inventory
        self.assertEqual(sha256(disk), REVIEW_COPY_SHA256)
        rows = read_inventory(self.files.inventory)
        self.assertEqual(inventory_bytes(rows), disk)
        for row in rows:
            if row["food_id"] in LANZHOU_DOUBLE_IDS:
                self.assertEqual((row["review_status"], row["confirmed_role"]), ("confirmed", "unknown"))
                row.update(review_status="pending", confirmed_role="", review_note=PENDING_NOTE)
        pending = self.temp / "pending.csv"
        payload = inventory_bytes(rows)
        self.assertEqual(sha256(payload), PENDING_CSV_SHA256)
        pending.write_bytes(payload)
        return pending

    def test_frozen_fixture_contains_three_pending_approvals(self):
        pending = read_inventory(self.pending_copy())
        self.assertEqual(
            {r["food_id"]: r["confirmed_role"] for r in pending if r["review_status"] == "pending"},
            dict.fromkeys(LANZHOU_DOUBLE_IDS, ""),
        )
        self.assertEqual(len(pending), 857)

    def test_imports_frozen_inventory_with_exact_menu_and_variant_identities(self):
        # The working copy has the three already marked confirmed. This
        # invocation exercises the pinned, in-memory recovery route.
        self.initialize(self.files)
        with self.open_target() as conn, closing(connect_read_only(self.files.source_db)) as old:
            self.assertEqual(conn.execute("PRAGMA quick_check").fetchone()[0], "ok")
            self.assertEqual(conn.execute("PRAGMA foreign_key_check").fetchall(), [])
            self.assertEqual(
                [tuple(r) for r in conn.execute("SELECT id,name,active FROM restaurant ORDER BY id")],
                [tuple(r) for r in old.execute("SELECT id,name,active FROM restaurant ORDER BY id")],
            )
            actual = list(map(tuple, conn.execute("""
                SELECT f.id,f.restaurant_id,f.name,v.id,v.food_id
                FROM food f JOIN food_variants v ON v.food_id=f.id
            """)))
            self.assertCountEqual(actual, [
                (row["food_id"], row["restaurant_id"], row["food_name"], row["variant_id"], row["food_id"])
                for row in read_inventory(self.files.inventory)
            ])
            self.assertEqual(conn.execute("SELECT COUNT(*) FROM food").fetchone()[0], 857)
            self.assertEqual(conn.execute("SELECT COUNT(*) FROM food_variants").fetchone()[0], 857)
            self.assertEqual(conn.execute("SELECT COUNT(*) FROM food WHERE review_hold=1").fetchone()[0], 18)
            self.assertEqual(conn.execute("SELECT COUNT(*) FROM food WHERE review_status='confirmed'").fetchone()[0], 857)
            manifest, = conn.execute("""
                SELECT source_db_sha256,source_inventory_sha256,inventory_sha256,
                       approved_overlay_sha256,catalog_sha256,source_counts_json,target_counts_json
                FROM seed_manifest
            """)
            approval = json.loads(self.files.approval_overlay.read_text(encoding="utf-8"))
            canonical = json.dumps(approval, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")
            self.assertEqual(manifest["source_db_sha256"], FROZEN_SOURCE_SHA256)
            self.assertEqual(manifest["source_inventory_sha256"], ORIGINAL_CSV_SHA256)
            self.assertEqual(manifest["inventory_sha256"], PENDING_CSV_SHA256)
            self.assertEqual(manifest["approved_overlay_sha256"], sha256(canonical))
            self.assertRegex(manifest["catalog_sha256"], r"^[0-9a-f]{64}$")
            self.assertEqual(json.loads(manifest["source_counts_json"]), counts(11, 831, 831, 18))
            self.assertEqual(json.loads(manifest["target_counts_json"]), counts(11, 857, 857, 18))

    def test_overlay_confirms_exact_three_pending_meals_without_changing_their_prices(self):
        inputs = SeedFiles(self.files.source_db, self.files.source_inventory, self.pending_copy(),
                           self.files.approval_overlay, self.files.expected)
        self.initialize(inputs)
        with self.open_target() as conn:
            result = list(map(tuple, conn.execute("""
                SELECT f.id,f.restaurant_id,f.review_status,f.meal_role,f.item_type,f.serving_scope,
                       v.id,v.price_fen
                FROM food f JOIN food_variants v ON v.food_id=f.id
                WHERE f.id IN ('LZLM_139','LZLM_140','LZLM_141') ORDER BY f.id
            """)))
            self.assertEqual(result, [
                ("LZLM_139", "REST_LZLM_001", "confirmed", "unknown", "combo", "multi_person", "LZLM_139:base", 5800),
                ("LZLM_140", "REST_LZLM_001", "confirmed", "unknown", "combo", "multi_person", "LZLM_140:base", 5400),
                ("LZLM_141", "REST_LZLM_001", "confirmed", "unknown", "combo", "multi_person", "LZLM_141:base", 6500),
            ])
            self.assertCountEqual(list(map(tuple, conn.execute(
                "SELECT item_type,serving_scope,COUNT(*) FROM food GROUP BY item_type,serving_scope"
            ))), [
                (None, "unknown", 191),
                ("add_on", "unknown", 17),
                ("combo", "multi_person", 6),
                ("combo", "unknown", 46),
                ("standalone", "unknown", 597),
            ])

    def test_imports_already_confirmed_item_classifications(self):
        self.initialize(self.files)
        expected = [
            ("ZGF_041", "REST_ZHENGONGFU_001", "unknown", "combo", "multi_person", "ZGF_041", 6280, "reference"),
            ("ZGF_049", "REST_ZHENGONGFU_001", "unknown", "combo", "multi_person", "ZGF_049", 5550, "listed"),
            ("ZGF_050", "REST_ZHENGONGFU_001", "unknown", "combo", "multi_person", "ZGF_050", 5850, "listed"),
            *[
                (food_id, "REST_XLJ_001", "unknown", "add_on", "unknown", food_id, price, "listed")
                for food_id, price in (("F_XLJ_079", 200), ("F_XLJ_080", 200), ("F_XLJ_081", 100), ("F_XLJ_082", 100))
            ],
            *[
                (f"ZS_{i:03}_ADDON", "REST_ZHONGSHAN_001", "side_dish", "add_on", "unknown", f"ZS_{i:03}", 500, "listed")
                for i in range(14, 20)
            ],
        ]
        with self.open_target() as conn:
            for food_id, rest, role, item_type, scope, source_food_id, price, basis in expected:
                with self.subTest(food_id=food_id):
                    row = conn.execute("""
                        SELECT f.restaurant_id,f.meal_role,f.item_type,f.serving_scope,f.review_status,
                               f.source_food_id,v.id,v.source_variant_id,v.price_fen,v.price_basis
                        FROM food f JOIN food_variants v ON v.food_id=f.id WHERE f.id=?
                    """, (food_id,)).fetchone()
                    self.assertIsNotNone(row)
                    self.assertEqual(tuple(row), (
                        rest, role, item_type, scope, "confirmed", source_food_id,
                        food_id + ":base", source_food_id + ":base", price, basis,
                    ))

    def test_rejects_frozen_overlay_without_confirmed_classifications(self):
        approval = json.loads(self.files.approval_overlay.read_text(encoding="utf-8"))
        approval.pop("confirmed_classifications", None)
        self.files.approval_overlay.write_text(json.dumps(approval), encoding="utf-8")
        self.reject(self.files, r"approved_overlay_sha256")

    def test_preserves_disclosed_starting_and_reference_prices(self):
        self.initialize(self.files)
        with self.open_target() as conn:
            self.assertEqual(dict(conn.execute("SELECT price_basis,COUNT(*) FROM food_variants GROUP BY price_basis")),
                             {"listed": 796, "starting_at": 27, "reference": 34})
            self.assertEqual(
                list(map(tuple, conn.execute("""
                    SELECT id,price_fen,price_basis FROM food_variants
                    WHERE id IN ('F_XLJ_001:base','ZGF_037:base') ORDER BY id
                """))),
                [("F_XLJ_001:base", 1890, "starting_at"), ("ZGF_037:base", 2980, "reference")],
            )

    def test_preserves_split_lineage_for_all_working_rows(self):
        self.initialize(self.files)
        with self.open_target() as conn, closing(connect_read_only(self.files.source_db)) as old:
            source = {}
            for row in old.execute("SELECT * FROM food"):
                source.update({item["source_id"]: row for item in json.loads(row["sources_json"])})
            working = read_inventory(self.files.inventory)
            persisted = {row["id"]: row for row in conn.execute("""
                SELECT f.id,f.source_food_id,f.source_csv_row,f.workbook_sha256,v.source_variant_id
                FROM food f JOIN food_variants v ON v.food_id=f.id
            """)}
            self.assertEqual(set(persisted), {row["food_id"] for row in working})
            for row in working:
                loc, = json.loads(row["sources_json"])
                parent = source[loc["source_id"]]
                original_variant, = json.loads(parent["variants_json"])
                actual = persisted[row["food_id"]]
                self.assertEqual(
                    tuple(actual)[1:],
                    (parent["id"], parent["source_csv_row"], parent["workbook_sha256"],
                     original_variant["variant_id"]),
                    row["food_id"],
                )
            children = [row for row in persisted.values() if row["id"] != row["source_food_id"]]
            self.assertEqual((len(children), len({row["source_food_id"] for row in children})), (69, 34))
            for food_id in ("ZS_009", "ZS_020", "SX_076"):
                self.assertNotIn(food_id, persisted)
            derived = list(map(tuple, conn.execute("""
                SELECT id,price_fen FROM food_variants
                WHERE id IN ('ZS_009_ROAST_DUCK:base','ZS_014_GUOTIAO:base','ZS_014_ADDON:base')
                ORDER BY id
            """)))
            self.assertEqual(derived, [("ZS_009_ROAST_DUCK:base", 1600), ("ZS_014_ADDON:base", 500),
                                       ("ZS_014_GUOTIAO:base", 1500)])


def fixture_row(food_id, price, *, restaurant="R", role="main_meal", hold=False, position=1):
    variant = dict(variant_id=food_id + ":base", name=None, active=True, price_yuan=price)
    source = dict(source_id=f"food/{food_id}/{WORKBOOK}", type="workbook", name="测试工作簿",
                  evidence_ref=f"{WORKBOOK}/菜单明细 第 {position} 行", collected_at=None, scope="food")
    return dict(food_id=food_id, restaurant_id=restaurant, restaurant_name=restaurant,
                food_name=food_id, original_category="测试菜品", food_active="1",
                review_hold=str(int(hold)), confirmed_role=role or "",
                review_status="confirmed" if role else "pending", variant_count="1",
                variant_id=variant["variant_id"], variant_price_yuan="" if price is None else str(price),
                variant_active="1", variants_json=json.dumps([variant]), restaurant_active="1",
                source_csv_row=str(position), workbook_sha256=WORKBOOK,
                sources_json=json.dumps([source], ensure_ascii=False))


class SyntheticCatalogContract(SeedContract):
    def basic_foods(self):
        return [
            fixture_row("F15", 15.0, position=1),
            fixture_row("F1501", 15.01, position=2),
            fixture_row("FREE", 0, position=3),
            fixture_row("UNPRICED", None, position=4),
        ]

    def synthetic_files(self, original, working=None, decisions=()):
        if working is None:
            working = original
        source = self.temp / "v1-fixture.sqlite"
        old_inventory = self.temp / "source-fixture.csv"
        pending_inventory = self.temp / "working-fixture.csv"
        overlay = self.temp / "overlay-fixture.json"
        # The source uses the existing V1 schema. Its inputs and destination
        # are disposable files owned by this test case.
        with closing(sqlite3.connect(source)) as conn:
            conn.executescript(V1_SCHEMA.read_text(encoding="utf-8"))
            conn.executemany("INSERT INTO restaurant(id,code,name) VALUES(?,?,?)",
                             [("R", "R", "R"), ("S", "S", "S")])
            for row in original:
                conn.execute("""
                    INSERT INTO food(id,code,restaurant_id,name,category,variants_json,sources_json,
                                     source_csv_row,workbook_sha256,review_hold)
                    VALUES (?,?,?,?,?,?,?,?,?,?)
                """, (row["food_id"], row["food_id"], row["restaurant_id"], row["food_name"],
                      row["original_category"], row["variants_json"], row["sources_json"],
                      int(row["source_csv_row"]), row["workbook_sha256"], int(row["review_hold"])))
            conn.commit()
        old_inventory.write_bytes(inventory_bytes([
            dict(row, confirmed_role="", review_status="pending") for row in original
        ]))
        pending_inventory.write_bytes(inventory_bytes(working))
        inventory_hash = file_sha256(pending_inventory)
        overlay.write_text(json.dumps(dict(approval_id="synthetic", inventory_sha256=inventory_hash,
                                           restaurant_id="R", items=list(decisions))), encoding="utf-8")

        def menu_counts(items):
            return counts(2, len(items), sum(int(row["variant_count"]) for row in items),
                          sum(int(row["review_hold"]) for row in items))

        return SeedFiles(source, old_inventory, pending_inventory, overlay, expected={
            "source_db_sha256": file_sha256(source),
            "source_inventory_sha256": file_sha256(old_inventory),
            "inventory_sha256": inventory_hash,
            "source_counts": menu_counts(original),
            "target_counts": menu_counts(working),
        })

    def test_exact_cent_prices_and_zero_are_distinct_from_unknown(self):
        self.initialize(self.synthetic_files(self.basic_foods()))
        with self.open_target() as conn:
            prices = list(map(tuple, conn.execute("""
                SELECT food_id,price_fen,price_basis,typeof(price_fen)
                FROM food_variants ORDER BY food_id
            """)))
            self.assertEqual(prices, [
                ("F15", 1500, "listed", "integer"), ("F1501", 1501, "listed", "integer"),
                ("FREE", 0, "listed", "integer"), ("UNPRICED", None, None, "null"),
            ])

    def test_preserves_confirmed_role_and_review_hold_as_independent_facts(self):
        foods = [fixture_row("HELD", 15, role="main_meal", hold=True),
                 fixture_row("SAUCE", 2, role="condiment", position=2)]
        self.initialize(self.synthetic_files(foods))
        with self.open_target() as conn:
            facts = list(map(tuple, conn.execute("""
                SELECT id,meal_role,item_type,serving_scope,review_status,review_hold,active FROM food ORDER BY id
            """)))
            self.assertEqual(facts, [
                ("HELD", "main_meal", None, "unknown", "confirmed", 1, 1),
                ("SAUCE", "condiment", None, "unknown", "confirmed", 0, 1),
            ])

    def test_target_checks_enum_values_and_review_status_role_pair(self):
        self.initialize(self.synthetic_files(self.basic_foods()))
        with closing(sqlite3.connect(self.target)) as conn:
            conn.execute("""
                UPDATE food SET review_status='pending',meal_role=NULL,
                    item_type='add_on',serving_scope='unknown' WHERE id='F15'
            """)
            self.assertEqual(conn.execute("""
                SELECT review_status,meal_role,item_type,serving_scope FROM food WHERE id='F15'
            """).fetchone(), ("pending", None, "add_on", "unknown"))
            for assignment in (
                "meal_role='main_meal'", "review_status='confirmed'", "item_type='bogus'",
                "serving_scope='bogus'", "review_hold=2",
            ):
                with self.subTest(assignment=assignment), self.assertRaises(sqlite3.IntegrityError):
                    # These are fixed test literals. Each violates only one rule.
                    conn.execute(f"UPDATE food SET {assignment} WHERE id='F15'")

    def test_target_enforces_food_and_variant_keys_and_foreign_keys(self):
        self.initialize(self.synthetic_files(self.basic_foods()))
        with closing(sqlite3.connect(self.target)) as conn:
            conn.execute("PRAGMA foreign_keys=ON")
            self.assertEqual(conn.execute("PRAGMA foreign_keys").fetchone()[0], 1)
            self.assertEqual(conn.execute("PRAGMA foreign_key_check").fetchall(), [])
            # Use an existing physical row and a valid price to distinguish
            # identity constraints from malformed placeholders.
            conn.execute("UPDATE food_variants SET price_fen=1600 WHERE id='F15:base'")
            self.assertEqual(conn.execute("SELECT price_fen FROM food_variants WHERE id='F15:base'").fetchone()[0], 1600)
            for sql, diagnostic in [
                ("UPDATE food SET id='FREE' WHERE id='F15'", "UNIQUE"),
                ("UPDATE food SET restaurant_id='MISSING' WHERE id='F15'", "FOREIGN KEY"),
                ("UPDATE food_variants SET id='FREE:base' WHERE id='F15:base'", "UNIQUE"),
                ("UPDATE food_variants SET food_id='MISSING' WHERE id='F15:base'", "FOREIGN KEY"),
            ]:
                with self.subTest(sql=sql), self.assertRaisesRegex(sqlite3.IntegrityError, diagnostic):
                    conn.execute(sql)

    def test_target_allows_unknown_provenance_columns_without_losing_a_source_locator(self):
        self.initialize(self.synthetic_files(self.basic_foods()))
        with closing(sqlite3.connect(self.target)) as conn:
            # This future input is an API record, not a spreadsheet row.
            locator = '[{"source_id":"api:menu:41","type":"api","evidence_ref":"menu/41"}]'
            conn.execute("""
                UPDATE food SET source_csv_row=NULL,workbook_sha256=NULL,sources_json=? WHERE id='F15'
            """, (locator,))
            self.assertEqual(conn.execute("""
                SELECT source_csv_row,workbook_sha256,sources_json FROM food WHERE id='F15'
            """).fetchone(), (None, None, locator))
            with self.assertRaises(sqlite3.IntegrityError):
                conn.execute("UPDATE food SET source_csv_row=0 WHERE id='F15'")
            with self.assertRaises(sqlite3.IntegrityError):
                conn.execute("UPDATE food SET workbook_sha256='bad' WHERE id='F15'")

    def test_duplicate_food_ids_are_rejected_before_publication(self):
        original = self.basic_foods()
        files = self.synthetic_files(original, [*original, dict(original[0])])
        self.reject(files, r"(?i)(duplicate.*food_id|food_id.*duplicate|重复.*food_id|food_id.*重复)")

    def test_duplicate_variant_id_across_dishes_is_rejected(self):
        original = self.basic_foods()
        second_variant, = json.loads(original[1]["variants_json"])
        second_variant["variant_id"] = "F15:base"
        duplicate = dict(original[1], variant_id="F15:base", variants_json=json.dumps([second_variant]))
        files = self.synthetic_files(original, [original[0], duplicate, *original[2:]])
        self.reject(files, r"(?i)variant_id|规格.*重复|重复.*规格")

    def test_orphan_restaurant_is_rejected(self):
        original = self.basic_foods()
        files = self.synthetic_files(original, [dict(original[0], restaurant_id="MISSING"), *original[1:]])
        self.reject(files, r"(?i)restaurant_id|foreign key|餐厅")

    def test_wrong_source_locator_is_rejected_even_with_valid_dish_and_variant_ids(self):
        original = self.basic_foods()
        mismatch = dict(original[0], source_csv_row="501")
        files = self.synthetic_files(original, [mismatch, *original[1:]])
        self.reject(files, r"(?i)source_csv_row|evidence_ref|来源")

    def test_split_specification_with_no_traceable_source_is_rejected(self):
        original = self.basic_foods()
        child = fixture_row("F15_NOODLE", 15.0, position=1)
        # The ID looks derived and the row/price match. The source object
        # names a product that never existed in the source database.
        self.assertNotEqual(child["sources_json"], original[0]["sources_json"])
        files = self.synthetic_files(original, [child, *original[1:]])
        self.reject(files, r"(?i)source_id|source_food_id|来源")

    def test_price_more_precise_than_cents_is_rejected_without_rounding(self):
        original = self.basic_foods()
        item, = json.loads(original[0]["variants_json"])
        item["price_yuan"] = 15.001
        broken = dict(original[0], variant_price_yuan="15.001", variants_json=json.dumps([item]))
        files = self.synthetic_files(original, [broken, *original[1:]])
        self.reject(files, r"(?i)price_yuan|price_fen|价格|金额")

    def test_pending_row_cannot_claim_a_confirmed_role(self):
        original = self.basic_foods()
        files = self.synthetic_files(original, [dict(original[0], review_status="pending"), *original[1:]])
        self.reject(files, r"(?i)meal_role|confirmed_role|review_status")

    def test_overlay_cannot_change_a_verified_price(self):
        original = [fixture_row("DOUBLE", 58, role=None)]
        files = self.synthetic_files(original, decisions=[dict(
            food_id="DOUBLE", meal_role="unknown", item_type="combo", serving_scope="multi_person",
            review_status="confirmed", price_fen=1,
        )])
        self.reject(files, r"(?i)price_fen|overlay.*(field|key)|覆盖.*字段")

    def test_overlay_must_bind_the_verified_pending_inventory_digest(self):
        files = self.synthetic_files([fixture_row("DOUBLE", 58, role=None)], decisions=[dict(
            food_id="DOUBLE", meal_role="unknown", item_type="combo", serving_scope="multi_person",
            review_status="confirmed",
        )])
        approval = json.loads(files.approval_overlay.read_text(encoding="utf-8"))
        approval["inventory_sha256"] = "b" * 64
        files.approval_overlay.write_text(json.dumps(approval), encoding="utf-8")
        self.reject(files, r"(?i)inventory_sha256|digest|摘要")

    def test_confirmed_classifications_reject_invalid_row_or_field(self):
        foods = [fixture_row("EXTRA", 5, role="side_dish"), fixture_row("PENDING", 50, role=None, position=2)]
        files = self.synthetic_files(foods, decisions=[dict(
            food_id="PENDING", meal_role="unknown", item_type="combo", serving_scope="multi_person",
            review_status="confirmed",
        )])
        approval = json.loads(files.approval_overlay.read_text(encoding="utf-8"))
        entry = dict(food_id="EXTRA", restaurant_id="R", item_type="add_on", serving_scope="unknown")
        for name, entries, diagnostic in (
            ("wrong restaurant", [dict(entry, restaurant_id="S")], r"restaurant_id"),
            ("pending row", [dict(entry, food_id="PENDING")], r"already confirmed"),
            ("duplicate food", [entry, entry], r"duplicate food_id"),
            ("changed role", [dict(entry, meal_role="main_meal")], r"confirmed_classifications.*fields"),
            ("changed price", [dict(entry, price_fen=1)], r"confirmed_classifications.*fields"),
        ):
            with self.subTest(name=name):
                approval["confirmed_classifications"] = entries
                files.approval_overlay.write_text(json.dumps(approval), encoding="utf-8")
                self.reject(files, diagnostic)

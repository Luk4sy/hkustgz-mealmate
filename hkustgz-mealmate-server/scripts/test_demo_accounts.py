import hashlib
import sqlite3
import tempfile
import unittest
from pathlib import Path

from init_demo_accounts import init_accounts

MIGRATIONS = Path(__file__).resolve().parents[1] / "migrations"


class DemoAccountsTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "test.db"
        self.db = sqlite3.connect(self.path)
        self.addCleanup(self.db.close)
        for migration in sorted(MIGRATIONS.glob("*.sql")):
            self.db.executescript(migration.read_text())

    def test_repeat_preserves_credentials_and_profile(self):
        init_accounts(self.path, "first")
        def accounts():
            return self.db.execute("SELECT id,username,password_hash FROM app_user ORDER BY username").fetchall()
        original = accounts()
        self.assertEqual([r[1] for r in original], ["admin1", "admin2"])
        salts = set()
        for _, _, encoded in original:
            name, rounds, salt, digest = encoded.split("$")
            self.assertEqual((name, rounds), ("pbkdf2_sha256", "600000"))
            salts.add(salt)
            self.assertEqual(hashlib.pbkdf2_hmac("sha256", b"first", bytes.fromhex(salt), int(rounds)).hex(), digest)
        self.assertEqual(len(salts), 2)
        self.assertEqual(self.db.execute("SELECT count(*) FROM user_profile").fetchone()[0], 0)
        with self.db:
            self.db.execute("INSERT INTO user_profile VALUES (?, '面食', '无忌口', 'old')", (original[0][0],))
        init_accounts(self.path, "different")
        self.assertEqual(accounts(), original)
        self.assertEqual(self.db.execute("SELECT * FROM user_profile").fetchone(), (original[0][0], "面食", "无忌口", "old"))

    def test_whitespace_does_not_create_or_overwrite(self):
        self.db.execute("INSERT INTO app_user VALUES ('id','test','hash','old')")
        for bad in ("", " ", "\t", "\u3000", "\n\u00a0\u2009"):
            with self.assertRaises(sqlite3.IntegrityError):
                self.db.execute("INSERT INTO user_profile VALUES ('id', ?, '无', 'new')", (bad,))
        self.db.execute("INSERT INTO user_profile VALUES ('id',' 喜欢面食 ','无','old')")
        for column in ("preferences_text", "restrictions_text"):
            with self.assertRaises(sqlite3.IntegrityError):
                self.db.execute(f"UPDATE user_profile SET {column}=?, updated_at='new'", ("\t\u3000",))
        self.assertEqual(self.db.execute("SELECT * FROM user_profile").fetchone(), ("id", " 喜欢面食 ", "无", "old"))

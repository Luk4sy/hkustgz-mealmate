"""Seed local demo accounts after applying the SQLite migrations."""
import argparse
import getpass
import hashlib
import secrets
import sqlite3
import uuid
from contextlib import closing
from datetime import datetime, timezone
from pathlib import Path


def init_accounts(path, password):
    if not password:
        raise ValueError("密码不能为空")
    created = []
    with closing(sqlite3.connect(Path(path).resolve().as_uri() + "?mode=rw", uri=True)) as db, db:
        db.execute("BEGIN IMMEDIATE")
        for username in ("admin1", "admin2"):
            if db.execute("SELECT 1 FROM app_user WHERE username=?", (username,)).fetchone():
                continue
            salt = secrets.token_bytes(16)
            rounds = 600000
            digest = hashlib.pbkdf2_hmac("sha256", password.encode(), salt, rounds)
            encoded = f"pbkdf2_sha256${rounds}${salt.hex()}${digest.hex()}"
            db.execute("INSERT INTO app_user (id, username, password_hash, created_at) VALUES (?,?,?,?)",
                       (str(uuid.uuid4()), username, encoded, datetime.now(timezone.utc).isoformat()))
            created.append(username)
    return created


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", required=True, type=Path)
    args = parser.parse_args()
    try:
        created = init_accounts(args.db, getpass.getpass("新演示账号的密码："))
    except (sqlite3.Error, ValueError) as error:
        parser.exit(1, f"初始化失败：{error}\n")
    print("已创建 " + ", ".join(created) if created else "两个演示账号均已存在。")

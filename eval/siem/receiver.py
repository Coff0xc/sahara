#!/usr/bin/env python3
"""Load a local Sahara ECS page into a deduplicated SQLite receiver."""

import argparse
import json
import os
import sqlite3
import sys
import uuid


def load_page(db, page):
    if page["schema_version"] != 1 or str(uuid.UUID(page["stream_id"])) != page["stream_id"]:
        raise ValueError("unsupported stream or schema")
    stream = page["stream_id"]
    inserted = 0
    with db:
        db.execute(
            """CREATE TABLE IF NOT EXISTS events(
            stream TEXT NOT NULL, id TEXT NOT NULL, sequence INTEGER NOT NULL, ecs TEXT NOT NULL,
            PRIMARY KEY(stream,id), UNIQUE(stream,sequence))"""
        )
        for row in page["events"]:
            event, sahara = row["event"], row["sahara"]
            if (sahara["schema_version"] != 1 or row["ecs"]["version"] != "8.17.0"
                    or not isinstance(event["sequence"], int) or event["sequence"] <= 0
                    or not isinstance(event["id"], str) or not 1 <= len(event["id"]) <= 90):
                raise ValueError("unsupported event")
            result = db.execute(
                "INSERT INTO events VALUES(?,?,?,?) ON CONFLICT(stream,id) DO NOTHING",
                (stream, event["id"], event["sequence"], json.dumps(row, separators=(",", ":"))),
            )
            inserted += result.rowcount
    return {"received": len(page["events"]), "inserted": inserted, "duplicates": len(page["events"]) - inserted}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--database", required=True, help="local SQLite database")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        data = sys.stdin.buffer.read(2 * 1024 * 1024 + 1)
        if len(data) > 2 * 1024 * 1024:
            raise ValueError("page exceeds input size")
        page = json.loads(data)
        with sqlite3.connect(args.database) as db:
            counts = load_page(db, page)
        print(json.dumps(counts))
    except (KeyError, TypeError, ValueError, sqlite3.Error):
        print("receiver rejected the page", file=sys.stderr)
        raise SystemExit(1) from None


if __name__ == "__main__":
    main()

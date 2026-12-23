import json
import sqlite3
import subprocess
import sys
from pathlib import Path


def test_receiver_accepts_out_of_order_pages_and_deduplicates(tmp_path):
    reader = Path(__file__).resolve().parents[1] / "eval" / "siem" / "receiver.py"
    database = tmp_path / "siem.db"

    def accept(value, stream_id="d1e7281a-d4d5-4c2a-92f6-519c8eb8392a"):
        page = {
            "schema_version": 1,
            "stream_id": stream_id,
            "events": [{
                "event": {"sequence": value, "id": f"synthetic-{value}"},
                "ecs": {"version": "8.17.0"},
                "sahara": {"schema_version": 1},
            }],
        }
        result = subprocess.run(  # noqa: S603 - fixed local receiver and generated fixture path.
            [sys.executable, reader, "--database", database],
            input=json.dumps(page),
            capture_output=True,
            check=True,
            text=True,
        )
        return json.loads(result.stdout)

    assert accept(2) == {"received": 1, "inserted": 1, "duplicates": 0}
    assert accept(1) == {"received": 1, "inserted": 1, "duplicates": 0}
    assert accept(2) == {"received": 1, "inserted": 0, "duplicates": 1}
    # An official restore starts a new cursor stream while preserving event IDs.
    assert accept(1, "ae17bb3e-267b-489b-ba33-b276e8675b89")["duplicates"] == 1
    with sqlite3.connect(database) as db:
        rows = db.execute("SELECT sequence FROM events ORDER BY sequence").fetchall()
        assert rows == [(1,), (2,)]

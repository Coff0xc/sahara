"""Local fixture archives only. Do not build or run a historical program here."""
from hashlib import sha256
from io import BytesIO
from pathlib import Path
import runpy
import tempfile
import unittest
import zipfile

H = runpy.run_path(str(Path(__file__).with_name("history.py")))
COMMITS = H["COMMITS"]


def example(key="19", *, extra="", comment=None, mode=0o100644, wrong=False):
    body = BytesIO()
    app = "agentharbor" if key == "11" else "sahara"
    version = 7 if wrong else int(key.split("_")[0])
    with zipfile.ZipFile(body, mode="w") as z:
        z.comment = (comment or COMMITS[key]).encode("ascii")
        for name, content in {
            "go.mod": b"module example", "go.sum": b"",
            "internal/store/store.go": f"package store\nconst SchemaVersion = {version}\n".encode(),
            f"cmd/{app}/main.go": b"package main\n",
        }.items():
            info = zipfile.ZipInfo(name)
            info.external_attr = 0o100644 << 16
            z.writestr(info, content)
        if extra:
            info = zipfile.ZipInfo(extra)
            info.external_attr = mode << 16
            z.writestr(info, b"fixture")
    return body.getvalue()


class HistorySources(unittest.TestCase):
    def test_independent_pins_and_receipt(self):
        expected = H["expected_pins"]()
        self.assertEqual(set(expected), {*COMMITS, "22"})
        self.assertEqual(len(set(expected.values())), len(expected))
        for pin in expected.values():
            self.assertRegex(pin, r"^[0-9a-f]{64}$")
        with tempfile.TemporaryDirectory() as temp:
            file = Path(temp) / "other.json"
            file.write_bytes(H["RECEIPT"].read_bytes().replace(
                expected["19"].encode(), expected["19_alt"].encode()))
            with self.assertRaisesRegex(ValueError, "unrecognized history receipt"):
                H["expected_pins"](file)

    def test_commits_and_source_receipt(self):
        self.assertEqual(list(COMMITS), [str(i) for i in range(11, 20)] + ["19_alt", "20", "21"])
        self.assertEqual(len(set(COMMITS.values())), len(COMMITS))
        for key, commit in COMMITS.items():
            self.assertRegex(commit, r"^[0-9a-f]{40}$")
            with tempfile.TemporaryDirectory() as temp:
                folder = Path(temp) / "old"
                result = H["extract"](example(key), folder, key, commit)
                hashes = "".join(f"{sha256(p.read_bytes()).hexdigest()}  {p.relative_to(folder).as_posix()}\n"
                                 for p in sorted(folder.rglob("*")) if p.is_file())
                self.assertEqual(result, sha256(hashes.encode("ascii")).hexdigest())
                with self.assertRaises(FileExistsError):
                    H["extract"](example(key), folder, key, commit)

    def test_rejects_crossed_sources_and_unexpected_members(self):
        for options in ({"comment": COMMITS["19_alt"]}, {"wrong": True}, {"extra": "../out.go"},
                        {"extra": "internal/alias.go", "mode": 0o120777},
                        {"extra": "internal/a.go:copy"}, {"extra": "internal/store/Store.go"},
                        {"extra": "internal/profile.env"}, {"extra": "elsewhere/code.go"}):
            with self.subTest(options=options), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                with self.assertRaises(ValueError):
                    H["extract"](example(**options), root / "old", "19", COMMITS["19"])
                self.assertEqual(list(root.iterdir()), [])


if __name__ == "__main__":
    unittest.main()

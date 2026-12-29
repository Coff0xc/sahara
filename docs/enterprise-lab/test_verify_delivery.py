"""Synthetic archive checks. No files in the lab are modified."""
import hashlib
import json
from pathlib import Path
import runpy
import tempfile
import unittest
import zipfile

archive = runpy.run_path(str(Path(__file__).with_name("verify_delivery.py")))["archive"]


class DeliveryArchiveTests(unittest.TestCase):
    def test_archive_contents_and_external_pin(self):
        good = b"synthetic"
        manifest = (hashlib.sha256(good).hexdigest() + "  demo\n").encode()
        source = {"files": 1, "source_sha256": hashlib.sha256(manifest).hexdigest()}
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "test.zip"
            for name, data in (("source/demo", good), ("source/demo", b"changed"), ("source/extra", good)):
                with zipfile.ZipFile(path, "w") as z:
                    z.writestr("SOURCE-SHA256SUMS", manifest)
                    z.writestr("capture.json", json.dumps(source))
                    z.writestr(name, data)
                pin = hashlib.sha256(path.read_bytes()).hexdigest()
                with self.assertRaises(ValueError):
                    archive(path, "0" * 64, source)
                if name == "source/demo" and data == good:
                    archive(path, pin, source)
                else:
                    with self.assertRaises((ValueError, KeyError)):
                        archive(path, pin, source)

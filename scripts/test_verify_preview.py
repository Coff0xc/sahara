"""Validate archive coverage and extraction using inert, synthetic preview members."""
import io
import json
from pathlib import Path
import runpy
import stat
import tarfile
import tempfile
import unittest
import zipfile

CHECK = runpy.run_path(str(Path(__file__).with_name("verify-preview.py")))
VERIFY = CHECK["verify"]
BUILD = CHECK["BUILD"]
SHA = BUILD["checksum"]


def fixture(directory, corrupt=""):
    directory.mkdir()
    files = {s: b"fixture" for s in
             ("go.mod", "go.sum", "cmd/sahara/main.go", "internal/control/web/index.html",
              "internal/app/wizardweb/index.html", "LICENSE", "NOTICE", "third_party/README.md")}
    files["scripts/preview-manual.html"] = Path(__file__).with_name("preview-manual.html").read_bytes()
    for asset in BUILD["APP_ASSETS"]:
        files[asset] = b"<html>fixture</html>" if asset.endswith(".html") else b"{}"
    files["docs/scenarios/test_editor.py"] = b"synthetic test source"
    for name in BUILD["CAPTURE"]["SOURCE"]["ASSOCIATION_FIXTURES"]:
        files[name] = b"{}"
    if corrupt == "missing-truth":
        del files["eval/study/testdata/association-truth.json"]
    for key in BUILD["REQUIRED_MANUALS"]:
        files[f"docs/{key}.zh-CN.md"] = b"# Test\n[license](../LICENSE)\n"
    base = {"version": "2.14.0-dev", "control_schema": 23, "preview": 2, "files": len(files),
            "channel": "local-unsigned-preview", "base_commit": "a" * 40,
            "source_sha256": SHA(BUILD["filesums"](files)), "signed": False, "go": "go1.27.5",
            "source_archive": "sahara-2.14.0-dev-source-preview-2.zip", "repeated_build_match": True}
    if corrupt == "source":
        files["go.sum"] = b"x"
    BUILD["archive"](directory / base["source_archive"],
                     {**files, "PREVIEW.json": BUILD["encoded"](base), "SOURCE-SHA256SUMS": BUILD["filesums"](files)},
                     "sahara-source")
    targets = {}
    for platform in sorted(CHECK["TARGETS"]):
        payload = ("only fixture " + platform).encode()
        entry = targets[platform] = {"sha256": SHA(payload), "modules": 0}
        if platform not in CHECK["PACKAGED"]:
            continue
        info = {"Deps": [], "GoVersion": base["go"]}
        f = BUILD["application_files"](files, info, base, platform, payload)
        if platform == "windows/amd64" and corrupt:
            if corrupt == "binary":
                f["sahara.exe"] += b"oops"
            if corrupt == "notice":
                f["NOTICE"] = b"bad"
            if corrupt == "bom":
                f["sahara.sbom.cdx.json"] = f["sahara.sbom.cdx.json"].replace(b"windows/amd64", b"linux/amd64")
            if corrupt == "extra":
                f["docs/private.key"] = b"fixture"
            if corrupt == "report":
                f["docs/participant.behavior.json"] = b"{}"
            if corrupt == "editor":
                f[BUILD["STATUS_EDITOR"]] += b"changed"
            if corrupt == "missing-editor":
                del f[BUILD["STATUS_EDITOR"]]
            if corrupt == "scenario-editor":
                f[BUILD["SCENARIO_EDITOR"]] += b"changed"
            if corrupt == "missing-scenario-editor":
                del f[BUILD["SCENARIO_EDITOR"]]
            if corrupt == "missing-directory-schema":
                del f["docs/directory-review.schema.json"]
            if corrupt == "missing-swarm-inventory":
                del f["docs/scenarios/enterprise-training-review-inventory.json"]
            if corrupt == "missing-swarm-guide":
                del f["docs/swarm-business.zh-CN.md"]
            if corrupt == "extra-editor-test":
                f["docs/scenarios/test_editor.py"] = files["docs/scenarios/test_editor.py"]
            del f["SHA256SUMS"]
            f["SHA256SUMS"] = BUILD["filesums"](f)
            if corrupt == "manual":
                f["START-HERE.html"] += b"x"
        win = platform.startswith("windows/")
        stem = "sahara-2.14.0-dev-" + platform.replace("/", "-") + "-preview-2"
        entry["archive"] = stem + (".zip" if win else ".tar.gz")
        BUILD["archive"](directory / entry["archive"], f, "" if win else stem)
    manifest = {**base, "targets": targets}
    if corrupt == "channel":
        manifest["signed"] = True
    (directory / "PREVIEW.json").write_bytes(BUILD["encoded"](manifest))
    sums = BUILD["filesums"]({p.name: p.read_bytes() for p in directory.iterdir()})
    (directory / "SHA256SUMS").write_bytes(sums)
    return SHA(sums)


class VerifyPreviewTests(unittest.TestCase):
    def test_verify_without_execution_and_extract_only_one_selected_copy(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            kit = root / "kit"
            pin = fixture(kit)
            self.assertIs(VERIFY(kit, pin)["signed"], False)
            for platform in ("source", "linux/amd64", "linux/arm64", "windows/amd64"):
                directory = root / platform.replace("/", "-")
                result = VERIFY(kit, pin, platform, directory)
                self.assertEqual(result["extracted"], platform)
                for name in BUILD["CAPTURE"]["SOURCE"]["ASSOCIATION_FIXTURES"]:
                    self.assertEqual((directory / name).is_file(), platform == "source")
                if platform == "source":
                    self.assertEqual((directory / "go.sum").read_bytes(), b"fixture")
                    self.assertTrue((directory / "docs/scenarios/test_editor.py").is_file())
                else:
                    program = directory / ("sahara" if platform.startswith("linux") else "sahara.exe")
                    self.assertEqual(program.read_text(encoding="ascii"), "only fixture " + platform)
                    self.assertFalse((directory / "go.sum").exists())
                    self.assertFalse((directory / "docs/scenarios/test_editor.py").exists())
                    self.assertTrue(all((directory / asset).is_file() for asset in BUILD["APP_ASSETS"]))
                with self.assertRaises(ValueError):
                    VERIFY(kit, pin, platform, directory)
            with self.assertRaises(ValueError):
                VERIFY(kit, "f" * 64)
            with self.assertRaises(ValueError):
                VERIFY(kit, pin, "linux/amd64", kit / "unsafe")
            (kit / "unexpected").write_bytes(b"x")
            with self.assertRaises(ValueError):
                VERIFY(kit, pin)

    def test_reject_even_if_the_wrong_bundle_has_matching_outer_sums(self):
        for issue in ("source", "binary", "notice", "bom", "extra", "manual", "channel",
                      "report", "editor", "missing-editor", "scenario-editor", "missing-scenario-editor", "missing-truth",
                      "missing-directory-schema", "extra-editor-test", "missing-swarm-inventory", "missing-swarm-guide"):
            with self.subTest(issue=issue), tempfile.TemporaryDirectory() as td:
                kit = Path(td) / "kit"
                target = Path(td) / "copy"
                pin = fixture(kit, issue)
                with self.assertRaises(ValueError):
                    VERIFY(kit, pin, "linux/arm64", target)
                self.assertFalse(target.exists())

    def test_invalid_names_links_and_duplicate_keys(self):
        for name, mode in (("../bad", stat.S_IFREG), ("read", stat.S_IFLNK), ("bad/path", stat.S_IFREG)):
            data = io.BytesIO()
            with zipfile.ZipFile(data, "w") as z:
                info = zipfile.ZipInfo(name)
                info.external_attr = (mode | 0o644) << 16
                z.writestr(info, b"synthetic")
            # Windows ZipInfo normalizes separators while constructing a member.
            # Write literal backslashes into the local and central names on disk.
            payload = data.getvalue().replace(b"bad/path", b"bad\\path")
            with self.subTest(name=name), self.assertRaises(ValueError):
                CHECK["decode_archive"]("a.zip", payload, "")
        for value in (b'{"a":1,"a":1}', b'{"a":NaN}', json.dumps([]).encode()):
            with self.assertRaises(ValueError):
                CHECK["strict_json"](value)

    def test_archives_reject_ambiguous_parent_paths_before_extraction(self):
        for names in (("docs/item", "docs/item/readme"), ("docs/Item", "docs/item/readme"),
                      ("docs/Guide/one.md", "docs/guide/two.md")):
            for ext in (".zip", ".tar.gz"):
                with self.subTest(names=names, ext=ext):
                    data = io.BytesIO()
                    if ext == ".zip":
                        with zipfile.ZipFile(data, "w") as archive:
                            for name in names:
                                member = zipfile.ZipInfo(name)
                                member.external_attr = (stat.S_IFREG | 0o644) << 16
                                archive.writestr(member, b"fixture")
                    else:
                        with tarfile.open(fileobj=data, mode="w:gz") as archive:
                            for name in names:
                                member = tarfile.TarInfo(name)
                                member.mode, member.size = 0o644, len(b"fixture")
                                archive.addfile(member, io.BytesIO(b"fixture"))
                    with self.assertRaisesRegex(ValueError, "ambiguous archive entry"):
                        CHECK["decode_archive"]("fixture" + ext, data.getvalue(), "")

    def test_archive_member_path_limits_match_builder(self):
        for name in ("a" * 256, "a" * 200 + "/" + "b" * 200):
            data = io.BytesIO()
            with zipfile.ZipFile(data, "w") as archive:
                member = zipfile.ZipInfo(name)
                member.external_attr = (stat.S_IFREG | 0o644) << 16
                archive.writestr(member, b"fixture")
            with self.assertRaises(ValueError):
                CHECK["decode_archive"]("fixture.zip", data.getvalue(), "")


if __name__ == "__main__":
    unittest.main()

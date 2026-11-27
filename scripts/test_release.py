import hashlib
import os
from pathlib import Path
import tarfile
import tempfile
import unittest

from release import (ARCHES, NAME, archive_name, checksums, checksum_list, formula,
                     is_stable_tag, require_repo_url, write_archive)


class ReleaseTest(unittest.TestCase):
    def test_stable_tag(self):
        for tag in ("v0.0.0", "v12.3.45"):
            self.assertTrue(is_stable_tag(tag), tag)
        for tag in ("1.2.3", "v01.2.3", "v1.2", "v1.2.3-rc1", "v1.2.3+meta", "v1.2.3\n"):
            self.assertFalse(is_stable_tag(tag), tag)

    def test_repo_url(self):
        self.assertEqual(require_repo_url("https://example.com/forge/owner/repo/"),
                         "https://example.com/forge/owner/repo")
        for url in ("http://example.com/owner/repo", "https://user@example.com/owner/repo",
                    "https://example.com/a/../repo", "https://example.com/owner/repo?token=x"):
            with self.subTest(url=url), self.assertRaises(ValueError):
                require_repo_url(url)

    def test_archive_is_repeatable_and_contains_the_executable_and_license(self):
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            binary = directory / "first-name"
            binary.write_bytes(b"binary payload")
            first = directory / "first.tar.gz"
            write_archive(binary, first)

            renamed = binary.rename(directory / "second-name")
            os.utime(renamed, (123, 456))
            renamed.chmod(0o700)
            second = directory / "second.tar.gz"
            write_archive(renamed, second)
            self.assertEqual(first.read_bytes(), second.read_bytes())

            with tarfile.open(first, "r:gz") as archive:
                self.assertEqual(archive.getnames(), [NAME, "LICENSE"])
                entry = archive.getmember(NAME)
                self.assertTrue(entry.isfile())
                self.assertEqual((entry.mode, entry.mtime, entry.uid, entry.gid), (0o755, 0, 0, 0))
                with archive.extractfile(entry) as executable:
                    self.assertEqual(executable.read(), b"binary payload")
                license_file = archive.getmember("LICENSE")
                self.assertTrue(license_file.isfile())
                self.assertEqual((license_file.mode, license_file.mtime), (0o644, 0))
                with archive.extractfile(license_file) as license_text:
                    self.assertEqual(license_text.read(), Path(__file__).resolve().parents[1].joinpath("LICENSE").read_bytes())

    def test_formula_and_checksum_list_match_assets(self):
        tag = "v1.2.3"
        repo_url = "https://example.com/owner/repo"
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            digests = {}
            for arch in ARCHES:
                contents = arch.encode("ascii")
                (directory / archive_name(tag, arch)).write_bytes(contents)
                digests[arch] = hashlib.sha256(contents).hexdigest()
            self.assertEqual(checksums(directory, tag), digests)
            self.assertEqual(checksum_list(tag, digests).splitlines(), [
                f"{digests['arm64']}  tui-plist-editor-v1.2.3-darwin-arm64.tar.gz",
                f"{digests['amd64']}  tui-plist-editor-v1.2.3-darwin-amd64.tar.gz",
            ])
            ruby = formula(repo_url, tag, digests)
            for system, arch in (("arm", "arm64"), ("intel", "amd64")):
                self.assertIn(f'  on_{system} do\n'
                              f'    url "{repo_url}/releases/download/{tag}/{archive_name(tag, arch)}"\n'
                              f'    sha256 "{digests[arch]}"\n'
                              '  end', ruby)
            self.assertIn('license "MIT"', ruby)
            self.assertIn('depends_on :macos', ruby)
            self.assertIn('bin.install "tui-plist-editor"', ruby)
            self.assertIn('assert_match "v1.2.3", shell_output("#{bin}/tui-plist-editor --version")', ruby)

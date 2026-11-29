import hashlib
import os
from pathlib import Path
import tarfile
import tempfile
import unittest

from unittest.mock import patch

import release
from release import (ARCHES, CHECKSUMS, FORMULA, NAME, SOURCE, archive_name, brew_url,
                     checksums, checksum_list, formula, is_stable_tag, require_repo_url, write_archive)


class ReleaseTest(unittest.TestCase):
    tag = "v1.2.3"
    repo_url = "https://example.com/owner/repo"
    ssh_url = "ssh://git@example.com/owner/repo.git"
    revision = "a" * 40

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
        self.assertEqual(brew_url(self.ssh_url, self.repo_url), self.ssh_url)
        for url in ("ssh://git@wrong.example.com/owner/repo.git", self.ssh_url + "?x=y",
                    "ssh://user@example.com/owner/repo.git", "ssh://git@example.com/owner/other.git"):
            with self.subTest(url=url), self.assertRaises(ValueError):
                brew_url(url, self.repo_url)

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

    def make_assets(self, directory):
        digests = {}
        for arch in ARCHES:
            contents = arch.encode("ascii")
            (directory / archive_name(self.tag, arch)).write_bytes(contents)
            digests[arch] = hashlib.sha256(contents).hexdigest()
        (directory / CHECKSUMS).write_text(checksum_list(self.tag, digests), encoding="ascii")
        return digests

    def test_formula_and_checksum_list_match_assets(self):
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            digests = self.make_assets(directory)
            self.assertEqual(checksums(directory, self.tag), digests)
            self.assertEqual((directory / CHECKSUMS).read_text(encoding="ascii").splitlines(), [
                f"{digests['arm64']}  tui-plist-editor-v1.2.3-darwin-arm64.tar.gz",
                f"{digests['amd64']}  tui-plist-editor-v1.2.3-darwin-amd64.tar.gz",
            ])
            ruby = formula(self.repo_url, self.ssh_url, self.tag, self.revision, digests)
        self.assertIn(f'url "{self.ssh_url}", using: :git, tag: "brew-{self.tag}", revision: "{self.revision}"', ruby)
        self.assertIn('version "1.2.3"', ruby)
        self.assertIn('license "MIT"', ruby)
        self.assertIn('depends_on :macos', ruby)
        self.assertIn('archive, checksum = if Hardware::CPU.arm?', ruby)
        for arch in ARCHES:
            self.assertIn(f'["{archive_name(self.tag, arch)}", "{digests[arch]}"]', ruby)
        self.assertLess(ruby.index("Digest::SHA256.file(archive).hexdigest == checksum"),
                        ruby.index('system "tar", "-xzf", archive'))
        self.assertIn('bin.install "tui-plist-editor"', ruby)
        self.assertIn('prefix.install "LICENSE"', ruby)
        self.assertIn('assert_match "v1.2.3", shell_output("#{bin}/tui-plist-editor --version")', ruby)

    def test_package_commit_is_a_deterministic_root_with_only_package_files(self):
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            repo = directory / "repo"
            repo.mkdir()
            output = directory / "output"
            output.mkdir()
            self.make_assets(output)
            (output / FORMULA).write_text("Not part of the bundle", encoding="ascii")
            with patch.object(release, "ROOT", repo):
                git = release.git
                git("init", "--quiet")
                (repo / "code.go").write_text("Not part of the bundle", encoding="ascii")
                git("add", "code.go")
                git("-c", "user.name=Test", "-c", "user.email=test@example.com",
                    "-c", "commit.gpgSign=false", "commit", "-m", "Source")
                sha = git("rev-parse", "HEAD")
                revision = release.package_commit(output, self.tag, sha)
                self.assertEqual(release.package_commit(output, self.tag, sha), revision)
                self.assertEqual(git("rev-list", "--parents", "-1", revision), revision)
                self.assertEqual(git("show", "-s", "--format=%ct", revision), git("show", "-s", "--format=%ct", sha))
                self.assertEqual(git("show", f"{revision}:{SOURCE}"), sha)
                self.assertEqual(git("ls-tree", "--name-only", revision).splitlines(),
                                 sorted([CHECKSUMS, SOURCE, *(archive_name(self.tag, arch) for arch in ARCHES)]))
                self.assertEqual(git("rev-parse", "HEAD"), sha)
                self.assertEqual(git("tag", "--list"), "")

    def test_publish_resumes_draft_and_tags_only_after_publication(self):
        sha = "b" * 40
        env = {
            "GITHUB_TOKEN": "mock-token",
            "GITHUB_EVENT_NAME": "workflow_dispatch",
            "GITHUB_REF": "refs/heads/main",
            "GITHUB_SERVER_URL": "https://example.com",
            "GITHUB_REPOSITORY": "owner/repo",
            "BREW_GIT_URL": self.ssh_url,
            "RELEASE_TAG": self.tag,
            "RELEASE_SHA": sha,
        }
        releases_url = "https://example.com/api/v1/repos/owner/repo/releases"
        assets_url = f"{releases_url}/1/assets"
        remote = None
        record = None
        assets = {}
        uploads = []
        pushes = []
        main = sha
        first = archive_name(self.tag, ARCHES[0])
        second = archive_name(self.tag, ARCHES[1])
        interrupted = False

        def api(token, output, method, url, status, *, payload=None, asset=None, response_type=dict):
            nonlocal record, interrupted
            self.assertEqual(token, env["GITHUB_TOKEN"])
            if method == "GET" and url == f"{releases_url}?limit=50&page=1":
                self.assertIs(response_type, list)
                return [] if record is None else [record.copy()]
            if method == "GET" and url == assets_url:
                self.assertIs(response_type, list)
                return list(assets.values())
            if method == "POST" and url == releases_url:
                self.assertIsNone(record)
                self.assertTrue(payload["draft"])
                self.assertEqual(payload["target_commitish"], sha)
                self.assertIn(sha, payload["body"])
                self.assertIn(self.revision, payload["body"])
                record = {"id": 1, **payload}
                return record.copy()
            if method == "POST" and url == f"{assets_url}?name={asset}":
                self.assertTrue(record["draft"])
                self.assertNotIn(asset, assets)
                if asset == second and not interrupted:
                    interrupted = True
                    raise ValueError("simulated upload interruption")
                uploads.append(asset)
                contents = (output / asset).read_bytes()
                assets[asset] = {"name": asset, "size": len(contents), "contents": contents}
                return assets[asset].copy()
            if method == "PATCH" and url == f"{releases_url}/1":
                self.assertEqual(set(assets), {first, second, CHECKSUMS, FORMULA})
                self.assertEqual(payload, {"draft": False})
                record.update(payload)
                return record.copy()
            self.fail(f"Unexpected API request: {method} {url}")

        def push(*args):
            nonlocal remote
            self.assertFalse(record["draft"])
            self.assertEqual(args, ("push", "--no-follow-tags", "origin",
                                    f"{self.revision}:refs/tags/brew-{self.tag}"))
            pushes.append(args)
            remote = self.revision

        with tempfile.TemporaryDirectory() as path:
            output = Path(path)
            self.make_assets(output)
            with (patch.dict(os.environ, env, clear=True),
                  patch.object(release, "git", return_value=sha),
                  patch.object(release, "package_commit", return_value=self.revision),
                  patch.object(release, "remote_package",
                               side_effect=lambda _, ref: main if ref == "refs/heads/main" else remote),
                  patch.object(release, "git_remote", side_effect=push),
                  patch.object(release, "api_request", side_effect=api),
                  patch.object(release, "asset_digest",
                               side_effect=lambda token, output, server, asset: hashlib.sha256(asset["contents"]).hexdigest())):
                with self.assertRaisesRegex(ValueError, "simulated upload interruption"):
                    release.publish(output)
                self.assertEqual(uploads, [first])
                self.assertEqual(pushes, [])

                original = assets[first]["contents"]
                assets[first]["contents"] = b"x" * len(original)
                with self.assertRaisesRegex(ValueError, "SHA-256"):
                    release.publish(output)
                self.assertEqual(uploads, [first])
                self.assertTrue(record["draft"])
                assets[first]["contents"] = original

                main = "c" * 40
                with self.assertRaisesRegex(ValueError, "main изменился"):
                    release.publish(output)
                self.assertEqual(uploads, [first])
                self.assertEqual(pushes, [])
                main = sha

                release.publish(output)
                release.publish(output)
                self.assertEqual(uploads, [first, second, CHECKSUMS, FORMULA])
                self.assertEqual(len(pushes), 1)
                original = assets[second]["contents"]
                assets[second]["contents"] = b"x" * len(original)
                with self.assertRaisesRegex(ValueError, "SHA-256"):
                    release.publish(output)
                self.assertEqual(len(pushes), 1)
                assets[second]["contents"] = original

                assets[second]["size"] += 1
                with self.assertRaises(ValueError):
                    release.publish(output)
                self.assertEqual(len(pushes), 1)

    def test_attachment_download_validates_origin_and_rejects_redirects(self):
        asset = {"browser_download_url": "https://example.com/attachments/id"}

        def download(args, **kwargs):
            self.assertNotIn("--location", args)
            self.assertNotIn("mock-token", args)
            self.assertEqual(kwargs["input"], b"Authorization: token mock-token\n")
            kwargs["stdout"].write(b"contents200")

        with tempfile.TemporaryDirectory() as path:
            with patch.object(release.subprocess, "run", side_effect=download):
                self.assertEqual(
                    release.asset_digest("mock-token", path, "https://example.com", asset),
                    hashlib.sha256(b"contents").hexdigest(),
                )
            with patch.object(release.subprocess, "run") as run:
                asset["browser_download_url"] = "https://evil.example/attachments/id"
                with self.assertRaisesRegex(ValueError, "URL вложения"):
                    release.asset_digest("mock-token", path, "https://example.com", asset)
                run.assert_not_called()
            asset["browser_download_url"] = "https://example.com/attachments/id"
            with patch.object(release.subprocess, "run",
                              side_effect=lambda *args, **kwargs: kwargs["stdout"].write(b"302")):
                with self.assertRaisesRegex(ValueError, "перенаправления"):
                    release.asset_digest("mock-token", path, "https://example.com", asset)

    def test_main_is_rechecked_before_draft_publication_and_package_tag(self):
        sha = "b" * 40
        env = {
            "GITHUB_TOKEN": "mock-token", "GITHUB_EVENT_NAME": "push",
            "GITHUB_REF": "refs/heads/main", "GITHUB_SERVER_URL": "https://example.com",
            "GITHUB_REPOSITORY": "owner/repo", "BREW_GIT_URL": self.ssh_url,
            "RELEASE_TAG": self.tag, "RELEASE_SHA": sha,
        }
        for stale_at in (2, 3):
            with self.subTest(stale_at=stale_at), tempfile.TemporaryDirectory() as path:
                output = Path(path)
                self.make_assets(output)
                record = None
                assets = {}
                checks = 0
                mutations = []

                def remote(_, ref):
                    nonlocal checks
                    if ref == "refs/heads/main":
                        checks += 1
                        return "c" * 40 if checks == stale_at else sha
                    return None

                def api(token, output, method, url, status, *, payload=None, asset=None, response_type=dict):
                    nonlocal record
                    if method == "GET" and "?limit=" in url:
                        return [] if record is None else [record.copy()]
                    if method == "GET":
                        return list(assets.values())
                    mutations.append(method)
                    if method == "POST" and asset is None:
                        record = {"id": 1, **payload}
                        return record.copy()
                    if method == "POST":
                        contents = (output / asset).read_bytes()
                        assets[asset] = {"name": asset, "size": len(contents), "contents": contents}
                        return assets[asset]
                    record.update(payload)
                    return record.copy()

                with (patch.dict(os.environ, env, clear=True),
                      patch.object(release, "git", return_value=sha),
                      patch.object(release, "package_commit", return_value=self.revision),
                      patch.object(release, "remote_package", side_effect=remote),
                      patch.object(release, "git_remote") as push,
                      patch.object(release, "api_request", side_effect=api),
                      patch.object(release, "asset_digest",
                                   side_effect=lambda token, output, server, asset: hashlib.sha256(asset["contents"]).hexdigest())):
                    with self.assertRaisesRegex(ValueError, "main изменился"):
                        release.publish(output)
                    push.assert_not_called()
                    self.assertEqual(record["draft"], stale_at == 2)
                    self.assertEqual("PATCH" in mutations, stale_at == 3)

    def test_publish_requires_ci_token(self):
        with patch.dict(os.environ, {}, clear=True), self.assertRaisesRegex(ValueError, "GITHUB_TOKEN"):
            release.publish(Path("."))

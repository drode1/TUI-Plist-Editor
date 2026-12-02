import hashlib
import json
import os
from pathlib import Path
import tarfile
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch

import release
from release import (CHECKSUMS, FORMULA, NAME, SOURCE, archive_name, brew_url, formula,
                     is_stable_tag, require_repo_url, third_party_notices, write_archive)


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

    def test_archive_is_repeatable_and_contains_only_cli_and_licenses(self):
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            root = directory / "repo"
            root.mkdir()
            (root / "LICENSE").write_bytes(b"project license")
            cli = directory / "first-name"
            cli.write_bytes(b"cli payload")
            notices = "# Third-party notices\nOpenTUI notice text\n"
            with patch.object(release, "ROOT", root):
                first = directory / "first.tar.gz"
                write_archive(cli, notices, first)
                renamed = cli.rename(directory / "second-name")
                os.utime(renamed, (123, 456))
                renamed.chmod(0o700)
                second = directory / "second.tar.gz"
                write_archive(renamed, notices, second)
            self.assertEqual(first.read_bytes(), second.read_bytes())

            with tarfile.open(first, "r:gz") as archive:
                self.assertEqual(archive.getnames(), [
                    NAME,
                    "LICENSE",
                    "THIRD_PARTY_NOTICES.md",
                ])
                cli_entry = archive.getmember(NAME)
                self.assertTrue(cli_entry.isfile())
                self.assertEqual((cli_entry.mode, cli_entry.mtime, cli_entry.uid, cli_entry.gid),
                                 (0o755, 0, 0, 0))
                with archive.extractfile(cli_entry) as executable:
                    self.assertEqual(executable.read(), b"cli payload")
                self.assertEqual(archive.extractfile("LICENSE").read(), b"project license")
                self.assertEqual(archive.extractfile("THIRD_PARTY_NOTICES.md").read(), notices.encode("utf-8"))

    def test_third_party_notices_include_opentui_crate_and_native_licenses(self):
        with tempfile.TemporaryDirectory() as path:
            root = Path(path)
            workspace = root / "crates" / "core"
            crate = root / "cargo" / "opentui"
            native = root / "native" / "darwin-arm64"
            workspace.mkdir(parents=True)
            crate.mkdir(parents=True)
            native.mkdir(parents=True)
            (workspace / "Cargo.toml").write_text("[package]", encoding="utf-8")
            (crate / "Cargo.toml").write_text("[package]", encoding="utf-8")
            (crate / "LICENSE").write_text("OpenTUI crate license", encoding="utf-8")
            (native / "NOTICE").write_text("OpenTUI notice text", encoding="utf-8")
            native_files = ("FFMPEG-SOURCE.md", "AUTHORS-LIBWEBP", "PATENTS-LIBWEBP")
            for filename in native_files:
                (native / filename).write_text(f"Native notice {filename}", encoding="utf-8")
            metadata = {
                "workspace_members": ["path+file:///workspace/crates/core#plist-editor-core@0.3.0"],
                "packages": [
                    {
                        "id": "path+file:///workspace/crates/core#plist-editor-core@0.3.0",
                        "name": "plist-editor-core",
                        "version": "0.3.0",
                        "manifest_path": str(workspace / "Cargo.toml"),
                        "source": None,
                        "license": "MIT",
                        "license_file": None,
                    },
                    {
                        "id": "registry+https://github.com/rust-lang/crates.io-index#opentui@0.9.12",
                        "name": "opentui",
                        "version": "0.9.12",
                        "manifest_path": str(crate / "Cargo.toml"),
                        "source": "registry+https://github.com/rust-lang/crates.io-index",
                        "license": "MIT",
                        "license_file": None,
                    },
                ],
            }
            with (patch.object(release, "ROOT", root),
                  patch.object(release.subprocess, "run",
                               return_value=SimpleNamespace(stdout=json.dumps(metadata)))):
                notices = third_party_notices(native)

        self.assertIn("## opentui 0.9.12", notices)
        self.assertIn("OpenTUI crate license", notices)
        self.assertIn("OpenTUI notice text", notices)
        for filename in native_files:
            self.assertIn(f"Native notice {filename}", notices)
        self.assertNotIn("plist-editor-core", notices)

    def test_build_packages_cli_and_writes_its_checksum(self):
        with tempfile.TemporaryDirectory() as path:
            root = Path(path)
            (root / "LICENSE").write_bytes(b"project license")
            output = root / "release"
            target = "aarch64-apple-darwin"
            native = root / "target" / "native" / target
            native.mkdir(parents=True)
            binary_payload = b"arm64 CLI payload"

            def run(command, **kwargs):
                if command[0] == "python3":
                    self.assertEqual(command[-1], target)
                    return SimpleNamespace(stdout=f"{native}\n")
                self.assertEqual(command[:2], ["cargo", "build"])
                self.assertEqual(command[command.index("--target") + 1], target)
                self.assertEqual(command[command.index("--bin") + 1], NAME)
                self.assertEqual(kwargs["env"]["RELEASE_VERSION"], "1.2.3")
                self.assertEqual(kwargs["env"]["MACOSX_DEPLOYMENT_TARGET"], "13.0")
                self.assertEqual(kwargs["env"]["OPENTUI_LIB_DIR"], str(native))
                target_dir = root / "target" / target / "release"
                target_dir.mkdir(parents=True)
                (target_dir / NAME).write_bytes(binary_payload)
                return SimpleNamespace(stdout="")

            with (patch.object(release, "ROOT", root),
                  patch.object(release.platform, "system", return_value="Darwin"),
                  patch.object(release.platform, "machine", return_value="arm64"),
                  patch.object(release.subprocess, "run", side_effect=run),
                  patch.object(release, "third_party_notices", return_value="notices")):
                release.build(self.tag, output)

            archive = output / "tui-plist-editor-v1.2.3-darwin-arm64.tar.gz"
            self.assertEqual({path.name for path in output.iterdir()}, {archive.name, CHECKSUMS})
            with tarfile.open(archive, "r:gz") as package:
                self.assertEqual(package.extractfile(NAME).read(), binary_payload)
            digest = hashlib.sha256(archive.read_bytes()).hexdigest()
            self.assertEqual((output / CHECKSUMS).read_text(encoding="ascii"),
                             f"{digest}  {archive.name}\n")

    def test_build_rejects_linux_without_running_build_commands(self):
        with (tempfile.TemporaryDirectory() as path,
              patch.object(release.platform, "system", return_value="Linux"),
              patch.object(release.subprocess, "run") as command,
              self.assertRaisesRegex(ValueError, "macOS SDK")):
            release.build(self.tag, Path(path) / "release")
        command.assert_not_called()

    def test_build_rejects_intel_host_for_apple_silicon_release(self):
        with (tempfile.TemporaryDirectory() as path,
              patch.object(release.platform, "system", return_value="Darwin"),
              patch.object(release.platform, "machine", return_value="x86_64"),
              patch.object(release.subprocess, "run") as command,
              self.assertRaisesRegex(ValueError, "Apple Silicon")):
            release.build(self.tag, Path(path) / "release")
        command.assert_not_called()

    def make_assets(self, directory):
        archive = archive_name(self.tag)
        contents = b"release asset"
        (directory / archive).write_bytes(contents)
        digest = hashlib.sha256(contents).hexdigest()
        (directory / CHECKSUMS).write_text(f"{digest}  {archive}\n", encoding="ascii")

    def test_formula_declares_pinned_ssh_package_and_verified_cli_archive(self):
        digest = "b" * 64
        ruby = formula(self.repo_url, self.ssh_url, self.tag, self.revision, digest)
        self.assertIn(f'url "{self.ssh_url}", using: :git, tag: "brew-{self.tag}", revision: "{self.revision}"', ruby)
        self.assertIn('version "1.2.3"', ruby)
        self.assertIn('license "MIT"', ruby)
        self.assertIn('depends_on macos: :ventura', ruby)
        self.assertIn('depends_on arch: :arm64', ruby)
        archive = "tui-plist-editor-v1.2.3-darwin-arm64.tar.gz"
        self.assertIn(f'Digest::SHA256.file("{archive}").hexdigest == "{digest}"', ruby)
        self.assertIn(f'system "tar", "-xzf", "{archive}", "{NAME}", "LICENSE", "THIRD_PARTY_NOTICES.md"', ruby)
        self.assertIn('bin.install "tui-plist-editor"', ruby)
        self.assertIn('prefix.install "LICENSE"', ruby)
        self.assertIn('prefix.install "THIRD_PARTY_NOTICES.md"', ruby)
        self.assertIn('assert_match "tui-plist-editor v1.2.3", shell_output("#{bin}/tui-plist-editor --version")', ruby)

    def test_package_commit_is_a_deterministic_root_with_only_package_files(self):
        with tempfile.TemporaryDirectory() as path:
            directory = Path(path)
            repo = directory / "repo"
            repo.mkdir()
            output = directory / "output"
            output.mkdir()
            self.make_assets(output)
            (output / FORMULA).write_text("Unrelated output file", encoding="ascii")
            with patch.object(release, "ROOT", repo):
                git = release.git
                git("init", "--quiet")
                (repo / "source.rs").write_text("Unrelated source file", encoding="ascii")
                git("add", "source.rs")
                git("-c", "user.name=Test", "-c", "user.email=test@example.com",
                    "-c", "commit.gpgSign=false", "commit", "-m", "Source")
                sha = git("rev-parse", "HEAD")
                revision = release.package_commit(output, self.tag, sha)
                self.assertEqual(release.package_commit(output, self.tag, sha), revision)
                self.assertEqual(git("rev-list", "--parents", "-1", revision), revision)
                self.assertEqual(git("show", "-s", "--format=%ct", revision), git("show", "-s", "--format=%ct", sha))
                self.assertEqual(git("show", f"{revision}:{SOURCE}"), sha)
                self.assertEqual(git("ls-tree", "--name-only", revision).splitlines(),
                                 sorted([CHECKSUMS, SOURCE, archive_name(self.tag)]))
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
        deleted = []
        main = sha
        first = archive_name(self.tag)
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
                if asset == CHECKSUMS and not interrupted:
                    interrupted = True
                    raise ValueError("simulated upload interruption")
                uploads.append(asset)
                contents = (output / asset).read_bytes()
                assets[asset] = {"id": len(uploads), "name": asset, "size": len(contents), "contents": contents}
                return assets[asset].copy()
            if method == "DELETE":
                self.assertTrue(record["draft"])
                self.assertEqual(status, 204)
                name, = [name for name, item in assets.items() if url == f"{assets_url}/{item['id']}"]
                deleted.append(name)
                del assets[name]
                return None
            if method == "PATCH" and url == f"{releases_url}/1":
                self.assertEqual(set(assets), {first, CHECKSUMS, FORMULA})
                self.assertFalse(payload["draft"])
                for item in assets.values():
                    digest = hashlib.sha256(item["contents"]).hexdigest()
                    self.assertIn(f"`{item['name']}`: `{digest}` (`{item['id']}`)", payload["body"])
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
                  patch.object(release, "api_request", side_effect=api)):
                with self.assertRaisesRegex(ValueError, "simulated upload interruption"):
                    release.publish(output)
                self.assertEqual(uploads, [first])
                self.assertEqual(pushes, [])

                contents = assets[first]["contents"]
                assets[first]["contents"] = b"x" * len(contents)
                body = record["body"]
                record["body"] = "Чужой черновик"
                with self.assertRaisesRegex(ValueError, "Черновик"):
                    release.publish(output)
                self.assertEqual(deleted, [])
                record["body"] = body

                main = "c" * 40
                with self.assertRaisesRegex(ValueError, "main изменился"):
                    release.publish(output)
                self.assertEqual(uploads, [first])
                self.assertEqual(pushes, [])
                main = sha

                release.publish(output)
                self.assertIn(f'url "{self.ssh_url}"', assets[FORMULA]["contents"].decode("ascii"))
                self.assertEqual(assets[first]["contents"], contents)
                release.publish(output)
                self.assertEqual(uploads, [first, first, CHECKSUMS, FORMULA])
                self.assertEqual(deleted, [first])
                self.assertEqual(len(pushes), 1)
                asset_id = assets[CHECKSUMS]["id"]
                assets[CHECKSUMS]["id"] = 999
                with self.assertRaisesRegex(ValueError, "ожидаемых вложений"):
                    release.publish(output)
                self.assertEqual(len(pushes), 1)
                self.assertEqual(deleted, [first])
                assets[CHECKSUMS]["id"] = asset_id

                assets[CHECKSUMS]["size"] += 1
                with self.assertRaises(ValueError):
                    release.publish(output)
                self.assertEqual(len(pushes), 1)

    def test_delete_attachment_accepts_empty_204_response(self):
        def response(args, **kwargs):
            self.assertNotIn("mock-token", args)
            self.assertEqual(kwargs["input"], "Authorization: token mock-token\n")
            return release.subprocess.CompletedProcess(args, 0, stdout="\n204")

        with patch.object(release.subprocess, "run", side_effect=response):
            self.assertIsNone(release.api_request(
                "mock-token", Path("."), "DELETE",
                "https://example.com/api/v1/repos/owner/repo/releases/1/assets/2", 204,
            ))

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
                        assets[asset] = {"id": len(assets) + 1, "name": asset, "size": (output / asset).stat().st_size}
                        return assets[asset]
                    record.update(payload)
                    return record.copy()

                with (patch.dict(os.environ, env, clear=True),
                      patch.object(release, "git", return_value=sha),
                      patch.object(release, "package_commit", return_value=self.revision),
                      patch.object(release, "remote_package", side_effect=remote),
                      patch.object(release, "git_remote") as push,
                      patch.object(release, "api_request", side_effect=api)):
                    with self.assertRaisesRegex(ValueError, "main изменился"):
                        release.publish(output)
                    push.assert_not_called()
                    self.assertEqual(record["draft"], stale_at == 2)
                    self.assertEqual("PATCH" in mutations, stale_at == 3)

    def test_publish_requires_ci_token(self):
        with patch.dict(os.environ, {}, clear=True), self.assertRaisesRegex(ValueError, "GITHUB_TOKEN"):
            release.publish(Path("."))

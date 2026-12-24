import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import ANY, call, patch

from publish_github import find_release, publish


class GitHubReleaseTests(unittest.TestCase):
    repo = "example/project"
    tag = "v1.2.3"
    sha = "a" * 40
    tag_endpoint = f"repos/{repo}/git/ref/tags/{tag}"
    release_endpoint = f"repos/{repo}/releases/42"
    assets_endpoint = f"{release_endpoint}/assets?per_page=100"

    def setUp(self):
        self.output = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.api = self.enterContext(patch("publish_github.api"))
        self.gh = self.enterContext(patch("publish_github.gh"))
        self.find = self.enterContext(patch("publish_github.find_release"))
        self.assets = []
        archive = "tui-plist-editor-v1.2.3-darwin-arm64.tar.gz"
        payload = b"arm64"
        manifest = f"{hashlib.sha256(payload).hexdigest()}  {archive}\n".encode("ascii")
        files = {archive: payload, "SHA256SUMS": manifest}
        for name, content in files.items():
            (self.output / name).write_bytes(content)
            self.assets.append(
                {
                    "name": name,
                    "state": "uploaded",
                    "digest": "sha256:" + hashlib.sha256(content).hexdigest(),
                }
            )
        self.release = {
            "id": 42,
            "tag_name": self.tag,
            "draft": True,
            "prerelease": False,
            "html_url": f"https://github.com/{self.repo}/releases/tag/{self.tag}",
        }
        self.published = self.release | {"draft": False}
        self.tip = {"object": {"type": "commit", "sha": self.sha}}

    def publish(self):
        publish(self.repo, self.tag, self.sha, self.output)

    def upload_calls(self, names):
        return [
            call(
                "api",
                "--method",
                "POST",
                "-H",
                "Content-Type: application/octet-stream",
                "--input",
                str(self.output / name),
                f"https://uploads.github.com/repos/{self.repo}/releases/42/assets?name={name}",
            )
            for name in names
        ]

    def test_create_draft_upload_all_assets_then_publish(self):
        self.find.side_effect = [None, self.release]
        self.api.side_effect = [self.tip, [[]], [self.assets], self.tip, self.published]
        self.publish()
        self.assertEqual(
            self.gh.call_args_list[0],
            call(
                "release",
                "create",
                self.tag,
                "--repo",
                self.repo,
                "--draft",
                "--verify-tag",
                "--target",
                self.sha,
                "--title",
                f"Выпустил {self.tag}",
                "--notes",
                ANY,
            ),
        )
        self.assertEqual(
            self.gh.call_args_list[1:],
            self.upload_calls(sorted(asset["name"] for asset in self.assets)),
        )
        self.assertEqual(
            self.find.call_args_list,
            [call(self.repo, self.tag), call(self.repo, self.tag)],
        )
        self.assertEqual(
            self.api.call_args_list[-3:],
            [
                call(self.assets_endpoint, "--paginate", "--slurp"),
                call(self.tag_endpoint),
                call(self.release_endpoint, "--method", "PATCH", "-F", "draft=false"),
            ],
        )

    def test_retry_draft_only_uploads_missing_assets(self):
        self.find.return_value = self.release
        self.api.side_effect = [
            self.tip,
            [self.assets[:1]],
            [self.assets],
            self.tip,
            self.published,
        ]
        self.publish()
        self.gh.assert_called_once_with(
            "api",
            "--method",
            "POST",
            "-H",
            "Content-Type: application/octet-stream",
            "--input",
            str(self.output / "SHA256SUMS"),
            f"https://uploads.github.com/repos/{self.repo}/releases/42/assets?name=SHA256SUMS",
        )
        self.find.assert_called_once_with(self.repo, self.tag)
        self.assertEqual(self.api.call_args.args[0], self.release_endpoint)

    def test_existing_published_release_is_unchanged(self):
        self.release["draft"] = False
        self.find.return_value = self.release
        self.api.side_effect = [self.tip, [self.assets]]
        self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_published_release_with_missing_asset_is_not_modified(self):
        self.release["draft"] = False
        self.find.return_value = self.release
        self.api.side_effect = [self.tip, [self.assets[:1]]]
        with self.assertRaisesRegex(ValueError, "published release.*missing"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_conflicting_digest_is_not_overwritten(self):
        self.assets[0]["digest"] = "sha256:" + "b" * 64
        self.find.return_value = self.release
        self.api.side_effect = [self.tip, [self.assets]]
        with self.assertRaisesRegex(ValueError, "Conflicting asset"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_moved_tag_does_not_publish_draft(self):
        self.find.return_value = self.release
        self.api.side_effect = [
            self.tip,
            [self.assets],
            {"object": {"type": "commit", "sha": "b" * 40}},
        ]
        with self.assertRaisesRegex(ValueError, "no longer points"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args, call(self.tag_endpoint))

    def test_annotated_tag_resolves_to_the_verified_commit(self):
        tag_sha = "b" * 40
        self.release["draft"] = False
        self.find.return_value = self.release
        self.api.side_effect = [
            {"object": {"type": "tag", "sha": tag_sha}},
            self.tip,
            [self.assets],
        ]
        self.publish()
        self.assertEqual(
            self.api.call_args_list[:2],
            [call(self.tag_endpoint), call(f"repos/{self.repo}/git/tags/{tag_sha}")],
        )
        self.gh.assert_not_called()

    def test_brew_prefixed_tag_does_not_publish(self):
        with self.assertRaises(ValueError):
            publish(self.repo, "brew-v1.2.3", self.sha, self.output)
        self.api.assert_not_called()
        self.gh.assert_not_called()
        self.find.assert_not_called()

    def test_empty_archive_is_rejected_before_contacting_github(self):
        (self.output / self.assets[0]["name"]).write_bytes(b"")
        with self.assertRaisesRegex(ValueError, "Empty release archive"):
            self.publish()
        self.api.assert_not_called()
        self.gh.assert_not_called()
        self.find.assert_not_called()

    def test_wrong_checksum_manifest_is_rejected_before_contacting_github(self):
        (self.output / "SHA256SUMS").write_text("invalid\n")
        with self.assertRaisesRegex(ValueError, "SHA256SUMS does not match"):
            self.publish()
        self.api.assert_not_called()
        self.gh.assert_not_called()
        self.find.assert_not_called()

    def test_patch_must_confirm_the_exact_published_release(self):
        for key, value in (
            ("id", 43),
            ("draft", True),
            ("tag_name", "v2.0.0"),
            ("prerelease", True),
        ):
            with self.subTest(key=key):
                self.api.reset_mock()
                self.gh.reset_mock()
                self.find.reset_mock()
                self.find.return_value = self.release
                self.api.side_effect = [
                    self.tip,
                    [self.assets],
                    self.tip,
                    self.published | {key: value},
                ]
                with self.assertRaisesRegex(ValueError, "did not confirm publication"):
                    self.publish()

    def test_missing_draft_after_create_is_an_error(self):
        self.find.side_effect = [None, None]
        self.api.side_effect = [self.tip]
        with self.assertRaisesRegex(ValueError, "Could not find the new draft"):
            self.publish()
        self.gh.assert_called_once()


class FindReleaseTests(unittest.TestCase):
    repo = "example/project"
    tag = "v1.2.3"

    def test_draft_is_found_by_tag_even_when_rest_list_is_empty(self):
        payload = {
            "databaseId": 42,
            "tagName": self.tag,
            "isDraft": True,
            "isPrerelease": False,
            "url": f"https://github.com/{self.repo}/releases/tag/untagged-abc",
        }
        completed = subprocess.CompletedProcess(
            args=[], returncode=0, stdout=json.dumps(payload), stderr=""
        )
        with patch("publish_github.subprocess.run", return_value=completed) as run:
            release = find_release(self.repo, self.tag)
        run.assert_called_once_with(
            [
                "gh",
                "release",
                "view",
                self.tag,
                "--repo",
                self.repo,
                "--json",
                "databaseId,tagName,isDraft,isPrerelease,url",
            ],
            text=True,
            capture_output=True,
        )
        self.assertEqual(
            release,
            {
                "id": 42,
                "tag_name": self.tag,
                "draft": True,
                "prerelease": False,
                "html_url": payload["url"],
            },
        )

    def test_missing_release_returns_none(self):
        completed = subprocess.CompletedProcess(
            args=[], returncode=1, stdout="", stderr="release not found\n"
        )
        with patch("publish_github.subprocess.run", return_value=completed):
            self.assertIsNone(find_release(self.repo, self.tag))

    def test_view_errors_are_not_treated_as_missing_releases(self):
        completed = subprocess.CompletedProcess(
            args=["gh"], returncode=1, stdout="", stderr="HTTP 401"
        )
        with patch("publish_github.subprocess.run", return_value=completed):
            with self.assertRaises(subprocess.CalledProcessError):
                find_release(self.repo, self.tag)

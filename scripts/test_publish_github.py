import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import ANY, call, patch

from publish_github import publish


class GitHubReleaseTests(unittest.TestCase):
    repo = "example/project"
    tag = "brew-v1.2.3"
    sha = "a" * 40
    tag_endpoint = f"repos/{repo}/git/ref/tags/{tag}"
    releases_endpoint = f"repos/{repo}/releases?per_page=100"
    release_endpoint = f"repos/{repo}/releases/42"
    assets_endpoint = f"{release_endpoint}/assets?per_page=100"

    def setUp(self):
        self.output = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.api = self.enterContext(patch("publish_github.api"))
        self.gh = self.enterContext(patch("publish_github.gh"))
        self.assets = []
        archive = "tui-plist-editor-v1.2.3-darwin-arm64.tar.gz"
        payload = b"arm64"
        manifest = f"{hashlib.sha256(payload).hexdigest()}  {archive}\n".encode("ascii")
        files = {archive: payload, "SHA256SUMS": manifest}
        for name, content in files.items():
            (self.output / name).write_bytes(content)
            self.assets.append({"name": name, "state": "uploaded",
                                "digest": "sha256:" + hashlib.sha256(content).hexdigest()})
        self.release = {"id": 42, "tag_name": self.tag, "draft": True, "prerelease": False,
                        "html_url": f"https://github.com/{self.repo}/releases/tag/{self.tag}"}
        self.published = self.release | {"draft": False}
        self.tip = {"object": {"type": "commit", "sha": self.sha}}

    def publish(self):
        publish(self.repo, self.tag, self.sha, self.output)

    def test_create_draft_upload_all_assets_then_publish(self):
        self.api.side_effect = [self.tip, [[]], [[self.release]], [[]], [self.assets],
                                self.tip, self.published]
        self.publish()
        self.assertEqual(self.gh.call_args_list, [
            call("release", "create", self.tag, "--repo", self.repo, "--draft", "--verify-tag",
                 "--target", self.sha, "--title", f"Выпустил {self.tag}",
                 "--notes", ANY),
            call("release", "upload", self.tag, "--repo", self.repo,
                 *(str(self.output / asset["name"]) for asset in
                   sorted(self.assets, key=lambda asset: asset["name"]))),
        ])
        self.assertEqual(self.api.call_args_list[-3:], [
            call(self.assets_endpoint, "--paginate", "--slurp"), call(self.tag_endpoint),
            call(self.release_endpoint, "--method", "PATCH", "-F", "draft=false"),
        ])

    def test_retry_draft_only_uploads_missing_assets(self):
        self.api.side_effect = [self.tip, [[], [self.release]], [self.assets[:1]],
                                [self.assets], self.tip, self.published]
        self.publish()
        self.gh.assert_called_once_with("release", "upload", self.tag, "--repo", self.repo,
                                        str(self.output / "SHA256SUMS"))
        self.assertEqual(self.api.call_args.args[0], self.release_endpoint)

    def test_existing_published_release_is_unchanged(self):
        self.release["draft"] = False
        self.api.side_effect = [self.tip, [[self.release]], [self.assets]]
        self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_published_release_with_missing_asset_is_not_modified(self):
        self.release["draft"] = False
        self.api.side_effect = [self.tip, [[self.release]], [self.assets[:1]]]
        with self.assertRaisesRegex(ValueError, "published release.*missing"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_conflicting_digest_is_not_overwritten(self):
        self.assets[0]["digest"] = "sha256:" + "b" * 64
        self.api.side_effect = [self.tip, [[self.release]], [self.assets]]
        with self.assertRaisesRegex(ValueError, "Conflicting asset"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args.args[0], self.assets_endpoint)

    def test_moved_tag_does_not_publish_draft(self):
        self.api.side_effect = [self.tip, [[self.release]], [self.assets],
                                {"object": {"type": "commit", "sha": "b" * 40}}]
        with self.assertRaisesRegex(ValueError, "no longer points"):
            self.publish()
        self.gh.assert_not_called()
        self.assertEqual(self.api.call_args, call(self.tag_endpoint))

    def test_annotated_tag_resolves_to_the_verified_commit(self):
        tag_sha = "b" * 40
        self.api.side_effect = [{"object": {"type": "tag", "sha": tag_sha}}, self.tip,
                                [[self.published]], [self.assets]]
        self.publish()
        self.assertEqual(self.api.call_args_list[:2],
                         [call(self.tag_endpoint), call(f"repos/{self.repo}/git/tags/{tag_sha}")])
        self.gh.assert_not_called()

    def test_plain_version_tag_does_not_publish(self):
        with self.assertRaisesRegex(ValueError, "brew-v"):
            publish(self.repo, "v1.2.3", self.sha, self.output)
        self.api.assert_not_called()
        self.gh.assert_not_called()

    def test_empty_archive_is_rejected_before_contacting_github(self):
        (self.output / self.assets[0]["name"]).write_bytes(b"")
        with self.assertRaisesRegex(ValueError, "Empty release archive"):
            self.publish()
        self.api.assert_not_called()
        self.gh.assert_not_called()

    def test_wrong_checksum_manifest_is_rejected_before_contacting_github(self):
        (self.output / "SHA256SUMS").write_text("invalid\n")
        with self.assertRaisesRegex(ValueError, "SHA256SUMS does not match"):
            self.publish()
        self.api.assert_not_called()
        self.gh.assert_not_called()

    def test_patch_must_confirm_the_exact_published_release(self):
        for key, value in (("id", 43), ("draft", True), ("tag_name", "v2.0.0"),
                           ("prerelease", True)):
            with self.subTest(key=key):
                self.api.side_effect = [self.tip, [[self.release]], [self.assets], self.tip,
                                        self.published | {key: value}]
                with self.assertRaisesRegex(ValueError, "did not confirm publication"):
                    self.publish()

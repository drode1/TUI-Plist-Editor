#!/usr/bin/env python3
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import struct
import subprocess
import sys
import tarfile
from urllib.parse import urlsplit


NAME = "tui-plist-editor"
RUST_TARGET = "aarch64-apple-darwin"
CHECKSUMS = "SHA256SUMS"
SOURCE = "SOURCE"
FORMULA = f"{NAME}.rb"
RELEASE_NOTES = (
    "Собрал tui-plist-editor для macOS arm64. "
    "Включил в архив LICENSE и THIRD_PARTY_NOTICES.md. Приложил SHA-256."
)
ROOT = Path(__file__).resolve().parents[1]
NATIVE_NOTICE_FILENAMES = ("FFMPEG-SOURCE.md", "AUTHORS-LIBWEBP", "PATENTS-LIBWEBP")


def is_stable_tag(tag):
    return re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", tag) is not None


def require_tag(tag):
    if not is_stable_tag(tag):
        raise ValueError("Требуется стабильный тег vX.Y.Z.")
    return tag


def require_repo_url(url):
    url = url.rstrip("/")
    if not re.fullmatch(r"https://[A-Za-z0-9.-]+(?::[0-9]+)?(?:/[A-Za-z0-9_.-]+){2,}", url):
        raise ValueError("Требуется HTTPS URL репозитория Forgejo без учётных данных.")
    if any(part in (".", "..") for part in url.split("/")[3:]):
        raise ValueError("Требуется канонический URL репозитория Forgejo.")
    return url


def archive_name(tag):
    return f"{NAME}-{tag}-darwin-arm64.tar.gz"


def write_archive(binary, notices, output):
    with (output.open("wb") as dst,
          gzip.GzipFile(filename="", fileobj=dst, mode="wb", mtime=0) as compressed,
          tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as tar):
        for path, name, mode in ((binary, NAME, 0o755), (ROOT / "LICENSE", "LICENSE", 0o644)):
            entry = tarfile.TarInfo(name)
            entry.mode = mode
            with path.open("rb") as src:
                entry.size = os.fstat(src.fileno()).st_size
                tar.addfile(entry, src)

        payload = notices.encode("utf-8")
        entry = tarfile.TarInfo("THIRD_PARTY_NOTICES.md")
        entry.size = len(payload)
        tar.addfile(entry, io.BytesIO(payload))


def _notice_files(directory):
    patterns = ("LICENSE*", "LICENCE*", "COPYING*", "NOTICE*")
    found = {path for pattern in patterns for path in directory.glob(pattern) if path.is_file()}
    licenses = directory / "licenses"
    if licenses.is_dir():
        found.update(path for path in licenses.rglob("*") if path.is_file())
    return sorted(found)


def third_party_notices(native_dir):
    env = os.environ | {"CARGO_HOME": str(ROOT / "target" / "cargo-home")}
    metadata = subprocess.run(
        ["cargo", "metadata", "--filter-platform", RUST_TARGET,
         "--format-version", "1", "--locked"],
        cwd=ROOT, env=env, check=True, capture_output=True, text=True,
    ).stdout
    cargo = json.loads(metadata)
    workspace_members = set(cargo["workspace_members"])
    packages = cargo["packages"]
    sections = ["# Third-party notices", ""]
    for package in sorted(packages, key=lambda item: (item["name"], item["version"])):
        if package["id"] in workspace_members:
            continue
        package_root = Path(package["manifest_path"]).parent
        candidates = _notice_files(package_root)
        license_file = package.get("license_file")
        if license_file:
            declared = Path(license_file)
            if not declared.is_absolute():
                declared = package_root / declared
            if declared.is_file():
                candidates.insert(0, declared)
        candidates = list(dict.fromkeys(candidates))
        license_id = package.get("license") or "not specified"
        if not candidates and license_id == "not specified":
            raise ValueError(f"No license metadata or notice file found for {package['name']}.")
        sections.extend((
            f"## {package['name']} {package['version']}",
            "",
            f"- Source: {package.get('source') or 'local path dependency'}",
            f"- License: {license_id}",
            "",
        ))
        for path in candidates:
            sections.extend((f"### {path.relative_to(package_root).as_posix()}", "",
                             path.read_text(encoding="utf-8", errors="replace").rstrip(), ""))

    if len(sections) == 2:
        raise ValueError("Cargo metadata did not contain any third-party packages.")

    paths = set(_notice_files(native_dir))
    for filename in NATIVE_NOTICE_FILENAMES:
        paths.update(path for path in native_dir.rglob(filename) if path.is_file())
    for path in sorted(paths):
        sections.extend((
            f"## OpenTUI native distribution: {native_dir.name}/{path.relative_to(native_dir).as_posix()}",
            "",
            path.read_text(encoding="utf-8", errors="replace").rstrip(),
            "",
        ))
    return "\n".join(sections).rstrip() + "\n"


def archive_digest(output, tag):
    with (output / archive_name(tag)).open("rb") as asset:
        return hashlib.file_digest(asset, "sha256").hexdigest()


def checksum_list(tag, digest):
    return f"{digest}  {archive_name(tag)}\n"


def brew_url(url, repo_url):
    match = re.fullmatch(
        r"ssh://git@[A-Za-z0-9.-]+(?::[0-9]+)?(?:/[A-Za-z0-9_.-]+){2,}\.git", url,
    )
    if match:
        ssh, https = urlsplit(url), urlsplit(repo_url)
        if ssh.hostname == https.hostname and ssh.path[:-4].casefold() == https.path.casefold():
            return url
    raise ValueError("Требуется SSH URL того же репозитория Forgejo для Homebrew.")


def require_sha(sha):
    if not re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", sha):
        raise ValueError("Некорректный SHA коммита.")
    return sha


def formula(repo_url, brew_git_url, tag, revision, checksum):
    cli_version = f"{NAME} {tag}"
    archive = archive_name(tag)
    return f'''require "digest"

class TuiPlistEditor < Formula
  desc "Create and manage launchd jobs in the terminal"
  homepage "{repo_url}"
  url "{brew_git_url}", using: :git, tag: "brew-{tag}", revision: "{revision}"
  version "{tag[1:]}"
  license "MIT"

  depends_on macos: :ventura
  depends_on arch: :arm64

  def install
    raise "SHA-256 mismatch for {archive}" unless Digest::SHA256.file("{archive}").hexdigest == "{checksum}"

    system "tar", "-xzf", "{archive}", "{NAME}", "LICENSE", "THIRD_PARTY_NOTICES.md"
    bin.install "{NAME}"
    prefix.install "LICENSE"
    prefix.install "THIRD_PARTY_NOTICES.md"
  end

  test do
    assert_match "{cli_version}", shell_output("#{{bin}}/{NAME} --version")
    assert_path_exists prefix/"THIRD_PARTY_NOTICES.md"
  end
end
'''


def fetch_opentui_lib_dir(target):
    result = subprocess.run(
        ["python3", "-B", "scripts/fetch-opentui.py", target],
        cwd=ROOT, check=True, capture_output=True, text=True,
    )
    native_dir = Path(result.stdout.strip())
    if not native_dir.is_absolute() or not native_dir.is_dir():
        raise ValueError(f"fetch-opentui.py не вернул абсолютный каталог для {target}.")
    return native_dir


def build(tag, output):
    tag = require_tag(tag)
    output.mkdir(parents=True, exist_ok=True)
    native_dir = fetch_opentui_lib_dir(RUST_TARGET)
    env = os.environ | {
        "CARGO_HOME": str(ROOT / "target" / "cargo-home"),
        "MACOSX_DEPLOYMENT_TARGET": "13.0",
        "OPENTUI_LIB_DIR": str(native_dir),
        "RELEASE_VERSION": tag.removeprefix("v"),
    }
    command = ["cargo", "build", "--locked", "--release", "--bin", NAME, "--target", RUST_TARGET]
    if platform.system() == "Linux":
        command = ["sh", "scripts/with-darwin-linker.sh", *command]
    subprocess.run(command, cwd=ROOT, env=env, check=True)
    binary = ROOT / "target" / RUST_TARGET / "release" / NAME
    with binary.open("rb") as executable:
        # mach_header_64: MH_MAGIC_64, CPU_TYPE_ARM64, CPU_SUBTYPE_ARM64_ALL, MH_EXECUTE.
        if executable.read(16) != struct.pack("<4I", 0xFEEDFACF, 0x0100000C, 0, 2):
            raise ValueError("Для выпуска нужен исполняемый Mach-O arm64.")
    write_archive(binary, third_party_notices(native_dir), output / archive_name(tag))
    digest = archive_digest(output, tag)
    (output / CHECKSUMS).write_text(checksum_list(tag, digest), encoding="ascii")


def git(*args, input=None, env=None):
    return subprocess.run(
        ["git", *args], cwd=ROOT, check=True, stdout=subprocess.PIPE,
        input=input, encoding="utf-8", env=env, timeout=120,
    ).stdout.removesuffix("\n")


def package_commit(output, tag, sha):
    timestamp = git("show", "-s", "--format=%ct", sha)
    date = f"@{timestamp} +0000"
    env = os.environ | {
        "GIT_AUTHOR_NAME": "Forgejo Actions",
        "GIT_AUTHOR_EMAIL": "forgejo-actions@localhost",
        "GIT_AUTHOR_DATE": date,
        "GIT_COMMITTER_NAME": "Forgejo Actions",
        "GIT_COMMITTER_EMAIL": "forgejo-actions@localhost",
        "GIT_COMMITTER_DATE": date,
    }
    names = (archive_name(tag), CHECKSUMS)
    # ls-tree и mktree используют одно экранирование имён. Переносим записи
    # корня целиком, не разворачивая поддеревья и не меняя рабочий индекс.
    source_entries = git("-c", "core.quotePath=true", "ls-tree", sha).splitlines()
    reserved = (*names, SOURCE)
    if any(entry.partition("\t")[2] in reserved for entry in source_entries):
        raise ValueError("Имя файла пакета уже занято в дереве исходников.")
    entries = {
        name: git("hash-object", "-w", "--no-filters", "--", str((output / name).resolve()))
        for name in names
    }
    entries[SOURCE] = git("hash-object", "-w", "--stdin", input=f"{sha}\n")
    source_entries.extend(f"100644 blob {oid}\t{name}" for name, oid in entries.items())
    tree = git("mktree", input="\n".join(source_entries) + "\n")
    return require_sha(git(
        "-c", "commit.gpgSign=false", "-c", "i18n.commitEncoding=UTF-8",
        "commit-tree", tree, "-p", sha, input=f"Собрал пакет Homebrew для {tag}\n", env=env,
    ))


def git_remote(*args):
    return git(*args, env=os.environ | {
        "GIT_TERMINAL_PROMPT": "0", "GIT_HTTP_LOW_SPEED_LIMIT": "1", "GIT_HTTP_LOW_SPEED_TIME": "30",
    })


def remote_package(repo_url, ref):
    for urls in (git("remote", "get-url", "--all", "origin"),
                 git("remote", "get-url", "--push", "--all", "origin")):
        if urls not in (repo_url, f"{repo_url}.git"):
            raise ValueError("Git origin не соответствует HTTPS URL репозитория Forgejo.")
    listing = git_remote("ls-remote", "--refs", "origin", ref)
    if not listing:
        return None
    sha, _, name = listing.partition("\t")
    if name != ref:
        raise ValueError(f"Неожиданный ответ Git для {ref}.")
    return require_sha(sha)


def require_current_main(repo_url, sha):
    if remote_package(repo_url, "refs/heads/main") != sha:
        raise ValueError("Удалённый main изменился после подготовки выпуска.")


def api_request(token, output, method, url, expected, *, payload=None, asset=None, response_type=dict):
    # Не передаём токен в argv, не читаем .curlrc и не следуем перенаправлениям.
    args = ["curl", "--disable", "--silent", "--show-error", "--header", "@-",
            "--proto", "=https", "--connect-timeout", "10", "--max-time", "120",
            "--request", method, "--write-out", "\n%{http_code}"]
    if payload is not None:
        args += ["--header", "Content-Type: application/json", "--data-binary", json.dumps(payload)]
    if asset is not None:
        args += ["--form", f"attachment=@{asset}"]
    response = subprocess.run(
        [*args, url], cwd=output, check=True, capture_output=True,
        input=f"Authorization: token {token}\n", encoding="utf-8", errors="replace",
    ).stdout
    body, _, status = response.rpartition("\n")
    if status != str(expected):
        raise ValueError(f"Forgejo вернул HTTP {status or '?'} вместо {expected} ({method}).")
    if expected == 204:
        return None
    data = json.loads(body)
    if not isinstance(data, response_type):
        raise ValueError("Forgejo вернул неожиданный ответ.")
    return data


def find_release(request, releases, tag):
    page = 1
    while True:
        result = request("GET", f"{releases}?limit=50&page={page}", 200, response_type=list)
        if not result:
            return None
        for release in result:
            if not isinstance(release, dict):
                raise ValueError("Forgejo вернул некорректный список релизов.")
            if release.get("tag_name") == tag:
                return release
        page += 1


def verify_release(release, tag, revision):
    release_id = release.get("id")
    if (type(release_id) is not int or release_id <= 0
            or release.get("tag_name") != tag or type(release.get("draft")) is not bool
            or release.get("prerelease") is not False or release.get("target_commitish") != revision):
        raise ValueError(f"Релиз Forgejo {tag} не соответствует пакету.")
    return release_id


def verify_assets(assets, expected):
    found = {}
    ids = set()
    for asset in assets:
        if not isinstance(asset, dict):
            raise ValueError("Forgejo вернул некорректный список вложений.")
        name, size, asset_id = asset.get("name"), asset.get("size"), asset.get("id")
        if (not isinstance(name, str) or name not in expected or name in found
                or type(size) is not int or size != expected[name][0]
                or type(asset_id) is not int or asset_id <= 0 or asset_id in ids):
            raise ValueError("Вложения релиза Forgejo не соответствуют пакету.")
        found[name] = asset_id
        ids.add(asset_id)
    return found


def published_body(body, expected, attachments):
    # ID указывает на конкретную загрузку: API меняет имя, но не содержимое вложения.
    return body + "\n\nВложения (SHA-256 и ID):\n" + "\n".join(
        f"- `{name}`: `{digest}` (`{attachments[name]}`)"
        for name, (_, digest) in expected.items()
    )


def publish(output):
    token = os.environ.get("GITHUB_TOKEN", "")
    if not re.fullmatch(r"[!-~]+", token):
        raise ValueError("Требуется токен Forgejo Actions (GITHUB_TOKEN).")
    if (os.environ.get("GITHUB_EVENT_NAME") not in ("push", "workflow_dispatch")
            or os.environ.get("GITHUB_REF") != "refs/heads/main"):
        raise ValueError("Публикация разрешена только при push или workflow_dispatch на main.")
    tag = require_tag(os.environ["RELEASE_TAG"])
    sha = require_sha(os.environ["RELEASE_SHA"])
    if git("rev-parse", "--verify", "HEAD") != sha:
        raise ValueError("HEAD должен указывать на RELEASE_SHA.")
    server = os.environ["GITHUB_SERVER_URL"].rstrip("/")
    repository = os.environ["GITHUB_REPOSITORY"]
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise ValueError("Ожидается имя репозитория Forgejo в формате владелец/репозиторий.")
    repo_url = require_repo_url(f"{server}/{repository}")
    default_brew_url = f"ssh://git@{urlsplit(repo_url).hostname}/{repository}.git"
    brew_git_url = brew_url(os.environ.get("BREW_GIT_URL") or default_brew_url, repo_url)

    digest = archive_digest(output, tag)
    manifest = (output / CHECKSUMS).read_bytes()
    if manifest != checksum_list(tag, digest).encode("ascii"):
        raise ValueError("Список SHA-256 не соответствует архивам.")
    revision = package_commit(output, tag, sha)
    release_tag = f"brew-{tag}"
    ref = f"refs/tags/{release_tag}"
    stage_ref = f"refs/heads/release-staging/{release_tag}"
    remote_revision = remote_package(repo_url, ref)
    if remote_revision is not None and remote_revision != revision:
        raise ValueError(f"Существующий тег {ref} указывает на другой пакет.")
    staged_revision = remote_package(repo_url, stage_ref)
    if staged_revision not in (None, revision):
        raise ValueError(f"Временная ветка {stage_ref} указывает на другой пакет.")
    recipe = formula(repo_url, brew_git_url, tag, revision, digest).encode("ascii")
    (output / FORMULA).write_bytes(recipe)
    archive = archive_name(tag)
    expected = {
        archive: ((output / archive).stat().st_size, digest),
        CHECKSUMS: (len(manifest), hashlib.sha256(manifest).hexdigest()),
        FORMULA: (len(recipe), hashlib.sha256(recipe).hexdigest()),
    }
    if not all(size > 0 for size, _ in expected.values()):
        raise ValueError("У релиза не должно быть пустых вложений.")

    releases = f"{server}/api/v1/repos/{repository}/releases"
    body = (
        f"{RELEASE_NOTES} Приложил формулу Homebrew.\n\n"
        f"Выпуск готов, когда релиз опубликован и временная ветка `release-staging/{release_tag}` удалена.\n\n"
        f"Исходный коммит: `{sha}`\n\n"
        f"Пакет Homebrew: `{revision}`"
    )

    def request(method, url, expected, **kwargs):
        return api_request(token, output, method, url, expected, **kwargs)

    require_current_main(repo_url, sha)
    release = find_release(request, releases, release_tag)
    if release is None and remote_revision is not None:
        raise ValueError(f"Для существующего тега {ref} нет черновика или релиза.")
    if release is not None:
        release_id = verify_release(release, release_tag, revision)
    if (release is None or release["draft"]) and staged_revision is None:
        require_current_main(repo_url, sha)
        git_remote("push", "--no-follow-tags", f"--force-with-lease={stage_ref}:",
                   "origin", f"{revision}:{stage_ref}")
    if release is None:
        release = request("POST", releases, 201, payload={
            "tag_name": release_tag,
            "target_commitish": revision,
            "name": release_tag,
            "body": body,
            "draft": True,
            "prerelease": False,
        })
        release_id = verify_release(release, release_tag, revision)
    release_url = f"{releases}/{release_id}"
    assets_url = f"{release_url}/assets"
    found = verify_assets(request("GET", assets_url, 200, response_type=list), expected)
    if release["draft"] and release.get("body") == body:
        # Только у незавершённой загрузки ещё нет списка проверенных ID.
        for asset_id in found.values():
            request("DELETE", f"{assets_url}/{asset_id}", 204)
        uploaded = {}
        for name, details in expected.items():
            attachment = request("POST", f"{assets_url}?name={name}", 201, asset=name)
            uploaded.update(verify_assets([attachment], {name: details}))
        if verify_assets(request("GET", assets_url, 200, response_type=list), expected) != uploaded:
            raise ValueError(f"Вложения черновика {release_tag} изменились перед публикацией.")
        # Запоминаем проверенные вложения до публикации. Если Forgejo создаст тег,
        # но не снимет статус черновика, повторный запуск не заменит эти файлы.
        release = request("PATCH", release_url, 200, payload={"body": published_body(body, expected, uploaded)})
        if verify_release(release, release_tag, revision) != release_id or not release["draft"]:
            raise ValueError(f"Forgejo не подтвердил сохранение черновика {release_tag}.")
        found = uploaded
    if found.keys() != expected.keys() or release.get("body") != published_body(body, expected, found):
        kind = "Черновик" if release["draft"] else "Опубликованный релиз"
        raise ValueError(f"{kind} {release_tag} не содержит ожидаемых вложений.")

    if release["draft"]:
        if remote_package(repo_url, stage_ref) != revision:
            raise ValueError(f"Временная ветка {stage_ref} не указывает на подготовленный пакет.")
        if remote_package(repo_url, ref) not in (None, revision):
            raise ValueError(f"Существующий тег {ref} указывает на другой пакет.")
        require_current_main(repo_url, sha)
        # Forgejo сам создаст отсутствующий тег на target_commitish.
        release = request("PATCH", release_url, 200, payload={
            "draft": False, "target_commitish": revision,
        })
        if (verify_release(release, release_tag, revision) != release_id or release["draft"]
                or release.get("body") != published_body(body, expected, found)):
            raise ValueError(f"Forgejo не подтвердил публикацию {release_tag}.")
        if verify_assets(request("GET", assets_url, 200, response_type=list), expected) != found:
            raise ValueError(f"Вложения релиза {release_tag} изменились при публикации.")
    if remote_package(repo_url, ref) != revision:
        raise ValueError(f"Тег опубликованного релиза {release_tag} не указывает на подготовленный пакет.")
    staged_revision = remote_package(repo_url, stage_ref)
    if staged_revision is not None:
        if staged_revision != revision:
            raise ValueError(f"Временная ветка {stage_ref} указывает на другой пакет.")
        git_remote("push", "--no-follow-tags", f"--force-with-lease={stage_ref}:{revision}",
                   "origin", f":{stage_ref}")
    print(f"Опубликовал {release_tag}: {repo_url}/releases/tag/{release_tag}")


def main():
    parser = argparse.ArgumentParser(description="Сборка и публикация релиза для macOS.")
    commands = parser.add_subparsers(dest="command", required=True)
    package = commands.add_parser("build", help="собрать локально, без публикации")
    package.add_argument("tag")
    package.add_argument("output", type=Path)
    release = commands.add_parser("publish", help="опубликовать из Forgejo Actions")
    release.add_argument("output", type=Path)
    args = parser.parse_args()
    try:
        if args.command == "build":
            build(args.tag, args.output)
        else:
            publish(args.output)
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        parser.exit(1, f"Ошибка выпуска: {error}\n")


if __name__ == "__main__":
    main()

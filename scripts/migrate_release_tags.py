#!/usr/bin/env python3
"""One-time Forgejo migration. Operates only on the recorded historical refs."""

import hashlib
import json
import os
from pathlib import Path
import sys

from release import api_request, git, git_remote, remote_package, require_current_main, require_repo_url


# Immutable lightweight refs verified before the migration. The first version
# had a source release but never published a Git package for Homebrew.
HISTORY = {
    "v0.1.0": ("7f6b4bea59d97c575cce31e38796270aabbbc879", None),
    "v0.1.1": ("f47dbb8ff33a818a8cce087e2ab86e0bbed70fab", "c127daf3a88df7238078a6ab9f8848f62f716c34"),
    "v0.1.2": ("0bddcc746d8a7d77b6abe31c1bb0dccf5848c8ef", "a4268f6e2b4b3818adb0b0beff5c4422167c50c4"),
    "v0.1.3": ("b144ad8776ecb857db9e4b9f2ba14b1c66fe5a48", "9a281436ef3d97a81c052ee21515a7cd682dde11"),
    "v0.2.0": ("30593acaf485def32dda7ef177cc953925757042", "0d3585eb4e41214128ebbe3426a2145ce0351717"),
    "v0.2.1": ("16caa87304ea78ddb16588a885b3f2b7df8bbdd5", "ad659f539ed5c9e6a6269d226428dda607604bb2"),
    "v0.3.0": ("3f03ca312af34685c8d6b44eaf7bc0a55af6a44b", "ed191dda13e839c67bccf9304869cb9d013ed636"),
}
# Earlier source histories diverged from main. Without these heads, a Git GC
# could discard sources still named in the immutable root packages' SOURCE.
ARCHIVE_HEADS = {"archive/go-0.1": "v0.1.2", "archive/go-0.2": "v0.2.0"}


def need(condition, message):
    if not condition:
        raise ValueError(message)


def page_items(request, url):
    page = 1
    while True:
        items = request("GET", f"{url}?limit=50&page={page}", 200, response_type=list)
        if not items:
            return
        yield from items
        if len(items) < 50:
            return
        page += 1


def snapshot(request, endpoint, entry):
    files = sorted((a["id"], a["uuid"], a["name"], a["size"]) for a in
                   page_items(request, f'{endpoint}/{entry["id"]}/assets'))
    return ([entry[k] for k in ("id", "name", "body", "draft", "prerelease")], files)


def rebind(request, endpoint, old, revision, guard):
    new = "brew-" + old
    parking = "brew-migration-" + old
    title = "Перенос исторического тега " + old
    entries = {r["tag_name"]: r for r in page_items(request, endpoint)}
    candidates = [entries[k] for k in (old, new) if k in entries and entries[k]["name"] != title]
    if not candidates and old == "v0.1.0" and not any(k in entries for k in (old, new, parking)):
        return None  # A bare historical tag has no release or attachments to move.
    need(len(candidates) == 1, f"{old}: ожидался один исходный выпуск, найдено {len(candidates)}")
    real = candidates[0]
    state = snapshot(request, endpoint, real)
    marker = hashlib.sha256(json.dumps(state, sort_keys=True).encode()).hexdigest()
    note = f"{old} → {new}\nRelease {real['id']}, SHA-256 metadata {marker}"

    def check_helper(item):
        need(item["id"] != real["id"] and item["draft"] is True and item["name"] == title
             and item["body"] == note and not snapshot(request, endpoint, item)[1],
             f"{old}: конфликт временного черновика")

    def move(item, target):
        guard()
        result = request("PATCH", f'{endpoint}/{item["id"]}', 200,
                         payload={"tag_name": target, "target_commitish": revision})
        need(result["id"] == item["id"] and result["tag_name"] == target, f"{old}: перенос не подтверждён")
        return result

    helpers = [entries[k] for k in (parking, new, old) if k in entries and entries[k]["id"] != real["id"]]
    need(len(helpers) <= 1, f"{old}: найдено несколько временных черновиков")
    helper = next(iter(helpers), None)
    if helper:
        check_helper(helper)
    if real["tag_name"] == old:
        # Forgejo reserves (repo, tag_name) even for a bare Git tag. Park its
        # empty database row as a draft WITHOUT deleting or moving the Git ref.
        if not helper:
            guard()
            helper = request("POST", endpoint, 201, payload={"tag_name": new, "target_commitish": revision,
                             "name": title, "body": note, "draft": True})
            check_helper(helper)
        if helper["tag_name"] == new:
            helper = move(helper, parking)
            check_helper(helper)
        need(helper["tag_name"] == parking, f"{old}: слот пакетного тега не освобождён")
        real = move(real, new)
    persisted = request("GET", f'{endpoint}/{real["id"]}', 200)
    need(persisted["tag_name"] == new and snapshot(request, endpoint, persisted) == state,
         f"{old}: данные выпуска или ID файлов изменились")
    if helper:
        if helper["tag_name"] == parking:
            helper = move(helper, old)
        need(helper["tag_name"] == old, f"{old}: конфликт имён после переноса")
        empty = request("GET", f'{endpoint}/{helper["id"]}', 200)
        need(empty["tag_name"] == old, f"{old}: черновик изменился")
        check_helper(empty)
        guard()
        # Only delete the empty temporary release we created. Forgejo converts
        # its database row back to a bare tag; it does not delete the Git ref.
        request("DELETE", f'{endpoint}/{empty["id"]}', 204)
    final = {r["tag_name"]: r for r in page_items(request, endpoint)}
    need(old not in final and parking not in final and final.get(new, {}).get("id") == real["id"],
         f"{old}: старый тег всё ещё привязан к выпуску")
    return real["id"], len(state[1])


def migrate(history, archive_heads, ref_oid, request, endpoint, guard):
    def fetch(ref, oid):
        git_remote("fetch", "--no-tags", "--depth=1", "origin", ref)
        need(git("rev-parse", "FETCH_HEAD^{commit}") == oid, f"{ref}: тег изменился во время fetch")

    def create(ref, oid):
        guard()
        git_remote("push", "--no-follow-tags", f"--force-with-lease={ref}:", "origin", f"{oid}:{ref}")
        need(ref_oid(ref) == oid, f"{ref}: сервер не подтвердил SHA")

    # Check all pairs before changing any one release. Never use a wildcard
    # delete and never replace an existing package ref, even temporarily.
    for old, (source, package) in history.items():
        original = ref_oid("refs/tags/" + old)
        ref = "refs/tags/brew-" + old
        target = ref_oid(ref)
        need(original in (None, source) and (target == (package or source) or
             (target is None and original == source and package is None)), f"{old}: неожиданные удалённые теги")
        if package:
            fetch(ref, package)
            need(git("show", f"{package}:SOURCE") == source, f"{old}: SOURCE пакета не совпадает")
    for branch, old in archive_heads.items():
        ref, source = "refs/heads/" + branch, history[old][0]
        tip = ref_oid(ref)
        if tip is None:
            fetch("refs/tags/" + old, source)
            create(ref, source)
        else:
            need(tip == source, f"Архивная ветка {branch} уже занята")
    for old, (source, package) in history.items():
        original = "refs/tags/" + old
        new = "refs/tags/brew-" + old
        if ref_oid(original) is None:
            continue
        if package is None and ref_oid(new) is None:
            fetch(original, source)
            create(new, source)
        guard()
        retained = rebind(request, endpoint, old, package or source, guard)
        guard()
        need(ref_oid(new) == (package or source), f"Изменился {new}")
        git_remote("push", "--no-follow-tags", f"--force-with-lease={original}:{source}", "origin", ":" + original)
        need(ref_oid(original) is None and ref_oid(new) == (package or source), f"{old}: Git не подтвердил перенос")
        print(f"{old} → brew-{old}: {retained if retained else 'исходный тег без вложений'}", flush=True)


def main():
    env = os.environ
    need(env.get("GITHUB_REF") == "refs/heads/main" and env.get("MIGRATE_LEGACY_TAGS") == "true",
         "Перенос требует явного запуска на main")
    repo = env["GITHUB_REPOSITORY"]
    server = env["GITHUB_SERVER_URL"].rstrip("/")
    repo_url = require_repo_url(f"{server}/{repo}")
    guard = lambda: require_current_main(repo_url, env["GITHUB_SHA"])
    guard()
    migrate(HISTORY, ARCHIVE_HEADS, lambda ref: remote_package(repo_url, ref),
            lambda *args, **kwargs: api_request(env["GITHUB_TOKEN"], Path.cwd(), *args, **kwargs),
            f"{server}/api/v1/repos/{repo}/releases", guard)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError) as error:
        sys.exit(f"Не удалось перенести теги: {error}")

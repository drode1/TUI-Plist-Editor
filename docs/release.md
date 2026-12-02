# CI и Homebrew

## Политика версий

Версию назначает [Forgejo Actions](../.forgejo/workflows/ci.yml). На `main` и PR `verify` проверяет ядро Rust и скрипты выпуска, затем собирает бинарник. На `main` после успешного `verify` запускается `release`. Он публикует ещё не выпущенную версию из [`VERSION`](../VERSION). Если эта версия уже принадлежит предыдущему коммиту, CI поднимает PATCH, сохраняет `VERSION` и [`.version-bump.json`](../.version-bump.json) коммитом с `[skip ci]` и выпускает его.

| Бамп | Когда |
|---|---|
| PATCH | Исправления, документация, тесты и внутренние правки без изменения поведения |
| MINOR | Новая функция или заметное изменение поведения. До `1.0.0` сюда попадают также несовместимые изменения |
| MAJOR | Несовместимое изменение начиная с `1.0.0` |

Для MINOR и MAJOR укажите новую версию в обоих файлах до отправки в `main`. Для пользовательских изменений добавьте запись в [`CHANGELOG.md`](../CHANGELOG.md). Теги создаёт CI. Не переносите уже выпущенный тег.

## Проверки и сборка

Оба job работают на обычном Linux runner. Для выпуска `cargo build --locked --release --target aarch64-apple-darwin` использует нативный архив OpenTUI, линкер из Rust 1.100.1 и [описания системных библиотек macOS](https://github.com/apple-cross-toolchain/apple-sdk-gen/releases/tag/0.0.5). CI проверяет SHA-256 скачанных архивов. Xcode и macOS runner не нужны. Homebrew устанавливает готовый бинарник, не компилирует Rust и не скачивает SDK.

Выпуск `brew-vX.Y.Z` содержит:

- `tui-plist-editor-vX.Y.Z-darwin-arm64.tar.gz`
- `SHA256SUMS`
- `tui-plist-editor.rb`

Архив содержит только `tui-plist-editor`, `LICENSE` и `THIRD_PARTY_NOTICES.md` с лицензиями зависимостей, включая нативную библиотеку OpenTUI. Минимальная версия macOS - 13.

У версии один тег - `brew-vX.Y.Z`. Он закрепляет готовый пакет и служит тегом выпуска. В новом пакетном коммите лежат исходники, архив, `SHA256SUMS` и `SOURCE`. `SOURCE` указывает на его единственного родителя - исходный коммит. Имя архива и вывод `tui-plist-editor --version` сохраняют формат `vX.Y.Z`.

CI размещает пакет во временной ветке `release-staging/brew-vX.Y.Z`, загружает вложения в черновик и проверяет их. Forgejo создаёт тег при публикации выпуска. После проверки опубликованных вложений CI удаляет временную ветку. При сбое запустите `CI` вручную на текущем `main`. Не удаляйте тег или ветку вручную.

Старые `brew-v` сохранили прежние SHA пакетов. У версии `0.1.0` не было пакета Git для Homebrew: её тег сохраняет исходники. Источники старых версий Go, не вошедшие в историю `main`, доступны в ветках `archive/go-0.1` и `archive/go-0.2`. Для восстановления прерванного переноса старых тегов запустите `CI` на `main` с параметром `migrate_legacy_tags`. Обычный запуск историю не меняет.

## GitHub

[GitHub Actions](../.github/workflows/ci.yml) проверяет PR и `main`. При создании `brew-vX.Y.Z` GitHub сверяет имя с `VERSION`, родителя с `SOURCE` и SHA-256 архива. В GitHub Releases попадают те же байты из тегированного пакета без повторной сборки. Повторный запуск не заменяет опубликованные файлы.

GitHub не назначает версии и не создаёт релизные теги. Для тега используется событие `create`, поскольку коммит patch-бампа содержит `[skip ci]`. Если выпуск не запустился, запустите `CI` вручную с выбором тега.

## Homebrew

Установка через [репозиторий tap](https://git.eremezov.ru/e.remezov/homebrew-taps):

```sh
brew tap eremezov/taps ssh://git@git.eremezov.ru/e.remezov/homebrew-taps.git
brew install eremezov/taps/tui-plist-editor
```

Workflow `Autobump tui-plist-editor` запускается в tap по расписанию или вручную. Он пропускает пакеты с активной веткой `release-staging`, проверяет источник и SHA-256 архива и обновляет формулу. Для чтения используется существующий SSH-доступ, а для записи в tap - его встроенный токен Actions. Редактор ничего не записывает в tap.

Для отдельной формулы исходного сервера CI по умолчанию выводит SSH URL из имени репозитория. Для нестандартного SSH-порта задайте переменную `BREW_GIT_URL` в Actions.

Локальная проверка упаковки на macOS или Linux (на Linux нужны GNU tar, `zstd` и Rust target `aarch64-apple-darwin`):

```sh
python3 -B scripts/release.py build "v$(cat VERSION)" /tmp/tui-plist-editor-release
```

# CI и Homebrew

[Forgejo Actions](../.forgejo/workflows/ci.yml) запускает Go-тесты, тесты выпуска и сборку для `darwin/arm64` и `darwin/amd64` на `main`, в PR и для тегов `v*`. Публикация выполняется только при отправке стабильного тега `vX.Y.Z` и только после успешного CI. Сначала создаётся черновик релиза. Он становится доступным после загрузки архивов, `SHA256SUMS` и формулы.

Обе задачи CI выполняются в контейнере `node:24-bookworm`, закреплённом по digest `sha256:49f7adaf9f1574bc45c20ea317139b39a59d7e758d0e93745e112fd85cb42623`. При обновлении версии Node возьмите фактический digest нового тега из публичного реестра Docker Hub и замените его в обеих задачах.

Тег `v0.1.0` даст следующие файлы:

- `tui-plist-editor-v0.1.0-darwin-arm64.tar.gz`
- `tui-plist-editor-v0.1.0-darwin-amd64.tar.gz`
- `SHA256SUMS`
- `tui-plist-editor.rb`

Оба архива содержат бинарник и `LICENSE`. Формула объявляет `license "MIT"`.

Для первого выпуска подключите checkout к репозиторию Forgejo с включёнными Actions. Runner должен поддерживать `ubuntu-latest` и контейнеры. Job публикации использует встроенный `GITHUB_TOKEN` с правами записи Release в этот репозиторий. Отдельный токен tap не нужен. Если загрузка не завершилась, проверьте черновик по ID из CI, прежде чем повторить выпуск.

## Tap

После публикации добавьте `tui-plist-editor.rb` из релиза в `Formula/` [homebrew-taps](https://git.eremezov.ru/e.remezov/homebrew-taps). Для каждого обновления замените формулу версией из нового релиза. Она содержит URL архива и его SHA-256 для каждого CPU. Homebrew скачивает архив с уже собранным приложением, а не компилирует Go. URL архивов должны быть доступны машине, где работает Homebrew. Доступ к закрытому tap сам по себе не открывает доступ к закрытым Release assets.

Установка после публикации формулы:

```sh
brew tap eremezov/taps ssh://git@git.eremezov.ru/e.remezov/homebrew-taps.git
brew install eremezov/taps/tui-plist-editor
```

Проверка локальной упаковки без публикации:

```sh
python3 -B scripts/release.py build v0.1.0 https://git.eremezov.ru/e.remezov/TUI-Plist_editor /tmp/tui-plist-editor-release
```

# tui-plist-editor

Редактор заданий `launchd` для macOS на Go, Bubble Tea и huh. Создаёт и редактирует YAML, показывает генерируемый plist и устанавливает или отключает собственные агенты и демоны.

Установка через [Homebrew tap](docs/release.md#tap). Затем запустите `tui-plist-editor` без `sudo`.

Для локальной разработки запустите из корня репозитория на macOS с Go 1.25.8 или новее:

```sh
go run -mod=readonly ./cmd/tui-plist-editor
```

Команда собирает и запускает TUI без установки приложения.

- [Клавиши и сценарии TUI](docs/tui.md)
- [Папки, формат YAML и расписание](docs/configuration.md)
- [Области launchd и безопасность](docs/launchd.md)
- [CI и выпуск через Homebrew](docs/release.md)
- [История версий](CHANGELOG.md)
- [Спецификация](docs/SPEC.md) и [план](docs/PLAN.md)

Лицензия: [MIT](LICENSE).

# tui-plist-editor

[English](README.md) | **Русский**

Редактор заданий `launchd` для macOS. Слева виден список YAML-файлов, справа параметры задания. Перед установкой можно посмотреть сгенерированный plist. Редактор управляет только plist, которые он установил.

## Установка

Установите редактор на Apple Silicon или Intel из [публичного Homebrew tap](https://github.com/drode1/homebrew-taps). Доверьте только нужную формулу:

```sh
brew tap drode1/taps
brew trust --formula drode1/taps/tui-plist-editor
brew install drode1/taps/tui-plist-editor
tui-plist-editor
```

Запускайте редактор без `sudo`. Операции с глобальными агентами и демонами запрашивают аутентификацию, когда она нужна.

## Первое задание

- Нажмите `n`, чтобы создать задание. Выберите область, введите путь к программе и добавьте каждый аргумент отдельно.
- Нажмите `Ctrl+S`, чтобы сохранить YAML. Редактор использует `$XDG_CONFIG_HOME/tui-plist-editor`, если `XDG_CONFIG_HOME` задан абсолютным путём. Иначе он использует `~/.config/tui-plist-editor`.
- Нажмите `p` для просмотра plist. В списке файлов нажмите `e`, чтобы применить сохранённое задание, или `d`, чтобы отключить его без удаления YAML.
- Нажмите `/` для поиска в активной панели. Для выбора языка запустите `tui-plist-editor --lang ru` или `tui-plist-editor --lang en`.

## Запуск из исходников

На macOS с Go 1.25.8 или новее выполните из корня репозитория:

```sh
go run -mod=readonly ./cmd/tui-plist-editor
```

## Релизы и документация

На [GitHub Releases](https://github.com/drode1/TUI-Plist-Editor/releases) доступны архивы macOS для обеих архитектур и контрольные суммы SHA-256.

- [Клавиши и сценарии редактора](docs/tui.md)
- [Формат YAML и расписание](docs/configuration.md)
- [Области launchd и проверки безопасности](docs/launchd.md)
- [CI, релизы и обновление Homebrew](docs/release.md)
- [История версий](CHANGELOG.md)
- [Спецификация](docs/SPEC.md)

## Лицензия

[MIT](LICENSE).

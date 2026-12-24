# tui-plist-editor

[English](README.md) | **Русский**

## Зачем это

В этом терминальном редакторе можно проверить задание `launchd` для macOS до установки. Заполните команду и расписание в форме, сохраните задание в YAML и просмотрите получившийся plist без запуска службы.

- Ищите файлы и поля, затем нажмите `p` для просмотра XML.
- Применяйте и отключайте сохранённое задание отдельно. Редактор управляет только теми plist, которые установил сам.

![Задание demo.job отключено. После включения оно будет запускать /usr/bin/true ежедневно в 09:00.](docs/screenshots/job.png)

*Задание `demo.job` отключено. После включения оно будет запускать `/usr/bin/true` ежедневно в 09:00.* [Как повторить](docs/screenshots/capture.sh)

## Установка

Нужен Mac с Apple Silicon и macOS 13 или новее. Установите Rust 1.100.1 и Xcode Command Line Tools, затем соберите редактор из [публичного репозитория](https://github.com/drode1/TUI-Plist-Editor):

```sh
git clone https://github.com/drode1/TUI-Plist-Editor.git
cd TUI-Plist-Editor
export CARGO_HOME="$PWD/target/cargo-home"
export OPENTUI_LIB_DIR="$(python3 -B scripts/fetch-opentui.py aarch64-apple-darwin)"
cargo run --locked -p plist-editor-tui
```

Запускайте редактор без `sudo`. Операции с глобальными агентами и демонами запрашивают аутентификацию, когда она нужна.

`Ctrl+P` открывает палитру команд. Конвертировать существующие YAML не нужно.

## Первое задание

- Нажмите `n`, чтобы создать задание. Выберите область, введите путь к программе и добавьте каждый аргумент отдельно.
- Нажмите `Ctrl+S`, чтобы сохранить YAML. Редактор использует `$XDG_CONFIG_HOME/tui-plist-editor`, если `XDG_CONFIG_HOME` задан абсолютным путём. Иначе он использует `~/.config/tui-plist-editor`.
- Нажмите `p` для просмотра plist. В списке файлов нажмите `e`, чтобы применить сохранённое задание, или `d`, чтобы отключить его без удаления YAML.
- Нажмите `/` для поиска в активной панели. Для выбора языка запустите `tui-plist-editor --lang ru` или `tui-plist-editor --lang en`.

## Запуск из исходников

Установите Rust 1.100.1 и Xcode Command Line Tools. Из корня репозитория:

```sh
export CARGO_HOME="$PWD/target/cargo-home"
export OPENTUI_LIB_DIR="$(python3 -B scripts/fetch-opentui.py aarch64-apple-darwin)"
cargo run --locked -p plist-editor-tui
```

## Релизы и документация

Редактор использует [Rust bindings OpenTUI](https://opentui.com/docs/bindings/rust/). Исходники лежат в [публичном репозитории GitHub](https://github.com/drode1/TUI-Plist-Editor). В релизных тегах начиная с `v0.1.1` есть архив для macOS и `SHA256SUMS`.

- [Клавиши и сценарии редактора](docs/tui.md)
- [Формат YAML и расписание](docs/configuration.md)
- [Области launchd и проверки безопасности](docs/launchd.md)
- [CI, релизы и обновление Homebrew](docs/release.md)
- [История версий](CHANGELOG.md)
- [Спецификация](docs/SPEC.md)

## Лицензия

[MIT](LICENSE).

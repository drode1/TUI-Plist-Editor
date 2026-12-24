# tui-plist-editor

**English** | [Русский](README_RU.md)

## Why

Use this terminal editor to check a macOS `launchd` job before installing it. Edit the command and schedule in a form, save the job as YAML and inspect the generated plist without starting a service.

- Search files and fields, then preview the XML with `p`.
- Apply or disable a saved job separately. The editor manages only plists it installed.

![The disabled demo.job runs /usr/bin/true at 09:00 daily when enabled.](docs/screenshots/job.png)

*The disabled `demo.job` runs `/usr/bin/true` at 09:00 daily when enabled.* [Capture script](docs/screenshots/capture.sh)

## Install

Requires an Apple Silicon Mac with macOS 13 or newer. Install Rust 1.100.1 and Xcode Command Line Tools, then build from the [public repository](https://github.com/drode1/TUI-Plist-Editor):

```sh
git clone https://github.com/drode1/TUI-Plist-Editor.git
cd TUI-Plist-Editor
export CARGO_HOME="$PWD/target/cargo-home"
export OPENTUI_LIB_DIR="$(python3 -B scripts/fetch-opentui.py aarch64-apple-darwin)"
cargo run --locked -p plist-editor-tui
```

Run the editor without `sudo`. Operations on global agents and daemons ask for authentication when necessary.

Press `Ctrl+P` to open the command palette. Existing YAML files do not need conversion.

## Get started

- Press `n` to create a job. Choose its scope and enter the program path and arguments. Enter each argument separately.
- Press `Ctrl+S` to save the YAML file. The editor uses `$XDG_CONFIG_HOME/tui-plist-editor` if `XDG_CONFIG_HOME` is absolute. Otherwise it uses `~/.config/tui-plist-editor`.
- Press `p` to preview the plist. In the file list, press `e` to apply the saved job or `d` to disable it without deleting its YAML file.
- Press `/` to search the active panel. To select a language, run `tui-plist-editor --lang en` or `tui-plist-editor --lang ru`.

## Run from source

With Rust 1.100.1 and Xcode Command Line Tools, run from the repository root:

```sh
export CARGO_HOME="$PWD/target/cargo-home"
export OPENTUI_LIB_DIR="$(python3 -B scripts/fetch-opentui.py aarch64-apple-darwin)"
cargo run --locked -p plist-editor-tui
```

## Releases and documentation

The editor uses the [OpenTUI Rust bindings](https://opentui.com/docs/bindings/rust/). Source is in the [public GitHub repository](https://github.com/drode1/TUI-Plist-Editor). Release tags from `v0.1.1` onward contain the macOS archive and `SHA256SUMS`.

- [Editor keys and workflows](docs/tui.md) (Russian)
- [YAML format and schedules](docs/configuration.md) (Russian)
- [launchd scopes and safety checks](docs/launchd.md) (Russian)
- [CI, releases and Homebrew updates](docs/release.md) (Russian)
- [Changelog](CHANGELOG.md) (Russian)
- [Specification](docs/SPEC.md) (Russian)

## License

[MIT](LICENSE).

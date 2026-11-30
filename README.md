# tui-plist-editor

**English** | [Русский](README_RU.md)

Manage macOS `launchd` jobs from the terminal. The editor keeps a list of YAML files on the left and job settings on the right. Preview the generated plist before installing it. The editor only manages plists it installed.

## Install

Install on Apple Silicon or Intel from the [public Homebrew tap](https://github.com/drode1/homebrew-taps). Trust only this formula:

```sh
brew tap drode1/taps
brew trust --formula drode1/taps/tui-plist-editor
brew install drode1/taps/tui-plist-editor
tui-plist-editor
```

Run the editor without `sudo`. Operations on global agents and daemons ask for authentication when necessary.

## Get started

- Press `n` to create a job. Choose its scope and enter the program path and arguments. Enter each argument separately.
- Press `Ctrl+S` to save the YAML file. The editor uses `$XDG_CONFIG_HOME/tui-plist-editor` if `XDG_CONFIG_HOME` is absolute. Otherwise it uses `~/.config/tui-plist-editor`.
- Press `p` to preview the plist. In the file list, press `e` to apply the saved job or `d` to disable it without deleting its YAML file.
- Press `/` to search the active panel. To select a language, run `tui-plist-editor --lang en` or `tui-plist-editor --lang ru`.

## Run from source

On macOS with Go 1.25.8 or later, run from the repository root:

```sh
go run -mod=readonly ./cmd/tui-plist-editor
```

## Releases and documentation

[GitHub Releases](https://github.com/drode1/TUI-Plist-Editor/releases) provides macOS archives for both architectures and SHA-256 checksums.

- [Editor keys and workflows](docs/tui.md) (Russian)
- [YAML format and schedules](docs/configuration.md) (Russian)
- [launchd scopes and safety checks](docs/launchd.md) (Russian)
- [CI, releases and Homebrew updates](docs/release.md) (Russian)
- [Changelog](CHANGELOG.md) (Russian)

## License

[MIT](LICENSE).

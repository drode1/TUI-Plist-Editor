package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	tea "charm.land/bubbletea/v2"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/job"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/launchd"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/ui"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("tui-plist-editor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "показать версию")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "tui-plist-editor — создание и управление заданиями launchd на macOS")
		fmt.Fprintln(stderr, "Использование: tui-plist-editor [--help | --version]")
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	if *showVersion {
		fmt.Fprintln(out, "tui-plist-editor", version)
		return 0
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(stderr, "Для запуска TUI требуется macOS.")
		return 1
	}
	uid := os.Getuid()
	if uid == 0 || uid != os.Geteuid() {
		fmt.Fprintln(stderr, "Запускайте tui-plist-editor без sudo. Приложение запросит доступ к системной области отдельно.")
		return 1
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		fmt.Fprintln(stderr, "Не найден абсолютный путь к домашнему каталогу.")
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := job.NewStore(home, os.Getenv("XDG_CONFIG_HOME"))
	manager := launchd.New(home, uid)
	if _, err := tea.NewProgram(ui.New(ctx, store, manager, uid), tea.WithOutput(out)).Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

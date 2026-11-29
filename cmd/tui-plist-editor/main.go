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
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/ui"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, stderr io.Writer) int {
	lang := locale.FromEnvironment(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG"))
	flags := flag.NewFlagSet("tui-plist-editor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showHelp := flags.Bool("help", false, "")
	flags.BoolVar(showHelp, "h", false, "")
	showVersion := flags.Bool("version", false, lang.Text("show version", "показать версию"))
	flags.Func("lang", lang.Text("interface language: en or ru", "язык интерфейса: en или ru"), func(value string) error {
		switch value {
		case "en":
			lang = locale.English
		case "ru":
			lang = locale.Russian
		default:
			return fmt.Errorf("%s", lang.Text("expected en or ru", "укажите en или ru"))
		}
		return nil
	})
	flags.Usage = func() {
		fmt.Fprintln(stderr, lang.Text(
			"tui-plist-editor: create and manage launchd jobs on macOS",
			"tui-plist-editor: создание и управление заданиями launchd на macOS"))
		fmt.Fprintln(stderr, lang.Text(
			"Usage: tui-plist-editor [--lang en|ru] [--help | --version]",
			"Использование: tui-plist-editor [--lang en|ru] [--help | --version]"))
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *showHelp {
		flags.Usage()
		return 0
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
		fmt.Fprintln(stderr, lang.Text("The TUI requires macOS.", "Для запуска TUI требуется macOS."))
		return 1
	}
	uid := os.Getuid()
	if uid == 0 || uid != os.Geteuid() {
		fmt.Fprintln(stderr, lang.Text(
			"Run tui-plist-editor without sudo. The app requests access to the system scope separately.",
			"Запускайте tui-plist-editor без sudo. Приложение запросит доступ к системной области отдельно."))
		return 1
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		fmt.Fprintln(stderr, lang.Text("Could not find an absolute path to the home directory.", "Не найден абсолютный путь к домашнему каталогу."))
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := job.NewStore(home, os.Getenv("XDG_CONFIG_HOME"))
	manager := launchd.New(home, uid)
	if _, err := tea.NewProgram(ui.New(ctx, store, manager, uid, lang), tea.WithOutput(out)).Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

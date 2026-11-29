# Конфигурация

YAML - исходник задания. Хранятся только файлы `<Label>.yaml` в выделенном каталоге:

- `$XDG_CONFIG_HOME/tui-plist-editor`, если `XDG_CONFIG_HOME` задан абсолютным путём.
- `~/.config/tui-plist-editor` в остальных случаях.

TUI создаёт YAML с правами `0600`. Программа загружает только обычные файлы без записи для группы и других пользователей. Она сообщает о некорректных записях и оставляет остальные доступными.

```yaml
scope: user-agent
enabled: false
job:
  Label: com.example.daily-check
  ProgramArguments:
    - /usr/bin/true
  EnvironmentVariables:
    LANG: en_US.UTF-8
  StartCalendarInterval:
    Hour: 9
    Minute: 0
  KeepAlive: false
```

`scope` и `Label` определяют расположение plist. Для смены `scope` используйте TUI, чтобы не оставить задание в старой области. `Label` существующего YAML не меняется. `enabled` отражает последнее успешно сохранённое переключение. Изменение YAML вручную не изменяет состояние `launchd`.

Первый элемент `ProgramArguments` - абсолютный путь к программе. В TUI каждый следующий элемент вводится отдельным значением без JSON. В YAML и plist значения образуют массив строк, в том числе для аргументов с пробелами и пустых строк. Программа не выполняет подстановку `~`, переменных shell или glob.

`StartCalendarInterval` принимает словарь для одного правила или список словарей. `Minute`: 0-59. `Hour`: 0-23. `Day`: 1-31. `Month`: 1-12. `Weekday`: 0-7, где 0 и 7 - воскресенье. Пропущенные поля - wildcard. `StartInterval` задаётся в положительных целых секундах. Его события не заменяют календарь.

`KeepAlive` принимает `true`, `false` или словарь условий. Условие может быть `SuccessfulExit`, `Crashed`, `PathState` (путь и булево значение) или `OtherJobEnabled` (Label и булево значение). Несколько условий объединяет `launchd`. Описание всех полей: [спецификация](SPEC.md).

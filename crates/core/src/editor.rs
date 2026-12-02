use std::{collections::BTreeMap, fmt::Write as _};

use anyhow::{Result, anyhow, bail};
use serde_json::{Map, Number, Value};

use crate::{
    Action, Lang,
    job::{self, Config, Scope},
    store::Record,
};

/// Stable identity for a static field, collection, or collection entry.
/// Collection entry indexes follow the visible order and are zero-based except argv.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub enum FieldId {
    Label,
    DisplayName,
    Scope,
    ProgramArguments,
    Argument(usize),
    AddArgument,
    WorkingDirectory,
    EnvironmentVariables,
    EnvironmentVariable(usize),
    AddEnvironmentVariable,
    StartCalendarInterval,
    CalendarRule(usize),
    AddCalendarRule,
    StartInterval,
    RunAtLoad,
    KeepAlive,
    WatchPaths,
    WatchPath(usize),
    AddWatchPath,
    QueueDirectories,
    QueueDirectory(usize),
    AddQueueDirectory,
    StandardOutPath,
    StandardErrorPath,
    UserName,
    GroupName,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Kind {
    Text,
    Multiline,
    Scope,
    Toggle,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Row {
    pub id: FieldId,
    pub title: String,
    /// Display text. Use `Draft::begin` for the unescaped input value.
    pub value: String,
    pub invalid: bool,
}

#[derive(Clone, Debug)]
struct Pending {
    text: String,
    error: String,
}

/// Shared, UI-independent form state. Invalid edits stay in `pending` until
/// corrected or removed, and are never silently applied to the configuration.
#[derive(Clone, Debug)]
pub struct Draft {
    pub origin: Option<Record>,
    base: Config,
    original: Config,
    pending: BTreeMap<FieldId, Pending>,
    env_keys: Vec<String>,
}

impl Draft {
    pub fn new() -> Self {
        let base = Config::default();
        Self {
            origin: None,
            original: base.clone(),
            env_keys: base.job.environment_variables.keys().cloned().collect(),
            base,
            pending: BTreeMap::new(),
        }
    }

    pub fn from_record(record: &Record) -> Self {
        let base = record.config.clone();
        Self {
            origin: Some(record.clone()),
            original: base.clone(),
            env_keys: base.job.environment_variables.keys().cloned().collect(),
            base,
            pending: BTreeMap::new(),
        }
    }

    pub fn rows(&self, lang: Lang) -> Vec<Row> {
        let mut rows = Vec::new();
        self.push_row(
            &mut rows,
            FieldId::Label,
            "Label",
            self.base.job.label.clone(),
            lang.text("com.example.task", "com.example.task"),
        );
        self.push_row(
            &mut rows,
            FieldId::DisplayName,
            "DisplayName",
            self.base.job.display_name.clone(),
            lang.text("Photo Backup", "Резервная копия фото"),
        );
        rows.push(self.row(FieldId::Scope, "Scope", self.base.scope.to_string()));

        rows.push(self.row(
            FieldId::ProgramArguments,
            lang.text(
                "ProgramArguments (Executable, arguments…)",
                "ProgramArguments (Программа, аргументы…)",
            ),
            String::new(),
        ));
        let arg_count = self.base.job.program_arguments.len().max(1);
        for index in 0..arg_count {
            let raw = self
                .base
                .job
                .program_arguments
                .get(index)
                .cloned()
                .unwrap_or_default();
            let value = if raw.is_empty() && index > 0 {
                lang.text("(empty)", "(пусто)").to_string()
            } else {
                argument_display(&raw)
            };
            rows.push(self.row(FieldId::Argument(index), "•", value));
        }
        rows.push(self.row(
            FieldId::AddArgument,
            lang.text("+ Add argument", "+ Добавить аргумент"),
            String::new(),
        ));

        self.push_row(
            &mut rows,
            FieldId::WorkingDirectory,
            "WorkingDirectory",
            self.base.job.working_directory.clone(),
            "/path/to/workdir",
        );
        rows.push(self.row(
            FieldId::EnvironmentVariables,
            "EnvironmentVariables",
            String::new(),
        ));
        for (index, key) in self.env_keys.iter().enumerate() {
            let value = self
                .base
                .job
                .environment_variables
                .get(key)
                .map(String::as_str)
                .unwrap_or_default();
            rows.push(self.row(
                FieldId::EnvironmentVariable(index),
                "•",
                argument_display(&format!("{key}={value}")),
            ));
        }
        rows.push(self.row(
            FieldId::AddEnvironmentVariable,
            lang.text("+ Add variable", "+ Добавить переменную"),
            String::new(),
        ));

        rows.push(self.row(
            FieldId::StartCalendarInterval,
            "StartCalendarInterval",
            String::new(),
        ));
        let calendar = self.base.job.start_calendar_interval.as_ref();
        for index in 0..calendar_count(calendar) {
            let entry =
                calendar_entry(calendar, index).expect("calendar count matches its entries");
            rows.push(self.row(
                FieldId::CalendarRule(index),
                "•",
                format_calendar_entry(entry),
            ));
        }
        rows.push(self.row(
            FieldId::AddCalendarRule,
            lang.text("+ Add calendar rule", "+ Добавить правило"),
            String::new(),
        ));
        self.push_row(
            &mut rows,
            FieldId::StartInterval,
            "StartInterval",
            self.base
                .job
                .start_interval
                .map(|n| n.to_string())
                .unwrap_or_default(),
            "300",
        );
        rows.push(self.row(
            FieldId::RunAtLoad,
            "RunAtLoad",
            self.base.job.run_at_load.to_string(),
        ));
        self.push_row(
            &mut rows,
            FieldId::KeepAlive,
            "KeepAlive",
            pretty_json(self.base.job.keep_alive.as_ref()),
            r#"{"SuccessfulExit":false}"#,
        );

        rows.push(self.row(FieldId::WatchPaths, "WatchPaths", String::new()));
        for (index, path) in self.base.job.watch_paths.iter().enumerate() {
            rows.push(self.row(FieldId::WatchPath(index), "•", path.clone()));
        }
        rows.push(self.row(
            FieldId::AddWatchPath,
            lang.text("+ Add watch path", "+ Добавить путь"),
            String::new(),
        ));
        rows.push(self.row(FieldId::QueueDirectories, "QueueDirectories", String::new()));
        for (index, path) in self.base.job.queue_directories.iter().enumerate() {
            rows.push(self.row(FieldId::QueueDirectory(index), "•", path.clone()));
        }
        rows.push(self.row(
            FieldId::AddQueueDirectory,
            lang.text("+ Add queue directory", "+ Добавить каталог"),
            String::new(),
        ));

        self.push_row(
            &mut rows,
            FieldId::StandardOutPath,
            "StandardOutPath",
            self.base.job.standard_out_path.clone(),
            "/path/to/stdout.log",
        );
        self.push_row(
            &mut rows,
            FieldId::StandardErrorPath,
            "StandardErrorPath",
            self.base.job.standard_error_path.clone(),
            "/path/to/stderr.log",
        );
        if self.base.scope == Scope::Daemon {
            self.push_row(
                &mut rows,
                FieldId::UserName,
                "UserName",
                self.base.job.user_name.clone(),
                "_www",
            );
            self.push_row(
                &mut rows,
                FieldId::GroupName,
                "GroupName",
                self.base.job.group_name.clone(),
                "wheel",
            );
        }
        rows
    }

    fn push_row(
        &self,
        rows: &mut Vec<Row>,
        id: FieldId,
        title: &str,
        value: String,
        placeholder: &str,
    ) {
        let value = if value.is_empty() {
            placeholder.to_owned()
        } else {
            value
        };
        rows.push(self.row(id, title, value));
    }

    fn row(&self, id: FieldId, title: impl Into<String>, value: String) -> Row {
        if let Some(input) = self.pending.get(&id) {
            return Row {
                id,
                title: title.into(),
                value: input.text.clone(),
                invalid: true,
            };
        }
        Row {
            id,
            title: title.into(),
            value,
            invalid: false,
        }
    }

    /// Return the actual add row for a structural collection header.
    pub fn add_row(&self, header: &FieldId) -> Option<FieldId> {
        match header {
            FieldId::ProgramArguments => Some(FieldId::AddArgument),
            FieldId::EnvironmentVariables => Some(FieldId::AddEnvironmentVariable),
            FieldId::StartCalendarInterval => Some(FieldId::AddCalendarRule),
            FieldId::WatchPaths => Some(FieldId::AddWatchPath),
            FieldId::QueueDirectories => Some(FieldId::AddQueueDirectory),
            _ => None,
        }
    }

    pub fn is_add(id: &FieldId) -> bool {
        matches!(
            id,
            FieldId::AddArgument
                | FieldId::AddEnvironmentVariable
                | FieldId::AddCalendarRule
                | FieldId::AddWatchPath
                | FieldId::AddQueueDirectory
        )
    }

    pub fn is_collection_entry(id: &FieldId) -> bool {
        matches!(
            id,
            FieldId::Argument(_)
                | FieldId::EnvironmentVariable(_)
                | FieldId::CalendarRule(_)
                | FieldId::WatchPath(_)
                | FieldId::QueueDirectory(_)
        )
    }

    /// Return the unescaped value to put in the frontend editor.
    pub fn begin(&self, id: &FieldId) -> String {
        let target = self.add_row(id).unwrap_or_else(|| id.clone());
        if let Some(input) = self.pending.get(&target) {
            return input.text.clone();
        }
        let j = &self.base.job;
        match target {
            FieldId::Label => j.label.clone(),
            FieldId::DisplayName => j.display_name.clone(),
            FieldId::Scope => self.base.scope.to_string(),
            FieldId::Argument(index) => j.program_arguments.get(index).cloned().unwrap_or_default(),
            FieldId::AddArgument => String::new(),
            FieldId::WorkingDirectory => j.working_directory.clone(),
            FieldId::EnvironmentVariable(index) => self
                .env_keys
                .get(index)
                .map(|key| {
                    format!(
                        "{key}={}",
                        j.environment_variables
                            .get(key)
                            .map(String::as_str)
                            .unwrap_or_default()
                    )
                })
                .unwrap_or_default(),
            FieldId::AddEnvironmentVariable => String::new(),
            FieldId::CalendarRule(index) => {
                calendar_entry(j.start_calendar_interval.as_ref(), index)
                    .map(format_calendar_entry)
                    .unwrap_or_default()
            }
            FieldId::AddCalendarRule => String::new(),
            FieldId::StartInterval => j.start_interval.map(|n| n.to_string()).unwrap_or_default(),
            FieldId::RunAtLoad => j.run_at_load.to_string(),
            FieldId::KeepAlive => pretty_json(j.keep_alive.as_ref()),
            FieldId::WatchPath(index) => j.watch_paths.get(index).cloned().unwrap_or_default(),
            FieldId::AddWatchPath => String::new(),
            FieldId::QueueDirectory(index) => {
                j.queue_directories.get(index).cloned().unwrap_or_default()
            }
            FieldId::AddQueueDirectory => String::new(),
            FieldId::StandardOutPath => j.standard_out_path.clone(),
            FieldId::StandardErrorPath => j.standard_error_path.clone(),
            FieldId::UserName => j.user_name.clone(),
            FieldId::GroupName => j.group_name.clone(),
            FieldId::ProgramArguments
            | FieldId::EnvironmentVariables
            | FieldId::StartCalendarInterval
            | FieldId::WatchPaths
            | FieldId::QueueDirectories => String::new(),
        }
    }

    pub fn kind(&self, id: &FieldId) -> Kind {
        match id {
            FieldId::Scope => Kind::Scope,
            FieldId::RunAtLoad => Kind::Toggle,
            FieldId::KeepAlive
            | FieldId::Argument(_)
            | FieldId::AddArgument
            | FieldId::EnvironmentVariable(_)
            | FieldId::AddEnvironmentVariable => Kind::Multiline,
            _ => Kind::Text,
        }
    }

    /// Commit input. `explicit` is true for Enter and false for a blur (Escape/Tab).
    /// A failed commit records the exact input as pending and leaves base unchanged.
    pub fn commit(&mut self, id: &FieldId, text: &str, explicit: bool) -> Result<()> {
        let target = self.add_row(id).unwrap_or_else(|| id.clone());
        let result = self.commit_valid(&target, text, explicit);
        match result {
            Ok(()) => {
                self.pending.remove(&target);
                Ok(())
            }
            Err(error) => {
                let message = error.to_string();
                self.pending.insert(
                    target,
                    Pending {
                        text: text.to_owned(),
                        error: message.clone(),
                    },
                );
                Err(anyhow!(message))
            }
        }
    }

    fn commit_valid(&mut self, id: &FieldId, text: &str, explicit: bool) -> Result<()> {
        if Self::is_add(id) && text.is_empty() && !explicit {
            return Ok(());
        }
        let j = &mut self.base.job;
        match id {
            FieldId::Label => {
                job::validate_label(text)?;
                j.label = text.to_owned();
            }
            FieldId::DisplayName => {
                validate_display_name(text)?;
                j.display_name = text.to_owned();
            }
            FieldId::Scope => self.set_scope(parse_scope(text)?)?,
            FieldId::Argument(index) => {
                if *index == 0 {
                    job::validate_path(text)
                        .map_err(|error| anyhow!("ProgramArguments[0]: {error}"))?;
                } else {
                    validate_xml_string(text)?;
                }
                set_argument(&mut j.program_arguments, *index, text);
            }
            FieldId::AddArgument => {
                let index = j.program_arguments.len().max(1);
                validate_xml_string(text)?;
                set_argument(&mut j.program_arguments, index, text);
            }
            FieldId::WorkingDirectory => {
                validate_optional_path(text)?;
                j.working_directory = text.to_owned();
            }
            FieldId::EnvironmentVariable(_) | FieldId::AddEnvironmentVariable => {
                let adding = matches!(id, FieldId::AddEnvironmentVariable);
                let index = if adding {
                    self.env_keys.len()
                } else {
                    *index_for_env(id).unwrap_or(&0)
                };
                self.commit_environment(index, text, adding)?;
            }
            FieldId::CalendarRule(_) | FieldId::AddCalendarRule => {
                let adding = matches!(id, FieldId::AddCalendarRule);
                let index = if adding {
                    calendar_entries(j.start_calendar_interval.as_ref()).len()
                } else {
                    match id {
                        FieldId::CalendarRule(index) => *index,
                        _ => unreachable!(),
                    }
                };
                let value = parse_calendar_entry(text)?;
                let mut entries = calendar_entries(j.start_calendar_interval.as_ref());
                if index > entries.len() {
                    bail!("calendar row no longer exists");
                }
                if index == entries.len() {
                    entries.push(value);
                } else {
                    entries[index] = value;
                }
                j.start_calendar_interval = calendar_value(entries);
                self.restore_calendar_if_original();
            }
            FieldId::StartInterval => {
                let value = text.trim();
                if value.is_empty() {
                    j.start_interval = None;
                } else {
                    let seconds: i64 = value
                        .parse()
                        .map_err(|_| anyhow!("enter a positive number of seconds"))?;
                    if seconds <= 0 {
                        bail!("enter a positive number of seconds");
                    }
                    j.start_interval = Some(seconds);
                }
            }
            FieldId::RunAtLoad => bail!("RunAtLoad is changed with toggle"),
            FieldId::KeepAlive => {
                j.keep_alive = parse_keep_alive(text)?;
            }
            FieldId::WatchPath(_) | FieldId::AddWatchPath => {
                let adding = matches!(id, FieldId::AddWatchPath);
                let index = if adding {
                    j.watch_paths.len()
                } else {
                    match id {
                        FieldId::WatchPath(index) => *index,
                        _ => unreachable!(),
                    }
                };
                job::validate_path(text)?;
                set_vec_entry(&mut j.watch_paths, index, text)?;
            }
            FieldId::QueueDirectory(_) | FieldId::AddQueueDirectory => {
                let adding = matches!(id, FieldId::AddQueueDirectory);
                let index = if adding {
                    j.queue_directories.len()
                } else {
                    match id {
                        FieldId::QueueDirectory(index) => *index,
                        _ => unreachable!(),
                    }
                };
                job::validate_path(text)?;
                set_vec_entry(&mut j.queue_directories, index, text)?;
            }
            FieldId::StandardOutPath => {
                validate_optional_path(text)?;
                j.standard_out_path = text.to_owned();
            }
            FieldId::StandardErrorPath => {
                validate_optional_path(text)?;
                j.standard_error_path = text.to_owned();
            }
            FieldId::UserName => {
                validate_account(text)?;
                j.user_name = text.to_owned();
            }
            FieldId::GroupName => {
                validate_account(text)?;
                j.group_name = text.to_owned();
            }
            FieldId::ProgramArguments
            | FieldId::EnvironmentVariables
            | FieldId::StartCalendarInterval
            | FieldId::WatchPaths
            | FieldId::QueueDirectories => bail!("select a collection entry to edit"),
        }
        Ok(())
    }

    fn commit_environment(&mut self, index: usize, text: &str, adding: bool) -> Result<()> {
        let (name, value) = text
            .split_once('=')
            .ok_or_else(|| anyhow!("enter a variable as NAME=value"))?;
        validate_environment(name, value)?;
        let old_name = if adding {
            None
        } else {
            Some(
                self.env_keys
                    .get(index)
                    .ok_or_else(|| anyhow!("environment row no longer exists"))?
                    .clone(),
            )
        };
        if old_name.as_deref() != Some(name)
            && self.base.job.environment_variables.contains_key(name)
        {
            bail!("environment variable {name:?} already exists");
        }
        if let Some(old) = old_name {
            if old != name {
                self.base.job.environment_variables.remove(&old);
                self.env_keys[index] = name.to_owned();
            }
        } else {
            self.env_keys.push(name.to_owned());
        }
        self.base
            .job
            .environment_variables
            .insert(name.to_owned(), value.to_owned());
        Ok(())
    }

    pub fn remove(&mut self, id: &FieldId) {
        if self.pending.remove(id).is_some() {
            return;
        }
        let j = &mut self.base.job;
        match id {
            FieldId::Argument(index) if *index > 0 && *index < j.program_arguments.len() => {
                if j.program_arguments.len() == 2
                    && j.program_arguments[0].is_empty()
                    && self.original.job.program_arguments.is_empty()
                {
                    j.program_arguments.clear();
                } else {
                    j.program_arguments.remove(*index);
                }
                self.shift_pending(id);
            }
            FieldId::EnvironmentVariable(index) if *index < self.env_keys.len() => {
                let key = self.env_keys.remove(*index);
                j.environment_variables.remove(&key);
                self.shift_pending(id);
            }
            FieldId::CalendarRule(index) => {
                let mut entries = calendar_entries(j.start_calendar_interval.as_ref());
                if *index < entries.len() {
                    entries.remove(*index);
                    j.start_calendar_interval = calendar_value(entries);
                    self.shift_pending(id);
                    self.restore_calendar_if_original();
                }
            }
            FieldId::WatchPath(index) if *index < j.watch_paths.len() => {
                j.watch_paths.remove(*index);
                self.shift_pending(id);
            }
            FieldId::QueueDirectory(index) if *index < j.queue_directories.len() => {
                j.queue_directories.remove(*index);
                self.shift_pending(id);
            }
            FieldId::RunAtLoad => j.run_at_load = false,
            FieldId::DisplayName => j.display_name.clear(),
            FieldId::WorkingDirectory => j.working_directory.clear(),
            FieldId::StartInterval => j.start_interval = None,
            FieldId::KeepAlive => j.keep_alive = None,
            FieldId::StandardOutPath => j.standard_out_path.clear(),
            FieldId::StandardErrorPath => j.standard_error_path.clear(),
            FieldId::UserName => j.user_name.clear(),
            FieldId::GroupName => j.group_name.clear(),
            _ => {}
        }
    }

    fn shift_pending(&mut self, removed: &FieldId) {
        let mut shifted = BTreeMap::new();
        for (id, value) in std::mem::take(&mut self.pending) {
            if let Some(next) = shift_id_after_removal(&id, removed) {
                shifted.insert(next, value);
            }
        }
        self.pending = shifted;
    }

    pub fn step_scope(&mut self, delta: i32) {
        let current = match self.base.scope {
            Scope::UserAgent => 0i32,
            Scope::GlobalAgent => 1,
            Scope::Daemon => 2,
        };
        let next = (current + delta.rem_euclid(3)).rem_euclid(3);
        self.base.scope = match next {
            0 => Scope::UserAgent,
            1 => Scope::GlobalAgent,
            _ => Scope::Daemon,
        };
    }

    pub fn toggle(&mut self) {
        self.base.job.run_at_load = !self.base.job.run_at_load;
    }

    fn set_scope(&mut self, scope: Scope) -> Result<()> {
        self.base.scope = scope;
        Ok(())
    }

    pub fn config(&self) -> Result<Config> {
        if let Some((id, input)) = self.first_pending() {
            bail!("{}: {}", field_title(&id), input.error);
        }
        let mut config = self.base.clone();
        if config.scope != Scope::Daemon {
            config.job.user_name.clear();
            config.job.group_name.clear();
        }
        config.validate()?;
        Ok(config)
    }

    fn first_pending(&self) -> Option<(FieldId, &Pending)> {
        self.pending
            .iter()
            .next()
            .map(|(id, input)| (id.clone(), input))
    }

    pub fn dirty(&self) -> bool {
        if self.origin.is_none() || !self.pending.is_empty() {
            return true;
        }
        let current = &self.base;
        let original = &self.original;
        let current_job = &current.job;
        let original_job = &original.job;
        current.scope != original.scope
            || current.enabled != original.enabled
            || current_job.label != original_job.label
            || current_job.display_name != original_job.display_name
            || current_job.program_arguments != original_job.program_arguments
            || current_job.working_directory != original_job.working_directory
            || current_job.environment_variables != original_job.environment_variables
            || current_job.start_calendar_interval != original_job.start_calendar_interval
            || current_job.start_interval != original_job.start_interval
            || current_job.run_at_load != original_job.run_at_load
            || current_job.keep_alive != original_job.keep_alive
            || current_job.watch_paths != original_job.watch_paths
            || current_job.queue_directories != original_job.queue_directories
            || current_job.standard_out_path != original_job.standard_out_path
            || current_job.standard_error_path != original_job.standard_error_path
            || (current.scope == Scope::Daemon
                && (current_job.user_name != original_job.user_name
                    || current_job.group_name != original_job.group_name))
    }

    pub fn action(&self) -> Result<Action> {
        let mut config = self.config()?;
        match &self.origin {
            None => Ok(Action::Create(config)),
            Some(record)
                if config.scope != record.config.scope
                    || config.job.label != record.config.job.label =>
            {
                config.enabled = false;
                Ok(Action::Move(record.clone(), config))
            }
            Some(record) => Ok(Action::Save(record.clone(), config)),
        }
    }

    /// Navigation behavior shared by both UIs. Entering a collection moves to
    /// its add row; moving from an entry skips the remaining entries.
    pub fn tab(&self, id: &FieldId, back: bool, lang: Lang) -> FieldId {
        let rows = self.rows(lang);
        let Some(position) = rows.iter().position(|row| &row.id == id) else {
            return id.clone();
        };
        let header = collection_header_for(id);
        if let Some(header) = header {
            if !back && Self::is_collection_entry(id) {
                return self.add_row(&header).unwrap_or_else(|| id.clone());
            }
            if back {
                let header_pos = rows
                    .iter()
                    .position(|row| row.id == header)
                    .unwrap_or(position);
                return header_pos
                    .checked_sub(1)
                    .map(|i| rows[i].id.clone())
                    .unwrap_or_else(|| id.clone());
            }
        }
        if let Some(add) = self.add_row(id) {
            if !back {
                return add;
            }
            return position
                .checked_sub(1)
                .map(|i| rows[i].id.clone())
                .unwrap_or_else(|| id.clone());
        }
        if Self::is_add(id) {
            let header = collection_header_for_add(id).expect("add row has a collection header");
            if back {
                let header_pos = rows
                    .iter()
                    .position(|row| row.id == header)
                    .unwrap_or(position);
                return header_pos
                    .checked_sub(1)
                    .map(|i| rows[i].id.clone())
                    .unwrap_or_else(|| id.clone());
            }
            return rows
                .get(position + 1)
                .map(|row| row.id.clone())
                .unwrap_or_else(|| id.clone());
        }
        let next = if back {
            position.checked_sub(1)
        } else {
            Some(position + 1)
        };
        let Some(next) = next.and_then(|i| rows.get(i)) else {
            return id.clone();
        };
        if let Some(add) = self.add_row(&next.id) {
            return add;
        }
        next.id.clone()
    }

    fn restore_calendar_if_original(&mut self) {
        if calendars_equal(
            self.base.job.start_calendar_interval.as_ref(),
            self.original.job.start_calendar_interval.as_ref(),
        ) {
            self.base.job.start_calendar_interval =
                self.original.job.start_calendar_interval.clone();
        }
    }
}

impl Default for Draft {
    fn default() -> Self {
        Self::new()
    }
}

fn field_title(id: &FieldId) -> &'static str {
    match id {
        FieldId::Label => "Label",
        FieldId::DisplayName => "DisplayName",
        FieldId::Scope => "Scope",
        FieldId::ProgramArguments | FieldId::Argument(_) | FieldId::AddArgument => {
            "ProgramArguments"
        }
        FieldId::WorkingDirectory => "WorkingDirectory",
        FieldId::EnvironmentVariables
        | FieldId::EnvironmentVariable(_)
        | FieldId::AddEnvironmentVariable => "EnvironmentVariables",
        FieldId::StartCalendarInterval | FieldId::CalendarRule(_) | FieldId::AddCalendarRule => {
            "StartCalendarInterval"
        }
        FieldId::StartInterval => "StartInterval",
        FieldId::RunAtLoad => "RunAtLoad",
        FieldId::KeepAlive => "KeepAlive",
        FieldId::WatchPaths | FieldId::WatchPath(_) | FieldId::AddWatchPath => "WatchPaths",
        FieldId::QueueDirectories | FieldId::QueueDirectory(_) | FieldId::AddQueueDirectory => {
            "QueueDirectories"
        }
        FieldId::StandardOutPath => "StandardOutPath",
        FieldId::StandardErrorPath => "StandardErrorPath",
        FieldId::UserName => "UserName",
        FieldId::GroupName => "GroupName",
    }
}

fn parse_scope(text: &str) -> Result<Scope> {
    match text {
        "user-agent" => Ok(Scope::UserAgent),
        "global-agent" => Ok(Scope::GlobalAgent),
        "daemon" => Ok(Scope::Daemon),
        _ => bail!("unknown scope {text:?}"),
    }
}

fn validate_optional_path(text: &str) -> Result<()> {
    if text.is_empty() {
        Ok(())
    } else {
        job::validate_path(text)
    }
}

fn validate_display_name(text: &str) -> Result<()> {
    if text.is_empty() {
        return Ok(());
    }
    if text.len() > 255
        || text.trim() != text
        || text.starts_with('.')
        || text.contains('/')
        || text.contains(':')
        || text.chars().any(char::is_control)
        || !valid_xml(text)
    {
        bail!(
            "DisplayName: enter a filename up to 255 bytes without /, :, control characters, a leading dot or spaces at the ends"
        );
    }
    Ok(())
}

fn validate_account(text: &str) -> Result<()> {
    if text
        .chars()
        .any(|ch| ch.is_whitespace() || ch.is_control() || ch == ':' || ch == '/')
        || !valid_xml(text)
    {
        bail!("UserName and GroupName must be short account names");
    }
    Ok(())
}

fn validate_environment(name: &str, value: &str) -> Result<()> {
    if name.is_empty()
        || name.contains('=')
        || name.chars().any(char::is_control)
        || !valid_xml(name)
    {
        bail!("EnvironmentVariables: invalid name {name:?}");
    }
    if !valid_xml(value) {
        bail!("EnvironmentVariables[{name:?}]: invalid characters");
    }
    Ok(())
}

fn validate_xml_string(text: &str) -> Result<()> {
    if valid_xml(text) {
        Ok(())
    } else {
        bail!("value contains invalid XML characters")
    }
}

fn valid_xml(text: &str) -> bool {
    text.chars().all(|ch| matches!(ch as u32, 0x9 | 0xA | 0xD | 0x20..=0xD7FF | 0xE000..=0xFFFD | 0x10000..=0x10FFFF))
}

fn set_argument(args: &mut Vec<String>, index: usize, text: &str) {
    if index > args.len() {
        args.resize(index, String::new());
    }
    if index == args.len() {
        args.push(text.to_owned());
    } else {
        args[index] = text.to_owned();
    }
}

fn set_vec_entry(items: &mut Vec<String>, index: usize, text: &str) -> Result<()> {
    if index > items.len() {
        bail!("collection row no longer exists");
    }
    if index == items.len() {
        items.push(text.to_owned());
    } else {
        items[index] = text.to_owned();
    }
    Ok(())
}

fn index_for_env(id: &FieldId) -> Option<&usize> {
    if let FieldId::EnvironmentVariable(index) = id {
        Some(index)
    } else {
        None
    }
}

fn shift_id_after_removal(id: &FieldId, removed: &FieldId) -> Option<FieldId> {
    macro_rules! shift {
        ($variant:ident) => {
            if let FieldId::$variant(index) = id {
                if let FieldId::$variant(removed_index) = removed {
                    if index == removed_index {
                        return None;
                    }
                    return Some(FieldId::$variant(if index > removed_index {
                        *index - 1
                    } else {
                        *index
                    }));
                }
            }
        };
    }
    shift!(Argument);
    shift!(EnvironmentVariable);
    shift!(CalendarRule);
    shift!(WatchPath);
    shift!(QueueDirectory);
    Some(id.clone())
}

fn collection_header_for(id: &FieldId) -> Option<FieldId> {
    match id {
        FieldId::Argument(_) | FieldId::AddArgument => Some(FieldId::ProgramArguments),
        FieldId::EnvironmentVariable(_) | FieldId::AddEnvironmentVariable => {
            Some(FieldId::EnvironmentVariables)
        }
        FieldId::CalendarRule(_) | FieldId::AddCalendarRule => Some(FieldId::StartCalendarInterval),
        FieldId::WatchPath(_) | FieldId::AddWatchPath => Some(FieldId::WatchPaths),
        FieldId::QueueDirectory(_) | FieldId::AddQueueDirectory => Some(FieldId::QueueDirectories),
        _ => None,
    }
}

fn collection_header_for_add(id: &FieldId) -> Option<FieldId> {
    match id {
        FieldId::AddArgument => Some(FieldId::ProgramArguments),
        FieldId::AddEnvironmentVariable => Some(FieldId::EnvironmentVariables),
        FieldId::AddCalendarRule => Some(FieldId::StartCalendarInterval),
        FieldId::AddWatchPath => Some(FieldId::WatchPaths),
        FieldId::AddQueueDirectory => Some(FieldId::QueueDirectories),
        _ => None,
    }
}

/// Whether an input value needs a quoted, reversible single-line representation.
pub fn needs_literal(text: &str) -> bool {
    text.chars()
        .any(|ch| ch != '\n' && (ch.is_control() || ch == '\u{fffd}'))
}

/// Encode a literal input as a JSON string. `unescape_literal` reverses this form.
pub fn escape_literal(text: &str) -> String {
    serde_json::to_string(text).unwrap_or_else(|_| text.to_owned())
}

/// Decode the reversible quoted form returned by `escape_literal`.
pub fn unescape_literal(text: &str) -> Result<String> {
    Ok(serde_json::from_str(text)?)
}

fn argument_display(text: &str) -> String {
    if text.contains('\n') || needs_literal(text) {
        escape_literal(text)
    } else {
        text.to_owned()
    }
}
fn pretty_json(value: Option<&Value>) -> String {
    value
        .map(|value| serde_json::to_string_pretty(value).unwrap_or_default())
        .unwrap_or_default()
}

fn parse_keep_alive(text: &str) -> Result<Option<Value>> {
    if text.trim().is_empty() {
        return Ok(None);
    }
    let value: Value = serde_json::from_str(text)?;
    match &value {
        Value::Bool(_) => {}
        Value::Object(map) => {
            for (key, condition) in map {
                match key.as_str() {
                    "SuccessfulExit" | "Crashed" if !condition.is_boolean() => {
                        bail!("KeepAlive.{key}: a boolean is required")
                    }
                    "PathState" | "OtherJobEnabled" => {
                        let states = condition.as_object().ok_or_else(|| {
                            anyhow!("KeepAlive.{key}: a mapping of booleans is required")
                        })?;
                        for (entry, state) in states {
                            if !state.is_boolean() {
                                bail!("KeepAlive.{key}: expected a string key and a boolean");
                            }
                            if key == "PathState" {
                                job::validate_path(entry).map_err(|error| {
                                    anyhow!("KeepAlive.PathState[{entry:?}]: {error}")
                                })?;
                            }
                            if key == "OtherJobEnabled"
                                && (entry.trim().is_empty() || !valid_xml(entry))
                            {
                                bail!("KeepAlive.OtherJobEnabled: invalid Label {entry:?}");
                            }
                        }
                    }
                    "SuccessfulExit" | "Crashed" => {}
                    _ => bail!("KeepAlive: unknown field {key:?}"),
                }
            }
        }
        _ => bail!("KeepAlive: specify a boolean or conditions"),
    }
    Ok(Some(value))
}

const CALENDAR_FIELDS: [(&str, i64, i64); 5] = [
    ("Hour", 0, 23),
    ("Minute", 0, 59),
    ("Day", 1, 31),
    ("Weekday", 0, 7),
    ("Month", 1, 12),
];

fn parse_calendar_entry(text: &str) -> Result<Value> {
    let text = text.trim();
    if text == "*" {
        return Ok(Value::Object(Map::new()));
    }
    if text.is_empty() {
        bail!("enter a calendar rule or * for all times");
    }
    let mut values = BTreeMap::new();
    for part in text.split_whitespace() {
        let (key, raw) = part
            .split_once('=')
            .ok_or_else(|| anyhow!("enter {part:?} as Key=number"))?;
        let Some((_, min, max)) = CALENDAR_FIELDS.iter().find(|(name, _, _)| *name == key) else {
            bail!("unknown calendar key {key:?}");
        };
        if values.contains_key(key) {
            bail!("calendar key {key:?} is repeated");
        }
        let number: i64 = raw
            .parse()
            .map_err(|_| anyhow!("{key}: an integer is required"))?;
        if number < *min || number > *max {
            bail!("{key}: allowed range is {min}-{max}");
        }
        values.insert(key, Value::Number(Number::from(number)));
    }
    Ok(Value::Object(
        values
            .into_iter()
            .map(|(key, value)| (key.to_owned(), value))
            .collect(),
    ))
}

fn format_calendar_entry(entry: &Value) -> String {
    let Some(map) = entry.as_object() else {
        return String::new();
    };
    let mut text = String::with_capacity(48);
    for (key, _, _) in CALENDAR_FIELDS {
        if let Some(value) = map.get(key).and_then(Value::as_i64) {
            if !text.is_empty() {
                text.push(' ');
            }
            let _ = write!(text, "{key}={value}");
        }
    }
    if text.is_empty() {
        "*".to_owned()
    } else {
        text
    }
}

fn calendar_count(value: Option<&Value>) -> usize {
    match value {
        Some(Value::Array(entries)) => entries.len(),
        Some(Value::Object(_)) => 1,
        _ => 0,
    }
}

fn calendar_entry(value: Option<&Value>, index: usize) -> Option<&Value> {
    match value {
        Some(Value::Array(entries)) => entries.get(index),
        Some(Value::Object(_)) if index == 0 => value,
        _ => None,
    }
}
fn calendars_equal(left: Option<&Value>, right: Option<&Value>) -> bool {
    let count = calendar_count(left);
    count == calendar_count(right)
        && (0..count).all(|index| calendar_entry(left, index) == calendar_entry(right, index))
}

fn calendar_entries(value: Option<&Value>) -> Vec<Value> {
    match value {
        Some(Value::Array(entries)) => entries.clone(),
        Some(Value::Object(_)) => vec![value.cloned().unwrap_or(Value::Null)],
        _ => Vec::new(),
    }
}

fn calendar_value(entries: Vec<Value>) -> Option<Value> {
    match entries.len() {
        0 => None,
        1 => entries.into_iter().next(),
        _ => Some(Value::Array(entries)),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn draft() -> Draft {
        let mut draft = Draft::new();
        draft.base.job.label = "com.example.form".into();
        draft.base.job.program_arguments = vec!["/usr/bin/true".into()];
        draft.original = draft.base.clone();
        draft
    }

    fn saved_draft(config: Config) -> (tempfile::TempDir, Draft) {
        let home = tempfile::tempdir().unwrap();
        let store = crate::store::Store::new(home.path(), None);
        store.create(&config).unwrap();
        let (records, warnings) = store.list();
        assert!(warnings.is_empty());
        assert_eq!(records.len(), 1);
        (home, Draft::from_record(&records[0]))
    }

    #[test]
    fn explicit_empty_argument_and_cancelled_add_are_distinct() {
        let mut draft = draft();
        assert_eq!(
            draft.add_row(&FieldId::ProgramArguments),
            Some(FieldId::AddArgument)
        );
        assert_eq!(draft.kind(&FieldId::AddArgument), Kind::Multiline);
        draft.commit(&FieldId::AddArgument, "", false).unwrap();
        assert_eq!(
            draft.base.job.program_arguments,
            vec!["/usr/bin/true".to_owned()]
        );
        draft.commit(&FieldId::AddArgument, "", true).unwrap();
        assert_eq!(
            draft.base.job.program_arguments,
            vec!["/usr/bin/true".to_owned(), String::new()]
        );
        assert_eq!(draft.begin(&FieldId::Argument(1)), "");
        let mut empty = Draft::new();
        empty.commit(&FieldId::AddArgument, "", true).unwrap();
        empty.remove(&FieldId::Argument(1));
        assert!(empty.base.job.program_arguments.is_empty());
    }

    #[test]
    fn invalid_collection_edit_is_pending_and_does_not_mutate_data() {
        let mut draft = draft();
        draft
            .base
            .job
            .environment_variables
            .insert("A".into(), "old".into());
        draft.env_keys = vec!["A".into()];
        draft.original = draft.base.clone();
        let err = draft
            .commit(&FieldId::EnvironmentVariable(0), "B=bad\0value", true)
            .unwrap_err();
        assert!(err.to_string().contains("invalid characters"));
        assert_eq!(
            draft.begin(&FieldId::EnvironmentVariable(0)),
            "B=bad\0value"
        );
        let row = draft
            .rows(Lang::En)
            .into_iter()
            .find(|row| row.id == FieldId::EnvironmentVariable(0))
            .unwrap();
        assert!(row.invalid);
        assert_eq!(
            draft
                .base
                .job
                .environment_variables
                .get("A")
                .map(String::as_str),
            Some("old")
        );
        draft.remove(&FieldId::EnvironmentVariable(0));
        assert!(!draft.rows(Lang::En).into_iter().any(|row| row.invalid));
        assert_eq!(
            draft
                .base
                .job
                .environment_variables
                .get("A")
                .map(String::as_str),
            Some("old")
        );
    }

    #[test]
    fn environment_values_split_only_at_the_first_equals_and_preserve_row_order() {
        let mut draft = draft();
        draft
            .commit(&FieldId::AddEnvironmentVariable, "Z=first=second", true)
            .unwrap();
        draft
            .commit(&FieldId::AddEnvironmentVariable, "A=next", true)
            .unwrap();
        assert_eq!(draft.env_keys, vec!["Z".to_owned(), "A".to_owned()]);
        assert_eq!(
            draft
                .base
                .job
                .environment_variables
                .get("Z")
                .map(String::as_str),
            Some("first=second")
        );
        assert_eq!(
            draft.begin(&FieldId::EnvironmentVariable(0)),
            "Z=first=second"
        );

        let raw = "  first=second\n\tthird\r ";
        draft
            .commit(
                &FieldId::AddEnvironmentVariable,
                &format!("SPECIAL={raw}"),
                true,
            )
            .unwrap();
        let id = FieldId::EnvironmentVariable(2);
        assert_eq!(draft.begin(&id), format!("SPECIAL={raw}"));
        let row = draft
            .rows(Lang::En)
            .into_iter()
            .find(|row| row.id == id)
            .unwrap();
        assert_eq!(
            unescape_literal(&row.value).unwrap(),
            format!("SPECIAL={raw}")
        );
    }

    #[test]
    fn argument_display_escapes_controls_but_editor_receives_raw_text() {
        let mut draft = draft();
        let argument = "one\tline\nwith control";
        draft.commit(&FieldId::AddArgument, argument, true).unwrap();
        assert_eq!(draft.begin(&FieldId::Argument(1)), argument);
        let row = draft
            .rows(Lang::En)
            .into_iter()
            .find(|row| row.id == FieldId::Argument(1))
            .unwrap();
        assert_eq!(row.value, escape_literal(argument));
        assert!(needs_literal(argument));
        assert_eq!(unescape_literal(&row.value).unwrap(), argument);
        assert_eq!(draft.kind(&FieldId::Argument(1)), Kind::Multiline);
    }

    #[test]
    fn scope_fields_follow_scope_and_reverting_scope_clears_dirty_state() {
        let mut config = Config::default();
        config.scope = Scope::Daemon;
        config.job.label = "com.example.form".into();
        config.job.program_arguments = vec!["/usr/bin/true".into()];
        config.job.user_name = "_www".into();
        config.job.group_name = "wheel".into();
        let (_home, mut draft) = saved_draft(config);
        assert!(
            draft
                .rows(Lang::En)
                .iter()
                .any(|row| row.id == FieldId::UserName)
        );

        draft.step_scope(1);
        assert!(
            !draft
                .rows(Lang::En)
                .iter()
                .any(|row| row.id == FieldId::UserName || row.id == FieldId::GroupName)
        );
        assert!(draft.dirty());
        assert_eq!(draft.config().unwrap().job.user_name, "");
        draft.step_scope(-1);
        assert!(!draft.dirty());
        assert_eq!(draft.config().unwrap().job.user_name, "_www");
    }

    #[test]
    fn schedule_round_trips_wildcards_and_rejects_duplicate_or_out_of_range_keys() {
        let value = parse_calendar_entry("Month=12 Weekday=0 Day=31 Minute=0 Hour=9").unwrap();
        assert_eq!(
            format_calendar_entry(&value),
            "Hour=9 Minute=0 Day=31 Weekday=0 Month=12"
        );
        assert_eq!(
            format_calendar_entry(&parse_calendar_entry(" * ").unwrap()),
            "*"
        );
        assert!(parse_calendar_entry("Hour=9 Hour=10").is_err());
        assert!(parse_calendar_entry("Hour=24").is_err());
    }

    #[test]
    fn pending_input_counts_as_dirty_but_reverting_toggle_does_not() {
        let mut config = Config::default();
        config.job.label = "com.example.form".into();
        config.job.program_arguments = vec!["/usr/bin/true".into()];
        let (_home, mut draft) = saved_draft(config);
        draft.toggle();
        assert!(draft.dirty());
        draft.toggle();
        assert!(!draft.dirty());
        assert!(draft.commit(&FieldId::StartInterval, "nope", true).is_err());
        assert!(draft.dirty());
        assert_eq!(draft.begin(&FieldId::StartInterval), "nope");
    }

    #[test]
    fn tab_enters_collection_add_row_and_skips_entries() {
        let mut draft = draft();
        draft
            .commit(&FieldId::AddWatchPath, "/tmp/a", true)
            .unwrap();
        draft
            .commit(&FieldId::AddWatchPath, "/tmp/b", true)
            .unwrap();
        assert_eq!(
            draft.tab(&FieldId::WatchPaths, false, Lang::En),
            FieldId::AddWatchPath
        );
        assert_eq!(
            draft.tab(&FieldId::WatchPath(0), false, Lang::En),
            FieldId::AddWatchPath
        );
        assert_eq!(
            draft.tab(&FieldId::AddWatchPath, true, Lang::En),
            FieldId::KeepAlive
        );
    }
}

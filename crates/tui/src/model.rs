use opentui::input::KeyEvent;
use plist_editor_core::{
    Action, Lang,
    editor::{Draft, FieldId, Kind, Row, escape_literal, needs_literal, unescape_literal},
    job::Config,
    store::Record,
};
use std::{borrow::Cow, collections::BTreeMap, fmt::Write as _};

const MIN_WIDTH: u16 = 50;
const MIN_HEIGHT: u16 = 12;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Pane {
    Jobs,
    Fields,
}

#[derive(Clone, Debug)]
pub(crate) enum Effect {
    RunAction(Action),
    Reload,
    Preview(Config),
    Quit,
}

#[derive(Clone, Debug)]
struct Editor {
    id: FieldId,
    text: String,
    cursor: usize,
    kind: Kind,
    literal_mode: bool,
}

pub(crate) enum FieldValue<'a> {
    Plain(Cow<'a, str>),
    Editing {
        before: Cow<'a, str>,
        after: Cow<'a, str>,
    },
}

#[derive(Clone, Debug)]
enum SearchHit {
    Job(usize),
    Field(FieldId, String),
}

#[derive(Clone, Debug)]
struct Search {
    pane: Pane,
    query: String,
    hits: Vec<SearchHit>,
    cursor: usize,
    original_job: Option<usize>,
    original_field: Option<FieldId>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum PaletteCommand {
    NewDraft,
    Save,
    Preview,
    Enable,
    Disable,
    Delete,
    Reload,
    Errors,
    Quit,
}

#[derive(Clone, Debug, Default)]
struct Palette {
    query: String,
    cursor: usize,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum ConfirmationKind {
    Move,
    Delete,
}

#[derive(Clone, Debug)]
struct Confirmation {
    action: Action,
    kind: ConfirmationKind,
}

#[derive(Clone, Debug)]
pub(crate) enum RightPanel {
    Fields,
    Preview(String),
    Error(String),
    LoadingPreview,
}

pub(crate) struct Model {
    pub(crate) lang: Lang,
    pub(crate) records: Vec<Record>,
    pub(crate) warnings: Vec<String>,
    pub(crate) selected_job: Option<usize>,
    pub(crate) draft: Draft,
    pub(crate) draft_active: bool,
    pub(crate) pane: Pane,
    pub(crate) selected_field: Option<FieldId>,
    pub(crate) right_panel: RightPanel,
    pub(crate) status: String,
    pub(crate) problem: Option<String>,
    pub(crate) screen_size: (u16, u16),
    pub(crate) file_top: usize,
    pub(crate) field_top: usize,
    pub(crate) document_top: usize,
    invalid_literals: BTreeMap<FieldId, String>,
    editor: Option<Editor>,
    search: Option<Search>,
    palette: Option<Palette>,
    confirmation: Option<Confirmation>,
    busy: bool,
    quit_armed: bool,
}

impl Model {
    pub(crate) fn new(
        lang: Lang,
        records: Vec<Record>,
        warnings: Vec<String>,
        screen_size: (u16, u16),
    ) -> Self {
        let selected_job = (!records.is_empty()).then_some(0);
        let draft = selected_job
            .and_then(|index| records.get(index))
            .map(Draft::from_record)
            .unwrap_or_default();
        let selected_field = draft.rows(lang).first().map(|row| row.id.clone());
        Self {
            lang,
            records,
            warnings,
            selected_job,
            draft,
            draft_active: false,
            pane: Pane::Jobs,
            selected_field,
            right_panel: RightPanel::Fields,
            status: String::new(),
            problem: None,
            screen_size,
            file_top: 0,
            field_top: 0,
            document_top: 0,
            invalid_literals: BTreeMap::new(),
            editor: None,
            search: None,
            palette: None,
            confirmation: None,
            busy: false,
            quit_armed: false,
        }
    }

    pub(crate) fn supported_size(&self) -> bool {
        self.screen_size.0 >= MIN_WIDTH && self.screen_size.1 >= MIN_HEIGHT
    }

    pub(crate) fn has_unsaved_changes(&self) -> bool {
        (self.draft.dirty() && (self.draft.origin.is_some() || self.draft_active))
            || !self.invalid_literals.is_empty()
    }

    pub(crate) fn mode_label(&self) -> &'static str {
        if self.editor.is_some() {
            "INSERT"
        } else if self.palette.is_some() {
            "COMMAND"
        } else if self.search.is_some() {
            "SEARCH"
        } else {
            "NORMAL"
        }
    }

    pub(crate) fn visible_rows(&self) -> usize {
        usize::from(self.screen_size.1.saturating_sub(7)).max(1)
    }

    pub(crate) fn field_rows(&self) -> Vec<Row> {
        let mut rows = self.draft.rows(self.lang);
        for row in &mut rows {
            if let Some(text) = self.invalid_literals.get(&row.id) {
                row.value = text.clone();
                row.invalid = true;
            }
        }
        rows
    }

    pub(crate) fn selected_record(&self) -> Option<Record> {
        self.selected_job
            .and_then(|index| self.records.get(index))
            .cloned()
    }

    pub(crate) fn left_lines(&self) -> Vec<String> {
        if self.records.is_empty() {
            return vec![
                self.t("No YAML files", "Нет YAML-файлов").to_owned(),
                self.t(
                    "Press n to create a draft",
                    "Нажмите n, чтобы создать черновик",
                )
                .to_owned(),
            ];
        }

        self.records
            .iter()
            .enumerate()
            .map(|(index, record)| {
                let selected = self.selected_job == Some(index);
                let enabled = if record.config.enabled { '●' } else { '○' };
                let dirty = self.draft.origin.as_ref().is_some_and(|origin| {
                    origin.config.scope == record.config.scope
                        && origin.config.job.label == record.config.job.label
                        && (self.draft.dirty() || !self.invalid_literals.is_empty())
                });
                format!(
                    "{} {} {}{}.yaml  [{}]",
                    if selected { '›' } else { ' ' },
                    enabled,
                    safe_inline(&record.config.job.label),
                    if dirty { "*" } else { "" },
                    record.config.scope
                )
            })
            .collect()
    }

    /// An overlay or document replaces the form. Its rows are not form fields.
    pub(crate) fn panel_lines(&self) -> Option<Vec<String>> {
        if let Some(palette) = &self.palette {
            return Some(self.palette_lines(palette));
        }
        if let Some(search) = &self.search {
            return Some(self.search_lines(search));
        }
        if let Some(confirm) = &self.confirmation {
            return Some(self.confirmation_lines(confirm));
        }
        Some(match &self.right_panel {
            RightPanel::Preview(text) => {
                let mut lines = vec![
                    self.t("XML plist preview", "Предпросмотр XML plist")
                        .to_owned(),
                    String::new(),
                ];
                lines.extend(text.lines().map(safe_document_line));
                lines
            }
            RightPanel::Error(text) => {
                let mut lines = vec![
                    self.t("Error details", "Подробности ошибки").to_owned(),
                    String::new(),
                ];
                lines.extend(text.lines().map(safe_document_line));
                lines
            }
            RightPanel::LoadingPreview => vec![
                self.t("Preparing preview…", "Подготовка предпросмотра…")
                    .to_owned(),
            ],
            RightPanel::Fields => return None,
        })
    }

    /// Only the first field of each section has a heading. Conditional sections
    /// therefore appear only when their first field is present in the draft.
    pub(crate) fn section_heading(&self, id: &FieldId) -> Option<&'static str> {
        Some(match id {
            FieldId::Label => self.t("Identity", "Основное"),
            FieldId::ProgramArguments => self.t("Command", "Команда"),
            FieldId::WorkingDirectory => self.t("Environment", "Окружение"),
            FieldId::StartCalendarInterval => {
                self.t("Schedule and triggers", "Расписание и триггеры")
            }
            FieldId::StandardOutPath => self.t("Output", "Вывод"),
            FieldId::UserName => self.t("Account", "Учётная запись"),
            _ => return None,
        })
    }

    // Screen rows, including the non-selectable section headings.
    fn form_height(&self, rows: &[Row]) -> usize {
        rows.len()
            + rows
                .iter()
                .filter(|row| self.section_heading(&row.id).is_some())
                .count()
    }

    pub(crate) fn field_value<'a>(&'a self, row: &'a Row) -> FieldValue<'a> {
        if let Some(editor) = self.editor.as_ref().filter(|editor| editor.id == row.id) {
            return if editor.kind == Kind::Scope {
                FieldValue::Plain(format!("‹ {} ›", safe_inline(&editor.text)).into())
            } else {
                let (before, after) = editor.text.split_at(editor.cursor);
                FieldValue::Editing {
                    before: safe_inline(before),
                    after: safe_inline(after),
                }
            };
        }
        let value = safe_inline(&row.value);
        if !value.is_empty() && !row.invalid && self.draft.begin(&row.id).is_empty() {
            FieldValue::Plain(format!("{value} ({})", self.t("example", "пример")).into())
        } else {
            FieldValue::Plain(value)
        }
    }

    fn search_lines(&self, search: &Search) -> Vec<String> {
        let mut lines = vec![
            self.t("SEARCH", "ПОИСК").to_owned(),
            format!("/ {}", safe_inline(&search.query)),
            String::new(),
        ];
        if search.hits.is_empty() {
            lines.push(self.t("No matches", "Совпадений нет").to_owned());
            return lines;
        }
        for (index, hit) in search.hits.iter().enumerate() {
            let marker = if index == search.cursor { '›' } else { ' ' };
            let value = match hit {
                SearchHit::Job(job_index) => self
                    .records
                    .get(*job_index)
                    .map_or_else(String::new, |record| {
                        format!("{}.yaml", safe_inline(&record.config.job.label))
                    }),
                SearchHit::Field(_, value) => value.clone(),
            };
            lines.push(format!("{marker} {value}"));
        }
        lines.push(
            self.t(
                "↑/↓ move · Enter select · Esc cancel",
                "↑/↓ переход · Enter выбрать · Esc отмена",
            )
            .to_owned(),
        );
        lines
    }

    fn confirmation_lines(&self, confirmation: &Confirmation) -> Vec<String> {
        let prompt = match confirmation.kind {
            ConfirmationKind::Move => self.t(
                "Changing Label or Scope disables the old installation. Save the new job disabled?",
                "Смена Label или Scope отключит старую установку. Сохранить новое задание выключенным?",
            ),
            ConfirmationKind::Delete => self.t(
                "Delete the selected YAML after disabling its installation?",
                "Удалить выбранный YAML после отключения установки?",
            ),
        };
        vec![
            self.t("CONFIRM", "ПОДТВЕРЖДЕНИЕ").to_owned(),
            String::new(),
            prompt.to_owned(),
            confirmation.action.installation_paths(),
            String::new(),
            self.t(
                "y confirm · n / Esc cancel",
                "y подтвердить · n / Esc отмена",
            )
            .to_owned(),
        ]
    }

    fn palette_lines(&self, palette: &Palette) -> Vec<String> {
        let commands = self.matching_commands(&palette.query);
        let mut lines = vec![
            self.t("COMMAND PALETTE", "ПАЛИТРА КОМАНД").to_owned(),
            format!("› {}", safe_inline(&palette.query)),
            String::new(),
        ];
        if commands.is_empty() {
            lines.push(
                self.t("No matching commands", "Команды не найдены")
                    .to_owned(),
            );
            return lines;
        }
        for (index, command) in commands.iter().enumerate() {
            let marker = if index == palette.cursor { '›' } else { ' ' };
            lines.push(format!("{marker} {}", self.command_label(*command)));
        }
        lines.push(String::new());
        lines.push(
            self.t(
                "Type to filter · ↑/↓ · Enter run · Esc close",
                "Введите текст для фильтра · ↑/↓ · Enter выполнить · Esc закрыть",
            )
            .to_owned(),
        );
        lines
    }

    pub(crate) fn status_line(&self) -> String {
        if !self.supported_size() {
            return self
                .t(
                    "Window too small. Minimum size: 50 x 12.",
                    "Окно слишком мало. Минимальный размер: 50 x 12.",
                )
                .to_owned();
        }
        if self.busy {
            return self
                .t("Applying action…", "Выполняется действие…")
                .to_owned();
        }
        if !self.status.is_empty() {
            return safe_inline(&self.status).into_owned();
        }
        if self.problem.is_some() || !self.warnings.is_empty() {
            return self
                .t(
                    "Problems available · press ! for details",
                    "Есть сообщения · нажмите ! для подробностей",
                )
                .to_owned();
        }
        if self.editor.is_some() {
            return self
                .t(
                    "INSERT  Enter commit · Esc keep draft · Tab next field",
                    "INSERT  Enter записать · Esc оставить черновик · Tab следующее поле",
                )
                .to_owned();
        }
        if self.search.is_some() {
            return self
                .t(
                    "Type to search · ↑/↓ move between matches · Enter select · Esc restore",
                    "Введите запрос · ↑/↓ переход · Enter выбрать · Esc восстановить",
                )
                .to_owned();
        }
        if self.palette.is_some() {
            return self
                .t("Choose a job action", "Выберите действие с заданием")
                .to_owned();
        }
        match self.pane {
            Pane::Fields if !matches!(self.right_panel, RightPanel::Fields) => self.t(
                "PgUp/PgDn scroll · Esc return to fields",
                "PgUp/PgDn прокрутка · Esc вернуться к полям",
            ).to_owned(),
            Pane::Jobs => self.t(
                "NORMAL  ↑/↓ select · n new · e apply · d disable · Delete remove · / search",
                "NORMAL  ↑/↓ выбрать · n создать · e применить · d отключить · Delete удалить · / поиск",
            ).to_owned(),
            Pane::Fields => self.t(
                "NORMAL  ↑/↓ fields · Enter/i edit · Ctrl+S save · p preview · x reset · d clear",
                "NORMAL  ↑/↓ поля · Enter/i ввод · Ctrl+S сохранить · p просмотр · x сброс · d очистить",
            ).to_owned(),
        }
    }

    pub(crate) fn footer_line(&self) -> String {
        if !self.supported_size() {
            return String::new();
        }
        let dirty = if self.has_unsaved_changes() { "* " } else { "" };
        format!(
            "{}  {}  {}",
            dirty,
            self.t("Ctrl+P commands", "Ctrl+P команды"),
            self.t("q quit", "q выход")
        )
    }

    pub(crate) fn right_offset(&self) -> usize {
        if self.search.is_some() || self.palette.is_some() || self.confirmation.is_some() {
            0
        } else {
            self.document_top
        }
    }

    pub(crate) fn handle_key(&mut self, key: &KeyEvent) -> Option<Effect> {
        if self.busy {
            return None;
        }
        if !self.supported_size() {
            return if key.matches("q") || key.matches("ctrl+c") {
                Some(Effect::Quit)
            } else {
                None
            };
        }
        if self.editor.is_some() {
            return self.handle_editor_key(key);
        }
        if self.confirmation.is_some() {
            return self.handle_confirmation_key(key);
        }
        if self.search.is_some() {
            return self.handle_search_key(key);
        }
        if self.palette.is_some() {
            return self.handle_palette_key(key);
        }
        if key.matches("ctrl+p") {
            self.palette = Some(Palette::default());
            self.right_panel = RightPanel::Fields;
            return None;
        }
        if key.matches("ctrl+s") {
            return self.save_draft();
        }
        if key.matches("tab") {
            self.pane = match self.pane {
                Pane::Jobs => Pane::Fields,
                Pane::Fields => Pane::Jobs,
            };
            return None;
        }
        if key.matches("shift+tab") || key.matches("left") || key.matches("h") {
            self.pane = Pane::Jobs;
            return None;
        }
        if key.matches("right") || key.matches("l") {
            self.pane = Pane::Fields;
            return None;
        }
        if key.matches("up") || key.matches("k") {
            self.move_selection(-1);
            return None;
        }
        if key.matches("down") || key.matches("j") {
            self.move_selection(1);
            return None;
        }
        if key.matches("pageup") {
            self.scroll_page(-1);
            return None;
        }
        if key.matches("pagedown") {
            self.scroll_page(1);
            return None;
        }
        if key.matches("/") {
            self.begin_search();
            return None;
        }
        if key.matches("n") {
            self.start_new_draft();
            return None;
        }
        if key.matches("x") {
            self.reset_draft();
            return None;
        }
        if key.matches("r") {
            self.status = self
                .t("Reloading YAML files…", "Перечитывание YAML-файлов…")
                .to_owned();
            return Some(Effect::Reload);
        }
        if key.matches("p") {
            return self.preview();
        }
        if key.matches("e") {
            return self.apply_selected(true);
        }
        if key.matches("d") {
            return match self.pane {
                Pane::Jobs => self.apply_selected(false),
                Pane::Fields => {
                    self.remove_selected_field();
                    None
                }
            };
        }
        if key.matches("delete") || key.matches("backspace") {
            return match self.pane {
                Pane::Jobs => {
                    self.confirm_delete();
                    None
                }
                Pane::Fields => {
                    self.remove_selected_field();
                    None
                }
            };
        }
        if key.matches("!") {
            self.show_problem_details();
            return None;
        }
        if key.matches("enter") || key.matches("i") {
            if !matches!(self.right_panel, RightPanel::Fields) {
                return None;
            }
            self.pane = Pane::Fields;
            self.begin_selected_field();
            return None;
        }
        if key.matches("esc") {
            self.right_panel = RightPanel::Fields;
            return None;
        }
        if key.matches("q") || key.matches("ctrl+c") {
            return self.quit();
        }
        None
    }

    pub(crate) fn handle_paste(&mut self, text: &str) {
        if let Some(editor) = self.editor.as_mut() {
            insert_at(&mut editor.text, &mut editor.cursor, text);
        } else if let Some(search) = self.search.as_mut() {
            search.query.push_str(text);
            self.refresh_search();
        } else if let Some(palette) = self.palette.as_mut() {
            palette.query.push_str(text);
            palette.cursor = 0;
        }
    }

    pub(crate) fn resize(&mut self, width: u16, height: u16) {
        self.screen_size = (width, height);
        self.file_top = self
            .file_top
            .min(self.left_lines().len().saturating_sub(self.visible_rows()));
        self.field_top = self
            .field_top
            .min(self.form_height(&self.field_rows()).saturating_sub(1));
        if let Some(lines) = self.panel_lines() {
            self.document_top = self
                .document_top
                .min(lines.len().saturating_sub(self.visible_rows()));
        }
    }

    pub(crate) fn reload_completed(&mut self, records: Vec<Record>, warnings: Vec<String>) {
        let prior = self
            .selected_record()
            .map(|record| (record.config.scope, record.config.job.label));
        self.records = records;
        self.warnings = warnings;
        self.selected_job = prior
            .and_then(|(scope, label)| {
                self.records.iter().position(|record| {
                    record.config.scope == scope && record.config.job.label == label
                })
            })
            .or_else(|| (!self.records.is_empty()).then_some(0));

        if let Some(origin) = self.draft.origin.as_ref() {
            if !self.has_unsaved_changes() {
                let identity = (origin.config.scope, origin.config.job.label.clone());
                if let Some(record) = self.records.iter().find(|record| {
                    record.config.scope == identity.0 && record.config.job.label == identity.1
                }) {
                    self.draft = Draft::from_record(record);
                    self.select_first_field();
                }
            }
        }
        self.status = self
            .t("YAML files reloaded.", "YAML-файлы перечитаны.")
            .to_owned();
        self.file_top = self
            .file_top
            .min(self.records.len().saturating_sub(self.visible_rows()));
    }

    pub(crate) fn begin_action(&mut self) {
        self.busy = true;
        self.status.clear();
    }

    pub(crate) fn action_finished(
        &mut self,
        action: &Action,
        result: Result<(), String>,
        records: Vec<Record>,
        warnings: Vec<String>,
    ) {
        self.busy = false;
        self.confirmation = None;
        match result {
            Err(error) => {
                self.problem = Some(error.clone());
                self.status = error;
                self.right_panel = RightPanel::Fields;
                return;
            }
            Ok(()) => {
                self.problem = None;
                self.records = records;
                self.warnings = warnings;
            }
        }

        match action {
            Action::Create(config) | Action::Save(_, config) | Action::Move(_, config) => {
                if let Some(index) = self.records.iter().position(|record| {
                    record.config.scope == config.scope
                        && record.config.job.label == config.job.label
                }) {
                    self.selected_job = Some(index);
                    self.draft = Draft::from_record(&self.records[index]);
                    self.draft_active = false;
                    self.invalid_literals.clear();
                    self.select_first_field();
                }
                self.pane = Pane::Fields;
                self.right_panel = RightPanel::Fields;
                self.status = self.t("YAML saved.", "YAML сохранён.").to_owned();
            }
            Action::Delete(record) => {
                let removed_origin = self.draft.origin.as_ref().is_some_and(|origin| {
                    origin.config.scope == record.config.scope
                        && origin.config.job.label == record.config.job.label
                });
                let selected = self.records.iter().position(|candidate| {
                    candidate.config.scope == record.config.scope
                        && candidate.config.job.label == record.config.job.label
                });
                if selected.is_none() {
                    self.selected_job = (!self.records.is_empty()).then_some(0);
                }
                if removed_origin {
                    self.draft = self
                        .selected_job
                        .and_then(|index| self.records.get(index))
                        .map(Draft::from_record)
                        .unwrap_or_default();
                    self.draft_active = false;
                    self.select_first_field();
                    self.invalid_literals.clear();
                }
                self.status = self.t("YAML deleted.", "YAML удалён.").to_owned();
            }
            Action::SetEnabled(_, enabled) => {
                if self.draft.origin.is_some() && !self.has_unsaved_changes() {
                    if let Some(origin) = self.draft.origin.as_ref() {
                        let identity = (origin.config.scope, origin.config.job.label.clone());
                        if let Some(record) = self.records.iter().find(|record| {
                            record.config.scope == identity.0
                                && record.config.job.label == identity.1
                        }) {
                            self.draft = Draft::from_record(record);
                        }
                    }
                }
                self.status = if *enabled {
                    self.t("Job applied.", "Задание применено.").to_owned()
                } else {
                    self.t("Job disabled.", "Задание отключено.").to_owned()
                };
            }
        }
        self.right_panel = RightPanel::Fields;
    }

    pub(crate) fn preview_finished(&mut self, result: Result<String, String>) {
        match result {
            Ok(text) => {
                self.problem = None;
                self.pane = Pane::Fields;
                self.right_panel = RightPanel::Preview(text);
                self.document_top = 0;
            }
            Err(error) => {
                self.problem = Some(error.clone());
                self.status = error;
                self.right_panel = RightPanel::Fields;
            }
        }
    }

    fn t(&self, en: &'static str, ru: &'static str) -> &'static str {
        self.lang.text(en, ru)
    }

    fn move_selection(&mut self, step: isize) {
        match self.pane {
            Pane::Jobs => {
                if self.records.is_empty() {
                    return;
                }
                let current = self.selected_job.unwrap_or(0) as isize;
                let last = self.records.len().saturating_sub(1) as isize;
                let next = (current + step).clamp(0, last) as usize;
                self.select_job(next);
            }
            Pane::Fields => {
                let rows = self.field_rows();
                if rows.is_empty() {
                    return;
                }
                let current = self
                    .selected_field
                    .as_ref()
                    .and_then(|id| rows.iter().position(|row| &row.id == id))
                    .unwrap_or(0) as isize;
                let next =
                    (current + step).clamp(0, rows.len().saturating_sub(1) as isize) as usize;
                self.selected_field = Some(rows[next].id.clone());
                self.keep_field_visible(&rows, next);
            }
        }
        self.status.clear();
    }

    fn select_job(&mut self, index: usize) {
        if index >= self.records.len() {
            return;
        }
        if self.selected_job == Some(index) {
            return;
        }
        if self.draft.origin.is_some() && self.has_unsaved_changes() {
            self.status = self
                .t(
                    "Save or reset the current draft before switching jobs.",
                    "Сохраните или сбросьте черновик перед выбором другого задания.",
                )
                .to_owned();
            return;
        }
        self.selected_job = Some(index);
        if self.draft.origin.is_some() {
            self.draft = Draft::from_record(&self.records[index]);
            self.draft_active = false;
            self.select_first_field();
        } else if self.draft_active {
            self.status = self
                .t(
                    "The new draft stays open.",
                    "Новый черновик остаётся открыт.",
                )
                .to_owned();
        }
        self.keep_job_visible(index);
    }

    fn select_first_field(&mut self) {
        self.right_panel = RightPanel::Fields;
        self.selected_field = self.draft.rows(self.lang).first().map(|row| row.id.clone());
        self.field_top = 0;
    }

    fn start_new_draft(&mut self) {
        if self.has_unsaved_changes() {
            self.status = self
                .t(
                    "Unsaved draft: Ctrl+S save · x discard.",
                    "Есть черновик: Ctrl+S сохранить · x сбросить.",
                )
                .to_owned();
            return;
        }
        self.draft = Draft::new();
        self.draft_active = true;
        self.pane = Pane::Fields;
        self.right_panel = RightPanel::Fields;
        self.status.clear();
        self.select_first_field();
        self.begin_selected_field();
    }

    fn reset_draft(&mut self) {
        if !self.has_unsaved_changes() {
            return;
        }
        self.draft = self
            .draft
            .origin
            .as_ref()
            .map(Draft::from_record)
            .unwrap_or_default();
        self.draft_active = false;
        self.invalid_literals.clear();
        self.editor = None;
        self.quit_armed = false;
        self.right_panel = RightPanel::Fields;
        self.status = self.t("Draft discarded.", "Черновик сброшен.").to_owned();
        self.select_first_field();
    }

    fn begin_selected_field(&mut self) {
        let Some(mut id) = self.selected_field.clone() else {
            return;
        };
        if let Some(add) = self.draft.add_row(&id) {
            id = add;
            self.selected_field = Some(id.clone());
        }
        match self.draft.kind(&id) {
            Kind::Toggle => {
                self.draft.toggle();
                self.status.clear();
            }
            kind => {
                let (text, literal_mode) = self.begin_input(&id);
                let cursor = text.len();
                self.editor = Some(Editor {
                    id,
                    text,
                    cursor,
                    kind,
                    literal_mode,
                });
                self.status.clear();
                self.keep_selected_field_visible();
            }
        }
    }

    fn handle_editor_key(&mut self, key: &KeyEvent) -> Option<Effect> {
        if key.matches("ctrl+s") {
            self.finish_editor(false, false, false);
            return self.save_draft();
        }
        if key.matches("esc") {
            self.finish_editor(false, false, false);
            return None;
        }
        if key.matches("tab") {
            self.finish_editor(false, true, false);
            return None;
        }
        if key.matches("shift+tab") {
            self.finish_editor(false, true, true);
            return None;
        }

        let kind = self
            .editor
            .as_ref()
            .map(|editor| editor.kind)
            .unwrap_or(Kind::Text);
        if kind == Kind::Scope {
            if key.matches("left") || key.matches("h") {
                self.draft.step_scope(-1);
                self.refresh_scope_editor();
            } else if key.matches("right") || key.matches("l") {
                self.draft.step_scope(1);
                self.refresh_scope_editor();
            } else if key.matches("enter") {
                self.editor = None;
                self.status.clear();
            }
            return None;
        }

        if key.matches("enter") {
            if kind == Kind::Multiline
                && self
                    .editor
                    .as_ref()
                    .is_some_and(|editor| editor.id == FieldId::KeepAlive)
            {
                self.insert_editor_text("\n");
            } else {
                self.finish_editor(true, false, false);
            }
            return None;
        }
        if key.matches("alt+enter") {
            self.insert_editor_text("\n");
            return None;
        }
        if key.matches("left") {
            self.move_cursor(-1);
            return None;
        }
        if key.matches("right") {
            self.move_cursor(1);
            return None;
        }
        if key.matches("home") || key.matches("ctrl+a") {
            if let Some(editor) = &mut self.editor {
                editor.cursor = 0;
            }
            return None;
        }
        if key.matches("end") || key.matches("ctrl+e") {
            if let Some(editor) = &mut self.editor {
                editor.cursor = editor.text.len();
            }
            return None;
        }
        if key.matches("backspace") {
            self.backspace();
            return None;
        }
        if key.matches("delete") {
            self.delete_at_cursor();
            return None;
        }
        if key.matches("ctrl+f")
            && self
                .editor
                .as_ref()
                .is_some_and(|editor| editor.id == FieldId::KeepAlive)
        {
            self.format_keep_alive();
            return None;
        }
        if let Some(character) = key.text() {
            self.insert_editor_text(&character.to_string());
        }
        None
    }

    fn finish_editor(&mut self, explicit: bool, advance: bool, back: bool) {
        let Some(editor) = self.editor.take() else {
            return;
        };
        let mut commit_ok = true;
        if editor.kind != Kind::Scope {
            let input = if editor.literal_mode {
                match unescape_literal(&editor.text) {
                    Ok(value) => Some(value),
                    Err(error) => {
                        commit_ok = false;
                        self.invalid_literals
                            .insert(editor.id.clone(), editor.text.clone());
                        let message = error.to_string();
                        self.problem = Some(message.clone());
                        self.status = message;
                        None
                    }
                }
            } else {
                Some(editor.text.clone())
            };
            if let Some(input) = input {
                self.invalid_literals.remove(&editor.id);
                match self.draft.commit(&editor.id, &input, explicit) {
                    Ok(()) => {
                        self.problem = None;
                        self.status.clear();
                    }
                    Err(error) => {
                        commit_ok = false;
                        let message = error.to_string();
                        self.problem = Some(message.clone());
                        self.status = message;
                    }
                }
            }
        }

        if advance {
            let next = self.draft.tab(&editor.id, back, self.lang);
            self.selected_field = Some(next.clone());
            self.keep_selected_field_visible();
            if self.draft.kind(&next) == Kind::Toggle {
                self.status = self
                    .t(
                        "RunAtLoad: press Enter to toggle.",
                        "RunAtLoad: нажмите Enter для переключения.",
                    )
                    .to_owned();
            } else {
                let (text, literal_mode) = self.begin_input(&next);
                let cursor = text.len();
                let kind = self.draft.kind(&next);
                self.editor = Some(Editor {
                    id: next,
                    text,
                    cursor,
                    kind,
                    literal_mode,
                });
            }
        } else if commit_ok && Draft::is_add(&editor.id) && (explicit || !editor.text.is_empty()) {
            self.selected_field = self.last_added_entry(&editor.id).or(Some(editor.id));
        } else {
            self.selected_field = Some(editor.id);
        }
        self.quit_armed = false;
        self.keep_selected_field_visible();
    }

    fn last_added_entry(&self, add_id: &FieldId) -> Option<FieldId> {
        self.field_rows().into_iter().rev().find_map(|row| {
            let matches = match (add_id, &row.id) {
                (FieldId::AddArgument, FieldId::Argument(_)) => true,
                (FieldId::AddEnvironmentVariable, FieldId::EnvironmentVariable(_)) => true,
                (FieldId::AddCalendarRule, FieldId::CalendarRule(_)) => true,
                (FieldId::AddWatchPath, FieldId::WatchPath(_)) => true,
                (FieldId::AddQueueDirectory, FieldId::QueueDirectory(_)) => true,
                _ => false,
            };
            matches.then_some(row.id)
        })
    }

    fn begin_input(&self, id: &FieldId) -> (String, bool) {
        if let Some(text) = self.invalid_literals.get(id) {
            return (text.clone(), true);
        }
        let raw = self.draft.begin(id);
        let literal_mode = *id != FieldId::KeepAlive && needs_literal(&raw);
        let text = if literal_mode {
            escape_literal(&raw)
        } else {
            raw
        };
        (text, literal_mode)
    }
    fn refresh_scope_editor(&mut self) {
        if let Some(editor) = &mut self.editor {
            editor.text = self.draft.begin(&FieldId::Scope);
            editor.cursor = editor.text.len();
            editor.literal_mode = false;
        }
    }
    fn insert_editor_text(&mut self, text: &str) {
        let editing_invalid_literal = self.editor.as_ref().is_some_and(|editor| {
            editor.literal_mode && self.invalid_literals.contains_key(&editor.id)
        });
        if let Some(editor) = &mut self.editor {
            if editor.literal_mode && editing_invalid_literal {
                insert_at(&mut editor.text, &mut editor.cursor, text);
            } else if editor.literal_mode {
                let escaped = escape_literal(text);
                let insertion = &escaped[1..escaped.len() - 1];
                insert_at(&mut editor.text, &mut editor.cursor, insertion);
            } else {
                insert_at(&mut editor.text, &mut editor.cursor, text);
                if editor.id != FieldId::KeepAlive && needs_literal(&editor.text) {
                    editor.text = escape_literal(&editor.text);
                    editor.cursor = editor.text.len();
                    editor.literal_mode = true;
                }
            }
        }
    }

    fn move_cursor(&mut self, direction: isize) {
        if let Some(editor) = &mut self.editor {
            editor.cursor = if direction < 0 {
                previous_boundary(&editor.text, editor.cursor)
            } else {
                next_boundary(&editor.text, editor.cursor)
            };
        }
    }

    fn backspace(&mut self) {
        if let Some(editor) = &mut self.editor {
            if editor.cursor == 0 {
                return;
            }
            let prior = previous_boundary(&editor.text, editor.cursor);
            editor.text.drain(prior..editor.cursor);
            editor.cursor = prior;
        }
    }

    fn delete_at_cursor(&mut self) {
        if let Some(editor) = &mut self.editor {
            if editor.cursor >= editor.text.len() {
                return;
            }
            let next = next_boundary(&editor.text, editor.cursor);
            editor.text.drain(editor.cursor..next);
        }
    }

    fn format_keep_alive(&mut self) {
        let Some(editor) = &mut self.editor else {
            return;
        };
        match serde_json::from_str::<serde_json::Value>(&editor.text) {
            Ok(value) => match serde_json::to_string_pretty(&value) {
                Ok(formatted) => {
                    editor.text = formatted;
                    editor.cursor = editor.text.len();
                    self.status.clear();
                }
                Err(error) => self.status = error.to_string(),
            },
            Err(error) => self.status = error.to_string(),
        }
    }

    fn handle_confirmation_key(&mut self, key: &KeyEvent) -> Option<Effect> {
        if key.matches("y") {
            return self
                .confirmation
                .take()
                .map(|confirmation| Effect::RunAction(confirmation.action));
        }
        if key.matches("n") || key.matches("esc") {
            self.confirmation = None;
            self.status = self.t("Action cancelled.", "Действие отменено.").to_owned();
        }
        None
    }

    fn begin_search(&mut self) {
        self.search = Some(Search {
            pane: self.pane,
            query: String::new(),
            hits: Vec::new(),
            cursor: 0,
            original_job: self.selected_job,
            original_field: self.selected_field.clone(),
        });
    }

    fn handle_search_key(&mut self, key: &KeyEvent) -> Option<Effect> {
        if key.matches("esc") {
            self.cancel_search();
            return None;
        }
        if key.matches("enter") {
            if self
                .search
                .as_ref()
                .is_some_and(|search| search.hits.is_empty())
            {
                self.cancel_search();
            } else {
                self.search = None;
                self.status.clear();
            }
            return None;
        }
        if key.matches("up") || key.matches("k") {
            self.move_search(-1);
            return None;
        }
        if key.matches("down") || key.matches("j") {
            self.move_search(1);
            return None;
        }
        if key.matches("backspace") {
            if let Some(search) = self.search.as_mut() {
                search.query.pop();
                search.cursor = 0;
            }
            self.refresh_search();
            return None;
        }
        if let Some(character) = key.text() {
            if let Some(search) = self.search.as_mut() {
                search.query.push(character);
                search.cursor = 0;
            }
            self.refresh_search();
        }
        None
    }

    fn refresh_search(&mut self) {
        let Some((pane, query)) = self
            .search
            .as_ref()
            .map(|search| (search.pane, search.query.to_lowercase()))
        else {
            return;
        };
        let hits = if query.is_empty() {
            Vec::new()
        } else {
            match pane {
                Pane::Jobs => self
                    .records
                    .iter()
                    .enumerate()
                    .filter_map(|(index, record)| {
                        let filename = format!("{}.yaml", record.config.job.label).to_lowercase();
                        filename.contains(&query).then_some(SearchHit::Job(index))
                    })
                    .collect(),
                Pane::Fields => self
                    .field_rows()
                    .into_iter()
                    .filter_map(|row| {
                        let searchable = matches!(
                            &row.id,
                            FieldId::Label
                                | FieldId::DisplayName
                                | FieldId::Scope
                                | FieldId::ProgramArguments
                                | FieldId::Argument(_)
                        );
                        let matches = searchable
                            && (row.title.to_lowercase().contains(&query)
                                || row.value.to_lowercase().contains(&query));
                        matches.then(|| {
                            let value = format!("{}  {}", row.title, safe_inline(&row.value));
                            SearchHit::Field(row.id, value)
                        })
                    })
                    .collect(),
            }
        };
        if let Some(search) = self.search.as_mut() {
            search.hits = hits;
            search.cursor = search.cursor.min(search.hits.len().saturating_sub(1));
        }
        self.apply_search_preview();
    }

    fn move_search(&mut self, direction: isize) {
        let Some(search) = self.search.as_mut() else {
            return;
        };
        if search.hits.is_empty() {
            return;
        }
        let last = search.hits.len().saturating_sub(1) as isize;
        search.cursor = (search.cursor as isize + direction).clamp(0, last) as usize;
        self.apply_search_preview();
    }

    fn apply_search_preview(&mut self) {
        let hit = self
            .search
            .as_ref()
            .and_then(|search| search.hits.get(search.cursor))
            .cloned();
        match hit {
            Some(SearchHit::Job(index)) => self.select_job(index),
            Some(SearchHit::Field(id, _)) => {
                self.selected_field = Some(id);
                self.keep_selected_field_visible();
            }
            None => {}
        }
    }

    fn cancel_search(&mut self) {
        if let Some(search) = self.search.take() {
            match search.pane {
                Pane::Jobs => {
                    if let Some(index) = search.original_job {
                        self.select_job(index);
                    }
                }
                Pane::Fields => self.selected_field = search.original_field,
            }
        }
    }

    fn handle_palette_key(&mut self, key: &KeyEvent) -> Option<Effect> {
        if key.matches("esc") || key.matches("ctrl+p") {
            self.palette = None;
            return None;
        }
        if key.matches("up") || key.matches("k") {
            if let Some(palette) = &mut self.palette {
                palette.cursor = palette.cursor.saturating_sub(1);
            }
            return None;
        }
        if key.matches("down") || key.matches("j") {
            let count = self
                .palette
                .as_ref()
                .map_or(0, |palette| self.matching_commands(&palette.query).len());
            if let Some(palette) = &mut self.palette {
                palette.cursor = (palette.cursor + 1).min(count.saturating_sub(1));
            }
            return None;
        }
        if key.matches("backspace") {
            if let Some(palette) = &mut self.palette {
                palette.query.pop();
                palette.cursor = 0;
            }
            return None;
        }
        if key.matches("enter") {
            let command = self.palette.as_ref().and_then(|palette| {
                self.matching_commands(&palette.query)
                    .get(palette.cursor)
                    .copied()
            });
            self.palette = None;
            return command.and_then(|command| self.run_palette_command(command));
        }
        if let Some(character) = key.text() {
            if let Some(palette) = &mut self.palette {
                palette.query.push(character);
                palette.cursor = 0;
            }
        }
        None
    }

    fn run_palette_command(&mut self, command: PaletteCommand) -> Option<Effect> {
        match command {
            PaletteCommand::NewDraft => self.start_new_draft(),
            PaletteCommand::Save => return self.save_draft(),
            PaletteCommand::Preview => return self.preview(),
            PaletteCommand::Enable => return self.apply_selected(true),
            PaletteCommand::Disable => return self.apply_selected(false),
            PaletteCommand::Delete => self.confirm_delete(),
            PaletteCommand::Reload => return Some(Effect::Reload),
            PaletteCommand::Errors => self.show_problem_details(),
            PaletteCommand::Quit => return self.quit(),
        }
        None
    }

    fn matching_commands(&self, query: &str) -> Vec<PaletteCommand> {
        let query = query.to_lowercase();
        [
            PaletteCommand::NewDraft,
            PaletteCommand::Save,
            PaletteCommand::Preview,
            PaletteCommand::Enable,
            PaletteCommand::Disable,
            PaletteCommand::Delete,
            PaletteCommand::Reload,
            PaletteCommand::Errors,
            PaletteCommand::Quit,
        ]
        .into_iter()
        .filter(|command| self.command_label(*command).to_lowercase().contains(&query))
        .collect()
    }

    fn command_label(&self, command: PaletteCommand) -> &'static str {
        match command {
            PaletteCommand::NewDraft => self.t("New draft", "Новый черновик"),
            PaletteCommand::Save => self.t("Save YAML", "Сохранить YAML"),
            PaletteCommand::Preview => self.t("Preview plist", "Предпросмотр plist"),
            PaletteCommand::Enable => self.t("Apply selected job", "Применить выбранное задание"),
            PaletteCommand::Disable => {
                self.t("Disable selected job", "Отключить выбранное задание")
            }
            PaletteCommand::Delete => self.t("Delete selected YAML", "Удалить выбранный YAML"),
            PaletteCommand::Reload => self.t("Reload YAML files", "Перечитать YAML-файлы"),
            PaletteCommand::Errors => self.t("Show errors", "Показать ошибки"),
            PaletteCommand::Quit => self.t("Quit", "Выйти"),
        }
    }

    fn save_draft(&mut self) -> Option<Effect> {
        if !self.invalid_literals.is_empty() {
            self.status = self
                .t(
                    "Fix or remove unfinished literal input before saving.",
                    "Исправьте или удалите незавершённый ввод перед сохранением.",
                )
                .to_owned();
            return None;
        }
        let action = match self.draft.action() {
            Ok(action) => action,
            Err(error) => {
                let message = error.to_string();
                self.problem = Some(message.clone());
                self.status = message;
                return None;
            }
        };
        if matches!(action, Action::Move(_, _)) {
            self.confirmation = Some(Confirmation {
                action,
                kind: ConfirmationKind::Move,
            });
            self.pane = Pane::Fields;
            return None;
        }
        Some(Effect::RunAction(action))
    }

    fn preview(&mut self) -> Option<Effect> {
        if !self.invalid_literals.is_empty() {
            self.status = self
                .t(
                    "Fix or remove unfinished literal input before previewing.",
                    "Исправьте или удалите незавершённый ввод перед просмотром.",
                )
                .to_owned();
            return None;
        }
        match self.draft.config() {
            Ok(config) => {
                self.right_panel = RightPanel::LoadingPreview;
                self.document_top = 0;
                Some(Effect::Preview(config))
            }
            Err(error) => {
                let message = error.to_string();
                self.problem = Some(message.clone());
                self.status = message;
                None
            }
        }
    }

    fn apply_selected(&mut self, enable: bool) -> Option<Effect> {
        if self.pane != Pane::Jobs {
            return None;
        }
        self.selected_record()
            .map(|record| Effect::RunAction(Action::SetEnabled(record, enable)))
    }

    fn confirm_delete(&mut self) {
        if let Some(record) = self.selected_record() {
            self.confirmation = Some(Confirmation {
                action: Action::Delete(record),
                kind: ConfirmationKind::Delete,
            });
            self.pane = Pane::Jobs;
        }
    }

    fn remove_selected_field(&mut self) {
        if !matches!(self.right_panel, RightPanel::Fields) {
            return;
        }
        if let Some(id) = self.selected_field.clone() {
            self.draft.remove(&id);
            self.invalid_literals.remove(&id);
            self.problem = None;
            self.status.clear();
            self.keep_selected_field_visible();
        }
    }

    fn show_problem_details(&mut self) {
        let details = self
            .problem
            .clone()
            .or_else(|| (!self.warnings.is_empty()).then(|| self.warnings.join("\n\n")));
        if let Some(details) = details {
            self.right_panel = RightPanel::Error(details);
            self.document_top = 0;
            self.pane = Pane::Fields;
        }
    }

    fn quit(&mut self) -> Option<Effect> {
        let has_invalid = self.field_rows().iter().any(|row| row.invalid);
        if has_invalid {
            if self.quit_armed {
                return Some(Effect::Quit);
            }
            self.quit_armed = true;
            self.status = self
                .t(
                    "Unfinished input. q again to exit without saving.",
                    "Незавершённый ввод. Нажмите q ещё раз для выхода без сохранения.",
                )
                .to_owned();
            return None;
        }
        if self.has_unsaved_changes() {
            self.status = self
                .t(
                    "Unsaved draft: Ctrl+S save · x discard.",
                    "Есть черновик: Ctrl+S сохранить · x сбросить.",
                )
                .to_owned();
            return None;
        }
        Some(Effect::Quit)
    }

    fn keep_job_visible(&mut self, index: usize) {
        let visible = self.visible_rows();
        if index < self.file_top {
            self.file_top = index;
        } else if index >= self.file_top + visible {
            self.file_top = index + 1 - visible;
        }
    }

    fn keep_selected_field_visible(&mut self) {
        let rows = self.field_rows();
        if let Some(index) = self
            .selected_field
            .as_ref()
            .and_then(|id| rows.iter().position(|row| &row.id == id))
        {
            self.keep_field_visible(&rows, index);
        }
    }

    fn keep_field_visible(&mut self, rows: &[Row], index: usize) {
        let line = self.form_height(&rows[..=index]) - 1;
        let start = line - usize::from(self.section_heading(&rows[index].id).is_some());
        let visible = self.visible_rows();
        if start < self.field_top {
            self.field_top = start;
        } else if line >= self.field_top + visible {
            self.field_top = line + 1 - visible;
        }
    }

    fn scroll_page(&mut self, direction: isize) {
        let step = self.visible_rows().saturating_sub(1).max(1) as isize;
        let delta = step * direction;
        match self.pane {
            Pane::Jobs => {
                let max = self.left_lines().len().saturating_sub(self.visible_rows());
                self.file_top = (self.file_top as isize + delta).clamp(0, max as isize) as usize;
            }
            Pane::Fields => {
                // Form offsets address widgets, not terminal cells. A wrapped row
                // can consume several cells, so the last widget is a valid anchor.
                if matches!(self.right_panel, RightPanel::Fields) {
                    let max = self.form_height(&self.field_rows()).saturating_sub(1);
                    self.field_top =
                        (self.field_top as isize + delta).clamp(0, max as isize) as usize;
                } else {
                    let max = self
                        .panel_lines()
                        .map_or(0, |lines| lines.len().saturating_sub(self.visible_rows()));
                    self.document_top =
                        (self.document_top as isize + delta).clamp(0, max as isize) as usize;
                }
            }
        }
    }
}

fn insert_at(text: &mut String, cursor: &mut usize, insertion: &str) {
    let at = (*cursor).min(text.len());
    text.insert_str(at, insertion);
    *cursor = at + insertion.len();
}

fn previous_boundary(text: &str, cursor: usize) -> usize {
    text[..cursor.min(text.len())]
        .char_indices()
        .next_back()
        .map_or(0, |(index, _)| index)
}

fn next_boundary(text: &str, cursor: usize) -> usize {
    text.get(cursor.min(text.len())..)
        .and_then(|tail| tail.char_indices().nth(1).map(|(index, _)| cursor + index))
        .unwrap_or(text.len())
}

fn safe_inline(text: &str) -> Cow<'_, str> {
    let Some(first) = text.find(char::is_control) else {
        return Cow::Borrowed(text);
    };
    let mut value = String::with_capacity(text.len());
    value.push_str(&text[..first]);
    for ch in text[first..].chars() {
        match ch {
            '\n' => value.push('↵'),
            '\r' => value.push_str("\\r"),
            '\t' => value.push_str("\\t"),
            ch if ch.is_control() => {
                let _ = write!(value, "\\u{{{:x}}}", ch as u32);
            }
            ch => value.push(ch),
        }
    }
    Cow::Owned(value)
}

fn safe_document_line(text: &str) -> String {
    let mut line = String::with_capacity(text.len());
    for character in text.chars() {
        match character {
            '\t' => line.push_str("\\t"),
            ch if ch.is_control() && ch != '\n' => {
                let _ = write!(line, "\\u{{{:x}}}", ch as u32);
            }
            ch => line.push(ch),
        }
    }
    line
}

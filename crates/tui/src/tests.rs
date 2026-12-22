use std::{
    cell::RefCell,
    fs,
    rc::Rc,
    time::{SystemTime, UNIX_EPOCH},
};

use opentui::{
    AppOptions,
    prelude::{Attributes, Color, Theme},
    testing::TestApp,
};
use plist_editor_core::{Action, Lang, editor::FieldId, job::Config, store::Store};

use crate::{
    model::{Effect, Model, Pane},
    view,
};

fn test_app(
    records: Vec<plist_editor_core::store::Record>,
) -> (TestApp, Rc<RefCell<Model>>, Rc<RefCell<Vec<Effect>>>) {
    let app = TestApp::with_options(100, 30, AppOptions::default().with_theme(Theme::terminal()));
    let (records, warnings) = (records, Vec::new());
    let model = Rc::new(RefCell::new(Model::new(
        Lang::En,
        records,
        warnings,
        (100, 30),
    )));
    let ui = Rc::new({
        let model = model.borrow();
        view::mount(app.app(), &model)
    });
    let effects = Rc::new(RefCell::new(Vec::new()));
    let callback_app = app.app().clone();
    let callback_model = Rc::clone(&model);
    let callback_ui = Rc::clone(&ui);
    let callback_effects = Rc::clone(&effects);
    app.app().on_key_capture(move |_cx, key| {
        let effect = callback_model.borrow_mut().handle_key(key);
        view::refresh(&callback_app, &callback_model.borrow(), &callback_ui);
        if let Some(effect) = effect {
            callback_effects.borrow_mut().push(effect);
        }
    });
    (app, model, effects)
}

fn fixture_records() -> Vec<plist_editor_core::store::Record> {
    let stamp = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .expect("system clock is after the epoch")
        .as_nanos();
    let root = std::env::temp_dir().join(format!(
        "plist-editor-tui-test-{}-{stamp}",
        std::process::id()
    ));
    let xdg = root.join("config");
    fs::create_dir_all(&root).expect("create test home");
    let store = Store::new(&root, Some(&xdg));
    for label in ["com.example.alpha", "com.example.beta"] {
        let mut config = Config::default();
        config.job.label = label.to_owned();
        config.job.program_arguments = vec!["/usr/bin/true".to_owned()];
        store.create(&config).expect("write fixture YAML");
    }
    let (records, warnings) = store.list();
    assert!(warnings.is_empty(), "fixture YAML should be valid");
    fs::remove_dir_all(root).expect("remove test home");
    records
}

fn fixture_with_tab_argument() -> Vec<plist_editor_core::store::Record> {
    let stamp = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .expect("system clock is after the epoch")
        .as_nanos();
    let root = std::env::temp_dir().join(format!(
        "plist-editor-tui-literal-test-{}-{stamp}",
        std::process::id()
    ));
    let xdg = root.join("config");
    fs::create_dir_all(&root).expect("create test home");
    let store = Store::new(&root, Some(&xdg));
    let mut config = Config::default();
    config.job.label = "com.example.literal".to_owned();
    config.job.program_arguments = vec!["/usr/bin/true".to_owned(), "tab\tvalue".to_owned()];
    store.create(&config).expect("write fixture YAML");
    let (records, warnings) = store.list();
    assert!(warnings.is_empty(), "fixture YAML should be valid");
    fs::remove_dir_all(root).expect("remove test home");
    records
}

#[test]
fn terminal_palette_keeps_accents_and_contrasting_focus() {
    let mut records = fixture_records();
    records[1].config.enabled = true;
    let (app, _, _) = test_app(records);
    let initial = app.render();
    let marker = initial
        .cells
        .iter()
        .find(|cell| cell.symbol == "›")
        .unwrap();
    assert_eq!(marker.fg, Color::CYAN);
    assert!(!marker.attributes.contains(Attributes::INVERSE));
    assert!(
        initial
            .cells
            .iter()
            .any(|cell| { cell.symbol == "●" && cell.fg == Color::GREEN })
    );
    app.press("tab");
    app.press("i");
    let frame = app.render();
    let caret = frame
        .cells
        .iter()
        .find(|cell| cell.attributes.contains(Attributes::UNDERLINE))
        .unwrap();
    assert_eq!(caret.symbol, " ");
    assert_eq!(caret.fg, Color::DEFAULT_FOREGROUND);
    assert!(!caret.attributes.contains(Attributes::INVERSE));
    let y = (0..frame.height)
        .find(|&y| frame.row(y).contains("› Label: "))
        .unwrap();
    assert!(!(0..frame.width).any(|x| {
        frame
            .cell(x, y)
            .unwrap()
            .attributes
            .contains(Attributes::INVERSE)
    }));
}

#[test]
fn moving_the_caret_keeps_argument_text_and_real_spaces_in_place() {
    let mut records = fixture_records();
    records[0]
        .config
        .job
        .program_arguments
        .push("Я  界Z".into());
    let (app, model, _) = test_app(records);
    {
        let mut model = model.borrow_mut();
        model.pane = Pane::Fields;
        model.selected_field = Some(FieldId::Argument(1));
    }
    app.press("i");
    let check = |column| {
        let frame = app.render();
        let y = (0..frame.height)
            .find(|&y| frame.row(y).contains("›   • Я  界Z"))
            .expect("the caret must not displace any text");
        let start = (0..frame.width)
            .find(|&x| frame.cell(x, y).unwrap().symbol == "Я")
            .unwrap();
        assert!(
            frame
                .cell(start + column, y)
                .unwrap()
                .attributes
                .contains(Attributes::UNDERLINE)
        );
    };
    check(6);
    app.press("home");
    check(0);
    for column in [1, 2, 3, 5, 6] {
        app.press("right");
        check(column);
    }
    app.press("left");
    app.type_text("!");
    app.press("esc");
    assert_eq!(model.borrow().draft.begin(&FieldId::Argument(1)), "Я  界!Z");
}

#[test]
fn command_heading_describes_the_executable_above_the_argument_values() {
    for (lang, heading) in [
        (Lang::En, "ProgramArguments (Executable, arguments…)"),
        (Lang::Ru, "ProgramArguments (Программа, аргументы…)"),
    ] {
        let mut records = fixture_records();
        records[0]
            .config
            .job
            .program_arguments
            .push("feedback".into());
        let (app, model, _) = test_app(records);
        model.borrow_mut().lang = lang;
        app.press("tab");
        let frame = app.render();
        let y = (0..frame.height)
            .find(|&y| frame.row(y).contains(heading))
            .expect("the array header identifies its executable");
        assert!(frame.row(y + 1).contains("    • /usr/bin/true"));
        assert!(frame.row(y + 2).contains("    • feedback"));
        app.press("/");
        app.type_text("/usr/bin/true");
        app.press("enter");
        assert_eq!(model.borrow().selected_field, Some(FieldId::Argument(0)));
    }
}

#[test]
fn preview_from_jobs_scrolls_and_does_not_survive_a_change_of_job() {
    let (app, model, effects) = test_app(fixture_records());
    app.press("p");
    assert!(matches!(effects.borrow().last(), Some(Effect::Preview(_))));
    let text = "текст\t<&>\r\u{1b}\n".repeat(60);
    model.borrow_mut().preview_finished(Ok(text));
    assert_eq!(model.borrow().pane, Pane::Fields);
    assert_eq!(
        model.borrow().panel_lines().unwrap()[2],
        "текст\\t<&>\\u{d}\\u{1b}"
    );
    app.press("pagedown");
    assert!(model.borrow().document_top > 0);
    app.press("h");
    app.press("down");
    assert_eq!(model.borrow().selected_job, Some(1));
    assert!(model.borrow().panel_lines().is_none());
}

#[test]
fn preview_protects_hidden_arguments_until_escape() {
    for key in ["d", "delete", "backspace"] {
        let mut records = fixture_records();
        records[0]
            .config
            .job
            .program_arguments
            .push("needle".into());
        let original = records[0].config.clone();
        let (app, model, effects) = test_app(records);
        app.press("l");
        app.press("/");
        app.type_text("needle");
        app.press("enter");
        assert_eq!(model.borrow().selected_field, Some(FieldId::Argument(1)));
        app.press("h");
        app.press("p");
        assert!(matches!(
            effects.borrow_mut().pop(),
            Some(Effect::Preview(_))
        ));
        model.borrow_mut().preview_finished(Ok("xml\n".repeat(60)));
        app.press("pagedown");
        let top = model.borrow().document_top;
        assert!(top > 0);
        app.press(key);
        app.press("i");
        app.press("enter");
        assert_eq!(model.borrow().draft.config().unwrap(), original, "{key}");
        assert!(!model.borrow().has_unsaved_changes());
        assert!(effects.borrow().is_empty());
        assert_eq!(model.borrow().document_top, top);
        assert!(model.borrow().panel_lines().is_some());

        app.press("esc");
        assert!(model.borrow().panel_lines().is_none());
        app.press(key);
        let edited = model.borrow().draft.config().unwrap();
        assert_eq!(edited.job.program_arguments, ["/usr/bin/true"], "{key}");
        assert!(model.borrow().has_unsaved_changes());
    }
}

#[test]
fn field_search_keeps_each_matching_argument_and_selects_by_index() {
    let mut records = fixture_records();
    records[0].config.job.program_arguments.extend([
        "needle one".into(),
        "other".into(),
        "needle two".into(),
        "needle two".into(),
    ]);
    let (app, model, _) = test_app(records);
    app.press("tab");
    app.press("/");
    app.type_text("NEEDLE");
    app.press("down");
    let lines = model.borrow().panel_lines().unwrap();
    assert_eq!(
        &lines[3..6],
        ["  •  needle one", "› •  needle two", "  •  needle two"]
    );
    app.press("enter");
    assert_eq!(model.borrow().selected_field, Some(FieldId::Argument(3)));
}

#[test]
fn returning_from_field_search_keeps_a_match_below_wrapped_arguments_in_view() {
    let mut records = fixture_records();
    records[0]
        .config
        .job
        .program_arguments
        .extend(["x".repeat(160), "needle".to_owned()]);
    let (app, model, _) = test_app(records);
    app.resize(84, 13);
    model.borrow_mut().resize(84, 13);
    app.press("tab");
    app.press("/");
    app.type_text("needle");
    assert!(app.text().contains("› •  needle"));
    app.press("enter");
    assert!(app.text().contains("›   • needle"));
    app.press("down");
    assert!(app.text().contains("›   + Add argument"));
}

#[test]
fn command_palette_filters_safe_app_commands() {
    let (app, model, _) = test_app(Vec::new());
    app.press("ctrl+p");
    app.type_text("apply");
    assert!(app.text().contains("Apply selected job"));
    let palette_lines = model
        .borrow()
        .panel_lines()
        .unwrap()
        .join(" ")
        .to_lowercase();
    assert!(!palette_lines.contains("shell"));
    assert!(!palette_lines.contains("ai"));
    assert_eq!(model.borrow().mode_label(), "COMMAND");
    app.press("esc");
    assert_eq!(model.borrow().mode_label(), "NORMAL");
}

#[test]
fn vim_insert_keeps_invalid_text_for_repair() {
    let (app, model, _) = test_app(Vec::new());
    app.press("n");
    app.type_text("invalid label");
    app.press("enter");
    let model = model.borrow();
    let row = model
        .field_rows()
        .into_iter()
        .find(|row| row.id == FieldId::Label)
        .expect("label row is present");
    assert!(row.invalid);
    assert_eq!(model.draft.begin(&FieldId::Label), "invalid label");
    assert!(model.problem.is_some());
}

#[test]
fn list_selection_and_delete_do_not_replace_a_new_draft() {
    let (app, model, effects) = test_app(fixture_records());
    assert_eq!(model.borrow().records.len(), 2);
    app.press("n");
    app.press("esc");
    app.press("tab");
    assert_eq!(model.borrow().pane, Pane::Jobs);
    app.press("down");
    assert_eq!(model.borrow().selected_job, Some(1));
    app.press("delete");
    app.press("y");

    assert!(model.borrow().draft_active);
    assert!(model.borrow().draft.origin.is_none());
    assert_eq!(model.borrow().selected_job, Some(1));
    assert!(matches!(
        effects.borrow().last(),
        Some(Effect::RunAction(Action::Delete(_)))
    ));
}

#[test]
fn selected_job_enable_key_emits_an_action_without_running_system_operations() {
    let (app, _, effects) = test_app(fixture_records());
    app.press("e");
    assert!(matches!(
        effects.borrow().last(),
        Some(Effect::RunAction(Action::SetEnabled(_, true)))
    ));
}

#[test]
fn argument_header_opens_add_row_and_enter_accepts_an_empty_item() {
    let (app, model, _) = test_app(fixture_records());
    {
        let mut model = model.borrow_mut();
        model.pane = Pane::Fields;
        model.selected_field = Some(FieldId::ProgramArguments);
    }
    app.press("enter");
    assert_eq!(model.borrow().selected_field, Some(FieldId::AddArgument));
    app.press("enter");
    assert_eq!(model.borrow().draft.begin(&FieldId::Argument(1)), "");
}

#[test]
fn tab_from_an_empty_add_row_does_not_create_an_argument() {
    let (app, model, _) = test_app(fixture_records());
    {
        let mut model = model.borrow_mut();
        model.pane = Pane::Fields;
        model.selected_field = Some(FieldId::ProgramArguments);
    }
    app.press("enter");
    app.press("tab");
    assert_eq!(
        model.borrow().draft.begin(&FieldId::Argument(0)),
        "/usr/bin/true"
    );
    assert_eq!(
        model.borrow().selected_field,
        Some(FieldId::WorkingDirectory)
    );
}

#[test]
fn changing_identity_requires_confirmation_before_emitting_move() {
    let (app, model, effects) = test_app(fixture_records());
    {
        let mut model = model.borrow_mut();
        model
            .draft
            .commit(&FieldId::Label, "com.example.renamed", true)
            .expect("valid replacement identity");
        model.pane = Pane::Fields;
    }
    app.press("ctrl+s");
    assert!(app.text().contains("CONFIRM"));
    assert!(effects.borrow().is_empty());
    app.press("y");
    assert!(matches!(
        effects.borrow().last(),
        Some(Effect::RunAction(Action::Move(_, _)))
    ));
}

#[test]
fn malformed_escaped_literal_stays_editable_until_repaired() {
    let (app, model, effects) = test_app(fixture_with_tab_argument());
    {
        let mut model = model.borrow_mut();
        model.pane = Pane::Fields;
        model.selected_field = Some(FieldId::Argument(1));
    }
    app.press("enter");
    app.press("backspace");
    app.press("enter");
    assert!(
        model
            .borrow()
            .field_rows()
            .iter()
            .any(|row| row.id == FieldId::Argument(1) && row.invalid)
    );
    assert!(effects.borrow().is_empty());

    app.press("i");
    app.type_text("\"");
    app.press("enter");
    assert!(
        !model
            .borrow()
            .field_rows()
            .iter()
            .any(|row| row.id == FieldId::Argument(1) && row.invalid)
    );
    assert_eq!(
        model.borrow().draft.begin(&FieldId::Argument(1)),
        "tab\tvalue"
    );
}

use std::rc::Rc;

use opentui::{
    App,
    layout::Edge,
    prelude::{
        Attributes, BorderStyle, Container, LayoutMode, ScrollBox, Span, Style, Text, View, Widget,
        WrapMode,
    },
};

use plist_editor_core::editor::Draft;

use crate::model::{FieldValue, Model, Pane, RightPanel};

pub(crate) struct Ui {
    header: Text,
    body: View,
    left_panel: View,
    right_panel: View,
    left_scroll: ScrollBox,
    right_scroll: Rc<ScrollBox>,
    status: Text,
    footer: Text,
}

pub(crate) fn mount(app: &App, model: &Model) -> Ui {
    let lang = model.lang;
    let theme = app.theme();
    let header = Text::new(app, "").fg(theme.accent).bold().truncate(true);

    let left_scroll = ScrollBox::new(app)
        .grow(1.0)
        .axes(false, true)
        .scrollbars(true)
        .content_gap(0);
    left_scroll.content_view().layout_mode(LayoutMode::List);
    let right_scroll = ScrollBox::new(app)
        .grow(1.0)
        .axes(false, true)
        .scrollbars(true)
        .content_gap(0);
    right_scroll.content_view().layout_mode(LayoutMode::List);

    let left_panel = View::new(app)
        .border(BorderStyle::Rounded)
        .title(lang.text(" Files ", " Файлы "))
        .shrink(0.0)
        .child(&left_scroll);
    let right_panel = View::new(app)
        .border(BorderStyle::Rounded)
        .title(lang.text(" Job details ", " Параметры задания "))
        .basis(0)
        .min_width(0)
        .grow(1.0)
        .child(&right_scroll);

    let body = View::new(app)
        .row()
        .gap(1)
        .grow(1.0)
        .child(&left_panel)
        .child(&right_panel);

    let status = Text::new(app, "").truncate(true);
    let footer = Text::new(app, "").fg(theme.muted).truncate(true);
    app.root()
        .column()
        .gap(0)
        .padding_x(1)
        .padding_y(0)
        .add(&header)
        .add(&body)
        .add(&status)
        .add(&footer);

    let ui = Ui {
        header,
        body,
        left_panel,
        right_panel,
        left_scroll,
        right_scroll: Rc::new(right_scroll),
        status,
        footer,
    };
    refresh(app, model, &ui);
    ui
}

pub(crate) fn refresh(app: &App, model: &Model, ui: &Ui) {
    let theme = app.theme();
    let small = !model.supported_size();
    ui.header.visible(!small);
    ui.body.visible(!small);
    ui.left_panel.visible(!small);
    ui.right_panel.visible(!small);
    ui.footer.visible(!small);
    ui.header.set_text(format!(
        "{}  {}  /  {}",
        model.lang.text("Plists", "Задания"),
        model.mode_label(),
        if model.pane == Pane::Jobs {
            model.lang.text("Files", "Файлы")
        } else {
            model.lang.text("Fields", "Параметры")
        },
    ));

    let (left_color, right_color) = if model.pane == Pane::Jobs {
        (theme.accent, theme.border)
    } else {
        (theme.border, theme.accent)
    };
    ui.left_panel
        .width((u32::from(model.screen_size.0) * 3 / 10).clamp(16, 42))
        .border_color(left_color)
        .title_color(left_color);
    ui.right_panel
        .border_color(right_color)
        .title_color(right_color);
    ui.left_panel.title(model.lang.text(" Files ", " Файлы "));
    ui.right_panel.title(match &model.right_panel {
        RightPanel::Fields => model.lang.text(" Job details ", " Параметры задания "),
        RightPanel::Preview(_) | RightPanel::LoadingPreview => {
            model.lang.text(" Plist preview ", "Предпросмотр plist ")
        }
        RightPanel::Error(_) => model.lang.text(" Error details ", " Подробности ошибки "),
    });

    ui.left_scroll.clear();
    for (index, line) in model.left_lines().into_iter().enumerate() {
        let selected = model.selected_job == Some(index);
        let line = Text::new(app, line).wrap(WrapMode::None).truncate(true);
        if selected && model.pane == Pane::Jobs {
            line.fg(theme.accent).bold();
        } else if model
            .records
            .get(index)
            .is_some_and(|job| job.config.enabled)
        {
            line.fg(theme.success);
        }
        ui.left_scroll.add(&line);
    }
    ui.left_scroll.scroll_to(0.0, model.file_top as f64);

    ui.right_scroll.clear();
    if let Some(lines) = model.panel_lines() {
        for line in lines {
            let selected = line.starts_with('›') && matches!(model.right_panel, RightPanel::Fields);
            let text = Text::new(app, line);
            if selected {
                text.fg(theme.accent).bold();
            }
            ui.right_scroll.add(&text);
        }
        ui.right_scroll.scroll_to(0.0, model.right_offset() as f64);
    } else {
        let mut index = 0;
        let mut add = |text: Text, active: bool| {
            let anchor = index == model.field_top;
            let follow = active
                && (model.field_top..model.field_top + model.visible_rows()).contains(&index);
            if anchor || follow {
                // The previous frame may be a short search overlay. Scroll using the
                // new form's measured positions, including wrapped values above it.
                let scroll = Rc::downgrade(&ui.right_scroll);
                text.on_resize(move |_, rect| {
                    let Some(scroll) = scroll.upgrade() else {
                        return;
                    };
                    let top = f64::from(rect.top);
                    let current = if anchor {
                        top
                    } else {
                        scroll.scroll_position().1
                    };
                    let target = if follow {
                        current
                            .max(f64::from(rect.top + rect.height - scroll.rect().height))
                            .min(top)
                    } else {
                        current
                    };
                    scroll.scroll_to(0.0, target);
                });
            }
            ui.right_scroll.add(&text);
            index += 1;
        };
        for (position, row) in model.field_rows().into_iter().enumerate() {
            if let Some(heading) = model.section_heading(&row.id) {
                let divider = Text::new(app, format!("── {heading} ──"))
                    .margin_edge(Edge::Top, i32::from(position != 0))
                    .fg(theme.accent)
                    .bold()
                    .truncate(true);
                add(divider, false);
            }
            let active =
                model.pane == Pane::Fields && model.selected_field.as_ref() == Some(&row.id);
            let label_style = if row.invalid {
                Style::new().fg(theme.error).bold()
            } else if active {
                Style::new().fg(theme.accent).bold()
            } else {
                Style::new()
            };
            let marker = if active { "› " } else { "  " };
            let indent = if Draft::is_collection_entry(&row.id) || Draft::is_add(&row.id) {
                "  "
            } else {
                ""
            };
            let invalid = if row.invalid { "! " } else { "" };
            let value = model.field_value(&row);
            let separator = match &value {
                FieldValue::Plain(text) if text.is_empty() => "",
                _ if row.title == "•" => " ",
                _ => ": ",
            };
            let label = Span::styled(
                format!("{marker}{indent}{invalid}{}{separator}", row.title),
                label_style,
            );
            let text = match value {
                FieldValue::Plain(value) => Text::new(app, [label, Span::raw(value)]),
                FieldValue::Editing { before, after } => {
                    let (cell, rest) = match after.chars().next() {
                        Some(ch) => after.split_at(ch.len_utf8()),
                        None => (" ", ""),
                    };
                    Text::new(
                        app,
                        [
                            label,
                            Span::raw(before),
                            Span::styled(cell, Style::new().underline()),
                            Span::raw(rest),
                        ],
                    )
                }
            };
            add(text, active);
        }
    }

    let (fg, attributes) = if model.problem.is_some() {
        (theme.error, Attributes::BOLD)
    } else if small || !model.warnings.is_empty() {
        (theme.warning, Attributes::NONE)
    } else {
        (theme.foreground, Attributes::NONE)
    };
    ui.status
        .set_text(model.status_line())
        .fg(fg)
        .attributes(attributes);
    ui.footer.set_text(model.footer_line());
}

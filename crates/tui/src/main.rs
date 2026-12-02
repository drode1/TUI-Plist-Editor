mod model;
#[cfg(test)]
mod tests;
mod view;

use std::{cell::RefCell, rc::Rc};

use anyhow::Result;
use opentui::{App, AppOptions, prelude::Theme};
use plist_editor_core::{Action, Workspace, cli};

use crate::{
    model::{Effect, Model},
    view::Ui,
};

fn main() -> Result<()> {
    let Some(lang) = cli()? else {
        return Ok(());
    };
    let workspace = Workspace::open()?;
    let app = App::new(
        AppOptions::default()
            .with_theme(Theme::terminal())
            .with_title(lang.text("Plist job manager", "Менеджер заданий plist")),
    )?;
    let model = Rc::new(RefCell::new(Model::new(
        lang,
        workspace.records.clone(),
        workspace.warnings.clone(),
        app.size(),
    )));
    let ui = Rc::new({
        let model = model.borrow();
        view::mount(&app, &model)
    });
    let workspace = Rc::new(RefCell::new(workspace));

    let key_app = app.clone();
    let key_model = Rc::clone(&model);
    let key_ui = Rc::clone(&ui);
    let key_workspace = Rc::clone(&workspace);
    app.on_key_capture(move |_cx, key| {
        let effect = key_model.borrow_mut().handle_key(key);
        view::refresh(&key_app, &key_model.borrow(), &key_ui);
        if let Some(effect) = effect {
            dispatch_effect(
                effect,
                key_app.clone(),
                Rc::clone(&key_model),
                Rc::clone(&key_ui),
                Rc::clone(&key_workspace),
            );
        }
    });

    let paste_app = app.clone();
    let paste_model = Rc::clone(&model);
    let paste_ui = Rc::clone(&ui);
    app.on_paste(move |_cx, text| {
        paste_model.borrow_mut().handle_paste(text);
        view::refresh(&paste_app, &paste_model.borrow(), &paste_ui);
    });

    let resize_app = app.clone();
    let resize_model = Rc::clone(&model);
    let resize_ui = Rc::clone(&ui);
    app.on_resize(move |_cx, width, height| {
        resize_model.borrow_mut().resize(width, height);
        view::refresh(&resize_app, &resize_model.borrow(), &resize_ui);
    });

    app.run()?;
    Ok(())
}

fn dispatch_effect(
    effect: Effect,
    app: App,
    model: Rc<RefCell<Model>>,
    ui: Rc<Ui>,
    workspace: Rc<RefCell<Workspace>>,
) {
    match effect {
        Effect::Quit => app.quit(),
        Effect::Reload => {
            let (records, warnings) = {
                let mut workspace = workspace.borrow_mut();
                workspace.reload();
                (workspace.records.clone(), workspace.warnings.clone())
            };
            model.borrow_mut().reload_completed(records, warnings);
            view::refresh(&app, &model.borrow(), &ui);
        }
        Effect::Preview(config) => {
            let result = workspace
                .borrow()
                .preview(&config)
                .map_err(|error| error.to_string());
            model.borrow_mut().preview_finished(result);
            view::refresh(&app, &model.borrow(), &ui);
        }
        Effect::RunAction(action) => run_action_effect(action, app, model, ui, workspace),
    }
}

fn run_action_effect(
    action: Action,
    app: App,
    model: Rc<RefCell<Model>>,
    ui: Rc<Ui>,
    workspace: Rc<RefCell<Workspace>>,
) {
    model.borrow_mut().begin_action();
    view::refresh(&app, &model.borrow(), &ui);

    let privileged = action.privileged();
    let finish = move |app: &App| {
        let result = {
            let mut workspace = workspace.borrow_mut();
            workspace
                .run_action(&action)
                .map_err(|error| error.to_string())
        };
        let (records, warnings) = {
            let workspace = workspace.borrow();
            (workspace.records.clone(), workspace.warnings.clone())
        };
        model
            .borrow_mut()
            .action_finished(&action, result, records, warnings);
        view::refresh(app, &model.borrow(), &ui);
    };
    if privileged {
        let callback_app = app.clone();
        app.release_terminal(move |_cx| finish(&callback_app));
    } else {
        finish(&app);
    }
}

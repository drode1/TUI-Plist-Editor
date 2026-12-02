mod auth;
mod cli;
pub mod editor;
pub mod job;
pub mod launchd;
pub mod store;

use anyhow::{Context, Result, ensure};
pub use cli::{Lang, cli};
use job::{Config, Scope};
use launchd::Manager;
use std::path::Path;
use store::{Record, Store};

#[derive(Debug, Clone)]
pub enum Action {
    Create(Config),
    Save(Record, Config),
    Move(Record, Config),
    Delete(Record),
    SetEnabled(Record, bool),
}

impl Action {
    /// The identity being retired matters, not the scope selected for a new YAML.
    fn installation(&self) -> Option<&Config> {
        match self {
            Self::Create(_) | Self::Save(_, _) => None,
            Self::Move(old, _) | Self::Delete(old) | Self::SetEnabled(old, _) => Some(&old.config),
        }
    }
    pub fn privileged(&self) -> bool {
        self.installation()
            .is_some_and(|cfg| cfg.scope != Scope::UserAgent)
    }

    /// Operator-facing paths, including the scope change when the label stays the same.
    pub fn installation_paths(&self) -> String {
        let path = |cfg: &Config| {
            let dir = match cfg.scope {
                Scope::UserAgent => "~/Library/LaunchAgents",
                Scope::GlobalAgent => "/Library/LaunchAgents",
                Scope::Daemon => "/Library/LaunchDaemons",
            };
            format!("{dir}/{}.plist", cfg.job.label)
        };
        match self {
            Self::Move(old, new) => format!("{}\n→ {}", path(&old.config), path(new)),
            Self::Delete(old) | Self::SetEnabled(old, _) => path(&old.config),
            Self::Create(cfg) | Self::Save(_, cfg) => path(cfg),
        }
    }
}

pub struct Workspace {
    store: Store,
    manager: Manager,
    system_access: bool,
    pub records: Vec<Record>,
    pub warnings: Vec<String>,
}

impl Workspace {
    pub fn open() -> Result<Self> {
        ensure!(
            cfg!(all(target_os = "macos", target_arch = "aarch64")),
            "Plist Editor requires an Apple Silicon Mac."
        );
        // getuid/geteuid take no pointers and have no error return on macOS/Linux.
        let (uid, effective) = unsafe { (libc::getuid(), libc::geteuid()) };
        ensure!(
            uid != 0 && uid == effective,
            "Start Plist Editor as your user, without sudo."
        );
        let home = std::env::home_dir()
            .filter(|path| path.is_absolute())
            .context("Home directory is not absolute")?;
        Ok(Self::load(
            &home,
            std::env::var_os("XDG_CONFIG_HOME")
                .as_deref()
                .map(Path::new),
            uid,
            true,
        ))
    }
    fn load(home: &Path, xdg: Option<&Path>, uid: u32, system_access: bool) -> Self {
        let store = Store::new(home, xdg);
        let (records, warnings) = store.list();
        Self {
            store,
            manager: Manager::new(home, uid),
            system_access,
            records,
            warnings,
        }
    }
    pub fn reload(&mut self) {
        (self.records, self.warnings) = self.store.list();
    }
    pub fn preview(&self, cfg: &Config) -> Result<String> {
        self.manager.preview(cfg)
    }
    pub fn run_action(&mut self, action: &Action) -> Result<()> {
        if let Some(cfg) = action.installation() {
            ensure!(
                self.system_access,
                "System operations are disabled in this workspace"
            );
            cfg.validate_identity()?;
        }
        let mut system_changed = false;
        let mut apply = |cfg: &Config, enable| -> Result<()> {
            if cfg.scope != Scope::UserAgent {
                auth::authenticate()?;
            }
            self.manager.apply(cfg, enable)?;
            system_changed = true;
            Ok(())
        };
        let update = match action {
            Action::Create(cfg) => self.store.create(cfg),
            Action::Save(old, cfg) => self.store.save(old, cfg),
            Action::Move(old, cfg) => self.store.move_job(old, cfg, |cfg| apply(cfg, false)),
            Action::Delete(old) => self.store.delete(old, |cfg| apply(cfg, false)),
            Action::SetEnabled(old, on) => self.store.set_enabled(old, *on, |cfg| apply(cfg, *on)),
        };
        if system_changed {
            update.context(
                "launchd changed, but the YAML update did not finish. Reload before retrying.",
            )?;
        } else {
            update?;
        }
        self.reload();
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn saves_and_previews_without_installing_and_rejects_stale_edits() -> Result<()> {
        let temp = tempfile::tempdir()?;
        let mut workspace = Workspace::load(temp.path(), None, 501, false);
        let mut cfg = Config::default();
        cfg.job.label = "org.example.backup".into();
        cfg.job.program_arguments = vec!["/usr/bin/true".into(), "a b".into()];
        workspace.run_action(&Action::Create(cfg.clone()))?;
        let record = workspace
            .records
            .first()
            .context("saved job missing")?
            .clone();
        assert_eq!(record.config, cfg);
        let target = workspace.manager.target(&cfg)?;
        assert!(workspace.preview(&cfg)?.contains("<string>a b</string>"));
        assert!(!target.exists());
        cfg.job.display_name = "Backup".into();
        workspace.run_action(&Action::Save(record.clone(), cfg.clone()))?;
        let mut stale_edit = cfg.clone();
        stale_edit.job.display_name = "Stale edit".into();
        assert!(
            workspace
                .run_action(&Action::Save(record, stale_edit))
                .is_err()
        );
        workspace.reload();
        assert_eq!(workspace.records[0].config, cfg);
        assert!(!target.exists());
        Ok(())
    }

    #[test]
    fn yaml_only_workspace_rejects_system_actions_before_authentication() -> Result<()> {
        let temp = tempfile::tempdir()?;
        let mut workspace = Workspace::load(temp.path(), None, 501, false);
        let mut cfg = Config {
            scope: Scope::Daemon,
            ..Config::default()
        };
        cfg.job.label = "org.example.daemon".into();
        cfg.job.program_arguments = vec!["/usr/bin/true".into()];
        workspace.run_action(&Action::Create(cfg.clone()))?;
        let record = workspace.records[0].clone();
        let error = workspace
            .run_action(&Action::SetEnabled(record, true))
            .unwrap_err();
        assert_eq!(
            error.to_string(),
            "System operations are disabled in this workspace"
        );
        workspace.reload();
        assert_eq!(workspace.records[0].config, cfg);
        Ok(())
    }
}

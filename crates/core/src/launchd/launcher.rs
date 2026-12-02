use std::{
    fs,
    io::Read,
    os::unix::fs::{DirBuilderExt, MetadataExt, PermissionsExt},
    path::{Path, PathBuf},
};

use anyhow::{Context, Result, bail};
use sha2::{Digest, Sha256};

use crate::job::{Config, Scope};

use super::{Manager, Stage, commands::Budget, security};

pub(super) struct LauncherSpec {
    pub(super) dir: PathBuf,
    pub(super) path: Option<PathBuf>,
    script: String,
}

impl Manager {
    pub(super) fn launcher_spec(&self, config: &Config, target: &Path) -> LauncherSpec {
        let digest = Sha256::digest(config.job.label.as_bytes());
        let directory = format!(".tui-plist-editor-{}-{:x}", self.uid, digest);
        let dir = target
            .parent()
            .expect("target always has a parent")
            .join(directory);
        let path = if config.job.display_name.is_empty() {
            None
        } else {
            Some(dir.join(&config.job.display_name))
        };
        LauncherSpec {
            dir,
            path,
            script: format!(
                "#!/bin/sh\n# tui-plist-editor:{}:{}:{}\nexec \"$@\"\n",
                self.uid, config.scope, config.job.label
            ),
        }
    }

    fn launcher_directory(&self, scope: Scope, path: &Path, budget: &Budget) -> Result<bool> {
        let metadata = match fs::symlink_metadata(path) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(false),
            Err(error) => {
                return Err(security::filesystem_error(
                    "checking launcher directory",
                    path,
                    error,
                ));
            }
        };
        if scope != Scope::UserAgent {
            self.path_guard
                .check(path, security::PathKind::Directory, false, budget)?;
            return Ok(true);
        }
        if !metadata.file_type().is_dir()
            || metadata.uid() != self.uid
            || metadata.permissions().mode() & 0o022 != 0
        {
            bail!("unsafe launcher directory: {:?}", security::safe_path(path));
        }
        Ok(true)
    }

    pub(super) fn install_launcher(
        &self,
        scope: Scope,
        spec: &LauncherSpec,
        stage: &Stage,
        budget: &Budget,
    ) -> Result<()> {
        let budget = *budget;
        let mut present = self.launcher_directory(scope, &spec.dir, &budget)?;
        if !present {
            if scope == Scope::UserAgent {
                self.user_directories(true)?;
                match fs::DirBuilder::new().mode(0o700).create(&spec.dir) {
                    Ok(()) => {}
                    Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => {}
                    Err(error) => {
                        return Err(security::filesystem_error(
                            "creating launcher directory",
                            &spec.dir,
                            error,
                        ));
                    }
                }
            } else {
                self.system_command(
                    scope,
                    false,
                    Path::new("/bin/mkdir"),
                    &["-m".into(), "0755".into(), spec.dir.as_os_str().to_owned()],
                    &budget,
                )
                .with_context(|| {
                    format!(
                        "creating launcher directory {:?}",
                        security::safe_path(&spec.dir)
                    )
                })?;
            }
            present = self.launcher_directory(scope, &spec.dir, &budget)?;
            if !present {
                bail!(
                    "launcher directory was not created: {:?}",
                    security::safe_path(&spec.dir)
                );
            }
        }

        let path = spec
            .path
            .as_ref()
            .expect("install_launcher requires a named launcher");
        let (metadata, owned) = self.inspect_launcher(scope, path, &spec.script, &budget)?;
        if owned {
            return Ok(());
        }
        if metadata.is_some() {
            bail!(
                "launcher path is occupied by a file not managed by the editor: {:?}",
                security::safe_path(path)
            );
        }

        let launcher_stage = stage._directory.path().join("launcher");
        let mut file = security::create_file(&launcher_stage, 0o600)?;
        use std::io::Write;
        file.write_all(spec.script.as_bytes()).with_context(|| {
            format!(
                "writing temporary launcher {:?}",
                security::safe_path(&launcher_stage)
            )
        })?;
        file.flush()?;
        self.install(
            scope,
            path,
            &launcher_stage,
            spec.script.as_bytes(),
            None,
            true,
            &budget,
        )?;
        let (_, owned) = self.inspect_launcher(scope, path, &spec.script, &budget)?;
        if !owned {
            bail!(
                "launcher installation could not be verified: {:?}",
                security::safe_path(path)
            );
        }
        Ok(())
    }

    fn inspect_launcher(
        &self,
        scope: Scope,
        path: &Path,
        expected_script: &str,
        budget: &Budget,
    ) -> Result<(Option<fs::Metadata>, bool)> {
        let metadata = match fs::symlink_metadata(path) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok((None, false)),
            Err(error) => return Err(security::filesystem_error("checking launcher", path, error)),
        };
        let mode = if scope == Scope::UserAgent {
            0o700
        } else {
            0o755
        };
        if !metadata.file_type().is_file()
            || metadata.permissions().mode() & 0o7777 != mode
            || metadata.len() != expected_script.len() as u64
        {
            return Ok((Some(metadata), false));
        }
        if scope == Scope::UserAgent && metadata.uid() != self.uid {
            return Ok((Some(metadata), false));
        }
        let snapshot = security::Snapshot::from_metadata(&metadata);
        let file = security::open_no_follow(path)?;
        let opened = file
            .metadata()
            .with_context(|| format!("checking open launcher {:?}", security::safe_path(path)))?;
        if !snapshot.same_file(&security::Snapshot::from_metadata(&opened)) {
            bail!(
                "launcher changed during verification: {:?}",
                security::safe_path(path)
            );
        }
        let mut data = Vec::with_capacity(expected_script.len());
        file.take(expected_script.len() as u64 + 1)
            .read_to_end(&mut data)
            .with_context(|| format!("reading launcher {:?}", security::safe_path(path)))?;
        if data != expected_script.as_bytes() {
            return Ok((Some(metadata), false));
        }
        if scope != Scope::UserAgent {
            self.path_guard
                .check(path, security::PathKind::Executable, false, budget)?;
        }
        Ok((Some(metadata), true))
    }

    pub(super) fn prune_launchers(
        &self,
        scope: Scope,
        spec: &LauncherSpec,
        keep: Option<&Path>,
        budget: &Budget,
    ) -> Result<()> {
        if !self.launcher_directory(scope, &spec.dir, budget)? {
            return Ok(());
        }
        let kept = match keep {
            Some(path) => Some(fs::symlink_metadata(path).with_context(|| {
                format!("checking active launcher {:?}", security::safe_path(path))
            })?),
            None => None,
        };
        let entries = fs::read_dir(&spec.dir)
            .with_context(|| format!("listing launchers {:?}", security::safe_path(&spec.dir)))?;
        let mut remaining = 0usize;
        for entry in entries {
            let entry = entry.with_context(|| {
                format!("listing launchers {:?}", security::safe_path(&spec.dir))
            })?;
            let path = entry.path();
            if keep == Some(path.as_path()) {
                remaining += 1;
                continue;
            }
            let (metadata, owned) = self.inspect_launcher(scope, &path, &spec.script, budget)?;
            if !owned {
                remaining += 1;
                continue;
            }
            if kept.as_ref().is_some_and(|active| {
                active.dev()
                    == metadata
                        .as_ref()
                        .expect("owned launcher has metadata")
                        .dev()
                    && active.ino()
                        == metadata
                            .as_ref()
                            .expect("owned launcher has metadata")
                            .ino()
            }) {
                remaining += 1;
                continue;
            }
            let metadata = metadata.expect("owned launcher has metadata");
            self.unchanged(&path, Some(security::Snapshot::from_metadata(&metadata)))?;
            self.remove(scope, &path, budget)?;
        }
        if keep.is_none() && remaining == 0 {
            if scope == Scope::UserAgent {
                fs::remove_dir(&spec.dir).with_context(|| {
                    format!(
                        "removing launcher directory {:?}",
                        security::safe_path(&spec.dir)
                    )
                })?;
            } else {
                self.system_command(
                    scope,
                    false,
                    Path::new("/bin/rmdir"),
                    &[spec.dir.as_os_str().to_owned()],
                    budget,
                )
                .with_context(|| {
                    format!(
                        "removing launcher directory {:?}",
                        security::safe_path(&spec.dir)
                    )
                })?;
            }
        }
        Ok(())
    }
}

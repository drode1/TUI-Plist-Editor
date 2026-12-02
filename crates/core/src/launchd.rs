use std::{
    fs,
    io::{Read, Write},
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

use anyhow::{Context, Result, bail};
use tempfile::{Builder, NamedTempFile, TempDir};

use crate::job::{self, Config, Scope};

#[path = "launchd/commands.rs"]
mod commands;
#[path = "launchd/launcher.rs"]
mod launcher;
#[path = "launchd/security.rs"]
mod security;

#[cfg(test)]
#[path = "launchd/tests.rs"]
mod tests;

const MAX_PLIST_SIZE: u64 = 8 * 1024 * 1024;
const COMMAND_TIMEOUT: Duration = Duration::from_secs(30);
const APPLY_TIMEOUT: Duration = Duration::from_secs(90);
const ROLLBACK_TIMEOUT: Duration = Duration::from_secs(15);

/// Applies validated job configurations to launchd without invoking a shell.
pub struct Manager {
    home: PathBuf,
    uid: u32,
    global_agents: PathBuf,
    daemons: PathBuf,
    staging_dir: PathBuf,
    runner: Arc<dyn commands::CommandRunner>,
    path_guard: Arc<dyn security::PathGuard>,
    mutation_lock: Mutex<()>,
}

struct Stage {
    _directory: TempDir,
    plist: PathBuf,
}

struct InstalledPlist {
    snapshot: security::Snapshot,
    data: Vec<u8>,
}

impl Manager {
    pub fn new(home: &Path, uid: u32) -> Self {
        Self {
            home: home.to_path_buf(),
            uid,
            global_agents: PathBuf::from("/Library/LaunchAgents"),
            daemons: PathBuf::from("/Library/LaunchDaemons"),
            staging_dir: PathBuf::from("/private/tmp"),
            runner: Arc::new(commands::SystemRunner),
            path_guard: Arc::new(security::SystemPathGuard),
            mutation_lock: Mutex::new(()),
        }
    }

    pub fn target(&self, config: &Config) -> Result<PathBuf> {
        config.validate_identity()?;
        let directory = match config.scope {
            Scope::UserAgent => {
                if !security::canonical_absolute(&self.home)
                    || self
                        .home
                        .to_string_lossy()
                        .chars()
                        .any(|ch| matches!(ch, '\r' | '\n'))
                {
                    bail!(
                        "invalid home directory path: {:?}",
                        security::safe_path(&self.home)
                    );
                }
                if self.uid == u32::MAX {
                    bail!("invalid UID: {}", self.uid);
                }
                self.home.join("Library/LaunchAgents")
            }
            Scope::GlobalAgent => self.global_agents.clone(),
            Scope::Daemon => self.daemons.clone(),
        };
        Ok(directory.join(format!("{}.plist", config.job.label)))
    }

    /// Renders the exact plist that `apply` would install, without touching disk.
    pub fn preview(&self, config: &Config) -> Result<String> {
        let target = self.target(config)?;
        let entrypoint = self.launcher_spec(config, &target).path;
        job::plist(config, self.uid, entrypoint.as_deref())
    }

    pub fn apply(&self, config: &Config, enable: bool) -> Result<()> {
        if !cfg!(target_os = "macos") {
            bail!("launchd operations are only available on macOS");
        }
        let _guard = self
            .mutation_lock
            .lock()
            .map_err(|_| anyhow::anyhow!("launchd operation lock was poisoned"))?;
        self.apply_inner(config, enable)
    }

    fn apply_inner(&self, config: &Config, enable: bool) -> Result<()> {
        let target = self.target(config)?;
        let launcher = self.launcher_spec(config, &target);
        let budget = commands::Budget::until(Instant::now() + APPLY_TIMEOUT);
        let data = if enable {
            let data = job::plist(config, self.uid, launcher.path.as_deref())?;
            if data.len() as u64 > MAX_PLIST_SIZE {
                bail!("generated plist exceeds 8 MiB");
            }
            match config.scope {
                Scope::Daemon => self.check_daemon(config, &budget)?,
                Scope::GlobalAgent => {
                    self.check_program(&config.job.program_arguments[0], &budget)?
                }
                Scope::UserAgent => {}
            }
            Some(data)
        } else {
            None
        };

        self.check_destination(config.scope, &target, &budget)?;
        let current = self.inspect(config, &target)?;
        let domains = self.domains(config.scope, &budget)?;
        for domain in &domains {
            self.loaded(config, domain, &target, current.is_some(), &budget)?;
        }

        let stage = match data.as_deref() {
            Some(data) => Some(self.stage(data.as_bytes(), &budget)?),
            None => None,
        };
        if let Some(stage) = &stage {
            if launcher.path.is_some() {
                self.install_launcher(config.scope, &launcher, stage, &budget)?;
            }
        }

        let before = current.as_ref().map(|installed| installed.snapshot);
        if before.is_some() {
            for (index, domain) in domains.iter().enumerate() {
                self.unchanged(&target, before)?;
                self.bootout(config, domain, &target, &budget)
                    .with_context(|| {
                        format!(
                            "processed {} of {} domains, plist was not changed",
                            index,
                            domains.len()
                        )
                    })?;
            }
        }
        self.unchanged(&target, before)
            .context("plist was not changed by the application after processing domains")?;

        if !enable {
            if current.is_some() {
                self.remove(config.scope, &target, &budget)
                    .context("job was unloaded, but plist removal was not confirmed")?;
            }
            return self.prune_launchers(config.scope, &launcher, None, &budget);
        }

        let data = data.expect("enabled apply has generated plist data");
        let stage = stage.as_ref().expect("enabled apply has a staged plist");
        if current
            .as_ref()
            .is_none_or(|installed| installed.data != data.as_bytes())
        {
            if let Err(error) = self.install(
                config.scope,
                &target,
                &stage.plist,
                data.as_bytes(),
                before,
                false,
                &budget,
            ) {
                if current.is_none() {
                    return self.fresh_failure(config, &target, &domains, data.as_bytes(), error);
                }
                return Err(error).context(
                    "job was unloaded from checked domains, but plist replacement was not confirmed",
                );
            }
        }

        for (index, domain) in domains.iter().enumerate() {
            if let Err(error) = self.bootstrap(config.scope, domain, &target, &budget) {
                if current.is_none() {
                    return self.fresh_failure(config, &target, &domains, data.as_bytes(), error);
                }
                return Err(error).with_context(|| {
                    format!(
                        "new plist is installed and may load automatically. Processed {} of {} domains",
                        index,
                        domains.len()
                    )
                });
            }
        }
        self.prune_launchers(config.scope, &launcher, launcher.path.as_deref(), &budget)
    }

    fn check_destination(
        &self,
        scope: Scope,
        target: &Path,
        budget: &commands::Budget,
    ) -> Result<()> {
        if scope == Scope::UserAgent {
            self.user_directories(false)
        } else {
            self.path_guard
                .check(target, security::PathKind::Regular, true, budget)
        }
    }

    fn check_program(&self, path: &str, budget: &commands::Budget) -> Result<()> {
        self.path_guard
            .check(
                Path::new(path),
                security::PathKind::Executable,
                false,
                budget,
            )
            .context("ProgramArguments[0]")
    }

    fn check_daemon(&self, config: &Config, budget: &commands::Budget) -> Result<()> {
        let job = &config.job;
        self.check_program(&job.program_arguments[0], budget)?;
        if !job.working_directory.is_empty() {
            self.path_guard
                .check(
                    Path::new(&job.working_directory),
                    security::PathKind::Directory,
                    false,
                    budget,
                )
                .context("WorkingDirectory")?;
        }
        for (name, path) in [
            ("StandardOutPath", job.standard_out_path.as_str()),
            ("StandardErrorPath", job.standard_error_path.as_str()),
        ] {
            if !path.is_empty() {
                self.path_guard
                    .check(
                        Path::new(path),
                        security::PathKind::OutputFile,
                        true,
                        budget,
                    )
                    .with_context(|| name.to_owned())?;
            }
        }
        for (name, paths) in [
            ("WatchPaths", job.watch_paths.as_slice()),
            ("QueueDirectories", job.queue_directories.as_slice()),
        ] {
            for (index, path) in paths.iter().enumerate() {
                self.path_guard
                    .check(
                        Path::new(path),
                        security::PathKind::FileOrDirectory,
                        true,
                        budget,
                    )
                    .with_context(|| format!("{name}[{index}]"))?;
            }
        }
        if let Some(keep_alive) = &job.keep_alive {
            if let Some(path_state) = keep_alive
                .get("Conditions")
                .or_else(|| keep_alive.get("conditions"))
                .and_then(|conditions| {
                    conditions
                        .get("PathState")
                        .or_else(|| conditions.get("path_state"))
                })
                .and_then(serde_json::Value::as_object)
            {
                for path in path_state.keys() {
                    self.path_guard
                        .check(
                            Path::new(path),
                            security::PathKind::FileOrDirectory,
                            true,
                            budget,
                        )
                        .with_context(|| format!("KeepAlive.PathState[{path:?}]"))?;
                }
            }
        }
        Ok(())
    }

    fn inspect(&self, config: &Config, target: &Path) -> Result<Option<InstalledPlist>> {
        let metadata = match fs::symlink_metadata(target) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(error) => return Err(security::filesystem_error("checking plist", target, error)),
        };
        let snapshot = security::Snapshot::from_metadata(&metadata);
        if !metadata.file_type().is_file() || metadata.permissions().mode() & 0o022 != 0 {
            bail!(
                "cannot change plist with unsafe type or permissions: {:?}",
                security::safe_path(target)
            );
        }
        if config.scope == Scope::UserAgent && snapshot.uid != self.uid {
            bail!(
                "plist belongs to another user: {:?}",
                security::safe_path(target)
            );
        }
        if metadata.len() > MAX_PLIST_SIZE {
            bail!(
                "plist is too large for ownership verification: {:?}",
                security::safe_path(target)
            );
        }
        let file = security::open_no_follow(target)?;
        let opened = file
            .metadata()
            .with_context(|| format!("checking open plist {:?}", security::safe_path(target)))?;
        if !snapshot.same_file(&security::Snapshot::from_metadata(&opened)) {
            bail!(
                "plist changed during verification: {:?}",
                security::safe_path(target)
            );
        }
        let mut data = Vec::with_capacity(metadata.len() as usize);
        file.take(MAX_PLIST_SIZE + 1)
            .read_to_end(&mut data)
            .with_context(|| format!("reading plist {:?}", security::safe_path(target)))?;
        if data.len() as u64 > MAX_PLIST_SIZE || !job::owns_plist(&data, config, self.uid) {
            bail!(
                "plist does not belong to the application: {:?}",
                security::safe_path(target)
            );
        }
        Ok(Some(InstalledPlist { snapshot, data }))
    }

    fn unchanged(&self, target: &Path, before: Option<security::Snapshot>) -> Result<()> {
        let metadata = match fs::symlink_metadata(target) {
            Ok(metadata) => Some(metadata),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => None,
            Err(error) => {
                return Err(security::filesystem_error(
                    "rechecking plist",
                    target,
                    error,
                ));
            }
        };
        match (before, metadata) {
            (None, None) => Ok(()),
            (Some(before), Some(after))
                if before.same_file(&security::Snapshot::from_metadata(&after)) =>
            {
                Ok(())
            }
            _ => bail!(
                "plist changed after verification: {:?}",
                security::safe_path(target)
            ),
        }
    }

    fn user_directories(&self, create: bool) -> Result<()> {
        let library = self.home.join("Library");
        let directories = [
            self.home.clone(),
            library.clone(),
            library.join("LaunchAgents"),
        ];
        for (index, path) in directories.iter().enumerate() {
            let metadata = match fs::symlink_metadata(path) {
                Ok(metadata) => metadata,
                Err(error)
                    if error.kind() == std::io::ErrorKind::NotFound && index > 0 && create =>
                {
                    let mut builder = fs::DirBuilder::new();
                    builder.mode(0o700);
                    match builder.create(path) {
                        Ok(()) => fs::symlink_metadata(path).with_context(|| {
                            format!("checking directory {:?}", security::safe_path(path))
                        })?,
                        Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => {
                            fs::symlink_metadata(path).with_context(|| {
                                format!("checking directory {:?}", security::safe_path(path))
                            })?
                        }
                        Err(error) => {
                            return Err(security::filesystem_error(
                                "creating directory",
                                path,
                                error,
                            ));
                        }
                    }
                }
                Err(error)
                    if error.kind() == std::io::ErrorKind::NotFound && index > 0 && !create =>
                {
                    return Ok(());
                }
                Err(error) => {
                    return Err(security::filesystem_error(
                        "checking directory",
                        path,
                        error,
                    ));
                }
            };
            if !metadata.file_type().is_dir()
                || metadata.uid() != self.uid
                || metadata.permissions().mode() & 0o022 != 0
            {
                bail!(
                    "directory must belong to the user and deny group and other write access: {:?}",
                    security::safe_path(path)
                );
            }
        }
        Ok(())
    }

    fn stage(&self, data: &[u8], budget: &commands::Budget) -> Result<Stage> {
        let directory = Builder::new()
            .prefix("tui-plist-editor-")
            .tempdir_in(&self.staging_dir)
            .with_context(|| {
                format!(
                    "creating temporary directory {:?}",
                    security::safe_path(&self.staging_dir)
                )
            })?;
        let plist = directory.path().join("job.plist");
        let mut file = security::create_file(&plist, 0o600)?;
        file.write_all(data).with_context(|| {
            format!("writing temporary plist {:?}", security::safe_path(&plist))
        })?;
        file.flush()?;
        self.run(
            false,
            Path::new("/usr/bin/plutil"),
            &["-lint".into(), "--".into(), plist.as_os_str().to_owned()],
            budget,
        )
        .context("plutil did not confirm plist validity")?;
        Ok(Stage {
            _directory: directory,
            plist,
        })
    }

    fn install(
        &self,
        scope: Scope,
        target: &Path,
        stage: &Path,
        data: &[u8],
        before: Option<security::Snapshot>,
        runnable: bool,
        budget: &commands::Budget,
    ) -> Result<()> {
        if scope != Scope::UserAgent {
            self.unchanged(target, before)?;
            let mode = if runnable { "0755" } else { "0644" };
            return self
                .system_command(
                    scope,
                    false,
                    Path::new("/usr/bin/install"),
                    &[
                        "-S".into(),
                        "-o".into(),
                        "root".into(),
                        "-g".into(),
                        "wheel".into(),
                        "-m".into(),
                        mode.into(),
                        stage.as_os_str().to_owned(),
                        target.as_os_str().to_owned(),
                    ],
                    budget,
                )
                .map(|_| ())
                .context("installing privileged file");
        }
        self.user_directories(true)?;
        let parent = target
            .parent()
            .context("plist target has no parent directory")?;
        let mut temporary = NamedTempFile::new_in(parent).with_context(|| {
            format!(
                "preparing file installation {:?}",
                security::safe_path(target)
            )
        })?;
        temporary
            .as_file_mut()
            .write_all(data)
            .with_context(|| format!("writing file {:?}", security::safe_path(target)))?;
        if runnable {
            temporary
                .as_file()
                .set_permissions(fs::Permissions::from_mode(0o700))?;
        }
        temporary.as_file_mut().flush()?;
        self.unchanged(target, before)?;
        temporary
            .persist(target)
            .with_context(|| format!("installing file {:?}", security::safe_path(target)))?;
        Ok(())
    }

    fn remove(&self, scope: Scope, path: &Path, budget: &commands::Budget) -> Result<()> {
        if scope == Scope::UserAgent {
            fs::remove_file(path)
                .with_context(|| format!("removing file {:?}", security::safe_path(path)))
        } else {
            self.system_command(
                scope,
                false,
                Path::new("/bin/rm"),
                &[path.as_os_str().to_owned()],
                budget,
            )
            .map(|_| ())
            .with_context(|| format!("removing file {:?}", security::safe_path(path)))
        }
    }

    fn fresh_failure(
        &self,
        config: &Config,
        target: &Path,
        domains: &[String],
        data: &[u8],
        cause: anyhow::Error,
    ) -> Result<()> {
        let budget = commands::Budget::until(std::time::Instant::now() + ROLLBACK_TIMEOUT);
        match self.undo_fresh(config, target, domains, data, &budget) {
            Ok(()) => Err(cause.context("new installation rolled back")),
            Err(rollback) => Err(cause.context(format!(
                "rollback of the new installation was not completed, automatic loading is possible. Apply again or disable the job: {rollback:#}"
            ))),
        }
    }

    fn undo_fresh(
        &self,
        config: &Config,
        target: &Path,
        domains: &[String],
        data: &[u8],
        budget: &commands::Budget,
    ) -> Result<()> {
        self.check_destination(config.scope, target, budget)?;
        let current = self.inspect(config, target)?;
        let Some(current) = current else {
            for domain in domains {
                self.loaded(config, domain, target, false, budget)?;
            }
            let launcher = self.launcher_spec(config, target);
            return self.prune_launchers(config.scope, &launcher, None, budget);
        };
        if current.data != data {
            bail!(
                "plist changed during application: {:?}",
                security::safe_path(target)
            );
        }
        let mut failures = Vec::new();
        for domain in domains {
            if let Err(error) = self.unchanged(target, Some(current.snapshot)) {
                failures.push(error);
                break;
            }
            if let Err(error) = self.bootout(config, domain, target, budget) {
                failures.push(error);
            }
        }
        if !failures.is_empty() {
            return Err(anyhow::anyhow!(
                "{}",
                failures
                    .into_iter()
                    .map(|error| format!("{error:#}"))
                    .collect::<Vec<_>>()
                    .join("; ")
            ));
        }
        self.unchanged(target, Some(current.snapshot))?;
        self.remove(config.scope, target, budget)?;
        let launcher = self.launcher_spec(config, target);
        self.prune_launchers(config.scope, &launcher, None, budget)
    }

    fn run(
        &self,
        capture: bool,
        program: &Path,
        args: &[std::ffi::OsString],
        budget: &commands::Budget,
    ) -> Result<Vec<u8>> {
        self.runner.run(
            capture,
            program,
            args,
            budget.command_timeout(COMMAND_TIMEOUT)?,
        )
    }

    fn system_command(
        &self,
        scope: Scope,
        capture: bool,
        program: &Path,
        args: &[std::ffi::OsString],
        budget: &commands::Budget,
    ) -> Result<Vec<u8>> {
        if scope == Scope::UserAgent {
            return self.run(capture, program, args, budget);
        }
        let mut sudo_args = Vec::with_capacity(args.len() + 2);
        sudo_args.push("-n".into());
        sudo_args.push(program.as_os_str().to_owned());
        sudo_args.extend_from_slice(args);
        self.run(capture, Path::new("/usr/bin/sudo"), &sudo_args, budget)
            .with_context(|| format!("sudo -n {}", program.display()))
    }
}

#[cfg(unix)]
use std::os::unix::fs::{DirBuilderExt, MetadataExt, PermissionsExt};

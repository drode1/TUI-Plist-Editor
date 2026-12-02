use std::{
    collections::{BTreeMap, BTreeSet},
    ffi::OsString,
    fs,
    os::unix::fs::{DirBuilderExt, MetadataExt, PermissionsExt},
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    time::Duration,
};

use anyhow::{Result, bail};
use tempfile::TempDir;

use crate::job::{Config, Job, Scope};

use super::{
    COMMAND_TIMEOUT, Manager,
    commands::{CommandExit, CommandRunner, CommandTimedOut},
    security::{PathGuard, PathKind},
};

const LABEL: &str = "net.example.test";

enum BootstrapFailure {
    Exit(i32),
    TimeoutAfterLoad,
}

#[derive(Default)]
struct FakeState {
    active: BTreeSet<String>,
    loaded: BTreeMap<String, PathBuf>,
    events: Vec<String>,
    bootstrap_failure: Option<BootstrapFailure>,
    bootout_failures: BTreeSet<String>,
}

#[derive(Default)]
struct FakeRunner {
    state: Mutex<FakeState>,
}

impl FakeRunner {
    fn active(&self, domain: impl Into<String>) {
        self.state.lock().unwrap().active.insert(domain.into());
    }

    fn fail_bootstrap(&self, failure: BootstrapFailure) {
        self.state.lock().unwrap().bootstrap_failure = Some(failure);
    }
    fn fail_bootout(&self, service: impl Into<String>) {
        self.state
            .lock()
            .unwrap()
            .bootout_failures
            .insert(service.into());
    }

    fn events(&self) -> Vec<String> {
        self.state.lock().unwrap().events.clone()
    }

    fn loaded_count(&self) -> usize {
        self.state.lock().unwrap().loaded.len()
    }
}

impl CommandRunner for FakeRunner {
    fn run(
        &self,
        capture: bool,
        program: &Path,
        args: &[OsString],
        timeout: Duration,
    ) -> Result<Vec<u8>> {
        assert!(timeout <= COMMAND_TIMEOUT);
        let program_name = program.to_string_lossy();
        let mut actual_program = program_name.to_string();
        let mut actual_args = args
            .iter()
            .map(|arg| arg.to_string_lossy().into_owned())
            .collect::<Vec<_>>();
        if actual_program == "/usr/bin/sudo" {
            assert_eq!(actual_args.first().map(String::as_str), Some("-n"));
            assert!(actual_args.len() >= 2);
            actual_program = actual_args[1].clone();
            actual_args.drain(..2);
        }
        let mut state = self.state.lock().unwrap();
        match actual_program.as_str() {
            "/usr/bin/plutil" => {
                assert!(!capture);
                assert_eq!(actual_args.len(), 3);
                assert_eq!(&actual_args[..2], ["-lint", "--"]);
                state.events.push("plutil".into());
                Ok(Vec::new())
            }
            "/bin/ps" => {
                assert!(capture);
                assert_eq!(actual_args, ["-axo", "ruid=,uid="]);
                Ok(Vec::new())
            }
            "/bin/launchctl" => match actual_args.as_slice() {
                [operation, domain] if operation == "print" && !capture => {
                    assert!(!capture);
                    state.events.push(format!("print-domain {domain}"));
                    if state.active.contains(domain) {
                        Ok(Vec::new())
                    } else {
                        Err(CommandExit(112).into())
                    }
                }
                [operation, service] if operation == "print" && capture => {
                    assert!(capture);
                    state.events.push(format!("print-service {service}"));
                    let Some(path) = state.loaded.get(service) else {
                        return Err(CommandExit(113).into());
                    };
                    Ok(format!(
                        "{service} = {{\n\tactive count = 0\n\tpath = {}\n\ttype = LaunchAgent\n}}\n",
                        path.display()
                    )
                    .into_bytes())
                }
                [operation, domain, path] if operation == "bootstrap" => {
                    assert!(!capture);
                    state.events.push(format!("bootstrap {domain}"));
                    state
                        .loaded
                        .insert(format!("{domain}/{LABEL}"), PathBuf::from(path));
                    match state.bootstrap_failure.take() {
                        Some(BootstrapFailure::Exit(code)) => Err(CommandExit(code).into()),
                        Some(BootstrapFailure::TimeoutAfterLoad) => Err(CommandTimedOut.into()),
                        None => Ok(Vec::new()),
                    }
                }
                [operation, service] if operation == "bootout" => {
                    assert!(!capture);
                    state.events.push(format!("bootout {service}"));
                    if state.bootout_failures.remove(service) {
                        return Err(CommandExit(6).into());
                    }
                    state.loaded.remove(service);
                    Ok(Vec::new())
                }
                _ => panic!("unexpected launchctl arguments: {actual_args:?}"),
            },
            "/usr/bin/install" => {
                assert!(!capture);
                assert_eq!(&actual_args[..6], ["-S", "-o", "root", "-g", "wheel", "-m"]);
                let mode = u32::from_str_radix(&actual_args[6], 8).unwrap();
                fs::copy(&actual_args[7], &actual_args[8])?;
                fs::set_permissions(&actual_args[8], fs::Permissions::from_mode(mode))?;
                state.events.push("install".into());
                Ok(Vec::new())
            }
            "/bin/mkdir" => {
                assert_eq!(&actual_args[..2], ["-m", "0755"]);
                fs::create_dir(&actual_args[2])?;
                fs::set_permissions(&actual_args[2], fs::Permissions::from_mode(0o755))?;
                state.events.push("mkdir".into());
                Ok(Vec::new())
            }
            "/bin/rm" => {
                fs::remove_file(&actual_args[0])?;
                state.events.push("rm".into());
                Ok(Vec::new())
            }
            "/bin/rmdir" => {
                fs::remove_dir(&actual_args[0])?;
                state.events.push("rmdir".into());
                Ok(Vec::new())
            }
            _ => panic!("unexpected command: {actual_program} {actual_args:?}"),
        }
    }
}

#[derive(Default)]
struct AllowPathGuard {
    calls: Mutex<Vec<(PathBuf, PathKind, bool)>>,
    fail_at: Mutex<Option<PathBuf>>,
}

impl PathGuard for AllowPathGuard {
    fn check(
        &self,
        path: &Path,
        kind: PathKind,
        allow_missing: bool,
        _budget: &super::commands::Budget,
    ) -> Result<()> {
        self.calls
            .lock()
            .unwrap()
            .push((path.to_path_buf(), kind, allow_missing));
        if self.fail_at.lock().unwrap().as_deref() == Some(path) {
            bail!("injected ACL/path preflight failure");
        }
        Ok(())
    }
}

fn fixture(
    scope: Scope,
) -> (
    TempDir,
    Manager,
    Config,
    Arc<FakeRunner>,
    Arc<AllowPathGuard>,
) {
    let root = tempfile::tempdir().unwrap();
    let home = root.path().join("home");
    fs::create_dir(&home).unwrap();
    fs::set_permissions(&home, fs::Permissions::from_mode(0o700)).unwrap();
    let uid = fs::metadata(&home).unwrap().uid();
    let staging = root.path().join("staging");
    fs::create_dir(&staging).unwrap();
    let global_agents = root.path().join("LaunchAgents");
    let daemons = root.path().join("LaunchDaemons");
    fs::create_dir(&global_agents).unwrap();
    fs::create_dir(&daemons).unwrap();

    let runner = Arc::new(FakeRunner::default());
    runner.active(format!("gui/{uid}"));
    let path_guard = Arc::new(AllowPathGuard::default());
    let mut manager = Manager::new(&home, uid);
    manager.staging_dir = staging;
    manager.global_agents = global_agents;
    manager.daemons = daemons;
    manager.runner = runner.clone();
    manager.path_guard = path_guard.clone();

    let mut job = Job::default();
    job.label = LABEL.to_owned();
    job.program_arguments = vec!["/usr/bin/true".to_owned()];
    let config = Config {
        scope,
        enabled: true,
        job,
    };
    (root, manager, config, runner, path_guard)
}

#[test]
fn target_and_preview_keep_named_launcher_separate_from_arguments() {
    let (_root, manager, mut config, _runner, _guard) = fixture(Scope::UserAgent);
    config.job.display_name = "Night Shift Worker".to_owned();
    config.job.program_arguments = vec![
        "/usr/bin/true".to_owned(),
        "two words".to_owned(),
        "$(not a shell command); *".to_owned(),
        String::new(),
    ];
    let target = manager.target(&config).unwrap();
    assert!(target.ends_with(Path::new(&format!("{LABEL}.plist"))));
    let preview = manager.preview(&config).unwrap();
    let launcher = manager.launcher_spec(&config, &target).path.unwrap();
    assert!(preview.contains(&launcher.to_string_lossy().to_string()));
    assert!(preview.contains("$(not a shell command); *"));
    assert!(preview.contains("two words"));
}

#[test]
fn user_apply_installs_and_disables_owned_plist_and_launcher() {
    let (_root, manager, mut config, runner, _guard) = fixture(Scope::UserAgent);
    config.job.display_name = "Worker Name".to_owned();
    let target = manager.target(&config).unwrap();
    let launcher = manager.launcher_spec(&config, &target).path.unwrap();

    manager.apply_inner(&config, true).unwrap();
    assert!(crate::job::owns_plist(
        &fs::read(&target).unwrap(),
        &config,
        manager.uid
    ));
    assert_eq!(
        fs::metadata(&target).unwrap().permissions().mode() & 0o777,
        0o600
    );
    assert_eq!(
        fs::metadata(&launcher).unwrap().permissions().mode() & 0o777,
        0o700
    );
    let script = fs::read_to_string(&launcher).unwrap();
    assert!(script.ends_with("exec \"$@\"\n"));
    assert!(!script.contains(&config.job.program_arguments.join(" ")));
    assert!(
        runner
            .events()
            .iter()
            .any(|event| event == &format!("bootstrap gui/{}", manager.uid))
    );

    manager.apply_inner(&config, false).unwrap();
    assert!(!target.exists());
    assert!(!launcher.exists());
    assert_eq!(runner.loaded_count(), 0);
}

#[test]
fn occupied_named_launcher_is_never_overwritten() {
    let (_root, manager, mut config, runner, _guard) = fixture(Scope::UserAgent);
    config.job.display_name = "Existing Entry".to_owned();
    let target = manager.target(&config).unwrap();
    let launcher = manager.launcher_spec(&config, &target).path.unwrap();
    let mut private_dir = fs::DirBuilder::new();
    private_dir.mode(0o700);
    for path in [
        manager.home.join("Library").as_path(),
        target.parent().unwrap(),
        launcher.parent().unwrap(),
    ] {
        private_dir.create(path).unwrap();
    }
    fs::write(&launcher, b"foreign launcher").unwrap();
    fs::set_permissions(&launcher, fs::Permissions::from_mode(0o700)).unwrap();

    let error = manager.apply_inner(&config, true).unwrap_err();
    assert!(
        format!("{error:#}").contains("not managed by the editor"),
        "{error:#}"
    );
    assert_eq!(fs::read(&launcher).unwrap(), b"foreign launcher");
    assert!(!target.exists());
    assert!(
        !runner
            .events()
            .iter()
            .any(|event| event.starts_with("bootstrap "))
    );
}

#[test]
fn renaming_display_name_prunes_old_launcher_after_reload() {
    let (_root, manager, mut config, runner, _guard) = fixture(Scope::UserAgent);
    config.job.display_name = "Old Name".to_owned();
    let target = manager.target(&config).unwrap();
    let old_launcher = manager.launcher_spec(&config, &target).path.unwrap();
    manager.apply_inner(&config, true).unwrap();

    config.job.display_name = "New Name".to_owned();
    let new_launcher = manager.launcher_spec(&config, &target).path.unwrap();
    manager.apply_inner(&config, true).unwrap();

    assert!(!old_launcher.exists());
    assert!(new_launcher.exists());
    assert!(crate::job::owns_plist(
        &fs::read(&target).unwrap(),
        &config,
        manager.uid
    ));
    let events = runner.events();
    let bootout = events
        .iter()
        .rposition(|event| event.starts_with("bootout "))
        .unwrap();
    let bootstrap = events
        .iter()
        .rposition(|event| event.starts_with("bootstrap "))
        .unwrap();
    assert!(bootout < bootstrap, "operation order was {events:?}");
}

#[test]
fn daemon_preflight_checks_every_requested_acl_path_before_commands() {
    let (_root, manager, mut config, runner, guard) = fixture(Scope::Daemon);
    config.job.working_directory = "/safe/work".to_owned();
    config.job.standard_out_path = "/safe/log/out".to_owned();
    config.job.watch_paths = vec!["/safe/watch".to_owned()];
    guard
        .fail_at
        .lock()
        .unwrap()
        .replace(PathBuf::from("/safe/watch"));

    let error = manager.apply_inner(&config, true).unwrap_err();
    assert!(format!("{error:#}").contains("injected ACL/path preflight failure"));
    let calls = guard.calls.lock().unwrap();
    assert_eq!(calls[0].0, PathBuf::from("/usr/bin/true"));
    assert_eq!(calls[1].0, PathBuf::from("/safe/work"));
    assert_eq!(calls[2].0, PathBuf::from("/safe/log/out"));
    assert_eq!(calls[3].0, PathBuf::from("/safe/watch"));
    assert!(runner.events().is_empty());
}

#[test]
fn privileged_install_happens_after_checks_and_before_bootstrap() {
    let (_root, manager, config, runner, guard) = fixture(Scope::Daemon);
    let target = manager.target(&config).unwrap();
    manager.apply_inner(&config, true).unwrap();
    let calls = guard.calls.lock().unwrap();
    assert_eq!(calls.last().unwrap().0, target);
    let events = runner.events();
    let install = events.iter().position(|event| event == "install").unwrap();
    let bootstrap = events
        .iter()
        .position(|event| event == "bootstrap system")
        .unwrap();
    assert!(install < bootstrap, "operation order was {events:?}");
    assert!(
        events
            .iter()
            .any(|event| event == "print-service system/net.example.test")
    );
}

#[test]
fn timed_out_partial_bootstrap_is_rolled_back_without_real_launchd() {
    let (_root, manager, config, runner, _guard) = fixture(Scope::UserAgent);
    let target = manager.target(&config).unwrap();
    runner.fail_bootstrap(BootstrapFailure::TimeoutAfterLoad);

    let error = manager.apply_inner(&config, true).unwrap_err();
    assert!(error.to_string().contains("new installation rolled back"));
    assert!(!target.exists());
    assert_eq!(runner.loaded_count(), 0);
    let events = runner.events();
    let bootstrap = events
        .iter()
        .position(|event| event.starts_with("bootstrap "))
        .unwrap();
    let bootout = events
        .iter()
        .position(|event| event.starts_with("bootout "))
        .unwrap();
    assert!(bootstrap < bootout, "rollback order was {events:?}");
}
#[test]
fn failed_partial_bootstrap_rolls_back_and_preserves_exit_cause() {
    let (_root, manager, config, runner, _guard) = fixture(Scope::UserAgent);
    let target = manager.target(&config).unwrap();
    runner.fail_bootstrap(BootstrapFailure::Exit(5));

    let error = manager.apply_inner(&config, true).unwrap_err();
    assert!(error.to_string().contains("new installation rolled back"));
    assert!(error.chain().any(|cause| {
        cause
            .downcast_ref::<CommandExit>()
            .is_some_and(|exit| exit.0 == 5)
    }));
    assert!(!target.exists());
    assert_eq!(runner.loaded_count(), 0);
}
#[test]
fn failed_disable_keeps_owned_marker_for_retry() {
    let (_root, manager, config, runner, _guard) = fixture(Scope::UserAgent);
    let target = manager.target(&config).unwrap();
    manager.apply_inner(&config, true).unwrap();
    let service = format!("gui/{}/{}", manager.uid, config.job.label);
    runner.fail_bootout(service);

    assert!(manager.apply_inner(&config, false).is_err());
    assert!(crate::job::owns_plist(
        &fs::read(&target).unwrap(),
        &config,
        manager.uid
    ));
    assert_eq!(runner.loaded_count(), 1);

    manager.apply_inner(&config, false).unwrap();
    assert!(!target.exists());
    assert_eq!(runner.loaded_count(), 0);
}

#[test]
fn unmanaged_plist_is_never_replaced_or_removed() {
    let (_root, manager, config, runner, _guard) = fixture(Scope::UserAgent);
    let target = manager.target(&config).unwrap();
    fs::create_dir_all(target.parent().unwrap()).unwrap();
    fs::set_permissions(target.parent().unwrap(), fs::Permissions::from_mode(0o700)).unwrap();
    fs::write(&target, b"foreign plist").unwrap();
    fs::set_permissions(&target, fs::Permissions::from_mode(0o600)).unwrap();

    assert!(manager.apply_inner(&config, false).is_err());
    assert_eq!(fs::read(&target).unwrap(), b"foreign plist");
    assert!(runner.events().is_empty());
}

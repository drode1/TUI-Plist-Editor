use std::{
    collections::BTreeSet,
    ffi::OsString,
    io::{self, Read},
    path::Path,
    process::{Command, Stdio},
    thread,
    time::{Duration, Instant},
};

use anyhow::{Context, Result, bail};

use crate::job::{Config, Scope};

use super::{Manager, security};

const LAUNCHCTL: &str = "/bin/launchctl";
const MAX_CAPTURE_BYTES: usize = 8 * 1024 * 1024;
const MISSING_DOMAIN: i32 = 112;
const MISSING_SERVICE: i32 = 113;

pub(super) trait CommandRunner: Send + Sync {
    fn run(
        &self,
        capture: bool,
        program: &Path,
        args: &[OsString],
        timeout: Duration,
    ) -> Result<Vec<u8>>;
}

pub(super) struct SystemRunner;

#[derive(Debug)]
pub(super) struct CommandExit(pub(super) i32);

impl std::fmt::Display for CommandExit {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "command exited with status {}", self.0)
    }
}
impl std::error::Error for CommandExit {}

#[derive(Debug)]
pub(super) struct CommandTimedOut;

impl std::fmt::Display for CommandTimedOut {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("command timed out")
    }
}
impl std::error::Error for CommandTimedOut {}

#[derive(Clone, Copy)]
pub(super) struct Budget {
    deadline: Option<Instant>,
}

impl Budget {
    pub(super) fn until(deadline: Instant) -> Self {
        Self {
            deadline: Some(deadline),
        }
    }

    pub(super) fn command_timeout(self, maximum: Duration) -> Result<Duration> {
        let Some(deadline) = self.deadline else {
            return Ok(maximum);
        };
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return Err(CommandTimedOut.into());
        }
        Ok(remaining.min(maximum))
    }
}

impl CommandRunner for SystemRunner {
    fn run(
        &self,
        capture: bool,
        program: &Path,
        args: &[OsString],
        timeout: Duration,
    ) -> Result<Vec<u8>> {
        if timeout.is_zero() {
            return Err(CommandTimedOut.into());
        }
        let mut command = Command::new(program);
        command
            .args(args)
            .env_clear()
            .env("LC_ALL", "C")
            .env("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
            .stderr(Stdio::null());
        if capture {
            command.stdout(Stdio::piped());
        } else {
            command.stdout(Stdio::null());
        }
        let mut child = command
            .spawn()
            .with_context(|| format!("could not start {}", program.display()))?;
        let reader = if capture {
            let stdout = child.stdout.take().expect("piped stdout exists");
            Some(thread::spawn(move || read_bounded(stdout)))
        } else {
            None
        };
        let deadline = Instant::now() + timeout;
        let status = loop {
            match child.try_wait() {
                Ok(Some(status)) => break Some(status),
                Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(15)),
                Ok(None) => {
                    let _ = child.kill();
                    let _ = child.wait();
                    if let Some(reader) = reader {
                        let _ = reader.join();
                    }
                    return Err(CommandTimedOut.into());
                }
                Err(error) => {
                    let _ = child.kill();
                    let _ = child.wait();
                    if let Some(reader) = reader {
                        let _ = reader.join();
                    }
                    return Err(error)
                        .with_context(|| format!("waiting for {}", program.display()));
                }
            }
        };
        let output = match reader {
            Some(reader) => reader
                .join()
                .map_err(|_| anyhow::anyhow!("command output reader failed"))??,
            None => (Vec::new(), false),
        };
        if output.1 {
            bail!("command output exceeded the capture limit");
        }
        let status = status.expect("process status was observed");
        if !status.success() {
            return Err(CommandExit(status.code().unwrap_or(-1)).into());
        }
        Ok(output.0)
    }
}

fn read_bounded(mut reader: impl Read) -> io::Result<(Vec<u8>, bool)> {
    let mut captured = Vec::with_capacity(MAX_CAPTURE_BYTES.min(64 * 1024));
    let mut buffer = [0u8; 8192];
    let mut exceeded = false;
    loop {
        let count = reader.read(&mut buffer)?;
        if count == 0 {
            break;
        }
        let room = MAX_CAPTURE_BYTES.saturating_sub(captured.len());
        let keep = count.min(room);
        captured.extend_from_slice(&buffer[..keep]);
        exceeded |= keep != count;
    }
    Ok((captured, exceeded))
}

fn has_exit_code(error: &anyhow::Error, code: i32) -> bool {
    error
        .chain()
        .filter_map(|cause| cause.downcast_ref::<CommandExit>())
        .any(|exit| exit.0 == code)
}

fn process_uids(output: &[u8]) -> Result<Vec<u32>> {
    let mut uids = BTreeSet::new();
    for (index, line) in output.split(|byte| *byte == b'\n').enumerate() {
        let fields = line
            .split(|byte| byte.is_ascii_whitespace())
            .filter(|field| !field.is_empty())
            .collect::<Vec<_>>();
        if fields.is_empty() {
            continue;
        }
        if fields.len() != 2 {
            bail!("unexpected ps format on line {}", index + 1);
        }
        for field in fields {
            let field = std::str::from_utf8(field)
                .with_context(|| format!("unexpected UID in ps output on line {}", index + 1))?;
            let uid = field
                .parse::<u32>()
                .with_context(|| format!("unexpected UID in ps output on line {}", index + 1))?;
            if uid == u32::MAX {
                bail!("unexpected UID in ps output on line {}", index + 1);
            }
            uids.insert(uid);
        }
    }
    Ok(uids.into_iter().collect())
}

fn line_and_rest(data: &[u8]) -> Option<(&[u8], &[u8])> {
    let separator = data.iter().position(|byte| *byte == b'\n')?;
    Some((&data[..separator], &data[separator + 1..]))
}

fn printed_from(output: &[u8], service: &str, target: &Path) -> bool {
    let Some((header, body)) = line_and_rest(output) else {
        return false;
    };
    if header != format!("{service} = {{").as_bytes() || !body.ends_with(b"\n}\n") {
        return false;
    }
    let Some((mut line, mut rest)) = line_and_rest(body) else {
        return false;
    };
    if let Some(count) = line.strip_prefix(b"\tactive count = ") {
        if std::str::from_utf8(count)
            .ok()
            .and_then(|value| value.parse::<u64>().ok())
            .is_none()
        {
            return false;
        }
        let Some((next, remaining)) = line_and_rest(rest) else {
            return false;
        };
        line = next;
        rest = remaining;
    }
    let expected = format!("\tpath = {}", target.to_string_lossy());
    line == expected.as_bytes()
        && !rest
            .windows(b"\n\tpath =".len())
            .any(|window| window == b"\n\tpath =")
        && !rest.starts_with(b"\tpath =")
}

impl Manager {
    pub(super) fn domains(&self, scope: Scope, budget: &Budget) -> Result<Vec<String>> {
        match scope {
            Scope::Daemon => Ok(vec!["system".to_owned()]),
            Scope::UserAgent => {
                let domain = format!("gui/{}", self.uid);
                if self.active_gui(scope, &domain, budget)? {
                    Ok(vec![domain])
                } else {
                    Ok(Vec::new())
                }
            }
            Scope::GlobalAgent => {
                let output = self
                    .run(
                        true,
                        Path::new("/bin/ps"),
                        &["-axo".into(), "ruid=,uid=".into()],
                        budget,
                    )
                    .context("could not get process UIDs using ps")?;
                let mut domains = Vec::new();
                for uid in process_uids(&output)? {
                    let domain = format!("gui/{uid}");
                    if self.active_gui(scope, &domain, budget)? {
                        domains.push(domain);
                    }
                }
                Ok(domains)
            }
        }
    }

    fn active_gui(&self, scope: Scope, domain: &str, budget: &Budget) -> Result<bool> {
        match self.system_command(
            scope,
            false,
            Path::new(LAUNCHCTL),
            &["print".into(), domain.into()],
            budget,
        ) {
            Err(error) if has_exit_code(&error, MISSING_DOMAIN) => Ok(false),
            Err(error) => Err(error).with_context(|| format!("checking domain {domain:?}")),
            Ok(_) => Ok(true),
        }
    }

    pub(super) fn loaded(
        &self,
        config: &Config,
        domain: &str,
        target: &Path,
        owns_file: bool,
        budget: &Budget,
    ) -> Result<bool> {
        let service = format!("{domain}/{}", config.job.label);
        let output = match self.system_command(
            config.scope,
            true,
            Path::new(LAUNCHCTL),
            &["print".into(), service.clone().into()],
            budget,
        ) {
            Err(error)
                if has_exit_code(&error, MISSING_SERVICE)
                    || (domain != "system" && has_exit_code(&error, MISSING_DOMAIN)) =>
            {
                return Ok(false);
            }
            Err(error) => return Err(error).with_context(|| format!("checking job {service:?}")),
            Ok(output) => output,
        };
        if !owns_file || !printed_from(&output, &service, target) {
            bail!(
                "ownership of loaded job {service:?} is not confirmed by file {:?}",
                security::safe_path(target)
            );
        }
        Ok(true)
    }

    pub(super) fn bootout(
        &self,
        config: &Config,
        domain: &str,
        target: &Path,
        budget: &Budget,
    ) -> Result<()> {
        if !self.loaded(config, domain, target, true, budget)? {
            return Ok(());
        }
        let service = format!("{domain}/{}", config.job.label);
        match self.system_command(
            config.scope,
            false,
            Path::new(LAUNCHCTL),
            &["bootout".into(), service.clone().into()],
            budget,
        ) {
            Ok(_) => Ok(()),
            Err(error) => match self.loaded(config, domain, target, true, budget) {
                Ok(false) => Ok(()),
                Ok(true) => Err(error)
                    .with_context(|| format!("unloading job {service:?} was not confirmed")),
                Err(probe) => Err(error.context(format!(
                    "unloading job {service:?} was not confirmed, recheck failed: {probe:#}"
                ))),
            },
        }
    }

    pub(super) fn bootstrap(
        &self,
        scope: Scope,
        domain: &str,
        target: &Path,
        budget: &Budget,
    ) -> Result<()> {
        match self.system_command(
            scope,
            false,
            Path::new(LAUNCHCTL),
            &["bootstrap".into(), domain.into(), target.as_os_str().to_owned()],
            budget,
        ) {
            Ok(_) => Ok(()),
            Err(error) if scope != Scope::Daemon => {
                match self.active_gui(scope, domain, budget) {
                    Ok(false) => Ok(()),
                    Ok(true) => Err(error).with_context(|| {
                        format!("loading plist {:?} into domain {domain:?}", security::safe_path(target))
                    }),
                    Err(probe) => Err(error.context(format!(
                        "loading plist {:?} into domain {domain:?}; checking domain also failed: {probe:#}",
                        security::safe_path(target)
                    ))),
                }
            }
            Err(error) => Err(error).with_context(|| {
                format!("loading plist {:?} into domain {domain:?}", security::safe_path(target))
            }),
        }
    }
}
#[cfg(test)]
mod tests {
    use super::{printed_from, process_uids};
    use std::path::Path;

    #[test]
    fn parses_process_uids_sorted_and_unique() {
        assert_eq!(
            process_uids(b" 503 0\n 0 501\n 501 503\n 505 505\n").unwrap(),
            vec![0, 501, 503, 505]
        );
        for malformed in [
            b"RUID UID\n".as_slice(),
            b"1\n".as_slice(),
            b"1 2 3\n".as_slice(),
            b"1 -1\n".as_slice(),
            b"4294967296 1\n".as_slice(),
            b"4294967295 1\n".as_slice(),
        ] {
            assert!(process_uids(malformed).is_err(), "accepted {malformed:?}");
        }
    }

    #[test]
    fn trusts_only_the_exact_launchctl_header_and_source_line() {
        let target = Path::new("/Library/LaunchAgents/net.example.test.plist");
        let service = "gui/501/net.example.test";
        let valid = b"gui/501/net.example.test = {\n\tactive count = 0\n\tpath = /Library/LaunchAgents/net.example.test.plist\n\ttype = LaunchAgent\n}\n";
        assert!(printed_from(valid, service, target));
        assert!(printed_from(
            b"gui/501/net.example.test = {\n\tpath = /Library/LaunchAgents/net.example.test.plist\n}\n",
            service,
            target
        ));
        for foreign in [
            b"gui/501/net.example.test-extra = {\n\tpath = /Library/LaunchAgents/net.example.test.plist\n}\n".as_slice(),
            b"gui/501/net.example.test = {\n\tactive count = no\n\tpath = /Library/LaunchAgents/net.example.test.plist\n}\n".as_slice(),
            b"gui/501/net.example.test = {\n\tactive count = 0\n\tpath = /other/job.plist\n\tmessage = /Library/LaunchAgents/net.example.test.plist\n}\n".as_slice(),
            b"gui/501/net.example.test = {\n\tpath = /Library/LaunchAgents/net.example.test.plist\n\tpath = /other/job.plist\n}\n".as_slice(),
            b"prefix gui/501/net.example.test = {\n\tpath = /Library/LaunchAgents/net.example.test.plist\n}\n".as_slice(),
        ] {
            assert!(!printed_from(foreign, service, target), "accepted {foreign:?}");
        }
    }
}

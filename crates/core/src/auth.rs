use anyhow::{Result, ensure};
use std::{io::IsTerminal, process::Command};

pub(super) fn authenticate() -> Result<()> {
    ensure!(std::io::stdin().is_terminal(), "sudo requires a terminal");
    ensure!(
        Command::new("/usr/bin/sudo").arg("-v").status()?.success(),
        "sudo: authentication cancelled or refused"
    );
    Ok(())
}

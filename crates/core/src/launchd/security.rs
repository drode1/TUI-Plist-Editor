use std::{
    fs::{self, File, Metadata, OpenOptions},
    io,
    os::unix::{
        ffi::OsStrExt,
        fs::{MetadataExt, OpenOptionsExt, PermissionsExt},
    },
    path::{Path, PathBuf},
};

#[cfg(target_os = "macos")]
use std::ffi::CString;

use anyhow::{Context, Result, bail};

use super::commands::Budget;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum PathKind {
    Directory,
    Regular,
    Executable,
    OutputFile,
    FileOrDirectory,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct Snapshot {
    dev: u64,
    ino: u64,
    mode: u32,
    size: u64,
    mtime: i64,
    mtime_nsec: i64,
    pub(super) uid: u32,
}

impl Snapshot {
    pub(super) fn from_metadata(metadata: &Metadata) -> Self {
        Self {
            dev: metadata.dev(),
            ino: metadata.ino(),
            mode: metadata.mode(),
            size: metadata.size(),
            mtime: metadata.mtime(),
            mtime_nsec: metadata.mtime_nsec(),
            uid: metadata.uid(),
        }
    }

    pub(super) fn same_file(self, other: &Self) -> bool {
        self.dev == other.dev
            && self.ino == other.ino
            && self.mode == other.mode
            && self.size == other.size
            && self.mtime == other.mtime
            && self.mtime_nsec == other.mtime_nsec
            && self.uid == other.uid
    }
}

pub(super) trait PathGuard: Send + Sync {
    fn check(
        &self,
        path: &Path,
        kind: PathKind,
        allow_missing: bool,
        _budget: &Budget,
    ) -> Result<()>;
}

pub(super) struct SystemPathGuard;

impl PathGuard for SystemPathGuard {
    fn check(
        &self,
        path: &Path,
        final_kind: PathKind,
        allow_missing: bool,
        _budget: &Budget,
    ) -> Result<()> {
        let components = checked_components(path)?;
        for (index, component) in components.iter().enumerate() {
            let is_final = index + 1 == components.len();
            let kind = if is_final {
                final_kind
            } else {
                PathKind::Directory
            };
            let metadata = match fs::symlink_metadata(component) {
                Ok(metadata) => metadata,
                Err(error)
                    if is_final && allow_missing && error.kind() == io::ErrorKind::NotFound =>
                {
                    return Ok(());
                }
                Err(error) => {
                    return Err(filesystem_error(
                        "checking privileged path",
                        component,
                        error,
                    ));
                }
            };
            let file_type = metadata.file_type();
            let valid_type = match kind {
                PathKind::Directory => file_type.is_dir(),
                PathKind::FileOrDirectory => file_type.is_dir() || file_type.is_file(),
                PathKind::Regular | PathKind::Executable | PathKind::OutputFile => {
                    file_type.is_file()
                }
            };
            if !valid_type {
                bail!("invalid path component type: {:?}", safe_path(component));
            }
            if kind != PathKind::OutputFile && metadata.uid() != 0 {
                bail!(
                    "path component must belong to root: {:?}",
                    safe_path(component)
                );
            }
            let mode = metadata.permissions().mode();
            if mode & 0o022 != 0 {
                bail!(
                    "path component must deny group and other write access: {:?}",
                    safe_path(component)
                );
            }
            if kind == PathKind::Executable && mode & 0o111 == 0 {
                bail!("file is not executable: {:?}", safe_path(component));
            }
            check_acl(component)
                .with_context(|| format!("checking ACL for {:?}", safe_path(component)))?;
        }
        Ok(())
    }
}

fn checked_components(path: &Path) -> Result<Vec<PathBuf>> {
    if !canonical_absolute(path) {
        bail!(
            "a canonical absolute path is required: {:?}",
            safe_path(path)
        );
    }
    let bytes = path.as_os_str().as_bytes();
    let mut components = vec![PathBuf::from("/")];
    if bytes.len() == 1 {
        return Ok(components);
    }
    let mut current = PathBuf::from("/");
    for part in bytes[1..].split(|byte| *byte == b'/') {
        current.push(std::ffi::OsStr::from_bytes(part));
        components.push(current.clone());
    }
    Ok(components)
}

pub(super) fn canonical_absolute(path: &Path) -> bool {
    let bytes = path.as_os_str().as_bytes();
    if bytes.first() != Some(&b'/') || bytes.contains(&0) {
        return false;
    }
    if bytes == b"/" {
        return true;
    }
    if bytes.last() == Some(&b'/') {
        return false;
    }
    bytes[1..]
        .split(|byte| *byte == b'/')
        .all(|part| !part.is_empty() && part != b"." && part != b"..")
}

pub(super) fn safe_path(path: &Path) -> String {
    path.to_string_lossy()
        .chars()
        .map(|character| {
            if character.is_control() {
                '\u{fffd}'
            } else {
                character
            }
        })
        .collect()
}

pub(super) fn filesystem_error(action: &str, path: &Path, error: io::Error) -> anyhow::Error {
    anyhow::anyhow!("{action} {:?}: {error}", safe_path(path))
}

pub(super) fn open_no_follow(path: &Path) -> Result<File> {
    OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(path)
        .with_context(|| format!("opening file {:?}", safe_path(path)))
}

pub(super) fn create_file(path: &Path, mode: u32) -> Result<File> {
    OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(mode)
        .open(path)
        .with_context(|| format!("creating file {:?}", safe_path(path)))
}

#[cfg(target_os = "macos")]
fn check_acl(path: &Path) -> Result<()> {
    use std::{
        ffi::c_char,
        io::Error,
        mem::size_of,
        os::raw::{c_int, c_ulong},
    };

    #[repr(C)]
    struct AttrList {
        bitmap_count: u16,
        reserved: u16,
        common: u32,
        volume: u32,
        directory: u32,
        file: u32,
        fork: u32,
    }
    #[repr(C)]
    struct AttrReference {
        size: u32,
        offset: i32,
        length: u32,
    }
    unsafe extern "C" {
        fn getattrlist(
            path: *const c_char,
            attributes: *mut AttrList,
            buffer: *mut std::ffi::c_void,
            buffer_size: usize,
            options: c_ulong,
        ) -> c_int;
    }

    let path = CString::new(path.as_os_str().as_bytes()).context("path contains a NUL byte")?;
    let mut attributes = AttrList {
        bitmap_count: 5,
        reserved: 0,
        common: 0x0040_0000, // ATTR_CMN_EXTENDED_SECURITY
        volume: 0,
        directory: 0,
        file: 0,
        fork: 0,
    };
    let mut response = AttrReference {
        size: 0,
        offset: 0,
        length: 0,
    };
    // getattrlist reports a length of zero only when the extended ACL is empty.
    let result = unsafe {
        getattrlist(
            path.as_ptr(),
            &mut attributes,
            (&mut response as *mut AttrReference).cast(),
            size_of::<AttrReference>(),
            0x0001 | 0x0004, // FSOPT_NOFOLLOW | FSOPT_REPORT_FULLSIZE
        )
    };
    if result != 0 {
        return Err(Error::last_os_error()).context("getattrlist failed");
    }
    if response.length != 0 {
        bail!("extended ACL detected");
    }
    if response.size != size_of::<AttrReference>() as u32 || response.offset != 8 {
        bail!("unexpected getattrlist response format");
    }
    Ok(())
}

#[cfg(not(target_os = "macos"))]
fn check_acl(_path: &Path) -> Result<()> {
    bail!("ACL verification is only available on macOS")
}

#[cfg(all(test, target_os = "macos"))]
#[test]
fn detects_extended_acl_on_a_private_tempfile() {
    let file = tempfile::NamedTempFile::new().unwrap();
    check_acl(file.path()).unwrap();
    assert!(
        std::process::Command::new("/bin/chmod")
            .args(["+a", "everyone allow read"])
            .arg(file.path())
            .status()
            .unwrap()
            .success()
    );
    assert!(
        check_acl(file.path())
            .unwrap_err()
            .to_string()
            .contains("ACL")
    );
}

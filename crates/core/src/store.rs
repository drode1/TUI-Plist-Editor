use std::{
    collections::HashSet,
    fs::{self, File, Metadata, OpenOptions},
    io::{Read, Write},
    os::unix::{
        ffi::OsStrExt,
        fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, PermissionsExt},
    },
    path::{Path, PathBuf},
};

use anyhow::{Context, Result, bail};
use serde::{Deserialize, Deserializer, de};
use serde_json::{Map, Number, Value};
use sha2::{Digest, Sha256};
use tempfile::NamedTempFile;

use crate::job::{self, Config};

const APP_DIRECTORY: &str = "tui-plist-editor";
const YAML_MODE: u32 = 0o600;

#[derive(Clone, Debug)]
pub struct Record {
    pub config: Config,
    snapshot: Snapshot,
}

#[derive(Clone, Debug, PartialEq)]
struct Snapshot {
    directory_device: u64,
    directory_inode: u64,
    device: u64,
    inode: u64,
    mode: u32,
    size: u64,
    modified_seconds: i64,
    modified_nanoseconds: i64,
    digest: [u8; 32],
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct DirectoryIdentity {
    device: u64,
    inode: u64,
}

pub struct Store {
    directory: PathBuf,
}

impl Store {
    pub fn new(home: &Path, xdg: Option<&Path>) -> Self {
        let base = xdg
            .filter(|path| path.is_absolute())
            .map(Path::to_path_buf)
            .unwrap_or_else(|| home.join(".config"));
        Self {
            directory: base.join(APP_DIRECTORY),
        }
    }

    /// Returns valid records and independent diagnostics for invalid YAML files.
    pub fn list(&self) -> (Vec<Record>, Vec<String>) {
        let directory_metadata = match self.check_directory() {
            Ok(metadata) => metadata,
            Err(error)
                if error
                    .downcast_ref::<std::io::Error>()
                    .is_some_and(|e| e.kind() == std::io::ErrorKind::NotFound) =>
            {
                return (Vec::new(), Vec::new());
            }
            Err(error) => {
                return (
                    Vec::new(),
                    vec![format!("{}: {error:#}", self.directory.display())],
                );
            }
        };
        let directory_identity = identity(&directory_metadata);
        let mut entries = match fs::read_dir(&self.directory) {
            Ok(entries) => match entries.collect::<std::io::Result<Vec<_>>>() {
                Ok(entries) => entries,
                Err(error) => {
                    return (
                        Vec::new(),
                        vec![format!("{}: {error}", self.directory.display())],
                    );
                }
            },
            Err(error) => {
                return (
                    Vec::new(),
                    vec![format!("{}: {error}", self.directory.display())],
                );
            }
        };
        entries.sort_by_key(|entry| entry.file_name());

        let mut records = Vec::new();
        let mut warnings = Vec::new();
        for entry in entries {
            let name = entry.file_name();
            if !name.as_bytes().ends_with(b".yaml") {
                continue;
            }
            let Some(name_text) = name.to_str() else {
                warnings.push(format!("{name:?}: filename is not valid UTF-8"));
                continue;
            };
            let Some(label) = name_text.strip_suffix(".yaml") else {
                continue;
            };
            match entry.file_type() {
                Ok(file_type) if file_type.is_dir() => continue,
                Ok(_) => {}
                Err(error) => {
                    warnings.push(format!("{name_text:?}: {error}"));
                    continue;
                }
            }
            match self.load(label, directory_identity) {
                Ok(record) => records.push(record),
                Err(error) => warnings.push(format!("{name_text:?}: {error:#}")),
            }
        }
        (records, warnings)
    }

    /// Creates a new YAML record without replacing any existing filesystem entry.
    pub fn create(&self, config: &Config) -> Result<()> {
        config.validate()?;
        self.ensure_created_directory()?;
        let lock = self.lock()?;
        lock.ensure_current(self)?;
        let destination = self.path_for_label(&config.job.label);
        match fs::symlink_metadata(&destination) {
            Ok(_) => bail!("YAML destination {} already exists", destination.display()),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
            Err(error) => {
                return Err(error).with_context(|| format!("checking {}", destination.display()));
            }
        }
        let staged = self.stage(config)?;
        lock.ensure_current(self)?;
        publish_new(&staged, &destination)
            .with_context(|| format!("creating YAML {}", destination.display()))?;
        sync_directory(&self.directory)?;
        Ok(())
    }

    /// Atomically updates a record only when its storage snapshot is current.
    pub fn save(&self, record: &Record, config: &Config) -> Result<()> {
        config.validate()?;
        let lock = self.lock()?;
        lock.ensure_current(self)?;
        let current = self.match_record(record, lock.identity)?;
        if current.config.job.label != config.job.label || current.config.scope != config.scope {
            bail!("cannot change the Label or Scope of an existing job with save");
        }
        if &current.config == config {
            return Ok(());
        }
        let staged = self.stage(config)?;
        lock.ensure_current(self)?;
        self.replace_current(
            &staged,
            &self.path_for_label(&config.job.label),
            record,
            lock.identity,
        )?;
        sync_directory(&self.directory)?;
        Ok(())
    }

    /// Applies the current config while holding the directory lock, then saves its enabled state.
    pub fn set_enabled(
        &self,
        record: &Record,
        enabled: bool,
        apply: impl FnOnce(&Config) -> Result<()>,
    ) -> Result<()> {
        let lock = self.lock()?;
        lock.ensure_current(self)?;
        let mut current = self.match_record(record, lock.identity)?;
        apply(&current.config)?;
        lock.ensure_current(self)?;
        self.match_record(record, lock.identity)?;
        if current.config.enabled != enabled {
            current.config.enabled = enabled;
            let staged = self.stage(&current.config)?;
            lock.ensure_current(self)?;
            self.replace_current(
                &staged,
                &self.path_for_label(&current.config.job.label),
                record,
                lock.identity,
            )?;
            sync_directory(&self.directory)?;
        }
        Ok(())
    }

    /// Retires the current job before atomically installing the disabled replacement.
    pub fn move_job(
        &self,
        record: &Record,
        config: &Config,
        retire: impl FnOnce(&Config) -> Result<()>,
    ) -> Result<()> {
        let mut replacement = config.clone();
        replacement.enabled = false;
        replacement.validate()?;
        if replacement.job.label == record.config.job.label
            && replacement.scope == record.config.scope
        {
            bail!("the new Label or Scope must differ from the old one");
        }

        let lock = self.lock()?;
        lock.ensure_current(self)?;
        let current = self.match_record(record, lock.identity)?;
        let old_path = self.path_for_label(&current.config.job.label);
        let new_path = self.path_for_label(&replacement.job.label);
        let renamed = current.config.job.label != replacement.job.label;
        if renamed {
            match fs::symlink_metadata(&new_path) {
                Ok(_) => bail!("destination YAML {} is occupied", new_path.display()),
                Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
                Err(error) => {
                    return Err(error).with_context(|| format!("checking {}", new_path.display()));
                }
            }
        }

        let staged = self.stage(&replacement)?;
        let staged_metadata = staged.as_file().metadata()?;
        lock.ensure_current(self)?;
        retire(&current.config).context("disabling the old job")?;
        lock.ensure_current(self)?;
        self.match_record(record, lock.identity)?;

        if !renamed {
            self.replace_current(&staged, &new_path, record, lock.identity)?;
            sync_directory(&self.directory)?;
            return Ok(());
        }

        // The hard link publishes the destination without replacing an entry created after
        // the early occupancy check. The source stays in place until retirement is verified.
        publish_new(&staged, &new_path)
            .with_context(|| format!("creating destination YAML {}", new_path.display()))?;
        sync_directory(&self.directory)?;
        if let Err(error) = self.match_record(record, lock.identity) {
            return Err(rollback_destination(&new_path, &staged_metadata, error));
        }
        if let Err(error) = remove_if_same(&old_path, &record.snapshot, lock.identity) {
            return Err(rollback_destination(&new_path, &staged_metadata, error));
        }
        sync_directory(&self.directory)?;
        Ok(())
    }

    /// Retires a current job before removing its YAML file.
    pub fn delete(
        &self,
        record: &Record,
        retire: impl FnOnce(&Config) -> Result<()>,
    ) -> Result<()> {
        let lock = self.lock()?;
        lock.ensure_current(self)?;
        let current = self.match_record(record, lock.identity)?;
        retire(&current.config).context("disabling the job before deletion")?;
        lock.ensure_current(self)?;
        self.match_record(record, lock.identity)?;
        let path = self.path_for_label(&current.config.job.label);
        remove_if_same(&path, &record.snapshot, lock.identity)
            .with_context(|| format!("removing YAML {}", path.display()))?;
        sync_directory(&self.directory)?;
        Ok(())
    }

    fn ensure_created_directory(&self) -> Result<()> {
        match create_private_directory(&self.directory) {
            Ok(()) => {}
            Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => {}
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
                if let Some(parent) = self.directory.parent() {
                    fs::create_dir_all(parent)?;
                }
                match create_private_directory(&self.directory) {
                    Ok(()) => {}
                    Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => {}
                    Err(error) => return Err(error.into()),
                }
            }
            Err(error) => return Err(error.into()),
        }
        self.check_directory()?;
        Ok(())
    }

    fn check_directory(&self) -> Result<Metadata> {
        let metadata = fs::symlink_metadata(&self.directory)
            .with_context(|| format!("checking job directory {}", self.directory.display()))?;
        if !metadata.is_dir() || metadata.mode() & 0o022 != 0 {
            bail!(
                "job directory {} must be a real directory not writable by group or others",
                self.directory.display()
            );
        }
        Ok(metadata)
    }

    fn lock(&self) -> Result<DirectoryLock> {
        let before = self.check_directory()?;
        let file = File::open(&self.directory)
            .with_context(|| format!("opening job directory {}", self.directory.display()))?;
        let opened = file.metadata()?;
        if !same_directory(&before, &opened) {
            bail!("job directory changed while opening its lock");
        }
        // SAFETY: flock only inspects the live descriptor owned by `file`.
        let result = unsafe {
            libc::flock(
                std::os::fd::AsRawFd::as_raw_fd(&file),
                libc::LOCK_EX | libc::LOCK_NB,
            )
        };
        if result != 0 {
            return Err(std::io::Error::last_os_error()).with_context(|| {
                format!("could not lock job directory {}", self.directory.display())
            });
        }
        let locked = file.metadata()?;
        if !same_directory(&opened, &locked) {
            bail!("job directory changed while acquiring its lock");
        }
        Ok(DirectoryLock {
            file,
            identity: identity(&locked),
        })
    }

    fn load(&self, label: &str, directory_identity: DirectoryIdentity) -> Result<Record> {
        job::validate_label(label)?;
        let path = self.path_for_label(label);
        let before = fs::symlink_metadata(&path)
            .with_context(|| format!("reading YAML {}", path.display()))?;
        if !before.is_file() || before.mode() & 0o022 != 0 {
            bail!("YAML must be a regular file not writable by group or others");
        }
        let mut file = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
            .open(&path)
            .with_context(|| format!("opening YAML {} without following links", path.display()))?;
        let opened = file.metadata()?;
        if !same_file(&before, &opened) || opened.mode() & 0o022 != 0 {
            bail!("YAML changed while opening");
        }
        let mut bytes = Vec::new();
        file.read_to_end(&mut bytes)?;
        let after_open = file.metadata()?;
        let after_path = fs::symlink_metadata(&path)?;
        if !same_file(&opened, &after_open) || !same_file(&after_open, &after_path) {
            bail!("YAML changed while loading");
        }
        let config = decode_yaml(&bytes)?;
        if config.job.label != label {
            bail!("Label {:?} does not match the filename", config.job.label);
        }
        config.validate()?;
        let digest: [u8; 32] = Sha256::digest(&bytes).into();
        Ok(Record {
            config,
            snapshot: snapshot(directory_identity, &after_open, digest),
        })
    }

    fn match_record(
        &self,
        record: &Record,
        directory_identity: DirectoryIdentity,
    ) -> Result<Record> {
        let saved = &record.snapshot;
        if saved.directory_device != directory_identity.device
            || saved.directory_inode != directory_identity.inode
        {
            bail!("job changed on disk. Reload YAML and retry");
        }
        let current = self.load(&record.config.job.label, directory_identity)?;
        if saved != &current.snapshot || record.config != current.config {
            bail!("job changed on disk. Reload YAML and retry");
        }
        Ok(current)
    }

    fn stage(&self, config: &Config) -> Result<NamedTempFile> {
        let yaml = serde_yaml_ng::to_string(config).context("encoding job YAML")?;
        let mut staged = NamedTempFile::new_in(&self.directory)
            .with_context(|| format!("staging YAML in {}", self.directory.display()))?;
        staged
            .as_file()
            .set_permissions(fs::Permissions::from_mode(YAML_MODE))?;
        staged.write_all(yaml.as_bytes())?;
        staged.as_file().sync_all()?;
        Ok(staged)
    }

    fn path_for_label(&self, label: &str) -> PathBuf {
        self.directory.join(format!("{label}.yaml"))
    }
    fn replace_current(
        &self,
        staged: &NamedTempFile,
        destination: &Path,
        record: &Record,
        directory_identity: DirectoryIdentity,
    ) -> Result<()> {
        let expected = &record.snapshot;
        if expected.directory_device != directory_identity.device
            || expected.directory_inode != directory_identity.inode
            || !path_matches_snapshot(destination, expected)
        {
            bail!("job changed on disk. Reload YAML and retry");
        }
        fs::rename(staged.path(), destination)
            .with_context(|| format!("atomically replacing YAML {}", destination.display()))?;
        Ok(())
    }
}

struct DirectoryLock {
    file: File,
    identity: DirectoryIdentity,
}

impl DirectoryLock {
    fn ensure_current(&self, store: &Store) -> Result<()> {
        let metadata = store.check_directory()?;
        if identity(&metadata) != self.identity {
            bail!("job directory changed while an operation was in progress");
        }
        let opened = self.file.metadata()?;
        if identity(&opened) != self.identity {
            bail!("locked job directory changed while an operation was in progress");
        }
        Ok(())
    }
}

impl Drop for DirectoryLock {
    fn drop(&mut self) {
        // SAFETY: the descriptor remains valid for the duration of this method.
        unsafe {
            libc::flock(std::os::fd::AsRawFd::as_raw_fd(&self.file), libc::LOCK_UN);
        }
    }
}

fn decode_yaml(bytes: &[u8]) -> Result<Config> {
    let source = std::str::from_utf8(bytes).context("YAML is not valid UTF-8")?;
    let mut documents = serde_yaml_ng::Deserializer::from_str(source);
    let Some(document) = documents.next() else {
        bail!("expected one YAML document");
    };
    let value = UniqueJsonValue::deserialize(document)?.0;
    if documents.next().is_some() {
        bail!("expected one YAML document");
    }
    serde_json::from_value(value).context("decoding job YAML")
}

/// Converts YAML to JSON while rejecting duplicate keys at every mapping depth.
struct UniqueJsonValue(Value);

impl<'de> Deserialize<'de> for UniqueJsonValue {
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: Deserializer<'de>,
    {
        deserializer.deserialize_any(UniqueJsonVisitor)
    }
}

struct UniqueJsonVisitor;

impl<'de> de::Visitor<'de> for UniqueJsonVisitor {
    type Value = UniqueJsonValue;

    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter.write_str("a YAML value supported by the job schema")
    }

    fn visit_bool<E: de::Error>(self, value: bool) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::Bool(value)))
    }

    fn visit_i64<E: de::Error>(self, value: i64) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::Number(Number::from(value))))
    }

    fn visit_u64<E: de::Error>(self, value: u64) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::Number(Number::from(value))))
    }

    fn visit_f64<E>(self, value: f64) -> std::result::Result<Self::Value, E>
    where
        E: de::Error,
    {
        Number::from_f64(value)
            .map(Value::Number)
            .map(UniqueJsonValue)
            .ok_or_else(|| E::custom("non-finite numbers are not supported"))
    }

    fn visit_str<E: de::Error>(self, value: &str) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::String(value.to_owned())))
    }

    fn visit_string<E: de::Error>(self, value: String) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::String(value)))
    }

    fn visit_none<E: de::Error>(self) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::Null))
    }

    fn visit_unit<E: de::Error>(self) -> std::result::Result<Self::Value, E> {
        Ok(UniqueJsonValue(Value::Null))
    }

    fn visit_seq<A>(self, mut sequence: A) -> std::result::Result<Self::Value, A::Error>
    where
        A: de::SeqAccess<'de>,
    {
        let mut values = Vec::new();
        while let Some(value) = sequence.next_element::<UniqueJsonValue>()? {
            values.push(value.0);
        }
        Ok(UniqueJsonValue(Value::Array(values)))
    }

    fn visit_map<A>(self, mut mapping: A) -> std::result::Result<Self::Value, A::Error>
    where
        A: de::MapAccess<'de>,
    {
        let mut values = Map::new();
        let mut seen = HashSet::new();
        while let Some(key) = mapping.next_key::<UniqueJsonValue>()? {
            let Value::String(key) = key.0 else {
                return Err(de::Error::custom("expected a string mapping key"));
            };
            if !seen.insert(key.clone()) {
                return Err(de::Error::custom(format!("duplicate YAML key {key:?}")));
            }
            let value = mapping.next_value::<UniqueJsonValue>()?;
            values.insert(key, value.0);
        }
        Ok(UniqueJsonValue(Value::Object(values)))
    }
}

fn snapshot(directory: DirectoryIdentity, metadata: &Metadata, digest: [u8; 32]) -> Snapshot {
    Snapshot {
        directory_device: directory.device,
        directory_inode: directory.inode,
        device: metadata.dev(),
        inode: metadata.ino(),
        mode: metadata.mode(),
        size: metadata.len(),
        modified_seconds: metadata.mtime(),
        modified_nanoseconds: metadata.mtime_nsec(),
        digest,
    }
}

fn identity(metadata: &Metadata) -> DirectoryIdentity {
    DirectoryIdentity {
        device: metadata.dev(),
        inode: metadata.ino(),
    }
}

fn same_directory(left: &Metadata, right: &Metadata) -> bool {
    left.is_dir()
        && right.is_dir()
        && left.dev() == right.dev()
        && left.ino() == right.ino()
        && left.mode() & 0o022 == 0
        && right.mode() & 0o022 == 0
}

fn same_file(left: &Metadata, right: &Metadata) -> bool {
    left.is_file()
        && right.is_file()
        && left.dev() == right.dev()
        && left.ino() == right.ino()
        && left.mode() == right.mode()
        && left.len() == right.len()
        && left.mtime() == right.mtime()
        && left.mtime_nsec() == right.mtime_nsec()
}

fn publish_new(staged: &NamedTempFile, destination: &Path) -> Result<()> {
    fs::hard_link(staged.path(), destination).map_err(|error| {
        if error.kind() == std::io::ErrorKind::AlreadyExists {
            anyhow::anyhow!("destination already exists: {}", destination.display())
        } else {
            error.into()
        }
    })
}

fn remove_if_same(
    path: &Path,
    expected: &Snapshot,
    directory_identity: DirectoryIdentity,
) -> Result<()> {
    if expected.directory_device != directory_identity.device
        || expected.directory_inode != directory_identity.inode
        || !path_matches_snapshot(path, expected)
    {
        bail!("original YAML changed during the operation");
    }
    fs::remove_file(path)?;
    Ok(())
}

fn path_matches_snapshot(path: &Path, expected: &Snapshot) -> bool {
    let Ok(metadata) = fs::symlink_metadata(path) else {
        return false;
    };
    if !metadata.is_file()
        || metadata.dev() != expected.device
        || metadata.ino() != expected.inode
        || metadata.mode() != expected.mode
        || metadata.len() != expected.size
        || metadata.mtime() != expected.modified_seconds
        || metadata.mtime_nsec() != expected.modified_nanoseconds
    {
        return false;
    }
    sha256_path(path, &metadata).is_ok_and(|digest| digest == expected.digest)
}

fn sha256_path(path: &Path, before: &Metadata) -> Result<[u8; 32]> {
    let mut file = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(path)?;
    let opened = file.metadata()?;
    if !same_file(before, &opened) {
        bail!("YAML changed while opening for a snapshot check");
    }
    let mut digest = Sha256::new();
    let mut buffer = [0u8; 8192];
    loop {
        let count = file.read(&mut buffer)?;
        if count == 0 {
            break;
        }
        digest.update(&buffer[..count]);
    }
    let after_file = file.metadata()?;
    let after_path = fs::symlink_metadata(path)?;
    if !same_file(&opened, &after_file) || !same_file(&after_file, &after_path) {
        bail!("YAML changed while calculating its snapshot");
    }
    Ok(digest.finalize().into())
}

fn rollback_destination(
    destination: &Path,
    staged: &Metadata,
    cause: anyhow::Error,
) -> anyhow::Error {
    match fs::symlink_metadata(destination) {
        Ok(current) if same_file(staged, &current) => match fs::remove_file(destination) {
            Ok(()) => cause.context("rolled back destination YAML after source changed"),
            Err(rollback) => cause.context(format!(
                "source changed and destination rollback failed ({rollback})"
            )),
        },
        Ok(_) => cause.context("source changed and replacement destination was left untouched"),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
            cause.context("source changed and destination was already removed")
        }
        Err(error) => cause.context(format!(
            "source changed and destination rollback failed ({error})"
        )),
    }
}

fn sync_directory(directory: &Path) -> Result<()> {
    File::open(directory)?.sync_all()?;
    Ok(())
}

fn create_private_directory(path: &Path) -> std::io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.mode(0o700);
    builder.create(path)
}

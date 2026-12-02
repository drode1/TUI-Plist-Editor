use std::{
    fs,
    os::unix::fs::{PermissionsExt, symlink},
    path::{Path, PathBuf},
};

use plist_editor_core::{
    job::{self, Config, Job, Scope},
    store::{Record, Store},
};
use serde_json::{Value, json};

fn config(label: &str) -> Config {
    Config {
        scope: Scope::UserAgent,
        enabled: false,
        job: Job {
            label: label.to_owned(),
            program_arguments: vec!["/usr/bin/true".to_owned()],
            ..Job::default()
        },
    }
}

fn store_at(root: &Path) -> Store {
    Store::new(root, Some(root))
}

fn job_path(root: &Path, label: &str) -> PathBuf {
    root.join("tui-plist-editor").join(format!("{label}.yaml"))
}

fn records(store: &Store) -> Vec<Record> {
    let (records, warnings) = store.list();
    assert!(
        warnings.is_empty(),
        "unexpected storage warnings: {warnings:?}"
    );
    records
}

fn replace_file(path: &Path, contents: &[u8]) {
    let temp = path.with_extension("external");
    fs::write(&temp, contents).unwrap();
    fs::set_permissions(&temp, fs::Permissions::from_mode(0o600)).unwrap();
    fs::rename(temp, path).unwrap();
}

#[test]
fn saving_an_unchanged_record_preserves_original_yaml_bytes() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.original");
    store.create(&cfg).unwrap();
    let file = job_path(root.path(), &cfg.job.label);
    let original = b"# handwritten job\nscope: user-agent\nenabled: false\njob:\n  Label: 'com.example.original'\n  ProgramArguments: ['/usr/bin/true', '01', '']\n";
    replace_file(&file, original);
    let record = records(&store).pop().unwrap();
    store.save(&record, &record.config).unwrap();
    assert_eq!(fs::read(file).unwrap(), original);
}

#[test]
fn validates_reverse_dns_paths_trigger_shapes_and_scope() {
    for label in ["com.example.task", "a.b-c.9z"] {
        job::validate_label(label).unwrap();
    }
    for label in [
        "",
        "com",
        "Com.example.task",
        "com..task",
        "com.example.",
        "a_b.example",
    ] {
        assert!(job::validate_label(label).is_err(), "accepted {label:?}");
    }
    for path in ["/", "/usr/bin/true", "/private/var/log/job.log"] {
        job::validate_path(path).unwrap();
    }
    for path in [
        "",
        "relative",
        "~/bin/job",
        "/a//b",
        "/a/./b",
        "/a/../b",
        "/a/",
    ] {
        assert!(job::validate_path(path).is_err(), "accepted {path:?}");
    }

    let mut cfg = config("com.example.task");
    cfg.job.start_calendar_interval = Some(json!({"Minute": 0, "Hour": 9}));
    cfg.job.keep_alive = Some(json!({"PathState": {"/tmp/ready": true}}));
    cfg.validate().unwrap();

    cfg.job.start_calendar_interval = Some(json!([{"Weekday": 7}, {"Month": 13}]));
    assert!(cfg.validate().is_err());
    for invalid in [json!({"Hours": 0}), json!({"Minute": 1.5})] {
        cfg.job.start_calendar_interval = Some(invalid);
        assert!(cfg.validate().is_err());
    }
    cfg.job.start_calendar_interval = None;
    cfg.job.start_interval = Some(0);
    assert!(cfg.validate().is_err());
    cfg.job.start_interval = None;
    cfg.job
        .environment_variables
        .insert("A=B".to_owned(), String::new());
    assert!(cfg.validate().is_err());
    cfg.job.environment_variables.clear();
    cfg.job.start_calendar_interval = Some(Value::Null);
    assert!(cfg.validate().is_err());
    cfg.job.start_calendar_interval = None;
    cfg.job.keep_alive = Some(json!({"UnknownCondition": true}));
    assert!(cfg.validate().is_err());

    cfg.job.keep_alive = None;
    cfg.scope = Scope::Daemon;
    cfg.job.user_name = "service-user".to_owned();
    cfg.validate().unwrap();
    cfg.scope = Scope::GlobalAgent;
    assert!(cfg.validate().is_err());
}

#[test]
fn plist_contains_escaped_payload_and_exact_ownership_marker() {
    let mut cfg = config("com.example.task");
    cfg.job
        .program_arguments
        .push("<hello & goodbye>".to_owned());
    cfg.job
        .environment_variables
        .insert("A".to_owned(), "B&C".to_owned());
    cfg.job.start_calendar_interval = Some(json!({"Minute": 0, "Hour": 9}));
    cfg.job.keep_alive = Some(json!(false));
    let xml = job::plist(&cfg, 501, None).unwrap();
    assert!(xml.contains("<!-- tui-plist-editor:501:user-agent:com.example.task -->\n"));
    assert!(xml.contains("<string>&lt;hello &amp; goodbye&gt;</string>"));
    assert!(xml.contains("<string>B&amp;C</string>"));
    assert!(xml.contains("<integer>0</integer>"));
    assert!(xml.contains("<false/>"));
    assert!(job::owns_plist(xml.as_bytes(), &cfg, 501));
    assert!(!job::owns_plist(xml.as_bytes(), &cfg, 502));
    cfg.scope = Scope::Daemon;
    assert!(!job::owns_plist(xml.as_bytes(), &cfg, 501));
    cfg.scope = Scope::UserAgent;
    cfg.job.label = "com.example.other".to_owned();
    assert!(!job::owns_plist(xml.as_bytes(), &cfg, 501));
}

#[test]
fn plist_emits_all_launchd_fields_with_correct_string_and_scalar_types() {
    let mut cfg = config("com.example.my--task");
    cfg.scope = Scope::Daemon;
    cfg.job.display_name = "Backup & Sync".to_owned();
    cfg.job.program_arguments = vec![
        "/usr/bin/true".to_owned(),
        "space & <tag>".to_owned(),
        String::new(),
        "строка\nстрока".to_owned(),
    ];
    cfg.job.working_directory = "/private/var".to_owned();
    cfg.job.environment_variables = [
        ("A".to_owned(), String::new()),
        ("Z".to_owned(), "<&>".to_owned()),
    ]
    .into_iter()
    .collect();
    cfg.job.start_calendar_interval = Some(json!([
        {"Hour": 0, "Minute": 0},
        {"Weekday": 7, "Month": 12, "Day": 30}
    ]));
    cfg.job.start_interval = Some(300);
    cfg.job.run_at_load = true;
    cfg.job.keep_alive = Some(json!({
        "SuccessfulExit": false,
        "Crashed": true,
        "PathState": {"/private/var/run": true},
        "OtherJobEnabled": {"com.example.other": false}
    }));
    cfg.job.watch_paths = vec!["/private/var/state".to_owned()];
    cfg.job.queue_directories = vec!["/private/var/queue".to_owned()];
    cfg.job.standard_out_path = "/private/var/log/example.out".to_owned();
    cfg.job.standard_error_path = "/private/var/log/example.err".to_owned();
    cfg.job.user_name = "_www".to_owned();
    cfg.job.group_name = "wheel".to_owned();

    let xml = job::plist(&cfg, 501, None).unwrap();
    let launcher_xml = job::plist(&cfg, 501, Some(Path::new("/private/var/launcher"))).unwrap();
    let launcher_position = launcher_xml
        .find("<string>/private/var/launcher</string>")
        .unwrap();
    let program_position = launcher_xml.find("<string>/usr/bin/true</string>").unwrap();
    assert!(launcher_position < program_position);
    for fragment in [
        "<!-- tui-plist-editor:501:daemon:com.example.my__task -->",
        "<string>space &amp; &lt;tag&gt;</string>",
        "<string></string>",
        "<string>строка\nстрока</string>",
        "<key>WorkingDirectory</key>",
        "<key>EnvironmentVariables</key>",
        "<string>&lt;&amp;&gt;</string>",
        "<key>StartCalendarInterval</key>",
        "<key>StartInterval</key>",
        "<integer>300</integer>",
        "<key>RunAtLoad</key>",
        "<key>SuccessfulExit</key>",
        "<key>Crashed</key>",
        "<key>PathState</key>",
        "<key>OtherJobEnabled</key>",
        "<key>WatchPaths</key>",
        "<key>QueueDirectories</key>",
        "<key>StandardOutPath</key>",
        "<key>StandardErrorPath</key>",
        "<key>UserName</key>",
        "<key>GroupName</key>",
    ] {
        assert!(
            xml.contains(fragment),
            "missing plist fragment {fragment:?}"
        );
    }
    assert!(
        !xml.contains("DisplayName"),
        "DisplayName is launcher metadata, not a plist key"
    );
}

#[test]
fn validates_display_name_filename_constraints() {
    let mut cfg = config("com.example.task");
    for name in ["", "Ежедневная проверка", "Backup & Sync"] {
        cfg.job.display_name = name.to_owned();
        cfg.validate().unwrap();
    }
    let too_long = "я".repeat(128);
    for name in [
        "../outside",
        ".hidden",
        "dir/name",
        "name:part",
        " leading",
        "trailing ",
        "two\nlines",
        too_long.as_str(),
    ] {
        cfg.job.display_name = name.to_owned();
        assert!(cfg.validate().is_err(), "accepted DisplayName {name:?}");
    }
}

#[test]
fn uses_absolute_xdg_config_home_and_falls_back_for_relative_values() {
    let home = tempfile::tempdir().unwrap();
    let xdg = home.path().join("custom-config");
    let absolute = Store::new(home.path(), Some(&xdg));
    absolute.create(&config("com.example.absolute")).unwrap();
    assert!(
        xdg.join("tui-plist-editor/com.example.absolute.yaml")
            .is_file()
    );

    let relative = Store::new(home.path(), Some(Path::new("relative")));
    relative.create(&config("com.example.relative")).unwrap();
    assert!(
        home.path()
            .join(".config/tui-plist-editor/com.example.relative.yaml")
            .is_file()
    );

    let absent = Store::new(home.path(), None);
    absent.create(&config("com.example.absent")).unwrap();
    assert!(
        home.path()
            .join(".config/tui-plist-editor/com.example.absent.yaml")
            .is_file()
    );
}

#[test]
fn creates_and_updates_private_yaml_without_changing_identity() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();

    let path = job_path(root.path(), &cfg.job.label);
    assert_eq!(
        fs::metadata(&path).unwrap().permissions().mode() & 0o777,
        0o600
    );
    let record = records(&store).remove(0);
    let mut updated = cfg.clone();
    updated.job.program_arguments.push("--safe".to_owned());
    store.save(&record, &updated).unwrap();
    assert_eq!(records(&store)[0].config, updated);
    let saved = records(&store).remove(0);
    let mut changed_scope = updated.clone();
    changed_scope.scope = Scope::GlobalAgent;
    assert!(store.save(&saved, &changed_scope).is_err());
    let mut renamed = updated.clone();
    renamed.job.label = "com.example.renamed".to_owned();
    assert!(store.save(&saved, &renamed).is_err());
    assert_eq!(records(&store)[0].config, updated);

    assert!(
        store.create(&cfg).is_err(),
        "create replaced an existing record"
    );
}

#[test]
fn roundtrips_boolean_looking_and_other_yaml_argv_strings() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let mut go_config = config("com.example.go-strings");
    go_config.job.program_arguments = vec![
        "/usr/bin/true".to_owned(),
        "true".to_owned(),
        "false".to_owned(),
        "null".to_owned(),
        "~".to_owned(),
        "001".to_owned(),
        "yes".to_owned(),
        "on".to_owned(),
        "2026-12-02".to_owned(),
    ];
    store.create(&go_config).unwrap();
    let path = job_path(root.path(), &go_config.job.label);
    fs::write(
        &path,
        r#"scope: user-agent
enabled: false
job:
  Label: com.example.go-strings
  ProgramArguments:
    - /usr/bin/true
    - "true"
    - "false"
    - "null"
    - "~"
    - "001"
    - "yes"
    - "on"
    - "2026-12-02"
"#,
    )
    .unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();

    let mut serde_config = config("com.example.serde-strings");
    serde_config.job.program_arguments = go_config.job.program_arguments.clone();
    store.create(&serde_config).unwrap();
    let loaded = records(&store);
    assert_eq!(
        loaded
            .iter()
            .find(|record| record.config.job.label == go_config.job.label)
            .unwrap()
            .config,
        go_config
    );
    assert_eq!(
        loaded
            .iter()
            .find(|record| record.config.job.label == serde_config.job.label)
            .unwrap()
            .config,
        serde_config
    );
}

#[test]
fn move_can_change_scope_at_the_same_label_and_always_saves_disabled() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);
    let mut replacement = cfg.clone();
    replacement.scope = Scope::GlobalAgent;
    replacement.enabled = true;
    let mut calls = 0;

    store
        .move_job(&record, &replacement, |retired| {
            calls += 1;
            assert_eq!(retired, &cfg);
            Ok(())
        })
        .unwrap();
    assert_eq!(calls, 1);
    let saved = records(&store).remove(0).config;
    assert_eq!(saved.scope, Scope::GlobalAgent);
    assert!(!saved.enabled);
}

#[test]
fn directory_lock_blocks_mutations_for_the_full_callback() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.old");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);

    store
        .set_enabled(&record, true, |_| {
            assert!(
                store.create(&config("com.example.nested")).is_err(),
                "a nested writer bypassed the directory lock"
            );
            Ok(())
        })
        .unwrap();

    let record = records(&store).remove(0);
    let mut replacement = record.config.clone();
    replacement.job.label = "com.example.new".to_owned();
    store
        .move_job(&record, &replacement, |_| {
            assert!(
                store.set_enabled(&record, false, |_| Ok(())).is_err(),
                "a nested apply bypassed the retirement lock"
            );
            Ok(())
        })
        .unwrap();
    assert_eq!(records(&store)[0].config.job.label, "com.example.new");
}

#[test]
fn delete_preserves_yaml_on_retirement_failure_and_removes_it_after_success() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);
    let path = job_path(root.path(), &cfg.job.label);

    assert!(
        store
            .delete(&record, |_| anyhow::bail!("retirement failed"))
            .is_err()
    );
    assert!(path.is_file(), "failed retirement removed its YAML");

    let mut calls = 0;
    store
        .delete(&record, |retired| {
            calls += 1;
            assert_eq!(retired, &cfg);
            Ok(())
        })
        .unwrap();
    assert_eq!(calls, 1);
    assert!(!path.exists(), "successful deletion left its YAML behind");
}

#[test]
fn rejects_modified_records_and_stale_snapshots_before_callbacks() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);

    let mut modified = record.clone();
    modified.config.scope = Scope::Daemon;
    let mut called = false;
    assert!(
        store
            .delete(&modified, |_| {
                called = true;
                Ok(())
            })
            .is_err()
    );
    assert!(!called, "a modified record reached the retirement callback");

    let mut changed = cfg.clone();
    changed.enabled = true;
    store.save(&record, &changed).unwrap();
    let mut called = false;
    assert!(
        store
            .set_enabled(&record, false, |_| {
                called = true;
                Ok(())
            })
            .is_err()
    );
    assert!(!called, "a stale record reached the apply callback");
}

#[test]
fn rechecks_snapshot_after_apply_and_preserves_external_replacement() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);
    let path = job_path(root.path(), &cfg.job.label);
    let foreign = b"external writer owns this replacement\n";

    let result = store.set_enabled(&record, true, |_| {
        replace_file(&path, foreign);
        Ok(())
    });
    assert!(
        result.is_err(),
        "apply overwrote a YAML replaced during its callback"
    );
    assert_eq!(fs::read(path).unwrap(), foreign);
}

#[test]
fn detects_same_inode_yaml_edits_even_when_size_and_mtime_are_restored() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.task");
    store.create(&cfg).unwrap();
    let path = job_path(root.path(), &cfg.job.label);
    let original = format!("{}# original\n", fs::read_to_string(&path).unwrap());
    fs::write(&path, &original).unwrap();
    let record = records(&store).remove(0);
    let before = fs::metadata(&path).unwrap();

    let changed = original.replace("# original", "# modified");
    assert_eq!(changed.len(), original.len());
    fs::write(&path, &changed).unwrap();
    fs::OpenOptions::new()
        .write(true)
        .open(&path)
        .unwrap()
        .set_times(fs::FileTimes::new().set_modified(before.modified().unwrap()))
        .unwrap();

    let mut called = false;
    assert!(
        store
            .delete(&record, |_| {
                called = true;
                Ok(())
            })
            .is_err()
    );
    assert!(!called, "retired YAML after an undetected content edit");
    assert_eq!(fs::read(path).unwrap().as_slice(), changed.as_bytes());
}

#[test]
fn move_rejects_source_replacement_during_retirement() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.old");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);
    let mut replacement = cfg.clone();
    replacement.job.label = "com.example.new".to_owned();
    replacement.enabled = true;
    let old_path = job_path(root.path(), &cfg.job.label);
    let new_path = job_path(root.path(), &replacement.job.label);
    let foreign = b"external replacement must remain untouched\n";

    let result = store.move_job(&record, &replacement, |_| {
        replace_file(&old_path, foreign);
        Ok(())
    });
    assert!(result.is_err(), "move accepted a replaced source");
    assert_eq!(fs::read(old_path).unwrap(), foreign);
    assert!(
        !new_path.exists(),
        "failed move left its staged destination published"
    );
}

#[test]
fn move_rejects_occupied_destinations_and_retirement_failure_without_data_loss() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let cfg = config("com.example.old");
    store.create(&cfg).unwrap();
    let record = records(&store).remove(0);
    let mut replacement = cfg.clone();
    replacement.job.label = "com.example.new".to_owned();
    let old_path = job_path(root.path(), &cfg.job.label);
    let original_yaml = fs::read(&old_path).unwrap();
    let new_path = job_path(root.path(), &replacement.job.label);
    let foreign = b"destination created during retire\n";

    assert!(
        store
            .move_job(&record, &replacement, |_| {
                replace_file(&new_path, foreign);
                Ok(())
            })
            .is_err()
    );
    assert_eq!(fs::read(&old_path).unwrap(), original_yaml);
    assert_eq!(fs::read(&new_path).unwrap(), foreign);

    fs::remove_file(&new_path).unwrap();
    let result = store.move_job(&record, &replacement, |_| anyhow::bail!("retire denied"));
    assert!(result.is_err());
    assert_eq!(records(&store)[0].config, cfg);
    assert!(!new_path.exists());
}

#[test]
fn strict_yaml_rejects_duplicates_unknown_fields_multiple_documents_and_mismatch() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    let valid = serde_yaml_ng::to_string(&config("com.example.good")).unwrap();
    store.create(&config("com.example.good")).unwrap();

    let duplicate = valid.replacen("scope: user-agent", "scope: user-agent\nscope: daemon", 1);
    replace_file(
        &job_path(root.path(), "com.example.duplicate"),
        duplicate.as_bytes(),
    );
    let unknown = valid.replace("enabled: false", "enabled: false\nextra: true");
    replace_file(
        &job_path(root.path(), "com.example.unknown"),
        unknown.as_bytes(),
    );

    let non_string_key = valid.replace(
        "  ProgramArguments:",
        "  EnvironmentVariables:\n    1: invalid\n  ProgramArguments:",
    );
    replace_file(
        &job_path(root.path(), "com.example.nonstring"),
        non_string_key.as_bytes(),
    );
    replace_file(
        &job_path(root.path(), "com.example.multiple"),
        format!("{valid}---\nother: document\n").as_bytes(),
    );
    replace_file(
        &job_path(root.path(), "com.example.mismatch"),
        valid
            .replace("com.example.good", "com.example.other")
            .as_bytes(),
    );

    let (records, warnings) = store.list();
    assert_eq!(records.len(), 1);
    assert_eq!(records[0].config.job.label, "com.example.good");
    assert_eq!(
        warnings.len(),
        5,
        "each malformed file should have a diagnostic: {warnings:?}"
    );
    for (fixture, expected) in [
        ("duplicate", "duplicate"),
        ("unknown", "unknown field"),
        ("nonstring", "string mapping key"),
        ("multiple", "one YAML document"),
        ("mismatch", "does not match"),
    ] {
        let filename = format!("com.example.{fixture}.yaml");
        let prefix = format!("{filename:?}: ");
        let diagnostic = warnings
            .iter()
            .find_map(|warning| warning.strip_prefix(&prefix));
        assert!(
            diagnostic.is_some_and(|detail| detail.contains(expected)),
            "{filename}: expected {expected:?}, got {diagnostic:?}"
        );
    }
}

#[test]
fn refuses_symlinks_group_writable_files_and_unsafe_directories() {
    let root = tempfile::tempdir().unwrap();
    let store = store_at(root.path());
    fs::create_dir(root.path().join("tui-plist-editor")).unwrap();
    fs::set_permissions(
        root.path().join("tui-plist-editor"),
        fs::Permissions::from_mode(0o700),
    )
    .unwrap();
    let link_target = root.path().join("target.yaml");
    fs::write(
        &link_target,
        serde_yaml_ng::to_string(&config("com.example.linked")).unwrap(),
    )
    .unwrap();
    symlink(&link_target, job_path(root.path(), "com.example.linked")).unwrap();
    let writable = job_path(root.path(), "com.example.writable");
    fs::write(
        &writable,
        serde_yaml_ng::to_string(&config("com.example.writable")).unwrap(),
    )
    .unwrap();
    fs::set_permissions(&writable, fs::Permissions::from_mode(0o620)).unwrap();
    let (records, warnings) = store.list();
    assert!(records.is_empty());
    assert_eq!(warnings.len(), 2);

    fs::set_permissions(
        root.path().join("tui-plist-editor"),
        fs::Permissions::from_mode(0o770),
    )
    .unwrap();
    let (records, warnings) = store.list();
    assert!(records.is_empty());
    assert_eq!(warnings.len(), 1);
    assert!(warnings[0].contains("not writable by group or others"));
}

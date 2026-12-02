use std::{collections::BTreeMap, fmt, path::Path};

use anyhow::{Result, bail};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{Map, Value};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Scope {
    #[default]
    UserAgent,
    GlobalAgent,
    Daemon,
}

impl fmt::Display for Scope {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::UserAgent => "user-agent",
            Self::GlobalAgent => "global-agent",
            Self::Daemon => "daemon",
        })
    }
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Config {
    pub scope: Scope,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub job: Job,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Job {
    #[serde(rename = "Label")]
    pub label: String,
    #[serde(rename = "DisplayName", skip_serializing_if = "String::is_empty")]
    pub display_name: String,
    #[serde(rename = "ProgramArguments")]
    pub program_arguments: Vec<String>,
    #[serde(rename = "WorkingDirectory", skip_serializing_if = "String::is_empty")]
    pub working_directory: String,
    #[serde(
        rename = "EnvironmentVariables",
        skip_serializing_if = "BTreeMap::is_empty"
    )]
    pub environment_variables: BTreeMap<String, String>,
    #[serde(
        default,
        rename = "StartCalendarInterval",
        deserialize_with = "deserialize_calendar",
        skip_serializing_if = "calendar_is_absent"
    )]
    pub start_calendar_interval: Option<Value>,
    #[serde(rename = "StartInterval", skip_serializing_if = "Option::is_none")]
    pub start_interval: Option<i64>,
    #[serde(rename = "RunAtLoad", skip_serializing_if = "is_false")]
    pub run_at_load: bool,
    #[serde(rename = "KeepAlive", skip_serializing_if = "Option::is_none")]
    pub keep_alive: Option<Value>,
    #[serde(rename = "WatchPaths", skip_serializing_if = "Vec::is_empty")]
    pub watch_paths: Vec<String>,
    #[serde(rename = "QueueDirectories", skip_serializing_if = "Vec::is_empty")]
    pub queue_directories: Vec<String>,
    #[serde(rename = "StandardOutPath", skip_serializing_if = "String::is_empty")]
    pub standard_out_path: String,
    #[serde(rename = "StandardErrorPath", skip_serializing_if = "String::is_empty")]
    pub standard_error_path: String,
    #[serde(rename = "UserName", skip_serializing_if = "String::is_empty")]
    pub user_name: String,
    #[serde(rename = "GroupName", skip_serializing_if = "String::is_empty")]
    pub group_name: String,
}

fn is_false(value: &bool) -> bool {
    !value
}

fn calendar_is_absent(value: &Option<Value>) -> bool {
    match value {
        None => true,
        Some(Value::Array(entries)) => entries.is_empty(),
        Some(_) => false,
    }
}

fn deserialize_calendar<'de, D>(deserializer: D) -> std::result::Result<Option<Value>, D::Error>
where
    D: Deserializer<'de>,
{
    Value::deserialize(deserializer).map(Some)
}

impl Config {
    pub fn validate_identity(&self) -> Result<()> {
        validate_label(&self.job.label)
    }

    pub fn validate(&self) -> Result<()> {
        self.validate_identity()?;
        let job = &self.job;
        validate_display_name(&job.display_name)?;

        let Some(executable) = job.program_arguments.first() else {
            bail!("ProgramArguments: enter an executable");
        };
        validate_path(executable)
            .map_err(|error| anyhow::anyhow!("ProgramArguments[0]: {error}"))?;
        for (index, argument) in job.program_arguments.iter().enumerate().skip(1) {
            if !xml_string(argument) {
                bail!("ProgramArguments[{index}]: invalid characters");
            }
        }

        for (field, path) in [
            ("WorkingDirectory", job.working_directory.as_str()),
            ("StandardOutPath", job.standard_out_path.as_str()),
            ("StandardErrorPath", job.standard_error_path.as_str()),
        ] {
            if !path.is_empty() {
                validate_path(path).map_err(|error| anyhow::anyhow!("{field}: {error}"))?;
            }
        }
        for (field, paths) in [
            ("WatchPaths", &job.watch_paths),
            ("QueueDirectories", &job.queue_directories),
        ] {
            for (index, path) in paths.iter().enumerate() {
                validate_path(path)
                    .map_err(|error| anyhow::anyhow!("{field}[{index}]: {error}"))?;
            }
        }

        for (name, value) in &job.environment_variables {
            if name.is_empty()
                || name.contains('=')
                || name.chars().any(char::is_control)
                || !xml_string(name)
            {
                bail!("EnvironmentVariables: invalid name {name:?}");
            }
            if !xml_string(value) {
                bail!("EnvironmentVariables[{name:?}]: invalid characters");
            }
        }
        if job.start_interval.is_some_and(|interval| interval <= 0) {
            bail!("StartInterval: a positive number of seconds is required");
        }
        if let Some(calendar) = &job.start_calendar_interval {
            validate_calendar(calendar)?;
        }
        if let Some(keep_alive) = &job.keep_alive {
            validate_keep_alive(keep_alive)?;
        }

        if self.scope != Scope::Daemon && (!job.user_name.is_empty() || !job.group_name.is_empty())
        {
            bail!("UserName and GroupName are only available for daemon");
        }
        for account in [&job.user_name, &job.group_name] {
            if !xml_string(account)
                || account.chars().any(|character| {
                    character.is_whitespace()
                        || character.is_control()
                        || matches!(character, ':' | '/')
                })
            {
                bail!("UserName and GroupName must be short account names");
            }
        }
        Ok(())
    }
}

pub fn validate_label(label: &str) -> Result<()> {
    if label.len() <= 249
        && label.contains('.')
        && label.split('.').all(|part| {
            !part.is_empty()
                && part.len() <= 63
                && part.as_bytes()[0].is_ascii_alphanumeric()
                && part.as_bytes()[part.len() - 1].is_ascii_alphanumeric()
                && part
                    .bytes()
                    .all(|byte| byte.is_ascii_lowercase() || byte.is_ascii_digit() || byte == b'-')
        })
    {
        Ok(())
    } else {
        bail!("Label: enter a lowercase reverse-DNS identifier (for example, com.example.task)")
    }
}

/// Accepts literal absolute paths without redundant separators or dot segments.
pub fn validate_path(path: &str) -> Result<()> {
    if !path.starts_with('/')
        || path != "/"
            && path
                .split('/')
                .skip(1)
                .any(|component| component.is_empty() || component == "." || component == "..")
    {
        bail!("an absolute path without ~, extra /, . or .. is required");
    }
    if path.chars().any(char::is_control) || !xml_string(path) {
        bail!("path contains invalid characters");
    }
    Ok(())
}

fn validate_display_name(name: &str) -> Result<()> {
    if name.is_empty() {
        return Ok(());
    }
    if name.len() > 255
        || name.trim() != name
        || name.starts_with('.')
        || name.chars().any(|character| matches!(character, '/' | ':'))
        || name.chars().any(char::is_control)
        || !xml_string(name)
    {
        bail!(
            "DisplayName: enter a filename up to 255 bytes without /, :, control characters, a leading dot or spaces at the ends"
        );
    }
    Ok(())
}

fn validate_calendar(value: &Value) -> Result<()> {
    match value {
        Value::Object(calendar) => validate_calendar_mapping(calendar, 1),
        Value::Array(calendars) => {
            for (index, calendar) in calendars.iter().enumerate() {
                let Value::Object(calendar) = calendar else {
                    bail!(
                        "StartCalendarInterval[{}]: a mapping is required",
                        index + 1
                    );
                };
                validate_calendar_mapping(calendar, index + 1)?;
            }
            Ok(())
        }
        _ => bail!("StartCalendarInterval: expected a mapping or an array of mappings"),
    }
}

fn validate_calendar_mapping(calendar: &Map<String, Value>, index: usize) -> Result<()> {
    for (name, value) in calendar {
        let (minimum, maximum) = match name.as_str() {
            "Minute" => (0, 59),
            "Hour" => (0, 23),
            "Day" => (1, 31),
            "Weekday" => (0, 7),
            "Month" => (1, 12),
            _ => bail!("StartCalendarInterval: unknown field {name:?}"),
        };
        let integer = value
            .as_i64()
            .or_else(|| value.as_u64().and_then(|number| i64::try_from(number).ok()));
        if !integer.is_some_and(|number| (minimum..=maximum).contains(&number)) {
            bail!("StartCalendarInterval[{index}].{name}: allowed range is {minimum}-{maximum}");
        }
    }
    Ok(())
}

fn validate_keep_alive(value: &Value) -> Result<()> {
    match value {
        Value::Bool(_) => Ok(()),
        Value::Object(conditions) => {
            for (name, value) in conditions {
                match name.as_str() {
                    "SuccessfulExit" | "Crashed" => {
                        if !value.is_boolean() {
                            bail!("KeepAlive.{name}: a boolean is required");
                        }
                    }
                    "PathState" | "OtherJobEnabled" => {
                        let Value::Object(entries) = value else {
                            bail!("KeepAlive.{name}: a mapping of booleans is required");
                        };
                        for (key, flag) in entries {
                            if !flag.is_boolean() {
                                bail!("KeepAlive.{name}: expected a string key and a boolean");
                            }
                            if name == "PathState" {
                                validate_path(key).map_err(|error| {
                                    anyhow::anyhow!("KeepAlive.PathState[{key:?}]: {error}")
                                })?;
                            } else if key.trim().is_empty() || !xml_string(key) {
                                bail!("KeepAlive.OtherJobEnabled: invalid Label {key:?}");
                            }
                        }
                    }
                    _ => bail!("KeepAlive: unknown field {name:?}"),
                }
            }
            Ok(())
        }
        _ => bail!("KeepAlive: expected a boolean or a mapping of conditions"),
    }
}

fn xml_string(value: &str) -> bool {
    value.chars().all(|character| {
        let codepoint = character as u32;
        !(codepoint < 0x20 && !matches!(character, '\t' | '\n' | '\r'))
            && !matches!(codepoint, 0xfffe | 0xffff)
    })
}

/// Renders the launchd property list as XML with an application ownership marker.
pub fn plist(config: &Config, uid: u32, launcher: Option<&Path>) -> Result<String> {
    config.validate()?;
    if let Some(launcher) = launcher {
        let launcher = launcher
            .to_str()
            .ok_or_else(|| anyhow::anyhow!("launcher path is not valid UTF-8"))?;
        validate_path(launcher)?;
    }

    let job = &config.job;
    let mut output = String::new();
    output.push_str("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n");
    output.push_str("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n");
    output.push_str("<!-- tui-plist-editor:");
    output.push_str(&uid.to_string());
    output.push(':');
    output.push_str(&config.scope.to_string());
    output.push(':');
    output.push_str(&job.label.replace('-', "_"));
    output.push_str(" -->\n<plist version=\"1.0\">\n");
    open_tag(&mut output, 0, "dict");
    string_field(&mut output, 1, "Label", &job.label);
    key(&mut output, 1, "ProgramArguments");
    open_tag(&mut output, 1, "array");
    if let Some(launcher) = launcher {
        string_value(
            &mut output,
            2,
            launcher.to_str().expect("validated UTF-8 launcher"),
        );
    }
    for argument in &job.program_arguments {
        string_value(&mut output, 2, argument);
    }
    close_tag(&mut output, 1, "array");
    string_field(&mut output, 1, "WorkingDirectory", &job.working_directory);

    if !job.environment_variables.is_empty() {
        key(&mut output, 1, "EnvironmentVariables");
        open_tag(&mut output, 1, "dict");
        for (name, value) in &job.environment_variables {
            text_tag(&mut output, 2, "key", name);
            text_tag(&mut output, 2, "string", value);
        }
        close_tag(&mut output, 1, "dict");
    }
    if let Some(calendar) = &job.start_calendar_interval {
        if !matches!(calendar, Value::Array(entries) if entries.is_empty()) {
            write_calendar(&mut output, calendar);
        }
    }
    if let Some(interval) = job.start_interval {
        integer_field(&mut output, 1, "StartInterval", interval);
    }
    if job.run_at_load {
        key(&mut output, 1, "RunAtLoad");
        empty_tag(&mut output, 1, "true");
    }
    if let Some(keep_alive) = &job.keep_alive {
        write_keep_alive(&mut output, keep_alive);
    }
    list_field(&mut output, 1, "WatchPaths", &job.watch_paths);
    list_field(&mut output, 1, "QueueDirectories", &job.queue_directories);
    string_field(&mut output, 1, "StandardOutPath", &job.standard_out_path);
    string_field(
        &mut output,
        1,
        "StandardErrorPath",
        &job.standard_error_path,
    );
    string_field(&mut output, 1, "UserName", &job.user_name);
    string_field(&mut output, 1, "GroupName", &job.group_name);
    close_tag(&mut output, 0, "dict");
    output.push_str("</plist>\n");
    Ok(output)
}

/// Returns true only when the exact generated header and identity marker match.
pub fn owns_plist(data: &[u8], config: &Config, uid: u32) -> bool {
    let mut prefix = String::from(
        "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<!-- tui-plist-editor:",
    );
    prefix.push_str(&uid.to_string());
    prefix.push(':');
    prefix.push_str(&config.scope.to_string());
    prefix.push(':');
    prefix.push_str(&config.job.label.replace('-', "_"));
    prefix.push_str(" -->\n");
    data.starts_with(prefix.as_bytes())
}

fn write_calendar(output: &mut String, value: &Value) {
    key(output, 1, "StartCalendarInterval");
    match value {
        Value::Object(calendar) => write_calendar_mapping(output, 1, calendar),
        Value::Array(calendars) if calendars.len() > 1 => {
            open_tag(output, 1, "array");
            for calendar in calendars {
                if let Value::Object(calendar) = calendar {
                    write_calendar_mapping(output, 2, calendar);
                }
            }
            close_tag(output, 1, "array");
        }
        Value::Array(calendars) => {
            if let Some(Value::Object(calendar)) = calendars.first() {
                write_calendar_mapping(output, 1, calendar);
            } else {
                open_tag(output, 1, "dict");
                close_tag(output, 1, "dict");
            }
        }
        _ => unreachable!("configuration was validated"),
    }
}

fn write_calendar_mapping(output: &mut String, indent: usize, calendar: &Map<String, Value>) {
    open_tag(output, indent, "dict");
    for name in ["Minute", "Hour", "Day", "Weekday", "Month"] {
        if let Some(value) = calendar.get(name) {
            let integer = value
                .as_i64()
                .or_else(|| value.as_u64().and_then(|number| i64::try_from(number).ok()))
                .expect("calendar was validated");
            integer_field(output, indent + 1, name, integer);
        }
    }
    close_tag(output, indent, "dict");
}

fn write_keep_alive(output: &mut String, value: &Value) {
    match value {
        Value::Bool(true) => {
            key(output, 1, "KeepAlive");
            empty_tag(output, 1, "true");
        }
        Value::Bool(false) => {
            key(output, 1, "KeepAlive");
            empty_tag(output, 1, "false");
        }
        Value::Object(conditions) => {
            key(output, 1, "KeepAlive");
            open_tag(output, 1, "dict");
            for name in ["SuccessfulExit", "Crashed"] {
                if let Some(Value::Bool(value)) = conditions.get(name) {
                    key(output, 2, name);
                    empty_tag(output, 2, if *value { "true" } else { "false" });
                }
            }
            for name in ["PathState", "OtherJobEnabled"] {
                if let Some(Value::Object(entries)) = conditions.get(name) {
                    if !entries.is_empty() {
                        key(output, 2, name);
                        open_tag(output, 2, "dict");
                        let mut keys: Vec<_> = entries.keys().collect();
                        keys.sort_unstable();
                        for entry in keys {
                            if let Some(Value::Bool(value)) = entries.get(entry) {
                                text_tag(output, 3, "key", entry);
                                empty_tag(output, 3, if *value { "true" } else { "false" });
                            }
                        }
                        close_tag(output, 2, "dict");
                    }
                }
            }
            close_tag(output, 1, "dict");
        }
        _ => unreachable!("configuration was validated"),
    }
}

fn string_field(output: &mut String, indent: usize, name: &str, value: &str) {
    if !value.is_empty() {
        text_tag(output, indent, "key", name);
        text_tag(output, indent, "string", value);
    }
}

fn integer_field(output: &mut String, indent: usize, name: &str, value: i64) {
    text_tag(output, indent, "key", name);
    text_tag(output, indent, "integer", &value.to_string());
}

fn list_field(output: &mut String, indent: usize, name: &str, values: &[String]) {
    if values.is_empty() {
        return;
    }
    key(output, indent, name);
    open_tag(output, indent, "array");
    for value in values {
        string_value(output, indent + 1, value);
    }
    close_tag(output, indent, "array");
}

fn key(output: &mut String, indent: usize, value: &str) {
    text_tag(output, indent, "key", value);
}

fn string_value(output: &mut String, indent: usize, value: &str) {
    text_tag(output, indent, "string", value);
}

fn text_tag(output: &mut String, indent: usize, tag: &str, value: &str) {
    indentation(output, indent);
    output.push('<');
    output.push_str(tag);
    output.push('>');
    escape_xml(output, value);
    output.push_str("</");
    output.push_str(tag);
    output.push_str(">\n");
}

fn empty_tag(output: &mut String, indent: usize, tag: &str) {
    indentation(output, indent);
    output.push('<');
    output.push_str(tag);
    output.push_str("/>\n");
}

fn open_tag(output: &mut String, indent: usize, tag: &str) {
    indentation(output, indent);
    output.push('<');
    output.push_str(tag);
    output.push_str(">\n");
}

fn close_tag(output: &mut String, indent: usize, tag: &str) {
    indentation(output, indent);
    output.push_str("</");
    output.push_str(tag);
    output.push_str(">\n");
}

fn indentation(output: &mut String, indent: usize) {
    for _ in 0..indent {
        output.push_str("  ");
    }
}

fn escape_xml(output: &mut String, value: &str) {
    for character in value.chars() {
        output.push_str(match character {
            '&' => "&amp;",
            '<' => "&lt;",
            '>' => "&gt;",
            _ => {
                output.push(character);
                continue;
            }
        });
    }
}

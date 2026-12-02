use anyhow::{Result, bail};
use std::env;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Lang {
    #[default]
    En,
    Ru,
}
impl Lang {
    pub fn text<'a>(self, en: &'a str, ru: &'a str) -> &'a str {
        if self == Self::Ru { ru } else { en }
    }
    fn detect() -> Self {
        let locale = ["LC_ALL", "LC_MESSAGES", "LANG"]
            .into_iter()
            .find_map(|k| env::var(k).ok().filter(|v| !v.is_empty()))
            .unwrap_or_default();
        if locale
            .split(['-', '_', '.', '@'])
            .next()
            .is_some_and(|tag| tag.eq_ignore_ascii_case("ru"))
        {
            Self::Ru
        } else {
            Self::En
        }
    }
}

pub fn cli() -> Result<Option<Lang>> {
    const APP: &str = "tui-plist-editor";
    let mut args = env::args_os().skip(1);
    let mut lang = Lang::detect();
    let (mut help, mut version) = (false, false);
    while let Some(arg) = args.next() {
        let arg = arg
            .to_str()
            .ok_or_else(|| anyhow::anyhow!("Invalid argument"))?;
        match arg {
            "--lang" | "-lang" => {
                lang = parse_lang(args.next().as_deref().and_then(|s| s.to_str()))?
            }
            _ if arg.starts_with("--lang=") => lang = parse_lang(arg.strip_prefix("--lang="))?,
            "--help" | "-help" | "-h" => help = true,
            "--version" | "-version" => version = true,
            _ => bail!(
                "{}: {arg}",
                lang.text("Unexpected argument", "Неизвестный аргумент")
            ),
        }
    }
    if help {
        println!(
            "{APP}: {}\n{APP} [--lang en|ru] [--help | --version]",
            lang.text(
                "Manage launchd jobs in the terminal on Apple Silicon Macs",
                "Управление заданиями launchd в терминале на Mac с Apple Silicon"
            )
        );
    } else if version {
        let version = option_env!("RELEASE_VERSION")
            .unwrap_or(include_str!("../../../VERSION"))
            .trim();
        println!("{APP} v{version}");
    } else {
        return Ok(Some(lang));
    }
    Ok(None)
}
fn parse_lang(value: Option<&str>) -> Result<Lang> {
    match value {
        Some("ru") => Ok(Lang::Ru),
        Some("en") => Ok(Lang::En),
        _ => bail!("--lang: en | ru"),
    }
}

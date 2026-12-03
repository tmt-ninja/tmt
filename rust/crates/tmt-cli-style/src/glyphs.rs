//! Whether marks draw as Unicode or as their ASCII fallback. One owner for the
//! whole process: the locale's character set, never a surface's own choice.

use std::sync::OnceLock;

/// The glyph capability marks are drawn for; independent of color and `NO_COLOR`.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Glyphs {
    #[default]
    Unicode,
    Ascii,
}

impl Glyphs {
    /// From this process's locale; see [`Self::from_locale`].
    pub fn from_env() -> Self {
        let read = |name| std::env::var(name).ok();
        Self::from_locale(
            read("LC_ALL").as_deref(),
            read("LC_CTYPE").as_deref(),
            read("LANG").as_deref(),
        )
    }

    /// The effective character locale is the first non-empty of `LC_ALL`,
    /// `LC_CTYPE` and `LANG`, as POSIX resolves it. ASCII when it is set and is
    /// not UTF-8, which includes `C` and `POSIX`; Unicode when none is set.
    pub fn from_locale(lc_all: Option<&str>, lc_ctype: Option<&str>, lang: Option<&str>) -> Self {
        let Some(locale) = [lc_all, lc_ctype, lang]
            .into_iter()
            .flatten()
            .find(|value| !value.is_empty())
        else {
            return Self::Unicode;
        };
        let charset = locale
            .split_once('.')
            .map(|(_, rest)| rest.split('@').next().unwrap_or_default())
            .unwrap_or_default()
            .to_ascii_lowercase();
        if matches!(charset.as_str(), "utf-8" | "utf8") {
            Self::Unicode
        } else {
            Self::Ascii
        }
    }

    /// [`Self::from_env`], read once for the process.
    pub fn current() -> Self {
        static CURRENT: OnceLock<Glyphs> = OnceLock::new();
        *CURRENT.get_or_init(Self::from_env)
    }
}

#[cfg(test)]
mod tests {
    use super::Glyphs::{self, Ascii, Unicode};

    #[test]
    fn the_first_set_locale_decides_and_only_utf_8_keeps_unicode() {
        for (lc_all, lc_ctype, lang, glyphs) in [
            (None, None, None, Unicode),
            (Some(""), Some(""), Some(""), Unicode),
            (None, None, Some("en_US.UTF-8"), Unicode),
            (None, None, Some("C.utf8"), Unicode),
            (None, None, Some("de_DE.UTF-8@euro"), Unicode),
            (None, None, Some("C"), Ascii),
            (None, None, Some("POSIX"), Ascii),
            (None, None, Some("en_US"), Ascii),
            (None, None, Some("en_US.ISO-8859-1"), Ascii),
            (Some("C"), None, Some("en_US.UTF-8"), Ascii),
            (Some(""), Some("C"), Some("en_US.UTF-8"), Ascii),
            (None, Some("en_US.UTF-8"), Some("C"), Unicode),
            (Some("en_US.UTF-8"), Some("C"), Some("C"), Unicode),
        ] {
            assert_eq!(
                Glyphs::from_locale(lc_all, lc_ctype, lang),
                glyphs,
                "{lc_all:?} {lc_ctype:?} {lang:?}"
            );
        }
    }
}

//! Owner-triggered, bounded acquisition of one esm.sh package. Rendering never uses this module.
use std::{
    io::{self, Read},
    time::{Duration, Instant},
};
use ureq::tls::{RootCerts, TlsConfig};

pub(crate) const PATH: &str = "/api/design-libraries/intake";
const ORIGIN: &str = "https://esm.sh";
const FLAGS: &str = "?bundle&external=react,react-dom&target=es2022";
const DEADLINE: Duration = Duration::from_secs(4);
const STUB_BYTES: usize = 4096;
const MODULE_BYTES: usize = 256 * 1024;

#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct IntakeRequest {
    package: String,
    version: String,
}

#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct IntakeSource {
    package: String,
    version: String,
    source_url: String,
    source: String,
}

#[derive(Debug, PartialEq, Eq)]
pub(crate) enum IntakeError {
    InvalidPackage,
    Deadline,
    Unavailable,
    Redirect,
    InvalidStub,
    InvalidBody,
    TooLarge,
}

impl IntakeError {
    pub(crate) fn code(&self) -> &'static str {
        match self {
            Self::InvalidPackage => "invalid-package",
            Self::Deadline => "intake-deadline",
            Self::Unavailable => "package-unavailable",
            Self::Redirect => "intake-redirect",
            Self::InvalidStub => "unsupported-package-entry",
            Self::InvalidBody => "invalid-package-body",
            Self::TooLarge => "package-too-large",
        }
    }
}

fn name_part(part: &str) -> bool {
    matches!(part.as_bytes().first(), Some(b'a'..=b'z' | b'0'..=b'9'))
        && part
            .bytes()
            .all(|b| matches!(b, b'a'..=b'z' | b'0'..=b'9' | b'.' | b'-' | b'_'))
}

fn exact_version(version: &str) -> bool {
    let (base, prerelease) = version
        .split_once('-')
        .map_or((version, None), |(base, rest)| (base, Some(rest)));
    let mut numbers = base.split('.');
    let number = |part: &str| {
        !part.is_empty()
            && part.bytes().all(|b| b.is_ascii_digit())
            && (part.len() == 1 || !part.starts_with('0'))
    };
    (0..3).all(|_| numbers.next().is_some_and(number))
        && numbers.next().is_none()
        && prerelease.is_none_or(|value| {
            value.split('.').all(|part| {
                !part.is_empty()
                    && part.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
                    && (!part.bytes().all(|b| b.is_ascii_digit()) || number(part))
            })
        })
}

impl IntakeRequest {
    fn exact_name(&self) -> Result<String, IntakeError> {
        let valid_name = match self.package.strip_prefix('@') {
            Some(scoped) => scoped
                .split_once('/')
                .is_some_and(|(scope, name)| name_part(scope) && name_part(name)),
            None => name_part(&self.package),
        };
        if !valid_name
            || self.package.len() > 214
            || self.version.len() > 64
            || !exact_version(&self.version)
        {
            return Err(IntakeError::InvalidPackage);
        }
        Ok(format!("{}@{}", self.package, self.version))
    }
}

/// The documented entry may repeat the same module for its default export. Every reference must
/// name the one terminal file for this package, so arbitrary response text cannot select a URL.
fn stub_path<'a>(entry: &'a str, exact: &str) -> Result<&'a str, IntakeError> {
    let mut lines = entry.lines().map(str::trim).filter(|line| !line.is_empty());
    let first = lines.next().ok_or(IntakeError::InvalidStub)?;
    let export = if first.starts_with("/* esm.sh - ") && first.ends_with(" */") {
        lines.next().ok_or(IntakeError::InvalidStub)?
    } else {
        first
    };
    let path = export
        .strip_prefix("export * from \"")
        .and_then(|line| line.strip_suffix("\";"))
        .ok_or(IntakeError::InvalidStub)?;
    if let Some(default) = lines.next() {
        if default
            .strip_prefix("export { default } from \"")
            .and_then(|line| line.strip_suffix("\";"))
            != Some(path)
            || lines.next().is_some()
        {
            return Err(IntakeError::InvalidStub);
        }
    }
    let tail = path
        .strip_prefix('/')
        .and_then(|rest| rest.strip_prefix(exact))
        .and_then(|rest| rest.strip_prefix('/'))
        .ok_or(IntakeError::InvalidStub)?;
    let (selector, tail) = tail.split_once('/').ok_or(IntakeError::InvalidStub)?;
    if !selector.strip_prefix("X-").is_some_and(|flags| {
        !flags.is_empty()
            && flags.len() <= 128
            && flags
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    }) {
        return Err(IntakeError::InvalidStub);
    }
    let stem = tail
        .strip_prefix("es2022/")
        .and_then(|file| file.strip_suffix(".bundle.mjs"))
        .ok_or(IntakeError::InvalidStub)?;
    if !name_part(stem) || stem.contains("..") {
        return Err(IntakeError::InvalidStub);
    }
    Ok(path)
}

fn remaining(deadline: Instant) -> Result<Duration, IntakeError> {
    deadline
        .checked_duration_since(Instant::now())
        .filter(|remaining| !remaining.is_zero())
        .ok_or(IntakeError::Deadline)
}

fn body(mut reader: impl Read, limit: usize) -> Result<String, IntakeError> {
    let mut bytes = Vec::new();
    reader
        .by_ref()
        .take((limit + 1) as u64)
        .read_to_end(&mut bytes)
        .map_err(|error| {
            if error.kind() == io::ErrorKind::TimedOut {
                IntakeError::Deadline
            } else {
                IntakeError::InvalidBody
            }
        })?;
    if bytes.len() > limit {
        return Err(IntakeError::TooLarge);
    }
    String::from_utf8(bytes)
        .ok()
        .filter(|text| !text.is_empty())
        .ok_or(IntakeError::InvalidBody)
}

fn check_status(status: u16) -> Result<(), IntakeError> {
    match status {
        200 => Ok(()),
        300..=399 => Err(IntakeError::Redirect),
        _ => Err(IntakeError::Unavailable),
    }
}

fn download(
    request: IntakeRequest,
    deadline: Instant,
    mut get: impl FnMut(&str, Instant, usize) -> Result<String, IntakeError>,
) -> Result<IntakeSource, IntakeError> {
    let exact = request.exact_name()?;
    let source_url = format!("{ORIGIN}/{exact}{FLAGS}");
    remaining(deadline)?;
    let entry = get(&source_url, deadline, STUB_BYTES)?;
    let path = stub_path(&entry, &exact)?;
    remaining(deadline)?;
    let source = get(&format!("{ORIGIN}{path}"), deadline, MODULE_BYTES)?;
    remaining(deadline)?;
    Ok(IntakeSource {
        package: request.package,
        version: request.version,
        source_url,
        source,
    })
}

// Unit tests inject the two replies into download(); no test changes the release origin or TLS.
pub(crate) fn fetch(request: IntakeRequest) -> Result<IntakeSource, IntakeError> {
    let deadline = Instant::now() + DEADLINE;
    let agent: ureq::Agent = ureq::Agent::config_builder()
        .https_only(true)
        .proxy(None)
        .max_redirects(0)
        .http_status_as_error(false)
        .user_agent("TMT Colab")
        .tls_config(
            TlsConfig::builder()
                .root_certs(RootCerts::PlatformVerifier)
                .build(),
        )
        .build()
        .into();
    download(request, deadline, |url, deadline, limit| {
        let mut response = agent
            .get(url)
            .header("Accept", "application/javascript")
            .config()
            .timeout_global(Some(remaining(deadline)?))
            .build()
            .call()
            .map_err(|error| match error {
                ureq::Error::Timeout(_) => IntakeError::Deadline,
                _ => IntakeError::Unavailable,
            })?;
        check_status(response.status().as_u16())?;
        if !response
            .headers()
            .get("Content-Type")
            .and_then(|value| value.to_str().ok())
            .and_then(|value| value.split(';').next())
            .is_some_and(|mime| matches!(mime.trim(), "application/javascript" | "text/javascript"))
        {
            return Err(IntakeError::InvalidBody);
        }
        body(response.body_mut().as_reader(), limit)
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn clsx() -> IntakeRequest {
        IntakeRequest {
            package: "clsx".to_owned(),
            version: "2.1.1".to_owned(),
        }
    }

    #[test]
    fn design_library_fetch_uses_one_deadline_for_versioned_stub_and_payload() {
        let deadline = Instant::now() + DEADLINE;
        let mut requests = Vec::new();
        let result = download(clsx(), deadline, |url, bound, limit| {
            assert_eq!(bound, deadline);
            requests.push(url.to_owned());
            match limit {
                STUB_BYTES => Ok(include_str!(
                    "../../../contracts/vectors/design-library-intake/clsx.entry.mjs"
                )
                .to_owned()),
                MODULE_BYTES => Ok(include_str!(
                    "../../../contracts/vectors/design-library-intake/clsx.module.mjs"
                )
                .to_owned()),
                _ => panic!("unexpected byte limit"),
            }
        })
        .unwrap();
        assert_eq!(
            requests,
            [
                format!("https://esm.sh/clsx@2.1.1{FLAGS}"),
                "https://esm.sh/clsx@2.1.1/X-ZXJlYWN0LHJlYWN0LWRvbQ/es2022/clsx.bundle.mjs"
                    .to_owned(),
            ]
        );
        assert_eq!(result.source_url, requests[0]);
        assert!(result.source.contains("as clsx"));
    }

    #[test]
    fn design_library_fetch_refuses_body_deadline_and_nonlocal_entry() {
        assert_eq!(check_status(302), Err(IntakeError::Redirect));
        assert_eq!(body(&b"abc"[..], 2), Err(IntakeError::TooLarge));
        assert_eq!(body(&[0xff][..], 2), Err(IntakeError::InvalidBody));
        assert!(matches!(
            download(clsx(), Instant::now(), |_, _, _| panic!("deadline expired")),
            Err(IntakeError::Deadline)
        ));
        for path in [
            "https://example.test/second.mjs",
            "//esm.sh/clsx@2.1.1/X-abc/es2022/clsx.bundle.mjs",
            "/clsx@2.1.1/X-abc/es2022/../clsx.bundle.mjs",
            "/clsx@2.1.1/X-abc/es2022/clsx.bundle.mjs?other",
            "/clsx@9.9.9/X-abc/es2022/clsx.bundle.mjs",
        ] {
            assert_eq!(
                stub_path(&format!("export * from \"{path}\";"), "clsx@2.1.1"),
                Err(IntakeError::InvalidStub)
            );
        }
        for version in ["latest", "1.2", "^1.2.3", "1.2.03", "1.2.3?raw", "1.2.3-"] {
            assert!(!exact_version(version), "{version}");
        }
        assert!(exact_version("1.2.3-rc.1"));
    }
}

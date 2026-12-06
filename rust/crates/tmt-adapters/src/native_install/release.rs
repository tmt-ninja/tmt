//! Release-index discovery, separate from cargo-dist archive and activation policy.

use super::{
    artifact, invalid,
    receipt::{GitHubProvenance, Provenance},
};
use semver::Version;
use serde_json::Value;
use std::{collections::BTreeMap, io, time::Instant};
use tmt_core::content_digest::{is_sha256, sha256};
use tmt_core::native_install::{Channel, OFFICIAL_REPOSITORY, PREVIOUS_REPOSITORY};

const POINTER_LIMIT: usize = 16 * 1024;
const RECORD_LIMIT: usize = 256 * 1024;
const MAX_SAFE_INTEGER: u64 = 9_007_199_254_740_991;
const MANIFEST_NAME: &str = "dist-manifest.json";
const RECORD_NAME: &str = "tmt-release-record.json";

fn index_url(repository: &str, path: &str) -> String {
    format!("https://raw.githubusercontent.com/{repository}/release-index/{path}")
}
fn release_url(repository: &str, path: &str) -> String {
    format!("https://github.com/{repository}/releases/download/{path}")
}

/// The official URL for `claimed` when it names the same file under the official repository or,
/// for records published before the rename, under the previous one. Bytes are always fetched
/// from the official URL and checked against the record's size and SHA-256.
fn official_url(claimed: &Value, url: &dyn Fn(&str) -> String) -> Option<String> {
    let official = url(OFFICIAL_REPOSITORY);
    (*claimed == official.as_str() || *claimed == url(PREVIOUS_REPOSITORY).as_str())
        .then_some(official)
}

const TARGETS: [&str; 3] = [
    "aarch64-apple-darwin",
    "aarch64-unknown-linux-musl",
    "x86_64-unknown-linux-musl",
];
use tmt_core::native_install::RETIRED_TARGET;

pub(super) struct DownloadedRelease {
    pub version: Version,
    pub manifest: Vec<u8>,
    pub archive: Vec<u8>,
    pub archive_name: String,
    pub provenance: Provenance,
    pub explicit_channel: bool,
}

impl DownloadedRelease {
    pub(super) fn upgrade_fingerprint(&self) -> io::Result<String> {
        match &self.provenance {
            Provenance::Release(provenance) => Ok(artifact::digest(
                &serde_json::to_vec(&(
                    provenance.release_id,
                    &provenance.manifest_sha256,
                    &artifact::digest(&self.archive),
                ))
                .map_err(io::Error::other)?,
            )),
            Provenance::Pr(provenance) => pr_upgrade_fingerprint(provenance),
        }
    }
}

pub(super) fn pr_upgrade_fingerprint(
    provenance: &super::pr_receipt::PrProvenance,
) -> io::Result<String> {
    Ok(artifact::digest(
        &serde_json::to_vec(&(
            &provenance.head_sha,
            &provenance.producer,
            &provenance.eligibility,
            &provenance.candidate,
        ))
        .map_err(io::Error::other)?,
    ))
}

struct Asset {
    name: String,
    url: String,
    size: usize,
    digest: String,
}
pub(super) struct ReleaseRecord {
    version: Version,
    release_id: u64,
    source_sha: String,
    manifest: Asset,
    archives: BTreeMap<String, Asset>,
}

pub(super) fn download_product(
    product: super::Product,
    channel: Channel,
    exact: Option<&Version>,
    target: &str,
    deadline: Instant,
    mut get: impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<DownloadedRelease> {
    download_product_observed(product, channel, exact, target, deadline, &mut get, &|_| {})
}

pub(super) fn preview_product(
    product: super::Product,
    target: &str,
    deadline: Instant,
    get: &mut impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<super::ReleasePreview> {
    let (record, version) = discover_latest(product, Channel::Alpha, deadline, get)?;
    let asset = record
        .archives
        .get(target)
        .ok_or_else(|| invalid("Unsupported release-index target."))?;
    Ok(super::ReleasePreview {
        version: version.to_string(),
        archive_bytes: asset.size as u64,
    })
}

pub(super) fn download_product_observed(
    product: super::Product,
    channel: Channel,
    exact: Option<&Version>,
    target: &str,
    deadline: Instant,
    mut get: impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
    progress: super::ProgressObserver<'_>,
) -> io::Result<DownloadedRelease> {
    let record = selected_record(product, channel, exact, deadline, &mut get)?;
    let selected = record
        .archives
        .get(target)
        .ok_or_else(|| invalid("Unsupported release-index target."))?;
    progress(super::ProgressEvent::Selected {
        version: &record.version.to_string(),
        archive_bytes: selected.size as u64,
    });
    let manifest = fetch_asset(
        &record.manifest,
        artifact::MANIFEST_LIMIT,
        deadline,
        &mut get,
    )?;
    let (archive_name, manifest_version) = artifact::select(product, &manifest, target)?;
    if manifest_version != record.version || archive_name != selected.name {
        return Err(invalid("Release index and cargo-dist manifest disagree."));
    }
    let archive = fetch_asset(selected, artifact::COMPRESSED_LIMIT, deadline, &mut get)?;
    progress(super::ProgressEvent::Downloaded);
    Ok(DownloadedRelease {
        explicit_channel: false,
        version: record.version,
        archive_name,
        archive,
        manifest,
        provenance: GitHubProvenance {
            release_id: record.release_id,
            manifest_sha256: record.manifest.digest,
        }
        .into(),
    })
}

/// Metadata only: authenticate the manifest, but never acquire the native archive.
pub(super) fn upgrade_metadata(
    product: super::Product,
    channel: Channel,
    exact: Option<&Version>,
    target: &str,
    deadline: Instant,
    get: &mut impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<UpgradeMetadata> {
    let record = selected_record(product, channel, exact, deadline, &mut *get)?;
    let selected = record
        .archives
        .get(target)
        .ok_or_else(|| invalid("Unsupported release-index target."))?;
    let manifest = fetch_asset(&record.manifest, artifact::MANIFEST_LIMIT, deadline, get)?;
    let (archive_name, version) = artifact::select(product, &manifest, target)?;
    if version != record.version || archive_name != selected.name {
        return Err(invalid("Release index and cargo-dist manifest disagree."));
    }
    Ok(UpgradeMetadata {
        version,
        archive_bytes: selected.size as u64,
        fingerprint: artifact::digest(
            &serde_json::to_vec(&(record.release_id, &record.manifest.digest, &selected.digest))
                .map_err(io::Error::other)?,
        ),
        identity: None,
        application_schema: super::manifest_application_schema(product, &manifest)
            .ok()
            .filter(|schema| schema.source_sha == record.source_sha),
    })
}

pub(super) struct UpgradeMetadata {
    pub version: Version,
    pub archive_bytes: u64,
    pub fingerprint: String,
    pub application_schema: Option<super::pr_catalog::ApplicationSchema>,
    pub identity: Option<tmt_core::native_install::PrCandidateIdentity>,
}

fn selected_record(
    product: super::Product,
    channel: Channel,
    exact: Option<&Version>,
    deadline: Instant,
    mut get: impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<ReleaseRecord> {
    if let Some(version) = exact {
        canonical_version(&version.to_string())?;
        let tag = format!("{}{version}", product.tag_prefix());
        let response = get(&release_url(OFFICIAL_REPOSITORY, &format!("{tag}/{RECORD_NAME}")), "application/json", RECORD_LIMIT, deadline)
            .map_err(|error| {
                if error.kind() == io::ErrorKind::NotFound {
                    io::Error::new(error.kind(), format!("{tag} cannot be installed directly. Omit --to to get the latest release. Nothing was changed."))
                } else {
                    io::Error::new(error.kind(), format!("Could not read {tag} on github.com: {error}. Nothing was changed."))
                }
            })?;
        parse_record(&response.body, product, channel, Some(version))
    } else {
        discover_latest(product, channel, deadline, &mut get).map(|(record, _)| record)
    }
}

/// One fixed channel pointer, then its size/hash-bound record; no API fallback.
pub(super) fn discover_latest(
    product: super::Product,
    channel: Channel,
    deadline: Instant,
    get: &mut impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<(ReleaseRecord, Version)> {
    let mut missing_pointer = false;
    let mut resolve = || {
        if !Channel::ALL.contains(&channel) {
            return Err(invalid("Published release channel required."));
        }
        let pointer = get(
            &index_url(
                OFFICIAL_REPOSITORY,
                &format!("channels/{}/{}.json", product.as_str(), channel.as_str()),
            ),
            "application/json",
            POINTER_LIMIT,
            deadline,
        )
        .inspect_err(|error| {
            missing_pointer = error.kind() == io::ErrorKind::NotFound;
        })?;
        let pointer: Value = super::pr_json::parse(&pointer.body, POINTER_LIMIT)?;
        let version = identity(&pointer, product, channel)?;
        if pointer["channel"] != channel.as_str().as_ref() {
            return Err(invalid("Release index channel mismatch."));
        }
        let tag = format!("{}{version}", product.tag_prefix());
        let url = &pointer["record"]["url"];
        if url.as_str().is_none() {
            return Err(invalid("Release index record URL missing."));
        }
        let by_release =
            |repository: &str| release_url(repository, &format!("{tag}/{RECORD_NAME}"));
        let by_index = |repository: &str| index_url(repository, &format!("records/{tag}.json"));
        let url: &dyn Fn(&str) -> String = if official_url(url, &by_release).is_some() {
            &by_release
        } else if official_url(url, &by_index).is_some() {
            &by_index
        } else {
            return Err(invalid("Release index record URL mismatch."));
        };
        let descriptor = descriptor(&pointer["record"], RECORD_NAME, url, RECORD_LIMIT)?;
        let bytes = fetch_asset(&descriptor, RECORD_LIMIT, deadline, get)?;
        let record = parse_record(&bytes, product, channel, Some(&version))?;
        Ok((record, version))
    };
    resolve().map_err(|error: io::Error| {
        let message = if missing_pointer {
            format!(
                "No published {} release in the {} channel yet. Nothing was changed.",
                product.as_str(),
                channel.as_str()
            )
        } else {
            format!("Could not check for {} updates on raw.githubusercontent.com: {error}. Nothing was changed.", product.as_str())
        };
        io::Error::new(error.kind(), message)
    })
}

fn canonical_version(text: &str) -> io::Result<Version> {
    let version: Version = text
        .parse()
        .map_err(|_| invalid("Release index requires a canonical stable or alpha version."))?;
    let alpha = version
        .pre
        .as_str()
        .strip_prefix("alpha.")
        .and_then(|part| part.parse::<u64>().ok());
    if version.to_string() != text
        || !version.build.is_empty()
        || [version.major, version.minor, version.patch]
            .iter()
            .any(|part| *part > MAX_SAFE_INTEGER)
        || (!version.pre.is_empty()
            && alpha.is_none_or(|part| {
                part > MAX_SAFE_INTEGER || version.pre.as_str() != format!("alpha.{part}")
            }))
    {
        return Err(invalid(
            "Release index requires a canonical stable or alpha version.",
        ));
    }
    Ok(version)
}

fn identity(value: &Value, product: super::Product, channel: Channel) -> io::Result<Version> {
    if !value.is_object() || value["schemaVersion"] != 1 {
        return Err(invalid(
            "Unsupported release-index schema; rerun install.sh",
        ));
    }
    let version = canonical_version(
        value["version"]
            .as_str()
            .ok_or_else(|| invalid("Release index version missing."))?,
    )?;
    if value["product"] != product.as_str()
        || !Channel::ALL.contains(&channel)
        || !channel.accepts(&version)
        || value["tag"] != format!("{}{version}", product.tag_prefix())
    {
        return Err(invalid(
            "Release index product, channel or tag/version mismatch.",
        ));
    }
    Ok(version)
}

fn descriptor(
    value: &Value,
    name: &str,
    url: &dyn Fn(&str) -> String,
    maximum: usize,
) -> io::Result<Asset> {
    let size = value["size"]
        .as_u64()
        .filter(|size| *size > 0 && *size <= maximum as u64)
        .ok_or_else(|| invalid("Release index asset size outside bounds."))?
        as usize;
    let digest = value["sha256"]
        .as_str()
        .filter(|hash| is_sha256(hash))
        .ok_or_else(|| invalid("Release index requires SHA-256."))?;
    let url = official_url(&value["url"], url)
        .filter(|_| value.is_object())
        .ok_or_else(|| invalid("Release index asset URL mismatch."))?;
    Ok(Asset {
        name: name.into(),
        url,
        size,
        digest: digest.into(),
    })
}

fn parse_record(
    bytes: &[u8],
    product: super::Product,
    channel: Channel,
    exact: Option<&Version>,
) -> io::Result<ReleaseRecord> {
    let record: Value = super::pr_json::parse(bytes, RECORD_LIMIT)?;
    let version = identity(&record, product, channel)?;
    if exact.is_some_and(|expected| *expected != version) {
        return Err(invalid("Release index record version mismatch."));
    }
    let release_id = record["releaseId"]
        .as_u64()
        .filter(|id| *id > 0 && *id <= MAX_SAFE_INTEGER)
        .ok_or_else(|| invalid("Invalid release index release ID."))?;
    let source_sha = record["sourceSha"]
        .as_str()
        .filter(|sha| {
            sha.len() == 40
                && sha
                    .bytes()
                    .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
        })
        .ok_or_else(|| invalid("Invalid release index source SHA."))?;
    let tag = format!("{}{version}", product.tag_prefix());
    let asset = |value: &Value, name: &str, limit| {
        if value["name"] != name {
            return Err(invalid("Release index asset name mismatch."));
        }
        descriptor(
            value,
            name,
            &|repository| release_url(repository, &format!("{tag}/{name}")),
            limit,
        )
    };
    let manifest = asset(&record["manifest"], MANIFEST_NAME, artifact::MANIFEST_LIMIT)?;
    let targets = || invalid("Release index requires the three supported native targets.");
    let entries = record["archives"].as_object().ok_or_else(targets)?;
    if entries
        .keys()
        .any(|key| key != RETIRED_TARGET && !TARGETS.contains(&key.as_str()))
    {
        return Err(targets());
    }
    let mut archives = BTreeMap::new();
    for target in TARGETS {
        let value = entries.get(target).ok_or_else(targets)?;
        let name = format!("{}-{target}.tar.gz", product.package());
        archives.insert(
            target.to_owned(),
            asset(value, &name, artifact::COMPRESSED_LIMIT)?,
        );
    }
    if let Some(retired) = entries.get(RETIRED_TARGET) {
        let name = format!("{}-{RETIRED_TARGET}.tar.gz", product.package());
        asset(retired, &name, artifact::COMPRESSED_LIMIT)?;
    }
    Ok(ReleaseRecord {
        version,
        release_id,
        source_sha: source_sha.into(),
        manifest,
        archives,
    })
}

fn fetch_asset(
    asset: &Asset,
    maximum: usize,
    deadline: Instant,
    get: &mut impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<Vec<u8>> {
    let host = if asset.url.starts_with(&index_url(OFFICIAL_REPOSITORY, "")) {
        "raw.githubusercontent.com"
    } else {
        "github.com"
    };
    let bytes = get(
        &asset.url,
        "application/octet-stream",
        asset.size.min(maximum),
        deadline,
    )
    .map_err(|error| {
        io::Error::new(
            error.kind(),
            format!("Could not download release bytes from {host}: {error}"),
        )
    })?
    .body;
    if bytes.len() != asset.size || sha256(&bytes) != asset.digest {
        return Err(invalid(
            "Downloaded bytes do not match the release index size and SHA-256.",
        ));
    }
    Ok(bytes)
}

/// Manifest schema remains authoritative; the index binds its release/source/bytes.
pub(super) fn schema_evidence(
    product: super::Product,
    target: &str,
    deadline: Instant,
    get: &mut impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response>,
) -> io::Result<super::pr_receipt::AlphaEvidence> {
    let (record, version) = discover_latest(product, Channel::Alpha, deadline, get)?;
    let manifest = fetch_asset(&record.manifest, artifact::MANIFEST_LIMIT, deadline, get)?;
    if artifact::select(product, &manifest, target)?.1 != version {
        return Err(invalid(
            "Alpha manifest version disagrees with the release index.",
        ));
    }
    let value: Value = super::pr_json::parse(&manifest, artifact::MANIFEST_LIMIT)?;
    let schema = value
        .get("tmt_application_schema")
        .ok_or_else(|| io::Error::other(tmt_core::native_install::SchemaError::Unknown))?;
    let schema: super::pr_catalog::ApplicationSchema = serde_json::from_value(schema.clone())
        .map_err(|_| io::Error::other(tmt_core::native_install::SchemaError::Unknown))?;
    schema.validate(product.as_str(), &record.source_sha)?;
    Ok(super::pr_receipt::AlphaEvidence {
        release_id: record.release_id,
        version: version.to_string(),
        manifest_sha256: record.manifest.digest,
        application_schema: schema,
    })
}

#[cfg(test)]
#[path = "release_tests.rs"]
mod release_tests;
#[cfg(test)]
pub(super) use release_tests::{
    PublishedNetwork, companion_fixture, indexed_download, indexed_routes, product_fixture,
    valid_fixture,
};

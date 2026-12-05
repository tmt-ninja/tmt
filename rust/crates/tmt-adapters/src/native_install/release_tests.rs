use super::artifact;
use flate2::{Compression, write::GzEncoder};
use serde_json::{Value, json};
use std::{
    collections::BTreeMap,
    io,
    time::{Duration, Instant},
};
use tar::{Builder, EntryType, Header};
use tmt_core::content_digest::sha256;
use tmt_core::native_install::{Channel, OFFICIAL_REPOSITORY, PREVIOUS_REPOSITORY, Product};
const TARGET: &str = "aarch64-apple-darwin";
const MANIFEST_NAME: &str = "dist-manifest.json";
/// Test-owned network recorder shared by normal release acquisition fixtures.
#[derive(Clone, Default)]
pub(in crate::native_install) struct PublishedNetwork(
    std::sync::Arc<std::sync::Mutex<Vec<String>>>,
);
impl PublishedNetwork {
    pub(in crate::native_install) fn record(&self, url: &str) {
        let uri: ureq::http::Uri = url.parse().expect("fixture request must be a URL");
        let host = uri.host().expect("fixture request must have a host");
        self.0.lock().unwrap().push(host.to_owned());
        assert_ne!(
            host, "api.github.com",
            "normal published command requested API: {url}"
        );
    }
    pub(in crate::native_install) fn hosts(&self) -> Vec<String> {
        self.0.lock().unwrap().clone()
    }
}

fn deadline() -> Instant {
    Instant::now() + Duration::from_secs(5)
}

fn append_file(builder: &mut Builder<GzEncoder<Vec<u8>>>, path: &str, bytes: &[u8], mode: u32) {
    let mut header = Header::new_gnu();
    header.set_path(path).unwrap();
    header.set_entry_type(EntryType::Regular);
    header.set_mode(mode);
    header.set_size(bytes.len() as u64);
    header.set_cksum();
    builder.append(&header, bytes).unwrap();
}

fn archive(
    product: Product,
    _version: &str,
    target: &str,
    companions: &[(&str, &[u8])],
) -> (String, Vec<u8>) {
    let name = format!("{}-{target}.tar.gz", product.package());
    let root = name.strip_suffix(".tar.gz").unwrap();
    let encoder = GzEncoder::new(Vec::new(), Compression::default());
    let mut builder = Builder::new(encoder);
    append_file(
        &mut builder,
        &format!("{root}/{}", product.executable()),
        b"native executable\n",
        0o755,
    );
    append_file(&mut builder, &format!("{root}/LICENSE"), b"MIT\n", 0o644);
    append_file(
        &mut builder,
        &format!("{root}/NATIVE-INSTALL.md"),
        b"Native install\n",
        0o644,
    );
    append_file(
        &mut builder,
        &format!("{root}/THIRD-PARTY-NOTICES.txt"),
        b"Third-party notices\n",
        0o644,
    );
    for (name, bytes) in companions {
        let mode = if product.optional_files().contains(name) {
            0o644
        } else {
            0o755
        };
        append_file(&mut builder, &format!("{root}/{name}"), bytes, mode);
    }
    builder.finish().unwrap();
    (name, builder.into_inner().unwrap().finish().unwrap())
}

/// Shared real archive fixture for native-install orchestration tests.
pub(in crate::native_install) fn valid_fixture(
    version: &str,
    target: &str,
    release_id: u64,
) -> (Value, Vec<u8>, Vec<u8>, String) {
    product_fixture(Product::Cli, version, target, release_id)
}

pub(in crate::native_install) fn product_fixture(
    product: Product,
    version: &str,
    target: &str,
    release_id: u64,
) -> (Value, Vec<u8>, Vec<u8>, String) {
    companion_fixture(product, version, target, release_id, &[])
}

/// A release that also carries `companions`, each archived and listed in
/// the manifest as cargo-dist lists a binary, or an optional plain release file.
pub(in crate::native_install) fn companion_fixture(
    product: Product,
    version: &str,
    target: &str,
    release_id: u64,
    companions: &[(&str, &[u8])],
) -> (Value, Vec<u8>, Vec<u8>, String) {
    let (archive_name, archive) = archive(product, version, target, companions);
    let manifest = serde_json::to_vec(&json!({
        "artifacts": {
            archive_name.clone(): {
                "kind": "executable-zip",
                "name": archive_name.clone(),
                "target_triples": [target],
                "checksums": {"sha256": sha256(&archive)},
                "assets": product.files()
                    .iter()
                    .copied()
                    .chain(companions.iter().map(|(name, _)| *name))
                    .map(|path| json!({"path": path}))
                    .collect::<Vec<_>>(),
            }
        },
        "releases": [{
            "app_name": product.package(),
            "app_version": version,
            "artifacts": [archive_name.clone()]
        }]
    }))
    .unwrap();
    let release = json!({
        "id": release_id,
        "tag_name": format!("{}{version}", product.tag_prefix()),
        "draft": false,
        "immutable": true,
        "prerelease": version.contains('-'),
        "assets": [
            {
                "id": release_id * 10 + 1,
                "name": MANIFEST_NAME,
                "state": "uploaded",
                "size": manifest.len(),
                "digest": format!("sha256:{}", sha256(&manifest)),
            },
            {
                "id": release_id * 10 + 2,
                "name": archive_name,
                "state": "uploaded",
                "size": archive.len(),
                "digest": format!("sha256:{}", sha256(&archive)),
            }
        ]
    });
    (release, manifest, archive, archive_name)
}

/// Normal-release fake network: only the fixed raw pointer and exact download URLs exist.
pub(in crate::native_install) fn indexed_routes(
    release: &Value,
    manifest: &[u8],
    archive: &[u8],
) -> BTreeMap<String, Vec<u8>> {
    let tag = release["tag_name"].as_str().unwrap();
    let product = Product::ALL
        .into_iter()
        .find(|product| tag.starts_with(product.tag_prefix()))
        .unwrap();
    let version = tag.strip_prefix(product.tag_prefix()).unwrap();
    let channel = if version.contains('-') {
        "alpha"
    } else {
        "stable"
    };
    let base = super::release_url(OFFICIAL_REPOSITORY, &format!("{tag}/"));
    let descriptor = |name: &str, bytes: &[u8]| json!({"name":name,"url":format!("{base}{name}"),"size":bytes.len(),"sha256":sha256(bytes)});
    let mut archives = serde_json::Map::new();
    for target in super::TARGETS {
        let name = format!("{}-{target}.tar.gz", product.package());
        archives.insert(target.into(), descriptor(&name, archive));
    }
    let record = json!({"schemaVersion":1,"product":product.as_str(),"version":version,"tag":tag,
        "releaseId":release["id"],"sourceSha":"a".repeat(40),"manifest":descriptor(MANIFEST_NAME, manifest),"archives":archives});
    let record = serde_json::to_vec(&record).unwrap();
    let record_url = format!("{base}{}", super::RECORD_NAME);
    let pointer = json!({"schemaVersion":1,"product":product.as_str(),"version":version,"tag":tag,"channel":channel,
        "record":{"url":record_url,"size":record.len(),"sha256":sha256(&record)}});
    let mut routes = BTreeMap::from([
        (
            super::index_url(
                OFFICIAL_REPOSITORY,
                &format!("channels/{}/{channel}.json", product.as_str()),
            ),
            serde_json::to_vec(&pointer).unwrap(),
        ),
        (record_url, record),
        (format!("{base}{MANIFEST_NAME}"), manifest.to_vec()),
    ]);
    for asset in release["assets"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|asset| asset["name"] != MANIFEST_NAME)
    {
        routes.insert(
            format!("{base}{}", asset["name"].as_str().unwrap()),
            archive.to_vec(),
        );
    }
    routes
}

pub(in crate::native_install) fn indexed_download(
    release: Value,
    manifest: Vec<u8>,
    archive: Vec<u8>,
) -> impl FnMut(&str, &str, usize, Instant) -> io::Result<crate::release_http::Response> {
    let routes = indexed_routes(&release, &manifest, &archive);
    let network = PublishedNetwork::default();
    move |url, _, maximum, deadline| {
        network.record(url);
        assert!(deadline > Instant::now());
        let bytes = routes
            .get(url)
            .cloned()
            .ok_or_else(|| io::Error::new(io::ErrorKind::NotFound, "fixture response missing"))?;
        assert!(bytes.len() <= maximum);
        Ok(bytes.into())
    }
}

struct Fixture {
    routes: BTreeMap<String, Vec<u8>>,
    calls: Vec<String>,
    network: PublishedNetwork,
}
impl Fixture {
    fn new(product: Product, version: &str) -> Self {
        let (release, manifest, archive, _) = product_fixture(product, version, TARGET, 42);
        Self {
            routes: indexed_routes(&release, &manifest, &archive),
            calls: vec![],
            network: PublishedNetwork::default(),
        }
    }
    fn get(
        &mut self,
        url: &str,
        _: &str,
        _: usize,
        _: Instant,
    ) -> io::Result<crate::release_http::Response> {
        self.network.record(url);
        self.calls.push(url.into());
        self.routes
            .get(url)
            .cloned()
            .map(Into::into)
            .ok_or_else(|| io::Error::new(io::ErrorKind::NotFound, "fixture response missing"))
    }
    fn change(&mut self, url: &str, change: impl FnOnce(&mut Value)) {
        let mut value = serde_json::from_slice(&self.routes[url]).unwrap();
        change(&mut value);
        self.routes
            .insert(url.into(), serde_json::to_vec(&value).unwrap());
    }
    fn run(
        &mut self,
        product: Product,
        channel: Channel,
        exact: Option<&str>,
    ) -> io::Result<super::DownloadedRelease> {
        let exact = exact.map(|text| text.parse().unwrap());
        super::download_product(
            product,
            channel,
            exact.as_ref(),
            TARGET,
            deadline(),
            |u, a, l, d| self.get(u, a, l, d),
        )
    }
    fn pointer(&self) -> String {
        self.routes
            .keys()
            .find(|url| url.contains("/channels/"))
            .unwrap()
            .clone()
    }
    fn record(&self) -> String {
        self.routes
            .keys()
            .find(|url| url.ends_with(super::RECORD_NAME))
            .unwrap()
            .clone()
    }
    fn rebind(&mut self) {
        let record = self.record();
        let bytes = self.routes[&record].clone();
        let pointer = self.pointer();
        self.change(&pointer, |value| {
            value["record"]["size"] = bytes.len().into();
            value["record"]["sha256"] = sha256(&bytes).into();
        });
    }
}

#[test]
fn each_product_and_channel_reads_one_pointer_without_api_fallback() {
    for product in Product::ALL {
        for version in ["1.2.4", "1.2.4-alpha.2"] {
            let channel = if version.contains('-') {
                Channel::Alpha
            } else {
                Channel::Stable
            };
            let mut fixture = Fixture::new(product, version);
            let result = fixture.run(product, channel, None).unwrap();
            assert_eq!(result.version.to_string(), version);
            assert_eq!(fixture.calls.len(), 4);
            assert_eq!(
                fixture.network.hosts(),
                [
                    "raw.githubusercontent.com",
                    "github.com",
                    "github.com",
                    "github.com"
                ],
                "published install/upgrade acquisition for {product:?}/{channel:?}"
            );
            assert_eq!(
                fixture
                    .calls
                    .iter()
                    .filter(|url| url.contains("/channels/"))
                    .count(),
                1
            );
            assert_eq!(
                result.archive_name,
                format!("{}-{TARGET}.tar.gz", product.package())
            );
            artifact::acquire_bytes(
                product,
                &result.manifest,
                &result.archive_name,
                &result.archive,
                TARGET,
            )
            .unwrap();
        }
    }
}

#[test]
fn records_published_under_the_previous_name_are_accepted_and_fetched_from_the_official_one() {
    let mut fixture = Fixture::new(Product::Cli, "1.2.4");
    let record = fixture.record();
    let renamed = String::from_utf8(fixture.routes[&record].clone())
        .unwrap()
        .replace(OFFICIAL_REPOSITORY, PREVIOUS_REPOSITORY);
    assert!(renamed.contains(PREVIOUS_REPOSITORY) && !renamed.contains(OFFICIAL_REPOSITORY));
    fixture.routes.insert(record, renamed.into_bytes());
    let pointer = fixture.pointer();
    fixture.change(&pointer, |value| {
        let url = value["record"]["url"].as_str().unwrap();
        value["record"]["url"] = url.replace(OFFICIAL_REPOSITORY, PREVIOUS_REPOSITORY).into();
    });
    fixture.rebind();
    let release = fixture.run(Product::Cli, Channel::Stable, None).unwrap();
    assert_eq!(release.version.to_string(), "1.2.4");
    // The names in the record are accepted, but no byte is fetched from the previous one.
    assert_eq!(fixture.calls.len(), 4, "{:?}", fixture.calls);
    for url in &fixture.calls {
        assert!(url.contains(OFFICIAL_REPOSITORY), "{url}");
        assert!(!url.contains(PREVIOUS_REPOSITORY), "{url}");
    }
}

#[test]
fn a_record_naming_another_repository_is_refused_before_any_asset_is_fetched() {
    let mut fixture = Fixture::new(Product::Cli, "1.2.4");
    let record = fixture.record();
    let foreign = String::from_utf8(fixture.routes[&record].clone())
        .unwrap()
        .replace(OFFICIAL_REPOSITORY, "other/tmt");
    fixture.routes.insert(record, foreign.into_bytes());
    fixture.rebind();
    assert!(fixture.run(Product::Cli, Channel::Stable, None).is_err());
    // Only the pointer and the record were read.
    assert_eq!(fixture.calls.len(), 2, "{:?}", fixture.calls);
}

#[test]
fn exact_version_reads_its_record_without_a_pointer() {
    let mut fixture = Fixture::new(Product::Cli, "1.2.4");
    fixture
        .run(Product::Cli, Channel::Stable, Some("1.2.4"))
        .unwrap();
    assert_eq!(fixture.calls.len(), 3);
    assert!(fixture.calls.iter().all(|url| !url.contains("/channels/")));
    fixture.routes.remove(&fixture.record());
    let error = fixture
        .run(Product::Cli, Channel::Stable, Some("1.2.4"))
        .err()
        .unwrap();
    assert_eq!(
        error.to_string(),
        "v1.2.4 cannot be installed directly. Omit --to to get the latest release. Nothing was changed."
    );
}

#[test]
fn missing_pointer_refuses_instead_of_reporting_current_or_trying_api() {
    for (product, version, channel) in [
        (Product::Cli, "1.2.4", Channel::Stable),
        (Product::Digest, "1.2.4-alpha.2", Channel::Alpha),
    ] {
        let mut fixture = Fixture::new(product, version);
        let pointer = fixture.pointer();
        fixture.routes.remove(&pointer);
        let error = fixture.run(product, channel, None).err().unwrap();
        assert_eq!(error.kind(), io::ErrorKind::NotFound);
        assert_eq!(
            error.to_string(),
            format!(
                "No published {} release in the {} channel yet. Nothing was changed.",
                product.as_str(),
                channel.as_str()
            )
        );
        assert_eq!(fixture.calls, [pointer]);
    }
}

#[test]
fn other_discovery_failures_preserve_the_original_cause() {
    for (at_pointer, kind, cause) in [
        (
            false,
            io::ErrorKind::NotFound,
            "HTTPS resource was not found",
        ),
        (
            true,
            io::ErrorKind::Other,
            "HTTPS request failed: http status: 403",
        ),
        (
            true,
            io::ErrorKind::Other,
            "HTTPS request failed: http status: 500",
        ),
        (true, io::ErrorKind::TimedOut, "HTTPS request timed out"),
    ] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let pointer = fixture.pointer();
        let record = fixture.record();
        let error = super::download_product(
            Product::Cli,
            Channel::Stable,
            None,
            TARGET,
            deadline(),
            |url, accept, maximum, deadline| {
                if url == if at_pointer { &pointer } else { &record } {
                    fixture.calls.push(url.to_owned());
                    Err(io::Error::new(kind, cause))
                } else {
                    fixture.get(url, accept, maximum, deadline)
                }
            },
        )
        .err()
        .unwrap();
        assert_eq!(error.kind(), kind);
        assert_eq!(
            error.to_string(),
            format!(
                "Could not check for cli updates on raw.githubusercontent.com: {}{cause}. Nothing was changed.",
                if at_pointer {
                    ""
                } else {
                    "Could not download release bytes from github.com: "
                }
            )
        );
        assert_eq!(
            fixture.calls,
            if at_pointer {
                vec![pointer]
            } else {
                vec![pointer, record]
            }
        );
    }
}

#[test]
fn pointer_identity_and_locations_fail_closed() {
    for (field, value) in [
        ("schemaVersion", json!(2)),
        ("product", json!("colab")),
        ("channel", json!("alpha")),
        ("version", json!("1.2.4+build")),
        ("version", json!("1.2.4-beta.1")),
        ("tag", json!("v1.2.5")),
    ] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let url = fixture.pointer();
        fixture.change(&url, |v| v[field] = value);
        assert!(
            fixture.run(Product::Cli, Channel::Stable, None).is_err(),
            "{field}"
        );
        assert_eq!(fixture.calls.len(), 1);
    }
    for url in [
        "https://api.github.com/repos/tmt-ninja/tmt/releases/42",
        "https://raw.githubusercontent.com/other/repo/main/record.json",
        "https://github.com/tmt-ninja/tmt/releases/download/v1.2.5/tmt-release-record.json",
        "https://github.com/other/tmt/releases/download/v1.2.4/tmt-release-record.json",
    ] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let pointer = fixture.pointer();
        fixture.change(&pointer, |v| v["record"]["url"] = url.into());
        assert!(fixture.run(Product::Cli, Channel::Stable, None).is_err());
        assert_eq!(fixture.calls.len(), 1);
    }
}

#[test]
fn pointer_and_record_bounds_duplicates_and_digests_are_checked_before_assets() {
    for defect in [
        "pointer oversize",
        "duplicate",
        "record oversize",
        "record digest",
        "record size",
    ] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let pointer = fixture.pointer();
        let record = fixture.record();
        match defect {
            "pointer oversize" => {
                fixture
                    .routes
                    .insert(pointer, vec![b' '; super::POINTER_LIMIT + 1]);
            }
            "duplicate" => {
                fixture.routes.insert(
                    pointer,
                    br#"{"schemaVersion":1,"schemaVersion":1}"#.to_vec(),
                );
            }
            "record oversize" => fixture.change(&pointer, |v| {
                v["record"]["size"] = (super::RECORD_LIMIT + 1).into()
            }),
            "record digest" => {
                fixture.routes.get_mut(&record).unwrap().push(b' ');
            }
            "record size" => fixture.change(&pointer, |v| v["record"]["size"] = 1.into()),
            _ => unreachable!(),
        }
        assert!(
            fixture.run(Product::Cli, Channel::Stable, None).is_err(),
            "{defect}"
        );
        assert!(fixture.calls.len() <= 2);
    }
}

#[test]
fn record_identity_target_set_and_asset_descriptors_fail_before_assets() {
    for defect in [
        "release id",
        "source",
        "product",
        "tag",
        "version",
        "schema",
        "target missing",
        "target extra",
        "retired target malformed",
        "name",
        "url",
        "size",
        "digest",
    ] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let record = fixture.record();
        fixture.change(&record, |v| match defect {
            "release id" => v["releaseId"] = 0.into(),
            "source" => v["sourceSha"] = "A".repeat(40).into(),
            "product" => v["product"] = "ops".into(),
            "tag" => v["tag"] = "v1.2.5".into(),
            "version" => v["version"] = "1.2.5".into(),
            "schema" => v["schemaVersion"] = 2.into(),
            "target missing" => {
                v["archives"].as_object_mut().unwrap().remove(TARGET);
            }
            "target extra" => v["archives"]["unknown"] = json!({}),
            "retired target malformed" => {
                v["archives"][tmt_core::native_install::RETIRED_TARGET] =
                    json!({"name":"other.tar.gz"});
            }
            "name" => v["manifest"]["name"] = "other.json".into(),
            "url" => v["manifest"]["url"] = "https://api.github.com/asset".into(),
            "size" => v["manifest"]["size"] = 0.into(),
            "digest" => v["manifest"]["sha256"] = "f".repeat(63).into(),
            _ => unreachable!(),
        });
        fixture.rebind();
        assert!(
            fixture.run(Product::Cli, Channel::Stable, None).is_err(),
            "{defect}"
        );
        assert_eq!(fixture.calls.len(), 2);
    }
}

#[test]
fn an_index_from_before_the_intel_mac_drop_is_read_and_its_intel_archive_never_chosen() {
    let mut fixture = Fixture::new(Product::Cli, "1.2.4");
    let record = fixture.record();
    fixture.change(&record, |v| {
        // Releases published before 12-05 also list Intel Mac (#7273).
        let mut intel = v["archives"][TARGET].clone();
        let name = format!(
            "{}-{}.tar.gz",
            Product::Cli.package(),
            tmt_core::native_install::RETIRED_TARGET
        );
        let url = intel["url"]
            .as_str()
            .unwrap()
            .replace(TARGET, tmt_core::native_install::RETIRED_TARGET);
        intel["name"] = name.into();
        intel["url"] = url.into();
        v["archives"][tmt_core::native_install::RETIRED_TARGET] = intel;
    });
    fixture.rebind();
    let downloaded = fixture.run(Product::Cli, Channel::Stable, None).unwrap();
    assert_eq!(
        downloaded.archive_name,
        format!("{}-{TARGET}.tar.gz", Product::Cli.package())
    );
    assert!(
        !fixture
            .calls
            .iter()
            .any(|url| url.contains(tmt_core::native_install::RETIRED_TARGET)),
        "the Intel archive is never fetched: {:?}",
        fixture.calls
    );
}

#[test]
fn manifest_and_archive_bytes_remain_bound() {
    for suffix in [MANIFEST_NAME, "tmt-cli-aarch64-apple-darwin.tar.gz"] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let url = fixture
            .routes
            .keys()
            .find(|url| url.ends_with(suffix))
            .unwrap()
            .clone();
        fixture.routes.get_mut(&url).unwrap()[0] ^= 1;
        assert!(fixture.run(Product::Cli, Channel::Stable, None).is_err());
    }
}

#[test]
fn bootstrap_record_and_additive_fields_are_supported() {
    let mut fixture = Fixture::new(Product::Cli, "1.2.4");
    let record = fixture.record();
    let url = super::index_url(OFFICIAL_REPOSITORY, "records/v1.2.4.json");
    let bytes = fixture.routes.remove(&record).unwrap();
    fixture.routes.insert(url.clone(), bytes);
    let pointer = fixture.pointer();
    fixture.change(&pointer, |v| {
        v["record"]["url"] = url.into();
        v["future"] = true.into();
    });
    fixture.run(Product::Cli, Channel::Stable, None).unwrap();
}

#[test]
fn manifest_identity_and_checksum_remain_authoritative_after_index_binding() {
    for defect in ["version", "target", "checksum"] {
        let mut fixture = Fixture::new(Product::Cli, "1.2.4");
        let url = fixture
            .routes
            .keys()
            .find(|url| url.ends_with(MANIFEST_NAME))
            .unwrap()
            .clone();
        fixture.change(&url, |v| match defect {
            "version" => v["releases"][0]["app_version"] = "1.2.5".into(),
            "target" => {
                v["artifacts"][format!("tmt-cli-{TARGET}.tar.gz")]["target_triples"] =
                    json!(["unsupported"])
            }
            "checksum" => {
                v["artifacts"][format!("tmt-cli-{TARGET}.tar.gz")]["checksums"]["sha256"] =
                    "0".repeat(64).into()
            }
            _ => unreachable!(),
        });
        let manifest = fixture.routes[&url].clone();
        let record = fixture.record();
        fixture.change(&record, |v| {
            v["manifest"]["size"] = manifest.len().into();
            v["manifest"]["sha256"] = sha256(&manifest).into();
        });
        fixture.rebind();
        let result = fixture.run(Product::Cli, Channel::Stable, None);
        if defect == "checksum" {
            let result = result.unwrap();
            assert!(
                artifact::acquire_bytes(
                    Product::Cli,
                    &result.manifest,
                    &result.archive_name,
                    &result.archive,
                    TARGET
                )
                .is_err()
            );
        } else {
            assert!(result.is_err(), "{defect}");
        }
    }
}

#[test]
fn canonical_versions_reject_non_alpha_and_unsafe_or_noncanonical_numbers() {
    for version in [
        "01.2.3",
        "1.2.3-alpha.01",
        "1.2.3-alpha.1.2",
        "1.2.3-beta.1",
        "1.2.3+metadata",
        "9007199254740992.0.0",
        "1.2.3-alpha.9007199254740992",
    ] {
        assert!(super::canonical_version(version).is_err(), "{version}");
    }
    for version in ["0.0.0", "1.2.3-alpha.0", "9007199254740991.0.0"] {
        assert_eq!(
            super::canonical_version(version).unwrap().to_string(),
            version
        );
    }
}

#[test]
fn extension_check_discovery_records_only_pointer_and_record_hosts() {
    for product in [
        Product::Ops,
        Product::Remote,
        Product::Colab,
        Product::Digest,
    ] {
        for (version, channel) in [
            ("1.2.4", Channel::Stable),
            ("1.2.4-alpha.2", Channel::Alpha),
        ] {
            let mut fixture = Fixture::new(product, version);
            let (_, latest) =
                super::discover_latest(product, channel, deadline(), &mut |u, a, l, d| {
                    fixture.get(u, a, l, d)
                })
                .unwrap();
            assert_eq!(
                latest.to_string(),
                version,
                "extension list --check / upgrade --all planning acquisition"
            );
            assert_eq!(
                fixture.network.hosts(),
                ["raw.githubusercontent.com", "github.com"]
            );
        }
    }
}

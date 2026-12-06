//! Read-only status through an isolated public Core process, with frozen DTO evidence.

mod support;

use serde_json::{Value, json};
use std::{
    fs,
    os::unix::fs::PermissionsExt,
    path::PathBuf,
    process::{Command, Output},
    sync::atomic::{AtomicU64, Ordering},
};

const ID: &str = "10000000-0000-4000-8000-000000000001";
static NEXT: AtomicU64 = AtomicU64::new(0);

struct Fixture(PathBuf);
impl Fixture {
    fn new() -> Self {
        // The history store refuses a symlinked path, and macOS's temp dir is under `/var`.
        let root = std::fs::canonicalize(std::env::temp_dir())
            .unwrap()
            .join(format!(
                "tmt-digest-status-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            ));
        fs::create_dir(&root).unwrap();
        let fixture = Self(root);
        let script = r#"#!/bin/sh
cd '__ROOT__' || exit 9
printf '%s\n' "$*" >> calls
case "$*" in
 'config show --json') cat config.json ;;
 'identity ls --json') cat inventory.json ;;
 'identity show --json') printf '%s\n' '{"identity":{"id":"20000000-0000-4000-8000-000000000001"}}' ;;
 'api')
   cat > request.next.json
   if grep -q '"operation":"storage.root"' request.next.json; then
     mv request.next.json "storage-request.$(($(ls storage-request.* 2>/dev/null | wc -l) + 1)).json"
     cat storage.json; exit 0
   fi
   if grep -q '"operation":"consumption.limits"' request.next.json; then
     mv request.next.json "limits-request.$(($(ls limits-request.* 2>/dev/null | wc -l) + 1)).json"
     if test -f limits.json; then cat limits.json; exit 0; fi
     printf '%s\n' '{"error":{"code":"API_INPUT_INVALID","message":"unknown operation"}}'
     exit 1
   fi
   n=$(($(grep -c '^api$' calls) - $(ls storage-request.* limits-request.* 2>/dev/null | wc -l)))
   mv request.next.json "request.$n.json"
   if test -f stats-fail; then
     printf '%s\n' '{"error":{"code":"STORAGE_NOT_WRITABLE","message":"unavailable"}}'
     exit 1
   fi
   cat "stats.$n.json" ;;
 *) exit 9 ;;
esac
"#
        .replace("__ROOT__", fixture.0.to_str().unwrap());
        fs::write(fixture.0.join("core"), script).unwrap();
        fs::set_permissions(fixture.0.join("core"), fs::Permissions::from_mode(0o700)).unwrap();
        fixture.write(
            "config.json",
            json!({"paths":{"global":fixture.0.join("config.toml")}}),
        );
        fixture.write(
            "inventory.json",
            json!({"identities":[{"id":ID,"name":"worker"}]}),
        );
        fixture.write(
            "stats.1.json",
            json!({"stats":[{
                "identityId":ID,"heldCount":3,"observedAtMs":1000,"oldestHeldAgeMs":500
            }]}),
        );
        fixture.write("storage.json", json!({"dataRoot":fixture.0.join("state")}));
        fs::write(fixture.0.join("digest.toml"), "default = '5m'\n").unwrap();
        fixture
    }
    fn write(&self, file: &str, value: Value) {
        fs::write(self.0.join(file), serde_json::to_vec(&value).unwrap()).unwrap();
    }
    fn run(&self) -> Output {
        self.run_args(&["status", "--json"])
    }
    fn run_args(&self, words: &[&str]) -> Output {
        self.command(words).output().unwrap()
    }
    fn command(&self, words: &[&str]) -> Command {
        let mut command = support::digest();
        command
            .args(words)
            .current_dir(&self.0)
            .env("HOME", &self.0)
            .env("XDG_CONFIG_HOME", self.0.join("config"))
            .env("XDG_DATA_HOME", self.0.join("data"))
            .env("TMT_HOME", self.0.join("state"))
            .env("TMT_EXECUTABLE", self.0.join("core"))
            .env("TMT_AGENT", "1")
            .env("BROWSER", "/usr/bin/true")
            .env("NO_COLOR", "1");
        command
    }
    fn status(&self) -> Value {
        let before = fs::read(self.0.join("digest.toml")).ok();
        let output = self.run();
        assert!(output.status.success(), "{:?}", output.stderr);
        assert!(output.stderr.is_empty());
        let document = serde_json::from_slice(&output.stdout).unwrap();
        assert_eq!(fs::read(self.0.join("digest.toml")).ok(), before);
        for name in [
            "state",
            "data",
            "config",
            "digest.toml.lock",
            "history.json",
        ] {
            assert!(!self.0.join(name).exists(), "status created {name}");
        }
        document
    }
    fn calls(&self) -> Vec<String> {
        fs::read_to_string(self.0.join("calls"))
            .unwrap()
            .lines()
            .map(str::to_owned)
            .collect()
    }
}
impl Drop for Fixture {
    fn drop(&mut self) {
        fs::remove_dir_all(&self.0).unwrap();
    }
}

#[test]
fn status_is_one_json_document_and_only_public_reads() {
    let fixture = Fixture::new();
    let document = fixture.status();
    assert_eq!(document["version"], 1);
    assert_eq!(document["members"][0]["identityId"], ID);
    assert_eq!(document["members"][0]["heldCount"], 3);
    assert_eq!(document["members"][0]["nextSendAtMs"], 300500);
    assert_eq!(document["members"][0]["savings"], Value::Null);
    assert_eq!(
        fixture.calls(),
        ["config show --json", "identity ls --json", "api", "api"]
    );
    let request: Value =
        serde_json::from_slice(&fs::read(fixture.0.join("request.1.json")).unwrap()).unwrap();
    assert_eq!(
        request,
        json!({"version":1,"operation":"digest.stats.show","input":{"identities":[ID]}})
    );
}

#[test]
fn usage_report_publishes_old_current_claude_cache_limits_alongside_codex() {
    let fixture = Fixture::new();
    let second = "10000000-0000-4000-8000-000000000002";
    let now = u64::try_from(
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_millis(),
    )
    .unwrap();
    let day = 86_400_000;
    let fetched = now - 2 * day;
    let reset = now + day;
    let seat = |id, provider, used| {
        json!({
            "id":id,"found":true,
            "latest":{"driver":provider,"consumption":{"rateLimits":{
                "provider":provider,"observedAtMs":fetched,"windows":[
                    {"windowMinutes":10_080,"usedPercent":used,"resetsAtMs":reset}]
            }}},
            "windows":[{"windowMs":day,"fromMs":now-day,"toMs":now,"bucketMs":day,
                "availableFromMs":now-day,"buckets":[{
                    "fromMs":now-day,"toMs":now,"inputTokens":10,"outputTokens":2,"cachedInputTokens":4,
                    "coveredMs":day,"complete":true,"gap":false,"discontinuous":false,
                    "byModel":[{"modelId":"gpt-6.1-sol","inputTokens":10,"outputTokens":2,"cachedInputTokens":4}]
                }]}]
        })
    };
    fixture.write(
        "inventory.json",
        json!({"identities":[{"id":ID,"name":"claude-seat"},{"id":second,"name":"codex-seat"}]}),
    );
    // Reuse the existing Core stand-in unchanged. Its two API replies serve
    // consumption history; its unsupported flow read must not suppress limits.
    let history = json!({"identities":[seat(ID,"claude",0.5),seat(second,"codex",78.0)]});
    fixture.write("stats.1.json", history.clone());
    fixture.write("stats.2.json", history);
    let before = fs::read(fixture.0.join("stats.1.json")).unwrap();
    let output = fixture.run_args(&["usage", "report", "--since", "24h", "--json"]);
    assert!(output.status.success(), "{:?}", output.stderr);
    assert!(output.stderr.is_empty());
    let report: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(report["warnings"].as_array().unwrap().len(), 1);
    assert_eq!(report["warnings"][0]["section"], "exchange");
    assert_eq!(report["exchange"], Value::Null);
    let limits = report["limits"].as_array().unwrap();
    assert_eq!(limits.len(), 2);
    let claude = limits
        .iter()
        .find(|row| row["provider"] == "claude")
        .unwrap();
    let codex = limits
        .iter()
        .find(|row| row["provider"] == "codex")
        .unwrap();
    assert_eq!(claude["seats"], json!([ID]));
    assert_eq!(claude["usedPercent"], 0.5);
    assert_eq!(claude["observedAtMs"], fetched);
    assert_eq!(claude["resetsAtMs"], reset);
    assert_eq!(claude["stale"], false);
    assert_eq!(codex["usedPercent"], 78.0);
    assert_eq!(codex["seats"], json!([second]));
    assert_eq!(report["usage"]["seats"][0]["lines"], json!(["gpt"]));
    assert_eq!(report["limitsUnavailable"], json!([]));
    assert_eq!(fs::read(fixture.0.join("stats.1.json")).unwrap(), before);
    assert_eq!(
        fixture.calls(),
        [
            "identity ls --json",
            "x flow --since 24h --bucket 24h --json",
            "api",
            "api",
            "api",
            "api"
        ]
    );
    for index in 1..=2 {
        let request: Value = serde_json::from_slice(
            &fs::read(fixture.0.join(format!("request.{index}.json"))).unwrap(),
        )
        .unwrap();
        assert_eq!(request["operation"], "consumption.history");
        assert_eq!(request["input"]["identityIds"], json!([ID, second]));
    }
    // Then the account-level read, which this older stand-in does not know.
    let limits: Value =
        serde_json::from_slice(&fs::read(fixture.0.join("limits-request.1.json")).unwrap())
            .unwrap();
    assert_eq!(limits["operation"], "consumption.limits");
    assert_eq!(limits["input"], json!({}));
}

#[test]
fn inventory_is_read_once_and_stats_are_batched_sorted_and_bounded() {
    let fixture = Fixture::new();
    let ids: Vec<_> = (0..513)
        .map(|n| format!("10000000-0000-4000-8000-{n:012}"))
        .collect();
    fixture.write("inventory.json", json!({"identities":ids.iter().rev().map(|id| json!({"id":id,"name":"same display name"})).collect::<Vec<_>>()}));
    for (index, batch) in ids.chunks(256).enumerate() {
        fixture.write(&format!("stats.{}.json", index+1), json!({"stats":batch.iter().map(|id| json!({"identityId":id,"heldCount":0,"observedAtMs":1000,"oldestHeldAgeMs":null})).collect::<Vec<_>>()}));
    }
    let document = fixture.status();
    assert_eq!(document["members"].as_array().unwrap().len(), 513);
    assert_eq!(
        fixture.calls(),
        [
            "config show --json",
            "identity ls --json",
            "api",
            "api",
            "api",
            "api"
        ]
    );
    for (index, batch) in ids.chunks(256).enumerate() {
        let request: Value = serde_json::from_slice(
            &fs::read(fixture.0.join(format!("request.{}.json", index + 1))).unwrap(),
        )
        .unwrap();
        assert_eq!(request["input"]["identities"], json!(batch));
    }
    assert_eq!(document["members"][512]["identityId"], ids[512]);
}

#[test]
fn empty_inventory_needs_no_stats_and_missing_settings_inherit_without_creation() {
    let fixture = Fixture::new();
    fixture.write("inventory.json", json!({"identities":[]}));
    fs::remove_file(fixture.0.join("digest.toml")).unwrap();
    let document = fixture.status();
    assert_eq!(document["members"], json!([]));
    assert_eq!(
        fixture.calls(),
        ["config show --json", "identity ls --json", "api"]
    );
}

#[test]
fn stats_failure_or_malformed_evidence_preserves_rows_as_unknown() {
    for stats in [
        json!({}),
        json!({"stats":[]}),
        json!({"stats":[{"identityId":ID,"heldCount":-1}]}),
        json!({"stats":[{"identityId":"wrong","heldCount":0,"observedAtMs":1000}]}),
    ] {
        let fixture = Fixture::new();
        fixture.write("stats.1.json", stats);
        let document = fixture.status();
        assert_eq!(document["members"][0]["heldCount"], Value::Null);
        assert_eq!(document["members"][0]["labels"][1]["text"], "Unknown");
    }
    let fixture = Fixture::new();
    fs::write(fixture.0.join("stats-fail"), "").unwrap();
    assert_eq!(
        fixture.status()["members"][0]["statsObservedAtMs"],
        Value::Null
    );
}

#[test]
fn discovery_failures_are_json_errors_and_never_empty_success() {
    for inventory in [
        json!({}),
        json!({"identities":[{"id":"not-uuid","name":"worker"}]}),
        json!({"identities":[{"id":ID,"name":"a"},{"id":ID,"name":"b"}]}),
    ] {
        let fixture = Fixture::new();
        fixture.write("inventory.json", inventory);
        let output = fixture.run();
        assert_eq!(output.status.code(), Some(1));
        assert!(output.stderr.is_empty());
        let document: Value = serde_json::from_slice(&output.stdout).unwrap();
        assert_eq!(document["error"]["code"], "CORE_RESPONSE_INVALID");
        assert!(document.get("members").is_none());
        assert!(!fixture.calls().iter().any(|call| call == "api"));
    }
    let fixture = Fixture::new();
    fs::write(fixture.0.join("digest.toml"), "flushCount = 0\n").unwrap();
    let before = fs::read(fixture.0.join("digest.toml")).unwrap();
    let output = fixture.run();
    assert_eq!(output.status.code(), Some(1));
    let document: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(document["error"]["code"], "DIGEST_SETTINGS_INVALID");
    assert_eq!(fs::read(fixture.0.join("digest.toml")).unwrap(), before);
    assert_eq!(fixture.calls(), ["config show --json"]);
}

#[test]
fn selected_savings_windows_read_private_history_without_changing_it() {
    let fixture = Fixture::new();
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as i64;
    let directory = fixture.0.join("state/digest/history");
    fs::create_dir_all(&directory).unwrap();
    for path in [fixture.0.join("state/digest"), directory.clone()] {
        fs::set_permissions(path, fs::Permissions::from_mode(0o700)).unwrap();
    }
    let file = directory.join("history.sqlite");
    let database = rusqlite::Connection::open(&file).unwrap();
    database.execute_batch("PRAGMA user_version=1; CREATE TABLE members(id TEXT, started INTEGER, through INTEGER, counter INTEGER, pending INTEGER, tokens INTEGER, avoided INTEGER, gap TEXT, raw_from INTEGER); CREATE TABLE events(identity_id TEXT, settled INTEGER, tokens INTEGER, avoided INTEGER, gap TEXT); CREATE TABLE gaps(identity_id TEXT, from_ms INTEGER, through_ms INTEGER, reason TEXT);").unwrap();
    database
        .execute(
            "INSERT INTO members VALUES(?1,?2,?3,11,0,2700,2,NULL,?2)",
            rusqlite::params![ID, now - 2 * 86400000, now],
        )
        .unwrap();
    database
        .execute(
            "INSERT INTO events VALUES(?1,?2,2700,2,NULL)",
            rusqlite::params![ID, now - 1000],
        )
        .unwrap();
    drop(database);
    fs::set_permissions(&file, fs::Permissions::from_mode(0o600)).unwrap();
    let before = fs::read(&file).unwrap();
    let modified = fs::metadata(&file).unwrap().modified().unwrap();
    for (index, window) in ["24h", "7d", "lifetime"].into_iter().enumerate() {
        // Each process reuses the public discovery boundary and independent Core fixture.
        fixture.write(&format!("stats.{}.json",index+1),json!({"stats":[{"identityId":ID,"heldCount":0,"observedAtMs":now,"oldestHeldAgeMs":null,"deliveredDigests":11}]}));
        let output = fixture.run_args(&["status", "--json", "--window", window]);
        assert!(output.status.success(), "{:?}", output.stderr);
        let document: Value = serde_json::from_slice(&output.stdout).unwrap();
        let row = &document["members"][0];
        assert_eq!(row["deliveredDigests"], 11);
        assert_eq!(row["oldestHeldAgeMs"], Value::Null);
        assert_eq!(row["savings"]["window"], window);
        assert_eq!(row["savings"]["throughMs"], now);
        if window == "7d" {
            assert_eq!(row["savings"]["gap"], "before_collection");
            assert_eq!(row["savings"]["estimatedInputTokensAvoided"], Value::Null);
        } else {
            assert_eq!(row["savings"]["estimatedInputTokensAvoided"], 2700);
            assert_eq!(row["savings"]["complete"], true);
        }
        assert!(row["savings"].get("estimatedCostUsd").is_none());
        assert!(row["savings"]["percent"].is_null());
        assert!(row["savings"]["cost"].is_null());
        assert_eq!(fs::read(&file).unwrap(), before);
        assert_eq!(fs::metadata(&file).unwrap().modified().unwrap(), modified);
        assert_eq!(fs::read_dir(&directory).unwrap().count(), 1);
    }
    // `--max-buckets` cuts the series on Core's rollup grid: 7d at 168 is hourly.
    fixture.write("stats.4.json",json!({"stats":[{"identityId":ID,"heldCount":0,"observedAtMs":now,"oldestHeldAgeMs":null,"deliveredDigests":11}]}));
    let output = fixture.run_args(&["status", "--json", "--window", "7d", "--max-buckets", "168"]);
    assert!(output.status.success(), "{:?}", output.stderr);
    let document: Value = serde_json::from_slice(&output.stdout).unwrap();
    let series = document["members"][0]["savings"]["series"]
        .as_array()
        .unwrap();
    assert_eq!(series.len(), 168);
    assert_eq!(
        series[0]["toMs"].as_i64().unwrap() - series[0]["fromMs"].as_i64().unwrap(),
        3_600_000
    );
    assert_eq!(fs::read(&file).unwrap(), before);
    for words in [
        &["status", "--json", "--window", "90d"][..],
        &["status", "--json", "--window", "7d", "--max-buckets", "0"],
        &["status", "--json", "--window", "7d", "--max-buckets", "721"],
        &[
            "status",
            "--json",
            "--window",
            "lifetime",
            "--max-buckets",
            "7",
        ],
        &["status", "--json", "--max-buckets", "x"],
    ] {
        let invalid = fixture.run_args(words);
        assert_eq!(invalid.status.code(), Some(2), "{words:?}");
        assert!(invalid.stdout.is_empty(), "{words:?}");
    }
}

/// A private history that quotes 2700 avoided tokens at `gpt-6.1-sol`, with a full
/// week of observed input minutes. Returns the newest minute, its directory and file.
fn seed_history(fixture: &Fixture) -> (i64, PathBuf, PathBuf) {
    let through = (std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as i64
        / 60000)
        * 60000;
    let directory = fixture.0.join("state/digest/history");
    fs::create_dir_all(&directory).unwrap();
    for path in [fixture.0.join("state/digest"), directory.clone()] {
        fs::set_permissions(path, fs::Permissions::from_mode(0o700)).unwrap();
    }
    let file = directory.join("history.sqlite");
    let mut database = rusqlite::Connection::open(&file).unwrap();
    database.execute_batch("PRAGMA user_version=2; CREATE TABLE members(id TEXT, started INTEGER, through INTEGER, counter INTEGER, pending INTEGER, tokens INTEGER, avoided INTEGER, gap TEXT, raw_from INTEGER); CREATE TABLE events(identity_id TEXT, settled INTEGER, tokens INTEGER, avoided INTEGER, gap TEXT); CREATE TABLE gaps(identity_id TEXT, from_ms INTEGER, through_ms INTEGER, reason TEXT); CREATE TABLE usage_state(id TEXT, through INTEGER, model_id TEXT, observed INTEGER); CREATE TABLE usage_minutes(identity_id TEXT, minute INTEGER, collected INTEGER, input_tokens INTEGER);").unwrap();
    database
        .execute(
            "INSERT INTO members VALUES(?1,?2,?3,1,0,2700,1,NULL,?2)",
            rusqlite::params![ID, through - 10 * 86400000, through],
        )
        .unwrap();
    database
        .execute(
            "INSERT INTO events VALUES(?1,?2,2700,1,NULL)",
            rusqlite::params![ID, through - 1000],
        )
        .unwrap();
    database
        .execute(
            "INSERT INTO usage_state VALUES(?1,?2,'gpt-6.1-sol',?2)",
            rusqlite::params![ID, through],
        )
        .unwrap();
    let tx = database.transaction().unwrap();
    for minute in ((through - 7 * 86400000)..through).step_by(60000) {
        tx.execute(
            "INSERT INTO usage_minutes VALUES(?1,?2,?3,120)",
            rusqlite::params![ID, minute, through],
        )
        .unwrap();
    }
    tx.commit().unwrap();
    drop(database);
    fs::set_permissions(&file, fs::Permissions::from_mode(0o600)).unwrap();
    (through, directory, file)
}

#[test]
fn valuation_status_is_read_only_and_matches_day_week_and_lifetime_bounds() {
    let fixture = Fixture::new();
    let (through, directory, file) = seed_history(&fixture);
    let before = fs::read(&file).unwrap();
    let modified = fs::metadata(&file).unwrap().modified().unwrap();
    for (index, window) in ["24h", "7d", "lifetime"].into_iter().enumerate() {
        fixture.write(&format!("stats.{}.json",index+1),json!({"stats":[{"identityId":ID,"heldCount":0,"observedAtMs":through,"oldestHeldAgeMs":null,"deliveredDigests":1}]}));
        let output = fixture.run_args(&["status", "--json", "--window", window]);
        assert!(output.status.success(), "{:?}", output.stderr);
        let document: Value = serde_json::from_slice(&output.stdout).unwrap();
        let savings = &document["members"][0]["savings"];
        assert_eq!(savings["estimatedInputTokensAvoided"], 2700);
        assert_eq!(savings["cost"]["usdMicros"], 5400);
        assert_eq!(savings["cost"]["modelObservedAtMs"], through);
        assert_eq!(document["pricing"]["version"], "2026-11-27");
        if window == "lifetime" {
            assert!(savings["percent"].is_null());
        } else {
            let minutes = if window == "24h" { 1440 } else { 10080 };
            let expected_points = if window == "24h" { 154 } else { 22 };
            assert_eq!(
                savings["percent"],
                json!({"basisPoints":expected_points,"estimatedInputTokensAvoided":2700,"observedInputTokens":minutes*120,"fromMs":through-minutes*60000,"throughMs":through})
            );
        }
        assert_eq!(fs::read(&file).unwrap(), before);
        assert_eq!(fs::metadata(&file).unwrap().modified().unwrap(), modified);
        assert_eq!(fs::read_dir(&directory).unwrap().count(), 1);
    }
    assert_eq!(
        fixture
            .calls()
            .iter()
            .filter(|call| call.as_str() == "api")
            .count(),
        6
    );
    for (file, operation) in [
        ("request", "digest.stats.show"),
        ("storage-request", "storage.root"),
    ] {
        for index in 1..=3 {
            let request: Value = serde_json::from_slice(
                &fs::read(fixture.0.join(format!("{file}.{index}.json"))).unwrap(),
            )
            .unwrap();
            assert_eq!(request["operation"], operation);
        }
    }
}

fn fetched_file() -> Vec<u8> {
    let mut file: Value =
        serde_json::from_str(include_str!("../../../pricing/pricing-v2.json")).unwrap();
    file["version"] = json!("2026-12-01");
    file["models"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|row| row["modelId"] == "gpt-6.1-sol")
        .unwrap()["usdMicrosPerMillion"]["input"] = json!(3_000_000);
    serde_json::to_vec(&file).unwrap()
}

#[test]
fn status_quotes_with_a_fetched_price_file_and_says_where_it_came_from() {
    let fixture = Fixture::new();
    let (through, directory, _) = seed_history(&fixture);
    fixture.write("stats.1.json", json!({"stats":[{"identityId":ID,"heldCount":0,"observedAtMs":through,"oldestHeldAgeMs":null,"deliveredDigests":1}]}));
    fixture.write("stats.2.json", json!({"stats":[{"identityId":ID,"heldCount":0,"observedAtMs":through,"oldestHeldAgeMs":null,"deliveredDigests":1}]}));
    let server = support::PriceServer::serve(support::Reply::Body(fetched_file()));
    let run = || {
        let output = fixture
            .command(&["status", "--json", "--window", "24h"])
            .env("TMT_DIGEST_PRICING_URL", &server.url)
            .output()
            .unwrap();
        assert!(output.status.success(), "{:?}", output.stderr);
        serde_json::from_slice::<Value>(&output.stdout).unwrap()
    };
    let first = run();
    assert_eq!(first["pricing"]["origin"], "fetched");
    assert_eq!(first["pricing"]["version"], "2026-12-01");
    assert!(first["pricing"]["fetchedAtMs"].as_u64().unwrap() > 0);
    let cost = &first["members"][0]["savings"]["cost"];
    assert_eq!(cost["pricingVersion"], "2026-12-01");
    assert_eq!(cost["usdMicrosPerMillion"]["input"], 3_000_000);
    assert_eq!(cost["usdMicros"], 8100);
    // The second status is inside the 30 s spacing: no request, the private cache answers.
    let second = run();
    assert_eq!(second["pricing"]["origin"], "cached");
    assert_eq!(second["members"][0]["savings"]["cost"], *cost);
    assert_eq!(server.hits(), 1);
    let cache = fixture.0.join("state/digest/pricing");
    let mode = |path: &std::path::Path| fs::metadata(path).unwrap().permissions().mode() & 0o777;
    assert_eq!(mode(&cache), 0o700);
    assert_eq!(mode(&cache.join("fetched-v1.json")), 0o600);
    assert_eq!(mode(&directory), 0o700);
}

#[test]
fn a_stalled_price_server_never_holds_status_past_its_deadline() {
    let fixture = Fixture::new();
    let server = support::PriceServer::serve(support::Reply::Stall);
    let started = std::time::Instant::now();
    let output = fixture
        .command(&["status", "--json"])
        .env("TMT_DIGEST_PRICING_URL", &server.url)
        .output()
        .unwrap();
    let waited = started.elapsed();
    assert!(output.status.success(), "{:?}", output.stderr);
    let document: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(document["pricing"]["origin"], "built-in");
    assert_eq!(document["pricing"]["version"], "2026-11-27");
    assert!(
        waited < std::time::Duration::from_millis(4_500),
        "{waited:?}"
    );
    assert_eq!(server.hits(), 1);
}

/// `decisions --report` is a read (#6752): even with a price server reachable, it asks it nothing
/// and writes no cache, with no cache, with an empty cache directory, and beside a cached table.
#[test]
fn the_savings_report_prices_from_the_cache_or_the_built_in_table_and_never_fetches_or_writes() {
    let fixture = Fixture::new();
    let server = support::PriceServer::serve(support::Reply::Body(fetched_file()));
    let cache = fixture.0.join("state/digest/pricing");
    let report = || {
        let output = fixture
            .command(&["decisions", "--report", "--json", "--since", "24h"])
            .env("TMT_DIGEST_PRICING_URL", &server.url)
            .output()
            .unwrap();
        assert!(
            output.status.success(),
            "{}",
            String::from_utf8_lossy(&output.stdout)
        );
        serde_json::from_slice::<Value>(&output.stdout).unwrap()["wakeMethod"]["pricing"].clone()
    };
    let listing = || {
        fs::read_dir(&cache).map_or_else(
            |_| None,
            |entries| {
                let mut names = entries
                    .map(|entry| {
                        let entry = entry.unwrap();
                        let bytes = fs::read(entry.path()).unwrap();
                        let modified = entry.metadata().unwrap().modified().unwrap();
                        (entry.file_name(), bytes, modified)
                    })
                    .collect::<Vec<_>>();
                names.sort();
                Some(names)
            },
        )
    };
    // No cache: the built-in table, named as such, and no cache directory made.
    let first = report();
    assert_eq!(first["origin"], "built-in");
    assert_eq!(first["version"], "2026-11-27");
    assert_eq!(first["asOf"], "2026-11-27");
    assert!(first["fetchedAtMs"].is_null());
    assert!(listing().is_none());
    // An empty cache directory stays empty.
    fs::create_dir_all(&cache).unwrap();
    for path in [fixture.0.join("state/digest"), cache.clone()] {
        fs::set_permissions(path, fs::Permissions::from_mode(0o700)).unwrap();
    }
    assert_eq!(report()["origin"], "built-in");
    assert_eq!(listing(), Some(vec![]));
    assert_eq!(server.hits(), 0);
    // Status refreshes the cache; the report then reads it as it is, untouched.
    fixture.write("stats.1.json", json!({"stats":[]}));
    let output = fixture
        .command(&["status", "--json"])
        .env("TMT_DIGEST_PRICING_URL", &server.url)
        .output()
        .unwrap();
    assert!(output.status.success(), "{:?}", output.stderr);
    assert_eq!(server.hits(), 1);
    let kept = listing();
    let cached = report();
    assert_eq!(cached["origin"], "cached");
    assert_eq!(cached["version"], "2026-12-01");
    assert!(cached["fetchedAtMs"].as_u64().unwrap() > 0);
    assert_eq!(listing(), kept);
    assert_eq!(server.hits(), 1);
}

#[test]
fn status_with_the_fetch_off_names_the_built_in_table_and_asks_for_nothing() {
    let fixture = Fixture::new();
    let document = fixture.status();
    assert_eq!(document["pricing"]["origin"], "built-in");
    assert!(document["pricing"].get("fetchedAtMs").is_none());
    assert_eq!(document["pricing"]["models"].as_array().unwrap().len(), 35);
}

/// An upgrade over a shape-1 cache (a v1 table, as released builds wrote it): the new
/// binary treats it as no cache, prices from its built-in table without an error, and its
/// next attempt replaces the file with shape 2 even when the fetch fails.
#[test]
fn a_shape_one_cache_left_by_an_older_build_is_no_cache_and_is_replaced() {
    let fixture = Fixture::new();
    let cache = fixture.0.join("state/digest/pricing");
    fs::create_dir_all(&cache).unwrap();
    for path in [fixture.0.join("state/digest"), cache.clone()] {
        fs::set_permissions(path, fs::Permissions::from_mode(0o700)).unwrap();
    }
    let file = cache.join("fetched-v1.json");
    let old = json!({"version": 1, "attemptedAtMs": 1_000, "fetchedAtMs": 1_000, "file": {
        "schema": "tmt-digest-pricing-v1", "version": "2026-11-15", "asOf": "2026-11-15",
        "basis": "standard-base-input", "models": [{"modelId": "claude-opus-5-5",
            "usdMicrosPerMillionInputTokens": 4_000_000,
            "source": "https://platform.claude.com/docs/en/about-claude/pricing"}]}});
    fs::write(&file, serde_json::to_vec(&old).unwrap()).unwrap();
    fs::set_permissions(&file, fs::Permissions::from_mode(0o600)).unwrap();
    // A server that answers nothing usable: the attempt fails.
    let server = support::PriceServer::serve(support::Reply::Body(b"not a price file".to_vec()));
    let output = fixture
        .command(&["status", "--json"])
        .env("TMT_DIGEST_PRICING_URL", &server.url)
        .output()
        .unwrap();
    assert!(output.status.success(), "{:?}", output.stderr);
    assert!(output.stderr.is_empty());
    let document: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(document["pricing"]["origin"], "built-in");
    assert_eq!(document["pricing"]["version"], "2026-11-27");
    assert_eq!(
        server.hits(),
        1,
        "a shape-1 cache does not hold the attempt back"
    );
    let stored: Value = serde_json::from_slice(&fs::read(&file).unwrap()).unwrap();
    assert_eq!(stored["version"], 2);
    assert_eq!(stored["file"], Value::Null);
    assert_eq!(stored["fetchedAtMs"], Value::Null);
}

/// The report's commands are runnable (#7347): `set` tries the recomputed interval and `restore`
/// puts the member row back as it was, mode and own caps, through the same binary.
#[test]
fn the_report_restore_command_puts_the_member_setting_back() {
    let fixture = Fixture::new();
    // Every Core api call but the data root answers one measured-less wake-up of the member,
    // so it has a row although Digest delivered nothing to it.
    for n in 1..=12 {
        fixture.write(
            &format!("stats.{n}.json"),
            json!({"turns":[{"identityId":ID,"endedAtMs":std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_millis() as u64 - 60_000,
                "measured":false,"tokens":null,"byModel":null}],"more":false}),
        );
    }
    let toml = fixture.0.join("digest.toml");
    let row = || {
        fs::read_to_string(&toml)
            .unwrap()
            .parse::<toml_edit::DocumentMut>()
            .unwrap()
            .get("members")
            .and_then(|members| members.get(ID))
            .map(|row| {
                // Values, not their TOML quoting.
                ["mode", "maxWait", "maxCount"].map(|key| {
                    row.get(key).and_then(|value| {
                        value
                            .as_str()
                            .map(str::to_owned)
                            .or_else(|| value.as_integer().map(|count| count.to_string()))
                    })
                })
            })
    };
    let run = |command: &str| {
        let words: Vec<&str> = command
            .strip_prefix("tmt digest ")
            .expect("a tmt digest command")
            .split(' ')
            .collect();
        let output = fixture.run_args(&words);
        assert!(
            output.status.success(),
            "{command}: {}",
            String::from_utf8_lossy(&output.stderr)
        );
    };
    for stored in [
        format!(
            "default = '5m'\n[members.\"{ID}\"]\nmode = 'auto'\nmaxWait = '90s'\nmaxCount = 3\n"
        ),
        "default = '5m'\n".to_owned(),
    ] {
        fs::write(&toml, &stored).unwrap();
        let before = row();
        let output = fixture.run_args(&["decisions", "--report", "--json", "--recompute", "10m"]);
        assert!(
            output.status.success(),
            "{}",
            String::from_utf8_lossy(&output.stdout)
        );
        let document: Value = serde_json::from_slice(&output.stdout).unwrap();
        let member = &document["members"][0];
        assert_eq!(member["id"], ID);
        assert_eq!(member["commands"]["set"], "tmt digest worker 10m");
        run(member["commands"]["set"].as_str().unwrap());
        assert_eq!(row().unwrap()[0].as_deref(), Some("10m"));
        run(member["commands"]["restore"].as_str().unwrap());
        assert_eq!(row(), before, "{}", member["commands"]["restore"]);
    }
}

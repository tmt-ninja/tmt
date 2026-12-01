//! Layered Firestore readiness (#2179, slice 1). The fixture source produces every
//! prerequisite state; goldens are written by hand from the documented shape.
#[allow(dead_code)]
#[path = "support/door.rs"]
mod door;
#[path = "support/readiness.rs"]
mod fixture;

use door::Harness;
use fixture::{ALL_ENABLED, FixtureEvidence, scenarios};
use serde_json::{Value, json};
use std::{
    io::{BufRead, BufReader, Write},
    os::unix::net::UnixStream,
};
use tmt_remote::{
    control::{self, StatusProjection},
    pairing::Timing,
    readiness::{
        FirestoreEvidence, FirestoreEvidenceSource, FirestoreItem, FirestoreLayer,
        FirestoreReason as R, FirestoreTier, LAYERS, LayerSpec, NotConfigured, Observed,
        human_lines, project, validate,
    },
};

fn projected(evidence: FirestoreEvidence) -> Value {
    project(Some(&evidence), &LAYERS)
}
fn layer<'a>(value: &'a Value, name: &str) -> &'a Value {
    value
        .as_array()
        .unwrap()
        .iter()
        .find(|l| l["layer"] == name)
        .expect(name)
}
const DEPLOY: &str = "tmt remote deploy firestore";

#[test]
fn nothing_is_projected_without_evidence() {
    assert_eq!(project(None, &LAYERS), json!([]));
    assert!(validate(&json!([]), &LAYERS));
    assert_eq!(NotConfigured.evidence(), None);
    // Honesty: with no deployment nothing names the deploy command, in JSON or in words.
    let lines = human_lines(&json!([]), &LAYERS);
    assert_eq!(lines.len(), 1);
    assert_eq!(
        (lines[0].what.as_str(), lines[0].hint.as_deref()),
        ("Firestore is not configured.", None)
    );
    assert!(!project(None, &LAYERS).to_string().contains("deploy"));
}

#[test]
fn free_plan_golden_marks_device_operations_paid_and_keeps_the_others() {
    let free = FirestoreEvidence {
        tier: FirestoreTier::Free,
        ..ALL_ENABLED
    };
    assert_eq!(
        projected(free),
        json!([
            {"layer": "sharing", "state": "enabled", "prerequisites": [
                {"item": "project", "state": "enabled"},
                {"item": "sign-in", "state": "enabled"},
                {"item": "rules", "state": "enabled"},
                {"item": "indexes", "state": "enabled"},
                {"item": "plan-tier", "state": "enabled"},
                {"item": "quota", "state": "enabled"}]},
            {"layer": "operations", "state": "not-enabled", "prerequisites": [
                {"item": "plan-tier", "state": "not-enabled", "reason": "paid-plan-required"},
                {"item": "support", "state": "not-enabled", "reason": "not-implemented"}]},
            {"layer": "attachments", "state": "not-enabled", "prerequisites": [
                {"item": "support", "state": "not-enabled", "reason": "not-implemented"},
                {"item": "project", "state": "enabled"},
                {"item": "rules", "state": "enabled"},
                {"item": "quota", "state": "enabled"}]}
        ])
    );
}

#[test]
fn rules_out_of_date_golden_names_the_next_command_and_the_sentence() {
    let stale = FirestoreEvidence {
        rules: Observed::Off(R::OutOfDate),
        ..ALL_ENABLED
    };
    let value = projected(stale);
    assert_eq!(
        layer(&value, "sharing"),
        &json!({"layer": "sharing", "state": "not-enabled", "prerequisites": [
            {"item": "project", "state": "enabled"},
            {"item": "sign-in", "state": "enabled"},
            {"item": "rules", "state": "not-enabled", "reason": "out-of-date", "next": DEPLOY},
            {"item": "indexes", "state": "enabled"},
            {"item": "plan-tier", "state": "enabled"},
            {"item": "quota", "state": "enabled"}]})
    );
    let lines = human_lines(&value, &LAYERS);
    assert_eq!(
        lines[0].what,
        "Page sharing is not enabled. Firestore rules are out of date."
    );
    assert_eq!(lines[0].hint.as_deref(), Some(DEPLOY));
    assert_eq!(
        lines[1].what,
        "Operation sync is not enabled. This isn't available in this release yet."
    );
    assert_eq!(
        lines[2].what,
        "Attachment storage is not enabled. This isn't available in this release yet."
    );
    assert!(lines.iter().skip(1).all(|l| l.hint.is_none()));
}

#[test]
fn every_prerequisite_state_is_produced_valid_and_seen() {
    let mut seen = std::collections::BTreeSet::new();
    for (label, evidence) in scenarios() {
        let value = projected(evidence);
        assert!(validate(&value, &LAYERS), "{label}: {value}");
        for layer in value.as_array().unwrap() {
            for p in layer["prerequisites"].as_array().unwrap() {
                let reason = p["reason"].as_str().unwrap_or("-");
                seen.insert((
                    p["item"].as_str().unwrap().to_owned(),
                    p["state"].as_str().unwrap().to_owned(),
                    reason.to_owned(),
                ));
            }
        }
    }
    let expected = [
        ("project", "enabled", "-"),
        ("project", "not-enabled", "not-configured"),
        ("project", "not-enabled", "access-lost"),
        ("project", "unknown", "not-checked"),
        ("sign-in", "enabled", "-"),
        ("sign-in", "not-enabled", "provider-disabled"),
        ("sign-in", "not-enabled", "permission-missing"),
        ("sign-in", "unknown", "not-checked"),
        ("rules", "enabled", "-"),
        ("rules", "not-enabled", "not-deployed"),
        ("rules", "not-enabled", "out-of-date"),
        ("rules", "not-enabled", "partial"),
        ("rules", "unknown", "not-checked"),
        ("indexes", "enabled", "-"),
        ("indexes", "not-enabled", "building"),
        ("indexes", "not-enabled", "not-ready"),
        ("indexes", "unknown", "not-checked"),
        ("plan-tier", "enabled", "-"),
        ("plan-tier", "not-enabled", "paid-plan-required"),
        ("plan-tier", "unknown", "not-checked"),
        ("quota", "enabled", "-"),
        ("quota", "not-enabled", "headroom-low"),
        ("quota", "not-enabled", "exhausted"),
        ("quota", "unknown", "not-checked"),
        ("support", "not-enabled", "not-implemented"),
    ];
    let expected: std::collections::BTreeSet<_> = expected
        .iter()
        .map(|(a, b, c)| (a.to_string(), b.to_string(), c.to_string()))
        .collect();
    assert_eq!(seen, expected);
}

#[test]
fn layers_are_checked_independently() {
    let base = projected(ALL_ENABLED);
    let changed = |evidence: FirestoreEvidence| {
        let value = projected(evidence);
        ["sharing", "operations", "attachments"]
            .into_iter()
            .filter(|name| layer(&value, name) != layer(&base, name))
            .collect::<Vec<_>>()
    };
    let on = |f: fn(&mut FirestoreEvidence)| {
        let mut evidence = ALL_ENABLED;
        f(&mut evidence);
        evidence
    };
    assert_eq!(
        changed(on(|e| e.rules = Observed::Off(R::NotDeployed))),
        ["sharing", "attachments"]
    );
    assert_eq!(
        changed(on(|e| e.project = Observed::Off(R::AccessLost))),
        ["sharing", "attachments"]
    );
    assert_eq!(
        changed(on(|e| e.quota = Observed::Off(R::Exhausted))),
        ["sharing", "attachments"]
    );
    assert_eq!(
        changed(on(|e| e.sign_in = Observed::Off(R::ProviderDisabled))),
        ["sharing"]
    );
    assert_eq!(
        changed(on(|e| e.tier = FirestoreTier::Free)),
        ["operations"]
    );
    assert_eq!(
        changed(on(|e| e.tier = FirestoreTier::Unknown)),
        ["operations"]
    );
    // Device operations and attachments are not offered by this release whatever is recorded.
    for (label, evidence) in scenarios() {
        let value = projected(evidence);
        for name in ["operations", "attachments"] {
            assert_eq!(
                layer(&value, name)["state"],
                "not-enabled",
                "{label} {name}"
            );
        }
    }
}

#[test]
fn paid_plan_required_is_one_table_row() {
    let free = FirestoreEvidence {
        tier: FirestoreTier::Free,
        ..ALL_ENABLED
    };
    let spec = |requires_paid_plan| {
        [LayerSpec {
            layer: FirestoreLayer::Operations,
            requires_paid_plan,
            items: &[FirestoreItem::PlanTier],
        }]
    };
    let paid = project(Some(&free), &spec(true));
    assert_eq!(
        paid[0]["prerequisites"][0],
        json!({"item": "plan-tier", "state": "not-enabled", "reason": "paid-plan-required"})
    );
    assert_eq!(project(Some(&free), &spec(false))[0]["state"], "enabled");
    assert!(validate(&paid, &spec(true)));
    // The production table's only paid layer is device operations.
    let paying: Vec<_> = LAYERS
        .iter()
        .filter(|l| l.requires_paid_plan)
        .map(|l| l.layer)
        .collect();
    assert_eq!(paying, [FirestoreLayer::Operations]);
}

#[test]
fn missing_or_impossible_evidence_is_unknown_never_guessed() {
    let value = projected(FirestoreEvidence {
        project: Observed::Unknown,
        ..ALL_ENABLED
    });
    assert_eq!(layer(&value, "sharing")["state"], "unknown");
    assert_eq!(
        layer(&value, "sharing")["prerequisites"][0],
        json!({"item": "project", "state": "unknown", "reason": "not-checked"})
    );
    // A reason the item cannot report is no evidence.
    let odd = projected(FirestoreEvidence {
        project: Observed::Off(R::PaidPlanRequired),
        ..ALL_ENABLED
    });
    assert_eq!(
        layer(&odd, "sharing")["prerequisites"][0],
        json!({"item": "project", "state": "unknown", "reason": "not-checked"})
    );
    // Unknown never hides a definite `not-enabled` in the same layer.
    let mixed = projected(FirestoreEvidence {
        project: Observed::Unknown,
        rules: Observed::Off(R::Partial),
        ..ALL_ENABLED
    });
    assert_eq!(layer(&mixed, "sharing")["state"], "not-enabled");
    let lines = human_lines(&value, &LAYERS);
    assert_eq!(
        lines[0].what,
        "Page sharing is not checked. The Firebase project has not been checked."
    );
    assert_eq!(lines[0].hint, None);
}

#[test]
fn the_human_line_names_the_prerequisite_behind_the_layer_state() {
    let sharing =
        |evidence: FirestoreEvidence| human_lines(&projected(evidence), &LAYERS)[0].clone();
    // A definite not-enabled outranks an unknown, whichever comes first in the layer.
    let unknown_first = sharing(FirestoreEvidence {
        project: Observed::Unknown,
        rules: Observed::Off(R::NotDeployed),
        ..ALL_ENABLED
    });
    assert_eq!(
        unknown_first.what,
        "Page sharing is not enabled. Firestore rules are not deployed."
    );
    assert_eq!(unknown_first.hint.as_deref(), Some(DEPLOY));
    let off_first = sharing(FirestoreEvidence {
        project: Observed::Off(R::AccessLost),
        rules: Observed::Unknown,
        ..ALL_ENABLED
    });
    assert_eq!(
        off_first.what,
        "Page sharing is not enabled. tmt can no longer reach the Firebase project."
    );
    // With nothing definite, the first unknown names the layer.
    let unknowns = sharing(FirestoreEvidence {
        sign_in: Observed::Unknown,
        rules: Observed::Unknown,
        ..ALL_ENABLED
    });
    assert_eq!(
        unknowns.what,
        "Page sharing is not checked. Sign-in has not been checked."
    );
}

#[test]
fn the_validator_accepts_only_what_the_table_derives() {
    let good = projected(FirestoreEvidence {
        rules: Observed::Off(R::OutOfDate),
        quota: Observed::Unknown,
        ..ALL_ENABLED
    });
    assert!(validate(&good, &LAYERS));
    let refuses = |label: &str, change: &dyn Fn(&mut Value)| {
        let mut value = good.clone();
        change(&mut value);
        assert!(!validate(&value, &LAYERS), "{label}: {value}");
    };
    let rules = |v: &mut Value| v[0]["prerequisites"][2].take();
    let _ = rules;
    refuses("not an array", &|v| *v = json!({}));
    refuses("null", &|v| *v = Value::Null);
    refuses("one layer only", &|v| {
        v.as_array_mut().unwrap().truncate(1);
    });
    refuses("layers reordered", &|v| {
        v.as_array_mut().unwrap().swap(0, 1)
    });
    refuses("duplicate layer", &|v| v[1] = v[0].clone());
    refuses("unknown layer", &|v| v[0]["layer"] = json!("device"));
    refuses("extra layer member", &|v| v[0]["note"] = json!("x"));
    refuses("layer state not derived", &|v| {
        v[0]["state"] = json!("enabled")
    });
    refuses("layer state unknown word", &|v| {
        v[0]["state"] = json!("off")
    });
    refuses("prerequisites reordered", &|v| {
        v[0]["prerequisites"].as_array_mut().unwrap().swap(0, 1)
    });
    refuses("prerequisite dropped", &|v| {
        v[0]["prerequisites"].as_array_mut().unwrap().pop();
    });
    refuses("extra prerequisite member", &|v| {
        v[0]["prerequisites"][0]["detail"] = json!("x")
    });
    refuses("extra member on a not-enabled prerequisite", &|v| {
        v[0]["prerequisites"][2]["detail"] = json!("x")
    });
    refuses("extra member on an unknown prerequisite", &|v| {
        v[0]["prerequisites"][4]["detail"] = json!("x")
    });
    refuses("paid plan required outside a paid-plan layer", &|v| {
        v[0]["prerequisites"][3] =
            json!({"item": "plan-tier", "state": "not-enabled", "reason": "paid-plan-required"});
        v[0]["state"] = json!("not-enabled");
    });
    refuses("reason on enabled", &|v| {
        v[0]["prerequisites"][0]["reason"] = json!("not-checked")
    });
    refuses("missing reason", &|v| {
        v[0]["prerequisites"][2]
            .as_object_mut()
            .unwrap()
            .remove("reason");
    });
    refuses("reason of another item", &|v| {
        v[0]["prerequisites"][2]["reason"] = json!("exhausted")
    });
    refuses("free-text reason", &|v| {
        v[0]["prerequisites"][2]["reason"] = json!("quota exceeded for project my-app")
    });
    refuses("next missing", &|v| {
        v[0]["prerequisites"][2]
            .as_object_mut()
            .unwrap()
            .remove("next");
    });
    refuses("next not from the table", &|v| {
        v[0]["prerequisites"][2]["next"] = json!("tmt remote deploy cloudflare")
    });
    refuses("next where none exists", &|v| {
        v[0]["prerequisites"][4]["next"] = json!(DEPLOY)
    });
    refuses("unknown with a definite reason", &|v| {
        v[0]["prerequisites"][4]["reason"] = json!("exhausted")
    });
    refuses("not-enabled with not-checked", &|v| {
        v[0]["prerequisites"][2]["reason"] = json!("not-checked")
    });
    refuses("state not a string", &|v| {
        v[0]["prerequisites"][0]["state"] = json!(true)
    });
}

fn raw_request(h: &Harness, request: &Value) -> Value {
    let mut stream = UnixStream::connect(h.root.join("remote/control.sock")).unwrap();
    writeln!(stream, "{request}").unwrap();
    let mut line = String::new();
    BufReader::new(stream).read_line(&mut line).unwrap();
    serde_json::from_str(&line).unwrap()
}

#[test]
fn the_control_socket_answers_layers_and_leaves_every_other_projection_alone() {
    let plain = Harness::new(Timing::CONTRACT);
    let stale = FirestoreEvidence {
        rules: Observed::Off(R::OutOfDate),
        ..ALL_ENABLED
    };
    let configured = Harness::with_evidence(Timing::CONTRACT, FixtureEvidence::shared(stale));
    for (h, expected) in [(&plain, json!([])), (&configured, projected(stale))] {
        let answer = raw_request(h, &json!({"op": "status", "layers": true}));
        assert_eq!(answer["firestoreLayers"], expected);
        assert_eq!(answer.as_object().unwrap().len(), 4);
        // The client validates exactly this shape.
        let checked = control::status_projection(&h.root.join("remote"), StatusProjection::Layers)
            .unwrap()
            .unwrap();
        assert_eq!(checked["firestoreLayers"], expected);
        // Ordinary, machine and objects answers keep their exact shapes.
        let ordinary = raw_request(h, &json!({"op": "status"}));
        let keys = |v: &Value| v.as_object().unwrap().keys().cloned().collect::<Vec<_>>();
        assert_eq!(keys(&ordinary), ["running", "origin", "path"]);
        assert_eq!(
            keys(&raw_request(h, &json!({"op": "status", "machine": true}))),
            ["running", "origin", "path", "machineId"]
        );
        assert_eq!(
            keys(&raw_request(h, &json!({"op": "status", "objects": true}))),
            ["running", "origin", "path", "objectChannels"]
        );
        assert!(!ordinary.to_string().contains("firestore"));
        // Extra members are not a projection request.
        let refused = raw_request(h, &json!({"op": "status", "layers": true, "machine": true}));
        assert_eq!(refused["error"]["code"], "REMOTE_CONTROL_UNSUPPORTED");
    }
    // Same-shaped answers: configuring Firestore changes only the optional projection.
    assert_eq!(
        raw_request(&plain, &json!({"op": "status"}))
            .as_object()
            .unwrap()
            .len(),
        raw_request(&configured, &json!({"op": "status"}))
            .as_object()
            .unwrap()
            .len()
    );
}

#[test]
fn recorded_prerequisites_never_guess_unfinished_steps_or_billing_and_usage() {
    use tmt_remote::deploy_run::{
        DeployBinding, DeployFault, DeployOwnerAction, DeployRecord, Run, RunState, StepRecord,
        StepState,
    };
    let mut record = DeployRecord::new("3f2b8c1e-5d4a-4e7b-9c1d-2a6f8e0b4c11");
    assert_eq!(tmt_remote::readiness::from_record(&record), None);
    record.run = Some(Run {
        storage: None,
        plan_digest: "a".repeat(64),
        account: "owner@example.test".into(),
        authorized_at_ms: 1,
        state: RunState::Partial,
        rules_attempted: false,
        hosting: None,
        steps: [
            "database",
            "sign-in:anonymous",
            "sign-in:google.com",
            "rules",
            "verify",
        ]
        .into_iter()
        .map(|id| StepRecord {
            cause: None,
            id: id.into(),
            state: StepState::Done,
        })
        .collect(),
    });
    let unfinished = [
        StepState::Pending,
        StepState::Unknown,
        StepState::Building,
        StepState::Failed(DeployFault::PermissionDenied),
        StepState::OwnerAction(DeployOwnerAction::InitializeAuth),
    ];
    for id in ["database", "sign-in:anonymous", "sign-in:google.com"] {
        for state in &unfinished {
            let mut candidate = record.clone();
            candidate
                .run
                .as_mut()
                .unwrap()
                .steps
                .iter_mut()
                .find(|s| s.id == id)
                .unwrap()
                .state = state.clone();
            let evidence = tmt_remote::readiness::from_record(&candidate).unwrap();
            assert_eq!(
                if id == "database" {
                    evidence.project
                } else {
                    evidence.sign_in
                },
                Observed::Unknown,
                "{id}: {state:?}"
            );
            assert_eq!(evidence.rules, Observed::Unknown);
            assert_eq!(evidence.tier, FirestoreTier::Unknown);
            assert_eq!(evidence.quota, Observed::Unknown);
        }
    }
    for accepted in [StepState::Done, StepState::Adopted] {
        for step in &mut record.run.as_mut().unwrap().steps {
            step.state = accepted.clone();
        }
        let evidence = tmt_remote::readiness::from_record(&record).unwrap();
        assert_eq!(evidence.project, Observed::Enabled);
        assert_eq!(evidence.sign_in, Observed::Enabled);
    }
    let mut unrecognized = record.clone();
    unrecognized.run.as_mut().unwrap().steps[1].id = "sign-in:unapproved".into();
    assert_eq!(
        tmt_remote::readiness::from_record(&unrecognized)
            .unwrap()
            .sign_in,
        Observed::Unknown
    );
    unrecognized
        .run
        .as_mut()
        .unwrap()
        .steps
        .retain(|s| !s.id.starts_with("sign-in:"));
    assert_eq!(
        tmt_remote::readiness::from_record(&unrecognized)
            .unwrap()
            .sign_in,
        Observed::Unknown
    );
    for missing in ["database", "rules", "verify"] {
        let mut malformed = record.clone();
        malformed
            .run
            .as_mut()
            .unwrap()
            .steps
            .retain(|s| s.id != missing);
        malformed.binding = Some(DeployBinding {
            plan_digest: "a".repeat(64),
            project: "demo-remote-1".into(),
            completed_at_ms: 1,
        });
        assert_eq!(
            tmt_remote::readiness::from_record(&malformed),
            Some(FirestoreEvidence::unknown()),
            "missing {missing}"
        );
    }
    record.binding = Some(DeployBinding {
        plan_digest: "b".repeat(64),
        project: "demo-remote-1".into(),
        completed_at_ms: 0,
    });
    record.run.as_mut().unwrap().steps[0].state = StepState::Unknown;
    let before_rules = tmt_remote::readiness::from_record(&record).unwrap();
    assert_eq!(before_rules.project, Observed::Enabled);
    assert_eq!(before_rules.rules, Observed::Enabled);
    let mut hosting_partial = record.clone();
    hosting_partial
        .run
        .as_mut()
        .unwrap()
        .steps
        .push(tmt_remote::deploy_run::StepRecord {
            cause: None,
            id: "hosting:release".into(),
            state: StepState::Unknown,
        });
    assert!(!hosting_partial.run.as_ref().unwrap().rules_attempted);
    assert!(hosting_partial.usable_binding().is_none());
    assert_eq!(
        tmt_remote::readiness::from_record(&hosting_partial)
            .unwrap()
            .rules,
        Observed::Off(R::Partial)
    );
    record.run.as_mut().unwrap().rules_attempted = true;
    let partial = tmt_remote::readiness::from_record(&record).unwrap();
    assert_eq!(record.usable_binding(), None);
    assert_eq!(partial.project, Observed::Unknown);
    assert_eq!(partial.rules, Observed::Off(R::Partial));
    assert_eq!(projected(partial)[0]["state"], "not-enabled");
    let run = record.run.as_mut().unwrap();
    run.state = RunState::Complete;
    run.steps[0].state = StepState::Done;
    record.binding.as_mut().unwrap().plan_digest = run.plan_digest.clone();
    let complete = tmt_remote::readiness::from_record(&record).unwrap();
    assert_eq!(complete.rules, Observed::Enabled);
    assert_eq!(projected(complete)[0]["state"], "unknown");
    assert_eq!(complete.tier, FirestoreTier::Unknown);
    assert_eq!(complete.quota, Observed::Unknown);
}

fn index_record(
    states: &[tmt_remote::deploy_run::StepState],
) -> tmt_remote::deploy_run::DeployRecord {
    use tmt_remote::deploy_run::{
        DeployBinding, DeployRecord, Run, RunState, StepRecord, StepState,
    };
    let digest = "a".repeat(64);
    let mut steps: Vec<_> = ["database", "sign-in:anonymous", "rules", "verify"]
        .into_iter()
        .map(|id| StepRecord {
            cause: None,
            id: id.into(),
            state: StepState::Done,
        })
        .collect();
    for (i, state) in states.iter().enumerate() {
        steps.insert(
            2 + i,
            StepRecord {
                cause: None,
                id: format!("composite-index:collection{i}:{}", "b".repeat(64)),
                state: state.clone(),
            },
        );
    }
    DeployRecord {
        inputs: None,

        superseded_runs: Vec::new(),
        deployment_id: "3f2b8c1e-5d4a-4e7b-9c1d-2a6f8e0b4c11".into(),
        binding: Some(DeployBinding {
            plan_digest: digest.clone(),
            project: "demo-remote-1".into(),
            completed_at_ms: 1,
        }),
        run: Some(Run {
            storage: None,
            plan_digest: digest,
            account: "owner@example.test".into(),
            authorized_at_ms: 1,
            state: RunState::Partial,
            rules_attempted: false,
            hosting: None,
            steps,
        }),
    }
}

fn recorded_index(record: &tmt_remote::deploy_run::DeployRecord) -> Value {
    let view = projected(tmt_remote::readiness::from_record(record).unwrap());
    view[0]["prerequisites"]
        .as_array()
        .unwrap()
        .iter()
        .find(|p| p["item"] == "indexes")
        .expect("sharing has an index prerequisite")
        .clone()
}

#[test]
fn complete_sharing_satisfies_guard_requirements_without_inventing_observations() {
    use tmt_remote::deploy_run::{RunState, StepState};
    let mut record = index_record(&[StepState::Done, StepState::Adopted]);
    record.run.as_mut().unwrap().state = RunState::Complete;
    let before = serde_json::to_vec(&record).unwrap();
    let evidence = tmt_remote::readiness::from_record(&record).unwrap();
    assert_eq!(evidence.tier, FirestoreTier::Unknown);
    assert_eq!(evidence.quota, Observed::Unknown);
    let value = projected(evidence);
    assert_eq!(value[0]["state"], "enabled");
    for item in &value[0]["prerequisites"].as_array().unwrap()[4..] {
        assert_eq!(item["state"], "enabled");
        assert_eq!(item.as_object().unwrap().len(), 2);
    }
    assert_eq!(value[1]["prerequisites"][0]["state"], "unknown");
    assert_eq!(value[2]["prerequisites"][3]["state"], "unknown");
    assert_eq!(
        human_lines(&value, &LAYERS)[0].what,
        "Page sharing is enabled. Each client stops itself before the free-plan limits. TMT does not check the project's remaining quota, so Firebase may still refuse requests."
    );
    assert_eq!(serde_json::to_vec(&record).unwrap(), before);
    for id in ["database", "sign-in:anonymous", "rules", "verify"] {
        let mut missing = record.clone();
        missing.run.as_mut().unwrap().steps.retain(|s| s.id != id);
        assert_eq!(
            projected(tmt_remote::readiness::from_record(&missing).unwrap())[0]["state"],
            "unknown",
            "missing {id}"
        );
    }
    assert_eq!(
        projected(FirestoreEvidence::unknown())[0]["state"],
        "unknown"
    );
}

#[test]
fn recorded_indexes_report_four_facts_without_promoting_mixed_evidence() {
    use tmt_remote::deploy_run::{DeployFault, StepState as S};
    let enabled = json!({"item":"indexes","state":"enabled"});
    let unknown = json!({"item":"indexes","state":"unknown","reason":"not-checked","next":DEPLOY});
    let building =
        json!({"item":"indexes","state":"not-enabled","reason":"building","next":DEPLOY});
    let not_ready =
        json!({"item":"indexes","state":"not-enabled","reason":"not-ready","next":DEPLOY});
    for (states, expected) in [
        (vec![S::Done, S::Adopted], enabled),
        (vec![S::Done, S::Building], building.clone()),
        (vec![S::Done, S::Pending], not_ready.clone()),
        (
            vec![S::Done, S::Failed(DeployFault::ProviderRejected)],
            not_ready,
        ),
        (vec![S::Done, S::Unknown], unknown.clone()),
        (vec![S::Building, S::Unknown], building),
        (vec![], unknown),
    ] {
        assert_eq!(
            recorded_index(&index_record(&states)),
            expected,
            "{states:?}"
        );
    }
}

#[test]
fn legacy_complete_indexes_are_unknown_and_other_layers_are_unchanged() {
    use tmt_remote::deploy_run::{RunState, StepState};
    let mut legacy = index_record(&[]);
    legacy.run.as_mut().unwrap().state = RunState::Complete;
    let mut verified = index_record(&[StepState::Done]);
    verified.run.as_mut().unwrap().state = RunState::Complete;
    let legacy_view = projected(tmt_remote::readiness::from_record(&legacy).unwrap());
    let verified_view = projected(tmt_remote::readiness::from_record(&verified).unwrap());
    assert_eq!(recorded_index(&legacy)["state"], "unknown");
    assert_eq!(recorded_index(&verified)["state"], "enabled");
    assert_eq!(legacy_view[1], verified_view[1]);
    assert_eq!(legacy_view[2], verified_view[2]);
    assert_eq!(legacy_view[0]["state"], "unknown");
    assert_eq!(verified_view[0]["state"], "enabled");
    assert_eq!(
        legacy_view[0]["prerequisites"][2],
        verified_view[0]["prerequisites"][2]
    );
}

#[test]
fn malformed_or_ambiguous_index_evidence_never_reports_ready() {
    use tmt_remote::deploy_run::{DeployFault, DeployOwnerAction, StepState as S};
    for state in [
        S::Unknown,
        S::Building,
        S::Failed(DeployFault::VerifyFailed),
    ] {
        let mut record = index_record(&[S::Done]);
        record.run.as_mut().unwrap().steps.last_mut().unwrap().state = state;
        assert_eq!(recorded_index(&record)["state"], "unknown");
    }
    let mut owner_action = index_record(&[S::OwnerAction(DeployOwnerAction::InitializeAuth)]);
    assert_eq!(recorded_index(&owner_action)["state"], "unknown");
    for id in [
        "composite-index:log",
        "composite-index:log:UPPERCASE",
        "composite-index::0000000000000000000000000000000000000000000000000000000000000000",
        "composite-index:log:extra:0000000000000000000000000000000000000000000000000000000000000000",
    ] {
        owner_action.run.as_mut().unwrap().steps[2].id = id.into();
        owner_action.run.as_mut().unwrap().steps[2].state = S::Done;
        assert_eq!(recorded_index(&owner_action)["state"], "unknown", "{id}");
    }
    let mut missing_separator = index_record(&[S::Done, S::Done]);
    missing_separator.run.as_mut().unwrap().steps[3].id = "composite-index".into();
    assert_eq!(recorded_index(&missing_separator)["state"], "unknown");
    let mut duplicate = index_record(&[S::Done]);
    let row = duplicate.run.as_ref().unwrap().steps[2].clone();
    duplicate.run.as_mut().unwrap().steps.insert(3, row);
    assert_eq!(recorded_index(&duplicate)["state"], "unknown");
}

#[test]
fn index_human_copy_and_wire_command_agree_without_changing_layer_aggregation() {
    for (observed, sentence, hint) in [
        (
            Observed::Off(R::Building),
            "Page sharing is not enabled. Firestore indexes are still building.",
            "Wait a few minutes, then run tmt remote deploy firestore.",
        ),
        (
            Observed::Off(R::NotReady),
            "Page sharing is not enabled. Firestore indexes have not been verified as ready.",
            "Run tmt remote deploy firestore.",
        ),
        (
            Observed::Unknown,
            "Page sharing is not checked. Firestore index readiness has not been checked.",
            "Run tmt remote deploy firestore.",
        ),
    ] {
        let evidence = FirestoreEvidence {
            indexes: observed,
            ..ALL_ENABLED
        };
        let value = projected(evidence);
        assert!(validate(&value, &LAYERS));
        assert_eq!(value[0]["prerequisites"][3]["next"], DEPLOY);
        let human = human_lines(&value, &LAYERS);
        assert_eq!(human[0].what, sentence);
        assert_eq!(human[0].hint.as_deref(), Some(hint));
        let mut malformed = value.clone();
        malformed[0]["prerequisites"][3]["next"] = json!(hint);
        assert!(!validate(&malformed, &LAYERS));
        malformed = value.clone();
        malformed[0]["prerequisites"][3]["nextLine"] = json!(hint);
        assert!(!validate(&malformed, &LAYERS));
        let partial_rules = projected(FirestoreEvidence {
            rules: Observed::Off(R::Partial),
            ..evidence
        });
        assert_eq!(partial_rules[0]["state"], "not-enabled");
        assert!(
            human_lines(&partial_rules, &LAYERS)[0]
                .what
                .contains("rules are only partly deployed")
        );
    }
}

/// The same signed HTTP lane the browser uses, with fixture-owned keys and sockets.
fn settings_wire(
    h: &Harness,
    client: &str,
    key: &ed25519_dalek::SigningKey,
    session: &str,
    sequence: usize,
    operation: &str,
    input: Value,
) -> Value {
    use ed25519_dalek::Signer;
    use tmt_remote::{
        canonical::{self, Envelope},
        pairing::now_ms,
        store::uuid_v4,
    };
    let id = uuid_v4().unwrap();
    let sequence = sequence.to_string();
    let now = now_ms().unwrap();
    let payload = input.to_string();
    let envelope = Envelope {
        kind: if operation == "session.open" {
            "control"
        } else {
            "request"
        },
        id: &id,
        correlation_id: None,
        machine_id: &h.machine_id,
        window_id: &h.window_id,
        client_id: client,
        session_id: session,
        sequence: &sequence,
        timestamp_ms: now,
        origin: &h.origin,
        operation,
        payload: payload.as_bytes(),
    };
    json!({"version":1,"profile":"local-v1","kind":envelope.kind,"id":id,"correlationId":null,
      "machineId":h.machine_id,"windowId":h.window_id,"clientId":client,"sessionId":session,"sequence":sequence,
      "timestampMs":now,"origin":h.origin,"operation":operation,"payload":canonical::base64url(payload.as_bytes()),
      "signature":canonical::base64url(&key.sign(&canonical::envelope(&envelope).unwrap()).to_bytes())})
}
fn settings_http(h: &Harness, request: &Value) -> Value {
    use std::io::Read;
    use tmt_remote::{
        canonical::{self, Envelope},
        crypto,
    };
    let mut connection = std::net::TcpStream::connect(h.addr).unwrap();
    connection
        .set_read_timeout(Some(std::time::Duration::from_secs(10)))
        .unwrap();
    let body = request.to_string();
    let action = if request["operation"] == "session.open" {
        "session"
    } else {
        "append"
    };
    write!(connection,"POST {}/append HTTP/1.1\r\nHost: {}\r\nOrigin: {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{body}",h.prefix,h.addr,h.origin,body.len()).unwrap();
    let mut reply = String::new();
    connection.read_to_string(&mut reply).unwrap();
    let (head, body) = reply.split_once("\r\n\r\n").unwrap();
    assert!(head.starts_with("HTTP/1.1 200"), "{head}: {body}");
    let reply: Value = serde_json::from_str(body).unwrap();
    assert_eq!(reply["correlationId"], request["id"]);
    let text = |key: &str| reply[key].as_str().unwrap();
    let payload = canonical::base64url_decode(text("payload")).unwrap();
    let envelope = Envelope {
        kind: text("kind"),
        id: text("id"),
        correlation_id: reply["correlationId"].as_str(),
        machine_id: text("machineId"),
        window_id: text("windowId"),
        client_id: text("clientId"),
        session_id: text("sessionId"),
        sequence: text("sequence"),
        timestamp_ms: reply["timestampMs"].as_u64().unwrap(),
        origin: text("origin"),
        operation: text("operation"),
        payload: &payload,
    };
    crypto::verify_signature(
        &h.machine_public,
        &canonical::envelope(&envelope).unwrap(),
        &canonical::base64url_bytes(text("signature"), 64).unwrap(),
    )
    .unwrap();
    if action == "session" {
        return reply;
    }
    serde_json::from_slice(&payload).unwrap()
}
fn settings_device(h: &Harness) -> (String, ed25519_dalek::SigningKey, String) {
    let device = door::Device::browser(h, 73);
    let door::Offered {
        mut owner,
        code,
        descriptor,
        ..
    } = door::open(h);
    let submitted = door::submit(
        h,
        device.body(&descriptor, &code, &device.key),
        Some(h.origin.clone()),
    );
    assert_eq!(owner.next()["event"], "candidate");
    owner.answer("confirm");
    let paired = owner.next();
    assert_eq!(submitted.join().unwrap().0, 200);
    let client = paired["clientId"].as_str().unwrap().to_owned();
    let opened = settings_http(
        h,
        &settings_wire(
            h,
            &client,
            &device.key,
            "new",
            0,
            "session.open",
            json!({"clientNonce":"11111111111111111111111111111111"}),
        ),
    );
    (
        client,
        device.key,
        opened["sessionId"].as_str().unwrap().to_owned(),
    )
}
#[test]
fn every_fixture_prerequisite_matches_control_and_signed_settings_on_real_sockets() {
    let template = door::core_fixture::Core::new();
    let executable = template.root.join("tmt");
    for (label, evidence) in scenarios() {
        let h = Harness::with_evidence_and_core(
            Timing::CONTRACT,
            FixtureEvidence::shared(evidence),
            door::core_fixture::Core::with_executable(Some(&executable)),
        );
        let (client, key, session) = settings_device(&h);
        let view = settings_http(
            &h,
            &settings_wire(
                &h,
                &client,
                &key,
                &session,
                1,
                "remote.settings.show",
                json!({"firestore":true}),
            ),
        );
        assert_eq!(
            view["firestoreLayers"],
            raw_request(&h, &json!({"op":"status","layers":true}))["firestoreLayers"],
            "{label}"
        );
        assert_eq!(view["firestoreLayers"], projected(evidence), "{label}");
        assert_eq!(
            view["firestoreBudget"],
            tmt_remote::firestore_limits::member()
        );
        assert_eq!(view.as_object().unwrap().len(), 5);
        let ordinary = settings_http(
            &h,
            &settings_wire(
                &h,
                &client,
                &key,
                &session,
                2,
                "remote.settings.show",
                json!({}),
            ),
        );
        assert_eq!(ordinary.as_object().unwrap().len(), 3);
        for (i, input) in [
            json!({"firestore":false}),
            json!({"firestore":true,"extra":1}),
            json!({"extra":1}),
            json!(null),
        ]
        .into_iter()
        .enumerate()
        {
            let refused = settings_http(
                &h,
                &settings_wire(
                    &h,
                    &client,
                    &key,
                    &session,
                    i + 3,
                    "remote.settings.show",
                    input,
                ),
            );
            assert_eq!(refused["error"]["code"], "REMOTE_INPUT_INVALID");
            assert!(refused.get("firestoreLayers").is_none());
        }
        assert!(h.core_calls().is_empty());
        let store = rusqlite::Connection::open(h.root.join("remote/remote.db")).unwrap();
        for table in ["entries", "operations", "management_receipts"] {
            let count: i64 = store
                .query_row(&format!("SELECT COUNT(*) FROM {table}"), [], |r| r.get(0))
                .unwrap();
            assert_eq!(count, 0, "{label}: {table}");
        }
        assert!(!h.root.join("remote/deploy.json").exists());
        assert!(!h.root.join("remote/deploy.lock").exists());
    }
}

#[test]
fn unconfigured_signed_settings_remains_empty_and_ordinary_status_unchanged() {
    let h = Harness::with_evidence(Timing::CONTRACT, std::sync::Arc::new(NotConfigured));
    let (client, key, session) = settings_device(&h);
    let ordinary = raw_request(&h, &json!({"op":"status"}));
    let view = settings_http(
        &h,
        &settings_wire(
            &h,
            &client,
            &key,
            &session,
            1,
            "remote.settings.show",
            json!({"firestore":true}),
        ),
    );
    assert_eq!(view["firestoreLayers"], json!([]));
    assert_eq!(raw_request(&h, &json!({"op":"status"})), ordinary);
    assert!(h.core_calls().is_empty());
}

#[test]
fn internal_native_activation_without_a_factory_is_typed_and_observations_stay_unchanged() {
    let h = Harness::new(Timing::CONTRACT);
    let ordinary = raw_request(&h, &json!({"op":"status"}));
    let objects = raw_request(&h, &json!({"op":"status","objects":true}));
    let answer = raw_request(
        &h,
        &json!({"op":"sync.activate","extension":"colab","version":3}),
    );
    assert_eq!(answer["error"]["code"], "REMOTE_STATE_UNAVAILABLE");
    assert_eq!(raw_request(&h, &json!({"op":"status"})), ordinary);
    assert_eq!(
        raw_request(&h, &json!({"op":"status","objects":true})),
        objects
    );
    assert!(!h.root.join("remote/firebase-auth").exists());
    assert!(!h.root.join("remote/native-budget").exists());
}

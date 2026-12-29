---
name: tmt-tests-refine
description: Review test cost and release holds, find duplicate or low-value coverage, and retire it with the owning squad.
---

# Review test value

Start with releases held without a product fault, slow jobs and repeated work.
Use `gh api` to read existing runs, attempts, jobs and failure logs. Include local
QA results where relevant. Record the source revision, time window, triggers,
sample and unread evidence. A green rerun cannot establish the cause.

## Decide with the owner

Give each candidate one issue row. Name the test, file and squad. Say what a
person could lose, how likely it is and why. Link confirmed non-product failures
and give their count over observed runs. Include cost per run and per day.
Leave uncertain causes open.

Read the proposed replacement. Name the case and compare inputs, failure paths,
observable results and where each runs. A mock cannot prove a real installation.
Two jobs running the same file may select different cases or fixtures. Identify
what would escape detection if either disappeared.

Recommend keeping, deleting, merging into a named test or moving off a gate.
When the log confirms a low-value test failed without a product fault, recommend
deleting it instead of repairing it again.
Get the owning lead's written agreement on the issue before removal. Explicitly
flag data loss, security, permissions, upgrades, restore and recorded severe bugs.
Keep those cases unless the lead expressly accepts the gap. Changes to required
checks or [publication gates](../tmt-release/references/main-cuts.md#publication-gates-and-recovery)
need tmt-lead review. Check mixed product versions before narrowing a hold.

## Verify the change

Use one PR per owning squad. Land replacement coverage first or in the same PR.
Remove obsolete fixtures and update discovery, shard inventories and guidance.
Never loosen an assertion, extend a timeout, skip or retry to obtain a pass.
Preserve the [four required checks](../tmt-release/references/ci-selection.md)
and their names. Follow [tmt-dev](../tmt-dev/SKILL.md) for affected checks.
Prove the remaining test catches the defect and runs wherever required.

State which behaviors lose coverage or why none do. Link the decision and runs.
Compare equivalent windows before and after. Give seconds per run, runs per day,
runner-minutes per day and confirmed false failures per run. Report gate wall
time separately because jobs overlap. Label estimates and missing measurements.

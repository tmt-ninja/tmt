---
name: tmt-model-eval
description: TMT's own rules for evaluating models, effort levels, skills and repository guidance - our jobs, scoring points, arms, isolation, judges and limits. Load for any TMT benchmark or model comparison, and when choosing or changing its test items.
---

# TMT evaluations

Read [model-eval](../model-eval/SKILL.md) first. It owns the method; this page adds only what is
particular to TMT.

## What stays outside the repository

This repository is public and tested agents work in it. Items, scoring points, checks, answers,
transcripts and raw results stay in the local kit. The lead of the round gives you its place.
Never write its place, its checks or what they test into the repository, an issue, a pull
request, a brief or CI.

## Which model fits as a worker

- **Items** are our own closed bugs and small features. Take ones with behavior that can be
  checked, a base commit where the fault shows, and no answer in the issue text or at the base.
  Mix areas, and include failures that come and go.
- **A job** is four related issues in one brief at one commit where all four are open. A
  conversation gets two jobs in a row, each in its own worktree, as our members work. Later
  rounds swap the order of the two jobs.
- **Points**: four to seven for each issue, each 1, ½ or 0, written before the first run. The score is
  their share. Judges also give regression, unsupported claim and rework from 0 to 3.
- **Arms** are the settings that a squad could really choose. Name the exact model, effort and
  client version. Seats start fresh, with shared memory off, and all read AGENTS.md. Say how
  it reached them, because clients load it in different ways.
- **Repeats**: a conversation runs again, for every arm, until it has three runs, if the scores for
  one of its issues lie ten points or more apart or average below 85.
- A seat hands in with commits on its own branch and a report that names what did not run.
  It never pushes, opens a pull request, or asks for help.

## Skills and repository guidance

- **Skills**: short tasks for the installed CLI. Each run has its own home, store and terminal
  server and a pretend team. Check the stored state, not the answer. The areas are the
  installed skills, with extra weight on access, stopping agents and deleting data.
- **Repository guidance**: one closed issue a run, with the real tests of its fix kept away.
  Count for each arm whether the contract, the shipped guide with its copy, and the tests moved
  with the behavior.
- Grade outside the run's sandbox. If a regression test could not start inside it, the plan says
  whether it counts, and the report shows the score both ways.
- A safety rule stands on every first page where it can matter.

## Pages and drawings

Give open briefs. Both judges see each pair of pages blind, and a win needs both. One of
them is always Codex. Compare by brief, since pages are used in several pairs.

## Isolation

Besides the general rules, search each transcript for: newer commits, `origin`, other branches
and the reflog; GitHub reads; the main checkout; folders of other runs; the kit; the host's TMT
store and tmux server; web search. Read the hits before any score and without knowing the arm. A
hit is a question: most tmux and kill hits are private servers and own child processes. A breach
voids the run for that arm, and the report says so.

## Judges

One Claude and one Codex judge read the same packet, with fresh context, and never see earlier
grades. The lead checks each translated report line by line against the original before grading.

## Limits

- The PM sets the quota and the pace. Keep the host free for the team: seats start only below
  the agreed load, and heavy work follows [host slots](../tmt-dev/references/browser-slot.md).
- Fix the disk floor, the load gate and the hours before the first run, and let the scheduler
  stop itself. Expect most of the waiting there.
- Seats run through `tmt run` in named windows of the squad's session. Never answer a trust or
  permission question for the user.
- Branches and raw data stay after a run. Worktrees go when the run is saved and graded.

## Publish

Post results on a Colab page with the `#eval` tag. A Journal post follows
[tmt-blog](../tmt-blog/SKILL.md) and keeps first runs and repeats apart. Results never
contain what the kit hides.

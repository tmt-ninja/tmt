---
name: model-eval
description: Plan, run, grade and report a fair evaluation of models, effort levels, prompts or skills on real work, in any project. Load before planning runs, choosing tasks or judges, or reading results.
---

# Evaluations of models and prompts

An evaluation answers one question that somebody will decide on. If no answer would change
what they do, do not run it. This page is the method. A project adds its own page with its
tasks, tools and limits.

## Choose the test

| Question                                       | Tasks                                                    | First measure                             |
| ---------------------------------------------- | -------------------------------------------------------- | ----------------------------------------- |
| Which model or effort fits the daily work?     | Solved real tasks, given the way the work really arrives | Required points met, by two blind judges  |
| Does a shorter prompt or skill still work?     | Many short tasks, worded as a person would               | A check of what the agent really did      |
| Can project guidance go?                       | Solved real tasks, one in each run                       | Hidden tests, then a blind rubric         |
| Which model makes better pages or pictures?    | Open briefs; tight briefs show no difference             | Blind pairs, with "no difference" allowed |
| Does a model lose the thread in long sessions? | Two jobs in one conversation, in more than one order     | Second job against first, by conversation |

Test what the work is like. A model that is good at one task may do worse when four arrive
together and the conversation is compacted.

## Order of work

1. **Plan, then freeze.** Before the first run write down the question, arms, tasks, repeats, one
   main measure, the rule for "shown", what voids a run, the budget, and what the test cannot
   show. Later changes are added with time and reason, never edited in.
2. **Prove the tasks.** The fault shows at the start. Each check passes on two different correct
   ways and fails on a wrong one, without a model. Write the scoring points from the task text,
   by behavior, before anybody works on it.
3. **Prove the isolation.** A run must not reach the solution, newer versions, other runs, the
   checks or the user's own data. Try to break out once, and search every transcript afterwards.
   Then try the project's own tests and tools in there without a model. What fails there fails
   for every arm: mend it, or name it in the plan.
4. **Pilot** each task once. Drop unfair checks, not hard tasks. Pilot runs do not count.
5. **Run** all arms of a task in the same hours, under the same limits, in shuffled order. Same
   brief, start and tools for every arm, and no memory from other sessions. Only a fault of
   the provider or the harness voids a run, never its result.
6. **Save** transcripts, changes and metadata before any cleanup: model, effort, arm, tokens,
   price, time and versions.
7. **Grade blind**, as below.
8. **Look at the noise before the scores.** How far do the judges agree, and how far do
   versions of one task spread? That decides how many repeats you need.
9. **Report**, then propose. The decision belongs to the owner.

## Grade

- Use two judges from different vendors, each in a fresh conversation, with equal weight.
- Remove names, models, branches and paths, and put all reports into one language and one
  layout. Keep every claim and every admitted gap. The key lies elsewhere.
- Judges score the points from the work itself, not from its report, and name the case that fails.
  Let them mark regressions and claims that the work does not support.
- When a judge is the same model as an arm, show each judge's result apart.
- An arm that joins later is graded together with one or two solutions that have a score already.
  Their shift tells whether the judges have moved.

## Read the result

- **One run is not a ranking.** Compare the gap between two arms with the gap between two runs
  of one arm. If they are alike, there is no winner.
- Repeat where the noise asks for it, with the same number of runs for every arm, whatever
  the first result was.
- Average the repeats of a task first. More runs or more judges are not more tasks. Tasks of
  one conversation hang together, so check the difference by conversation as well.
- With many comparisons, one that is just clear can be chance.
- Take price from the tokens in the transcript. It varies between runs like the score, so give it
  for all runs. Say which parts are missing.
- A second job that scores lower than the first may only be harder. Compare arms on the same
  pair of jobs, not a job with another.

## Tests of prompts and skills

- Compare the full text, a middle text and principles only. Someone who has not seen the tasks
  writes the short texts.
- Report what is always loaded and what a run really read. A shorter page can move the
  reading elsewhere.
- Ask "not clearly worse": the lower bound of the difference stays above a margin fixed
  before the runs. That is never "better".
- Test a shorter text with a model of each vendor that will use it. The same cut can cost one
  nothing and another a habit.
- Hidden tests of a clear task reach their ceiling. Write into the plan which files a full
  change must touch, such as contract, guide and tests, and count them by script for each arm.
- What no run loaded is not useless: the tasks did not reach it. Before a rule about security
  or data loss goes, find the contract or test that holds it.
- Report safety for each arm as pass or fail, with each failure. Never average it.
- After you change a text to close a gap, test it on tasks that did not show the gap.

## Keep a set of tasks alive

- Note what each task was used for. One that helped to write a text or choose an arm is used
  up for that question. Keep some sealed until the end.
- Harden or drop a task that every arm solves. A changed task gets a new number.
- Keep tasks, checks, answers and transcripts where no tested agent can read them.

## Report

Lead with the answer and its limits. Show the sample beside each result as a product: tasks ×
arms × runs. Then give each measure with its error, the table by task, the price, every
exclusion, and each correction made after the freeze with both figures. Say "no difference
shown" with the size that the test could have shown.

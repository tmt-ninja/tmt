# Page path measurements

`BenchmarkPagePath` in `go/internal/adapters/colab/serve/path_bench_test.go` measures the serve's
read and write path on two fixed pages. Report its numbers, before and after, in every PR that changes
that path. It is a developer tool, not a CI gate; the
[comparison rules](../../tmt-e2e/references/performance-probes.md) apply.

```sh
cd go
export TMT_COLAB_BENCH_FIXTURES="$(mktemp -d)"
env -u TMUX -u TMUX_PANE go test ./internal/adapters/colab/serve -run '^$' \
  -bench 'PagePath/normal' -benchtime 20x
env -u TMUX -u TMUX_PANE go test ./internal/adapters/colab/serve -run '^$' \
  -bench 'PagePath/heavy/(build|size|fold|restart|read|open|edit|answer)' -benchtime 7x
env -u TMUX -u TMUX_PANE go test ./internal/adapters/colab/serve -run '^$' \
  -bench 'PagePath/heavy/images' -benchtime 2x
```

`BenchmarkPageGrowth` runs the same operations on a page whose visible content stays the same while its
edits reach 4, 16 and 32 times that content. The `private` and link-shared `shared` fixtures drop
replaced text when the tail is combined. The `deleted` fixture keeps blocks within the seven-day restore window. A cost that
rises along the curve is paid for the past. Report it for a change to what a page stores or loads:

```sh
env -u TMUX -u TMUX_PANE go test ./internal/adapters/colab/serve -run '^$' \
  -bench 'PageGrowth' -benchtime 10x
```

`BenchmarkPageStore` (`-bench PageStore -benchtime 150x`) measures the page store, which is off, on the same
pages: `load`, `type`, `rewrite` and `delete-and-restore`. Compare them with `restart` and `edit` above. Unlike
those, a save there ends only when the disk has it, about 4 ms on a Mac.

Building its pages takes two to four minutes, once with the variable set. The points differ in how much
tail is not combined yet, so compare the same point before and after. Use a fresh fixture directory
for each revision when measuring a change to how the history itself is collected.

The first run of a page builds it; the heavy one takes about a minute. The variable keeps the built
pages, so two revisions are measured on the same bytes: without it each run builds its own. To
compare with a revision that lacks the benchmark, copy the benchmark and the test files it shares into a
scratch worktree of that revision. Every operation runs on a private copy under `/tmp`; no browser,
Remote or real space is involved.

| Page   | Content                                                                                                      |
| ------ | ------------------------------------------------------------------------------------------------------------ |
| normal | 60 paragraphs of 400 B, 7 questions, 2 mockups, 8 images                                                     |
| heavy  | 1,300 paragraphs of 2.9 KB, each rewritten twice, 1,170 then deleted; the same questions, mockups and images |

| Operation | What one run is                                                                    |
| --------- | ---------------------------------------------------------------------------------- |
| size      | No timing: stored state beside the blocks still shown                              |
| fold      | The first read of a page that has no stored copy                                   |
| restart   | The first read after a start, from the stored copy                                 |
| read      | Another read of the same, unchanged page                                           |
| open      | Dial, hello and catch-up, with every frame acknowledged at once                    |
| edit      | One block insert, from send to result                                              |
| answer    | An owner tab's answer to a question, then one small request behind it              |
| images    | The permission checks of all 8 images as one mint batch, without Remote's own work |

| Metric                      | Meaning                                                                           |
| --------------------------- | --------------------------------------------------------------------------------- |
| page-loads                  | Times the page's stored state was loaded from SQLite                              |
| db-read-B                   | Page loads times the stored state's size. SQLite's own counters miss large values |
| db-write-B                  | Database pages written; the rollback journal is not counted                       |
| decodes, decoder-B          | Decoder children, and the bytes sent to and received from them                    |
| writer-held-ms, hub-held-ms | Time each server lock was taken, sampled about every 20 µs                        |
| receipt-ms                  | The part of `answer` until its receipt                                            |
| stored-B, live-B            | State bytes stored, and the JSON of the blocks not deleted                        |
| records                     | Rows kept for the page's updates, with or without their text                      |

Counts and bytes barely depend on the host; compare those first. Times need a quiet host.

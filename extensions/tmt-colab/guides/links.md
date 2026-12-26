Annotation/Chat links use `/page/SHORT`. Every CLI page argument accepts a full UUID
or a lowercase UUID-shaped prefix of at least eight characters. It also accepts the
page's work number, such as `W-116`, in any letter case. The CLI resolves
it against the verified owner catalog, including retained deleted IDs, and returns
full `pageId` values. If `COLAB_PAGE_AMBIGUOUS` lists candidates, ask which page is
meant; if deleted or missing, report that instead of guessing a different page.
Older links use `/colab/p/SHORT`, `/p/SHORT` (a page-ID prefix or the page's work number, such as `W-116`, follows `/p/`) or `#space=SPACE&path=%2Fpages%2FPAGE`. Decode the `path` fragment
value; the page ID follows `/pages/`. If the requested work needs the page, read
it through `tmt colab page read`; retain its revision for changes.
To link to an element of a page, append `#ELEMENT-ID` to the `/page/SHORT` link, where the element's
`id` is letters, digits, `_`, `.`, `:` or `-`; `#anchor=ELEMENT-ID` is the same. The page opens
scrolled to that element, or opens with a note when the page has none. Any other fragment is ignored
and the page opens at the top.

To refer inline to a discussion rather than a page element, use `tmt-thread-ref`; see
[components](components.md#thread-reference) for the exact attributes and thread lookup.

## Cite in replies

In a Chat or comment reply, cite a page as `colab://page/PAGE_UUID` (its full `pageId`) and a
block as `colab://block/PAGE_UUID/BLOCK_UUID`, which `tmt colab block link PAGE BLOCK` prints.
Either may name this page or another, and both join this page's resources. In prose, name a page by
its work number (`W-116`: the `workNumber` that `ls`, `show`, `open` and `page create` report) so
people can find it; a page without one is named by its title. In the reply itself,
only a block token for this page, written bare rather than in code or a Markdown link, shows as
a jump chip; other tokens stay plain text. Never paste the `http://127.0.0.1:PORT/...` link
that `show` or `create` prints: it opens only on this machine, at this door's port.

## Read and change thread status

Read authenticated discussion before changing status:

```sh
tmt colab threads PAGE --json
tmt colab threads resolve PAGE THREAD --json
tmt colab threads reopen PAGE THREAD --json
```

An Ask quotes only the previous turn and names its thread; read the whole thread with
`tmt colab threads PAGE --thread THREAD --json` before answering when earlier turns matter.

Use the full page and thread IDs returned by the query. Resolve or reopen only
when the user's request authorizes that change. A status action changes neither
page HTML nor comments; an already-effective state is a no-op. Deleted threads
and the page-level Chat thread cannot receive status actions. The caller name is
a display label, never authority.

Agent CLI Resolve and Reopen notify no one. A person's browser Resolve attempts to
notify uniquely identified mentioned agents, replied or not. Partial or uncertain
delivery neither undoes the resolution nor promises receipt or authorizes resending:
read the thread and delivery state first.

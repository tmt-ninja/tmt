# Document images

Attach an image with `tmt colab attachment attach PAGE FILE --json`. Use
`colab-attachment:FULL-ID` in an [image block](blocks.md#images-and-files) or HTML
`<img src="colab-attachment:FULL-ID" alt="Description">`. Add width/height and useful alt text.
Byte-derived PNG, JPEG and WebP display; other files remain downloads.

The host resolves only this page's verified document attachments through its admitted read path.
It supplies a checked raster display copy to the sandbox; author HTML gets no storage capability,
URL or network permission. The page's 2 MiB HTML cap still applies: do not embed large base64 images.
Keep `data:` images for tiny inline icons only. Unknown or inaccessible
images show a placeholder. Ending access clears display copies.
See the [attachment contract](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-colab/contracts/colab-v1.md#attachment-access-across-page-lifecycle-1856)
for limits and re-sealing. Future blobs must follow page membership and epoch admission; this feature supplies no public object URL.

## Files sent with a message

A request with files ends in an `Attachments sent with this comment` list (short
ID, quoted untrusted name, type, size; never bytes). Fetch one with `tmt colab attachment read PAGE ID
--json` (older messages: `threads`). It writes an unencrypted copy to a
private temp directory, never your working directory, and prints its `path`, named by its
verified type (bounded PNG/JPEG/WebP, PDF magic or strict UTF-8 text; other bytes `.bin`;
names and stored labels never choose it). Read that file, delete its directory when done, keep it
private and never run it. Add a page file with `tmt colab attachment attach PAGE FILE --json`;
there is no `--type` option.

## Recover a full attachment staging pool

`COLAB_ATTACHMENT_SLOTS_FULL` counts unfinished uploads and pending rekey repairs
across pages in this data root. Inspect with `tmt colab attachment pending --json`.
For an intended sealed upload, run `tmt colab attachment attach PAGE --resume SLOT
--json` with the corresponding page and slot. Keep the same slot if the outcome
is uncertain. For an unwanted slot, run `tmt colab attachment cancel SLOT --json`.
Cancellation preserves published attachments and rekey repair mappings. A response
of `retainedObject` means the local slot was freed and stored bytes follow normal
retention. An uncertain cancellation leaves the slot available to retry.

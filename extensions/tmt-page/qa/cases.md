# Colab QA cases

An outline of what a person checks in a running Colab: one case per feature, not per button. It
becomes the list of the tmt-qa squad. Automated tests stay the gate. A case belongs here when the
flow crosses devices, agents or connections, or when only a person can judge the result.

## Case format

Each case is a heading with its ID and feature, followed by these fields:

- **Kind:** functional, visual or performance.
- **Severity:** high (work is lost, or a main flow stops), medium (there is a way around it) or low.
- **Steps:** what to do, in order.
- **Expected:** what must be true afterwards. A performance case names its target.

IDs are never reused. A removed case leaves a gap.

## Chat and comments

### QA-001 Send in Chat while the page reconnects

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page and its Chat, and choose an agent.
  2. From a terminal, create another page, then edit the open page with `tmt page patch`.
  3. Send a message in Chat right after the edit.
- **Expected:** The message is recorded once and reaches the agent once. Chat does not say "Not
  sent", and the text is not lost.

### QA-002 Annotate while a thread's status is being saved

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. On a slow connection, resolve a thread.
  2. Before it settles, select a passage, choose Annotate and type.
- **Expected:** The window opens at once and takes the text. When the status settles, the window
  stays open and keeps what was typed.

### QA-077 Send a comment to two agents

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Select a passage, choose Annotate, name two agents and press Enter. Watch the window.
  2. At once, reply in the discussion that opens, naming one of the agents.
  3. Repeat step 1 with one of the agents stopped just before Enter.
  4. Repeat step 1 with the network off.
  5. Repeat step 1 and at once load the page again; stay when the browser asks. Do the same in Chat.
- **Expected:** In step 1 the window closes as soon as the comment is stored, and the discussion
  shows the delivery to each agent. The agents get the comment before the reply. In step 3 an agent
  that was not reached stands at the comment with "Ask again". In step 4 the text stays in the
  window with the reason and Retry. In step 5 the browser asks while an agent is still to be asked,
  and after staying both agents get the comment.
- **Automated by:** `e2e/annotation-pending.spec.ts` (#9222).

### QA-091 Pair a browser again with an unsent message

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page as the owner. Type a message in Chat and one in a discussion, and send neither.
  2. On the machine, remove this browser's pairing. Read the page.
  3. Pair the browser again and open the same page.
  4. Load the page again.
- **Expected:** In step 2 one notice stands in the page's place. It says that what was typed is
  kept, and shows none of it. In step 3 both messages are back in their boxes. Nothing was sent to
  an agent, and in step 4 each message is there once.
- **Automated by:** `stress/connection-soak.spec.ts` and `test/draft-store.test.ts` (#8014).

### QA-092 Close the phone's browser while a photo uploads

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page on a paired phone with a slow connection, 150 ms each way. Open Chat.
  2. Send a photo of about 3 MB with a few words. Read the line under the message.
  3. Close the browser while the line says that the photo uploads. Open the page and Chat again.
  4. Send the photo again. Wait until the line says "Photo saved", then close and open again.
  5. Send another photo and cut the connection for a few seconds while it uploads.
  6. Do step 5 again, and cut it for more than a minute. Press Retry when the connection is back.
- **Expected:** The message stands in Chat at once, and the line under it says "Uploading photo…" with
  a percent. A computer's browser asks before it leaves; a phone's may not. In step 3 the words are
  back with "Not sent. The photo was not saved: attach it again." In step 4 the line changes and
  nothing moves, and the photo is there after opening again. In step 5 the percent goes on from where
  it stopped, without a press. In step 6 the message says "Not sent.", and after Retry the percent goes
  on from where it stopped.
- **Automated by:** `acceptance/owner-phone.spec.ts` and `e2e/chat-upload.spec.ts` (#9337).

### QA-003 See an image from Chat on a second device

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open the same page and its Chat on two paired devices.
  2. Send an image in Chat from the first device.
  3. Create another page, then scroll to the image on the second device.
  4. On a test server that can delay image checks, reload with the image in view. Let the
     first check time out and the next one finish. Repeat with both checks timing out.
  5. With Chat open on the second device, send three images in one message from the first device.
- **Expected:** Every image appears on the second device without a reload. A single timeout
  recovers without a click or an access denial. After two timeouts the tile offers Retry
  and stops trying on its own. An unreadable image shows a reason and offers Retry.
  The tile never stays on "Opening".

### QA-054 Reload Chat with a picture while the disk is busy

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Pair two browsers with one page. In the first, send a picture and a text file in Chat.
  2. In the second, open Chat. Keep the disk of the computer that runs TMT busy, for example by
     copying a large folder.
  3. Reload the second browser and open Chat again. Do this 20 times. Each time also open the picture
     and download both files.
- **Expected:** The picture appears by itself after every reload. It never stays on "Opening…", and no
  message says that it could not be opened. Both downloads equal the files that were sent.
- **Reproduce:** `TestAGrantOutlastsAHeldSessionLock` in `go/internal/adapters/remote/objecthub` fails
  on a version without the fix. By hand it is rare: 240 rounds on test machines did not show it.
- **Verify:** 20 rounds out of 20 as expected.
- **Automated by:** the same test. It holds the session for longer than one check waits, in one
  process. The paired-device test in `acceptance/attachments.spec.ts` covers the reload in a browser.
- **Origin:** #7859

### QA-408 Change the Owner of a page and ask the new one

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Let agent A make a page with a question that names no agent. Open it, and look under the title, in
     More, in About, and in the Info of a reader by link.
  2. Change the Owner under the title to agent B. Write in Chat, comment on a passage, and answer the
     question. Load the page again and repeat.
  3. Open a page of a version before this one that has only a creator, one whose creator and Owner
     differ, and one with neither. Send a Chat message on each.
  4. Set the Owner to Unassigned and write in Chat. Set it with `tmt page set PAGE --owner A`, then
     with `tmt page creator PAGE B`.
  5. Keep a tab of the version before open, upgrade, and change the creator there.
- **Expected:** The page names one agent, the Owner, in each place, and More and Info offer no creator.
  About still says who made the page. After step 2 each message goes to B and none to A; what was sent
  before stays with A. In step 3 the first page shows its creator as the Owner, the second its Owner, and
  the message goes to that agent; the third asks nobody. With Unassigned nobody is asked. Both commands
  change the Owner under the title. The tab of step 5 says to load the page again and changes nothing.
- **Reproduce:** On alpha.771, change the Owner under the title and write in Chat: A gets the message.
- **Automated by:** "the Owner under the title gets the page's new Chat, comments and answers" in
  `acceptance/page-author.spec.ts`; the pages of step 3 by `pageschema/owner_test.go`, and step 5 by
  `serve/edit_requests_test.go` and `serve/socket_test.go`.
- **Origin:** #9439

### QA-004 Open a long page with many comments

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. On a slow or busy machine, open an HTML page of about 400 paragraphs with 100 or more comments
     on its text.
  2. Scroll through the page while it opens.
- **Expected:** Every comment has its mark within 2 seconds after the text appears, and scrolling
  stays smooth meanwhile. On a page too large to search in full, the marks that were found are
  there, and each other comment says the page is too large to look up its text.

### QA-005 Answer, review and mark read on a long page

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. On a slow or busy machine, open an HTML page of about 400 paragraphs that has a question, a
     review section and a reading section.
  2. Choose an answer and select Send, then confirm the review and mark the reading as read.
- **Expected:** All three can be used within 2 seconds after the text appears. On a page too large
  to search, the question says why the answer cannot be sent, and the review and the reading say
  that the page is too large to look them up. None of them is an empty space or a disabled button
  without a reason.

### QA-006 Lose the connection while a page is open

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks and wait until it shows its content.
  2. Stop Colab with `tmt page stop`, and type in a block.
  3. Start Colab again with `tmt page serve --background`.
- **Expected:** Within 15 seconds after the stop, the page says that it is reconnecting and that what
  you type is kept. After the start it reconnects without a click or a reload, and the typed text is
  saved once.

### QA-007 Keep a page open while agents create other pages

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks and leave it open.
  2. Create two other pages with `tmt page create --title Other --no-open`.
  3. Insert a block into the open page with `tmt page block insert PAGE --type paragraph --text Hello`.
  4. In the open page, add a comment, and send a Chat message with an image.
- **Expected:** The new block appears within a second, and the page never says that it is reconnecting.
  The comment and the message are sent the first time.

### QA-055 Make pages and add blocks at the same moment

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Start Colab in a private store. Make eight pages at the same moment:
     `for n in 1 2 3 4 5 6 7 8; do tmt page create --title "P$n" & done; wait`
  2. Add eight paragraphs to one page at the same moment, with `tmt page block insert`.
  3. Stop Colab and do both again.
- **Expected:** Every command succeeds. There are eight new pages each time, and each paragraph is on
  the page once.
- **Reproduce:** On a version without the fix, step 1 refuses seven of eight with `COLAB_DENIED`, step
  2 some with `COLAB_STALE_BASE`, and step 3 most with "Colab is not running".
- **Verify:** Three rounds out of three as expected.
- **Automated by:** `TestCommandsAtTheSameMomentAllSucceed` in `go/internal/pagecmd`. It fails on
  commit `fa24af41e2`.
- **Origin:** #8997

### QA-008 Create a design system

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. Open the Design tab and select New design system.
  2. Enter a long name without spaces and select Create. Note the time until the dialog closes.
  3. Open the Button page of the new system. Note the time until its examples are drawn.
  4. Start another system with the same options and a different name. Interrupt the connection
     during page creation. Reconnect and use Resume or Try again if offered. After reload,
     compare the two systems' page lists.
- **Expected:** The dialog counts the pages while it works and closes within 15 seconds. The Button
  page shows its examples within 3 seconds after it opens, and every page of the system has its
  content. Time the uninterrupted run only. The resumed system has the same pages in the same
  order, each listed once with its content. At 390 × 420 the full Resume explanation is visible
  above the footer. A long unbroken name fits the overview and the Button page.

## Editing and conversation

### QA-009 Edit a block while Chat holds a draft

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks, start a Chat message with an agent mention and close Chat.
  2. Insert a heading with the slash menu. Type a title, undo the edit and redo it.
  3. Reopen Chat, send the draft once and reload after the reply arrives.
- **Expected:** The heading keeps its final title. The draft keeps its text and recipient until
  Send. After reload there is one message and one reply.

### QA-073 Move selected blocks together with the keyboard

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open a page with five different paragraphs. Click the second, press Escape and press
     Shift+Down twice to select the middle three.
  2. Press Option+Shift+Down (Alt+Shift+Down on Windows or Linux). Undo once.
  3. Press Option+Shift+Up (Alt+Shift+Up on Windows or Linux). Undo once.
  4. Repeat in light and dark themes at 1440 and 390 pixels wide.
- **Expected:** The same three blocks move past the fifth paragraph together in step 2 and
  before the first in step 3. They stay selected in their original order. Each single Undo
  restores the five paragraphs to their starting order.
- **Automated by:** `e2e/block-keys.spec.ts` (#9139).

### QA-070 Read the selected words while writing a comment

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. Open an HTML page with a sentence in light text (`#dfe6ee`) on a dark background
     (`#12161c`) and another in white on a blue card (`#2563eb`). Check that both sentences
     are readable before selecting them.
  2. Drag across the first sentence with the mouse, release and choose the comment action.
     Type in the comment field. Check the words on the page while the field has focus.
  3. Repeat on the blue card. Try selecting with Shift and the arrow keys where supported.
     Check that the intended words are selected before opening the comment.
  4. Clear the selection, press C and click a passage to comment on it. Type in the field.
     Repeat each method on both backgrounds in light and dark themes.
- **Expected:** The words stay readable against their highlight while the comment has focus.
  The displayed text has at least 4.5:1 contrast against the displayed background.
- **Control:** Select inside the page itself. A scripted range without focus can skip the
  frame's blur event and give a misleading contrast result (#9192).

### QA-059 Undo beside another person's typing

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks in two tabs. Give one paragraph a link and a bold word.
  2. In the first tab type inside a word before the link. In the second tab type at the start of
     the same paragraph. Undo in the first tab, then redo.
  3. In the first tab type a few new words. In the second tab type in the middle of them. Undo in
     the first tab.
  4. Reload both tabs.
- **Expected:** The link and the bold stay on the words they were on. In step 3 the first tab's
  words go and the second tab's stay. Both tabs show the same after the reload.

### QA-064 Paste a long document at once

- **Kind:** functional
- **Severity:** high
- **Covers:** #9118, #9069. Text of 70 KB or more in one paste stopped the page, and all of it was lost.
- **Setup:** `tmt page settings page-store on`. It is off by default, and without it one paste holds 64 KB:
  see step 7.
- **Steps:**
  1. Make text of paragraphs of 5,000 characters, with an empty line between them: 50, 70, 120 and 600 KB.
  2. Open a page on two devices. Type a few words, then paste the 50 KB below them. Go on typing at once
     on the other device. Do the same with 70, 120 and 600 KB on a page of their own.
  3. After each paste press Undo once, then Redo. Load the page again.
  4. Paste 600 KB on a slow connection. Turn the network off while "Saving your change…" shows, then on.
  5. Paste it once more and load the page again before it is saved. Leave when the browser asks.
  6. Send one `tmt page block batch` of ten paragraphs with 45 KB each, then one of more than 4 MiB.
  7. In a space with the page store off, type a few words, paste 70 KB, and type on.
- **Expected:** Each paste is there whole and once: for both people, for `tmt page read` and after
  loading. One Undo takes it back and nothing else. The words typed before and meanwhile stay. After
  step 4 the paste is there once. After step 5 all of it is there or nothing, never a part. The batch of
  450 KB is taken, and the last one is refused with the limit and what to do. The page never stops. In
  step 7 nothing is pasted, a notice says the size, what fits and what to do, and all typed words are saved.

### QA-075 Paste a document of many paragraphs

- **Kind:** functional
- **Severity:** high
- **Covers:** #9122. More than 200 paragraphs went in as one block of plain text, or not at all.
- **Setup:** `tmt page settings page-store on`, except in step 8.
- **Steps:**
  1. Make text of 200, 257, 1,000, 2,000 and 2,100 short numbered rows, each twice: as plain text with an
     empty line between the rows, and as HTML with one `<p>` for each row. Make a Markdown list of 1,000
     items too.
  2. For each up to 2,000 rows, on a new page with two blocks: put the caret at the end of the first
     block and paste. Read the page with `tmt page block ls`. Load it again. Then type a word.
  3. On another new page paste the same text, press Undo once and Redo once, with `block ls` and a reload
     after each.
  4. Paste the 2,000 rows on a new page and load it again before the paste is saved. Leave when the
     browser asks.
  5. Paste the 2,100 rows below a sentence.
  6. Paste the 2,000 rows, press Undo, and paste them again. Then press Redo.
  7. Paste one paragraph of 200 KB without a line break: sentences, and Chinese sentences without spaces.
     Press Undo once.
  8. In a space with the page store off, paste the 200 rows and then the 257 and the 1,000 rows, each on
     a page of its own.
- **Expected:** Each row or item is a block of its own, once and in its order, between the two blocks, in
  the browser, in `block ls` and after loading. The typed word is at the end of the paste. One Undo takes
  the whole paste and leaves the first block as it was. The page answers again within seconds. After step 4
  all rows are there or none. In step 5 nothing changes, the sentence stays, and a notice says how many
  blocks the paste makes and how many fit. In step 6 the second paste changes nothing; the notice also says
  that what was undone counts for seven days and that Redo brings it back, which it does. After step 7 the
  text is in several paragraphs, each cut after a sentence, with no letter lost, and one Undo takes all of
  them. In step 8 the 200 rows are blocks, and the others are one block of plain text with a notice that
  says why.

### QA-027 Type for a long time without a pause

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks in two tabs of a private test space.
  2. Type in one block for five minutes without stopping for long. Edit another block in the
     second tab meanwhile.
- **Expected:** No edit is refused as too many changes. Both tabs show the same text at the end,
  and after a reload.

### QA-071 Type immediately after choosing Edit anyway

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. At 1440 px, click between two letters in an unlocked paragraph. Type `NEW` and reload.
     Check that the letters stayed where you clicked before testing the locked paragraph.
  2. On a fresh copy, have an agent lock the paragraph with `tmt page block lock PAGE BLOCK`.
     Click in the same place, click Edit anyway and type `NEW` immediately without clicking again.
  3. Check the paragraph on screen, with `tmt page block get PAGE BLOCK --json` and after reload.
  4. Repeat on a fresh copy with Enter on Edit anyway. Repeat all steps at 390 px.
  5. At both widths, open a shared page as a visitor with an edit link. Click inside a paragraph,
     type `NEW` immediately and reload. Visitors see no agent lock question.
- **Expected:** The caret stays at the chosen position. Each check shows `NEW` there exactly once,
  with the original letters on either side.
- **Reproduce:** On published alpha.764 both unlocked controls passed. In all four locked trials
  the editor lost focus and none of the letters appeared or were saved (#9133).

### QA-085 Type in text of several lines

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a code block type four lines with Enter between them, the second one empty. Rest for two
     seconds in the last line, then type on.
  2. Go up to the empty line and type `tw`. Let an agent or a second browser add words to the first
     line. Then type `o`.
  3. Do both again in a diagram's source, once also typing the whole source quickly.
  4. In a paragraph type `one`, Shift+Enter, `two`, Enter, `three`.
  5. In a new paragraph press Shift+Enter, type a letter, go before it and press Backspace.
- **Expected:** Every letter stands where the caret was, in the line it was typed in. Step 4 gives a
  paragraph of two lines, `one` and `two`, and a second paragraph `three`. In step 5 Backspace takes
  away the line break only; the block above stays as it is.
- **Reproduce:** On `main` 8625bf5264 a letter typed after the rest landed one place too early for
  each line above it (#9284).
- **Automated by:** `e2e/structured-page.spec.ts`

### QA-083 Type after a link

- **Kind:** functional
- **Severity:** low
- **Steps:**
  1. Write a paragraph and make its last word a link. Leave the paragraph, click at its end and type
     a few words.
  2. Do the same with an input method, for example Zhuyin. Look at the letters while they are composed.
  3. Paste an address at the end of the paragraph, then type a space and a word.
  4. Put the caret in the middle of the first link and type a letter.
  5. Do step 1 in a browser that opened the page through an Edit link.
- **Expected:** In steps 1, 2 and 5 the new words are plain text from the first letter on, and do not
  open the link. In step 3 the address is one link and the word after it is plain. In step 4 the
  letter belongs to the link. A reload shows the same.
- **Reproduce:** On a version without the fix, the words of step 1 look like the link and open its
  address.
- **Verify:** 3 rounds out of 3.
- **Automated by:** "what is typed, composed or pasted at the end of a link is plain" in
  `structured-page.spec.ts`, and "a link grows only from inside" in `block-marks.test.ts`.
- **Origin:** #9262

### QA-087 Type fast, on a slow connection and a busy computer

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. On a slow connection, for example with 3G in the browser's developer tools, open a paragraph
     that has a bold word and a link.
  2. Select another word, press the key for bold, press End and type a few words at once.
  3. Do the same with a link added by Cmd/Ctrl+K, and with an input method.
  4. Watch the paragraph all the time. Reload at the end.
  5. While the computer is busy, click at the start of a paragraph below a heading. Press End and
     right after it Backspace twice. Do the same with End, Left, Backspace.
- **Expected:** Bold words and links stay as they are the whole time. The new letters do not change
  their look when they are saved. The reload shows the same. In step 5 the letters at the caret go,
  and the heading stays as it is.
- **Reproduce:** On a version without the fix, step 5 takes away no letter and joins the paragraph
  with the heading. All marks of the paragraph go for about a third of a
  second when the answer to the format key comes, and then come back.
- **Verify:** 3 rounds out of 3.
- **Automated by:** "bold and links stay in sight while letters are typed ahead of their save" and
  "that waited in line act where the caret is" in `structured-page.spec.ts`.
- **Origin:** #9291, #9293

### QA-081 Many agents change one large page at once

- **Kind:** functional
- **Severity:** high
- **Setup:** A page of about 1,800 paragraphs, open in one browser tab, page store on. Ten agents, each in a pane of its own.
- **Steps:**
  1. Let every agent lock a paragraph of its own and change its text, all at the same moment.
  2. Type a sentence in another paragraph while they do.
  3. Repeat on a page of 30 paragraphs.
  4. Repeat step 1 and stop Colab in the middle; start it again.
- **Expected:** Every command succeeds, most within a second and none much later than two, on the small and on the
  large page. Every change and every letter is on the page once, the page's history names each agent, and no paragraph
  stays locked. After the stop, each command that reported success has its change on the page; the others say that nothing was
  done, or that the change may be there. No command says that Colab is not running while it runs.
- **Reproduce:** On `main` 32ca8a3923, 20 commands at once on 1,840 blocks took 11.7 s in the
  median and 18.4 s at worst, and some said that Colab is not running (#9252).
- **Automated by:** `serve/command_edit_test.go` and `pagecmd/parallel_test.go`

### QA-076 Read a page's status while an agent changes it

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. Open a page of blocks with an open to-do. Note the status word under the title.
  2. Have an agent lock a paragraph, change it and release the lock at once, ten times in a row.
     Watch the row under the title.
  3. Wait ten seconds without another change.
  4. Repeat at 390 px.
- **Expected:** The status word never turns into "Status unknown", and the row under the title does
  not move. After step 3 the word is right without a reload. At 390 px the status has its row to
  itself: no wide gap stands inside a row, and a long owner name stays on one line.
- **Automated by:** `test/live.test.ts` for the status, `acceptance/block-locks.spec.ts` for the
  movement (#9224), `e2e/page-hierarchy.spec.ts` for the rows on a phone (#9406).

### QA-079 Type while an agent changes the page

- **Kind:** performance
- **Severity:** high
- **Steps:**
  1. Turn the page store on, and open a page with 1,800 paragraphs. Open its Chat.
  2. Type in Chat without a stop. Meanwhile an agent changes one block after another.
  3. Do the same with the caret in a block of the page, then in a comment.
  4. Do it once more with an input method, such as Zhuyin.
- **Expected:** Letters appear as they are typed: 95 of 100 within 50 ms on a current computer. None
  is lost, the caret stays in its place and a composition is not cut off. The agent's changes appear
  while you type.

### QA-080 Answer a question on an HTML page that draws itself again

- **Kind:** visual
- **Severity:** high
- **Steps:**
  1. Make an HTML page with its own style, five buttons that each draw a picture in another height,
     a question under it and a footer with a line and words. Press the buttons ten times.
  2. Answer the question. Press the buttons ten times again, with the answer folded and opened.
  3. Go to another browser tab, come back and press a button.
     Let one button make the picture 600 px taller in a movement of one second, and press it.
  4. Repeat at 390 px, and with a review and a reading in place of the question.
- **Expected:** After each press the card stands in the empty space that the page keeps for it. It
  never lies on the line, the words or the picture, and no empty space is left beside it.
- **Reproduce:** On published alpha.771 the card stops at an earlier place after a few presses
  (#9245).
- **Automated by:** `e2e/card-in-its-space.spec.ts`, except the step to another browser tab.

### QA-086 Move the caret while an agent writes in the same text

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Type at the end of a paragraph and rest until it is stored. Go into the middle with the arrow
     keys. Let an agent or a second browser change words before the caret. Type a letter.
  2. Repeat with a click, with Home and End, and with a letter composed in Zhuyin.
  3. Repeat in a table cell and in a code block.
- **Expected:** The caret stays between the same letters while the other change arrives, and the next
  letter lands there.
- **Reproduce:** On `main` 8625bf5264 the letter landed where the last one had been typed (#9285).
- **Automated by:** `e2e/structured-page.spec.ts` for the keys, a click, Zhuyin and a table cell;
  `acceptance/page-store.spec.ts` for a page whose changes arrive in order

### QA-060 Walk and select over blocks with the keys and the mouse

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page with a heading, paragraphs that wrap, a short and an empty one, lists, an open and
     a closed card, a table, code, a picture and a question. Use a wide and a phone-width window.
  2. Hold Down from the first text to the last and Up back again. Repeat with Left and Right over
     two short texts. Compose a word with an input method and use the arrows in its list.
  3. In the middle of a text hold Shift and press Down until several blocks are selected, then Up.
     Select the same blocks with Shift+click, and again by dragging the mouse from one text into
     another, also past the edge of the window.
  4. Copy the selection, paste it, undo. Cut it, undo. Type a sentence over it, undo once.
  5. Quickly cut the selection, paste it and undo twice without a pause.
  6. With blocks selected, open a picture and then a mockup in full size. Press the arrows, Delete,
     copy and cut. Close it.
  7. In a Hebrew or Arabic paragraph press Left at its end and Right at its start. In an empty
     paragraph press Option (Ctrl on Windows and Linux) with an arrow.
  8. Repeat step 4 as a guest with a question in the selection.
  9. Select from a callout over a card, code, a picture and a question to a text, in light and in dark.
     Cut it, paste it elsewhere, undo twice.
  10. In a text press Command+A twice (Ctrl+A on Windows and Linux) and Delete, then undo. Repeat
      with a cut, a paste and two undos, also on a page with a mockup, a picture and a line, which stay:
      the paste lands beside the last of them, and the line "Deleted …" goes with it. Do the same beside
      a closed card: cut the block after it, paste, undo twice.
  11. Select blocks by dragging, then mark a word in another block with the mouse and press Delete.
      Start a drag left of the text, right of it, and between two blocks.
  12. Cut a to-do with a date and an assignee, a topic, a quote, code with a file name, and words
      with a color and a green highlight. Paste them. Copy two blocks and paste them over three
      others, undo once. Copy a table, a line, a picture, a question and a mockup, paste them over
      themselves, undo once.
  13. With blocks selected press Escape, then Down and Enter.
  14. With Zhuyin or Pinyin, select three blocks and type a word from its first key, then undo once.
      Repeat, but press Escape in the middle of the word.
  15. While an agent adds blocks to the page every second, type one letter and press Down, block by
      block to the last one, then the same with Up. Go twice, at a normal speed and as fast as you can.
  16. Press Enter at the end of a text, Command+Z (Ctrl+Z on Windows and Linux) and type on at once.
      Then type a word, press Command+Z at once and type another word. Empty the page (Command+A twice,
      Delete) and type a word at once; undo, empty it again and paste a word.
  17. Click into a text and let an agent delete that block (`tmt page block delete`), then type a word.
      Repeat, but press Down instead. Repeat with the caret in a table, and with the block selected
      (Escape). Then make a divider from the menu ("/divider") and one with "--- ", and type a word
      after each.
- **Expected:** Each press moves the caret one drawn line or to the next block, near the same
  horizontal place, and it stays in sight, clear of the bars. Closed cards are passed over. While a
  word is composed the arrows belong to the input method. Letters are selected inside one block and
  whole blocks beyond it, with no other text marked. The paste keeps headings, lists, to-dos and
  marks. One undo brings every replaced or cut block back in its place; the second quick undo is not
  lost. The page behind a full-size picture or mockup does not change. In step 7 the caret goes on
  to the next block or back to the one before. In step 9 the blocks read as one blue selection
  with no comment button of selected letters left. The cut leaves the picture and the question and
  says so; the callout is pasted as a callout, and the undo restores the page. In step 10 the first press
  marks the text, the second selects the page, and no undo or paste is lost, also on the empty page;
  a text in a closed card is never selected by itself. In step 11 the word ends the selection of the
  blocks and Delete removes none of them; each drag selects whole blocks. In step 12 all of it comes
  back as it was, the cut's notice names what a paste does not bring back, and the pasted blocks take
  the place of the three. The line, the picture, the question and the mockup stay, and the notice
  says so and names the table; one undo restores the page. In step 13 the keys go on from the last
  block. In step 14 the word takes the place of the blocks, with every key in it; after Escape the
  blocks are there again, still selected. A guest's change that would remove the question is refused
  with the reason and changes nothing. In step 15 every letter is in its block once, the caret is
  never gone, and the arrows never scroll the page instead. In step 16 every letter typed after an undo
  stays, at the end of the text before when the undo took the new paragraph away, and the emptied
  page takes the first letter and the paste. In step 17 "The block was deleted." shows each time. The word
  makes a line where the deleted block was; without a letter that empty line goes when the caret does,
  and the page has no block more. After a deleted selected block the next one is selected. The word
  after a divider stands in the line below it.

### QA-010 Recover from a refused Chat send

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. From a member browser that can read the page but cannot send to agents, send a Chat message.
  2. Close and reopen Chat. Check the message and its recovery instructions.
  3. Have the owner enable sending for that member. Send a new message.
- **Expected:** The refused message says Not delivered and explains how to enable sending.
  The browser ID is identified separately from the member ID. Only the new message reaches the
  agent, once.

### QA-011 Read and answer a group on a narrow screen

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. Open a page with a group of questions, a long recipient name and a paragraph below it.
  2. Answer one question, attach an image to another and open the recipient list.
  3. Send the answers, expand a recorded answer and collapse it again. Repeat in the other theme.
- **Expected:** Choices, attachments and Send stay within the screen. The group never overlaps
  the next paragraph. Keyboard focus stays visible, and the paragraph returns to its original
  position when the answer closes.

### QA-052 Answer a question that is the first thing on a page

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Create an HTML page with `--layout column` whose first content is a question, with a paragraph
     after it. Create a second page that starts with a group of two questions.
  2. Open each page at 1440 px and at 390 px.
  3. Choose an answer and send it.
- **Expected:** The card is at the top of the page and complete, the paragraph starts below it, and
  the answer can be sent.
- **Reproduce:** On a version without the fix the page shows no question at all.
- **Verify:** Both pages as expected at both widths.
- **Automated by:** "a question or a group that is the first thing on a column page is shown and
  answered" in `questions.spec.ts`. It fails at both widths on commit `1a1f1758a0`.
- **Origin:** #8950

### QA-040 Answer a question without an agent

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Create a structured page without an Owner and insert a single-choice question without
     assigning an agent. Open it on two paired devices.
  2. Choose an answer on the first device and send it. Reopen the page on the second device.
  3. Check the recorded answer, its comment and the agent delivery history.
- **Expected:** The form explains that the answer stays on the page. Both devices show the same
  answer. One comment belongs to the question and names the answering device. No Ask is sent.

### QA-068 Discuss a mockup choice before sending an answer

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. In the built app, open a page with a three-screen mockup and a question addressed to an
     agent. Use a slow connection. Give one screen a long name and leave another unnamed.
  2. Move forward and back, expand the long name and open the second screen at full size.
  3. Select the first option. Open the discussion beside the second, type a message, then
     collapse and reopen the question. Send the message and wait for the agent to reply.
  4. Choose Use in draft, send the answer and reopen the page. Repeat at phone width with
     reduced motion.
- **Expected:** Each screen fills the available preview width without showing its neighbor.
  Slow openings show a stepped ring on the page, on the mockup skeleton and in the working
  agent's pill. With reduced motion the rings stay still. Both drafts survive folding.
  The agent receives the discussion with the second option quoted while the first stays
  selected. Use in draft changes the selection. Only the final Send records an answer, and
  reopening shows that answer and the discussion.

### QA-093 Come back to a mockup screen

- **Kind:** visual
- **Severity:** low
- **Steps:**
  1. Open a page with a mockup of three screens whose content is narrower than the column.
  2. Go to the next screen and back.
  3. Go to the next screen, open full screen, close it, and go back to the first.
- **Expected:** The first screen has the same size and the same place each time, at 1440 and 390.
- **Automated by:** `e2e/structured-page.spec.ts` (#9336).

### QA-094 Add files while the connection drops

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open an HTML page and its Files panel. Choose three files.
  2. Choose Add to page, and at once cut the network for about five seconds.
  3. Repeat with new files, and cut the network when the last file says that it is uploaded.
  4. Repeat, and leave the network off for a minute.
- **Expected:** In steps 2 and 3 all of the files are on the page after the page is back, each one
  once, with no second click. In step 4 the panel says that the page is not connected and the files
  stay chosen; when the page is back, Add to page saves them.
- **Automated by:** `acceptance/attachments.spec.ts` (#8370).

### QA-012 Confirm a fast answer without a busy flash

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. On a responsive connection, record the screen while sending an answer in a question group.
  2. Review a send that reaches its verified answer in under 400 ms. Watch the row through the
     next 600 ms.
- **Expected:** The answer appears once in its row. No pending mark flashes during the send or
  after confirmation, and the row stays in place.

### QA-026 Ask again when an answer did not reach its agent

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks with two questions for an agent. Answer the first while the page's
     connection is being cut, until the answer is recorded but the agent is not asked.
  2. Use Ask again under that question. Repeat in the other theme and on a narrow screen.
  3. On the second question, let the delivery fail again, then change the answer.
- **Expected:** The notice under the question names the agent and says Not delivered. Ask again
  reaches the agent once, adds no second answer, and the notice leaves. After a change, only the
  answer on show can be asked again. An unconfirmed delivery offers no resend.

### QA-412 Answer a question with the mouse

- **Kind:** visual
- **Severity:** high
- **Steps:**
  1. Open a page of blocks with an open question that has choices. Press the words of a choice, Other,
     Discuss, the arrow that folds it, and Send.
  2. Before each press, hold the pointer still on the button. Do it in light and in dark.
  3. Press an empty place of the question, and look at its buttons again under the pointer.
  4. Open Discuss, press into the message box and type a few sentences without a pause, some of them with
     an input method (Zhuyin or Pinyin). Do the same in the field of Other, in a comment, in a table cell and
     in a field that a mockup draws. Do it once more after step 3, with the block still blue.
- **Expected:** Only step 3 selects the block (it turns blue). In step 4 the caret stays in the field and
  every letter arrives. Every button shows its words at rest, under the
  pointer, with keyboard focus, while pressed, while it works and when it is off.
- **Reproduce:** On a version without the fix, a press on the words of a choice turns the block blue, and Send is
  an empty dark box under the pointer. A press into the message box turns the block blue and the box takes
  no key.
- **Verify:** Each control once in both themes, at 1440 and 390 px.
- **Automated by:** "a press on a control of a question never selects the block" and "takes every key,
  also in a selected block" in
  `e2e/structured-page.spec.ts`, and `e2e/button-states.spec.ts`, which measures the contrast of every
  button variant in every state.
- **Origin:** #9465

### QA-415 An agent draws on the whiteboard

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a comment, open the Whiteboard, draw a line and ask an agent to add a small flow to this board. Close the
     board before it answers.
  2. When the button of the Whiteboard has its blue mark, open the board. Read the bar and press Undo.
  3. Ask for the flow again with the board open. Move one of its boxes, then press Undo.
  4. Ask the agent to change the text of a box that you drew. Press Keep and load the page again.
  5. Ask the agent to draw on the board of another comment, in which nobody asked it.
  6. Do steps 1 and 2 at 390 px.
- **Expected:** The drawing is blue, beside your line and in sight. The bar says who added how many things, and in
  step 4 "changed 1 of yours". Undo takes back only what the agent drew: your line stays, and so does the box that you
  moved. After it the board shows what is left, never an empty screen while there is something on it. After
  Keep the bar does not come again. Step 5 is refused and draws nothing.
- **Reproduce:** New with #9466. A version without it has no `tmt page board`.
- **Automated by:** `acceptance/whiteboard-agent.spec.ts` for Chat's board, and "an agent draws beside it in blue",
  "on a phone, Undo goes back to what the person drew" and "a closed board shows that an agent drew on it" in
  `e2e/whiteboard.spec.ts`.
- **Origin:** #9466

### QA-416 Keep a whiteboard as a page

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In Chat, open the Whiteboard and draw a box. Press "This Chat's board", type a name under "Keep as a page" and
     press Enter.
  2. Press "Open the page". Read its tab, its title and its work number.
  3. Open the first page in a second window with its Whiteboard. Draw on one, then on the other.
  4. Load the first page again and open its Whiteboard.
  5. On a new conversation, try to keep a board with nothing on it.
  6. End the serve with `tmt page stop`. Draw on the board of another conversation, press Keep and close the
     Whiteboard. Start the serve again.
  7. Keep the board of one more conversation and end the serve with `kill -9` right after the press. Start it again.
  8. Do steps 1 and 2 at 390 px.
- **Expected:** The new page is the board, under the name that you typed, with its own work number and in sight as it
  opens. What is drawn on one is on the other. The conversation says "Kept as" with that number, also after the
  reload. Step 5 says "Draw something first." and keeps the name. After step 6, and
  after step 7, there is one page with that name, never two, and nothing that was drawn is lost.
- **Reproduce:** New with #9466. A version without it has "Keep · comes next", which cannot be pressed.
- **Automated by:** `acceptance/whiteboard-keep.spec.ts`, `test/board-session.test.ts` for
  step 6, and "a board is kept as a page" in `e2e/whiteboard.spec.ts`.
- **Origin:** #9466

### QA-425 Work with topics: move, link, agent, archive and address

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. On a page with two topics, "Billing" and "Search", each with some blocks and a comment, drag Search by
     its handle over the middle of Billing. Read what follows the pointer, and let go. Undo.
  2. Click the title Search, press Escape and cut it (Command+X, Ctrl+X on Windows and Linux). Select a block
     in Billing and paste. Undo twice. Cut it again, and paste it where Billing is open on its own in another tab.
  3. Drag Search to a place between two blocks of the page, and paste a cut one there.
  4. In the menu at the title Billing choose "Change agent…", search for another agent and choose it. Ask in
     a new comment in Billing and answer a question there, on the page and with Billing opened on its own.
     Then undo the choice, or choose the page's agent again, and ask once more.
     Load Billing on its own again and look at the answered question.
  5. Archive Search from its menu. Open its line, then `/page/T-…` with its code in a new tab, load the page
     again, and restart TMT and load it once more. Bring it back.
  6. Open the menu of a topic as a guest of a shared page. Repeat steps 1 and 4 at a width of 390 px.
  7. On a made-up page with two headings that are marked as topics, a third one in a card, and comments, run
     `tmt page topic convert PAGE --check`, then with `--backup FOLDER` while you type in the page, then
     `tmt page topic revert PAGE`.
- **Expected:** What is in a topic is as wide as the page's other blocks.
  In steps 1 and 2 a line "Search" stands in Billing and leads to the topic, which is where it was
  with all its blocks and comments; each undo takes back one step. Billing on its own takes no
  topic that was cut from its page, and says why. In step 3 the topic itself moves. In step 4
  the comments and answers go to the chosen agent, the last ones to the page's, an
  answered question stays answered, and the line at the bottom offers Undo. In step 5 the address stays
  `/page/T-…` all the time, and everything is back at the end. A guest's menu has no "Change agent…".
  In step 7 the page shows the same words, order and comments each time, and what you typed is kept; the
  command names the heading in the card, which stays one, and prints the same list each time.
- **Automated by:** `acceptance/topic-link.spec.ts`, `acceptance/topic-archive.spec.ts`,
  `acceptance/archived-topic.spec.ts`, `acceptance/topic-undo.spec.ts` and
  `acceptance/topic-convert.spec.ts`.
- **Origin:** #9479

### QA-426 Reach a whiteboard, and get its picture as an agent

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. In an empty line of a page type `/board` and press Enter. Draw a box, close the Whiteboard and open it
     from Chat.
  2. Select a sentence of the page, comment on it and open the Whiteboard of that comment. Press "New area" and
     draw there.
  3. On the board of the page's Chat draw boxes with English and Chinese words, and paste a picture. Close the
     board, leave the page open and run `tmt page board show PAGE --picture board.png`. Look at the file. Run the
     command again.
  4. Close every tab of the page and run it with another file name.
  5. Look for Whiteboard in the `/` menu as a guest of a shared page.
- **Expected:** Step 1 opens the one board of the page's Chat, the line is empty again, and the box is there from Chat too.
  The board of step 2 begins with the sentence, and the new area is beside what was there. In step 3 the file
  shows all of the board with its words and the picture, and the second run refuses to replace it. In step 4
  the command prints the things on the board, says that no browser has the page open, and makes no file. A
  guest's menu has no Whiteboard.
- **Automated by:** `acceptance/whiteboard-look.spec.ts`; step 5 by hand.
- **Origin:** #9466

## Work, page lists and Design

### QA-418 A sub-page that cannot be attached says why

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Make pages A, B and C. Attach B under A and C under B.
  2. Leave the window for adding a sub-page open on C in one tab. In another tab detach B from A and attach it
     under a fourth page D. Then choose B in the first tab.
  3. Run `tmt page subpage attach` for a page that has another parent, for the page itself, for a page above it and
     for a page that was deleted. Do each once with `--json`.
- **Expected:** The window stays open and says which page has B already, by title. Each command gives its own
  reason and, for another parent, the command that detaches the page there. JSON has `reason`:
  `second-parent`, `cycle`, `cycle` and `unavailable`. Nothing is attached or made.
- **Reproduce:** On a version without the fix the window says only that the change was not valid, and every command
  gives the same sentence, without `reason`.
- **Automated by:** `TestARefusedSubpageSaysWhy` and `TestWorkGraphRefusals` in `serve/socket_test.go`,
  `TestRefusalsSayWhatToDoNext` in `pagecmd/refusal_text_test.go`, and "a refused attach says why and keeps the
  window open" in `e2e/work-band.spec.ts`.
- **Origin:** #9652

### QA-013 Follow a filtered list link

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. In a space with active and archived pages, open a project and compare the stage counts with
     the pages listed under each tab. Copy a link to Done.
  2. Open the link in another tab. Try a link with an unknown stage, then one naming a deleted
     project. Open a project with no pages done.
  3. Check the list in an empty space.
- **Expected:** A valid link restores the stage and project. An unreadable filter falls back to
  the default list. Archived takes precedence over a stage. A project with no matches is named.
  An empty space offers a first page without a waiting filter or a Clear filters action.

### QA-419 Manage a project and its work in the browser

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. In the list of pages, open Filter, then Manage projects. Create a project without pages.
  2. Add a page to it, then rename the project.
  3. Rename it to the name of another project.
  4. Delete it. Compare each step with `tmt page project ls`.
  5. Create another project and change its prefix in Manage projects. Create two pages in it, then
     open Manage projects again.
  6. Rank both pages, open the project's order of work, move one and reload.
  7. Set the project's repository with `tmt page project set NAME --repo OWNER/REPO`. Open one of
     its pages with `#123` in a paragraph.
- **Expected:** Each change is saved, and the command line shows the same projects and page counts. A
  rename takes the pages along, and one to an existing name joins the two. A delete leaves every page.
  After the first work number the prefix is read-only and the dialog says why. The moved page keeps
  its place after the reload. A page that is not read yet after a cold start comes into the order by
  itself. `#123` is a link to that number in the project's repository.
- **Reproduce:** Without the mend of #9686 step 1 fails: the dialog stays open and says that the
  projects were not saved. Without its list fields the dialog has no prefix in step 5, Work has no
  **Project order** in step 6, and `#123` is plain text in step 7.
- **Automated by:** `acceptance/projects.spec.ts` for steps 1, 2 and 4 to 7, and
  `TestABrowserManagesTheSpacesProjects` in the serve for step 3.
- **Origin:** #9686

### QA-427 Work counts the pages in progress, blocked and done

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. In one project make a page that is blocked, one with every to-do checked, one with an open to-do, and one
     with an open to-do whose owner is an agent that is working now.
  2. Open the project's pages in Work. Read the numbers and the mark of each row, then open **Project order**.
  3. Uncheck a to-do of the done page and load Work again. Clear the block of the blocked page, check the to-do
     again, and load Work once more. Then make a page with the address of a pull request in a text, load Work, do not
     open the page, and read the line under the numbers.
  4. Start a new version on a space whose pages were done months ago, and open Work.
  5. Open Work while the agent of step 1 is idle. Give it work and load Work twice in quick succession.
- **Expected:** In step 2 one page is in progress, one is blocked and one was done in 7 days, and each row has the
  mark of its status. **Now** in the project's order has the working page and the blocked one. In step 3 the
  numbers follow, and the line under them says **1 page not checked yet** without moving what is below it. In step 4 the old pages are not counted as done in 7 days.
  In step 5 the page of the agent is in progress, without another load or a change of tab.
- **Reproduce:** On a version without the fix the numbers are 0 and every mark is of a page that is not checked.
- **Automated by:** `acceptance/work-numbers.spec.ts` for steps 1 to 3, and
  `TestTheFirstListOfAnOldSpaceStampsTheLastActivity` in the serve for step 4, and
  `TestAReadThatOverlapsAnOlderOneHearsWhatAnAgentDoesNow` there for step 5. Only
  `test/use-owner-activity.test.ts` covers a read that fails.
- **Origin:** #9728, #9811

### QA-014 Read Work at a glance

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. On a phone and a desktop, open Work with pinned pages, waiting questions, blocked pages
     and completed work. Compare Overview, the page counts and the list.
  2. Check the oldest question, filter by Blocked and read the most recent completed item.
  3. Repeat in a quiet space with only recently updated pages.
- **Expected:** Waiting questions appear once, oldest first, above the work in progress. Ages
  align with their rows. Counts match the pages, the recent item names its owner and release,
  and waiting and to-do counts stay readable. Quiet Work shows recent pages without empty groups.

### QA-015 Check the first page list update times

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. Create two pages with the same update time and one older page. Record the screen while
     opening the list.
  2. Inspect the first frame containing the rows and compare it with the settled list.
- **Expected:** Zero frames show an incorrect initial age. Newest pages come first, with English
  title order breaking ties. The ages and ordering are correct on the first visible frame.

### QA-016 Recover from an interrupted page opening

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page while disconnected, restore the connection and retry.
  2. Compare with a page whose access has ended and one over the read limit.
- **Expected:** A temporary interruption offers Retry and shows the technical detail separately.
  A refusal explains the access change. An oversized page offers export guidance. Both omit Retry.

### QA-049 Open a page on a busy computer or a slow connection

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Keep every processor core busy, or limit the browser's network to a slow connection with its
     cache off.
  2. Open Colab and then a page. Do this ten times, each time in a new tab.
- **Expected:** The page opens each time, later than usual but by itself. "This page could not open"
  with the code "Decoder failed or exceeded its time budget" does not show.
- **Reproduce:** the browser test below fails on a version without the fix.
- **Verify:** 10 openings out of 10 as expected.
- **Automated by:** "a page whose decoder script arrives after more than two seconds still opens" in
  `typescript/app/e2e/live.spec.ts`; the limits themselves in `typescript/app/test/fold.test.ts`.
- **Origin:** #8944

### QA-057 Read an HTML page with a design of its own

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. Publish three HTML pages without a column layout: one with a colored banner from edge to edge, one
     with a dark background, one plain white. Give each three headings and three comments.
  2. Open each at 1440, 980 and 390 px, in the light and the dark theme.
  3. On desktop, hover the outline strip, choose a heading, expand the outline, open Chat and close it.
     Collapse the outline and hover the ticks again. On a phone, use the outline toggle.
  4. Select text and comment on it. Click a comment marker.
  5. Repeat on a phone with a page whose words reach its very edge.
- **Expected:** The page is one sheet with the same space at both sides, round corners and a thin line
  that shows in both themes; its background reaches every edge. Colab's title and the sheet share one left
  edge. The desktop outline shares the right column with Chat. The markers sit between the sheet
  and that column, each level with its passage. The commented
  passage is marked in both themes. The sheet does not move or change its width while the page loads, or
  when a comment arrives. On a phone it has the full width and no marker covers a word.
- **Reproduce:** the browser tests below fail on a version without the change.
- **Verify:** look at the captures the browser tests write, all three pages, widths and themes.
- **Automated by:** `typescript/app/e2e/html-sheet.spec.ts`. The look itself is checked by eye.
- **Origin:** #9003

### QA-017 Check About and compact a page

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open About on a canvas page with an original author and a different publisher. Compare
     with an older page without a known author.
  2. Check the layout and reason, change count, recent bytes and stored size when measured.
  3. Compare the list menu and About for a 30-day page and one kept forever, in both themes
     at desktop and phone widths. Check the last edit in Details.
  4. Compact a page and inspect the remaining usage. Repeat with changes on another device and
     after an interrupted request.
- **Expected:** Author and publisher stay distinct. Missing authors are identified as unknown.
  Both surfaces show the same retention setting without a cloud countdown or warning.
  The last edit stays readable and the controls fit at both widths.
  Only canvas shows a reason. The result explains what can still be combined on another device.
  A still-full page offers export and an interrupted request offers another attempt.

### QA-018 Confirm a Design library

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In Libraries, type an exact package and version and a library name. Continue and go back.
  2. Pick a suggested package and version with the keyboard. Compare its confirmation with a
     proposal from an agent whose display name contains markup.
  3. Decline a proposal and check the remaining list.
- **Expected:** Back preserves the name. Suggestions and proposer names show markup as text.
  The confirmation names the package and host and explains any draft runtime change. Published
  versions keep their runtime. No package downloads before approval or on decline.

## Hosted navigation and Work

### QA-019 Read and scroll under the floating menu

- **Kind:** visual
- **Severity:** high
- **Steps:**
  1. Open a page, Work list, Pages, To-dos, Digest, Remote and both built-in Design systems
     through the same paired browser. Compare light and dark at 1440 and 390 px.
  2. Scroll a populated list behind the menu. Try the content next to it and the menu itself.
  3. In Work, scroll with the keyboard, tab to search, open a row and go Back.
  4. At 901 px wide, open a populated Team dashboard. Compare the heading with the first
     card once the page settles.
- **Expected:** Titles start below the menu. A long title wraps clear of its tools. The menu
  stays usable and does not intercept neighbouring controls. The list scrolls independently,
  search has a visible focus indicator and Back restores the exact position. The dashboard
  heading clears the menu and its left edge lines up with the first card.

### QA-020 Search across applications

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open search from Digest with Work pages available. Compare it with search inside Work.
  2. Have a provider add or withdraw results while search is open. Repeat with a custom prompt.
  3. Move across groups with the keyboard, open a result and return. On a short phone screen
     move to the last match, then keep typing.
- **Expected:** Navigation, Work and Digest follow their configured order. Unavailable groups
  disappear. The default prompt tracks providers and a custom prompt stays intact. Only one
  result is active. The focused query stays visible as the results scroll. Page search shows
  one icon per active page and hints for the keyboard.

### QA-021 Read team totals and restore saved project views

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open Work with saved project pins. Follow the shortcuts, then reopen with different pins.
  2. In Team, compare the summary with the work of each lead and their members. Expand a squad.
  3. Check details on a page with an active owner and another with no recent activity.
- **Expected:** Explicit pins become shortcuts once in the original order. Each opens the right
  project. Team includes work across projects and counts each descendant once. Waiting counts,
  progress and the explanation of the owner's activity agree with the work shown.

### QA-022 Identify settings and choose a template

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Compare the read-only example values in Settings with a source reporting current values.
  2. Open Templates, filter by source and use a space template. Change the default and return.
  3. In New page, open Or create from a terminal for a template. Give a reason, copy the command
     and run it.
- **Expected:** Examples are labelled and never presented as current settings. The default is
  first, space templates name their authors and the chosen template opens in New page.
  Copy waits for a reason, and the copied command creates the page.

## Conversation and decisions

### QA-023 Identify the sender and recipients

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Compare an idle and a working agent in a sentence, a list and beside an avatar.
  2. Start Chat on a page without an Owner. Send without a login name and dismiss the notice.
  3. Compare a name already used by an agent and a Remote that omits sender information.
- **Expected:** Agent names and working cues remain clear. No recipient is invented. Missing
  identity shows the command as code, a collision explains the chosen name, and an older
  Remote adds no notice. Dismissal lasts for the page session.

### QA-024 Check discussion and question permissions

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open another writer's thread as an owner member, a read-only member and while blocked.
  2. Compare Questions and reader Info after a question is answered, renamed, handled or
     removed from the source. Include a verified answer with bold text and inline code.
- **Expected:** Only an admitted member can resolve. Status and assignment match the discussion.
  Verified answers retain their formatting. Removed questions are labelled and never create
  a target on the page.

### QA-025 Respond to a terminal request in Chat

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a private test session, compare a waiting request on the owner's and a non-owner's device.
  2. With two requests waiting, focus Decline. Press Enter, then Tab. Repeat with the button
     focused until expiry. Check the results on a second owner device.
- **Expected:** Only the owner sees the sender, exact line, destination and remaining time.
  Each request settles once. Expired requests show their outcome without answer buttons.
  Focus moves to the result and Tab reaches the next request. On a phone the result lines up
  with the waiting request and its destination stays clear of the timestamp.

### QA-065 See the side panel slide

- **Kind:** visual
- **Severity:** medium
- **Steps:**
  1. In an installed Colab, not a dev server, open a page of blocks in a window 1440 wide. The system
     must not ask for reduced motion.
  2. Open Chat and type a draft. Expand and collapse the outline, then close Chat.
     Open Comments and Resources from More. Reopen Chat and check the draft.
  3. Close Chat while the panel is still on its way in.
  4. Repeat on a long page with many threads. At 390 wide, test the outline before
     opening Chat and after closing it.
- **Expected:** The panel slides from its edge and back in about 200 ms and the page's column moves
  with it; at 390 it comes from below. The panel itself is seen all the way out as well. The second
  press turns it round from where it is. The desktop outline replaces the ticks without
  moving Chat or resetting the draft. The phone outline leaves the page in place and
  Chat fills the screen. Neither control opens the other.
- **Reproduce:** Read the time of `--tmt-ui-motion-base` with `parseFloat` alone in
  `design/browser-ui/src/side-rail/side-motion.ts`. A build writes 180 ms as `.18s`, so the panel
  stands in its place at once, while a dev server still shows it slide.
- **Automated by:** `the side panel is seen on its way in and out` in
  `typescript/app/acceptance/layout-shift.spec.ts` and `typescript/app/acceptance/page-panels.spec.ts`.
- **Origin:** #9128

## Devices and open pages

### QA-028 Revoke a device with several tabs open

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Pair a second browser with room for three sessions. Open one page in two tabs and
     a different page in a third tab. Give each page a distinct passage.
  2. Edit the first page's heading in one tab. From the other two tabs, annotate the
     passage on each page. Check both pages on the owner device.
  3. Revoke the second browser from the owner device and reload all three tabs.
- **Expected:** Before revocation both copies show the new heading. Each comment stays on
  its own page and passage. After reload all three tabs hide the content and offer Pair
  this browser. The owner can still read both pages.

### QA-029 Return to a page after reaching the device session limit

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. On an isolated test machine, note the current limit with `tmt remote settings`.
     Set `tmt remote settings sessions-per-device 2` before opening any tabs.
  2. Open the same page twice on one paired device. Try a third tab for that page.
     Edit the page in the first tab and check the second.
  3. Close the second tab and reload the third. Restore the original limit after the check.
- **Expected:** The third tab shows the limit of two, explains how to free a session,
  links to Remote settings and suggests `tmt remote settings sessions-per-device 3`.
  The two open tabs keep working. Reloading the third opens the edited page without
  pairing again.

### QA-030 Keep simultaneous edits on different pages through a restart

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a private test space, open two pages with a long edit history on two devices.
     Record a distinctive line from each page.
  2. Have one person append a sentence to the first page while another appends a different
     sentence to the second. Wait for both saves and compare both devices.
  3. Restart the test space's Colab service. Reopen both pages, edit each again and reload.
- **Expected:** Each page retains its original line and only its own additions, once each.
  Both devices show the same saved text before and after the restart and the final reload.

### QA-031 Keep editing after a full page recovers

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Use a disposable owner-only page prepared for automatic history recovery on its next
     save. Record the current text, make that save and open the page as the owner.
  2. Note the recovery date, select OK, reload and open About.
  3. Make a second edit, save and reopen the page. Check both a page of blocks and an HTML page.
- **Expected:** The notice appears once. About keeps the same recovery date after dismissal.
  The original content and both edits survive, and the page stays editable.

### QA-063 Go on reading pages after one page took too long

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Keep the computer busy, for example with a large build, and open Colab with several pages.
  2. Open a long page, so that reading it passes its time limit.
  3. When the computer is calm again, open the other pages, edit one and reload it.
- **Expected:** The other pages open and save without a restart of Colab. The long page opens too
  when the computer has time for it. No process of an earlier read is left over.
- **Reproduce:** The gap is short, so give the clean-up of a stopped read no time: set `cleanup` in
  `go/internal/invoke/run.go` to 0, let one read pass its deadline, then send 50 more. Without the
  fix all 50 are refused with "Colab decoder cleanup is unconfirmed"; with it all 50 are answered.
- **Automated by:** `TestAChildThatEndsLateBlocksOnlyUntilThen` in
  `go/internal/adapters/pagedecoder` and `TestAChildThatEndsAfterTheCleanupBudgetIsStillReaped`
  in `go/internal/invoke`.
- **Origin:** #9075

### QA-066 Undo a deleted block as a visitor without a name

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Share a page and open its edit link in two browser profiles, Sam and Kim. Give no name.
  2. As Sam, delete a paragraph and press Undo. Delete it again and press Ctrl+Z (Cmd+Z on a Mac).
  3. As Sam, delete it once more. As Kim, press Undo several times.
  4. Repeat with a to-do, and with the same name for both on a comment.
- **Expected:** In step 2 the block comes back each time, for both. In step 3 it stays deleted: Kim
  cannot bring back what Sam deleted. The page never says "Only the page's owner can change that".
- **Reproduce:** On a version without the fix, each Undo in step 2 is refused with that sentence.
- **Verify:** 3 rounds out of 3, in light and dark.
- **Automated by:** "a visitor without a name takes back what they deleted, and nobody else can" in
  `share/share-page.spec.ts`; `TestOnlyWhoDeletedABlockAtALinkBringsItBack` in
  `go/internal/adapters/pages/serve`, which also sends Kim's restore by hand.
- **Origin:** #9138

### QA-032 Type in Chat while comments are being resolved

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. In Chromium, open a small test page with 30 open comments. Record a Performance trace
     while typing `typing while background writes run, one key at a time.` in Chat.
  2. Clear the draft. On a slow connection, send an annotation to a test agent and confirm
     Resolve all in Comments. Reopen Chat and type the same sentence while those requests
     finish. Record this trace too.
  3. Repeat on a 512 KiB page. Compare the drafts and count main-thread long tasks in
     each trace from the first key to the last.
- **Expected:** Every draft matches the sentence exactly. Focus stays in Chat as the comments
  settle. Each typing interval has at most two long tasks over 50 ms.

### QA-056 Keep a page open while Colab is upgraded

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page on two devices. On one, type in a paragraph for a minute, with short pauses, and
     leave a Chat draft. On the other, open a comment and type in it without sending.
  2. Upgrade Colab with `tmt upgrade` while both pages stay open. Type on during the upgrade.
  3. Wait until `tmt page ls` names no difference between the installed and the running release.
  4. With three pages open, type in one and restart `tmt page serve` ten times, a minute apart.
     Before every second restart open one more page and restart while it still opens.
- **Expected:** Colab moves to the new release by itself within about ten seconds. Neither page shows
  "Preview stopped" or needs a reload, and both show every letter that was typed, once. The Chat
  draft and the open comment are kept. In step 4 every page says "Reconnecting…" or that it tries
  again, and is Live within a minute after Colab is back, without a click.
- **Reproduce:** On a version without the fix, type in a page for 45 seconds, then restart
  `tmt page serve`. The page ends with "Preview stopped". With little typing it does not happen.
- **Verify:** 3 upgrades out of 3 as expected.
- **Automated by:** "a page with many changes stays open over a restart and keeps every typed text"
  in `acceptance/connection-reconnect.spec.ts`. It restarts the serve and does not upgrade it. "a page
  whose code is missing when Colab stops…" in `acceptance/structured-page-editing.spec.ts` has the page
  that still opens.
- **Origin:** #8716, #8174

### QA-088 A new Colab with the Remote before it, and the other way round

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Run the new Colab with the last published Remote before it. Open a page of blocks, an HTML page
     and Work, and change between them with the tabs.
  2. Give the agent of a page something to do and look at the menu pill.
  3. Type in the page of blocks, which an agent made from its pane. Load the page again.
  4. Repeat with the new Remote and the last published Colab before it.
- **Expected:** Every page opens and says Live. The pill shows the working mark while the page's agent
  works. What was typed is there after loading again. No error stands in the browser's console.
- **Reproduce:** Colab 0.1.0-alpha.776 to .778 with Remote 0.1.0-alpha.476 or older: no page opened,
  "Cannot destructure property 'phrase'" (#9299).
- **Automated by:** `acceptance/other-version.spec.ts`

## Sharing

### QA-039 Keep working when another owner tab enables a link

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open an Only me page in two owner tabs. In the first, edit Source without saving.
     In the second, allow access by link. Save in the first tab and check the preview.
  2. Repeat on fresh pages with a manual change to Done, a Chat draft and a paragraph of
     continuous typing. Create a link from the second tab while drafting a second Chat note.
  3. Reload after each save. If a send was unconfirmed, inspect Chat before sending again.
- **Expected:** The first tab stays usable. Its preview matches the saved source, Done persists
  and typing keeps focus through autosave. Each sent note appears once. An unconfirmed note
  keeps its warning and returns to the composer only on an explicit recovery action.

### QA-033 Narrow a shared page to Only me

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. As the paired owner, open Manage on a private page at desktop and phone widths.
  2. Allow link access, create a Read link and open it in a separate browser profile.
  3. Choose Only me, cancel the confirmation and check the reader. Then confirm the change.
  4. Edit the page and reload both profiles.
- **Expected:** Manage offers link permissions without asking for a member ID or public keys.
  Cancelling keeps the link live. Confirming stops link access. The owner sees the edit and the old
  link cannot read it.

### QA-038 Inspect a wide image through a Read link

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. On an HTML page, use the built-in design system's image block to show a desktop screenshot.
     Make a block page with the same screenshot, a second image in that block and a file card.
  2. Open a Read link on a phone in a browser that has never paired with the machine.
  3. Open the screenshot, choose 1:1, pan to the far edge and close the viewer.
  4. On a computer, open the same link. Focus the image, press Enter and then Escape.
  5. Repeat steps 2 to 4 with a Read link to the block page. With the viewer open and the image
     fitted, press the right arrow. Then choose Download on the file card.
- **Expected:** The whole screenshot fits when opened. Actual size shows the original pixels and
  the far edge is reachable. Closing returns focus to the image without leaving the shared page.
  On the block page the right arrow shows the second image, and the file downloads only after the
  confirmation bar's Download.

## Document tabs

### QA-067 Switch pages without exhausting the device's call budget

- **Kind:** performance
- **Severity:** high
- **Steps:**
  1. In one paired browser window, open two block pages and two HTML pages as Colab tabs. Include
     a page with 600 blocks and an HTML page using the built-in design system.
  2. Switch tabs once a second for a minute, then three times a second for a minute. Repeat with
     two windows on the same device. Count signed calls to `/append` across both windows.
  3. Open another page by its address. Start an agent, open Agents, stop the agent and choose
     Recheck status.
  4. Focus a text block. Type @ while the directory answer is held for 500 ms. Observe the first
     highlighted row and the blocks below it, release the answer and press Enter. Repeat with a
     query that matches only a name in the delayed answer. Leave the query unchanged.
  5. In an isolated test device, exhaust the call budget and open another page. Leave it open.
- **Expected:** Switching stays below 120 calls per minute. Agents shows the running agent and
  Recheck shows it offline. The directory answer moves no visible rows and Enter inserts the
  highlighted choice. A late matching name can be picked without typing again.
  At exhaustion the page explains the possible limit and opens by
  itself after one minute. A second refusal offers Reload without further automatic attempts.
- **Automated by:** `acceptance/agent-status.spec.ts` covers switching and agent changes.
  `e2e/structured-page.spec.ts` covers late mention answers and the saved choice.
  `e2e/mounted.spec.ts` covers delayed recovery and repeated refusal.
- **Origin:** #9123

### QA-050 Switch between tabs while pages load slowly

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open four pages as tabs, with short, long and Chinese titles, on a slow connection.
  2. Switch between them, go to Work and back, and use Back and Forward. Watch the top bar.
  3. Open more tabs until "+N" shows. Choose a page from that list, then a tab on the row.
  4. Open Chat and switch to another slow page. Repeat with Chat closed and the outline expanded.
- **Expected:** One tab bar shows at all times. Every tab is equally wide and stays where it is during
  every switch. The page from "+N" takes the row's last place and keeps it when another tab is chosen.
  The opening frame reserves the chosen panel space. The old tool row never appears.

### QA-078 Change pages while their agents work

- **Kind:** visual
- **Severity:** high
- **Steps:**
  1. Open four pages as tabs: two whose owner agent is working, one whose agent is idle and one
     without an owner agent.
  2. Change between them in every order, slowly and quickly, and go to the page list and back. Watch
     the menu pill at the start of the bar and the tabs beside it.
  3. Let one agent finish and another start while its page is open. This can take a minute to show.
  4. Repeat at 390 px, in light and dark.
- **Expected:** The pill has one mark. It is the working mark while the page's agent works, else the
  green dot. The pill and the tabs never move or change their width. Between two pages whose agents
  work the mark does not blink.
- **Reproduce:** On published alpha.771 a second dot came and went with each page and pushed the
  tabs (#9242).
- **Automated by:** `e2e/document-tabs-steady.spec.ts`

### QA-045 Open a second page from the tab bar

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open one page. Find its tab, then choose "+" and pick another page.
  2. Choose "+" again and pick the first page. Choose "+" once more and press Escape.
  3. Scroll each page down and up. Repeat step 1 on a phone with the tabs button.
  4. Visit a page from the list. Pin its italic preview from the heading. Visit two more pages
     from the list. Check the tab strip and the Home pins.
- **Expected:** One page has a tab with no close button. "+" lists recent pages first; the chosen page
  opens in its own tab and shows at once. A page that is open already is shown, not opened twice. Escape
  returns to "+". Once a page's heading has scrolled away, its state and to-do count show at the right
  end of the bar, and no tab moves. The pinned tab stays. Only the last ordinary visit replaces
  the preview. The Home pins stay unchanged.

### QA-046 Put open tabs in another order

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. On a wide window, open eight pages in tabs. Drag the first tab two places to the right. Drag another
     one and press Escape before you let go. Click a tab without moving the pointer.
  2. Focus a tab and press Ctrl+Shift+Right, then Ctrl+Shift+Left. Reload. Open another tab, then go Back.
  3. On a phone, open the tabs button and use Move up and Move down in a row's menu.
- **Expected:** With a mouse, the press opens the tab, as in a browser, and the drag moves it. The other
  tabs make room and nothing else moves. A tab let go before its page has loaded keeps its new place, and
  the page opens. Escape puts the tab back in its place, and its page stays open. The order stays after a reload.

### QA-062 Switch between tabs for two hours

- **Kind:** performance
- **Severity:** medium
- **Steps:**
  1. Run this on an isolated test space. Open eight pages as tabs, among them long pages, pictures and
     mockups. Switch to another tab every five seconds for two hours, without a stop.
  2. Read the memory of the browser's process for the page after every round of eight, and how long
     each page takes to be ready.
  3. Measure without a recording. A trace, a video or a tool that listens to the network keeps
     what it records and grows by itself.
- **Expected:** The page stays one process, and its nodes and listeners do not pile up. Memory grows
  less and less: in the second hour by no more than 0.1 MiB per switch. The last pages are ready as
  fast as the first.
- **Reproduce:** On main at b7de9bcc17, 1,440 switches took the process from 310 MiB on average in the
  first 20 minutes to 380 MiB in the last. It grew by 0.035 MiB per switch in the second hour and had
  not levelled off. A page was ready in 256 ms at first and 266 ms at last.
- **Origin:** #9073

### QA-097 Come back to a long page and jump in it at once

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of at least 200 blocks, with pictures, tables and mockups, and a second page as tabs.
     Scroll to the middle of the long page and remember the line at the top of the window.
  2. Go to the other tab. Let an agent add, remove and change blocks above that line. Go back.
  3. Leave and go back again. In the first second choose a far heading in the outline. Repeat with an
     open comment on a far block and with a link that names a far block.
  4. Go back once more and open Find from the browser's menu at once. Search for a word at the end.
  5. Put the caret at the start of a paragraph, scroll far away, go to the other tab and back. At
     once press Backspace and type a word.
  6. Open another long page for the first time and watch its text and the scrollbar.
- **Expected:** The same line stands at the top of the window after the return. It does not move while
  the rest of the page comes. Each jump ends at its target, and Find finds the word. After
  step 5 the paragraph has joined the one before, with the whole word between them. On the first
  visit no text moves and the page only grows, so the scrollbar's thumb goes one way. If the
  remembered block was deleted, the next one takes its place.
- **Automated by:** `acceptance/return-place.spec.ts`
- **Origin:** #9038

### QA-061 Leave a page before its text is stored

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open two pages as tabs, on a busy computer with full browser storage and a slow connection.
     Type in the first page and press the other tab at once with the mouse. If the page asks about
     leaving, choose Cancel.
  2. Repeat with Close, Back, a link in the page and "+". Then repeat step 1 and choose OK.
  3. Type again and at once drag the open tab to another place.
  4. While the text is being stored, drag another tab, then repeat with a double click (QA-074).
- **Expected:** One press asks at most once. Cancel keeps the page and the text; OK opens the other page.
  A new order of the tabs asks nothing. Text that is stored in time asks nothing either.

### QA-072 Go back to a tab in the middle of something

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open three tabs: a long page of blocks, a long HTML page and a small page.
  2. On the HTML page, scroll down and open a comment thread. On the page of blocks, scroll down and
     put the caret inside a word.
  3. Go to the small page and back to each of the two, once slowly and once at once.
  4. On the page of blocks, type a letter without clicking first.
  5. Select two blocks (Esc, then Shift+↓), go to the small page and come back.
  6. Do steps 2 to 5 on a phone.
  7. Close the tab of a page that was scrolled down, and open that page from the list.
  8. Press two tabs of long pages in turn, about twice a second, ten times. Give one a comment and
     a done to-do first.
- **Expected:** Each page is at the exact place it was left and does not move afterwards. The same
  thread is open, the same blocks are selected, and the letter lands inside the word. On a phone the
  keyboard does not come up by itself. The page opened from the list starts at its top, with nothing
  selected. In step 8 one page takes the other's place whole: no empty screen and no ring in between,
  and the comment count, status and to-do numbers are there from the first moment.

### QA-074 Change tabs while the first page is storing text

- **Kind:** functional
- **Severity:** low
- **Steps:**
  1. Open A, B and C in order in the built app. Type in A and delay completion of the draft write
     and of the page's own save.
  2. Drag B past C. Let the write finish and press Back once.
  3. Start again, double-click B during the write, let it finish and press Back once.
  4. Repeat step 3 choosing B then C. Record each tab’s position and size from the drop or last
     press through the first live frames of the chosen page.
  5. Make every write of the browser's store take 150 ms. Type a word in A and at once press B.
     Go back and repeat it a few times.
- **Expected:** The drop leaves A, C, B with B selected. The double click visits B once. Choosing
  B then C visits only C. Each time the router and browser add one entry, Back returns to A with
  the typed words, and every tab keeps its position and size (0 px change). In step 5 no question
  comes, and every word is there.

## Page store and backup

### QA-034 Two people type in one paragraph with the page store on

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Make a block page. Stop Colab, run `tmt page settings page-store dry-run`, then
     `tmt page settings page-store on`. Check that both report the same hash and start Colab.
  2. Open it on two devices and type in the same paragraph at the same time, once with Chinese input.
     On each device, also jump back and forth between two places a few words apart while typing.
  3. Stop Colab while one device types on, and start it again.
  4. Make another block page. Stop Colab, run `tmt page settings page-store off`, start Colab and open both pages.
- **Expected:** Each device shows the other's letters within a second. No letter is lost, doubled or
  out of its word, and letters being composed are not disturbed. With the page store off again
  both pages have the same text as before step 4's stop.

### QA-035 Make a backup and open it elsewhere

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. On a space with attachments, comments and answers, run `tmt page backup FOLDER` while
     somebody types on a page.
  2. Put the folder on a machine without Colab data, as the contract's "Backups" says, with the key
     file that the command named. Pair a browser there.
- **Expected:** Typing does not stop during the backup. On the other machine every page, comment, answer
  and attachment opens, with the text up to the moment of the backup.

### QA-036 Bring back a text and a deleted block

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. With the page store on, have an agent edit one sentence twice in a minute and delete another block.
  2. Open the paragraph's block menu, choose Earlier text…, look at two versions and put one back. Undo it.
  3. Choose Removed blocks… in the page menu and put the block back. Undo it.
  4. Do step 2 on a phone. Open the page with a Read link.
- **Expected:** A revision number distinguishes versions with the same time and author.
  Each version shows the time and who replaced it. Missing text is highlighted.
  Both come back for everyone at once, as one undo step each. The reader has neither entry.

### QA-037 Type on while a page saves slowly or reconnects

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Through a slow tunnel, type a sentence in a paragraph and click another block before it is saved.
     Click back at once and type on.
  2. Type, stop `tmt page serve`, press Enter in the middle of the text, and type on at its end.
     Start the serve again.
  3. Recover a draft whose first words already reached the page. Choose Keep and continue
     once and reload. Check the stored paragraph, including the last space.
  4. Type on without a pause, with Enter after every few words, while `tmt page serve` stops, starts
     again and for some seconds after. Compare the stored page with what was typed.
- **Expected:** The saved words appear once. Every letter stays on the page after reload. Enter while
  the page reconnects is refused at once with a notice, and the caret stays where the person types.
  The reconnecting message tells people that their typing is kept, including on a phone.

### QA-429 Saved text is not offered as unsaved

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page through a slow connection and type in a paragraph at once, while the page still loads. Go to
     the start of the line and type at least 300 letters there without a pause.
  2. Stop `tmt page serve` for some seconds and start it again. Type in the same paragraph all the time, now at
     its start and now at its end.
  3. Wait until all is saved and reload.
  4. Type a word and close the tab one second later. Change that word from another browser and open the page
     again in the first one.
  5. Open the page in two tabs and type in one of them.
- **Expected:** "Your unsaved text was restored" never stands below the paragraph. Every letter is there once,
  before and after the reload. In step 5 the second tab offers nothing that the first one saved.
- **Automated by:** `acceptance/page-store.spec.ts` and `test/draft-store.test.ts`.
- **Origin:** #9757

### QA-044 Open a page from before November 2026

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a space used since October 2026, open a page that nobody has edited since then. Change a word.
  2. Run `tmt page read PAGE --json` for it, and `tmt page backup FOLDER`.
- **Expected:** The page opens with its content and takes the edit. Both commands succeed.

### QA-041 Remove a device or a link while people write

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a space of at least 200 pages, open one page in two paired browsers and one more in a
     private window through a Read link. Type in the first browser without a pause.
  2. Remove the second browser with `tmt remote`. Then choose Stop access through this link.
  3. Keep typing in the first browser. Undo twice. Add an image. Edit another page with an agent.
- **Expected:** Both removals answer at once. The removed browser and the private window
  lose the page at once and cannot open it again. In the first browser every letter stays, the
  caret and the text do not move, undo works, and the image and the agent's edit are saved.

### QA-042 Reach the page limit of a space

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a test space with 1,000 pages, archived ones included, make a page from New page and one with
     `tmt page create`. Add a new sub-page from a page's Status details.
  2. Reload, open a page, archive one, export one and run `tmt page backup FOLDER`.
  3. Delete one page and make a page again.
- **Expected:** Step 1 makes nothing, and each refusal says that the space holds at most 1,000 pages and
  that deleting pages makes room. Everything in step 2 works. Step 3 makes the page.

### QA-053 Delete many pages, then go on working in the space

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In a space of its own, make a page and copy its short link. Delete the page.
  2. Make and delete pages until the space has had more than 4,000 of them (the test does this with
     prepared rows). Keep the page list open in a browser meanwhile.
  3. Make one more page in the browser and one with `tmt page create`.
  4. Open the short link of step 1.
- **Expected:** The list never shows a deleted page, also after the browser was offline while one was
  deleted. Both new pages are made. The old link says "This page was deleted" and never opens
  another page.
- **Reproduce:** On a version without the fix, step 3 is refused with "This space can take no new
  pages".
- **Verify:** Steps 3 and 4 as expected, and the list opens as fast as in a space with no deleted
  pages (`TestASpaceWithThousandsOfDeletedPagesStillTakesNewOnes` compares the size of the reply).
- **Automated by:** that test, `TestAShortLinkOfADeletedPageNeverNamesAnotherPage`, and
  `short-links.spec.ts`.
- **Origin:** #8678

### QA-043 Open Colab again in Safari

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In Safari on a Mac, and on an iPhone or iPad if you have one, pair a new device. Open a page and
     type a word.
  2. Reload the page. Open a second page. Quit Safari, open it again and open both pages.
- **Expected:** Each page opens with its text and takes an edit. The message "This browser did not
  keep the key of this device" appears only on a device that was paired before this version. After
  you run the two commands in the message and pair again, it works.

### QA-047 Stop Colab while a guest has the shared page open

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Share one page with a guest and open it in the guest's browser. The owner has it open too.
  2. The owner sends comments one after another. While they arrive, run `tmt page stop`, then
     `tmt page serve --background`. Do this 20 times.
  3. After each round, compare the comments on both screens with the ones that were sent.
- **Expected:** Every stop ends without an error, and nothing in the Colab log says "panic". After each
  start both screens connect again by themselves. No comment that was sent is missing or doubled.
- **Reproduce:** `TestStoppingWaitsForAGuestsCommentUpdate` in `go/internal/adapters/pages/serve`
  fails on a version without the fix.
- **Verify:** 20 rounds out of 20 as expected.
- **Automated by:** the same test. It holds one update open while the serve stops, in one process.
- **Origin:** #8901

### QA-048 Close a page while an answer is on its way

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page with two questions in a paired browser, one page of blocks and one HTML page. Stop
     the network of that browser, for example with Offline in its developer tools.
  2. Answer the first question and choose Send. Look at its line.
  3. Reload within five seconds, with the network on again.
  4. Answer the question again. Then run `tmt page threads PAGE --json`.
- **Expected:** In step 2 the line says that the answer is not sent yet, or the card opens again with
  the answer and Retry. It never says Answered. After step 3 the page says that a message is
  unconfirmed, and Open shows the whole answer. If the browser asked before it left, that is right
  too. After step 4 the line says Answered and the command shows the answer once.
- **Reproduce:** On a version without the fix, step 2 shows a check mark and the answer, and after
  step 3 the answer is gone with no word about it.
  The first 10 tests of `answer-unconfirmed.spec.ts` all failed on commit `85fec4ad80`.
- **Verify:** Both pages as expected, in 3 rounds out of 3.
- **Automated by:** `answer-unconfirmed.spec.ts`, and "an answer the serve never took is not called
  answered" in `acceptance/discussion.spec.ts`.
- **Origin:** #8921

### QA-051 Edit a page as an agent after many changes in a browser

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open one page in a paired browser. Make 300 changes in it: comments, replies and answers, and
     some typing.
  2. Run `tmt page show PAGE --json` and look at `usage.updates`.
  3. As an agent, lock the page, edit it, and release the lock.
  4. In the browser, reload and compare the comments with the ones that were made.
- **Expected:** In step 2 fewer than 100 changes wait, of the 200 that a page can hold. Step 3 works
  the first time and never says `COLAB_CAPACITY`. No comment is missing or doubled.
- **Reproduce:** On a version without the fix, 200 changes made in a browser lock the page for agents:
  every lock and edit is refused. `TestAPageThatAnotherDeviceWritesStaysBelowItsLimit` in
  `go/internal/adapters/pages/serve` fails there.
- **Verify:** 3 rounds out of 3, one of them on a page that other people can open.
- **Automated by:** the same test, with 300 comments from a second device of the owner, and
  `TestAWriteToAFullPageMakesRoomAndGoesOn` for a page that was already full.
- **Origin:** #8976

### QA-082 Press Enter in a paragraph while another person types in it

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open one page in two paired browsers, with a paragraph of one long sentence.
  2. In the second browser put the caret near the end of the sentence and type without a pause.
  3. In the first browser press Enter in the middle of the sentence, ten times, each time in the
     paragraph where the other person types.
  4. Stop typing, wait two seconds, and read the page in both browsers and with
     `tmt page block ls PAGE --json`.
- **Expected:** Every word is on the page once, and all three show the same. A letter typed in the
  moment of an Enter may stay in the paragraph before it.
- **Reproduce:** On a version without the fix, the part after the caret sometimes stays in the old
  paragraph and is in the new one too. The first test below does it each time.
- **Verify:** 3 rounds out of 3.
- **Automated by:** "Enter moves the rest of a paragraph once while another person types in it" and
  "random typing in two browsers loses and doubles nothing" in `acceptance/page-store.spec.ts`.
- **Origin:** #9260

### QA-084 Type several lines without a pause over a slow connection

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page whose messages need 50 ms to the server and 50 ms back. Click at the end of a text.
  2. Type `four five`, wait a third of a second, then type on without a pause: Enter, Enter,
     `delta`, Enter, `epsilon six`, Enter, `zeta`.
  3. Press Enter and at once Backspace, then type a word.
  4. Type a word, press Enter, type another word and click in another block at once.
  5. Repeat with 100, 150 and 400 ms each way, on a shared page, and with Zhuyin.
- **Expected:** Each Enter starts a line where it was pressed, the empty line included. Each letter
  stands once, in the line that it was typed in. Step 3 leaves no new line, and step 4 leaves two
  lines. A reload shows the same.
- **Reproduce:** On a version without the fix, the second Enter of step 2 does nothing and the first
  letters of a line also stay in the line before.
- **Verify:** 3 rounds out of 3 at each delay.
- **Automated by:** "each Enter splits where it was pressed" in `acceptance/page-store.spec.ts` and
  `share/share-page.spec.ts`, and the tests with #9280 in `e2e/structured-page.spec.ts`.
- **Origin:** #9280

### QA-089 Press keys while the changes before them are on their way

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page whose messages need 150 ms to the server and 150 ms back. Click at the end of a text.
  2. With no pause between the keys: type a word, press Enter, type a word, press Home, Backspace and
     Backspace again, and type two letters.
  3. In the same way, in a new line each time: Enter, Tab, a letter, Shift+Tab, a letter; a word, Enter, a
     letter, Undo twice; a word, Undo, Redo, two letters; a word, bold on and off, a word; a paste of two
     paragraphs, then a word; a word in one cell of a table, Tab, a word in the next;
     a word, Enter, Backspace, a word, a rest of two seconds, a word.
  4. Press Enter, take the network away at once, type a word, press Enter, and bring the network back.
  5. Type a word, rest for a second and press Enter while its save is on its way, then type another
     word. Let the server refuse that save once.
  6. Repeat with 0 and 250 ms each way, on a page in the page store and on one that is not.
- **Expected:** Each key does at once what it says to what is on the screen. No letter is lost, stands
  twice or changes its place, and one Undo takes back one press. In step 4 the first Enter and the word
  stay, and the second Enter does nothing but show a notice. In step 5 both words stand, each in its
  own line, also when the next keys were Backspace, a paste, or Tab in a table. Refused a second time,
  the page says so and keeps the text. A reload shows the same.
- **Reproduce:** On a version without the fix, at 150 ms: the second Backspace of step 2 and the Shift+Tab
  of step 3 do nothing, and Undo takes back another step than the last one.
- **Verify:** 3 rounds out of 3 at each delay.
- **Automated by:** "every key takes its turn" in `acceptance/keys-in-order.spec.ts` (23 orders of keys), and
  `e2e/block-keys-order.spec.ts` (step 5, refusals, a reconnect and
  random keys).
- **Origin:** #9308, #9363

### QA-100 Press Enter while the connection is cut twice

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open a page whose messages need 250 ms to the server and 250 ms back. Click at the end of a text.
  2. At once type a word, press Enter, type a word, press Enter and type a word.
  3. Cut the connection as soon as the first change is stored, let it back, and cut it again within
     two seconds. Let it back.
  4. Reload.
- **Expected:** Each word stands once, in its own line, before and after the reload. The page offers back
  nothing that stands in it.
- **Reproduce:** On a version without the fix, the first words stand in the old line and in the new one,
  and the page offers words of a line as deleted.
- **Verify:** 10 rounds out of 10.
- **Automated by:** "an Enter at a cut leaves each letter once" in `acceptance/keys-in-order.spec.ts`.
- **Origin:** #9375

### QA-096 Send the first Chat message of a page from two tabs at once

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open a page whose Chat has no message of yours in two tabs of the same browser. Open Chat in both.
  2. Send a message in the first tab and, before it is recorded, another one in the second. A slow
     connection and a photo of about 3 MB in the first message give the time for it.
  3. Reload both tabs.
- **Expected:** Both messages stand in Chat, in both tabs, before and after the reload. Neither says "Not
  sent."
- **Reproduce:** On a version without the fix, the second message says "✕ Not sent. (ref S12)".
- **Verify:** 10 rounds out of 10.
- **Automated by:** "the first Chat messages of two tabs, sent at once" in
  `acceptance/discussion.spec.ts`.
- **Origin:** #9350

### QA-098 Read a new Chat message from another device

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open the same page and its Chat on a paired phone and a paired computer.
  2. Send from each in turns, six messages of several lines or photos. After each, look at the other
     device without touching it.
  3. On the phone, scroll up to the first message. Send one from the computer.
  4. Press "New messages" on the phone. Reload both.
  5. Ask an agent something that takes it a while, and send messages until the question has left the
     screen at the top. Stay at the end until the answer comes. Press "New messages".
- **Expected:** The messages stand in the order they were sent, the same on both devices and after the
  reload. In step 2 each new message is at the end and in view. In step 3 nothing moves on the phone and
  "New messages" shows; it leads to the new message. In step 5 "New messages" shows at the top edge
  with an up arrow though the reader is at the end, covers nothing of the last message, and leads to
  the answer.
- **Reproduce:** On a version without the fix, one device's messages all stand above the other's, so a
  new one comes in out of sight on one of the two. Which one depends on the pairing.
- **Verify:** 10 rounds out of 10, with a new pairing each time.
- **Automated by:** "messages of two devices stand in Chat in the order they were sent" in
  `acceptance/discussion.spec.ts` and `test/chat-rows.test.ts`; step 5: "above the visible part of
  Chat" in `e2e/conversation-turn.spec.ts`.
- **Origin:** #9369

### QA-400 Type lines while an agent deletes the line above them

- **Kind:** functional
- **Severity:** critical
- **Steps:**
  1. Open a page whose messages need 250 ms to the server and 250 ms back. Click at the end of a text and
     at once type 70 keys, 30 ms apart: letters, and now and then Enter, Home and End.
  2. After about 30 keys let an agent delete the block that has the caret (`tmt page block delete`).
  3. When all is stored, reload. Repeat with 0 and 150 ms, and with other keys.
  4. Repeat, and cut the connection twice for a moment while you type: with no agent, with the agent of
     step 2, and with an agent that deletes only blocks you are not in.
  5. Type a sentence into a block while an agent deletes it. Reload at once and press "Keep as a new block".
- **Expected:** Each letter that was typed in a line stands on the page, or in the deleted block
  (`tmt page block ls --all`), or is offered back, and none stands twice. A letter typed while no line
  has the caret counts as lost. The lines typed after the deleted one never leave the page. When the agent
  deletes only other blocks, every letter stands on the page. In step 5 the page offers
  every word, before and after the reload, and keeps each once.
- **Reproduce:** On a version without the fix, the letters right after an Enter near the delete are gone.
- **Verify:** 15 orders of keys for each kind of step 4, and no letter lost or doubled in any. Run it for each
  version that changes typing.
- **Automated by:** "a line typed after an Enter stays when somebody deletes the line above it" in
  `e2e/block-keys-order.spec.ts`. The random keys are `stress/typing-storm.spec.ts`, run by hand on the
  published version.
- **Origin:** #9376

### QA-407 Type on when the connection goes away as a save arrives

- **Kind:** functional
- **Severity:** critical
- **Steps:**
  1. Open a page whose messages need 250 ms to the server and 250 ms back. Click at the end of a text and
     type at once: letters, two or three times Enter, one key about every 35 ms.
  2. Cut the connection 0 to 10 ms after the answer to the page's first change. Type on for two seconds, and
     let the connection come back. A person cannot do this by hand: use a script.
  3. Repeat with `tmt page settings page-store off`, with the cut after a later change.
- **Expected:** The lines made before the cut stay on the screen and the caret stays in its line, while the
  connection is away and while the page catches up. Every letter is stored once.
- **Reproduce:** On a version without the fix, the page goes back to the text from before the typing until the
  connection is back, and the letters typed meanwhile are gone. With random keys it was 1 of 15 rounds.
- **Verify:** 15 rounds of the random keys with cuts only, and no letter lost in any.
- **Automated by:** "the lines and the caret stay when a cut comes between a save and its view" in
  `acceptance/keys-in-order.spec.ts`, "a block batch that a cut kept from the page waits for the connection
  that shows it" in `test/live.test.ts` and "a line that the page does not show yet keeps the caret, and what
  is typed in it" in `e2e/block-keys-order.spec.ts`.
- **Origin:** #9436, #9437

### QA-402 Load the page again right after sending in Chat

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open a page and its Chat. Write "@a @b" with two agents and a few words, and press Enter.
  2. Load the page again 0 to 20 ms after Enter. A person cannot do this by hand: use a script.
  3. Open Chat again and look for the words. Repeat 12 times, also with words typed until Enter.
- **Expected:** The words stand in Chat, in the message box or under "Unconfirmed messages" after each
  reload. Words that stand in Chat are never in the box too.
- **Reproduce:** On a version without the fix, the words are nowhere in about a quarter to most of the tries.
- **Verify:** 12 tries out of 12.
- **Automated by:** "a page that goes at any moment after Enter keeps the words once, or has sent them" in
  `e2e/draft-retention.spec.ts`.
- **Origin:** #9394

### QA-411 Type in Chat right after the page is loaded again

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page and its Chat, and load the page again. As soon as the message box shows, type or paste a
     sentence without a stop. Repeat 10 times, also with an input method that composes (Chinese).
  2. Do the same with an older unsent draft in the box, and in a reply box under Comments.
  3. Stop Colab while the words stand in the box, wait for "Reconnecting…", and start it again.
- **Expected:** Each word that was typed stays, in order, and the cursor stays in the box. An older draft
  comes back only into a box in which nothing was typed.
- **Reproduce:** On a version without the fix, a script that types right after the load loses the words in
  about 1 of 20 tries.
- **Verify:** 10 tries out of 10.
- **Automated by:** "words typed in Chat as the stored drafts arrive stay" in
  `e2e/draft-retention.spec.ts`, and "Ask publishes owner own envelopes" in `e2e/live.spec.ts`.
- **Origin:** #9459

### QA-403 Ask again when nobody knows whether the agent has it

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Answer a question that an agent asked, and leave the page about 120 ms after Send. Accept the
     browser's warning.
  2. Open the page again. When the answer says "Delivery unconfirmed", press "Ask again".
  3. Repeat where the agent had received the answer the first time, and with a Chat message and a comment.
- **Expected:** Nothing is sent before the press. After it the agent has the message exactly once, whether or
  not it had arrived before, and the line says what became of it. It stays so after a reload.
- **Reproduce:** On a version without the fix, "Delivery unconfirmed" has no "Ask again".
- **Verify:** 10 rounds out of 10 for each of the two.
- **Automated by:** "an answer whose delivery nobody could confirm is asked again once" in
  `acceptance/discussion.spec.ts`.
- **Origin:** #9404

### QA-432 Ask again while the connection breaks

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Get an answer that says "Not delivered": answer a question that an agent asked, and close the page before
     the agent is asked. Open the page again.
  2. Press "Ask again" and break the connection at that moment, for example with `tmt page serve` stopped and
     started at once, or the network switched.
  3. Repeat, and keep the connection broken for 15 seconds.
  4. Connect again and press "Ask again" once more. Do all of this at 1440 and at 390.
- **Expected:** After step 2 the agent has the answer exactly once, without a second press. In step 3 the line
  at the answer says "Not sent. Ask again." within about 10 seconds, stays there after the connection
  is back, and moves nothing below it. The message goes out only with the press in step 4, once.
  When the connection breaks a moment later, while the message goes out, the line says "Delivery unconfirmed"
  instead: see QA-403.
- **Reproduce:** On a version without the fix, "Not delivered" stays, the button is ready again, no word says
  why, and the agent has nothing.
- **Verify:** 10 rounds out of 10 for steps 2 and 3.
- **Automated by:** the tests with #9785 in `acceptance/discussion.spec.ts`, and "a press ..." in
  `e2e/ask-again.spec.ts`.
- **Origin:** #9785

### QA-435 Ask again after the connection broke while the request was stored

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Get an answer that says "Not delivered", as in QA-432.
  2. Press "Ask again" and break the connection about 100 ms later, while the page stores the request. Keep it
     broken for 4 seconds, then connect again.
  3. Wait until the page is connected. Do not reload. Press "Ask again".
  4. Repeat from step 1, but reload the page after step 2.
- **Expected:** The line says "Delivery unconfirmed" and has a working "Ask again", in step 3 without a reload
  and in step 4 after it. No agent hears of the answer before the press. After the press the agent has it
  exactly once, the line is gone, and it stays so after another reload.
- **Reproduce:** On a version without the fix, "Delivery unconfirmed" stays without a button. After a reload each
  press says "The message could not be prepared, so nothing was sent."
- **Verify:** 10 rounds out of 10 for each of the two.
- **Automated by:** the tests with #9795 in `acceptance/discussion.spec.ts` and
  `test/writer-compact-conflict.test.ts`.
- **Origin:** #9795

### QA-405 A message that arrived is not listed as unconfirmed

- **Kind:** functional
- **Severity:** medium
- **Steps:**
  1. Open a page and its Chat, send a message, and load the page again 0 to 20 ms after Enter. A person
     cannot do this by hand: use a script. Repeat 24 times.
  2. Do the same with a comment on a passage and with the answer to a question.
  3. Send the same words twice, and cut the connection before the second one leaves. Load the page again.
- **Expected:** After each reload the message stands in its place or under "Unconfirmed messages", never in
  both, and no notice shows for a moment while the page loads. In step 3 the first stands in Chat and the
  second under "Unconfirmed messages".
- **Reproduce:** On a version without the fix, a Chat message stands in both places in about 18 of 48 tries.
- **Verify:** 24 tries out of 24 for Chat, 10 out of 10 for a comment and for an answer.
- **Automated by:** "a message that arrived is not unconfirmed too after a reload, and an equal one that did
  not is" in `acceptance/discussion.spec.ts`.
- **Origin:** #9419

### QA-406 A question on an HTML page stays when the page grows a few times in a row

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open an HTML page with a question and a button that adds 60 px of content above it. Press the button
     eight times, once each 200 ms. Load the page again and repeat with 320, 400, 500 and 700 ms.
  2. Go on pressing for 13 s without a pause.
  3. Open an HTML page with a question and a part as tall as the window and 120 px more (`100vh`).
- **Expected:** In steps 1 and 2 the question is still there, in the space that the page keeps for it, and can
  be answered. In step 3 the page soon stops growing and scrolls in its own frame.
- **Reproduce:** On a version without the fix the question is gone after eight presses 320 to 500 ms apart,
  until the page is loaded again.
- **Verify:** 10 rounds out of 10 at each pace.
- **Automated by:** the tests of #9432 and "a page whose height follows the window" in
  `e2e/card-in-its-space.spec.ts`.
- **Origin:** #9432

### QA-409 Add files in the Files panel and take them off again

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. Open a page of blocks that is longer than the window and its Files panel. Choose a picture and a text
     file, and press Add to page. Read what the panel says and close it.
  2. Click in a text and press Command+Z (Ctrl+Z on Windows and Linux), then redo. Load the page again.
  3. In the panel, remove the text file. Read the question, cancel, then confirm.
  4. Show the picture in a mockup too, and try to remove it in the panel.
  5. Do steps 1 and 3 on an HTML page.
- **Expected:** In step 1 a picture and a file card stand at the end of the page, in view, and the panel
  says so. One undo takes both files and blocks away, and one redo brings them back; they stay after
  the reload. In step 3 the question says that the card goes too, and nothing is left that cannot open. In
  step 4 the panel says to take the picture out of the mockup first. On an HTML page only the list changes.
- **Reproduce:** On a version without the fix, step 1 ends with "Files were not added. The page could not be
  saved; add them again."
- **Automated by:** "the Files panel adds files to a page of blocks" and the tests of page files in
  `acceptance/attachments.spec.ts`.
- **Origin:** #9447

### QA-430 Send before a picked file is read

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. On a Mac, choose "Remove Download" on a large picture (5 to 8 MB) in iCloud Drive, so that it has to be
     fetched first. Slow the network down.
  2. In Chat, write a message, attach a small text file and that picture together, and press Send at once.
  3. Do step 2 again, and take the picture away while it is still being read.
  4. Do step 2 again with the network off, until the read fails.
  5. Do steps 2 and 3 in a comment thread, in an answer to a question and in the Files panel.
  6. In the Files panel, press Add to page while a change in Source is still being saved, and take the
     picture away before that save ends.
- **Expected:** In step 2 the picture's tile says "Reading…" and nothing moves. The message goes out once, with
  the text and both files. In steps 3 and 4 nothing is sent, and the text and the text file are still in the
  box; in step 4 the tray says that the picture could not be read. An answer cannot be sent until its file is
  read or taken away.
  In step 6 the whole Add ends: the text file stays staged and is added only by a new press.
- **Reproduce:** On a version without the fix the message goes out at once without the picture, and nothing
  says so.
- **Verify:** 10 rounds out of 10 of step 2.
- **Automated by:** the tests "still being read" and "cannot be read" in `e2e/pending-attachments.spec.ts`,
  `e2e/answer-attachments.spec.ts` and `e2e/files-panel.spec.ts`, and "ends the whole Add" in
  `e2e/source-save-look.spec.ts`.
- **Origin:** #9494

### QA-433 Send while the connection breaks

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In Chat, write a message to an agent, attach two files, press Send and break the connection at that
     moment, for example with `tmt page serve` stopped and started at once, or the network switched.
  2. Do step 1 with a message without files, with an answer to a question that has a file, and with a larger
     file, so that the connection breaks in the middle of its upload.
  3. Do step 1 again and keep the connection broken for 40 seconds. Then connect again and press Retry.
  4. Send a message without files, and an answer. Let the first write reach the serve, drop every reply
     without closing the connection, and refuse new connections for 18 seconds. Do both again with 60
     seconds, and once so that the first write does not reach the serve either. Press nothing.
- **Expected:** In steps 1 and 2 one press is enough: the message or answer is on the page once, with all its
  files, and the agent has it once. In step 3 the row says "Not sent." with Retry and Edit, the text and the
  files are still there, and Retry sends them once. In step 4 the message or answer is on the page once and
  the agent has it once, without a press. After 60 seconds "Not sent." may stand until the page is
  connected again, and goes then.
- **Reproduce:** On a version without the fix the row says "Not sent. (ref S10)" with files, or "(ref S12)",
  within a few seconds, although the page is connected again.
- **Verify:** 10 rounds out of 10 of step 1.
- **Automated by:** the tests with #7613 in `acceptance/agent-attachments.spec.ts`,
  `test/attachment-draft.test.ts`, `test/thread-records.test.ts` and `test/writer-lost-receipt.test.ts`, and
  for step 4 by those with #9800 and #9803 in the same spec. Unit tests alone cover a Chat message whose first
  write does not reach the serve in step 4. A message without files is in the specs with a silent
  connection only, not with one that breaks.
- **Origin:** #7613

### QA-434 Retry of an answer whose confirmation was lost

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. On a page with a question for an agent, write an answer and press Send answer. Let the first write reach
     the serve, drop every reply without closing the connection, and refuse new connections for 60 seconds.
  2. When "Could not confirm this answer" stands, press Retry as soon as the button takes it, at the latest
     as the page connects again.
  3. Do steps 1 and 2 with a Chat message, and both again with a file.
  4. Do step 1 with a Chat message with a file. While the connection is away press Edit on the failed row,
     leave the file and change the words. Press Send once the page is connected.
- **Expected:** After steps 1 to 3 `tmt page threads PAGE --json` has the answer or message once, the agent has
  it once, and the question is answered, whether Retry was pressed or the page went on by itself first. In
  step 4 the changed words are a second message with the file, the first one keeps its file, and the agent
  has the second once.
- **Reproduce:** On a version without the fix the answer is stored twice after Retry.
- **Verify:** 10 rounds out of 10 of steps 1 and 2.
- **Automated by:** the tests with #9800 in `acceptance/agent-attachments.spec.ts`,
  `test/answer-copies.test.ts`, `test/attachment-draft.test.ts` and `e2e/questions.spec.ts`.
- **Origin:** #9798

### QA-436 A stored message whose agent was not asked says so after a reload

- **Kind:** functional
- **Severity:** high
- **Steps:**
  1. In Chat, write a message to an agent and press Send. Let the first write reach the serve, drop every
     reply without closing the connection, and refuse new connections for 10 seconds.
  2. Load the page again before it is connected. Once it is connected, load it once more. Press nothing.
  3. Press Retry at the message, and load the page again.
  4. Do steps 1 to 3 with a comment on a passage, with a reply, and with an answer to a question.
  5. Open the page in two tabs. Do step 1 in the first with 18 seconds, load nothing and press nothing.
  6. Send a Chat message to two agents so that the first cannot be asked and the second has it. Load the page
     again, press Retry, and load it once more. Do the same with the first asked and the second still in line, and look at the page
     in a second tab before the first one is loaded again.
  7. After step 2, open the page in a second tab and press Retry in both tabs at the same moment.
- **Expected:** In step 2 the message is on the page once and says "Not delivered" with the agent's name after
  each load, never "Unconfirmed", and the agent has nothing. After step 3 the agent has it once and the line
  is gone. In step 5 both tabs show the message once, with nothing to press, and the agent has it once.
  In step 6 the line names only the agent that was left out, also after the reload, and each agent has the
  message once in the end. The second tab says nothing while the first one can still ask, and shows the line
  once that is gone. In step 7 the agent has the message once, and no tab keeps a line under it.
- **Reproduce:** On a version without the fix a Chat message stands on the page after the reload, the agent
  has nothing, and nothing says so.
- **Verify:** 10 rounds out of 10 of steps 1 to 3 with a Chat message.
- **Automated by:** the tests with #9803 in `acceptance/agent-attachments.spec.ts`,
  `acceptance/ask-again.spec.ts`, `test/draft-store.test.ts` and `test/unasked-agents.test.ts`; step 7 by
  the tests with #9809 in `acceptance/ask-again.spec.ts` and `test/message-send-failures.test.ts`.
- **Origin:** #9803, #9809

# Rehearsal of a hosted service

One run through a hosted share service with a sample page, on the build that is
going to be used. A person does it, with a phone and a second browser that is
signed in as somebody else. It uses no real page. Stop at the first answer that
differs, close the service, and write down the step.

Note first: the commit of the build, the version that `tmt --version` shows, the
workspace's name (`NAME` below) and the time of each step.

**The sample page:** a title with an icon, a paragraph, a picture, a file of 1 MB, a mockup, a
deleted block, a comment and a Chat message. Keep an export of it, and the SHA-256 of the file.

| Step | Do | Expected |
| --- | --- | --- |
| 1 | `tmt page share hosted deploy NAME --host HOST --worker DIR`, then `tmt page share hosted access NAME`, then the first command again | Each names the next one, and the last says that the service is there. `tmt page share workspace ls` shows the workspace as open |
| 2 | Open the address in a private window, and in the second browser | The sign-in, and nothing of the service. The other account is refused |
| 3 | `tmt page share start PAGE --workspace NAME` | The question names the workspace, one picture, one file and the size, and that only you can open the page there. After a yes the page here is read-only |
| 4 | Open the address on the phone and sign in | The list has one page, with who shared it and when. The page shows the title, the picture, the file and the mockup, and neither the deleted block nor the comment nor the Chat message |
| 5 | On the phone: write a line, add a photo, comment on the paragraph, download the file | All of it stands after a reload. The file has the noted SHA-256 |
| 6 | Leave that tab open. In another one choose "Close everything" on the list | The first tab closes its connection. A reload, the list and a new photo are refused |
| 7 | `tmt page share hosted open NAME`, then reload on the phone | The page is back with everything from step 5 |
| 8 | Leave the tab open. `tmt page share stop PAGE` | The tab says that the page is no longer shared. The page here can be changed again. It has the line, the photo and the comment, each once |
| 9 | Compare the page here with the export, and the file with its SHA-256 | Only what was written on the phone is new |
| 10 | Open the old address again. `tmt page share ls` | The address opens nothing. No page is shared, and no copy is left |
| 11 | `tmt page share hosted remove NAME`, delete the Worker in Cloudflare's dashboard as it says, and run the command again | The first time it removes nothing and says what to delete. The dashboard then shows neither the Worker nor its data. An address that does not answer is not enough |

What a test covers is not repeated here: a cut at each request, the computer going
down, a day that is used up, and what leaves the computer are cases of
`go/scripts/colab-worker-suite.sh` and of the Go tests beside `sharing.go`.

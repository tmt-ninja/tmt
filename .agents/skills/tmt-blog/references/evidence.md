# Evidence

Readers trust the Journal because the inconvenient numbers are in it. One wrong number costs more than a dull post.

## Which number to show

- Lead with a percentage or a ratio. Most readers cannot feel "$9.43" or "2.4 billion cached reads", but they can feel "half".
- Put the before and after beside it when that helps: "38% less, from 19.2 minutes to 12.0".
- Use absolutes where the size is the point: 6,343 checks, 1,364 messages.
- API-equivalent dollars are not what a subscription costs. Say which one you mean, every time.
- Median for a typical case, 90th percentile for the bad one, and explain both in words: "one in ten waited longer than this".

## Rules for a claim

- Same method, same definition, same length of period on both sides. State the dates.
- Changes that happen together are not separated by writing about them. If a rewrite, a new plan or new staffing fell in the same weeks,
  say so beside the headline.
- Keep three words apart: measured, estimated, expected. An estimate says what it assumes.
- Small samples are named: "two sessions before and one after, so we'd call that flat".
- Do not add percentages of jobs that contain each other.
- Do not divide by lines of code when a rewrite is in the period.
- An average hides a bad day. Look at the days, and if the latest one got worse, it goes in the text.
- Do not pool different model versions, plans or meters into one series.
- A selection of good results is called a selection.

## Data file and sources

- Keep one local data file per post that generates the charts, with a source for each row: a PR, a published post, or the query used.
- Convert all times to one time zone before grouping by day.
- Outliers and bad records are counted and explained: how many, and what the chart does with them.
- Link the source on the row itself. If a number has no public source, say how it was measured.
- Transcripts, prompts and session logs stay on the machine. Publish counts from them, never their text.

## Second pair of eyes

Someone who did not write the post recomputes the headline numbers from the source and lists each match and mismatch. A number nobody can
reproduce is removed.

# Voice

An engineer telling a colleague what happened this week. We were there, we counted, some of it surprised us.

## How it sounds

- "We", past tense for what we did, present for what is still true. "You" only when the reader can act on it.
- Concrete first: the queue, the parcel, the 18-day session. Then the general point, if it still needs saying.
- Short words. Name the thing: "the lead woke 29 times an hour", rather than "notification overhead was significant".
- Sentence lengths vary because the thoughts do. A short one after a long one is fine. Three short ones in a row is a drumbeat.
- A real question is welcome when the next lines answer it. "So how much of the change came from our fixes?"
- Dry humour comes from the facts. "Some of that was just the team going quiet for the night." No jokes added on top.
- Say what we do not know in the same tone as what we know.

## Explaining

- Explain a term the first time, in half a sentence, by what it does: "Digest collects routine messages and hands them over together."
- Do not present common knowledge as a discovery. Readers know that agents reread context. Tell them what we changed and what it did.
- Internal names (squads, ticket numbers, function names) stay out unless the reader needs them. Link the PR for those who want it.
- Say TMT for the product, `tmt` for the command.

## Titles and headings

- Title: the finding, with its number when there is one. "We merged 79% more pull requests and reread 49% fewer tokens."
- Headings carry the story when read alone: "On 22 December we ran out of free machines". Avoid labels such as "Results".
- Sentence case. No colon-and-subtitle by habit.

## Phrases to remove

These read as machine-written, or as advertising:

| Remove                                                             | Instead                                            |
| ------------------------------------------------------------------ | -------------------------------------------------- |
| "Not X, but Y", "It isn't about X, it's about Y"                   | Say Y                                              |
| Lists of three because three sounds good                           | As many as there are                               |
| Paired slogans: "Wake less. Carry less."                           | One plain sentence                                 |
| "No single change did this", "This is what it looks like together" | The fact that shows it                             |
| "Significant", "powerful", "seamless", "game-changing", "crucial"  | The number, or nothing                             |
| "Interestingly", "It's worth noting", "Let's dive in"              | Start with the thing                               |
| A closing line that restates the post                              | Stop at the last fact, or say what we measure next |
| Dashes as the usual joint between clauses                          | A full stop or a comma                             |

## Example

Before: "Batching isn't just about fewer messages, it's about focus. By intelligently grouping updates, Digest significantly reduces
interruptions, saves tokens and keeps agents in flow."

After: "Digest collects routine messages and hands them over together. We sent 1,364 messages in 24 hours. They reached our agents in
1,005 deliveries. One in ten waited ten minutes or longer."

## Other languages

Ben reads drafts and explanations in Taiwan Chinese. Published translations are written for that reader, not converted sentence by sentence,
and each needs its own approval.

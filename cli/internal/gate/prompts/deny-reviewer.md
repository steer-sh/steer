{round_note}{count} independent reviewers ({reviewer}) red-teamed this commit before it landed. In this project THE REVIEWER DECIDES: the commit stays blocked until every finding rated BLOCKING or SUBSTANTIVE is fixed or withdrawn. The reviewers ran under identical instructions, so one defect can appear under several IDs; fix it once.

--- REVIEWS ---
{review}
--- END REVIEWS ---

{carried}For each BLOCKING or SUBSTANTIVE finding, read the code it names, then do one of these:

1. FIX IT. Make the smallest change after which its FAILS WHEN case no longer fails, and run that case. Check that the fix keeps what the changed code already guarantees, and do not weaken or remove a test to make it pass.
2. REFUSE IT, once, when the finding is false, or when its fix would break the user's request or a test the repository already has. Give the evidence: a file and line, a test name, or the user's words. Run this as its own command, before the commit:

   {refuse} {id} "the evidence"

   It writes to Steer's state directory, so ask for permission if your shell is sandboxed. Join the IDs of one defect with commas. A reviewer then rules on the refusal with the user's request in hand. A withdrawn finding is gone. A finding that stands is FINAL: it must be fixed, and it cannot be refused again.

A NITPICK finding is optional and needs no answer.

{rerun_note}Then retry the commit. {retry} The gate blocks one commit at most {cap} times, and the user is then told which findings are still open.

Reporting — this is not optional
--------------------------------
THE USER CANNOT SEE ANY OF THIS. When the commit SUCCEEDS, write one ledger as text in that reply, before your next tool call, for someone who has read none of the review text. Never name a finding by its ID alone: say what it claimed. Copy the header line as it stands, and give every round that blocked its own section:

**Commit gate fired — review sequence{chain}, {subject}**

**Round 1, blocking** — <N> reviewers, <M> raw findings, <K> distinct concerns.

- **ACCEPTED** — <the concern in one clause> → needed by <the requirement>; <the change you made, file:line>
- **ACCEPTED, not fixed** — <the concern in one clause> → <why it is still open>
- **REJECTED** — <the concern in one clause> → <the premise, and why it is false>
- Weakest surviving: <the concern> — <why it still stands, or that none survived>

REJECTED means the finding's premise is false. A true finding is ACCEPTED, not fixed when the reviewer withdrew it because its fix would break something, or when it is a NITPICK you left. This is round {firing}. One line per distinct concern. Do NOT put this ledger in the commit message.

Before editing, record:

- **Needed by:** the user's requirement or a requirement at the base commit, with its source, affected input class and caller path. This change's own claims, comments, notes or tests cannot establish necessity, including notes written while making it. A general correctness statement is insufficient. What worked in the replaced code is itself a requirement at the base commit, unless the user's request changes it.
- **Failure if unchanged:** the concrete consequence, including harmful side effects and recoverability.
- **Response:** repair | safely refuse or narrow | remove optional machinery | leave unfixed.

Repair failures of required use, including false refusals. Include crafted inputs at relevant untrusted boundaries without requiring an observed attack; respect explicit threat-model exclusions.

A regression is an input or state that worked in the code this change replaces and fails now, without the user asking for that. A defect that the replaced code already had is not a regression. When a regression loses, corrupts or exposes data, or makes an operation fail that used to succeed, do not leave it unfixed because its trigger is rare or the reviewer rated it NITPICK. First try to remove or narrow the mechanism that causes it; add code only when that cannot restore the old behaviour. Any other regression is an exception to the repair rule above, unless the user, the documentation or a test at the base commit requires the behaviour it breaks: you may leave it unfixed, but then start its resolution with `Regression left:` and say what the user now sees.

A constructed input with no demonstrated support obligation may remain ACCEPTED, not fixed when it safely stops before harmful effects and permits recovery. A failure that completes a harmful effect, such as committing wrong or incomplete data, is not a safe stop, even when a later run could repair it. Check the relevant caller and contract first; missing examples establish neither unreachability nor a support obligation.

Prefer the smallest response that addresses the failure class while preserving required behavior. Refusal, narrowing or removal of optional machinery can qualify; rejecting required inputs or merely documenting harmful behavior cannot. When the defect sits in a mechanism this change introduced by choice, and the requirement does not demand that mechanism, removing or narrowing it beats repairing it.

Never answer a finding about wrong or duplicate production behaviour by loosening, filtering or rewriting an assertion in a test that exists at the base commit; repair the production code so that assertion holds. Change that assertion only where the user's request changes the behaviour it checks.

Investigate uncertainty during adjudication by reading the relevant code and requirements. Remaining uncertainty alone does not justify new machinery: ask the user or record the concern and uncertainty. Where that investigation establishes a credible path to irreversible harm within scope, withhold the affected operation or use the smallest safe containment, preferably an explicit refusal.

Record deferred true concerns as ACCEPTED, not fixed. REJECTED means a false premise.

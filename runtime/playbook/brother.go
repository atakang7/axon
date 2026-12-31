package playbook

// What the model is told about the brother.

const BrotherPending = "brother is setting the bar in the background (~30-60s). Do ONLY independent pre-brother prep (reads, env/benchmark check, non-visual scaffolding) — do NOT start post-brother work (like delegate_file) or run bash sleep loops. Once pre-brother prep is done, simply stop calling tools (1 short line) and the harness will wait cleanly and wake you the instant brother answers."

const BrotherStop = "brother, who owns the quality direction, said YES and STOP: the job is done. Make no more edits, screenshots or reviews (a later council FAIL does not reopen it). Write your final report now."

const BrotherFailed = "\n\n[brother failed and is down for this run: write the acceptance criteria yourself from the request and memory, test each one, and finish.]"

const DelegateUnblocked = "\n\n[delegate_file is now unblocked — call delegate_file now for the single hardest core file (plus at most 1 small tightly-coupled file via extra_paths, <=400 lines total) so brother writes it cleanly in ~60-110s without timing out.]"

const BrotherAnswered = "\n\n[brother answered your first call (it arrived after your last tool call):]\n"

const RunLedger = "[run ledger] %s elapsed, %d model steps, %dk tokens, $%.2f; %d file writes, %d delegate_file, %d council and %d brother answers (budget %d). You own the quality direction for this job; the executor is a small model that follows you. Name exactly what to build or fix next and what to delegate to you. When quality per minute has flattened against the ideal, say STOP and what to ship.\n\n"

const BrotherDown = "brother is down this run (it failed after its own retries)."

const BrotherSpent = "brother budget reached (%d answers this run). You already have the user's bar: apply it yourself, let the tests be the done-check, and finish."

const BrotherBusy = "not sent: brother is busy writing your delegate_file in the background (one brother tab). Write the independent files now; ask brother after the delegate result lands."

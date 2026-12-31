package playbook

// When a result needs a review, and what the model is told about it.

// Contract is the file that holds the agreed bar when settings name no other.
const Contract = "CONTRACT.md"

// Judge budgets: answered calls a run gets. Visual work has more room because
// pixels can only be judged by them.
const (
	CouncilBudget       = 10
	VisualCouncilBudget = 16
	BrotherBudget       = 10
	VisualBrotherBudget = 20
)

// ReviewRounds bounds how often a turn is sent back to satisfy the reviewers.
const ReviewRounds = 3

// DriftEvery is how many file writes pass before the runtime itself asks the
// brother, with the latest screenshots, whether the work still heads where the
// user wants. The model does not choose whether to ask.
const DriftEvery = 16

const ReviewNote = "[runtime note: you changed what people see, and no reviewer has seen it since. You cannot see pixels: your own checks pass a black screen. Call the screenshot tool on it (real Chrome, desktop and phone; no debug hooks, no manual render calls), add viewports or wait_ms for every state that matters, and call council with those screenshots as artifacts. Ask what is broken or ugly and what a top studio would change; fix what they name and send new screenshots. Do not answer before council has seen the current version. Do not repeat your previous answer.]"

const ShotWaitingNote = "[runtime note: NOT DONE YET — do NOT take another screenshot or reply to the user yet. A fresh screenshot already exists at "

const CallCouncil = " Call council RIGHT NOW with artifacts: ["

const CallCouncilAsk = "] (Claude and Gemini judge whether it works: PASS or FAIL)."

const CallBrother = " Call brother RIGHT NOW with artifacts: ["

const CallBrotherAsk = "] and ask whether this is honestly what they want (YES or NOT YET first)."

const NotDoneNote = "[runtime note: what people see changed and it is not done yet. Take fresh screenshots of every state that matters with the screenshot tool."

const SendToCouncil = " Send them to council (Claude and Gemini judge whether it works; they answer PASS or FAIL)."

const JudgesRejected = " The judges said it does not work yet; fix exactly what they named:\n"

const ThenCouncil = "\nthen send new screenshots to council."

const SendToBrother = " Send the screenshots to brother and ask, like you would a friend, whether this is honestly what they want and what they would change (YES or NOT YET first)."

const BrotherRejected = " Your brother (the user's taste) said it is not what the user wants yet:\n"

const ThenBrother = "\nchange that, then show brother new screenshots."

const OnlyWhatIsSeen = " Code quality does not matter; what the user sees does.]"

const JudgesBlocked = "BLOCKED: the judges still find it broken after "

const TasteNotes = "DONE WITH NOTES: it works; your brother still has taste notes"

const CouncilSpent = "council budget reached (%d reviews this run). Decide from what they already said, run the tests, and finish."

const LearnPrompt = "The run is over. From this run only, write at most 5 durable lessons that should change how a FUTURE, different task is done (a mistake to avoid, a rule that worked, a quality bar that mattered). No details of this task, no praise. One per line, exactly: kind | key | lesson\nkind is rule or lesson; key is 2-4 kebab-case words; lesson is one sentence under 40 words. If nothing is worth keeping, answer NONE."

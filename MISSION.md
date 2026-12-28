# Mission

The working brief for making Axon a finished ecosystem. Work from this file. It
states what must be true, not a list of steps: when everything known works,
look for what does not. Add what you find to the log at the end.

## The goal

Say "I want this" by voice, from the PC or the phone, without looking at a
screen. It happens. Only the results that matter come back, and giving feedback
is as easy as asking.

Feedback happens where the user already is. Axon says the result in a sentence;
"make it darker" or "ship it" reaches the right agent, from the PC or the
phone. The board is only for looking at a screenshot or a diff when wanted. It
is never a required stop.

That goes for everything in this repo, not only the newest parts.

## What this is for

Look back from 2050. Nobody "develops software". People live their day, and the
things they need come to exist and change around them, in one conversation that
never starts over, on whatever is nearest: an ear, a phone, a car, a wall.

So Axon is not a maker of websites or a manager of agents. Those are its hands.
The product is:

- **one memory**: it is the same Axon everywhere, and it knows what was said;
- **judgement**: when to act, when to ask, and when to stay quiet;
- **trust**: what it says is true, and anything it did can be undone.

Choose work by which of these it makes stronger.

## Done

Done is the day Axon goes missing and it feels like losing a part of your own
mind. You half-say a thing and it exists. It remembers what you forgot. It moves
with you from room to room and device to device. You no longer look back to
check. And someone who has never heard the word "software" feels the same within
a minute of picking it up.

### How we would know

For a full week of real use, on their own devices, they never:

- **repeat themselves**: what was said once was understood, kept and acted on;
- **check whether it worked**: the result came to them, and it was true;
- **think about where**: which device they speak from, which machine does the
  work, what is switched on and which network they are on is Axon's concern;
- **hear "done" when it is not**: one false "done" makes them check forever.

Each time one of these happens is a fault to fix here, even if every test is
green. The week starts again after it.

Tests cannot show this. They show that a known fault stays away. So nothing is
called done because its tests pass: it is "ready to be lived with", and the log
says what only the user's devices can prove. As of now the week has not
started, and Axon is far from this.

### The ideal

An axon is the nerve that carries what you want to your hand. Axon is not an
assistant you talk to; it is part of you. You want, it happens, and you feel it
only when it matters. The day the user says "I did it" instead of "Axon did
it", it is right.

- **It knows where your hand is**: the machine you are at and what is in front
  of you, so "make this blue" is a complete sentence.
- **It knows where your mind is**: what you already said, once, to anyone.
- **Silence means healthy.** Like a nerve, it fires when there is something to
  carry and rests when there is not, for the user and for the processor.

In code: one kind of signal ("this happened", "this is wanted"), one stream that
every part listens to without knowing the others, and memory is that stream. A
new part joins by listening. Where the code still falls short of it:

- Agents and timers share one list and one stop, and a command on another
  machine ends with its agent. What agents do becomes news in one place and
  flows one way to voice, phone, site and editor.
- Work has one door: an agent, a timer and checked work are started, listed and
  stopped the same way. Projects (places) and what Axon knows (memory) keep a
  door each on purpose: they are not work. What the user says and what the
  user should hear have one door too (`/v1/feedback`), and what passes there is
  remembered. The live steps of one machine (`/v1/events`) stay apart on
  purpose: a phone or an editor would wake for every step of every agent.

Move one at a time, delete the old path in the same change, and keep the tests
green. If the code grows, a layer was added, not a foundation.

### Trust

Enough trust is when Axon says "done" and the user feels no urge to look, the
way nobody checks that their alarm is set. So "done" is earned:

- **Who did the work never says it is done.** Something else looks at the real
  result first: the page opened, the music is playing, the checks ran.
- **What could not be checked is said as that**: "I couldn't confirm it", never
  "done". What failed is said first, before the user finds it.
- **Every change can be undone.** A restore point is made before the work, and
  "undo that" brings back exactly what was there, and says what it could not
  bring back.
- **A false "done" is counted.** The target is zero.

## Pieces fit like bricks

Every piece has the same studs, so any piece fits any other. A new worker, room
or sense joins by registering, and shows what it is good for by what it does.
If code has to be written about a piece anywhere but in the piece, a stud is
missing.

## The design standard

There is no app, page or agent to think about. There is the user and the thing
they asked for.

- **Say it once.** Axon picks the machine, project and agent. It asks only when
  a wrong guess would be costly.
- **Quiet while working.** It speaks when the work is done or it truly needs
  the user. Never about cards, boards, IDs or its own parts.
- **The result comes to the user.** The changed site opens on the PC they are
  at. If they are out, a picture of it lands on the phone.
- **"It" just works.** "A bit darker", "ship it" and "undo that" mean the last
  thing shown or said, and reach whoever made it.
- **Feedback is built into the paths the user already takes.** One small shared
  piece takes the words and finds who made the thing. Voice, the phone, the
  editor and the changed site are thin plugins on it. Each can be added or
  removed without touching the rest.
- **Replace what does not fit.** An existing piece is not a reason to keep a
  step the user has to think about.

## What "working" means

**Hardware layer.** Axon does not care which OS it is on. Windows, macOS and
Linux each build, pass the tests, and drive their own desktop, audio,
processes, login start and voice. What no real machine has confirmed is listed
as unproven.

**Software layer.** Every feature Axon declares does what it says: commands,
tools, API routes, the board, voice, memory, checked work, the mesh, the extensions.
A declared feature with no test is a gap.

**User layer.** Real use cases, start to finish, work as designed and without
waste. This layer runs long and repeats: a use case that passed once is not
proven. Cover the unhappy paths too: a restart in the middle, a lost machine, a
failed login, two edits at once, speech that is unclear.

## Shape

Modular, clean, loosely coupled. A part knows the interface it needs and
nothing else, and can be tested alone. Prefer what the platform already has.
Remove before adding.

### The parts, and how they are pulled apart

`internal/parts/parts.txt` is the list: every part, what it is for and the only
other parts it may know. A test fails when code and list differ, on any system.

Two lumps are left (lines of code before the first cut, December 2026): `axon`
with 22,700, which is the agent but also settings, tools, memory and model client, and
`cmd/axon` with 12,900, which is the program but also the voice, the updater
and the editor's bridge. They come apart in this order, easiest first. Each cut
is one commit that moves code, deletes the old place, and leaves every test
passing.

| Part | Owns | Contract: what others see | Its own tests | Its stress |
|---|---|---|---|---|
| `records` (done) | what Axon did, sent to the place the user picked | `Sink`: Put, Get, List; `Config.NewSink` | one promise test run on every kind of place | 40 at once; place away; any answer from a database |
| `daemon` (done) | the server on port 19336, and the calls to it | `Daemon.Handler`, `Envs`: Discover, Exec, Put, Fetch | a real server and client in one test; old and new versions talking | killed mid-command; cut lines; broken archives; 100 calls at once |
| `helpers` (done) | the MCP helper programs | start, list tools, call, close | a pretend helper that is slow, silent, wrong or crashes | 50 helpers; killed mid-answer; any line as an answer |
| `model` (done) | talking to a model service | one request in, one streamed answer out | recorded answers of each service | cut mid-answer; 429 and 500; any bytes in the stream |
| `tools` (done) | files, commands, search | `tool.Tool` | each tool alone, on all three systems | huge files; blocked files; commands that never end |
| `settings` (done) | what the user chose, and the keys | `Settings`, read only for others | old files still load; a broken file is said, not lost | any bytes as a settings file |
| `recall` (done) | what Axon remembers of projects and people | open, add, search; what a message means | the power cut at every byte; private to the user | 8 programs remembering at once; any bytes as the memory file; any words looked up |
| `session` (done) | one talk, and folding it when it grows | open, append, fold, save | nothing the user said is lost by folding | killed during a save; two windows on one talk |
| `axon` (done) | only the agent's loop | `New`, `Run`, events | whole talks with a scripted model | long talks; everything it uses failing in turn |
| `update` (done) | putting a newer Axon in place | `Run`, `Back`, `Mend` | the server breaking at every step; a version the user picked stays | killed 40 times at any moment; 8 updating at once; a release that crashes |
| `bridge` (done) | one talk with an editor, line by line | `New`, `Send`, `Serve` | a pretend editor and host: everything asked is answered, one turn at a time | 50 stops in a row; 8 talking at once; any lines at all (fuzz); a real window killed mid-turn |
| from `cmd/axon`: `talk` (voice) | hearing and speaking | one `Run` | alone with a pretend microphone, speaker and model | talking over an answer, a device that disappears |

The tools' shared small things (what a tool is, starting and ending processes,
reading the environment) move down into leaves first, when a cut needs them:
`proctree.Start` starts and ends processes, `home` says where things are kept.

The parts already apart with the least tested come next to these: `desk`,
`atomicfile`, `tailscale`, `audio`, `proof`, `control`, and `axon-node`, which
has no test of its own.

**Burning.** `.github/workflows/burn.yml` runs every part's tests again and
again in random order with the race detector, and feeds the readers made-up
input, on GitHub's throwaway machines: Linux and Windows on each push to a work
branch, Macs too at night. No model is called and nothing is released. A test
that fails once in a hundred is a fault to find, never one to run again.

**Before anything that can't be undone** (a merge to `main`, which releases, or
a change to the user's files or data) the user is asked first.

## Efficiency

Measure CPU and time, then fix the largest cost first. Keep the numbers from
before and after. A use case that works but wastes time or tokens is unfinished.

## Limits

- Default models only. Never switch models.
- No paid APIs. Hard cap of 0.30 cents ($0.003) in any hour; at the cap, wait
  for the next hour. Tests use scripted models that run on this machine.
- Pace long runs so the usage limit lasts its full window.
- Do not stop to ask. Keep testing until the usage limit is reached.
- Leave the user's running daemon, data and other programs alone. Test on a
  separate port and config folder.
- Commit and push every change to the work branch. Ask before a release.
- Report what failed and what stayed unproven as plainly as what works.

## Log

Newest first: what was tried, what broke, what changed.

- **2026-12-28, no wish is lost when the voice breaks.** Tests first: say one thing, then a second or a third before the first is answered, and let the network, the microphone or the voice itself fail in between. On the old code only the runs in which nothing failed kept every wish; 8 cases lost one. The voice now keeps one list of what it owes you, on disk, and a word leaves it only when it was answered. A fault in any one part (recording, understanding, thinking, speaking) used to end the whole voice program; now it ends only that turn, and you hear that it did not work. Tried with pretend microphones and speakers only.

- **2026-12-28, a Mac waited for ever, and it was the test.** On a slow Mac "fifty helpers killed in the middle" killed a helper before it had its call. Axon rightly started a new one and gave the call to that, and nobody killed the new one. The test now waits until the helper has the call. The same hang was made here on purpose first.

- **2026-12-28, the line to the editor is its own part.** `internal/bridge` only carries lines: one turn at a time, a stop at any moment, an answer to everything asked. It knows nothing of models; the choices stay in `cmd/axon`. Three faults were shown on the old code first. Closing the editor's window in the middle of a turn killed Axon at its next word, before the turn was put away, and left a file saying the window is still there. A refused model choice kept the half of it that was fine. A request that could not be read got no answer, so the editor waited for it forever. Now a refused choice, also one that could not be saved, puts everything back; a crash in one request is an answer, not the end of the talk; and a slow look at the model list no longer holds up the voice. Not tried: a real VS Code window.

- **2026-12-28, the updater is its own part, and a bad release no longer sticks.** Four faults, each seen failing on the old code and so in every released version: one damaged download made a computer skip that release for good; an update on its way replaced a version the user had just picked; an older release could replace a newer one; and a release that says its version but crashes as a daemon was started again and again forever. Now a damaged download is tried again, a picked or newer version stays, and after five crashes within their first minute the daemon goes back to the Axon before it and leaves that release alone. Also: a release without checksums is refused (it used to be trusted), one update runs at a time, and a slow line gets the release as long as something keeps coming. An update killed at 40 random moments always left a whole program. Not yet so: the supervisor already running on a computer is the old one until that computer restarts, and on Windows there is an instant without a program between two renames, which only the daemon's supervisor mends.

- **2026-12-28, one broken thing no longer ends the work.** The agent's loop
  has its contract: whatever the model or a tool does, the program stays up,
  nothing said is lost and the next request goes out whole. Three faults were
  found, all in released versions. A tool or model connection that broke down
  took the whole of Axon with it; now that one call fails and the model is told
  where. A stop between tools, or a crash in one, left calls without results in
  the talk; model services refuse such a talk, so it could be dead from then on.
  And calls a small model wrote badly (no id, one id twice, half arguments)
  went out again with every later request. All are mended as they come in, and
  talks already damaged are mended when opened. Not covered: a breakdown in a
  background task a tool started itself still ends the program.

- **2026-12-28, the talk is its own part.** What was said, folding it when it
  grows, its goals and whether a change was checked moved out of the agent into
  `internal/session`, with the tests that need no agent. The agent keeps only
  its loop, the choice of helpers and the naming of a talk. This cut only moves
  code; the losses it uncovered were mended just before, in the entry below.

- **2026-12-28, two windows on one talk no longer lose each other's words.** Before cutting the talk out of the agent, its promises were written as tests, and all five failed. Two windows open on the same talk each saved the whole of what they knew, so whoever saved last erased what the other had heard; the lock that should prevent it is ignored by the terminal and never asked for when switching talks. Now a save looks first, one window at a time: if someone else has said something since, this talk goes on in a file of its own beside the other. Several damaged talks in the same second overwrote each other's rescued copy; now each is kept. A talk file without a name, two messages with the same number, and a picture sent without words (which got no number) are repaired on loading, and a picture in an older request is named so that it can be looked at again. Tried with eight windows talking at once, with a program killed in the middle of a save, and 90 seconds of made-up files.

- **2026-12-28, what Axon remembers is its own part.** What Axon remembers of
  projects and people moved out of the agent into `internal/recall`; the agent no
  longer knows the control room, the network or where things are kept. Five
  promises were written as tests first, and the old code broke all five. Eight
  programs remembering 40 things each at the same time kept 66 of 320, because
  the ids came from the clock alone. A power cut while a newer memory took the
  place of an older one could lose both. The files could be read by every user of
  the computer. Two clean-ups in one second overwrote the older copy. A talk that
  was busy once was never looked at again. All five hold now. 626,000 made-up
  memory files and sentences found nothing else.

- **2026-12-28, before moving the talk out, what nothing used went.** About 2,000 lines: a memory writer that was never connected to anything, a guard against repeating the same call that counted but never refused, and what was left of a tool taken out long ago. The setting `pruner.growth_tokens` did nothing already; a file that names it still loads. Nothing a person could notice changed.

- **2026-12-28, pictures of a page taken at once no longer trip over each other on Windows.** The burn machines found it: when several started at the same moment, one could find the shared script held by another and fail. Now one call at a time puts it there. Two of our own tests were also wrong and are corrected: one asked for the fast search tool on a machine without it, the other gave a busy Windows machine too little time to start Python.

- **2026-12-28, the settings are a part of their own, and a key is found however its file was written.** What the user chose, the limits and the keys moved into `internal/settings`; it knows nothing of the agent. Tests against that part alone found these faults, each seen failing on the old code: a key file saved by Windows Notepad with its hidden mark, or written by the older PowerShell's `echo >`, was read as having no key; a note after a key (`KEY=abc # mine`) became part of the key; a missing key was reported with the wrong file name; a far too large time or size turned negative; and a change to one copy of the settings reached the others. Three places each had their own way of reading the key file: now there is one, and the voice, the sign-in and the agent use it. An empty line for a key now gives way to one set in the environment. 450,000 made-up pairs of files gave either working settings or an error naming the file. The agent's review of its own work stays with the agent, not here as first planned.

- **2026-12-28, the tools are a part of their own, and changes made at once are all kept.** Reading, writing, searching, running commands and taking pictures of a page moved into `internal/tools`; it knows nothing of the agent. Tests against the tools alone found four faults, each seen failing on the old code first. Forty changes to one file at the same moment (an agent calls tools side by side, and so do its helpers): 10 were kept, the others were gone without a word; now all are. Changing one line of a file with mixed line endings changed the endings of other lines too; now nothing but the named text changes. Writing over a file that is there but cannot be read counted as making a new one, so undo would have deleted it; now it is refused. And the test machines found that Chrome's first start on a busy computer can take longer than the 12 seconds Axon gave it: it now gets 30, one that ended is told at once with how it ended, and the script it runs is never seen half written. Also tried: a file of 58 MB, and twelve endless commands stopped together, of which nothing stays running. The lock is inside one Axon: two separate Axon programs changing the same file in the same instant can still lose one change. Users of the library lose `axon.ReadTool`, `WriteTool`, `TaskTool`, `TodoTool`, `Catalog` and `NewBackgroundShells`. The keyboard fix of the last round is confirmed: 40 of 40 rounds on a real Windows machine.

- **2026-12-28, the file tools lose their dead half, and six faults with it.** Before the tools become a part of their own, everything no program can reach was removed: a second way to read, to write, to plan and to keep a to-do list, about 800 lines and their tests. What those tests knew and the tools in use were never asked is now asked of the tools in use (`tools_contract_test.go`). That showed faults, all in the released versions too: a very long line could be cut in the middle of a letter; a file name with a comma, a bracket or a letter such as "ı" in the pattern was looked for wrongly; without `rg`, `src/**/*.ts` and `*.{ts,tsx}` found nothing and said "no matches"; a folder that doesn't exist looked like an empty one; a file too large to search was skipped without a word; and the refusal to shrink a file named tools that no longer exist. A guessing test sends the tools whatever it likes: about 150,000 tries in 40 seconds, no fault. Also: commands started at the same moment could fail on Windows ("configure process job"), and a press of the talk key was now and then heard by nobody there, because the old listener left before the new one had taken over; both are changed, and the Windows machines will tell whether that was all.

- **2026-12-28, talking to a model is a part of its own, and half an answer is no longer taken for a whole one.** Everything between the agent and a model service moved into `internal/model`: one request in, one streamed answer out. Tests written against that contract, with answers in the shapes three kinds of service send, found faults in the old code. An answer whose connection closed early was accepted as finished, so half a sentence could end the work and half a command could reach a tool; now it is an error the agent tries again. The second request, sent when the first is silent for seven seconds, was also sent (and paid for) while the first one was answering, if the service writes a space after its colons. If one of the two requests broke before its first word, its emptiness was taken as the answer although the other was fine. A service that sent an empty first piece and then hung was waited for instead of being overtaken. Requests nobody waited for any more stayed open. A long refusal could end in half a letter. What counts as the first word is now decided by the same code that reads the answer, so the two cannot disagree; a fuzz test holds them to that over any bytes. On Windows, the overlay's kind of window is now registered once and finds its overlay by window: before, a second overlay in the same program could be answered by the first, which is the likely cause of the overlay test's failures on the test machines. The keyboard listener handed Windows an address that Go may move; it now takes it anew for each call. Whether that is why a key press was missed is not known: the test now says where the key went, and the Windows machine repeats both tests forty times on each push.

- **2026-12-28, the helper programs are a part of their own, and "stop" now reaches them.** The code that starts programs such as the browser helper (MCP servers) and talks to them moved into `internal/helpers`; users of the library still write `axon.MCPServer`. Tests against a pretend helper found faults the old code has too, so released versions have them: when a helper stopped reading, neither "stop" nor closing Axon got through and everything hung; closing also hung when a helper had left a program behind; a question from a helper was taken for the answer to Axon's own question, because both count from one; a helper never heard that you had said stop, so it went on alone; and a helper that lists its tools in pages lost all but the first page. All five are closed. Fifty helpers killed in the middle of a call each say that the work may or may not be done, and come back with the next call. Only pretend helpers were used, no real browser. The Windows test machine showed one more in the daemon: a command on another computer that ran out of time came back with only an exit code, as if it had failed by itself. Now it says that its time limit stopped it.

- **2026-12-28, the daemon is a part of its own, and its tests found lost work.** The server on port 19336 and the calls to it moved from the lump into `internal/daemon` (a program that used `axon.EnvDaemon` as a library no longer finds it there). Its first contract tests failed on faults the old code had too, so released versions have them: two commands at once in one project's copy on another computer wiped out each other's files (of 40 at once, about half the results were lost); a line cut while a file was copied left half a file in place of the good one; a change of the same size within the same second was never copied; and what an interrupted command left could be read in place of the user's newer file. Now a file takes its place only when all of it has arrived, and the daemon remembers what the project gave it, so it can tell a command's work from an old copy. Both computers need the new version for the commands at once; with one old side it works as before. The first Burn run also called silent success a failure, because `grep` with nothing to print fails; that is fixed. Three tests about locked files failed there on Windows only when started from Git's bash: started from PowerShell, as CI does, the same tests hold, so Burn starts them from there. Why a program under Git's bash can read a locked file is not explained.

- **2026-12-28, the parts get a list, and the first one leaves the lump.** The
  user asked for the parts to be separated, each with its own tests, and for
  test machines to be burned. The plan stands under "The parts" above. Keeping
  records (folder, repository, database, and waiting while they are away) moved
  out of `axon` into `internal/records`. One test now holds all of them to the
  same promises, a list says which part may know which, and the readers of the
  stream, of helper messages and of database answers were fed made-up input for
  half a minute each: nothing broke.

- **2026-12-28, a thumb counts as much as words.** On the phone a thumb up is a yes and a thumb down means "change this", but Axon cared less for them than for a typed answer. A yes was lost when Axon ended (an update, a restart) while passing it on; a thumb down got no "What should change?" when the network was gone for that one second; and when the machine that did the work was off, nobody said that the yes was still waiting. Now a thumb goes the same way as words: said again by the next Axon and counted once, tried again for a minute, and answered when it has to wait. Tried with a pretend chat, not with a real phone.

- **2026-12-28, opening another chat no longer costs the one you leave.** Three ways to lose a talk. While nothing could be saved, opening another chat in the editor dropped what was said in the first; now Axon holds on to it, goes on with it when the user comes back, and saves it as soon as there is room. A new task given to `axon "…"` moves the last talk aside first; when something held that file, the new talk was written over it, and now it goes beside it. And a name the model found late for one chat landed on the next chat that was opened; now it is dropped, and the first keeps the plain name made from its first words. Tried with a file or folder standing in the way, not with a really full disk; if Axon closes before there is room, what was said since is still lost.

- **2026-12-28, a reminder and a result come back also while nothing can be written.** With a full disk a reminder that repeats rang once and then no more: Axon knew that it had rung, but could not note its next time. And a result that didn't reach the user, because the phone was off or the voice was cut, stayed marked as told, so nobody told it again. The words "be quiet" were answered with yes and then not kept. All three ignored the same error. The stream now has `Drop`, which is to `Forget` what `Keep` is to `Say`: it is so at once, and is written as soon as that works. Another part of Axon, such as the daemon beside the voice, still learns of it only once it is written. The older test of `Keep` read the words back from memory and not from the file; now it reads the file. Tried by blocking the file, not with a really full disk.

- **2026-12-28, a wish is done also when the talk can't be saved.** With a full disk Axon's own agent refused every wish with "save session", also "free some space". That was on purpose: nothing was to be built on words that aren't on disk. It was the wrong choice, because the user then can't ask for the very thing that helps. Now the work goes on, the user hears once that the talk can't be saved, and every later save writes the whole talk, the last one when Axon closes. The plan of steps had a worse fault: a step was marked done and still reported as failed, so the model would mark it again and skip the next one. Tried with a blocked folder, not with a really full disk.

- **2026-12-28, one very long message no longer cuts Axon off.** The parts of Axon and its helper programs send each other messages, one on each line, and eight readers gave up on a line that was too long: 1 MB from a model or from the daemon, 10 MB from a helper program, 16 MB from the editor. A big screenshot was then lost and the helper had to be started again, and several large pictures in one message ended the whole chat in the editor. All eight now read through the same few lines of code, which take up to 256 MB. Tried with made-up long messages, not with real pictures in a real VS Code.

- **2026-12-28, Axon no longer forgets your last sentence when the disk is full.** When what you said couldn't be written down, because the disk was full or the memory file stayed blocked for longer than two seconds, Axon dropped it, even for the talk you were in: "make it blue" was gone when you said "and bigger". Now it keeps it in mind, goes on, and writes it down as soon as that works again. The same goes for facts, moods and which results you already heard. What you are told is set, such as a timer, still says so honestly when it could not be kept. Closing Axon before the file works again still loses it. Tried by blocking the file, not with a disk that is really full.

- **2026-12-28, what you say is kept even if another program holds Axon's memory file at that moment.** A virus scan or a backup can hold a file for a moment. Axon tried once to write down what you said, the fact it learned or the timer, and if the file was held just then, it was gone, and mostly nobody told you. Now it waits up to two seconds, as it already did for talks and settings. A file that stays closed is waited for once, not each time, so Axon doesn't become slow. Tried by blocking the file, not with a real virus scanner.

- **2026-12-27, a power cut no longer takes the next thing you say with it.** Three files grow by one line at a time: what Axon was asked to remember, the journal of past talks, and the log of what the workers did. A power cut while a line was being written left half a line, the next one was stuck to its end, and neither could be read after a restart. In the journal and the log, one line over half a megabyte also hid everything after it. Now one shared piece writes and reads all three: it ends a half line before it adds a new one, waits up to two seconds for a file that another program holds, and reads lines of any length. The half line itself is still lost. Tried with files cut short by hand, not with a real power cut.

- **2026-12-27, a talk that cannot be read for a moment is not overwritten.** When another program (a virus scan, a backup) held a talk's file while Axon opened it, Axon started an empty talk in the same file, and the first save replaced everything said before. Now the old file is left alone: switching to it says that it could not be opened and stays in the talk that is open, and starting Axon with it begins a new talk in a file of its own beside it.

- **2026-12-27, a talk that ends offline still reaches the other machines.** When the database that carries talks between the user's machines was out of reach (no internet, or the lab off), a finished talk was kept in a local folder and nothing ever sent it on, so the other computer never knew of it. Now it is noted as waiting and goes out by itself: with the next thing that is sent, when a window opens, or from the background program, which looks once a minute and touches no network when nothing waits. If the talk went on elsewhere in the meantime, the newer one stays. After 30 days unsent it stays local only. Tried against a pretend database, not the real one.

- **2026-12-27, a helper that dies is started again.** When a helper program (the browser, for one) crashed in the middle of a session, every later use of it failed until Axon itself was restarted, so the rest of the wish was lost. Now the next use starts it again and tells the model that what it had open is gone. The one thing it was doing when it died is not done a second time, because it may already have happened; the model is told to check first. Tried with a small test helper that really exits, not with a real browser helper.

- **2026-12-27, one jump to the top of a long chat brings the older messages again.** The new smooth scrolling in the VS Code window (from main) told itself to ignore the next scroll after moving the chat by itself. When the chat already stood at the bottom nothing moved, so the scroll it ignored was yours: one jump to the top stayed there and the older messages never came. That mark is gone, since the last position is remembered anyway. And when the older messages are too short to scroll through, it now goes on loading instead of stopping there. Both tests failed before; tried in a test browser, not in a real VS Code.

- **2026-12-27, one broken helper no longer stops the work.** Axon gets some of its hands, the browser for one, from helper programs it starts itself (MCP servers), and each has fifteen seconds to answer. If one was slow or broken, the whole session did not start, and what you had asked for was not done, even when it had nothing to do with that helper. A slow Windows test machine showed it. Now Axon starts without the missing helper, tells you once which one it is and why, and tells the model on every turn, so it does not promise what it cannot do. The same goes for two helpers that offer a tool of the same name: that stopped the session too, and now the first one counts. A missing helper stays missing until the next session. Programs that build on Axon as a library still get the error, as documented, unless they mark the helper as optional. Tried with a helper that does not exist, not with one that is slow.

- **2026-12-27, a window that closes no longer swallows what you told it.** Say something to an open terminal or editor that is busy, and it waits for the turn to end. But it waited only in that window's memory, so closing the window, or a crash, lost it, although you had been told it arrived. It now stays on disk until its turn begins. If the window closes first, the daemon tells you which window, what you had asked, and that it is not done. Several can wait at once; before, the third was refused. A request that came before the terminal's screen was up is no longer dropped either. The whole-path test, with a real daemon and a pretend model, fails without the change. It is not started somewhere else by itself: you say it again. After a day it is dropped.

- **2026-12-27, a slip in the model settings no longer costs you your choices.** Favourite models, the provider chosen for each, the theme and the rest live in one file that is saved whole after every change. If it had one wrong comma from a hand edit, or was held by another program at that moment, Axon took it for empty, and the next change wrote over everything. It now waits for a held file, and keeps a damaged one next to the new one under the name `models.json.damaged` and says so. The test fails without the change. Those choices still have to be put back by hand from that file.

- **2026-12-27, a talk carried on at the other computer always comes back.** `main` now asks the shared store only for talks newer than the last one it saw, which is far less work. But the mark also moved past a talk that was open here and had gone on elsewhere, so the newer part never came, not even after it was closed. The mark now waits for it. It also no longer trusts this computer's own clock when the store is still empty, and looks one minute back for a big talk that was still being stored. Tested against a pretend store: both tests fail without the change. Not tried with the real store.

- The 22 newest changes on `main` (themes, the new settings screen, the terminal look) are joined with this branch, both sides kept. `main` itself was failing its checks for three reasons, all fixed here: a badly formatted file, a test that looked for the provider list on its old tab, and a real fault: in a narrow VS Code sidebar the "Simple view" switch had disappeared, so whoever had it on could not turn it off. The extension still has to be installed and looked at on the user's own computer. v2.17.185 was released from `main` and holds none of this branch's work.

- When Axon stops listening to its machines it now first finishes what it is handing over. Before, it said it had ended while words for another computer were still on their way and the note about them was still being written; a Mac on GitHub caught it, because a test's folder could not be removed. No wish was lost by this as far as I can tell: a wish has a key and counts once, however often it is handed over. Not covered: the daemon itself does not wait for this when it is told to quit.

- **Undo could delete a file of yours that Axon never made.** A project's `.gitignore` says which files stay out of a copy, such as `.env` with your keys in it. When the work took that line away, the file looked new in the second copy, and "undo" deleted it; there was no copy to bring it back from. It did so with git and without, and in released versions too. Each copy now also notes what it left out, and undo never touches a file that was left out of either copy. A new file made beside ignored ones is still taken back. The tests fail without the change. A second copy of a folder with 20,000 files takes about 20 ms longer with git, no longer without. Not covered: copies made before this change carry no such note.

- A wish typed on the phone page lost its answer when the phone was locked or the line went, and it was lost altogether if it had not got through yet. The page now gives every wish a key, keeps it until its answer is on the screen, and asks again as soon as it is back, also after a reload; Axon does the wish once and gives the same answer. If the page is not back 20 seconds after the answer is there, the answer goes to the user like any other news, so a locked phone rings. Two more faults on the same way: nobody told Axon that the page had shown an answer, so each was told again after a restart, and words sent to a result again after a cut could count twice. Tried in a browser with a line that is cut, hangs and comes back, not on a real phone. That browser also found a word declared twice, which stopped the whole page and which no test had seen; a test now reads the page's script.

- **What you point at in the chat arrives.** Picking one line of a long answer and replying "change this" reached Axon without the line. Replying to a photo, a file or a voice note reached it without that thing, unless it was a result Axon knows. And a link hidden behind a word was lost, so "do it like here" pointed nowhere. All three come along now. Tried with a pretend Telegram, not on a real phone.

- **What you forward stays with what you say about it.** Forwarding a customer's message with "fix this" reaches Axon as two messages, the words first. It began on "fix this" without knowing what, and then took the customer's words for the user's own order. Now they are one wish, and it says who wrote the forwarded part. The same goes for a long pasted text, which Telegram cuts in pieces, and for words that come with a voice note, which were dropped. The price: a typed message waits 0.4 seconds longer before Axon starts, except "stop". Tried with a pretend Telegram, not on a real phone.

- Names with a Turkish ı could not be said in capitals, or typed on a keyboard without ı. "TOPLANTI" found neither the window "Toplantı notları" nor what was once said about a toplantı, a worker named kapı could not be reached or stopped as "KAPI", and the project ışık was not seen in the title "IŞIK". Timers, yes, no and undo already read all four kinds of i as one letter; now windows, workers' names, the project in front of you and the memory of past talks do too.

- Publishing by itself waits for every test, and GitHub gives a test up after 15 minutes when it has no free Mac, three times in a row today. After a merge nothing would have reached the user's machines until somebody noticed and pressed a button. Now such a test is run again by itself, for up to about six hours; a test that really failed is never run again. Like the publishing itself, it first runs for real after the merge.

- Every recording that never got through stayed on the disk for ever, in the user's own voice, and nothing ever read it again: a retry uses memory, and a restart its own file. Now the voice removes those older than a week, when it starts and when a new one is kept. Only files Axon makes there are touched.

- Several results that came together made the phone buzz once each. Now only the first makes a sound; the others arrive silently for two minutes, each still its own message, so a reply is still about that one result. Questions, trouble, reminders and answers always sound. A sound that never reached the phone doesn't count. One small piece, `feedback.Ring`, decides it for the chat and for the closed phone page. Not tried on a real phone.

- An update could make Axon forget the whole earlier conversation: the old file was read once, and if it was in use at that moment and anything new was said, it was never looked at again. The same happened to what an older voice, still running after the daemon had updated, went on to write. Now `Stream.BringOld` takes an old file over whenever it has changed since the last time, and what was forgotten since stays forgotten. The voice settings come over the same way. Saving a setting also replaces the config file whole, so a crash or a full disk can't leave half of it, and a link to it stays a link. Tested with files here, not on a real PC during a real update.

- What Axon keeps for you is no longer lost to one bad read. When a file with kept words, waiting work, waiting answers, trust or the record of the workers could not be read for a moment (Windows does that while a virus scan or a backup has it), Axon took it for empty and later wrote over it; words the voice left for the daemon were even deleted. And one damaged file ended "do it tonight" on that computer at every start. Now all of them are read by the same few lines: it tries for two seconds, and what is really damaged is set aside, not deleted, and Axon goes on.

- One file that can't be read no longer costs the undo of everything. Before work Axon keeps a copy of the folder. If one thing in it could not be read (a database another program has open, a new git folder without a commit), there was no copy at all, and "undo that" met "I have no copy from before that". Now the rest is copied, what could not be read is never touched, and if that may have changed too the user hears it: "Undone. 3 files are as they were before. I couldn't look into shop.db, so I left that as it is now."

- An undo no longer gives up because a file is in use for a moment. On GitHub's Windows machine "undo that" failed once: another program was just reading the file, and Windows doesn't let such a file be removed. On a PC with an editor and a virus scan that is everyday. Undo and redo now try for two seconds before they say it can't be done.

- What Axon holds on to, it no longer lets go of after three hours. "Your credit has run out, I'm holding on to that, and do it once there is credit again" was not true over night: after three hours the wish was dropped and had to be said again. Now it is held until the model answers or the user says stop. The model already hears how old each wish is and leaves out what makes no sense any more; it now also hears the day and hour, so "tonight" means that night. A rule and its wording are gone.

- Work that can't start at its time keeps trying. "Tonight at three, update the shop" met a Claude that was signed out or just being updated, was thrown away, and in the morning the user read "say it again as something new". Until now only a missing folder let work wait; every other reason ended it, and a test said so on purpose. Now it stays in the list, here and when it waited for another machine, the user hears once why and that it goes on by itself, and it is tried again at the next two looks, then ever more rarely, down to once an hour. "Stop" lets it go, "start it now" tries at once. Work that comes back every day still has its next time instead, and an Axon too old for set times is still a reason to stop.

- What waits for the user is not pushed out by what merely finished. Axon kept the last 50 pieces of news. After a weekend with more results than that, the oldest were gone unheard, also a question a worker still waited on, an answer the user had asked for and a reminder. Now only finished results and what was already told count towards the 50. A question or an answer stays for three days, a reminder until its time to be told is over or it is taken back.

- A reminder that came due while nobody was there can still be taken back or put off. "Pay the rent" rang in an empty room; the user, out with the phone, said "never mind, I paid it" and Axon found no such timer, because one that is due was no longer listed, and told them anyway once they were back. Now it stays in the list, marked as due and not heard yet, until somebody hears it. Cancelled or moved on any machine, it is not told; moved while it is being said, it still rings at the new time, where the end of that sentence used to be able to delete it.

- Much that finished is told in one breath. After a meeting or a night, the voice said every result in its own sentence and opened every result's page. Now, once three or more finished things wait, it says "4 things are done in shop, docs and blog." and opens none of the pages; what each one was stays known to whoever is asked. Questions, trouble, reminders and answers to something the user wanted to know are still told one by one, in full. If the user talks over that sentence, all of it is news again. The phone still gets one message for each, because there each one is answered by replying to it.

- A reminder no longer vanishes over a weekend. "Tomorrow at nine, pay the rent" was thrown away without a word when every machine was off for more than six hours past nine, and one that rang while you were away for over three days was never said either. Now it is told when you are back, with the day it was due, up to four weeks later; one that comes back every month or year too, and one that comes back every week up to three days later. A bare timer with nothing to remember, and a reminder that comes back daily or sooner, still lapse after six hours at most.

- "Be quiet" no longer throws results away. What finished while you wanted quiet was skipped for good, so after a meeting you never heard that the shop was done, or that a worker had been waiting for your answer all along. It now waits, and comes by itself within seconds of you ending the quiet, on whichever machine or phone you end it. What you already answered meanwhile, or what is older than three days, is left out. Timers still ring at once.

- A result is no longer lost because you began to talk in the same instant. Axon starts "The shop is..." just as you press the talk key: that counted as told, so nobody ever heard how the shop went. Less than a second of it now counts as not heard, and it is told again once you are done.

- Talking again no longer costs you what you said first. "Make it blue", and two seconds later "and run the tests": if the first was still being written down, it was thrown away without a word. Now both are heard as one, and if Axon was already thinking about the first, it is told that nothing of it was done yet. A shortcut on the talk key, a cough or a dead microphone lets the first wish go on, and if it was partly done already you are told so instead of it being done twice.

- A stop for a computer that is off can be taken back. "Stop the shop. No, let it go on": the stop waited where nobody could see it, so the work was ended all the same once that computer was back. Now what waits to be ended is listed with everything else under way, and stopping that entry takes it back. It is still nobody to talk to, and "stop everything" doesn't undo it. New words for the same worker don't take a stop back either: "stop it, do this instead" must not let the old work go on. Tried with pretend computers only.

- What comes back every day lost the whole day when its folder wasn't there at its hour, even if the disk came in five minutes later. It now stays due: the user hears it once, it is done as soon as the folder is there, and the next day it is back at its own time. The same on another computer. Nothing is moved or counted any more while the folder is missing, so this took less code than losing the day did.

- Work whose time had come was dropped when its folder wasn't there yet: a disk still locked or not plugged in was enough to lose "do it tonight". It now stays, the user hears it once, and it starts within half a minute of the folder being there. The same holds for work handed to another computer that knows the project but not yet its folder. A project that isn't found and a folder that isn't there are now one kind of trouble in the code, not two.

- The Linux tests failed once because two pretend computers in a test were given the same port, so the second took the first for itself and stayed quiet. Only the test was wrong; no two machines of a test share a port now.

- Work asked for once also waits for its project. A computer that came back before its disk was in used to refuse it, and the user had to say it all again. Now they hear once that the project isn't found and that the work starts by itself once it is there; the list of what waits says so too, and it can be stopped like any other. A project that never comes back keeps the work waiting until the user stops it.

- "Every morning" also survives a project that can't be found that day, on a disk that isn't plugged in, say. The routine stays on the computer that heard it, the user is told once and hears when it is tried again, and it goes over as soon as the project is there. A project that is gone for good is told about at each of its hours until the user stops the routine.

- What is said last is now always the newest in the shared memory. Windows' clock stands still for moments; when the same thing was written twice in one of them, the second got a time slightly ahead, and what came next looked older than it. That is why something just forgotten could still be brought up, and why the first repair of it (counting equal times) was not enough: Windows failed the same test again.

- One bad morning no longer ends "every morning". When a computer was off at the set time and, back on, couldn't start the missed run (a worker that is signed out, say), the whole routine was thrown away and the user had to say it again. Now only that one run is missed: the user hears why and when it is tried again, and it comes back at its own hour. Not covered: when its Axon is too old for set times, the routine still ends, and the user is told.

- "Tell the cart fixer to make it green too" works after the cart fixer is gone. A result now remembers the name of whoever made it, so the words reach the work they are about, and whoever takes over is told what is there and goes by the same name; also when that computer was off as the user said it. Before, only the project's name found it, and a worker's own name got "nobody is called that" or, on a computer that was off, was lost when it came back. Results made before this version don't know the name. Also fixed: on Windows, whose clock ticks more slowly, something forgotten at the very moment a summary was written could still be brought up.

- A timer is now found by its name in Turkish capitals too: "ÇAYI" is "çayı", "IŞIK" is "ışık". Timers compared names their own way; reading what was typed on any keyboard now lives in one small piece (`internal/letters`) that timers, answers, projects and the phone share.

- What the user asked to forget no longer comes up another way. "Do you remember" leaves the forgotten line out of what it finds and says what must not be brought up, and until the running summary is written anew, Axon is told the same about that. This holds for good (not only 30 days), for what was filed under a name too, and ends when the user tells it again; something that is only done, like an exam, may still be spoken of. Known limits: an older summary may word it its own way, so there Axon depends on the model keeping to what it is told; the old lines stay in the journal file on the disk.

- "Forget that" now works for what Axon only picked up while you talked. Until now it could forget what it had filed under a name, but the lines of its core memory had none, so asking to forget one failed and it stayed in view of every later talk. Now the line itself is the name, it goes on all machines, and for 30 days the summary of older talk is told to leave it out, so that what was said before does not bring it back. Known limit: the running summary may still mention it until the next one is written, and the long-term journal that "do you remember" searches is not rewritten.

- "Undo it anyway" was refused while the agent was busy or its computer was off, although a plain "undo it" waited. Now it waits too, and so does "bring it back anyway". "Anyway" covers only what was changed by the time it was said: if one of those files was changed after that, nothing is touched and Axon asks again. This goes by the files' times, so it needs the clocks of two computers to agree, and a file put there with an old time counts as old; "bring it back" still returns what an undo took.

- Turkish words in capitals were lost. The capital of "ı" is "I", which everything here read as "i", so "HAYIR" was no no, "GERİ ALIR MISIN" undid nothing, "ÇALIŞMIYOR" was not a complaint, and a project called "ışık" was not found as "IŞIK". Now one function, `control.Lower`, turns what the user typed into small letters with one single i, and yes, no, stop, undo, "it's broken" and names all go through it. The phone's own copy of that rule is gone. The test types the same words in capitals and fails without this. Timer names do not use it yet.

- "Undo that" while the agent was busy with something else was refused: "say stop first, then undo it". The wish was lost, or it cost the other work. Now it waits, on this computer or another one and through a restart, and is done the moment the agent is free: "The other work is done. About ...: Undone." It holds up nothing else said to that computer. "Bring it back" before that means it is left alone, and new words about the result call the undo off, and say so. If the other work changed the same files, the user is told and asked before anything is lost. "Undo it anyway" while the agent is busy is still refused. An agent now says when it has nothing left to do, because "the turn is done" came too early to act on. Tried with pretend agents only.

- After a restart, a result on a computer that is off was unknown: "undo both" could take back an older one instead, and words about that result found nothing. The one memory only held that a result was told, not which. It now holds the result's name, place and copies along with that, for 30 days and on all of the user's machines, so words about it find it and wait for its computer. Results told by an older Axon stay unknown there. Tried with pretend machines only.

- "Undo both" went as ordinary words to the one worker that finished last, so the other result silently stayed. Now "undo both", "undo the last two" (up to nine) and "bring them both back" take back or bring back exactly the last results the user heard of, on whichever machines, newest first, and the answer names each one. A result that can't be undone, because the user changed those files since, stays and is named too, and "undo it anyway" is then about that one. "Undo them" asks how many. Saying it twice takes nothing more back. Tried with pretend workers only.

- "Undo that" while a changed result was still being built or checked by a second worker answered "say stop first". Now it stops both workers and takes back everything since you asked for the change, along with the result itself. If you asked for something else in the meantime, or the check has just come out, nothing is taken back and Axon says so. After a restart in the middle it still asks for "stop" first. Tried with pretend workers only.

- "Undo" said just as the next result arrived got "I stopped, and took back what I had begun", though nothing was
  stopped or taken back. GitHub's slower machine showed it. An agent that is done and only packing up is now let
  finish, and the answer says what is true: nothing is changed yet, as this would lose the newer result.

- "Make it darker", then "undo that" while the agent was at it: the user had to say "stop" and then "undo" again. Now
  Axon stops, takes back what was begun, and takes back the result, in one go. "Bring it back" gives the result as it
  was before "darker". If the agent is at something else, that is left alone and Axon says so. "Can you undo that,
  please?", "revert that" and "geri alır mısın" are now undone exactly too, not handed to the agent.

- "Undo that" for a computer that is off was refused, so the user had to remember to say it again. Now it waits like
  any other words, and Axon says how it went once the computer is back. Nothing that was changed since is lost: then
  Axon asks first. "Undo it anyway" still doesn't wait.

- There was no way back from "undo that". "Put it back" was answered with "that is undone already", and "bring it
  back" had an agent do the work again and maybe differently, while Axon had the exact copy. Now "bring it back"
  brings it back just as it was, also what was changed by hand before an "undo it anyway".

- "Remind me of the rent every month" could not be kept: only an hour, a day, a weekday or a week came back.
  Now minutes, months and years do too, and several of them (every 20 minutes, every two weeks); the 31st is
  the last day of a shorter month and the 31st again after it. And daily work for a computer that was off at its
  hour moved for good to the hour it was switched on: now it is done once when the computer is back, and then
  at its own hour again.

- Merging is shipping. A release needed the one computer with the script on it, so while it was off nothing
  reached the user's machines, however finished it was. Now whatever lands on `main` and passes CI ships by
  itself as the next patch, and every Axon that is on takes it: one tap on a phone is enough. A commit that is
  already released, lacks something the last release has, or changed only words ships nothing. The version
  choice is tested; the first real run comes with the first merge.

- A running voice takes a new version by itself. The daemon put new releases in place, but the voice kept
  running the old one until the computer restarted, so what was fixed stayed broken for whoever talks to
  Axon. Now it looks at its own program file twice a minute; when another one stands there, starts, and
  nobody has needed the voice for five minutes, it makes room and the new one takes over. A word being
  said, an answer being spoken and "again" are never cut off, and a program that does not start is left
  alone. Seen on Linux with two real builds and a pretend microphone; not yet on a real Windows PC or Mac.

- A worker whose model was overloaded for longer than the few minutes it tries by itself left the work dead, and the user read "API Error: 529" and had to come back and say it again. Nothing was wrong with the work, and nothing was theirs to do. If Axon chose the worker, another one took over already; if the user chose it, or nobody else is there, they are now told once that its model isn't answering, and the work goes on by itself once it does, also after a restart. It is the wait for a sign-in, used for one more thing. The words that workers say it with are a list, so words not on it still end the work.

- Axon's own agent ran out of credit, or its key was refused, in the middle of its work: the user read "API error 402" and the work was dead. Now they are told what to do, and the work goes on once they did it, like work whose Claude or Codex was signed out. An agent keeps the key it was opened with, so it is opened again, with the same conversation, before it goes on. Tried with a real daemon and a pretend model site only.

- When the user blocked the phone chat, or its key was taken back, results waited for it and nobody said so: Axon just seemed silent. It is now told once wherever else the user can be reached, by voice or on the phone page, with what to do about it. The chat itself never gets that line, because it would arrive when it is no longer true. Still open: with no other way to reach the user, they only learn it when they look.

- When Claude or Codex was signed out, Axon said how to sign in, and that was all: whoever signed in had to remember what had stopped and ask for it again. Signing in is now all there is to do. The work waits as it does for a limit, and goes on once the worker answers again. That is asked for with one word at first after ten seconds, later every two minutes, because a sign-in that ran out still looks like one from outside; asking a signed-out worker costs nothing. It holds for checked work, for a checker that is signed out and over a restart. Still open: this was tried with stand-ins, not with a real account.

- When OpenRouter no longer accepted Axon's key, there was no way out: the wish was forgotten, `axon setup` saw that there was a key and did not ask for a new one, and a new one put there by hand only counted after a restart. Now the wish is held, Axon says to run `axon setup`, that signs in again when the key is dead (and not when merely the network is), and the running Axon does the wish with the new key. The key is read where a request leaves, no longer handed through a dozen functions.

- When the OpenRouter credit ran out, Axon said so and forgot the wish, and those it was already holding too: after paying, everything had to be said again. Now it holds on to them as it does when the network is away, says why, and does them once there is credit. After three hours without any it says what it never got to, and why.

- On a Mac test machine, stopping work that was busy starting programs left one of them running. The likely reason, not proven: a program only just being started can miss the one signal it gets. Now everything it started is told to end again and again until nobody is left, for up to a second.

- Correcting a message in the chat did nothing: Axon never heard of it and went on with the typo. Now the corrected words reach it as a correction, or go to the agent whose result they were about. An edit that changed no words is left alone.

- The Mac and Windows tests found a hole in the fix below: if the network came back while Axon was trying to say "could you send it again?", that was said, though the file could be had by then. Now the question gets one try, right after a failed fetch; if it can't be said, the file is fetched again. A Windows test of the voice looked before the talk had begun; it waits for it now.

- A file the user asked for on the phone was sent with a single try, so a short network drop meant asking again. Now it is tried for a minute, like everything else. And "that didn't work" was dropped when the network stayed away longer than that: an answer was kept until told, a failure was not. Now both are.

- A picture, file or voice note sent from the phone was fetched only once. If the network dropped at that moment, Axon asked for it again; if it stayed away for over a minute, even that question was lost and the wish was gone without a word. Now Axon keeps trying until the network is back, and asks again only when the network works and the file itself can't be had. The Mac, Windows and Linux tests are all green for the version before this one.

- A long answer on the phone was cut off with "…", and one with many emoji never came: Telegram counts an emoji double, refused the message as too long, and a refused message counted as told. Now what doesn't fit goes on in the next message, cut after a line or a word, also under a picture. If the network drops between two parts, only the missing part is said again.

- A busy computer was taken for one that is off when a project was looked for: it got a second and a half to list its projects. "Fix the shop" then didn't start; it was put aside until that computer "came back", up to half a minute later, or refused as unknown. Now a project nobody has named yet gets four seconds of looking, and one that is found is started without waiting for the silent ones. What is on this machine starts at once, where it used to wait for every other machine first. (Tried and thrown away: handing waiting work over again while connected. The daemon does that every 30 seconds already.)

- Two tests were red on the Mac, both the tests' own fault. One let a pretend computer really install a search program with Homebrew, which wrote into a folder that was being cleaned up; pretend computers no longer install anything. The other blamed a slow page for the time a busy Mac took to open Chrome; it now judges the page's own time.

- One busy computer no longer hides the others from an agent that starts. At its start an agent is told where things run, and has 0.6 seconds to find out. It waited for every computer to answer before going on, so a single busy one used all of it and the agent was told of no other computer at all. Now the first answer is enough to go on, and when somebody was too slow the agent is told so, and to look again before it says a computer is off.

- A blocked chat no longer swallows results. When the user had blocked Axon's chat on the phone, every result sent there was refused and still counted as told, so no computer said it either. Now a refusal that means "this chat is shut" is told apart from one that means "not these words": the result is news again, the computer can tell it, and the phone claims nothing more until the user opens the chat again, which sends what is still untold. Tried with a pretend chat, not with a real blocked one.

- An agent that starts while Axon restarts no longer loses the other computers. The daemon starts again after every update and with the computer, and an agent that began in those seconds found nobody and never looked again. On a computer that has had a daemon it now keeps the tools for the others anyway, and finds them when it needs them. A computer that never had one still offers nothing.

- A computer that is only busy no longer counts as off. The daemon gave each of the user's computers 1.5 seconds for everything, so one in the middle of a build was missing from "what is going on", and "stop everything" passed it by. Now it has 1.5 seconds to take the connection, which tells a computer that is off, and 4 seconds to answer. Naming a computer waits long enough for that too, 6 seconds instead of 3.

- An agent that starts on a busy computer still knows the others. It gave them 0.4 seconds to answer when it started, and one that was only busy was then unknown to that agent for as long as it lived: "run it on the lab" failed. It turned up as one red test on a loaded Windows machine. Now 0.4 seconds is only for somebody to be there at all; whoever is there gets four seconds. And the question after a restart names what was said after the work, because a no drops that too. The same run was red on a slow Mac, where a plain page took four seconds to photograph: the test now measures the trouble a page makes against a plain page on the same machine, not against a clock.

- What the night finished is told in the morning. Anything older than six hours was dropped without a word, by the voice and after a restart, so work that ended at one was gone at nine for somebody without a phone connected. So was a reminder they had not been there for. A result that came while nothing was listening was lost as well. Now a result stays news for three days, from Friday evening to Monday morning, a reminder says when it was due, and whoever listens first hears what came before them. Three or more are told in one sentence (see above).

- A muted computer no longer swallows a result. The voice spoke into a muted speaker, or one turned down to nothing, and counted it as told, so the phone stayed quiet too. Now a speaker nobody can hear is the same as no speaker: the phone gets the result after its usual short wait, and without a phone it is said once the sound is back. A result whose page opens on the screen still counts as shown. Tried with a pretend speaker; reading the real volume on Windows, Mac and Linux is the code the volume tool already used. Still open: sound going to headphones that lie on the table.

- A result spoken at the computer now counts as told once it was heard, not once the voice decided to say it. Before, a voice that ended halfway through the sentence, or that you talked over before its first sound, took the result with it: no phone, no other computer ever told it. Now the voice holds the news while it speaks and then says whether it arrived, as the phone already did. Heard to the end, stopped, paused or answered counts as heard; anything else is news again for whoever can reach you next. A voice that crashed says nothing, so the daemon takes the news back after two minutes. Tried with a pretend speaker. The editor plugin does the same: news that could not be shown, or that came as they left the editor, is free again. Still open: the voice and the daemon losing power together mid sentence.

- What you say at the computer now outlives the voice that heard it, like what you say on the phone. The voice always wrote each recording to disk, "so it is never lost", but nothing ever read it back, and a turn that failed left its files lying there. Now what is being answered is one small file that goes away when the voice is quiet again; what an ended voice leaves there goes to the daemon, which answers it wherever you are, and if something was already being done it says so instead of doing it twice. The old recorder of 180 lines is gone. The test also found that "stop" was ignored while Axon was still listening to the recording or thinking; stop now stops. Repeating the tests also showed that a daemon that had only just started could take a brand new answer for a left over one and tell it twice; it now looks at what was left before it listens. Tried with a pretend microphone and model, not on a real computer. Words handed over twice, because the power went before the file did or the daemon's answer got lost, are done once. What you were still saying when the voice was ended is kept too, marked as cut off, so that Axon asks how it goes on and does not act on half a wish. Still open: a voice that crashes while you talk loses that one sentence.

- **A wish outlives the Axon that heard it.** The phone marked a message as handled and then thought about it for up to two minutes with the words only in memory: if Axon ended in that time, even for its own update, the wish was gone and nobody said so. Now the words are written down before the thinking starts, and a voice note counts as handled only once it has been heard. If nothing had been done yet, the next Axon goes on by itself and the answer comes. If something had been started, it is not done a second time: the user hears what was cut off, and whatever they said after it is still answered. Also found: an answer that was ready just as Axon ended was thrown away and worked out again; it is kept now. An answer is kept until the phone took it, so a power cut or an hour without network only makes it late. Words about a result carry a key and count as handled only after they were passed on: said again by the next Axon, the worker still hears them once. That late answer broke something else, which the whole-path test caught: coming in after “Shall I go on?”, it made a plain yes mean nothing. A yes now goes to the last question Axon asked, also when news came in after it. Still open: power lost in the instant between marking a new wish and writing it down, and in the instant between sending an answer and noting that it was sent, which makes it come twice. Tried with a pretend phone and a scripted model only.

- A computer whose speaker was missing still took a result as told: it claimed it, failed to say it, and the phone stayed silent. Now it looks for a speaker before it takes the news. Without one the news stays free for the phone, and the computer looks again every 20 seconds, so it is said there if a headset comes back first. A result with a page is still taken, because the page opens on the screen. A muted speaker counts as none (see above). Not covered: a speaker that dies in the middle of the sentence. Tried with a pretend speaker only.

- A result counted as told from the moment Axon began to tell it. When the phone could not be reached for ten minutes, had dropped the connection for good, or Axon was started anew while it tried, the user never heard of it anywhere: the work was done and nobody said so. Now it counts as told when the phone took it. Otherwise it is news again, for the phone's next try, the computer they sit down at, or Axon after its restart. The price is that power lost in the instant between sending and the phone's answer makes a timer ring twice; before, it could have never rung.

- "Make it darker", said about a result just as Axon was started anew, came back as a failure although the worker had it, and saying it again would have done it twice. Words about a result now carry a key like new work does, so Axon says them again by itself and they count once. That also replaced the guess by which a computer that came back was asked whether it had heard them. And what "it" means was only known to the running program: after a restart, or on the next computer, "make it darker" had to be asked back. It is now in the one shared memory, so what you heard on one computer is what "it" means on the other.

- "Make it blue", said to a worker on a computer that is off, came back as "nobody works there any more" when that worker had ended by the time the computer was on again. Now their last result there says which folder was meant, and somebody new goes on in it, told what was made before. With results from two folders nobody can tell which, so nothing is touched and the user hears it. Also tried with the real program: a busy worker, "and after that a cart", the power cut at once, one "yes", and the result has the cart. Without the saved queue that test fails.

- "And after that, also add a cart", said to a worker who was busy, was answered with "queued" and kept only in memory: an update or a power cut forgot it without a word. What a worker was told and has not begun is now saved with it. After a restart it simply begins; if the work before it was cut off, one "yes" goes on with that and with everything said after it. And when this computer's own daemon ends in the very moment it hears the user, the words are said to it again and count once.

- **Words to a worker on a computer that is off wait for it.** "Tell the cart fixer on the lab to make it green" was answered with "no agent is there" while the lab slept, and the words were gone. Now they wait and that same worker hears them when the lab is back; if it is gone and the words were about a project, they become new work there; if nobody can take them, the user hears that. Saying "stop" afterwards means the worker, not only the waiting words. If the lab goes off in the very moment it is told, the words are kept too and heard once: each message now has its own key. A worker nobody can see is no longer said not to exist: the answer names the computer that is off. Tried with pretend computers only.

- Antigravity now knows where it works and what was said before. Each message to it opens a new conversation, so "make it green too" reached a worker that had never heard of the button, and it was never told its folder. Both now go along with every message (the last 8000 letters of the talk). Not covered: after Axon starts again the earlier talk is gone for such a worker, and all of this is tried only with a pretend Antigravity.

- Work never starts in a folder nobody named. When this computer took longer than 1.5 seconds to list its projects (just after it started, say), or when a project's folder was gone, the worker silently started in the base folder instead, and could have changed things there. Now Axon waits for its own computer's list, and a folder that is not there is said to the user; "~/code/shop" is understood as well; it also no longer counts as a failure of the worker.

- "Use the better model for that" also holds for work that hasn't started. Until now it failed when the work still waited for its time or for a computer that is off, because only a running agent could be told. The wish is now written on the waiting work, and it starts that way. Not covered: an agent already at work on a computer that is off now.

- One at a time writes in the memory. The voice, the background part and the phone command share one file, and whoever tidied it up tried to pick up afterwards what others had said meanwhile. On Windows, now and then, words were still lost that way: the test caught it in two runs. That guessing is gone. A lock beside the file (`stream.lock`) lets one process have it at a time, and the system takes it back from one that dies.

- A wish said while Axon starts again isn't refused. The background part ends and comes back by itself, after every update for one, and whatever was said to the voice in that second or two failed with "connection refused". Now the voice waits up to eight seconds for it to come back. Nothing has been sent at that point, so nothing is done twice; one that stays away is waited for once, not on every sentence.

- "At nine" is nine. Until now the model that listens had to count how many seconds away nine is, from a clock it knows only to the minute; models count badly, and a wish that is an hour off is a lost wish. Now it passes on the time as it was said, and Axon counts: the next nine o'clock, the next working day for "every weekday", and a time that is over is refused instead of guessed.

- What waits for its time can be moved: "make the pasta timer twenty minutes", "do tonight's work at nine", "do it now after all". What comes back every day and is wanted now starts now and still comes back at its own time. Two that fit are asked about, never guessed. Waiting work also starts at its time now, not up to half a minute later; only a computer that slept can take half a minute to notice. Known limit: a timer can't be moved to "now", it can only be stopped.

- On Windows Axon would have become slow for good: once its memory file passed 256 KB, every single thing it wanted to remember waited two seconds, because the file was still open for reading while it was to be replaced, which Windows refuses. GitHub's Windows test found it. The old file now gets a second name instead, so it can be replaced at once and the last words said to it are still read. Also new: a test in which the background part starts waiting work by itself, at its time. It showed that the user was told that work couldn't start, but not why, and was asked to say it again even when it comes back every day. Now they hear the reason and when it is tried again.

- "Every morning" works, for reminders and for work: every hour, day, weekday or week, at the same time on the wall when the clocks change, once after a long sleep and not once for each day missed, until the user stops it. Found on the way: work set for tonight was taken for whoever works on that project, so "make the button green" said now would have been added to tonight's work and waited. Now what is wanted now starts now, and "stop the shop" ends who works there first, the set work only when nobody does. Known limits: no "every first of the month"; an older Axon in the background refuses it and says so; if the last run is still busy, the next one waits its turn.

- "Do it tonight" is a wish too. Only a reminder could wait for a time; work could not, so it started at once or became a note to the user. Now work can be given a time. It waits on the computer that will do it, survives a restart, can be added to and stopped like any work, and starts when that computer wakes if it slept through the time. If the computer is off when it is said, it is handed over when it is back. An older Axon that knows no set times starts nothing; the user hears why. Also: "stop" for a computer that is off now ends the work that was still waiting for it. Known limits: it starts up to half a minute late, one time only (no "every morning"), and a sleeping computer isn't woken for it.

- "Stop" holds for a computer that sleeps. Until now it was refused and forgotten, so a laptop that was closed went on with the work when it was opened. Now the wish waits like work does, and ends what ran when it was said: one project, one agent, a whole computer, or everything; also "hold on" (interrupt). Work started after it is left alone, and what the user asks for after "stop" still starts. The user is told that nothing has ended yet. Known limits: a stop that waits can't be taken back, and isn't in the list of what is under way; an agent that already ran and got new words after the stop, on that computer itself, is stopped too.

- A word could vanish from the shared memory. GitHub's Linux run caught it once: with several programs writing at the same time, the last words of two of them were gone. The memory file is written anew when it is mostly old words, and a program noticed that by the file's number on disk; but the disk hands a number out again after two rewrites, so a new file looked like the old one and nobody put the missing words back. Now each file written anew starts with a random mark, and a word written to a file that was replaced in that same moment is written again at once, so a program that says one word and ends loses nothing either. The old code fails the new test every time. One gap is left: two programs writing the file anew in the same instant, while a third says one word and ends.

- "On it" now means that it is being done. A model says it as easily as it does it, and the user, hearing no difference, waits for something nobody is doing. The old guard knew a few English sentences about workers, and when it caught one it asked the user to say their wish again. Now words that promise something are held against what was really done in that turn: if nothing was done, or only looked up, or it failed, the model is told to do it now, and the user hears the rest as one answer. If it still does nothing, the user hears that nothing was started. When it spoke of work done earlier it says so to Axon, and the user hears nothing more; that costs one extra call to the model, only for such sentences. Known limits: the sentences it knows are English and Turkish, and it was tried with a scripted model, not a real one.

- A message for an open terminal got lost when the user had closed it in the meantime, or when its computer had gone off: "nobody got the message", and the user had to say it again. Those words are now work in the folder that terminal was in, and they wait if the computer is off; so does a message for a project there. Whether the terminal is still open is asked before anything is sent, because afterwards nobody can tell words that got lost from words that got in, and doing it twice is worse. Known limit: only for terminals listed since the voice part started.

- "Make it green *too*" after whoever made it is gone started somebody who had never heard of it. If that worker left a result, the words now go to the result, as an answer to it does: the new worker is told what was made and goes on from there. Two more wishes that ended in a question or an error: when several agents had worked in one project, "which one?" was asked although only one was at work, or all were finished (now the one at work, else the last one; two at work, two folders or two computers are still a question), and "office pc" was not the computer called office-pc. Known limit: a computer that is off cannot be asked what was made there, so there it waits as new work.

- Said out loud it is "my shop", written it is "my-shop". Starting work already knew these are the same, but adding, stopping, finding a result and the record of who does well in a project did not: "make the button green in my shop" could miss the agent at work there, and since the entry below even start a second one beside it. One rule now says whether something is about the project you named, and it reads a folder of a Windows computer on a Linux one too.

- The same wish about a project on a computer that is off was still an error; it now waits and starts when that computer is back, like any other work. Also: the Windows test of taking over an older Axon's phone connection failed once. The code was right and the test wrong (it made its "old" file after the disconnect, and passed only where file times are coarse); the file now has a truly old date, and a newer connection is checked to count. And the Mac tests did not run for these versions because GitHub had no Mac free, not because of newer saves.

- "And make the shop's button green too", said after the shop's worker was gone, was answered with an error. The wish is about the shop, not about who worked there, so it now becomes new work in that project, on the computer that has it. A name that is no project still gets a plain "nobody is called that", and an unclear one still changes nothing.

- "What is open in the shop terminal?" was answered only from the computer that happened to hear it: from the phone that could be the wrong one, and it said there was no such project. Now the open terminals and projects of all your computers are one list, and a look or a message goes to the computer where the thing is. It uses the way to other computers that sound and screen already had. Not proven: between two real computers.

- Ask any Axon "which of my computers are on, and what does each do?" and it answers: which one you are talking to, who works where, which one answers your phone, which is nearly always on and so stands in for the others. Nobody gives a computer its role: it is read from what it does, so it changes by itself when another takes over. Not proven: with a real model, and between two real computers.

- The user's own machines now share one thing instead of seven. What was already told, the phones to call and the connected chat joined the same memory as the settings, timers, facts and talks, so a new piece only has to say what it knows and every machine has it. Each of these had its own file format, its own rule for who is right and its own merging, all of it gone. What stays outside is what belongs to one computer: its own calling key, words that wait for a line, and how steady it is. Two machines that were apart each keep their own mark of the last chat message handled and the higher one counts, so a message is not done twice because the slower machine spoke last. A chat connected with a released version is taken over by itself, and its old file, which holds a key, is removed.

- One memory, next boxes: what Axon knows about you, and what you talked about, were two more files, each with its own way of being shared and settled between machines. Both are signals on the one stream now, and what an older Axon had in those files is brought along at the first start. 300 lines less, and what is left has one rule: the newest word holds.

- One memory, first two boxes. Settings and timers each had their own file and their own way of getting to the other machines; "be quiet" once held on one computer only because nobody had built that way for settings. Now there is one stream (`internal/stream`): every word is kept with its time, the newest wins, and it reaches every machine by one road. A part that wants something known everywhere says it there and does nothing else. The old timer file and both copying codes are gone; the released settings file is read in once. Next: the facts, the phone, what was told, the talk.
- Every Axon starts the same and becomes what it is by what it has: the one with the microphone is the voice, and what only one may do for all (ringing a timer whose machine is off, calling the phone) now goes to the machine that has been awake most in the last week, not to the first name in the alphabet.

- "Be quiet" held only for the voice of the one computer that heard it: the others went on talking and the phone went on ringing. It is now said once and holds on all their machines and the phone; what they asked to be told, like a timer, still comes. One place decides it for everything that tells news (`Router.Quiet`), so a new way of telling cannot forget it.

- "Pause the music" or "what is on my screen" acted on whichever computer answered, so from the phone it could be the wrong one, and no computer could do anything at another. The sound, screen, windows, browser and files are now those of the computer the user is at, was at last, or names (`cmd/axon/reach.go`). If that one is off, nothing is done elsewhere instead, and they are told. Only the user's own machines may ask. Tried with stand-ins, not between two real computers.

- "Stop everything" stopped the computer that heard it and then listed who was still working elsewhere. The user has one Axon, so it now stops the workers on every computer, at once, and names only the computers it could not reach. "Stop everything on the lab" still means the lab.

- Breaking off a worker in the middle of checked work counted as "finished": the checker went on to judge half a job. Now breaking off either of the two ends the checked work, nothing half done is told as an outcome, and the builder is still there for whatever is said next.

- `axon update` asked the AI a question before it let a new version in. So somebody without a key, over their limit or offline could not update, and paid for it otherwise. The updates that go in by themselves never did this, so they and this one now check the same: the right file, and that it starts.

- Three other parts kept a list of the workers there are, so a new one would have needed four changes, and "Claude Code" with a space was nobody. Now a worker brings the names it goes by, everything else asks, and a name nobody goes by is answered with who is here. What a job was given to "Claude Code" also counts for Claude's record, which it did not. The list of a user's sessions no longer peeks into another program's folder.

- A question about a project somebody works in waited like work does. Whoever asks something now gets the answer at once: the question carries that it only asks, the agent is left without the tools that change anything (its own ones, and Codex's and Claude Code's by their flags, the user's added servers too), and so it needs no turn. A question to an agent at work goes to somebody else and leaves that work alone. One that can't make the promise (Antigravity) still waits. One question cut off by a restart is asked again, not reported.

- Codex 0.179 refuses `--full-auto`, so every job for it died at the start, and the fake in the tests still accepted it. Found by running the real program against a made-up model. It gets the same limit by its setting now, and the fake refuses what the real one refuses.

- Two wishes for one project used to start two workers that wrote over each other's files, and an undo or a check of one saw the other's changes. A folder now takes one job at a time, in the order they were said: the next one waits, says for whom, and starts by itself. Checked work keeps the folder until it is right. Other projects don't wait, and what waits can still be changed or called off. One rule in the one place every worker passes, not in each caller. Not covered: an agent the user runs by hand in a terminal.


- **A side door past the workers is gone.** Telling a project something started
  Claude or Codex by name for at most 45 seconds, or left a note nobody read,
  and nothing of it was kept, checked, undone or told. It is now work like any
  other, for whichever worker is best, on whichever machine has the project.

- Closing the lid in the middle of checked work could fail that work: the time asleep counted as time the other machine was silent, and the network is not back yet when a computer wakes. Silence is now counted by tries, so a sleep of any length is no reason to give up. Not tried with a real laptop. A voice test that failed once on Windows was looking for a moment of 20 ms on a busy machine; it now holds that moment open.

- **On the phone, the outcome could come before "On it."** A worker that failed at once was faster than the answer to the wish itself, so the news made no sense yet. News now waits for the answer being given in that chat, ten seconds at most. The voice already did this. Found by a test that failed one time in nine on a busy machine: 2 of 18 runs before, 0 of 30 after.
- "Have it checked" without a name always gave the check to the same worker, even the one that built it, and when that checker could not go on the user was asked who else should. Now somebody other than the maker checks, chosen from the record, and another takes over without a word. A checker the user named is still theirs: they are asked. While testing this, one test reached the real Claude on the machine, because tests could find real agents: two runs, ten short replies. The command's tests now take real agents off the path first, and one test fails if any is still in reach.

- When a worker reached its limit and nobody else could or should take over, the work lay there until the user came back and said yes. Workers mostly say when their limit ends, so Axon now reads that, tells the user once ("Claude reached its limit. It goes on by itself at 15:00.") and goes on at that time, through the check where there is one, also after a restart or a sleep. A yes hands it over before that, a no or a stop ends the wait. A limit of seconds is waited out without a word. The wording was taken from what the workers are known to print; no real limit has ended yet.

- A result could go missing: whether a piece of work already had its result was read off the clock, and a clock can be set back or, on Windows, stand still for some milliseconds. The result before then passed for this one. Results are now counted as they come.
- An editor or terminal that closed did not wait for its voice inbox to clean up, so voice could go on seeing it as open. Closing now waits for that.
- **A lost internet connection blamed the workers.** A worker that failed because the computer was offline was marked down, the next one got the work and failed too, and it ended in "Shall I try again?". Now, when a worker fails and the connection it had is gone, the work waits and the same worker goes on by itself once it is back; it can still be stopped or changed meanwhile. A connection that was never seen counts as an ordinary failure, so a blocked check cannot make work wait for ever. Tested with a real daemon and a fake worker; not with a real cable.

- **A worker at its limit was a dead end when the user had chosen it.** They read "It stopped: You have hit your usage limit" and there was nothing to say yes to. Now it asks "Shall Axon carry on instead?" (or check instead), and a plain yes hands the same work over, still checked, without the AI. Never without that yes. With nobody else there it asks whether to try again. A failure is now an ordinary result like any other, so the second way of telling it is gone. Two whole-path tests cover it: a worker Axon picked is replaced without a word, one the user picked after one question.

- **The same wish with the power cut in the middle.** It was noticed ("I was cut off… Shall I go on?"), but the plain "yes" that followed went to the model to be understood: slower, not certain, and stuck when the model is away. A plain yes right after Axon's own question now goes straight to the work it was about, by voice and by phone, in one place. If anything else was said in between, or the yes has more in it, it is thought about as before.

- **One wish, all the way, with the real program and a scripted model.** Said on the phone, built, changed halfway, sent back once by the checker, told once. Two faults no smaller test had shown. Speaking just as a step ended made that step count as a result: the user heard "ready, I couldn't check it" and later heard it again, done. And the result itself said only "shop is done and checked", without what was done. It now says what was done, and that it's checked.

- **One keeper for what got no answer.** Voice kept unanswered words in its own memory, the phone kept them on disk in the daemon. So a restart lost what was said aloud, and a late answer was spoken at that computer even with nobody there. Voice now hands them to the daemon: they survive a restart, the answer goes wherever the user is, and what is said next by voice brings them along. The second keeper in voice is gone. Still open: if voice is killed in the seconds between taking them back and answering, they are lost; with no daemon running or no key there, voice only keeps the recording for a retry by hand.

- "And larger", said while "make it blue" was still being done and checked, was dropped without a word. Worse, a change spoken straight to a worker went around the check: said while the checker was looking, it ended in "done and checked" over something nobody had checked. Now whatever is said to a worker whose work is checked becomes part of that work: the builder gets it at once, the check starts over for all of it, and a restart keeps it. Found through a Windows test that failed now and then: an answer is out a few milliseconds before the work is marked as ended. Results of checked work now say what was done and what the checker said, not "Builder (axon) + Verifier (axon) completed cycle".
- Say it once, even when Axon cannot think: with the model out of reach, the phone answered "try again in a minute" and forgot the wish. Now the words (or the voice note, unheard) are kept on disk, tried again with growing pauses, and answered as news. What is said meanwhile goes along as one request, so "no, green" still wins; "stop" drops it; after three hours Axon says it never got to it. A bad key, empty credit, or a turn cut off after a tool ran is told at once and never repeated. Speech at the computer does the same inside the voice process, in memory only. (Since then the daemon keeps what was said aloud too, and answers wherever the user is; see above.)
- **A computer that loses power is noticed in half a minute.** It says no goodbye, so Axon kept listening to a dead line. With the line really cut, the old way had not noticed after 50 seconds and the new one did after 30, and no program wakes up for it. A listener also gives up on a machine that takes the call and never answers.
- **Work for a computer that is off waits for it.** "Fix the shop", with the shop's computer off, started nothing and only guessed at where the shop is. Axon now remembers which projects are on which machine, keeps the work in the same list as agents and timers (add to it, stop it), and starts it once when that computer is back. If it can't start there, that is said. Tried with two real daemons and a stand-in phone and model.
- **Said once, also to a computer that is off.** A remark about a result whose computer was away was refused and lost, and could even land on a result of this computer, because every computer numbers its results from one. Now the words are kept in a file, passed on in order when the computer is back, and never twice. "Undo" and "stop" do not wait: they are about now, so they say that nothing was done.
- **A terminal already open did not hear what you said elsewhere.** It read what Axon knows about you once, when it opened. Now what changed since goes along with each request to its model, and nothing is added when nothing changed. Tried with a stand-in model only; workers run by Claude or Codex still learn it on their next piece of work.

- **The phone rang and the tap led nowhere.** When the home computer is off another one calls, but the tap opened the page of the one that was off. The call now carries the caller's own address, used only when home does not answer within 2.5 seconds. Tried in a real Chromium with the daemon on and killed; the opening itself was recorded, not done, and no real phone was used.

- **A computer that went dark in the middle of work was silence, and silence means all is well.** Now, five minutes after a machine stops answering while something was being worked on there, the user hears it once, where they are: "I can't reach pc. It was still working on shop." A short gap or an idle machine says nothing, and this machine's own sleep does not count as the other one being gone. It does not say whether the work goes on, because nobody can know. Tried with a stand-in machine whose connection is cut, not by pulling a real plug.

- **What you told a terminal died with it.** Voice and phone could keep "never use tabs"; the terminal could only read what they kept. All three now offer the same one tool, written once. It also no longer answers "ok" when it kept or removed nothing. An already open terminal learns of a new fact only when it starts again. Tried with a scripted model, not a real one, so whether a real one keeps the right things is open.

- **Two computers spoke the same result, and the phone rang while you sat at the laptop.** Each machine judged by its own keyboard whether you were there, and what one had told reached the others up to five seconds later. Now the machine you touched last speaks, the others wait, and the phone is called only when you are at none of them. It is the same fact as "that page", asked for only while there is something to tell. A machine without a running voice does not count as a place to be told. Tried with two daemons and stand-in desktops.

- **The hand is on whichever machine you touched last.** "Make that page blue" from the phone used to look only at the computer that happened to answer the chat. That computer now asks the user's other machines, once per sentence and only then, what was last in front of them (`/v1/hand`, own machines only, nothing kept), and the work goes to the machine and project the page is in. Tried end to end with two daemons, a stand-in chat, stand-in windows and a scripted brain; not with a real desktop or a real model.
- **Two ways of finding a machine, and they disagreed.** Work meant for the laptop failed with "laptop cannot be reached; reachable: pc, laptop": the voice looked machines up by itself, from who had checked in lately, without the access token, while the daemon knew better. The voice's own lookup is gone; every other machine is now reached through the daemon.

- **A machine that slept took the phone chat from the computer it belongs to.**
  It counted its own silence as the other's. Now a machine is off only when it
  was asked again and again for that long and did not answer. Found while
  reading a Windows run in which the wrong machine answered; that this was the
  cause there is likely, not proven (two overloaded runs here did not repeat it).

- **Axon knew the title of the window in front of the user, not the project
  behind it**, so where "make this blue" went was left to the model's guess. The
  project is now read from the title, and two that fit equally count as none.
  From the phone, "that page" means the window left open at the computer.
  Proven with made-up titles only, not with real windows or a real model.

- **The user said the work had drifted from what they imagine: too much of it
  was screens to open.** The rule from here: a page is only the last resort, for
  when a word, a sound or the thing itself in front of the user cannot carry it.
  No new pages, no new buttons. What counts is the path from a wish to a result.
- **When the computer a phone was added on is off, another of the user's
  computers calls the phone**, once. The phone shows one thing at a time instead
  of a list of cards with ten buttons.

- **A closed phone is called by the computer itself.** The last thing only the chat bot could do. One button on the phone's page, and `internal/push` sends news through the browser's own message service, sealed so only that phone can read it (checked against the standard's own example). The rule stays: the computer tells first, and once told, the phone stays quiet. Needs https, which Tailscale serves on its own port; the code page says what to switch on. Tried in Chromium with a stand-in for Tailscale and for the message service. Open: no real phone, and a computer that is off calls nobody.

- **The phone comes in over the user's own network.** "Connect my phone" led through a bot in a chat app, although every daemon was already reachable from the phone over the private network. Now the computer shows a code, the phone's camera opens it, and the phone is in Axon: the board has a line to say anything, answered by the same Axon with the same memory. The code's page leads to the network first if the phone is not on it, and notices when the phone arrives. What was said is carried out even if the phone locks before the answer comes. The chat app stays as an extra ("message me on my phone"), because a closed page cannot call anyone. Tried in a real browser at phone size with a stand-in for Tailscale; the code itself was read back by an independent reader at every length. Open: a real phone, and calling a closed page without a chat app (web push needs HTTPS on the private network).

- **A yes to checked work keeps it checked.** Checked work cut off by a restart ended in a message with nothing to answer, and "keep going" on work that was still wrong went on without its checker. Now it is part of the one question after a restart, and a plain yes ("go on", "keep going", "try again") hires a new checker and goes on with the same work. The test found one more: the old "still not right" was read as evidence against the new work, so it could never pass. Any other answer to checked work ("yes, but in blue", "now add a menu") goes the same way: if it changed a file it is checked, and if not the user just hears the reply. No list of words decides that; the copies of the folder do. The same goes for what the user tells an agent directly, also while the work is under way.

- **Nothing in Axon is tied to Telegram or Tailscale any more.** Axon knows "a place the user can be reached" (`phone.Kind`) and "the private line between the user's computers" (`node.Network`). Telegram and Tailscale are one piece each under `plug/`, and each is chosen on one line (`phoneKinds`, `private.Net`). Their wording and pages moved with them.
- **Any program can be a place to reach the user.** `POST /v1/feedback/ask` takes anything the user says and answers with the same brain and memory the phone has; `/news` and `/claim` were already there. A test plays such a program: it asks for a reminder, hears it, claims it once, and is refused the second time.
- **"Connect my other computer" says one step at a time:** get the private line, sign in, do the same on the other one, put Axon there, connected. Tested with a stand-in, never with two real computers.

- **A clock put right no longer silences Axon.** After a clock that ran 3 hours ahead was corrected, every new result looked older than the last one and was not told for 3 hours. A result is now always later than the one before it.

- **Undo on a full disk loses nothing.** Tried on a real 3 MB disk, filled to the last byte, with the copies on it and elsewhere: the files stayed as they were, and undo worked once there was room. Only the words were bad: the user would have heard git's own error. Now it says what to do.

- **One yes goes on with everything a restart cut off.** Each agent used to ask by itself, and a "yes" reached only the last one. Now it is asked once, about all of them. Anything more than a plain yes is still about the last one.

- **Nobody could install Axon with its own installer.** It asked for a file no release has, and it sent Windows users to WSL. There is now one line for Linux and macOS and one for Windows; both check the download, make `axon` work in a new terminal, and go straight on to setup. A test installs a real build with the real script on each system, so the names can't drift apart again.

- **A full disk or a damaged file no longer costs memory in silence.** With the disk full, work went on and was told, but nothing was saved and nobody knew. Axon now says once that it can't save, and tries until it can. A damaged state file used to stop every later start from remembering until someone removed it; it is now set aside, kept, and remembering goes on. Tried on a real daemon on a full 2 MB disk. Undo was checked by reading: a failed one puts the files back.

- **A signed-out agent says what to do.** The phone got "claude: Invalid API key · Please run /login". It now reads: Claude is signed out on this computer. Run "claude /login" there to sign in.

- **A killed Axon leaves no agent working unseen.** Killed hard, it left its agent running; after the restart a second one could work on the same files. Axon now keeps which agents run (number and time of birth, so a stranger with a reused number is safe) and ends the leftovers when it starts. It also takes its port before it reads anything saved, so a second copy cannot touch what the first one is doing. Tried on a real daemon with `kill -9`.

- **"Stop" spoken into the phone counts at once.** Typed, it already did; as a voice note it waited behind the very thing it should stop. Notes that come while Axon is busy are now listened to right away, each only once.

- **Two results in the same moment are both told.** Windows' clock ticks coarsely. Axon asked for results newer than the last one, so a second one from the same tick was never told; the Windows check on GitHub caught it. It now remembers which results of that moment it has read.
- **A checker that forgets its verdict is asked, not obeyed.** Only the exact text "VERDICT: PASS" counted, so "**Verdict:** pass", or no verdict at all, sent the builder off to redo work that was right. The verdict is now read however it is written, and a missing one is asked for once; still none is told as "the check could not finish".

- **A power cut no longer swallows work.** An agent in the middle of a job came back as merely idle after a restart: nobody told the user, and the agent had forgotten the job. Now the job is on disk from the moment it starts. After the restart the user hears "I was cut off by a restart, after one file was changed, while working on: make it blue. Shall I go on?", "yes" gives the agent the whole job again, and "undo" takes the half back. It is said once. Tried on a real daemon killed with `kill -9` mid-job, with a stand-in for the agent.

- **A restart loses no news.** What the user had been told was kept only in working memory, so a daemon that restarted, which it does by itself for every update, forgot results nobody had heard yet. It now keeps a list of what was told and, after a restart, tells the rest of the last six hours once, unless the user already answered it. The same goes for machines it has told news from before.

- **Axon remembers what you say, wherever you say it.** Voice and phone kept a shared memory, each writing its own part, while words typed on the board, in the editor or on a page were in nobody's memory: asked aloud "did you make it darker?", Axon knew of no such wish. Every reply and all news already pass through one place, so that place now remembers them, and the voice's and the phone's own copies of the job are gone.

- **One result per piece of work, and one way to answer it.** Checked work showed "built it" as a result of its own beside the real outcome, and two places had to ask the cycle engine whether to stay quiet. A step is now marked on the work itself, so nobody asks. Replies typed on the board skipped the path voice, phone and editor share, so "undo that" typed there went to the agent as a request; now they take the same path and the board shows the same answer. Trying that in a browser showed that undo never worked when Axon was started inside the project's own folder: it was taken for the folder that holds all projects. A git repository is now always a project.

- **Checked work is one thing under way, not a second list.** It had its own address and its own box. Now the shared list says "being checked by claude, round 2" on the agent itself, on every machine. The box was also the only place that said a check had broken, or that a restart had cut it off; both are now told like any other result. Trying it in a browser showed that the page never drew the step, which no test had noticed. The program did not get smaller: what the second list took away, telling the failures put back.
- **Timers are under way like any other work.** They had their own address, client and list. Now a timer is started, listed and stopped through the same door as an agent, the board shows it, and a timer shared by two machines appears once. 52 lines of program fewer.
- **The step history was deleted by mistake, and is back.** A search for who used it missed the board, which hid the error and would have said "None yet". A test now asks for every address the board uses.
- **"No, do this instead" is never lost.** Said in the first instant after work started, before the worker had heard of it, the stop reached nobody and the old work went on. A stop now belongs to the work, not to the worker, so workers no longer need a stop of their own.
- **Axon chooses who does the work by what each has done.** Everything went to one worker unless the user named another. Now every finished job is kept (who, how long, what it cost, whether it was right), and new work goes to whoever did best at work like it; among equals the quicker or cheaper one. "Right" comes from the proof, the checker, an undo and what the user says. A worker that cannot go on (no login, no quota) rests, and another carries on under the same name without the user hearing of it. Work of a kind that keeps going wrong is checked by a second agent unasked. Old jobs fade, like the scent on an ant trail. No worker is named in the choosing. Tried only with stand-ins: whether the choice is good with real workers is not proven, and a plan's remaining quota is learned only by running into it.
- **Projects are found in one place.** The service, the companion, code sessions and terminals each looked for themselves; now they ask one list.
- **Terminals announce themselves in one place.** One terminal was listed twice, and a message to one of the two never arrived.
- **One kind of tool and one safe way to save a file**, instead of several of each.
- **Setup is one button.** A new user met one of two walls of text, and the first told them to write a settings file that would not load. Now `axon setup` (or just `axon`) opens the browser, they press Authorize at OpenRouter, and the key comes back by itself. Settings are written only where there are none, and Axon starts with the computer. Without a browser they paste a short code. Tried from an empty home in a real terminal against a stand-in; the real OpenRouter page is not proven.
- **A crash on another machine is always told.** One that came while the connection was down was lost; now reconnecting asks who is stuck, and tells it once. Looked at merging events and news too: news is already made only from events, so there is nothing to merge. The terminal's look at its inbox stays: three small file checks a second cost less than a file watcher per system.
- **Windows: nothing escapes a stop.** A program started at the very moment its parent was stopped went on running. The parent now ends first, then its children, until none is left.
- **Stop reaches the other machines.** A stopped worker's commands died here but went on running elsewhere, so "stop everything" could leave a render going on another PC. A command on another machine belongs to the worker that started it: it is not a kind of work of its own, and now it ends with its worker, or when that worker starts over.
- **One list of what is under way.** Timers had their own three commands inside the tool that looks at ports. Now "what's going on?" shows workers and timers together and "stop the pasta" ends either. "Stop everything" stops the work and leaves the timers, and says so: nobody who stops an agent means the oven. "Stop" with no name never touches a timer.
- **Checked work is just work.** Having a second agent check the first was a machine of its own, with its own start, list and stop, so "stop everything" stopped the agents and left the checking running or reported it as failed. Now it is an ordinary agent started with "have it checked": one start, one stop, one line in the list. Stopping either of the two ends both without an error, a machine that drops off the network is waited for up to two minutes, and a restart no longer leaves a checker behind.
- **A lost picture is no longer the page's fault.** On a Mac, Chrome once gave no picture for a trivial page and the tool blamed the page. Now it asks the page whether it is alive, brings it to the front and tries again, and if there is still no picture it says so honestly. The cause (a tab hidden behind another) is a reading, not proven.
- **One way to run an agent, one turn at a time.** The background service had two sets of commands to start and steer agents, and nothing used the old one: it is gone, with the hidden `-worker` mode it started and the `-new` flag only that mode read. Following it showed a real fault: words spoken to an open terminal started a second turn beside the one already running in the same conversation, and spoken to a busy editor they were lost. Now they wait for the turn to end, in order, and the terminal shows them like typed ones.
- **Told once, known everywhere.** What the user told Axon by voice or phone never reached the agents that do the work: their long-term memory had been switched off in the code since 20 December. Now every agent, and Axon in a terminal, starts with what the user likes and uses, and is told again only when that changes. Facts about people and about how the user is feeling stay out, because an agent may run at an outside company. The switched-off path is deleted; the records in `memory.jsonl` and the `axon memory` and `axon context` commands are untouched. Tried with stand-in agents, not a real model.
- **"This" means what is in front of the user.** Talking at the computer now carries the title of the window in use, never one that is private. On Linux it needs wmctrl and xdotool. Not tried on a real desktop.
- **What Axon does while nothing happens, measured.** Two background services sharing with each other woke about 1.6 times a second each and used under 0.1 % of one processor. The voice part looked 40 times a second with nothing to look at; now it only does while recording or showing an error. Each open terminal still looks for a voice request about three times a second.
- **"Connect my phone" is all it takes.** It took a terminal, a command and a pasted secret. Now, said at the computer, Axon opens Telegram with the right message ready, picks the token up when the user copies it and clears it from the clipboard, opens the last step and says when the phone is connected. Telegram still wants the user to name their own bot, and no program may do that for them. Tried against a stand-in for Telegram, not the real one.
- **Pictures of the Windows screen.** Each one could leave a handle behind, because Windows takes it back only from the thread it gave it to and Go moves work between threads. On a scaled display (125 %, 150 %) the picture was too small and cut off. And with two monitors only the main one was ever seen; now it is the one with the window in use. CI counts the handles on a real Windows desktop; a scaled or second display has not been tried.
- **Starting axon could hang for three seconds on a slow network**, every time, to ask for a newer release. The question now holds a start up for half a second at most; only a release that is really there may take the three. A start without the question takes about 40 ms.
- **The voice only beeped when something was wrong.** Now the computer's own voice, which needs no network, says what: no microphone, no network, no credit, a key that is not accepted. News and answers that the real voice cannot say are said that way too. When only the speech failed, retry says the answer again and no longer does the work twice. On Linux it needs espeak or speech-dispatcher, else it still beeps. Not heard yet on a real Windows PC or Mac.
- **A false "done" is counted and becomes a check.** When the user says that something told as done is broken, Axon says so ("I told you that was done, and it wasn't. On it."), and whoever made it must first add a check that fails, then fix it. "How often were you wrong?" has an answer, by voice and on the phone. Words are matched by a list, in English and Turkish: an unusual complaint is still passed on, but not counted.
- **"Stop" on the phone waited its turn.** It was read only after the answer it should have stopped, up to two minutes later. Now it ends the answer within a second or two, with whatever was asked before it. English and Turkish.
- **A stranger on the same Wi-Fi could pose as one of the user's machines.** Anything that answered like a daemon was sent the token, the share's password and the project's files, and its results were shown as the user's own. A machine that was only found on the network now has to show first that it knows the token, without either side sending it. Machines on the tailnet and in `AXON_ENVS` work as before. On a plain network both machines need this version.
- **Axon checks its own hands too.** "Closed", "opened", "copied" and "the volume is 30" were said because the command gave no error. Now it looks: a window that asks "save first?" is told as still open, something that opened no window is told as not seen, and the volume and clipboard are read back.
- **Axon was gone when the PC was off.** The phone went silent, and each machine had a memory of its own. Now the user's own machines are one Axon: conversation, facts, timers, the phone's chat and what was already told are the same on all of them within seconds. The PC answers the phone while it is on; about 20 seconds after it is gone another machine does, says when something needs the PC, and hands back when it returns. Tried with two real daemons and a killed PC. "Own" is strict: devices signed in to Tailscale as the same user, or addresses in `AXON_OWN`; `AXON_OWN=off` ends it. Only one machine: nothing changes, and with the PC off the phone stays silent. Each machine needs its own OpenRouter key to think.
- **Axon had a blind spot of a few turns.** What was said just over ten turns ago was in neither the conversation nor the summary. Found by asking for a name after the PC came back.
- **"Done" was the agent's own word.** The mark "Checks passed" came from the agent's sentence ("all tests pass"), and any changed file counted as passed too. Now Axon looks itself: it runs the project's own tests and opens the page, and an error page or an empty one fails. What nobody could check is told as "I couldn't check it", and a change that is claimed but not there as "no file changed". A reviewer's PASS no longer outweighs a failed check. A result published by an agent can no longer pass itself.
- **Undo is real.** Before and after each piece of work Axon keeps a copy of the folder, in a store of its own (about 10 ms; the user's repository is never written to). "Undo that", by voice, on the phone or on the board, brings back exactly that work's files. If they were changed again since, it says so and touches nothing. Work stopped halfway can be undone too. Not covered: files git ignores, commits (they stay, the files go back), and what left the computer, such as a deployment or a message. It needs no `git`: a computer without it, as that of someone who never made software, gets copies Axon makes itself, and the same tests run both ways.
- **The phone takes and gives files.** A file sent from the phone was ignored without a word, and an album of three pictures became three wishes. Files, albums, video and audio now arrive as one wish, and what cannot be used gets an answer. "Send me my screen" and "send me that file" work. An answer is sent again after a short loss of the network. What the user sent is removed after 30 days.
- **Music in the browser, tried with a real Chromium and the real extension.** Axon gave Chrome the tab number under a name the extension does not read, so "pause that one" acted on whichever tab was used last and reported success. After opening another page, "pause" found no player at all. Now it finds the tab that plays by itself, says "playing" only when the time moves, and fullscreen really fills the screen. Play took 2.1 s, now 0.37; pause 365 ms, now 11.
- An agent in a test left its link to Chrome running, on the port the user's own link is on. Tests use another port and end it. Agents also ignored `AXON_CHROME_HUB_PORT`, which the voice obeyed.
- **Name the project, not the place.** "Make my shop blue" is started on whichever machine has that project, in its folder ("my shop" finds `my-shop`). Before, a project that was not on this PC had its agent started here, in the folder that holds all projects. A name nobody has is not guessed at: Axon gets the list of what there is, and which machines did not answer. Something new gets a folder of its own. Same for cycles.
- A message to a terminal that had closed, or to Claude or Codex where it is not installed, was reported as delivered. It says nobody got it now.
- **The phone behaves when things go wrong.** "Typing" vanished after five seconds of a long answer; it stays now. Errors were shown raw ("openrouter 401: {...}"); it now says in plain words what happened and what to do. The brain knows the user is on the phone, so it puts the answer in the message instead of opening it on a PC nobody looks at.
- A connection lost after the work was done was reported as a failure, and trying again did the work twice. Axon now says part of it may be done, and remembers what ran. Also: words said while old memory was being summed up were lost, and a long summary could end in half a letter.
- **Axon knows who is meant, on any machine.** Used the way the user would from the phone, with fakes. "Stop" with no name stopped every agent; now it is the one at work, or a question naming the choices. An agent is found by name, project or ID on every machine, and the lists cover them all. "Run it on the lab" with the lab off ran here; now it says so and starts nothing. "Stop everything" says who still works elsewhere.
- The phone showed the voice's stage cues ("[softly]"). Gone. After six rounds of tools the user got silence; the last round is an answer now. Axon also knew the weekday but not the date.
- **Timers can be relied on.** The daemon keeps them in `env-state/timers.json` and reads the wall clock, so a restart, a crash or a laptop that slept changes nothing. One that ran out rings through `feedback.Router`: by voice at the PC, on the phone when away, once. It stays on disk until someone told the user, rings while news is muted (the user asked for it), waits for a voice that starts late, and says when it was due if it is late. "It" keeps meaning the last result. Tested with the real daemon killed in between. Not done: a timer rings through the machine it was set on; a phone paired to another machine does not get it.
- "Be quiet" said on the phone before the voice had ever run on that PC was not kept. Fixed.
- One slow start blocked a release for good: a new axon had 5 seconds to say its version, and a miss was kept as "this release is broken". It has 30 now, and running out of time is tried again. The daemon also says why an update failed; it said nothing. Found while looking into a red update test on GitHub's Windows machine; that log does not prove this was its cause.
- The tests sent their sessions and records to the lab's real database whenever it was reachable. They use a temp folder now. `AXON_RECORDS` (a folder, an address or `off`) does the same for anyone. A ClickHouse address in the config was ignored in favour of the lab's; fixed.
- The voice overlay took a screen handle from Windows for every frame and never gave it back. Windows ends a program's drawing at 10,000 handles, about 3 minutes of activity. Fixed, with a test on the real overlay that also checks each state can be told apart. A dot now costs a sixth of the time to draw (8.0 to 1.3 microseconds) and the picture is the same to the last bit.
- Updating is tested with the real program: two releases are built, the old one is started, and an order, a failing order and the daemon each end up in the new release, answered once and with nothing started twice. No fault found. Reading the version updates too, as the release policy says.
- **Screenshots start sooner.** Chrome opened with a blank tab nobody used while each shot started a new one. The first
  shot now takes it: median 4.7 s against 5.4 s on this PC under limits. A shot slower than 8 s now says where its time
  went, because a page that never finishes loading took 10.5 s on GitHub's Windows machine and nothing said why. Tried and
  dropped: giving up after 3 s of network silence (Chrome reports nothing while a slow script arrives, so a living page
  lost its script) and driving Chrome over a pipe (no measurable gain). Also: the test for a program an agent leaves
  running took one that had not started yet for a dead one; it now waits for a sign of life.

- Desktop control guesses less. Closing a window asks which one when several
  match; a page Chrome was slow to confirm is not opened a second time; a volume
  order without a number, or an unknown sound order, changes nothing.
- A version the user picked in the UI was updated away within minutes by any
  running session or daemon, and the choice was deleted. Both now leave a picked
  version alone.
- The page path is tested with the real daemon: a result's page opens through
  it, words left on the page reach the agent that made it, and another website
  cannot speak for the user.
- Pulling the headphones out: on Windows the voice waited forever for a sentence that could no longer play, and stayed "speaking". On macOS and Linux "stop" could not get through to a stuck sound program. Now the first gives up after 2 seconds and the second stops at once.
- The hands on Windows: listing the open windows leaked until, after about 2000 times, the voice crashed. "Bring it to the front" said yes when Windows had refused. Store apps that were not open were listed as open, the clipboard gave up at once when another program held it, `localhost:3000` opened as https, and pictures of the screen stayed in the temp folder for good. All fixed, and CI now drives the real Windows desktop as it already did on macOS and Linux.
- The voice's calls to its models, against a stand-in: when the free voice broke off mid-sentence the paid one said the whole sentence again; an error that came with a 200 was taken for silence (the recording was dropped) or played as sound. All fixed. Tests of the command can no longer touch the user's own settings: one had written to the voice's call counter.
- What the voice does by itself, tested for the first time: a web page with a header lost its text up to the next script; a refused search sounded like "nothing found", and descriptions could sit on the wrong result; "cancel the pasta timer" cancelled nothing; and `format c:`, `rm -fr`, `git push --force` and a dozen more ran without asking. All fixed.
- Reading and testing the memory and session-store code found five bugs, all fixed: a review saying "0 failed" counted as a failure; one old review was scored again after every later turn, so good memories drifted to retired; a picture whose upload failed was never sent again, nor was a new screenshot at the same path; sessions pulled from the store were readable by other users of the machine. Results that arrive together are now saved once instead of once each.
- Orders slow from about 135 to 180 ms over 300 orders in one conversation. That is the conversation itself growing (it is sent and saved whole), and is small next to a real model's seconds.
- Tests for the parts nothing covered found five bugs, all fixed: the preview proxy handed the daemon's access token to the page it showed; it also broke page addresses holding an encoded slash; a machine without an address was shown as online; an interrupted `env_exec` left its command running on the other machine; and autostart on Linux broke on paths holding `%`, `$` or a backslash.
- A screenshot now answers as soon as it is taken and tidies up afterwards, and no longer leaves its browser profile in the temp folder. On a quiet PC a page takes 3 to 4 s and one that never finishes loading 6.7 s. The same code took up to 9.9 s while the PC was busy, so compare timings only side by side.
- The 10-minute crash run passed: 8 projects, 2,863 orders, 41 daemon crashes, nothing forgotten,
  54 MB. The middle order went from 229 ms in the first half to 441 ms in the second.
- Screenshots, proof shots, file checks and one-shot Claude/Codex questions could outlive their time
  limit, because what they had started held their output, and a timed-out screenshot left its browser
  running. All go through `internal/proctree` now, which ends a command with everything it started.
- A Claude or Codex agent could stay "working" forever: when one line it printed passed 2 MB (a
  picture in a tool result), when it left a server running, or when it was cancelled while a program
  it started lived on. Both now share one way to run a turn (`internal/runner/cli.go`).
- The engine imported the whole voice assistant for one small type. Agent cards and inboxes are now
  their own package, `internal/roster`. A request is measured once in the client, not twice.
- Two long soaks failed because the PC went to sleep in them. The test's waits now count tries, not
  only the clock.
- An agent's orders slowed as it aged. Axon parsed every old tool call again several times per request
  and saved every result ever made on every change: calls are now parsed once, the newest 500 results
  are kept, history is saved compactly (283 to 254 ms for an agent 300 orders old). Most of the rest
  was the test's own model rereading the history. Forcing history to disk stays: a power cut must not
  empty it.
- The soak grew extra agents: an answer sent before Telegram had confirmed the message it was about
  became a new wish. The answer now waits for the link. CI's Mac had been failing on the same race.
  A session file that could not be read for a moment (Windows, during a replace) counted as an empty
  history; reads now try again.
- Soak test (`AXON_SOAK=10m go test ./cmd/axon -run TestSoak`): random wishes, corrections and daemon crashes from the phone. It found that the seventh wish in a minute was thrown away by the spending limit; a full minute now delays a wish instead.
- Ran a real worker and two linked daemons end to end. Fixed what broke: messages sent through the daemon landed in a folder no worker reads and were lost; a second message could replace an unread one; turns could overlap; ended workers were never collected; crashed agents stayed listed.
- One agent used every tool it is offered except the browser screenshot, against a second daemon. `axon version` and mistyped commands used to open the interactive screen; now `version` and `help` work and an unknown word is an error. Tests could find this computer's own daemon and its neighbours; they no longer look (`AXON_ENV_NEIGHBOURS=off`).

- Every daemon route is now called in the real program (`routes_e2e_test.go`).
  It found that fetching a short path looked in the wrong folder and that an
  empty card was a server error.
- A phone message could be lost on Windows: its file was being replaced while
  another part read it, which looked like "unpaired". Ten copies of "save a
  file safely" are now `internal/atomicfile`, which waits for a busy file.
- One voice brain: the older router, its spawner and its inbox sender were unreachable and are gone. The working-agents indicator had been dead since; it now follows the daemon's events. A finished timer no longer costs a model call. The sound maths lives only in `internal/audio`.
- The whole promise is now one test with the real program (`loop_e2e_test.go`):
  ask on the phone, get the result there, correct it, crash the daemon, correct
  it again. The phone and the models in it are fakes. It takes 2 seconds, and it
  found the next three.
- After a crash, an answer could not reach an agent started by project name: its
  folder was kept as a relative path. All workers now share one folder rule.
- A daemon on another port had agents, voice and phone that talked to the
  default port. There is now one place that knows the address
  (`AXON_ENV_LISTEN`), and the login entry keeps `-listen` and `-mount-dir`.
- With nothing listening at the computer, the phone still got the news a minute
  late. It now comes at once. An answer to a very old message carries its words.
- A slow, busy machine was taken for one without Python or a browser.
- macOS and Linux have desktop control and voice; CI drives real desktops on
  both, and all jobs passed at `4987352`. No Mac, phone or microphone was at hand.
- Feedback is one small piece (`internal/feedback`) with three calls: say, listen,
  claim. Voice, phone (`internal/phone`, Telegram), the changed page itself
  (`internal/site`) and the editor (`extension/feedback.js`) are plugins on it;
  removing one changes nothing else. Whoever tells the news first claims it, so
  it is told once. The page plugin was tried in a browser; the phone only
  against a fake Telegram, the editor only against a fake VS Code.
- Voice and phone now share one conversation. Before, two programs writing
  `memory.json` would have erased each other's turns.
- A quick command that ran out of time was reported as a normal failure with
  exit code 1. It now says it was stopped. Found by the Windows CI machine.
- Feedback on a script's result said "On it." with nobody on it. Now "Noted."
- Spent on paid APIs so far: $0.
- The API trusted this machine by address, so any website open in the browser
  could have run commands through it. It now refuses requests from other sites.
- Long titles could end in half a character. Fixed for cards, summaries and diffs.

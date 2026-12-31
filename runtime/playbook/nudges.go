package playbook

// Advice added to a tool result.

const EditsFailing = "\n[runtime note: 2 consecutive edits failed syntax/build checks. Stop piecemeal guessing — either fix all mismatched symbols in one clean edit after reading the exact error, or call delegate_file (single file) / brother (multi-file) with the exact error.]"

const CleanShot = "\n[runtime note: screenshot saved with 0 runtime problems. Check it yourself first: did the fixes you were given land, and is anything plainly broken (blank or loading canvas, overlap, cut-off text, wrong framing)? Fix those yourself. Call brother (and council) with this PNG only when you believe it meets CONTRACT.md, or when you are stuck on a taste or direction call.]"

const ShotsBroken = "\n[runtime note: 2+ consecutive screenshots reported runtime/WebGL errors without consulting council. Stop probing via headless Chrome — call council RIGHT NOW with the exact error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"

const ShotBroken = "\n[runtime note: screenshot reported runtime/console problems — fix those errors first, then take a clean screenshot to send to council and brother.]"

const DelegateNow = "\n[runtime note: your own edits have failed the check twice, so this logic is past your limit. Call delegate_file now for the file that holds it (or brother if the bug spans multiple files), with this failing output in notes. Do not try a third fix first.]"

const CommandsFailing = "\n[runtime note: 3 consecutive test/command failures without consulting council. Stop guessing locally — call council RIGHT NOW with the exact failing error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"

const ProbingAskCouncil = "\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot/council/brother). Stop probing — ask council for the exact fix if stuck, or call brother for research/spec and write the real deliverables now.]"

const Probing = "\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot). Stop probing and build/verify the remaining deliverables now.]"

const ReadToolTip = "\n[tip: use read_file(path, offset, limit) or grep/glob instead of bash for reading/searching files — instant and parallel, no cd needed.]"

const BatchFixes = "\n[runtime note: council review #%d — batch ALL remaining high-impact fixes into ONE final edit round, take ONE verification screenshot, get final sign-off, and finish cleanly.]"

const QualityNudge = "\n[quality nudge: if the 3D geometry is already built and this rejection is CSS/HUD overlap, camera angle/framing, lighting/shadows, tabletop texture, or material roughness/color -> fix ALL of them in ONE batched edit reply (~10s) and re-screenshot (do NOT rewrite a >300-line file whole via delegate_file or it may time out); ONLY call delegate_file if the rejection cites fundamentally broken or missing 3D geometry.]"

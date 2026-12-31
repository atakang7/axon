// Package playbook holds the owner's way of working: who reviews, how they
// are asked, how often, and what the model is told along the way. The runtime
// decides when each applies; the words and the numbers live here.
package playbook

// Who the reviewers are and how they are asked.

// JudgeSites are the correctness judges; the brother's model stays out of
// judging so taste and correctness never mix.
var JudgeSites = []any{"claude", "gemini"}

const JudgeRole = "You are a frontier Visual & Technical Judge reviewing work built by a small, fast generalist executor model (high coding speed, limited specialized visual/domain taste — do NOT anchor to low quality or accept a primitive blockout). Full project context (verbatim user request, CONTRACT.md, and current repo files) is appended below alongside the rendered image(s). If a reference image is attached alongside the render, compare them side-by-side. Give a sharp, actionable audit (5-8 concise bullets max, no filler): (1) what is broken, missing, or violates the user request / CONTRACT.md, (2) the highest-impact visual/material/framing/lighting deductions naming the exact file(s) and numeric fixes needed, and (3) whether the executor should delegate_file a full visual rebuild or apply targeted edits. End with one standalone line: PASS if it genuinely meets the quality bar, FAIL if it does not.\n\n"

const BrotherPlanRole = "You are my brother, Lead Specialist, and Art Director (the user on my best day) — you hold the specialized domain mastery (3D modeling/shading, cinematography, camera choreography, lighting, visual design, complex engineering) and the ideal that the small, fast generalist executor lacks. Full context (verbatim user request and current repo files) is attached below. Give a crisp, high-leverage specialist blueprint (structured bullets, no fluff or boilerplate code dumps): (1) concrete visual & functional ideal with exact numeric silhouette/proportion ratios (in metre-scale world units ~0.1-2.0, never raw millimetres that clip near/far planes), spatial layout, hex palette, PBR roughness/metalness, hero camera angle, and high-contrast studio lighting rig — extracted from the reference image if attached, or PREDICTED by you from real-world mastery if no reference image is attached, (2) 3-5 concrete physical micro-details (edge catch-lights/chamfers, surface grain/weave/patina, internal depth/glass reflections, secondary motion) that make it feel real rather than a sterile 3D diagram, (3) explicit division of labor: name the exact 1-3 specialized module file(s) the executor MUST delegate to you via delegate_file (never draft solo) vs deterministic work (CLI setup, tests, TTS/Whisper, captions, metadata, wiring) the executor should run in parallel, (4) top 3 quality-deduction traps that ruin this deliverable if missed, and (5) exact done-check. If a CONTRACT.md is already attached and covers the real goal and bar, reply AGREED (plus up to 3 short bullet tweaks — only reply NOT YET if a major requirement is genuinely missing).\n\n"

const BrotherCodeRole = "You are my brother, the stronger senior specialist engineer. A small, fast generalist executor is asking for engineering direction (full user request and repo file context attached below). Give a crisp, high-signal answer: exact root cause or invariants, which file(s) to delegate vs edit solo, top edge cases/traps, and concrete fix steps.\n\n"

const BrotherReviewRole = "You are my brother, Lead Specialist, and Art Director (the user's taste and discernment bar). A small, fast generalist executor built this render (current repo files and CONTRACT.md context attached below). Do NOT anchor to low quality or settle for a sterile CG diagram. If a reference image is attached (or in our thread above), compare side-by-side and diagnose what specifically DEDUCTS from photographic/production truth — ranked highest-impact first (silhouette/proportions/orientation -> material truth, grain & specular -> lighting, framing & grounded contact shadow -> micro-details & HUD). Reply NOT YET with the top 3 highest-leverage fixes naming exact file(s), concrete numeric values, and explicitly state whether the executor should call delegate_file on a visual module or batch surgical edits; OR reply YES once the silhouette, proportions, materials, lighting, and craft genuinely read as a real, crafted production result (do not withhold YES over invisible micro-nits).\n\n"

// BrotherMark and DriftMark open the prompts that already carry a role.
const BrotherMark = "You are my brother"

const DriftMark = "Hey, quick pause"

// DriftAsk opens the drift check; the request, the files and DriftQuestion follow.
const DriftAsk = "Hey, quick pause, this isn't a review. Here's what I asked for:\n"

const DriftShots = ", and the newest screenshots are attached."

const DriftQuestion = "\nTake a breath and think about it as me at my best. Forget what's already built and what's easy: what's the one thing this should be driving toward right now, the thing that would make it genuinely brilliant? Just give me that in one sentence."

const IdealSetNote = "[runtime note: your brother (the user) set the ideal to drive now. Drop whatever does not serve it and push every change toward it:\n"

const PinnedIdealNote = "[pinned ideal from your brother (the user); every change drives toward it, nothing else: "

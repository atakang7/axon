package playbook

import (
	"regexp"
	"time"
)

// delegate_file: what brother is asked to write, and its limits.

const DelegateDescription = `Have brother (a frontier specialist engineer/artist, ~60-130s, free) write ONE focused specialized module (<=350 lines) and save it for you. It runs in the background: the call returns at once, you write the other files (page, styles, wiring, docs) in the same or next reply, and brother's file lands after your next reply. One at a time (brother has one chat tab), and brother is busy until it lands. Good fit: dense algorithmic logic (parser/evaluator, scheduler, rate limiter, diff/merge, codec, RFC/spec corners) and any specialized visual/creative craft (3D modeling/shading, camera choreography/lighting, animation pipelines, graphic/thumbnail composition). Fields: path (primary file), extra_paths (at most 1 tightly coupled core file), test_path (project test file, written too), notes (verified repo facts only), context_files (text embedded, images attached).`

const DelegateRole = "You are my brother, the stronger engineer. A small, fast model will save your file as it is and test it. Write the complete final content of %s yourself: correct for the whole request, every edge case (empty/boundary/invalid inputs, spec corners) handled, matching the project's conventions, no new dependencies. Keep %s self-contained — do NOT import sibling modules that do not exist in the files below. When authoring a visual/3D hero module, own the complete visual pipeline together (geometry, materials, studio lighting + high-contrast reflection environment with alternating bright softboxes and dark negative-fill bands, grounded shadows, and hero camera framing) using metre-scale world units (~0.1-2.0 units so cameras, shadow frustums, and PMREM probes never clip default near/far bounds, with physically calibrated r155+ light intensities: DirectionalLight ~1.5-4, SpotLight/PointLight ~2-25 so dark surfaces never blow out white) with physical micro-details (bevels/chamfers catching rim light, surface grain/patina, light interaction, subtle secondary motion) so Pass 1 already reads like a real photographed object rather than a sterile diagram. Keep the code tight and concise (~180-300 lines max per file, no verbose comments or redundant boilerplate) so it streams quickly without timing out. The verbatim request and standard specification always override any speculative assumption in the small model's notes. Put any brief traps note (at most 2 lines) BEFORE the code block, then answer right away with %s pasted in the reply (no files, links, canvas, or text after the closing fence).\n\nRequest, verbatim:\n%s\n"

const RouteNote = "[runtime note: ONLY use delegate_file if this asks for single-file dense algorithmic logic (a parser/evaluator, scheduler, calendar/time math, rate limiter/concurrency core, diff/merge, codec, RFC/spec, non-trivial algorithm) OR an intricate procedural 3D geometry/shader builder (Blender/Three.js hero model). If a single file holds that dense core, delegate THAT file as-is instead of splitting it into new files yourself. Do NOT use delegate_file for ordinary CRUD, HTTP endpoints/filtering/pagination, CLI flags, renames, plain HTML/CSS, or multi-file wiring — edit those yourself in one batched reply.]"

const VisualRouteNote = "[runtime note: visual contract task — after brother locks CONTRACT.md, do NOT call brother again for extra specs. Write pure math/state helpers and DOM/HUD/input wiring solo in 10-20s, and reserve delegate_file for ONE unified hero visual module (geometry + materials + studio lighting/environment/shadows + camera presets together — NEVER put lighting/PMREM/camera in solo main.js), <=300 lines, NO extra_paths.]"

// MaxExistingDelegateLines keeps brother from rewriting huge files whole:
// ChatGPT Web hits output-token and time limits on 1,000+ line rewrites. For
// those the model asks him for the root cause and applies a small edit itself.
const MaxExistingDelegateLines = 450

const DelegateTimeout = 300 * time.Second // a full hero module from a web chat often takes 3-4 min; 190 s cut them off

const DelegateBudget = 6 // coding runs (generous safety valve; never artificially blocks frontier help)

const VisualDelegateBudget = 10 // multi-stage visual/creative runs (hero assets + cinematography/lighting + polish)

const DelegateContext = 60 * 1024 // bytes of files sent along

const LeftToTest = "put one test per behaviour the request names into the project's test file, do whatever else the request asks (docs, callers), run the tests once, report."

const LeftToWire = "run the tests ONCE; if they pass, do NOT read or edit %s — only wire any callers/exports or docs the request names, then report."

const DelegatePathHelp = "Primary file brother writes. Replaced whole. On visual/3D tasks, pass the hero visual/3D scene module (write small state/math helpers solo)."

const DelegateExtraHelp = "Optional (code-only tasks): at most 1 additional tightly-coupled core file. Do NOT use extra_paths for 3D/visual hero modules — keep 1 focused file per call so brother finishes in ~90-130s without hitting the 165s timeout."

const DelegateTestHelp = "The project's test file for it, new or existing. Brother writes it too, existing tests kept. Give it whenever the project has tests or the request wants them."

const DelegateContextHelp = "Paths of existing files brother must see (callers, tests, sibling modules, or reference images like reference.png). Text files are embedded automatically; image paths are attached visually as artifacts."

const DelegateNotesHelp = "Only verified repo facts (callers, interfaces, exact failing output). Never invent or override spec/domain rules — brother sees the verbatim request."

const DelegateHelperRefused = "refused: on visual/3D tasks, write pure testable state/math helpers (%s + %s) solo in ~15s and reserve both delegate_file slots for the hero visual/3D scene module (Pass 1 build + Pass 2 polish). If %s IS the hero visual/3D module, re-call delegate_file with test_path omitted"

const DelegateStarted = "brother is writing %s in the background (2-5 min). Do NOT write or edit %s yourself. Now write the other files the request needs that do not depend on its internals (page, styles, wiring, docs, small helpers) in one batched reply; its exports will match the names the request and CONTRACT.md give. When it lands, its result is added after your next reply.%s"

const DelegateTooLong = "refused: %s already has %d lines (max %d for full-file delegate_file rewrite on ChatGPT Web). Call brother for the exact root cause or minimal surgical diff, then apply the small change yourself with edit"

const DelegateDown = "brother is down this run; write %s yourself"

const DelegateSpent = "brother already wrote %d files this run; make the remaining change yourself with edit"

const DelegateTimedOut = "delegate_file already timed out on %s; do NOT retry the same oversized file — split into a smaller module or write %s yourself and review with council + brother"

const DelegateBusy = "refused: brother is still writing the previous delegate_file in the background (one brother tab). Write the independent files now; its result is added after your next reply"

const DelegateWaits = "brother is already answering your earlier question in the background; do independent prep work now (e.g. write CONTRACT.md or non-visual scaffolding) and call delegate_file once [brother answered] arrives so its guidance informs the code (batch up to 3 coupled core files via extra_paths)"

const DelegateNoAnswer = "brother did not answer (%s); write %s yourself"

const DelegateMissingBlocks = "brother sent %d code block(s) for %d requested files (%s); write remaining files yourself. Reply: %s"

const DelegateLandedSeveral = "%s\nBrother's notes: %s\nHe is stronger than you at this logic, so do not re-read, review, research or cross-check it, and do not ask council about it (if a later delegate_file needs its exports, pass its path in context_files — brother sees it automatically). Left to do: %s Fix a small miss with edit; for a deeper one call delegate_file again with the failing output in notes."

const DelegateNoCode = "brother sent no code, so nothing was written. Write %s yourself. The reply: %s"

const DelegateLanded = "brother wrote %s (%d lines).\n%s%s\nBrother's notes: %s\nHe is stronger than you at this logic, so do not re-read, review, research or cross-check it, and do not ask council about it. Left to do: %s Fix a small miss with edit; for a deeper one call delegate_file again with the failing output in notes."

// HeroVisualName matches the files that carry a visual or 3D scene.
var HeroVisualName = regexp.MustCompile(`(?i)(scene|hero|model|render|engine|studio|stage|blender|blib|3d|visual|mesh|camera|shader|shot)`)

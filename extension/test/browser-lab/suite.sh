#!/bin/sh
# suite.sh: run a broad real-world browser suite (public practice sites + read tasks), one line of metrics per task.
# Usage: LAB_XDG=... sh suite.sh [prefix]
cd "$(dirname "$0")"; P=${1:-sk}
t() { name="$P-$1"; shift; t0=$(date +%s); LAB_TIMEOUT=${LAB_TIMEOUT:-240} sh run.sh "$name" "$*" > /dev/null 2>&1
  s=$(( $(date +%s) - t0 )); c=$(grep -c '▐' "$name.log")
  a=$(awk '/calling model\.\.\./{b="";next}/turn 1 ended|session ended/{next}{b=b" "$0}END{print b}' "$name.log" | tr -s ' ' | cut -c1-140)
  echo "$name | ${s}s | calls $c | $a"; }
t login   "On https://the-internet.herokuapp.com/login log in with the credentials shown on that page, then log out. Report the two flash messages."
t upload  "On https://the-internet.herokuapp.com/upload upload the file C:/Users/you/Documents/sample_resume.pdf and report the uploaded file name the page confirms."
t iframe  "On https://the-internet.herokuapp.com/iframe replace the editor text with 'Cortex was here' and report what the editor now contains."
t shop    "On https://www.saucedemo.com log in with the public demo user shown on the page, add the two cheapest items to the cart, check out as atakang7, postcode 34000, and finish. Report the item names, total and the confirmation text."
t demoqa  "Fill and submit https://demoqa.com/automation-practice-form: atakang7, user@example.com, Male, mobile 5550100000, date of birth 1 Jan 1990, subject Maths, hobbies Reading and Music, picture C:/Users/you/Documents/sample_resume.pdf, address Istanbul, state NCR, city Delhi. Report the confirmation title."
t widgets "On https://demoqa.com/select-menu choose 'Group 2, option 1' in Select Value, 'Prof.' in Select One, 'Green' in the old style select, and Volvo + Audi in the standard multi select. Report what each shows."
t wiki    "What year was the Galata Tower in Istanbul completed, according to its English Wikipedia article? Answer with the year and the quoted sentence."
t github  "On GitHub, find the most-starred repository about 'browser automation' written in TypeScript. Report its name and star count."

#!/bin/sh
# bench.sh: harness benchmark. Simple, deterministic browser tasks; the point is
# harness overhead (wall time, model turns, browser calls), not task difficulty.
# Each task has an expected answer regex -> PASS/FAIL. Prints one line per task + totals.
# Usage: LAB_XDG=... sh bench.sh [prefix]
cd "$(dirname "$0")"; P=${1:-bench}; H=https://the-internet.herokuapp.com
T=0; TT=0; TM=0; TC=0; PASS=0; N=0
b() { short="$1"; name="$P-$1"; want="$2"; shift 2; t0=$(date +%s)
  LAB_TIMEOUT=${LAB_TIMEOUT:-150} sh run.sh "$name" "$*" > /dev/null 2>&1
  s=$(( $(date +%s) - t0 )); c=$(grep -c '▐' "$name.log"); m=$(grep -c 'calling model' "$name.log")
  a=$(awk '/calling model\.\.\./{b="";next}/turn 1 ended|session ended/{next}{b=b" "$0}END{print b}' "$name.log" | tr -s ' ')
  if printf '%s' "$a" | grep -qiE "$want"; then r=PASS; PASS=$((PASS+1)); else r=FAIL; fi
  N=$((N+1)); TT=$((TT+s)); TM=$((TM+m)); TC=$((TC+c))
  printf '%-16s %s %4ss turns %2s calls %2s | %s\n' "$short" "$r" "$s" "$m" "$c" "$(printf '%s' "$a" | cut -c1-80)"; }
b read      '1348'                 "What year was the Galata Tower completed, per its English Wikipedia article? Year only."
b title     'Example Domain'       "Open https://example.com and report the page heading."
b click     'Delete'               "On $H/add_remove_elements/ click 'Add Element' 3 times and report how many Delete buttons exist."
b checkbox  'checked'              "On $H/checkboxes make both checkboxes checked and report their states."
b dropdown  'Option 2'             "On $H/dropdown select Option 2 and report the selected option."
b login     'secure area'          "On $H/login log in with the credentials shown on the page and report the flash message."
b keypress  'ENTER'                "On $H/key_presses press Enter in the input and report the result text."
b alert     'You (successfully clicked|clicked: Ok)' "On $H/javascript_alerts click 'Click for JS Confirm', accept it, and report the result text."
b newtab    'New Window'           "On $H/windows click 'Click Here' and report the heading of the page it opens."
b dynamic   'Hello World'          "On $H/dynamic_loading/1 click Start and report the text that appears."
b table     'Doe|Conway|Bach|Smith' "On $H/tables report the last name of the person with the largest Due amount in Example 1."
b upload    'sample_resume' "On $H/upload upload C:/Users/you/Documents/sample_resume.pdf and report the confirmed file name."
echo "TOTAL $PASS/$N pass | ${TT}s | turns $TM | calls $TC | avg $((TT/N))s/task"

#!/bin/sh
# hard.sh: hard-primitive tier of bench.sh (frames, shadow DOM, drag, hover, right-click,
# sliders, modals, big DOM, auth, slow pages, ARIA widgets). Same output format.
# Each task has an expected answer regex -> PASS/FAIL. Prints one line per task + totals.
# Usage: LAB_XDG=... sh hard.sh [prefix]
cd "$(dirname "$0")"; P=${1:-bench}; H=https://the-internet.herokuapp.com
T=0; TT=0; TM=0; TC=0; PASS=0; N=0
b() { short="$1"; name="$P-$1"; want="$2"; shift 2; t0=$(date +%s)
  LAB_TIMEOUT=${LAB_TIMEOUT:-150} sh run.sh "$name" "$*" > /dev/null 2>&1
  s=$(( $(date +%s) - t0 )); c=$(grep -c '▐' "$name.log"); m=$(grep -c 'calling model' "$name.log")
  a=$(awk '/calling model\.\.\./{b="";next}/turn 1 ended|session ended/{next}{b=b" "$0}END{print b}' "$name.log" | tr -s ' ')
  if printf '%s' "$a" | grep -qiE "$want"; then r=PASS; PASS=$((PASS+1)); else r=FAIL; fi
  N=$((N+1)); TT=$((TT+s)); TM=$((TM+m)); TC=$((TC+c))
  printf '%-16s %s %4ss turns %2s calls %2s | %s\n' "$short" "$r" "$s" "$m" "$c" "$(printf '%s' "$a" | cut -c1-80)"; }
W=https://www.w3.org/WAI/ARIA/apg/patterns/combobox/examples
b frames    'MIDDLE'               "On $H/nested_frames report the text shown in the middle frame."
b shadow    'different text'       "On $H/shadowdom report the text of the first list item inside the second custom element."
b drag      'B, ?A'                "On $H/drag_and_drop drag box A onto box B, then report the two box headers left to right as 'X, Y'."
b hover     'user1'                "On $H/hovers hover the first avatar and report the name it shows."
b rclick    'context menu'         "On $H/context_menu right-click the box and report the alert message."
b slider    '\b4(\.0)?\b'       "On $H/horizontal_slider set the slider to 4 and report the displayed value."
b enable    "enabled"              "On $H/dynamic_controls click Enable, type hi in the input and report the status message."
b modal     'Entry Ad'             "On $H/entry_ad close the modal and report the page heading."
b bigdom    '50\.50'              "On $H/large report the text of the table cell at row 50, column 50."
b auth      'Congratulations'      "Open $H/basic_auth (username admin, password admin) and report the page message."
b slow      'Slow Resources'       "Open $H/slow and report the page heading."
b combo     'Wyoming'              "On $W/combobox-autocomplete-list/ choose Wyoming in the State combobox and report the field value."
b date      '3/15/2027|03/15/2027' "On $W/combobox-datepicker/ pick March 15 2027 with the date picker and report the date field value."
echo "TOTAL $PASS/$N pass | ${TT}s | turns $TM | calls $TC | avg $((TT/N))s/task"

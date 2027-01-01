#!/usr/bin/env bash
test -f "$1/index.html" && echo PASS || echo FAIL

#!/bin/sh
# Reload the Cortex Chrome extension and make sure the hub is back up.
cd "$(dirname "$0")"; node call.cjs reload_self >/dev/null 2>&1; sleep 5
curl -s 127.0.0.1:19335/status >/dev/null || { (node ~/.config/cortex/mentor-bridge.cjs --hub >/dev/null 2>&1 &); sleep 6; }
curl -s 127.0.0.1:19335/status | grep -o '"extensionConnected":[a-z]*'

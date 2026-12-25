#!/bin/sh
# The walk replaces the pairing of the simulator’s ordinary app, so never pair the simulator with your home gateway.
# With a booted iPhone, run all eight parts or name the parts to repeat, e.g. walk.sh calls.
# SIM selects the UDID. Each selected part replaces its results in .cache/walk/<part>/.
# HOST_VOICE=1 starts the gateway with run-sim.sh host, so calls go through host IMS;
# HOST_VOICE=evs with run-sim.sh host evs, whose needs are said there.
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
exec python3 -I "$(dirname "$0")/walk.py" "$@"

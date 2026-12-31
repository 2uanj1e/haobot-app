"""Host side of the simulator walk. The UI runner only talks to loopback."""
import contextlib
from datetime import datetime, timedelta, timezone
import fcntl
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import selectors
import shutil
import signal
import socket
import subprocess as sp
import sys
import tempfile
import threading
import time

DEV = Path(__file__).resolve().parent
ROOT = DEV.parents[1]
OUTPUT = ROOT / ".cache/walk"
APP = "app.phonehandoff.ios"
PARTS = {"light": "PageWalk", "dark": "PageWalk", "large": "PageWalk",
         "behaviour": "BehaviourWalk", "offline": "OutageWalk/testOffline", "frozen": "OutageWalk/testFrozen",
         "single": "PageWalk", "calls": "CallWalk"}
CALL_ROUNDS = ("single-light", "dual-light", "dual-dark", "dual-large")
HOST_VOICE = os.getenv("HOST_VOICE") in ("1", "evs")
EVS = os.getenv("HOST_VOICE") == "evs"
SECONDARY_CASES = {"test18SecondaryCard", "test19SecondaryDelay", "test38LongCardStatus"}


class Problem(Exception):
    pass


def output(*args, timeout=30):
    try:
        return sp.check_output(args, stderr=sp.DEVNULL, timeout=timeout, text=True)
    except (sp.SubprocessError, OSError):
        raise Problem(f"{Path(args[0]).name} {args[1]} failed or timed out.") from None


def asleep():
    """Seconds this Mac has spent asleep since boot. XCTest stalls while it sleeps."""
    return time.clock_gettime(time.CLOCK_MONOTONIC) - time.clock_gettime(time.CLOCK_UPTIME_RAW)


def booted_phones():
    devices = json.loads(output("xcrun", "simctl", "list", "devices", "booted", "-j"))["devices"]
    return [d["udid"].upper() for ds in devices.values() for d in ds if d["state"] == "Booted"
              and "iPhone" in d.get("deviceTypeIdentifier", d["name"])]


def destination():
    phones = booted_phones()
    sim = os.getenv("SIM")
    if sim and sim.upper() in phones:
        return sim.upper()
    if sim:
        raise Problem("$SIM must identify a booted iPhone simulator.")
    if not phones:
        raise Problem("No iPhone simulator is booted.")
    if len(phones) > 1:
        raise Problem("Several iPhones are booted. Set SIM to the intended UDID.")
    return phones[0]


def free_ports():
    for port in (9191, 9192):
        with socket.socket() as s:
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                s.bind(("127.0.0.1", port))
            except OSError:
                raise Problem(f"Port {port} is in use. The walk cannot start.") from None


def until(description, seconds, condition):
    deadline = time.monotonic() + seconds
    while True:
        result = condition()
        if result:
            return result
        if time.monotonic() >= deadline:
            raise Problem(description)
        time.sleep(0.15)


def stop_group(proc):
    # run-sim.sh may still be building, seeding, waiting, or have a stopped child.
    # Popen remembers when the offline check has already reaped this launcher.
    if proc.returncode is not None:
        return
    for sig in (signal.SIGCONT, signal.SIGTERM):
        with contextlib.suppress(ProcessLookupError):
            os.killpg(proc.pid, sig)
    def gone():
        proc.poll()  # reap the leader before checking its group
        try:
            os.killpg(proc.pid, 0)
        except ProcessLookupError:
            return True
        except PermissionError:
            # macOS can deny the existence check while the group leader is exiting.
            return False
    try:
        until("Process group did not exit.", 5, gone)
    except Problem:
        with contextlib.suppress(ProcessLookupError):
            os.killpg(proc.pid, signal.SIGKILL)
        until("Could not stop the walk's process group.", 5, gone)
    proc.wait(timeout=5)


def pairing_link(pipe):
    pattern = rb"^phonehandoff://pair\?server=http%3A%2F%2F127\.0\.0\.1%3A9191&code=[a-f0-9]+\n"
    pending = b""
    deadline = time.monotonic() + 180
    with selectors.DefaultSelector() as reader:
        reader.register(pipe, selectors.EVENT_READ)
        while reader.select(max(0, deadline - time.monotonic())):
            chunk = os.read(pipe.fileno(), 4096)
            if not chunk:
                raise Problem("run-sim.sh exited before pairing was available.")
            pending += chunk
            match = re.search(pattern, pending, re.M)
            if match:
                return match[0].decode().strip()
            pending = pending[-8192:]
            if time.monotonic() >= deadline:
                break
    raise Problem("Timed out starting the seeded gateway.")


def call_trace(work):
    # The simulated AT port normally replies OK without logging commands.
    # Only this disposable build traces the walk's one key. Never log other commands.
    source = ROOT / "internal/agent/simmodem/at.go"
    needle = "cmd = strings.TrimSpace(cmd)"
    code = source.read_text()
    if code.count(needle) != 1:
        raise Problem("Cannot instrument the simulated modem for the keypad check.")
    traced = work / "at.go"
    traced.write_text(code.replace(needle, needle + '\n\t\tif cmd == "AT+VTS=1" { fmt.Println(p.device.Name(), cmd) }'))
    # With HOST_VOICE the key reaches the simulated IMS core over RTP instead.
    core = ROOT / "internal/agent/simims/call.go"
    key = "s.dtmf = append(s.dtmf, k)"
    core_code = core.read_text()
    if core_code.count(key) != 1:
        raise Problem("Cannot instrument the simulated IMS core for the keypad check.")
    core_traced = work / "call.go"
    core_traced.write_text(core_code.replace(key, key + '\n\t\t\t\tif k == \'1\' { fmt.Println(s.number, "DTMF 1") }'))
    overlay = work / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(source): str(traced), str(core): str(core_traced)}}))
    return {**os.environ, "GOFLAGS": (os.getenv("GOFLAGS", "") + " -overlay=" + str(overlay)).strip()}


@contextlib.contextmanager
def gateway(single=False, trace=None):
    free_ports()
    args = [DEV / "run-sim.sh", *(["host"] if HOST_VOICE else []), *(["evs"] if EVS else []), *(["single"] if single else [])]
    proc = sp.Popen(args, stdout=sp.PIPE, stderr=sp.DEVNULL, env=call_trace(trace) if trace else None,
                    start_new_session=True, cwd=ROOT)
    try:
        link = pairing_link(proc.stdout)
        children = output("pgrep", "-P", str(proc.pid), "-x", "haobot-sim").split()
        if len(children) != 1:
            raise Problem("Could not identify the simulator gateway child.")
        pid = int(children[0])
        if single:
            cards = admin("/api/status")["devices"]
            if [(card["id"], card["name"]) for card in cards] != [("866000000001001", "主号")]:
                raise Problem("Expected exactly one simulated card named 主号.")
        if HOST_VOICE:
            names = ("sim0",) if single else ("sim0", "sim1")
            until("The simulated cards did not register host IMS.", 10, lambda: all(
                f"{name}：主机已登记 IMS" in (ROOT / ".cache/sim-app/log").read_text(errors="replace") for name in names))
        yield proc, pid, link
    finally:
        proc.stdout.close()
        stop_group(proc)


def admin(path, method="GET", payload=None):
    data = output("curl", "--noproxy", "*", "-fsS", "--max-time", "4", "-X", method, "-b",
                  ROOT / ".cache/sim-app/cookies",
                  *(["-H", "Content-Type: application/json", "--data-binary", json.dumps(payload)] if payload is not None else []),
                  "http://127.0.0.1:9191" + path)
    return json.loads(data)


def reset_simulated_calls(single):
    """Clear a prior case even if its app exited before XCTest ran teardown."""
    expected = {"sim0": "866000000001001"}
    if not single:
        expected["sim1"] = "866000000001002"
    url = "http://127.0.0.1:9192/devices"
    curl = ("curl", "--noproxy", "*", "-sS", "--max-time", "4")

    def idle():
        devices = json.loads(output(*curl, "-f", url))
        if {d["name"]: d["imei"] for d in devices} != expected:
            raise Problem("Unexpected cards on the simulator control port.")
        busy = [d["name"] for d in devices if d["call"]]
        for name in busy:
            status = output(*curl, "-X", "POST", "-o", os.devnull, "-w", "%{http_code}", f"{url}/{name}/hangup")
            # An assistant can finish between the snapshot and the remote hangup.
            if status not in ("200", "409"):
                raise Problem("The simulator refused the cleanup hangup.")
        if busy:
            return False
        cards = admin("/api/status")["devices"]
        return sorted(c["id"] for c in cards) == sorted(expected.values()) and all(not c["calls"] for c in cards)

    until("The simulated modem and gateway did not return to idle.", 20, idle)
    if HOST_VOICE:
        for name in expected:
            for action in ("line-good", "signal-good", "restore-audio"):
                output(*curl, "-f", "-X", "POST", "-o", os.devnull, f"{url}/{name}/{action}")


def rule_fixture(pages, focus=False):
    # The UI drives the actual switches. Seed the two clock values before
    # launching so the behaviour case works in any simulator time zone.
    now = datetime.now(timezone(timedelta(hours=8)))
    quiet = {"enabled": False, "from": (now - timedelta(hours=1)).strftime("%H:%M"),
             "to": (now + timedelta(hours=1)).strftime("%H:%M")}
    rules = []
    if pages:
        quiet = {"enabled": True, "from": "23:00", "to": "07:00"}
        rules = [{"number": "13900000003", "action": "ring", "note": "送货联系"},
                 {"number": "", "action": "assistant", "note": ""}]
    else:
        reset_simulated_calls(False)
        admin("/api/settings/assistant", "PATCH", {"enabled": True, "ringDelaySec": 30})
    quiet["override"] = ""
    admin("/api/settings/calls", "PUT", {"decline": "assistant", "quiet": quiet, "rules": rules})
    if focus:
        admin("/api/call-rules/quiet-now", "PUT", {"on": True, "source": "focus", "until": ""})


def recording_fixture():
    # This directory belongs to this walk's freshly seeded run-sim.sh.
    # Only the synthetic copy is older than a week.
    folder = ROOT / ".cache/sim-app"
    recordings = folder / "recordings"
    with (recordings / "retention.wav").open("xb") as dest:
        dest.write((recordings / "sample.wav").read_bytes())
    output("sqlite3", "-bail", folder / "haobot.db", """
        INSERT INTO calls (device_id, peer, number, direction, status, started_at, ended_at,
                           recording, handled_by, transcript, summary)
        VALUES ('866000000001001','13900000094','13900000094','in','completed',
                unixepoch()-15*86400,unixepoch()-15*86400+6,'retention.wav','assistant',
                '[{"role":"caller","text":"测试","at":"2026-11-28T03:00:00Z","final":true}]','{"brief":"保留文字"}');
    """)


def check_rules(path):
    def settings():
        return admin("/api/settings/calls")

    def record(number):
        return next((c for c in admin("/api/calls")["items"]
                     if c["deviceId"] == "866000000001001" and c["number"] == number), None)

    if path == "/rules-decline":
        until("The decline choice was not saved.", 6, lambda: settings()["decline"] == "hangup")
    elif path in ("/rules-declined", "/rules-blocked"):
        automatic = path == "/rules-blocked"
        number = "13900000002" if automatic else "13900000081"
        def rejected():
            call = record(number)
            if not call or not call["endedAt"]:
                return False
            if call["status"] != "rejected" or call["answeredAt"] or call["handledBy"] == "assistant":
                raise Problem("The simulated incoming call was answered or missed instead of declined.")
            if (call["handledBy"] == "rule") != automatic:
                raise Problem("The rejection came from the wrong action.")
            return True
        until("The simulated rejection was not recorded.", 8, rejected)
        if automatic and any(c["number"] == number for c in admin("/api/calls/callbacks")["items"]):
            raise Problem("A blocked caller appeared in pending callbacks.")
    elif path == "/rules-quiet":
        until("Quiet hours were not enabled.", 6, lambda: settings()["quiet"]["enabled"])
        quiet = settings()["quiet"]
        hm = datetime.now(timezone(timedelta(hours=8))).strftime("%H:%M")
        start, end = quiet["from"], quiet["to"]
        if not (start <= hm < end if start < end else hm >= start or hm < end):
            raise Problem("The saved quiet period does not contain the current Beijing time.")
    elif path == "/rules-immediate":
        call = record("13900000082")
        if not call or call["handledBy"] != "assistant" or not call["answeredAt"]:
            raise Problem("The assistant did not pick up during quiet hours.")
        def instant(value):
            return datetime.fromisoformat(value.replace("Z", "+00:00"))
        if instant(call["answeredAt"]) - instant(call["startedAt"]) > timedelta(seconds=3):
            raise Problem("The assistant waited for the normal ring delay during quiet hours.")
    elif path == "/rules-idle":
        until("The quiet call did not end.", 8, lambda: all(not c["calls"] for c in admin("/api/status")["devices"]))
    elif path in ("/rules-saved", "/rules-edited", "/rules-deleted"):
        action = "ring" if path == "/rules-edited" else "hangup"
        wanted = [] if path == "/rules-deleted" else [{"number": "13900000002", "action": action, "note": ""}]
        def saved():
            cfg = settings()
            return cfg["decline"] == "hangup" and not cfg["quiet"]["enabled"] and cfg["rules"] == wanted
        until("The saved rule list or the other call settings did not match.", 6, saved)
    else:
        raise Problem("Unknown call settings check.")


def synced(sim):
    container = output("xcrun", "simctl", "get_app_container", sim, APP, "data").strip()
    cache = Path(container) / "Library/Application Support/Copy"
    files = ["status.json", "callbacks.json"]
    for name in ("messages", "calls"):
        blocks = admin("/api/app/" + name)["blocks"]
        if not blocks:
            raise Problem(f"The seeded gateway has no {name} blocks.")
        files.extend(f"{name}-{b['id']}-{b['hash']}.json" for b in blocks)
    until("The full message, call, status and callback cache was not saved.", 25,
          lambda: all((cache / name).is_file() for name in files))


class SimulatorAppearance:
    """Verify the selected simulator's rendered system UI before trusting its setting."""
    def __init__(self, sim, work):
        self.sim = sim
        self.reader = work / "appearance-reader"
        self.screenshot = work / "appearance.png"
        self.log = None
        self.original = self.setting()
        self.verified = None
        self.dark_verified = False
        self.restarted = False
        self.touched = False
        output("xcrun", "--sdk", "macosx", "swiftc", "-module-cache-path", ROOT / ".cache/walk-swift",
               DEV / "WalkAppearance.swift", DEV.parent / "HandoffUITests/WalkPixels.swift", "-o", self.reader, timeout=90)

    def setting(self):
        value = output("xcrun", "simctl", "ui", self.sim, "appearance").strip().lower()
        match = re.search(r"\b(light|dark)$", value)
        if not match:
            raise Problem("Could not read the selected iPhone's appearance.")
        return match[1]

    def record(self, message):
        if self.log:
            with self.log.open("a") as stream:
                stream.write("Simulator appearance: " + message + "\n")

    def pixels_match(self, style):
        # Settings is a system surface with a predictable light/dark background.
        # Wait through the foreground transition and require two stable samples.
        output("xcrun", "simctl", "launch", self.sim, "com.apple.Preferences", timeout=8)
        deadline = time.monotonic() + 5
        matching_since = None
        last = None
        while time.monotonic() < deadline:
            output("xcrun", "simctl", "io", self.sim, "screenshot", self.screenshot, timeout=5)
            last = output(self.reader, self.screenshot, timeout=3).strip()
            if last not in ("light", "dark"):
                raise Problem("Could not measure the simulator screenshot.")
            if last == style:
                if matching_since is None:
                    matching_since = time.monotonic()
                elif time.monotonic() - matching_since >= 0.7:
                    return True
            else:
                matching_since = None
            time.sleep(0.2)
        if last == style:
            raise Problem(f"Settings just changed to {style}, but its pixels did not settle in time.")
        self.record(f"requested {style}, Settings pixels measured {last}")
        return False

    def set(self, style):
        self.touched = True
        self.verified = None
        self.apply_setting(style)
        if not self.pixels_match(style):
            if self.restarted:
                raise Problem(f"Settings pixels still disagree with {style} after the single SpringBoard recovery.")
            self.restarted = True
            self.record("restarting only the selected simulator’s SpringBoard, once")
            output("xcrun", "simctl", "spawn", self.sim, "launchctl", "kickstart", "-k",
                   "user/501/com.apple.SpringBoard", timeout=12)
            def settings_ready():
                try:
                    output("xcrun", "simctl", "launch", self.sim, "com.apple.Preferences", timeout=3)
                    return True
                except Problem:
                    return False
            until("SpringBoard did not return on the selected simulator.", 15, settings_ready)
            self.apply_setting(style)
            if not self.pixels_match(style):
                raise Problem(f"SpringBoard restarted, but Settings screenshots still do not show {style}.")
        self.record(f"Settings screenshot verified {style}")
        self.verified = style
        self.dark_verified |= style == "dark"

    def apply_setting(self, style):
        output("xcrun", "simctl", "ui", self.sim, "appearance", style, timeout=5)
        until("The simulator appearance setting did not update.", 4, lambda: self.setting() == style)

    def restore(self):
        if self.touched and (self.verified != self.original or self.setting() != self.original):
            self.set(self.original)


def paste_writer(work):
    """`simctl pbcopy` can report success and write nothing (macOS 27.3.1), so a program in the simulator copies."""
    tool = work / "paste-writer"
    output("xcrun", "--sdk", "iphonesimulator", "swiftc", "-target", "arm64-apple-ios18.0-simulator",
           "-module-cache-path", ROOT / ".cache/walk-swift", DEV / "walk-paste.swift", "-o", tool, timeout=90)
    return tool


@contextlib.contextmanager
def controls(part, sim, launcher, gateway_pid, appearance, paste, variant=None):
    # Expose only this round's actions. Cookies and signals stay on the host.
    key = secrets.token_hex(16)
    def signal_gateway(sig):
        if launcher.poll() is not None or os.getpgid(gateway_pid) != launcher.pid:
            raise Problem("The walk's original gateway has exited.")
        os.kill(gateway_pid, sig)

    saved_card = None
    resume_timer = None
    def resume_forwarding():
        with contextlib.suppress(ProcessLookupError, Problem):
            signal_gateway(signal.SIGCONT)


    card_path = "/api/devices/866000000001002"
    def restore_card():
        nonlocal saved_card
        if saved_card is not None:
            admin(card_path, "PATCH", saved_card)
            saved_card = None

    audio_record = None
    assistant_record = None
    key_log_start = 0
    def call_check(path):
        nonlocal assistant_record, audio_record, key_log_start
        signal_gateway(0)
        single = variant == "single-light"
        card_id = "866000000001001" if single else "866000000001002"
        def card():
            return next(c for c in admin("/api/status")["devices"] if c["id"] == card_id)
        if path == "/call-reset":
            reset_simulated_calls(single)
            assistant_record = None
            # The owner's keypad and the simulated queue both press 1.
            key_log_start = (ROOT / ".cache/sim-app/log").stat().st_size
        elif path == "/call-ready":
            expected = ["866000000001001"] if single else ["866000000001001", "866000000001002"]
            if sorted(c["id"] for c in admin("/api/status")["devices"]) != expected or len(admin("/api/app/devices")["items"]) != 1:
                raise Problem("Expected one paired phone on the selected simulated cards.")
            if any(c["calls"] for c in admin("/api/status")["devices"]):
                raise Problem("A new call appeared before the walk action.")
            admin("/api/settings/assistant", "PATCH", {"ringDelaySec": 30})
        elif path == "/call-dialing":
            until("The dial pad did not call the test number on the selected simulator card.", 25,
                  lambda: any(c["number"] == "13900000000" and not c["incoming"] and c["state"] == "alerting"
                              for c in card()["calls"]))
        elif path == "/call-connected":
            until("No active call with an audio listener on the simulator.", 12,
                  lambda: (c := card())["audio"]["listeners"] == 1 and any(x["state"] == "active" for x in c["calls"]))
        elif path == "/call-waiting-held":
            since = time.monotonic()
            def waiting_held_stable():
                live = card()
                calls = {x["number"]: x["state"] for x in live["calls"]}
                if len(live["calls"]) != 2 or calls.get("13900000003") != "held" or calls.get("13900000004") != "active":
                    return False
                if live["audio"]["listeners"] != 1:
                    return False
                return time.monotonic() - since > 2.0
            until("Call 2 did not stay active >2s with Call 1 held and live audio.", 12, waiting_held_stable)
        elif path == "/call-waiting-swapped":
            def waiting_swapped():
                live = card()
                calls = {x["number"]: x["state"] for x in live["calls"]}
                return (len(live["calls"]) == 2 and calls.get("13900000003") == "active"
                        and calls.get("13900000004") == "held" and live["audio"]["listeners"] == 1)
            until("Calls did not swap with live audio.", 12, waiting_swapped)
        elif path == "/call-audio-before":
            live = card()
            if live["audio"]["listeners"] != 1 or len(live["calls"]) != 1:
                raise Problem("Expected one attached call before the media cut.")
            audio_record = live["calls"][0]["recordId"]
        elif path in ("/call-audio-cut", "/call-audio-back"):
            wanted = int(path == "/call-audio-back")
            def same_leg():
                live = card()
                if not audio_record or not any(c["recordId"] == audio_record and c["state"] == "active" for c in live["calls"]):
                    raise Problem("Media recovery replaced or ended the original call.")
                return live["audio"]["listeners"] == wanted
            until("Audio listener count did not recover as expected.", 10, same_leg)
        elif path == "/call-queue-initial":
            until("No explicit first key or fixed greeting not armed.", 2.5, lambda: any(
                (q := x.get("queue")) and q.get("lastKey") == "7" and q.get("presses") == 1 and q.get("greeting") == "armed"
                for x in card()["calls"]))
        elif path in ("/call-queue-silent", "/call-queue-speaking"):
            expected = ("playing", "played") if path.endswith("speaking") else ("off", None)
            until("Greeting state did not match the caller's choice.", 4, lambda: any(
                (q := x.get("queue")) and q.get("greeting") in expected and q.get("canReplay")
                for x in card()["calls"]))
        elif path == "/call-dtmf":
            log = ROOT / ".cache/sim-app/log"
            def keys():
                return log.read_bytes()[key_log_start:].decode(errors="replace").splitlines()
            module = ("sim0" if single else "sim1") + " AT+VTS=1"
            if HOST_VOICE:
                expected = ("13800001001" if single else "13800001002") + " DTMF 1"
                until("Missing key 1 at the simulated IMS core.", 6,
                      lambda: keys().count(expected) == 1)
                if module in keys():
                    raise Problem("The key went to the module, not over host IMS.")
            else:
                until("Missing AT+VTS=1 at the simulated modem.", 6,
                      lambda: keys().count(module) == 1)
        elif path == "/call-declined":
            until("The simulated assistant did not answer the declined call.", 20, lambda: card()["assistant"]["active"])
        elif path == "/call-automatic":
            admin("/api/settings/assistant", "PATCH", {"ringDelaySec": 5})
            assistant_record = None
        elif path in ("/call-listening", "/call-observing"):
            def joined():
                current = card()
                ai, audio = current["assistant"], current["audio"]
                if ai["active"] and ai["lines"] and audio["listeners"] == int(path == "/call-listening"):
                    if audio["micFrames"] != 0:
                        raise Problem("The assistant call unexpectedly received microphone audio.")
                    return ai["recordId"]
            assistant_record = until("Wrong assistant or listener state.", 4, joined)
        elif path == "/call-taken":
            # Observe longer than one 1.5-second script interval while the
            # very same call is still active. An early hangup cannot pass.
            since = time.monotonic()
            def still_taken():
                current = card()
                ai = current["assistant"]
                if ai["active"] or ai["lines"] or not any(
                    c["recordId"] == assistant_record and c["state"] == "active" for c in current["calls"]
                ):
                    raise Problem("The call ended or the assistant continued after takeover.")
                return time.monotonic() - since > 1.6
            until("Could not check the next assistant turn.", 5, still_taken)
        elif path in ("/call-no-summary", "/call-summary"):
            def completed():
                return next((c for c in admin("/api/calls")["items"]
                             if c["id"] == assistant_record and c["deviceId"] == card_id
                             and c["status"] == "completed" and c["endedAt"]), None)
            saved = until("The assistant's call was not saved as completed.", 8, completed)
            if path == "/call-no-summary":
                if saved["summary"] is not None:
                    raise Problem("A taken-over call has a summary.")
            elif (saved["summary"] or {}).get("brief") != "快递：问东西能不能放门口" or len(saved["transcript"] or []) != 5:
                raise Problem("The completed assistant call is missing its summary or transcript.")
        else:
            raise Problem("Unknown call check.")

    class Control(http.server.BaseHTTPRequestHandler):
        def setup(self):
            super().setup()
            self.connection.settimeout(8)

        def log_message(self, *args):
            pass

        def do_POST(self):
            nonlocal resume_timer, saved_card
            if self.headers.get("X-Walk-Key") != key or self.headers.get("Origin"):
                self.send_error(403)
                return
            try:
                if part in ("behaviour", "offline", "calls") and self.path == "/pasteboard":
                    data = sp.check_output(["xcrun", "simctl", "pbpaste", sim], stderr=sp.DEVNULL, timeout=8)
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(data)
                    return
                if self.path == "/paste":
                    size = int(self.headers.get("Content-Length", 0))
                    if not 0 < size <= 2048:
                        raise Problem("Invalid simulator paste fixture length.")
                    text = json.loads(self.rfile.read(size))["text"]
                    sp.run(["xcrun", "simctl", "spawn", sim, paste], input=text.encode(),
                           stdout=sp.DEVNULL, stderr=sp.DEVNULL, timeout=8, check=True)
                elif part == "calls" and self.path.startswith("/call-"):
                    call_check(self.path)
                elif part in ("light", "dark", "large", "single", "offline") and self.path == "/recordings-fixture":
                    signal_gateway(0)
                    recording_fixture()
                elif part in ("light", "dark", "large", "single", "offline") and self.path == "/recordings-unchanged":
                    signal_gateway(0)
                    until("Forever was not saved.", 8, lambda: admin("/api/settings/assistant")["keepDays"] == -1)
                    if admin("/api/settings/recordings") != {"count": 2, "bytes": 192088}:
                        raise Problem("The two simulated recordings were not preserved.")
                    preview = admin("/api/settings/recordings?keepDays=7")
                    if preview["count"] != 1 or preview["bytes"] != 96044:
                        raise Problem("The preview did not identify exactly the older WAV.")
                elif part in ("light", "dark", "large", "single") and self.path in ("/rules-pages", "/rules-focus"):
                    signal_gateway(0)
                    rule_fixture(pages=True, focus=self.path == "/rules-focus")
                elif part == "behaviour" and self.path.startswith("/rules-"):
                    signal_gateway(0)
                    if self.path == "/rules-start":
                        rule_fixture(pages=False)
                    else:
                        check_rules(self.path)
                elif part == "behaviour" and self.path == "/history-ringing":
                    until("History did not show the new ringing call.", 5, lambda: any(
                        c.get("name") == "老王" and c["status"] == "ringing" for c in admin("/api/calls")["items"]
                    ))
                elif part == "offline" and self.path in ("/appearance-light", "/appearance-dark"):
                    appearance.set(self.path.removeprefix("/appearance-"))
                elif part in ("light", "dark", "large") and self.path == "/long-card-title":
                    if saved_card is None:
                        card = next((c for c in admin("/api/status")["devices"] if c["id"] == "866000000001002"), None)
                        if card is None:
                            raise Problem("The seeded secondary simulator card is missing.")
                        saved_card = {"name": card["name"], "enabled": card["enabled"]}
                    admin(card_path, "PATCH", {"name": "家庭短信备用号码" * 3, "enabled": False})
                elif part in ("light", "dark", "large") and self.path == "/restore-card-title":
                    restore_card()
                elif part in ("light", "dark", "large", "single") and self.path == "/card-pickers":
                    path = "/api/settings/assistant"
                    if admin(path)["enabled"] is not True:
                        admin(path, "PATCH", {"enabled": True})
                    if admin(path)["enabled"] is not True:
                        raise Problem("The seeded gateway did not retain its enabled AI setting.")
                elif part in ("offline", "frozen") and self.path == "/" + part:
                    synced(sim)
                    signal_gateway(signal.SIGSTOP if part == "frozen" else signal.SIGTERM)
                    if part == "offline":
                        until("The gateway did not finish stopping.", 15,
                              lambda: launcher.poll() is not None and port_closed())
                    else:
                        until("The gateway did not stop.", 5,
                              lambda: "T" in output("ps", "-o", "stat=", "-p", str(gateway_pid)))
                elif part in ("light", "dark", "large", "single") and self.path in ("/hold-forwarding", "/resume-forwarding"):
                    if resume_timer:
                        resume_timer.cancel()
                    if self.path == "/hold-forwarding":
                        signal_gateway(signal.SIGSTOP)
                        # XCTest may end this case immediately on an Objective-C exception.
                        resume_timer = threading.Timer(15, resume_forwarding)
                        resume_timer.start()
                    else:
                        resume_forwarding()
                elif part == "single" and self.path == "/single-sms-sent":
                    devices = json.loads(output("curl", "--noproxy", "*", "-fsS", "--max-time", "4",
                                                "http://127.0.0.1:9192/devices"))
                    if len(devices) != 1 or devices[0]["name"] != "sim0" or not any(
                        msg["to"] == "13800000077" and msg["text"] == "walk single-card SMS"
                        for msg in devices[0]["sent"]
                    ):
                        raise Problem("The sole simulated modem did not send the test SMS.")
                elif part == "single" and self.path == "/restore-primary-name":
                    admin("/api/devices/866000000001001", "PATCH", {"name": "主号"})
                elif part == "behaviour" and self.path == "/thread-arrival":
                    container = output("xcrun", "simctl", "get_app_container", sim, APP, "data").strip()
                    cache = Path(container) / "Library/Application Support/Copy"
                    def received():
                        for block in cache.glob("messages-*.json"):
                            with contextlib.suppress(FileNotFoundError):
                                if b"walk-incoming-at-anchor" in block.read_bytes():
                                    return True
                        return False
                    until("The incoming long-thread SMS did not sync to the phone.", 15, received)
                elif part in ("behaviour", "single") and self.path == "/forwarding-simulator":
                    signal_gateway(0)  # Confirm the original haobot-sim child still belongs to this launcher.
                elif part == "behaviour" and self.path == "/remove":
                    phones = admin("/api/app/devices")["items"]
                    if len(phones) != 1:
                        raise Problem("Expected exactly one paired simulator phone.")
                    admin("/api/app/devices/" + str(int(phones[0]["id"])), "DELETE")
                elif part == "behaviour" and self.path == "/contacts":
                    output("xcrun", "simctl", "privacy", sim, "reset", "contacts", APP)
                else:
                    self.send_error(404)
                    return
                self.send_response(204)
                self.end_headers()
            except (Problem, OSError, ValueError, KeyError, sp.SubprocessError) as error:
                self.send_response(409)
                self.end_headers()
                self.wfile.write(str(error).encode() if isinstance(error, Problem) else b"Host action failed.")

    with http.server.HTTPServer(("127.0.0.1", 0), Control) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield {"TEST_RUNNER_WALK_CONTROL": f"http://127.0.0.1:{server.server_port}",
                   "TEST_RUNNER_WALK_KEY": key,
                   "TEST_RUNNER_HOST_VOICE": "1" if HOST_VOICE else "0"}
        finally:
            server.shutdown()
            thread.join()
            restore_card()
            if resume_timer:
                resume_timer.cancel()
                resume_timer.join()
                resume_forwarding()
            if part == "frozen":
                with contextlib.suppress(ProcessLookupError, Problem):
                    signal_gateway(signal.SIGCONT)


def port_closed():
    with socket.socket() as s:
        s.settimeout(0.3)
        return s.connect_ex(("127.0.0.1", 9191)) != 0


def redact(text):
    text = re.sub(r'phonehandoff://pair[^\s\'"<>]*', '[pairing link]', text, flags=re.I)
    return re.sub(r'(?i)(?:code(?:=|%3D)|X-Walk-Key\s*[:=]\s*)[0-9a-f]{12,}', '[redacted]', text)


def xcode(args, log, timeout, env=None):
    # XCTest echoes the URL passed to open(). Redact it before writing each log line.
    with log.open("a", buffering=1) as dst:
        proc = sp.Popen(["xcodebuild", *args], env=env, cwd=ROOT, stdout=sp.PIPE,
                        stderr=sp.STDOUT, text=True, errors="replace", start_new_session=True)
        errors = []
        last_test_activity = None
        def copy_log():
            nonlocal last_test_activity
            try:
                with proc.stdout as stream:
                    for line in stream:
                        if env and (last_test_activity is not None or "Start Test at" in line):
                            last_test_activity = time.monotonic()
                        if env:
                            for field in ("TEST_RUNNER_WALK_KEY", "TEST_RUNNER_PAIR_LINK"):
                                line = line.replace(env[field], "[redacted]")
                        dst.write(redact(line))
            except OSError as error:
                errors.append(error)
        reader = threading.Thread(target=copy_log, daemon=True)
        reader.start()
        try:
            deadline = time.monotonic() + timeout
            while proc.poll() is None:
                try:
                    proc.wait(timeout=1)
                except sp.TimeoutExpired:
                    pass
                stalled = last_test_activity is not None and time.monotonic() - last_test_activity > 150
                if proc.poll() is None and (stalled or time.monotonic() >= deadline):
                    reason = "No XCTest progress for 150 seconds." if stalled else "xcodebuild timed out."
                    dst.write("Walk stopped: " + reason + "\n")
                    proc.send_signal(signal.SIGINT)  # give Xcode time to finish its xcresult
                    try:
                        proc.wait(timeout=45)
                    except sp.TimeoutExpired:
                        stop_group(proc)
                    return 1
            status = proc.returncode
        finally:
            if proc.poll() is None:
                stop_group(proc)
            reader.join(timeout=10)
        if reader.is_alive() or errors:
            raise Problem("Could not finish writing xcodebuild.log.")
        return status


def unfinished_summary(log, part):
    # XCTest can stop mid-method without finalizing a result bundle.
    lines = []
    for text in log.read_text(errors="replace").splitlines():
        case = re.search(r"Test Case '-\[([^ ]+) ([^]]+)\]' started", text)
        if case:
            lines.append(f"Incomplete  {part}  {case[1]}/{case[2]}")
        if ": error: " in text:
            lines.append("FAIL  " + text.split(": error: ", 1)[1])
        elif text.startswith("Walk stopped:"):
            lines.append("FAIL  " + text)
    return lines


def results(bundle, tmp, folder, lines):
    nodes = json.loads(output("xcrun", "xcresulttool", "get", "test-results", "tests",
                              "--path", bundle))["testNodes"]
    cases = []
    def visit(node, case=""):
        if node["nodeType"] == "Test Case":
            case = node.get("nodeIdentifier", node["name"])
            cases.append((case, node.get("result", "unknown")))
            lines.append(f"{node.get('result', 'unknown')}  {folder.name}  {case}")
        elif node["nodeType"] == "Failure Message":
            message = " ".join(dict.fromkeys((node["name"], node.get("details", "")))).strip()
            message = " ".join(message.splitlines())
            lines.append(f"FAIL  {case}  {redact(message)}")
        for child in node.get("children", []):
            visit(child, case)
    for node in nodes:
        visit(node)
    dest = tmp / "attachments"
    output("xcrun", "xcresulttool", "export", "attachments", "--path", bundle,
           "--output-path", dest, timeout=180)
    images = []
    for test in json.loads((dest / "manifest.json").read_text()):
        for att in test["attachments"]:
            # XCTest can append a UUID, repetition or timestamp to our attachment name.
            match = re.search(r'(?:^|[^a-zA-Z])walk-(\d+)-([a-z][a-z0-9-]*)', att["suggestedHumanReadableName"])
            if match:
                images.append((att["timestamp"], match[2], dest / att["exportedFileName"]))
    return cases, make_sheets(images, folder)


def make_sheets(images, folder):
    paths = []
    for i, (_, name, src) in enumerate(sorted(images), 1):
        path = folder / f"{i:02}-{name}.png"
        shutil.copyfile(src, path)
        paths.append(path)
    if paths:
        output("xcrun", "swift", "-module-cache-path", ROOT / ".cache/walk-swift",
               DEV / "walk-sheets.swift", folder, *paths, timeout=180)
    return len(paths)


def finish_screens(sim, run, folder):
    # Normal results always use xcresulttool's manifest. Recover pre-failure PNGs
    # if Xcode tore down the runner before producing an exportable bundle.
    try:
        container = output("xcrun", "simctl", "get_app_container", sim, APP + ".uitests.xctrunner", "data").strip()
    except Problem:
        return 0
    mirror = Path(container) / "tmp" / ("walk-" + run)
    if not mirror.is_dir():
        return 0
    try:
        if any(folder.glob("sheet-*.png")):
            return 0
        images = []
        for src in mirror.glob("*.png"):
            match = re.fullmatch(r"(\d+)-walk-\d+-([a-z0-9-]+)\.png", src.name)
            if match:
                images.append((int(match[1]), match[2], src))
        return make_sheets(images, folder)
    finally:
        shutil.rmtree(mirror)


def main(parts):
    if not parts:
        parts = list(PARTS)
    if any(p not in PARTS for p in parts) or len(set(parts)) != len(parts):
        raise Problem("Choose each part at most once from " + ", ".join(PARTS) + ".")
    sim = destination()
    free_ports()
    OUTPUT.mkdir(parents=True, exist_ok=True)
    with (OUTPUT / ".lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise Problem("Another simulator walk is already running.") from None
        return run(parts, sim)


def test_selection(part):
    included = [PARTS[part]]
    skipped = set()
    if part == "calls" and os.getenv("TEST_RUNNER_WALK_LIVE_MUSIC") != "1":
        # Only an explicit local replay includes downlink music. No private
        # recording is bundled with the app, tests, or default simulated line.
        skipped.add("CallWalk/test19ReceivedMusic")
    if part == "single":
        included += ["SingleWalk", "BehaviourWalk/test14ForwardingOnAndOff"]
        skipped = {"PageWalk/" + name for name in SECONDARY_CASES}
    flags = ["-only-testing:HandoffUITests/" + target for target in included]
    flags += ["-skip-testing:HandoffUITests/" + target for target in sorted(skipped)]
    expected = set()
    for target in included:
        suite, _, method = target.partition("/")
        if method:
            expected.add(target)
        else:
            source = (DEV.parent / "HandoffUITests" / (suite + ".swift")).read_text()
            expected.update(suite + "/" + name for name in re.findall(r"\bfunc (test\w+)\(\)", source))
    return flags, expected - skipped


def run(parts, sim):
    for part in parts:
        folder = OUTPUT / part
        if folder.exists():
            shutil.rmtree(folder)
        folder.mkdir()
    base = ["-project", str(DEV.parent / "Handoff.xcodeproj"), "-scheme", "Handoff",
            "-configuration", "Debug", "-derivedDataPath", str(ROOT / ".cache/xcode"),
            "-destination", f"platform=iOS Simulator,id={sim}"]
    build_log = OUTPUT / "build.log"
    build_log.write_text("")
    failed = False
    with tempfile.TemporaryDirectory(dir=OUTPUT.parent, prefix="walk-private-") as scratch, contextlib.ExitStack() as cleanup:
        tmp = Path(scratch)
        try:
            version = sp.run([DEV / "version.sh"], check=True, capture_output=True, text=True).stdout.split()
            if xcode([*base, "build-for-testing", *version], build_log, 900):
                raise Problem("Build for testing failed.")
            appearance = SimulatorAppearance(sim, tmp)
            paste = paste_writer(tmp)
        except (Problem, OSError) as error:
            for part in parts:
                folder = OUTPUT / part
                shutil.copyfile(build_log, folder / "xcodebuild.log")
                summary = f"FAIL  {part}  {error} See {folder / 'xcodebuild.log'}"
                (folder / "summary.txt").write_text(summary + "\n")
                print(summary)
            return 1
        cleanup.callback(appearance.restore)
        rounds = [(part, variant) for part in parts for variant in (CALL_ROUNDS if part == "calls" else (None,))]
        for part, variant in rounds:
            folder = OUTPUT / part / (variant or "")
            folder.mkdir(exist_ok=True)
            log = folder / "xcodebuild.log"
            log.touch()
            appearance.log = log
            lines = []
            run_id = None
            slept = asleep()
            try:
                with tempfile.TemporaryDirectory(dir=tmp) as t:
                    work = Path(t)
                    run_id = work.name
                    bundle = work / "Walk.xcresult"
                    if sim not in booted_phones():
                        raise Problem("The selected iPhone is no longer booted.")
                    # Resolve a stuck dark transition before XCTest is active in an offline-only run.
                    if part == "offline" and not appearance.dark_verified:
                        appearance.set("dark")
                    appearance.set("dark" if part == "dark" or variant == "dual-dark" else "light")
                    single = part == "single" or variant == "single-light"
                    with gateway(single, work if variant else None) as (launcher, pid, link), \
                            controls(part, sim, launcher, pid, appearance, paste, variant) as control:
                        if sim not in booted_phones():
                            raise Problem("The selected iPhone is no longer booted.")
                        env = {**os.environ, **control, "TEST_RUNNER_PAIR_LINK": link,
                               "TEST_RUNNER_WALK_PART": part, "TEST_RUNNER_WALK_RUN": work.name}
                        if variant:
                            env["TEST_RUNNER_CALL_VARIANT"] = variant
                        flags, expected = test_selection(part)
                        status = xcode([*base, "test-without-building", "-parallel-testing-enabled", "NO",
                                        "-testLanguage", "zh-Hans", "-testRegion", "CN",
                                        *flags,
                                        "-resultBundlePath", str(bundle)], log, 3600, env)
                    if not bundle.is_dir():
                        raise Problem(f"xcodebuild exited {status} without a result bundle. See {log}")
                    cases, screens = results(bundle, work, folder, lines)
                    ran = {case.removesuffix("()") for case, _ in cases}
                    if not expected or ran != expected or len(cases) != len(expected):
                        missing = ", ".join(sorted(expected - ran))
                        raise Problem(f"Expected {len(expected)} cases, found {len(cases)}. Missing: {missing or 'none'}")
                    if not screens:
                        raise Problem("No named screenshots were exported.")
                    if status and all(result == "Passed" for _, result in cases):
                        raise Problem(f"xcodebuild exited {status}. See {log}")
                    failed |= bool(status) or any(result != "Passed" for _, result in cases)
            except (Problem, OSError, ValueError, KeyError) as error:
                if not lines:
                    lines.extend(unfinished_summary(log, part))
                lines.append(f"FAIL  {part}  {error}")
                failed = True
                if str(error).startswith("Port "):
                    (folder / "summary.txt").write_text("\n".join(lines) + "\n")
                    raise
            if run_id:
                try:
                    recovered = finish_screens(sim, run_id, folder)
                    if recovered:
                        lines.append(f"Recovered {recovered} screenshots from the interrupted test runner.")
                except (Problem, OSError) as error:
                    lines.append(f"FAIL  {part}  Screenshot recovery: {error}")
                    failed = True
            slept = asleep() - slept
            if slept > 5:
                # xcodebuild holds off idle sleep, but a lid closed on battery still sleeps and freezes
                # the gateway, simulator and runner mid-call. Timeouts in this round may be the sleep.
                lines.append(f"NOTE  {part}  The Mac slept {slept:.0f} s during this round. Rerun before reading its failures.")
            summary = "\n".join(lines) + "\n"
            (folder / "summary.txt").write_text(summary)
            print(summary, end="", flush=True)
            for sheet in sorted(folder.glob("sheet-*.png"), key=lambda p: int(p.stem.split("-")[1])):
                print(sheet, flush=True)
    return int(failed)


if __name__ == "__main__":
    os.umask(0o077)
    for variable in ("NO_PROXY", "no_proxy"):
        os.environ[variable] = ",".join(filter(None, (os.getenv(variable), "localhost", "127.0.0.1", "::1")))
    def interrupted(signum, frame):
        raise KeyboardInterrupt
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, interrupted)
    try:
        sys.exit(main(sys.argv[1:]))
    except KeyboardInterrupt:
        sys.exit("FAIL  Walk interrupted.")
    except (Problem, OSError, ValueError, KeyError) as error:
        sys.exit(f"FAIL  {error}")

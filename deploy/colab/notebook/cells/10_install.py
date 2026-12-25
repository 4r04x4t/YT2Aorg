# @title [[install.title]] { display-mode: "form" }
# @markdown [[install.what]]
version = "newest"  # @param {type:"string"}
# @markdown [[install.version_help]]
installed = False  # the other steps look at it

import errno
import json
import os
import pathlib
import queue
import re
import shutil
import signal
import subprocess
import threading
import time
import urllib.error
import urllib.request

from IPython.display import display

CONTENT = pathlib.Path("/content") if pathlib.Path("/content").is_dir() else pathlib.Path.cwd()
HOME = CONTENT / "yt2aorg"
PROGRAM = HOME / "program" / "yt2aorg"
LOG = HOME / "log.txt"


class Stop(Exception):
    """Ends a cell, and "Run all", with a message for people instead of a traceback."""

    def _render_traceback_(self):
        return [str(self)]


class Status:
    """One line below the cell. It is replaced all the time, so the output stays short."""

    def __init__(self):
        self.text, self.since, self.shown = "", time.monotonic(), ""
        self.line = display({"text/plain": ""}, raw=True, display_id=True)

    def show(self, text):
        if text != self.text:
            self.text, self.since = text, time.monotonic()
        self.tick()

    def tick(self):
        seconds = int(time.monotonic() - self.since)
        spent = "" if seconds < 10 else f"  ({seconds // 60}:{seconds % 60:02d})"
        if self.text + spent != self.shown:
            self.shown = self.text + spent
            self.line.update({"text/plain": self.shown}, raw=True)


def disk_is_full():
    """Returns what to say about a disk without room."""
    return Stop([[disk.full]].format(free=f"{shutil.disk_usage(CONTENT).free / 1e9:.1f}"))


def carry_out(step):
    """Runs a step. A full disk and the stop button get an explanation instead of a traceback."""
    try:
        return step()
    except KeyboardInterrupt:
        raise Stop([[run.stopped]]) from None
    except OSError as problem:
        if problem.errno != errno.ENOSPC:
            raise
        raise disk_is_full() from None


def run(command, on_line, status, environment=None):
    """Runs a program, passes its lines on, notes them in the log and returns the exit code.
    environment is for the program only: nothing of it is kept in this notebook."""
    # The stop button waits until the program is there. Otherwise nobody could end it.
    pressed = []
    button = signal.signal(signal.SIGINT, lambda *_: pressed.append(True))
    try:
        process = subprocess.Popen(
            [str(part) for part in command], cwd=CONTENT, stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, encoding="utf-8", errors="replace",
            env={**os.environ, "YT2AORG_HOME": str(HOME), "YT2AORG_PLATFORM": "colab", **(environment or {})},
        )
    finally:
        signal.signal(signal.SIGINT, button)
    lines, open_streams = queue.Queue(), {"stdout", "stderr"}

    def read(name):
        for line in getattr(process, name):
            lines.put((name, line.rstrip("\n")))
        lines.put((name, None))

    for name in open_streams:
        threading.Thread(target=read, args=(name,), daemon=True).start()

    def pass_on():
        while open_streams:
            try:
                name, line = lines.get(timeout=5)
            except queue.Empty:
                status.tick()
                continue
            if line is None:
                open_streams.discard(name)
                continue
            with LOG.open("a", encoding="utf-8") as log:
                log.write(f"{time.strftime('%Y-%m-%d %H:%M:%S')}  {line}\n")
            on_line(name, line)

    try:
        if pressed:
            raise KeyboardInterrupt
        pass_on()
        return process.wait(60)
    except KeyboardInterrupt:
        # The stop button. The program notes how far it got before it ends.
        status.show([[run.stopping]])
        process.terminate()
        while open_streams:
            try:
                pass_on()
            except KeyboardInterrupt:
                pass  # pressed again: it is ending already
        status.show([[run.stopped_short]])
        raise Stop([[run.stopped]]) from None
    finally:
        if process.poll() is None:
            process.kill()


def ask(arguments, on_news, status, environment=None):
    """Runs yt2aorg and passes on what it tells about videos. Returns its last news, which is
    empty when it could not even begin, and its exit code."""
    end = {}

    def on_line(name, line):
        if name == "stderr":
            return  # technical, and in the log
        news = json.loads(line)
        if news["type"] in ("step", "wait"):
            status.show(news["text"])
        elif news["type"] == "end":
            end.update(news)
        else:
            on_news(news)

    code = run([PROGRAM, *arguments, "--json", "--lang", [[language]]], on_line, status, environment)
    if not end and shutil.disk_usage(HOME).free < 1e8:
        raise disk_is_full()
    return end, code


def install(wanted):
    """Gets the program with the installer of the project. It takes the published release, or
    builds the program from its source code while there is no release."""
    done = HOME / "installed.txt"
    if PROGRAM.exists() and done.exists() and done.read_text() == wanted:
        return
    if re.search(r"[^A-Za-z0-9._/-]|^-|\.\.", wanted):
        raise Stop([[install.bad_version]].format(version=wanted))
    if shutil.disk_usage(CONTENT).free < 2e9:
        raise disk_is_full()
    options, source = [], "main"
    if re.fullmatch(r"v?\d+\.\d+\.\d+.*", wanted):
        options = ["--version", wanted]
    elif wanted != "newest":
        options, source = ["--ref", wanted], wanted
    HOME.mkdir(mode=0o700, exist_ok=True)
    status = Status()
    status.show([[install.start]])
    script = HOME / "get.sh"
    address = f"https://raw.githubusercontent.com/4r04x4t/YT2Aorg/{source}/deploy/get.sh"
    try:
        with urllib.request.urlopen(address, timeout=60) as answer:
            text = answer.read()
    except urllib.error.HTTPError as problem:
        if problem.code == 404:
            raise Stop([[install.no_script]].format(source=source)) from None
        raise Stop([[install.no_network]].format(reason=problem)) from None
    except OSError as problem:
        raise Stop([[install.no_network]].format(reason=problem)) from None
    script.write_bytes(text)

    steps = {
        "Installing system packages": [[install.packages]],
        "downloading the source": [[install.source]],
        "downloading Go": [[install.compiler]],
        "building version": [[install.build]],
        "==> Installing YT2Aorg": [[install.tools]],
    }
    last = []

    def on_line(_, line):
        last.append(line)
        for start, text in steps.items():
            if start in line:
                status.show(text)

    code = run(["sh", script, "--yes", "--bin-dir", PROGRAM.parent, *options], on_line, status)
    if code != 0 or not PROGRAM.exists():
        status.show([[install.failed_short]])
        print("\n".join(last[-15:]))
        raise Stop([[install.failed]])
    done.write_text(wanted)
    status.show([[install.finished]])


version = version.strip() or "newest"
carry_out(lambda: install(version))
print([[install.ready]].format(version=subprocess.run(
    [PROGRAM, "version"], capture_output=True, text=True, check=True).stdout.strip()))
installed = True

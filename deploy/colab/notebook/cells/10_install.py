# @title [[install.title]] { display-mode: "form" }
# @markdown [[install.what]]
version = [[default.version]]  # @param ["newest", "my file", "my file in Google Drive"] {allow-input: true}
# @markdown [[install.version_help]]
program_checksum = [[default.checksum]]  # @param {type:"string"}
# @markdown [[install.file_help]]
installed = False  # the other steps look at it

import errno
import hashlib
import json
import os
import pathlib
import platform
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
FILE = "yt2aorg-linux-amd64"  # the program as a file of the user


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


def mount_drive(refused):
    """Connects Google Drive and returns the user's part of it. refused is what to say when that
    does not work."""
    from google.colab import drive

    try:
        drive.mount(str(CONTENT / "drive"))
        return CONTENT / "drive" / "MyDrive"
    except Exception as problem:  # Colab raises many kinds, also when the question is declined
        raise Stop(refused.format(reason=problem)) from None


def file_problem(content, wanted):
    """Returns what is wrong with a file that should be the program, or "" when it is the one
    with the checksum wanted."""
    if hashlib.sha256(content).hexdigest() == wanted:
        return ""
    # A program for 64-bit Linux on Intel or AMD begins like this.
    if content[:5] != b"\x7fELF\x02" or content[18:20] != b"\x3e\x00":
        return [[file.wrong]]
    return [[file.damaged]]


def take_file(names, wanted):
    """Puts the first good file in the place of the program and returns True. Tells what is wrong
    with the others. A file is only started after its checksum was compared."""
    for name in names:
        content = name.read_bytes()
        problem = file_problem(content, wanted)
        if problem:
            print(problem.format(name=name.name, size=f"{len(content) / 1e6:.1f}"))
            continue
        fresh = PROGRAM.with_name("new")
        fresh.write_bytes(content)
        fresh.chmod(0o700)
        fresh.replace(PROGRAM)
        return True
    return False


def files_in(*folders):
    """Returns the files of these folders that may be the program. A browser and Colab write
    "name (1)" for a second one."""
    return [file for folder in folders for file in sorted(folder.glob(FILE + "*"))
            if file.is_file() and file.suffix != ".sha256"]


def choose_file(wanted):
    """Asks for the program with the file chooser of Colab."""
    print([[file.choose]].format(name=FILE))
    try:
        from google.colab import files

        chosen = [pathlib.Path(name) for name in files.upload()]
    except Exception:  # some browsers do not let Colab show the chooser
        raise Stop([[file.no_chooser]].format(name=FILE)) from None
    if not chosen:
        raise Stop([[file.missing]].format(name=FILE))
    try:
        return take_file(chosen, wanted)
    finally:
        for file in chosen:  # it is in its place now, or of no use
            file.unlink(missing_ok=True)


def install_file(in_drive, wanted):
    """Installs the program from a file of the user, and what it needs from the makers of that."""
    if not re.fullmatch(r"[0-9a-f]{64}", wanted):
        raise Stop([[file.no_checksum]].format(name=FILE))
    if platform.machine() != "x86_64":
        raise Stop([[file.other_computer]])
    PROGRAM.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    if PROGRAM.exists() and not file_problem(PROGRAM.read_bytes(), wanted):
        found = True
    elif in_drive:
        mine = mount_drive([[file.drive_failed]])
        try:
            names = files_in(mine, *(mine / name for name in ("YT2Aorg", "colab-build", "Colab Notebooks")))
            found = take_file(names, wanted)
        except OSError as problem:
            if problem.errno == errno.ENOSPC:
                raise
            raise Stop([[file.drive_failed]].format(reason=problem)) from None
        if not names:
            raise Stop([[file.not_in_drive]].format(name=FILE))
    else:
        found = take_file(files_in(CONTENT), wanted) or choose_file(wanted)
    if not found:
        raise Stop([[file.not_installed]])
    status, last = Status(), []
    status.show([[install.tools]])
    run([PROGRAM, "setup", "--non-interactive", "--skip-keys"], lambda _, line: last.append(line), status)
    checks = []
    ask(["check"], checks.append, status)
    missing = [check["text"] for check in checks if check["status"] == "fail" and check["reason"] != "Internet Archive keys"]
    if missing or not checks:
        status.show([[install.failed_short]])
        print("\n".join(missing or last[-15:]))
        raise Stop([[install.failed]])
    status.show([[install.finished]])


def installed_checksum():
    """Returns the checksum of the program in its place, or "" when there is none."""
    return hashlib.sha256(PROGRAM.read_bytes()).hexdigest() if PROGRAM.exists() else ""


def first_words():
    """Starts the program for the first time and returns its version."""
    try:
        said = [subprocess.run([PROGRAM, *words], capture_output=True, text=True)
                for words in (["version"], ["jobs", "run", "--help"])]
    except OSError:
        raise Stop([[install.broken]]) from None
    if said[0].returncode != 0:
        raise Stop([[install.broken]])
    if "archive.org has refused" not in said[1].stdout:
        raise Stop([[install.too_old]])
    return said[0].stdout.strip()


def install(wanted):
    """Gets the program, unless it is there, and returns its version. The program is not started
    before its checksum is that of the file or of the installation."""
    done = HOME / "installed.txt"
    from_file = wanted.lower() in ("my file", "my file in google drive")
    checksum = program_checksum.strip().lower()[:64]
    name = f"file {checksum}" if from_file else wanted
    before = done.read_text().split("\n") if done.exists() else []
    found = installed_checksum()
    if found and before == [name, found] and (found == checksum or not from_file):
        return first_words()
    if found and before and found != before[-1]:
        print([[install.changed]])
        PROGRAM.unlink()  # the installer would start it to see its version
    if shutil.disk_usage(CONTENT).free < 2e9:
        raise disk_is_full()
    if from_file:
        install_file("drive" in wanted.lower(), checksum)
    else:
        install_online(wanted)
    about = first_words()
    done.write_text(f"{name}\n{installed_checksum()}")
    return about


def install_online(wanted):
    """Gets the program with the installer of the project. It takes the published release, or
    builds the program from its source code while there is no release."""
    if re.search(r"[^A-Za-z0-9._/-]|^-|\.\.", wanted):
        raise Stop([[install.bad_version]].format(version=wanted))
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
    status.show([[install.finished]])


version = version.strip() or "newest"
print([[install.ready]].format(version=carry_out(lambda: install(version))))
installed = True

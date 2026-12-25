# @title [[drive.title]] { display-mode: "form" }
# @markdown [[drive.what]]
keep_list_in_drive = False  # @param {type:"boolean"}
# @markdown [[drive.permission]]
drive_folder = None

if not globals().get("installed"):
    raise type("Stop", (Exception,), {"_render_traceback_": lambda self: [str(self)]})([[need.install]])

# Until this step has worked, step 4 does not begin without the list by mistake.
drive_missing = keep_list_in_drive


def take_list(folder):
    """Lets the program go on with the list in folder. Returns what it did."""
    end, _ = ask(["jobs", "restore", folder], lambda news: None, Status())
    if end.get("status") != "copy_damaged":
        return end
    # The proof whose item an unfinished upload is may be lost. Nothing is deleted.
    aside = folder / time.strftime("damaged-%Y-%m-%d-%H%M%S")
    aside.mkdir()
    for file in folder.glob("queue-*"):
        shutil.move(str(file), str(aside / file.name))
    print([[drive.damaged]].format(folder=aside.name))
    return ask(["jobs", "restore", folder], lambda news: None, Status())[0]


def bring_notes(folder, go_on):
    """Fetches the notes of the last session from folder. Its list goes on, unless this session has
    archived something from a list of its own. Everything is read before anything is changed here,
    because Google Drive may stop answering at any moment."""

    def read(name):
        try:
            return (folder / name).read_text(encoding="utf-8", errors="replace")
        except FileNotFoundError:  # any other error means that Google Drive has a problem
            return ""

    notes = {name: read(name) for name in ("links.txt", "settings.json", "planned.json")}
    before, links, report = read("report.txt"), HOME / "links.txt", HOME / "report.txt"
    if notes["links.txt"] and (go_on or not links.exists()):
        for name, text in notes.items():
            (HOME / name).unlink(missing_ok=True)
            if text:
                (HOME / name).write_text(text, encoding="utf-8")
    elif notes["links.txt"] and notes["links.txt"] != links.read_text(encoding="utf-8"):
        (folder / "links-before.txt").write_text(notes["links.txt"], encoding="utf-8")
        print([[drive.links_before]])
    own = report.read_text(encoding="utf-8") if report.exists() else ""
    if before and not own.startswith(before):
        report.write_text(before + own, encoding="utf-8")
    for old in sorted(folder.glob("log-*.txt"))[:-5]:  # each session has a log of its own
        old.unlink()


def take_over(folder):
    """Goes on with the list and the notes in folder."""
    folder.mkdir(exist_ok=True)
    end = take_list(folder)
    if end.get("status") == "copy_in_use":
        raise Stop([[drive.in_use]])
    if end.get("status") == "copy_too_new":
        raise Stop([[drive.too_new]])
    if end.get("status") not in ("restored", "taken_over", "own", "nothing"):
        raise Stop([[drive.not_read]])
    print([[drive.ready]].format(folder="MyDrive/YT2Aorg"))
    # The queue belongs to this session from now on, so a second try gets the answer "own". The
    # file says then that the notes are still missing, and what the first answer was.
    left = HOME / "notes-left.txt"
    if end["status"] != "own":
        left.write_text(end["status"])
        if end["status"] != "nothing":
            print(end["text"])
    if left.exists():
        answer = left.read_text()
        bring_notes(folder, answer == "restored")
        left.unlink()
        if answer != "nothing":
            print([[drive.go_on]])


def open_drive():
    """Connects Google Drive and returns the folder for the list."""
    folder = mount_drive([[drive.failed]]) / "YT2Aorg"
    try:
        take_over(folder)
    except OSError as problem:
        if problem.errno == errno.ENOSPC:
            raise
        raise Stop([[drive.broke_off]].format(reason=problem)) from None
    return folder


if keep_list_in_drive:
    drive_folder = carry_out(open_drive)
    drive_missing = False
else:
    print([[drive.off]])

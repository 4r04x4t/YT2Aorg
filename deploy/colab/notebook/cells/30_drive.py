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
    archived something from a list of its own."""
    links, last = HOME / "links.txt", folder / "links.txt"
    if last.exists() and (go_on or not links.exists()):
        for name in ("links.txt", "settings.json", "planned.json"):
            (HOME / name).unlink(missing_ok=True)
            if (folder / name).exists():
                shutil.copyfile(folder / name, HOME / name)
    elif last.exists() and last.read_text(encoding="utf-8") != links.read_text(encoding="utf-8"):
        shutil.copyfile(last, folder / "links-before.txt")
        print([[drive.links_before]])
    report = HOME / "report.txt"
    before = (folder / report.name).read_text(encoding="utf-8") if (folder / report.name).exists() else ""
    own = report.read_text(encoding="utf-8") if report.exists() else ""
    if before and not own.startswith(before):
        report.write_text(before + own, encoding="utf-8")
    for old in sorted(folder.glob("log-*.txt"))[:-5]:  # each session has a log of its own
        old.unlink()


def open_drive():
    """Connects Google Drive and returns the folder for the list."""
    from google.colab import drive

    try:
        drive.mount(str(CONTENT / "drive"))
        folder = CONTENT / "drive" / "MyDrive" / "YT2Aorg"
        folder.mkdir(exist_ok=True)
    except Exception as problem:  # Colab raises many kinds, also when the question is declined
        raise Stop([[drive.failed]].format(reason=problem)) from None
    end = take_list(folder)
    if end.get("status") == "copy_in_use":
        raise Stop([[drive.in_use]])
    if end.get("status") not in ("restored", "taken_over", "own", "nothing"):
        raise Stop([[drive.not_read]])
    print([[drive.ready]].format(folder="MyDrive/YT2Aorg"))
    if end["status"] in ("restored", "taken_over"):
        print(end["text"])
    if end["status"] != "own":
        bring_notes(folder, end["status"] == "restored")
    if end["status"] in ("restored", "taken_over"):
        print([[drive.go_on]])
    return folder


if keep_list_in_drive:
    drive_folder = carry_out(open_drive)
    drive_missing = False
else:
    print([[drive.off]])

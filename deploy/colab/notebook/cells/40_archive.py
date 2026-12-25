# @title [[archive.title]] { display-mode: "form" }
# @markdown **[[archive.links_head]]** [[archive.links_help]]
links = ""  # @param {type:"string", placeholder:"[[archive.links_example]]"}
links_from_file = False  # @param {type:"boolean"}
# @markdown **[[archive.collection_head]]** [[archive.collection_test]]
# @markdown [[archive.collection_stays]]
# @markdown [[archive.collection_own]]
collection = "test_collection"  # @param ["test_collection", "opensource_movies"] {allow-input: true}
allow_whole_channel = False  # @param {type:"boolean"}
# @markdown [[archive.channel_help]]
# @markdown **[[archive.extras_head]]** [[archive.extras_help]]
# @markdown [[archive.chat_help]]
comments = "all"  # @param ["all", "top", "off"]
chat = "messages"  # @param ["messages", "messages+avatars", "off"]
# @markdown **[[archive.limit_head]]** [[archive.limit_help]]
limit = 10  # @param {type:"integer"}
# @markdown [[archive.every_help]]
look_at_every_video = False  # @param {type:"boolean"}
# @markdown **[[archive.dry_run_head]]** [[archive.dry_run_help]]
dry_run = True  # @param {type:"boolean"}

if not globals().get("installed"):
    raise type("Stop", (Exception,), {"_render_traceback_": lambda self: [str(self)]})([[need.install]])

import hashlib

LINKS, SETTINGS, PLANNED, REPORT = (HOME / name for name in ("links.txt", "settings.json", "planned.json", "report.txt"))
# The form as it comes from GitHub.
FRESH = {"collection": "test_collection", "allow_whole_channel": False, "comments": "all", "chat": "messages", "limit": 10, "look_at_every_video": False}
# What to do about every reason that the program names, and when it goes on.
STOPS = json.loads([[stops]])
# Running this step again changes nothing about these videos.
NEVER = {"members_only", "subscribers_only", "private_content", "archive_spam", "archive_refused", "identifier_taken",
         "item_uncertain", "needs_space", "age_restricted", "session_age", "session_login", "session_member"}
# Why the work ended. The program says it too, but for people who use it in a terminal.
ENDS = {
    "waits": [[end.waits]],
    "waits bot_check": [[end.waits_bot_check]],
    "waits live_not_finished": [[end.waits_live]],
    "held archive_keys": [[end.held_archive_keys]],
    "refused": [[end.refused]],
    "refused archive_access": [[end.refused]],
    "stopped": [[end.stopped]],
    "taken_over": [[drive.taken_over]],
}
unproven = globals().get("unproven", {})  # unfinished items that nobody knows the owner of, for step 5
refused = globals().get("refused", {})  # jobs that archive.org has refused, by their item, for step 6
left_out = globals().get("left_out", set())  # those of them that the user does not want any more
completed = globals().get("completed", set())  # items that were archived in this session
told_to_wait = globals().get("told_to_wait", False)  # what archive.without_drive says is said once
saving, drive_problems = threading.Thread(), []


def list_is_ours():
    """Tells whether the list in Google Drive still belongs to this session."""
    try:
        owner = json.loads((drive_folder / "session.json").read_text(encoding="utf-8"))["session"]
        return owner == (HOME / "jobs.sqlite.session").read_text(encoding="utf-8").strip()
    except (OSError, ValueError, KeyError):
        return True  # nothing says that somebody else has it


def save_to_drive():
    """Copies the list and the notes beside the copy of the queue. The program itself writes that."""

    def copy():
        if not list_is_ours():
            return
        try:
            with LOG.open(encoding="utf-8") as log:
                began = log.readline()[:19].replace(" ", "-").replace(":", "")
            if not PLANNED.exists():
                (drive_folder / PLANNED.name).unlink(missing_ok=True)
            for file in (LINKS, SETTINGS, PLANNED, REPORT):
                if file.exists():
                    shutil.copyfile(file, drive_folder / file.name)
            shutil.copyfile(LOG, drive_folder / f"log-{began}.txt")
        except OSError as problem:
            drive_problems.append(problem)

    global saving
    if globals().get("drive_folder") is None or saving.is_alive():
        return  # a slow Google Drive must not hold up the work; the next result tries again
    saving = threading.Thread(target=copy, daemon=True)
    saving.start()
    saving.join(30)
    if len(drive_problems) == 1:  # say it once
        print([[drive.not_saved]].format(reason=drive_problems[0]))
        drive_problems.append(None)


def follow(arguments, environment=None):
    """Works on the queue and shows how it goes: one line that changes, and one for each video.
    Returns the results and the last news."""
    status, results, more, existing, only_here = Status(), [], [], [], False
    backup = ["--backup", drive_folder] if globals().get("drive_folder") else []

    def on_news(news):
        nonlocal only_here
        reason = news.get("reason")
        if news["type"] != "result":
            more.append(reason == "limit")
            # The end says it too, and the plan in words that fit this notebook.
            if reason not in ("bot_check", "listing") and not (environment and reason == "limit") and not for_terminal(news["text"]):
                print(news["text"])
            if environment and reason == "backup_failed":
                write_report("problem", "", news["text"])
            return
        results.append(news)
        if reason in ("archive_spam", "archive_refused", "upload_unlisted"):
            remember_refused(news)
            only_here = not backup
        if reason == "already_archived" or news["status"] == "done":
            forget_questions(news.get("identifier"))
        if environment and news["status"] in ("done", "blocked", "failed"):
            note(news)
        if reason == "already_archived":
            existing.append(news)
            if environment or len(existing) > 10:
                return  # the plan has shown some of them, and the summary counts them all
        name = news.get("title") or news.get("identifier") or news["url"]
        if reason in ("incomplete_item", "item_ownership_unverified"):
            print([[archive.not_now]].format(name=name))
            print("  " + [[advice.cut_off]])
            if not backup:
                print("  " + [[advice.cut_off_drive]])
            if environment:
                print("  " + [[advice.cut_off_mine]])
        else:
            print("\n  ".join(explain(news)))
        if "item_url" in news:
            print("  " + news["item_url"])
        if elsewhere(news) and not (environment and news["status"] == "done"):  # the summary names those
            print("  " + elsewhere(news))

    try:
        end, code = ask(["jobs", "run", *arguments, *backup], on_news, status, environment)
    finally:
        save_to_drive()
    status.show([[run.finished]])
    refusals = {
        "copy_in_use": [[drive.in_use]],
        "copy_taken_over": [[drive.taken_over]],
        "copy_unreachable": [[drive.gone]],
        "not_ready": [[archive.not_ready]],
    }
    if end.get("reason") in ("work directory", "disk_full"):
        raise disk_is_full()
    if end.get("status") == "failed":
        raise Stop(STOPS["notebook.failed"].format(reason=end.get("detail", end["text"])))
    if not end or end["status"] in refusals:
        raise Stop(refusals.get(end.get("status"), [[run.failed]].format(code=code)))
    if "held" in end:
        remember_refused(end["held"])
    elif only_here:
        print([[advice.refused_drive]])
    return results, {**end, "more": any(more)}


def explain(news):
    """Returns why a video was not archived, what helps, and when it goes on."""
    reason, name = news.get("reason"), news.get("title") or news.get("identifier") or news.get("url", "")
    if not reason or news["status"] == "done":
        return [news["text"]]
    lines = [news["text"]]
    if "`yt2aorg" in news["text"] or ": yt2aorg" in news["text"]:  # nobody can enter a command here
        lines = [[[archive.not_now]].format(name=name), news.get("cause", "")]
    if reason in ("archive_spam", "archive_refused", "upload_unlisted", "unknown") and news.get("detail"):
        lines.append(STOPS["notebook.answer"].format(reason=news["detail"]))
    lines.append(STOPS.get(reason, STOPS["unknown"]))
    if news["status"] == "later":
        lines.append(STOPS["when.step_later"])
    elif news["status"] == "skipped" and reason not in ("live_not_finished", "stream_not_started"):
        lines.append(STOPS["when.over"])
    else:
        lines.append(STOPS["when.step_never" if reason in NEVER else "when.step"])
    return [line for line in lines if line]


def write_report(status, address, text):
    """Adds one line to the report, which is kept with the list."""
    with REPORT.open("a", encoding="utf-8") as report:
        report.write("\t".join([time.strftime("%Y-%m-%d %H:%M"), status, address, " ".join(text.split())]) + "\n")


def for_terminal(text):
    """Tells whether a text of the program names a command, which nobody can enter here."""
    return bool(re.search(r"\byt2aorg [a-z]|(?<!\S)`?--[a-z]", text))


def short_answer(detail):
    """Returns what archive.org has answered, without what the program did before."""
    answer = re.search(r"HTTP \d{3}.*", detail, re.DOTALL)
    return answer[0] if answer else detail


def remember_refused(upload):
    """Notes a refused upload for step 6. Only that step can send it again."""
    item = upload.get("identifier") or upload["job"]
    refused[item] = upload["job"]
    if upload.get("left_out"):
        left_out.add(item)


def forget_questions(item):
    """Notes that an item is complete, so that steps 5 and 6 have nothing to ask about it."""
    completed.add(item)
    unproven.pop(item, None)
    refused.pop(item, None)
    left_out.discard(item)


def elsewhere(news):
    """Returns a warning when an upload that was cut off began in another collection than the one
    that is chosen now, or "". An item stays where it began."""
    chosen, places = read_notes(SETTINGS).get("collection"), news.get("collections", [])
    goes_on = news["status"] in ("unfinished", "done") or news.get("reason") in ("incomplete_item", "item_ownership_unverified")
    if not goes_on or not chosen or not places or chosen in places:
        return ""
    if "test_collection" in places:
        return [[advice.trial_elsewhere]].format(chosen=chosen)
    return [[advice.elsewhere]].format(collection=places[0], chosen=chosen)


def note(news):
    """Keeps a result for later sessions."""
    text = " ".join(explain(news))
    if news.get("reason") in ("item_ownership_unverified", "incomplete_item") and "job" in news:
        unproven[news["identifier"]] = news["job"]
        text = " ".join([[[advice.cut_off]], STOPS["item_ownership_unverified"], STOPS["when.step"]])
    if news["status"] == "done":
        text = f"{text} {elsewhere(news)}".strip()
        plan = read_notes(PLANNED)
        if plan:
            PLANNED.write_text(json.dumps({**plan, "left": plan["left"] - 1}))
    write_report(news["status"], news.get("item_url") or news.get("url", ""), text)
    save_to_drive()


def begin_report():
    """Notes that a run begins. Tells when the last one was cut off: it has no line about its end."""
    lines = [line.split("\t") for line in REPORT.read_text(encoding="utf-8").splitlines()] if REPORT.exists() else []
    runs = [line for line in lines if len(line) > 3 and line[1] in ("began", "ended")]
    if runs and runs[-1][1] == "began":
        text = STOPS["notebook.saved_off"].format(time=lines[-1][0])
        print(text)
        write_report("ended", "", text)
    with LOG.open(encoding="utf-8") as log:
        began = time.strptime(log.readline()[:19], "%Y-%m-%d %H:%M:%S")
    minutes = max(int(time.time() - time.mktime(began)) // 60, 0)
    limit = STOPS["notebook.limit"].format(hours=minutes // 60, minutes=minutes % 60)
    print(limit)
    write_report("began", "", STOPS["notebook.began"] + " " + limit)
    save_to_drive()


def end_report(text):
    """Notes why a run has ended."""
    write_report("ended", "", text)
    save_to_drive()


def why_ended(end):
    """Returns why the work ended although videos are left, what helps, and when it goes on."""
    minutes, reason = -(-end.get("wait_seconds", 0) // 60), end.get("reason", "")
    if reason == "archive_spam":
        return " ".join([[[end.held_spam]], STOPS[reason], STOPS["notebook.spam"]])
    name = f"{end['status']} {reason}".strip()
    text = ENDS.get(name, None if reason in STOPS else ENDS.get(end["status"], end["text"]))
    known = text is not None
    text = (text if known else end.get("cause", end["text"])).format(hours=minutes // 60, minutes=minutes % 60)
    if name == "waits bot_check" or not known:
        text += " " + STOPS[reason]
    if not known:
        text += " " + STOPS["when.step_in" if minutes else "when.step"].format(hours=minutes // 60, minutes=minutes % 60)
    return text


def read_notes(file):
    """Returns what an earlier run wrote into file, or nothing."""
    try:
        return json.loads(file.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}


def find_links(text):
    """Picks the links out of what people paste or keep in a file. Returns them and the words that
    are none."""
    links, rest = [], text
    # Two links without a space between them. A link inside of another one stays.
    rest = re.sub(r"(?<=[^\s=/&?])(?=https?://)", " ", rest)
    # http is often damaged when a link is copied by hand.
    rest = re.sub(r"(?i)(?<![\w/])h*t+ps?(?::/{1,3}|//+)(?=[\w-]+\.)", lambda start: (
        start[0].lower() if start[0].lower() in ("http://", "https://") else "https://"), rest)
    beginning = r"(?:https?://|(?:[a-z0-9-]+\.)+[a-z]{2,}/)"
    marks = r"\s<>\"'`{}|\\^„“”«»‚‘’"
    rest = re.sub(rf"(?i)[,;](?={beginning})", " ", rest)

    def keep(match):
        link = match[0].rstrip(".,;:!?*")
        while link[-1] in ")]" and link.count(link[-1]) > link.count({")": "(", "]": "["}[link[-1]]):
            link = link[:-1].rstrip(".,;:!?*")
        links.append(link)
        return " " + match[0][len(link):].lstrip(",;.:!?*)]")

    rest = re.sub(rf"(?i)(?<![\w@./-]){beginning}[^{marks}]+", keep, rest)
    others = []
    for line in rest.splitlines():
        words = [word for word in line.split() if re.search(r"\w", word) and not re.fullmatch(r"[\d.)]+", word)]
        if all(re.fullmatch(r"@[\w.-]{3,}", word) for word in words):
            links.extend(words)  # channels by their handle, when nothing else is in the line
        else:
            others.extend(words)
    return list(dict.fromkeys(links)), others


def read_file(content):
    """Returns the text of a file, whatever program wrote it."""
    if content[:2] in (b"\xff\xfe", b"\xfe\xff"):
        return content.decode("utf-16", errors="replace")
    if content.count(b"\0") > len(content) // 4:
        return content.decode("utf-16-le", errors="replace")
    return content.decode("utf-8-sig", errors="replace")


def read_links():
    """Returns the links of the form and the chosen file, or those of the last run, and whether
    they are those."""
    text = links
    if links_from_file:
        from google.colab import files

        chosen = files.upload()
        if not chosen:
            raise Stop([[archive.no_file]])
        for content in chosen.values():
            text += "\n" + "\n".join(line for line in read_file(content).splitlines() if not line.lstrip().startswith("#"))
        if not find_links(text)[0]:
            raise Stop([[archive.no_links_in_file]].format(name=", ".join(chosen)))
    found, others = find_links(text)
    if not found and others:
        raise Stop([[archive.not_a_link]].format(words=" ".join(others[:8])))
    if others:
        print([[archive.ignored]].format(words=" ".join(others[:8]) + (" ..." if len(others) > 8 else "")))
    if found:
        return found, False
    if not LINKS.exists():
        raise Stop([[archive.no_links]])
    print([[archive.same_links]])
    return LINKS.read_text(encoding="utf-8").split(), True


def read_collection(text):
    """Returns the name of a collection, also from its address."""
    name = re.sub(r"^.*archive\.org/details/|[/?#].*$", "", text.strip())
    if not name:
        raise Stop([[archive.no_collection]])
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", name):
        raise Stop([[archive.bad_collection]].format(name=text.strip()))
    return name


def read_settings(go_on):
    """Returns the settings of the form. When the last list goes on, its settings do too, except
    for fields that were changed since: a new session begins with a fresh form."""
    global form_before
    form = {name: globals()[name] for name in FRESH}
    settings, before = dict(form), globals().get("form_before", FRESH)
    if go_on:
        kept = read_notes(SETTINGS)
        settings.update({name: kept[name] for name in form if name in kept and form[name] == before[name]})
    form_before = form
    settings["collection"] = read_collection(settings["collection"])
    if not isinstance(settings["limit"], int) or settings["limit"] < 1:
        raise Stop([[archive.bad_limit]])
    return settings


def show_existing(results):
    """Tells how many videos archive.org has already, and which of them it will delete."""
    left = [news for news in results if news["status"] == "skipped"]
    print([[summary.already]].format(videos=len(left)))
    trial = sum("test_collection" in news.get("collections", []) for news in left)
    if trial:
        print([[summary.trial]].format(videos=trial))


def show_plan(arguments):
    """Shows what would be archived. Returns a note about it for the upload."""
    results, end = follow(["--dry-run", *arguments])
    plan, minutes = end["plan"], -(-end["plan"]["seconds"] // 60)
    count = lambda *statuses: sum(news["status"] in statuses for news in results)
    print("\n" + [[plan.sum]].format(
        videos=plan["videos"], hours=minutes // 60, minutes=minutes % 60, gigabytes=f"{plan['bytes'] / 1e9:.2f}"))
    unknown = max(plan.get("unknown_length", 0), plan.get("unknown_size", 0))
    if unknown:
        print([[plan.unknown]].format(videos=unknown))
    if plan.get("guessed_size"):
        print([[plan.guessed]].format(videos=plan["guessed_size"]))
    if plan.get("from_listing"):
        print([[plan.from_listing]].format(videos=plan["from_listing"]))
    if plan.get("unfinished"):
        print([[plan.unfinished]].format(videos=plan["unfinished"]))
    show_existing(results)
    if count("blocked", "failed"):
        print([[summary.problems]].format(videos=count("blocked", "failed")))
    waits = end.get("reason") == "bot_check"
    if waits:
        minutes = -(-end["wait_seconds"] // 60)
        print("\n" + [[plan.bot_check]].format(hours=minutes // 60, minutes=minutes % 60) + " " + STOPS["bot_check"])
    if "held" in end:
        show_hold(end["held"])
    return {
        # The upload takes the same videos: as many of the list as were looked at now.
        "left": plan.get("taken", 0), "more": end["more"],
        "videos": plan["videos"], "unfinished": plan.get("unfinished", 0), "lists": plan.get("lists", 0),
        "cut_off": sum(news.get("reason") in ("incomplete_item", "item_ownership_unverified") for news in results),
        "problems": count("blocked", "failed"), "waits": waits or "held" in end, "held": "held" in end,
    }


def show_hold(upload):
    """Explains why nothing is uploaded any more, and what archive.org has to be told."""
    print("\n" + [[end.held_archive_spam]])
    print("  " + [[advice.refused_item]].format(name=upload.get("title") or upload.get("identifier"), item=upload.get("identifier")))
    if upload.get("detail"):
        print("  " + [[advice.answer]].format(answer=short_answer(upload["detail"])))
    if globals().get("drive_folder") is None:
        print("  " + [[advice.refused_drive]])


def work(arguments):
    """Archives what waits in the queue and sums up."""
    begin_report()
    try:
        results, end = follow(arguments, keys.environment())
    except BaseException as problem:
        end_report(str(problem) or type(problem).__name__)
        raise
    done = [news for news in results if news["status"] == "done"]
    problems = sum(news["status"] in ("blocked", "failed") for news in results)
    print("\n" + [[summary.head]].format(videos=len(done)))
    for news in done:
        print(f"  {news.get('title') or news['identifier']}\n    {news['item_url']}")
        if elsewhere(news):
            print("    " + elsewhere(news))
    show_existing(results)
    print([[summary.problems]].format(videos=problems))
    print([[summary.left]].format(videos=end.get("left", 0)))
    if end.get("need_login"):
        print([[summary.need_login]].format(videos=end["need_login"]))
    if end["status"] == "finished":
        PLANNED.unlink(missing_ok=True)  # the next run takes other videos, so it needs a plan of its own
        last = []
        if problems:
            last.append([[end.problems]].format(videos=problems))
        if any(news.get("identifier") in unproven for news in results if news["status"] == "blocked"):
            last.append([[end.cut_off]])
        if any(map(elsewhere, done)):
            last.append([[end.elsewhere]])
        if end["more"]:
            last.append([[end.more]])
        text = " ".join(last) or [[end.finished]]
        print("\n" + text)
        end_report(text)
        return
    if end["status"] == "refused":
        kept = read_notes(SETTINGS)
        kept.pop("collection", None)  # the next run must not go on with it
        SETTINGS.write_text(json.dumps(kept))
        save_to_drive()
    if "held" in end:
        show_hold(end["held"])
    text = why_ended(end)
    print("\n" + text)
    end_report(text)


def archive():
    if globals().get("drive_missing"):
        raise Stop([[need.drive]])
    if not dry_run and globals().get("keys") is None:
        raise Stop([[archive.no_keys]])
    if shutil.disk_usage(HOME).free < 1.1e9:  # the program keeps 1 GB free, so no video would fit
        raise disk_is_full()
    wanted, go_on = read_links()
    settings = read_settings(go_on)
    print([[archive.settings]].format(**settings))
    if settings["collection"] == "test_collection":
        print([[archive.only_a_trial]])
    LINKS.write_text("\n".join(wanted) + "\n", encoding="utf-8")
    if (HOME / "notes-left.txt").exists():  # step 3 broke off, and this list is newer than that in the Drive
        (HOME / "notes-left.txt").write_text("taken_over")
    SETTINGS.write_text(json.dumps(settings))
    arguments = ["--batch-file", LINKS, "--collection", settings["collection"],
                 "--comments", settings["comments"], "--chat", settings["chat"], "--limit"]
    allowed, every = settings.pop("allow_whole_channel"), settings.pop("look_at_every_video")
    identity = hashlib.sha256(json.dumps([wanted, settings]).encode()).hexdigest()
    plan = read_notes(PLANNED)
    if dry_run or plan.get("identity") != identity or plan["left"] < 1:
        plan = {"identity": identity, **show_plan([*arguments, settings["limit"], *(["--plan-details"] if every else [])])}
        PLANNED.unlink(missing_ok=True)
        # A plan without anything to do is made again, and so is one after a bot check: more videos
        # come into it as soon as the site may be asked again.
        if (plan["videos"] or plan["unfinished"] or plan["cut_off"]) and not plan["waits"]:
            PLANNED.write_text(json.dumps(plan))
        save_to_drive()
    community = plan["lists"] and re.match("open_?source", settings["collection"])
    if community:
        print("\n" + [[archive.channel_warning]].format(collection=settings["collection"]))
    if plan.get("held"):
        return  # the plan has said why nothing can be uploaded
    global told_to_wait
    if plan["videos"] and not told_to_wait and globals().get("drive_folder") is None:
        told_to_wait = True
        print("\n" + [[archive.without_drive]])
    if not plan["videos"] and not plan["unfinished"] and not plan["cut_off"]:
        print("\n" + ([[archive.nothing_possible]] if plan["problems"] or plan["waits"] else [[archive.nothing_new]]))
    elif dry_run:
        print("\n" + ([[archive.next_step]] if plan["videos"] or plan["unfinished"] else [[archive.next_step_cut_off]]))
    elif community and not allowed:
        raise Stop([[archive.channel_not_allowed]])
    else:
        # Without anything behind the limit, the whole list was in the plan.
        work(["--replace-waiting", *arguments, plan["left"] if plan["more"] else settings["limit"]])


carry_out(archive)

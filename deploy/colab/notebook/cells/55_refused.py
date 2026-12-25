# @title [[refused.title]] { display-mode: "form" }
# @markdown [[refused.what]]
what_to_do = "nothing"  # @param ["nothing", "leave it out", "archive.org has allowed it"]
# @markdown [[refused.choices]]
refused_item = ""  # @param {type:"string", placeholder:"https://archive.org/details/..."}
# @markdown [[refused.item_help]]

if not globals().get("installed") or "work" not in globals():
    raise type("Stop", (Exception,), {"_render_traceback_": lambda self: [str(self)]})(
        [[need.archive]] if globals().get("installed") else [[need.install]])


def find_refused(text):
    """Returns the item and the job of the refused upload that the user means."""
    found = re.search(r"archive\.org/details/([\w.-]+)", text) or re.fullmatch(r"([\w.-]+)", text)
    item = found[1].rstrip(".") if found else text
    if not text and len(refused) == 1:
        item = next(iter(refused))
    if not refused:
        raise Stop([[refused.none]])
    if item not in refused:
        raise Stop([[refused.which]].format(items="\n".join(f"  https://archive.org/details/{name}" for name in refused)))
    return item, refused[item]


def say_left_out(item):
    print([[refused.left_out]].format(item=item))
    if globals().get("drive_folder") is None:
        print([[advice.refused_drive]])


def decide(choice, text):
    """Does with a refused upload what the user wants. Nothing here is sent without a new answer:
    the form keeps its choice, so running the step again must not be one."""
    if choice == "nothing":
        print([[refused.nothing]])
        return
    item, job = find_refused(text)
    again = choice == "archive.org has allowed it"
    if not again and item in left_out:
        say_left_out(item)
        return
    if again:
        if globals().get("drive_missing"):
            raise Stop([[need.drive]])
        if globals().get("keys") is None:
            raise Stop([[archive.no_keys]])
        print([[refused.sure]].format(item=item))
        if input([[refused.question]]).strip().lower() != [[refused.word]].lower():
            print([[refused.not_sent]])
            return
    code = run([PROGRAM, "jobs", "retry" if again else "cancel", job, "--lang", [[language]]], lambda name, line: None, Status())
    if code != 0:
        raise Stop([[refused.failed]])
    if again:
        del refused[item]
        left_out.discard(item)
        work([])
    else:
        left_out.add(item)
        say_left_out(item)


carry_out(lambda: decide(what_to_do, refused_item.strip()))

# @title [[finish.title]] { display-mode: "form" }
# @markdown [[finish.what]]
my_item = ""  # @param {type:"string", placeholder:"https://archive.org/details/..."}
# @markdown [[finish.warning]]

if not globals().get("installed") or "work" not in globals():
    raise type("Stop", (Exception,), {"_render_traceback_": lambda self: [str(self)]})(
        [[need.archive]] if globals().get("installed") else [[need.install]])


def finish(text):
    """Lets the job complete the unfinished item, because the user says that it is theirs."""
    if not text:
        print([[finish.nothing]])
        return
    if globals().get("drive_missing"):
        raise Stop([[need.drive]])  # another session may be uploading this very video
    if globals().get("keys") is None:
        raise Stop([[archive.no_keys]])
    # The address may come with words, a full stop or an ending such as ?tab=about.
    found = re.search(r"archive\.org/details/([\w.-]+)", text) or re.fullmatch(r"([\w.-]+)", text)
    item = found[1].rstrip(".") if found else text
    if item in completed and item not in unproven:
        print([[finish.done]].format(item=f"https://archive.org/details/{item}"))
        return
    if item not in unproven:
        raise Stop([[finish.unknown]].format(item=text))
    code = run([PROGRAM, "jobs", "retry", "--item-is-mine", unproven[item], "--lang", [[language]]],
               lambda name, line: None, Status(), keys.environment())
    if code != 0:
        raise Stop([[finish.settled]])
    del unproven[item]
    work([])


carry_out(lambda: finish(my_item.strip()))

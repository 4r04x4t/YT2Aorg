# @title [[keys.title]] { display-mode: "form" }
# @markdown [[keys.what]]
keys = None

if not globals().get("installed"):
    raise type("Stop", (Exception,), {"_render_traceback_": lambda self: [str(self)]})([[need.install]])

from getpass import getpass

try:
    from google.colab import userdata
except ImportError:  # not on Google Colab
    userdata = None


class Keys:
    """Holds the keys. Colab lists all variables beside the notebook, so this one never shows them."""

    def __init__(self, access, secret):
        self.environment = lambda: {"IA_ACCESS_KEY_ID": access, "IA_SECRET_ACCESS_KEY": secret}

    def __repr__(self):
        return "Keys(hidden)"


def read_key(name):
    """Returns a key from the Secrets of Colab, or from a hidden question."""
    problem = [[keys.missing]]
    if userdata is not None:
        try:
            value = userdata.get(name).strip()
            if value:
                return value
        except userdata.SecretNotFoundError:
            pass
        except userdata.NotebookAccessError:
            problem = [[keys.no_access]]
        except userdata.TimeoutException:
            problem = [[keys.timeout]]
    print(problem.format(name=name))
    return getpass([[keys.question]].format(name=name)).strip()


def load_keys():
    """Returns the keys when archive.org accepts them, or None."""
    access, secret = read_key("IA_ACCESS_KEY_ID"), read_key("IA_SECRET_ACCESS_KEY")
    if not access or not secret:
        print([[keys.none]])
        return None
    if not re.fullmatch(r"[!-~]+", access + secret):  # a real key has letters and digits only
        print([[keys.rejected]])
        return None
    found, checks = Keys(access, secret), []
    _, code = ask(["check"], checks.append, Status(), found.environment())
    failed = {check["reason"]: check["text"] for check in checks if check["status"] == "fail"}
    if "Internet Archive keys" in failed:
        print([[keys.rejected]])
        return None
    if "work directory" in failed:
        raise disk_is_full()
    if failed or not checks:
        done = HOME / "installed.txt"  # without a name in it, step 1 installs everything again
        done.write_text("\n" + done.read_text().split("\n")[-1])
        raise Stop([[keys.not_ready]].format(problems="\n".join(failed.values()) or [[run.failed]].format(code=code)))
    print([[keys.accepted]])
    return found


keys = carry_out(load_keys)

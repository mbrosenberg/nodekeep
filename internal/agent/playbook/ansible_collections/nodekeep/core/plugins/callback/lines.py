"""Writes each event as a line of JSON, which Nodekeep reads."""

DOCUMENTATION = r"""
name: lines
type: stdout
short_description: One line of JSON for each event
description: Only Nodekeep uses it.
author: Nodekeep
"""

import difflib
import json
import re

from ansible import context
from ansible.errors import AnsibleError
from ansible.plugins.callback import CallbackBase
from ansible.plugins.loader import lookup_loader

MAX_LINES = 200
# A log has no longer lines. Nodekeep looks for secrets before it cuts one.
MAX_LINE = 2000
# Nodekeep reads 256 KB for each event, and one character can take 12 bytes in JSON.
MAX_SIZE = 16_000
# What Ansible adds to the variable that ansible.builtin.debug shows.
HIDDEN = ("changed", "failed", "warnings", "deprecations", "exception", "ansible_loop_var", "ansible_index_var", "ansible_loop")


# Lookups run during a check too, and these run a program. Nodekeep looks for them in the text
# before, but a playbook can put a name together.
PROGRAMS = ("pipe", "lines")


def refuse(self, terms, variables=None, **options):
    raise AnsibleError("This lookup is not possible during a check, because it would run a program.")


def shortened(lines):
    kept = []
    for line in lines[:MAX_LINES]:
        kept.append(line[:MAX_LINE])
        if sum(map(len, kept)) > MAX_SIZE:
            return kept[:-1] + ["The rest is too long."]
    return kept


def printed(result):
    """What a task such as ansible.builtin.debug prints, which has no other effect."""
    shown = result["msg"] if "msg" in result else {name: value for name, value in result.items() if name not in HIDDEN and not name.startswith("_")}
    lines = []
    for value in shown if isinstance(shown, list) else [shown]:
        lines += (value if isinstance(value, str) else json.dumps(value, indent=2, ensure_ascii=False, default=str)).splitlines()
    return lines


def reason_of(values):
    """Why a task has failed, in a few words, and what else there is to know about it."""
    text = values.get("msg") or values.get("stderr") or values.get("exception") or ""
    if text == "non-zero return code":  # The program itself knows more.
        text = values.get("stderr") or values.get("stdout") or text
    if str(text).startswith("Status code was ") and values.get("url"):  # That of ansible.builtin.uri.
        status = values.get("status", -1)
        return values["url"] + (" answers with the status %s" % status if status > 0 else " does not answer"), str(text).splitlines()
    return str(text), []


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "stdout"
    CALLBACK_NAME = "nodekeep.core.lines"

    def __init__(self, *args, **options):
        super().__init__(*args, **options)
        if context.CLIARGS.get("check"):
            # All tasks get this, because their processes come from this one.
            for name in PROGRAMS:
                lookup_loader.get("ansible.builtin." + name, class_only=True).run = refuse

    def _write(self, **event):
        self._display.display(json.dumps(event))

    def _begin(self, task):
        # It is the path of the playbook, and the line and perhaps the column after it.
        place = re.search(r"\.yml:(\d+)(?::\d+)?$", str(task.get_path() or ""))
        self._write(event="task", title=task.get_name(), line=int(place.group(1)) if place else 0)

    def v2_playbook_on_task_start(self, task, is_conditional):
        self._begin(task)

    def v2_playbook_on_handler_task_start(self, task):
        self._begin(task)

    def _lines(self, result):
        if result.get("_ansible_no_log"):
            return []
        lines = list(result.get("nodekeep") or [])
        if result.get("_ansible_verbose_always") and not result.get("failed"):
            lines += printed(result)
        differences = result.get("diff") or []
        for item in differences if isinstance(differences, list) else [differences]:
            if not isinstance(item, dict):
                continue
            if "prepared" in item:
                lines += str(item["prepared"]).splitlines()
            elif "before" in item and "after" in item:
                before, after = (value if isinstance(value, str) else json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) for value in (item["before"], item["after"]))
                title = item.get("after_header") or item.get("before_header")
                found = [line.rstrip("\n") for line in difflib.unified_diff(before.splitlines(), after.splitlines(), n=0)][2:]
                lines += ([str(title)] if title and found else []) + found
        return shortened(lines)

    def _result(self, result, status):
        values = result._result
        text, more = reason_of(values) if status in ("failed", "ignored") else ("", [])
        says = ""
        if values.get("_ansible_no_log"):
            text, more = "The task hides its output.", []
        elif status in ("ok", "changed"):
            says = self._says(values)
        self._write(event="result", title=result._task.get_name(), status=status, text=" ".join((text or status).split())[:MAX_LINE], says=says, lines=shortened(more) + self._lines(values))

    def _says(self, values):
        """What a task tells people: the title of its message, or the one line that it prints."""
        if values.get("nodekeep_says"):
            return str(values["nodekeep_says"])[:MAX_LINE]
        lines = printed(values) if values.get("_ansible_verbose_always") and isinstance(values.get("msg"), str) else []
        return lines[0][:MAX_LINE] if len(lines) == 1 else ""

    def v2_runner_on_ok(self, result):
        # The items of a loop come one by one.
        if "results" in result._result and result._task.loop:
            return
        self._result(result, "changed" if result._result.get("changed") else "ok")

    def v2_runner_on_failed(self, result, ignore_errors=False):
        self._result(result, "ignored" if ignore_errors else "failed")

    def v2_runner_on_unreachable(self, result):
        self._result(result, "failed")

    def v2_runner_on_skipped(self, result):
        self._result(result, "skipped")

    def v2_runner_item_on_ok(self, result):
        self._result(result, "changed" if result._result.get("changed") else "ok")

    def v2_runner_item_on_failed(self, result):
        self._result(result, "ignored")

    def v2_runner_item_on_skipped(self, result):
        self._result(result, "skipped")

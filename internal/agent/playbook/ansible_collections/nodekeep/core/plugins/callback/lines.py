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

from ansible.plugins.callback import CallbackBase

MAX_LINES = 200


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "stdout"
    CALLBACK_NAME = "nodekeep.core.lines"

    def _write(self, **event):
        self._display.display(json.dumps(event))

    def v2_playbook_on_task_start(self, task, is_conditional):
        self._write(event="task", title=task.get_name())

    def v2_playbook_on_handler_task_start(self, task):
        self._write(event="task", title=task.get_name())

    def _lines(self, result):
        if result.get("_ansible_no_log"):
            return []
        lines = list(result.get("nodekeep") or [])
        differences = result.get("diff") or []
        for item in differences if isinstance(differences, list) else [differences]:
            if not isinstance(item, dict):
                continue
            if "prepared" in item:
                lines += str(item["prepared"]).splitlines()
            elif "before" in item and "after" in item:
                before, after = (value if isinstance(value, str) else json.dumps(value, indent=2, sort_keys=True) for value in (item["before"], item["after"]))
                title = item.get("after_header") or item.get("before_header")
                found = [line.rstrip("\n") for line in difflib.unified_diff(before.splitlines(), after.splitlines(), n=0)][2:]
                lines += ([str(title)] if title and found else []) + found
        return lines[:MAX_LINES]

    def _result(self, result, status):
        values = result._result
        text = values.get("msg") or values.get("stderr") or values.get("exception") or status
        if values.get("_ansible_no_log"):
            text = "The task hides its output."
        self._write(event="result", title=result._task.get_name(), status=status, text=" ".join(str(text).split())[:2000], lines=self._lines(values))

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

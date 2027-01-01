"""Asks the agent of this node for changes, in the same way as the web interface."""

import http.client
import json
import os
import socket
import struct

SERVICE = "/nodekeep.v1.NodekeepService/"


class Failure(Exception):
    """Says in a sentence why something cannot be done."""


class Unchanged(Exception):
    """Tells that everything is as wanted already."""


class Connection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("agent")
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(self.path)


class Agent:
    def __init__(self):
        path, self.run = os.environ.get("NODEKEEP_SOCKET"), os.environ.get("NODEKEEP_RUN")
        if not path or not self.run:
            raise Failure("Only Nodekeep can run this.")
        self.path = path

    def _send(self, method, body, kind):
        connection = Connection(self.path)
        headers = {
            "Content-Type": kind,
            "Connect-Protocol-Version": "1",
            "Nodekeep-Local": "1",
            "Nodekeep-Run": self.run,
        }
        try:
            connection.request("POST", SERVICE + method, body, headers)
            return connection, connection.getresponse()
        except OSError as error:
            raise Failure("The agent does not answer: %s" % error) from error

    def call(self, method, message):
        connection, response = self._send(method, json.dumps(message), "application/json")
        try:
            answer = json.loads(response.read() or b"{}")
        finally:
            connection.close()
        if response.status != 200:
            if answer.get("code") == "already_exists":
                raise Unchanged(answer.get("message", ""))
            raise Failure(answer.get("message") or "The agent has refused this.")
        return answer

    def plan(self, change):
        """Returns what a change will do."""
        return self.call("PlanChange", {"change": change})["plan"]

    def apply(self, plan):
        """Performs a plan, and returns the run once it has ended."""
        run = self.call("ApplyPlan", {"planId": plan["id"]})["run"]
        request = json.dumps({"runId": run["id"]}).encode()
        connection, response = self._send("StreamRun", struct.pack(">BI", 0, len(request)) + request, "application/connect+json")
        try:
            while True:
                head = response.read(5)
                if len(head) < 5:
                    break
                flags, length = struct.unpack(">BI", head)
                message = json.loads(response.read(length) or b"{}")
                if flags & 2:
                    if message.get("error"):
                        raise Failure(message["error"].get("message") or "The run cannot be followed.")
                    break
                run = message.get("run") or run
        finally:
            connection.close()
        if run.get("status") != "RUN_STATUS_SUCCEEDED":
            raise Failure(run.get("summary") or "The run did not succeed.")
        return run


def describe(plan):
    """Returns the lines that say what a plan changes."""
    lines = []
    for item in plan.get("differences", []):
        lines.append("%s: %s -> %s" % (item.get("label", ""), item.get("before") or "nothing", item.get("after") or "nothing"))
    return lines + plan.get("warnings", [])


def perform(module, change, **more):
    """Makes a change, or says in check mode what it would do, and ends the module. Its result also has
    what is in more."""
    try:
        agent = Agent()
        plan = agent.plan(change)
        result = {"changed": True, "msg": plan["title"], "nodekeep": describe(plan), **more}
        if not module.check_mode:
            result["msg"] = agent.apply(plan).get("summary", "")
    except Unchanged as reason:
        module.exit_json(changed=False, msg=str(reason))
    except Failure as error:
        module.fail_json(msg=str(error))
    module.exit_json(**result)

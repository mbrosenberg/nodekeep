"""Reads a secret from OpenBao."""

DOCUMENTATION = r"""
name: secret
short_description: Read a secret
description:
  - Returns a value that is in Secrets. The history says that the playbook has read it, and
    the log of the playbook never shows it.
options:
  _terms:
    description: Path of the secret and name of the value, such as V(apps/shop/TOKEN).
    required: true
author: Nodekeep
"""

EXAMPLES = r"""
- name: Tell the shop that there is a new version
  ansible.builtin.uri:
    url: https://shop.home.example.dev/release
    headers:
      Authorization: "Bearer {{ lookup('nodekeep.core.secret', 'apps/shop/TOKEN') }}"
"""

RETURN = r"""
_raw:
  description: The value.
  type: list
  elements: str
"""

from ansible.errors import AnsibleError
from ansible.plugins.lookup import LookupBase
from ansible_collections.nodekeep.core.plugins.module_utils.agent import Agent, Failure

# Ansible looks a value up again for each task and each item of a loop.
KNOWN = {}


class LookupModule(LookupBase):
    def run(self, terms, variables=None, **kwargs):
        for term in terms:
            if term in KNOWN:
                continue
            path, _, name = term.rpartition("/")
            try:
                agent = Agent()
                run = agent.apply(agent.plan({"showSecret": {"path": path, "name": name}}))
                KNOWN[term] = agent.call("GetRunResult", {"runId": run["id"]})["value"]
            except Failure as error:
                raise AnsibleError("Cannot read %s: %s" % (term, error)) from error
        return [KNOWN[term] for term in terms]

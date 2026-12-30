#!/usr/bin/python
"""Changes the version or the state of an app."""

DOCUMENTATION = r"""
module: app
short_description: Change the version or the state of an app
description:
  - Does the same as the web interface. Nodekeep backs the app up before it gets another
    version, tests it afterwards, and goes back if it does not work.
options:
  name:
    description: Name of the app.
    type: str
    required: true
  version:
    description:
      - The new tag of its image, or V(newest) for the newest versions that Nodekeep has found.
    type: str
  service:
    description: Service in its compose.yaml that gets the version. It is needed if the app has several images.
    type: str
  state:
    description: Start, stop, or restart the app.
    type: str
    choices: [started, stopped, restarted]
author: Nodekeep
"""

EXAMPLES = r"""
- name: Update the database
  nodekeep.core.app:
    name: shop
    service: db
    version: "17.7"

- name: Stop the web shop
  nodekeep.core.app:
    name: shop
    state: stopped
"""

RETURN = r"""
nodekeep:
  description: What the change is about.
  type: list
  elements: str
  returned: when something changes
"""

from ansible.module_utils.basic import AnsibleModule
from ansible_collections.nodekeep.core.plugins.module_utils.agent import perform


def main():
    module = AnsibleModule(
        argument_spec={
            "name": {"type": "str", "required": True},
            "version": {"type": "str"},
            "service": {"type": "str"},
            "state": {"type": "str", "choices": ["started", "stopped", "restarted"]},
        },
        required_one_of=[("version", "state")],
        mutually_exclusive=[("version", "state")],
        required_by={"service": "version"},
        supports_check_mode=True,
    )
    name, version = module.params["name"], module.params["version"]
    if version:
        change = {"setAppVersion": {"app": name, "service": module.params["service"] or "", "version": "" if version == "newest" else version}}
    else:
        verb = {"started": "start", "stopped": "stop", "restarted": "restart"}[module.params["state"]]
        change = {verb: {"workload": name}}
    perform(module, change)


if __name__ == "__main__":
    main()

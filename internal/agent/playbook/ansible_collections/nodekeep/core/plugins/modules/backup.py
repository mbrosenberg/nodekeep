#!/usr/bin/python
"""Backs up an app."""

DOCUMENTATION = r"""
module: backup
short_description: Back up an app
description: Does the same as Back up in the web interface.
options:
  app:
    description: Name of the app. Without it, Nodekeep backs up everything.
    type: str
author: Nodekeep
"""

EXAMPLES = r"""
- name: Back up the shop first
  nodekeep.core.backup:
    app: shop
"""

RETURN = r"""#"""

from ansible.module_utils.basic import AnsibleModule
from ansible_collections.nodekeep.core.plugins.module_utils.agent import perform


def main():
    module = AnsibleModule(argument_spec={"app": {"type": "str"}}, supports_check_mode=True)
    app = module.params["app"]
    perform(module, {"backUp": {"items": [app] if app else []}})


if __name__ == "__main__":
    main()

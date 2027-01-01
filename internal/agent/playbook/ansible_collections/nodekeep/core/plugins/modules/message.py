#!/usr/bin/python
"""Sends a message to the user."""

DOCUMENTATION = r"""
module: message
short_description: Send a message
description: Sends a message to where the messages of Nodekeep go. Choose that under Settings.
options:
  title:
    description: What it is about, in a few words.
    type: str
    required: true
  text:
    description: The message itself.
    type: str
author: Nodekeep
"""

EXAMPLES = r"""
- name: Say that the shop is new
  nodekeep.core.message:
    title: The shop has a new version
    text: "{{ release }}"
"""

RETURN = r"""#"""

from ansible.module_utils.basic import AnsibleModule
from ansible_collections.nodekeep.core.plugins.module_utils.agent import perform


def main():
    module = AnsibleModule(
        argument_spec={"title": {"type": "str", "required": True}, "text": {"type": "str", "default": ""}},
        supports_check_mode=True,
    )
    perform(module, {"sendMessage": {"title": module.params["title"], "text": module.params["text"]}}, nodekeep_says=module.params["title"])


if __name__ == "__main__":
    main()

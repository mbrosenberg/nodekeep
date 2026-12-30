# Playbooks

A playbook is a list of tasks for [Ansible](https://docs.ansible.com/ansible-core/devel/playbook_guide/index.html). Write one when a change has several steps that belong together, for example to update a database, then a server, and then the web page in front of it.

Under **Automation → Playbooks**, write a playbook in the browser, or take one from a repository on GitHub. Then:

1. **Save** it. Nodekeep keeps each version.
2. **Check** it. Ansible says what the playbook would change, and changes nothing.
3. **Run** it, or add a job that does so at a time, every few hours, or after there is a new version of an app.

## An example

```yaml
- name: Release the shop
  hosts: localhost
  gather_facts: false
  vars:
    release: newest
  tasks:
    - name: Back up the database
      nodekeep.core.backup:
        app: shop-db

    - name: Update the server
      nodekeep.core.app:
        name: shop
        service: api
        version: "{{ release }}"

    - name: Wait until the shop answers
      ansible.builtin.uri:
        url: https://shop.home.example.dev/health
      register: answer
      until: answer.status == 200
      retries: 20
      delay: 3
```

If the shop does not answer after a minute, the last task fails, and the server goes back to the version from before.

`release` is a variable. You can give it another value for one check or run, or in a job.

## Modules of Nodekeep

All modules of `ansible.builtin` work. These come with Nodekeep:

| Module | Option | Meaning |
| --- | --- | --- |
| `nodekeep.core.app` | `name` | The name of the app, as in its address in Nodekeep |
| | `version` | The new tag of the image, or `newest` for the newest versions that Nodekeep has found. One with a new first number comes only if there is no other. One that may be from somebody else never comes. |
| | `service` | The service in `compose.yaml` that gets the version, if the app has several images |
| | `state` | `started`, `stopped`, or `restarted`, instead of a version |
| `nodekeep.core.backup` | `app` | The app to back up. Without it, Nodekeep backs up everything. |
| `nodekeep.core.message` | `title` | What the message is about, in a few words |
| | `text` | The message itself |

They do the same as the buttons in Nodekeep. An app is backed up before it gets another version, tested afterwards, and goes back if it does not work. Messages go where you have chosen under **Settings**.

## Secrets

Never write a secret into a playbook. Put it under **Secrets**, and read it where you need it:

```yaml
headers:
  Authorization: "Bearer {{ lookup('nodekeep.core.secret', 'apps/shop/TOKEN') }}"
```

The history says that the playbook has read it. The log shows `***` in its place.

## What is different here

- A playbook is one file for this node: `hosts: localhost`, without roles, includes, and files with variables.
- It runs as root. During a check, its modules do too, and Nodekeep relies on them to change nothing. Read a playbook from somebody else before you check it.
- `check_mode: false` is not possible, because a check must change nothing.
- If a task fails, Nodekeep takes back the changes of apps. It cannot take back what other modules have changed, such as a file or a package.
- A playbook ends after 6 hours at the latest.

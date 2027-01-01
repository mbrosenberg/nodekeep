# Playbooks

A playbook is a list of tasks for [Ansible](https://docs.ansible.com/ansible-core/devel/playbook_guide/index.html). Write one when a change has several steps that belong together, for example to update a database, then a server, and then the web page in front of it.

Under **Automation → Playbooks**, write a playbook in the browser, or take one [from GitHub](#from-github). Then:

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

## From GitHub

A public repository needs no token. For a private one, add a token under **Settings** that may read the contents of the repository.

Nodekeep finds the playbooks in a repository by what is in the files, not by their names. It looks at up to 100 files that end in `.yml` or `.yaml` and have 64 KB at most, and begins at the top. It leaves out hidden folders and links.

Nodekeep keeps a copy, and remembers the commit and its date:

- **Every hour**, it looks whether the file has changed in the branch. If so, you see the lines that differ. The copy stays until you get the newer file.
- **What you have seen is what you get.** If the file changes again meanwhile, you look at it again first.
- **A newer file is a new version**, so it runs only after a check. An undo brings back the version from before, together with its check.
- **If you change the copy here**, it is yours, and it may read every secret like one that you have written. Nodekeep still tells you when the file changes on GitHub.

If the token under **Settings** has ended, public repositories still work.

A playbook from GitHub reads only the secrets that its file names in full, as in the example above. You see their names before you save it, and again if a newer file reads more. It does not get a secret whose name it works out while it runs, and the history shows that it wanted one. This helps against surprises, but it is no wall: a playbook runs as root, and root can reach everything on the node. Take playbooks only from repositories whose authors you trust.

## What is different here

- A playbook is one file for this node: `hosts: localhost`, without roles, includes, and files with variables.
- It runs as root. During a check, its modules do too, and Nodekeep relies on them to change nothing. Read a playbook from somebody else before you check it.
- `check_mode: false` is not possible, because a check must change nothing.
- Names of values are written out, without an alias or a tag. Line ends that no editor shows are not possible. Both could hide a task.
- A short text with many aliases can stand for a very long one. Nodekeep refuses a playbook with more than 50,000 values.
- If a task fails, Nodekeep takes back the changes of apps. It cannot take back what other modules have changed, such as a file or a package.
- A playbook ends after 6 hours at the latest.

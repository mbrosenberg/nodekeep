# Playbooks

A playbook is a list of tasks for [Ansible](https://docs.ansible.com/ansible-core/devel/playbook_guide/index.html). Write one when a change has several steps that belong together, for example to update a database, then a server, and then the web page in front of it.

Under **Automation**, press **Add job**. One page asks for everything, and one **Save** makes the playbook and its job:

1. **What** it does: a [template](#templates), one of your playbooks, a file [from GitHub](#from-github), or one that you write there. Next to it, you see its tasks in their order, which of them go back if a later one fails, how long one may wait, and which secrets it reads.
2. **When** it runs: at a time, every few hours, after there is a new version of an app, or only when you press **Run**. You see when that is in the next 48 hours.
3. **With** what: a name, and the values of its variables. A variable whose name or value is that of an app offers your apps, and **Another value** for any other text.

The first run checks by itself what the playbook would change, because you have just seen its tasks. If that check fails, nothing has changed. A version that comes later runs only after a check of yours, and the job shows **Check** in place of **Run** until then.

To try a playbook before a job runs it, press **Add playbook** under **Automation → Playbooks**. Its page leads from one step to the next, with the button that stands out:

1. **Save** keeps a new version. You can show each older one, and save it again.
2. **Check** lets Ansible say what the playbook would change, and changes nothing.
3. **Run** runs it.
4. **Update** gets a newer file from GitHub.

## Templates

Each template is a playbook like one of yours, and shows a field for each of its variables in place of the text. After you have saved a job with one, the playbook is under **Yours**, where you can change it. It runs only with the values that it needs, such as the app. As long as a job has an app as its value, you cannot remove that app.

| Template | What it does |
| --- | --- |
| Update an app safely | Backs the app up, gets the newest version, and goes back if its address does not answer |
| Update several apps in order | Updates one app after the other. If one does not work, it stops, and takes them all back. |
| Restart an app | Restarts the app, and waits until it answers |
| Check an address and send a message | Sends a message if an address does not answer, and says whether it did. Nodekeep needs to know first where messages go. |
| Write a file on the node | Gives a file its content, whatever somebody has changed in it. The log does not show the content, because it can have a password in it. |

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

## Larger applications

An application of several parts needs its changes in the right order. With a playbook in the repository of the application, that order is next to its code:

- **One task for each part**, as above. A part gets its new version only after the one before it works.
- **A task that waits** until a part really answers, such as `ansible.builtin.uri` with `until`. Its page says how long that takes at most.
- **All or nothing.** If a task fails, Nodekeep takes back each app that the playbook has changed, the last one first. What you cannot take back, such as a deleted folder, belongs at the end.
- **After a new version.** Let the job run after there is a new version of one of the apps. So a release that has built new images is on the node at most an hour later.
- **A message at the end** says that everything works. If the job fails, Nodekeep sends one by itself.

## What came out of it

If the last task of a playbook prints one line, such as `ansible.builtin.debug` with `msg`, that is what the run says everywhere in Nodekeep. Otherwise it is the title of the last message that the playbook has sent, or how many tasks have changed something.

The page of a job shows its last 20 runs. One that has failed says at which step, why, and what is as before, and has **Try again**.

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

Choose a repository, and Nodekeep lists the playbooks in it, with what each one is for and how many tasks it has. One that cannot run here says why.

A public repository needs no token. For a private one, press **Connect GitHub**, and give Nodekeep a token that may read the contents of the repository.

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

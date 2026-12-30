# Apps

An app is one Compose file with one or more containers. Under **Apps → Add app**, choose where it comes from:

| Source | What Nodekeep does |
| --- | --- |
| A repository on GitHub | Takes `compose.yaml` of the latest release, or the image that GitHub has built from the `Dockerfile`. Private repositories need a token, which the page asks for. |
| An image | Writes the Compose file for you, with a volume for each folder that the image declares |
| A Compose file | Uses it as it is |

A container that runs already can become an app too: **Docker → Not managed → Take over**. It keeps its volumes.

`Save` starts the app. If the app does not get healthy, Nodekeep removes it again.

## An example

```yaml
services:
  web:
    image: ghcr.io/example/photos:2.4.0
    mem_limit: 512m
    expose: ["8080"]
    environment:
      DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
    healthcheck:
      test: [CMD, /app, health]
      interval: 30s
    depends_on:
      db:
        condition: service_healthy
  db:
    image: postgres:18.1
    mem_limit: 512m
    environment:
      POSTGRES_USER: photos
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes: [data:/var/lib/postgresql]
    healthcheck:
      test: [CMD, pg_isready, -U, photos]
      interval: 30s

volumes:
  data:
```

- **An image with a version**, not `latest`. Nodekeep then knows what is new, and can go back.
- **A health check.** Nodekeep waits for it after each change, and goes back if it fails. Without one, a container only has to keep running.
- **A memory limit.** One app then cannot take the memory of all others.
- **No `ports`.** Visitors come through the address of the app. A published port gets past the sign-in.

## Secrets

Write `${NAME}` wherever the file needs a secret. Nodekeep asks for the value when you add the app, or makes a random one, and keeps it in OpenBao. Change it later under **Secrets**, and restart the app. The Compose file, the history, and the logs of Nodekeep never contain it.

An app can also read its secrets from OpenBao itself. Allow it under **Secrets → App access**. Its container then gets three variables, and signs in with [AppRole](https://openbao.org/docs/auth/approle/):

| Variable | Content |
| --- | --- |
| `OPENBAO_ADDR` | The address of OpenBao |
| `OPENBAO_ROLE_ID` | The role of the app |
| `OPENBAO_SECRET_ID` | The secret of the role |

The role opens `secret/data/apps/<app>` only, and OpenBao records each read.

## Who can open it

Each address under **Routing** says who may open it: some groups, everyone with an account, or anybody without a sign-in. Nodekeep asks for the sign-in, so an app without one of its own needs nothing else. One that has its own can trust these headers:

| Header | Content |
| --- | --- |
| `Remote-User` | The user name |
| `Remote-Name` | The full name |
| `Remote-Email` | The email address |
| `Remote-Groups` | The groups, separated by commas |

Nobody else can set them, and an address without a sign-in never has them.

## Update an app

Every 12 hours, Nodekeep asks the registries whether there is a newer image. If there is, the app says so, and `Update` installs it. To look at once, run the job "New versions" under Automation. The same goes for the services under Platform.

- **An image with a version**, such as `ghcr.io/example/photos:2.4.1`, gets the newest one with the same first number. If there is none, Nodekeep offers the next first number too, and says that you should read its notes before. It never does that for a database, and never together with a smaller update of another container.
- **An image with a name that moves**, such as `latest`, gets what this name stands for now.

If the new version does not work, the old one comes back. `Undo` and the page Versions of the app bring it back later, but not the data that the new version has changed.

## What is not possible

An app must not be able to take over the node. Nodekeep therefore refuses a Compose file that

- mounts the socket of Docker, or the files of Nodekeep
- uses the names, networks, or containers of the platform
- reads other files, with `include`, `extends`, `env_file`, or a secret from a file
- builds an image. Let GitHub do that: for a repository without an image, Nodekeep shows the workflow that you need.

Other risks are up to you. Nodekeep warns, for example, of a privileged container or one that can change folders of the system.

package fake

// The playbooks in the repository example/ops.
const (
	// ReleaseRecipes is the newest one, and ReleaseRecipesBefore the one of 12 December 2026.
	ReleaseRecipes = releaseRecipesStart + "180" + releaseRecipesMiddle + "      register: answer\n      until: answer.status == 200\n      retries: 60\n" + releaseRecipesEnd

	ReleaseRecipesBefore = releaseRecipesStart + "60" + releaseRecipesMiddle + releaseRecipesEnd

	releaseRecipesStart = `- name: Release Recipes
  hosts: localhost
  gather_facts: false
  vars:
    release: newest
    wait: `
	releaseRecipesMiddle = `
  tasks:
    - name: Back up Recipes
      nodekeep.core.backup:
        app: recipes
    - name: Update Recipes to the newest version
      nodekeep.core.app:
        name: recipes
        version: "{{ release }}"
    - name: Wait until Recipes answers
      ansible.builtin.uri:
        url: https://recipes.home.example.dev/health
        headers:
          Authorization: "Bearer {{ lookup('nodekeep.core.secret', 'apps/recipes/DEPLOY_TOKEN') }}"
        timeout: "{{ wait }}"
`
	releaseRecipesEnd = `    - name: Clear the cache of the pictures
      ansible.builtin.file:
        path: /srv/recipes/cache/pictures
        state: absent
    - name: Send a message
      nodekeep.core.message:
        title: Recipes runs with the newest version
`

	restartInOrder = `- name: Restart the apps in order
  hosts: localhost
  gather_facts: false
  tasks:
    - name: Restart Photos
      nodekeep.core.app: {name: photos, state: restarted}
    - name: Wait until Photos answers
      ansible.builtin.uri: {url: "https://photos.home.example.dev/health", timeout: 60}
    - name: Restart Recipes
      nodekeep.core.app: {name: recipes, state: restarted}
    - name: Wait until Recipes answers
      ansible.builtin.uri: {url: "https://recipes.home.example.dev/health", timeout: 60}
`
	emptyImport = `- name: Empty an import folder
  hosts: localhost
  gather_facts: false
  vars:
    app: photos
    older_than_days: 30
  tasks:
    - name: Find the files that are older
      ansible.builtin.find:
        paths: "/srv/{{ app }}/import"
        age: "{{ older_than_days }}d"
        recurse: true
      register: old
    - name: Remove them
      ansible.builtin.file:
        path: "{{ item.path }}"
        state: absent
      loop: "{{ old.files }}"
    - name: Send a message
      nodekeep.core.message:
        title: "The import folder of {{ app }} is empty"
`
	renewThumbnails = `- name: Renew the thumbnails
  hosts: localhost
  gather_facts: false
  tasks:
    - name: Run a command in photos-web
      ansible.builtin.command: docker exec photos-web renew-thumbnails
    - name: Send a message
      nodekeep.core.message:
        title: Photos has new thumbnails
`
)

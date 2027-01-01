package playbook

import (
	"maps"
	"slices"
	"testing"
)

func TestTemplatesCanRun(t *testing.T) {
	for _, template := range Templates() {
		book, err := Read(template.Content)
		if err != nil {
			t.Fatalf("%s: %v", template.Name, err)
		}
		if book.Description != template.Title || len(book.Secrets) > 0 || len(book.Warnings) > 0 {
			t.Errorf("%s is %q, reads %v, and warns of %v", template.Name, book.Description, book.Secrets, book.Warnings)
		}
		var names []string
		for _, v := range book.Variables {
			names = append(names, v.Name)
		}
		known := slices.Concat(slices.Collect(maps.Keys(template.hints)), slices.Collect(maps.Keys(template.kinds)), template.optional)
		for _, name := range known {
			if !slices.Contains(names, name) {
				t.Errorf("%s has no variable %s", template.Name, name)
			}
		}
	}
}

func TestDescribe(t *testing.T) {
	template := FindTemplate("update-app")
	book, err := Read(template.Content)
	if err != nil {
		t.Fatal(err)
	}
	described := template.Describe(book.Variables)
	app, address := described[0], described[1]
	if app.Kind != App || !app.Required || app.Title() != "App" {
		t.Errorf("the app is %+v", app)
	}
	if address.Required || address.Hint == "" || book.Variables[1].Hint != "" {
		t.Errorf("the address is %+v, and was %+v", address, book.Variables[1])
	}
	if FindTemplate("other") != nil {
		t.Error("there is a template that nobody knows")
	}
}

func TestKinds(t *testing.T) {
	book, err := Read("- hosts: localhost\n  vars:\n    app: photos\n    apps: \"\"\n    on: true\n    text: \"a\\nb\\n\"\n    release: newest\n  tasks:\n    - ansible.builtin.ping:\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Kind{"app": App, "apps": Apps, "on": Switch, "text": Lines, "release": Line}
	for _, v := range book.Variables {
		if v.Kind != want[v.Name] {
			t.Errorf("%s is a field of the kind %v", v.Name, v.Kind)
		}
	}
}

func TestTaskAt(t *testing.T) {
	book, err := Read(FindTemplate("update-app").Content)
	if err != nil {
		t.Fatal(err)
	}
	for line, want := range map[int]int{8: 0, 14: 1, 24: 2, 9: -1, 0: -1} {
		if got := book.taskAt(line); got != want {
			t.Errorf("line %d is in the task %d, want %d", line, got, want)
		}
	}
}

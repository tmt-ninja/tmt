package skills

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestReadBundledGuides(t *testing.T) {
	names := Names()
	if !slices.Equal(names, []string{"tmt", "tmt-inbox"}) {
		t.Fatalf("guide names = %v", names)
	}
	for _, name := range names {
		want, err := guides.ReadFile("guides/" + name + "/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadGuide(name)
		expected := strings.NewReplacer("{{binary}}", flavor.Binary, "{{homeEnv}}", flavor.EnvHome).Replace(string(want))
		if err != nil || !bytes.Equal(got, []byte(expected)) || len(got) == 0 {
			t.Fatalf("guide %s was not read exactly: %v", name, err)
		}
		topics, err := Topics(name)
		wantTopics := []string{}
		if name == "tmt" {
			wantTopics = []string{"run", "setup", "config", "install", "identities", "attention", "context"}
		}
		if err != nil || topics == nil || !slices.Equal(topics, wantTopics) {
			t.Fatalf("Go skill %s topics = %v, %v", name, topics, err)
		}
		for _, topic := range topics {
			body, err := ReadTopic(name, topic)
			if err != nil || len(body) == 0 || strings.Contains(string(body), "{{binary}}") {
				t.Fatalf("guide %s topic %s: %v", name, topic, err)
			}
		}
	}
	if _, err := ReadGuide("../guides/tmt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("path selector = %v", err)
	}
	if _, err := Topics("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unknown guide topics = %v", err)
	}
	for _, topic := range []string{"missing", "../SKILL", "nested/file"} {
		if _, err := ReadTopic("tmt", topic); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("topic %q = %v", topic, err)
		}
	}
}

func TestEmbeddedGuidesRetainMainRustAuthoredContent(t *testing.T) {
	nativeTokens := strings.NewReplacer("{{binary}}", "tmt", "{{homeEnv}}", "TMT_HOME")
	check := func(relative string) {
		t.Helper()
		goBody, goErr := guides.ReadFile("guides/" + relative)
		mainBody, mainErr := os.ReadFile(filepath.Join("..", "..", "..", "..", "skills", filepath.FromSlash(relative)))
		if goErr != nil || mainErr != nil || nativeTokens.Replace(string(goBody)) != string(mainBody) {
			t.Fatalf("guide %s differs from its canonical authored bytes: %v, %v", relative, goErr, mainErr)
		}
	}
	for _, name := range Names() {
		check(name + "/SKILL.md")
		topics, err := Topics(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, topic := range topics {
			check(name + "/references/" + topic + ".md")
		}
	}
}

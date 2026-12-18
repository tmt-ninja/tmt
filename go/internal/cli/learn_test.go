package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestLearnReadsBundledGuidanceWithoutState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unused")
	t.Setenv(flavor.EnvHome, root)

	for _, tc := range []struct {
		skill  string
		option []string
	}{
		{"tmt", []string{"--skill"}},
		{"tmt", []string{"--skill=tmt"}},
		{"tmt-inbox", []string{"--skill", "tmt-inbox"}},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"learn"}, tc.option...)
		status := (application{}).run(t.Context(), args, &stdout, &stderr)
		want, err := skills.ReadGuide(tc.skill)
		if err != nil || status != 0 || stderr.Len() != 0 || !bytes.Equal(stdout.Bytes(), want) {
			t.Fatalf("%v exit %d, stderr %q, guide match %v, guide error %v", args, status, &stderr, bytes.Equal(stdout.Bytes(), want), err)
		}
	}
	for _, tc := range []struct {
		args           []string
		stdout, stderr string
		status         int
	}{
		{[]string{"--json"}, `{"error":{"code":"JSON_UNSUPPORTED","message":"This command does not support --json."}}` + "\n", "", 1},
		{[]string{"--skill", "tmt-inbox", "--topics"}, "", "The tmt-inbox skill has no reference topics", 1},
		{[]string{"--topics"}, "", "the following required arguments were not provided:", 1},
		{[]string{"--skill", "tmt", "--topics", "run"}, "", "the argument '--topics' cannot be used with '[TOPIC]'", 1},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"learn"}, tc.args...)
		if status := (application{}).run(t.Context(), args, &stdout, &stderr); status != tc.status || stdout.String() != tc.stdout || !strings.Contains(stderr.String(), tc.stderr) {
			t.Fatalf("%v exit %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
		}
	}
	var quickStart, stderr bytes.Buffer
	if status := (application{}).run(t.Context(), []string{"learn"}, &quickStart, &stderr); status != 0 || stderr.Len() != 0 ||
		!strings.Contains(quickStart.String(), flavor.Binary+" learn --skill") {
		t.Fatalf("quick start: exit %d, stdout %q, stderr %q", status, &quickStart, &stderr)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("learn touched the data root: %v", err)
	}
}

func TestLearnPrintsEveryBundledSkillAndTopic(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unused")
	t.Setenv(flavor.EnvHome, root)
	learn := func(t *testing.T, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), append([]string{"learn"}, args...), &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("%q = %d, stderr %q", args, status, &stderr)
		}
		return stdout.Bytes()
	}
	for _, skill := range skills.Names() {
		t.Run(skill, func(t *testing.T) {
			guide, err := skills.ReadGuide(skill)
			if err != nil || !bytes.Equal(learn(t, "--skill", skill), guide) {
				t.Fatalf("guide differs from the bundle (%v)", err)
			}
			topics, err := skills.Topics(skill)
			if err != nil {
				t.Fatal(err)
			}
			if len(topics) == 0 {
				return
			}
			listing := learn(t, "--skill", skill, "--topics")
			for _, topic := range topics {
				reference, err := skills.ReadTopic(skill, topic)
				if err != nil || !bytes.Equal(learn(t, "--skill", skill, topic), reference) {
					t.Errorf("topic %s differs from the bundle (%v)", topic, err)
				}
				if !bytes.Contains(listing, []byte(topic)) {
					t.Errorf("topic %s is not listed: %s", topic, listing)
				}
			}
		})
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("learn touched the data root: %v", err)
	}
}

package colabcmd

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
)

// skillRoot holds the bundled skills the package build embeds beside the app.
const skillRoot = "skills"
const bundledPageSkill = "tmt-page"

// guideRoot holds the guides that only the command prints; no agent has them installed.
const guideRoot = "guides"

// printSkill writes the bundled Pages skill, one of its guides, or a
// companion skill by name. It reads only the embedded bytes: no core
// discovery, storage or server.
func printSkill(out io.Writer, bundle fs.FS, args []string) error {
	if len(args) > 1 {
		return errUsage
	}
	if bundle == nil {
		return says(errInputInvalid, "This build of Pages has no skill inside. Install a released build with tmt upgrade.")
	}
	file := path.Join(skillRoot, bundledPageSkill, "SKILL.md")
	if len(args) == 1 {
		name := args[0]
		if name == "" || name == bundledPageSkill || strings.ContainsAny(name, "/\\.") {
			return unknownSkillPart(bundle)
		}
		file = path.Join(guideRoot, name+".md")
		if _, err := fs.Stat(bundle, file); err != nil {
			file = path.Join(skillRoot, name, "SKILL.md")
		}
	}
	text, err := fs.ReadFile(bundle, file)
	if errors.Is(err, fs.ErrNotExist) {
		return unknownSkillPart(bundle)
	}
	if err != nil {
		return err
	}
	_, err = out.Write(text)
	return err
}

// unknownSkillPart names what the command can print, as the skill itself lists no guide.
func unknownSkillPart(bundle fs.FS) error {
	var names []string
	guides, _ := fs.Glob(bundle, path.Join(guideRoot, "*.md"))
	for _, guide := range guides {
		names = append(names, strings.TrimSuffix(path.Base(guide), ".md"))
	}
	companions, _ := fs.Glob(bundle, path.Join(skillRoot, "*", "SKILL.md"))
	for _, companion := range companions {
		if name := path.Base(path.Dir(companion)); name != bundledPageSkill {
			names = append(names, name)
		}
	}
	return says(errInputInvalid, "The bundled skill has no part with this name. It has %s.", strings.Join(names, ", "))
}

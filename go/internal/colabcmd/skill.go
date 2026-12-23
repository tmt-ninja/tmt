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

// printSkill writes the bundled Colab skill, one of its references, or a
// companion skill by name. It reads only the embedded bytes: no core
// discovery, storage or server.
func printSkill(out io.Writer, bundle fs.FS, args []string) error {
	if len(args) > 1 {
		return errUsage
	}
	if bundle == nil {
		return says(errInputInvalid, "This build of Colab has no skill inside. Install a released build with tmt upgrade.")
	}
	file := path.Join(skillRoot, "tmt-colab", "SKILL.md")
	if len(args) == 1 {
		name := args[0]
		if name == "" || name == "tmt-colab" || strings.ContainsAny(name, "/\\.") {
			return says(errInputInvalid, "The bundled skill has no part with this name. Run tmt colab skill to see the names.")
		}
		file = path.Join(skillRoot, "tmt-colab", "references", name+".md")
		if _, err := fs.Stat(bundle, file); err != nil {
			file = path.Join(skillRoot, name, "SKILL.md")
		}
	}
	text, err := fs.ReadFile(bundle, file)
	if errors.Is(err, fs.ErrNotExist) {
		return says(errInputInvalid, "The bundled skill has no part with this name. Run tmt colab skill to see the names.")
	}
	if err != nil {
		return err
	}
	_, err = out.Write(text)
	return err
}

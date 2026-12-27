package cli

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The native public grammar's help pages, captured with CLICOLOR_FORCE=1,
// redirected stdout, a private home and no discovered extensions. Keep the
// rendered rows so Clap's padding, option ordering and value annotations
// survive. TestHelpMatchesNative checks this projection against the oracle.
//
//go:embed help_native.json
var nativeHelpJSON []byte

// Help rendering and subcommand validation share the embedded usage text.
var helpPages = sync.OnceValue(loadHelpPages)

var helpStyleCodes = strings.NewReplacer("\x1b[0m", "", "\x1b[1m", "", "\x1b[2m", "")
var nativeProgram = regexp.MustCompile(`(?:^|[^[:alnum:]_.-]|\x1b\[[0-9]+m)(tmt)\b`)

func loadHelpPages() map[string]string {
	var pages map[string]string
	if err := json.Unmarshal(nativeHelpJSON, &pages); err != nil {
		panic(err)
	}
	// The shipped CLI already has the name captured in every page.
	if grammar.name == "tmt" {
		return pages
	}
	for path, page := range pages {
		var text strings.Builder
		start := 0
		for _, match := range nativeProgram.FindAllStringSubmatchIndex(page, -1) {
			left, right := match[2], match[3]
			if right < len(page) && strings.ContainsRune(".-", rune(page[right])) {
				continue
			}
			text.WriteString(page[start:left])
			text.WriteString(grammar.name)
			start = right
		}
		text.WriteString(page[start:])
		pages[path] = text.String()
	}
	return pages
}

// helpTopicPaths are the help pages' command paths, sorted. Completing the
// grammar needs only these, not the pages' rewritten text.
func helpTopicPaths() []string {
	var pages map[string]struct{}
	skipPage := json.UnmarshalFromFunc(func(dec *jsontext.Decoder, _ *struct{}) error {
		return dec.SkipValue()
	})
	if err := json.Unmarshal(nativeHelpJSON, &pages, json.WithUnmarshalers(skipPage)); err != nil {
		panic(err)
	}
	return slices.Sorted(maps.Keys(pages))
}

func registerPublicHelpTopics(root *commandSpec) {
	for _, path := range helpTopicPaths() {
		command := root
		for _, name := range strings.Fields(path) {
			child := command.child(name)
			if child == nil {
				command.children = append(command.children, commandSpec{name: name})
				child = &command.children[len(command.children)-1]
			}
			command = child
		}
	}
}

// writeStartHere projects the same local inventory as extension ls. Like
// native install_guidance::read, it never checks or acquires releases.
func writeStartHere(ctx context.Context, w io.Writer) error {
	userHome, err := processHome()
	var actions []extensionAction
	if err == nil {
		searchPath := os.Getenv("PATH")
		report := readExtensionListing(ctx, filepath.Join(userHome, ".local"), "", searchPath,
			install.DetectedGuidanceAgent(searchPath), nil, nil)
		actions = report.Guidance.Actions
	} else {
		actions = extensionListActions(nil, nil, "", "")
	}
	if len(actions) != 0 {
		if _, err := fmt.Fprintln(w, outputTerminal(w).Paint(clistyle.TokenTitle, "Start here:")); err != nil {
			return err
		}
		for _, action := range actions {
			if _, err := fmt.Fprintln(w, "  "+clistyle.Escape(extensionCommand(action.Args)+"  — "+action.Description)); err != nil {
				return err
			}
		}
	}
	_, err = fmt.Fprintln(w)
	return err
}

func renderHelp(w io.Writer, path []string) error {
	page := helpPages()[strings.Join(path, " ")]
	if len(path) == 0 {
		var err error
		page, err = rootHelpWithExtensions(page, os.Getenv("PATH"))
		if err != nil {
			return err
		}
	}
	if file, ok := w.(*os.File); ok {
		if width, ok := clistyle.ProbeWidth(file); ok {
			if width >= 40 {
				page = wrapHelp(page, width)
			}
			if os.Getenv("NO_COLOR") == "" && os.Getenv("CLICOLOR") != "0" && os.Getenv("TERM") != "dumb" {
				_, err := io.WriteString(w, page)
				return err
			}
		}
	}
	_, err := io.WriteString(w, helpStyleCodes.Replace(page))
	return err
}

func rootHelpWithExtensions(page, searchPath string) (string, error) {
	discovered, err := extcmd.Discover(searchPath)
	if err != nil {
		return "", err
	}
	userHome, _ := processHome()
	type aliasGroup struct {
		names []string
		path  string
	}
	groups := make(map[string]*aliasGroup)
	var ignored []clistyle.HelpEntry
	for _, name := range slices.Sorted(maps.Keys(discovered)) {
		path := discovered[name]
		if grammar.child(name) != nil || name == "api" {
			ignored = append(ignored, clistyle.HelpEntry{
				Name: "tmt-" + name, Description: "ignored: reserved core command (" + clistyle.HomePath(path, userHome) + ")",
			})
			continue
		}
		if !extcmd.ValidName(name) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			resolved = path
		}
		group := groups[resolved]
		if group == nil {
			group = &aliasGroup{path: path}
			groups[resolved] = group
		}
		group.names = append(group.names, name)
	}
	if len(groups) == 0 && len(ignored) == 0 {
		return page, nil
	}
	entries := make([]clistyle.HelpEntry, 0, len(groups)+len(ignored)+len(officialExtensions))
	for _, group := range groups {
		slices.SortFunc(group.names, func(a, b string) int {
			if byLength := cmp.Compare(len(b), len(a)); byLength != 0 {
				return byLength
			}
			return cmp.Compare(a, b)
		})
		name := group.names[0]
		if len(group.names) > 1 {
			name += " (also: " + strings.Join(group.names[1:], ", ") + ")"
		}
		entries = append(entries, clistyle.HelpEntry{Name: name, Description: clistyle.HomePath(group.path, userHome)})
	}
	slices.SortFunc(entries, func(a, b clistyle.HelpEntry) int { return cmp.Compare(a.Name, b.Name) })
	entries = append(entries, ignored...)
	// Every official product keeps its install hint, whatever its receipt says.
	for _, product := range officialExtensions {
		entries = append(entries, clistyle.HelpEntry{Name: product.name,
			Description: "not installed; " + flavor.Binary + " extension install " + product.name + " --yes"})
	}

	const extensionHeading = "\x1b[1mExtensions:\x1b[0m\n"
	const exampleHeading = "\x1b[1mExamples:\x1b[0m\n"
	before, current, found := strings.Cut(page, extensionHeading)
	_, after, ended := strings.Cut(current, exampleHeading)
	if !found || !ended {
		return page, nil
	}
	var section strings.Builder
	err = clistyle.WriteHelpSection(&section, clistyle.Terminal{Depth: clistyle.ANSI16},
		clistyle.HelpSection{Title: "Extensions", Entries: entries})
	if err != nil {
		return "", err
	}
	return before + section.String() + exampleHeading + after, nil
}

func wrapHelp(page string, width int) string {
	var out strings.Builder
	inExamples := false
	for line := range strings.SplitSeq(page, "\n") {
		plain := helpStyleCodes.Replace(line)
		content := strings.TrimLeftFunc(plain, unicode.IsSpace)
		inExamples = inExamples || content == "Examples:"
		if out.Len() != 0 {
			out.WriteByte('\n')
		}
		if inExamples || strings.HasPrefix(content, "Usage:") || content == grammar.name ||
			strings.HasPrefix(content, grammar.name+" ") || clistyle.DisplayWidth(plain) <= width {
			out.WriteString(line)
			continue
		}
		indent := plain[:len(plain)-len(content)]
		if gap := strings.Index(content, "  "); gap >= 0 {
			description := strings.TrimLeftFunc(content[gap:], unicode.IsSpace)
			column := clistyle.DisplayWidth(plain[:len(plain)-len(description)])
			if description != "" && width-column >= 20 {
				indent = strings.Repeat(" ", column)
			}
		}
		wrapHelpLine(&out, line, indent, width)
	}
	return out.String()
}

func wrapHelpLine(out *strings.Builder, line, indent string, width int) {
	column := 0
	hasWord := false
	for {
		start := strings.IndexFunc(line, func(ch rune) bool { return !unicode.IsSpace(ch) })
		if start < 0 {
			out.WriteString(line)
			return
		}
		gap, tail := line[:start], line[start:]
		end := strings.IndexFunc(tail, unicode.IsSpace)
		if end < 0 {
			end = len(tail)
		}
		word := tail[:end]
		gapWidth := clistyle.DisplayWidth(gap)
		wordWidth := clistyle.DisplayWidth(helpStyleCodes.Replace(word))
		if hasWord && wordWidth > 0 && column+gapWidth+wordWidth > width {
			out.WriteByte('\n')
			out.WriteString(indent)
			column = clistyle.DisplayWidth(indent)
		} else {
			out.WriteString(gap)
			column += gapWidth
		}
		out.WriteString(word)
		column += wordWidth
		hasWord = hasWord || wordWidth > 0
		line = tail[end:]
	}
}

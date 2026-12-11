package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Help rendering follows clap 4's help template as tmt-cli-style configures
// it: "{about-with-newline}\n{usage-heading} {usage}\n\n{all-args}{after-help}",
// bold titles and literals, dim example notes.

// usageLine is clap's help usage for c without the "Usage:" heading.
func (c *Command) usageLine(term clistyle.Terminal) string {
	var b strings.Builder
	bin := term.Paint(clistyle.TokenLiteral, c.BinName)
	b.WriteString(bin)
	if c.needsOptionsTag() {
		b.WriteString(" [OPTIONS]")
	}
	for _, part := range c.requiredUsage(term) {
		b.WriteString(" " + part)
	}
	for _, a := range c.Args {
		if a.positional() && !a.Hidden && !a.Required {
			b.WriteString(" " + a.positionalLabel())
		}
	}
	if visible := c.visibleSubs(); len(visible) > 0 {
		switch {
		case c.ArgsConflictSubs:
			b.WriteString("\n       " + bin + " <COMMAND>")
		case c.SubRequired:
			b.WriteString(" <COMMAND>")
		default:
			b.WriteString(" [COMMAND]")
		}
	}
	return b.String()
}

// needsOptionsTag: any visible option that is not required.
func (c *Command) needsOptionsTag() bool {
	for _, a := range c.Args {
		if !a.positional() && !a.Hidden && !a.Required {
			return true
		}
	}
	return false
}

// requiredUsage lists required options in definition order, then required
// groups, then required positionals (clap's get_required_usage_from).
func (c *Command) requiredUsage(term clistyle.Terminal) []string {
	var parts []string
	for _, a := range c.Args {
		if !a.positional() && a.Required && !a.Hidden {
			parts = append(parts, a.optionUsage(term))
		}
	}
	for _, g := range c.Groups {
		if !g.Required {
			continue
		}
		var members []string
		for _, id := range g.Args {
			if a := c.find(id); a != nil {
				members = append(members, a.optionUsage(clistyle.Terminal{}))
			}
		}
		parts = append(parts, "<"+strings.Join(members, "|")+">")
	}
	for _, a := range c.Args {
		if a.positional() && a.Required && !a.Hidden {
			parts = append(parts, a.positionalLabel())
		}
	}
	return parts
}

func (a *Arg) valueName() string {
	if a.ValueName != "" {
		return a.ValueName
	}
	return a.ID
}

// optionUsage is "--long <VALUE>" with the long painted as a literal.
func (a *Arg) optionUsage(term clistyle.Terminal) string {
	name := "--" + a.Long
	if a.Long == "" {
		name = "-" + string(a.Short)
	}
	text := term.Paint(clistyle.TokenLiteral, name)
	if a.takesValue() {
		text += " <" + a.valueName() + ">"
	}
	return text
}

func (a *Arg) positionalLabel() string {
	label := "<" + a.valueName() + ">"
	if !a.Required {
		label = "[" + a.valueName() + "]"
	}
	if a.Many {
		label += "..."
	}
	return label
}

func (c *Command) visibleSubs() []*Command {
	var subs []*Command
	for _, s := range c.Subs {
		if !s.Hidden {
			subs = append(subs, s)
		}
	}
	return subs
}

// description appends clap's [default: ...] and [possible values: ...],
// each piece in the dim context style.
func (a *Arg) description(term clistyle.Terminal) string {
	text := a.Help
	dim := func(piece string) string { return term.Paint(clistyle.TokenDim, piece) }
	var extras []string
	if a.Default != "" {
		extras = append(extras, dim("[default: ")+dim(a.Default)+dim("]"))
	}
	if len(a.Choices) > 0 {
		values := make([]string, len(a.Choices))
		for i, choice := range a.Choices {
			values[i] = dim(choice)
		}
		extras = append(extras, dim("[possible values: ")+strings.Join(values, dim(", "))+dim("]"))
	}
	for _, extra := range extras {
		if text != "" {
			text += " "
		}
		text += extra
	}
	return text
}

type helpRow struct {
	painted string
	width   int
	text    string
	// textWidth is the description's width without styles.
	textWidth int
}

// clap's help width when it is built without wrap_help: 100 columns.
const helpWidth = 100

func writeRows(b *strings.Builder, term clistyle.Terminal, title string, rows []helpRow) {
	if len(rows) == 0 {
		return
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n\n") {
		b.WriteString("\n")
	}
	b.WriteString(term.Paint(clistyle.TokenTitle, title+":") + "\n")
	longest := 0
	for _, row := range rows {
		longest = max(longest, row.width)
	}
	// clap's arg_next_line_help: descriptions move under their labels when
	// the label column takes over 40% and some description does not fit.
	taken := longest + 4
	nextLine := false
	for _, row := range rows {
		nextLine = nextLine || taken <= helpWidth && float64(taken)/helpWidth > 0.40 && row.textWidth > helpWidth-taken
	}
	for _, row := range rows {
		switch {
		case nextLine && row.text == "":
			b.WriteString("  " + row.painted + "\n")
		case nextLine:
			b.WriteString("  " + row.painted + "\n" + strings.Repeat(" ", 10) + row.text + "\n")
		default:
			b.WriteString("  " + row.painted + strings.Repeat(" ", longest-row.width+2) + row.text + "\n")
		}
	}
}

// Help renders what `-h` prints for c, before tmt-cli-style's wrapping.
func (c *Command) Help(term clistyle.Terminal) string {
	var b strings.Builder
	b.WriteString(c.Spec.Summary + "\n\n")
	b.WriteString(term.Paint(clistyle.TokenTitle, "Usage:") + " " + c.usageLine(term) + "\n\n")

	var args strings.Builder
	var commands []helpRow
	for _, s := range c.visibleSubs() {
		commands = append(commands, helpRow{term.Paint(clistyle.TokenLiteral, s.Spec.Name), clistyle.DisplayWidth(s.Spec.Name), s.Spec.Summary, clistyle.DisplayWidth(s.Spec.Summary)})
	}
	writeRows(&args, term, "Commands", commands)
	var positionals []helpRow
	for _, a := range c.Args {
		if a.positional() && !a.Hidden {
			label := a.positionalLabel()
			positionals = append(positionals, helpRow{label, clistyle.DisplayWidth(label), a.description(term), clistyle.DisplayWidth(a.description(clistyle.Terminal{}))})
		}
	}
	writeRows(&args, term, "Arguments", positionals)
	writeRows(&args, term, "Options", c.optionRows(term))
	b.WriteString(args.String())
	b.WriteString(afterHelp(term, c.Spec))
	return b.String()
}

// optionRows sorts visible options by clap's (display order, name).
func (c *Command) optionRows(term clistyle.Terminal) []helpRow {
	var options []*Arg
	for _, a := range c.Args {
		if !a.positional() && !a.Hidden {
			options = append(options, a)
		}
	}
	slices.SortStableFunc(options, func(x, y *Arg) int {
		if x.order != y.order {
			return x.order - y.order
		}
		return strings.Compare(x.sortName(), y.sortName())
	})
	rows := make([]helpRow, 0, len(options))
	for _, a := range options {
		plain, painted := "    ", "    "
		if a.Short != 0 {
			short := "-" + string(a.Short)
			plain, painted = short, term.Paint(clistyle.TokenLiteral, short)
			if a.Long != "" {
				plain += ", "
				painted += ", "
			}
		}
		if a.Long != "" {
			plain += "--" + a.Long
			painted += term.Paint(clistyle.TokenLiteral, "--"+a.Long)
		}
		if a.takesValue() {
			value := " <" + a.valueName() + ">"
			plain += value
			painted += value
		}
		rows = append(rows, helpRow{painted, clistyle.DisplayWidth(plain), a.description(term), clistyle.DisplayWidth(a.description(clistyle.Terminal{}))})
	}
	return rows
}

func (a *Arg) sortName() string {
	if a.Long != "" {
		return a.Long
	}
	return string(a.Short)
}

// afterHelp is tmt-cli-style's Details and Examples.
func afterHelp(term clistyle.Terminal, spec CommandSpec) string {
	var b strings.Builder
	b.WriteString("\n")
	if spec.Details != "" {
		b.WriteString(term.Paint(clistyle.TokenTitle, "Details:") + "\n")
		for _, line := range strings.Split(spec.Details, "\n") {
			b.WriteString("  " + line + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(term.Paint(clistyle.TokenTitle, "Examples:") + "\n")
	for i, example := range spec.Examples {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("  " + term.Paint(clistyle.TokenDim, "# "+example.Note) + "\n")
		b.WriteString("  " + example.Command + "\n")
	}
	return b.String()
}

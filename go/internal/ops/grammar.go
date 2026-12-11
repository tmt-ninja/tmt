package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// CommandSpec is one command's help registration: a summary, one to three
// examples and, rarely, Details (tmt-cli-style CommandSpec).
type CommandSpec struct {
	Name     string
	Summary  string
	Details  string
	Examples []clistyle.Example
	// JSON adds the command's own --json option (OutputModes::HumanAndJson).
	JSON bool
}

// ArgAction is what an argument does when it is present (clap ArgAction).
type ArgAction uint8

const (
	// ActionSet takes one value; a repeat is an error.
	ActionSet ArgAction = iota
	// ActionSetTrue is a flag.
	ActionSetTrue
	// ActionAppend takes one value per occurrence.
	ActionAppend
	// ActionHelp prints help (-h, --help).
	ActionHelp
	// ActionVersion prints the version (-V, --version).
	ActionVersion
)

// Arg is one argument of the grammar: an option when Long or Short is set,
// otherwise a positional in definition order.
type Arg struct {
	ID        string
	Long      string
	Short     rune
	ValueName string
	Help      string
	Action    ArgAction
	Required  bool
	// Many accepts one or more values (num_args(1..)); with Optional, zero or more.
	Many           bool
	Choices        []string
	Default        string
	Hyphen         bool
	NegativeNumber bool
	Hidden         bool
	Global         bool
	Trailing       bool
	Conflicts      []string
	Requires       []string
	RequiredUnless []string
	// RequiredIfEq is the id and value that make this argument required.
	RequiredIfEq [2]string
	// Parse validates a value; its error is clap's ValueValidation message.
	Parse func(string) error

	order int
}

func (a *Arg) positional() bool { return a.Long == "" && a.Short == 0 }

func (a *Arg) takesValue() bool {
	return a.Action == ActionSet || a.Action == ActionAppend
}

// Group is a clap ArgGroup: a name for several arguments, optionally
// required (at least one present) and multiple (more than one allowed).
type Group struct {
	ID       string
	Args     []string
	Required bool
	Multiple bool
}

// Command is one node of the grammar.
type Command struct {
	Spec    CommandSpec
	BinName string
	Version string
	Aliases []string
	Hidden  bool
	Args    []*Arg
	Groups  []Group
	Subs    []*Command
	// SubRequired is subcommand_required.
	SubRequired bool
	// SubNegatesReqs and ArgsConflictSubs are digest's two-usage form.
	SubNegatesReqs   bool
	ArgsConflictSubs bool

	nextOrder int
	parent    *Command
	// inherited are global arguments propagated from an ancestor.
	inherited map[string]bool
}

// command registers a spec with tmt-cli-style's shared -h/--help.
func command(spec CommandSpec) *Command {
	if spec.Name != "__complete" && (spec.Summary == "" || len(spec.Examples) == 0 || len(spec.Examples) > 3) {
		panic(spec.Name + " needs a summary and one to three examples")
	}
	c := &Command{Spec: spec}
	c.arg(&Arg{ID: "help", Short: 'h', Long: "help", Help: "Print help", Action: ActionHelp})
	if spec.JSON {
		c.arg(&Arg{ID: "json", Long: "json", Help: "Output one JSON document", Action: ActionSetTrue})
	}
	return c
}

// arg appends an argument; options take clap's next display order,
// positionals take none.
func (c *Command) arg(a *Arg) *Command {
	if !a.positional() {
		a.order = c.nextOrder
		c.nextOrder++
	}
	c.Args = append(c.Args, a)
	return c
}

func (c *Command) args(list ...*Arg) *Command {
	for _, a := range list {
		c.arg(a)
	}
	return c
}

func (c *Command) sub(children ...*Command) *Command {
	for _, child := range children {
		child.parent = c
		c.Subs = append(c.Subs, child)
	}
	return c
}

func (c *Command) alias(names ...string) *Command {
	c.Aliases = append(c.Aliases, names...)
	return c
}

func (c *Command) group(g Group) *Command {
	c.Groups = append(c.Groups, g)
	return c
}

func (c *Command) find(id string) *Arg {
	for _, a := range c.Args {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// child finds a visible or hidden subcommand by name or alias.
func (c *Command) child(word string) *Command {
	for _, s := range c.Subs {
		if s.Spec.Name == word {
			return s
		}
		for _, alias := range s.Aliases {
			if alias == word {
				return s
			}
		}
	}
	return nil
}

// build propagates the binary path and global arguments down the tree, as
// clap's Command::build does before help or parsing.
func (c *Command) build() {
	for _, s := range c.Subs {
		if s.BinName == "" {
			s.BinName = c.BinName + " " + s.Spec.Name
		}
		for _, a := range c.Args {
			if a.Global && s.find(a.ID) == nil {
				s.Args = append(s.Args, a)
				if s.inherited == nil {
					s.inherited = map[string]bool{}
				}
				s.inherited[a.ID] = true
			}
		}
		s.build()
	}
}

// path returns the command at the given subcommand names, or nil.
func (c *Command) path(names ...string) *Command {
	for _, name := range names {
		if c = c.child(name); c == nil {
			return nil
		}
	}
	return c
}

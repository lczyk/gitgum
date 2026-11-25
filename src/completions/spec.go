package completions

import (
	"fmt"
	"reflect"

	flags "github.com/jessevdk/go-flags"
)

// Spec is a command line as a completion script sees it: the commands, and
// for each its flags and positional arguments.
type Spec struct {
	Commands []Command
}

type Command struct {
	Name        string
	Aliases     []string
	Description string
	Flags       []Flag
	Args        []Arg
}

// Names is the command's name followed by its aliases.
func (c Command) Names() []string {
	return append([]string{c.Name}, c.Aliases...)
}

// ValueKind says whether a flag takes a value.
type ValueKind int

const (
	NoValue       ValueKind = iota // a switch
	RequiredValue                  // -n 5, -n5, -n=5
	OptionalValue                  // alone, or with the value attached: -w, -w5
)

type Flag struct {
	Short       string // one letter, or empty
	Long        string // without the dashes, or empty
	Description string
	Value       ValueKind
	Integer     bool // the value is a whole number
}

type Arg struct {
	Name        string
	Description string
	Optional    bool
	Choices     []Choice // empty: anything goes
}

type Choice struct {
	Name        string
	Description string
}

// FromParser reads the Spec off a go-flags parser. choices supplies what the
// parser cannot know: the values a positional argument takes, keyed by command
// name and then argument name. An entry that matches no argument is a
// programming error and panics, so a renamed argument cannot silently lose
// its completions.
func FromParser(p *flags.Parser, choices map[string]map[string][]Choice) Spec {
	unused := map[string]bool{}
	for cmd, args := range choices {
		for arg := range args {
			unused[cmd+" "+arg] = true
		}
	}

	var spec Spec
	for _, c := range p.Commands() {
		if c.Hidden {
			continue
		}
		cmd := Command{Name: c.Name, Aliases: c.Aliases, Description: c.ShortDescription}
		for _, o := range c.Options() {
			if o.Hidden {
				continue
			}
			f := Flag{Long: o.LongName, Description: o.Description}
			if o.ShortName != 0 {
				f.Short = string(o.ShortName)
			}
			kind := o.Field().Type
			for kind.Kind() == reflect.Pointer {
				kind = kind.Elem()
			}
			switch {
			case o.OptionalArgument:
				f.Value = OptionalValue
			case kind.Kind() != reflect.Bool:
				f.Value = RequiredValue
				f.Integer = kind.Kind() >= reflect.Int && kind.Kind() <= reflect.Uint64
			}
			cmd.Flags = append(cmd.Flags, f)
		}
		for _, a := range c.Args() {
			cmd.Args = append(cmd.Args, Arg{
				Name:        a.Name,
				Description: a.Description,
				Optional:    a.Required < 1,
				Choices:     choices[c.Name][a.Name],
			})
			delete(unused, c.Name+" "+a.Name)
		}
		spec.Commands = append(spec.Commands, cmd)
	}

	for key := range unused {
		panic(fmt.Sprintf("completions: choices given for %q, which is not an argument of any command", key))
	}
	return spec
}

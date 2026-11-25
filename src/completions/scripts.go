package completions

import (
	"fmt"
	"strings"
	"unicode"
)

// The functions and helpers a script defines are all named after the canonical
// binary, whatever name the completions are installed under: a script sourced
// for both `gitgum` and `gg` then defines them twice over, identically.

const helpText = "Show help"

// oneLine keeps a description to a single line, since every shell gives it one.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// ------ bash ------------------------------------------------------------------

// bashScript completes by word list: the commands at the top level, and under
// a command its flags and the choices of its arguments.
func bashScript(cmdName string, spec Spec) string {
	var b strings.Builder
	b.WriteString(`_gitgum_completion() {
    local i cur opts cmd
    COMPREPLY=()
    if [[ "${BASH_VERSINFO[0]}" -ge 4 ]]; then
        cur="$2"
    else
        cur="${COMP_WORDS[COMP_CWORD]}"
    fi
    cmd=""

    for i in "${COMP_WORDS[@]:0:COMP_CWORD}"; do
        case "${cmd},${i}" in
            ",$1")
                cmd="gitgum"
                ;;
`)
	for _, c := range spec.Commands {
		patterns := make([]string, 0, 1+len(c.Aliases))
		for _, name := range c.Names() {
			patterns = append(patterns, "gitgum,"+name)
		}
		fmt.Fprintf(&b, "            %s)\n                cmd=%q\n                ;;\n", strings.Join(patterns, "|"), bashID(c.Name))
	}
	b.WriteString(`        esac
    done

    case "${cmd}" in
        gitgum)
`)
	top := []string{"-h", "--help", "-v", "--version"}
	for _, c := range spec.Commands {
		top = append(top, c.Name)
	}
	fmt.Fprintf(&b, "            opts=%q\n            ;;\n", strings.Join(top, " "))
	for _, c := range spec.Commands {
		var words []string
		for _, a := range c.Args {
			for _, ch := range a.Choices {
				words = append(words, ch.Name)
			}
		}
		for _, f := range c.Flags {
			words = append(words, flagSpellings(f)...)
		}
		words = append(words, "-h", "--help")
		fmt.Fprintf(&b, "        %s)\n            opts=%q\n            ;;\n", bashID(c.Name), strings.Join(words, " "))
	}
	b.WriteString(`        *)
            return 0
            ;;
    esac
    COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
}

if [[ "${BASH_VERSINFO[0]}" -eq 4 && "${BASH_VERSINFO[1]}" -ge 4 || "${BASH_VERSINFO[0]}" -gt 4 ]]; then
    complete -F _gitgum_completion -o nosort -o bashdefault -o default ` + cmdName + `
else
    complete -F _gitgum_completion -o bashdefault -o default ` + cmdName + `
fi
`)
	return b.String()
}

// bashID is the value of $cmd while the words so far name command.
func bashID(command string) string {
	return "gitgum_" + strings.ReplaceAll(command, "-", "_")
}

// flagSpellings is -s and --long, whichever the flag has.
func flagSpellings(f Flag) []string {
	var out []string
	if f.Short != "" {
		out = append(out, "-"+f.Short)
	}
	if f.Long != "" {
		out = append(out, "--"+f.Long)
	}
	return out
}

// ------ fish ------------------------------------------------------------------

func fishScript(cmdName string, spec Spec) string {
	var b strings.Builder
	var every []string
	for _, c := range spec.Commands {
		every = append(every, c.Names()...)
	}
	fmt.Fprintf(&b, "function __fish_gitgum_no_subcommand\n    not __fish_seen_subcommand_from %s\nend\n\n", strings.Join(every, " "))

	for _, c := range spec.Commands {
		fmt.Fprintf(&b, "complete -c %s -n __fish_gitgum_no_subcommand -f -a %s -d %s\n", cmdName, c.Name, fishQuote(c.Description))
	}
	fmt.Fprintf(&b, "\ncomplete -c %s -s h -l help -d %s\n", cmdName, fishQuote(helpText))
	fmt.Fprintf(&b, "complete -c %s -n __fish_gitgum_no_subcommand -s v -l version -d 'Show version'\n", cmdName)

	for _, c := range spec.Commands {
		if len(c.Flags) == 0 && !hasChoices(c) {
			continue
		}
		under := fishQuote("__fish_seen_subcommand_from " + strings.Join(c.Names(), " "))
		b.WriteString("\n")
		for _, a := range c.Args {
			for _, ch := range a.Choices {
				fmt.Fprintf(&b, "complete -c %s -n %s -f -a %s -d %s\n", cmdName, under, fishQuote(ch.Name), fishQuote(ch.Description))
			}
		}
		for _, f := range c.Flags {
			fmt.Fprintf(&b, "complete -c %s -n %s", cmdName, under)
			if f.Short != "" {
				fmt.Fprintf(&b, " -s %s", f.Short)
			}
			if f.Long != "" {
				fmt.Fprintf(&b, " -l %s", f.Long)
			}
			if f.Value == RequiredValue {
				b.WriteString(" -x")
			}
			fmt.Fprintf(&b, " -d %s\n", fishQuote(f.Description))
		}
	}
	return b.String()
}

func hasChoices(c Command) bool {
	for _, a := range c.Args {
		if len(a.Choices) > 0 {
			return true
		}
	}
	return false
}

// fishQuote single-quotes s. Inside single quotes fish reads only \\ and \'
// as escapes.
func fishQuote(s string) string {
	s = strings.ReplaceAll(oneLine(s), `\`, `\\`)
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

// ------ zsh -------------------------------------------------------------------

func zshScript(cmdName string, spec Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#compdef %s\n\n", cmdName)
	b.WriteString(`_gitgum() {
    local context curcontext="$curcontext" state line ret=1
    typeset -A opt_args

    _arguments -C \
        '(-h --help)'{-h,--help}'[Show help]' \
        '(-v --version)'{-v,--version}'[Show version]' \
        '1: :_gitgum_commands' \
        '*::arg:->args' \
        && ret=0

    case $state in
        args)
            case $line[1] in
`)
	for _, c := range spec.Commands {
		fmt.Fprintf(&b, "                %s)\n                    _arguments \\\n", strings.Join(c.Names(), "|"))
		for i, a := range c.Args {
			fmt.Fprintf(&b, "                        %s \\\n", zshArg(i+1, a))
		}
		for _, f := range c.Flags {
			fmt.Fprintf(&b, "                        %s \\\n", zshFlag(f))
		}
		b.WriteString("                        '(-h --help)'{-h,--help}'[Show help]' \\\n                        && ret=0\n                    ;;\n")
	}
	b.WriteString(`            esac
            ;;
    esac

    return ret
}

_gitgum_commands() {
    local -a commands
    commands=(
`)
	for _, c := range spec.Commands {
		fmt.Fprintf(&b, "        %s\n", zshQuote(c.Name+":"+zshEscape(c.Description, ":")))
	}
	b.WriteString(`    )
    _describe -t commands 'command' commands
}

if [ "$funcstack[1]" = "_gitgum" ]; then
    _gitgum "$@"
else
    compdef _gitgum ` + cmdName + `
fi
`)
	return b.String()
}

// zshFlag is one _arguments option spec: an exclusion list when the flag has
// two spellings, the description in brackets, and ":name:" when a value has
// to follow. An optional value is left out, which keeps the bare flag
// completing; the value goes on attached.
func zshFlag(f Flag) string {
	tail := "[" + zshEscape(f.Description, "[]:") + "]"
	if f.Value == RequiredValue {
		tail += ":" + zshEscape(nameOf(f), ":") + ":"
	}
	if f.Short != "" && f.Long != "" {
		return fmt.Sprintf("'(-%s --%s)'{-%s,--%s}%s", f.Short, f.Long, f.Short, f.Long, zshQuote(tail))
	}
	return zshQuote(flagSpellings(f)[0] + tail)
}

// zshArg is the spec of the n-th positional: "n:name:action", with a second
// colon after n when it may be left out. The action lists the choices with
// their descriptions, or is empty for a free-form value.
func zshArg(n int, a Arg) string {
	sep := ":"
	if a.Optional {
		sep = "::"
	}
	action := ""
	if len(a.Choices) > 0 {
		parts := make([]string, len(a.Choices))
		for i, ch := range a.Choices {
			parts[i] = fmt.Sprintf(`%s\:"%s"`, ch.Name, zshEscape(ch.Description, `":`))
		}
		action = "((" + strings.Join(parts, " ") + "))"
	}
	return zshQuote(fmt.Sprintf("%d%s%s:%s", n, sep, zshEscape(strings.ToLower(a.Name), ":"), action))
}

func nameOf(f Flag) string {
	if f.Long != "" {
		return f.Long
	}
	return f.Short
}

// zshEscape backslash-escapes the backslash and each character of special in
// s, for the places where _arguments gives them meaning.
func zshEscape(s, special string) string {
	var b strings.Builder
	for _, r := range oneLine(s) {
		if r == '\\' || strings.ContainsRune(special, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// zshQuote single-quotes s for the shell. A quote inside has to close the
// string, stand escaped, and reopen it.
func zshQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ------ nu --------------------------------------------------------------------

// nuScript declares every command as an extern, once per spelling: nu
// completes from signatures, and an alias has none unless given one.
func nuScript(cmdName string, spec Spec) string {
	var b strings.Builder
	b.WriteString("module completions {\n\n")

	for _, c := range spec.Commands {
		for _, a := range c.Args {
			if len(a.Choices) == 0 {
				continue
			}
			fmt.Fprintf(&b, "  def %s [] {\n    [\n", nuQuote(nuCompleter(c, a)))
			for _, ch := range a.Choices {
				fmt.Fprintf(&b, "      { value: %s, description: %s }\n", nuQuote(ch.Name), nuQuote(oneLine(ch.Description)))
			}
			b.WriteString("    ]\n  }\n\n")
		}
	}

	fmt.Fprintf(&b, "  export extern %s [\n    --help(-h) # %s\n    --version(-v) # Show version\n  ]\n\n", nuQuote(cmdName), helpText)

	for _, c := range spec.Commands {
		for _, name := range c.Names() {
			fmt.Fprintf(&b, "  export extern %s [\n", nuQuote(cmdName+" "+name))
			for _, a := range c.Args {
				param := nuIdent(a.Name)
				if a.Optional {
					param += "?"
				}
				param += ": string"
				if len(a.Choices) > 0 {
					param += "@" + nuQuote(nuCompleter(c, a))
				}
				fmt.Fprintf(&b, "    %s%s\n", param, nuComment(a.Description))
			}
			// Not every command declares the arguments it reads, and an
			// extern turns away any it does not list.
			b.WriteString("    ...rest: string\n")
			for _, f := range c.Flags {
				fmt.Fprintf(&b, "    %s%s\n", nuFlag(f), nuComment(f.Description))
			}
			fmt.Fprintf(&b, "    --help(-h) # %s\n  ]\n\n", helpText)
		}
	}

	b.WriteString("}\n\nexport use completions *\n")
	return b.String()
}

// nuFlag is a flag's signature. Only a required value is declared: nu has no
// way to say a value may be left out, and declaring one would make it refuse
// the bare flag.
func nuFlag(f Flag) string {
	var sig string
	switch {
	case f.Long != "" && f.Short != "":
		sig = fmt.Sprintf("--%s(-%s)", f.Long, f.Short)
	case f.Long != "":
		sig = "--" + f.Long
	default:
		sig = "-" + f.Short
	}
	if f.Value == RequiredValue {
		if f.Integer {
			return sig + ": int"
		}
		return sig + ": string"
	}
	return sig
}

func nuCompleter(c Command, a Arg) string {
	return fmt.Sprintf("nu-complete gitgum %s %s", c.Name, nuIdent(a.Name))
}

// nuIdent turns an argument's display name ("[REMOTE/]NUMBER") into a
// parameter name ("remote_number").
func nuIdent(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "_"):
			b.WriteByte('_')
		}
	}
	if out := strings.TrimSuffix(b.String(), "_"); out != "" {
		return out
	}
	return "arg"
}

func nuComment(description string) string {
	if description = oneLine(description); description != "" {
		return " # " + description
	}
	return ""
}

func nuQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

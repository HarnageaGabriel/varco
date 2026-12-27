package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/HarnageaGabriel/varco/internal/compare"
)

var completionShells = []string{"bash", "zsh", "fish", "powershell"}

type completionDetail struct {
	values []string
	path   bool
}

func bodyPolicyValues() []string {
	values := make([]string, len(compare.BodyPolicies))
	for index, policy := range compare.BodyPolicies {
		values[index] = string(policy)
	}
	return values
}

// completionDetails adds value choices and file completion to flags the flag
// sets already define; the flag names themselves come from the real FlagSets.
var completionDetails = map[string]map[string]completionDetail{
	"diff": {
		"format": {values: diffFormats},
		"scheme": {values: diffSchemes},
	},
	"plan": {
		"f":          {path: true},
		"format":     {values: planFormats},
		"kubeconfig": {path: true},
		"profile":    {values: acceptedProfiles},
	},
	"run": {
		"body":               {values: bodyPolicyValues()},
		"exceptions":         {path: true},
		"f":                  {path: true},
		"format":             {values: runFormats},
		"kubeconfig":         {path: true},
		"output":             {path: true},
		"plan":               {path: true},
		"profile":            {values: acceptedProfiles},
		"suggest-exceptions": {path: true},
	},
}

type completionFlag struct {
	Name   string
	Bool   bool
	Path   bool
	Values []string
}

type completionCommand struct {
	Name  string
	Flags []completionFlag
}

func runCompletion(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("completion", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 {
		return configFailure(stderr, "completion requires one shell: bash, zsh, fish or powershell")
	}
	script, ok := completionScript(flags.Arg(0))
	if !ok {
		return configFailure(stderr, fmt.Sprintf("unknown shell %q; want bash, zsh, fish or powershell", flags.Arg(0)))
	}
	if _, err := io.WriteString(stdout, script); err != nil {
		_, _ = fmt.Fprintln(stderr, "completion:", err)
		return 4
	}
	return 0
}

func completionScript(shell string) (string, bool) {
	commands := completionCommands()
	switch shell {
	case "bash":
		return bashCompletion(commands), true
	case "zsh":
		return zshCompletion(commands), true
	case "fish":
		return fishCompletion(commands), true
	case "powershell":
		return powershellCompletion(commands), true
	default:
		return "", false
	}
}

func completionCommands() []completionCommand {
	names := topLevelCommandNames()
	commands := make([]completionCommand, 0, len(names))
	for _, name := range names {
		commands = append(commands, completionCommandFor(name))
	}
	return commands
}

func completionCommandFor(name string) completionCommand {
	command := completionCommand{Name: name}
	if name == "help" {
		return command
	}
	for _, flag := range helpFlags(commandHelp(name)) {
		if detail, ok := completionDetails[name][flag.Name]; ok {
			flag.Values = detail.values
			flag.Path = detail.path
		}
		command.Flags = append(command.Flags, flag)
	}
	return command
}

// commandHelp runs the command's own FlagSet with -h, so the flag list comes
// from the real flag definitions and cannot drift from them.
func commandHelp(name string) string {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{name, "-h"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		return ""
	}
	if stderr.Len() > 0 {
		return stderr.String()
	}
	return stdout.String()
}

func helpFlags(help string) []completionFlag {
	var flags []completionFlag
	for _, line := range strings.Split(help, "\n") {
		if !strings.HasPrefix(line, "  -") {
			continue
		}
		rest := line[3:]
		name := rest
		isBool := true
		if index := strings.IndexAny(rest, " \t"); index >= 0 {
			name = rest[:index]
			if rest[index] == ' ' {
				isBool = false
			}
		}
		if name == "" {
			continue
		}
		flags = append(flags, completionFlag{Name: name, Bool: isBool})
	}
	return flags
}

func topLevelCommandNames() []string {
	var names []string
	inCommands := false
	for _, line := range strings.Split(usage, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inCommands {
			if trimmed == "Commands:" {
				inCommands = true
			}
			continue
		}
		if trimmed == "" {
			break
		}
		if fields := strings.Fields(trimmed); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	return names
}

func flagForms(name string) []string {
	forms := []string{"--" + name}
	if len(name) == 1 {
		forms = append(forms, "-"+name)
	}
	return forms
}

func flagWords(flags []completionFlag) []string {
	words := make([]string, 0, len(flags))
	for _, flag := range flags {
		words = append(words, flagForms(flag.Name)...)
	}
	return words
}

func specialFlags(flags []completionFlag) []completionFlag {
	var special []completionFlag
	for _, flag := range flags {
		if flag.Path || len(flag.Values) > 0 {
			special = append(special, flag)
		}
	}
	return special
}

func bashCompletion(commands []completionCommand) string {
	var b strings.Builder
	b.WriteString("# bash completion for varco\n\n")
	b.WriteString("_varco_completion() {\n")
	b.WriteString("  local cur prev cmd line\n")
	b.WriteString("  COMPREPLY=()\n")
	b.WriteString("  cur=\"${COMP_WORDS[COMP_CWORD]}\"\n")
	b.WriteString("  prev=\"${COMP_WORDS[COMP_CWORD-1]}\"\n")
	b.WriteString("  if [[ ${COMP_CWORD} -eq 1 ]]; then\n")
	fmt.Fprintf(&b, "    COMPREPLY=( $(compgen -W %q -- \"${cur}\") )\n", strings.Join(commandNames(commands), " "))
	b.WriteString("    return 0\n")
	b.WriteString("  fi\n")
	b.WriteString("  cmd=\"${COMP_WORDS[1]}\"\n")
	b.WriteString("  case \"${cmd}\" in\n")
	for _, command := range commands {
		if command.Name == "help" {
			continue
		}
		fmt.Fprintf(&b, "    %s)\n", command.Name)
		if command.Name == "completion" {
			fmt.Fprintf(&b, "      COMPREPLY=( $(compgen -W %q -- \"${cur}\") )\n", strings.Join(completionShells, " "))
			b.WriteString("      ;;\n")
			continue
		}
		if special := specialFlags(command.Flags); len(special) > 0 {
			b.WriteString("      case \"${prev}\" in\n")
			for _, flag := range special {
				fmt.Fprintf(&b, "        %s)\n", strings.Join(flagForms(flag.Name), "|"))
				if flag.Path {
					b.WriteString("          while IFS= read -r line; do\n")
					b.WriteString("            COMPREPLY+=(\"$line\")\n")
					b.WriteString("          done < <(compgen -f -- \"${cur}\")\n")
				} else {
					fmt.Fprintf(&b, "          COMPREPLY=( $(compgen -W %q -- \"${cur}\") )\n", strings.Join(flag.Values, " "))
				}
				b.WriteString("          return 0\n")
				b.WriteString("          ;;\n")
			}
			b.WriteString("      esac\n")
		}
		if len(command.Flags) > 0 {
			fmt.Fprintf(&b, "      COMPREPLY=( $(compgen -W %q -- \"${cur}\") )\n", strings.Join(flagWords(command.Flags), " "))
		}
		b.WriteString("      ;;\n")
	}
	b.WriteString("  esac\n")
	b.WriteString("}\n")
	b.WriteString("complete -o filenames -F _varco_completion varco\n")
	return b.String()
}

func zshCompletion(commands []completionCommand) string {
	var b strings.Builder
	b.WriteString("#compdef varco\n\n")
	b.WriteString("_varco() {\n")
	b.WriteString("  local cur prev cmd\n")
	b.WriteString("  cur=\"${words[CURRENT]}\"\n")
	b.WriteString("  prev=\"${words[CURRENT-1]}\"\n")
	b.WriteString("  if (( CURRENT == 2 )); then\n")
	fmt.Fprintf(&b, "    compadd -- %s\n", strings.Join(commandNames(commands), " "))
	b.WriteString("    return\n")
	b.WriteString("  fi\n")
	b.WriteString("  cmd=\"${words[2]}\"\n")
	b.WriteString("  case \"${cmd}\" in\n")
	for _, command := range commands {
		if command.Name == "help" {
			continue
		}
		fmt.Fprintf(&b, "    %s)\n", command.Name)
		if command.Name == "completion" {
			fmt.Fprintf(&b, "      compadd -- %s\n", strings.Join(completionShells, " "))
			b.WriteString("      ;;\n")
			continue
		}
		if special := specialFlags(command.Flags); len(special) > 0 {
			b.WriteString("      case \"${prev}\" in\n")
			for _, flag := range special {
				fmt.Fprintf(&b, "        %s)\n", strings.Join(flagForms(flag.Name), "|"))
				if flag.Path {
					b.WriteString("          _files\n")
				} else {
					fmt.Fprintf(&b, "          compadd -- %s\n", strings.Join(flag.Values, " "))
				}
				b.WriteString("          return\n")
				b.WriteString("          ;;\n")
			}
			b.WriteString("      esac\n")
		}
		if len(command.Flags) > 0 {
			fmt.Fprintf(&b, "      compadd -- %s\n", strings.Join(flagWords(command.Flags), " "))
		}
		b.WriteString("      ;;\n")
	}
	b.WriteString("  esac\n")
	b.WriteString("}\n\n")
	b.WriteString("compdef _varco varco\n")
	return b.String()
}

func fishCompletion(commands []completionCommand) string {
	var b strings.Builder
	b.WriteString("# fish completion for varco\n\n")
	b.WriteString("complete -c varco -f\n")
	for _, name := range commandNames(commands) {
		fmt.Fprintf(&b, "complete -c varco -n '__fish_use_subcommand' -a %s\n", name)
	}
	for _, command := range commands {
		if command.Name == "help" {
			continue
		}
		if command.Name == "completion" {
			fmt.Fprintf(&b, "complete -c varco -n '__fish_seen_subcommand_from completion' -a '%s'\n", strings.Join(completionShells, " "))
			continue
		}
		condition := fmt.Sprintf("'__fish_seen_subcommand_from %s'", command.Name)
		if len(command.Flags) > 0 {
			fmt.Fprintf(&b, "# flags for %s: %s\n", command.Name, strings.Join(flagWords(command.Flags), " "))
		}
		for _, flag := range command.Flags {
			fmt.Fprintf(&b, "complete -c varco -n %s", condition)
			if len(flag.Name) == 1 {
				fmt.Fprintf(&b, " -s %s -l %s", flag.Name, flag.Name)
			} else {
				fmt.Fprintf(&b, " -l %s", flag.Name)
			}
			switch {
			case flag.Path:
				b.WriteString(" -r -F")
			case len(flag.Values) > 0:
				fmt.Fprintf(&b, " -r -x -a '%s'", strings.Join(flag.Values, " "))
			case !flag.Bool:
				b.WriteString(" -r")
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func powershellCompletion(commands []completionCommand) string {
	var b strings.Builder
	b.WriteString("# PowerShell completion for varco\n\n")
	b.WriteString("Register-ArgumentCompleter -Native -CommandName varco -ScriptBlock {\n")
	b.WriteString("    param($wordToComplete, $commandAst, $cursorPosition)\n")
	b.WriteString("    $tokens = @($commandAst.CommandElements | ForEach-Object { $_.ToString() })\n")
	b.WriteString("    $command = if ($tokens.Count -ge 2) { $tokens[1] } else { '' }\n")
	b.WriteString("    $last = if ($tokens.Count -ge 1) { $tokens[$tokens.Count - 1] } else { '' }\n")
	b.WriteString("    $prev = if ($wordToComplete -eq '' -and $tokens.Count -ge 2) { $last } elseif ($tokens.Count -ge 3) { $tokens[$tokens.Count - 2] } else { '' }\n")
	b.WriteString("    if ($tokens.Count -le 1 -or ($tokens.Count -eq 2 -and $wordToComplete -ne '' -and $wordToComplete -eq $last)) {\n")
	fmt.Fprintf(&b, "        $candidates = @(%s)\n", psWords(commandNames(commands)))
	b.WriteString("    } else {\n")
	b.WriteString("        $candidates = @()\n")
	b.WriteString("        switch ($command) {\n")
	for _, command := range commands {
		if command.Name == "help" {
			continue
		}
		fmt.Fprintf(&b, "            '%s' {\n", command.Name)
		if command.Name == "completion" {
			fmt.Fprintf(&b, "                $candidates = @(%s)\n", psWords(completionShells))
			b.WriteString("            }\n")
			continue
		}
		special := specialFlags(command.Flags)
		for index, flag := range special {
			keyword := "if"
			if index > 0 {
				keyword = "} elseif"
			}
			fmt.Fprintf(&b, "                %s ($prev -in @(%s)) {\n", keyword, psWords(flagForms(flag.Name)))
			if flag.Path {
				b.WriteString("                    return [System.Management.Automation.CompletionCompleters]::CompleteFilename($wordToComplete)\n")
			} else {
				fmt.Fprintf(&b, "                    $candidates = @(%s)\n", psWords(flag.Values))
			}
		}
		if len(special) > 0 {
			b.WriteString("                } else {\n")
			fmt.Fprintf(&b, "                    $candidates = @(%s)\n", psWords(flagWords(command.Flags)))
			b.WriteString("                }\n")
		} else if len(command.Flags) > 0 {
			fmt.Fprintf(&b, "                $candidates = @(%s)\n", psWords(flagWords(command.Flags)))
		}
		b.WriteString("            }\n")
	}
	b.WriteString("        }\n")
	b.WriteString("    }\n")
	b.WriteString("    $candidates | Where-Object { $_ -like \"$wordToComplete*\" } | ForEach-Object {\n")
	b.WriteString("        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)\n")
	b.WriteString("    }\n")
	b.WriteString("}\n")
	return b.String()
}

func commandNames(commands []completionCommand) []string {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		names = append(names, command.Name)
	}
	return names
}

func psWords(words []string) string {
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, "'"+word+"'")
	}
	return strings.Join(quoted, ", ")
}

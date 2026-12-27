package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
)

func TestCompletionScriptsCoverEveryCommandAndFlag(t *testing.T) {
	var helpOut, helpErr bytes.Buffer
	if code := Run([]string{"help"}, strings.NewReader(""), &helpOut, &helpErr); code != 0 {
		t.Fatalf("help exited with code %d", code)
	}
	commands := topLevelCommandNames()
	if len(commands) == 0 {
		t.Fatal("the top-level help lists no commands")
	}
	flagNames := map[string][]string{}
	for _, name := range []string{"diff", "plan", "run", "version"} {
		flagNames[name] = helpFlagNamesFromHelp(commandHelp(name))
		if len(flagNames[name]) == 0 {
			t.Fatalf("command %q has no flags in its help", name)
		}
	}
	for _, shell := range completionShells {
		var stdout, stderr bytes.Buffer
		if code := Run([]string{"completion", shell}, strings.NewReader(""), &stdout, &stderr); code != 0 {
			t.Fatalf("completion %s exited with code %d: %s", shell, code, stderr.String())
		}
		script := stdout.String()
		for _, command := range commands {
			if !strings.Contains(script, command) {
				t.Errorf("%s script does not complete command %q", shell, command)
			}
		}
		for command, names := range flagNames {
			section, ok := completionSection(shell, script, command)
			if !ok {
				t.Errorf("%s script has no section for command %q", shell, command)
				continue
			}
			for _, name := range names {
				marker := "--" + name
				switch shell {
				case "fish":
					marker = "-l " + name
				case "powershell":
					marker = "'--" + name + "'"
				}
				if !strings.Contains(section, marker) {
					t.Errorf("%s script does not complete flag --%s of %s in its section", shell, name, command)
				}
			}
		}
		for _, value := range []string{"table", "json", "markdown", "nginx", "generic", "bash", "zsh", "fish", "powershell"} {
			if !strings.Contains(script, value) {
				t.Errorf("%s script does not complete value %q", shell, value)
			}
		}
	}
}

func TestCompletionValueTablesMatchValidators(t *testing.T) {
	expected := map[string]map[string][]string{
		"diff": {
			"format": diffFormats,
			"scheme": diffSchemes,
		},
		"plan": {
			"format":  planFormats,
			"profile": acceptedProfiles,
		},
		"run": {
			"body":    bodyPolicyValues(),
			"format":  runFormats,
			"profile": acceptedProfiles,
		},
	}
	for command, flags := range expected {
		for flag, want := range flags {
			detail, ok := completionDetails[command][flag]
			if !ok {
				t.Errorf("completionDetails has no %s --%s", command, flag)
				continue
			}
			if !slices.Equal(detail.values, want) {
				t.Errorf("%s --%s values = %v, want %v", command, flag, detail.values, want)
			}
		}
	}
	for command, flags := range completionDetails {
		for flag, detail := range flags {
			if len(detail.values) == 0 {
				continue
			}
			if _, ok := expected[command][flag]; !ok {
				t.Errorf("completionDetails values for %s --%s are not checked", command, flag)
			}
		}
	}
}

func completionSection(shell, script, command string) (string, bool) {
	if shell == "fish" {
		var section strings.Builder
		needle := "__fish_seen_subcommand_from " + command + "'"
		for _, line := range strings.Split(script, "\n") {
			if strings.Contains(line, needle) {
				section.WriteString(line + "\n")
			}
		}
		if section.Len() == 0 {
			return "", false
		}
		return section.String(), true
	}
	var start, end string
	switch shell {
	case "bash", "zsh":
		start = "\n    " + command + ")\n"
		end = "\n      ;;\n"
	case "powershell":
		start = "            '" + command + "' {\n"
		end = "\n            }\n"
	default:
		return "", false
	}
	index := strings.Index(script, start)
	if index < 0 {
		return "", false
	}
	rest := script[index+len(start):]
	if endIndex := strings.Index(rest, end); endIndex >= 0 {
		return rest[:endIndex], true
	}
	return rest, true
}

func TestCompletionRejectsMissingOrUnknownShell(t *testing.T) {
	for _, args := range [][]string{
		{"completion"},
		{"completion", "tcsh"},
		{"completion", "bash", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, strings.NewReader(""), &stdout, &stderr); code != 2 {
			t.Fatalf("Run(%v) = %d, want 2", args, code)
		}
		if !strings.Contains(stderr.String(), string(diag.CodeInvalidFlag)) {
			t.Fatalf("Run(%v) stderr = %q, want %s", args, stderr.String(), diag.CodeInvalidFlag)
		}
		if stdout.Len() != 0 {
			t.Fatalf("Run(%v) wrote to stdout: %q", args, stdout.String())
		}
	}
}

func helpFlagNamesFromHelp(help string) []string {
	var names []string
	for _, line := range strings.Split(help, "\n") {
		if !strings.HasPrefix(line, "  -") {
			continue
		}
		rest := line[3:]
		if index := strings.IndexAny(rest, " \t"); index >= 0 {
			rest = rest[:index]
		}
		if rest != "" {
			names = append(names, rest)
		}
	}
	return names
}

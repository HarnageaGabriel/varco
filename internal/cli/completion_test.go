package cli

import (
	"bytes"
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
			for _, name := range names {
				if !strings.Contains(script, "--"+name) {
					t.Errorf("%s script does not complete flag --%s of %s", shell, name, command)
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

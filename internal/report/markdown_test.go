package report

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/model"
	"github.com/HarnageaGabriel/varco/internal/plan"
)

func equivalentMarkdownReport() model.RunReport {
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeEquivalent,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Equivalent: 1},
		Repeat:        1,
		BodyPolicy:    "2xx",
		Cases: []model.Evaluation{{
			CaseID:  "aaaaaaaaaaaa",
			Host:    "app.example.com",
			Method:  "GET",
			Path:    "/",
			Family:  "base",
			Outcome: model.OutcomeEquivalent,
		}},
		Run: &model.RunInfo{Tool: model.RunTool{Version: "dev", Commit: "unknown"}},
	}
}

func hostileMarkdownReport() model.RunReport {
	long := strings.Repeat("long-value-", 40)
	hostile := "evil|`<script>` [x](http://evil) ![i](http://evil) @user #1\nline2\rline3"
	return model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 1, Executed: 1, Different: 1},
		Repeat:        1,
		BodyPolicy:    "2xx",
		Cases: []model.Evaluation{{
			CaseID:  "hostile-case",
			Host:    "evil.example.com|`<script>",
			Method:  "GET",
			Path:    "/" + hostile + "/" + long,
			Family:  "base",
			Outcome: model.OutcomeDifferent,
			Differences: []model.Difference{
				{Code: diag.CodeCompareHeader, Field: "header.x-evil", Old: hostile, New: long},
				{Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404"},
			},
		}},
		Warnings: []plan.Warning{{
			Code:    diag.CodePlanWildcardHost,
			Ingress: "evil|`",
			Message: hostile,
		}},
		Unsupported: []plan.Finding{{
			Code:       diag.CodePlanAnnotationNotTestable,
			Ingress:    "api",
			Annotation: "ann|`",
			Message:    hostile,
		}},
	}
}

func TestMarkdownCellEscapes(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"empty", "", "-"},
		{"plain", "plain text", "plain text"},
		{"non ascii", "grüße 日本語", "grüße 日本語"},
		{"pipe", "a|b", `a\|b`},
		{"backslash", `a\b`, `a\\b`},
		{"backtick", "a`b", "a\\`b"},
		{"html", "<script>", `\<script\>`},
		{"ampersand", "a&b", `a\&b`},
		{"brackets and bang", "[x]![y]", `\[x\]\!\[y\]`},
		{"emphasis", "*a*_b_~c~", `\*a\*\_b\_\~c\~`},
		{"mention", "@user", `\@user`},
		{"issue ref", "#123", `\#123`},
		{"http autolink", "http://evil", `http\://evil`},
		{"https autolink", "https://evil", `https\://evil`},
		{"www autolink", "www.evil", `www\.evil`},
		{"www upper", "WWW.evil", `WWW\.evil`},
		{"link and image", "[x](http://evil) ![i](http://evil)", `\[x\](http\://evil) \!\[i\](http\://evil)`},
		{"newline", "a\nb", "a b"},
		{"crlf", "a\r\nb", "a b"},
		{"cr", "a\rb", "a b"},
		{"control and invalid utf8", "a\x1b[31m\xffb", `a\\x1b\[31m\\xffb`},
		{"tab", "a\tb", `a\\x09b`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := markdownCell(test.value); got != test.want {
				t.Fatalf("markdownCell(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestRunMarkdownGoldens(t *testing.T) {
	tests := []struct {
		name   string
		file   string
		report func() model.RunReport
	}{
		{"equivalent", "markdown_equivalent.golden", equivalentMarkdownReport},
		{"accepted", "markdown_accepted.golden", runFixture},
		{"capped", "markdown_capped.golden", func() model.RunReport { return benchRunReport(60) }},
		{"hostile", "markdown_hostile.golden", hostileMarkdownReport},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var buffer bytes.Buffer
			if err := RunMarkdown(&buffer, test.report(), Options{}); err != nil {
				t.Fatal(err)
			}
			goldenRun(t, test.file, buffer.Bytes())
		})
	}
}

func TestRunMarkdownRedaction(t *testing.T) {
	var redacted, sensitive bytes.Buffer
	if err := RunMarkdown(&redacted, runFixture(), Options{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(redacted.String(), "old-secret") || !strings.Contains(redacted.String(), "REDACTED") {
		t.Fatalf("redacted markdown = %s", redacted.String())
	}
	if err := RunMarkdown(&sensitive, runFixture(), Options{ShowSensitive: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sensitive.String(), "old-secret") {
		t.Fatalf("show-sensitive markdown = %s", sensitive.String())
	}
}

func TestRunMarkdownCapCountsRows(t *testing.T) {
	cases := make([]model.Evaluation, 0, 50)
	for index := 0; index < 49; index++ {
		cases = append(cases, model.Evaluation{
			CaseID:  fmt.Sprintf("case-%02d", index),
			Host:    "app.example.com",
			Method:  "GET",
			Path:    fmt.Sprintf("/case-%02d", index),
			Family:  "base",
			Outcome: model.OutcomeDifferent,
			Differences: []model.Difference{{
				Code: diag.CodeCompareStatus, Field: "status", Old: "200", New: "404",
			}},
		})
	}
	cases = append(cases, model.Evaluation{
		CaseID:  "last-case",
		Host:    "app.example.com",
		Method:  "GET",
		Path:    "/last",
		Family:  "base",
		Outcome: model.OutcomeDifferent,
		Differences: []model.Difference{
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-a", New: "new-a"},
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-b", New: "new-b"},
			{Code: diag.CodeCompareStatus, Field: "status", Old: "old-c", New: "new-c"},
		},
	})
	report := model.RunReport{
		SchemaVersion: 1,
		Verdict:       model.OutcomeDifferent,
		Coverage:      model.Coverage{Planned: 50, Executed: 50, Different: 50},
		Cases:         cases,
	}
	var buffer bytes.Buffer
	if err := RunMarkdown(&buffer, report, Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	if !strings.Contains(output, "\nand 2 more cases; see the JSON report.\n") {
		t.Fatalf("markdown cap line missing:\n%s", output)
	}
	if !strings.Contains(output, "old-a") || strings.Contains(output, "old-b") || strings.Contains(output, "old-c") {
		t.Fatalf("markdown cap did not count rows, not cases:\n%s", output)
	}
}

func TestRunMarkdownHostileInert(t *testing.T) {
	var buffer bytes.Buffer
	if err := RunMarkdown(&buffer, hostileMarkdownReport(), Options{}); err != nil {
		t.Fatal(err)
	}
	output := buffer.String()
	assertNoControlBytes(t, "markdown", output)
	for _, raw := range []string{"<script>", "[x](http://evil)", "![i](http://evil)", " @user", " #1", "\r"} {
		if strings.Contains(output, raw) {
			t.Fatalf("hostile markdown carries raw %q:\n%s", raw, output)
		}
	}
	for _, escaped := range []string{`\|`, "\\`", `\<script\>`, `\[x\](http\://evil)`, `\!\[i\](http\://evil)`, `\@user`, `\#1`} {
		if !strings.Contains(output, escaped) {
			t.Fatalf("hostile markdown does not show escape %q:\n%s", escaped, output)
		}
	}
}
